package recall

import (
	"context"
	"database/sql"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
)

// Restrict the ancestry walk to rollouts with candidate blocks. Keep
// the writer as the reading Session when it can reach the matching entry.
const searchPaths = `
), matching_rollouts AS (
 SELECT rollout_id,min(sequence) AS first_sequence FROM matches GROUP BY rollout_id
), paths(session_id,rollout_id,entry_id,first_sequence) AS (
 SELECT ss.session_id,ss.rollout_id,ss.head_id,m.first_sequence
 FROM snapshot_sessions ss JOIN matching_rollouts m ON m.rollout_id=ss.rollout_id
 WHERE ss.snapshot_id=? AND ss.head_id<>''
 UNION ALL
 SELECT p.session_id,p.rollout_id,e.parent_id,p.first_sequence FROM paths p
 JOIN entries e ON e.rollout_id=p.rollout_id AND e.id=p.entry_id
 WHERE e.parent_id<>'' AND e.sequence>p.first_sequence
), visible AS (
 SELECT m.id,m.time,m.score,coalesce(min(CASE WHEN p.session_id=e.writer_id THEN p.session_id END),min(p.session_id)) AS session_id
 FROM paths p JOIN matches m ON m.rollout_id=p.rollout_id AND m.entry_id=p.entry_id
 JOIN entries e ON e.rollout_id=p.rollout_id AND e.id=p.entry_id
 GROUP BY m.id
)`

func normalizeSearch(request SearchRequest) (SearchRequest, []string, error) {
	request.Cursor, request.Limit = "", 0
	request.Query = strings.TrimSpace(request.Query)
	if request.Query == "" || utf8.RuneCountInString(request.Query) > 512 || strings.ContainsRune(request.Query, 0) || !utf8.ValidString(request.Query) {
		return request, nil, domain.Invalid("query must contain 1–512 Unicode characters without NUL")
	}
	if request.Match == "" {
		request.Match = "all"
	}
	if !slices.Contains([]string{"all", "any", "phrase"}, request.Match) {
		return request, nil, domain.Invalid("match must be all, any or phrase")
	}
	terms := []string{request.Query}
	if request.Match != "phrase" {
		terms = strings.Fields(request.Query)
	}
	if len(terms) > 16 {
		return request, nil, domain.Invalid("query supports at most 16 whitespace-separated terms; use phrase for a literal passage")
	}
	if !request.CaseSensitive {
		for i := range terms {
			terms[i] = fold(terms[i])
		}
	}
	slices.Sort(terms)
	terms = slices.Compact(terms)
	if request.Order == "" {
		request.Order = "relevance"
	}
	if !slices.Contains([]string{"relevance", "newest", "oldest"}, request.Order) {
		return request, nil, domain.Invalid("order must be relevance, newest or oldest")
	}
	if request.Scope != "" && !slices.Contains([]string{"dialogue", "all", "tool", "event"}, request.Scope) {
		return request, nil, domain.Invalid("scope must be dialogue, all, tool or event")
	}
	if request.GroupBy != "" && request.GroupBy != "session" {
		return request, nil, domain.Invalid("group_by must be session")
	}
	if request.GroupBy == "" && request.MaxPerSession != 0 {
		return request, nil, domain.Invalid("max_per_session requires group_by=session")
	}
	if request.GroupBy == "session" {
		if request.MaxPerSession == 0 {
			request.MaxPerSession = 2
		}
		if request.MaxPerSession < 1 || request.MaxPerSession > 10 {
			return request, nil, domain.Invalid("max_per_session must be between 1 and 10")
		}
	}
	if request.ContextChars == 0 {
		request.ContextChars = 600
	}
	if request.ContextChars < 32 || request.ContextChars > 4096 {
		return request, nil, domain.Invalid("context_chars must be between 32 and 4096")
	}
	if request.After != nil && request.Before != nil && !request.After.Before(*request.Before) {
		return request, nil, domain.Invalid("after must be earlier than before")
	}
	for _, role := range request.Roles {
		if !slices.Contains([]string{"user", "assistant", "tool", "system"}, role) {
			return request, nil, domain.Invalid("roles must contain user, assistant, tool or system")
		}
	}
	for _, kind := range request.Kinds {
		if !slices.Contains([]string{"message", "observation", "tool_call", "tool_result", "attachment", "summary", "event"}, kind) {
			return request, nil, domain.Invalid("unsupported history content kind")
		}
	}
	if len(request.ToolNames) > 50 {
		return request, nil, domain.Invalid("tool_names supports at most 50 tool names")
	}
	if len(request.SessionIDs) > 200 {
		return request, nil, domain.Invalid("session_ids supports at most 200 explicit Sessions; omit it to search all")
	}
	for _, values := range []*[]string{&request.SessionIDs, &request.Kinds, &request.Roles, &request.ToolNames} {
		if len(*values) == 0 {
			*values = nil
			continue
		}
		*values = slices.Clone(*values)
		slices.Sort(*values)
		*values = slices.Compact(*values)
	}
	if request.Scope == "" {
		if len(request.Kinds) > 0 || len(request.ToolNames) > 0 || slices.Contains(request.Roles, "tool") || slices.Contains(request.Roles, "system") {
			request.Scope = "all"
		} else {
			request.Scope = "dialogue"
		}
	}
	return request, terms, nil
}

