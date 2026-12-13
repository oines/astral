package recall

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const snapshotLifetime = 24 * time.Hour

type cursor struct {
	Version  int    `json:"v"`
	Kind     string `json:"kind"`
	Snapshot string `json:"snapshot"`
	Offset   int    `json:"offset"`
	Score    int64  `json:"score,omitempty"`
	Time     int64  `json:"time,omitempty"`
	Block    int64  `json:"block,omitempty"`
}

func encode(value any) string {
	raw, _ := json.Marshal(value)
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decode(raw string, target any) error {
	if len(raw) > 8192 {
		return domain.Invalid("invalid history cursor or reference")
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil || json.Unmarshal(data, target) != nil {
		return domain.Invalid("invalid history cursor or reference")
	}
	return nil
}

func pageLimit(n, fallback int) (int, error) {
	if n == 0 {
		return fallback, nil
	}
	if n < 1 || n > 200 {
		return 0, domain.Invalid("limit must be between 1 and 200")
	}
	return n, nil
}

type scope struct {
	ids            []string
	source         string
	computerID     string
	cwd            string
	conversationID string
	archived       *bool
	title          string
}

func normalizeDirFilter(path string) string {
	path = strings.TrimSpace(filepath.ToSlash(path))
	if path == "" || path == "/" {
		return path
	}
	return strings.TrimRight(path, "/")
}

func matchesCWD(sessionCWD, filter string) bool {
	if filter == "" {
		return true
	}
	if sessionCWD == "" {
		return false
	}
	got := normalizeDirFilter(sessionCWD)
	want := normalizeDirFilter(filter)
	if want == "/" {
		return strings.HasPrefix(got, "/")
	}
	return got == want || strings.HasPrefix(got, want+"/")
}

// Capture records and their durable heads once. Future pages use the same
// heads and metadata, regardless of new writes, renaming or archiving.
func (s *Service) snapshot(ctx context.Context, db *sql.DB, agentID, kind string, request any, filter scope) (string, error) {
	records, err := s.catalog(ctx, agentID, filter.ids)
	if err != nil {
		return "", err
	}
	type captured struct {
		view          Session
		rollout       string
		cacheActivity bool
		activity      int64
	}
	sessions := make([]captured, 0, len(records))
	ids := make([]string, 0, len(records))
	for _, record := range records {
		if filter.source != "" && record.Source != filter.source ||
			filter.computerID != "" && record.ComputerID != filter.computerID ||
			!matchesCWD(record.CWD, filter.cwd) ||
			filter.conversationID != "" && record.ConversationID != filter.conversationID ||
			filter.archived != nil && record.Archived != *filter.archived ||
			filter.title != "" && !strings.Contains(fold(record.Title), fold(filter.title)) {
			continue
		}
		state, readErr := s.core.LoadState(ctx, record.ID)
		// A Session may have been catalogued but never initialized. It has no
		// committed history yet; listing it must not create that history.
		if readErr != nil && !errors.Is(readErr, core.ErrNotFound) {
			return "", readErr
		}
		activity, cacheActivity, err := s.snapshotActivity(ctx, db, state, kind == "search")
		if err != nil {
			return "", err
		}
		sessions = append(sessions, captured{summary(record, state.Branch.HeadID, activity), state.RolloutID, cacheActivity, activity})
		ids = append(ids, record.ID)
	}
	// The Host records erasure intent before entering Recall. Serialize
	// publication with erasure so either we see the intent or cleanup sees
	// the new snapshot. Authorization needs no Recall SQLite write lock.
	s.snapshots.Lock()
	defer s.snapshots.Unlock()
	if err = s.activeAgent(ctx, agentID); err != nil {
		return "", err
	}
	if _, err = s.catalog(ctx, agentID, ids); err != nil {
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "DELETE FROM snapshots WHERE expires_at<=?", time.Now().Unix()); err != nil {
		return "", err
	}
	id := domain.ID("recall")
	raw, err := json.Marshal(request)
	if err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO snapshots VALUES(?,?,?,?,?)", id, agentID, kind, raw, time.Now().Add(snapshotLifetime).Unix()); err != nil {
		return "", err
	}
	var checkIndexed *sql.Stmt
	if kind == "search" {
		checkIndexed, err = tx.PrepareContext(ctx, indexEntryExists)
		if err != nil {
			return "", err
		}
		defer checkIndexed.Close()
	}
	insertSession, err := tx.PrepareContext(ctx, "INSERT INTO snapshot_sessions VALUES(?,?,?,?,?,?)")
	if err != nil {
		return "", err
	}
	defer insertSession.Close()
	for _, item := range sessions {
		if checkIndexed != nil && item.view.HeadID != "" {
			var indexed bool
			if err = checkIndexed.QueryRowContext(ctx, item.rollout, item.view.HeadID).Scan(&indexed); err != nil {
				return "", err
			}
			if !indexed {
				return "", domain.Conflict("history changed while preparing this search; start a new search")
			}
		}
		if item.cacheActivity {
			if _, err = tx.ExecContext(ctx, "INSERT OR IGNORE INTO catalog_heads VALUES(?,?,?)", item.rollout, item.view.HeadID, item.activity); err != nil {
				return "", err
			}
		}
		data, marshalErr := json.Marshal(item.view)
		if marshalErr != nil {
			return "", marshalErr
		}
		if _, err = insertSession.ExecContext(ctx, id, item.view.ID, item.rollout, item.view.HeadID, item.view.LastActivityAt.UnixNano(), data); err != nil {
			return "", err
		}
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	return id, nil
}

func (s *Service) snapshotActivity(ctx context.Context, db *sql.DB, state core.RuntimeState, search bool) (int64, bool, error) {
	if state.Branch.HeadID == "" {
		return 0, false, nil
	}
	unlock, err := s.rollouts.Lock(ctx, state.RolloutID)
	if err != nil {
		return 0, false, err
	}
	defer unlock()
	if search {
		if err = s.indexHead(ctx, db, state.RolloutID, state.Branch.HeadID); err != nil {
			return 0, false, err
		}
	}
	return s.lastActivity(ctx, db, state.RolloutID, state.Branch.HeadID)
}

func (s *Service) resume(ctx context.Context, db *sql.DB, agentID, kind, token string, request any) (cursor, error) {
	var position cursor
	if err := decode(token, &position); err != nil {
		return position, err
	}
	if position.Version != 1 || position.Kind != kind || position.Snapshot == "" || position.Offset < 0 || position.Block < 0 {
		return position, domain.Invalid("cursor does not belong to this query type")
	}
	var raw []byte
	err := db.QueryRowContext(ctx, "SELECT request FROM snapshots WHERE id=? AND agent_id=? AND kind=? AND expires_at>?", position.Snapshot, agentID, kind, time.Now().Unix()).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return position, &domain.Error{Status: 410, Code: "cursor_expired", Message: "The cursor is expired, unavailable or outside this Agent view. Start a new query."}
	}
	if err != nil {
		return position, err
	}
	if err = json.Unmarshal(raw, request); err != nil {
		return position, err
	}
	rows, err := db.QueryContext(ctx, "SELECT session_id FROM snapshot_sessions WHERE snapshot_id=?", position.Snapshot)
	if err != nil {
		return position, err
	}
	ids := []string{}
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return position, err
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return position, err
	}
	if err = rows.Close(); err != nil {
		return position, err
	}
	_, err = s.catalog(ctx, agentID, ids)
	return position, err
}

