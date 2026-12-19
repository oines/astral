package harness

import (
	"context"
	"testing"

	core "github.com/oines/astral-core"
)

func TestHostToolSessionExplicitActivation(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		return fallbackCompactText("ok")
	})
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.bindToolSession("other") != nil {
		t.Fatal("tool can reach parent runtime from a fork")
	}
	view := r.bindToolSession(f.session.ID)
	if _, err := view.InjectContext(f.ctx, core.Input{ID: "fact", Contexts: []core.Message{core.User("a fact")}}); err != nil {
		t.Fatal(err)
	}
	if _, err := view.FollowUp(f.ctx, core.Input{ID: "queued", Message: core.User("second")}); err != nil {
		t.Fatal(err)
	}
	if _, err := view.Steer(f.ctx, core.Input{ID: "first", Message: core.User("first")}); err != nil {
		t.Fatal(err)
	}
	if snapshot, err := r.snapshot(); err != nil || snapshot.Running || f.count() != 0 {
		t.Fatalf("unexpected activation: running=%v requests=%d err=%v", snapshot.Running, f.count(), err)
	}
	run, err := view.Continue(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run.Wait(f.ctx); err != nil {
		t.Fatal(err)
	}
	if f.count() != 2 {
		t.Fatalf("got %d requests, want steer then follow-up", f.count())
	}
}