func (s *Service) Search(ctx context.Context, agentID string, request SearchRequest) (SearchPage, error) {
	page := SearchPage{Hits: []Hit{}}
	limit, err := pageLimit(request.Limit, 50)
	if err != nil {
		return page, err
	}
	var parameters SearchRequest
	var terms []string
	if request.Cursor == "" {
		parameters, terms, err = normalizeSearch(request)
		if err != nil {
			return page, err
		}
	}
	if err = s.activeAgent(ctx, agentID); err != nil {
		return page, err
	}
	db, release, err := s.acquireDatabase(ctx)
	if err != nil {
		return page, err
	}
	defer release()
	position := cursor{Version: 1, Kind: "search"}
	if request.Cursor == "" {
		position.Snapshot, err = s.snapshot(ctx, db, agentID, "search", parameters, scope{
			ids: parameters.SessionIDs, source: parameters.Source,
			computerID: parameters.ComputerID, cwd: parameters.CWD,
			conversationID: parameters.ConversationID, archived: parameters.Archived,
		})
	} else {
		position, err = s.resume(ctx, db, agentID, "search", request.Cursor, &parameters)
		if err == nil {
			supplied := request
			supplied.Cursor, supplied.Limit = "", 0
			if !reflect.DeepEqual(supplied, SearchRequest{}) {
				supplied, _, err = normalizeSearch(supplied)
				if err == nil && !reflect.DeepEqual(supplied, parameters) {
					err = domain.Invalid("cursor filters cannot change; pass cursor and optional limit to continue")
				}
			}
			if err == nil {
				parameters, terms, err = normalizeSearch(parameters)
			}
		}
	}
	if err != nil {
		return page, err
	}
	if parameters.GroupBy == "session" {
		return s.searchGrouped(ctx, db, parameters, terms, position, limit)
	}
	return s.searchFlat(ctx, db, parameters, terms, position, limit)
}

