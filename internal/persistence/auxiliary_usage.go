package persistence

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/oines/astral/internal/domain"
)

// AuxiliarySource is fixed when the model is resolved. Later profile edits
// and model verifications must not relabel previous calls.
type AuxiliarySource struct {
	AgentID, SessionID, ProfileID, ProviderID, ModelID, Purpose string
}

const maxUsageKeys = 256

type usageKey struct {
	slot int64
	src  AuxiliarySource
}

type usageWriter struct {
	mu      sync.Mutex
	running bool
	closed  bool
	pending map[usageKey]domain.TokenCounts
	waiters []chan struct{}
}

// QueueAuxiliaryUsage never waits for the Host write connection. The worker
// holds the mutex only to swap pending counters, never across I/O.
func (s *Store) QueueAuxiliaryUsage(slot time.Time, src AuxiliarySource, counts domain.TokenCounts) error {
	w := &s.usage
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("usage writer is closed")
	}
	k := usageKey{slot.Unix(), src}
	if w.pending == nil {
		w.pending = make(map[usageKey]domain.TokenCounts)
	}
	c, exists := w.pending[k]
	if !exists && len(w.pending) >= maxUsageKeys {
		return errors.New("auxiliary usage queue is full")
	}
	c.Merge(counts)
	w.pending[k] = c
	if !w.running {
		w.running = true
		go s.drainUsage()
	}
	return nil
}

func (s *Store) drainUsage() {
	w := &s.usage
	w.mu.Lock()
	for len(w.pending) > 0 {
		batch := w.pending
		waiters := w.waiters
		w.pending, w.waiters = nil, nil
		w.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := s.Update(ctx, func(tx *Tx) error {
			for k, counts := range batch {
				if err := tx.addAuxiliaryUsage(ctx, k.slot, k.src, counts); err != nil {
					return err
				}
			}
			return nil
		})
		cancel()
		if err != nil {
			slog.Warn("failed to persist auxiliary usage", "groups", len(batch), "error", err)
		}
		for _, ch := range waiters {
			close(ch)
		}
		w.mu.Lock()
	}
	for _, ch := range w.waiters {
		close(ch)
	}
	w.waiters = nil
	w.running = false
	w.mu.Unlock()
}

func (w *usageWriter) close() {
	w.mu.Lock()
	w.closed = true
	if !w.running {
		w.mu.Unlock()
		return
	}
	done := make(chan struct{})
	w.waiters = append(w.waiters, done)
	w.mu.Unlock()
	<-done
}

func (s *Store) FlushAuxiliaryUsage(ctx context.Context) error {
	w := &s.usage
	w.mu.Lock()
	if !w.running {
		w.mu.Unlock()
		return nil
	}
	done := make(chan struct{})
	w.waiters = append(w.waiters, done)
	w.mu.Unlock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Check ownership in the same statement that increments the counters.
// A deleted or re-assigned session skips only its own row in a shared batch.
func (tx *Tx) addAuxiliaryUsage(ctx context.Context, slot int64, src AuxiliarySource, c domain.TokenCounts) error {
	_, err := tx.execKey(ctx, ChangeKey{Kind: "auxiliary_usage", ID: src.SessionID}, `
		INSERT INTO auxiliary_usage(slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens)
		SELECT ?1,?2,?3,?4,?5,?6,?7,?8,?9,?10,?11,?12,?13
		WHERE ?3='' OR EXISTS (
			SELECT 1 FROM documents WHERE kind='sessions' AND id=?3
			AND json_extract(data,'$.agent_id')=?2 AND json_extract(data,'$.deletion') IS NULL
		)
		ON CONFLICT DO UPDATE SET
			requests=requests+excluded.requests,
			reported_requests=reported_requests+excluded.reported_requests,
			input_tokens=input_tokens+excluded.input_tokens,
			output_tokens=output_tokens+excluded.output_tokens,
			cached_input_tokens=cached_input_tokens+excluded.cached_input_tokens,
			cache_known_input_tokens=cache_known_input_tokens+excluded.cache_known_input_tokens`,
		slot, src.AgentID, src.SessionID, src.ProfileID, src.ProviderID, src.ModelID, src.Purpose,
		c.Requests, c.ReportedRequests, c.InputTokens, c.OutputTokens, c.CachedInputTokens, c.CacheKnownInputTokens)
	return err
}

// ScanAuxiliaryUsage streams the time range without materializing all slots.
func (s *Store) ScanAuxiliaryUsage(ctx context.Context, start, end time.Time, visit func(time.Time, AuxiliarySource, domain.TokenCounts)) error {
	if err := s.FlushAuxiliaryUsage(ctx); err != nil {
		return err
	}
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT slot,agent_id,session_id,profile_id,provider_id,model_id,purpose,
			requests,reported_requests,input_tokens,output_tokens,cached_input_tokens,cache_known_input_tokens
		FROM auxiliary_usage WHERE slot>=? AND slot<?`, start.Unix(), end.Unix())
	if err != nil {
		return err
	}
	defer rows.Close()
	var slot int64
	var src AuxiliarySource
	var c domain.TokenCounts
	for rows.Next() {
		if err := rows.Scan(&slot, &src.AgentID, &src.SessionID, &src.ProfileID, &src.ProviderID, &src.ModelID, &src.Purpose,
			&c.Requests, &c.ReportedRequests, &c.InputTokens, &c.OutputTokens, &c.CachedInputTokens, &c.CacheKnownInputTokens); err != nil {
			return err
		}
		visit(time.Unix(slot, 0), src, c)
	}
	return rows.Err()
}
