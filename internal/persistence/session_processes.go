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
	rows, err := s.readDB.QueryContext(ctx, `SELECT coalesce(json_extract(data,'$.execution_id'),''),
		json_extract(data,'$.exit_code'),coalesce(data -> '$.error','""'),
		coalesce(json_type(data,'$.output')='text' AND (data -> '$.output')<>'""',0),
		coalesce(json_extract(data,'$.truncated'),0)
		FROM documents WHERE kind='process_outputs' AND json_extract(data,'$.session_id')=? ORDER BY id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var results []ProcessOutputSummary
	for rows.Next() {
		var result ProcessOutputSummary
		var errorJSON []byte
		if err = rows.Scan(&result.ExecutionID, &result.ExitCode, &errorJSON, &result.HasOutput, &result.Truncated); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(errorJSON, &result.Error); err != nil {
			return nil, err
		}
		results = append(results, result)
	}
	return results, rows.Err()
}

func (tx *Tx) PurgeSessionProcesses(ctx context.Context, sessionID string) error {
	rows, err := tx.tx.QueryContext(ctx, `SELECT kind,id,revision FROM documents
		WHERE kind IN ('process_outputs','process_handles') AND json_extract(data,'$.session_id')=?`, sessionID)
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

func (tx *Tx) SessionProcessHandles(ctx context.Context, sessionIDs []string) ([]Record, error) {
	ids, err := json.Marshal(sessionIDs)
	if err != nil {
		return nil, err
	}
	rows, err := tx.tx.QueryContext(ctx, `SELECT id,revision,data FROM documents WHERE kind='process_handles'
		AND json_extract(data,'$.session_id') IN (SELECT value FROM json_each(?)) ORDER BY id`, string(ids))
	if err != nil {
		return nil, err
	}
	return readDocuments(rows)
}
