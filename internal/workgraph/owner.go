package workgraph

import (
	"context"
	"slices"
	"strconv"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

type WorkPage struct {
	SourceVersion string              `json:"source_version,omitempty"`
	Nodes         []domain.WorkNode   `json:"nodes"`
	Sources       []domain.WorkSource `json:"sources"`
	Revision      int64               `json:"revision"`
	NextCursor    string              `json:"next_cursor,omitempty"`
	AffectedIDs   []string            `json:"affected_ids,omitempty"`
	Statuses      map[string]string   `json:"statuses,omitempty"`
}

type View struct {
	Query          domain.WorkQuery
	Anchor, Cursor string
	Watch          []string
	Map            bool
}

func (s *Service) Owner(ctx context.Context, bot string, v View) (WorkPage, error) {
	out := WorkPage{SourceVersion: strconv.FormatUint(s.sources.Version(), 10), Nodes: []domain.WorkNode{}, Sources: []domain.WorkSource{}}
	a, err := permission(ctx, s.store, bot, "")
	if err != nil {
		return out, err
	}
	if v.Query.Limit < 0 || v.Query.Limit > 500 || len(v.Watch) > 150 {
		return out, domain.Invalid("Work page is too large")
	}
	if v.Map && v.Anchor != "" {
		return out, domain.Invalid("Open related work with the full view")
	}
	v.Query.Compact = v.Map
	cursor := v.Cursor
	v.Cursor = ""
	scope := digest([]any{bot, v.Query, v.Anchor})
	page, err := s.decodePage(scope, cursor)
	if err != nil {
		return out, err
	}
	head, err := s.Head(ctx, bot)
	if err != nil {
		return out, err
	}
	out.Revision = head
	if cursor != "" {
		out.Revision = page.Revision
	}
	q := v.Query
	q.Offset = page.Offset
	if v.Map {
		q.Offset = 0
		q.BeforeRevision = page.BeforeRevision
	}
	if q.Since > out.Revision {
		return out, domain.Conflict("Work graph revision is not available")
	}
	// Pagination is tied to the first page's revision, even across new writes.
	if head > out.Revision {
		q.At = out.Revision
	}
	if len(v.Watch) > 0 {
		watched, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{IDs: v.Watch, Limit: len(v.Watch), Compact: true})
		if err != nil {
			return out, err
		}
		for _, n := range watched {
			if err := a.authorize(n.SessionID, n.Dependencies); err != nil {
				return out, err
			}
		}
		s.addStatus(ctx, watched)
		out.Statuses = map[string]string{}
		for _, n := range watched {
			out.Statuses[n.ID] = n.Status
		}
	}
	if q.Since > 0 && head == q.Since {
		return out, nil
	}
	if q.Since > 0 {
		q.Filter = "changes"
	}
	limit := q.Limit
	if limit == 0 {
		limit = 150
	}
	q.Limit = limit + 1
	if v.Anchor != "" {
		q.Ref = v.Anchor
		q.Filter = ""
		if strings.HasPrefix(v.Anchor, "w_") {
			focus, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{WorkID: v.Anchor, At: q.At, Limit: 1})
			if err != nil {
				return out, err
			}
			if len(focus) == 0 {
				return out, unavailable()
			}
			if page.Offset == 0 {
				out.Nodes = append(out.Nodes, focus[0])
			}
			// A focused view pages all four kinds of direct neighbor in
			// parallel. Membership is never inserted into evidence refs.
			for _, neighbors := range []domain.WorkQuery{
				{IDs: focus[0].Refs}, {IDs: focus[0].Includes}, {MemberOf: v.Anchor},
			} {
				if len(neighbors.IDs) == 0 && neighbors.MemberOf == "" {
					continue
				}
				neighbors.At, neighbors.Limit, neighbors.Offset = q.At, q.Limit, q.Offset
				if err := s.ownerRows(ctx, bot, neighbors, &out, scope); err != nil {
					return out, err
				}
			}
		}
	}
	if err := s.ownerRows(ctx, bot, q, &out, scope); err != nil {
		return out, err
	}
	if v.Anchor != "" {
		seen := make(map[string]bool, len(out.Nodes))
		out.Nodes = slices.DeleteFunc(out.Nodes, func(n domain.WorkNode) bool {
			duplicate := seen[n.ID]
			seen[n.ID] = true
			return duplicate
		})
	}
	if q.Filter != "trash" && !v.Map {
		if err := s.evidence(ctx, bot, v, &out, page.Offset, limit); err != nil {
			return out, err
		}
	}
	// A session deletion takes effect before physical reclamation. Only inspect
	// the dependencies of the current window, never enumerate the whole Bot.
	for i := range out.Nodes {
		n := &out.Nodes[i]
		if n.SessionID != "" {
			if err := a.authorize(n.SessionID, n.Dependencies); err != nil {
				return out, err
			}
		}
	}
	for _, e := range out.Sources {
		if err := a.authorize(e.SessionID, e.Dependencies); err != nil {
			return out, err
		}
	}
	s.addStatus(ctx, out.Nodes)
	if v.Map {
		for i := range out.Nodes {
			out.Nodes[i].InputID = ""
		}
	}
	return out, nil
}

