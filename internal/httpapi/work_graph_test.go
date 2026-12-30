package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"testing"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/testkit"
	"github.com/oines/astral/internal/workgraph"
)

func TestWorkGraphOwnerSurface(t *testing.T) {
	p := testkit.New(t, 1, func(context.Context, int, map[string]any) any { return testkit.Text("done") })
	_, srv := apiFixture(t, p)
	path := "/api/v1/agents/" + p.Agent.ID + "/work-graph"
	call := func(query string, action *workgraph.WorkAction) workgraph.WorkPage {
		t.Helper()
		method := "GET"
		var buf bytes.Buffer
		if action != nil {
			method = "POST"
			buf.Write(testkit.JSON(action))
		}
		resp := request(t, p.Context, srv, method, path+query, &buf, true)
		defer resp.Body.Close()
		var page workgraph.WorkPage
		if resp.StatusCode != 200 {
			var problem domain.Error
			_ = json.NewDecoder(resp.Body).Decode(&problem)
			t.Fatalf("%s %+v: %s %v", query, action, resp.Status, problem)
		}
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	resp := request(t, p.Context, srv, http.MethodGet, path, nil, false)
	resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Fatal("anonymous work graph access")
	}
	title := "验证离线修改"
	note := "两个设备都离线时的修改"
	const id = "w_1"
	if _, err := p.Harness.WorkGraph.Execute(p.Context, p.Agent.ID, p.Session.ID, "test", workgraph.Args{Op: "add", Title: &title, Note: &note}); err != nil {
		t.Fatal(err)
	}
	page := call("?limit=1&filter=all", nil)
	if len(page.Nodes) != 1 || page.Nodes[0].ID != id {
		t.Fatalf("graph=%+v", page)
	}
	msg, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: "steer", Text: "run again", WorkRefs: []string{id}})
	if err != nil || msg.InputID != "steer" {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	if err = p.Harness.SyncWorkSources(p.Context, p.Session.ID); err != nil {
		t.Fatal(err)
	}
	page = call("?input_id=steer&session_id="+p.Session.ID, nil)
	if len(page.Nodes) != 1 || len(page.Sources) == 0 || !slices.Contains(page.Sources[0].Refs, id) {
		t.Fatalf("reverse: %+v", page)
	}
	entry := page.Sources[0].EntryID
	resp = request(t, p.Context, srv, "GET", "/api/v1/sessions/"+p.Session.ID+"/timeline?trace=true&around_entry="+entry, nil, true)
	defer resp.Body.Close()
	var original gateway.HistoryPage
	if err = json.NewDecoder(resp.Body).Decode(&original); err != nil {
		t.Fatal(err)
	}
	hit := false
	for _, e := range original.Entries {
		if e.ID != entry || e.Message == nil {
			continue
		}
		var meta struct {
			WorkRefs []string `json:"work_refs"`
		}
		if json.Unmarshal(e.Message.Metadata, &meta) == nil && slices.Equal(meta.WorkRefs, []string{id}) {
			hit = true
		}
	}
	if !hit {
		t.Fatalf("missing original at %q in %+v", entry, original)
	}
	outline := call("?view=map&filter=active&q=两个设备", nil)
	if len(outline.Sources) != 0 || len(outline.Nodes) != 1 || outline.Nodes[0].ID != id || outline.Nodes[0].Title != title ||
		outline.Nodes[0].Note != "" || outline.Nodes[0].EntryID != "" || outline.Nodes[0].ExecutionID != "" {
		t.Fatalf("unexpected map %+v", outline)
	}
	if detail := call("?ids="+id, nil); len(detail.Nodes) != 1 || detail.Nodes[0].Note != note || len(detail.Sources) == 0 {
		t.Fatalf("details missing from full view %+v", detail)
	}
	page = call("", &workgraph.WorkAction{Op: "delete", IDs: []string{id}})
	if len(page.Nodes) != 1 || page.Nodes[0].DeletedAt == nil {
		t.Fatal(page)
	}
	for _, query := range []string{"", "?filter=active", "?filter=all", "?q=离线"} {
		if rows := call(query, nil).Nodes; len(rows) != 0 {
			t.Fatalf("trash appeared in %s: %+v", query, rows)
		}
	}
	if rows := call("?filter=trash&q=离线", nil).Nodes; len(rows) != 1 || rows[0].ID != id {
		t.Fatal("missing from trash", rows)
	}
	page = call("", &workgraph.WorkAction{Op: "restore", IDs: []string{id}})
	if len(call("?filter=trash", nil).Nodes) != 0 || len(page.Nodes) != 1 || page.Nodes[0].DeletedAt != nil {
		t.Fatal("still in trash after restore")
	}
	clear := &workgraph.WorkAction{Op: "clear", Key: "clear-all", IfRevision: page.Revision}
	for range 2 {
		if result := call("", clear); !slices.Equal(result.AffectedIDs, []string{id}) || len(result.Nodes) != 0 {
			t.Fatalf("undo targets for clear: %+v", result)
		}
	}
	if len(call("?filter=trash", nil).Nodes) != 1 {
		t.Fatal("clear did not keep recoverable record")
	}
	if _, err := p.CoreStore.LookupInput(p.Context, p.Session.ID, "steer"); err != nil {
		t.Fatal(err)
	}
	call("", &workgraph.WorkAction{Op: "restore", IDs: []string{id}})
	if rows := call("", nil).Nodes; len(rows) != 1 || rows[0].ID != id || rows[0].DeletedAt != nil || rows[0].Title != title {
		t.Fatal("restore lost work", rows)
	}

	for _, query := range []string{"?view=unknown", "?view=map&anchor=w_1", "?history=true", "?at=1", "?after=2026-01-01", "?before=2026-02-01", "?filter=pinned", "?filter=running", "?filter=archived"} {
		resp := request(t, p.Context, srv, "GET", path+query, nil, true)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s returned %s", query, resp.Status)
		}
	}
	for _, body := range []string{
		`{"op":"pin","ids":["w_1"]}`, `{"op":"unpin","ids":["w_1"]}`,
		`{"op":"update","ids":["w_1"],"title":"rewritten"}`,
		`{"op":"empty_trash"}`, `{"op":"empty_trash","ids":["w_1"],"if_revision":1}`,
		`{"op":"preview","ids":["w_1"]}`, `{"op":"branch","ids":["w_1"],"if_revision":5}`,
		`{"op":"archive","ids":["w_1"]}`, `{"op":"trash","ids":["w_1"]}`, `{"op":"recover","ids":["w_1"]}`,
		`{"op":"delete","ids":["w_1"],"if_version":5}`, `{"op":"delete","ids":["w_1"],"reason":"old"}`,
	} {
		resp := request(t, p.Context, srv, "POST", path, bytes.NewBufferString(body), true)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("POST %s returned %s", body, resp.Status)
		}
	}
	if rows := call("", nil).Nodes; len(rows) != 1 || rows[0].Title != title {
		t.Fatal("invalid operation changed work", rows)
	}
	call("", &workgraph.WorkAction{Op: "delete", IDs: []string{id}})
	call("", &workgraph.WorkAction{Op: "purge", IDs: []string{id}})
	if len(call("?filter=trash", nil).Nodes) != 0 || len(call("", nil).Nodes) != 0 {
		t.Fatal("purged work still visible")
	}
	for _, name := range []string{"first", "second", "keep"} {
		if _, err := p.Harness.WorkGraph.Execute(p.Context, p.Agent.ID, p.Session.ID, name, workgraph.Args{Op: "add", Title: &name}); err != nil {
			t.Fatal(err)
		}
	}
	selected := &workgraph.WorkAction{Op: "delete", IDs: []string{"w_2", "w_3"}, IDsOnly: true, Key: "move"}
	for range 2 {
		if result := call("", selected); len(result.AffectedIDs) != 2 || len(result.Nodes) != 0 {
			t.Fatalf("unexpected selection receipt: %+v", result)
		}
	}
	selected.IDsOnly = false
	if result := call("", selected); len(result.Nodes) != 2 {
		t.Fatalf("retry with full receipt: %+v", result)
	}
	trash := call("?view=map&filter=trash", nil)
	if len(trash.Nodes) != 2 || trash.Nodes[0].DeleteBatch == 0 || trash.Nodes[0].DeleteBatch != trash.Nodes[1].DeleteBatch {
		t.Fatalf("missing delete batch: %+v", trash)
	}
	filtered := call("?filter=trash&q=first", nil)
	if len(filtered.Nodes) != 1 {
		t.Fatal("expected one filtered result")
	}
	call("", &workgraph.WorkAction{Op: "empty_trash", IfRevision: filtered.Revision, Key: "empty"})
	if len(call("?filter=trash", nil).Nodes) != 0 {
		t.Fatal("empty trash left hidden records")
	}
	if rows := call("", nil).Nodes; len(rows) != 1 || rows[0].Title != "keep" {
		t.Fatal("empty trash changed active work", rows)
	}
	if _, err := p.CoreStore.LookupInput(p.Context, p.Session.ID, "steer"); err != nil {
		t.Fatal("purge removed original message", err)
	}
}

