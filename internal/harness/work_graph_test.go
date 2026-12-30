package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/workgraph"
)

func graphFixtureNode(t *testing.T, f *fixture, session, title string, refs ...string) string {
	t.Helper()
	exec := domain.ID("work_test")
	result, err := f.service.WorkGraph.Execute(f.ctx, f.agent.ID, session, exec, workgraph.Args{Op: "add", Title: &title, Refs: &refs})
	if err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(encode(result), &receipt); err != nil || receipt.ID == "" {
		t.Fatalf("missing work creation receipt: %+v %v", result, err)
	}
	return receipt.ID
}

func graphMessages(input []core.Message) []string {
	var texts []string
	for _, m := range input {
		if m.ContextKind == workContextKind {
			texts = append(texts, m.Content[0].Text)
		}
	}
	return texts
}

func TestWorkGraphToolImmediateEvidenceAndCrossSessionContinuation(t *testing.T) {
	var anchor string
	f := newFixture(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		if n == 1 {
			return toolReply("record-choice", "work", map[string]any{"op": "add", "title": "保留冲突副本", "refs": []string{anchor}})
		}
		return textReply("Ready.")
	})
	anchor = workgraph.AnchorID("u", f.session.ID, "request")
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "request", Text: "不要覆盖任何一端的内容"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	nodes, err := f.store.WorkNodes(f.ctx, f.agent.ID, domain.WorkQuery{Limit: 2})
	if err != nil || len(nodes) != 1 || nodes[0].ID != "w_1" || !slices.Equal(nodes[0].Refs, []string{anchor}) {
		t.Fatalf("work did not resolve the active input: %+v %v", nodes, err)
	}
	n := nodes[0]
	source, err := f.store.WorkSource(f.ctx, f.agent.ID, anchor)
	if err != nil || source.SessionID != f.session.ID || source.EntryID == "" || source.Kind != "user" {
		t.Fatalf("user anchor %+v %v", source, err)
	}
	current := subagentTestRequest(t, f, f.session.ID)
	if !strings.Contains(current.SystemPrompt, workInstructions) || len(graphMessages(current.Messages)) != 0 {
		t.Fatalf("the tool receipt should suffice on an initially empty graph: %v", graphMessages(current.Messages))
	}
	eventually(t, f.ctx, func() bool {
		facts, err := f.store.WorkSources(f.ctx, f.agent.ID, domain.WorkQuery{ExecutionID: n.ExecutionID, Limit: 2})
		return err == nil && len(facts) == 1 && facts[0].EntryID != "" && facts[0].WorkID == n.ID && facts[0].CallID == "record-choice"
	})
	other, err := f.service.CreateSession(f.ctx, f.agent.ID, "other")
	if err != nil {
		t.Fatal(err)
	}
	in := InputRequest{ID: "continue", Text: "重新测试", WorkRefs: []string{n.ID, n.ID}}
	if _, err = f.service.Submit(f.ctx, other.ID, in); err != nil {
		t.Fatal(err)
	}
	f.idle(t, other.ID)
	request := subagentTestRequest(t, f, other.ID)
	graph := graphMessages(request.Messages)
	if len(graph) != 1 || !strings.HasPrefix(graph[0], "<work_graph>") || !strings.Contains(graph[0], n.Title) {
		t.Fatalf("missing overview: %v", graph)
	}
	last := request.Messages[len(request.Messages)-1]
	if !strings.Contains(last.Content[0].Text, `work_refs="`+n.ID+`"`) {
		t.Fatalf("reference not provided: %s", last.Content[0].Text)
	}
	in.WorkRefs = []string{n.ID}
	if _, err = f.service.Submit(f.ctx, other.ID, in); err != nil {
		t.Fatal("canonical retry:", err)
	}
	in.WorkRefs = nil
	if _, err = f.service.Submit(f.ctx, other.ID, in); err == nil {
		t.Fatal("missing references did not conflict on retry")
	}
	if _, err = f.service.Submit(f.ctx, other.ID, InputRequest{ID: "unavailable", Text: "retry", WorkRefs: []string{"w_missing"}}); err == nil {
		t.Fatal("invalid reference silently dropped")
	}
	if f.count() != 3 {
		t.Fatalf("unexpected model wake count %d", f.count())
	}
}

