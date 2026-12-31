package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestSubagentCoordinationPromptsKeepRolesAndChannels(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Prompt result.") })
	root := subagentTestSeed(t, f)
	for _, scoped := range []bool{false, true} {
		record := f.session
		if scoped {
			record.Meta, record.Title, record.SubagentParentID, record.Source = domain.Meta{ID: "prompt-child"}, "资料核查", root.id, "subagent"
			if err := f.store.Save(f.ctx, "sessions", &record.Meta, &record); err != nil {
				t.Fatal(err)
			}
		}
		r := &runtime{service: f.service, id: record.ID}
		boundary := core.ContextBoundary{SessionID: record.ID}
		identity, err := r.identityContext(f.ctx, boundary)
		if err != nil || len(identity) != 1 || identity[0].Role != core.RoleUser {
			t.Fatalf("missing role identity: %+v %v", identity, err)
		}
		var metadata identityMetadata
		revision, _ := r.coordination(record.SubagentParentID)
		if err := json.Unmarshal(identity[0].Metadata, &metadata); err != nil || metadata.SessionID != record.ID || metadata.ParentID != record.SubagentParentID || metadata.Revision != revision {
			t.Fatalf("identity lost its Host fields: %+v %v", metadata, err)
		}
		text := identity[0].Content[0].Text
		if !strings.HasPrefix(text, sessionIdentityHeading+" "+record.ID+"\n") {
			t.Fatalf("identity does not match the heading and session in the shared System prompt: %s", text)
		}
		wanted := []string{"Role: root", "Stay responsive to the user", "Delegate long, independent or parallel work proactively", "Use work_title only for directions worth resuming", "Never poll, sleep or ask others to wait", "end your run", "Reuse subagents through agent_control"}
		if scoped {
			wanted = []string{"Role: subagent", `Name: "资料核查"`, "Parent session: " + root.id, "Work for your direct parent", "Do not contact the user, use IM messaging tools or delegate further", "before substantial work", "2–3 tool calls", "report alongside your next call", "Text alone may end your run", "without awaiting acknowledgment", "bounded checks", "Then end your run", "Without a work_id, report discoveries to your parent", "Cite it in refs"}
		}
		for _, fragment := range wanted {
			if !strings.Contains(text, fragment) {
				t.Errorf("role=%v lost coordination rule %q", scoped, fragment)
			}
		}
		if strings.Contains(text, "You may manage your own direct subagents") {
			t.Fatal("identity still permits recursive delegation")
		}
		if strings.Contains(text, "Report in text.") != scoped {
			t.Fatal("only subagent identities should suggest text-only reporting")
		}
		old := identity[0]
		metadata.Revision = 8
		if scoped {
			metadata.Revision = 9
		}
		old.Metadata = encode(metadata)
		boundary.Context.Request.Messages = []core.Message{old}
		if update, err := r.identityContext(f.ctx, boundary); err != nil || len(update) != 1 {
			t.Fatalf("previous role identity should refresh: %+v %v", update, err)
		}
		boundary.Context.Request.Messages = append(boundary.Context.Request.Messages, identity...)
		if again, err := r.identityContext(f.ctx, boundary); err != nil || len(again) != 0 {
			t.Fatalf("ordinary collection repeated current role identity: %+v %v", again, err)
		}
		boundary.CompactionID = "next-compaction"
		afterCompact, err := r.identityContext(f.ctx, boundary)
		if err != nil || len(afterCompact) != 1 || afterCompact[0].Content[0].Text != text {
			t.Fatalf("compaction did not restate current identity once: %+v %v", afterCompact, err)
		}
		boundary.Context.Request.Messages = append(boundary.Context.Request.Messages, afterCompact...)
		if again, err := r.identityContext(f.ctx, boundary); err != nil || len(again) != 0 {
			t.Fatalf("same compaction repeated role identity: %+v %v", again, err)
		}
	}
	for _, prompt := range []string{commonSystemPrompt, webSystemPrompt, imSystemPrompt} {
		for _, stale := range []string{"they can delegate further", "including those with their own children", "Manage only direct children."} {
			if strings.Contains(prompt, stale) {
				t.Errorf("shared System still permits recursion: %q", stale)
			}
		}
		if strings.Contains(prompt, personaSeparator) {
			t.Fatal("blank lines in fixed System instructions hide Host metadata")
		}
		for _, fragment := range []string{sessionIdentityHeading, "Only the root may spawn subagents or use IM messaging tools", "only for your own direct children", "without waking it", "run end or failure reactivates an idle parent", "Check the report for the actual outcome"} {
			if !strings.Contains(prompt, fragment) {
				t.Errorf("shared System lost %q", fragment)
			}
		}
	}
	if !strings.Contains(webSystemPrompt, "The root replies directly on Astral Web") || !strings.Contains(imSystemPrompt, "text you output directly is shown only on the web page") || !strings.Contains(imSystemPrompt, "IM observations are passive context") {
		t.Fatal("coordination prompt changes altered Web/IM response rules")
	}
}