func (s *Service) searchFlat(ctx context.Context, db *sql.DB, parameters SearchRequest, terms []string, position cursor, limit int) (SearchPage, error) {
	page := SearchPage{Hits: []Hit{}}
	cur := position
	strictAfter := false
	batchLimit := min(max(limit*2, 32), 256)
	for {
		query, args := searchQuery(parameters, terms, cur, batchLimit, strictAfter, false)
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return page, err
		}
		fetched := 0
		var lastScore, lastTime, lastBlock int64
		for rows.Next() {
			fetched++
			var item indexedText
			var isErr, isSelf int
			var score int64
			var sessionID, headID, title string
			var titleJSON []byte
			if err = rows.Scan(&item.ID, &item.RolloutID, &item.EntryID, &item.WriterID, &item.Sequence, &item.Time, &item.Part,
				&item.Kind, &item.Role, &item.ToolName, &item.CallID, &item.Sender, &isErr, &isSelf, &item.Scope, &item.Body,
				&score, &sessionID, &headID, &titleJSON); err != nil {
				rows.Close()
				return page, err
			}
			item.IsError = isErr != 0
			item.IsSelf = isSelf != 0
			lastScore, lastTime, lastBlock = score, item.Time, item.ID
			matched, ok := matchesTerms(item.Body, terms, parameters.Match, parameters.CaseSensitive)
			if !ok {
				continue
			}
			if err = json.Unmarshal(titleJSON, &title); err != nil {
				rows.Close()
				return page, err
			}
			body := []rune(item.Body)
			for _, window := range passages(body, matched, terms, parameters.ContextChars) {
				if !strictAfter && item.ID == cur.Block && window.start < cur.Offset {
					continue
				}
				if len(page.Hits) == limit {
					page.NextCursor = encode(cursor{
						Version: 1, Kind: "search", Snapshot: position.Snapshot,
						Score: score, Time: item.Time, Block: item.ID, Offset: window.start,
					})
					rows.Close()
					return page, nil
				}
				ref := reference{
					Version: 1, SessionID: sessionID, RolloutID: item.RolloutID, HeadID: headID,
					EntryID: item.EntryID, Part: item.Part, Start: window.focus.start, End: window.focus.end,
				}
				page.Hits = append(page.Hits, Hit{
					SessionID: sessionID, SessionTitle: title,
					Excerpt: sliceText(item, body, window.start, window.end, ref), MatchCount: window.count,
				})
			}
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return page, rowErr
		}
		if fetched < batchLimit {
			return page, nil
		}
		cur.Score, cur.Time, cur.Block, cur.Offset = lastScore, lastTime, lastBlock, 0
		strictAfter = true
	}
}

func (s *Service) searchGrouped(ctx context.Context, db *sql.DB, parameters SearchRequest, terms []string, position cursor, limit int) (SearchPage, error) {
	page := SearchPage{Hits: []Hit{}}
	query, args := searchQuery(parameters, terms, position, 0, false, true)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()

	emitted := 0
	sessionCounts := map[string]int{}
	for rows.Next() {
		var item indexedText
		var isErr, isSelf int
		var score int64
		var sessionMatches int
		var sessionID, headID, title string
		var titleJSON []byte
		if err = rows.Scan(&item.ID, &item.RolloutID, &item.EntryID, &item.WriterID, &item.Sequence, &item.Time, &item.Part,
			&item.Kind, &item.Role, &item.ToolName, &item.CallID, &item.Sender, &isErr, &isSelf, &item.Scope, &item.Body,
			&score, &sessionMatches, &sessionID, &headID, &titleJSON); err != nil {
			return page, err
		}
		item.IsError = isErr != 0
		item.IsSelf = isSelf != 0
		if sessionCounts[sessionID] >= parameters.MaxPerSession {
			continue
		}
		matched, ok := matchesTerms(item.Body, terms, parameters.Match, parameters.CaseSensitive)
		if !ok {
			continue
		}
		if err = json.Unmarshal(titleJSON, &title); err != nil {
			return page, err
		}
		body := []rune(item.Body)
		windows := passages(body, matched, terms, parameters.ContextChars)
		if len(windows) == 0 {
			continue
		}
		best := windows[0]
		for _, w := range windows[1:] {
			if w.count > best.count {
				best = w
			}
		}
		sessionCounts[sessionID]++
		if emitted < position.Offset {
			emitted++
			continue
		}
		if len(page.Hits) == limit {
			page.NextCursor = encode(cursor{
				Version: 1, Kind: "search", Snapshot: position.Snapshot, Offset: position.Offset + limit,
			})
			return page, nil
		}
		ref := reference{
			Version: 1, SessionID: sessionID, RolloutID: item.RolloutID, HeadID: headID,
			EntryID: item.EntryID, Part: item.Part, Start: best.focus.start, End: best.focus.end,
		}
		page.Hits = append(page.Hits, Hit{
			SessionID: sessionID, SessionTitle: title, SessionMatchCount: sessionMatches,
			Excerpt: sliceText(item, body, best.start, best.end, ref), MatchCount: best.count,
		})
		emitted++
	}
	return page, rows.Err()
}

