package workgraph

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/oines/astral/internal/domain"
)

func (g *graphFixture) apply(session, key string, a Args) map[string]any {
	g.t.Helper()
	result, err := g.s.Execute(g.t.Context(), "bot", session, key, a)
	if err != nil {
		g.t.Fatal(err)
	}
	return result.(map[string]any)
}

func TestEditKeepsOriginAndRepairsCurrentProjection(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	before := g.add("one", "first")
	alt := g.add("one", "alternative")
	id := g.add("one", "typo", before)
	old, _ := g.store.WorkNode(ctx, "bot", id)
	_, p := g.project("two", Projection{}, true)
	title, note := "corrected", "new note"
	edit := Args{Op: "update", ID: id, IfVersion: 1, Title: &title, Note: &note, RemoveRefs: []string{before}, AddRefs: []string{alt}}
	receipt := g.apply("child", "edit", edit)
	if !reflect.DeepEqual(receipt["added_refs"], []string{alt}) || !reflect.DeepEqual(receipt["removed_refs"], []string{before}) {
		t.Fatal(receipt)
	}
	current, err := g.store.WorkNode(ctx, "bot", id)
	if err != nil || current.CreatedAt != old.CreatedAt || current.ExecutionID != old.ExecutionID || current.SessionID != old.SessionID || current.Actor != "child" || current.Version != 2 {
		t.Fatal(current, err)
	}
	prev, err := g.store.WorkPrevious(ctx, "bot", id, current.Revision)
	if err != nil || prev.Title != old.Title || !slices.Equal(prev.Refs, old.Refs) {
		t.Fatal(prev, err)
	}
	msg, next, err := g.s.Project(ctx, "bot", "two", p, false, []string{id})
	if err != nil || !strings.Contains(msg, "Updated ["+id+"] corrected") || !strings.Contains(msg, alt) || strings.Contains(msg, before) || strings.Contains(msg, note) {
		t.Fatal(msg, err)
	}
	if again, _ := g.project("two", next, false); again != "" {
		t.Fatal(again)
	}
	if _, err = g.s.Execute(ctx, "bot", "child", "conflict", edit); err == nil {
		t.Fatal("stale version accepted")
	}
	patch := Args{Op: "update", ID: id, AddRefs: []string{before}}
	g.apply("two", "append", patch)
	if again := g.apply("child", "edit", edit); !reflect.DeepEqual(again, receipt) {
		t.Fatal(again, receipt)
	}
	if duplicate := g.apply("one", "duplicate", patch); duplicate["changed"] != false {
		t.Fatal(duplicate)
	}
	later := g.add("one", "later")
	for _, invalid := range []Args{
		{Op: "update", ID: id, AddRefs: []string{later}},
		{Op: "update", ID: id, AddRefs: []string{id}},
		{Op: "update", ID: id, RemoveRefs: []string{alt}},
		{Op: "update", ID: id, Title: &title},
		{Op: "update", ID: id, IfVersion: 3, AddRefs: []string{alt}, RemoveRefs: []string{alt}},
	} {
		if _, err := g.s.Execute(ctx, "bot", "one", domain.ID("edit"), invalid); err == nil {
			t.Fatalf("accepted %+v", invalid)
		}
	}
	empty := ""
	g.apply("one", "clear-note", Args{Op: "update", ID: id, Note: &empty, IfVersion: 3})
	detail, err := g.s.readTool(ctx, "bot", "one", Args{Op: "get", ID: id})
	if err != nil || detail.Node.Note != "" || detail.Node.Version != 4 || !strings.Contains(ModelText("get", detail), "corrected · v4") {
		t.Fatal(detail, err)
	}
}

