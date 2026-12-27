package persistence

import (
	"errors"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestPostgresDocumentVisibilityAtCommit(t *testing.T) {
	ctx := t.Context()
	db := postgresPool(t)
	s, err := OpenPostgres(ctx, db, postgresNamespace(t, db), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	bot := domain.Agent{Meta: domain.Meta{ID: "bot"}, Name: "one", AllowedComputers: []string{"a"}}
	if err = s.Save(ctx, "agents", &bot.Meta, bot); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		var r domain.Agent
		if err := s.Get(ctx, "agents", bot.ID, &r); err != nil || len(r.AllowedComputers) != 1 || r.AllowedComputers[0] != want {
			t.Fatalf("expected %q: %+v %v", want, r, err)
		}
		r.AllowedComputers[0] = "mutated"
	}
	check("a")
	check("a")
	abort := errors.New("abort")
	err = s.Update(ctx, func(tx *Tx) error {
		next := bot
		next.AllowedComputers = []string{"new"}
		if err := tx.Save(ctx, "agents", &next.Meta, next); err != nil {
			return err
		}
		var r domain.Agent
		if err := tx.Get(ctx, "agents", bot.ID, &r); err != nil || r.AllowedComputers[0] != "new" {
			t.Fatalf("transaction read: %+v %v", r, err)
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal(err)
	}
	check("a")
	bot.AllowedComputers = []string{"b"}
	if err = s.Save(ctx, "agents", &bot.Meta, bot); err != nil {
		t.Fatal(err)
	}
	check("b")
	if err = s.Update(ctx, func(tx *Tx) error { return tx.Purge(ctx, "agents", bot.ID, bot.Revision) }); err != nil {
		t.Fatal(err)
	}
	if err = s.Get(ctx, "agents", bot.ID, &bot); !domain.IsMissing(err) {
		t.Fatalf("stale authorization %v", err)
	}
}

func TestPostgresPendingPriorityVisibility(t *testing.T) {
	ctx := t.Context()
	db := postgresPool(t)
	s, err := OpenPostgres(ctx, db, postgresNamespace(t, db), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	const kind = "agent_model_priority"
	var got string
	for range 2 {
		if err := s.Maintenance(ctx, kind, "bot", &got); !domain.IsMissing(err) {
			t.Fatalf("expected missing change, got %q %v", got, err)
		}
		if err := s.Update(ctx, func(tx *Tx) error {
			return tx.SaveMaintenance(ctx, kind, "bot", "pending", "change")
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.Maintenance(ctx, kind, "bot", &got); err != nil || got != "change" {
			t.Fatalf("missing committed change %q %v", got, err)
		}
		if err := s.DeleteMaintenance(ctx, kind, "bot"); err != nil {
			t.Fatal(err)
		}
	}
}