func TestWorkGraphOnlyReplaysCommittedContextAndIndependentForks(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Complete.") })
	source, err := f.service.CreateSession(f.ctx, f.agent.ID, "producer")
	if err != nil {
		t.Fatal(err)
	}
	graphFixtureNode(t, f, source.ID, "数据同步")
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	collect := func(b core.ContextBoundary) []core.Message {
		t.Helper()
		m, err := r.collectRequestContext(f.ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	view, err := f.service.InspectContext(f.ctx, r.id)
	if err != nil {
		t.Fatal(err)
	}
	b := core.ContextBoundary{SessionID: r.id, Reason: "boundary", Context: view}
	preview := collect(b)
	a, c := graphMessages(preview), graphMessages(collect(b))
	if len(a) != 1 || !slices.Equal(a, c) {
		t.Fatalf("draft consumed a revision: %v %v", a, c)
	}
	b.Context.Request.Messages = preview
	if rows := graphMessages(collect(b)); len(rows) != 0 {
		t.Fatalf("duplicate base: %v", rows)
	}
	graphFixtureNode(t, f, source.ID, "另一项工作")
	b.Reason = "environment_changed"
	if rows := graphMessages(collect(b)); len(rows) != 0 {
		t.Fatalf("idle environment refresh added work: %v", rows)
	}
	b.Reason = "boundary"
	delta := collect(b)
	if rows := graphMessages(delta); len(rows) != 1 || !strings.HasPrefix(rows[0], "<work_graph_update>") || !strings.Contains(rows[0], "另一项工作") {
		t.Fatalf("wrong update: %v", rows)
	}
	b.Context.Request.Messages = append(b.Context.Request.Messages, delta...)
	b.Reason, b.CompactionID = "after_compact", "next"
	recovery := collect(b)
	if rows := graphMessages(recovery); len(rows) != 1 || !strings.HasPrefix(rows[0], "<work_graph>") || !strings.Contains(rows[0], "数据同步") {
		t.Fatalf("missing recovery: %v", rows)
	}
	b.Context.Request.Messages = append(b.Context.Request.Messages, recovery...)
	if rows := graphMessages(collect(b)); len(rows) != 0 {
		t.Fatalf("repeated recovery: %v", rows)
	}
	other, err := f.service.open(f.ctx, source.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.Reason, b.SessionID, b.CompactionID = "boundary", other.id, ""
	if rows := graphMessages(other.appendWorkContext(f.ctx, b, nil)); len(rows) != 1 || !strings.HasPrefix(rows[0], "<work_graph>") {
		t.Fatalf("fork inherited parent progress: %v", rows)
	}
}

func TestWorkGraphPendingEditsRemovalAndSteering(t *testing.T) {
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
		}
		return textReply("OK")
	})
	session := f.session.ID
	a, b := graphFixtureNode(t, f, session, "A"), graphFixtureNode(t, f, session, "B")
	if _, err := f.service.Submit(f.ctx, session, InputRequest{ID: "start", Text: "Start"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	refs := []string{b, a}
	for _, id := range []string{"discard", "steer"} {
		if _, err := f.service.Submit(f.ctx, session, InputRequest{ID: id, Text: "run", WorkRefs: refs}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.service.MovePending(f.ctx, session, "steer", "discard"); err != nil {
		t.Fatal(err)
	}
	edit := "核对会议记录"
	if err := f.service.UpdatePending(f.ctx, session, "steer", PendingEdit{Text: &edit, Mode: "steer"}); err != nil {
		t.Fatal(err)
	}
	view, err := f.service.View(f.ctx, session)
	if err != nil || len(view.Pending) != 2 || !slices.Equal(view.Pending[0].Metadata.WorkRefs, refs) || view.Pending[0].ID != "steer" {
		t.Fatalf("lost pending refs %+v %v", view.Pending, err)
	}
	if err := f.service.RemovePending(f.ctx, session, "discard"); err != nil {
		t.Fatal(err)
	}
	once.Do(func() { close(release) })
	f.idle(t, session)
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	eventually(t, ctx, func() bool {
		src, err := f.store.WorkSource(ctx, f.agent.ID, workgraph.AnchorID("u", session, "steer"))
		return err == nil && src.EntryID != "" && slices.Equal(src.Refs, refs)
	})
	if _, err := f.store.WorkSource(f.ctx, f.agent.ID, workgraph.AnchorID("u", session, "discard")); !domain.IsMissing(err) {
		t.Fatal("withdrawn input produced an anchor", err)
	}
	rec, err := f.coreStore.LookupInput(f.ctx, session, "steer")
	var m messages.Metadata
	if err != nil || rec.Message == nil || json.Unmarshal(rec.Message.Metadata, &m) != nil || m.DisplayText != edit || !slices.Equal(m.WorkRefs, refs) {
		t.Fatalf("edited input lost its refs: %+v %v", rec, err)
	}
}

func TestWorkGraphDelegationsAreDistinctFromClarifications(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Agent report.") })
	exerciseWorkGraphDelegations(t, f)
}

func exerciseWorkGraphDelegations(t *testing.T, f *fixture) {
	t.Helper()
	parent := subagentTestSeed(t, f)
	inv := core.Invocation{SessionID: parent.id, ExecutionID: "new-agent"}
	input := SpawnAgentInput{Task: "private task", Name: "审查员", WorkTitle: "验证同步"}
	child, err := f.service.spawnSubagent(f.ctx, parent, inv, input)
	if err != nil || child.WorkID != "w_1" || child.WorkTitle != input.WorkTitle {
		t.Fatalf("spawn: %+v %v", child, err)
	}
	state := subagentTestFinished(t, f, child.SessionID)
	subagentWorkerCheckpoint(t, f, child.SessionID, state)
	f.idle(t, parent.id)
	retry, err := f.service.spawnSubagent(f.ctx, parent, inv, input)
	if err != nil || retry.WorkID != child.WorkID || retry.WorkTitle != input.WorkTitle || child.Name != input.Name {
		t.Fatalf("duplicate spawn %+v %v", retry, err)
	}
	input.Task = "different task"
	if _, err := f.service.spawnSubagent(f.ctx, parent, inv, input); err == nil {
		t.Fatal("accepted a changed spawn replay")
	}
	req := subagentTestRequest(t, f, child.SessionID)
	if !slices.ContainsFunc(req.Tools, func(d core.ToolDefinition) bool { return d.Name == "work" }) || len(graphMessages(req.Messages)) == 0 {
		t.Fatal("child did not receive the same work capability")
	}
	ctx, cancel := context.WithTimeout(f.ctx, 6*time.Second)
	defer cancel()
	var report string
	eventually(t, ctx, func() bool {
		sources, _ := f.store.WorkSources(ctx, f.agent.ID, domain.WorkQuery{WorkID: child.WorkID, Limit: 10})
		for _, v := range sources {
			if v.Kind == "report" && v.SessionID == parent.id && v.RunID == state.LastRun.ID {
				report = v.ID
				return true
			}
		}
		return false
	})

	control := AgentControlInput{AgentID: child.SessionID, Input: "Clarify the scope.", Refs: []string{report}}
	if _, err := f.service.controlSubagent(f.ctx, parent.id, "refs-alone", control); err == nil {
		t.Fatal("accepted references without a new assignment")
	}
	control.Refs = nil
	result, err := f.service.controlSubagent(f.ctx, parent.id, "clarify", control)
	if err != nil || result.(SubagentView).WorkID != "" {
		t.Fatalf("clarification made work: %v %v", result, err)
	}
	subagentRecoveryReceipt(t, f, child.SessionID, "subagent_instruction_clarify")
	subagentTestFinished(t, f, child.SessionID)
	messages := subagentTestRequest(t, f, child.SessionID).Messages
	if !slices.ContainsFunc(messages, func(m core.Message) bool {
		return m.ContextKind == "astral.subagent_instruction" && m.Content[0].Text == control.Input && !strings.Contains(string(m.Metadata), "work_id")
	}) {
		t.Fatal("a clarification must remain plain input without a new assignment")
	}
	control.WorkTitle, control.Refs = "再跑双端测试", []string{child.WorkID, report}
	result, err = f.service.controlSubagent(f.ctx, parent.id, "rerun", control)
	if err != nil || result.(SubagentView).WorkID != "w_2" || result.(SubagentView).WorkTitle != control.WorkTitle {
		t.Fatalf("new control work: %v %v", result, err)
	}
	twice, err := f.service.controlSubagent(f.ctx, parent.id, "rerun", control)
	if err != nil || twice.(SubagentView).WorkID != result.(SubagentView).WorkID {
		t.Fatalf("changed control replay: %v %v", twice, err)
	}
	nodes, err := f.store.WorkNodes(f.ctx, f.agent.ID, domain.WorkQuery{Limit: 10})
	if err != nil || len(nodes) != 2 || !slices.Equal(nodes[0].Refs, control.Refs) {
		t.Fatalf("expected two assignments: %+v %v", nodes, err)
	}
}

func TestWorkGraphSourceAttributionUsesAppliedInstructionsOnly(t *testing.T) {
	var p subagentCheckpoint
	apply := func(run, id string) {
		p.observeAssignment(core.Entry{Kind: core.EntryMessage, RunID: run, Message: &core.Message{ContextKind: "astral.subagent_instruction", Metadata: encode(map[string]string{"work_id": id})}})
	}
	apply("R", "w_1")
	apply("R", "")
	if p.AssignmentID != "w_1" || p.SharedRun {
		t.Fatal("clarification changed assignment")
	}
	apply("R", "w_2")
	if p.AssignmentID != "" || !p.SharedRun {
		t.Fatal("report from shared run misattributed")
	}
	apply("next", "w_3")
	if p.AssignmentID != "w_3" || p.SharedRun {
		t.Fatal("next run was not independent")
	}
}

func TestWorkGraphSchemaAndOptOut(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("OK") })
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string((spawnAgentTool{runtime: r}).Definition().Parameters), `"work_title"`) {
		t.Fatal("spawn missing work fields")
	}
	if !strings.Contains(string((agentControlTool{runtime: r}).Definition().Parameters), `"refs"`) {
		t.Fatal("agent_control missing work refs")
	}
	tool := workTool{runtime: r}
	if _, err := f.service.resolveApplicationTools(f.ctx, schema.SessionConfig{Tools: func(context.Context) ([]core.Tool, error) { return []core.Tool{tool}, nil }}); err == nil {
		t.Fatal("work tool name collision accepted")
	}
	var schemaFields struct {
		Properties map[string]struct {
			Type string
			Enum []string
		}
	}
	if err := json.Unmarshal(tool.Definition().Parameters, &schemaFields); err != nil {
		t.Fatal(err)
	}
	if ops := schemaFields.Properties["op"].Enum; !slices.Equal(ops, []string{"add", "update", "overview", "get", "find", "delete", "restore"}) {
		t.Fatalf("unexpected work operations %v", ops)
	}
	for _, name := range []string{"reason", "archive_filter"} {
		if _, ok := schemaFields.Properties[name]; ok {
			t.Fatalf("unusable field %s in work schema", name)
		}
	}
	if schemaFields.Properties["trash"].Type != "boolean" {
		t.Fatal("find must support trash searches")
	}
	for _, raw := range []string{
		`{"op":"delete","ids":["w_1"]}`, `{"op":"restore","ids":["w_1"]}`,
		`{"op":"overview","id":"w_1","depth":0}`, `{"op":"update","id":"w_1","note":"","if_version":1}`,
		`{"op":"update","id":"w_1","add_refs":["u_1"]}`, `{"op":"update","id":"w_1","add_includes":["w_2"]}`,
		`{"op":"add","title":"Topic","includes":["w_2"]}`,
		`{"op":"find","query":"copy","trash":true}`, `{"op":"find","query":"copy","trash":false}`,
	} {
		if _, err := parseWorkArgs([]byte(raw)); err != nil {
			t.Fatalf("rejected %s: %v", raw, err)
		}
	}
	for _, raw := range []string{
		`{"op":"delete"}`, `{"op":"delete","ids":[]}`, `{"op":"restore","ids":[]}`, `{"op":"add","title":"x","session_id":"x"}`,
		`{"op":"update","id":"w_1","if_version":2}`, `{"op":"update","id":"w_1","remove_refs":["w_3"]}`,
		`{"op":"update","id":"w_1","remove_includes":["w_3"]}`, `{"op":"update","id":"w_1","refs":["w_3"]}`,
		`{"op":"update","id":"w_1","title":"rewritten"}`, `{"op":"get","id":"w_1","reason":""}`,
		`{"op":"archive","ids":["w_1"]}`, `{"op":"purge","ids":["w_1"]}`, `{"op":"clear"}`, `{"op":"empty_trash"}`,
		`{"op":"get","id":"w_1","trash":true}`, `{"op":"find","query":"copy","archive_filter":"all"}`,
		`{"op":"find","query":"copy","trash":"true"}`, `{"op":"delete","ids":["w_1"],"reason":"old"}`,
		`{"op":"delete","ids":["w_1"],"if_version":1}`, `{"op":"add","title":"x","refs":null}`,
		`{"op":"pin","ids":["w_1"]}`, `{"op":"preview","ids":["w_1"]}`, `{"op":"branch","ids":["w_1"]}`,
	} {
		if _, err := parseWorkArgs([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if err = f.service.Close(f.ctx); err != nil {
		t.Fatal(err)
	}
	opts := FullServices()
	opts.WorkGraph = false
	f.service = Assemble(f.store, f.coreStore, f.service.Models, f.hub, f.directory, Options{Services: opts})
	f.service.StartWorkers()
	if _, err = f.service.Submit(f.ctx, f.session.ID, InputRequest{Text: "ok", ID: "disabled"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	req := subagentTestRequest(t, f, f.session.ID)
	if strings.Contains(req.SystemPrompt, workInstructions) || strings.Contains(string(encode(req.Tools)), `"work_title"`) || slices.ContainsFunc(req.Tools, func(d core.ToolDefinition) bool { return d.Name == "work" }) {
		t.Fatal("disabled graph changed tool configuration")
	}
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{Text: "ok", ID: "no-refs", WorkRefs: []string{"w_1"}}); err == nil {
		t.Fatal("disabled graph dropped user references")
	}
	root := subagentTestSeed(t, f)
	task := "\n  Preserve this task with <tags> and spaces.  \n"
	child := subagentTestSpawn(t, f, root, "no-graph", task, false)
	subagentTestFinished(t, f, child.SessionID)
	if child.WorkID != "" || !slices.ContainsFunc(subagentTestRequest(t, f, child.SessionID).Messages, func(m core.Message) bool {
		return m.ContextKind == "astral.subagent_instruction" && m.Content[0].Text == task
	}) {
		t.Fatal("disabled graph changed the initial instruction")
	}
}

func TestWorkGraphConcurrentReportsDoNotMoveAcrossBranches(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var start, finish sync.Once
	defer finish.Do(func() { close(release) })
	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request["messages"]))
		if !strings.Contains(raw, "Role: subagent") {
			return textReply("Parent handled a report.")
		}
		if strings.Contains(raw, "ALPHA_INITIAL_TASK") {
			if strings.Contains(raw, "ALPHA_SECOND_TASK") {
				return textReply("ALPHA_SHARED_REPORT")
			}
			start.Do(func() { close(entered) })
			select {
			case <-ctx.Done():
				return nil
			case <-release:
			}
			reply := toolReply("child-finding", "work", map[string]any{"op": "add", "title": "子代理复现问题"}).(map[string]any)
			reply["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"] = "ALPHA_EARLY_REPORT"
			return reply
		}
		return textReply("BETA_FINAL_REPORT")
	})
	root := subagentTestSeed(t, f)
	spawn := func(key, task string) SubagentView {
		child, err := f.service.spawnSubagent(f.ctx, root, core.Invocation{SessionID: root.id, ExecutionID: key}, SpawnAgentInput{Task: task, WorkTitle: key})
		if err != nil || child.WorkID == "" {
			t.Fatalf("missing assignment: %+v %v", child, err)
		}
		return child
	}
	a := spawn("alpha", "ALPHA_INITIAL_TASK")
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	b := spawn("beta", "BETA_TASK")
	bState := subagentTestFinished(t, f, b.SessionID)
	subagentWorkerCheckpoint(t, f, b.SessionID, bState)
	if _, err := f.service.controlSubagent(f.ctx, root.id, "alpha-again", AgentControlInput{AgentID: a.SessionID, Input: "ALPHA_SECOND_TASK", WorkTitle: "独立复核"}); err != nil {
		t.Fatal(err)
	}
	finish.Do(func() { close(release) })
	aState := subagentTestFinished(t, f, a.SessionID)
	subagentWorkerCheckpoint(t, f, a.SessionID, aState)
	f.idle(t, root.id)
	ctx, cancel := context.WithTimeout(f.ctx, 8*time.Second)
	defer cancel()
	eventually(t, ctx, func() bool {
		srcs, err := f.store.WorkSources(ctx, f.agent.ID, domain.WorkQuery{SessionID: root.id, Limit: 20})
		if err != nil {
			return false
		}
		num := 0
		for _, src := range srcs {
			if src.Kind != "report" {
				continue
			}
			num++
			entry, err := f.coreStore.Get(ctx, src.RolloutID, src.EntryID)
			if err != nil || entry.Entry.Message == nil {
				t.Fatalf("unreadable source: %+v %v", src, err)
			}
			body := entry.Entry.Message.Content[0].Text
			switch {
			case strings.Contains(body, "BETA_FINAL_REPORT"):
				if src.WorkID != b.WorkID || src.ChildSessionID != b.SessionID {
					t.Fatalf("B report misplaced: %+v", src)
				}
			case strings.Contains(body, "ALPHA_EARLY_REPORT"):
				if src.WorkID != a.WorkID || src.ChildSessionID != a.SessionID {
					t.Fatalf("early A report misplaced: %+v", src)
				}
			case strings.Contains(body, "ALPHA_SHARED_REPORT"):
				if src.WorkID != "" || src.ChildSessionID != a.SessionID || src.RunID != aState.LastRun.ID {
					t.Fatalf("shared A report guessed a work assignment: %+v", src)
				}
			default:
				t.Fatalf("unexpected report %q", body)
			}
		}
		return num == 3
	})
	nodes, err := f.store.WorkNodes(f.ctx, f.agent.ID, domain.WorkQuery{SessionID: a.SessionID, Limit: 4})
	if err != nil || len(nodes) != 1 || nodes[0].Title != "子代理复现问题" {
		t.Fatalf("child did not have independent graph writes: %+v %v", nodes, err)
	}
}

func TestWorkGraphRestoresAfterHandoffAndManualCompact(t *testing.T) {
	f := newFixture(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		if n == 1 {
			return toolReply("h", "handoff", map[string]any{"summary": "Remember the user requirement.", "keep_recent": false})
		}
		return textReply("Concise summary.")
	})
	f.agent.HandoffEnabled = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	id := f.session.ID
	graphFixtureNode(t, f, id, "保留冲突副本")
	if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: "begin", Text: "Start"}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	req := subagentTestRequest(t, f, id)
	if rows := graphMessages(req.Messages); len(rows) != 1 || !strings.Contains(rows[0], "保留冲突副本") || f.count() != 2 {
		t.Fatalf("handoff did not restore overview: %v, requests %d", rows, f.count())
	}
	if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: "long", Text: strings.Repeat("Retain the original discussion while testing. ", 2800)}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if err := f.service.Compact(f.ctx, id, "Preserve the user requirement."); err != nil {
		t.Fatal(err)
	}
	view, err := f.service.InspectContext(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	entries := subagentTestEntries(t, f, id)
	snapshots := 0
	for _, e := range entries {
		if e.Message != nil && e.Message.ContextKind == workContextKind {
			snapshots++
		}
	}
	if rows := graphMessages(view.Request.Messages); snapshots != 3 || len(rows) == 0 || !strings.Contains(rows[len(rows)-1], "保留冲突副本") {
		t.Fatalf("manual compact did not restore overview once: %d %v", snapshots, rows)
	}
}