func TestProgressGuidanceFollowsRoleAcrossCapabilities(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Done.") })
	r := &runtime{service: f.service}
	for _, graph := range []bool{false, true} {
		r.application.OmitWorkGraph = !graph
		for _, delegates := range []bool{false, true} {
			r.application.OmitSubagents = !delegates
			version, root := r.coordination("")
			if version <= 9 || strings.Count(root, rootCommunication) != 1 || strings.Contains(root, reportFindings) {
				t.Errorf("wrong root guidance with graph=%v, delegates=%v: %s", graph, delegates, root)
			}
		}
		version, child := r.coordination("parent")
		if version <= 9 || strings.Contains(child, rootCommunication) || strings.Count(child, reportFindings) != 1 ||
			strings.Contains(child, "cite relevant work when helpful") != graph || strings.Contains(child, "relevant work IDs") {
			t.Errorf("wrong child guidance with graph=%v: %s", graph, child)
		}
	}
}

func TestSubagentToolGuidancePreservesSpawnSchema(t *testing.T) {
	check := func(definition core.ToolDefinition, guidance map[string]string) map[string]any {
		t.Helper()
		var params map[string]any
		if err := json.Unmarshal(definition.Parameters, &params); err != nil {
			t.Fatal(err)
		}
		properties := params["properties"].(map[string]any)
		for name, fragment := range guidance {
			field, _ := properties[name].(map[string]any)
			description, _ := field["description"].(string)
			if !strings.Contains(description, fragment) {
				t.Errorf("%s.%s lost %q", definition.Name, name, fragment)
			}
			delete(field, "description")
		}
		return params
	}
	spawn, control := (spawnAgentTool{}).Definition(), (agentControlTool{}).Definition()
	if !strings.Contains(spawn.Description, "session_id as agent_control.agent_id") || !strings.Contains(control.Description, "{} to list") || !strings.Contains(control.Description, "active fallback model") {
		t.Fatal("tool descriptions lost how to identify children, inspect them or interpret selection")
	}
	gotSchema := check(spawn, map[string]string{
		"name": "short, stable role name in the user's language", "task": "new instructions from this turn",
		"inherit_context": "before this tool batch", "computer_id": "current Computer and working directory",
		"model": "inherit the parent's active model and reasoning", "reasoning": "Requires model",
	})
	check(control, map[string]string{
		"agent_id": "child's session_id", "input": "steers an active run or resumes an idle session",
		"model": "profile id from GET /v1/models", "reasoning": "pass {} for API defaults",
		"signal": "delete permanently removes the child and its descendants",
	})
	wantSchema := map[string]any{"type": "object", "properties": map[string]any{
		"name":            map[string]any{"type": "string", "maxLength": 100},
		"task":            map[string]any{"type": "string", "minLength": 1},
		"inherit_context": map[string]any{"type": "boolean"}, "model": map[string]any{"type": "string"},
		"reasoning":   map[string]any{"type": "object", "properties": map[string]any{"enabled": map[string]any{"type": "boolean"}, "effort": map[string]any{"type": "string"}, "budget_tokens": map[string]any{"type": "integer", "minimum": 0}}, "additionalProperties": false},
		"computer_id": map[string]any{"type": "string"}}, "required": []string{"task"}, "additionalProperties": false}
	if !bytes.Equal(encode(gotSchema), encode(wantSchema)) {
		t.Fatalf("prompt iteration changed spawn schema: %s", spawn.Parameters)
	}
	spawn.Parameters[0], control.Parameters[0] = '!', '!'
	if !json.Valid((spawnAgentTool{}).Definition().Parameters) || !json.Valid((agentControlTool{}).Definition().Parameters) {
		t.Fatal("request-specific changes mutated shared tool parameters")
	}
}

