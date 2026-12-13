package recall

import (
	"cmp"
	"context"
	"database/sql"
	"reflect"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
)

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
	var captured capturedSearch
	position := cursor{Version: 1, Kind: "search"}
	if request.Cursor == "" {
		captured, err = s.prepareSearchScope(ctx, db, agentID, scope{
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
			if err == nil {
				captured, err = loadSearchSnapshotScope(ctx, db, position.Snapshot)
			}
		}
	}
	if err != nil || len(captured.byRollout) == 0 {
		return page, err
	}
	visible, ftsExact, err := collectVisibleCandidates(ctx, db, parameters, terms, position, captured)
	if err != nil || len(visible) == 0 {
		return page, err
	}
	if parameters.GroupBy == "session" {
		return s.searchGroupedCandidates(ctx, db, agentID, parameters, terms, position, captured, visible, ftsExact, limit)
	}
	return s.searchFlatCandidates(ctx, db, agentID, parameters, terms, position, captured, visible, ftsExact, limit)
}

type searchCandidate struct {
	id        int64
	time      int64
	score     int64
	sessionID string
}

type postForkCandidate struct {
	id        int64
	rolloutID string
	entryID   string
	writerID  string
	sequence  int64
	time      int64
	score     int64
}

func compareCandidates(a, b searchCandidate, order string) int {
	switch order {
	case "oldest":
		if c := cmp.Compare(a.time, b.time); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	case "newest":
		if c := cmp.Compare(b.time, a.time); c != 0 {
			return c
		}
		return cmp.Compare(b.id, a.id)
	default:
		if c := cmp.Compare(a.score, b.score); c != 0 {
			return c
		}
		if c := cmp.Compare(b.time, a.time); c != 0 {
			return c
		}
		return cmp.Compare(b.id, a.id)
	}
}

func candidateAtOrAfterCursor(c searchCandidate, pos cursor, order string) bool {
	if pos.Block == 0 {
		return true
	}
	switch order {
	case "oldest":
		return c.time > pos.Time || (c.time == pos.Time && c.id >= pos.Block)
	case "newest":
		return c.time < pos.Time || (c.time == pos.Time && c.id <= pos.Block)
	default:
		return c.score > pos.Score || (c.score == pos.Score && (c.time < pos.Time || (c.time == pos.Time && c.id <= pos.Block)))
	}
}

