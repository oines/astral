package harness

import (
	"context"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

func TestRunProgressFollowsCommittedAssistantOutputs(t *testing.T) {
	var r runtime
	start := time.Now()
	r.recordRunProgress([]core.Entry{{Run: &core.RunRecord{ID: "run", Status: "started"}, Time: start}}, 1)
	accept := func(version uint64, run string, usage core.Usage) {
		r.recordRunProgress([]core.Entry{{
			RunID: run, Kind: core.EntryMessage, Generation: &core.GenerationRecord{}, Usage: usage,
			Message: &core.Message{Role: core.RoleAssistant, Content: []core.Content{
				{Type: "reasoning", Text: "分析"}, {Type: "text", Text: "done"},
				{Type: "tool_call", ToolCall: &core.ToolCall{Arguments: []byte(`{"q":1}`)}},
			}},
		}}, version)
	}
	// A replay and a report from a different Run must not affect this total.
	accept(2, "run", core.Usage{Available: true, OutputTokens: 5, InputTokens: 1234})
	first := r.runProgress.Load()
	accept(2, "run", core.Usage{Available: true, OutputTokens: 5})
	accept(3, "another", core.Usage{Available: true, OutputTokens: 6})
	accept(4, "run", core.Usage{Available: true, InputMissing: true})
	if current := r.runProgress.Load(); current.OutputTokens != 5 || current.Estimated || current.StartedAt != start {
		t.Fatalf("reported zero was not preserved: %+v", current)
	}
	accept(5, "run", core.Usage{Available: true, OutputMissing: true})
	accept(6, "run", core.Usage{})
	accept(7, "run", core.Usage{Available: true, OutputTokens: 4})
	if current := r.runProgress.Load(); current.OutputTokens != 19 || !current.Estimated || first.OutputTokens != 5 || first.Estimated {
		t.Fatalf("incorrect cumulative estimate or mutated snapshot: %+v %+v", first, current)
	}
	r.recordRunProgress([]core.Entry{{Run: &core.RunRecord{ID: "run", Status: "completed"}}}, 8)
	if r.runProgress.Load() != nil {
		t.Fatal("a completed run left progress behind")
	}
}

func TestRunProgressViewDuringSecondModelRequest(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	f := newFixture(t, 0, func(ctx context.Context, n int, _ map[string]any) any {
		switch n {
		case 1:
			reply := toolReply("list", "agent_control", map[string]any{}).(map[string]any)
			reply["usage"] = map[string]any{"prompt_tokens": 1000, "completion_tokens": 27}
			return reply
		case 2:
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return textReply("done")
	})
	t.Cleanup(unblock)
	id := f.session.ID
	if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: "one", Text: "list agents"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	for range 2 {
		view, err := f.service.View(f.ctx, id)
		if err != nil || view.RunProgress == nil || view.RunProgress.StartedAt.IsZero() || view.RunProgress.OutputTokens != 27 || view.RunProgress.Estimated {
			t.Fatalf("active run lost reported usage: %+v %v", view.RunProgress, err)
		}
	}
	unblock()
	if f.idle(t, id).RunProgress != nil {
		t.Fatal("an idle session still shows running totals")
	}
}

func TestRunProgressNotPublishedForChildSession(t *testing.T) {
	ready, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	f := newFixture(t, 0, func(ctx context.Context, n int, _ map[string]any) any {
		if n == 2 {
			close(ready)
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return textReply("done")
	})
	t.Cleanup(unblock)
	root := subagentTestSeed(t, f)
	child := subagentTestSpawn(t, f, root, "progress-child", "Check details.", true)
	select {
	case <-ready:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	view, err := f.service.View(f.ctx, child.SessionID)
	if err != nil || view.RunID == "" || view.RunProgress != nil {
		t.Fatalf("unexpected child run progress: %s %+v %v", view.RunID, view.RunProgress, err)
	}
	r, err := f.service.open(f.ctx, child.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if p := r.runProgress.Load(); p == nil || p.runID != view.RunID {
		t.Fatal("child context collection cannot read the active Run ID without copying tool payloads")
	}
	unblock()
	subagentTestFinished(t, f, child.SessionID)
}
