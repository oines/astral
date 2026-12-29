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
	const id = "w_1"
	if _, err := p.Harness.WorkGraph.Execute(p.Context, p.Agent.ID, p.Session.ID, "test", workgraph.Args{Op: "add", Title: &title}); err != nil {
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
	call("", &workgraph.WorkAction{Op: "clear", IfRevision: page.Revision})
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

	for _, query := range []string{"?history=true", "?at=1", "?after=2026-01-01", "?before=2026-02-01", "?filter=pinned", "?filter=running", "?filter=archived"} {
		resp := request(t, p.Context, srv, "GET", path+query, nil, true)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("GET %s returned %s", query, resp.Status)
		}
	}
	for _, body := range []string{
		`{"op":"pin","ids":["w_1"]}`, `{"op":"unpin","ids":["w_1"]}`,
		`{"op":"update","ids":["w_1"],"title":"rewritten"}`,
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
