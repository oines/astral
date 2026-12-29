//go:build !daemon

// This entire file is also compiled and run in a separate consumer module.
// It must use only exported APIs and the model's HTTP wire format.
package host_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/host"
)

func authorized(r *http.Request) context.Context {
	if r.Header.Get("Authorization") == "Bearer test" {
		return r.Context()
	}
	return nil
}

func request(t *testing.T, endpoint, method, path, body string, status int) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, endpoint+"/api/v1/"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer test")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != status {
		t.Fatalf("%s %s got %d, want %d: %.700s %v", method, path, resp.StatusCode, status, data, err)
	}
	return string(data)
}

func open(t *testing.T, c host.Config) *host.Workspace {
	t.Helper()
	w, err := host.Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	return w
}

func setupModel(t *testing.T, endpoint, modelURL, name string) {
	t.Helper()
	request(t, endpoint, "POST", "providers", fmt.Sprintf(`{"id":"connection","name":%q,"protocol":"openai-completions","dialect":"openai","base_url":%q,"api_key":%q}`, name, modelURL, "secret-"+name), 200)
	request(t, endpoint, "POST", "models", fmt.Sprintf(`{"id":"model","provider_id":"connection","model_id":"fixture","name":%q,"recommendations":{"context_window":128000,"max_output_tokens":4096,"streaming":false}}`, name), 200)
}

