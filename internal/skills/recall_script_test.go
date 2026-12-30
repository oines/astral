package skills

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestRecallCodeActRunnerWorkflowsAndRedaction(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("Python 3 is required to run recall.py")
	}
	const token = "secret-recall-token-xyz"
	t.Setenv("ASTRAL_API_TOKEN", token)

	longText := strings.Repeat("A", 120) + "MIDDLE_EXACT" + strings.Repeat("Z", 120)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+token {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/context":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session": map[string]any{"id": "s1", "title": "WMS Research", "source": "im"},
				"cwd":     "/repo/wms",
			})
		case r.Method == "GET" && r.URL.Path == "/v1/sessions":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"id": "s1", "title": "WMS Research", "source": "im", "cwd": "/repo/wms", "last_activity_at": "2026-04-01T10:00:00.95+05:45"},
				},
			})
		case r.Method == "POST" && r.URL.Path == "/v1/sessions/search":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			sids, _ := body["session_ids"].([]any)
			if len(sids) == 1 {
				if _, hasGroup := body["group_by"]; hasGroup {
					t.Errorf("single-session search should auto-default to flat (no group_by), got %v", body["group_by"])
				}
			} else if body["group_by"] != "session" {
				t.Errorf("expected default group_by=session for global search, got %v", body["group_by"])
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"hits": []map[string]any{
					{
						"session_id":          "s1",
						"session_title":       "WMS Research",
						"session_match_count": 3,
						"entry_id":            "e1",
						"role":                "user",
						"time":                "2026-04-01T10:00:00Z",
						"text":                "帮我调研 WMS 架构",
						"ref":                 "ref_e1",
						"read_url":            "/v1/sessions/s1/history?around=ref_e1",
					},
				},
			})
		case r.Method == "GET" && r.URL.Path == "/v1/sessions/s1/outline":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"session_id":    "s1",
				"session_title": "WMS Research",
				"view":          r.URL.Query().Get("view"),
				"items": []map[string]any{
					{
						"entry_id": "e1", "time": "2026-04-01T18:00:00.123456789+08:00", "kind": "dialogue", "role": "user",
						"preview": "帮我调研 WMS 架构", "chars": 11, "ref": "ref_e1", "read_url": "/v1/sessions/s1/history?around=ref_e1",
					},
					{
						"entry_id": "e2", "time": "2026-04-01T10:01:00Z", "kind": "tool", "role": "assistant",
						"tool_name": "spawn_agent", "child_session_id": "child_42", "preview": "scout: inspect repos",
						"chars": 40, "result_chars": len(longText),
						"ref": "ref_e2", "read_url": "/v1/sessions/s1/history?around=ref_e2",
						"result_ref": "ref_r2", "result_read_url": "/v1/sessions/s1/history?around=ref_r2",
					},
				},
			})
		case r.Method == "GET" && r.URL.Path == "/v1/sessions/s1/history":
			around := r.URL.Query().Get("around")
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			length, _ := strconv.Atoi(r.URL.Query().Get("length"))
			if length <= 0 {
				length = 4000
			}
			text := "entry:" + around
			if around == "ref_r2" {
				text = longText
			}
			runes := []rune(text)
			if offset > len(runes) {
				offset = len(runes)
			}
			end := min(offset+length, len(runes))
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"entry_id": around, "role": "tool", "tool_name": "spawn_agent",
						"time": "2026-04-01T06:01:00-04:00", "text": string(runes[offset:end]),
						"start": offset, "end": end, "total_chars": len(runes),
					},
				},
			})
		default:
			http.Error(w, "not found", http.StatusNotFound)
		}
	}))
	defer server.Close()

	script := filepath.Join("builtin", "session-history", "scripts", "recall.py")
	run := func(stdin string, args ...string) (string, error) {
		cmd := exec.Command(python, append([]string{script, "--base-url", server.URL}, args...)...)
		cmd.Stdin = strings.NewReader(stdin)
		out, runErr := cmd.CombinedOutput()
		if strings.Contains(string(out), token) {
			t.Fatalf("token leaked in output: %s", out)
		}
		return string(out), runErr
	}

	// 1. CodeAct composite run: context/current_session -> global & single-session search -> outline -> concurrent read + read_full.
	code := `
me = current_session()
assert me == "s1", me
res = search("WMS 调研", limit=5)
show_hits(res, current_sid=me)
flat = search("WMS 调研", session_ids=[me], limit=5)
assert len(flat["hits"]) == 1
out = outline(res["hits"][0]["session_id"], around=res["hits"][0]["ref"], view="steps")
show_outline(out)
pages = read([out["items"][0]["read_url"], out["items"][1]["result_read_url"]], length=60)
show_reads(pages)
full = read_full(out["items"][1]["result_read_url"], chunk_size=100)
print("FULL_LEN", len(full["text"]), "HAS_MID", "MIDDLE_EXACT" in full["text"], "TRUNC", full["truncated"])
`
	out, err := run(code, "run", "-")
	if err != nil {
		t.Fatalf("codeact run failed: %v\n%s", err, out)
	}
	for _, want := range []string{"s1 [current] (3x) | 2026-04-01 10:00:00Z", "ref=ref_e1", "child=child_42", "entry:ref_e1",
		"#0 2026-04-01 18:00:00+08:00", "2026-04-01 06:01:00-04:00", "FULL_LEN 252 HAS_MID True TRUNC False"} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing %q in codeact output:\n%s", want, out)
		}
	}

	// 2. CLI subcommands work too.
	if out, err = run("", "context"); err != nil || !strings.Contains(out, "session_id=s1") {
		t.Fatalf("context CLI failed: %v\n%s", err, out)
	}
	if out, err = run("", "sessions", "--limit", "5"); err != nil || !strings.Contains(out, "WMS Research") || !strings.Contains(out, "10:00:00+05:45") {
		t.Fatalf("sessions CLI failed: %v\n%s", err, out)
	}
	if out, err = run("", "outline", "s1", "--view", "user"); err != nil || !strings.Contains(out, "view=user") {
		t.Fatalf("outline CLI failed: %v\n%s", err, out)
	}

	// 3. Reject non-loopback base URL and malformed token without leaking token.
	if _, err = exec.Command(python, script, "--base-url", "http://example.com:8080", "sessions").CombinedOutput(); err == nil {
		t.Fatal("non-loopback base URL should be rejected")
	}
	t.Setenv("ASTRAL_API_TOKEN", token+"\nbad")
	if out, err = run("sessions()", "run", "-"); err == nil || strings.Contains(out, token) {
		t.Fatalf("malformed token should fail safely: err=%v out=%s", err, out)
	}
}