func TestWorkGraphCanResolveRecentInputBeforeFirstTool(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Finished.") })
	id := f.session.ID
	input := InputRequest{ID: "look-up", Text: "Check both entries."}
	if _, err := f.service.Submit(f.ctx, id, input); err != nil {
		t.Fatal(err)
	}
	f.idle(t, id)
	if cursor, err := f.store.WorkScan(f.ctx, id); err != nil || cursor != "" {
		t.Fatalf("passive chat started graph work: %s %v", cursor, err)
	}
	if err := f.service.SyncWorkSources(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	src, err := f.store.WorkSource(f.ctx, f.agent.ID, workgraph.AnchorID("u", id, input.ID))
	receipt, lookup := f.coreStore.LookupInput(f.ctx, id, input.ID)
	if err != nil || lookup != nil || src.EntryID != receipt.EntryID || src.Kind != "user" || f.count() != 1 {
		t.Fatalf("anchor %+v %v %v", src, err, lookup)
	}
}

func TestWorkGraphOlderAnchorsAreResolvedOnlyWhenCited(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Done.") })
	id := f.session.ID
	for _, key := range []string{"old-author", "read-later", "irrelevant"} {
		if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: key, Text: "Earlier decision " + key}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, id)
	}
	r, err := f.service.open(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	session := r.core.Load()
	reportID := "subagent_report_legacy_message"
	reportAnchor := workgraph.AnchorID("r", id, reportID)
	report := core.User("Partial test results.")
	report.ContextKind = subagentUpdateKind
	report.Metadata = encode(map[string]string{"source": "subagent", "child_session_id": "legacy", "run_id": "legacy-run", "work_anchor": reportAnchor})
	if _, err := session.InjectContext(f.ctx, core.Input{ID: reportID, Contexts: []core.Message{report}}); err != nil {
		t.Fatal(err)
	}
	// Cross a complete page of consumption records with unrelated inputs.
	// No model calls or work operations are needed to create this history.
	for i := 0; i <= core.DefaultPageSize; i++ {
		if _, err := session.InjectContext(f.ctx, core.Input{ID: domain.ID("later"), Contexts: []core.Message{core.User("Later observation.")}}); err != nil {
			t.Fatal(err)
		}
	}
	old := workgraph.AnchorID("u", id, "old-author")
	readLater := workgraph.AnchorID("u", id, "read-later")
	irrelevant := workgraph.AnchorID("u", id, "irrelevant")
	inv := core.Invocation{SessionID: id, ExecutionID: "first-graph-action", Call: core.ToolCall{ID: "add", Name: "work", Arguments: encode(map[string]any{"op": "add", "title": "Use both originals", "refs": []string{old, reportAnchor}})}}
	if _, err = (workTool{runtime: r}).Execute(f.ctx, inv, nil); err != nil {
		t.Fatal(err)
	}
	for _, anchor := range []string{old, reportAnchor} {
		src, err := f.store.WorkSource(f.ctx, f.agent.ID, anchor)
		if err != nil || src.SessionID != id || src.EntryID == "" || src.HeadID == "" {
			t.Fatalf("lost source %s: %+v %v", anchor, src, err)
		}
	}
	for _, anchor := range []string{readLater, irrelevant} {
		if _, err := f.store.WorkSource(f.ctx, f.agent.ID, anchor); !domain.IsMissing(err) {
			t.Fatalf("unrequested source %s indexed: %v", anchor, err)
		}
	}
	if err := f.service.SyncWorkAnchor(f.ctx, id, readLater); err != nil {
		t.Fatal(err)
	}
	src, err := f.store.WorkSource(f.ctx, f.agent.ID, readLater)
	if err != nil || src.InputID != "read-later" {
		t.Fatalf("missing direct Recall target: %+v %v", src, err)
	}
	if _, err := f.store.WorkSource(f.ctx, f.agent.ID, irrelevant); !domain.IsMissing(err) {
		t.Fatalf("read indexed unrelated input: %v", err)
	}
	if f.count() != 3 {
		t.Fatal("history lookup requested another model response")
	}
}

