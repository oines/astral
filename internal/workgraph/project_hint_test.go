package workgraph

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
)

func TestOtherSessionHintOnlyForProjectedChanges(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	const hint = "Updates from other sessions. Ignore unless relevant to your current task."
	const prefix = "<work_graph_update>\n" + hint + "\n\n"
	local := g.add("one", "local")
	g.add("two", "existing")
	full, p := g.project("one", Projection{}, true)
	if !strings.Contains(full, "existing") || strings.Contains(full, hint) {
		t.Fatal(full)
	}

	g.add("one", "own creation")
	g.add("private", "hidden")
	if msg, _ := g.project("one", p, false); msg != "" {
		t.Fatalf("hidden or already known changes generated a hint: %q", msg)
	}

	// A manual change to this session's work is visible but not foreign.
	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{local}}); err != nil {
		t.Fatal(err)
	}
	known := g.add("two", "already delivered")
	msg, p, err := g.s.Project(ctx, "bot", "one", p, false, []string{known})
	if err != nil || !strings.Contains(msg, "Prior directory changed") || strings.Contains(msg, hint) || strings.Contains(msg, known) {
		t.Fatal(msg, err)
	}

	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "restore", IDs: []string{local}}); err != nil {
		t.Fatal(err)
	}
	g.add("two", "new direction")
	g.add("child", "finding")
	msg, p = g.project("one", p, false)
	if !strings.HasPrefix(msg, prefix) || strings.Count(msg, hint) != 1 ||
		!strings.Contains(msg, "restored") || !strings.Contains(msg, "new direction") || !strings.Contains(msg, "finding") {
		t.Fatalf("mixed delta: %s", msg)
	}

	// A different session corrected the same original record.
	title := "fixed by child"
	g.apply("child", "correction", Args{Op: "update", ID: local, IfVersion: 3, Title: &title})
	msg, p = g.project("one", p, false)
	if !strings.HasPrefix(msg, prefix) || !strings.Contains(msg, title) {
		t.Fatal(msg)
	}
	if snapshot, _ := g.project("one", p, true); strings.Contains(snapshot, hint) || !strings.Contains(snapshot, title) {
		t.Fatalf("reset snapshot: %q", snapshot)
	}
}

func TestOtherSessionHintFitsOversizeCorrection(t *testing.T) {
	g := graphTest(t)
	id := g.add("one", "draft")
	_, p := g.project("one", Projection{}, true)
	// The correction fits on its own but would overflow with the hint.
	n := &domain.WorkNode{ID: id, Action: "update", Version: 2}
	title := strings.Repeat("界", updateRoom-utf8.RuneCountInString(changeLine(n, time.UTC, nil))-1)
	g.apply("two", "correction", Args{Op: "update", ID: id, IfVersion: 1, Title: &title})
	msg, next := g.project("one", p, false)
	if !strings.HasPrefix(msg, "<work_graph_update>\n"+otherSessionHint) ||
		!strings.Contains(msg, "["+id+"] updated (use work get)") ||
		!strings.Contains(msg, moreHint) || next.Revision <= p.Revision {
		t.Fatalf("lost oversized correction: %q", msg)
	}
	if repeat, _ := g.project("one", next, false); repeat != "" {
		t.Fatalf("repeated skipped correction: %q", repeat)
	}
}

func TestDeferredChangeDoesNotLabelLocalNotices(t *testing.T) {
	d := newDirectory(false, "one")
	local := &domain.WorkNode{ID: "w_1", Actor: "owner", SessionID: "one"}
	foreign := &domain.WorkNode{ID: "w_2", Actor: "two", SessionID: "two"}
	if !d.line(local, strings.Repeat("字", updateRoom-1)) || d.line(foreign, "later") {
		t.Fatal("unexpected charge for an omitted hint")
	}
	msg := d.render()
	if strings.Contains(msg, otherSessionHint) || utf8.RuneCountInString(msg) != updateChars {
		t.Fatalf("only local changes made it into the update: %q", msg)
	}
}