func waitReply(t *testing.T, endpoint, id, text string) string {
	t.Helper()
	var raw string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		raw = request(t, endpoint, "GET", "sessions/"+id+"/snapshot", "", 200)
		var snapshot struct {
			View struct{ Status, Error string }
		}
		if err := json.Unmarshal([]byte(raw), &snapshot); err != nil {
			t.Fatal(err)
		}
		if snapshot.View.Status == "needs_attention" {
			t.Fatalf("session needs attention: %s %.680s", snapshot.View.Error, raw)
		}
		if snapshot.View.Status == "idle" && strings.Contains(raw, text) {
			return raw
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("session failed to produce %q: %.650s", text, raw)
	return ""
}

func TestExternalConsumer(t *testing.T) {
	ctx := t.Context()
	var calls, toolCalls, before, after atomic.Int32
	var version atomic.Int32
	version.Store(1)
	wires := make(chan string, 12)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Authorization") != "Bearer secret-retail" {
			t.Errorf("bad provider request: %v", err)
		}
		n := calls.Add(1)
		select {
		case wires <- string(data):
		default:
			http.Error(w, "too many calls", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			fmt.Fprint(w, `{"id":"reply1","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"order-1","type":"function","function":{"name":"lookup_order","arguments":"{}"}}]}}]}`)
			return
		}
		fmt.Fprintf(w, `{"id":"reply%d","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"answer-%d"}}],"usage":{"prompt_tokens":20,"completion_tokens":5}}`, n, n)
	}))
	defer provider.Close()
	config := host.Config{Directory: t.TempDir(), HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true, ListBots: true, UpdateBots: true}}}
	config.ConfigureSession = func(_ context.Context, scope host.SessionScope) (host.SessionConfig, error) {
		if scope.BotID != "shop" || scope.SessionID == "" || scope.SessionID != scope.RootSessionID {
			return host.SessionConfig{}, fmt.Errorf("bad scope %v", scope)
		}
		return host.SessionConfig{
			Instructions: func(context.Context) (string, error) { return fmt.Sprintf("policy-%d", version.Load()), nil },
			Tools: func(context.Context) ([]core.Tool, error) {
				name := "lookup_order"
				if version.Load() > 1 {
					name = "lookup_stock"
				}
				return []core.Tool{core.ToolFunc{Spec: core.ToolDefinition{Name: name, Version: "1", Description: "look up a record", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}, Run: func(_ context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
					if inv.SessionID != scope.SessionID {
						return core.ToolExecution{}, fmt.Errorf("wrong session")
					}
					toolCalls.Add(1)
					version.Store(2) // change configuration mid-run
					return core.ToolExecution{Result: &core.ToolResult{Content: core.Text("delivered"), Outcome: core.OutcomeSucceeded}}, nil
				}}}, nil
			},
			CollectContextReadOnly: func(_ context.Context, b core.ContextBoundary) ([]core.Message, error) {
				for i := len(b.Context.Request.Messages) - 1; i >= 0; i-- {
					if b.Context.Request.Messages[i].ContextKind == "ticket" {
						return nil, nil
					}
				}
				return []core.Message{{Role: core.RoleUser, ContextKind: "ticket", Content: core.Text("ticket-" + scope.SessionID)}}, nil
			},
			BeforeToolCall: func(context.Context, core.ToolContext) (core.ToolDecision, error) {
				before.Add(1)
				return core.ToolDecision{}, nil
			},
			AfterToolCall: func(context.Context, core.Invocation, core.ToolResult) (core.ToolResultPatch, error) {
				after.Add(1)
				return core.ToolResultPatch{}, nil
			},
		}, nil
	}
	w := open(t, config)
	server := httptest.NewServer(w)
	defer server.Close()
	setupModel(t, server.URL, provider.URL, "retail")
	bot, err := w.CreateBot(ctx, host.Bot{Meta: host.Meta{ID: "shop"}, Name: "Help", DefaultModelID: "model", Persona: "concise"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.CreateSession(ctx, bot.ID, "order 101")
	if err != nil {
		t.Fatal(err)
	}
	input := host.Input{ID: "ticket-created", Text: "check delivery"}
	receipt, err := w.Submit(ctx, id, input)
	if err != nil {
		t.Fatal(err)
	}
	waitReply(t, server.URL, id, "answer-2")
	first, second := <-wires, <-wires
	if calls.Load() != 2 || before.Load() != 1 || after.Load() != 1 || toolCalls.Load() != 1 {
		t.Fatalf("calls %d before %d after %d tools %d", calls.Load(), before.Load(), after.Load(), toolCalls.Load())
	}
	if !strings.Contains(first, "policy-1") || !strings.Contains(second, "policy-2") || !strings.Contains(second, "delivered") || !strings.Contains(second, "lookup_order") || strings.Contains(second, "lookup_stock") {
		t.Fatalf("incorrect boundary: %s\n%s", first, second)
	}
	for _, wire := range []string{first, second} {
		for _, forbidden := range []string{"switch_computer", "exec_command", "send_message", "spawn_agent", "web_search", "allowed_computers", "Astral API", "astral-file://", "Computer"} {
			if strings.Contains(wire, forbidden) {
				t.Fatalf("unselected capability %s in %s", forbidden, wire)
			}
		}
		if strings.Count(wire, "ticket-"+id) != 1 || !strings.Contains(wire, "concise") {
			t.Fatalf("wrong context %s", wire)
		}
	}
	bot.Persona = "keep it short"
	if _, err = w.UpdateBot(ctx, bot); err != nil {
		t.Fatal(err)
	}
	if _, err = w.Submit(ctx, id, host.Input{ID: "stock", Text: "check availability"}); err != nil {
		t.Fatal(err)
	}
	waitReply(t, server.URL, id, "answer-3")
	third := <-wires
	if !strings.Contains(third, "lookup_stock") || !strings.Contains(third, "keep it short") {
		t.Fatalf("tool or persona change lost %s", third)
	}
	secondID, err := w.CreateSession(ctx, bot.ID, "another")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.Submit(ctx, secondID, host.Input{ID: "stock", Text: "separate"}); err != nil {
		t.Fatal(err)
	}
	waitReply(t, server.URL, secondID, "answer-4")
	if wire := <-wires; !strings.Contains(wire, "ticket-"+secondID) || strings.Contains(wire, "ticket-"+id) {
		t.Fatalf("shared session scope %s", wire)
	}
	server.Close()
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	w = open(t, config)
	replay, err := w.Submit(ctx, id, input)
	if err != nil || replay.Digest != receipt.Digest || replay.InputID != receipt.InputID {
		t.Fatalf("replay %+v %v", replay, err)
	}
	if got, err := w.Receipt(ctx, id, input.ID); err != nil || got.Digest != receipt.Digest {
		t.Fatalf("receipt %+v %v", got, err)
	}
	input.Text = "different"
	if _, err = w.Submit(ctx, id, input); err == nil || calls.Load() != 4 || toolCalls.Load() != 1 {
		t.Fatalf("duplicate event changed business state: %v", err)
	}
	if _, err = os.Stat(config.Directory + "/computer-identity"); !os.IsNotExist(err) {
		t.Fatal("disabled Computer created an identity")
	}
}

func TestOwnerRouteSelection(t *testing.T) {
	ctx := t.Context()
	config := host.Config{Directory: t.TempDir(), HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{ListBots: true, UpdateBots: true, Sessions: true}}}
	w := open(t, config)
	server := httptest.NewServer(w)
	defer server.Close()
	if got := request(t, server.URL, "GET", "agents", "", 200); strings.TrimSpace(got) != "[]" {
		t.Fatal(got)
	}
	for _, test := range []struct {
		method, path, body string
		status             int
	}{
		{"POST", "agents", `{"name":"create"}`, 400},
		{"POST", "agents", `{"name":"create","id":"target","revision":0}`, 400},
		{"POST", "agents", `{"name":"create","id":"target","revision":-1}`, 400},
		{"POST", "agents", `{"name":"create","id":"target","revision":1}`, 404},
		{"POST", "onboarding/complete", "{}", 404},
		{"GET", "auth", "", 404}, {"GET", "network", "", 404}, {"GET", "storage", "", 404},
		{"GET", "computers", "", 404}, {"POST", "computers/local", "{}", 404},
		{"GET", "connections", "", 404}, {"GET", "bot/self", "", 404},
		{"GET", "files/file/content", "", 404}, {"POST", "sessions/fake/attachments", "", 404},
	} {
		request(t, server.URL, test.method, test.path, test.body, test.status)
	}
	bot, err := w.CreateBot(ctx, host.Bot{Meta: host.Meta{ID: "target"}, Name: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.CreateBot(ctx, bot); err == nil {
		t.Fatal("create updated existing Bot")
	}
	request(t, server.URL, "DELETE", "agents/target?revision=1", "", 404)
	request(t, server.URL, "POST", "agents", `{"name":"second","id":"target","revision":1}`, 200)
	if err = w.DeleteBot(ctx, bot.ID, 1); err == nil {
		t.Fatal("stale deletion accepted")
	}
	if err = w.DeleteBot(ctx, bot.ID, 2); err != nil {
		t.Fatal(err)
	}
	if _, err = host.Open(ctx, config); err == nil {
		t.Fatal("same directory reopened")
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	request(t, server.URL, "GET", "agents", "", 503)
	config.HTTP.Authorize = nil
	deny := open(t, config)
	response := httptest.NewRecorder()
	deny.ServeHTTP(response, httptest.NewRequest("GET", "/api/v1/agents", nil))
	if response.Code != 401 {
		t.Fatalf("anonymous owner status %d", response.Code)
	}
}

func TestPrefixedWorkspaceEndpoints(t *testing.T) {
	c := host.Config{Directory: t.TempDir(), HTTP: host.HTTP{PublicURL: "https://example.org/w/one", Authorize: authorized, Routes: host.Routes{BotAPI: true, BotTokens: true, ACP: true, ACPTokens: true}}}
	w := open(t, c)
	if _, err := w.CreateBot(t.Context(), host.Bot{Meta: host.Meta{ID: "bot"}, Name: "assistant"}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(w)
	defer server.Close()
	for path, want := range map[string]string{"bot-api-tokens": "https://example.org/w/one/api/v1/bot", "acp-tokens": "wss://example.org/w/one/acp"} {
		got := request(t, server.URL, "GET", "agents/bot/"+path, "", 200)
		if !strings.Contains(got, want) {
			t.Errorf("%s missing in %s", want, got)
		}
	}
	request(t, server.URL, "GET", "bot/self", "", 401)
}

func TestStandaloneModelCall(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Header.Get("Authorization") != "Bearer secret-direct" || !strings.Contains(string(body), "classify") || strings.Contains(string(body), "Astral Web") {
			t.Errorf("unexpected model input %s %v", body, err)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"classification","choices":[{"index":0,"delta":{"role":"assistant","content":"delivery"}}]}

data: {"id":"classification","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":12,"completion_tokens":1}}

data: [DONE]

`)
	}))
	defer provider.Close()
	w := open(t, host.Config{Directory: t.TempDir(), HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{ListBots: true, Sessions: true, Models: true}}})
	server := httptest.NewServer(w)
	defer server.Close()
	request(t, server.URL, "POST", "providers", fmt.Sprintf(`{"id":"connection","name":"direct","protocol":"openai-completions","dialect":"openai","base_url":%q,"api_key":"secret-direct"}`, provider.URL), 200)
	request(t, server.URL, "POST", "models", `{"id":"model","provider_id":"connection","model_id":"fixture","name":"direct","recommendations":{"context_window":128000,"max_output_tokens":4096,"streaming":true}}`, 200)
	models, err := w.ListModels(t.Context())
	if err != nil || len(models) != 1 || models[0].ID != "model" || !models[0].Available || models[0].ModelID != "fixture" || models[0].ContextWindow != 128000 || models[0].ProviderName != "direct" {
		t.Fatalf("profiles: %+v %v", models, err)
	}
	req := core.Request{Messages: []core.Message{core.User("classify")}}
	var events atomic.Int32
	reply, err := w.CallModel(t.Context(), models[0].ID, req, func(core.ModelEvent) { events.Add(1) })
	if err != nil || reply.Usage.InputTokens != 12 || reply.Message.Content[0].Text != "delivery" || events.Load() == 0 {
		t.Fatalf("reply %+v events %d %v", reply, events.Load(), err)
	}
	request(t, server.URL, "POST", "models", `{"id":"model","revision":1,"enabled":false,"provider_id":"connection","model_id":"fixture","name":"direct","recommendations":{"context_window":128000,"max_output_tokens":4096,"streaming":true}}`, 200)
	disabled, err := w.ListModels(t.Context())
	if err != nil || len(disabled) != 1 || disabled[0].Available || disabled[0].UnavailableReason == "" {
		t.Fatalf("disabled: %+v %v", disabled, err)
	}
	if _, err = w.CallModel(t.Context(), models[0].ID, req, nil); err == nil {
		t.Fatal("used a disabled model")
	}
	for _, path := range []string{"agents", "sessions"} {
		if got := request(t, server.URL, "GET", path, "", 200); strings.TrimSpace(got) != "[]" {
			t.Fatalf("unexpected %s %s", path, got)
		}
	}
}

func TestIndependentSessionCapabilities(t *testing.T) {
	for _, test := range []struct {
		name       string
		services   host.Services
		omitSearch bool
	}{
		{"search without computers", host.Services{Search: true}, false},
		{"computers without search", host.Services{Computers: true}, false},
		{"omit workspace search", host.Services{Computers: true, Search: true}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			requests := make(chan string, 2)
			provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
				}
				requests <- string(body)
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprint(w, `{"id":"reply","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"ready"}}]}`)
			}))
			defer provider.Close()
			w := open(t, host.Config{Directory: t.TempDir(), Services: test.services, HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true}},
				ConfigureSession: func(context.Context, host.SessionScope) (host.SessionConfig, error) {
					return host.SessionConfig{OmitSearch: test.omitSearch, Tools: func(context.Context) ([]core.Tool, error) {
						// Third-party tools may reuse the name of a disabled integration.
						return []core.Tool{core.ToolFunc{Spec: core.ToolDefinition{Name: "send_message", Version: "application-1", Description: "send a custom alert", Parameters: json.RawMessage(`{"type":"object"}`)}}}, nil
					}}, nil
				}})
			server := httptest.NewServer(w)
			defer server.Close()
			setupModel(t, server.URL, provider.URL, "test")
			bot, err := w.CreateBot(t.Context(), host.Bot{Name: "Bot", DefaultModelID: "model"})
			if err != nil {
				t.Fatal(err)
			}
			id, err := w.CreateSession(t.Context(), bot.ID, "task")
			if err != nil {
				t.Fatal(err)
			}
			if _, err = w.Submit(t.Context(), id, host.Input{ID: "test", Text: "check"}); err != nil {
				t.Fatal(err)
			}
			waitReply(t, server.URL, id, "ready")
			wire := <-requests
			search := test.services.Search && !test.omitSearch
			for fragment, want := range map[string]bool{
				`"name":"web_search"`: search, `\"web_search\"`: search, "send a custom alert": true,
				"switch_computer": test.services.Computers, "allowed_computers": test.services.Computers,
				"Computer API": test.services.Computers && search,
			} {
				if strings.Contains(wire, fragment) != want {
					t.Fatalf("unexpected %q in request (want %t): %.900s", fragment, want, wire)
				}
			}
		})
	}
}

