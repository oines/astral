package harness

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	core "github.com/oines/astral-core"
)

func previewFragment(attempt string, index int, name, text string) core.Event {
	data, _ := json.Marshal(map[string]string{"name": name, "opaque": "private data"})
	return core.Event{Type: core.EventMessageUpdate, AttemptID: attempt, Model: &core.ModelEvent{Type: "tool_call_delta", ContentIndex: &index, Text: text, Data: data}}
}

func TestToolPreviewsIsolateInterleavedCallsAndAttempts(t *testing.T) {
	var previews ToolPreviews
	for _, tt := range []struct {
		attempt    string
		index      int
		name, text string
		want       *ToolPreview
	}{
		{"a", 0, "edit", `{"path":"src/`, &ToolPreview{Name: "edit"}},
		{"a", 1, "write", `{"path":"C:\\src\\a.ts","content":"`, &ToolPreview{Name: "write", Filename: "a.ts"}},
		{"a", 2, "web_search", `{"query":"not a filename"}`, &ToolPreview{Name: "web_search"}},
		{"a", 0, "edit", `目录/文\u4ef6.go",`, &ToolPreview{Name: "edit", Filename: "文件.go"}},
		{"a", 1, "write", strings.Repeat("private", 50000), nil},
		{"a", 2, "web_search", `"}`, nil},
		{"b", 0, "read", `{"path":"other.txt"}`, &ToolPreview{Name: "read", Filename: "other.txt"}},
		{"b", 1, "write", `{"content":"` + strings.Repeat("b", 4096), &ToolPreview{Name: "write"}},
		{"b", 1, "write", `","path":"late.txt"}`, nil},
		{"b", 2, "handoff", `{"summary":"private"}`, &ToolPreview{Name: "handoff"}},
	} {
		e := previewFragment(tt.attempt, tt.index, tt.name, tt.text)
		got := previews.Observe(&e)
		if (got == nil) != (tt.want == nil) || got != nil && *got != *tt.want {
			t.Fatalf("%s/%d: got %+v want %+v", tt.attempt, tt.index, got, tt.want)
		}
	}
	for i, v := range previews.calls {
		if v != nil {
			t.Errorf("retained argument data for %d", i)
		}
	}
	previews.Observe(&core.Event{Type: core.EventAttemptFailed})
	if previews.calls != nil {
		t.Fatal("failed attempt retained hints")
	}
}

func TestToolPreviewWaitsForCompletePath(t *testing.T) {
	var previews ToolPreviews
	for _, text := range []string{`{"path":"a\`, `"`, `b`, `.go"`} {
		e := previewFragment("a", 0, "edit", text)
		got := previews.Observe(&e)
		if text == `.go"` {
			if got == nil || got.Filename != `a"b.go` {
				t.Fatalf("missing filename: %+v", got)
			}
		} else if got != nil && got.Filename != "" {
			t.Fatalf("partial filename: %+v", got)
		}
	}
}

func BenchmarkToolPreviewStream(b *testing.B) {
	for _, n := range []int{1, 32} {
		b.Run(fmt.Sprintf("%d-calls", n), func(b *testing.B) {
			var previews ToolPreviews
			var initial, body []core.Event
			for i := 0; i < n; i++ {
				initial = append(initial, previewFragment("a", i, "write", `{"path":"src/main.go","content":"`))
				body = append(body, previewFragment("a", i, "write", strings.Repeat("x", 256)))
			}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				for i := range initial {
					previews.Observe(&initial[i])
				}
				for i := range 8192 {
					previews.Observe(&body[i%n])
				}
				previews.Observe(&core.Event{Type: core.EventAttemptEnd})
			}
		})
	}
}
