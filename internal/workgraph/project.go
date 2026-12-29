package workgraph

import (
	"cmp"
	"context"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const (
	updateChars = 2000
	trackedIDs  = 64
	sampleLimit = 96
	moreHint    = "… use work overview for more"
)

type directory struct {
	through int64
	zone    *time.Location
	tag     string
	left    int
	ids     []string
	body    strings.Builder
	omitted bool
}

func newDirectory(overview bool) *directory {
	if overview {
		return &directory{tag: "work_graph"}
	}
	const tag = "work_graph_update"
	return &directory{tag: tag, left: updateChars - 2*len(tag) - 6 - utf8.RuneCountInString(moreHint) - 1}
}

// Keep the small change-tracking checkpoint independent of the number
// of headings shown to the model.
func (d *directory) appendLine(id, text string) {
	if d.body.Len() == 0 {
		d.body.WriteString("<" + d.tag + ">\n")
	}
	d.body.WriteString(text)
	d.body.WriteByte('\n')
	if id != "" && len(d.ids) < trackedIDs {
		d.ids = append(d.ids, id)
	}
}

func (d *directory) line(id, text string) bool {
	size := utf8.RuneCountInString(text) + 1
	if size > d.left {
		d.omitted = true
		return false
	}
	d.appendLine(id, text)
	d.left -= size
	return true
}
func (d *directory) render() string {
	if d.body.Len() == 0 {
		return ""
	}
	if d.omitted {
		d.body.WriteString(moreHint + "\n")
	}
	d.body.WriteString("</" + d.tag + ">")
	return d.body.String()
}

// If an update does not fit, try to retain a usable address.
func (d *directory) record(id, text string) {
	if text != "" && d.line(id, "- "+text) {
		return
	}
	d.omitted = true
	d.line(id, "- ["+id+"] (use work get)")
}

func remaining(total, shown int) string {
	if total >= persistence.WorkCountLimit {
		return fmt.Sprintf(" (+≥%d)", total-shown)
	}
	if total > shown {
		return fmt.Sprintf(" (+%d)", total-shown)
	}
	return ""
}

var escapeTitle = strings.NewReplacer("[", "\\[", "]", "\\]", "`", "\\`")

func label(id, title string) string {
	title = html.EscapeString(strings.Join(strings.Fields(title), " "))
	return "[" + id + "] " + escapeTitle.Replace(title)
}

func updateLabel(n domain.WorkNode) string {
	// Avoid unbounded intermediate strings when composing a small update.
	if len(n.Title) > updateChars*utf8.UTFMax {
		return ""
	}
	return label(n.ID, n.Title)
}
func workRefs(n domain.WorkNode) []string {
	var ids []string
	for _, id := range n.Refs {
		if strings.HasPrefix(id, "w_") {
			ids = append(ids, id)
		}
	}
	return ids
}

// A passive collector cannot advance the submitted revision when there
// is nothing to send. Remember only a negative check against this exact
// authorization generation and committed prefix; no node text is cached.
type quietCheck struct {
	bot, fingerprint string
	previous, head   int64
	grants           uint64
	overview         bool
}

func (s *Service) Project(ctx context.Context, bot, session string, previous Projection, overview bool, known []string) (string, Projection, error) {
	head, err := s.Head(ctx, bot)
	if err != nil || head == 0 || !overview && previous.Revision == head {
		return "", previous, err
	}
	check := quietCheck{bot: bot, previous: previous.Revision, head: head, fingerprint: previous.Fingerprint, grants: s.grants.Version(), overview: overview}
	if len(known) == 0 {
		s.mu.Lock()
		prior := s.quiet[session]
		s.mu.Unlock()
		if prior == check {
			return "", previous, nil
		}
	}
	allowed, err := s.visibleSessions(ctx, bot, session)
	if err != nil {
		return "", previous, err
	}
	d := newDirectory(overview)
	d.through = head
	d.zone, err = s.zone.Location(ctx)
	if err != nil {
		return "", previous, err
	}
	if overview {
		err = s.overview(ctx, bot, session, allowed, d)
	} else {
		err = s.changes(ctx, bot, session, allowed, previous, known, d)
	}
	if err != nil {
		return "", previous, err
	}
	text := d.render()
	if check.grants != s.grants.Version() {
		return "", previous, nil
	}
	if text == "" {
		if len(known) == 0 {
			s.mu.Lock()
			if len(s.quiet) >= 512 {
				clear(s.quiet)
			}
			s.quiet[session] = check
			s.mu.Unlock()
		}
		return "", previous, nil
	}
	if !overview {
		d.ids = unique(append(d.ids, previous.IDs...))
	}
	return text, Projection{Revision: d.through, IDs: d.ids[:min(len(d.ids), trackedIDs)], Fingerprint: digest(text)}, nil
}

func (s *Service) overview(ctx context.Context, bot, session string, allowed []string, d *directory) error {
	// Every visible root has an address in the directory.
	// Sample only the additional branches expanded in the thumbnail.
	candidates := make(map[string]persistence.WorkHeading)
	var order []string
	for _, q := range []domain.WorkQuery{
		{Filter: "active", SessionID: session, Limit: 8},
		{Filter: "roots"},
		{Filter: "active", Limit: 48},
	} {
		q.Allowed = allowed
		err := s.store.WorkHeadings(ctx, bot, q, func(n persistence.WorkHeading) {
			if _, ok := candidates[n.ID]; !ok {
				order = append(order, n.ID)
				candidates[n.ID] = n
			}
		})
		if err != nil {
			return err
		}
	}
	if len(order) == 0 {
		return nil
	}
	// Allow space for the ID, a short UTF-8 title, date and markup.
	d.body.Grow(len(order) * 64)
	counts, err := s.store.WorkCounts(ctx, bot, allowed, order)
	if err != nil {
		return err
	}
	parents := map[string]string{}
	children := map[string][]string{}
	for _, id := range order {
		n := candidates[id]
		for _, ref := range n.Refs {
			if _, ok := candidates[ref]; ok {
				parents[id] = ref
				children[ref] = append(children[ref], id)
				break
			}
		}
	}
	// Each record is expanded at most once. The first visible explicit edge
	// determines indentation only; every other visible edge stays explicit.
	var walk func(string, int)
	walk = func(id string, depth int) {
		n := candidates[id]
		indent := "# "
		if depth > 0 {
			indent = strings.Repeat("  ", depth-1) + "- "
		}
		text := label(n.ID, n.Title)
		created := n.CreatedAt.In(d.zone).Format(time.DateOnly)
		if depth == 0 || candidates[parents[id]].CreatedAt.In(d.zone).Format(time.DateOnly) != created {
			text += " · " + created
		}
		var based []string
		for _, ref := range n.Refs {
			if _, ok := candidates[ref]; (ok || !strings.HasPrefix(ref, "w_")) && ref != parents[id] {
				based = append(based, ref)
			}
		}
		if len(based) > 0 {
			text += " (based on: " + strings.Join(based, ", ") + ")"
		}
		show := min(len(children[id]), 4)
		if depth >= 2 {
			show = 0
		}
		d.appendLine(id, indent+text+remaining(counts[id], show))
		for _, cid := range children[id][:show] {
			walk(cid, depth+1)
		}
	}
	for _, id := range order {
		if parents[id] == "" {
			walk(id, 0)
		}
	}
	return nil
}

func (s *Service) changes(ctx context.Context, bot, session string, allowed []string, prev Projection, known []string, d *directory) error {
	q := domain.WorkQuery{Allowed: allowed, Since: prev.Revision, Filter: "changes", Limit: sampleLimit + 1}
	rows, err := s.store.WorkNodes(ctx, bot, q)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	if len(rows) > sampleLimit {
		d.omitted = true
		rows = rows[:sampleLimit]
		// Keep an early convergence or new direction even when it was followed
		// by a burst of single-parent tasks.
		seen := make(map[string]bool, sampleLimit)
		for _, n := range rows {
			seen[n.ID] = true
		}
		for _, extra := range []domain.WorkQuery{
			{Filter: "structural", Limit: 12},
			{Filter: "changes", IDs: prev.IDs, Limit: len(prev.IDs)},
		} {
			if extra.Limit == 0 {
				continue
			}
			extra.Allowed, extra.Since = allowed, prev.Revision
			important, err := s.store.WorkNodes(ctx, bot, extra)
			if err != nil {
				return err
			}
			for _, n := range important {
				if !seen[n.ID] {
					rows = append(rows, n)
					seen[n.ID] = true
				}
			}
		}
	}
	// Deliver changes in visibility for previously shown IDs before a
	// concurrent burst of new work. Keep the checkpoint before any omitted
	// notice so the next request can deliver it.
	var notices []domain.WorkNode
	var refs []string
	for _, n := range rows {
		if n.Actor == session || slices.Contains(known, n.ID) {
			continue
		}
		switch n.Action {
		case "add":
			refs = append(refs, workRefs(n)...)
		case "delete", "clear":
			if slices.Contains(prev.IDs, n.ID) {
				notices = append(notices, n)
			}
		case "restore":
			notices = append(notices, n)
		}
	}
	slices.SortFunc(notices, func(a, b domain.WorkNode) int { return cmp.Compare(a.Revision, b.Revision) })
	removed := false
	for _, n := range notices {
		var line string
		if n.DeletedAt != nil {
			if removed {
				continue
			}
			line = "Prior directory changed. Use work to verify current records."
			removed = true
			n.ID = ""
		} else {
			line = "- [" + n.ID + "] restored · " + n.UpdatedAt.In(d.zone).Format(time.DateOnly)
		}
		if !d.line(n.ID, line) {
			d.through = n.Revision - 1
			return nil
		}
	}
	parents := map[string]domain.WorkNode{}
	if len(refs) > 0 {
		ids := unique(refs)
		nodes, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{Allowed: allowed, IDs: ids, Filter: "active", Limit: min(len(ids), sampleLimit*2)})
		if err != nil {
			return err
		}
		for _, n := range nodes {
			parents[n.ID] = n
		}
	}
	// Fold routine additions to one line per immediate branch.
	groups := map[string]int{}
	var branches []string
	for _, n := range rows {
		if n.Action != "add" || n.Actor == session || slices.Contains(known, n.ID) {
			continue
		}
		visible := []string{}
		for _, ref := range n.Refs {
			if _, ok := parents[ref]; ok || !strings.HasPrefix(ref, "w_") {
				visible = append(visible, ref)
			}
		}
		if len(n.Refs) == 1 && len(visible) == 1 && strings.HasPrefix(visible[0], "w_") {
			id := visible[0]
			if groups[id] == 0 {
				branches = append(branches, id)
			}
			groups[id]++
			continue
		}
		line := updateLabel(n)
		if line != "" {
			line += " · " + n.CreatedAt.In(d.zone).Format(time.DateOnly)
			if len(visible) > 0 {
				line += " (based on: " + strings.Join(visible, ", ") + ")"
			}
		}
		d.record(n.ID, line)
	}
	for _, id := range branches {
		if text := updateLabel(parents[id]); text != "" {
			if len(rows) >= sampleLimit && d.omitted {
				d.record(id, fmt.Sprintf("%s (≥%d new)", text, groups[id]))
			} else {
				d.record(id, fmt.Sprintf("%s (+%d new)", text, groups[id]))
			}
		} else {
			d.record(id, "")
		}
	}
	return nil
}
