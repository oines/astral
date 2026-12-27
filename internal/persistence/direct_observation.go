package persistence

import "context"

// IsDirectObservation verifies provenance without loading archived text or media.
func (s *Store) IsDirectObservation(ctx context.Context, id, conversation string) (bool, error) {
	var found bool
	err := s.readDB.QueryRowContext(ctx, s.queries.isDirectObservation, id, conversation).Scan(&found)
	return found, err
}