func TestWorkOriginalCentersAppliedInputAndTool(t *testing.T) {
	p := testkit.New(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		if n == 1 {
			return testkit.Tool("work", map[string]any{"op": "add", "title": "保留两份副本"})
		}
		return testkit.Text("done")
	})
	ctx := p.Context
	id := p.Session.ID
	if _, err := p.Harness.Submit(ctx, id, harness.InputRequest{ID: "original", Text: "两端都要保留"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, id)
	n, err := p.Store.WorkNode(ctx, p.Agent.ID, "w_1")
	if err != nil || n.ExecutionID == "" {
		t.Fatalf("expected a creation receipt: %v", err)
	}
	_, srv := apiFixture(t, p)
	for _, ref := range []string{"original", n.ExecutionID} {
		resp := request(t, ctx, srv, "GET", "/api/v1/sessions/"+id+"/timeline?trace=true&around_reference="+ref+"&limit=1", nil, true)
		var page gateway.HistoryPage
		if err = json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		found := false
		for _, e := range page.Entries {
			if e.SessionID == id && (e.InputID == ref && e.Message != nil || e.Tool != nil && e.Tool.Invocation.ExecutionID == ref) {
				found = true
			}
		}
		if !found {
			t.Fatalf("missing original for %s (HTTP %d)", ref, resp.StatusCode)
		}
	}
	for _, query := range []string{"around_reference=original", "trace=true&around_entry=m&around_reference=original", "trace=true&around_reference=other"} {
		resp := request(t, ctx, srv, "GET", "/api/v1/sessions/"+id+"/timeline?"+query, nil, true)
		resp.Body.Close()
		if resp.StatusCode != 400 && resp.StatusCode != 404 {
			t.Fatalf("accepted invalid target %s: %d", query, resp.StatusCode)
		}
	}
}

