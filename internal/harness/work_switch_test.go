package harness

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/workgraph"
)

func setBotGraph(t *testing.T, f *fixture, enabled bool) {
	t.Helper()
	var bot domain.Agent
	if err := f.store.Get(f.ctx, "agents", f.agent.ID, &bot); err != nil {
		t.Fatal(err)
	}
	bot.WorkGraphDisabled = !enabled
	if err := f.service.UpdateAgent(f.ctx, &bot); err != nil {
		t.Fatal(err)
	}
}

func checkWorkPrefix(t *testing.T, req core.Request, enabled bool) {
	t.Helper()
	if strings.Count(req.SystemPrompt, userExperience) != 1 || strings.Contains(req.SystemPrompt, workInstructions) != enabled {
		t.Fatalf("wrong prompt, enabled=%t", enabled)
	}
	if slices.ContainsFunc(req.Tools, func(d core.ToolDefinition) bool { return d.Name == "work" }) != enabled {
		t.Fatalf("wrong work tool presence, enabled=%t", enabled)
	}
	for _, d := range req.Tools {
		if d.Name != "agent_control" && d.Name != "spawn_agent" {
			continue
		}
		for _, key := range []string{`"work_title"`, `"refs"`} {
			if strings.Contains(string(d.Parameters), key) != enabled {
				t.Errorf("unexpected %s in %s (enabled=%v)", key, d.Name, enabled)
			}
		}
	}
}

func TestWorkGraphBotSwitchCachedSessions(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Done.") })
	original := graphFixtureNode(t, f, f.session.ID, "Original topic")
	parent := subagentTestSeed(t, f)
	checkWorkPrefix(t, subagentTestRequest(t, f, parent.id), true)
	child := subagentTestSpawn(t, f, parent, "spawned", "Check this.", false)
	state := subagentTestFinished(t, f, child.SessionID)
	subagentWorkerCheckpoint(t, f, child.SessionID, state)
	f.idle(t, parent.id)
	for _, enabled := range []bool{false, true} {
		setBotGraph(t, f, enabled)
		if f.service.WorkGraphAvailable(parent.id) != enabled || f.service.WorkGraphAvailable(child.SessionID) != enabled {
			t.Fatal("stale runtime permission")
		}
		if _, err := f.service.Submit(f.ctx, parent.id, InputRequest{ID: domain.ID("user"), Text: "Continue."}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, parent.id)
		req := subagentTestRequest(t, f, parent.id)
		checkWorkPrefix(t, req, enabled)
		last := req.Messages[len(req.Messages)-1]
		if strings.Contains(last.Content[0].Text, "work_anchor") != enabled {
			t.Errorf("unexpected input metadata %+v", last)
		}
		if !enabled {
			if _, err := f.service.Submit(f.ctx, parent.id, InputRequest{ID: "denied", Text: "check", WorkRefs: []string{original}}); err == nil {
				t.Fatal("accepted hidden reference")
			}
		}
		if _, err := f.service.controlSubagent(f.ctx, parent.id, domain.ID("exec"), AgentControlInput{AgentID: child.SessionID, Input: "Check again."}); err != nil {
			t.Fatal(err)
		}
		eventually(t, f.ctx, func() bool {
			current, err := f.coreStore.LoadState(f.ctx, child.SessionID)
			return err == nil && current.LastRun != nil && current.LastRun.ID != state.LastRun.ID && current.LastRun.Status == "completed"
		})
		state = subagentTestFinished(t, f, child.SessionID)
		subagentWorkerCheckpoint(t, f, child.SessionID, state)
		f.idle(t, parent.id)
		childReq := subagentTestRequest(t, f, child.SessionID)
		checkWorkPrefix(t, childReq, enabled)
		if childReq.SystemPrompt != req.SystemPrompt {
			t.Error("parent and child prefixes differ")
		}
	}
	page, err := f.service.WorkGraph.Owner(f.ctx, f.agent.ID, workgraph.View{})
	if err != nil || len(page.Nodes) != 1 || page.Nodes[0].ID != original {
		t.Fatalf("lost original work: %+v %v", page, err)
	}
}

