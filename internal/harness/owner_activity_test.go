package harness

import (
	"context"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func TestOwnerRankSkipsConsecutiveWritesAndResumesHiddenSession(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	get := func(id string) domain.Session {
		t.Helper()
		var record domain.Session
		if err := f.store.Get(f.ctx, "sessions", id, &record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	submit := func(id string) domain.Session {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: domain.ID("input"), Text: "next"}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		return get(id)
	}
	a := submit(f.session.ID)
	if a.OwnerActivityAt == "" || a.HistoryOnly {
		t.Fatal("no initial promotion")
	}
	if same := submit(a.ID); same.Revision != a.Revision || same.OwnerActivityAt != a.OwnerActivityAt {
		t.Fatal("consecutive owner inputs caused redundant session writes")
	}
	// A chat switch retires the previous session independently of owner activity.
	retire := func() domain.Session {
		t.Helper()
		row := get(a.ID)
		row.ChatThreadID, row.HistoryOnly = row.ID, true
		if err := f.store.Save(f.ctx, "sessions", &row.Meta, &row); err != nil {
			t.Fatal(err)
		}
		return row
	}
	old := retire()
	f.service.recordOwnerActivity(persistence.WithSessionScope(f.ctx, a.AgentID, a.ID), a.ID, &old)
	if get(a.ID).Revision != old.Revision {
		t.Fatal("Bot activity changed Owner ordering")
	}
	if fresh := submit(a.ID); fresh.HistoryOnly || fresh.OwnerActivityAt == a.OwnerActivityAt {
		t.Fatal("hidden session not restored on active input")
	}

	b, err := f.service.CreateSession(f.ctx, a.AgentID, "second")
	if err != nil {
		t.Fatal(err)
	}
	above := func(session domain.Session, earlier time.Time) {
		t.Helper()
		at, err := time.Parse(time.RFC3339Nano, session.OwnerActivityAt)
		if err != nil || !at.After(earlier) {
			t.Fatalf("rank=%q should be later than %s", session.OwnerActivityAt, earlier)
		}
	}
	above(submit(a.ID), b.CreatedAt)
	b = submit(b.ID)
	previous, err := time.Parse(time.RFC3339Nano, b.OwnerActivityAt)
	if err != nil {
		t.Fatal(err)
	}
	above(submit(a.ID), previous)

	retire()
	session, release, err := f.service.Core(f.ctx, a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err = session.Steer(f.ctx, core.Input{ID: "pending", Message: core.User("continue")}); err != nil {
		t.Fatal(err)
	}
	if err = f.service.Continue(f.ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	f.idle(t, a.ID)
	if get(a.ID).HistoryOnly {
		t.Fatal("Continue did not reveal the session")
	}

	// Neither an incoming automation nor creating an automatic session should
	// disrupt the ranking of the last interactive session.
	active := get(a.ID)
	if _, err = f.service.createSession(f.ctx, a.AgentID, "automated", domain.ID("scheduled"), "schedule", true, false, "", "", "job"); err != nil {
		t.Fatal(err)
	}
	if again := submit(a.ID); again.OwnerActivityAt != active.OwnerActivityAt {
		t.Fatal("new schedule evicted Owner rank")
	}
}
