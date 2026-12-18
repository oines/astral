package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/testkit"
)

func TestToolPreviewsReachSSEBeforeCallCommit(t *testing.T) {
	// Interleave calls after a reasoning block at content index zero.
	fragments := []struct {
		index           int
		name, arguments string
		want            *harness.ToolPreview
	}{
		{0, "write", `{"path":"src/`, &harness.ToolPreview{Name: "write"}},
		{1, "edit", `{"path":"docs/gui`, &harness.ToolPreview{Name: "edit"}},
		{2, "read", `{"path":"private/` + strings.Repeat("a", 120) + `.txt"}`, &harness.ToolPreview{Name: "read", Filename: strings.Repeat("a", 60)}},
		{0, "", `main.go","content":"`, &harness.ToolPreview{Name: "write", Filename: "main.go"}},
		{1, "", `de.md","edits":[{"oldText":"one","newText":"`, &harness.ToolPreview{Name: "edit", Filename: "guide.md"}},
		{0, "", strings.Repeat("x", 8192), nil},
		{1, "", `two"}]}`, nil},
		{0, "", `"}`, nil},
	}
	finish := make(chan struct{})
	release := sync.OnceFunc(func() { close(finish) })
	defer release()
	p := testkit.New(t, 0, func(_ context.Context, n int, _ map[string]any) any {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			send := func(delta map[string]any, reason any) {
				choice := map[string]any{"index": 0, "delta": delta, "finish_reason": reason}
				payload := testkit.JSON(map[string]any{"id": "preview", "choices": []any{choice}})
				fmt.Fprintf(w, "data: %s\n\n", payload)
				w.(http.Flusher).Flush()
			}
			if n == 1 {
				send(map[string]any{"role": "assistant", "reasoning_content": "Prepare the files."}, nil)
				for _, part := range fragments {
					call := map[string]any{
						"index": part.index, "id": fmt.Sprintf("call-%d", part.index), "type": "function",
						"function": map[string]any{"name": part.name, "arguments": part.arguments},
					}
					send(map[string]any{"tool_calls": []any{call}}, nil)
				}
				// Hold the provider open until the Owner has seen every delta.
				select {
				case <-finish:
				case <-r.Context().Done():
					return
				}
				send(map[string]any{}, "tool_calls")
			} else {
				send(map[string]any{"role": "assistant", "content": "Done."}, "stop")
			}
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
	_, server := apiFixture(t, p)
	stream, _ := openInvalidationStream(t, p, server)
	invalidationOwnerPost(t, p, server, "/inputs", harness.InputRequest{ID: "preview", Text: "Prepare the files."})
	ctx, cancel := context.WithTimeout(p.Context, 10*time.Second)
	defer cancel()
	for i := 0; i < len(fragments); {
		select {
		case frame, ok := <-stream.frames:
			if !ok || frame.err != nil || frame.kind == "resync" {
				t.Fatalf("preview stream ended before delta %d: %+v", i, frame)
			}
			event := frame.event
			if event.Entry != nil && event.Entry.Generation != nil {
				t.Fatal("assistant committed before its tool-call previews")
			}
			if event.Core == nil || event.Core.Model == nil {
				continue
			}
			m := event.Core.Model
			if len(m.Data) != 0 || len(m.Metadata) != 0 {
				t.Fatalf("provider payload leaked on %q", m.Type)
			}
			if m.Type != "tool_call_delta" {
				if event.ToolPreview != nil {
					t.Fatalf("unexpected preview on %q", m.Type)
				}
				continue
			}
			part := fragments[i]
			if m.ContentIndex == nil || *m.ContentIndex != part.index+1 || m.Text != part.arguments {
				t.Fatalf("tool delta %d lost its content index or payload", i)
			}
			got := event.ToolPreview
			if (got == nil) != (part.want == nil) || got != nil && *got != *part.want {
				t.Fatalf("delta %d: got %+v, want %+v", i, got, part.want)
			}
			i++
		case <-ctx.Done():
			t.Fatalf("missing preview delta %d: %v", i, ctx.Err())
		}
	}
	release()
	p.Idle(t, p.Session.ID)
}
