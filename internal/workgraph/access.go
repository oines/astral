package workgraph

import (
	"context"
	"slices"
	"strings"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// A mutation always uses the same reader (transaction) for capability checks
// and writes. A child does not inherit a parent's grants by presenting an ID.
type reader interface {
	persistence.SessionAccessReader
	WorkNode(context.Context, string, string) (domain.WorkNode, error)
	WorkOrigins(context.Context, string, []string, bool) ([]string, error)
	WorkSource(context.Context, string, string) (domain.WorkSource, error)
}

func unavailable() error {
	return &domain.Error{Status: 404, Code: "reference_unavailable", Message: "One or more references are unavailable here. Use work with op=find or op=overview to locate accessible records."}
}

func checkBot(ctx context.Context, r persistence.SessionAccessReader, bot string) error {
	var a domain.Agent
	if err := r.Get(ctx, "agents", bot, &a); err != nil {
		return err
	}
	if a.Deletion {
		return domain.Missing("Bot", bot)
	}
	if a.WorkGraphDisabled {
		return domain.Missing("Resource", "")
	}
	return nil
}

type access struct {
	ctx      context.Context
	r        reader
	bot      string
	binding  string
	sessions map[string]domain.Session
}

func permission(ctx context.Context, r reader, bot, caller string) (*access, error) {
	if err := checkBot(ctx, r, bot); err != nil {
		return nil, err
	}
	a := &access{ctx: ctx, r: r, bot: bot, sessions: map[string]domain.Session{}}
	if caller == "" {
		if _, scoped := persistence.CurrentSessionScope(ctx); scoped {
			return nil, unavailable()
		}
		return a, nil
	}
	a.ctx = persistence.WithSessionScope(ctx, bot, caller)
	sess, err := a.session(caller)
	if err != nil {
		return nil, err
	}
	root, err := a.root(sess)
	if err != nil {
		return nil, err
	}
	a.binding = root.BindingID
	if root.Source == "im" && a.binding == "" {
		return nil, unavailable()
	}
	return a, nil
}

func (a *access) session(id string) (domain.Session, error) {
	if v, ok := a.sessions[id]; ok {
		return v, nil
	}
	var v domain.Session
	if err := a.r.Get(a.ctx, "sessions", id, &v); err != nil {
		if domain.IsMissing(err) {
			return v, unavailable()
		}
		return v, err
	}
	if v.Deletion != nil || v.AgentID != a.bot {
		return v, unavailable()
	}
	a.sessions[id] = v
	return v, nil
}

// Old sessions can have multiple delegation levels. Ordinary forks have
// separate roots and must not acquire their source's group visibility.
func (a *access) root(v domain.Session) (domain.Session, error) {
	seen := map[string]bool{}
	for v.SubagentParentID != "" {
		if seen[v.ID] {
			return v, unavailable()
		}
		seen[v.ID] = true
		parent, err := a.session(v.SubagentParentID)
		if err != nil {
			return v, err
		}
		v = parent
	}
	return v, nil
}

// Reuse the records already read for this operation when checking ancestry.
func (a *access) Get(ctx context.Context, kind, id string, target any) error {
	if row, ok := target.(*domain.Session); ok && kind == "sessions" {
		v, err := a.session(id)
		if err == nil {
			*row = v
		}
		return err
	}
	return a.r.Get(ctx, kind, id, target)
}

func (a *access) visible(id string) error {
	sess, err := a.session(id)
	if err != nil {
		return err
	}
	if a.binding != "" {
		root, err := a.root(sess)
		if err != nil {
			return err
		}
		if root.BindingID != a.binding {
			return unavailable()
		}
	}
	if err = persistence.CheckSessionAccess(a.ctx, sess, a); domain.IsMissing(err) {
		return unavailable()
	}
	return err
}

// Resolve the scope before pagination or aggregation. No unfiltered counts,
// gaps in the graph clock, or private titles are sent to models.
func (s *Service) visibleSessions(ctx context.Context, bot, caller string) ([]string, error) {
	a, err := permission(ctx, s.store, bot, caller)
	if err != nil {
		return nil, err
	}
	sessions, err := s.store.SessionAccessRecords(ctx, bot, nil)
	if err != nil {
		return nil, err
	}
	for _, v := range sessions {
		if v.Deletion == nil && v.AgentID == bot {
			a.sessions[v.ID] = v
		}
	}
	ids := make([]string, 0, len(sessions))
	for _, v := range sessions {
		if v.Deletion != nil {
			continue
		}
		if err = a.visible(v.ID); err == nil {
			ids = append(ids, v.ID)
		} else if !domain.IsMissing(err) {
			return nil, err
		}
	}
	slices.Sort(ids)
	return ids, nil
}

func (a *access) authorize(origin string, deps []string) error {
	if err := a.visible(origin); err != nil {
		return err
	}
	for _, id := range deps {
		if id != origin {
			if err := a.visible(id); err != nil {
				return err
			}
		}
	}
	return nil
}
func (a *access) node(id string) (domain.WorkNode, error) {
	n, err := a.nodeIncludingTrash(id)
	if err == nil && n.DeletedAt != nil {
		return domain.WorkNode{}, unavailable()
	}
	return n, err
}

// Delete and restore must recheck the original audience, including evidence
// dependencies, even when replaying a receipt after the state changed.
func (a *access) nodeIncludingTrash(id string) (domain.WorkNode, error) {
	n, err := a.r.WorkNode(a.ctx, a.bot, id)
	if domain.IsMissing(err) {
		return n, unavailable()
	}
	if err != nil {
		return n, err
	}
	return n, a.authorize(n.SessionID, n.Dependencies)
}
func (a *access) selection(ids []string, includeTrash bool) ([]string, error) {
	origins, err := a.r.WorkOrigins(a.ctx, a.bot, ids, includeTrash)
	if domain.IsMissing(err) {
		return nil, unavailable()
	}
	if err != nil {
		return nil, err
	}
	for _, id := range origins {
		if err := a.visible(id); err != nil {
			return nil, err
		}
	}
	return origins, nil
}
func (a *access) source(id string) (domain.WorkSource, error) {
	e, err := a.r.WorkSource(a.ctx, a.bot, id)
	if domain.IsMissing(err) {
		return e, unavailable()
	}
	if err != nil {
		return e, err
	}
	return e, a.authorize(e.SessionID, e.Dependencies)
}
func unique(ids []string) []string {
	var out []string
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, ok := seen[id]; !ok {
			out = append(out, id)
			seen[id] = struct{}{}
		}
	}
	return out
}

