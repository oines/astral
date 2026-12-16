package harness

import (
	"time"

	core "github.com/oines/astral-core"
)

// RunProgress is the accepted output of the active root Run. The browser adds
// the unfinished attempt's deltas until its committed total replaces them.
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
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Run != nil && e.Run.Status == "started":
			r.runProgress.Store(&RunProgress{StartedAt: e.Time, runID: e.Run.ID, version: version})
		case e.Run != nil:
			r.runProgress.Store(nil)
		case e.Generation != nil && e.Message != nil && e.Message.Role == core.RoleAssistant:
			current := r.runProgress.Load()
			if current == nil || current.runID != e.RunID || version <= current.version {
				continue
			}
			next := *current
			next.version = version
			if e.Usage.Available && !e.Usage.OutputMissing {
				next.OutputTokens += e.Usage.OutputTokens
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
				next.OutputTokens += (bytes + 3) / 4
				next.Estimated = true
			}
			r.runProgress.Store(&next)
		}
	}
}
