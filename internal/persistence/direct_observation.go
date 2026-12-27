package persistence

import "context"

// IsDirectObservation verifies provenance without loading archived text or media.
func (s *Store) IsDirectObservation(ctx context.Context, id, conversation string) (bool, error) {
	var found bool
	err := s.scan(ctx, nil, s.queries.isDirectObservation, []any{id, conversation}, &found)
	return found, err
}
