package persistence

import (
	"context"
	"database/sql"
	"slices"

	"github.com/oines/astral/internal/domain"
)

// Members have their own visibility, independent of every topic they
// belong to. Never traverse this index as evidence or inherit grants.
func (tx *Tx) indexMembers(ctx context.Context, key ChangeKey, n domain.WorkNode) error {
	w := tx.store.workSQL()
	list := "SELECT value,key FROM json_each($4)"
	if w.pg {
		list = "SELECT value,ordinality FROM jsonb_array_elements_text($4::jsonb) WITH ORDINALITY"
	}
	_, err := tx.execKey(ctx, key, "INSERT INTO "+w.members+" (agent_id,id,revision,member_id,position) SELECT $1,$2,$3,m.* FROM ("+
		list+") m", key.ID, n.ID, n.Revision, workIDs(n.Includes))
	return err
}

func (w *workSQL) active(a *workArgs, alias string, at int64) string {
	x := alias + "."
	filter := w.scope(alias) + x + "agent_id=$1 AND " + x + "deleted=0 AND " + x + "archived=0 AND "
	if at == 0 {
		return filter + x + "superseded=0"
	}
	t := a.bind(at)
	return filter + x + "revision<=" + t + " AND (" + x + "superseded=0 OR " + x + "superseded>" + t + ")"
}

// OFFSET 0 keeps PostgreSQL's cold-namespace planner from choosing a
// repeated anti-join over every node instead of following the indexed edge.
func (w *workSQL) edgeExists(a *workArgs, q domain.WorkQuery, on string) string {
	return "EXISTS (SELECT 1 FROM " + w.nodes + " v WHERE " + on + " AND " + w.active(a, "v", q.At) + w.visibleAs(a, q.Allowed, "v") + w.lookupBoundary() + ")"
}
func (w *workSQL) lookupBoundary() string {
	if w.pg {
		return " OFFSET 0"
	}
	return ""
}

func (w *workSQL) memberTopicFilter(a *workArgs, q domain.WorkQuery) string {
	ids := q.MemberOfIDs
	if q.MemberOf != "" {
		ids = []string{q.MemberOf}
	}
	return w.inRevisions("SELECT m.revision FROM " + w.members + " m WHERE " +
		w.scope("m") + "m.agent_id=$1 AND m.member_id IN (" + w.list(a.bind(workIDs(ids))) + ") AND " +
		w.edgeExists(a, q, "v.id=m.member_id"))
}

// In cold PostgreSQL namespaces, materialize sparse revision keys before
// matching the node table instead of rescanning candidates for each node.
func (w *workSQL) inRevisions(candidates string) string {
	if w.pg {
		return " AND n.revision=ANY(ARRAY(" + candidates + "))"
	}
	return " AND n.revision IN (" + candidates + ")"
}

// Project memberships only after checking both ends, including when a
// caller can see the topic but has no permission to read one of its items.
func (w *workSQL) memberProjection(a *workArgs, q domain.WorkQuery) string {
	membershipIndex := " INDEXED BY work_members_of"
	aggregate := "json_group_array(m.member_id ORDER BY m.position)"
	if w.pg {
		membershipIndex = ""
		aggregate = "coalesce(json_agg(m.member_id ORDER BY m.position)::text,'[]')"
	}
	return "(SELECT " + aggregate + " FROM " + w.members + " m" + membershipIndex + " WHERE " +
		w.scope("m") + "m.agent_id=$1 AND m.id=n.id AND m.revision=n.revision AND " +
		w.edgeExists(a, q, "v.id=m.member_id") + ")"
}