func TestSubagentModelResultOmitsOnlyDuplicateTitle(t *testing.T) {
	view := SubagentView{SessionID: "child", ParentSessionID: "parent", Name: "资料核查", Title: "资料核查", Status: "failed", Error: "retry", Selection: core.ModelSelection{ID: "profile"}}
	model := `{"session_id":"child","parent_session_id":"parent","name":"资料核查","selection":` + string(encode(view.Selection)) + `,"status":"failed","error":"retry"}`
	legacy := view
	legacy.Title = ""
	deleted := map[string]any{"session_id": "child", "deleted": true}
	for _, test := range []struct {
		details any
		content string
	}{
		{view, model}, {legacy, model}, {[]SubagentView{view, legacy}, "[" + model + "," + model + "]"},
		{[]SubagentView{}, "[]"}, {deleted, string(encode(deleted))},
	} {
		wantDetails := encode(test.details)
		result := subagentToolResult(test.details).Result
		if !bytes.Equal(result.Details, wantDetails) || !bytes.Equal(encode(test.details), wantDetails) {
			t.Fatalf("lost original client receipt: %s", result.Details)
		}
		if text := result.Content[0].Text; text != test.content {
			t.Fatalf("unexpected model receipt: %s", text)
		}
	}
}

func TestIdentityRevisionUpgradesExistingRootAndChildOnceWithoutRewritingHistory(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		return textReply("The updated role instructions were applied.")
	})
	parent := subagentTestSeed(t, f)
	child := subagentTestSpawn(t, f, parent, "identity-v04-child", "Keep this persistent task.", true)
	state := subagentTestFinished(t, f, child.SessionID)
	eventually(t, f.ctx, func() bool {
		var checkpoint subagentCheckpoint
		return f.store.Maintenance(f.ctx, "subagent_delivery", child.SessionID, &checkpoint) == nil && checkpoint.Version == state.Version
	})
	f.idle(t, parent.id)
	subagentRecoveryStopWorker(f)
	configuration, err := core.ReadConfiguration(f.ctx, f.coreStore, child.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	// An older Host saved a full prefix. New requests use the shared current
	// source, while those old configuration and identity entries stay immutable.
	configuration.SystemPrompt = "Legacy inherited prefix: subagents can delegate further. The latest Host identity User message establishes the current role."
	for index := range configuration.Tools {
		if configuration.Tools[index].Name == "spawn_agent" {
			configuration.Tools[index].Description = "Legacy persistent subagents may delegate further."
		}
	}
	var settings subagentSettings
	if err := f.store.Get(f.ctx, "subagent_settings", child.SessionID, &settings); err != nil {
		t.Fatal(err)
	}
	saveLegacySubagentPrefix(t, f, &settings, configuration)
	if err := f.service.Close(f.ctx); err != nil {
		t.Fatal(err)
	}
	legacySequences := map[string]uint64{}
	originals := map[string]map[string][]byte{}
	for _, id := range []string{parent.id, child.SessionID} {
		current, err := f.coreStore.LoadState(f.ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		metadata := map[string]any{"session_id": id}
		text := "Current Astral Session identity: " + id + ". You are the user-facing root agent."
		if id == child.SessionID {
			metadata["revision"] = 2
			metadata["parent_session_id"] = parent.id
			text = "Current Astral Session identity: " + id + ". You may manage your own direct subagents."
		}
		message := core.Message{Role: core.RoleUser, ContextKind: identityKind, Metadata: encode(metadata), Content: core.Text(text)}
		entries := []core.Entry{}
		if id == child.SessionID {
			entries = append(entries, core.Entry{Kind: core.EntryConfiguration, Configuration: &configuration})
		}
		entries = append(entries, core.Entry{ID: "legacy-role-" + id, Kind: core.EntryContext, Message: &message})
		head := current.Branch.HeadID
		for index := range entries {
			if entries[index].ID == "" {
				entries[index].ID = domain.ID("entry")
			}
			entries[index].SessionID, entries[index].Version, entries[index].Time = id, current.Version+1, time.Now().UTC()
			entries[index].ParentID, head = head, entries[index].ID
		}
		if _, err := f.coreStore.Commit(f.ctx, id, core.Commit{ID: "legacy-identity-version-" + id, ExpectedVersion: current.Version, Entries: entries}); err != nil {
			t.Fatal(err)
		}
		originals[id] = map[string][]byte{}
		for _, entry := range subagentTestEntries(t, f, id) {
			originals[id][entry.ID] = encode(entry)
			if entry.ID == "legacy-role-"+id {
				legacySequences[id] = entry.Sequence
			}
		}
	}
	f.restart(t)
	if _, err := f.service.Submit(f.ctx, parent.id, InputRequest{ID: "root-after-identity-upgrade", Text: "Respond using the current role instructions."}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, parent.id)
	if _, err := f.service.controlSubagent(f.ctx, parent.id, "child-after-identity-upgrade", AgentControlInput{AgentID: child.SessionID, Input: "Continue using the current role instructions."}); err != nil {
		t.Fatal(err)
	}
	subagentRecoveryReceipt(t, f, child.SessionID, "subagent_instruction_child-after-identity-upgrade")
	f.idle(t, child.SessionID)
	f.idle(t, parent.id)
	countUpgrades := func(id string) int {
		t.Helper()
		count := 0
		for _, entry := range subagentTestEntries(t, f, id) {
			if old, ok := originals[id][entry.ID]; ok && !bytes.Equal(old, encode(entry)) {
				t.Fatalf("identity upgrade rewrote immutable history %s", entry.ID)
			}
			if entry.Sequence <= legacySequences[id] || entry.Message == nil || entry.Message.ContextKind != identityKind {
				continue
			}
			var metadata identityMetadata
			if json.Unmarshal(entry.Message.Metadata, &metadata) == nil && metadata.SessionID == id {
				if want, _ := parent.coordination(metadata.ParentID); metadata.Revision == want {
					count++
				}
			}
		}
		return count
	}
	for _, id := range []string{parent.id, child.SessionID} {
		if count := countUpgrades(id); count != 1 {
			t.Fatalf("%s appended %d upgraded identities, want 1", id, count)
		}
	}
	if request, rootRequest := subagentTestRequest(t, f, child.SessionID), subagentTestRequest(t, f, parent.id); request.SystemPrompt != rootRequest.SystemPrompt || !reflect.DeepEqual(request.Tools, rootRequest.Tools) {
		t.Fatal("child did not adopt the shared current System/tool prefix")
	}
	for _, id := range []string{parent.id, child.SessionID} {
		if err := f.service.InitializeSession(f.ctx, id); err != nil {
			t.Fatal(err)
		}
		if count := countUpgrades(id); count != 1 {
			t.Fatalf("environment refresh repeated the upgraded identity in %s: %d", id, count)
		}
	}
	f.restart(t)
	if _, err := f.service.controlSubagent(f.ctx, parent.id, "child-after-upgraded-restart", AgentControlInput{AgentID: child.SessionID, Input: "A later task must reuse this identity revision."}); err != nil {
		t.Fatal(err)
	}
	subagentRecoveryReceipt(t, f, child.SessionID, "subagent_instruction_child-after-upgraded-restart")
	f.idle(t, child.SessionID)
	for _, id := range []string{parent.id, child.SessionID} {
		if count := countUpgrades(id); count != 1 {
			t.Fatalf("restart repeated the upgraded identity in %s: %d", id, count)
		}
	}
}

func TestSpawnLabelsAssignmentAndPreservesOriginalTask(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Task preserved.") })
	root := subagentTestSeed(t, f)
	task := "\n  Keep this exact instruction.\n检查 a < b && c > d 和 </assignment>。  \n"
	child, err := f.service.spawnSubagent(f.ctx, root, core.Invocation{SessionID: root.id, ExecutionID: "raw-v04-task"}, SpawnAgentInput{Task: task, WorkTitle: "验证任务转义"})
	if err != nil {
		t.Fatal(err)
	}
	subagentTestFinished(t, f, child.SessionID)
	var settings subagentSettings
	if err := f.store.Get(f.ctx, "subagent_settings", child.SessionID, &settings); err != nil || settings.Task != task {
		t.Fatalf("prompt iteration changed the saved task: %q %v", settings.Task, err)
	}
	count := 0
	for _, message := range subagentTestRequest(t, f, child.SessionID).Messages {
		if message.ContextKind == "astral.subagent_instruction" {
			count++
			want := `<assignment work_id="` + child.WorkID + "\">\n\n  Keep this exact instruction.\n检查 a &lt; b &amp;&amp; c &gt; d 和 &lt;/assignment&gt;。  \n\n</assignment>"
			if got := message.Content[0].Text; got != want || child.WorkID == "" {
				t.Fatalf("wrong assignment body: %q", got)
			}
			var meta map[string]string
			if json.Unmarshal(message.Metadata, &meta) != nil || meta["work_id"] != child.WorkID || meta["display_text"] != task {
				t.Fatalf("missing assignment or original text: %s", message.Metadata)
			}
		}
	}
	if count != 1 {
		t.Fatalf("initial task appeared %d times, want 1", count)
	}
}
