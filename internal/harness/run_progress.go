package harness

import (
	"time"

	core "github.com/oines/astral-core"
)

// RunProgress tracks the active Run for context collection. Only root
// sessions accumulate output for the browser's live token count.
type RunProgress struct {
	StartedAt    time.Time `json:"started_at"`
	OutputTokens int       `json:"output_tokens"`
	Estimated    bool      `json:"estimated,omitempty"`
	runID        string
	version      uint64
}

// Core serializes commits for this Session. Publish immutable values so views
// need neither a second lock nor a scan when a Run exceeds the timeline page.
func (r *runtime) recordRunProgress(entries []core.Entry, version uint64) {
	current := r.runProgress.Load()
	if current != nil && version <= current.version {
		return
	}
	next := current
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Run != nil && e.Run.Status == "started":
			next = &RunProgress{StartedAt: e.Time, runID: e.Run.ID, version: version}
		case e.Run != nil:
			next = nil
		case r.subagent == nil && e.Generation != nil && e.Message != nil && e.Message.Role == core.RoleAssistant:
			if next == nil || next.runID != e.RunID {
				continue
			}
			updated := *next
			updated.version = version
			if e.Usage.Available && !e.Usage.OutputMissing {
				updated.OutputTokens += e.Usage.OutputTokens
			} else {
				// Roughly four UTF-8 bytes per token, matching the live estimate.
				// Read lengths only, without copying or encoding the arguments.
				bytes := 0
				for _, part := range e.Message.Content {
					bytes += len(part.Text)
					if part.ToolCall != nil {
						bytes += len(part.ToolCall.Arguments)
					}
				}
				updated.OutputTokens += (bytes + 3) / 4
				updated.Estimated = true
			}
			next = &updated
		}
	}
	if next != current {
		r.runProgress.Store(next)
	}
}
