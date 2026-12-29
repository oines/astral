package persistence

import (
	"context"
	"encoding/json"
)

type ProcessOutputSummary struct {
	ExecutionID string
	ExitCode    *int
	Error       string
	HasOutput   bool
	Truncated   bool
}

// ProcessOutputSummaries leaves the terminal body on disk until requested by
// execution ID. Test the encoded value so an initial NUL still counts as output.
func (s *Store) ProcessOutputSummaries(ctx context.Context, sessionID string) ([]ProcessOutputSummary, error) {
	var results []ProcessOutputSummary
	err := s.each(ctx, nil, s.queries.processSummaries, []any{sessionID}, func(row scanner) error {
		var result ProcessOutputSummary
		var errorJSON []byte
		if err := row.Scan(&result.ExecutionID, &result.ExitCode, &errorJSON, &result.HasOutput, &result.Truncated); err != nil {
			return err
		}
		if err := json.Unmarshal(errorJSON, &result.Error); err != nil {
			return err
		}
		results = append(results, result)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return results, nil
}

// Include legacy process_handles so deleting a pre-upgrade Session removes
// its stored bindings as well as its command output.
func (tx *Tx) PurgeSessionProcesses(ctx context.Context, sessionID string) error {
	rows, err := tx.tx.QueryContext(ctx, tx.store.queries.sessionProcesses, sessionID)
	if err != nil {
		return err
	}
	type identity struct {
		kind, id string
		revision int64
	}
	var found []identity
	for rows.Next() {
		var record identity
		if err = rows.Scan(&record.kind, &record.id, &record.revision); err != nil {
			return closeRows(rows, err)
		}
		found = append(found, record)
	}
	if err = closeRows(rows, rows.Err()); err != nil {
		return err
	}
	for _, record := range found {
		if err = tx.Purge(ctx, record.kind, record.id, record.revision); err != nil {
			return err
		}
	}
	return nil
}