func TestTrustedProvisioningWithoutManagement(t *testing.T) {
	ctx := t.Context()
	w := open(t, host.Config{Directory: t.TempDir(), HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{ModelUsage: true, Sessions: true, Overview: true}}})
	server := httptest.NewServer(w)
	defer server.Close()
	for _, path := range []string{"providers", "models", "agents"} {
		request(t, server.URL, "POST", path, "{}", 404)
	}
	key := "fixture"
	p, err := w.SaveProvider(ctx, host.Provider{Name: "local", Config: integration.ProviderConfig{
		Protocol: "openai-completions", Dialect: "openai", BaseURL: "http://127.0.0.1:12345",
	}}, &key, nil)
	if err != nil {
		t.Fatal(err)
	}
	m, err := w.SaveModel(ctx, host.ModelProfile{Name: "demo", ProviderID: p.ID, Config: integration.ModelConfig{
		ModelID: "demo", Recommendations: map[string]json.RawMessage{"context_window": []byte("32768"), "max_output_tokens": []byte("4096")},
	}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := w.CreateBot(ctx, host.Bot{Name: "demo", DefaultModelID: m.ID})
	if err != nil {
		t.Fatal(err)
	}
	current, err := w.GetBot(ctx, b.ID)
	if err != nil || current.Revision != b.Revision || current.DefaultModelID != m.ID {
		t.Fatalf("read bot %+v %v", current, err)
	}
	current.Name = "changed"
	if _, err = w.UpdateBot(ctx, current); err != nil {
		t.Fatal(err)
	}
	if _, err = w.UpdateBot(ctx, b); err == nil {
		t.Fatal("stale update succeeded")
	}
	session, err := w.CreateSession(ctx, b.ID, "trial")
	if err != nil {
		t.Fatal(err)
	}
	request(t, server.URL, "GET", "usage/models", "", 200)
	request(t, server.URL, "GET", "sessions/"+session+"/history", "", 404)
	request(t, server.URL, "GET", "sessions/"+session+"/timeline", "", 200)
}

func TestContinueAcceptedInputAfterToolSetupFailure(t *testing.T) {
	ctx := t.Context()
	var failed atomic.Bool
	var model, tools atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		model.Add(1)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"id":"reply","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"final-result"}}],"usage":{"prompt_tokens":20,"completion_tokens":5}}`)
	}))
	defer provider.Close()
	c := host.Config{Directory: t.TempDir(), HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true}}, ConfigureSession: func(_ context.Context, _ host.SessionScope) (host.SessionConfig, error) {
		return host.SessionConfig{Tools: func(context.Context) ([]core.Tool, error) {
			tools.Add(1)
			if failed.Load() {
				return nil, errors.New("tool catalog temporarily offline")
			}
			return nil, nil
		}}, nil
	}}
	w := open(t, c)
	server := httptest.NewServer(w)
	defer server.Close()
	setupModel(t, server.URL, provider.URL, "demo")
	b, err := w.CreateBot(ctx, host.Bot{Name: "demo", DefaultModelID: "model"})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := w.CreateSession(ctx, b.ID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	input := host.Input{ID: "question", Text: "what time"}
	failed.Store(true)
	a, err := w.Submit(ctx, sid, input)
	if err != nil || !strings.Contains(a.Error, "tool catalog temporarily offline") {
		t.Fatalf("expected accepted input and reported tool failure, got %+v %v", a, err)
	}
	failed.Store(false)
	n := tools.Load()
	read, err := w.Receipt(ctx, sid, input.ID)
	if err != nil || read.Error != "" || a.State != read.State {
		t.Fatalf("unexpected receipt")
	}
	retry, err := w.Submit(ctx, sid, input)
	if err != nil || retry.Error != "" || a.State != retry.State || n != tools.Load() || model.Load() != 0 {
		t.Fatalf("unexpected retry")
	}
	if err = w.Continue(ctx, sid); err != nil {
		t.Fatal(err)
	}
	waitReply(t, server.URL, sid, "final-result")
	read, err = w.Receipt(ctx, sid, input.ID)
	if err != nil || read.State != "applied" || model.Load() != 1 {
		t.Fatal("failed recovery")
	}
}