func TestRecallWorkAnchors(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("requires python3")
	}
	t.Setenv("ASTRAL_API_TOKEN", "test")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/context":
			_ = json.NewEncoder(w).Encode(map[string]string{"history_references_url": "/v1/work-anchors"})
		case "/v1/work-anchors/w_123", "/v1/work-anchors/u_abc":
			_ = json.NewEncoder(w).Encode(map[string]string{"session_id": "s1", "ref": "resolved"})
		case "/v1/work-anchors":
			var input map[string]string
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&input) != nil || input["ref"] != "resolved" {
				t.Error("citation missing")
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id": "e_proof"})
		case "/v1/sessions/s1/history", "/v1/sessions/s1/outline":
			if r.URL.Query().Get("around") != "resolved" {
				t.Error("missing anchor")
			}
			_, _ = w.Write([]byte(`{"items":[{"entry_id":"entry","text":"original","ref":"resolved","work_ids":["w_123"]}]}`))
		default:
			t.Error(r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	cmd := exec.Command(python, filepath.Join("builtin", "session-history", "scripts", "recall.py"), "--base-url", srv.URL, "run", "-")
	cmd.Stdin = strings.NewReader(`
outline_page = outline(around="w_123")
show_outline(outline_page)
row = outline_page["items"][0]
assert row["work_ids"] == ["w_123"]
assert read("u_abc")["items"][0]["text"] == "original"
assert cite(row) == "e_proof"
`)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "work=w_123") {
		t.Fatalf("%s %v", out, err)
	}
}

func TestComputerWideSkillsLeaveGraphDiscoveryToCommandScope(t *testing.T) {
	for _, path := range []string{"session-history/SKILL.md", "session-history/scripts/recall.py", "swarm-it/SKILL.md"} {
		body, err := os.ReadFile(filepath.Join("builtin", path))
		if err != nil {
			t.Fatal(err)
		}
		for _, marker := range []string{"work graph", "work_title", "work_id", "work-anchors", "work anchor", "work tool"} {
			if strings.Contains(strings.ToLower(string(body)), marker) {
				t.Errorf("shared file %s exposes %q", path, marker)
			}
		}
	}
}
