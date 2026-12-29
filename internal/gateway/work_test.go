package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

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
	g := New(h, channels.New(p.Store, h))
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