func TestHostCanResolveChildApprovalWithoutOwnerMutation(t *testing.T) {
	ctx := t.Context()
	var initial, issued, approved atomic.Bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		if initial.CompareAndSwap(false, true) {
			fmt.Fprint(w, `{"id":"reply","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"task-1","type":"function","function":{"name":"spawn_agent","arguments":"{\"task\":\"inspect\",\"name\":\"reviewer\"}"}}]}}]}`)
		} else if strings.Contains(string(data), "only_child_says_this") && issued.CompareAndSwap(false, true) {
			fmt.Fprint(w, `{"id":"reply2","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"task-2","type":"function","function":{"name":"new_task","arguments":"{}"}}]}}]}`)
		} else {
			fmt.Fprint(w, `{"id":"reply3","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
		}
	}))
	defer provider.Close()
	child := make(chan string, 3)
	c := host.Config{Directory: t.TempDir(), Services: host.Services{Subagents: true}, HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true}}, ConfigureSession: func(_ context.Context, scope host.SessionScope) (host.SessionConfig, error) {
		if scope.RootSessionID == scope.SessionID {
			return host.SessionConfig{}, nil
		}
		return host.SessionConfig{
			Instructions: func(context.Context) (string, error) { return "only_child_says_this", nil },
			Tools: func(context.Context) ([]core.Tool, error) {
				return []core.Tool{core.ToolFunc{Spec: core.ToolDefinition{Name: "new_task", Version: "1", Description: "Execute new task", Parameters: json.RawMessage(`{"type":"object","properties":{}}`)}, Run: func(context.Context, core.Invocation, func(core.ToolProgress)) (core.ToolExecution, error) {
					approved.Store(true)
					return core.ToolExecution{Result: &core.ToolResult{Outcome: core.OutcomeSucceeded, Content: core.Text("ok")}}, nil
				}}}, nil
			},
			BeforeToolCall: func(ctx context.Context, tc core.ToolContext) (core.ToolDecision, error) {
				child <- scope.SessionID
				decision, err := tc.AwaitApproval(ctx, core.ApprovalRequest{Prompt: "Allow task?"})
				return core.ToolDecision{Block: !decision.Approved}, err
			}}, nil
	}}
	w := open(t, c)
	server := httptest.NewServer(w)
	defer server.Close()
	setupModel(t, server.URL, provider.URL, "demo")
	b, err := w.CreateBot(ctx, host.Bot{Name: "demo", DefaultModelID: "model"})
	if err != nil {
		t.Fatal(err)
	}
	sid, err := w.CreateSession(ctx, b.ID, "demo")
	if err != nil {
		t.Fatal(err)
	}
	input := host.Input{ID: "question", Text: "start task"}
	_, err = w.Submit(ctx, sid, input)
	if err != nil {
		t.Fatal(err)
	}
	var id string
	select {
	case id = <-child:
	case <-time.After(3 * time.Second):
		t.Fatalf("did not trigger approval: %.700s", request(t, server.URL, "GET", "sessions/"+sid+"/snapshot", "", 200))
	}
	for i := 0; i < 50; i++ {
		s := request(t, server.URL, "GET", "sessions/"+id+"/snapshot", "", 200)
		var snap struct {
			View struct{ Approvals []struct{ ID string } }
		}
		if err := json.Unmarshal([]byte(s), &snap); err != nil {
			t.Fatal(err)
		}
		if len(snap.View.Approvals) > 0 {
			aid := snap.View.Approvals[0].ID
			if aid == "" {
				t.Fatal("no approval ID")
			}
			request(t, server.URL, "POST", "sessions/"+id+"/approvals/"+aid, `{"decision":{"approved":true}}`, 403)
			if approved.Load() {
				t.Fatal("tool ran before decision")
			}
			if err := w.DecideApproval(ctx, id, aid, core.ApprovalDecision{Approved: true}); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(4 * time.Second); !approved.Load(); {
				if time.Now().After(deadline) {
					t.Fatal("tool did not resume after host approval")
				}
				time.Sleep(5 * time.Millisecond)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("no pending approvals")
}