func TestRetrospectiveMembershipScopesAndOwnerFocus(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	a := g.add("one", "Alpha")
	b := g.add("one", "Beta")
	c := g.add("one", "Gamma", a, b)
	topic := "Astral"
	group := g.apply("one", "collect", Args{Op: "add", Title: &topic, Includes: []string{a, b, a}})["id"].(string)
	txt, p := g.project("two", Projection{}, true)
	if strings.Count(txt, "# [") != 1 || strings.Count(txt, "(member)") != 2 || strings.Count(txt, "Gamma") != 1 || !strings.Contains(txt, "based on: "+b) {
		t.Fatal(txt)
	}
	node, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: a})
	if err != nil || len(node.Topics) != 1 || node.Topics[0].ID != group || len(node.Inputs) != 0 || len(node.Outputs) != 1 {
		t.Fatal(node, err)
	}
	for _, anchor := range []string{a, group} {
		owner, err := g.s.Owner(ctx, "bot", View{Anchor: anchor})
		if err != nil || len(owner.Nodes) != 3 {
			t.Fatal(anchor, owner, err)
		}
	}
	// Membership alone cannot be inverted into causation, and must not
	// create a mixed cycle through another member.
	if _, err = g.s.Execute(ctx, "bot", "one", "cycle", Args{Op: "update", ID: c, AddIncludes: []string{group}}); err == nil {
		t.Fatal("mixed cycle accepted")
	}
	g.apply("one", "detach", Args{Op: "update", ID: group, IfVersion: 1, RemoveIncludes: []string{b}})
	delta, _ := g.project("two", p, false)
	if !strings.Contains(delta, "members: ["+a+"]") || strings.Contains(delta, b) {
		t.Fatal(delta)
	}
	independent := g.add("one", "Visible")
	secret := "Confidential"
	private := g.apply("private", "collect", Args{Op: "add", Title: &secret, Includes: []string{independent}})["id"].(string)
	for _, op := range []string{"get", "overview"} {
		data, err := g.s.readTool(ctx, "bot", "two", Args{Op: op, ID: independent})
		msg := ModelText(op, data)
		if err != nil || !strings.Contains(msg, "Visible") || strings.Contains(msg, private) || strings.Contains(msg, secret) {
			t.Fatal(msg, err)
		}
	}
	snap, _ := g.project("two", Projection{}, true)
	if strings.Contains(snap, private) || !strings.Contains(snap, "# ["+independent+"]") {
		t.Fatal(snap)
	}
	if _, err = g.s.Execute(ctx, "bot", "two", "denied", Args{Op: "update", ID: group, AddIncludes: []string{b, private}}); !domain.IsMissing(err) {
		t.Fatal(err)
	}
	get, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: group})
	if err != nil || len(get.Members) != 1 || get.Members[0].ID != a {
		t.Fatal(get, err)
	}
	g.apply("one", "delete", Args{Op: "delete", IDs: []string{group}})
	if txt, _ = g.project("two", Projection{}, true); strings.Contains(txt, group) || !strings.Contains(txt, "# ["+a+"]") {
		t.Fatal(txt)
	}
	g.apply("one", "restore", Args{Op: "restore", IDs: []string{group}})
	if txt, _ = g.project("two", Projection{}, true); !strings.Contains(txt, group) || !strings.Contains(txt, "(member)") {
		t.Fatal(txt)
	}
}

func TestScopedOverviewDepthPaginationAndSingleFinding(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	root := g.add("one", "root")
	_, p := g.project("two", Projection{}, true)
	a := g.add("one", "lasting finding", root)
	msg, _ := g.project("two", p, false)
	if !strings.Contains(msg, "["+a+"] lasting finding") || !strings.Contains(msg, "based on: "+root) || strings.Contains(msg, "+1 new") {
		t.Fatal(msg)
	}
	b := g.add("one", "other direction", root)
	joined := g.add("one", "convergence", a, b)
	g.add("one", "deep", joined)
	g.add("one", "unrelated")
	for depth, want := range []int{1, 3, 4, 5} {
		args := Args{Op: "overview", ID: root, Depth: &depth, Limit: 2}
		visited := map[string]bool{}
		for {
			page, err := g.s.readTool(ctx, "bot", "two", args)
			if err != nil {
				t.Fatal(err)
			}
			text := ModelText("overview", page)
			if strings.Contains(text, "unrelated") || len(page.Items) > args.Limit {
				t.Fatal(text)
			}
			for _, v := range page.Items {
				if visited[v.ID] || !strings.Contains(text, v.Title) {
					t.Fatal(text)
				}
				visited[v.ID] = true
			}
			if page.Next == "" {
				break
			}
			args.Cursor = page.Next
		}
		if len(visited) != want {
			t.Fatal(depth, visited)
		}
	}
	// A member can remain visible after the parent loses access. The
	// reverse cannot reveal a hidden member through pagination or counts.
	x := g.add("two", "private later")
	g.apply("one", "include", Args{Op: "update", ID: root, AddIncludes: []string{x}})
	var sess domain.Session
	if err := g.store.Get(ctx, "sessions", "two", &sess); err != nil {
		t.Fatal(err)
	}
	sess.Private = true
	if err := g.store.Save(ctx, "sessions", &sess.Meta, &sess); err != nil {
		t.Fatal(err)
	}
	page, err := g.s.readTool(ctx, "bot", "one", Args{Op: "get", ID: root})
	raw, _ := json.Marshal(page)
	if err != nil || strings.Contains(string(raw), x) || len(page.Members) != 0 {
		t.Fatal(string(raw), err)
	}
}

func TestScopedMemberAlsoCitesTopic(t *testing.T) {
	g := graphTest(t)
	root := g.add("one", "Topic")
	work := g.add("one", "Finding", root)
	g.apply("one", "include", Args{Op: "update", ID: root, AddIncludes: []string{work}})
	text, _ := g.project("two", Projection{}, true)
	page, err := g.s.readTool(t.Context(), "bot", "two", Args{Op: "overview", ID: root})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{text, ModelText("overview", page)} {
		if strings.Contains(m, "(+1)") || !strings.Contains(m, "(member)") || !strings.Contains(m, "(based on: "+root+")") {
			t.Fatal(m)
		}
	}
}
