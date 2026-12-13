package recall

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"slices"
	"time"
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

type reference struct {
	Version   int    `json:"v"`
	SessionID string `json:"session"`
	RolloutID string `json:"rollout"`
	HeadID    string `json:"head"`
	EntryID   string `json:"entry"`
	Part      int    `json:"part"`
	Start     int    `json:"start"`
	End       int    `json:"end"`
	Direction string `json:"direction,omitempty"`
}

type indexedText struct {
	ID        int64
	RolloutID string
	EntryID   string
	WriterID  string
	Sequence  int64
	Time      int64
	Part      int
	Kind      string
	Role      string
	ToolName  string
	CallID    string
	Sender    string
	IsError   bool
	IsSelf    bool
	Scope     string
	Body      string
}

func sliceText(item indexedText, body []rune, start, end int, ref reference) Excerpt {
	token := encode(ref)
	return Excerpt{
		EntryID: item.EntryID, SourceSessionID: item.WriterID, Part: item.Part,
		Kind: item.Kind, Role: item.Role, Sender: item.Sender, ToolName: item.ToolName, IsError: item.IsError,
		Time: time.Unix(0, item.Time).UTC(), Text: string(body[start:end]), Start: start, End: end, TotalChars: len(body),
		Ref: token, ReadURL: "/v1/sessions/" + url.PathEscape(ref.SessionID) + "/history?around=" + url.QueryEscape(token),
	}
}

const branchPath = `WITH RECURSIVE chain(id,parent_id) AS (
 SELECT id,parent_id FROM entries WHERE rollout_id=? AND id=?
 UNION ALL SELECT e.id,e.parent_id FROM chain c JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id
) `

// rolloutLinearCeiling returns headSeq and the highest sequence guaranteed to
// lie on the unique linear prefix reaching headID. ok is false if headID is
// missing or rollout_meta has no record; for a strictly linear rollout,
// ceiling == headSeq.
func rolloutLinearCeiling(ctx context.Context, db *sql.DB, rollout, headID string) (headSeq, ceiling int64, ok bool, err error) {
	var hSeq, minFork sql.NullInt64
	var hasMeta bool
	err = db.QueryRowContext(ctx, `SELECT
 (SELECT sequence FROM entries WHERE rollout_id=? AND id=?),
 EXISTS(SELECT 1 FROM rollout_meta WHERE rollout_id=?),
 (SELECT min_fork_seq FROM rollout_meta WHERE rollout_id=?)`,
		rollout, headID, rollout, rollout).Scan(&hSeq, &hasMeta, &minFork)
	if err != nil || !hSeq.Valid {
		return 0, 0, false, err
	}
	headSeq = hSeq.Int64
	if !hasMeta {
		return headSeq, -1, false, nil
	}
	if !minFork.Valid || headSeq <= minFork.Int64 {
		return headSeq, headSeq, true, nil
	}
	return headSeq, minFork.Int64, true, nil
}

