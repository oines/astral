package workgraph

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// Walk just enough of the requested levels to fill this page. Fetch each
// frontier in batches; expand a convergent node only once.
func (s *Service) readOverview(ctx context.Context, bot string, args Args, allowed []string, scope string, offset int, zone *time.Location, out *toolPage) error {
	depth := 2
	if args.Depth != nil {
		depth = *args.Depth
	}
	if depth < 0 {
		return domain.Invalid("Depth cannot be negative.")
	}
	end := offset + args.Limit
	seen := make(map[string]bool)
	var rows []persistence.WorkHeading
	load := func(q domain.WorkQuery) error {
		q.Allowed = allowed
		// At most len(seen) of the returned rows can be repeats.
		q.Limit = end + 1
		return s.store.WorkHeadings(ctx, bot, q, func(h persistence.WorkHeading) {
			if len(rows) <= end && !seen[h.ID] {
				rows = append(rows, h)
				seen[h.ID] = true
			}
		})
	}
	root := domain.WorkQuery{Filter: "roots"}
	if args.ID != "" {
		root = domain.WorkQuery{WorkID: args.ID}
	}
	if err := load(root); err != nil {
		return err
	}
	if args.ID != "" && len(rows) == 0 {
		return unavailable()
	}
	start := 0
	for level := 0; level < depth && len(rows) <= end && start < len(rows); level++ {
		var ids, members []string
		for _, n := range rows[start:] {
			ids = append(ids, n.ID)
			members = append(members, n.Includes...)
		}
		start = len(rows)
		if len(members) > 0 {
			if err := load(domain.WorkQuery{IDs: unique(members)}); err != nil {
				return err
			}
		}
		if len(rows) > end {
			break
		}
		query := domain.WorkQuery{Targets: ids}
		if len(ids) == 1 {
			query = domain.WorkQuery{Ref: ids[0]}
		}
		if err := load(query); err != nil {
			return err
		}
	}
	if len(rows) > end {
		out.Next = s.pageCursor(scope, pageToken{Offset: end})
		rows = rows[:end]
	}
	if offset >= len(rows) {
		return nil
	}
	rows = rows[offset:]
	var ids, refs []string
	for _, h := range rows {
		ids = append(ids, h.ID)
		refs = append(refs, h.Refs...)
	}
	visible, err := s.visibleRefs(ctx, bot, allowed, refs)
	if err != nil {
		return err
	}
	counts, err := s.store.WorkCounts(ctx, bot, allowed, ids)
	if err != nil {
		return err
	}
	topics := map[string][]string{}
	// Always preserve the page's own grouping, even if a heavily reused
	// member has more external topics than the reverse lookup can return.
	pageIDs := make(map[string]bool, len(rows))
	for _, h := range rows {
		pageIDs[h.ID] = true
		for _, id := range h.Includes {
			topics[id] = append(topics[id], h.ID)
		}
	}
	err = s.store.WorkHeadings(ctx, bot, domain.WorkQuery{Allowed: allowed, MemberOfIDs: ids, Limit: args.Limit}, func(h persistence.WorkHeading) {
		if pageIDs[h.ID] {
			return
		}
		for _, id := range h.Includes {
			topics[id] = append(topics[id], h.ID)
		}
	})
	if err != nil {
		return err
	}
	for _, n := range rows {
		v := item{ID: n.ID, Title: n.Title, CreatedAt: n.CreatedAt.In(zone), Topics: topics[n.ID], remaining: counts[n.ID] + len(n.Includes)}
		for _, id := range n.Refs {
			if visible[id] {
				v.Refs = append(v.Refs, id)
			}
		}
		out.Items = append(out.Items, v)
	}
	return nil
}

// A visible record may point to a removed item or a source that is no
// longer readable. Never re-expose those IDs through a cross-reference.
func (s *Service) visibleRefs(ctx context.Context, bot string, allowed, ids []string) (map[string]bool, error) {
	var works, sources []string
	for _, id := range unique(ids) {
		if strings.HasPrefix(id, "w_") {
			works = append(works, id)
		} else {
			sources = append(sources, id)
		}
	}
	active := make(map[string]bool, len(works)+len(sources))
	if len(works) > 0 {
		err := s.store.WorkHeadings(ctx, bot, domain.WorkQuery{IDs: works, Allowed: allowed, Limit: len(works)}, func(h persistence.WorkHeading) { active[h.ID] = true })
		if err != nil {
			return nil, err
		}
	}
	if len(sources) > 0 {
		rows, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{IDs: sources, Allowed: allowed, Limit: len(sources)})
		if err != nil {
			return nil, err
		}
		for _, e := range rows {
			active[e.ID] = true
		}
	}
	return active, nil
}

