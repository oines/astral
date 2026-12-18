package harness

import (
	"strings"

	"github.com/MoeForge/moego/ojson"
	core "github.com/oines/astral-core"
)

// ToolPreview is a display hint only. Partial arguments cannot start tools or
// enter history. No opaque provider fields are forwarded to the client.
type ToolPreview struct {
	Name     string `json:"name"`
	Filename string `json:"filename,omitempty"`
}

// ToolPreviews belongs to one live stream. Content indices identify parallel
// calls even before the provider sends tool call IDs.
type ToolPreviews struct {
	attempt string
	calls   map[int]*filePreview
}

type filePreview struct {
	name   string
	prefix []byte
}

const previewPrefixLimit = 1024

// Observe returns a hint only when a name or complete filename first becomes
// available. A nil map value marks a call whose remaining deltas cost one lookup.
func (p *ToolPreviews) Observe(e *core.Event) *ToolPreview {
	if e.Type == core.EventAttemptFailed || e.Type == core.EventAttemptEnd || e.Type == core.EventRunEnd {
		*p = ToolPreviews{}
		return nil
	}
	m := e.Model
	if e.Type != core.EventMessageUpdate || m == nil || m.Type != "tool_call_delta" || m.ContentIndex == nil || e.AttemptID == "" {
		return nil
	}
	if p.attempt != e.AttemptID {
		*p = ToolPreviews{attempt: e.AttemptID, calls: make(map[int]*filePreview)}
	}
	i := *m.ContentIndex
	call, seen := p.calls[i]
	if !seen {
		name := ojson.GetBytesNoCopy(m.Data, "name")
		if name.Type != ojson.String || name.Str == "" || len(name.Str) > 128 {
			return nil
		}
		switch name.Str {
		case "read", "write", "edit":
			call = &filePreview{name: strings.Clone(name.Str)}
			p.calls[i] = call
		default:
			p.calls[i] = nil
			return &ToolPreview{Name: strings.Clone(name.Str)}
		}
	}
	if call == nil {
		return nil
	}
	// Inspect only a small prefix, never assemble the generated file. Most
	// providers send path before content/edits. A late path simply gets no hint.
	chunk := m.Text[:min(len(m.Text), previewPrefixLimit-len(call.prefix))]
	call.prefix = append(call.prefix, chunk...)
	if strings.ContainsRune(chunk, '"') {
		if target := activityToolTarget(call.name, call.prefix); target != "" {
			p.calls[i] = nil
			return &ToolPreview{Name: call.name, Filename: target}
		}
	}
	if len(call.prefix) == previewPrefixLimit {
		p.calls[i] = nil
	}
	if !seen {
		return &ToolPreview{Name: call.name}
	}
	return nil
}