func searchQuery(parameters SearchRequest, terms []string, position cursor, limit int, strictAfter bool, grouped bool) (string, []any) {
	ftsExpr := buildFTSQuery(terms, parameters.Match)
	var query strings.Builder
	var args []any
	query.WriteString("WITH RECURSIVE matches AS MATERIALIZED (\n")
	if ftsExpr != "" {
		// CROSS JOIN makes FTS5 drive rowid probes against blocks primary key.
		query.WriteString(` SELECT b.id,b.rollout_id,b.entry_id,e.sequence,e.time,
  CAST(ROUND(bm25(blocks_fts)*CASE b.scope WHEN 'dialogue' THEN 1.5 WHEN 'tool' THEN 0.7 ELSE 0.5 END*1000000) AS INTEGER) AS score
 FROM blocks_fts CROSS JOIN blocks b ON b.id=blocks_fts.rowid
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE blocks_fts MATCH ? AND EXISTS
 (SELECT 1 FROM snapshot_sessions ss WHERE ss.snapshot_id=? AND ss.rollout_id=b.rollout_id)`)
		args = append(args, ftsExpr, position.Snapshot)
	} else {
		// Fallback exact scan for single-character, emoji, or pure punctuation queries.
		query.WriteString(` SELECT b.id,b.rollout_id,b.entry_id,e.sequence,e.time,
  CASE b.scope WHEN 'dialogue' THEN -1500000 WHEN 'tool' THEN -700000 ELSE -500000 END AS score
 FROM (SELECT DISTINCT rollout_id FROM snapshot_sessions WHERE snapshot_id=?) sr
 CROSS JOIN blocks b ON b.rollout_id=sr.rollout_id
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE 1=1`)
		args = append(args, position.Snapshot)
	}
	query.WriteString(" AND b.is_self=0")
	if parameters.Scope != "" && parameters.Scope != "all" {
		query.WriteString(" AND b.scope=?")
		args = append(args, parameters.Scope)
	}
	filterValues := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		query.WriteString(" AND " + column + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(values)), ",") + ")")
		for _, value := range values {
			args = append(args, value)
		}
	}
	filterValues("b.role", parameters.Roles)
	filterValues("b.kind", parameters.Kinds)
	filterValues("b.tool_name", parameters.ToolNames)
	if len(parameters.Kinds) == 0 {
		query.WriteString(" AND b.kind<>'summary'")
	}
	if parameters.After != nil {
		query.WriteString(" AND e.time>=?")
		args = append(args, parameters.After.UnixNano())
	}
	if parameters.Before != nil {
		query.WriteString(" AND e.time<?")
		args = append(args, parameters.Before.UnixNano())
	}
	if !grouped && position.Block != 0 && parameters.Order != "relevance" {
		cmp, idCmp := "<", "<="
		if parameters.Order == "oldest" {
			cmp, idCmp = ">", ">="
		}
		if strictAfter {
			idCmp = cmp
		}
		query.WriteString(" AND (e.time" + cmp + "? OR (e.time=? AND b.id" + idCmp + "?))")
		args = append(args, position.Time, position.Time, position.Block)
	}
	query.WriteString(searchPaths)
	args = append(args, position.Snapshot)

	if grouped {
		innerOrder := "score ASC,time DESC,id DESC"
		outerOrder := "r.session_best_score ASC,r.session_max_time DESC,r.session_id ASC,r.session_rank ASC"
		switch parameters.Order {
		case "newest":
			innerOrder = "time DESC,id DESC"
			outerOrder = "r.session_max_time DESC,r.session_id ASC,r.session_rank ASC"
		case "oldest":
			innerOrder = "time ASC,id ASC"
			outerOrder = "r.session_min_time ASC,r.session_id ASC,r.session_rank ASC"
		}
		query.WriteString(`, ranked AS (
 SELECT id,time,session_id,score,
  ROW_NUMBER() OVER (PARTITION BY session_id ORDER BY ` + innerOrder + `) AS session_rank,
  COUNT(*) OVER (PARTITION BY session_id) AS session_matches,
  MIN(score) OVER (PARTITION BY session_id) AS session_best_score,
  MAX(time) OVER (PARTITION BY session_id) AS session_max_time,
  MIN(time) OVER (PARTITION BY session_id) AS session_min_time
 FROM visible
)
SELECT ` + textColumns + `,r.score,r.session_matches,ss.session_id,ss.head_id,coalesce(ss.data -> '$.title','""')
 FROM ranked r CROSS JOIN blocks b ON b.id=r.id
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 JOIN snapshot_sessions ss ON ss.snapshot_id=? AND ss.session_id=r.session_id`)
		args = append(args, position.Snapshot)
		if ftsExpr != "" && ftsQueryIsExact(terms, parameters.Match, parameters.CaseSensitive) {
			query.WriteString(" WHERE r.session_rank<=?")
			args = append(args, parameters.MaxPerSession)
		}
		query.WriteString(" ORDER BY " + outerOrder)
		return query.String(), args
	}

	var orderClause string
	switch parameters.Order {
	case "oldest":
		orderClause = "time ASC,id ASC"
	case "newest":
		orderClause = "time DESC,id DESC"
	default:
		orderClause = "score ASC,time DESC,id DESC"
	}
	query.WriteString(", page_blocks AS (\n SELECT id,time,score,session_id FROM visible")
	if position.Block != 0 && parameters.Order == "relevance" {
		idCmp := "<="
		if strictAfter {
			idCmp = "<"
		}
		query.WriteString(" WHERE (score>? OR (score=? AND (time<? OR (time=? AND id" + idCmp + "?))))")
		args = append(args, position.Score, position.Score, position.Time, position.Time, position.Block)
	}
	query.WriteString(" ORDER BY " + orderClause + " LIMIT ?)\n")
	args = append(args, limit)
	query.WriteString("SELECT " + textColumns + `,p.score,ss.session_id,ss.head_id,coalesce(ss.data -> '$.title','""')
 FROM page_blocks p CROSS JOIN blocks b ON b.id=p.id
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 JOIN snapshot_sessions ss ON ss.snapshot_id=? AND ss.session_id=p.session_id
 ORDER BY p.` + strings.ReplaceAll(orderClause, ",", ",p."))
	args = append(args, position.Snapshot)
	return query.String(), args
}

