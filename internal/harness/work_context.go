package harness

import (
	"context"
	"encoding/json"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/workgraph"
)

const workContextKind = "astral.work_graph"

type workContextMetadata struct {
	SessionID    string `json:"session_id"`
	CompactionID string `json:"compaction_id,omitempty"`
	workgraph.Projection
}

// Read a checkpoint from the candidate's own committed prefix. A discarded
// candidate, a failed commit or a shared Fork cannot consume this session's
// next update. No model calls, storage changes or wakeups originate here.
func (r *runtime) appendWorkContext(ctx context.Context, b core.ContextBoundary, batch []core.Message) []core.Message {
	if head, err := r.service.WorkGraph.Head(ctx, r.agentID); err != nil || head == 0 {
		return batch
	}
	var previous workContextMetadata
	var known []string
	seenAssistant, localRequest := false, false
	messages := b.Context.Request.Messages
	for i := len(messages) - 1; i >= 0; i-- {
		m := &messages[i]
		if m.ContextKind == workContextKind {
			var point workContextMetadata
			if json.Unmarshal(m.Metadata, &point) == nil && point.SessionID == r.id {
				previous = point
				break
			}
		}
		if m.ContextKind == identityKind {
			var identity identityMetadata
			if json.Unmarshal(m.Metadata, &identity) == nil {
				if identity.SessionID != r.id {
					break
				}
				localRequest = localRequest || seenAssistant
			}
		}
		if m.Role == core.RoleAssistant {
			seenAssistant = true
		}
		// Only inspect the latest native receipts. An older work ID does
		// not imply that a later correction to the same record was seen.
		if !seenAssistant && m.Role == core.RoleTool && !m.IsError && (m.Name == "work" || m.Name == "spawn_agent" || m.Name == "agent_control") && len(m.Content) > 0 {
			var result struct {
				ID     string `json:"id"`
				WorkID string `json:"work_id"`
			}
			if json.Unmarshal([]byte(m.Content[0].Text), &result) == nil {
				if result.WorkID != "" {
					known = append(known, result.WorkID)
				}
				if result.ID != "" {
					known = append(known, result.ID)
				}
			}
		}
	}
	overview := previous.SessionID == "" && !localRequest || b.Reason == "after_compact" && previous.CompactionID != b.CompactionID
	text, next, err := r.service.WorkGraph.Project(ctx, r.agentID, r.id, previous.Projection, overview, known)
	if err != nil || text == "" {
		return batch
	}
	compact := b.CompactionID
	if compact == "" {
		compact = previous.CompactionID
	}
	return append(batch, core.Message{Role: core.RoleUser, ContextKind: workContextKind,
		Content: core.Text(text), Metadata: encode(workContextMetadata{SessionID: r.id, CompactionID: compact, Projection: next})})
}
