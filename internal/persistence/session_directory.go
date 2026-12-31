package persistence

import (
	"context"
	"database/sql"

	"github.com/oines/astral/internal/domain"
)

// BotSessionRecords loads only this Bot's non-private root sessions, or the
// direct children of a parent already authorized by the caller.
func (s *Store) BotSessionRecords(ctx context.Context, botID, parentID string) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.botSessions, botID, parentID, parentID)
}

// SessionSubtreeIDs returns runnable delegated descendants, with parents
// before their children. The caller has already validated the root and holds
// its tree lock. Private descendants have the same ownership as public ones.
func (s *Store) SessionSubtreeIDs(ctx context.Context, botID, rootID string) ([]string, error) {
	return s.sessionSubtreeIDs(ctx, nil, botID, rootID, false)
}

// SyncDescendantPrivacy applies a root's privacy setting inside the transaction
// changing that root. Archived branches are readable history and must follow
// as well. Ordinary forks are independent and never enter this projection.
func (tx *Tx) SyncDescendantPrivacy(ctx context.Context, root domain.Session) error {
	ids, err := tx.store.sessionSubtreeIDs(ctx, tx.tx, root.AgentID, root.ID, true)
	if err != nil {
		return err
	}
	for _, id := range ids {
		var child domain.Session
		if err := tx.Get(ctx, "sessions", id, &child); err != nil {
			return err
		}
		if child.Private == root.Private {
			continue
		}
		child.Private = root.Private
		if err := tx.Save(ctx, "sessions", &child.Meta, &child); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) sessionSubtreeIDs(ctx context.Context, tx *sql.Tx, botID, rootID string, includeArchived bool) ([]string, error) {
	var ids []string
	err := s.each(ctx, tx, s.queries.subtreeIDs, []any{botID, rootID, includeArchived}, func(row scanner) error {
		var id string
		if err := row.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}

// SessionDirectoryEntry contains the stored fields needed to discover a session.
type SessionDirectoryEntry struct {
	ID    string
	CWD   string
	Title string
}

// ListVisibleBotSessions reads up to limit visible non-subagent sessions with
// a stored working directory. The caller can continue from the last ID even
// if that session has since been deleted.
func (s *Store) ListVisibleBotSessions(ctx context.Context, botID, cwd, afterID string, limit int) ([]SessionDirectoryEntry, error) {
	entries := make([]SessionDirectoryEntry, 0, limit)
	err := s.each(ctx, nil, s.queries.visibleSessions, []any{afterID, botID, cwd, cwd, limit}, func(row scanner) error {
		var entry SessionDirectoryEntry
		if err := row.Scan(&entry.ID, &entry.CWD, &entry.Title); err != nil {
			return err
		}
		entries = append(entries, entry)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return entries, nil
}

// ActiveSessionRoutes keeps repeated workspace starts and binding updates
// independent of the number of ordinary, unrelated sessions.
func (s *Store) ActiveSessionRoutes(ctx context.Context) ([]Record, error) {
	if s.postgres == nil {
		return s.List(ctx, "sessions")
	}
	return s.documents(ctx, nil, `SELECT id,revision,data FROM astral_host.documents
 WHERE namespace_key=astral_host.scope() AND kind='sessions'
 AND (astral_host.fields(data)->>'subagent_parent_id' IS NOT NULL OR astral_host.fields(data)->>'binding_id' IS NOT NULL)
 AND astral_host.fields(data)->>'archived' IS DISTINCT FROM 'true'
 AND astral_host.fields(data)->>'deletion' IS NULL ORDER BY id`)
}
