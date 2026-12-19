package harness

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	testshell "github.com/oines/astral/internal/testkit/shell"
)

func TestBackgroundCommandCompletion(t *testing.T) {
	for _, tc := range []struct {
		name string
		wake bool
		stop bool
	}{
		{name: "wake_idle_and_collect", wake: true},
		{name: "passive_until_next_input"},
		{name: "stop_revokes_wake", wake: true, stop: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A real shell command that cannot finish until the first Run ends.
			dir := t.TempDir()
			cmd := "until test -d release; do sleep 0.02; done; "
			if goruntime.GOOS == "windows" {
				cmd = "while (-not (Test-Path -LiteralPath release)) { Start-Sleep -Milliseconds 20 }; "
			}
			cmd += testshell.Print("completion-output")
			yielded := make(chan struct{})
			f := newFixture(t, 1, func(ctx context.Context, n int, request map[string]any) any {
				switch n {
				case 1:
					return toolReply("start", "exec_command", map[string]any{
						"cmd": cmd, "workdir": dir, "login": false, "yield_time_ms": 250, "wake_on_exit": tc.wake,
					})
				case 2:
					if lastHandle(request) == 0 {
						t.Error("command did not yield a terminal")
					}
					close(yielded)
					if tc.stop {
						<-ctx.Done()
						return nil
					}
					return textReply("Waiting for the command.")
				case 3:
					if tc.stop {
						t.Error("a stopped Run was reactivated")
						return textReply("unexpected")
					}
					id := lastHandle(request)
					notices := wireMessagesStartingWith(request, "<command_sessions>")
					if len(notices) != 1 || id == 0 || !strings.Contains(notices[0], strconv.Itoa(id)+": exited") {
						t.Errorf("expected one exit notice for terminal %d, got %q", id, notices)
					}
					return toolReply("collect", "write_stdin", map[string]any{"session_id": id, "chars": ""})
				case 4:
					results := wireMessagesStartingWith(request, "Chunk ID:")
					if len(results) != 2 || !strings.Contains(results[1], "Process exited with code 0") || !strings.Contains(results[1], "completion-output") {
						t.Errorf("write_stdin did not collect the result: %q", results)
					}
					return textReply("Collected.")
				default:
					t.Errorf("unexpected generation %d", n)
					return textReply("unexpected")
				}
			})
			ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
			defer cancel()
			if _, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "run", Text: "Start the command."}); err != nil {
				t.Fatal(err)
			}
			select {
			case <-yielded:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if tc.stop {
				if err := f.service.Stop(ctx, f.session.ID); err != nil {
					t.Fatal(err)
				}
			}
			first := f.idle(t, f.session.ID)
			if f.count() != 2 || first.LastRun == nil || (first.LastRun.Status == "cancelled") != tc.stop {
				t.Fatalf("unexpected initial Run: %+v", first.LastRun)
			}

			watch, stop := f.service.WatchProcesses(f.session.ID)
			defer stop()
			if err := os.Mkdir(filepath.Join(dir, "release"), 0700); err != nil {
				t.Fatal(err)
			}
			var status ProcessStatus
			select {
			case status = <-watch:
				if status.Running || status.ExitCode == nil || *status.ExitCode != 0 {
					t.Fatalf("unexpected terminal status: %+v", status)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			key := "command-exit:" + status.ExecutionID
			if tc.stop {
				// Allow the batched completion to flush after the observed exit.
				<-time.After(150 * time.Millisecond)
				_, err := f.coreStore.LookupInput(ctx, f.session.ID, key)
				if !errors.Is(err, core.ErrNotFound) || f.count() != 2 {
					t.Fatalf("stopped command submitted input: %v, %d generations", err, f.count())
				}
				return
			}
			if !tc.wake {
				eventually(t, ctx, func() bool {
					receipt, err := f.coreStore.LookupInput(ctx, f.session.ID, key)
					return err == nil && receipt.Kind == core.InputContext
				})
				if f.count() != 2 || f.idle(t, f.session.ID).LastRun.ID != first.LastRun.ID {
					t.Fatal("passive notice started a Run")
				}
				if _, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "check", Text: "Check the command."}); err != nil {
					t.Fatal(err)
				}
			}
			eventually(t, ctx, func() bool { return f.count() >= 4 })
			last := f.idle(t, f.session.ID)
			if f.count() != 4 || last.LastRun.ID == first.LastRun.ID || last.LastRun.Status != "completed" {
				t.Fatalf("expected one new completed Run, got %+v after %d generations", last.LastRun, f.count())
			}
		})
	}
}
