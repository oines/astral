package recall

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
)

func intPtr(v int) *int { return &v }

func toolPair(sessionID, assistantID, callID, name string, args any, resultText string, isError bool) (core.Entry, core.Entry) {
	raw, _ := json.Marshal(args)
	tc := core.ToolCall{ID: callID, Name: name, Arguments: raw}
	m := core.Message{Role: core.RoleAssistant, Content: []core.Content{{Type: "tool_call", ToolCall: &tc}}, FinishReason: core.FinishToolCalls}
	callEntry := core.Entry{ID: assistantID, Kind: core.EntryMessage, Message: &m}
	inv := core.Invocation{SessionID: sessionID, AssistantID: assistantID, ExecutionID: "exec_" + callID, Call: tc}
	res := &core.ToolResult{Content: core.Text(resultText), Outcome: core.OutcomeSucceeded, IsError: isError}
	resEntry := core.Entry{Kind: core.EntryToolResult, Tool: &core.ToolRecord{Invocation: inv, Result: res}}
	return callEntry, resEntry
}

func TestRecallIndexesOriginalAssignmentWithoutWorkEnvelope(t *testing.T) {
	const task = "Verify a < b."
	m := core.User("<assignment work_id=\"w_7\">\nVerify a &lt; b.\n</assignment>")
	m.ContextKind = "astral.subagent_instruction"
	m.Metadata = json.RawMessage(`{"source":"parent","work_id":"w_7","display_text":"Verify a < b."}`)
	blocks := extract(core.Entry{Kind: core.EntryMessage, Message: &m})
	if len(blocks) != 1 || blocks[0].text != task || blocks[0].ftsInput != task {
		t.Fatalf("expected the original task, got %+v", blocks)
	}
}

func TestWebSearchArrayIndexesQueryAndTitlesOnly(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s", "agent")
	const body = `[{"title":"ArticleAlpha","summary":"SnippetBeta"},{"title":"ArticleGamma"}]`
	call, result := toolPair("s", "a", "c", "web_search", map[string]any{"query": "QueryDelta"}, body, false)
	const details = `{"query":"QueryDelta","results":` + body + `}`
	result.Tool.Result.Details = json.RawMessage(details)
	f.append(t, "s", call, result)
	for _, query := range []string{"QueryDelta", "ArticleAlpha", "ArticleGamma"} {
		hits := search(t, f, SearchRequest{Query: query, Scope: "tool", Kinds: []string{"tool_result"}}).Hits
		if len(hits) != 1 {
			t.Fatalf("expected result for %q: %+v", query, hits)
		}
		read, err := f.recall.Read(f.ctx, "agent", "s", ReadRequest{Around: hits[0].Ref, Before: intPtr(0), After: intPtr(0)})
		if err != nil || len(read.Items) != 1 || read.Items[0].Text != details {
			t.Fatalf("unexpected search body for %q: %+v %v", query, read.Items, err)
		}
	}
	if hits := search(t, f, SearchRequest{Query: "SnippetBeta", Scope: "tool"}).Hits; len(hits) != 0 {
		t.Fatalf("summary should be omitted from search index: %+v", hits)
	}
}

