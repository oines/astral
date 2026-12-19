package harness

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/persistence"
)

func TestBoundWebInputsRespectRequestedMode(t *testing.T) {
	for _, test := range []struct {
		name string
		mode string
		kind core.InputKind
	}{
		{name: "default", kind: core.InputFollowUp},
		{name: "follow_up", mode: "follow_up", kind: core.InputFollowUp},
		{name: "steer", mode: "steer", kind: core.InputSteer},
	} {
		t.Run(test.name, func(t *testing.T) {
			entered, release := make(chan struct{}), make(chan struct{})
			f := newFixture(t, 0, func(ctx context.Context, n int, request map[string]any) any {
				if n == 1 {
					close(entered)
					select {
					case <-release:
					case <-ctx.Done():
						return nil
					}
				} else {
					wire := string(encode(request["messages"]))
					if strings.Count(wire, "Independent Web task (edited)") != 1 || strings.Count(wire, "This message comes from Astral Web.") != 2 {
						t.Error("the queued Web prompt or one of the two Web reminders was omitted or duplicated")
					}
				}
				return textReply("Finished.")
			})
			bindPromptFixture(t, f, promptFixtureChat(t, f, "bound-chat"))
			if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "active", Text: "Initial work"}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-entered:
			case <-f.ctx.Done():
				t.Fatal(f.ctx.Err())
			}
			input := InputRequest{ID: "web-next", Text: "Independent Web task", Mode: test.mode}
			first, err := f.service.Submit(f.ctx, f.session.ID, input)
			if err != nil {
				t.Fatal(err)
			}
			session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
			if err != nil {
				t.Fatal(err)
			}
			defer releaseCore()
			receipt, err := session.LookupInput(f.ctx, input.ID)
			if err != nil || receipt.Kind != test.kind || receipt.State != core.InputPending {
				t.Fatalf("bound Web input changed mode or applied early: %+v, %v", receipt, err)
			}
			if session.State().PendingInputs[test.kind] != 1 || receipt.Message == nil || receipt.Message.ContextKind != "" || len(receipt.Contexts) != 0 {
				t.Fatalf("Web input acquired an IM observation or wrong queue: %+v", receipt)
			}
			retry, err := f.service.Submit(f.ctx, f.session.ID, input)
			if err != nil || retry.InputID != first.InputID || session.State().PendingInputs[test.kind] != 1 {
				t.Fatalf("retry duplicated the pending Web input: %+v, %v", retry, err)
			}
			edited := input.Text + " (edited)"
			if err = f.service.UpdatePending(f.ctx, f.session.ID, input.ID, PendingEdit{Text: &edited}); err != nil {
				t.Fatal(err)
			}
			updated, err := session.LookupInput(f.ctx, input.ID)
			if err != nil {
				t.Fatal(err)
			}
			for _, item := range []core.InputReceipt{receipt, updated} {
				body := item.Message.Content[0].Text
				if !strings.HasSuffix(body, "</message>\n"+messages.WebReplyReminder) || strings.Count(body, messages.WebReplyReminder) != 1 {
					t.Fatalf("expected one Web reminder after the escaped body: %s", body)
				}
			}
			var meta messages.Metadata
			if json.Unmarshal(updated.Message.Metadata, &meta) != nil || meta.DisplayText != edited || meta.Source != "web" {
				t.Fatalf("Web reminder leaked into the displayed or indexed text: %s", updated.Message.Metadata)
			}
			close(release)
			f.idle(t, f.session.ID)
			if f.count() != 2 {
				t.Fatalf("Web input did not drive exactly one subsequent request: %d", f.count())
			}
		})
	}
}

func TestWebReplyReminderExcludesUnboundAndNonWebInputs(t *testing.T) {
	for _, source := range []string{"unbound", "acp", "bot-api"} {
		t.Run(source, func(t *testing.T) {
			f := newFixture(t, 0, func(_ context.Context, _ int, request map[string]any) any {
				if strings.Contains(string(encode(request["messages"])), "This message comes from Astral Web.") {
					t.Error("unexpected Web reply instruction")
				}
				return textReply("Done.")
			})
			if source != "unbound" {
				imReplyBind(t, f)
			}
			input := InputRequest{ID: "other", Text: "Hello"}
			ctx := f.ctx
			if source == "bot-api" {
				ctx = persistence.WithSessionScope(ctx, f.agent.ID, "")
			}
			var err error
			if source == "acp" {
				_, err = f.service.SubmitACP(ctx, f.session.ID, input, "test-client")
			} else {
				_, err = f.service.Submit(ctx, f.session.ID, input)
			}
			if err != nil {
				t.Fatal(err)
			}
			f.idle(t, f.session.ID)
			if f.count() != 1 {
				t.Fatalf("expected one request, got %d", f.count())
			}
		})
	}
}