func TestWorkGraphDelegationReceiptsKeepCallsInputsAndReportsTogether(t *testing.T) {
	var followUp atomic.Pointer[AgentControlInput]
	var verified atomic.Bool
	f := newFixture(t, 0, func(_ context.Context, n int, req map[string]any) any {
		if strings.Count(wireSystemPrompt(req), workInstructions) != 1 {
			t.Error("expected the shared graph instructions exactly once")
		}
		if assignments := wireMessagesStartingWith(req, "<assignment "); len(assignments) == 2 {
			want := []string{"<assignment work_id=\"w_1\">\nRun the dual edit test.\n</assignment>", "<assignment work_id=\"w_3\">\nRepeat the test.\n</assignment>"}
			if !slices.Equal(assignments, want) {
				t.Errorf("child received incorrect work IDs: %q", assignments)
			}
			verified.Store(true)
		}
		if n == 1 {
			return toolReply("first-child", "spawn_agent", map[string]any{"name": "同步测试员", "task": "Run the dual edit test.", "work_title": "双端编辑测试"})
		}
		if strings.Contains(string(encode(req["messages"])), "REPEAT_DUAL_TEST") {
			if args := followUp.Swap(nil); args != nil {
				return toolReply("repeat-child", "agent_control", args)
			}
		}
		return textReply("Complete.")
	})
	submit := func(id, text string) {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: text}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(callID, want string) domain.WorkNode {
		t.Helper()
		ctx, cancel := context.WithTimeout(f.ctx, 8*time.Second)
		defer cancel()
		var node domain.WorkNode
		eventually(t, ctx, func() bool {
			nodes, err := f.store.WorkNodes(ctx, f.agent.ID, domain.WorkQuery{SessionID: f.session.ID, Limit: 3})
			if err != nil || len(nodes) == 0 {
				return false
			}
			node = nodes[0]
			if callID == "repeat-child" && len(nodes) < 2 {
				return false
			}
			if node.ID != want {
				t.Fatalf("%s received %s instead of %s", callID, node.ID, want)
			}
			call, err := f.service.WorkGraph.Resolve(ctx, f.agent.ID, f.session.ID, node.ID)
			if err != nil {
				return false
			}
			if call.SessionID != f.session.ID || call.Kind != "entry" || call.CallID != callID || call.EntryID == "" || call.ExecutionID != node.ExecutionID || call.WorkID != node.ID {
				t.Fatalf("wrong creation location: %+v", call)
			}
			receipt, err := f.coreStore.LookupInput(ctx, node.ChildSessionID, node.InputID)
			if err != nil || receipt.State != core.InputApplied {
				return false
			}
			sources, err := f.store.WorkSources(ctx, f.agent.ID, domain.WorkQuery{WorkID: node.ID, Limit: 10})
			if err != nil {
				return false
			}
			var childRun, reportRun string
			for _, v := range sources {
				switch v.Kind {
				case "delegation":
					if v.SessionID != node.ChildSessionID || v.EntryID != receipt.EntryID || v.InputID != node.InputID {
						t.Fatalf("misplaced child input for %s: %+v", node.ID, v)
					}
					childRun = v.RunID
				case "report":
					if v.SessionID != f.session.ID || v.ChildSessionID != node.ChildSessionID || v.EntryID == "" || v.EntryID == call.EntryID {
						t.Fatalf("misplaced parent report for %s: %+v", node.ID, v)
					}
					reportRun = v.RunID
				}
			}
			return childRun != "" && childRun == reportRun
		})
		f.idle(t, f.session.ID)
		return node
	}
	submit("start", "Run the test")
	first := check("first-child", "w_1")
	other, err := f.service.CreateSession(f.ctx, f.agent.ID, "Another direction")
	if err != nil {
		t.Fatal(err)
	}
	if id := graphFixtureNode(t, f, other.ID, "Independent work"); id != "w_2" {
		t.Fatalf("second session restarted the Bot counter: %s", id)
	}
	followUp.Store(&AgentControlInput{AgentID: first.ChildSessionID, Input: "Repeat the test.", WorkTitle: "复测", Refs: []string{first.ID}})
	submit("repeat", "REPEAT_DUAL_TEST")
	second := check("repeat-child", "w_3")
	if !verified.Load() {
		t.Fatal("new assignment was missing from the child model request")
	}
	if second.ChildSessionID != first.ChildSessionID || second.InputID == first.InputID || !slices.Equal(second.Refs, []string{first.ID}) {
		t.Fatalf("follow-up did not use a separate assignment: %+v", second)
	}
}