func TestExtractV2NoiseFilteringScopesAndLosslessRead(t *testing.T) {
	f := newFixture(t)
	f.session(t, "im1", "agent")
	var rec domain.Session
	if err := f.store.Get(f.ctx, "sessions", "im1", &rec); err != nil {
		t.Fatal(err)
	}
	rec.Source = "im"
	if err := f.store.Save(f.ctx, "sessions", &rec.Meta, &rec); err != nil {
		t.Fatal(err)
	}

	// Control-plane contexts that must be ignored completely.
	ignored := []string{"astral.work_graph", "astral.environment", "astral.identity", "astral.model", "astral.time", "im.trigger", "im.reply_reminder", "external.wakeup", "command_sessions"}
	for _, kind := range ignored {
		m := core.User("ignored-noise-" + kind)
		m.ContextKind = kind
		f.append(t, "im1", core.Entry{Kind: core.EntryContext, Message: &m})
	}

	// Real IM user observation with extra image boilerplate part.
	obsMeta, _ := json.Marshal(messages.Metadata{
		Source: "im", DisplayText: "帮我调研一下 WMS 系统选型",
		Sender: domain.Sender{ID: "u1", Name: "Alice"},
	})
	obsMsg := core.Message{
		Role: core.RoleUser, ContextKind: "im.observation", Metadata: obsMeta,
		Content: []core.Content{
			{Type: "text", Text: "<message>raw xml</message>"},
			{Type: "text", Text: "[IM image file-id=abc media-type=image/png]"},
		},
	}
	// Reaction ack noise observation.
	ackMeta, _ := json.Marshal(messages.Metadata{Source: "im", DisplayText: "Telegram accepted the bot's reaction"})
	ackMsg := core.Message{Role: core.RoleUser, ContextKind: "im.observation", Metadata: ackMeta, Content: core.Text("ack")}

	// Bot replies via send_message, followed by self-echo observation with Self=true.
	sendCall, sendRes := toolPair("im1", "send_call", "c_send", "send_message", map[string]any{"text": "WMS 调研结论：优先自研内核。"}, `{"ok":true,"message_id":"m1"}`, false)
	selfEchoMeta, _ := json.Marshal(messages.Metadata{Source: "im", DisplayText: "WMS 调研结论：优先自研内核。", Self: true})
	selfEcho := core.Message{Role: core.RoleUser, ContextKind: "im.observation", Metadata: selfEchoMeta, Content: core.Text("<message self=\"true\">echo</message>")}

	// Large web_search result: query+title in FTS, giant middle body NOT in FTS, full body still readable.
	webPayload, _ := json.Marshal(map[string]any{
		"query": "WMS comparison 2026",
		"results": []map[string]string{
			{"title": "OpenWMS Architecture Guide", "snippet": "giant-hidden-web-snippet-only-in-body " + strings.Repeat("x", 2000)},
		},
	})
	webCall, webRes := toolPair("im1", "web_call", "c_web", "web_search", map[string]any{"query": "WMS comparison 2026"}, string(webPayload), false)

	// Huge exec_command output: head+tail indexed in FTS, middle kept lossless in blocks.text.
	bigExec := "HEAD_MARKER_ALPHA\n" + strings.Repeat("middle-filler-line\n", 400) + "MIDDLE_ONLY_SECRET\n" + strings.Repeat("more-filler\n", 400) + "TAIL_MARKER_OMEGA"
	execCall, execRes := toolPair("im1", "exec_call", "c_exec", "exec_command", map[string]any{"cmd": "python3 run_audit.py"}, bigExec, false)

	// Subagent report event.
	subEvt := core.User("Subagent sub1 reports: finished audit")
	subEvt.ContextKind = "astral.subagent"

	f.append(t, "im1",
		core.Entry{Kind: core.EntryContext, Message: &obsMsg},
		core.Entry{Kind: core.EntryContext, Message: &ackMsg},
		sendCall, sendRes,
	)
	f.append(t, "im1",
		core.Entry{Kind: core.EntryContext, Message: &selfEcho},
		webCall, webRes,
	)
	f.append(t, "im1",
		execCall, execRes,
		core.Entry{Kind: core.EntryContext, Message: &subEvt},
	)

	// Ignored control-plane & reaction/image boilerplate never appear even in scope=all.
	for _, needle := range []string{"ignored-noise", "file-id=abc", "Telegram accepted"} {
		if hits := search(t, f, SearchRequest{Query: needle, Scope: "all"}).Hits; len(hits) != 0 {
			t.Fatalf("noise %q leaked into index: %+v", needle, hits)
		}
	}

	// Default scope=dialogue returns user observation + send_message (NOT self echo, NOT web_search).
	wms := search(t, f, SearchRequest{Query: "WMS 调研"})
	if len(wms.Hits) != 2 {
		t.Fatalf("expected 2 dialogue hits (user + send_message, no self echo), got %d: %+v", len(wms.Hits), wms.Hits)
	}
	var gotSender, gotSend bool
	for _, h := range wms.Hits {
		if h.Sender == "Alice" && h.Kind == "observation" {
			gotSender = true
		}
		if h.ToolName == "send_message" && h.Text == "WMS 调研结论：优先自研内核。" {
			gotSend = true
		}
	}
	if !gotSender || !gotSend {
		t.Fatalf("missing expected dialogue provenance: %+v", wms.Hits)
	}

	// web_search title is searchable in scope=tool, giant snippet is NOT in FTS, yet Read returns full text.
	webHits := search(t, f, SearchRequest{Query: "OpenWMS", Scope: "tool", ToolNames: []string{"web_search"}})
	if len(webHits.Hits) != 1 {
		t.Fatalf("expected web_search title hit: %+v", webHits.Hits)
	}
	if hits := search(t, f, SearchRequest{Query: "giant-hidden-web-snippet-only-in-body", Scope: "all"}).Hits; len(hits) != 0 {
		t.Fatalf("web_search body dump should not inflate FTS: %+v", hits)
	}
	readWeb, err := f.recall.Read(f.ctx, "agent", "im1", ReadRequest{Around: webHits.Hits[0].Ref, Before: intPtr(0), After: intPtr(0), Length: 4000})
	if err != nil || len(readWeb.Items) != 1 || !strings.Contains(readWeb.Items[0].Text, "giant-hidden-web-snippet-only-in-body") {
		t.Fatalf("lossless read failed for web_search: err=%v items=%+v", err, readWeb.Items)
	}

	// exec_command head and tail are both searchable, and full middle is readable losslessly.
	headHits := search(t, f, SearchRequest{Query: "HEAD_MARKER_ALPHA", ToolNames: []string{"exec_command"}})
	tailHits := search(t, f, SearchRequest{Query: "TAIL_MARKER_OMEGA", ToolNames: []string{"exec_command"}})
	if len(headHits.Hits) != 1 || len(tailHits.Hits) != 1 {
		t.Fatalf("expected head and tail matches: head=%d tail=%d", len(headHits.Hits), len(tailHits.Hits))
	}
	if hits := search(t, f, SearchRequest{Query: "MIDDLE_ONLY_SECRET", Scope: "all"}).Hits; len(hits) != 0 {
		t.Fatalf("middle of huge tool output should not bloat FTS: %+v", hits)
	}
	fullExec, err := f.recall.Read(f.ctx, "agent", "im1", ReadRequest{Around: headHits.Hits[0].Ref, Before: intPtr(0), After: intPtr(0), Offset: intPtr(0), Length: 16384})
	if err != nil || len(fullExec.Items) != 1 || !strings.Contains(fullExec.Items[0].Text, "MIDDLE_ONLY_SECRET") {
		t.Fatalf("lossless read failed for exec_command: err=%v", err)
	}

	// Subagent report is scope=event, absent from default dialogue search, visible in scope=event.
	if hits := search(t, f, SearchRequest{Query: "finished audit"}).Hits; len(hits) != 0 {
		t.Fatalf("event leaked into default dialogue scope: %+v", hits)
	}
	if hits := search(t, f, SearchRequest{Query: "finished audit", Scope: "event"}).Hits; len(hits) != 1 || hits[0].Role != "system" {
		t.Fatalf("event scope query failed: %+v", hits)
	}
}