// searchCandidateQuery builds a flat SQL query with zero CTEs and zero
// ephemeral B-trees: FTS5 drives rowid probes directly against blocks,
// entries, and rollout_meta. Visibility, sorting, and grouping run in memory.
func searchCandidateQuery(parameters SearchRequest, terms []string, position cursor, rolloutFilter []string) (string, []any, bool) {
	ftsExpr := buildFTSQuery(terms, parameters.Match)
	matchExpr := scopedFTSQuery(ftsExpr, parameters.Scope)
	ftsExact := ftsExpr != "" && ftsQueryIsExact(terms, parameters.Match, parameters.CaseSensitive)
	var query strings.Builder
	var args []any
	if matchExpr != "" {
		// CROSS JOIN makes FTS5 drive rowid probes against blocks primary key.
		query.WriteString(`SELECT b.id,b.rollout_id,b.entry_id,e.writer_id,e.sequence,e.time,rm.rollout_id IS NOT NULL,rm.min_fork_seq,
 CAST(ROUND(bm25(blocks_fts)*CASE b.scope WHEN 'dialogue' THEN 1.5 WHEN 'tool' THEN 0.7 ELSE 0.5 END*1000000) AS INTEGER) AS score
FROM blocks_fts CROSS JOIN blocks b ON b.id=blocks_fts.rowid
CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
LEFT JOIN rollout_meta rm ON rm.rollout_id=b.rollout_id
WHERE blocks_fts MATCH ?`)
		args = append(args, matchExpr)
		if len(rolloutFilter) == 1 {
			query.WriteString(" AND b.rollout_id=?")
			args = append(args, rolloutFilter[0])
		} else if len(rolloutFilter) > 1 && len(rolloutFilter) <= 32 {
			query.WriteString(" AND b.rollout_id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(rolloutFilter)), ",") + ")")
			for _, r := range rolloutFilter {
				args = append(args, r)
			}
		}
	} else {
		// Fallback exact scan for single-character, emoji, or pure punctuation queries.
		query.WriteString(`SELECT b.id,b.rollout_id,b.entry_id,e.writer_id,e.sequence,e.time,rm.rollout_id IS NOT NULL,rm.min_fork_seq,
 CASE b.scope WHEN 'dialogue' THEN -1500000 WHEN 'tool' THEN -700000 ELSE -500000 END AS score
FROM blocks b
CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
LEFT JOIN rollout_meta rm ON rm.rollout_id=b.rollout_id
WHERE b.rollout_id IN (` + strings.TrimSuffix(strings.Repeat("?,", len(rolloutFilter)), ",") + `)`)
		for _, r := range rolloutFilter {
			args = append(args, r)
		}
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
	if parameters.GroupBy == "" && position.Block != 0 && parameters.Order != "relevance" {
		cmpOp, idCmp := "<", "<="
		if parameters.Order == "oldest" {
			cmpOp, idCmp = ">", ">="
		}
		query.WriteString(" AND (e.time" + cmpOp + "? OR (e.time=? AND b.id" + idCmp + "?))")
		args = append(args, position.Time, position.Time, position.Block)
	}
	return query.String(), args, ftsExact
}

func collectVisibleCandidates(ctx context.Context, db *sql.DB, parameters SearchRequest, terms []string, position cursor, captured capturedSearch) ([]searchCandidate, bool, error) {
	ftsExpr := buildFTSQuery(terms, parameters.Match)
	var rolloutChunks [][]string
	if ftsExpr != "" {
		if len(captured.byRollout) <= 32 {
			rids := make([]string, 0, len(captured.byRollout))
			for rid := range captured.byRollout {
				rids = append(rids, rid)
			}
			rolloutChunks = [][]string{rids}
		} else {
			// Skip large IN lists and filter in O(1) via captured.byRollout in Go.
			rolloutChunks = [][]string{nil}
		}
	} else {
		allRollouts := make([]string, 0, len(captured.byRollout))
		for rid := range captured.byRollout {
			allRollouts = append(allRollouts, rid)
		}
		const maxChunk = 200
		for i := 0; i < len(allRollouts); i += maxChunk {
			rolloutChunks = append(rolloutChunks, allRollouts[i:min(i+maxChunk, len(allRollouts))])
		}
	}

	var visible []searchCandidate
	var postFork []postForkCandidate
	var ftsExact bool
	for _, chunk := range rolloutChunks {
		query, args, exact := searchCandidateQuery(parameters, terms, position, chunk)
		ftsExact = exact
		rows, err := db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, false, err
		}
		for rows.Next() {
			var id, seq, at, score int64
			var rolloutID, entryID, writerID string
			var hasMeta bool
			var minFork sql.NullInt64
			if err = rows.Scan(&id, &rolloutID, &entryID, &writerID, &seq, &at, &hasMeta, &minFork, &score); err != nil {
				rows.Close()
				return nil, false, err
			}
			sessions := captured.byRollout[rolloutID]
			if len(sessions) == 0 {
				continue
			}
			if hasMeta && (!minFork.Valid || seq <= minFork.Int64) {
				var chosen string
				for _, ss := range sessions {
					if ss.headSeq != 0 && seq > ss.headSeq {
						continue
					}
					if ss.id == writerID {
						chosen = ss.id
						break
					}
					if chosen == "" || ss.id < chosen {
						chosen = ss.id
					}
				}
				if chosen != "" {
					visible = append(visible, searchCandidate{id: id, time: at, score: score, sessionID: chosen})
				}
				continue
			}
			postFork = append(postFork, postForkCandidate{
				id: id, rolloutID: rolloutID, entryID: entryID, writerID: writerID,
				sequence: seq, time: at, score: score,
			})
		}
		rowErr := rows.Err()
		rows.Close()
		if rowErr != nil {
			return nil, false, rowErr
		}
	}

	if len(postFork) > 0 {
		resolved, err := resolveBranchedCandidates(ctx, db, captured.byRollout, postFork)
		if err != nil {
			return nil, false, err
		}
		visible = append(visible, resolved...)
	}
	return visible, ftsExact, nil
}

