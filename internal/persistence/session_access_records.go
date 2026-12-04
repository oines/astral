package persistence

import (
	"context"
	"encoding/json"

	"github.com/oines/astral/internal/domain"
)

// SessionAccessRecords reads the target Sessions and their current delegation
// ancestors in one SQLite snapshot. A nil ID list reads the Bot's Sessions.
// The caller still checks authorization and erasure intent for each target.
func (s *Store) SessionAccessRecords(ctx context.Context, botID string, ids []string) ([]domain.Session, error) {
	query := `SELECT data FROM documents WHERE kind='sessions' AND json_extract(data,'$.agent_id')=? ORDER BY id`
	var args []any
	if ids == nil {
		args = append(args, botID)
	} else {
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		query = `WITH RECURSIVE related(id,data) AS (
			SELECT id,data FROM documents WHERE kind='sessions' AND id IN (SELECT value FROM json_each(?))
			UNION
			SELECT p.id,p.data FROM related r JOIN documents p
			ON p.kind='sessions' AND p.id=json_extract(r.data,'$.subagent_parent_id')
		) SELECT data FROM related ORDER BY id`
		args = append(args, string(encoded))
	}
	rows, err := s.readDB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []domain.Session
	for rows.Next() {
		var body []byte
		if err = rows.Scan(&body); err != nil {
			return nil, err
		}
		var session domain.Session
		if err = json.Unmarshal(body, &session); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}
