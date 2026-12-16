package persistence

import (
	"context"
	"time"

	"github.com/oines/astral/internal/domain"
)

// AuxiliarySource is fixed when the model is resolved. Later profile edits
// and model verifications must not relabel previous calls.
type AuxiliarySource struct {
	AgentID, SessionID, ProfileID, ProviderID, ModelID, Purpose string
}

// AddAuxiliaryUsage checks ownership in the same statement that increments
// the counters. A late reply cannot recreate data after session erasure.
func (s *Store) AddAuxiliaryUsage(ctx context.Context, slot time.Time, src AuxiliarySource, c domain.TokenCounts) error {
	result, err := s.execKey(ctx, ChangeKey{Kind: "auxiliary_usage", ID: src.SessionID}, `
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
		slot.Unix(), src.AgentID, src.SessionID, src.ProfileID, src.ProviderID, src.ModelID, src.Purpose,
		c.Requests, c.ReportedRequests, c.InputTokens, c.OutputTokens, c.CachedInputTokens, c.CacheKnownInputTokens)
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return domain.Missing("session", src.SessionID)
	}
	return nil
}

// ScanAuxiliaryUsage streams the time range without materializing all slots.
func (s *Store) ScanAuxiliaryUsage(ctx context.Context, start, end time.Time, visit func(time.Time, AuxiliarySource, domain.TokenCounts)) error {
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
