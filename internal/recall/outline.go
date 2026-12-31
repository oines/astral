package recall

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const (
	outlinePreviewRunes = 240
	outlineToolRunes    = 180
	outlineErrorRunes   = 120
	legacyEchoWindowNs  = int64(30 * time.Second)
	outlineColumns      = `b.id,b.rollout_id,b.entry_id,e.writer_id,e.sequence,e.time,b.part,b.kind,b.role,b.tool_name,b.call_id,b.sender,b.is_error,b.is_self,b.scope,b.chars,
CASE
 WHEN b.kind='tool_result' AND b.is_error=0 AND b.tool_name<>'spawn_agent' THEN substr(b.text,1,256)
 WHEN b.kind='tool_call' AND b.tool_name='write' AND b.chars>1024 THEN json_object('path',coalesce(json_extract(b.text,'$.path'),''))
 ELSE substr(b.text,1,1024)
END`
)

type outlineBlock struct {
	indexedText
	Chars int
}

func scanOutlineBlock(row interface{ Scan(...any) error }) (outlineBlock, error) {
	var b outlineBlock
	var isErr, isSelf int
	err := row.Scan(&b.ID, &b.RolloutID, &b.EntryID, &b.WriterID, &b.Sequence, &b.Time, &b.Part,
		&b.Kind, &b.Role, &b.ToolName, &b.CallID, &b.Sender, &isErr, &isSelf, &b.Scope, &b.Chars, &b.Body)
	b.IsError = isErr != 0
	b.IsSelf = isSelf != 0
	return b, err
}

