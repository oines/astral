//go:build !daemon && (darwin || linux)

package host_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host"
)

// Also run in the independent consumer module. Only the application knows
// how to start and stop a device. A real Daemon handles tools and files.
func TestOnDemandComputer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root := t.TempDir()
	binary := os.Getenv("ASTRAL_TEST_DAEMON")
	if binary == "" {
		binary = filepath.Join(root, "astral-daemon")
		build := exec.CommandContext(ctx, "go", "build", "-tags", "daemon", "-o", binary, "github.com/oines/astral/cmd/daemon")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("build daemon: %v %s", err, out)
		}
	}
	work := filepath.Join(root, "scratch")
	skills := filepath.Join(root, "custom")
	guide := filepath.Join(root, "guide.md")
	for _, dir := range []string{work, skills} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(work, "AGENTS.md"), "do-not-discover")
	write(guide, "application-guidance")
	write(filepath.Join(skills, "SKILL.md"), "---\nname: manual\ndescription: application-skill\n---\n")
	var calls, active, revision atomic.Int32
	var mu sync.Mutex
	var device *exec.Cmd
	var starts atomic.Int32
	var w *host.Workspace
	var credentials host.ComputerCredentials
	// Equivalent to mounting the same persistent state in each instance.
	file := filepath.Join(root, "credentials.json")
	stop := func() {
		mu.Lock()
		defer mu.Unlock()
		if device != nil {
			_ = device.Process.Kill()
			_ = device.Wait()
			device = nil
		}
	}
	acquire := func(ctx context.Context, scope host.ComputerScope) (func(), error) {
		if scope.SessionID == "" || scope.SessionID != scope.RootSessionID || scope.BotID == "" || scope.ComputerID != credentials.ComputerID {
			return nil, fmt.Errorf("unexpected use: %+v", scope)
		}
		calls.Add(1)
		mu.Lock()
		defer mu.Unlock()
		if device == nil {
			cmd := exec.CommandContext(t.Context(), binary, "computer", "daemon", "--root", filepath.Join(root, "persistent"), "--credentials", file)
			cmd.Env = append(os.Environ(), "HOME="+root, "ASTRAL_CONTAINER_INFO=")
			cmd.Stderr = os.Stderr
			if err := cmd.Start(); err != nil {
				return nil, err
			}
			device = cmd
			starts.Add(1)
		}
		wait, done := context.WithTimeout(ctx, 15*time.Second)
		defer done()
		if err := w.WaitComputer(wait, scope.ComputerID); err != nil {
			return nil, err
		}
		active.Add(1)
		return func() { active.Add(-1) }, nil
	}
	describe := func(_ context.Context, scope host.ComputerScope) (host.ComputerEnvironment, error) {
		if scope.ComputerID != credentials.ComputerID {
			return host.ComputerEnvironment{}, nil
		}
		available := true
		// The disconnected default must converge to the Daemon's normalized path.
		return host.ComputerEnvironment{DefaultCWD: work + "/", Available: &available,
			Instructions: fmt.Sprintf("keep-files-%s-v%d", scope.BotID, revision.Load()),
			Discovery:    &host.DiscoveryOptions{SkillRoots: []string{skills}, GuidanceFiles: []string{guide}},
		}, nil
	}
	var seq atomic.Int32
	wires := make(chan string, 12)
	provider := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		n := seq.Add(1)
		select {
		case wires <- string(body):
		default:
			http.Error(out, "unexpected model call", 400)
			return
		}
		out.Header().Set("Content-Type", "application/json")
		if n == 3 || n == 6 {
			// Keep a process alive past the return of exec_command and RunEnd.
			args, _ := json.Marshal(map[string]any{"cmd": "echo ready > started; for i in {1..400}; do [ -f finish ] && break; sleep .05; done", "yield_time_ms": 250, "login": false})
			fmt.Fprintf(out, `{"id":"tool","choices":[{"index":0,"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"exec%d","type":"function","function":{"name":"exec_command","arguments":%q}}]}}]}`, n, args)
			return
		}
		fmt.Fprintf(out, `{"id":"answer","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done-%d"}}]}`, n)
	}))
	defer provider.Close()
	var block atomic.Bool
	w = open(t, host.Config{Directory: t.TempDir(), Services: host.Services{Computers: true}, DescribeComputer: describe, AcquireComputer: acquire,
		ConfigureSession: func(context.Context, host.SessionScope) (host.SessionConfig, error) {
			return host.SessionConfig{OmitComputerInstructions: true, BeforeToolCall: func(context.Context, core.ToolContext) (core.ToolDecision, error) {
				return core.ToolDecision{Block: block.Load(), Reason: "blocked-by-application"}, nil
			}}, nil
		},
		HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true, Attachments: true, Files: true, ComputerTunnel: true}}})
	server := httptest.NewServer(w)
	defer server.Close()
	defer stop()
	setupModel(t, server.URL, provider.URL, "on-demand")
	var err error
	credentials, err = w.RegisterComputer(ctx, host.ComputerRegistration{Name: "on demand", ServerURL: server.URL, OS: runtime.GOOS})
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(credentials)
	if err != nil {
		t.Fatal(err)
	}
	write(file, string(data))
	id := credentials.ComputerID
	newSession := func(name string) string {
		bot, err := w.CreateBot(ctx, host.Bot{Meta: host.Meta{ID: name}, Name: name, DefaultModelID: "model", AllowedComputers: []string{id}, DefaultComputerID: id})
		if err != nil {
			t.Fatal(err)
		}
		sid, err := w.CreateSession(ctx, bot.ID, "example")
		if err != nil {
			t.Fatal(err)
		}
		return sid
	}
	a, b := newSession("first"), newSession("second")
	send := func(s string, n int) {
		t.Helper()
		if _, err := w.Submit(ctx, s, host.Input{ID: fmt.Sprint(n), Text: "next"}); err != nil {
			t.Fatal(err)
		}
		waitReply(t, server.URL, s, fmt.Sprintf("done-%d", n))
	}
	send(a, 1)
	first := <-wires
	if !strings.Contains(first, `\"available\":true`) || !strings.Contains(first, work) || !strings.Contains(first, "keep-files-first-v0") || strings.Contains(first, "offline or access was revoked") || strings.Contains(first, "ASTRAL_API_TOKEN") {
		t.Fatalf("bad disconnected environment: %.2300s", first)
	}
	send(a, 2)
	if strings.Count(<-wires, "keep-files-first-v0") != 1 || calls.Load() != 0 {
		t.Fatal("passive reads acquired or duplicated context")
	}
	send(a, 4)
	<-wires
	tool := <-wires
	if !strings.Contains(tool, "application-guidance") || !strings.Contains(tool, "application-skill") || strings.Contains(tool, "do-not-discover") {
		t.Fatalf("incorrect discovery: %s", tool)
	}
	if _, err := os.Stat(filepath.Join(work, "started")); err != nil || active.Load() != 1 {
		t.Fatalf("process lost its lease or default directory: %v active=%d", err, active.Load())
	}
	var view struct{ CWD string }
	if err := json.Unmarshal([]byte(request(t, server.URL, "GET", "sessions/"+a, "", 200)), &view); err != nil || view.CWD != work {
		t.Fatalf("expected the Daemon's working directory %q, got %q (%v)", work, view.CWD, err)
	}
	// A second Bot can use the same device while the process is live.
	path := "sessions/" + b + "/attachments?name=input.txt"
	var upload struct{ File struct{ ID string } }
	if err := json.Unmarshal([]byte(request(t, server.URL, "POST", path, "preserved", 200)), &upload); err != nil {
		t.Fatal(err)
	}
	if active.Load() != 1 || starts.Load() != 1 {
		t.Fatalf("unexpected concurrent usage: active=%d starts=%d", active.Load(), starts.Load())
	}
	write(filepath.Join(work, "finish"), "")
	waitFor := func(ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("waiting for computer state")
			}
		}
	}
	waitFor(func() bool { return active.Load() == 0 })
	old, err := w.GetComputer(ctx, id)
	if err != nil || !old.Online {
		t.Fatalf("first boot: %v", err)
	}
	stop()
	waitFor(func() bool { c, err := w.GetComputer(ctx, id); return err == nil && !c.Online })
	revision.Add(1)
	send(b, 5)
	if wire := <-wires; !strings.Contains(wire, "keep-files-second-v1") || strings.Contains(wire, "keep-files-first") || starts.Load() != 1 {
		t.Fatal("wrong scope or unexpected wake")
	}
	download := "files/" + upload.File.ID + "/content?session_id="
	request(t, server.URL, "GET", download+a, "", 403)
	if starts.Load() != 1 {
		t.Fatal("unauthorized use started a device")
	}
	if body := request(t, server.URL, "GET", download+b, "", 200); body != "preserved" {
		t.Fatal(body)
	}
	next, err := w.GetComputer(ctx, id)
	if err != nil || !next.Online || next.BootID == old.BootID || starts.Load() != 2 {
		t.Fatalf("reconnect: %v starts=%d", err, starts.Load())
	}
	if err = w.SelectComputer(ctx, a, id, root); err != nil {
		t.Fatal(err)
	}
	block.Store(true)
	send(a, 7)
	<-wires
	if wire := <-wires; !strings.Contains(wire, "blocked-by-application") || !strings.Contains(wire, "keep-files-first-v1") {
		t.Fatalf("expected blocked tool and new instructions in %.2200s", wire)
	}
	waitFor(func() bool { return active.Load() == 0 })
}