func TestBM25RankingCamelCaseGroupingAndFilters(t *testing.T) {
	f := newFixture(t)
	saveSession := func(id, compID, cwd string) {
		f.session(t, id, "agent")
		var s domain.Session
		if err := f.store.Get(f.ctx, "sessions", id, &s); err != nil {
			t.Fatal(err)
		}
		s.ComputerID = compID
		s.CWD = cwd
		if err := f.store.Save(f.ctx, "sessions", &s.Meta, &s); err != nil {
			t.Fatal(err)
		}
	}
	saveSession("s_sparse", "comp-a", "/repo/alpha")
	saveSession("s_dense", "comp-a", "/repo/alpha/sub")
	saveSession("s_other", "comp-b", "/repo/beta")

	// s_sparse mentions target once inside a long message, more recently than s_dense.
	f.append(t, "s_dense",
		message(core.RoleUser, "调研 调研 调研 parseTokenBudget 算法"),
		message(core.RoleAssistant, "调研方案总结：parseTokenBudget 需要按上下文窗口切分。"),
		message(core.RoleAssistant, "第三条调研补充细节。"),
	)
	f.append(t, "s_sparse",
		message(core.RoleUser, strings.Repeat("无关背景填充句子很多字 ", 40)+"顺便提一句调研"),
	)
	f.append(t, "s_other",
		message(core.RoleUser, "另一个项目的调研"),
	)

	// Relevance order ranks dense match ahead of newer sparse match.
	rel := search(t, f, SearchRequest{Query: "调研", GroupBy: "session", MaxPerSession: 1, Limit: 10})
	if len(rel.Hits) != 3 {
		t.Fatalf("expected 3 grouped sessions, got %d: %+v", len(rel.Hits), rel.Hits)
	}
	if rel.Hits[0].SessionID != "s_dense" || rel.Hits[0].SessionMatchCount != 3 {
		t.Fatalf("expected s_dense ranked first with 3 matches, got %+v", rel.Hits[0])
	}

	// Grouped pagination returns every session once with max_per_session respected.
	var paged []Hit
	page := search(t, f, SearchRequest{Query: "调研", GroupBy: "session", MaxPerSession: 2, Limit: 2})
	paged = append(paged, page.Hits...)
	for page.NextCursor != "" {
		page = search(t, f, SearchRequest{Cursor: page.NextCursor, Limit: 2})
		paged = append(paged, page.Hits...)
	}
	if len(paged) != 4 {
		t.Fatalf("expected 2+1+1=4 grouped hits across pages, got %d: %+v", len(paged), paged)
	}

	// camelCase sub-token & prefix recall.
	if hits := search(t, f, SearchRequest{Query: "token budget"}).Hits; len(hits) != 2 {
		t.Fatalf("camelCase sub-token search failed: %+v", hits)
	}
	if hits := search(t, f, SearchRequest{Query: "parseTok"}).Hits; len(hits) != 2 {
		t.Fatalf("prefix search failed: %+v", hits)
	}

	// computer_id and cwd prefix filtering on both List and Search.
	listed, err := f.recall.List(f.ctx, "agent", ListRequest{ComputerID: "comp-a", CWD: "/repo/alpha"})
	if err != nil || len(listed.Items) != 2 {
		t.Fatalf("List computer_id/cwd filter failed: err=%v items=%+v", err, listed.Items)
	}
	cwdHits := search(t, f, SearchRequest{Query: "调研", CWD: "/repo/alpha/sub"})
	if len(cwdHits.Hits) != 3 || cwdHits.Hits[0].SessionID != "s_dense" {
		t.Fatalf("Search cwd filter failed: %+v", cwdHits.Hits)
	}
	compHits := search(t, f, SearchRequest{Query: "调研", ComputerID: "comp-b"})
	if len(compHits.Hits) != 1 || compHits.Hits[0].SessionID != "s_other" {
		t.Fatalf("Search computer_id filter failed: %+v", compHits.Hits)
	}
}

