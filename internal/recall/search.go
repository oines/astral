package recall

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
)

// Restrict the ancestry walk to rollouts with exact candidate blocks. Keep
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
 SELECT m.id,m.time,coalesce(min(CASE WHEN p.session_id=e.writer_id THEN p.session_id END),min(p.session_id)) AS session_id
 FROM paths p JOIN matches m ON m.rollout_id=p.rollout_id AND m.entry_id=p.entry_id
 JOIN entries e ON e.rollout_id=p.rollout_id AND e.id=p.entry_id
 GROUP BY m.id
), page_blocks AS (
 SELECT id,time,session_id FROM visible`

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
		request.Order = "newest"
	}
	if request.Order != "newest" && request.Order != "oldest" {
		return request, nil, domain.Invalid("order must be newest or oldest")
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
		if !slices.Contains([]string{"user", "assistant", "tool"}, role) {
			return request, nil, domain.Invalid("roles must contain user, assistant or tool")
		}
	}
	for _, kind := range request.Kinds {
		if !slices.Contains([]string{"message", "observation", "tool_call", "tool_result", "attachment", "summary"}, kind) {
			return request, nil, domain.Invalid("unsupported history content kind")
		}
	}
	if len(request.SessionIDs) > 200 {
		return request, nil, domain.Invalid("session_ids supports at most 200 explicit Sessions; omit it to search all")
	}
	for _, values := range []*[]string{&request.SessionIDs, &request.Kinds, &request.Roles} {
		if len(*values) == 0 {
			*values = nil
			continue
		}
		*values = slices.Clone(*values)
		slices.Sort(*values)
		*values = slices.Compact(*values)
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
		position.Snapshot, err = s.snapshot(ctx, db, agentID, "search", parameters, scope{ids: parameters.SessionIDs, source: parameters.Source, conversationID: parameters.ConversationID, archived: parameters.Archived})
	} else {
		position, err = s.resume(ctx, db, agentID, "search", request.Cursor, &parameters)
		if err == nil {
			var supplied SearchRequest
			supplied = request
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
	query, args := searchQuery(parameters, terms, position, limit)
	rows, err := db.QueryContext(ctx, query, args...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		var item indexedText
		var folded, sessionID, headID, title string
		var titleJSON []byte
		if err = rows.Scan(&item.ID, &item.RolloutID, &item.EntryID, &item.WriterID, &item.Sequence, &item.Time, &item.Part, &item.Kind, &item.Role, &item.ToolName, &item.Body, &folded, &sessionID, &headID, &titleJSON); err != nil {
			return page, err
		}
		if err = json.Unmarshal(titleJSON, &title); err != nil {
			return page, err
		}
		body := []rune(item.Body)
		matched := folded
		if parameters.CaseSensitive {
			matched = item.Body
		}
		for _, window := range passages(body, matched, terms, parameters.ContextChars) {
			if item.ID == position.Block && window.start < position.Offset {
				continue
			}
			if len(page.Hits) == limit {
				page.NextCursor = encode(cursor{Version: 1, Kind: "search", Snapshot: position.Snapshot, Time: item.Time, Block: item.ID, Offset: window.start})
				return page, nil
			}
			ref := reference{Version: 1, SessionID: sessionID, RolloutID: item.RolloutID, HeadID: headID, EntryID: item.EntryID, Part: item.Part, Start: window.focus.start, End: window.focus.end}
			page.Hits = append(page.Hits, Hit{SessionID: sessionID, SessionTitle: title,
				Excerpt: sliceText(item, body, window.start, window.end, ref), MatchCount: window.count})
		}
	}
	return page, rows.Err()
}

func searchQuery(parameters SearchRequest, terms []string, position cursor, limit int) (string, []any) {
	join := " AND "
	if parameters.Match == "any" {
		join = " OR "
	}
	var trigrams []string
	for _, term := range terms {
		if utf8.RuneCountInString(term) >= 3 {
			trigrams = append(trigrams, `"`+strings.ReplaceAll(fold(term), `"`, `""`)+`"`)
		}
	}
	query := `WITH RECURSIVE matches AS MATERIALIZED (
 SELECT b.id,b.rollout_id,b.entry_id,e.sequence,e.time FROM `
	var args []any
	if len(trigrams) > 0 && (parameters.Match != "any" || len(trigrams) == len(terms)) {
		// CROSS JOIN makes FTS the outer loop and each rowid a blocks lookup.
		query += `blocks_fts CROSS JOIN blocks b ON b.id=blocks_fts.rowid
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE blocks_fts MATCH ? AND EXISTS
 (SELECT 1 FROM snapshot_sessions ss WHERE ss.snapshot_id=? AND ss.rollout_id=b.rollout_id) AND `
		args = append(args, strings.Join(trigrams, join), position.Snapshot)
	} else {
		// Trigrams cannot represent one- or two-rune terms.
		query += `(SELECT DISTINCT rollout_id FROM snapshot_sessions WHERE snapshot_id=?) sr
 CROSS JOIN blocks b ON b.rollout_id=sr.rollout_id
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id WHERE `
		args = append(args, position.Snapshot)
	}
	column := "b.folded"
	if parameters.CaseSensitive {
		column = "b.text"
	}
	conditions := make([]string, 0, len(terms))
	for _, term := range terms {
		conditions = append(conditions, "instr("+column+",?)>0")
		args = append(args, term)
	}
	query += "(" + strings.Join(conditions, join) + ")"
	filterValues := func(column string, values []string) {
		if len(values) == 0 {
			return
		}
		query += " AND " + column + " IN (" + strings.TrimSuffix(strings.Repeat("?,", len(values)), ",") + ")"
		for _, value := range values {
			args = append(args, value)
		}
	}
	filterValues("b.role", parameters.Roles)
	filterValues("b.kind", parameters.Kinds)
	if len(parameters.Kinds) == 0 {
		query += " AND b.kind<>'summary'"
	}
	if parameters.After != nil {
		query += " AND e.time>=?"
		args = append(args, parameters.After.UnixNano())
	}
	if parameters.Before != nil {
		query += " AND e.time<?"
		args = append(args, parameters.Before.UnixNano())
	}
	order, comparison := "DESC", "<"
	if parameters.Order == "oldest" {
		order, comparison = "ASC", ">"
	}
	if position.Block != 0 {
		query += " AND (e.time" + comparison + "? OR (e.time=? AND b.id" + comparison + "=?))"
		args = append(args, position.Time, position.Time, position.Block)
	}
	// Every visible block has a match. Only the block named by the
	// cursor may contribute no passage after skipping those already read.
	query += searchPaths + " ORDER BY time " + order + ",id " + order + " LIMIT ?) " +
		"SELECT " + textColumns + `,b.folded,ss.session_id,ss.head_id,coalesce(ss.data -> '$.title','""')
 FROM page_blocks p CROSS JOIN blocks b ON b.id=p.id
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 JOIN snapshot_sessions ss ON ss.snapshot_id=? AND ss.session_id=p.session_id
 ORDER BY p.time ` + order + ",p.id " + order
	args = append(args, position.Snapshot, limit+2, position.Snapshot)
	return query, args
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
