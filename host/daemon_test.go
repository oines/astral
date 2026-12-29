//go:build !daemon

package host

import (
	"bytes"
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
	"slices"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/standardtools"
	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	testshell "github.com/oines/astral/internal/testkit/shell"
)

// The embedding application only provides the enrollment. The executable,
// working files and lifetime of this Computer belong to its external host.
func TestIndependentDaemon(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	root := t.TempDir()
	binary := filepath.Join(root, "astral-daemon")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.CommandContext(ctx, "go", "build", "-tags", "daemon", "-o", binary, "./cmd/daemon")
	build.Dir = ".."
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build standalone Daemon: %v\n%s", err, out)
	}

	w, err := Open(ctx, Config{
		Directory: t.TempDir(), Services: Services{Computers: true},
		HTTP: HTTP{
			Routes: Routes{Computers: true, EnrollComputers: true, ManageComputers: true, ComputerTunnel: true},
			Authorize: func(r *http.Request) context.Context {
				if r.Header.Get("Authorization") != "Bearer fixture-owner" {
					return nil
				}
				return r.Context()
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := w.Close(); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(http.StripPrefix("/workspace", w))
	t.Cleanup(server.Close)
	address := server.URL + "/workspace"
	request := func(method, path string, input, output any) {
		t.Helper()
		var body io.Reader
		if input != nil {
			raw, err := json.Marshal(input)
			if err != nil {
				t.Fatal(err)
			}
			body = bytes.NewReader(raw)
		}
		req, err := http.NewRequestWithContext(ctx, method, address+"/api/v1/computers"+path, body)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer fixture-owner")
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s %s: %s", method, path, res.Status)
		}
		if output != nil {
			if err := json.NewDecoder(res.Body).Decode(output); err != nil {
				t.Fatal(err)
			}
		}
	}

	rt := &w.runtime
	provider := domain.Provider{Name: "offline", Protocol: "openai-completions", Dialect: "openai", BaseURL: server.URL}
	if err := rt.Harness.Models.SaveProvider(ctx, &provider, nil, nil); err != nil {
		t.Fatal(err)
	}
	profile := domain.ModelProfile{Name: "test", ProviderID: provider.ID, ModelID: "fixture", Recommendations: map[string]json.RawMessage{
		"context_window": json.RawMessage("128000"), "max_output_tokens": json.RawMessage("4096"),
	}}
	if err := rt.Harness.Models.SaveProfile(ctx, &profile); err != nil {
		t.Fatal(err)
	}
	bot, err := w.CreateBot(ctx, Bot{Name: "remote", DefaultModelID: profile.ID})
	if err != nil {
		t.Fatal(err)
	}
	session, err := w.CreateSession(ctx, bot.ID, "external")
	if err != nil {
		t.Fatal(err)
	}

	var pairing computers.EnrollmentResult
	request("POST", "/enrollments", map[string]any{"server_url": address, "container": false}, &pairing)
	raw, err := json.Marshal(map[string]string{
		"server_url": address, "server_pin": pairing.ServerPin,
		"enrollment_id": pairing.Enrollment.ID, "token": pairing.Token,
	})
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "pairing.json")
	if err := os.WriteFile(file, raw, 0600); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "external root")
	daemon := func(ctx context.Context, dir string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, binary, "computer", "connect", "--foreground", "--root", dir, "--enrollment-file", file)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "HOME="+root, "USERPROFILE="+root, "ASTRAL_CONTAINER_INFO=")
		return cmd
	}
	start := func(previousBoot string) (domain.OwnerComputerStatus, func()) {
		t.Helper()
		processCtx, stop := context.WithCancel(ctx)
		cmd := daemon(processCtx, data)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Start(); err != nil {
			stop()
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		join := func() { stop(); <-done }
		t.Cleanup(join)
		timeout := time.NewTimer(20 * time.Second)
		defer timeout.Stop()
		tick := time.NewTicker(25 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-done:
				t.Fatalf("Daemon exited before connecting: %s", stderr.String())
			case <-timeout.C:
				join()
				t.Fatalf("Daemon failed to connect: %s", stderr.String())
			case <-tick.C:
				var listed []domain.OwnerComputerStatus
				request("GET", "", nil, &listed)
				if len(listed) == 1 && listed[0].Online && listed[0].BootID != "" && listed[0].BootID != previousBoot {
					return listed[0], join
				}
			}
		}
	}

	first, stop := start("")
	// A consumed enrollment cannot bootstrap a different machine. Only
	// credentials in the original root can reconnect.
	replayCtx, endReplay := context.WithTimeout(ctx, 10*time.Second)
	defer endReplay()
	if out, err := daemon(replayCtx, t.TempDir()).CombinedOutput(); err == nil || !strings.Contains(string(out), "enrollment expired or invalid") {
		t.Fatalf("enrollment replay not rejected: %v %s", err, out)
	}
	var registered domain.Enrollment
	request("GET", "/enrollments/"+pairing.Enrollment.ID, nil, &registered)
	if registered.ComputerID != first.ID || !first.ComputerAPIDisabled || first.Kind != "remote" {
		t.Fatal("remote registration changed the pairing policy")
	}
	bind := func() (domain.ExecutionBinding, error) {
		return rt.Hub.Bind(ctx, bot.ID, session, first.ID, "")
	}
	if _, err := bind(); err == nil {
		t.Fatal("registration granted Bot access")
	}
	bot.AllowedComputers = []string{first.ID}
	bot.DefaultComputerID = first.ID
	if _, err = w.UpdateBot(ctx, bot); err != nil {
		t.Fatal(err)
	}
	binding, err := bind()
	if err != nil {
		t.Fatal(err)
	}
	invocation := func(b domain.ExecutionBinding) core.Invocation {
		return core.Invocation{SessionID: session, ExecutionID: domain.ID("exec"), Binding: computers.BindingJSON(b)}
	}
	backend := &computers.Backend{Hub: rt.Hub}
	p, err := backend.StartProcess(ctx, invocation(binding), standardtools.ProcessRequest{
		Command: testshell.WriteFile("proof.txt", "external") + "; " + testshell.ReadLine("remote:"), TTY: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Write(ctx, []byte("confirmed\n")); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(p.Output())
	_ = p.Output().Close()
	if err != nil {
		t.Fatal(err)
	}
	if code, err := p.Wait(); err != nil || code != 0 || !strings.Contains(string(out), "remote:confirmed") {
		t.Fatalf("external command: %q (%d, %v)", out, code, err)
	}
	fs, err := backend.FileSystem(ctx, invocation(binding))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(binding.CWD, "proof.txt")
	if got, err := fs.ReadFile(ctx, path); err != nil || string(got) != "external" {
		t.Fatalf("read command result: %q, %v", got, err)
	}
	if err := fs.WriteFile(ctx, path, []byte("persisted")); err != nil {
		t.Fatal(err)
	}
	skill := filepath.Join(binding.CWD, ".agents", "skills", "fixture")
	if err := fs.MkdirAll(ctx, skill); err != nil {
		t.Fatal(err)
	}
	if err := fs.WriteFile(ctx, filepath.Join(skill, "SKILL.md"), []byte("---\nname: fixture\ndescription: External discovery.\n---\n")); err != nil {
		t.Fatal(err)
	}
	found, err := rt.Hub.Discover(ctx, binding)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(found.Skills, func(s computers.DiscoveredSkill) bool {
		return s.Name == "fixture" && s.Scope == "workspace"
	}) {
		t.Fatal("Daemon did not discover the workspace skill")
	}

	stop()
	second, _ := start(first.BootID)
	if second.ID != first.ID {
		t.Fatal("Daemon restart registered another Computer")
	}
	if _, err := fs.ReadFile(ctx, path); err == nil {
		t.Fatal("old grant followed a replacement process")
	}
	fresh, err := bind()
	if err != nil || fresh.BootID != second.BootID {
		t.Fatal("could not bind the replacement", err)
	}
	fs, err = backend.FileSystem(ctx, invocation(fresh))
	if err != nil {
		t.Fatal(err)
	}
	if got, err := fs.ReadFile(ctx, path); err != nil || string(got) != "persisted" {
		t.Fatalf("reopened file: %q, %v", got, err)
	}
	request("POST", "/"+first.ID+"/revoke", nil, nil)
	if _, err := bind(); err == nil {
		t.Fatal("revoked Computer accepted a new binding")
	}
	if _, err := fs.ReadFile(ctx, path); err == nil {
		t.Fatal("revoked grant still read files")
	}
	var revoked []domain.OwnerComputerStatus
	request("GET", "", nil, &revoked)
	if len(revoked) != 1 || !revoked[0].Revoked {
		t.Fatal("revocation was not persisted")
	}
	request("DELETE", fmt.Sprintf("/%s?revision=%d", first.ID, revoked[0].Revision), nil, nil)
	if got, err := os.ReadFile(path); err != nil || string(got) != "persisted" {
		t.Fatalf("registration deletion touched external files: %q, %v", got, err)
	}
}