func TestWorkOriginalCentersChildAssignment(t *testing.T) {
	const task = "检查 <草稿> 与已提交内容的差异"
	p := testkit.New(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		if n == 1 {
			return testkit.Tool("spawn_agent", map[string]string{"name": "验证", "task": task, "work_title": "草稿同步"})
		}
		return testkit.Text("done")
	})
	_, srv := apiFixture(t, p)
	ctx := p.Context
	if _, err := p.Harness.Submit(ctx, p.Session.ID, harness.InputRequest{ID: "start", Text: "委派验证"}); err != nil {
		t.Fatal(err)
	}
	var src domain.WorkSource
	testkit.Await(t, ctx, func() bool {
		rows, err := p.Store.WorkSources(ctx, p.Agent.ID, domain.WorkQuery{WorkID: "w_1", Limit: 8})
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.Kind == "delegation" {
				src = row
				return true
			}
		}
		return false
	})
	p.Idle(t, src.SessionID)
	read := func(query string) gateway.HistoryPage {
		t.Helper()
		resp := request(t, ctx, srv, "GET", "/api/v1/sessions/"+src.SessionID+"/timeline?trace=true&limit=60"+query, nil, true)
		defer resp.Body.Close()
		var page gateway.HistoryPage
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("timeline %s: %s", query, resp.Status)
		}
		if err := json.NewDecoder(resp.Body).Decode(&page); err != nil {
			t.Fatal(err)
		}
		return page
	}
	var answer string
	for _, entry := range read("").Entries {
		if entry.ID == src.EntryID {
			t.Fatal("ordinary trace exposed the internal instruction")
		}
		if entry.Message != nil && entry.Message.Role == "assistant" {
			answer = entry.ID
		}
	}
	if answer == "" {
		t.Fatal("missing reply")
	}
	for _, entry := range read("&around_entry=" + answer).Entries {
		if entry.ID == src.EntryID {
			t.Fatal("opening a neighboring reply exposed the instruction")
		}
	}
	for _, query := range []string{"&around_entry=" + src.EntryID, "&around_reference=" + src.InputID} {
		found := 0
		for _, entry := range read(query).Entries {
			if entry.ID != src.EntryID {
				continue
			}
			found++
			m := entry.Message
			if entry.SessionID != src.SessionID || entry.InputID != src.InputID || m == nil || m.ContextKind != "astral.subagent_instruction" || m.Role != "user" {
				t.Fatalf("wrong child assignment for %s", query)
			}
			var meta map[string]string
			if json.Unmarshal(m.Metadata, &meta) != nil || meta["display_text"] != task || meta["work_id"] != src.WorkID || meta["parent_session_id"] != "" {
				t.Fatalf("incorrect public assignment metadata: %s", m.Metadata)
			}
			for _, part := range m.Content {
				if part.Text != "" {
					t.Fatal("model assignment envelope leaked into the transcript")
				}
			}
		}
		if found != 1 {
			t.Errorf("expected one child assignment for %s, got %d", query, found)
		}
	}
}

