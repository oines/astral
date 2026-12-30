package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/recall"
	"github.com/oines/astral/internal/testkit"
	"github.com/oines/astral/internal/workgraph"
)

func TestWorkAnchorRoundTripAndRevocation(t *testing.T) {
	p := testkit.New(t, 1, func(context.Context, int, map[string]any) any { return testkit.Text("keep both edits") })
	h := p.Harness
	ctx := p.Context
	g := NewRuntime(h, channels.New(p.Store, h))
	p.Hub.Gateway = g.Handle
	bound, err := p.Hub.Bind(ctx, p.Agent.ID, p.Session.ID, p.Agent.DefaultComputerID, "")
	if err != nil {
		t.Fatal(err)
	}
	client := testkit.ComputerAPI(t, p, bound)
	call := func(path string, input, out any, status int) {
		t.Helper()
		method := "GET"
		var body []byte
		if input != nil {
			method = "POST"
			body = testkit.JSON(input)
		}
		req, err := http.NewRequestWithContext(ctx, method, bound.APIURL+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if input != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		if response.StatusCode != status {
			t.Fatalf("unexpected %s for %s", response.Status, path)
		}
		if out != nil {
			if err = json.NewDecoder(response.Body).Decode(out); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = h.Submit(ctx, p.Session.ID, harness.InputRequest{ID: "initial", Text: "keep both versions"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	var loc recall.WorkLocation
	call("/v1/work-anchors/"+workgraph.AnchorID("u", p.Session.ID, "initial"), nil, &loc, 200)
	var page recall.HistoryPage
	call(loc.ReadURL+"&before=0&after=0", nil, &page, 200)
	if len(page.Items) != 1 || page.Items[0].Text != "keep both versions" {
		t.Fatalf("unexpected anchor: %+v", page)
	}
	other, err := h.CreateSession(ctx, p.Agent.ID, "feature branch")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = h.Submit(ctx, other.ID, harness.InputRequest{ID: "second", Text: "a unique conflict fixture"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, other.ID)
	count := p.Requests.Load()
	var results recall.SearchPage
	search := map[string]any{"query": "conflict fixture", "session_ids": []string{other.ID}}
	call("/v1/sessions/search", search, &results, 200)
	if len(results.Hits) != 1 {
		t.Fatalf("missing search hit %+v", results)
	}
	var cited WorkAnchor
	call("/v1/work-anchors", CiteHistory{Ref: results.Hits[0].Ref}, &cited, 200)
	if !strings.HasPrefix(cited.ID, "e_") {
		t.Fatal("expected an entry handle")
	}
	call("/v1/work-anchors/"+cited.ID, nil, &loc, 200)
	if loc.SessionID != other.ID {
		t.Fatal("citation changed branch")
	}
	title := "decision"
	if _, err = h.WorkGraph.Execute(ctx, p.Agent.ID, p.Session.ID, "exec", workgraph.Args{Op: "add", Title: &title, Refs: &[]string{cited.ID}}); err != nil {
		t.Fatal(err)
	}
	const id = "w_1"
	call("/v1/sessions/search", search, &results, 200)
	if len(results.Hits) != 1 || !slices.Contains(results.Hits[0].WorkIDs, id) {
		t.Fatalf("missing reverse link: %+v", results)
	}
	var outline recall.OutlinePage
	call("/v1/sessions/"+other.ID+"/outline?around="+url.QueryEscape(loc.Ref), nil, &outline, 200)
	if !slices.ContainsFunc(outline.Items, func(i recall.OutlineItem) bool { return slices.Contains(i.WorkIDs, id) }) {
		t.Fatal("outline missing work reference")
	}
	// A live command must lose the routes and reverse links on disable, but
	// ordinary Recall and existing graph evidence survive the round trip.
	p.Agent.WorkGraphDisabled = true
	if err := h.UpdateAgent(ctx, &p.Agent); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/v1/openapi.json", "/v1/capabilities/history", "/v1/capabilities/environment", "/v1/context"} {
		var doc json.RawMessage
		call(path, nil, &doc, 200)
		assertNoGraphDiscovery(t, path, doc)
	}
	call("/v1/work-anchors/"+cited.ID, nil, nil, 404)
	call("/v1/work-anchors", CiteHistory{Ref: loc.Ref}, nil, 404)
	var plain recall.SearchPage
	call("/v1/sessions/search", search, &plain, 200)
	if len(plain.Hits) != 1 || len(plain.Hits[0].WorkIDs) != 0 {
		t.Fatalf("unexpected ordinary search: %+v", plain.Hits)
	}
	var steps recall.OutlinePage
	call("/v1/sessions/"+other.ID+"/outline?around="+url.QueryEscape(loc.Ref), nil, &steps, 200)
	if len(steps.Items) == 0 || slices.ContainsFunc(steps.Items, func(i recall.OutlineItem) bool { return len(i.WorkIDs)+len(i.ResultWorkIDs) != 0 }) {
		t.Fatal("ordinary outline missing or contains graph metadata")
	}
	call(loc.ReadURL, nil, nil, 200)
	p.Agent.WorkGraphDisabled = false
	if err := h.UpdateAgent(ctx, &p.Agent); err != nil {
		t.Fatal(err)
	}
	call("/v1/work-anchors/"+cited.ID, nil, &loc, 200)
	var enabled Context
	call("/v1/context", nil, &enabled, 200)
	if enabled.HistoryReferencesURL != workReferencesPath {
		t.Fatal("history references did not return after enabling")
	}
	var doc CapabilityDocument
	call("/v1/capabilities/history", nil, &doc, 200)
	if !strings.Contains(strings.Join(doc.Notes, " "), "cite(hit)") || doc.OpenAPI["paths"].(map[string]any)[workReferencesPath] == nil {
		t.Fatal("disabled capability view contaminated the enabled contract")
	}
	var stored domain.Session
	if err = p.Store.Get(ctx, "sessions", other.ID, &stored); err != nil {
		t.Fatal(err)
	}
	stored.Private = true
	if err = p.Store.Save(ctx, "sessions", &stored.Meta, &stored); err != nil {
		t.Fatal(err)
	}
	call("/v1/work-anchors/"+cited.ID, nil, nil, 404)
	call(loc.ReadURL, nil, nil, 404)
	if _, err = h.WorkGraph.ValidateRefs(ctx, p.Agent.ID, p.Session.ID, []string{id}); !domain.IsMissing(err) {
		t.Fatalf("access not revoked: %v", err)
	}
	if p.Requests.Load() != count {
		t.Fatal("graph reads woke a session")
	}
}

func assertNoGraphDiscovery(t *testing.T, path string, content []byte) {
	t.Helper()
	text := strings.ToLower(string(content))
	for _, marker := range []string{"work_graph", "work-anchors", "work_ids", "_workanchor", "_worklocation", "citehistory", "history_references_url", "cite(hit)"} {
		if strings.Contains(text, marker) {
			t.Fatalf("%s disclosed %q while Work Graph was disabled", path, marker)
		}
	}
}

func TestHistoryDiscoveryFollowsSessionScope(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { t.Error("discovery called a model"); return nil })
	if err := p.Harness.Close(p.Context); err != nil {
		t.Fatal(err)
	}
	p.Harness = harness.Assemble(p.Store, p.CoreStore, p.Harness.Models, p.Hub, p.Store.Directory, harness.Options{
		Services: harness.FullServices(),
		ConfigureSession: func(_ context.Context, scope schema.SessionScope) (schema.SessionConfig, error) {
			return schema.SessionConfig{OmitWorkGraph: scope.SessionID == p.Session.ID}, nil
		},
	})
	other, err := p.Harness.CreateSession(p.Context, p.Agent.ID, "separate")
	if err != nil {
		t.Fatal(err)
	}
	g := New(p.Harness, nil)
	for _, id := range []string{p.Session.ID, other.ID, p.Session.ID} {
		_, release, err := p.Harness.Core(p.Context, id)
		if err != nil {
			t.Fatal(err)
		}
		ctx := context.WithValue(p.Context, bindingKey{}, domain.ExecutionBinding{AgentID: p.Agent.ID, SessionID: id})
		for _, path := range []string{"/v1/openapi.json", "/v1/capabilities/history", "/v1/context"} {
			w := httptest.NewRecorder()
			g.mux.ServeHTTP(w, httptest.NewRequestWithContext(ctx, http.MethodGet, path, nil))
			if w.Code != http.StatusOK {
				t.Fatalf("%s failed: %d", path, w.Code)
			}
			if id == p.Session.ID {
				assertNoGraphDiscovery(t, path, w.Body.Bytes())
			} else if !strings.Contains(w.Body.String(), workReferencesPath) {
				t.Errorf("missing authorized references at %s", path)
			}
		}
		release()
	}
}