// New records only reference work and evidence already committed and
// available to the caller. A correction also verifies the original chronology.
func (a *access) refs(refs []string) ([]string, []string, error) {
	ids := unique(refs)
	// A selection from the map consists exclusively of work IDs. Mixed
	// evidence still requires the per-source visibility checks below.
	if len(ids) > 1 && !slices.ContainsFunc(ids, func(id string) bool { return !strings.HasPrefix(id, "w_") }) {
		deps, err := a.selection(ids, false)
		if err != nil {
			return nil, nil, err
		}
		return ids, deps, nil
	}
	var deps []string
	for _, id := range ids {
		if strings.HasPrefix(id, "w_") {
			n, err := a.node(id)
			if err != nil {
				return nil, nil, err
			}
			deps = append(deps, n.SessionID)
			deps = append(deps, n.Dependencies...)
		} else {
			e, err := a.source(id)
			if err != nil {
				return nil, nil, err
			}
			deps = append(deps, e.SessionID)
			deps = append(deps, e.Dependencies...)
		}
	}
	return ids, unique(deps), nil
}

func (s *Service) ValidateRefs(ctx context.Context, bot, session string, refs []string) ([]string, error) {
	if session == "" {
		return nil, unavailable()
	}
	if origin, ok := persistence.CurrentSessionScope(ctx); ok && (origin.SessionID != session || origin.AgentID != bot) {
		if origin.AgentID != bot || origin.SessionID == "" {
			return nil, unavailable()
		}
		actor, err := permission(ctx, s.store, bot, origin.SessionID)
		if err != nil {
			return nil, err
		}
		if _, _, err = actor.refs(refs); err != nil {
			return nil, err
		}
	}
	a, err := permission(ctx, s.store, bot, session)
	if err != nil {
		return nil, err
	}
	ids, _, err := a.refs(refs)
	return ids, err
}
