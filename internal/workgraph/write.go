package workgraph

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type WorkAction struct {
	Op         string   `json:"op"`
	IDs        []string `json:"ids,omitempty"`
	IDsOnly    bool     `json:"ids_only,omitempty"`
	Key        string   `json:"key,omitempty"`
	IfRevision int64    `json:"if_revision,omitempty"`
}

func digest(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (s *Service) RecordSource(ctx context.Context, bot string, source domain.WorkSource) error {
	return s.store.Update(ctx, func(tx *persistence.Tx) error { return s.RecordSourceTx(ctx, tx, bot, source) })
}

func (s *Service) RecordSourceTx(ctx context.Context, tx *persistence.Tx, bot string, source domain.WorkSource) error {
	if source.ID == "" || source.SessionID == "" {
		return unavailable()
	}
	a, err := permission(ctx, tx, bot, source.SessionID)
	if err != nil {
		return err
	}
	deps := []string{source.SessionID}
	if len(source.Refs) > 0 {
		refs, extra, err := a.refs(source.Refs)
		if err != nil {
			return err
		}
		source.Refs = refs
		deps = append(deps, extra...)
	}
	if source.WorkID != "" {
		work, err := a.node(source.WorkID)
		if err != nil {
			return err
		}
		if source.Kind == "entry" && source.ExecutionID != "" && (work.SessionID != source.SessionID || work.ExecutionID != source.ExecutionID) {
			return unavailable()
		}
		deps = append(deps, work.SessionID)
		deps = append(deps, work.Dependencies...)
	}
	source.Dependencies = unique(deps)
	if source.CreatedAt.IsZero() {
		source.CreatedAt = time.Now().UTC()
	}
	return tx.PutWorkSource(ctx, bot, source)
}

func (s *Service) Delegate(ctx context.Context, tx *persistence.Tx, bot, session, execution, child, input, title string, refs []string) (string, error) {
	n := domain.WorkNode{SessionID: session, ExecutionID: execution, ChildSessionID: child, InputID: input, Title: title, Refs: refs}
	return create(ctx, tx, bot, n)
}

func create(ctx context.Context, tx *persistence.Tx, bot string, n domain.WorkNode) (string, error) {
	if n.SessionID == "" || n.ExecutionID == "" || strings.TrimSpace(n.Title) == "" {
		return "", domain.Invalid("A title and work origin are required")
	}
	a, err := permission(ctx, tx, bot, n.SessionID)
	if err != nil {
		return "", err
	}
	ids, deps, err := a.refs(n.Refs)
	if err != nil {
		return "", err
	}
	n.Includes = unique(n.Includes)
	if err := a.members(n.Includes); err != nil {
		return "", err
	}
	n.Refs = ids
	n.Dependencies = unique(append(deps, n.SessionID))
	// Keep the existing execution receipt key and digest so even a call
	// committed before short IDs were introduced replays its original ID.
	receipt := n
	receipt.ID = AnchorID("w", n.SessionID, n.ExecutionID)
	rows, err := tx.WriteWork(ctx, bot, domain.WorkWrite{Op: "add", Actor: n.SessionID, Key: "create/" + receipt.ID, Digest: digest(receipt), Node: n})
	if err != nil {
		return "", err
	}
	return rows[0].ID, nil
}

// Owner is selected by the authenticated route, never by an operation field.
func (s *Service) Manage(ctx context.Context, bot string, action WorkAction) (WorkPage, error) {
	return s.mutate(ctx, bot, "", action)
}

func (s *Service) mutate(ctx context.Context, bot, session string, action WorkAction) (WorkPage, error) {
	var result WorkPage
	action.IDs = unique(action.IDs)
	whole := action.Op == "clear" || action.Op == "empty_trash"
	if whole && len(action.IDs) != 0 || !whole && len(action.IDs) == 0 {
		return result, domain.Invalid("Select the work to change")
	}
	if action.IfRevision < 0 {
		return result, domain.Invalid("Invalid work graph revision")
	}
	actor := session
	if actor == "" {
		actor = "owner"
	}
	// Response size is independent of the operation's idempotency key.
	idsOnly := action.IDsOnly || whole || action.Op == "purge"
	action.IDsOnly = false
	w := domain.WorkWrite{Op: action.Op, IDs: action.IDs, IDsOnly: idsOnly, Actor: actor, Digest: digest(action), IfRevision: action.IfRevision}
	if action.Key != "" {
		w.Key = digest([]string{actor, action.Key})
	}
	err := s.store.Update(ctx, func(tx *persistence.Tx) error {
		a, err := permission(ctx, tx, bot, session)
		if err != nil {
			return err
		}
		switch w.Op {
		case "delete", "restore":
			if _, err := a.selection(w.IDs, true); err != nil {
				return err
			}
		case "purge", "clear", "empty_trash":
			if session != "" {
				return unavailable()
			}
			if whole && w.IfRevision == 0 {
				return domain.Invalid("Confirm the current graph revision before clearing")
			}
		default:
			return domain.Invalid("Unknown work operation")
		}
		result.Nodes, err = tx.WriteWork(ctx, bot, w)
		if err != nil {
			return err
		}
		// Historical receipts may include work outside the explicit selection.
		// Only the requested IDs have been authorized for this replay.
		if !whole && len(result.Nodes) > len(w.IDs) {
			result.Nodes = slices.DeleteFunc(result.Nodes, func(n domain.WorkNode) bool {
				return !slices.Contains(w.IDs, n.ID)
			})
		}
		for _, n := range result.Nodes {
			result.AffectedIDs = append(result.AffectedIDs, n.ID)
		}
		if idsOnly {
			result.Nodes = nil
		}
		result.Revision, err = tx.WorkHead(ctx, bot)
		return err
	})
	return result, err
}
