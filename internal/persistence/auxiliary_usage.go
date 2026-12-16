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

// There is at most one batch in SQLite and one accepting new counters.
// Repeated calls for the same source and time slot take one map entry.
const maxUsageKeys = 256

type usageKey struct {
	slot int64
	src  AuxiliarySource
}

type usageBatch struct {
	counts map[usageKey]domain.TokenCounts
	done   chan struct{}
}

type usageWriter struct {
	mu               sync.Mutex
	writing, pending *usageBatch
	closed           bool
	lastLoss         int64
}

var errUsageIncomplete = errors.New("some auxiliary usage was not recorded")

// QueueAuxiliaryUsage never waits for the Host write connection. The worker
// holds the mutex only to swap batches, never across I/O.
func (s *Store) QueueAuxiliaryUsage(slot time.Time, src AuxiliarySource, counts domain.TokenCounts) error {
	w := &s.usage
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return errors.New("usage writer is closed")
	}
	k := usageKey{slot.Unix(), src}
	if w.pending == nil {
		w.pending = &usageBatch{counts: make(map[usageKey]domain.TokenCounts), done: make(chan struct{})}
		if w.writing == nil {
			// Coalesce a burst (including both verification calls) before
			// starting a durable transaction. No timer remains when idle.
			time.AfterFunc(5*time.Millisecond, s.drainUsage)
		}
	}
	c, exists := w.pending.counts[k]
	if !exists && len(w.pending.counts) >= maxUsageKeys {
		w.lastLoss = max(w.lastLoss, k.slot)
		return errUsageIncomplete
	}
	c.Merge(counts)
	w.pending.counts[k] = c
	return nil
}

func (s *Store) drainUsage() {
	w := &s.usage
	w.mu.Lock()
	for w.pending != nil {
		batch := w.pending
		w.writing, w.pending = batch, nil
		w.mu.Unlock()

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := s.Update(ctx, func(tx *Tx) error {
			for k, counts := range batch.counts {
				if err := tx.addAuxiliaryUsage(ctx, k.slot, k.src, counts); err != nil {
					return err
				}
			}
			return nil
		})
		cancel()
		if err != nil {
			slog.Warn("failed to persist auxiliary usage", "groups", len(batch.counts))
		}
		w.mu.Lock()
		if err != nil {
			for k := range batch.counts {
				w.lastLoss = max(w.lastLoss, k.slot)
			}
		}
		close(batch.done)
		w.writing = nil
	}
	w.mu.Unlock()
}

// Return the last accepted batch. Waiting on it includes all earlier writes
// and is independent of any producers that arrive after this snapshot.
func (w *usageWriter) last() *usageBatch {
	if w.pending != nil {
		return w.pending
	}
	return w.writing
}

func (w *usageWriter) close() {
	w.mu.Lock()
	w.closed = true
	last := w.last()
	w.mu.Unlock()
	if last != nil {
		<-last.done
	}
}

func (s *Store) FlushAuxiliaryUsage(ctx context.Context) error {
	w := &s.usage
	w.mu.Lock()
	last := w.last()
	w.mu.Unlock()
	if last != nil {
		select {
		case <-last.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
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
	if err := rows.Err(); err != nil {
		return err
	}
	s.usage.mu.Lock()
	loss := s.usage.lastLoss
	s.usage.mu.Unlock()
	if loss != 0 && loss >= start.Unix() && loss < end.Unix() {
		return errUsageIncomplete
	}
	return nil
}
