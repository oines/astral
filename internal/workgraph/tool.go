package workgraph

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// Head avoids a database round trip at unchanged model boundaries. The
// invalidation is local to the workspace owner, the revision is durable.
func (s *Service) Head(ctx context.Context, bot string) (int64, error) {
	generation := s.commits.Version()
	s.mu.Lock()
	cached, ok := s.heads[bot]
	s.mu.Unlock()
	if ok && cached.generation == generation {
		return cached.revision, nil
	}
	rev, err := s.store.WorkHead(ctx, bot)
	if err == nil {
		s.mu.Lock()
		if len(s.heads) >= 512 {
			clear(s.heads)
		}
		s.heads[bot] = headState{generation, rev}
		s.mu.Unlock()
	}
	return rev, err
}

// pageToken binds a cursor to its original query and authorization. Only the
// owner needs the raw revision. A model read is checked against its live scope.
type pageToken struct {
	Offset   int   `json:"o"`
	Revision int64 `json:"v,omitempty"`
}

func (s *Service) pageMAC(scope string, data []byte) []byte {
	key, _ := s.store.RolloutCursorKey()
	m := hmac.New(sha256.New, key)
	m.Write([]byte("astral/work/page/v1/" + scope))
	m.Write(data)
	return m.Sum(nil)
}
func (s *Service) pageCursor(scope string, token pageToken) string {
	b, _ := json.Marshal(token)
	return base64.RawURLEncoding.EncodeToString(append(b, s.pageMAC(scope, b)...))
}
func (s *Service) decodePage(scope, cursor string) (pageToken, error) {
	var p pageToken
	if cursor == "" {
		return p, nil
	}
	b, err := base64.RawURLEncoding.DecodeString(cursor)
	if err == nil && len(b) > sha256.Size && len(b) < 160 {
		data := b[:len(b)-sha256.Size]
		if hmac.Equal(s.pageMAC(scope, data), b[len(data):]) && json.Unmarshal(data, &p) == nil && p.Offset > 0 {
			return p, nil
		}
	}
	return p, &domain.Error{Status: 410, Code: "cursor_expired", Message: "Work page has changed. Start a new query."}
}

func (s *Service) Execute(ctx context.Context, bot, session, execution string, a Args) (any, error) {
	if session == "" || execution == "" {
		return nil, unavailable()
	}
	switch a.Op {
	case "add":
		if a.Title == nil {
			return nil, domain.Invalid("A work title is required")
		}
		node := domain.WorkNode{SessionID: session, ExecutionID: execution, Title: *a.Title}
		if a.Note != nil {
			node.Note = *a.Note
		}
		if a.Refs != nil {
			node.Refs = unique(*a.Refs)
		}
		var id string
		err := s.store.Update(ctx, func(tx *persistence.Tx) error {
			var err error
			id, err = create(ctx, tx, bot, node)
			return err
		})
		if err != nil {
			return nil, err
		}
		return map[string]any{"id": id, "refs": node.Refs}, nil
	case "delete", "restore":
		page, err := s.mutate(ctx, bot, session, WorkAction{Op: a.Op, Key: execution, IDs: a.IDs})
		if err != nil {
			return nil, err
		}
		return map[string]any{"changed": page.AffectedIDs}, nil
	case "find", "get", "overview":
		return s.readTool(ctx, bot, session, a)
	}
	return nil, domain.Invalid("Unknown work operation")
}