func TestWorkGraphAllRootsReachInitialAndRestoredModelRequests(t *testing.T) {
	const roots = 192
	f := newFixture(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		if n == 2 {
			return toolReply("handoff-wide", "handoff", map[string]any{"summary": "Continue checking all directions.", "keep_recent": false})
		}
		return textReply("Checked.")
	})
	f.agent.HandoffEnabled = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	source, err := f.service.CreateSession(f.ctx, f.agent.ID, "Earlier work")
	if err != nil {
		t.Fatal(err)
	}
	titles := make([]string, roots)
	for i := range titles {
		titles[i] = fmt.Sprintf("项目 %03d 离线双端同步之前的完整版本保留与丢字复查", i)
		graphFixtureNode(t, f, source.ID, titles[i])
	}
	run := func(id, text string) {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: text}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
	}
	run("initial", "Review earlier directions.")
	run("handoff", "Carry this into a fresh context.")
	// Push the old directory outside the retained tail before manual compaction.
	run("ordinary", strings.Repeat("Keep this more recent discussion. ", 3200))
	if err := f.service.Compact(f.ctx, f.session.ID, "Preserve the discussion."); err != nil {
		t.Fatal(err)
	}
	run("after-compact", "Continue.")
	f.mu.Lock()
	requests := slices.Clone(f.requests)
	f.mu.Unlock()
	if len(requests) != 6 {
		t.Fatalf("unexpected number of requests including summary: %d", len(requests))
	}
	for i, raw := range requests {
		var request map[string]any
		if err := json.Unmarshal(raw, &request); err != nil {
			t.Fatal(err)
		}
		if _, generation := request["tools"]; !generation {
			if i != 4 {
				t.Fatalf("unexpected summary in place of generation %d", i+1)
			}
			continue
		}
		blocks := wireMessagesStartingWith(request, "<work_graph")
		if len(blocks) != 1 || !strings.HasPrefix(blocks[0], "<work_graph>") {
			t.Fatalf("request %d received %d work blocks on an unchanged graph", i+1, len(blocks))
		}
		if chars := utf8.RuneCountInString(blocks[0]); chars <= 8000 {
			t.Fatalf("request %d truncated the overview to %d characters", i+1, chars)
		}
		for _, title := range titles {
			if strings.Count(blocks[0], title) != 1 {
				t.Fatalf("request %d omitted or duplicated %q", i+1, title)
			}
		}
	}
}