func (s *Service) ownerRows(ctx context.Context, bot string, q domain.WorkQuery, out *WorkPage, scope string) error {
	rows, err := s.store.WorkNodes(ctx, bot, q)
	if err != nil {
		return err
	}
	if len(rows) == q.Limit {
		rows = rows[:q.Limit-1]
		next := pageToken{Offset: q.Offset + len(rows), Revision: out.Revision}
		if q.Compact {
			next.BeforeRevision = rows[len(rows)-1].Revision
		}
		out.NextCursor = s.pageCursor(scope, next)
	}
	if len(out.Nodes) == 0 {
		out.Nodes = rows
	} else {
		out.Nodes = append(out.Nodes, rows...)
	}
	return nil
}

func (s *Service) evidence(ctx context.Context, bot string, v View, out *WorkPage, offset, limit int) error {
	q := v.Query
	seen := map[string]bool{}
	bySource := map[string]string{}
	var ids, refs []string
	for _, n := range out.Nodes {
		if n.DeletedAt != nil {
			continue
		}
		ids = append(ids, n.ID)
		for _, id := range n.Refs {
			if !strings.HasPrefix(id, "w_") {
				refs = append(refs, id)
			}
		}
	}
	if v.Anchor != "" && !strings.HasPrefix(v.Anchor, "w_") {
		refs = append(refs, v.Anchor)
	}
	// A lookup from a message can match the creation event, an explicitly
	// cited report or an applied input. Do not infer from adjacent messages.
	reverse := q.EntryID != "" || q.ExecutionID != "" || q.InputID != ""
	add := func(sources []domain.WorkSource) {
		for _, e := range sources {
			if seen[e.ID] {
				continue
			}
			seen[e.ID] = true
			if e.WorkID != "" && e.EntryID != "" && e.Kind == "entry" {
				bySource[e.WorkID] = e.EntryID
			}
			out.Sources = append(out.Sources, e)
		}
	}
	if reverse || q.SessionID != "" && q.Search == "" && q.Since == 0 && v.Anchor == "" {
		sources, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{SessionID: q.SessionID, EntryID: q.EntryID, InputID: q.InputID, ExecutionID: q.ExecutionID, Offset: offset, Limit: limit})
		if err != nil {
			return err
		}
		add(sources)
		if reverse && len(sources) > 0 {
			var targets, workIDs []string
			for _, e := range sources {
				targets = append(targets, e.ID)
				if e.WorkID != "" {
					workIDs = append(workIDs, e.WorkID)
				}
				workIDs = append(workIDs, e.Refs...)
			}
			for _, filter := range []domain.WorkQuery{{Targets: targets}, {IDs: unique(workIDs)}} {
				if len(filter.Targets) == 0 && len(filter.IDs) == 0 {
					continue
				}
				filter.Limit = limit
				extra, err := s.store.WorkNodes(ctx, bot, filter)
				if err != nil {
					return err
				}
				for _, n := range extra {
					if !slices.Contains(ids, n.ID) {
						out.Nodes = append(out.Nodes, n)
						ids = append(ids, n.ID)
					}
				}
			}
		}
	}
	if len(ids) > 0 {
		related, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{WorkIDs: ids, Targets: ids, Limit: limit * 2})
		if err != nil {
			return err
		}
		add(related)
	}
	if len(refs) > 0 {
		cited, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{IDs: unique(refs), Limit: limit * 2})
		if err != nil {
			return err
		}
		add(cited)
	}
	for i := range out.Nodes {
		n := &out.Nodes[i]
		if n.EntryID == "" {
			n.EntryID = bySource[n.ID]
		}
	}
	return nil
}

// Runtime status is not a property of a Work. Match the actual applied
// delegation to the current child Run, not just the reused child ID.
func (s *Service) addStatus(ctx context.Context, rows []domain.WorkNode) {
	if s.history == nil {
		return
	}
	var children []string
	for _, n := range rows {
		if n.ChildSessionID != "" && n.InputID != "" && n.DeletedAt == nil {
			children = append(children, n.ChildSessionID)
		}
	}
	if len(children) == 0 {
		return
	}
	children = unique(children)
	states := map[string]core.SessionMetadata{}
	if reader, ok := s.history.(core.SessionMetadataReader); ok {
		states, _ = reader.ReadSessionMetadata(ctx, children)
	} else {
		for _, id := range children {
			st, err := s.history.LoadState(ctx, id)
			if err == nil {
				states[id] = core.SessionMetadata{RolloutID: st.RolloutID, LastRun: st.LastRun}
			}
		}
	}
	for i := range rows {
		n := &rows[i]
		state := states[n.ChildSessionID]
		run := state.LastRun
		if run == nil || state.Err != nil || run.Status != "started" && run.Status != "failed" {
			continue
		}
		input, err := s.history.LookupInput(ctx, n.ChildSessionID, n.InputID)
		if err != nil || input.State != core.InputApplied {
			continue
		}
		record, err := s.history.Get(ctx, state.RolloutID, input.EntryID)
		if err != nil || record.Entry.RunID != run.ID {
			continue
		}
		n.Status = "running"
		if run.Status == "failed" {
			n.Status = "failed"
		}
	}
}
