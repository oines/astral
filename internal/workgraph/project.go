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
	updateChars      = 2000
	trackedIDs       = 64
	sampleLimit      = 96
	moreHint         = "… use work overview for more"
	updateTag        = "work_graph_update"
	updateStart      = "<" + updateTag + ">\n"
	updateMarkup     = len(updateStart + "</" + updateTag + ">")
	otherSessionHint = "Updates from other sessions. Ignore unless relevant to your current task.\n\n"
)

var updateRoom = updateChars - updateMarkup - utf8.RuneCountInString(moreHint) - 1

type directory struct {
	through int64
	zone    *time.Location
	tag     string
	session string
	hinted  bool
	left    int
	ids     []string
	body    strings.Builder
	omitted bool
}

func newDirectory(overview bool, session string) *directory {
	if overview {
		return &directory{tag: "work_graph"}
	}
	return &directory{tag: updateTag, left: updateRoom, session: session}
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

// A correction may come from another session even when the work began
// here. Owner actions have no acting session, so use the work's origin.
func (d *directory) hintCost(n *domain.WorkNode) int {
	if d.hinted {
		return 0
	}
	actor := n.Actor
	if actor == "" || actor == "owner" {
		actor = n.SessionID
	}
	if actor == d.session || actor == "" {
		return 0
	}
	return len(otherSessionHint) // ASCII, including both newlines
}

func (d *directory) reserve(chars, hint int) bool {
	if chars+hint > d.left {
		return false
	}
	if hint != 0 {
		// Only a mixed batch can already contain local notices. Insert
		// the hint once the first foreign line actually fits.
		prior := d.body.String()
		d.body.Reset()
		d.body.WriteString(updateStart + otherSessionHint)
		d.body.WriteString(strings.TrimPrefix(prior, updateStart))
		d.hinted = true
	}
	d.left -= chars + hint
	return true
}

func (d *directory) line(n *domain.WorkNode, text string) bool {
	if !d.reserve(utf8.RuneCountInString(text)+1, d.hintCost(n)) {
		d.omitted = true
		return false
	}
	d.appendLine(n.ID, text)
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

func updateLabel(n *domain.WorkNode) string {
	// Avoid unbounded intermediate strings when composing a small update.
	if len(n.Title) > updateChars*utf8.UTFMax {
		return ""
	}
	return label(n.ID, n.Title)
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
	d := newDirectory(overview, session)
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
	candidates := make(map[string]*persistence.WorkHeading)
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
				candidates[n.ID] = &n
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
	topics := make(map[string][]string)
	// Include at most a thumbnail of older members outside the recent
	// sample. The complete membership remains available through get.
	var missing, sources []string
	for _, id := range order {
		for _, ref := range candidates[id].Refs {
			if !strings.HasPrefix(ref, "w_") {
				sources = append(sources, ref)
			}
		}
		for i, member := range candidates[id].Includes {
			if _, ok := candidates[member]; !ok && i < 4 && len(missing) < sampleLimit {
				missing = append(missing, member)
			}
		}
	}
	if len(missing) > 0 {
		err := s.store.WorkHeadings(ctx, bot, domain.WorkQuery{IDs: missing, Allowed: allowed, Limit: len(missing)}, func(h persistence.WorkHeading) {
			candidates[h.ID] = &h
			for _, ref := range h.Refs {
				if !strings.HasPrefix(ref, "w_") {
					sources = append(sources, ref)
				}
			}
			order = append(order, h.ID)
		})
		if err != nil {
			return err
		}
	}
	for _, id := range order {
		for _, member := range candidates[id].Includes {
			if _, ok := candidates[member]; ok {
				topics[member] = append(topics[member], id)
			}
		}
	}
	liveSources, err := s.visibleRefs(ctx, bot, allowed, sources)
	if err != nil {
		return err
	}
	counts, err := s.store.WorkCounts(ctx, bot, allowed, order)
	if err != nil {
		return err
	}
	items := make([]item, 0, len(order))
	for _, id := range order {
		n := candidates[id]
		v := item{ID: id, Title: n.Title, CreatedAt: n.CreatedAt.In(d.zone), Topics: topics[id], remaining: counts[id] + len(n.Includes)}
		for _, ref := range n.Refs {
			if _, ok := candidates[ref]; ok || liveSources[ref] {
				v.Refs = append(v.Refs, ref)
			}
		}
		items = append(items, v)
	}
	renderOutline(items, 2, 4, d.appendLine)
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
	// A tool receipt for an earlier version must never hide a later
	// correction to that ID. Prioritize notifications over new lines.
	var notices, additions []*domain.WorkNode
	var refs []string
	for i := range rows {
		n := &rows[i]
		if n.Actor == session {
			continue
		}
		switch n.Action {
		case "add":
			if slices.Contains(known, n.ID) {
				continue
			}
			additions = append(additions, n)
		case "delete", "clear":
			if slices.Contains(prev.IDs, n.ID) {
				notices = append(notices, n)
			}
		case "restore", "update":
			notices = append(notices, n)
		}
		refs = append(refs, n.Refs...)
	}
	active, err := s.visibleRefs(ctx, bot, allowed, refs)
	if err != nil {
		return err
	}
	slices.SortFunc(notices, func(a, b *domain.WorkNode) int { return cmp.Compare(a.Revision, b.Revision) })
	removed := false
	for _, n := range notices {
		var line string
		switch {
		case n.DeletedAt != nil:
			if removed {
				continue
			}
			line = "Prior directory changed. Use work to verify current records."
			removed = true
			n.ID = ""
		case n.Action == "restore":
			line = "- [" + n.ID + "] restored · " + n.UpdatedAt.In(d.zone).Format(time.DateOnly)
		default:
			// Send the current authorized links, not a diff against a
			// version the reader may never have seen (or can no longer see).
			line = changeLine(n, d.zone, active)
			if line == "" || utf8.RuneCountInString(line)+1+d.hintCost(n) > updateRoom {
				line = "- [" + n.ID + "] updated (use work get)"
				d.omitted = true
			}
		}
		if !d.line(n, line) {
			d.through = n.Revision - 1
			return nil
		}
	}
	d.additions(additions, active, len(rows) >= sampleLimit && d.omitted)
	return nil
}

func changeLine(n *domain.WorkNode, zone *time.Location, active map[string]bool) string {
	text := updateLabel(n)
	if text == "" {
		return ""
	}
	var based []string
	for _, id := range n.Refs {
		if active[id] {
			based = append(based, id)
		}
	}
	if n.Action == "update" {
		text = fmt.Sprintf("Updated %s (v%d) · %s", text, n.Version, n.UpdatedAt.In(zone).Format(time.DateOnly))
		text += " (current refs: [" + strings.Join(based, ", ") + "]; members: [" + strings.Join(n.Includes, ", ") + "])"
	} else {
		text += " · " + n.CreatedAt.In(zone).Format(time.DateOnly)
		if len(based) > 0 {
			text += " (based on: " + strings.Join(based, ", ") + ")"
		}
		if len(n.Includes) > 0 {
			text += " (includes: " + strings.Join(n.Includes, ", ") + ")"
		}
	}
	return "- " + text
}

// Keep full lines whenever possible. Only under pressure collapse a
// repeated single-parent branch; give its newest finding a usable address.
func (d *directory) additions(rows []*domain.WorkNode, active map[string]bool, sampled bool) {
	if len(rows) == 0 {
		return
	}
	type entry struct {
		node         *domain.WorkNode
		line, parent string
	}
	entries := make([]entry, len(rows))
	total, hint, bytes := 0, 0, 0
	for i, n := range rows {
		e := &entries[i]
		e.node, e.line = n, changeLine(n, d.zone, active)
		size := utf8.RuneCountInString(e.line) + 1
		cost := d.hintCost(n)
		hint = max(hint, cost)
		if e.line == "" || size+cost > updateRoom {
			e.line = "- [" + n.ID + "] (use work get)"
			d.omitted = true
			size = len(e.line) + 1
		}
		total += size
		bytes += len(e.line) + 1
		if len(n.Refs) == 1 && len(n.Includes) == 0 && strings.HasPrefix(n.Refs[0], "w_") && active[n.Refs[0]] {
			e.parent = n.Refs[0]
		}
	}
	if d.reserve(total, hint) {
		// The complete batch fits. Write it without measuring each line twice.
		d.body.Grow(bytes + updateMarkup)
		for _, e := range entries {
			d.appendLine(e.node.ID, e.line)
		}
		return
	}
	// Keep independent headings and convergences, then a representative
	// from each busy branch with a count of the *other* additions.
	counts := map[string]int{}
	for _, e := range entries {
		if e.parent != "" {
			counts[e.parent]++
			continue
		}
		if !d.line(e.node, e.line) {
			d.line(e.node, "- ["+e.node.ID+"] (use work get)")
		}
	}
	for _, e := range entries {
		count := counts[e.parent]
		if count == 0 {
			continue
		}
		delete(counts, e.parent)
		if count > 1 {
			prefix := "+"
			if sampled {
				prefix = "+≥"
			}
			e.line += fmt.Sprintf(" (%s%d new)", prefix, count-1)
		}
		if !d.line(e.node, e.line) {
			d.line(e.node, "- ["+e.node.ID+"] (use work get)")
		}
	}
}
