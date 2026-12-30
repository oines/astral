package persistence

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
)

// Preserve the ordering of existing links. Only new links are appended.
func patchWorkLinks(current, add, remove []string) ([]string, error) {
	if len(remove) == 0 {
		return workUnion(current, add), nil
	}
	drop := make(map[string]bool, len(remove))
	for _, id := range remove {
		drop[id] = true
	}
	for _, id := range add {
		if drop[id] {
			return nil, domain.Invalid("A link cannot be added and removed together.")
		}
	}
	kept := slices.DeleteFunc(slices.Clone(current), func(id string) bool { return drop[id] })
	return workUnion(kept, add), nil
}

// Unlike an item's latest revision, its first revision is immutable and
// gives a total order even for records created at the same instant. Source
// anchors are dated by the original inputs, which may be indexed later.
func (tx *Tx) checkWorkTime(ctx context.Context, bot string, n domain.WorkNode, adds []string) error {
	w := tx.store.workSQL()
	var late bool
	query := "SELECT EXISTS (SELECT 1 FROM (" + w.list("$3") + ") a WHERE NOT EXISTS (" +
		"SELECT 1 FROM " + w.nodes + " x WHERE " + w.scope("x") + "x.agent_id=$1 AND x.id=a.value AND x.revision<" +
		"(SELECT min(revision) FROM " + w.nodes + " WHERE " + w.scope("") + "agent_id=$1 AND id=$2)" +
		") AND NOT EXISTS (SELECT 1 FROM " + w.sources + " s WHERE " + w.scope("s") +
		"s.agent_id=$1 AND s.id=a.value AND s.created_ns<$4))"
	if err := tx.store.scan(ctx, tx.tx, query, []any{bot, n.ID, workIDs(adds), n.CreatedAt.UnixNano()}, &late); err != nil {
		return err
	}
	if late {
		return domain.Invalid("References must predate the original work. For later evidence add a new finding referencing the earlier work.")
	}
	return nil
}

// In display order a reference goes from source to consumer, while membership
// goes from topic to member. A cycle through the edited item exists iff an
// outgoing neighbor reaches an incoming one. Walk only that connected region,
// ignoring the old links owned by the item. Include trashed neighbors so that
// restoring one later cannot complete a cycle.
func (tx *Tx) checkWorkCycle(ctx context.Context, bot string, n domain.WorkNode, addedMembers []string, addedRefs bool) error {
	if slices.Contains(n.Refs, n.ID) || slices.Contains(n.Includes, n.ID) {
		return domain.Invalid("A work item cannot link to itself.")
	}
	// A new topic without parents cannot close a cycle.
	if n.Revision == 0 && len(n.Refs) == 0 {
		return nil
	}
	w := tx.store.workSQL()
	membersIndex := ""
	if !w.pg {
		membersIndex = " INDEXED BY work_members_of"
	}
	consumers := func(join, id string) string {
		return "SELECT r.id FROM " + join + w.refs + " r CROSS JOIN " + w.nodes + " c WHERE " + w.scope("r") +
			"r.agent_id=$1 AND r.revision>0 AND " + w.scope("c") + "c.agent_id=$1 AND c.revision=r.revision AND c.superseded=0 AND r.id<>$2 AND r.target_id=" + id
	}
	members := func(join string) string {
		return "SELECT m.member_id FROM " + join + w.nodes + " t CROSS JOIN " + w.members + " m" + membersIndex + " WHERE " + w.scope("m") +
			"m.agent_id=$1 AND " + w.scope("t") + "t.agent_id=$1 AND t.superseded=0 AND m.id=t.id AND m.revision=t.revision AND t.id=v.id"
	}
	seed := w.list("$3")
	if addedRefs {
		// A new incoming edge may conflict with any existing outgoing edge.
		addedMembers = n.Includes
		seed += " UNION " + consumers("", "$2")
	}
	// PostgreSQL requires a single recursive reference. SQLite handles the
	// two indexed lookups as parallel recursive terms with no edge scan.
	var step string
	if w.pg {
		step = "SELECT child FROM walk v CROSS JOIN LATERAL (" + consumers("", "v.id") + " UNION ALL " + members("") + ") AS edges(child)"
	} else {
		const join = "walk v CROSS JOIN "
		step = consumers(join, "v.id") + " UNION " + members(join)
	}
	query := "WITH RECURSIVE walk(id) AS (" + seed + " UNION " + step + ") SELECT EXISTS(" +
		"SELECT 1 FROM walk WHERE id=$2 OR id IN (" + w.list("$4") + "))"
	var cycle bool
	if err := tx.store.scan(ctx, tx.tx, query, []any{bot, n.ID, workIDs(addedMembers), workIDs(n.Refs)}, &cycle); err != nil {
		return err
	}
	if cycle {
		return domain.Invalid("These links would form a cycle. Check the items with op=get and remove the conflicting link.")
	}
	return nil
}

func (tx *Tx) updateWork(ctx context.Context, bot string, cmd domain.WorkWrite, revision int64, now time.Time) ([]domain.WorkNode, error) {
	p := cmd.Patch
	if p.IfVersion < 0 || p.IfVersion == 0 && (p.Title != nil || p.Note != nil || len(p.RemoveRefs) > 0 || len(p.RemoveIncludes) > 0) {
		return nil, domain.Invalid("Supply if_version to change text or remove links.")
	}
	n, err := tx.WorkNode(ctx, bot, cmd.Node.ID)
	if err != nil {
		return nil, err
	}
	if n.DeletedAt != nil {
		return nil, domain.Missing("work", n.ID)
	}
	if p.IfVersion != 0 && p.IfVersion != n.Version {
		return nil, domain.Conflict("This item changed. Use op=get to check the current version before retrying.")
	}
	changed := false
	if p.Title != nil && *p.Title != n.Title {
		if strings.TrimSpace(*p.Title) == "" {
			return nil, domain.Invalid("A work title is required.")
		}
		n.Title = *p.Title
		changed = true
	}
	if p.Note != nil && *p.Note != n.Note {
		n.Note = *p.Note
		changed = true
	}
	refs, includes := n.Refs, n.Includes
	n.Refs, err = patchWorkLinks(n.Refs, p.AddRefs, p.RemoveRefs)
	if err != nil {
		return nil, err
	}
	n.Includes, err = patchWorkLinks(n.Includes, p.AddIncludes, p.RemoveIncludes)
	if err != nil {
		return nil, err
	}
	if !changed && slices.Equal(refs, n.Refs) && slices.Equal(includes, n.Includes) {
		return nil, nil
	}
	if len(p.AddRefs) > 0 {
		if err := tx.checkWorkTime(ctx, bot, n, p.AddRefs); err != nil {
			return nil, err
		}
	}
	if len(p.AddRefs)+len(p.AddIncludes) > 0 {
		if err := tx.checkWorkCycle(ctx, bot, n, p.AddIncludes, len(p.AddRefs) > 0); err != nil {
			return nil, err
		}
	}
	previous := n.Dependencies
	n.Dependencies = workUnion(previous, cmd.Node.Dependencies)
	if cmd.Actor != "" {
		n.Dependencies = workUnion(n.Dependencies, []string{cmd.Actor})
	}
	n.Actor, n.Action, n.Revision = cmd.Actor, "update", revision
	n.Version++
	n.UpdatedAt, n.ObservedAt = now, now
	if err := tx.saveWork(ctx, bot, n, previous); err != nil {
		return nil, err
	}
	return []domain.WorkNode{n}, nil
}