func onPath(ctx context.Context, db *sql.DB, rollout, head, entry string) (bool, error) {
	if head == entry {
		var exists int
		err := db.QueryRowContext(ctx, "SELECT 1 FROM entries WHERE rollout_id=? AND id=?", rollout, head).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return err == nil, err
	}
	var headSeq, entrySeq, minFork sql.NullInt64
	var hasMeta bool
	err := db.QueryRowContext(ctx, `SELECT
 (SELECT sequence FROM entries WHERE rollout_id=? AND id=?),
 (SELECT sequence FROM entries WHERE rollout_id=? AND id=?),
 EXISTS(SELECT 1 FROM rollout_meta WHERE rollout_id=?),
 (SELECT min_fork_seq FROM rollout_meta WHERE rollout_id=?)`,
		rollout, head, rollout, entry, rollout, rollout).Scan(&headSeq, &entrySeq, &hasMeta, &minFork)
	if err != nil {
		return false, err
	}
	if !headSeq.Valid || !entrySeq.Valid || entrySeq.Int64 > headSeq.Int64 {
		return false, nil
	}
	if hasMeta && (!minFork.Valid || entrySeq.Int64 <= minFork.Int64) {
		return true, nil
	}
	var exists int
	err = db.QueryRowContext(ctx, `WITH RECURSIVE chain(id,parent_id,sequence) AS (
 SELECT id,parent_id,sequence FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,e.sequence FROM chain c
 JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id WHERE c.sequence>?
) SELECT 1 FROM chain WHERE id=? LIMIT 1`, rollout, head, rollout, entrySeq.Int64, entry).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

const textColumns = "b.id,b.rollout_id,b.entry_id,e.writer_id,e.sequence,e.time,b.part,b.kind,b.role,b.tool_name,b.call_id,b.sender,b.is_error,b.is_self,b.scope,b.text"

func scanText(row interface{ Scan(...any) error }) (indexedText, error) {
	var item indexedText
	var isErr, isSelf int
	err := row.Scan(&item.ID, &item.RolloutID, &item.EntryID, &item.WriterID, &item.Sequence, &item.Time, &item.Part,
		&item.Kind, &item.Role, &item.ToolName, &item.CallID, &item.Sender, &isErr, &isSelf, &item.Scope, &item.Body)
	item.IsError = isErr != 0
	item.IsSelf = isSelf != 0
	return item, err
}

// For older pages each recursion subtracts the blocks at its current entry.
// The walk stops once the result is full, including on sparse branches.
const olderTextSQL = `WITH RECURSIVE chain(id,parent_id,remaining) AS (
 SELECT id,parent_id,? FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,c.remaining-(SELECT count(*) FROM blocks b
  WHERE b.rollout_id=? AND b.entry_id=c.id AND (c.id<>? OR b.part<?))
 FROM chain c JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id
 WHERE c.remaining>0
)
SELECT ` + textColumns + ` FROM chain c
 CROSS JOIN blocks b ON b.rollout_id=? AND b.entry_id=c.id
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE c.remaining>0 AND (c.id<>? OR b.part<?)
 ORDER BY e.sequence DESC,b.part DESC LIMIT ?`

// Sequences increase down the parent chain, so there is no need to traverse
// the history before the anchor when looking for newer parts.
const newerTextSQL = `WITH RECURSIVE chain(id,parent_id,sequence) AS (
 SELECT id,parent_id,sequence FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,e.sequence FROM chain c
 JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id WHERE c.sequence>?
)
SELECT ` + textColumns + ` FROM chain c
 CROSS JOIN blocks b ON b.rollout_id=? AND b.entry_id=c.id
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE c.id<>? OR b.part>? ORDER BY e.sequence,b.part LIMIT ?`

const newerLinearTextSQL = `SELECT ` + textColumns + ` FROM entries e
 CROSS JOIN blocks b ON b.rollout_id=e.rollout_id AND b.entry_id=e.id
 WHERE e.rollout_id=? AND e.sequence>=? AND e.sequence<=?
 AND (e.id<>? OR b.part>?)
 ORDER BY e.sequence,b.part LIMIT ?`

func adjacent(ctx context.Context, db *sql.DB, ref reference, anchor *indexedText, direction string, limit int) ([]indexedText, bool, error) {
	indexedRollout := ref.RolloutID
	start, anchorID, part := ref.HeadID, "", 0
	if anchor != nil {
		anchorID, part = anchor.EntryID, anchor.Part
	}
	if direction != "older" && anchor != nil {
		headSeq, ceiling, ok, err := rolloutLinearCeiling(ctx, db, indexedRollout, ref.HeadID)
		if err != nil {
			return nil, false, err
		}
		if ok && anchor.Sequence <= ceiling {
			rows, qErr := db.QueryContext(ctx, newerLinearTextSQL, indexedRollout, anchor.Sequence, ceiling, anchorID, part, limit+1)
			if qErr != nil {
				return nil, false, qErr
			}
			items := []indexedText{}
			for rows.Next() {
				item, readErr := scanText(rows)
				if readErr != nil {
					rows.Close()
					return nil, false, readErr
				}
				items = append(items, item)
			}
			rowErr := rows.Err()
			rows.Close()
			if rowErr != nil {
				return nil, false, rowErr
			}
			if ceiling == headSeq || len(items) > limit {
				more := len(items) > limit
				if more {
					items = items[:limit]
				}
				return items, more, nil
			}
		}
	}
	query := newerTextSQL
	var args []any
	if direction == "older" {
		if anchor != nil {
			start = anchor.EntryID
		}
		query = olderTextSQL
		args = []any{limit + 1, indexedRollout, start, indexedRollout, anchorID, part, indexedRollout, indexedRollout, anchorID, part, limit + 1}
	} else {
		args = []any{indexedRollout, start, indexedRollout, anchor.Sequence, indexedRollout, anchorID, part, limit + 1}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items := []indexedText{}
	for rows.Next() {
		item, readErr := scanText(rows)
		if readErr != nil {
			return nil, false, readErr
		}
		items = append(items, item)
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	if direction == "older" {
		slices.Reverse(items)
	}
	return items, more, rows.Err()
}

func (s *Service) Read(ctx context.Context, agentID, sessionID string, request ReadRequest) (HistoryPage, error) {
	page := HistoryPage{SessionID: sessionID, Items: []Excerpt{}}
	if request.Cursor != "" && request.Around != "" {
		return page, domain.Invalid("use cursor or around, not both")
	}
	if request.Around == "" && (request.Before != nil || request.After != nil || request.Offset != nil) {
		return page, domain.Invalid("before, after and offset require around")
	}
	if request.Around != "" && request.Limit != 0 {
		return page, domain.Invalid("around uses before/after instead of limit")
	}
	limit, err := pageLimit(request.Limit, 20)
	if err != nil {
		return page, err
	}
	length := request.Length
	if length == 0 {
		length = 4000
	}
	if length < 1 || length > 16384 {
		return page, domain.Invalid("length must be between 1 and 16384 Unicode characters per text part")
	}
	before, after := 2, 2
	if request.Before != nil {
		before = *request.Before
	}
	if request.After != nil {
		after = *request.After
	}
	if before < 0 || after < 0 || before > 100 || after > 100 {
		return page, domain.Invalid("before and after must be between 0 and 100 text parts")
	}
	if _, err = s.authorize(ctx, agentID, sessionID); err != nil {
		return page, err
	}
	state, err := s.core.LoadState(ctx, sessionID)
	if errors.Is(err, core.ErrNotFound) && request.Around == "" && request.Cursor == "" {
		return page, nil
	}
	if err != nil {
		return page, err
	}
	ref := reference{Version: 1, SessionID: sessionID, RolloutID: state.RolloutID, HeadID: state.Branch.HeadID}
	token := request.Around
	if request.Cursor != "" {
		token = request.Cursor
	}
	if token != "" {
		if err = decode(token, &ref); err != nil {
			return page, err
		}
		if ref.Version != 1 || ref.SessionID != sessionID || ref.RolloutID != state.RolloutID || ref.HeadID == "" || ref.EntryID == "" || ref.Part < 0 || ref.Start < 0 || ref.End < ref.Start {
			return page, domain.Invalid("reference does not belong to this Session or text projection")
		}
		if request.Cursor != "" && ref.Direction != "older" && ref.Direction != "newer" || request.Around != "" && ref.Direction != "" {
			return page, domain.Invalid("use a history paging cursor or a source reference in its corresponding parameter")
		}
	}
	page.HeadID = ref.HeadID
	if ref.HeadID == "" {
		return page, nil
	}
	db, release, err := s.acquireDatabase(ctx)
	if err != nil {
		return page, err
	}
	defer release()
	unlock, err := s.rollouts.Lock(ctx, ref.RolloutID)
	if err != nil {
		return page, err
	}
	defer unlock()
	// A permanent deletion may have completed while this request was waiting
	// to build the rollout index. Reauthorize before looking at index rows.
	_, err = s.authorize(ctx, agentID, sessionID)
	if err == nil {
		_, err = s.indexHead(ctx, db, state.RolloutID, state.Branch.HeadID)
	}
	if err != nil {
		return page, err
	}
	var anchor *indexedText
	if token != "" {
		for _, pair := range [][2]string{{state.Branch.HeadID, ref.HeadID}, {ref.HeadID, ref.EntryID}} {
			if pair[0] == pair[1] {
				continue
			}
			visible, checkErr := onPath(ctx, db, ref.RolloutID, pair[0], pair[1])
			if checkErr != nil {
				return page, checkErr
			}
			if !visible {
				return page, domain.Forbidden("history reference is outside this Session branch")
			}
		}
		item, readErr := scanText(db.QueryRowContext(ctx, "SELECT "+textColumns+" FROM blocks b JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id WHERE b.rollout_id=? AND b.entry_id=? AND b.part=?", ref.RolloutID, ref.EntryID, ref.Part))
		if errors.Is(readErr, sql.ErrNoRows) {
			return page, domain.Missing("history text part", ref.EntryID)
		}
		if readErr != nil {
			return page, readErr
		}
		if ref.End > utf8.RuneCountInString(item.Body) {
			return page, domain.Invalid("reference exceeds the source text part")
		}
		anchor = &item
	}
	var items []indexedText
	var hasOlder, hasNewer bool
	if request.Around != "" {
		older, more, readErr := adjacent(ctx, db, ref, anchor, "older", before)
		if readErr != nil {
			return page, readErr
		}
		hasOlder = more
		newer, more, readErr := adjacent(ctx, db, ref, anchor, "newer", after)
		if readErr != nil {
			return page, readErr
		}
		hasNewer = more
		items = append(append(older, *anchor), newer...)
	} else if ref.Direction == "newer" {
		items, hasNewer, err = adjacent(ctx, db, ref, anchor, "newer", limit)
		hasOlder = true
	} else {
		items, hasOlder, err = adjacent(ctx, db, ref, anchor, "older", limit)
		hasNewer = anchor != nil
	}
	if err != nil {
		return page, err
	}
	for _, item := range items {
		body := []rune(item.Body)
		start, end := 0, min(len(body), length)
		if request.Around != "" && item.EntryID == ref.EntryID && item.Part == ref.Part {
			start, end = centered(len(body), span{ref.Start, min(ref.End, ref.Start+length)}, length)
			if request.Offset != nil {
				start = *request.Offset
				if start < 0 || start > len(body) {
					return page, domain.Invalid("offset is outside the source text part")
				}
				end = min(len(body), start+length)
			}
		}
		itemRef := reference{Version: 1, SessionID: sessionID, RolloutID: ref.RolloutID, HeadID: ref.HeadID, EntryID: item.EntryID, Part: item.Part, Start: start, End: end}
		page.Items = append(page.Items, sliceText(item, body, start, end, itemRef))
	}
	if len(items) > 0 {
		pageCursor := func(item indexedText, direction string) string {
			return encode(reference{Version: 1, SessionID: sessionID, RolloutID: ref.RolloutID, HeadID: ref.HeadID, EntryID: item.EntryID, Part: item.Part, Direction: direction})
		}
		if hasOlder {
			page.OlderCursor = pageCursor(items[0], "older")
		}
		if hasNewer {
			page.NewerCursor = pageCursor(items[len(items)-1], "newer")
		}
	}
	return page, nil
}
