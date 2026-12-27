package persistence

import "context"

// PruneWakeReceipts reclaims bounded-age idempotency metadata, not event bodies.
func (s *Store) PruneWakeReceipts(ctx context.Context, now int64) error {
	const batch = 500
	for {
		result, err := s.execKey(ctx, ChangeKey{Kind: "wake_receipt"}, s.queries.pruneWakeReceipts, now, batch)
		if err != nil {
			return err
		}
		count, err := result.RowsAffected()
		if err != nil || count < batch {
			return err
		}
	}
}

func (tx *Tx) purgeSessionWake(ctx context.Context, id string) error {
	for _, query := range tx.store.queries.purgeSessionWake {
		if _, err := tx.exec(ctx, query, id); err != nil {
			return err
		}
	}
	return tx.purgeSessionOperations(ctx, id, "wake_buffer", "wake_status", "wake_receipt")
}

// PurgeComputerWakeEndpoints permanently removes a Computer's endpoint
// configuration, including revisions, and its replaceable receiving status.
// Accepted event receipts retain their existing expiry; flow filtering belongs
// to the wake controller under the target Sessions' admission locks.
func (tx *Tx) PurgeComputerWakeEndpoints(ctx context.Context, computerID string) error {
	if _, err := tx.execKey(ctx, ChangeKey{Kind: "wake_status"}, tx.store.queries.purgeWakeStatus, computerID, computerID); err != nil {
		return err
	}
	for _, query := range tx.store.queries.purgeComputerWake {
		if _, err := tx.execKey(ctx, ChangeKey{Kind: "wake_endpoints"}, query, computerID); err != nil {
			return err
		}
	}
	return nil
}
