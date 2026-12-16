package harness

import (
	"context"
	"errors"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
)

func TestPendingViewKeepsOwnerInputsAndHidesInternalDriversAcrossRestart(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Unexpected run.") })
	id, now := f.session.ID, time.Now()
	session, release, err := f.service.Core(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	child := core.User("Review the subagent's result.")
	child.ContextKind = subagentUpdateKind
	child.Metadata = encode(map[string]string{"source": "subagent", "child_session_id": "child"})
	for _, input := range []core.Input{
		{ID: "child", Message: child},
		{ID: "web", Message: messages.Web("web", "  ", "Owner", now, []domain.FileRef{{DisplayName: "brief.txt", MediaType: "text/plain"}})},
		{ID: "event", Message: messages.ExternalTrigger("event", "batch")},
		{ID: "unknown", Message: core.User("Unknown internal driver.")},
		{ID: "blank", Message: messages.Web("blank", "  ", "Owner", now, nil)},
	} {
		if _, err := session.Steer(f.ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	for _, input := range []core.Input{
		{ID: "scheduled", Message: messages.Scheduled("scheduled", "This task has display text.", messages.ScheduleMetadata{ID: "plan"}, now, false)},
		{ID: "acp", Message: messages.ACP("acp", "From editor", "Owner", "Editor", now, nil)},
	} {
		if _, err := session.FollowUp(f.ctx, input); err != nil {
			t.Fatal(err)
		}
	}
	release()
	check := func() {
		t.Helper()
		view, err := f.service.View(f.ctx, id)
		if err != nil || !view.CanContinue || len(view.Pending) != 2 ||
			view.Pending[0].ID != "web" || view.Pending[0].Kind != "steer" || len(view.Pending[0].Metadata.Files) != 1 ||
			view.Pending[1].ID != "acp" || view.Pending[1].Kind != "follow_up" || view.Pending[1].Metadata.DisplayText != "From editor" {
			t.Fatalf("unexpected Composer queue: %+v, can continue=%v err=%v", view.Pending, view.CanContinue, err)
		}
	}
	check()
	f.restart(t)
	check()
	for _, key := range []string{"child", "scheduled", "unknown", "blank", "event"} {
		if receipt, err := f.coreStore.LookupInput(f.ctx, id, key); err != nil || receipt.State != core.InputPending {
			t.Fatalf("internal driver %q was not preserved: %v %v", key, receipt.State, err)
		}
	}
}

func TestPendingActionsProtectInternalDriversAndClearAtomically(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Unexpected run.") })
	id := f.session.ID
	session, release, err := f.service.Core(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if _, err := session.Steer(f.ctx, core.Input{ID: "wake", Message: messages.ExternalTrigger("wake", "batch")}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.FollowUp(f.ctx, core.Input{ID: "web", Message: messages.Web("web", "Next", "Owner", time.Now(), nil)}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Steer(f.ctx, core.Input{ID: "steer", Message: messages.Web("steer", "Now", "Owner", time.Now(), nil)}); err != nil {
		t.Fatal(err)
	}
	text := "Edited"
	for op, err := range map[string]error{
		"delete": f.service.RemovePending(f.ctx, id, "wake"),
		"edit":   f.service.UpdatePending(f.ctx, id, "wake", PendingEdit{Text: &text}),
		"mode":   f.service.UpdatePending(f.ctx, id, "wake", PendingEdit{Mode: "follow_up"}),
		"move":   f.service.MovePending(f.ctx, id, "wake", "web"),
		"target": f.service.MovePending(f.ctx, id, "web", "wake"),
	} {
		if !errors.Is(err, core.ErrNotFound) {
			t.Errorf("%s affected internal driver: %v", op, err)
		}
	}
	var conflict *domain.Error
	if err := f.service.ClearPending(f.ctx, id, "all"); !errors.As(err, &conflict) || conflict.Status != 409 {
		t.Fatalf("expected mixed-kind conflict, got %v", err)
	}
	if queued, err := session.PeekQueuedInputs(f.ctx); err != nil || len(queued) != 3 || queued[0].ID != "wake" || queued[1].ID != "web" || queued[2].ID != "steer" {
		t.Fatalf("mixed queue changed: %+v %v", queued, err)
	}
	if err := f.service.RemovePending(f.ctx, id, "steer"); err != nil {
		t.Fatal(err)
	}
	if err := f.service.ClearPending(f.ctx, id, "all"); err != nil {
		t.Fatal(err)
	}
	if queued, err := session.PeekQueuedInputs(f.ctx); err != nil || len(queued) != 1 || queued[0].ID != "wake" {
		t.Fatalf("clear removed the wrong items: %+v %v", queued, err)
	}
	if view, err := f.service.View(f.ctx, id); err != nil || !view.CanContinue || len(view.Pending) != 0 || f.count() != 0 {
		t.Fatalf("pending internal driver changed continuation or activated model: %+v %v", view, err)
	}
}