func TestPassiveComputerSelection(t *testing.T) {
	ctx := t.Context()
	var unavailable string
	var acquired atomic.Int32
	w := open(t, host.Config{
		Directory: t.TempDir(), Services: host.Services{Computers: true},
		HTTP: host.HTTP{Authorize: authorized, Routes: host.Routes{Models: true, Sessions: true}},
		DescribeComputer: func(_ context.Context, scope host.ComputerScope) (host.ComputerEnvironment, error) {
			if scope.ComputerID == unavailable {
				return host.ComputerEnvironment{}, fmt.Errorf("unavailable device")
			}
			available := true
			return host.ComputerEnvironment{Available: &available, DefaultCWD: "/tmp"}, nil
		},
		AcquireComputer: func(context.Context, host.ComputerScope) (func(), error) {
			acquired.Add(1)
			return nil, fmt.Errorf("no daemon")
		},
	})
	server := httptest.NewServer(w)
	defer server.Close()
	setupModel(t, server.URL, "http://localhost:9876", "fixture")
	register := func(name string) string {
		t.Helper()
		credentials, err := w.RegisterComputer(ctx, host.ComputerRegistration{Name: name, ServerURL: server.URL, OS: "linux"})
		if err != nil {
			t.Fatal(err)
		}
		return credentials.ComputerID
	}
	target, other := register("on demand"), register("other")
	unavailable = register("unavailable")
	bot, err := w.CreateBot(ctx, host.Bot{Name: "demo", DefaultModelID: "model", AllowedComputers: []string{target, unavailable}})
	if err != nil {
		t.Fatal(err)
	}
	id, err := w.CreateSession(ctx, bot.ID, "unselected broken device")
	if err != nil {
		t.Fatal(err)
	}
	if err := w.SelectComputer(ctx, id, target, ""); err != nil {
		t.Fatal(err)
	}
	for _, computer := range []string{other, unavailable} {
		if err := w.SelectComputer(ctx, id, computer, ""); err == nil {
			t.Fatal("unauthorized or unavailable device selected")
		}
	}
	if acquired.Load() != 0 {
		t.Fatal("selecting a default directory started the device")
	}
	if err := w.SelectComputer(ctx, id, target, "/custom"); err == nil || acquired.Load() != 1 {
		t.Fatal("explicit directory did not require a live binding")
	}
	var view struct {
		Computer string `json:"computer_id"`
		CWD      string `json:"cwd"`
	}
	if err := json.Unmarshal([]byte(request(t, server.URL, "GET", "sessions/"+id, "", 200)), &view); err != nil || view.Computer != target || view.CWD != "/tmp" {
		t.Fatalf("lost selected target: %+v (%v)", view, err)
	}
}