func TestWorkGraphCreationUsesCommittedReceiptOnly(t *testing.T) {
	for _, test := range []struct{ name, args, details, want string }{
		{"work", `{"op":"add","title":"Decision"}`, `{"id":"w_27"}`, "w_27"},
		{"work", `{"op":"update","id":"w_27","if_version":1,"title":"Changed"}`, `{"id":"w_27","version":2}`, ""},
		{"work", `{"op":"get","id":"w_27"}`, `{"id":"w_27"}`, ""},
		{"work", `{"op":"add","title":"Decision"}`, `{}`, ""},
		{"spawn_agent", `{"task":"Check"}`, `{"session_id":"child","work_id":"w_28"}`, "w_28"},
		{"agent_control", `{"agent_id":"child","input":"Retry","work_title":"Rerun"}`, `{"session_id":"child","work_id":"w_31"}`, "w_31"},
		{"agent_control", `{"agent_id":"child"}`, `{"session_id":"child"}`, ""},
	} {
		e := core.Entry{Kind: core.EntryToolResult, Tool: &core.ToolRecord{
			Invocation: core.Invocation{ExecutionID: "same-execution", Call: core.ToolCall{Name: test.name, Arguments: json.RawMessage(test.args)}},
			Result:     &core.ToolResult{Outcome: core.OutcomeSucceeded, Details: json.RawMessage(test.details), Content: core.Text(`{"id":"w_1","work_id":"w_2"}`)},
		}}
		if got := createdWorkID(&e); got != test.want {
			t.Fatalf("%s %s: got %q, want %q", test.name, test.args, got, test.want)
		}
		e.Tool.Result.IsError = true
		if got := createdWorkID(&e); got != "" {
			t.Fatalf("failed %s created work %s", test.name, got)
		}
	}
}
