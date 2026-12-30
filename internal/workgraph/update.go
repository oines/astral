package workgraph

import (
	"context"
	"strings"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// Membership gives neither side access to the other. Authorize each target
// at write time, then project the relationship in the reader's own scope.
func (a *access) members(ids []string) error {
	for _, id := range ids {
		if _, err := a.node(id); err != nil {
			return err
		}
	}
	return nil
}

func difference(ids, other []string) []string {
	if len(ids) == 0 {
		return nil
	}
	set := make(map[string]bool, len(other))
	for _, v := range other {
		set[v] = true
	}
	var out []string
	for _, v := range ids {
		if !set[v] {
			out = append(out, v)
		}
	}
	return out
}

func (s *Service) update(ctx context.Context, bot, session, execution string, a Args) (map[string]any, error) {
	text := a.Title != nil || a.Note != nil
	removing := len(a.RemoveRefs)+len(a.RemoveIncludes) > 0
	if a.ID == "" || (!text && !removing && len(a.AddRefs)+len(a.AddIncludes) == 0) {
		return nil, domain.Invalid("Provide a work ID and changes for update.")
	}
	if a.Title != nil && strings.TrimSpace(*a.Title) == "" {
		return nil, domain.Invalid("A work title is required")
	}
	if a.IfVersion < 0 || (text || removing) && a.IfVersion == 0 {
		return nil, domain.Invalid("Use op=get and send if_version to replace text or remove links.")
	}
	patch := domain.WorkPatch{Title: a.Title, Note: a.Note, AddRefs: unique(a.AddRefs), RemoveRefs: unique(a.RemoveRefs), AddIncludes: unique(a.AddIncludes), RemoveIncludes: unique(a.RemoveIncludes), IfVersion: a.IfVersion}
	result := map[string]any{"id": a.ID}
	err := s.store.Update(ctx, func(tx *persistence.Tx) error {
		auth, err := permission(ctx, tx, bot, session)
		if err != nil {
			return err
		}
		if _, err = auth.node(a.ID); err != nil {
			return err
		}
		if err = auth.members(patch.AddIncludes); err != nil {
			return err
		}
		if err = auth.members(patch.RemoveIncludes); err != nil {
			return err
		}
		if _, _, err = auth.refs(patch.RemoveRefs); err != nil {
			return err
		}
		_, deps, err := auth.refs(patch.AddRefs)
		if err != nil {
			return err
		}
		write := domain.WorkWrite{Op: "update", Actor: session, Key: "update/" + AnchorID("w", session, execution),
			Digest: digest([]any{a.ID, patch}), Node: domain.WorkNode{ID: a.ID, Dependencies: unique(append(deps, session))}, Patch: patch}
		rows, err := tx.WriteWork(ctx, bot, write)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			result["changed"] = false
			return nil
		}
		n := rows[0]
		result["version"] = n.Version
		if text {
			result["title"] = n.Title
		}
		if len(patch.AddRefs)+len(patch.AddIncludes) == 0 && !removing {
			return nil
		}
		// Diff against the predecessor of this exact receipt, including on retry.
		prior, err := tx.WorkPrevious(ctx, bot, n.ID, n.Revision)
		if err != nil {
			return err
		}
		for name, ids := range map[string][]string{
			"added_refs":       difference(n.Refs, prior.Refs),
			"removed_refs":     difference(prior.Refs, n.Refs),
			"added_includes":   difference(n.Includes, prior.Includes),
			"removed_includes": difference(prior.Includes, n.Includes),
		} {
			if len(ids) > 0 {
				result[name] = ids
			}
		}
		return nil
	})
	return result, err
}
