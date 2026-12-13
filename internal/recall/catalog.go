package recall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
)

func activityTime(e core.Entry) int64 {
	if e.Tool != nil && e.Tool.Result != nil {
		return e.Time.UnixNano()
	}
	if m := e.Message; m != nil && !m.Failed() && (m.Role == core.RoleUser || m.Role == core.RoleAssistant) &&
		!isIgnoredContextKind(m.ContextKind) {
		var metadata messages.Metadata
		_ = json.Unmarshal(m.Metadata, &metadata)
		if metadata.Source != "im.trigger" && metadata.Source != "external.trigger" {
			return e.Time.UnixNano()
		}
	}
	return 0
}

// Listing needs only the last substantive entry, not a full-text backfill.
// Cache heads independently so repeated catalog requests do not reread content.
func (s *Service) lastActivity(ctx context.Context, db *sql.DB, rollout, head string) (int64, bool, error) {
	if head == "" {
		return 0, false, nil
	}
	var activity int64
	seen := map[string]bool{}
	for id := head; id != ""; {
		if seen[id] {
			return 0, false, core.ErrCorrupt
		}
		seen[id] = true
		err := db.QueryRowContext(ctx, `SELECT activity_at FROM entries WHERE rollout_id=? AND id=?
 UNION ALL SELECT activity_at FROM catalog_heads WHERE rollout_id=? AND head_id=? LIMIT 1`, rollout, id, rollout, id).Scan(&activity)
		if err == nil {
			if id == head {
				return activity, false, nil
			}
			break
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return 0, false, err
		}
		record, err := s.core.Get(ctx, rollout, id)
		if err != nil {
			return 0, false, err
		}
		if record.Projection == nil || record.Entry.ID != id {
			return 0, false, core.ErrCorrupt
		}
		activity = activityTime(record.Entry)
		if activity != 0 {
			break
		}
		id = record.Entry.ParentID
	}
	return activity, true, nil
}

type sessionRecords map[string]domain.Session

func (records sessionRecords) Get(_ context.Context, kind, id string, target any) error {
	record, ok := records[id]
	if !ok || kind != "sessions" {
		return domain.Missing(kind, id)
	}
	session, ok := target.(*domain.Session)
	if !ok {
		return domain.Invalid("invalid Session access record target")
	}
	*session = record
	return nil
}

func (s *Service) catalog(ctx context.Context, agentID string, ids []string) ([]domain.Session, error) {
	if ids != nil && len(ids) == 0 {
		return nil, nil
	}
	records, err := s.store.SessionAccessRecords(ctx, agentID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(sessionRecords, len(records))
	for _, record := range records {
		byID[record.ID] = record
	}
	var sessions []domain.Session
	if ids != nil {
		for _, id := range ids {
			record, ok := byID[id]
			if !ok {
				return nil, domain.Missing("Session", id)
			}
			if err := authorizeRecord(ctx, agentID, record, byID); err != nil {
				return nil, err
			}
			sessions = append(sessions, record)
		}
		return sessions, nil
	}
	for _, session := range records {
		if err := authorizeRecord(ctx, agentID, session, byID); domain.IsMissing(err) {
			continue
		} else if err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, nil
}
