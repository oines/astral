package harness

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

func TestRunProgressFollowsCommittedAssistantOutputs(t *testing.T) {
	start := time.Now()
	current := nextRunProgress(nil, []core.Entry{{Run: &core.RunRecord{ID: "run", Status: "started"}, Time: start}}, 1)
	accept := func(version uint64, run string, usage core.Usage) {
		current = nextRunProgress(current, []core.Entry{{
			RunID: run, Kind: core.EntryMessage, Generation: &core.GenerationRecord{}, Usage: usage,
			Message: &core.Message{Role: core.RoleAssistant, Content: []core.Content{
				{Type: "reasoning", Text: "分析"}, {Type: "text", Text: "done"},
				{Type: "tool_call", ToolCall: &core.ToolCall{Arguments: []byte(`{"q":1}`)}},
			}},
		}}, version)
	}
	// A replay and a report from a different Run must not affect this total.
	accept(2, "run", core.Usage{Available: true, OutputTokens: 5, InputTokens: 1234})
	first := current
	accept(2, "run", core.Usage{Available: true, OutputTokens: 5})
	accept(3, "another", core.Usage{Available: true, OutputTokens: 6})
	accept(4, "run", core.Usage{Available: true, InputMissing: true})
	if current.OutputTokens != 5 || current.Estimated || current.StartedAt != start {
		t.Fatalf("reported zero was not preserved: %+v", current)
	}
	accept(5, "run", core.Usage{Available: true, OutputMissing: true})
	accept(6, "run", core.Usage{})
	accept(7, "run", core.Usage{Available: true, OutputTokens: 4})
	if current.OutputTokens != 19 || !current.Estimated || first.OutputTokens != 5 || first.Estimated {
		t.Fatalf("incorrect cumulative estimate or mutated snapshot: %+v %+v", first, current)
	}
	current = nextRunProgress(current, []core.Entry{{Run: &core.RunRecord{ID: "run", Status: "completed"}}}, 8)
	if current != nil {
		t.Fatal("a completed run left progress behind")
	}
}

type progressLookupStore struct {
	core.Store
	receipt core.Receipt
	err     error
}

func (s *progressLookupStore) LookupCommit(context.Context, string, string) (core.Receipt, error) {
	return s.receipt, s.err
}

func TestRunProgressNeedsMatchingConfirmation(t *testing.T) {
	valid := core.Receipt{CommitID: "start", Version: 3, CurrentVersion: 3}
	start := core.Commit{ID: valid.CommitID, ExpectedVersion: 2, Entries: []core.Entry{
		{Run: &core.RunRecord{ID: "run", Status: "started"}, Time: time.Now()},
	}}
	backend := &progressLookupStore{receipt: valid}
	r := &runtime{id: "root", service: &Service{}}
	s := &subagentWakeStore{runtime: r, Store: backend}
	lost := errors.New("response lost")
	s.trackRunProgress(start, core.Receipt{}, lost)
	for _, tc := range []struct{ session, commit string }{{"child", "start"}, {"root", "other"}} {
		_, _ = s.LookupCommit(t.Context(), tc.session, tc.commit)
		if r.runProgress.Load() != nil {
			t.Fatal("unrelated lookup acknowledged the pending commit")
		}
	}
	_, _ = s.LookupCommit(t.Context(), r.id, start.ID)
	if current := r.runProgress.Load(); current == nil || current.version != valid.Version {
		t.Fatal("the matching confirmation was lost")
	}
	stop := core.Commit{ID: "stop", ExpectedVersion: 3, Entries: []core.Entry{
		{Run: &core.RunRecord{ID: "run", Status: "completed"}},
	}}
	s.trackRunProgress(stop, core.Receipt{}, lost)
	backend.receipt = core.Receipt{CommitID: stop.ID, Version: 4, CurrentVersion: 4}
	_, _ = s.LookupCommit(t.Context(), r.id, stop.ID)
	if r.runProgress.Load() != nil {
		t.Fatal("confirmed terminal commit left progress behind")
	}
	backend.receipt = valid
	_, _ = s.LookupCommit(t.Context(), r.id, start.ID)
	if r.runProgress.Load() != nil {
		t.Fatal("a replay revived a completed run")
	}
	for _, tc := range []struct {
		receipt core.Receipt
		err     error
	}{
		{valid, core.ErrNotFound},
		{core.Receipt{CommitID: "wrong", Version: 3, CurrentVersion: 3}, nil},
		{core.Receipt{CommitID: start.ID, Version: 2, CurrentVersion: 2}, nil},
		{core.Receipt{CommitID: start.ID, Version: 3, CurrentVersion: 4}, nil},
	} {
		s.trackRunProgress(start, core.Receipt{}, lost)
		backend.receipt, backend.err = tc.receipt, tc.err
		_, _ = s.LookupCommit(t.Context(), r.id, start.ID)
		if r.runProgress.Load() != nil || s.pending.Load() != nil {
			t.Fatalf("bad receipt retained or published: %+v %v", tc.receipt, tc.err)
		}
	}
}

// Simulate an ambiguous SQLite commit. The write is durable, but Core has to
// check its receipt before continuing the same run.
type progressReceiptFault struct {
	core.Store
	stage     string
	lost      atomic.Bool
	confirmed atomic.Bool
}

func (s *progressReceiptFault) Commit(ctx context.Context, id string, c core.Commit) (core.Receipt, error) {
	receipt, err := s.Store.Commit(ctx, id, c)
	if err == nil {
		for i := range c.Entries {
			e := &c.Entries[i]
			start := s.stage == "start" && e.Run != nil && e.Run.Status == "started"
			output := s.stage == "assistant" && e.Generation != nil && e.Message != nil && e.Message.Role == core.RoleAssistant
			if (start || output) && s.lost.CompareAndSwap(false, true) {
				return core.Receipt{}, errors.New("fixture: lost commit acknowledgement")
			}
		}
	}
	return receipt, err
}

func (s *progressReceiptFault) LookupCommit(ctx context.Context, id, key string) (core.Receipt, error) {
	receipt, err := s.Store.LookupCommit(ctx, id, key)
	if err == nil && s.lost.Load() {
		s.confirmed.Store(true)
	}
	return receipt, err
}

func TestRunProgressViewDuringSecondModelRequest(t *testing.T) {
	for _, stage := range []string{"normal", "start", "assistant"} {
		t.Run(stage, func(t *testing.T) { testRunProgressDuringSecondRequest(t, stage) })
	}
}

func testRunProgressDuringSecondRequest(t *testing.T, stage string) {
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
	var fault *progressReceiptFault
	if stage != "normal" {
		if err := f.service.Close(f.ctx); err != nil {
			t.Fatal(err)
		}
		fault = &progressReceiptFault{Store: f.coreStore, stage: stage}
		f.service = New(f.store, fault, f.service.Models, f.hub)
	}
	if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: "one", Text: "list agents"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	if fault != nil && !fault.confirmed.Load() {
		t.Fatal("expected Core to confirm the lost receipt")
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
	unblock()
	subagentTestFinished(t, f, child.SessionID)
}