func resolveBranchedCandidates(ctx context.Context, db *sql.DB, byRollout map[string][]scopeSession, candidates []postForkCandidate) ([]searchCandidate, error) {
	type rolloutWork struct {
		minSeq     int64
		wantWriter map[string]string
		bestSess   map[string]string
		items      []postForkCandidate
	}
	byR := make(map[string]*rolloutWork, 4)
	for _, c := range candidates {
		w := byR[c.rolloutID]
		if w == nil {
			w = &rolloutWork{
				minSeq:     c.sequence,
				wantWriter: map[string]string{},
				bestSess:   map[string]string{},
			}
			byR[c.rolloutID] = w
		}
		if c.sequence < w.minSeq {
			w.minSeq = c.sequence
		}
		w.wantWriter[c.entryID] = c.writerID
		w.items = append(w.items, c)
	}
	out := make([]searchCandidate, 0, len(candidates))
	for rolloutID, w := range byR {
		var filterSQL string
		var wantArgs []any
		if len(w.wantWriter) <= 200 {
			filterSQL = " WHERE id IN (" + strings.TrimSuffix(strings.Repeat("?,", len(w.wantWriter)), ",") + ")"
			wantArgs = make([]any, 0, len(w.wantWriter))
			for eid := range w.wantWriter {
				wantArgs = append(wantArgs, eid)
			}
		}
		walkSQL := `WITH RECURSIVE chain(id,parent_id,sequence) AS (
 SELECT id,parent_id,sequence FROM entries WHERE rollout_id=? AND id=?
 UNION ALL
 SELECT e.id,e.parent_id,e.sequence FROM chain c
 JOIN entries e ON e.rollout_id=? AND e.id=c.parent_id WHERE c.sequence>?
) SELECT id FROM chain` + filterSQL
		for _, ss := range byRollout[rolloutID] {
			if ss.head == "" || (ss.headSeq != 0 && ss.headSeq < w.minSeq) {
				continue
			}
			args := make([]any, 0, 4+len(wantArgs))
			args = append(args, rolloutID, ss.head, rolloutID, w.minSeq)
			args = append(args, wantArgs...)
			rows, err := db.QueryContext(ctx, walkSQL, args...)
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var eid string
				if err = rows.Scan(&eid); err != nil {
					rows.Close()
					return nil, err
				}
				writer, wanted := w.wantWriter[eid]
				if !wanted {
					continue
				}
				prev := w.bestSess[eid]
				if prev == writer && writer != "" {
					continue
				}
				if ss.id == writer || prev == "" || ss.id < prev {
					w.bestSess[eid] = ss.id
				}
			}
			rowErr := rows.Err()
			rows.Close()
			if rowErr != nil {
				return nil, rowErr
			}
		}
		for _, c := range w.items {
			if sid := w.bestSess[c.entryID]; sid != "" {
				out = append(out, searchCandidate{id: c.id, time: c.time, score: c.score, sessionID: sid})
			}
		}
	}
	return out, nil
}

