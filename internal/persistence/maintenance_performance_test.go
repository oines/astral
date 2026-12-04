package persistence

import (
	"fmt"
	"testing"
)

func BenchmarkPendingMaintenanceWithWakeReceipts(b *testing.B) {
	store, err := Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	ctx := b.Context()
	if err = store.Update(ctx, func(tx *Tx) error {
		statement, err := tx.tx.PrepareContext(ctx, `INSERT INTO operations VALUES(?,'wake_receipt','complete','{"expires_at":2147483647}')`)
		if err != nil {
			return err
		}
		defer statement.Close()
		for i := range 50_000 {
			if _, err = statement.ExecContext(ctx, fmt.Sprintf("wake_receipt:%05d", i)); err != nil {
				return err
			}
		}
		return tx.SaveMaintenance(ctx, "session_archive", "one", "pending", map[string]string{"root_id": "one"})
	}); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		rows, err := store.PendingMaintenance(ctx, "session_archive")
		if err != nil || len(rows) != 1 {
			b.Fatalf("pending archives: %d, %v", len(rows), err)
		}
	}
}
