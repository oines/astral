package harness

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const subagentActivityCursorKind = "subagent_activity_cursor"

type subagentActivityCursor struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
	Sequence  uint64 `json:"sequence"`
	Cursor    string `json:"cursor,omitempty"`
}

type subagentActivityRecord struct {
	domain.Meta
	AgentID  string                  `json:"agent_id"`
	Activity domain.SubagentActivity `json:"activity"`
}

func (s *Service) SubagentActivities(ctx context.Context, id, cursor string, limit int, reverse bool) (domain.SubagentActivityPage, error) {
	if _, err := s.storedSession(ctx, id); err != nil {
		return domain.SubagentActivityPage{}, err
	}
	return s.Store.SubagentActivities(ctx, id, cursor, limit, reverse)
}

// This projection is separate from model report delivery. A failed or paused
// parent must still show its child's actual lifecycle, including cancellation.
// Only Run facts are scanned; neither context nor assistant bodies are loaded.
func (s *Service) recordSubagentActivities(ctx context.Context, child domain.Session, state core.RuntimeState) (bool, error) {
	s.mu.Lock()
	live := s.runtimes[child.ID]
	s.mu.Unlock()
	if live != nil {
		if session := live.core.Load(); session == nil || session.RolloutID() != state.RolloutID {
			live = nil
		}
	}
	var parent domain.Session
	if err := s.Store.Get(ctx, "sessions", child.SubagentParentID, &parent); domain.IsMissing(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if parent.Deletion != nil {
		return false, nil
	}
	var cursor subagentActivityCursor
	if err := s.Store.Maintenance(ctx, subagentActivityCursorKind, child.ID, &cursor); err != nil {
		if !domain.IsMissing(err) {
			return false, err
		}
	} else if live != nil && live.activityVersion.Load() == state.Version {
		return false, nil
	}
	page, err := s.CoreStore.Scan(ctx, state.RolloutID, core.Query{SessionID: child.ID, Kind: core.EntryRun, Cursor: cursor.Cursor, Limit: 64, MaxBytes: 128 << 20})
	if err != nil {
		return false, err
	}
	if page.Next != "" && page.Next == cursor.Cursor {
		return false, core.ErrCorrupt
	}
	hasNewFact := false
	for _, record := range page.Records {
		if record.Entry.Sequence > cursor.Sequence && subagentActivityFact(record.Entry) {
			hasNewFact = true
			break
		}
	}
	if hasNewFact || page.Next != "" {
		if err := s.saveSubagentActivities(ctx, child, page.Records, page.Next); err != nil {
			return false, err
		}
	}
	if live != nil && page.Next == "" {
		live.activityVersion.Store(state.Version)
	}
	return page.Next != "", nil
}

func subagentActivityFact(entry core.Entry) bool {
	if entry.Run == nil || entry.ID == "" {
		return false
	}
	switch entry.Run.Status {
	case "started", "completed", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func (s *Service) recordSubagentActivity(ctx context.Context, child domain.Session, entry core.Entry) error {
	if child.SubagentParentID == "" || !subagentActivityFact(entry) {
		return nil
	}
	return s.saveSubagentActivities(ctx, child, []core.Record{{Entry: entry}}, "")
}

func (s *Service) saveSubagentActivities(ctx context.Context, child domain.Session, records []core.Record, next string) error {
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var parent domain.Session
		if err := tx.Get(ctx, "sessions", child.SubagentParentID, &parent); domain.IsMissing(err) {
			return nil
		} else if err != nil {
			return err
		}
		if parent.Deletion != nil {
			return nil
		}
		var cursor subagentActivityCursor
		if err := tx.Maintenance(ctx, subagentActivityCursorKind, child.ID, &cursor); err != nil && !domain.IsMissing(err) {
			return err
		}
		before := cursor
		var journal subagentActivityRecord
		for _, record := range records {
			entry := record.Entry
			if entry.Sequence <= cursor.Sequence || !subagentActivityFact(entry) {
				continue
			}
			if journal.ID == "" {
				if err := tx.Get(ctx, persistence.SubagentActivityKind, parent.ID, &journal); err != nil && !domain.IsMissing(err) {
					return err
				}
				journal.ID, journal.AgentID = parent.ID, parent.AgentID
			}
			journal.Activity = domain.SubagentActivity{
				ID: child.ID + ":" + entry.ID, SessionID: parent.ID, ChildSessionID: child.ID,
				Name: child.Title, RunID: entry.Run.ID, Status: entry.Run.Status,
				Time: entry.Time, Sequence: uint64(journal.Revision + 1),
			}
			if err := tx.Save(ctx, persistence.SubagentActivityKind, &journal.Meta, &journal); err != nil {
				return err
			}
			cursor.Sequence = entry.Sequence
		}
		if next != "" {
			cursor.Cursor = next
		}
		if cursor == before {
			return nil
		}
		cursor.AgentID, cursor.SessionID = child.AgentID, parent.ID
		return tx.SaveMaintenance(ctx, subagentActivityCursorKind, child.ID, "complete", cursor)
	})
}
