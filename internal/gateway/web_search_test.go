package gateway

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oines/astral/internal/channels"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/search"
	"github.com/oines/astral/internal/testkit"
)

func TestComputerWebSearchUsesBoundBotAndReturnsFullSummaries(t *testing.T) {
	p := testkit.New(t, 1, func(context.Context, int, map[string]any) any { return testkit.Text("unused") })
	p.Hub.Gateway = New(p.Harness, channels.New(p.Store, p.Harness)).Handle
	bind := func(sessionID string) (*http.Client, string) {
		t.Helper()
		binding, err := p.Hub.Bind(p.Context, p.Agent.ID, sessionID, p.Agent.DefaultComputerID, "")
		if err != nil {
			t.Fatal(err)
		}
		return testkit.ComputerAPI(t, p, binding), binding.APIURL + "/v1/web-search"
	}
	const key = "fixture-private-key"
	post := func(client *http.Client, url, body string, status int) []byte {
		t.Helper()
		response, err := client.Post(url, "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		data, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != status || strings.Contains(string(data), key) {
			t.Fatalf("web-search: status=%d want=%d body=%.200s error=%v", response.StatusCode, status, data, err)
		}
		return data
	}

	main, url := bind(p.Session.ID)
	const query = `{"query":"topic","limit":7,"domains":["example.com"],"recency":2}`
	post(http.DefaultClient, url, query, http.StatusUnauthorized)
	post(main, url, query, http.StatusConflict)

	summary := strings.Repeat("界", 3000) + " complete"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("missing provider credential")
		}
		var req struct {
			Query   string   `json:"query"`
			Limit   int      `json:"max_results"`
			Domains []string `json:"include_domains"`
			Start   string   `json:"start_date"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		switch req.Query {
		case "topic":
			if req.Limit != 7 || len(req.Domains) != 1 || req.Domains[0] != "example.com" || req.Start == "" {
				t.Errorf("missing web search options: %+v", req)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"results": []map[string]string{{"title": "Source", "url": "https://example.com/", "content": summary}}})
		case "empty":
			_, _ = io.WriteString(w, `{"results":[]}`)
		case "fail":
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"message":"invalid `+key+`"}`)
		default:
			t.Errorf("unexpected upstream query: %s", req.Query)
		}
	}))
	defer upstream.Close()
	provider := domain.SearchProvider{Name: "fixture", Adapter: "tavily", BaseURL: upstream.URL}
	if err := p.Harness.Search.Save(p.Context, &provider, map[string]string{"api_key": key}); err != nil {
		t.Fatal(err)
	}
	p.Agent.SearchProviderID = provider.ID
	if err := p.Harness.SaveAgent(p.Context, &p.Agent); err != nil {
		t.Fatal(err)
	}
	post(main, url, `{"query":"forged","provider_id":"another"}`, http.StatusBadRequest)
	post(main, url, `{"query":" "}`, http.StatusBadRequest)
	post(main, url, `{"query":"fail"}`, http.StatusServiceUnavailable)
	if empty := post(main, url, `{"query":"empty"}`, http.StatusOK); strings.TrimSpace(string(empty)) != "[]" {
		t.Fatalf("empty results: %s", empty)
	}
	check := func(client *http.Client, url string) {
		t.Helper()
		data := post(client, url, query, http.StatusOK)
		var results []search.Result
		if err := json.Unmarshal(data, &results); err != nil || len(results) != 1 || results[0].Summary != summary || results[0].Title != "Source" {
			t.Fatalf("expected untruncated result array: %.100s err=%v", data, err)
		}
	}
	check(main, url)
	child, err := p.Harness.CreateSession(p.Context, p.Agent.ID, "search child")
	if err != nil {
		t.Fatal(err)
	}
	child.SubagentParentID = p.Session.ID
	if err := p.Store.Save(p.Context, "sessions", &child.Meta, &child); err != nil {
		t.Fatal(err)
	}
	check(bind(child.ID))
}