func (s *Service) Outline(ctx context.Context, agentID, sessionID string, request OutlineRequest) (OutlinePage, error) {
	view := request.View
	if view == "" {
		view = "steps"
	}
	page := OutlinePage{SessionID: sessionID, View: view, Items: []OutlineItem{}}
	if !slices.Contains([]string{"steps", "dialogue", "user"}, view) {
		return page, domain.Invalid("view must be steps, dialogue or user")
	}
	if request.Cursor != "" && request.Around != "" {
		return page, domain.Invalid("use cursor or around, not both")
	}
	if request.Around == "" && (request.BeforeCount != nil || request.AfterCount != nil) {
		return page, domain.Invalid("before_count and after_count require around")
	}
	if request.Around != "" && (request.Limit != 0 || request.After != nil || request.Before != nil) {
		return page, domain.Invalid("around uses before_count/after_count instead of limit/after/before")
	}
	if request.After != nil && request.Before != nil && !request.After.Before(*request.Before) {
		return page, domain.Invalid("after must be earlier than before")
	}
	limit := request.Limit
	if limit == 0 {
		limit = 100
	}
	if limit < 1 || limit > 500 {
		return page, domain.Invalid("limit must be between 1 and 500")
	}
	beforeCount, afterCount := 10, 40
	if view != "steps" {
		beforeCount, afterCount = 10, 20
	}
	if request.BeforeCount != nil {
		beforeCount = *request.BeforeCount
	}
	if request.AfterCount != nil {
		afterCount = *request.AfterCount
	}
	if beforeCount < 0 || afterCount < 0 || beforeCount > 200 || afterCount > 200 {
		return page, domain.Invalid("before_count and after_count must be between 0 and 200")
	}

	session, err := s.authorize(ctx, agentID, sessionID)
	if err != nil {
		return page, err
	}
	page.SessionTitle = session.Title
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
		if ref.Version != 1 || ref.SessionID != sessionID || ref.RolloutID != state.RolloutID || ref.HeadID == "" || ref.EntryID == "" || ref.Part < 0 {
			return page, domain.Invalid("reference does not belong to this Session or text projection")
		}
		if request.Cursor != "" && ref.Direction != "older" && ref.Direction != "newer" || request.Around != "" && ref.Direction != "" {
			return page, domain.Invalid("use an outline paging cursor or a source reference in its corresponding parameter")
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
	if _, err = s.authorize(ctx, agentID, sessionID); err != nil {
		return page, err
	}
	if _, err = s.indexHead(ctx, db, state.RolloutID, state.Branch.HeadID); err != nil {
		return page, err
	}

	var anchor *outlineBlock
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
		item, readErr := scanOutlineBlock(db.QueryRowContext(ctx, "SELECT "+outlineColumns+" FROM blocks b JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id WHERE b.rollout_id=? AND b.entry_id=? AND b.part=?", ref.RolloutID, ref.EntryID, ref.Part))
		if errors.Is(readErr, sql.ErrNoRows) {
			return page, domain.Missing("history text part", ref.EntryID)
		}
		if readErr != nil {
			return page, readErr
		}
		anchor = &item
		if request.Around != "" && view == "steps" && anchor.Kind == "tool_result" && anchor.CallID != "" {
			if pairedCall, ok, findErr := findPairedToolCall(ctx, db, ref.RolloutID, anchor.EntryID, anchor.CallID); findErr != nil {
				return page, findErr
			} else if ok {
				anchor = &pairedCall
			}
		}
	}

	// Fetch a bounded raw window filtered by view in SQL so user/dialogue views
	// skip tool logs before counting limits. In steps view, tool_result blocks
	// with a call_id are excluded from pagination and batch-attached onto their
	// paired tool_call below, keeping parallel/interleaved tool turns strictly
	// ordered by (sequence, part). Only IM user/dialogue views over-fetch 2x to
	// absorb legacy self-echoes.
	rawScale := 1
	if session.Source == "im" && (view == "user" || view == "dialogue") {
		rawScale = 2
	}
	var rawBlocks []outlineBlock
	var hasOlder, hasNewer bool
	switch {
	case request.Around != "":
		older, moreOlder, readErr := outlineAdjacent(ctx, db, ref, anchor, "older", view, beforeCount*rawScale)
		if readErr != nil {
			return page, readErr
		}
		newer, moreNewer, readErr := outlineAdjacent(ctx, db, ref, anchor, "newer", view, afterCount*rawScale)
		if readErr != nil {
			return page, readErr
		}
		hasOlder, hasNewer = moreOlder, moreNewer
		rawBlocks = append(append(older, *anchor), newer...)
	case request.After != nil || request.Before != nil:
		rawBlocks, hasOlder, hasNewer, err = outlineTimeRange(ctx, db, ref, anchor, view, request.After, request.Before, limit*rawScale)
	case ref.Direction == "newer":
		rawBlocks, hasNewer, err = outlineAdjacent(ctx, db, ref, anchor, "newer", view, limit*rawScale)
		hasOlder = true
	default:
		rawBlocks, hasOlder, err = outlineAdjacent(ctx, db, ref, anchor, "older", view, limit*rawScale)
		hasNewer = anchor != nil
	}
	if err != nil {
		return page, err
	}

	// In IM sessions, suppress legacy self-echo observations (written before
	// metadata.Self existed) that duplicate an assistant send_message within 30s.
	var recentSent []sentMessage
	if session.Source == "im" && (view == "user" || view == "dialogue") && len(rawBlocks) > 0 {
		recentSent, err = loadRecentSendMessages(ctx, db, ref.RolloutID, rawBlocks[0].Time-legacyEchoWindowNs, rawBlocks[len(rawBlocks)-1].Time+int64(5*time.Second))
		if err != nil {
			return page, err
		}
	}

	anchorEntryID, anchorPart := "", -1
	if request.Around != "" && anchor != nil {
		anchorEntryID, anchorPart = anchor.EntryID, anchor.Part
	}
	items, itemCallIDs, anchorIdx := buildOutlineItems(rawBlocks, ref, view, recentSent, anchorEntryID, anchorPart)
	// Trim if rawScale over-fetched beyond the requested limit.
	if request.Around != "" && anchor != nil {
		if anchorIdx >= 0 {
			start := 0
			if anchorIdx > beforeCount {
				start = anchorIdx - beforeCount
				hasOlder = true
			}
			end := len(items)
			if len(items)-1-anchorIdx > afterCount {
				end = anchorIdx + 1 + afterCount
				hasNewer = true
			}
			items = items[start:end]
			itemCallIDs = itemCallIDs[start:end]
		}
	} else if len(items) > limit {
		if request.After != nil || ref.Direction == "newer" {
			items = items[:limit]
			itemCallIDs = itemCallIDs[:limit]
			hasNewer = true
		} else {
			items = items[len(items)-limit:]
			itemCallIDs = itemCallIDs[len(itemCallIDs)-limit:]
			hasOlder = true
		}
	}
	if view == "steps" && len(items) > 0 {
		if err = attachToolResults(ctx, db, ref, items, itemCallIDs); err != nil {
			return page, err
		}
	}
	page.Items = items
	if len(items) > 0 {
		if hasOlder {
			var r reference
			if decode(items[0].Ref, &r) == nil {
				r.Start, r.End, r.Direction = 0, 0, "older"
				page.OlderCursor = encode(r)
			}
		}
		if hasNewer {
			var r reference
			if decode(items[len(items)-1].Ref, &r) == nil {
				r.Start, r.End, r.Direction = 0, 0, "newer"
				page.NewerCursor = encode(r)
			}
		}
	} else if len(rawBlocks) > 0 {
		if hasOlder {
			first := rawBlocks[0]
			page.OlderCursor = encode(reference{Version: 1, SessionID: ref.SessionID, RolloutID: first.RolloutID, HeadID: ref.HeadID, EntryID: first.EntryID, Part: first.Part, Direction: "older"})
		}
		if hasNewer {
			last := rawBlocks[len(rawBlocks)-1]
			page.NewerCursor = encode(reference{Version: 1, SessionID: ref.SessionID, RolloutID: last.RolloutID, HeadID: ref.HeadID, EntryID: last.EntryID, Part: last.Part, Direction: "newer"})
		}
	}
	return page, nil
}

