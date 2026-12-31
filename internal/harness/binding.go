package harness

import (
	"context"
	"slices"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// WithStoppedSessions serializes a binding change with input admission. Cancel
// and wait without holding runtime locks: an executing tool may need that lock
// to finish. Recheck after locking so a concurrent Web input cannot start a run
// between the stop and the binding commit.
func (s *Service) WithStoppedSessions(ctx context.Context, ids []string, change func() error) error {
	ids = slices.Clone(ids)
	slices.Sort(ids)
	ids = slices.Compact(ids)
	var runtimes []*runtime
	for _, id := range ids {
		if err := s.cancelModelFallback(ctx, id); err != nil {
			return err
		}
		r, err := s.openAcquired(ctx, id)
		if err != nil {
			return err
		}
		defer r.releaseRuntime()
		runtimes = append(runtimes, r)
	}
	for {
		for _, r := range runtimes {
			r.core.Load().Cancel()
		}
		locked := 0
		idle := true
		for _, r := range runtimes {
			if !r.mu.TryLock() {
				idle = false
				break
			}
			locked++
			r.cancelPassiveLocked(nil)
			snapshot, err := r.snapshot()
			if err != nil {
				for i := locked - 1; i >= 0; i-- {
					runtimes[i].mu.Unlock()
				}
				return err
			}
			if snapshot.Running || snapshot.Maintenance {
				idle = false
				break
			}
		}
		if idle {
			err := change()
			if err == nil {
				for _, r := range runtimes {
					if gateErr := r.requireRunnable(ctx); persistence.IsSessionArchived(gateErr) {
						continue
					} else if gateErr != nil {
						err = gateErr
						break
					}
					if err = r.syncBusinessConfig(ctx); err != nil {
						break
					}
					s.notify(r.id)
				}
			}
			for i := locked - 1; i >= 0; i-- {
				runtimes[i].mu.Unlock()
			}
			return err
		}
		for i := locked - 1; i >= 0; i-- {
			runtimes[i].mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// WithIdleSession serializes automatic IM rotation with Owner and IM admission.
// The uncompactable passive context can remain pending in the old Session.
// Never cancel an active task, a model recovery or a queued instruction.
func (s *Service) WithIdleSession(ctx context.Context, id string, change func(*core.Session) error) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err = r.requireRunnable(ctx); err != nil {
		return err
	}
	if r.maintenanceTrackedLocked() || r.activateAfterMaintenance.Load() {
		return domain.Conflict("the Session has pending maintenance or queued work")
	}
	idle, err := s.IMCanProbe(ctx, id, r.core.Load())
	if err != nil {
		return err
	}
	if !idle {
		return domain.Conflict("the Session has active or queued work")
	}
	if err = change(r.core.Load()); err != nil {
		return err
	}
	s.notify(id)
	return r.syncBusinessConfig(ctx)
}

// WithSession serializes a Host-side IM decision with Web/IM admission and
// binding changes, while allowing the active Core run to reach its boundary.
func (s *Service) WithSession(ctx context.Context, id string, apply func(*core.Session) error) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	snapshot, err := r.snapshot()
	if err != nil {
		return err
	}
	if !snapshot.Running && !snapshot.Maintenance {
		if err = r.syncBusinessConfig(ctx); err != nil {
			return err
		}
	}
	if err = apply(r.core.Load()); err != nil {
		return err
	}
	s.notify(id)
	return nil
}

// ContinueWithinSession starts work from a WithSession callback, which already
// holds the Host admission lock. The IM activation has already been admitted.
func (s *Service) ContinueWithinSession(ctx context.Context, session *core.Session) error {
	s.mu.Lock()
	r := s.runtimes[session.ID()]
	s.mu.Unlock()
	if r == nil || r.core.Load() != session {
		return core.ErrClosed
	}
	return r.continueRunLocked(ctx, true)
}
