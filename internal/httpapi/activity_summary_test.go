package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/testkit"
)

func TestActivityStreamsUseOnlyMainModelAndNativeHeadings(t *testing.T) {
	for _, scenario := range []struct {
		name     string
		mode     string
		watchers int
		acp      bool
	}{
		{name: "unobserved"},
		{name: "disabled", mode: "disabled", watchers: 2},
		{name: "default", watchers: 2},
		{name: "follow", mode: "follow", watchers: 2},
		{name: "configured model", mode: "model", watchers: 2},
		{name: "ACP user goal", watchers: 1, acp: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const clientName = `Editor "Desk" & Lab`
			const goalHead = "Compare password rules at http://example.test/docs."
			goal := goalHead + " Preserve <scope> & original text.\n" + strings.Repeat("More background. ", 20) + "fixture-only-opaque-value"
			var calls atomic.Int64
			startReasoning, startHeading, mainMayFinish := make(chan struct{}), make(chan struct{}), make(chan struct{})
			cancelled := make(chan struct{})
			defer close(cancelled)
			p := testkit.New(t, 0, func(_ context.Context, _ int, _ map[string]any) any {
				if calls.Add(1) != 1 {
					t.Error("unexpected secondary model request")
				}
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					w.Header().Set("Content-Type", "text/event-stream")
					writeDelta := func(delta map[string]string, finish any) {
						raw, _ := json.Marshal(map[string]any{"id": "activity-fixture", "choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}}})
						fmt.Fprintf(w, "data: %s\n\n", raw)
						w.(http.Flusher).Flush()
					}
					await := func(stage <-chan struct{}) bool {
						select {
						case <-stage:
							return true
						case <-r.Context().Done():
							return false
						case <-cancelled:
							return false
						}
					}
					if !await(startReasoning) {
						return
					}
					// Exceed the former 300-character model threshold while
					// leaving the first stage without a usable title.
					writeDelta(map[string]string{"role": "assistant", "reasoning_content": strings.Repeat("Checking secret handling. ", 15)}, nil)
					if !await(startHeading) {
						return
					}
					writeDelta(map[string]string{"reasoning_content": "\n**Checking the rules**\n"}, nil)
					if !await(mainMayFinish) {
						return
					}
					writeDelta(map[string]string{"content": "The output is ready."}, "stop")
					fmt.Fprint(w, "data: [DONE]\n\n")
				})
			})
			if err := p.Store.Get(p.Context, "models", p.Profile.ID, &p.Profile); err != nil {
				t.Fatal(err)
			}
			p.Profile.Overrides = map[string]json.RawMessage{"streaming": testkit.JSON(true)}
			if err := p.Harness.Models.SaveProfile(p.Context, &p.Profile); err != nil {
				t.Fatal(err)
			}
			p.Agent.ActivitySummaryMode = scenario.mode
			if scenario.mode == "model" {
				p.Agent.ActivitySummaryModelID = p.Profile.ID
			}
			if err := p.Harness.SaveAgent(p.Context, &p.Agent); err != nil {
				t.Fatal(err)
			}
			title := "Activity preview"
			if err := p.Harness.SaveSessionPresentation(p.Context, p.Session.ID, &title, nil, nil, nil); err != nil {
				t.Fatal(err)
			}
			_, server := apiFixture(t, p)
			var streams []*invalidationStream
			for range scenario.watchers {
				stream, _ := openInvalidationStream(t, p, server)
				streams = append(streams, stream)
			}
			input := harness.InputRequest{ID: "activity-input", Text: goal}
			if scenario.acp {
				if _, err := p.Harness.SubmitACP(p.Context, p.Session.ID, input, clientName); err != nil {
					t.Fatal(err)
				}
			} else {
				invalidationOwnerPost(t, p, server, "/inputs", input)
			}
			for _, stream := range streams {
				waitActivityStatus(t, p.Context, stream, "working", "", "")
			}
			close(startReasoning)
			for _, stream := range streams {
				waitActivityStatus(t, p.Context, stream, "working", "rule", "thinking")
			}
			close(startHeading)
			for _, stream := range streams {
				waitActivityStatus(t, p.Context, stream, "working", "native_reasoning", "Checking the rules")
			}
			close(mainMayFinish)
			for _, stream := range streams {
				waitActivityStatus(t, p.Context, stream, "idle", "", "")
			}
			testkit.Await(t, p.Context, func() bool {
				snapshot, err := p.Harness.Snapshot(p.Context, p.Session.ID)
				return err == nil && snapshot.State.LastRun != nil && !snapshot.Running
			})
			if got := calls.Load(); got != 1 {
				t.Fatalf("all model calls = %d, want 1", got)
			}
			if !scenario.acp {
				return
			}
			response := request(t, p.Context, server, http.MethodGet, "/api/v1/sessions/"+p.Session.ID+"/timeline", nil, true)
			defer response.Body.Close()
			var page gateway.HistoryPage
			if err := json.NewDecoder(response.Body).Decode(&page); response.StatusCode != http.StatusOK || err != nil {
				t.Fatalf("timeline: status %d, decode error %v", response.StatusCode, err)
			}
			for _, entry := range page.Entries {
				if entry.InputID != input.ID || entry.Message == nil || entry.Message.Role != core.RoleUser {
					continue
				}
				var metadata messages.Metadata
				if err := json.Unmarshal(entry.Message.Metadata, &metadata); err != nil {
					t.Fatal(err)
				}
				if metadata.Source != "acp" || metadata.DisplayText != goal || metadata.Sender.ID != "owner" || metadata.Sender.Name != "Owner" {
					t.Fatalf("unexpected ACP timeline metadata: %+v", metadata)
				}
				for _, part := range entry.Message.Content {
					if part.Type == "text" && part.Text != "" {
						t.Fatal("timeline leaked the model input text")
					}
				}
				return
			}
			t.Fatal("the Owner timeline is missing the ACP user message")
		})
	}
}

func waitActivityStatus(t *testing.T, ctx context.Context, stream *invalidationStream, want, source, text string) {
	t.Helper()
	deadline, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	for {
		select {
		case frame, ok := <-stream.frames:
			if !ok || frame.err != nil || frame.kind == "resync" {
				t.Fatalf("activity stream ended waiting for %s: %+v", want, frame)
			}
			status := frame.event.ActivityStatus
			if status == nil {
				continue
			}
			if status.Source == "summarizer" {
				t.Fatalf("unexpected generated summary %+v", status)
			}
			if status.State == want {
				if status.Source != source || status.Text != text {
					t.Fatalf("want source %q text %q, got %+v", source, text, status)
				}
				return
			}
		case <-deadline.Done():
			t.Fatalf("missing activity status %s: %v", want, deadline.Err())
		}
	}
}
