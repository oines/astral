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

// Core serializes a Session's Commit and its immediate LookupCommit. A lost
// receipt needs at most one candidate, never the message or tool arguments.
type pendingRunProgress struct {
	commitID      string
	version       uint64
	before, after *RunProgress
}

func progressReceiptMatches(receipt core.Receipt, id string, version uint64) bool {
	return receipt.CommitID == id && receipt.Version == version && receipt.CurrentVersion == version
}

func (s *subagentWakeStore) trackRunProgress(commit core.Commit, receipt core.Receipt, err error) {
	before := s.runtime.runProgress.Load()
	version := commit.ExpectedVersion + 1
	after := nextRunProgress(before, commit.Entries, version)
	if before == after {
		return
	}
	if err != nil {
		s.pending.Store(&pendingRunProgress{commit.ID, version, before, after})
	} else if progressReceiptMatches(receipt, commit.ID, version) {
		s.runtime.runProgress.Store(after)
	}
}

func (s *subagentWakeStore) confirmRunProgress(commitID string, receipt core.Receipt, err error) {
	p := s.pending.Load()
	if p == nil || p.commitID != commitID || !s.pending.CompareAndSwap(p, nil) {
		return
	}
	if err == nil && progressReceiptMatches(receipt, commitID, p.version) {
		s.runtime.runProgress.CompareAndSwap(p.before, p.after)
	}
}

// Never mutate a published snapshot. A replay leaves the current value intact.
func nextRunProgress(current *RunProgress, entries []core.Entry, version uint64) *RunProgress {
	if current != nil && version <= current.version {
		return current
	}
	for i := range entries {
		e := &entries[i]
		switch {
		case e.Run != nil && e.Run.Status == "started":
			current = &RunProgress{StartedAt: e.Time, runID: e.Run.ID, version: version}
		case e.Run != nil:
			current = nil
		case e.Generation != nil && e.Message != nil && e.Message.Role == core.RoleAssistant:
			if current == nil || current.runID != e.RunID {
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
			current = &next
		}
	}
	return current
}