func (s *Service) List(ctx context.Context, agentID string, request ListRequest) (SessionPage, error) {
	page := SessionPage{Items: []Session{}}
	limit, err := pageLimit(request.Limit, 50)
	if err != nil {
		return page, err
	}
	parameters := request
	parameters.Cursor, parameters.Limit = "", 0
	if err = s.activeAgent(ctx, agentID); err != nil {
		return page, err
	}
	db, release, err := s.acquireDatabase(ctx)
	if err != nil {
		return page, err
	}
	defer release()
	position := cursor{Version: 1, Kind: "list"}
	if request.Cursor == "" {
		position.Snapshot, err = s.snapshot(ctx, db, agentID, "list", parameters, scope{
			source: request.Source, computerID: request.ComputerID, cwd: request.CWD,
			conversationID: request.ConversationID, archived: request.Archived, title: request.Title,
		})
	} else {
		var saved ListRequest
		position, err = s.resume(ctx, db, agentID, "list", request.Cursor, &saved)
		if err == nil && !reflect.DeepEqual(parameters, ListRequest{}) && !reflect.DeepEqual(parameters, saved) {
			err = domain.Invalid("cursor filters cannot change; pass cursor and optional limit to continue")
		}
	}
	if err != nil {
		return page, err
	}
	rows, err := db.QueryContext(ctx, "SELECT data FROM snapshot_sessions WHERE snapshot_id=? ORDER BY activity_at DESC,session_id LIMIT ? OFFSET ?", position.Snapshot, limit+1, position.Offset)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == limit {
			position.Offset += limit
			page.NextCursor = encode(position)
			break
		}
		var raw []byte
		var item Session
		if err = rows.Scan(&raw); err != nil {
			return page, err
		}
		if err = json.Unmarshal(raw, &item); err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}