func outlineViewFilter(view string) string {
	switch view {
	case "user":
		return "b.is_self=0 AND b.scope='dialogue' AND b.role='user' AND b.kind IN ('message','observation')"
	case "dialogue":
		return "b.is_self=0 AND b.scope='dialogue' AND b.kind IN ('message','observation','tool_call','summary')"
	default:
		return "b.is_self=0 AND (b.kind<>'tool_result' OR b.call_id='')"
	}
}

func findPairedToolCall(ctx context.Context, db *sql.DB, rolloutID, resultEntryID, callID string) (outlineBlock, bool, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+outlineColumns+` FROM blocks b
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE b.rollout_id=? AND b.kind='tool_call' AND b.call_id=?
 ORDER BY e.sequence DESC,b.part DESC`, rolloutID, callID)
	if err != nil {
		return outlineBlock{}, false, err
	}
	var candidates []outlineBlock
	for rows.Next() {
		item, scanErr := scanOutlineBlock(rows)
		if scanErr != nil {
			rows.Close()
			return outlineBlock{}, false, scanErr
		}
		candidates = append(candidates, item)
	}
	rowErr := rows.Err()
	rows.Close()
	if rowErr != nil {
		return outlineBlock{}, false, rowErr
	}
	for _, cand := range candidates {
		visible, checkErr := onPath(ctx, db, rolloutID, resultEntryID, cand.EntryID)
		if checkErr != nil {
			return outlineBlock{}, false, checkErr
		}
		if visible {
			return cand, true, nil
		}
	}
	return outlineBlock{}, false, nil
}

