package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/recall"
	"github.com/oines/astral/internal/testkit"
	testshell "github.com/oines/astral/internal/testkit/shell"
)

func TestRecallThroughComputerGatewayWithoutUsableModel(t *testing.T) {
	long := strings.Repeat("背景🙂", 1500) + "电脑权限 first decision" + strings.Repeat("背景", 500) + "电脑权限 second decision"
	p := testkit.New(t, 1, func(_ context.Context, n int, _ map[string]any) any {
		if n == 1 {
			return testkit.Tool("exec_command", map[string]any{"cmd": testshell.Print("saved_result"), "login": false})
		}
		return testkit.Text(long)
	})
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: "first", Text: "start"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	other := p.Agent
	other.Meta = domain.Meta{}
	if err := p.Harness.SaveAgent(p.Context, &other); err != nil {
		t.Fatal(err)
	}
	foreign, err := p.Harness.CreateSession(p.Context, other.ID, "private")
	if err != nil {
		t.Fatal(err)
	}
	second, err := p.Harness.CreateSession(p.Context, p.Agent.ID, "archive")
	if err != nil {
		t.Fatal(err)
	}
	second.Archived = true
	if err = p.Store.Save(p.Context, "sessions", &second.Meta, &second); err != nil {
		t.Fatal(err)
	}
	binding, err := p.Hub.Bind(p.Context, p.Agent.ID, p.Session.ID, p.Agent.DefaultComputerID, "")
	if err != nil {
		t.Fatal(err)
	}
	selected, releaseCore, selectionErr := p.Harness.Core(p.Context, p.Session.ID)
	if selectionErr != nil {
		t.Fatal(selectionErr)
	}
	defer releaseCore()
	if selectionErr = selected.SelectModel(p.Context, core.ModelSelection{ID: "removed-model"}); selectionErr != nil {
		t.Fatal(selectionErr)
	}
	if err = p.Harness.Close(p.Context); err != nil {
		t.Fatal(err)
	}
	if err = p.Store.Get(p.Context, "sessions", p.Session.ID, &p.Session); err != nil {
		t.Fatal(err)
	}
	if err = p.Store.Save(p.Context, "sessions", &p.Session.Meta, &p.Session); err != nil {
		t.Fatal(err)
	}
	p.Harness = harness.New(p.Store, p.CoreStore, p.Harness.Models, p.Hub)
	gateway := New(p.Harness, channels.New(p.Store, p.Harness))
	p.Hub.Gateway = gateway.Handle
	var releaseCore2 func()
	if _, releaseCore2, err = p.Harness.Core(p.Context, p.Session.ID); err != nil {
		t.Fatalf("cold history should open: %v", err)
	} else {
		releaseCore2()
	}
	if _, err = p.Harness.InspectContext(p.Context, p.Session.ID); err == nil {
		t.Fatal("fixture model should be unusable for requests")
	}

	before, err := p.CoreStore.LoadState(p.Context, p.Session.ID)
	if err != nil {
		t.Fatal(err)
	}
	requests := p.Requests.Load()
	client := testkit.ComputerAPI(t, p, binding)
	call := func(method, path string, input, output any, status int) {
		t.Helper()
		var body []byte
		if input != nil {
			body = testkit.JSON(input)
		}
		req, err := http.NewRequestWithContext(p.Context, method, binding.APIURL+path, bytes.NewReader(body))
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
		if output == nil {
			output = new(any)
		}
		if err = json.NewDecoder(response.Body).Decode(output); err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != status {
			t.Fatalf("%s %s: status=%d body=%+v", method, path, response.StatusCode, output)
		}
	}
	var pref struct {
		domain.Meta
		domain.Preferences
	}
	if err := p.Store.Get(p.Context, "preferences", "owner", &pref); err != nil && !domain.IsMissing(err) {
		t.Fatal(err)
	}
	setZone := func(name string) {
		t.Helper()
		pref.ID, pref.Timezone = "owner", name
		if err := p.Store.Save(p.Context, "preferences", &pref.Meta, &pref); err != nil {
			t.Fatal(err)
		}
	}
	assertZone := func(stamps ...time.Time) {
		t.Helper()
		loc, err := time.LoadLocation(pref.Timezone)
		if err != nil {
			t.Fatal(err)
		}
		for _, stamp := range stamps {
			_, offset := stamp.Zone()
			if _, want := stamp.In(loc).Zone(); stamp.IsZero() || offset != want {
				t.Errorf("got %v, expected %s", stamp, pref.Timezone)
			}
		}
	}
	setZone("Asia/Shanghai")
	var info Context
	call("GET", "/v1/context", nil, &info, 200)
	assertZone(info.Session.CreatedAt, info.Session.UpdatedAt, info.Agent.CreatedAt, info.Agent.UpdatedAt)
	var catalog recall.SessionPage
	call("GET", "/v1/sessions?limit=1", nil, &catalog, 200)
	ids := []string{}
	for {
		for _, session := range catalog.Items {
			ids = append(ids, session.ID)
			assertZone(session.CreatedAt, session.LastActivityAt)
		}
		if catalog.NextCursor == "" {
			break
		}
		var next recall.SessionPage
		call("GET", "/v1/sessions?cursor="+url.QueryEscape(catalog.NextCursor), nil, &next, 200)
		catalog = next
	}
	if len(ids) != 2 || !slices.Contains(ids, p.Session.ID) || !slices.Contains(ids, second.ID) {
		t.Fatalf("catalog leaked or omitted Sessions: %v", ids)
	}
	var hits recall.SearchPage
	call("POST", "/v1/sessions/search", recall.SearchRequest{Query: "电脑", Limit: 1, ContextChars: 80}, &hits, 200)
	if len(hits.Hits) != 1 || hits.Hits[0].Start < 4000 || hits.NextCursor == "" {
		t.Fatalf("deep match missing: %+v", hits)
	}
	assertZone(hits.Hits[0].Time)
	var grouped recall.SearchPage
	call("POST", "/v1/sessions/search", recall.SearchRequest{Query: "电脑", GroupBy: "session", MaxPerSession: 1, Limit: 10}, &grouped, 200)
	if len(grouped.Hits) != 1 || grouped.Hits[0].SessionMatchCount < 1 {
		t.Fatalf("grouped search: %+v", grouped)
	}
	var outline recall.OutlinePage
	call("GET", "/v1/sessions/"+p.Session.ID+"/outline?view=steps&around="+url.QueryEscape(hits.Hits[0].Ref)+"&before_count=5&after_count=5", nil, &outline, 200)
	if len(outline.Items) < 2 || outline.View != "steps" {
		t.Fatalf("outline around ref: %+v", outline)
	}
	for _, step := range outline.Items {
		assertZone(step.Time)
	}
	toolIndex := slices.IndexFunc(outline.Items, func(step recall.OutlineItem) bool { return step.ToolName == "exec_command" })
	if toolIndex < 0 {
		t.Fatal("missing saved command step")
	}
	step := outline.Items[toolIndex]
	for kind, path := range map[string]string{"tool_call": step.ReadURL, "tool_result": step.ResultReadURL} {
		var page recall.HistoryPage
		call("GET", path+"&before=0&after=0&offset=0&length=512", nil, &page, 200)
		if len(page.Items) != 1 || page.Items[0].Kind != kind || !strings.Contains(page.Items[0].Text, "saved_result") {
			t.Fatalf("outline did not link to the saved %s: %+v", kind, page)
		}
		assertZone(page.Items[0].Time)
	}
	var userOutline recall.OutlinePage
	call("GET", "/v1/sessions/"+p.Session.ID+"/outline?view=user&limit=10", nil, &userOutline, 200)
	if len(userOutline.Items) != 1 || userOutline.Items[0].Role != "user" {
		t.Fatalf("user outline: %+v", userOutline)
	}
	// An existing cursor and an original read URL keep the same instant
	// when the user changes timezones between requests.
	setZone("America/New_York")
	var more recall.SearchPage
	call("POST", "/v1/sessions/search", map[string]any{"cursor": hits.NextCursor}, &more, 200)
	if len(more.Hits) != 1 || more.NextCursor != "" || more.Hits[0].Start <= hits.Hits[0].Start {
		t.Fatalf("passage cursor: %+v", more)
	}
	var around recall.HistoryPage
	call("GET", hits.Hits[0].ReadURL+"&before=0&after=0&length=100", nil, &around, 200)
	if len(around.Items) != 1 || !strings.Contains(around.Items[0].Text, "first decision") {
		t.Fatalf("anchored read: %+v", around)
	}
	assertZone(more.Hits[0].Time, around.Items[0].Time)
	if !hits.Hits[0].Time.Equal(around.Items[0].Time) || !more.Hits[0].Time.Equal(around.Items[0].Time) {
		t.Fatal("timezone change moved the original entry")
	}
	var filtered recall.SessionPage
	call("GET", "/v1/sessions?archived=true", nil, &filtered, 200)
	if len(filtered.Items) != 1 || filtered.Items[0].ID != second.ID {
		t.Fatalf("archive filter: %+v", filtered)
	}
	call("POST", "/v1/sessions/search", recall.SearchRequest{Query: "电脑", SessionIDs: []string{foreign.ID}}, nil, 403)
	call("GET", "/v1/sessions/"+foreign.ID+"/history", nil, nil, 403)
	call("GET", "/v1/sessions/"+foreign.ID+"/outline", nil, nil, 403)
	call("POST", "/v1/sessions/search", map[string]any{"query": "电脑", "agent_id": other.ID}, nil, 400)
	for _, path := range []string{"/v1/sessions?limit=bad", "/v1/sessions?archived=1", "/v1/sessions?limit=1&limit=2", "/v1/sessions/" + p.Session.ID + "/history?after=2", "/v1/sessions/" + p.Session.ID + "/history?trace=true", "/v1/sessions/" + p.Session.ID + "/outline?view=bogus", "/v1/sessions/" + p.Session.ID + "/outline?after=not-a-time"} {
		call("GET", path, nil, nil, 400)
	}
	var capabilities Capabilities
	call("GET", "/v1/capabilities", nil, &capabilities, 200)
	var historyURL string
	for _, capability := range capabilities.Capabilities {
		if capability.ID == "history" {
			historyURL = capability.ReadURL
		}
	}
	if historyURL == "" {
		t.Fatal("recall is not discoverable")
	}
	var historyDocs CapabilityDocument
	call("GET", historyURL, nil, &historyDocs, 200)
	notes := strings.Join(historyDocs.Notes, " ")
	for _, term := range []string{"scope=tool", "scope=all", "tool_names", "read_url", "result_read_url", "/rollout"} {
		if !strings.Contains(notes, term) {
			t.Fatalf("history discovery omitted %s", term)
		}
	}
	if historyDocs.OpenAPI["paths"].(map[string]any)["/v1/sessions/search"] == nil {
		t.Fatal("history discovery omitted the search schema")
	}
	var contract map[string]any
	call("GET", "/v1/openapi.json", nil, &contract, 200)
	paths := contract["paths"].(map[string]any)
	for _, path := range []string{"/v1/sessions", "/v1/sessions/search", "/v1/sessions/{id}/outline", "/v1/sessions/{id}/history"} {
		if paths[path] == nil {
			t.Fatalf("missing live contract: %s", path)
		}
	}
	// The Owner's raw history API also reads the store without opening a model.
	if page, err := History(p.Context, p.Harness, p.Session.ID, "", 20, false, false); err != nil || len(page.Entries) == 0 {
		t.Fatalf("raw history depends on model: %+v %v", page, err)
	}
	after, err := p.CoreStore.LoadState(p.Context, p.Session.ID)
	if err != nil || !reflect.DeepEqual(before, after) || p.Requests.Load() != requests {
		t.Fatal("recall changed execution state or invoked the model")
	}
}