func TestWorkGraphBotOffLeavesNoReferencesInNewRequests(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Done.") })
	savePersona(t, f, "Answer in Chinese.")
	graphFixtureNode(t, f, f.session.ID, "Hidden topic")
	setBotGraph(t, f, false)
	other := f.agent
	other.Meta = domain.Meta{}
	if err := f.service.CreateAgent(f.ctx, &other); err != nil {
		t.Fatal(err)
	}
	otherSession, err := f.service.CreateSession(f.ctx, other.ID, "Second")
	if err != nil {
		t.Fatal(err)
	}
	if !f.service.WorkGraphAvailable(otherSession.ID) {
		t.Fatal("another Bot lost its default")
	}
	fresh, err := f.service.CreateSession(f.ctx, f.agent.ID, "Fresh")
	if err != nil {
		t.Fatal(err)
	}
	f.session = fresh
	root := subagentTestSeed(t, f)
	child := subagentTestSpawn(t, f, root, "off", "Check the change.", false)
	state := subagentTestFinished(t, f, child.SessionID)
	subagentWorkerCheckpoint(t, f, child.SessionID, state)
	f.idle(t, root.id)
	for _, id := range []string{root.id, child.SessionID} {
		req := subagentTestRequest(t, f, id)
		checkWorkPrefix(t, req, false)
		if !strings.HasSuffix(req.SystemPrompt, "Answer in Chinese.") {
			t.Fatal("lost Persona")
		}
		raw := string(encode(req))
		for _, key := range []string{"work title", "work graph", "work_graph", "work_title", "work_anchor", "work_refs", "work_id", "hidden topic", "work-anchors"} {
			if strings.Contains(strings.ToLower(raw), key) {
				t.Errorf("disabled request contains %q", key)
			}
		}
		if cursor, err := f.store.WorkScan(f.ctx, id); err != nil || cursor != "" {
			t.Fatalf("unexpected background index %s %v", cursor, err)
		}
	}
}

func TestWorkGraphBotResumesWithOverviewAfterRestart(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Done.") })
	origin, err := f.service.CreateSession(f.ctx, f.agent.ID, "Research")
	if err != nil {
		t.Fatal(err)
	}
	graphFixtureNode(t, f, origin.ID, "Ongoing research")
	setBotGraph(t, f, false)
	f.restart(t)
	if f.service.WorkGraphAvailable(f.session.ID) {
		t.Fatal("cold disabled session exposed work")
	}
	root := subagentTestSeed(t, f)
	off := subagentTestRequest(t, f, root.id)
	checkWorkPrefix(t, off, false)
	if len(graphMessages(off.Messages)) != 0 {
		t.Fatal("projection while disabled")
	}
	setBotGraph(t, f, true)
	if _, err := f.service.Submit(f.ctx, root.id, InputRequest{ID: "resume", Text: "Continue."}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, root.id)
	req := subagentTestRequest(t, f, root.id)
	checkWorkPrefix(t, req, true)
	blocks := graphMessages(req.Messages)
	if len(blocks) != 1 || !strings.HasPrefix(blocks[0], "<work_graph>") || !strings.Contains(blocks[0], "Ongoing research") {
		t.Fatalf("expected one fresh overview: %v", blocks)
	}
	if err := f.service.SyncWorkSources(f.ctx, root.id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.WorkSource(f.ctx, f.agent.ID, workgraph.AnchorID("u", root.id, "root-seed")); !domain.IsMissing(err) {
		t.Fatalf("backfilled disabled user input: %v", err)
	}
}

func TestWorkGraphBotDisableDuringRun(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	defer once.Do(func() { close(release) })
	f := newFixture(t, 0, func(ctx context.Context, n int, _ map[string]any) any {
		if n == 1 {
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return toolReply("late", "work", map[string]any{"op": "add", "title": "Should not persist"})
		}
		return textReply("Done.")
	})
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "start", Text: "First"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	setBotGraph(t, f, false)
	once.Do(func() { close(release) })
	f.idle(t, f.session.ID)
	if head, err := f.service.WorkGraph.Head(f.ctx, f.agent.ID); err != nil || head != 0 {
		t.Fatalf("accepted late mutation %d %v", head, err)
	}
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "next", Text: "Second"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	checkWorkPrefix(t, subagentTestRequest(t, f, f.session.ID), false)
}
