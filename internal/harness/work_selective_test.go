package harness

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestWorkGraphSelectiveDelegationCanCiteOrdinaryReportLater(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("A self-contained check.") })
	parent := subagentTestSeed(t, f)
	args := SpawnAgentInput{Name: "一次性检查", Task: "Verify the field."}
	inv := core.Invocation{SessionID: parent.id, ExecutionID: "ordinary"}
	ambiguous := args
	ambiguous.Refs = []string{"w_1"}
	if _, err := f.service.spawnSubagent(f.ctx, parent, inv, ambiguous); err == nil || !strings.Contains(err.Error(), "work_title") {
		t.Fatalf("accepted refs without a title: %v", err)
	}
	// The failed validation above must leave both the delegation and its ID free.
	child, err := f.service.spawnSubagent(f.ctx, parent, inv, args)
	if err != nil || child.WorkID != "" || child.WorkTitle != "" {
		t.Fatalf("unexpected registration: %+v %v", child, err)
	}
	state := subagentTestFinished(t, f, child.SessionID)
	subagentWorkerCheckpoint(t, f, child.SessionID, state)
	f.idle(t, parent.id)
	retry, err := f.service.spawnSubagent(f.ctx, parent, inv, args)
	if err != nil || retry.SessionID != child.SessionID || retry.WorkID != "" {
		t.Fatalf("ordinary retry: %+v %v", retry, err)
	}
	args.WorkTitle = "changed retry"
	if _, err := f.service.spawnSubagent(f.ctx, parent, inv, args); err == nil {
		t.Fatal("changed delegation replayed")
	}
	req := subagentTestRequest(t, f, child.SessionID)
	if !slices.ContainsFunc(req.Messages, func(m core.Message) bool {
		return m.ContextKind == "astral.subagent_instruction" && m.Content[0].Text == args.Task && !strings.Contains(string(m.Metadata), "work_id")
	}) || len(graphMessages(req.Messages)) != 0 {
		t.Fatal("ordinary instruction received a graph entry or synthetic ID")
	}
	if head, err := f.service.WorkGraph.Head(f.ctx, f.agent.ID); err != nil || head != 0 {
		t.Fatalf("graph changed for an ordinary assignment: %d %v", head, err)
	}
	var report domain.WorkSource
	ctx, cancel := context.WithTimeout(f.ctx, 6*time.Second)
	defer cancel()
	eventually(t, ctx, func() bool {
		srcs, err := f.store.WorkSources(ctx, f.agent.ID, domain.WorkQuery{SessionID: parent.id, Limit: 8})
		if err != nil {
			return false
		}
		for _, src := range srcs {
			if src.Kind == "report" && src.ChildSessionID == child.SessionID {
				report = src
				return true
			}
		}
		return false
	})
	if report.WorkID != "" || !strings.HasPrefix(report.ID, "r_") {
		t.Fatalf("unexpected source: %+v", report)
	}
	// The anchor is usable without a prior work item, including after restart
	// from a different authorized session.
	f.restart(t)
	other, err := f.service.CreateSession(f.ctx, f.agent.ID, "Another conversation")
	if err != nil {
		t.Fatal(err)
	}
	found, err := f.service.WorkGraph.Resolve(f.ctx, f.agent.ID, other.ID, report.ID)
	if err != nil || found.EntryID != report.EntryID {
		t.Fatalf("lost independent anchor: %+v %v", found, err)
	}
	if id := graphFixtureNode(t, f, other.ID, "A lasting finding", report.ID); id != "w_1" {
		t.Fatalf("transient work consumed the first ID: %q", id)
	}
}