func TestOutlineViewsPairingSubagentAndLegacyEcho(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s1", "agent")
	var rec domain.Session
	if err := f.store.Get(f.ctx, "sessions", "s1", &rec); err != nil {
		t.Fatal(err)
	}
	rec.Source = "im"
	if err := f.store.Save(f.ctx, "sessions", &rec.Meta, &rec); err != nil {
		t.Fatal(err)
	}

	u1Meta, _ := json.Marshal(messages.Metadata{Source: "im", DisplayText: "第一个需求：排查登录失败", Sender: domain.Sender{Name: "Boss"}})
	u1 := core.Entry{Kind: core.EntryContext, Message: &core.Message{Role: core.RoleUser, ContextKind: "im.observation", Metadata: u1Meta, Content: core.Text("<m>u1</m>")}}
	c1, r1 := toolPair("s1", "a1", "call_exec", "exec_command", map[string]any{"cmd": "grep -rn auth internal/"}, "exit 1: auth token expired", true)
	c2, r2 := toolPair("s1", "a2", "call_spawn", "spawn_agent", map[string]any{"name": "investigator", "task": "Deep dive auth"}, `{"session_id":"child_99","name":"investigator"}`, false)
	cSend, rSend := toolPair("s1", "a3", "call_send", "send_message", map[string]any{"text": "已定位：是 token 过期导致。"}, `{"ok":true}`, false)
	// Legacy IM echo without Self=true arriving 1s after send_message.
	echoMeta, _ := json.Marshal(messages.Metadata{Source: "im", DisplayText: "已定位：是 token 过期导致。"})
	legacyEcho := core.Entry{Kind: core.EntryContext, Message: &core.Message{Role: core.RoleUser, ContextKind: "im.observation", Metadata: echoMeta, Content: core.Text("<m>echo</m>")}}
	u2Meta, _ := json.Marshal(messages.Metadata{Source: "im", DisplayText: "第二个需求：更新文档", Sender: domain.Sender{Name: "Boss"}})
	u2 := core.Entry{Kind: core.EntryContext, Message: &core.Message{Role: core.RoleUser, ContextKind: "im.observation", Metadata: u2Meta, Content: core.Text("<m>u2</m>")}}

	var entries []core.Entry
	entries = append(entries, f.append(t, "s1", u1, c1, r1)...)
	entries = append(entries, f.append(t, "s1", c2, r2)...)
	entries = append(entries, f.append(t, "s1", cSend, rSend, legacyEcho, u2)...)

	// 1. steps view: pairs tool_call+tool_result, extracts child_session_id, folds send_message result, shows ERR.
	steps, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "steps"})
	if err != nil {
		t.Fatal(err)
	}
	// Expected: u1, exec_command(paired), spawn_agent(paired), send_message(paired), legacyEcho(kept in steps or ok), u2.
	// Note: in steps view legacyEcho is not dropped, so check key paired items explicitly.
	var sawExec, sawSpawn, sawSend bool
	var execResultRef string
	for _, it := range steps.Items {
		switch it.ToolName {
		case "exec_command":
			sawExec = true
			execResultRef = it.ResultRef
			if !it.IsError || !strings.Contains(it.Preview, "ERR:") || it.ResultRef == "" || it.ResultChars == 0 {
				t.Fatalf("exec_command pairing mismatch: %+v", it)
			}
		case "spawn_agent":
			sawSpawn = true
			if it.ChildSessionID != "child_99" || !strings.Contains(it.Preview, "investigator:") {
				t.Fatalf("spawn_agent pairing mismatch: %+v", it)
			}
		case "send_message":
			sawSend = true
			if it.Kind != "dialogue" || it.ResultRef == "" {
				t.Fatalf("send_message pairing mismatch: %+v", it)
			}
		}
	}
	if !sawExec || !sawSpawn || !sawSend {
		t.Fatalf("missing paired items in steps view: %+v", steps.Items)
	}

	// 2. user view: skips tools and suppresses legacy self-echo!
	userView, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "user"})
	if err != nil {
		t.Fatal(err)
	}
	if len(userView.Items) != 2 || !strings.Contains(userView.Items[0].Preview, "第一个需求") || !strings.Contains(userView.Items[1].Preview, "第二个需求") {
		t.Fatalf("user view should contain only 2 real user messages (no legacy echo): %+v", userView.Items)
	}

	// 3. dialogue view: user messages + send_message, no tool steps, no legacy echo.
	dlgView, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "dialogue"})
	if err != nil {
		t.Fatal(err)
	}
	if len(dlgView.Items) != 3 || dlgView.Items[1].ToolName != "send_message" {
		t.Fatalf("dialogue view mismatch: %+v", dlgView.Items)
	}

	// 4. around pointing to a paired tool_result centers properly and allows full Read.
	zero, one := 0, 1
	aroundRes, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "steps", Around: execResultRef, BeforeCount: &zero, AfterCount: &one})
	if err != nil {
		t.Fatal(err)
	}
	if len(aroundRes.Items) != 2 || aroundRes.Items[0].ToolName != "exec_command" || aroundRes.Items[1].ToolName != "spawn_agent" {
		t.Fatalf("around paired tool_result failed: %+v", aroundRes.Items)
	}
	readRes, err := f.recall.Read(f.ctx, "agent", "s1", ReadRequest{Around: execResultRef, Before: intPtr(0), After: intPtr(0)})
	if err != nil || len(readRes.Items) != 1 || !strings.Contains(readRes.Items[0].Text, "auth token expired") {
		t.Fatalf("Read via outline ResultRef failed: err=%v items=%+v", err, readRes.Items)
	}

	// 5. Time range + cursor pagination.
	after := entries[0].Time.Add(-time.Millisecond)
	before := entries[len(entries)-1].Time
	ranged, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "dialogue", After: &after, Before: &before, Limit: 1})
	if err != nil || len(ranged.Items) != 1 || ranged.NewerCursor == "" {
		t.Fatalf("time-range outline page 1 failed: err=%v page=%+v", err, ranged)
	}
	page2, err := f.recall.Outline(f.ctx, "agent", "s1", OutlineRequest{View: "dialogue", Cursor: ranged.NewerCursor, Limit: 2})
	if err != nil || len(page2.Items) != 2 || page2.Items[0].ToolName != "send_message" {
		t.Fatalf("time-range outline page 2 failed: err=%v page=%+v", err, page2)
	}

	// 6. Foreign agent rejected.
	if _, err := f.recall.Outline(f.ctx, "other", "s1", OutlineRequest{}); err == nil {
		t.Fatal("foreign agent outline should fail")
	}
}

