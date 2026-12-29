package persistence

import (
	"errors"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestSaveCurrentPreservesRevisionsWatchAndRollback(t *testing.T) {
	RunStoreContract(t, checkSaveCurrentPreservesRevisionsWatchAndRollback)
}

func checkSaveCurrentPreservesRevisionsWatchAndRollback(t *testing.T, store *Store) {
	ctx := t.Context()
	var item struct {
		domain.Meta
		Body string `json:"body"`
	}
	item.ID, item.Body = "record", "legacy"
	if err := store.Save(ctx, "outbox", &item.Meta, item); err != nil {
		t.Fatal(err)
	}
	previous := item
	watch := store.Watch(ChangeKey{Kind: "outbox", ID: item.ID})
	defer watch.Close()
	changed := watch.Changes()
	item.Body = "current"
	if err := store.SaveCurrent(ctx, "outbox", &item.Meta, item); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("current write did not signal its document key")
	}
	if item.Revision != 2 {
		t.Fatalf("optimistic revision is %d", item.Revision)
	}
	var historical map[string]any
	if err := store.Version(ctx, "outbox", item.ID, previous.Revision, &historical); err != nil || historical["body"] != "legacy" {
		t.Fatalf("legacy revision: %v, %v", historical, err)
	}
	if err := store.Version(ctx, "outbox", item.ID, item.Revision, &historical); !domain.IsMissing(err) {
		t.Fatalf("current write appended a history revision: %v", err)
	}
	if err := store.SaveCurrent(ctx, "outbox", &previous.Meta, previous); err == nil || previous.Revision != 1 {
		t.Fatalf("stale update advanced its revision: %+v, %v", previous, err)
	}
	changed = watch.Changes()
	rolledBack := errors.New("rollback")
	err := store.Update(ctx, func(tx *Tx) error {
		if err := tx.SaveCurrent(ctx, "outbox", &item.Meta, item); err != nil {
			return err
		}
		return rolledBack
	})
	if !errors.Is(err, rolledBack) || item.Revision != 2 {
		t.Fatalf("failed transaction altered metadata: %+v, %v", item, err)
	}
	select {
	case <-changed:
		t.Fatal("failed transaction signaled a change")
	default:
	}
	var stored = item
	if err = store.Get(ctx, "outbox", item.ID, &stored); err != nil || stored.Revision != 2 || stored.Body != "current" {
		t.Fatalf("unexpected current document: %+v, %v", stored, err)
	}
}
