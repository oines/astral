package harness

import (
	"context"
	"errors"
	"sync"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models"
)

// Keys are the actual frozen model references (profile ID + profile and
// provider revisions). This state lasts for one Service, never a Session.
type modelHealth struct {
	mu       sync.Mutex
	success  map[string]time.Time
	failures map[string]time.Time // earliest time another request can try this configuration
	probes   map[string]*sharedModelProbe
}

type sharedModelProbe struct {
	done chan struct{}
	err  error
	next time.Time // set only for a completed, unsuccessful probe
}

func (h *modelHealth) succeeded(ref string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.success == nil {
		h.success = make(map[string]time.Time)
	}
	h.success[ref] = time.Now()
	delete(h.failures, ref)
	if p := h.probes[ref]; p != nil && !p.next.IsZero() {
		delete(h.probes, ref)
	}
}

func (h *modelHealth) failed(ref string, err error) {
	// A failed task is not by itself evidence of a service outage. Publish
	// only failures observed at the model boundary after Core's retries.
	switch models.ErrorKind(fallbackErrorKind(err)) {
	case models.KindQuotaExhausted, models.KindAuthentication, models.KindRateLimited, models.KindServerError, "transport":
	default:
		return
	}
	delay := modelFallbackProbeDelay
	var classified *core.ModelError
	if errors.As(err, &classified) {
		if classified.ContextOverflow {
			return
		}
		delay = max(delay, classified.RetryAfter)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.failures == nil {
		h.failures = make(map[string]time.Time)
	}
	if until := time.Now().Add(delay); until.After(h.failures[ref]) {
		h.failures[ref] = until
	}
	delete(h.success, ref)
}

func (h *modelHealth) retryAt(ref string) time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	until := h.failures[ref]
	if !until.IsZero() && !until.After(time.Now()) {
		delete(h.failures, ref)
		return time.Time{}
	}
	return until
}

func (s *Service) modelRetryAt(ctx context.Context, id string) time.Time {
	h := &s.modelHealth
	h.mu.Lock()
	empty := len(h.failures) == 0
	h.mu.Unlock()
	if !empty {
		if ref, _, err := s.Models.Selection(ctx, id); err == nil {
			return h.retryAt(ref)
		}
	}
	return time.Time{}
}

func (s *Service) fallbackModelAvailable(ctx context.Context, id string) bool {
	available, _ := s.Models.Availability(ctx, id)
	return available && !s.modelRetryAt(ctx, id).After(time.Now())
}

func (s *Service) preferredModelRecovered(ctx context.Context, state modelFallbackState) bool {
	if state.Truncated != nil {
		return false
	}
	if !state.PendingRestore && state.PreferredFailedAt.IsZero() {
		return false
	}
	ref, _, err := s.Models.Selection(ctx, state.Preferred.ID)
	if err != nil {
		return false
	}
	h := &s.modelHealth
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.success[ref].After(state.PreferredFailedAt)
}

// One live SDK request per configuration. Only the caller that actually
// sends it owns its usage. Every waiter retains its own stop/epoch checks.
func (h *modelHealth) probe(ctx context.Context, ref string, since time.Time, send func() error) error {
	h.mu.Lock()
	for {
		if !since.IsZero() && h.success[ref].After(since) {
			h.mu.Unlock()
			return nil
		}
		p := h.probes[ref]
		if p == nil || !p.next.IsZero() && !p.next.After(time.Now()) {
			break
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			if !errors.Is(p.err, context.Canceled) || ctx.Err() != nil {
				return p.err
			}
			// The probing Session stopped. A remaining waiter can take
			// over without treating the cancellation as a failed probe.
			h.mu.Lock()
		}
	}
	if h.failures[ref].After(time.Now()) {
		h.mu.Unlock()
		return errModelCooldown
	}
	if h.probes == nil {
		h.probes = make(map[string]*sharedModelProbe)
	}
	p := &sharedModelProbe{done: make(chan struct{})}
	h.probes[ref] = p
	h.mu.Unlock()

	err := send()
	if err == nil {
		h.succeeded(ref)
	} else if ctx.Err() == nil {
		h.failed(ref, err)
	}
	h.mu.Lock()
	if err != nil && !errors.Is(ctx.Err(), context.Canceled) {
		// A rejected short request throttles only probes. Do not retain
		// provider diagnostics or turn local validation into an outage.
		p.next, p.err = time.Now().Add(modelFallbackProbeDelay), errModelCooldown
	} else {
		p.err = err
		delete(h.probes, ref)
	}
	close(p.done)
	h.mu.Unlock()
	return err
}

var errModelCooldown = errors.New("model temporarily unavailable after a service failure")
