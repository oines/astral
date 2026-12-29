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
	err := s.scan(ctx, nil, s.queries.recentInbound, []any{conversation, conversation}, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return id, err
}
