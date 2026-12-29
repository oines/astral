package persistence

import "context"

// OutboxWork excludes confirmed history before copying payloads into Go.
// All other statuses remain available to the existing scheduler's ordering
// and dependency rules, including uncertain effects that must not be retried.
func (s *Store) OutboxWork(ctx context.Context) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.outboxWork)
}

func (s *Store) OutboxGroup(ctx context.Context, id string) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.outboxGroup, id)
}
