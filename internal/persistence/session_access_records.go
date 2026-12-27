package persistence

import (
	"context"
	"encoding/json"

	"github.com/oines/astral/internal/domain"
)

// SessionAccessRecords reads the target Sessions and their current delegation
// ancestors in one read snapshot. A nil ID list reads the Bot's Sessions.
// The caller still checks authorization and erasure intent for each target.
func (s *Store) SessionAccessRecords(ctx context.Context, botID string, ids []string) ([]domain.Session, error) {
	query := s.queries.agentSessions
	var args []any
	if ids == nil {
		args = append(args, botID)
	} else {
		encoded, err := json.Marshal(ids)
		if err != nil {
			return nil, err
		}
		query = s.queries.sessionAncestors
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