// Both the automatic thumbnail and the explicit overview use one tree
// projection. Grouping controls indentation only. Keep causal links explicit.
func renderOutline(items []item, maxDepth, width int, line func(string, string)) {
	pos := make(map[string]int, len(items))
	for i := range items {
		pos[items[i].ID] = i
	}
	children := map[string][]int{}
	parent := make([]string, len(items))
	for i, n := range items {
		for _, links := range [][]string{n.Topics, n.Refs} {
			for _, id := range links {
				if _, ok := pos[id]; ok {
					parent[i] = id
					break
				}
			}
			if parent[i] != "" {
				break
			}
		}
		if parent[i] != "" {
			children[parent[i]] = append(children[parent[i]], i)
		}
	}
	var visit func(int, int)
	visit = func(i, level int) {
		n := items[i]
		prefix := "# "
		if level != 0 {
			prefix = strings.Repeat("  ", level-1) + "- "
		}
		text := label(n.ID, n.Title)
		date := n.CreatedAt.Format(time.DateOnly)
		if level == 0 || items[pos[parent[i]]].CreatedAt.Format(time.DateOnly) != date {
			text += " · " + date
		}
		member := slices.Contains(n.Topics, parent[i])
		if member {
			text += " (member)"
		}
		var based, also []string
		for _, id := range n.Refs {
			if member || id != parent[i] {
				based = append(based, id)
			}
		}
		for _, id := range n.Topics {
			if id != parent[i] {
				also = append(also, id)
			}
		}
		if len(based) > 0 {
			text += " (based on: " + strings.Join(based, ", ") + ")"
		}
		if len(also) > 0 {
			text += " (member of: " + strings.Join(also, ", ") + ")"
		}
		show := min(len(children[n.ID]), width)
		if level >= maxDepth {
			show = 0
		}
		// One line can account for both a member and a causal output.
		shown := show
		for _, child := range children[n.ID][:show] {
			c := &items[child]
			if slices.Contains(c.Topics, n.ID) && slices.Contains(c.Refs, n.ID) {
				shown++
			}
		}
		line(n.ID, prefix+text+remaining(n.remaining, shown))
		for _, child := range children[n.ID][:show] {
			visit(child, level+1)
		}
	}
	for i := range items {
		if parent[i] == "" {
			visit(i, 0)
		}
	}
}

// The structured receipt stays in Details. Never parse Markdown back into
// records, or interpret text supplied in a title as a tool operation.
func ModelText(op string, value any) string {
	p, ok := value.(toolPage)
	if !ok || op != "overview" && op != "get" {
		return ""
	}
	var b strings.Builder
	if op == "overview" {
		renderOutline(p.Items, len(p.Items), len(p.Items), func(_, text string) { b.WriteString(text); b.WriteByte('\n') })
		if len(p.Items) == 0 {
			b.WriteString("No visible work.\n")
		}
	} else if n := p.Node; n != nil {
		fmt.Fprintf(&b, "# %s · v%d\nCreated: %s\n", label(n.ID, n.Title), n.Version, n.CreatedAt.Format(time.RFC3339Nano))
		if n.UpdatedAt != nil {
			fmt.Fprintf(&b, "Updated: %s\n", n.UpdatedAt.Format(time.RFC3339Nano))
		}
		if n.Note != "" {
			b.WriteString("\n> " + strings.ReplaceAll(n.Note, "\n", "\n> ") + "\n")
		}
		for _, group := range []struct {
			name  string
			items []item
		}{
			{"Based on", p.Inputs}, {"Led to", p.Outputs}, {"Organized under", p.Topics}, {"Includes", p.Members},
		} {
			if len(group.items) > 0 {
				b.WriteString("\n## " + group.name + "\n")
				for _, v := range group.items {
					b.WriteString("- " + label(v.ID, v.Title) + "\n")
				}
			}
		}
	}
	for _, group := range []struct {
		name    string
		entries []evidence
	}{{"Sources", p.Sources}, {"Recent evidence", p.Recent}} {
		if len(group.entries) == 0 {
			continue
		}
		b.WriteString("\n## " + group.name + "\n")
		for _, e := range group.entries {
			fmt.Fprintf(&b, "- [%s] %s · %s", e.ID, e.Kind, e.CreatedAt.Format(time.RFC3339Nano))
			if e.WorkID != "" {
				b.WriteString(" (" + e.WorkID + ")")
			}
			b.WriteByte('\n')
		}
	}
	if p.Next != "" {
		b.WriteString("\nnext_cursor: " + p.Next + "\n")
	}
	return strings.TrimSpace(b.String())
}