func hydrateBlocks(ctx context.Context, db *sql.DB, ids []int64) (map[int64]indexedText, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := db.QueryContext(ctx, "SELECT "+textColumns+` FROM blocks b
 CROSS JOIN entries e ON e.rollout_id=b.rollout_id AND e.id=b.entry_id
 WHERE b.id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64]indexedText, len(ids))
	for rows.Next() {
		item, err := scanText(rows)
		if err != nil {
			return nil, err
		}
		out[item.ID] = item
	}
	return out, rows.Err()
}

func (s *Service) searchFlatCandidates(ctx context.Context, db *sql.DB, agentID string, parameters SearchRequest, terms []string, position cursor, captured capturedSearch, visible []searchCandidate, ftsExact bool, limit int) (SearchPage, error) {
	page := SearchPage{Hits: []Hit{}}
	if position.Block != 0 {
		n := 0
		for _, c := range visible {
			if candidateAtOrAfterCursor(c, position, parameters.Order) {
				visible[n] = c
				n++
			}
		}
		visible = visible[:n]
	}
	if len(visible) == 0 {
		return page, nil
	}
	slices.SortFunc(visible, func(a, b searchCandidate) int {
		return compareCandidates(a, b, parameters.Order)
	})

	batchSize := min(max(limit*2, 32), 256)
	if ftsExact {
		batchSize = min(max(limit+1, 16), 256)
	}
	ids := make([]int64, 0, batchSize)
	for offset := 0; offset < len(visible); offset += batchSize {
		end := min(offset+batchSize, len(visible))
		ids = ids[:0]
		for i := offset; i < end; i++ {
			ids = append(ids, visible[i].id)
		}
		loaded, err := hydrateBlocks(ctx, db, ids)
		if err != nil {
			return page, err
		}
		for i := offset; i < end; i++ {
			cand := visible[i]
			item, ok := loaded[cand.id]
			if !ok {
				continue
			}
			matched, ok := matchesTerms(item.Body, terms, parameters.Match, parameters.CaseSensitive)
			if !ok {
				continue
			}
			ss := captured.byID[cand.sessionID]
			body := []rune(item.Body)
			for _, window := range passages(body, matched, terms, parameters.ContextChars) {
				if item.ID == position.Block && window.start < position.Offset {
					continue
				}
				if len(page.Hits) == limit {
					snapshotID := position.Snapshot
					if snapshotID == "" {
						var snapErr error
						snapshotID, snapErr = s.persistSearchSnapshot(ctx, db, agentID, parameters, captured)
						if snapErr != nil {
							return page, snapErr
						}
					}
					page.NextCursor = encode(cursor{
						Version: 1, Kind: "search", Snapshot: snapshotID,
						Score: cand.score, Time: item.Time, Block: item.ID, Offset: window.start,
					})
					return page, nil
				}
				ref := reference{
					Version: 1, SessionID: ss.id, RolloutID: item.RolloutID, HeadID: ss.head,
					EntryID: item.EntryID, Part: item.Part, Start: window.focus.start, End: window.focus.end,
				}
				page.Hits = append(page.Hits, Hit{
					SessionID: ss.id, SessionTitle: ss.title,
					Excerpt: sliceText(item, body, window.start, window.end, ref), MatchCount: window.count,
				})
			}
		}
	}
	return page, nil
}

func (s *Service) searchGroupedCandidates(ctx context.Context, db *sql.DB, agentID string, parameters SearchRequest, terms []string, position cursor, captured capturedSearch, visible []searchCandidate, ftsExact bool, limit int) (SearchPage, error) {
	page := SearchPage{Hits: []Hit{}}
	type sessionGroup struct {
		sessionID string
		items     []searchCandidate
		bestScore int64
		maxTime   int64
		minTime   int64
	}
	bySession := make(map[string]*sessionGroup, 32)
	for _, c := range visible {
		g := bySession[c.sessionID]
		if g == nil {
			g = &sessionGroup{sessionID: c.sessionID, bestScore: c.score, maxTime: c.time, minTime: c.time}
			bySession[c.sessionID] = g
		} else {
			if c.score < g.bestScore {
				g.bestScore = c.score
			}
			if c.time > g.maxTime {
				g.maxTime = c.time
			}
			if c.time < g.minTime {
				g.minTime = c.time
			}
		}
		g.items = append(g.items, c)
	}
	groups := make([]*sessionGroup, 0, len(bySession))
	for _, g := range bySession {
		groups = append(groups, g)
	}
	slices.SortFunc(groups, func(a, b *sessionGroup) int {
		switch parameters.Order {
		case "newest":
			if c := cmp.Compare(b.maxTime, a.maxTime); c != 0 {
				return c
			}
			return cmp.Compare(a.sessionID, b.sessionID)
		case "oldest":
			if c := cmp.Compare(a.minTime, b.minTime); c != 0 {
				return c
			}
			return cmp.Compare(a.sessionID, b.sessionID)
		default:
			if c := cmp.Compare(a.bestScore, b.bestScore); c != 0 {
				return c
			}
			if c := cmp.Compare(b.maxTime, a.maxTime); c != 0 {
				return c
			}
			return cmp.Compare(a.sessionID, b.sessionID)
		}
	})

	type queuedCandidate struct {
		cand           searchCandidate
		sessionMatches int
	}
	queue := make([]queuedCandidate, 0, min(len(visible), len(groups)*parameters.MaxPerSession))
	for _, g := range groups {
		slices.SortFunc(g.items, func(a, b searchCandidate) int {
			return compareCandidates(a, b, parameters.Order)
		})
		take := len(g.items)
		if ftsExact && take > parameters.MaxPerSession {
			take = parameters.MaxPerSession
		}
		for i := range take {
			queue = append(queue, queuedCandidate{cand: g.items[i], sessionMatches: len(g.items)})
		}
	}

	emitted := 0
	sessionCounts := make(map[string]int, len(groups))
	need := position.Offset + limit + 1
	batchSize := min(max(need*2, 32), 256)
	if ftsExact {
		batchSize = min(max(need, 16), 256)
	}
	ids := make([]int64, 0, batchSize)
	for offset := 0; offset < len(queue); offset += batchSize {
		end := min(offset+batchSize, len(queue))
		ids = ids[:0]
		for i := offset; i < end; i++ {
			if sessionCounts[queue[i].cand.sessionID] >= parameters.MaxPerSession {
				continue
			}
			ids = append(ids, queue[i].cand.id)
		}
		if len(ids) == 0 {
			continue
		}
		loaded, err := hydrateBlocks(ctx, db, ids)
		if err != nil {
			return page, err
		}
		for i := offset; i < end; i++ {
			qc := queue[i]
			if sessionCounts[qc.cand.sessionID] >= parameters.MaxPerSession {
				continue
			}
			item, ok := loaded[qc.cand.id]
			if !ok {
				continue
			}
			matched, ok := matchesTerms(item.Body, terms, parameters.Match, parameters.CaseSensitive)
			if !ok {
				continue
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
			sessionCounts[qc.cand.sessionID]++
			if emitted < position.Offset {
				emitted++
				continue
			}
			if len(page.Hits) == limit {
				snapshotID := position.Snapshot
				if snapshotID == "" {
					var snapErr error
					snapshotID, snapErr = s.persistSearchSnapshot(ctx, db, agentID, parameters, captured)
					if snapErr != nil {
						return page, snapErr
					}
				}
				page.NextCursor = encode(cursor{
					Version: 1, Kind: "search", Snapshot: snapshotID, Offset: position.Offset + limit,
				})
				return page, nil
			}
			ss := captured.byID[qc.cand.sessionID]
			ref := reference{
				Version: 1, SessionID: ss.id, RolloutID: item.RolloutID, HeadID: ss.head,
				EntryID: item.EntryID, Part: item.Part, Start: best.focus.start, End: best.focus.end,
			}
			page.Hits = append(page.Hits, Hit{
				SessionID: ss.id, SessionTitle: ss.title, SessionMatchCount: qc.sessionMatches,
				Excerpt: sliceText(item, body, best.start, best.end, ref), MatchCount: best.count,
			})
			emitted++
		}
	}
	return page, nil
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