func TestWorkGraphReplaysLegacyUntitledDelegation(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Legacy assignment.") })
	parent := subagentTestSeed(t, f)
	goal := graphFixtureNode(t, f, parent.id, "Shared goal")
	inv := core.Invocation{SessionID: parent.id, ExecutionID: "old-spawn"}
	input := SpawnAgentInput{Name: "旧任务", Task: "Check.", WorkTitle: "旧任务", Refs: []string{goal}}
	child, err := f.service.spawnSubagent(f.ctx, parent, inv, input)
	if err != nil || child.WorkID == "" {
		t.Fatalf("legacy seed: %+v %v", child, err)
	}
	state := subagentTestFinished(t, f, child.SessionID)
	subagentWorkerCheckpoint(t, f, child.SessionID, state)
	f.idle(t, parent.id)
	// A v3 task without an explicit title used the agent name for the work
	// record, while the digest covered the caller's original untitled input.
	var previous subagentSettings
	if err := f.store.Get(f.ctx, "subagent_settings", child.SessionID, &previous); err != nil {
		t.Fatal(err)
	}
	input.WorkTitle = ""
	previous.SpawnDigest = digest(input)
	if err := f.store.Save(f.ctx, "subagent_settings", &previous.Meta, &previous); err != nil {
		t.Fatal(err)
	}
	replay, err := f.service.spawnSubagent(f.ctx, parent, inv, input)
	if err != nil || replay.WorkID != child.WorkID || replay.SessionID != child.SessionID {
		t.Fatalf("legacy receipt not retained: %+v %v", replay, err)
	}
}

func TestWorkGraphEditAndMarkdownKeepOriginalAnchor(t *testing.T) {
	f := newFixture(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		switch n {
		case 1:
			return toolReply("initial", "work", map[string]any{"op": "add", "title": "Check"})
		case 2:
			return toolReply("fix", "work", map[string]any{"op": "update", "id": "w_1", "title": "Recheck release labels", "if_version": 1})
		case 3:
			return toolReply("read", "work", map[string]any{"op": "get", "id": "w_1"})
		case 4:
			return toolReply("outline", "work", map[string]any{"op": "overview", "id": "w_1", "depth": 0})
		default:
			return textReply("Done.")
		}
	})
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "edit", Text: "Correct the title."}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	req := subagentTestRequest(t, f, f.session.ID)
	var readings int
	for _, m := range req.Messages {
		if m.Role == core.RoleTool && m.Name == "work" && strings.HasPrefix(m.Content[0].Text, "# [w_1] Recheck release labels") {
			readings++
		}
	}
	if readings != 2 {
		t.Fatalf("get/overview returned %d Markdown results", readings)
	}
	if err := f.service.SyncWorkSources(f.ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	ref, err := f.service.WorkGraph.Resolve(f.ctx, f.agent.ID, f.session.ID, "w_1")
	if err != nil || ref.CallID != "initial" {
		t.Fatalf("update replaced original anchor: %+v %v", ref, err)
	}
	var structured int
	for _, e := range subagentTestEntries(t, f, f.session.ID) {
		if e.Kind != core.EntryToolResult || e.Tool == nil || e.Tool.Result == nil {
			continue
		}
		switch e.Tool.Invocation.Call.ID {
		case "read", "outline":
			var result struct {
				Node  *domain.WorkNode  `json:"node"`
				Items []domain.WorkNode `json:"items"`
			}
			if err := json.Unmarshal(e.Tool.Result.Details, &result); err != nil {
				t.Fatal(err)
			}
			if result.Node != nil && result.Node.Version == 2 || len(result.Items) == 1 && result.Items[0].ID == "w_1" {
				structured++
			}
		}
	}
	if structured != 2 {
		t.Fatalf("lost structured receipt: %d", structured)
	}
}

func TestWorkGraphRoleMatchesSessionCapabilities(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("OK") })
	r := &runtime{service: f.service, id: f.session.ID}
	r.application.OmitSubagents = true
	messages, err := r.identityContext(f.ctx, core.ContextBoundary{SessionID: r.id})
	if err != nil || len(messages) != 1 {
		t.Fatalf("identity: %v %v", messages, err)
	}
	text := messages[0].Content[0].Text
	if !strings.Contains(text, "Verify the result") || strings.Contains(text, "work_title") || strings.Contains(text, "agent_control") {
		t.Fatalf("solo prompt: %s", text)
	}
	r.application.OmitWorkGraph = true
	r.application.OmitSubagents = false
	for _, parent := range []string{"", "root"} {
		_, coordination := r.coordination(parent)
		if strings.Contains(coordination, "work_title") || strings.Contains(coordination, "work_id") || !strings.Contains(coordination, "subagent") && parent == "" {
			t.Fatalf("disabled prompt: %s", coordination)
		}
	}
}
