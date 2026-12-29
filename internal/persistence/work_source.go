package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
)

const workScanKind = "work_scan"

func (s *Store) WorkScan(ctx context.Context, sessionID string) (string, error) {
	var cursor string
	err := s.Maintenance(ctx, workScanKind, sessionID, &cursor)
	if domain.IsMissing(err) {
		return "", nil
	}
	return cursor, err
}

func (tx *Tx) SetWorkScan(ctx context.Context, sessionID, cursor string) error {
	return tx.SaveMaintenance(ctx, workScanKind, sessionID, "indexed", cursor)
}

func (s *Store) WorkScanSessions(ctx context.Context) ([]string, error) {
	table := "operations"
	if s.postgres != nil {
		table = "astral_host.operations"
	}
	var ids []string
	err := s.each(ctx, nil, "SELECT id FROM "+table+" WHERE "+s.workSQL().scope("")+
		"id>=$1 AND id<$2 AND kind=$3 ORDER BY id", []any{workScanKind + ":", workScanKind + ";", workScanKind}, func(r scanner) error {
		var id string
		if err := r.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, strings.TrimPrefix(id, workScanKind+":"))
		return nil
	})
	return ids, err
}

func (s *Store) WorkSources(ctx context.Context, agentID string, q domain.WorkQuery) ([]domain.WorkSource, error) {
	query, args, err := s.workSQL().query(agentID, q, workSourceRows)
	if err != nil {
		return nil, err
	}
	result := []domain.WorkSource{}
	err = s.each(ctx, nil, query, args, func(r scanner) error {
		var entry domain.WorkSource
		var raw []byte
		var origins string
		if err := r.Scan(&raw, &origins); err != nil {
			return err
		}
		if err := decodeWork(raw, origins, &entry, &entry.Dependencies); err != nil {
			return err
		}
		result = append(result, entry)
		return nil
	})
	return result, err
}

// A direct source handle follows the same visibility rules as search results.
// Standalone chat inputs have no owning work and remain independently usable.
func (w *workSQL) liveSource() string {
	return " AND (n.work_id='' OR EXISTS(SELECT 1 FROM " + w.nodes + " a WHERE " + w.scope("a") +
		"a.agent_id=n.agent_id AND a.id=n.work_id AND a.superseded=0 AND a.deleted=0 AND a.archived=0))"
}

func (s *Store) workSource(ctx context.Context, tx *sql.Tx, agentID, id string, includeDeleted bool) (domain.WorkSource, error) {
	w := s.workSQL()
	var item domain.WorkSource
	var raw []byte
	var origins string
	query := "SELECT " + w.projection() + " FROM " + w.sources + " n WHERE " + w.scope("n") + "n.agent_id=$1 AND n.id=$2"
	if !includeDeleted {
		query += w.liveSource()
	}
	err := s.scan(ctx, tx, query, []any{agentID, id}, &raw, &origins)
	if errors.Is(err, sql.ErrNoRows) {
		err = domain.Missing("work source", id)
	}
	if err == nil {
		err = decodeWork(raw, origins, &item, &item.Dependencies)
	}
	return item, err
}
func (s *Store) WorkSource(ctx context.Context, agentID, id string) (domain.WorkSource, error) {
	return s.workSource(ctx, nil, agentID, id, false)
}
func (tx *Tx) WorkSource(ctx context.Context, agentID, id string) (domain.WorkSource, error) {
	return tx.store.workSource(ctx, tx.tx, agentID, id, false)
}

// An applied input can be known to Host before its exact history entry is
// available. Only fill missing facts; a retry cannot redirect a stable handle.
func completeSource(prev *domain.WorkSource, next domain.WorkSource) error {
	if prev.SessionID != next.SessionID || prev.Kind != next.Kind {
		return domain.Conflict("work source already points to another record")
	}
	for _, v := range []struct {
		old *string
		add string
	}{
		{&prev.WorkID, next.WorkID}, {&prev.EntryID, next.EntryID}, {&prev.InputID, next.InputID},
		{&prev.ExecutionID, next.ExecutionID}, {&prev.ChildSessionID, next.ChildSessionID},
		{&prev.RolloutID, next.RolloutID}, {&prev.RunID, next.RunID}, {&prev.CallID, next.CallID},
	} {
		if v.add == "" {
			continue
		}
		if *v.old != "" && *v.old != v.add {
			return domain.Conflict("inconsistent work source")
		}
		*v.old = v.add
	}
	if prev.HeadID == "" {
		prev.HeadID = next.HeadID
	}
	if len(prev.Refs) == 0 {
		prev.Refs = next.Refs
	} else if len(next.Refs) > 0 && !slices.Equal(prev.Refs, next.Refs) {
		return domain.Conflict("inconsistent work source references")
	}
	if prev.Part == 0 && prev.Start == 0 && prev.End == 0 {
		prev.Part, prev.Start, prev.End = next.Part, next.Start, next.End
	}
	prev.Dependencies = workUnion(prev.Dependencies, next.Dependencies)
	return nil
}

func (tx *Tx) PutWorkSource(ctx context.Context, agentID string, src domain.WorkSource) error {
	if agentID == "" || src.ID == "" || src.SessionID == "" || strings.HasPrefix(src.ID, "w_") {
		return domain.Invalid("invalid work source")
	}
	w := tx.store.workSQL()
	// A retry must still recognize a hidden handle and cannot reassign it.
	existing, err := tx.store.workSource(ctx, tx.tx, agentID, src.ID, true)
	initialWorkID := existing.WorkID
	var oldDeps []string
	if err == nil {
		oldDeps = existing.Dependencies
		if err := completeSource(&existing, src); err != nil {
			return err
		}
		src = existing
	} else if !domain.IsMissing(err) {
		return err
	}
	if oldDeps == nil {
		src.ObservedAt = time.Now().UTC()
	}
	if src.CreatedAt.IsZero() {
		src.CreatedAt = time.Now().UTC()
	}
	raw, err := json.Marshal(src)
	if err != nil {
		return err
	}
	args := []any{agentID, src.ID, src.SessionID, src.EntryID, src.InputID, src.ExecutionID, src.WorkID, src.CreatedAt.UnixNano(), raw}
	key := ChangeKey{Kind: "work_source", ID: agentID}
	if oldDeps != nil {
		_, err = tx.execKey(ctx, key, "UPDATE "+w.sources+" SET session_id=$3,entry_id=$4,input_id=$5,execution_id=$6,work_id=$7,created_ns=$8,data=$9"+
			" WHERE "+w.scope("")+"agent_id=$1 AND id=$2 AND data<>$9", args...)
	} else {
		_, err = tx.execKey(ctx, key, "INSERT INTO "+w.sources+
			" (agent_id,id,session_id,entry_id,input_id,execution_id,work_id,created_ns,data) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)", args...)
	}
	if err != nil {
		return err
	}
	// Track the source's own provenance separately from the user's explicit
	// references. New restrictions on the parent also apply to this source.
	if initialWorkID == "" && src.WorkID != "" {
		_, err = tx.execKey(ctx, key, "INSERT INTO "+w.refs+" (agent_id,id,revision,target_id) VALUES ($1,$2,-1,$3)", agentID, src.ID, src.WorkID)
		if err != nil {
			return err
		}
	}
	return tx.indexWork(ctx, key, src.ID, 0, src.Refs, workUnion(src.Dependencies, []string{src.SessionID}), oldDeps)
}