func attachToolResults(ctx context.Context, db *sql.DB, baseRef reference, items []OutlineItem, itemCallIDs []string) error {
	callIdx := map[string][]int{}
	uniqueCalls := make([]string, 0, len(itemCallIDs))
	for i, cid := range itemCallIDs {
		if cid == "" {
			continue
		}
		if _, seen := callIdx[cid]; !seen {
			uniqueCalls = append(uniqueCalls, cid)
		}
		callIdx[cid] = append(callIdx[cid], i)
	}
	if len(uniqueCalls) == 0 {
		return nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(uniqueCalls)), ",")
	args := make([]any, 0, 1+len(uniqueCalls))
	args = append(args, baseRef.RolloutID)
	for _, cid := range uniqueCalls {
		args = append(args, cid)
	}
	rows, err := db.QueryContext(ctx, "SELECT "+outlineColumns+` FROM blocks b
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE b.rollout_id=? AND b.kind='tool_result' AND b.call_id IN (`+placeholders+`)
 ORDER BY e.sequence ASC,b.part ASC`, args...)
	if err != nil {
		return err
	}
	var candidates []outlineBlock
	for rows.Next() {
		tr, scanErr := scanOutlineBlock(rows)
		if scanErr != nil {
			rows.Close()
			return scanErr
		}
		candidates = append(candidates, tr)
	}
	rowErr := rows.Err()
	rows.Close()
	if rowErr != nil || len(candidates) == 0 {
		return rowErr
	}

	// Verify candidate tool_result entries sit on baseRef.HeadID's branch.
	// Candidates in the rollout's linear prefix verify in O(1) via rollout_meta;
	// only post-fork candidates need a bounded ancestry walk.
	headSeq, ceiling, hasCeiling, err := rolloutLinearCeiling(ctx, db, baseRef.RolloutID, baseRef.HeadID)
	if err != nil {
		return err
	}
	visibleEntries := make(map[string]bool, len(candidates))
	entrySeen := map[string]bool{}
	var needWalk []string
	var minSeq int64
	for _, tr := range candidates {
		if hasCeiling {
			if tr.Sequence > headSeq {
				continue
			}
			if tr.Sequence <= ceiling {
				visibleEntries[tr.EntryID] = true
				continue
			}
		}
		if !entrySeen[tr.EntryID] {
			entrySeen[tr.EntryID] = true
			if len(needWalk) == 0 || tr.Sequence < minSeq {
				minSeq = tr.Sequence
			}
			needWalk = append(needWalk, tr.EntryID)
		}
	}
	if len(needWalk) > 0 {
		entryPlaceholders := strings.TrimSuffix(strings.Repeat("?,", len(needWalk)), ",")
		branchArgs := make([]any, 0, 4+len(needWalk))
		branchArgs = append(branchArgs, baseRef.RolloutID, baseRef.HeadID, baseRef.RolloutID, minSeq)
		for _, eid := range needWalk {
			branchArgs = append(branchArgs, eid)
		}
		bRows, err := db.QueryContext(ctx, `WITH RECURSIVE branch(id,parent_id,sequence) AS (
 SELECT id,parent_id,sequence FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,e.sequence FROM branch c
 JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id WHERE c.sequence>?
)
SELECT id FROM branch WHERE id IN (`+entryPlaceholders+`)`, branchArgs...)
		if err != nil {
			return err
		}
		for bRows.Next() {
			var eid string
			if err = bRows.Scan(&eid); err != nil {
				bRows.Close()
				return err
			}
			visibleEntries[eid] = true
		}
		bErr := bRows.Err()
		bRows.Close()
		if bErr != nil {
			return bErr
		}
	}

	for _, tr := range candidates {
		if !visibleEntries[tr.EntryID] {
			continue
		}
		indices := callIdx[tr.CallID]
		if len(indices) == 0 {
			continue
		}
		trRef := reference{
			Version: 1, SessionID: baseRef.SessionID, RolloutID: tr.RolloutID, HeadID: baseRef.HeadID,
			EntryID: tr.EntryID, Part: tr.Part, Start: 0, End: min(tr.Chars, 4000),
		}
		token := encode(trRef)
		readURL := "/v1/sessions/" + url.PathEscape(baseRef.SessionID) + "/history?around=" + url.QueryEscape(token)
		for _, idx := range indices {
			existing := &items[idx]
			existing.IsError = existing.IsError || tr.IsError
			existing.ResultChars += tr.Chars
			if existing.ResultRef == "" {
				existing.ResultRef = token
				existing.ResultReadURL = readURL
			}
			if existing.ToolName == "spawn_agent" && existing.ChildSessionID == "" {
				if child := extractChildSessionID(tr.Body); child != "" {
					existing.ChildSessionID = child
				}
			}
			if tr.IsError && !strings.Contains(existing.Preview, " | ERR: ") {
				if errLine := compactSnippet(tr.Body, outlineErrorRunes); errLine != "" {
					existing.Preview += " | ERR: " + errLine
				}
			}
		}
	}
	return nil
}