type item struct {
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at,omitempty"`
	ID        string     `json:"id"`
	Title     string     `json:"title"`
	Note      string     `json:"note,omitempty"`
	Refs      []string   `json:"refs,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}
type evidence struct {
	CreatedAt time.Time `json:"created_at"`
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	WorkID    string    `json:"work_id,omitempty"`
}
type toolPage struct {
	Node    *item      `json:"node,omitempty"`
	Items   []item     `json:"items,omitempty"`
	Inputs  []item     `json:"inputs,omitempty"`
	Outputs []item     `json:"outputs,omitempty"`
	Sources []evidence `json:"sources,omitempty"`
	Recent  []evidence `json:"recent_evidence,omitempty"`
	Next    string     `json:"next_cursor,omitempty"`
}

func asItem(n domain.WorkNode, zone *time.Location) item {
	v := item{ID: n.ID, Title: n.Title, CreatedAt: n.CreatedAt.In(zone)}
	if n.DeletedAt != nil {
		deleted := n.DeletedAt.In(zone)
		v.DeletedAt = &deleted
	}
	if !n.UpdatedAt.Equal(n.CreatedAt) && !n.UpdatedAt.IsZero() {
		changed := n.UpdatedAt.In(zone)
		v.UpdatedAt = &changed
	}
	return v
}
func (s *Service) readTool(ctx context.Context, bot, session string, a Args) (toolPage, error) {
	var out toolPage
	if a.Limit < 0 || a.Limit > 100 {
		return out, domain.Invalid("Work page limit must be between 1 and 100")
	}
	allowed, err := s.visibleSessions(ctx, bot, session)
	if err != nil {
		return out, err
	}
	zone, err := s.zone.Location(ctx)
	if err != nil {
		return out, err
	}
	cursor := a.Cursor
	a.Cursor = ""
	scope := digest([]any{bot, session, allowed, a})
	page, err := s.decodePage(scope, cursor)
	if err != nil {
		return out, err
	}
	if a.Limit == 0 {
		a.Limit = 12
	}
	q := domain.WorkQuery{Limit: a.Limit + 1, Offset: page.Offset, Allowed: allowed}
	dst := &out.Items
	switch a.Op {
	case "find":
		if strings.TrimSpace(a.Query) == "" {
			return out, domain.Invalid("Specify a query")
		}
		q.Search = a.Query
		if a.Trash {
			q.Filter = "trash"
		}
	case "overview":
		q.Filter = "overview"
		if page.Offset == 0 {
			recent, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{Allowed: allowed, SessionID: session, Limit: 8})
			if err != nil {
				return out, err
			}
			for _, e := range recent {
				out.Recent = append(out.Recent, evidence{CreatedAt: e.CreatedAt.In(zone), ID: e.ID, Kind: e.Kind, WorkID: e.WorkID})
			}
		}
	case "get":
		if !slices.Contains([]string{"", "both", "inputs", "outputs"}, a.Direction) {
			return out, domain.Invalid("Unknown work direction")
		}
		access, err := permission(ctx, s.store, bot, session)
		if err != nil {
			return out, err
		}
		n, err := access.node(a.ID)
		if err != nil {
			return out, err
		}
		target := asItem(n, zone)
		target.Note = n.Note
		out.Node = &target
		if a.Direction != "outputs" {
			// The node is complete. Page evidence and neighbors independently of
			// the length of its author-supplied description.
			limit := min(page.Offset+a.Limit, len(n.Refs))
			if page.Offset < limit {
				refs := n.Refs[page.Offset:limit]
				visible := make(map[string]bool, len(refs))
				inputs, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{IDs: refs, Limit: a.Limit, Allowed: allowed})
				if err != nil {
					return out, err
				}
				for _, v := range inputs {
					out.Inputs = append(out.Inputs, asItem(v, zone))
					visible[v.ID] = true
				}
				sources, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{IDs: refs, Limit: a.Limit, Allowed: allowed})
				if err != nil {
					return out, err
				}
				for _, e := range sources {
					out.Sources = append(out.Sources, evidence{CreatedAt: e.CreatedAt.In(zone), ID: e.ID, Kind: e.Kind, WorkID: e.WorkID})
					visible[e.ID] = true
				}
				for _, id := range refs {
					if visible[id] {
						target.Refs = append(target.Refs, id)
					}
				}
				if limit < len(n.Refs) {
					out.Next = s.pageCursor(scope, pageToken{Offset: limit})
				}
			}
		}
		sources, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{WorkID: n.ID, Limit: a.Limit + 1, Offset: page.Offset, Allowed: allowed})
		if err != nil {
			return out, err
		}
		if len(sources) > a.Limit {
			out.Next = s.pageCursor(scope, pageToken{Offset: page.Offset + a.Limit})
			sources = sources[:a.Limit]
		}
		for _, e := range sources {
			out.Sources = append(out.Sources, evidence{CreatedAt: e.CreatedAt.In(zone), ID: e.ID, Kind: e.Kind, WorkID: e.WorkID})
		}
		if a.Direction == "inputs" {
			return out, nil
		}
		dst = &out.Outputs
		q.Ref = n.ID
	}
	rows, err := s.store.WorkNodes(ctx, bot, q)
	if err != nil {
		return out, err
	}
	if len(rows) > a.Limit {
		out.Next = s.pageCursor(scope, pageToken{Offset: q.Offset + a.Limit})
		rows = rows[:a.Limit]
	}
	// Check the current targets in one batch. An earlier parent may have
	// been deleted or moved outside the caller's access scope.
	active := map[string]bool{}
	if a.Op == "overview" {
		var refs []string
		for _, n := range rows {
			refs = append(refs, workRefs(n)...)
		}
		if len(refs) > 0 {
			nodes, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{IDs: unique(refs), Filter: "active", Allowed: allowed, Limit: len(refs)})
			if err != nil {
				return out, err
			}
			for _, n := range nodes {
				active[n.ID] = true
			}
		}
	}
	for _, n := range rows {
		v := asItem(n, zone)
		if a.Op == "overview" {
			for _, id := range n.Refs {
				if !strings.HasPrefix(id, "w_") || active[id] {
					v.Refs = append(v.Refs, id)
				}
			}
		}
		*dst = append(*dst, v)
	}
	return out, nil
}