func TestV1DatabaseRebuildsAutomaticallyToV2(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s1", "agent")
	f.append(t, "s1", message(core.RoleUser, "旧版本索引自动重建测试"))

	// Simulate an existing v1 recall.db on disk before Service opens it.
	path := filepath.Join(f.store.Directory, "recall.db")
	rawDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rawDB.Exec(`CREATE TABLE legacy_marker(x INT); PRAGMA user_version = 1;`); err != nil {
		t.Fatal(err)
	}
	if err = rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	// First search must transparently drop v1, create v2, backfill, and return hits.
	page := search(t, f, SearchRequest{Query: "自动重建"})
	if len(page.Hits) != 1 {
		t.Fatalf("expected 1 hit after v1->v2 rebuild: %+v", page)
	}
	db, release, err := f.recall.acquireDatabase(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var version int
	if err = db.QueryRowContext(f.ctx, "PRAGMA user_version").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if version != recallSchemaVersion {
		t.Fatalf("expected user_version=%d, got %d", recallSchemaVersion, version)
	}
	var legacyCount int
	if err = db.QueryRowContext(f.ctx, `SELECT count(*) FROM sqlite_master WHERE name='legacy_marker'`).Scan(&legacyCount); err != nil {
		t.Fatal(err)
	}
	if legacyCount != 0 {
		t.Fatalf("legacy v1 table survived rebuild: %d", legacyCount)
	}
	_ = fmt.Sprintf("rebuilt cleanly to v%d", version)
}

func TestOutlineParallelInterleavedCrossPageAndAroundToolResult(t *testing.T) {
	f := newFixture(t)
	f.session(t, "par", "agent")

	u0 := message(core.RoleUser, "并行执行三项检查")
	tc1 := core.ToolCall{ID: "c1", Name: "exec_command", Arguments: json.RawMessage(`{"cmd":"check-1"}`)}
	tc2 := core.ToolCall{ID: "c2", Name: "exec_command", Arguments: json.RawMessage(`{"cmd":"check-2"}`)}
	tc3 := core.ToolCall{ID: "c3", Name: "spawn_agent", Arguments: json.RawMessage(`{"name":"worker","task":"inspect"}`)}
	parCall := core.Entry{
		ID:   "asst_par",
		Kind: core.EntryMessage,
		Message: &core.Message{
			Role:         core.RoleAssistant,
			FinishReason: core.FinishToolCalls,
			Content: []core.Content{
				{Type: "tool_call", ToolCall: &tc1},
				{Type: "tool_call", ToolCall: &tc2},
				{Type: "tool_call", ToolCall: &tc3},
			},
		},
	}
	// Results arrive interleaved (c2 first with error, then c1, then c3 with child_session_id).
	mkRes := func(tc core.ToolCall, body string, isErr bool) core.Entry {
		return core.Entry{
			Kind: core.EntryToolResult,
			Tool: &core.ToolRecord{
				Invocation: core.Invocation{SessionID: "par", AssistantID: "asst_par", ExecutionID: "exec_" + tc.ID, Call: tc},
				Result:     &core.ToolResult{Content: core.Text(body), Outcome: core.OutcomeSucceeded, IsError: isErr},
			},
		}
	}
	r2 := mkRes(tc2, "check-2 failed: exit 1", true)
	r1 := mkRes(tc1, "check-1 ok", false)
	r3 := mkRes(tc3, `{"session_id":"child_par_3","name":"worker"}`, false)
	aEnd := message(core.RoleAssistant, "全部检查汇总完成。")

	eU0 := f.append(t, "par", u0)[0]
	eBatch := f.append(t, "par", parCall, r2, r1, r3)
	_ = f.append(t, "par", aEnd)

	// 1. Forward pagination (limit=2) across parallel/interleaved tool calls must
	// visit every step exactly once with all results paired.
	start := eU0.Time.Add(-time.Millisecond)
	var forward []OutlineItem
	page, err := f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", After: &start, Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	forward = append(forward, page.Items...)
	for page.NewerCursor != "" {
		page, err = f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Cursor: page.NewerCursor, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		forward = append(forward, page.Items...)
		if len(forward) > 10 {
			t.Fatalf("forward pagination looped: %+v", forward)
		}
	}
	if len(forward) != 5 {
		t.Fatalf("expected 5 steps (u0, c1, c2, c3, aEnd), got %d: %+v", len(forward), forward)
	}
	if forward[1].Preview != "check-1" || forward[1].ResultRef == "" || forward[1].IsError {
		t.Fatalf("c1 pairing mismatch: %+v", forward[1])
	}
	if !strings.HasPrefix(forward[2].Preview, "check-2 | ERR:") || !forward[2].IsError || forward[2].ResultRef == "" {
		t.Fatalf("c2 pairing mismatch: %+v", forward[2])
	}
	if forward[3].ToolName != "spawn_agent" || forward[3].ChildSessionID != "child_par_3" || forward[3].ResultRef == "" {
		t.Fatalf("c3 pairing mismatch: %+v", forward[3])
	}

	// 2. Backward pagination (limit=2) produces the exact same 5 steps with all results paired.
	var chunks [][]OutlineItem
	page, err = f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	chunks = append(chunks, page.Items)
	for page.OlderCursor != "" {
		page, err = f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Cursor: page.OlderCursor, Limit: 2})
		if err != nil {
			t.Fatal(err)
		}
		chunks = append(chunks, page.Items)
		if len(chunks) > 10 {
			t.Fatalf("backward pagination looped")
		}
	}
	var backward []OutlineItem
	for i := len(chunks) - 1; i >= 0; i-- {
		backward = append(backward, chunks[i]...)
	}
	if len(backward) != 5 {
		t.Fatalf("backward pagination expected 5 steps, got %d: %+v", len(backward), backward)
	}
	for i := range forward {
		if backward[i].Ref != forward[i].Ref || backward[i].ResultRef != forward[i].ResultRef {
			t.Fatalf("step %d differs between forward and backward paging:\nforward=%+v\nbackward=%+v", i, forward[i], backward[i])
		}
	}

	// 3. around=<tool_result_ref> with before_count=0, after_count=0 still resolves to
	// the paired tool_call step (both call Preview and ResultRef populated).
	zero, one := 0, 1
	c1ResRef := forward[1].ResultRef
	c2ResRef := forward[2].ResultRef
	aroundZero, err := f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Around: c1ResRef, BeforeCount: &zero, AfterCount: &zero})
	if err != nil {
		t.Fatal(err)
	}
	if len(aroundZero.Items) != 1 || aroundZero.Items[0].Preview != "check-1" || aroundZero.Items[0].ResultRef != c1ResRef {
		t.Fatalf("around tool_result (0,0) failed to pair: %+v", aroundZero.Items)
	}
	aroundMid, err := f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Around: c2ResRef, BeforeCount: &one, AfterCount: &one})
	if err != nil {
		t.Fatal(err)
	}
	if len(aroundMid.Items) != 3 || aroundMid.Items[0].Preview != "check-1" || aroundMid.Items[2].ChildSessionID != "child_par_3" {
		t.Fatalf("around interleaved c2 (1,1) failed: %+v", aroundMid.Items)
	}

	// 4. Time range ending between tool_call and its tool_results still attaches results.
	cutBefore := eBatch[1].Time // eBatch[0] is parCall, eBatch[1] is r2
	ranged, err := f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", After: &start, Before: &cutBefore, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(ranged.Items) != 4 || ranged.Items[1].ResultRef == "" || ranged.Items[2].ResultRef == "" || ranged.Items[3].ChildSessionID != "child_par_3" {
		t.Fatalf("time-range cross-boundary pairing failed: %+v", ranged.Items)
	}

	// 5. Shared-fork isolation: a sibling branch forked at u0 with a colliding
	// call_id="c1" must pair only with its own branch's tool_result, never parent's.
	f.fork(t, "par", "fork_sibling", eU0.ID)
	sibCall, sibRes := toolPair("fork_sibling", "sib_asst", "c1", "exec_command", map[string]any{"cmd": "sib-check"}, "sibling-only-error", true)
	f.append(t, "fork_sibling", sibCall, sibRes)
	parAfter, err := f.recall.Outline(f.ctx, "agent", "par", OutlineRequest{View: "steps", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if parAfter.Items[1].IsError || strings.Contains(parAfter.Items[1].Preview, "sibling-only-error") {
		t.Fatalf("parent attached sibling branch tool_result: %+v", parAfter.Items[1])
	}
	sibOut, err := f.recall.Outline(f.ctx, "agent", "fork_sibling", OutlineRequest{View: "steps", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(sibOut.Items) != 2 || !sibOut.Items[1].IsError || !strings.Contains(sibOut.Items[1].Preview, "sibling-only-error") {
		t.Fatalf("sibling failed to pair its own branch tool_result: %+v", sibOut.Items)
	}
}

func TestGroupedSearchDoesNotTruncateBehindFalsePositivesAndPrefixContract(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s_fp", "agent")

	// 12 FTS false positives for phrase "error timeout" + 1 real consecutive phrase hit.
	for i := range 12 {
		f.append(t, "s_fp", message(core.RoleAssistant, fmt.Sprintf("error report #%d: unrelated notes before timeout recovery", i)))
	}
	f.append(t, "s_fp", message(core.RoleAssistant, "root cause confirmed: error timeout on upstream socket"))

	phrasePage := search(t, f, SearchRequest{Query: "error timeout", Match: "phrase", GroupBy: "session", MaxPerSession: 1, Limit: 10})
	if len(phrasePage.Hits) != 1 || !strings.Contains(phrasePage.Hits[0].Text, "error timeout on upstream socket") {
		t.Fatalf("grouped phrase search truncated real hit behind false positives: %+v", phrasePage.Hits)
	}

	// 12 lowercase false positives + 1 case-sensitive "Needle" hit.
	for i := range 12 {
		f.append(t, "s_fp", message(core.RoleAssistant, fmt.Sprintf("lowercase needle entry %d", i)))
	}
	f.append(t, "s_fp", message(core.RoleAssistant, "exact uppercase Needle match"))
	csPage := search(t, f, SearchRequest{Query: "Needle", CaseSensitive: true, GroupBy: "session", MaxPerSession: 1, Limit: 10})
	if len(csPage.Hits) != 1 || !strings.Contains(csPage.Hits[0].Text, "exact uppercase Needle match") {
		t.Fatalf("grouped case-sensitive search truncated real hit: %+v", csPage.Hits)
	}

	// Verify explicit FTS recall contract: word prefix, camelCase sub-tokens, and
	// 2+ char CJK substrings match; arbitrary mid-word ASCII suffixes do not.
	f.append(t, "s_fp", message(core.RoleAssistant, "authentication parseTokenBudget 认证系统"))
	for _, q := range []string{"auth", "authenticat", "token", "budget", "证系", "认"} {
		if hits := search(t, f, SearchRequest{Query: q}).Hits; len(hits) == 0 {
			t.Fatalf("expected query %q to match per contract", q)
		}
	}
	if hits := search(t, f, SearchRequest{Query: "tication"}).Hits; len(hits) != 0 {
		t.Fatalf("mid-word ASCII suffix %q unexpectedly matched word-prefix FTS: %+v", "tication", hits)
	}
}