func outlineAdjacent(ctx context.Context, db *sql.DB, ref reference, anchor *outlineBlock, direction, view string, limit int) ([]outlineBlock, bool, error) {
	if limit <= 0 {
		return nil, false, nil
	}
	filter := outlineViewFilter(view)
	start, anchorID, part := ref.HeadID, "", 0
	if anchor != nil {
		anchorID, part = anchor.EntryID, anchor.Part
	}
	var query string
	var args []any
	if direction == "older" {
		if anchor != nil {
			start = anchor.EntryID
		}
		query = `WITH RECURSIVE chain(id,parent_id,remaining) AS (
 SELECT id,parent_id,? FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,c.remaining-(SELECT count(*) FROM blocks b
  WHERE b.rollout_id=? AND b.entry_id=c.id AND ` + filter + ` AND (c.id<>? OR b.part<?))
 FROM chain c JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id
 WHERE c.remaining>0
)
SELECT ` + outlineColumns + ` FROM chain c
 CROSS JOIN blocks b ON b.rollout_id=? AND b.entry_id=c.id
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE c.remaining>0 AND ` + filter + ` AND (c.id<>? OR b.part<?)
 ORDER BY e.sequence DESC,b.part DESC LIMIT ?`
		args = []any{limit + 1, ref.RolloutID, start, ref.RolloutID, anchorID, part, ref.RolloutID, ref.RolloutID, anchorID, part, limit + 1}
	} else {
		if anchor == nil {
			return nil, false, nil
		}
		headSeq, ceiling, ok, err := rolloutLinearCeiling(ctx, db, ref.RolloutID, ref.HeadID)
		if err != nil {
			return nil, false, err
		}
		if ok && anchor.Sequence <= ceiling {
			linQuery := `SELECT ` + outlineColumns + ` FROM entries e
 CROSS JOIN blocks b ON b.rollout_id=e.rollout_id AND b.entry_id=e.id
 WHERE e.rollout_id=? AND e.sequence>=? AND e.sequence<=?
 AND ` + filter + ` AND (e.id<>? OR b.part>?)
 ORDER BY e.sequence,b.part LIMIT ?`
			rows, qErr := db.QueryContext(ctx, linQuery, ref.RolloutID, anchor.Sequence, ceiling, anchorID, part, limit+1)
			if qErr != nil {
				return nil, false, qErr
			}
			items := []outlineBlock{}
			for rows.Next() {
				item, readErr := scanOutlineBlock(rows)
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
		query = `WITH RECURSIVE chain(id,parent_id,sequence) AS (
 SELECT id,parent_id,sequence FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,e.sequence FROM chain c
 JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id WHERE c.sequence>?
)
SELECT ` + outlineColumns + ` FROM chain c
 CROSS JOIN blocks b ON b.rollout_id=? AND b.entry_id=c.id
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE ` + filter + ` AND (c.id<>? OR b.part>?)
 ORDER BY e.sequence,b.part LIMIT ?`
		args = []any{ref.RolloutID, start, ref.RolloutID, anchor.Sequence, ref.RolloutID, anchorID, part, limit + 1}
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	items := []outlineBlock{}
	for rows.Next() {
		item, readErr := scanOutlineBlock(rows)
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

func outlineTimeRange(ctx context.Context, db *sql.DB, ref reference, anchor *outlineBlock, view string, after, before *time.Time, limit int) ([]outlineBlock, bool, bool, error) {
	filter := outlineViewFilter(view)
	headSeq, ceiling, hasCeiling, err := rolloutLinearCeiling(ctx, db, ref.RolloutID, ref.HeadID)
	if err != nil {
		return nil, false, false, err
	}
	linear := hasCeiling && ceiling == headSeq
	var timeFilter string
	var args []any
	if linear {
		args = append(args, ref.RolloutID, headSeq)
	} else {
		args = append(args, ref.RolloutID, ref.HeadID, ref.RolloutID, ref.RolloutID)
	}
	if after != nil {
		timeFilter += " AND e.time>=?"
		args = append(args, after.UnixNano())
	}
	if before != nil {
		timeFilter += " AND e.time<?"
		args = append(args, before.UnixNano())
	}
	chronological := after != nil && (anchor == nil || ref.Direction == "newer")
	if anchor != nil {
		if ref.Direction == "newer" {
			timeFilter += " AND (e.sequence>? OR (e.sequence=? AND b.part>?))"
			args = append(args, anchor.Sequence, anchor.Sequence, anchor.Part)
		} else {
			timeFilter += " AND (e.sequence<? OR (e.sequence=? AND b.part<?))"
			args = append(args, anchor.Sequence, anchor.Sequence, anchor.Part)
		}
	}
	orderSQL := "ORDER BY e.sequence DESC,b.part DESC"
	if chronological {
		orderSQL = "ORDER BY e.sequence ASC,b.part ASC"
	}
	args = append(args, limit+1)
	var query string
	if linear {
		query = `SELECT ` + outlineColumns + ` FROM entries e
 CROSS JOIN blocks b ON b.rollout_id=e.rollout_id AND b.entry_id=e.id
 WHERE e.rollout_id=? AND e.sequence<=? AND ` + filter + timeFilter + ` ` + orderSQL + ` LIMIT ?`
	} else {
		query = branchPath + `SELECT ` + outlineColumns + ` FROM chain c
 CROSS JOIN blocks b ON b.rollout_id=? AND b.entry_id=c.id
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE ` + filter + timeFilter + ` ` + orderSQL + ` LIMIT ?`
	}
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, false, false, err
	}
	defer rows.Close()
	items := []outlineBlock{}
	for rows.Next() {
		item, readErr := scanOutlineBlock(rows)
		if readErr != nil {
			return nil, false, false, readErr
		}
		items = append(items, item)
	}
	if err = rows.Err(); err != nil {
		return nil, false, false, err
	}
	more := len(items) > limit
	if more {
		items = items[:limit]
	}
	if !chronological {
		slices.Reverse(items)
		return items, more, anchor != nil, nil
	}
	return items, anchor != nil, more, nil
}

type sentMessage struct {
	time  int64
	chars int
	text  string
}

func loadRecentSendMessages(ctx context.Context, db *sql.DB, rollout string, startNs, endNs int64) ([]sentMessage, error) {
	rows, err := db.QueryContext(ctx, `SELECT e.time,b.chars,substr(b.text,1,1024) FROM blocks b
 JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE b.rollout_id=? AND b.tool_name='send_message' AND e.time BETWEEN ? AND ?`, rollout, startNs, endNs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sentMessage
	for rows.Next() {
		var sm sentMessage
		if err = rows.Scan(&sm.time, &sm.chars, &sm.text); err != nil {
			return nil, err
		}
		sm.text = strings.TrimSpace(sm.text)
		if sm.text != "" {
			out = append(out, sm)
		}
	}
	return out, rows.Err()
}

func isLegacyEcho(item outlineBlock, sent []sentMessage) bool {
	if item.Kind != "observation" || item.Role != "user" || len(sent) == 0 {
		return false
	}
	trimmed := strings.TrimSpace(item.Body)
	if trimmed == "" {
		return false
	}
	for _, sm := range sent {
		dt := item.Time - sm.time
		if dt >= -int64(5*time.Second) && dt <= legacyEchoWindowNs && sm.chars == item.Chars && sm.text == trimmed {
			return true
		}
	}
	return false
}

func buildOutlineItems(blocks []outlineBlock, baseRef reference, view string, externalSent []sentMessage, anchorEntryID string, anchorPart int) ([]OutlineItem, []string, int) {
	items := make([]OutlineItem, 0, len(blocks))
	itemCallIDs := make([]string, 0, len(blocks))
	sent := append([]sentMessage{}, externalSent...)
	anchorIdx := -1

	for _, b := range blocks {
		isAnchor := anchorEntryID != "" && b.EntryID == anchorEntryID && b.Part == anchorPart
		// Only pre-metadata send_message records need text/time echo inference.
		// Multi-chat calls have explicit Self metadata. Matching by text could
		// incorrectly suppress another participant's message in a second chat.
		if b.ToolName == "send_message" && b.Kind == "tool_call" {
			if t := strings.TrimSpace(b.Body); t != "" {
				sent = append(sent, sentMessage{time: b.Time, chars: b.Chars, text: t})
			}
		}
		if !isAnchor && (view == "user" || view == "dialogue") && isLegacyEcho(b, sent) {
			continue
		}
		chars := b.Chars
		itemRef := reference{
			Version: 1, SessionID: baseRef.SessionID, RolloutID: b.RolloutID, HeadID: baseRef.HeadID,
			EntryID: b.EntryID, Part: b.Part, Start: 0, End: min(chars, 4000),
		}
		token := encode(itemRef)
		readURL := "/v1/sessions/" + url.PathEscape(baseRef.SessionID) + "/history?around=" + url.QueryEscape(token)

		outlineKind := b.Scope
		if b.Kind == "summary" || b.Kind == "attachment" {
			outlineKind = b.Kind
		}
		preview := compactSnippet(b.Body, outlinePreviewRunes)
		if b.Kind == "tool_call" && !domain.IsMessageTool(b.ToolName) {
			preview = summarizeToolCall(b.ToolName, b.Body)
		} else if b.Kind == "tool_result" {
			preview = compactSnippet(b.Body, outlineToolRunes)
		}
		entry := OutlineItem{
			EntryID: b.EntryID, Time: time.Unix(0, b.Time).UTC(),
			Kind: outlineKind, Role: b.Role, Sender: b.Sender, ToolName: b.ToolName, IsError: b.IsError,
			Preview: preview, Chars: chars, Ref: token, ReadURL: readURL,
		}
		callID := ""
		if view == "steps" && b.Kind == "tool_call" && b.CallID != "" {
			callID = b.CallID
		}
		if isAnchor {
			anchorIdx = len(items)
		}
		items = append(items, entry)
		itemCallIDs = append(itemCallIDs, callID)
	}
	return items, itemCallIDs, anchorIdx
}

func compactSnippet(text string, maxRunes int) string {
	var b strings.Builder
	b.Grow(min(len(text), maxRunes*3))
	runes := 0
	inSpace := true
	for _, r := range text {
		if r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			if !inSpace {
				b.WriteByte(' ')
				runes++
				inSpace = true
			}
		} else {
			b.WriteRune(r)
			runes++
			inSpace = false
		}
		if runes >= maxRunes {
			return strings.TrimRight(b.String(), " ") + "…"
		}
	}
	return strings.TrimSpace(b.String())
}

func summarizeToolCall(toolName, rawArgs string) string {
	var args map[string]any
	if err := json.Unmarshal([]byte(rawArgs), &args); err != nil {
		return compactSnippet(rawArgs, outlineToolRunes)
	}
	str := func(key string) string {
		if v, ok := args[key].(string); ok {
			return v
		}
		return ""
	}
	switch toolName {
	case "exec_command":
		if cmd := str("cmd"); cmd != "" {
			return compactSnippet(cmd, outlineToolRunes)
		}
	case "read", "edit":
		if p := str("path"); p != "" {
			return p
		}
	case "write":
		if p := str("path"); p != "" {
			if content := str("content"); content != "" {
				return fmt.Sprintf("%s (%d chars)", p, utf8.RuneCountInString(content))
			}
			return p
		}
	case "web_search":
		if q := str("query"); q != "" {
			return compactSnippet(q, outlineToolRunes)
		}
	case "spawn_agent":
		name := str("name")
		task := compactSnippet(str("task"), outlineToolRunes)
		if name != "" && task != "" {
			return name + ": " + task
		}
		if task != "" {
			return task
		}
	case "agent_control":
		parts := []string{}
		if id := str("agent_id"); id != "" {
			parts = append(parts, id)
		}
		if sig := str("signal"); sig != "" {
			parts = append(parts, "signal="+sig)
		}
		if inp := str("input"); inp != "" {
			parts = append(parts, compactSnippet(inp, 120))
		}
		if len(parts) > 0 {
			return strings.Join(parts, " ")
		}
	case "switch_computer":
		cid := str("computer_id")
		cwd := str("cwd")
		if cwd != "" {
			return cid + " cwd=" + cwd
		}
		if cid != "" {
			return cid
		}
	}
	return compactSnippet(rawArgs, outlineToolRunes)
}

func extractChildSessionID(rawResult string) string {
	var payload struct {
		SessionID string `json:"session_id"`
	}
	if err := json.Unmarshal([]byte(rawResult), &payload); err == nil && payload.SessionID != "" {
		return payload.SessionID
	}
	return ""
}
