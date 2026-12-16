package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/modelusage"
	"github.com/oines/astral/internal/testkit"
)

func TestOwnerModelUsageReadsAttemptMetadataOnly(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any {
		reply := testkit.Text("PRIVATE MODEL RESPONSE").(map[string]any)
		reply["usage"] = map[string]any{"prompt_tokens": 200, "completion_tokens": 30, "prompt_tokens_details": map[string]any{"cached_tokens": 125}}
		return reply
	})
	for _, id := range []string{"first", "second"} {
		if _, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: id, Text: "PRIVATE USER INPUT"}); err != nil {
			t.Fatal(err)
		}
		p.Idle(t, p.Session.ID)
	}
	models := p.Harness.Models
	if err := p.Harness.Close(p.Context); err != nil {
		t.Fatal(err)
	}
	counted := &directoryReadStore{Store: p.CoreStore}
	p.Harness = harness.New(p.Store, counted, models, p.Hub)
	_, server := apiFixture(t, p)
	get := func(path string, auth bool, status int, target any) {
		t.Helper()
		res := request(t, p.Context, server, http.MethodGet, "/api/v1"+path, nil, auth)
		defer res.Body.Close()
		raw, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || res.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("GET %s returned %d: %s %v", path, res.StatusCode, raw, err)
		}
		for _, secret := range []string{"PRIVATE USER INPUT", "PRIVATE MODEL RESPONSE", "test-only-provider-key", "credential_id", "snapshot", "rollout_id"} {
			if bytes.Contains(raw, []byte(secret)) {
				t.Fatalf("%s exposed %s: %s", path, secret, raw)
			}
		}
		if target != nil {
			if err := json.Unmarshal(raw, target); err != nil {
				t.Fatal(err)
			}
		}
	}
	const path = "/usage/models"
	session := "/sessions/" + p.Session.ID + "/usage"
	get(path, false, 401, nil)
	get(session, false, 401, nil)
	get(path+"?days=31", true, 400, nil)
	get(session+"?cursor=not-a-cursor", true, 400, nil)
	get(session+"?day=1970-01-01", true, 400, nil)
	get("/sessions/not-found/usage", true, 404, nil)
	var overview modelusage.Overview
	get(path+"?days=7", true, 200, &overview)
	if overview.Partial || len(overview.Days) != 7 || len(overview.Sessions) != 1 || overview.Sessions[0].RootID != p.Session.ID || len(overview.Buckets) == 0 {
		t.Fatalf("unexpected overview %+v", overview)
	}
	var requests, input, cache, known, output int64
	for _, b := range overview.Buckets {
		if b.SessionID != p.Session.ID || b.ProfileID != p.Profile.ID || b.ProviderID != p.Profile.ProviderID || b.ModelID != "fixture" || b.EstimatedCost != nil || b.ReportedRequests != b.Requests {
			t.Fatalf("bad profile or attempt counts: %+v", b)
		}
		requests += b.Requests
		input += b.InputTokens
		cache += b.CachedInputTokens
		known += b.CacheKnownInputTokens
		output += b.OutputTokens
	}
	if requests != 2 || input != 400 || cache != 250 || known != 400 || output != 60 {
		t.Fatalf("unexpected totals %+v", overview)
	}
	var one, two modelusage.Page
	get(session+"?limit=1", true, 200, &one)
	if len(one.Items) != 1 || one.Next == "" || !one.Items[0].Reported || one.Items[0].EntryID == "" || one.Items[0].CachedInputTokens == nil || *one.Items[0].CachedInputTokens != 125 {
		t.Fatalf("unexpected request: %+v", one)
	}
	get(session+"?limit=1&cursor="+one.Next, true, 200, &two)
	if len(two.Items) != 1 || two.Next != "" || one.Items[0].ID == two.Items[0].ID {
		t.Fatalf("paging failed: %+v %+v", one, two)
	}
	var filtered modelusage.Page
	get(session+"?provider_id=&model_id=", true, 200, &filtered)
	if filtered.Items == nil || len(filtered.Items) != 0 {
		t.Fatalf("explicit unknown-model filters returned %v", filtered)
	}
	get(session+"?provider_id="+p.Profile.ProviderID+"&model_id=fixture", true, 200, &filtered)
	if len(filtered.Items) != 2 || filtered.Items[0].ProviderID != p.Profile.ProviderID {
		t.Fatalf("model-specific timeline returned %v", filtered)
	}
	if counted.paths.Load() != 0 || p.Requests.Load() != 2 {
		t.Fatalf("loaded history %d or called the provider %d times", counted.paths.Load(), p.Requests.Load())
	}
}

// The HTTP overview must see a standalone verification even if the Core
// ledger has not changed since the previous request.
func TestOwnerUsageIncludesAuxiliaryCallsWithoutExtraCoreAttempts(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any {
		return testkit.Text("chat response")
	})
	if _, err := p.Harness.Submit(p.Context, p.Session.ID, harness.InputRequest{ID: "main", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	_, server := apiFixture(t, p)
	read := func() modelusage.Overview {
		t.Helper()
		res := request(t, p.Context, server, http.MethodGet, "/api/v1/usage/models", nil, true)
		defer res.Body.Close()
		var got modelusage.Overview
		if err := json.NewDecoder(res.Body).Decode(&got); err != nil || res.StatusCode != http.StatusOK || got.Partial {
			t.Fatalf("failed to read overview: %+v %v", got, err)
		}
		return got
	}
	if got := read(); len(got.Buckets) != 1 || got.Buckets[0].Requests != 1 || got.Buckets[0].SessionID != p.Session.ID {
		t.Fatalf("chat: %+v", got)
	}
	res := request(t, p.Context, server, http.MethodPost, "/api/v1/models/"+p.Profile.ID+"/verify", nil, true)
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("verify: %d", res.StatusCode)
	}
	for range 2 {
		got := read()
		if len(got.Sessions) != 1 || got.Sessions[0].ID != p.Session.ID {
			t.Fatalf("unexpected sessions: %+v", got.Sessions)
		}
		var system, chat, reported, input, output int64
		for _, b := range got.Buckets {
			if b.ProfileID != p.Profile.ID || b.ProviderID != p.Profile.ProviderID || b.ModelID != p.Profile.ModelID {
				t.Fatalf("wrong model attribution: %+v", b)
			}
			switch b.Purpose {
			case "model_verification":
				if b.SessionID != "" {
					t.Fatal("verification attributed to a session")
				}
				system += b.Requests
			case "":
				chat += b.Requests
			default:
				t.Fatalf("unexpected bucket %+v", b)
			}
			reported += b.ReportedRequests
			input += b.InputTokens
			output += b.OutputTokens
		}
		// The test provider omits usage for the first of the two verify calls.
		if system != 2 || chat != 1 || reported != 2 || input != 40 || output != 10 {
			t.Fatalf("combined usage %+v", got.Buckets)
		}
	}
}
