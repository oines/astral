package harness

import (
	"context"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func TestCompactionPromptFollowsCurrentIMBinding(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		return textReply("confirmed context")
	})
	// Several large-history compactions share this deadline. Leave enough room
	// for macOS CI under the race detector without reducing coverage or history.
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Minute)
	t.Cleanup(cancel)
	f.ctx = ctx
	compactExisting := func(id string) string {
		t.Helper()
		if err := f.service.Compact(f.ctx, id, ""); err != nil {
			t.Fatal(err)
		}
		session, releaseCore, err := f.service.Core(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		defer releaseCore()
		page, err := session.Attempts().Scan(f.ctx, core.AttemptQuery{Purpose: "compaction", Reverse: true, Limit: 1, MaxBytes: 8 << 20})
		if err != nil || len(page.Attempts) != 1 {
			t.Fatalf("missing actual compaction request: %v", err)
		}
		request, err := session.Attempts().Request(f.ctx, page.Attempts[0].ID)
		if err != nil {
			t.Fatal(err)
		}
		return request.SystemPrompt
	}
	compactPrompt := func(id string) string {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: domain.ID("input"), Text: strings.Repeat("conversation context ", 5000)}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
		return compactExisting(id)
	}
	setBindings := func(bindings map[string]string) {
		t.Helper()
		ids := make([]string, 0, len(bindings))
		for id := range bindings {
			ids = append(ids, id)
		}
		for _, binding := range bindings {
			if binding != "" {
				promptFixtureChat(t, f, "conversation-"+binding)
			}
		}
		// Keep the message-tool definition identical across binding states so
		// changing the compaction prompt alone must refresh an open runtime.
		if err := f.service.WithStoppedSessions(f.ctx, ids, func() error {
			return f.store.Update(f.ctx, func(tx *persistence.Tx) error {
				for id, binding := range bindings {
					var record domain.Session
					if err := tx.Get(f.ctx, "sessions", id, &record); err != nil {
						return err
					}
					record.BindingID, record.ConversationID = binding, ""
					if binding != "" {
						record.ConversationID = "conversation-" + binding
					}
					if err := tx.Save(f.ctx, "sessions", &record.Meta, &record); err != nil {
						return err
					}
				}
				return nil
			})
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(label, id, want string) {
		t.Helper()
		if got := compactPrompt(id); got != want {
			t.Fatalf("%s: compaction did not use the current binding's prompt", label)
		}
	}

	defaultPrompt := compactPrompt(f.session.ID)
	if defaultPrompt == "" || defaultPrompt == imCompactionPrompt {
		t.Fatal("unbound Session did not inherit the Core default")
	}
	setBindings(map[string]string{f.session.ID: "first"})
	check("binding an open Session", f.session.ID, imCompactionPrompt)
	root, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, inherit := range []bool{false, true} {
		delegate := subagentTestSpawn(t, f, root, domain.ID("execution"), strings.Repeat("Review the delegated task. ", 4000), inherit)
		finished := subagentTestFinished(t, f, delegate.SessionID)
		// A completed child wakes its parent asynchronously. Drain that turn
		// before restart can replay it alongside the next manual compaction.
		subagentRecoveryReceipt(t, f, root.id, "subagent_run_end_"+delegate.SessionID+"_"+finished.LastRun.ID)
		f.idle(t, root.id)
		if got := compactExisting(delegate.SessionID); got != defaultPrompt {
			t.Fatalf("subagent of an IM session did not use the Core prompt (inherit=%t)", inherit)
		}
	}
	f.restart(t)
	check("reopening a bound Session", f.session.ID, imCompactionPrompt)

	parent, releaseCore2, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore2()
	child, err := f.service.Fork(f.ctx, f.session.ID, parent.Head(), "unbound copy", domain.ID("session"))
	if err != nil {
		t.Fatal(err)
	}
	check("unbound fork of an IM Session", child.ID, defaultPrompt)
	setBindings(map[string]string{f.session.ID: "", child.ID: "replacement"})
	check("previous Session after rebinding", f.session.ID, defaultPrompt)
	check("replacement bound Session", child.ID, imCompactionPrompt)
	setBindings(map[string]string{child.ID: ""})
	check("unbinding an open Session", child.ID, defaultPrompt)
}
