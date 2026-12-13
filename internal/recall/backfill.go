package recall

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"math"
	"time"

	core "github.com/oines/astral-core"
)

const stageIndexSchema = `
CREATE TEMP TABLE recall_stage_entries (
 ordinal INTEGER PRIMARY KEY, id TEXT UNIQUE, parent_id TEXT NOT NULL,
 writer_id TEXT NOT NULL, sequence INTEGER NOT NULL, time INTEGER NOT NULL, activity_at INTEGER NOT NULL
);
CREATE TEMP TABLE recall_stage_blocks (
 ordinal INTEGER NOT NULL, part INTEGER NOT NULL, kind TEXT NOT NULL,
 role TEXT NOT NULL, tool_name TEXT NOT NULL, call_id TEXT NOT NULL,
 sender TEXT NOT NULL, is_error INTEGER NOT NULL, is_self INTEGER NOT NULL,
 scope TEXT NOT NULL, chars INTEGER NOT NULL, text TEXT NOT NULL, tokens TEXT NOT NULL,
 PRIMARY KEY(ordinal,part)
) WITHOUT ROWID;`

const indexEntryExists = "SELECT EXISTS(SELECT 1 FROM entries WHERE rollout_id=? AND id=?)"
const indexEntrySeq = "SELECT sequence FROM entries WHERE rollout_id=? AND id=?"
const indexPageSize = 32
const maxIndexPageSize = 512

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

// Core reads ancestors newest-first. Stage only the text projection on a
// connection's private TEMP tables so source reads never hold the Recall
// writer. Publish oldest-first in bounded batches: an indexed head always has
// all ancestors, including if a build stops between batches.
// The caller serializes index and deletion for the affected rollout.
func (s *Service) indexHead(ctx context.Context, db *sql.DB, rollout, head string) (int64, error) {
	if head == "" {
		return 0, nil
	}
	if seq, ok := s.cachedHeadSeq(rollout, head); ok {
		return seq, nil
	}
	var seq int64
	err := db.QueryRowContext(ctx, indexEntrySeq, rollout, head).Scan(&seq)
	if err == nil {
		s.cacheHeadSeq(rollout, head, seq)
		return seq, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	var hasAncestors bool
	if err := db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM entries WHERE rollout_id=?)", rollout).Scan(&hasAncestors); err != nil {
		return 0, err
	}
	select {
	case s.indexSlots <- struct{}{}:
		defer func() { <-s.indexSlots }()
	case <-ctx.Done():
		return 0, ctx.Err()
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.ExecContext(cleanup, "DROP TABLE IF EXISTS temp.recall_stage_blocks; DROP TABLE IF EXISTS temp.recall_stage_entries"); err != nil {
			// Discard the physical connection if its private projection cannot
			// be cleaned before returning it to the pool.
			_ = conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}()
	if _, err = conn.ExecContext(ctx, stageIndexSchema); err != nil {
		return 0, err
	}
	batches, headSeq, err := s.stageIndex(ctx, conn, rollout, head, hasAncestors)
	if err != nil {
		return 0, err
	}
	for i := len(batches) - 1; i > 0; i-- {
		if err = s.publishIndexBatch(ctx, conn, rollout, batches[i-1]+1, batches[i]); err != nil {
			return 0, err
		}
	}
	s.cacheHeadSeq(rollout, head, headSeq)
	return headSeq, nil
}

func (s *Service) stageIndex(ctx context.Context, conn *sql.Conn, rollout, head string, hasAncestors bool) ([]int, int64, error) {
	entries, err := conn.PrepareContext(ctx, "INSERT INTO temp.recall_stage_entries VALUES(?,?,?,?,?,?,?)")
	if err != nil {
		return nil, 0, err
	}
	defer entries.Close()
	blocks, err := conn.PrepareContext(ctx, "INSERT INTO temp.recall_stage_blocks VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return nil, 0, err
	}
	defer blocks.Close()
	batches := []int{0}
	count := 0
	var headSeq int64
	limit := indexPageSize
	if hasAncestors {
		// The usual incremental update is one new message. Avoid hydrating a
		// page of already indexed messages and attachments to locate its parent.
		limit = 1
	}
	indexed := func(id string) (bool, error) {
		var found bool
		err := conn.QueryRowContext(ctx, indexEntryExists, rollout, id).Scan(&found)
		return found, err
	}
	for current := head; current != ""; {
		if hasAncestors && count != 0 {
			if found, err := indexed(current); err != nil || found {
				return batches, headSeq, err
			}
		}
		page, err := s.core.Scan(ctx, rollout, core.Query{PathHead: current, Limit: limit, MaxBytes: 8 << 20})
		if errors.Is(err, core.ErrBudget) {
			// Keep ordinary pages bounded while preserving the old ability to
			// index a single unusually large history entry.
			page, err = s.core.Scan(ctx, rollout, core.Query{PathHead: current, Limit: 1, MaxBytes: math.MaxInt})
		}
		if err != nil {
			return nil, 0, err
		}
		for i, record := range page.Records {
			e := record.Entry
			if record.Projection == nil || e.ID != current || e.ParentID == current {
				return nil, 0, core.ErrCorrupt
			}
			if hasAncestors && i > 0 {
				if found, err := indexed(e.ID); err != nil {
					return nil, 0, err
				} else if found {
					return append(batches, count), headSeq, nil
				}
			}
			count++
			if count == 1 {
				headSeq = int64(e.Sequence)
			}
			if _, err = entries.ExecContext(ctx, count, e.ID, e.ParentID, e.SessionID, e.Sequence, e.Time.UnixNano(), activityTime(e)); err != nil {
				return nil, 0, err
			}
			for _, part := range extract(e) {
				tokens := tokenizeForIndex(part.ftsInput)
				if _, err = blocks.ExecContext(ctx, count, part.part, part.kind, part.role, part.tool, part.callID, part.sender, boolInt(part.isError), boolInt(part.isSelf), part.scope, part.chars, part.text, tokens); err != nil {
					return nil, 0, err
				}
			}
			current = e.ParentID
		}
		if len(page.Records) == 0 || current != page.Next {
			return nil, 0, core.ErrCorrupt
		}
		batches = append(batches, count)
		limit = min(maxIndexPageSize, limit*2)
	}
	return batches, headSeq, nil
}