type span struct{ start, end int }
type passage struct {
	span
	focus span
	count int
}

func passages(body []rune, matched string, terms []string, width int) []passage {
	var found []span
	for _, term := range terms {
		length := utf8.RuneCountInString(term)
		width = max(width, length)
		for byteAt, charAt := 0, 0; byteAt < len(matched); {
			n := strings.Index(matched[byteAt:], term)
			if n < 0 {
				break
			}
			start := charAt + utf8.RuneCountInString(matched[byteAt:byteAt+n])
			found = append(found, span{start, start + length})
			_, size := utf8.DecodeRuneInString(matched[byteAt+n:])
			byteAt, charAt = byteAt+n+size, start+1
		}
	}
	sort.Slice(found, func(i, j int) bool {
		if found[i].start == found[j].start {
			return found[i].end < found[j].end
		}
		return found[i].start < found[j].start
	})
	found = slices.Compact(found)
	var windows []passage
	previousEnd := 0
	for i := 0; i < len(found); {
		focus := found[i]
		start, _ := centered(len(body), focus, width)
		// Adjacent hits share a passage, but dense matches never grow a
		// passage to the size of an entire log. Every occurrence is pageable.
		start = max(start, min(previousEnd, focus.start))
		end := min(len(body), start+width)
		for j := start; j < focus.start && j < start+width/4; j++ {
			if body[j] == '\n' {
				start = j + 1
				break
			}
		}
		last := i
		for i < len(found) && found[i].end <= end {
			i++
		}
		windows = append(windows, passage{span: span{start, end}, focus: focus, count: i - last})
		previousEnd = end
	}
	return windows
}

func centered(total int, focus span, width int) (int, int) {
	width = max(width, focus.end-focus.start)
	start := max(0, focus.start-(width-(focus.end-focus.start))/2)
	end := min(total, start+width)
	return max(0, min(start, end-width)), end
}