func TestWorkGraphSwitchRejectsHiddenOwnerActionsAndRestoresRecords(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("unexpected model request")
		return testkit.Text("no")
	})
	_, srv := apiFixture(t, p)
	path := "/api/v1/agents/" + p.Agent.ID + "/work-graph"
	title := "Preserve me"
	if _, err := p.Harness.WorkGraph.Execute(p.Context, p.Agent.ID, p.Session.ID, "record", workgraph.Args{Op: "add", Title: &title}); err != nil {
		t.Fatal(err)
	}
	save := func(disabled bool) {
		t.Helper()
		bot := p.Agent
		if err := p.Store.Get(p.Context, "agents", p.Agent.ID, &bot); err != nil {
			t.Fatal(err)
		}
		bot.WorkGraphDisabled = disabled
		res := request(t, p.Context, srv, http.MethodPost, "/api/v1/agents", bytes.NewReader(testkit.JSON(bot)), true)
		defer res.Body.Close()
		var saved domain.Agent
		if res.StatusCode != http.StatusOK || json.NewDecoder(res.Body).Decode(&saved) != nil || saved.WorkGraphDisabled != disabled {
			t.Fatalf("save disabled=%v: %s", disabled, res.Status)
		}
	}
	save(true)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		resp := request(t, p.Context, srv, method, path, bytes.NewBufferString(`{"op":"delete","ids":["w_1"]}`), true)
		resp.Body.Close()
		if resp.StatusCode != http.StatusNotFound {
			t.Errorf("hidden %s: %s", method, resp.Status)
		}
	}
	save(false)
	resp := request(t, p.Context, srv, http.MethodGet, path, nil, true)
	defer resp.Body.Close()
	var restored workgraph.WorkPage
	if err := json.NewDecoder(resp.Body).Decode(&restored); err != nil || len(restored.Nodes) != 1 || restored.Nodes[0].Title != title {
		t.Fatalf("lost graph: %v %+v", err, restored)
	}
}