func (s *Service) publishIndexBatch(ctx context.Context, conn *sql.Conn, rollout string, first, last int) error {
	select {
	case s.publishLock <- struct{}{}:
		defer func() { <-s.publishLock }()
	case <-ctx.Done():
		return ctx.Err()
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.ExecContext(ctx, `WITH RECURSIVE activity(ordinal, at) AS (
 SELECT s.ordinal,coalesce(nullif(s.activity_at,0),e.activity_at,0)
 FROM temp.recall_stage_entries s LEFT JOIN entries e ON e.rollout_id=? AND e.id=s.parent_id
 WHERE s.ordinal=?
 UNION ALL
 SELECT s.ordinal,coalesce(nullif(s.activity_at,0),a.at)
 FROM activity a JOIN temp.recall_stage_entries s ON s.ordinal=a.ordinal-1 WHERE s.ordinal>=?
)
INSERT INTO entries SELECT ?,s.id,s.parent_id,s.writer_id,s.sequence,s.time,a.at
 FROM activity a JOIN temp.recall_stage_entries s USING(ordinal)`, rollout, last, first, rollout)
	if err != nil {
		return err
	}
	// Maintain linear-prefix metadata for O(1) visibility checks during Search.
	var oldestParent, newestID string
	var newestSeq int64
	if err = tx.QueryRowContext(ctx, `SELECT
 (SELECT parent_id FROM temp.recall_stage_entries WHERE ordinal=?),
 (SELECT id FROM temp.recall_stage_entries WHERE ordinal=?),
 (SELECT sequence FROM temp.recall_stage_entries WHERE ordinal=?)`, last, first, first).Scan(&oldestParent, &newestID, &newestSeq); err != nil {
		return err
	}
	var existingHead string
	var existingSeq int64
	var minForkSeq sql.NullInt64
	metaErr := tx.QueryRowContext(ctx, "SELECT head_id,head_seq,min_fork_seq FROM rollout_meta WHERE rollout_id=?", rollout).Scan(&existingHead, &existingSeq, &minForkSeq)
	switch {
	case errors.Is(metaErr, sql.ErrNoRows):
		if _, err = tx.ExecContext(ctx, "INSERT INTO rollout_meta(rollout_id,head_id,head_seq,min_fork_seq) VALUES(?,?,?,NULL)", rollout, newestID, newestSeq); err != nil {
			return err
		}
	case metaErr != nil:
		return metaErr
	case !minForkSeq.Valid && oldestParent == existingHead:
		if _, err = tx.ExecContext(ctx, "UPDATE rollout_meta SET head_id=?,head_seq=? WHERE rollout_id=?", newestID, newestSeq, rollout); err != nil {
			return err
		}
	default:
		forkSeq := int64(-1)
		if oldestParent != "" {
			if err = tx.QueryRowContext(ctx, "SELECT sequence FROM entries WHERE rollout_id=? AND id=?", rollout, oldestParent).Scan(&forkSeq); err != nil {
				return err
			}
		}
		if !minForkSeq.Valid || forkSeq < minForkSeq.Int64 {
			minForkSeq = sql.NullInt64{Int64: forkSeq, Valid: true}
		}
		if newestSeq > existingSeq {
			existingHead, existingSeq = newestID, newestSeq
		}
		if _, err = tx.ExecContext(ctx, "UPDATE rollout_meta SET head_id=?,head_seq=?,min_fork_seq=? WHERE rollout_id=?", existingHead, existingSeq, minForkSeq.Int64, rollout); err != nil {
			return err
		}
	}

	_, err = tx.ExecContext(ctx, `INSERT INTO blocks(rollout_id,entry_id,part,kind,role,tool_name,call_id,sender,is_error,is_self,scope,chars,text)
 SELECT ?,s.id,b.part,b.kind,b.role,b.tool_name,b.call_id,b.sender,b.is_error,b.is_self,b.scope,b.chars,b.text
 FROM temp.recall_stage_blocks b JOIN temp.recall_stage_entries s USING(ordinal)
 WHERE b.ordinal BETWEEN ? AND ?`, rollout, first, last)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO blocks_fts(rowid,dialogue,tool,event)
 SELECT b.id,
  CASE WHEN sb.scope='dialogue' THEN sb.tokens ELSE '' END,
  CASE WHEN sb.scope='tool' THEN sb.tokens ELSE '' END,
  CASE WHEN sb.scope='event' THEN sb.tokens ELSE '' END
 FROM temp.recall_stage_blocks sb
 JOIN temp.recall_stage_entries s USING(ordinal)
 JOIN blocks b ON b.rollout_id=? AND b.entry_id=s.id AND b.part=sb.part
 WHERE sb.ordinal BETWEEN ? AND ? AND sb.tokens<>''`, rollout, first, last)
	if err != nil {
		return err
	}
	return tx.Commit()
}
