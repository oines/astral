package persistence

import (
	"context"
	"database/sql"
	"errors"
)

// RecentInboundMessage keeps the platform's reply window in archive sequence
// numbers and only returns the identifier used as the reply target.
func (s *Store) RecentInboundMessage(ctx context.Context, conversation string) (string, error) {
	var id string
	err := s.readDB.QueryRowContext(ctx, `SELECT json_extract(payload,'$.message_id')
		FROM observations
		WHERE conversation_id = ? AND sequence > (
			SELECT MAX(0, COALESCE(MAX(sequence),0)-500) FROM observations WHERE conversation_id = ?
		)
		AND json_extract(payload,'$.kind') = 'message.created'
		AND COALESCE(json_extract(payload,'$.self'),0) = 0
		AND json_extract(payload,'$.message_id') <> ''
		ORDER BY sequence DESC LIMIT 1`, conversation, conversation).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
