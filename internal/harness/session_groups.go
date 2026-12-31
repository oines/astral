package harness

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const groupDocuments = "session_groups"

// SessionGroup resolves only the current Bot's instructions. The common
// ungrouped path doesn't read the database.
func (s *Service) SessionGroup(ctx context.Context, session domain.Session) (domain.SessionGroup, error) {
	if session.GroupID == "" {
		return domain.SessionGroup{}, nil
	}
	group, err := readSessionGroup(ctx, s.Store, session.AgentID, session.GroupID)
	// The group may be removed after the root session was loaded.
	if domain.IsMissing(err) {
		return domain.SessionGroup{}, nil
	}
	return group, err
}

func readSessionGroup(ctx context.Context, store persistence.SessionAccessReader, agentID, id string) (domain.SessionGroup, error) {
	var group domain.SessionGroup
	if err := store.Get(ctx, groupDocuments, id, &group); err != nil {
		return domain.SessionGroup{}, err
	}
	if group.AgentID != agentID {
		return domain.SessionGroup{}, domain.Forbidden("Group belongs to another Bot")
	}
	return group, nil
}

type GroupInput struct {
	ID           string `json:"id,omitempty"`
	AgentID      string `json:"agent_id"`
	Revision     int64  `json:"revision,omitempty"`
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
}

func (s *Service) SaveSessionGroup(ctx context.Context, in GroupInput) (domain.SessionGroup, error) {
	g := domain.SessionGroup{AgentID: in.AgentID}
	if strings.TrimSpace(in.Name) == "" {
		return g, domain.Invalid("Group name is required")
	}
	err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := availableAgent(ctx, tx, in.AgentID); err != nil {
			return err
		}
		if in.ID == "" {
			g.ID = domain.ID("group")
		} else {
			old, err := readSessionGroup(ctx, tx, in.AgentID, in.ID)
			if err != nil {
				return err
			}
			if old.Revision != in.Revision {
				return domain.Conflict("Group has changed. Reopen the group and try again.")
			}
			g = old
		}
		g.Name = strings.TrimSpace(in.Name)
		g.Instructions = in.Instructions
		return tx.SaveCurrent(ctx, groupDocuments, &g.Meta, &g)
	})
	return g, err
}

func (s *Service) DeleteSessionGroup(ctx context.Context, id string, revision int64) error {
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var g domain.SessionGroup
		if err := tx.Get(ctx, groupDocuments, id, &g); err != nil {
			return err
		}
		if err := tx.Delete(ctx, groupDocuments, id, revision); err != nil {
			return err
		}
		members, err := tx.SessionGroupMembers(ctx, g.AgentID, id)
		if err != nil {
			return err
		}
		for _, member := range members {
			var record domain.Session
			if err := json.Unmarshal(member.Data, &record); err != nil {
				return err
			}
			if record.Deletion != nil {
				continue
			}
			record.GroupID = ""
			if err := tx.SaveCurrent(ctx, "sessions", &record.Meta, &record); err != nil {
				return err
			}
		}
		return nil
	})
}

// OrganizeSession changes placement without loading a cold session or
// disturbing running tools. Pinning is independent of group membership.
func (s *Service) OrganizeSession(ctx context.Context, id, group string, pinned *bool) error {
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var record domain.Session
		if err := tx.Get(ctx, "sessions", id, &record); err != nil {
			return err
		}
		if err := persistence.CheckSessionRunnable(ctx, record, tx); err != nil {
			return err
		}
		if record.SubagentParentID != "" || record.Deletion != nil {
			return domain.Forbidden("Only an active root session can be organized")
		}
		if err := availableAgent(ctx, tx, record.AgentID); err != nil {
			return err
		}
		if group != "" {
			if _, err := readSessionGroup(ctx, tx, record.AgentID, group); err != nil {
				return err
			}
		}
		record.GroupID = group
		record.HistoryOnly = false
		s.recentOwner.Store(nil)
		record.OwnerActivityAt = time.Now().UTC().Format(time.RFC3339Nano)
		if pinned != nil {
			record.Pinned = *pinned
		}
		return tx.SaveCurrent(ctx, "sessions", &record.Meta, &record)
	})
}

// OwnerActivityAt is a ranking key. Repeated input in the frontmost session
// cannot change that order. Keep just the last promotion and compare its
// persisted value with the already authorized admission row, including when
// a chat switch hid the previous session between two Owner submissions.
type ownerPosition struct {
	id, at string
}

func (s *Service) recordOwnerActivity(ctx context.Context, id string, admitted *domain.Session) {
	if _, scoped := persistence.CurrentSessionScope(ctx); scoped {
		return
	}
	if recent := s.recentOwner.Load(); recent != nil && recent.id == id {
		if admitted == nil {
			// Continue and ACP do not pass through Web admission.
			var current domain.Session
			if err := s.Store.Get(ctx, "sessions", id, &current); err != nil {
				return
			}
			admitted = &current
		}
		if !admitted.HistoryOnly && admitted.OwnerActivityAt == recent.at {
			return
		}
	}
	// A failed cosmetic update must never cause an accepted input to be
	// resubmitted. Writers serialize the promotion order inside Store.Update.
	ctx = context.WithoutCancel(ctx)
	_ = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var row domain.Session
		if err := tx.Get(ctx, "sessions", id, &row); err != nil {
			return err
		}
		if row.Archived || row.Deletion != nil || row.SubagentParentID != "" {
			return nil
		}
		row.OwnerActivityAt = time.Now().UTC().Format(time.RFC3339Nano)
		row.HistoryOnly = false
		if err := tx.SaveCurrent(ctx, "sessions", &row.Meta, &row); err != nil {
			return err
		}
		// A rollback leaves a non-matching timestamp, forcing a retry.
		s.recentOwner.Store(&ownerPosition{id, row.OwnerActivityAt})
		return nil
	})
}
