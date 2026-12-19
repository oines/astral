package harness

import (
	"encoding/json"
	"time"

	core "github.com/oines/astral-core"
)

const timeContextKind = "astral.time"

type timeUpdate struct {
	RunID string    `json:"run_id"`
	Zone  string    `json:"zone"`
	At    time.Time `json:"at"`
}

// Read the last committed marker, not a runtime timer. A discarded candidate
// must not consume an update, and replay of a frozen attempt keeps its old time.
func appendTimeUpdate(batch []core.Message, boundary core.ContextBoundary, runID, zone string, now time.Time) []core.Message {
	if boundary.Reason != "after_compact" {
		messages := boundary.Context.Request.Messages
		for i := len(messages) - 1; i >= 0; i-- {
			if messages[i].ContextKind != timeContextKind {
				continue
			}
			var last timeUpdate
			if json.Unmarshal(messages[i].Metadata, &last) == nil && last.RunID == runID && last.Zone == zone &&
				now.Year() == last.At.Year() && now.YearDay() == last.At.YearDay() && now.Sub(last.At) < 5*time.Minute {
				return batch
			}
			break
		}
	}
	return append(batch, core.Message{
		Role: core.RoleUser, ContextKind: timeContextKind,
		Content:  core.Text("<current_time>" + now.Format(time.RFC3339) + "</current_time>"),
		Metadata: encode(timeUpdate{RunID: runID, Zone: zone, At: now}),
	})
}