// Read native roots through the sparse root index. Also consider children
// of a removed parent: the last live incoming reference may have vanished.
// Only that subset needs a check against the other parents of each item.
func (w *workSQL) roots(a *workArgs, q domain.WorkQuery) string {
	bare := " AND n.parent_count=0"
	ungrouped := ""
	if !w.noTopics {
		ungrouped = " AND NOT EXISTS (SELECT 1 FROM " + w.members + " m WHERE " +
			w.scope("m") + "m.agent_id=$1 AND m.member_id=n.id AND " + w.edgeExists(a, q, "v.revision=m.revision") + w.lookupBoundary() + ")"
	}
	if w.noRemovals {
		return bare + ungrouped
	}
	rootIndex, trashIndex := "", ""
	if !w.pg && q.At == 0 {
		rootIndex, trashIndex = " INDEXED BY work_roots", " INDEXED BY work_removed"
	}
	root := w.active(a, "b", q.At) + " AND b.parent_count=0"
	// PostgreSQL can plan a cold namespace as a one-row relation and
	// anti-join every reference with every other before checking the sparse
	// set of deleted parents. Pin each lookup to the deleted target first.
	refFilter := w.scope("r") + "r.agent_id=$1 AND r.target_id=t.id AND r.revision>0"
	incoming := " CROSS JOIN " + w.refs + " r WHERE " + refFilter + " AND "
	if w.pg {
		incoming = " CROSS JOIN LATERAL (SELECT id,revision FROM " + w.refs + " r WHERE " + refFilter + " OFFSET 0) r WHERE "
	}
	orphan := "SELECT r.revision FROM " + w.nodes + " t" + trashIndex + incoming +
		w.scope("t") + "t.agent_id=$1 AND "
	if q.At == 0 {
		orphan += "t.superseded=0 AND (t.deleted<>0 OR t.archived<>0)"
	} else {
		t := a.bind(q.At)
		orphan += "t.revision<=" + t + " AND (t.superseded=0 OR t.superseded>" + t + ") AND (t.deleted<>0 OR t.archived<>0)"
	}
	orphan += " AND NOT EXISTS (SELECT 1 FROM " + w.refs + " f WHERE " +
		w.scope("f") + "f.agent_id=$1 AND f.id=r.id AND f.revision=r.revision AND " +
		w.edgeExists(a, q, "v.id=f.target_id") + w.lookupBoundary() + ")"
	return w.inRevisions("SELECT b.revision FROM "+w.nodes+" b"+rootIndex+" WHERE "+root+" UNION ALL "+orphan) + ungrouped
}

// The two indexed probes are cheaper than projecting thousands of empty
// JSON aggregates for a graph without topics. Never cache this decision
// across calls. A concurrent addition can at most omit memberships from
// a heading; full nodes always go through the independent visibility check.
func (s *Store) workReader(ctx context.Context, tx *sql.Tx, bot string, q domain.WorkQuery, headings bool) (*workSQL, error) {
	w := s.workSQL()
	if w.pg || (q.Filter != "roots" && !headings) || q.History || q.At > 0 {
		return w, nil
	}
	probe := "SELECT NOT EXISTS(SELECT 1 FROM work_members WHERE agent_id=$1)"
	plan := *w
	if q.Filter != "roots" {
		return &plan, s.scan(ctx, tx, probe, []any{bot}, &plan.noTopics)
	}
	return &plan, s.scan(ctx, tx, probe+", NOT EXISTS(SELECT 1 FROM work_nodes INDEXED BY work_removed WHERE agent_id=$1 AND superseded=0 AND (deleted<>0 OR archived<>0))", []any{bot}, &plan.noTopics, &plan.noRemovals)
}

// Ordinary reads cost nothing extra. If this page contains topics, check
// every member once, in a single scoped query, before publishing any rows.
func (s *Store) filterMembers(ctx context.Context, tx *sql.Tx, bot string, q domain.WorkQuery, rows []domain.WorkNode, ids []string) error {
	w := s.workSQL()
	a := workArgs{bot, workIDs(ids)}
	query := "SELECT n.id FROM " + w.nodes + " n" + w.indexHint(domain.WorkQuery{IDs: ids, At: q.At}) +
		" WHERE " + w.active(&a, "n", q.At) + " AND n.id IN (" + w.list("$2") + ")" + w.visible(&a, q.Allowed)
	visible := make(map[string]bool, len(ids))
	err := s.each(ctx, tx, query, a, func(r scanner) error {
		var id string
		if err := r.Scan(&id); err != nil {
			return err
		}
		visible[id] = true
		return nil
	})
	if err != nil {
		return err
	}
	for i := range rows {
		rows[i].Includes = slices.DeleteFunc(rows[i].Includes, func(id string) bool { return !visible[id] })
	}
	return nil
}
