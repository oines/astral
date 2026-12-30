package workgraph

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type graphFixture struct {
	t     testing.TB
	s     *Service
	store *persistence.Store
}

func graphTest(t testing.TB) *graphFixture {
	t.Helper()
	store, err := persistence.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := New(store, nil)
	t.Cleanup(func() { s.Close(); _ = store.Close() })
	g := &graphFixture{t, s, store}
	bot := domain.Agent{Meta: domain.Meta{ID: "bot"}, Name: "Bot"}
	if err = store.Save(t.Context(), "agents", &bot.Meta, &bot); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"one", "two", "private", "child", "group", "other-group"} {
		session := domain.Session{Meta: domain.Meta{ID: id}, AgentID: "bot", Source: "web", Private: id == "private"}
		if id == "child" {
			session.Source = "subagent"
			session.SubagentParentID = "one"
		}
		if strings.Contains(id, "group") {
			session.Source = "im"
			session.BindingID = id
		}
		if err = store.Save(t.Context(), "sessions", &session.Meta, &session); err != nil {
			t.Fatal(err)
		}
	}
	preferences := domain.Preferences{Timezone: "Asia/Shanghai"}
	meta := domain.Meta{ID: "owner"}
	if err = store.Save(t.Context(), "preferences", &meta, &preferences); err != nil {
		t.Fatal(err)
	}
	return g
}
func (g *graphFixture) add(session, title string, refs ...string) string {
	g.t.Helper()
	exec := domain.ID("call")
	result, err := g.s.Execute(g.t.Context(), "bot", session, exec, Args{Op: "add", Title: &title, Refs: &refs})
	if err != nil {
		g.t.Fatal(err)
	}
	return result.(map[string]any)["id"].(string)
}
func (g *graphFixture) project(session string, prev Projection, overview bool) (string, Projection) {
	g.t.Helper()
	text, p, err := g.s.Project(g.t.Context(), "bot", session, prev, overview, nil)
	if err != nil {
		g.t.Fatal(err)
	}
	if !overview && utf8.RuneCountInString(text) > updateChars {
		g.t.Fatalf("oversized context %s", text)
	}
	return text, p
}

func TestProjectionBudgetDatesAndStructure(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	base := time.Date(2026, 10, 31, 15, 58, 0, 0, time.UTC)
	err := g.store.Update(ctx, func(tx *persistence.Tx) error {
		for i, title := range []string{"录音整理", "校对", "第二天复核"} {
			n := domain.WorkNode{ID: fmt.Sprintf("w_%d", i), Title: title, Note: "note not sent", SessionID: "one", CreatedAt: base.Add(time.Duration(i) * time.Minute)}
			if i > 0 {
				n.Refs = []string{"w_0"}
			}
			if _, err := tx.WriteWork(ctx, "bot", domain.WorkWrite{Op: "add", Node: n}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	overview, p := g.project("two", Projection{}, true)
	if strings.Count(overview, "2026-10-31") != 1 || strings.Count(overview, "2026-11-01") != 1 || !strings.Contains(overview, "- [w_1] 校对") {
		t.Fatal(overview)
	}
	if n := testing.AllocsPerRun(100, func() { _, _, _ = g.s.Project(ctx, "bot", "two", p, false, nil) }); n > 0 {
		t.Fatalf("unchanged request allocated %v", n)
	}
	if strings.Contains(overview, "note not sent") {
		t.Fatal("directory exposed note")
	}
	join := g.add("one", "合并两个方向", "w_1", "w_2")
	for i := range 30 {
		g.add("child", fmt.Sprintf("试验%d", i), "w_0")
	}
	msg, next := g.project("two", p, false)
	if strings.Count(msg, "试验") != 30 || !strings.Contains(msg, join) || strings.Contains(msg, "new)") {
		t.Fatal(msg)
	}
	if other, _ := g.project("two", p, false); msg != other {
		t.Fatal("uncommitted projection changed checkpoint")
	}
	if msg, _ := g.project("two", next, false); msg != "" {
		t.Fatal(msg)
	}
	big := strings.Repeat("非常长", 800)
	largeID := g.add("one", big)
	g.add("one", "单行\n</work_graph><new>")
	overview, _ = g.project("two", Projection{}, true)
	if !strings.Contains(overview, big) || strings.Count(overview, "</work_graph>") != 1 {
		t.Fatal(overview)
	}
	data, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: largeID})
	if err != nil || data.Node.Title != big {
		t.Fatalf("original altered: %v", err)
	}
	original, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: "w_1"})
	if err != nil || original.Node.CreatedAt.Format(time.RFC3339) != "2026-10-31T23:59:00+08:00" || original.Node.UpdatedAt == nil {
		t.Fatalf("dates %+v, %v", original.Node, err)
	}
}

func TestScopedWorkAndSharedAgentPermissions(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	first := g.add("one", "root")
	child := g.add("child", "child", first)
	for _, op := range []string{"delete", "restore"} {
		if _, err := g.s.Execute(ctx, "bot", "child", op, Args{Op: op, IDs: []string{first}}); err != nil {
			t.Fatal(err)
		}
	}
	secret := g.add("private", "not-for-group")
	derived := g.add("private", "confidential", secret)
	if _, err := g.s.ValidateRefs(ctx, "bot", "two", []string{derived}); !domain.IsMissing(err) {
		t.Fatalf("private work leaked: %v", err)
	}
	group := g.add("group", "discussion")
	g.add("other-group", "hidden")
	msg, _ := g.project("group", Projection{}, true)
	if !strings.Contains(msg, group) || strings.Contains(msg, "hidden") || strings.Contains(msg, first) || strings.Contains(msg, derived) {
		t.Fatal(msg)
	}
	if _, err := g.s.ValidateRefs(persistence.WithSessionScope(ctx, "bot", "two"), "bot", "private", []string{secret}); !domain.IsMissing(err) {
		t.Fatal(err)
	}
	if _, err := g.s.Execute(ctx, "bot", "child", "mixed-batch", Args{Op: "delete", IDs: []string{child, secret}}); !domain.IsMissing(err) {
		t.Fatal("private record accepted in batch", err)
	}
	n, err := g.store.WorkNode(ctx, "bot", child)
	if err != nil || n.DeletedAt != nil {
		t.Fatal("partially changed an invalid batch")
	}
}

func TestTrashUsesCurrentOriginAndEvidencePermissions(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	origin := g.add("one", "sync · original")
	derived := g.add("two", "sync · depends on original", origin)
	own := g.add("two", "sync · independent")
	other := g.add("two", "sync · still active")
	if err := g.s.RecordSource(ctx, "bot", domain.WorkSource{ID: "r_report", SessionID: "two", Kind: "report", WorkID: own}); err != nil {
		t.Fatal(err)
	}
	page, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{own, origin, derived}})
	if err != nil {
		t.Fatal(err)
	}
	for _, action := range []WorkAction{{Op: "purge", IDs: []string{own}}, {Op: "clear", IfRevision: page.Revision}, {Op: "empty_trash", IfRevision: page.Revision}} {
		if _, err := g.s.Execute(ctx, "bot", "two", action.Op, Args{Op: action.Op, IDs: action.IDs}); err == nil {
			t.Fatalf("model accepted owner-only %s", action.Op)
		}
		if _, err := g.s.Manage(persistence.WithSessionScope(ctx, "bot", "two"), "bot", action); !domain.IsMissing(err) {
			t.Fatalf("session used owner-only %s: %v", action.Op, err)
		}
	}
	find := Args{Op: "find", Query: "sync", Trash: true, Limit: 1}
	first, err := g.s.readTool(ctx, "bot", "two", find)
	if err != nil || first.Next == "" {
		t.Fatalf("missing trash cursor: %+v %v", first, err)
	}
	stale := find
	stale.Cursor = first.Next
	active := stale
	active.Trash = false
	if _, err := g.s.readTool(ctx, "bot", "two", active); err == nil {
		t.Fatal("trash cursor was accepted by a normal search")
	}
	var session domain.Session
	if err := g.store.Get(ctx, "sessions", "one", &session); err != nil {
		t.Fatal(err)
	}
	session.Private = true
	if err := g.store.Save(ctx, "sessions", &session.Meta, &session); err != nil {
		t.Fatal(err)
	}
	if _, err := g.s.readTool(ctx, "bot", "two", stale); err == nil {
		t.Fatal("changed permissions did not invalidate the trash cursor")
	}
	visible, err := g.s.readTool(ctx, "bot", "two", find)
	if err != nil || len(visible.Items) != 1 || visible.Items[0].ID != own || visible.Items[0].DeletedAt == nil || visible.Next != "" {
		t.Fatalf("trash revealed an inaccessible origin or dependency: %+v %v", visible, err)
	}
	group, err := g.s.readTool(ctx, "bot", "group", find)
	if err != nil || len(group.Items) != 0 || group.Next != "" {
		t.Fatalf("IM session read outside its binding: %+v %v", group, err)
	}
	active.Cursor = ""
	ordinary, err := g.s.readTool(ctx, "bot", "two", active)
	if err != nil || len(ordinary.Items) != 1 || ordinary.Items[0].ID != other || ordinary.Next != "" {
		t.Fatalf("ordinary search included deleted work: %+v %v", ordinary, err)
	}
	for _, id := range []string{origin, derived} {
		if _, err := g.s.Execute(ctx, "bot", "two", "mixed-"+id, Args{Op: "restore", IDs: []string{own, id}}); !domain.IsMissing(err) {
			t.Fatalf("restored work without access to %s: %v", id, err)
		}
	}
	if _, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: own}); !domain.IsMissing(err) {
		t.Fatalf("failed batch restored accessible portion: %v", err)
	}
	if _, err := g.s.Resolve(ctx, "bot", "two", "r_report"); !domain.IsMissing(err) {
		t.Fatalf("deleted work still exposed its report: %v", err)
	}
	for _, op := range []string{"restore", "delete", "restore"} {
		exec := domain.ID("call")
		for range 2 {
			if _, err := g.s.Execute(ctx, "bot", "two", exec, Args{Op: op, IDs: []string{own}}); err != nil {
				t.Fatalf("%s or retry failed: %v", op, err)
			}
		}
	}
	if _, err := g.s.Resolve(ctx, "bot", "two", "r_report"); err != nil {
		t.Fatalf("restore lost original evidence: %v", err)
	}
	session.Private = false
	session.Deletion = &domain.SessionDeletion{RolloutID: "pending"}
	if err := g.store.Save(ctx, "sessions", &session.Meta, &session); err != nil {
		t.Fatal(err)
	}
	if _, err := g.s.Execute(ctx, "bot", "two", "pending", Args{Op: "restore", IDs: []string{derived}}); !domain.IsMissing(err) {
		t.Fatalf("restored work while its dependency was being erased: %v", err)
	}
}

func TestNoUserEditsAndNewJudgmentsPreserveEarlierWork(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	original := g.add("one", "first finding")
	for _, op := range []string{"pin", "unpin", "update", "preview", "branch", "archive", "recover", "trash"} {
		if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: op, IDs: []string{original}, IfRevision: 1}); err == nil {
			t.Fatalf("owner accepted %s", op)
		}
		if _, err := g.s.Execute(ctx, "bot", "one", "legacy-"+op, Args{Op: op, ID: original, IDs: []string{original}}); err == nil {
			t.Fatalf("model accepted %s", op)
		}
	}
	title := "new finding"
	result, err := g.s.Execute(ctx, "bot", "one", "reconsider", Args{Op: "add", Title: &title, Refs: &[]string{original}})
	if err != nil {
		t.Fatal(err)
	}
	page, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: original})
	if err != nil || page.Node.Title != "first finding" || len(page.Outputs) != 1 || page.Outputs[0].Title != title {
		t.Fatalf("unexpected correction %+v %v", page, err)
	}
	encoded, err := json.Marshal([]any{result, page})
	if err != nil || !strings.Contains(string(encoded), `"version":1`) || strings.Contains(string(encoded), `"pinned_at"`) {
		t.Fatalf("unexpected tool fields %s %v", encoded, err)
	}
}

func TestOwnerGraphSelectionAndPaging(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	a := g.add("one", "alpha")
	b := g.add("two", "beta")
	shared := g.add("one", "join", a, b)
	exclusive := g.add("one", "another direction", a)
	if err := g.s.RecordSource(ctx, "bot", domain.WorkSource{ID: "r_late", SessionID: "one", Kind: "report", WorkID: shared, CreatedAt: time.Now().Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	current, err := g.s.Owner(ctx, "bot", View{Anchor: shared})
	if err != nil || len(current.Nodes) != 3 || len(current.Sources) != 1 {
		t.Fatalf("joined window %+v %v", current, err)
	}
	act := WorkAction{Op: "delete", IDs: []string{a}, Key: "explicit", IfRevision: current.Revision}
	for range 2 {
		removed, err := g.s.Manage(ctx, "bot", act)
		if err != nil || !slices.Equal(removed.AffectedIDs, []string{a}) {
			t.Fatalf("unexpected deletion: %+v %v", removed, err)
		}
	}
	if _, err := g.s.ValidateRefs(ctx, "bot", "two", []string{b, shared, exclusive}); err != nil {
		t.Fatalf("deletion reached unselected work: %v", err)
	}
	if _, err = g.s.ValidateRefs(ctx, "bot", "two", []string{a}); !domain.IsMissing(err) {
		t.Fatal("trashed item can be cited")
	}
	if _, err = g.s.Manage(ctx, "bot", WorkAction{Op: "restore", IDs: []string{a}}); err != nil {
		t.Fatal(err)
	}
	selected, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{a, b, a}})
	if err != nil || len(selected.AffectedIDs) != 2 || !slices.Contains(selected.AffectedIDs, a) || !slices.Contains(selected.AffectedIDs, b) {
		t.Fatalf("wrong selection %+v, %v", selected, err)
	}
	if _, err := g.s.ValidateRefs(ctx, "bot", "two", []string{shared, exclusive}); err != nil {
		t.Fatalf("lost unselected work: %v", err)
	}
	first, err := g.s.Owner(ctx, "bot", View{Query: domain.WorkQuery{Limit: 1}})
	if err != nil || first.NextCursor == "" {
		t.Fatal(err)
	}
	g.add("two", "new")
	second, err := g.s.Owner(ctx, "bot", View{Query: domain.WorkQuery{Limit: 1}, Cursor: first.NextCursor})
	if err != nil || second.Revision != first.Revision || second.Nodes[0].ID == first.Nodes[0].ID {
		t.Fatalf("mixed snapshots %+v %v", second, err)
	}
	if _, err = g.s.Owner(ctx, "bot", View{Query: domain.WorkQuery{Filter: "trash", Limit: 1}, Cursor: first.NextCursor}); err == nil {
		t.Fatal("cursor crossed scope")
	}
}

func TestOwnerMapCursorBatchUndoAndChanges(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	const count = 503
	var ids []string
	err := g.store.Update(ctx, func(tx *persistence.Tx) error {
		for i := range count {
			n := domain.WorkNode{SessionID: "one", Title: fmt.Sprintf("topic %d", i), Note: "long note"}
			if i > 0 {
				n.Refs = []string{ids[i-1]}
			}
			rows, err := tx.WriteWork(ctx, "bot", domain.WorkWrite{Op: "add", Node: n})
			if err != nil {
				return err
			}
			ids = append(ids, rows[0].ID)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	active := View{Map: true, Query: domain.WorkQuery{Limit: 500}}
	first, err := g.s.Owner(ctx, "bot", active)
	if err != nil || len(first.Nodes) != 500 || first.NextCursor == "" || len(first.Sources) != 0 {
		t.Fatal(len(first.Nodes), err)
	}
	if _, err := g.s.Owner(ctx, "bot", View{Query: active.Query, Cursor: first.NextCursor}); err == nil {
		t.Fatal("map cursor accepted by full view")
	}
	if _, err := g.s.Owner(persistence.WithSessionScope(ctx, "bot", "one"), "bot", active); !domain.IsMissing(err) {
		t.Fatal("map exposed to session", err)
	}
	for _, n := range first.Nodes {
		if n.Note != "" || n.InputID != "" || n.Actor != "" || len(n.Refs) != 1 {
			t.Fatal(n)
		}
	}
	if checked, err := g.s.ValidateRefs(ctx, "bot", "two", ids); err != nil || !slices.Equal(checked, ids) {
		t.Fatal("cannot cite full selection", err)
	}
	remove := WorkAction{Op: "clear", IfRevision: first.Revision, Key: "clear"}
	removed, err := g.s.Manage(ctx, "bot", remove)
	if err != nil || len(removed.AffectedIDs) != count || len(removed.Nodes) != 0 {
		t.Fatal("incomplete clear receipt", err)
	}
	active.Cursor = first.NextCursor
	second, err := g.s.Owner(ctx, "bot", active)
	if err != nil || second.Revision != first.Revision || second.NextCursor != "" ||
		len(second.Nodes) != 3 || second.Nodes[0].ID != ids[2] || second.Nodes[2].ID != ids[0] {
		t.Fatal("missed original rows", second, err)
	}
	changes := View{Map: true, Query: domain.WorkQuery{Limit: 500, Since: first.Revision}}
	deleted, err := g.s.Owner(ctx, "bot", changes)
	if err != nil || len(deleted.Nodes) != 500 || deleted.NextCursor == "" {
		t.Fatal(len(deleted.Nodes), err)
	}
	for _, n := range deleted.Nodes {
		if n.DeletedAt == nil || n.Action != "clear" || n.DeleteBatch != first.Revision+1 {
			t.Fatal("multiple batch IDs for one clear", n)
		}
	}
	newID := g.add("one", "later")
	retry, err := g.s.Manage(ctx, "bot", remove)
	if err != nil || !slices.Equal(removed.AffectedIDs, retry.AffectedIDs) {
		t.Fatal("lost original selection on retry", err)
	}
	if p, err := g.s.Manage(ctx, "bot", WorkAction{Op: "restore", IDs: retry.AffectedIDs, IDsOnly: true}); err != nil || len(p.AffectedIDs) != count || len(p.Nodes) != 0 {
		t.Fatal("incomplete restore", err)
	}
	if refs, err := g.s.ValidateRefs(ctx, "bot", "two", append(ids, newID)); err != nil || len(refs) != count+1 {
		t.Fatal("clear or undo changed later work", err)
	}
}

func TestMapSelectionChecksPrivateAndRemovedEvidence(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	open := g.add("one", "open")
	hidden := g.add("private", "secret")
	ids := []string{open, hidden}
	if _, err := g.s.ValidateRefs(ctx, "bot", "two", ids); !domain.IsMissing(err) {
		t.Fatal("private selection", err)
	}
	if _, err := g.s.Execute(ctx, "bot", "two", "delete", Args{Op: "delete", IDs: ids}); !domain.IsMissing(err) {
		t.Fatal("private deletion", err)
	}
	session := domain.Session{}
	if err := g.store.Get(ctx, "sessions", "private", &session); err != nil {
		t.Fatal(err)
	}
	session.Deletion = &domain.SessionDeletion{RolloutID: "pending"}
	if err := g.store.Save(ctx, "sessions", &session.Meta, &session); err != nil {
		t.Fatal(err)
	}
	for _, v := range []View{{Map: true}, {Map: true, Query: domain.WorkQuery{Since: 2}, Watch: ids}} {
		if _, err := g.s.Owner(ctx, "bot", v); !domain.IsMissing(err) {
			t.Fatalf("read removed source through %+v: %v", v, err)
		}
	}
	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: ids}); !domain.IsMissing(err) {
		t.Fatal("removed source", err)
	}
	if _, err := g.s.ValidateRefs(ctx, "bot", "two", []string{open}); err != nil {
		t.Fatal("partial deletion", err)
	}
}

func TestHiddenChangesCachingAndLegacyAncestry(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	var parent string
	parent = "group"
	for _, id := range []string{"old-child", "old-grandchild"} {
		rec := domain.Session{Meta: domain.Meta{ID: id}, AgentID: "bot", Source: "subagent", SubagentParentID: parent}
		if err := g.store.Save(ctx, "sessions", &rec.Meta, &rec); err != nil {
			t.Fatal(err)
		}
		parent = id
	}
	pub := g.add("one", "local")
	topic := g.add("group", "bound")
	m, _ := g.project(parent, Projection{}, true)
	if strings.Contains(m, pub) || !strings.Contains(m, topic) {
		t.Fatal("legacy descendant scope changed", m)
	}
	if _, err := g.s.ValidateRefs(ctx, "bot", parent, []string{pub}); !domain.IsMissing(err) {
		t.Fatal("IM descendant read outside binding")
	}
	_, checkpoint := g.project("two", Projection{}, true)
	private := g.add("private", "hidden")
	msg, _ := g.project("two", checkpoint, false)
	if msg != "" {
		t.Fatal("unexpected private title", msg)
	}
	for range 100 {
		if msg, _ = g.project("two", checkpoint, false); msg != "" {
			t.Fatal(msg)
		}
	}
	var record domain.Session
	if err := g.store.Get(ctx, "sessions", "private", &record); err != nil {
		t.Fatal(err)
	}
	record.Private = false
	if err := g.store.Save(ctx, "sessions", &record.Meta, &record); err != nil {
		t.Fatal(err)
	}
	if msg, _ = g.project("two", checkpoint, false); !strings.Contains(msg, private) {
		t.Fatalf("old negative lookup after new grant: %q", msg)
	}
}

func TestOversizedDirectoryKeepsJoinsAndPaging(t *testing.T) {
	g := graphTest(t)
	first := g.add("one", "first")
	second := g.add("one", "second")
	_, p := g.project("two", Projection{}, true)
	join := g.add("child", "joined", first, second)
	for i := range 104 {
		g.add("one", fmt.Sprintf("parallel %d", i), second)
	}
	delta, _ := g.project("two", p, false)
	if !strings.Contains(delta, join) || !strings.Contains(delta, "parallel 103") || !strings.Contains(delta, "new)") {
		t.Fatal(delta)
	}
	for i := range 75 {
		g.add("one", fmt.Sprintf("记录 %d 开发验证", i))
	}
	msg, _ := g.project("two", Projection{}, true)
	if !strings.HasSuffix(msg, "</work_graph>") || !strings.Contains(msg, "开发验证") {
		t.Fatal(msg)
	}
	for _, line := range strings.Split(msg, "\n") {
		if strings.Contains(line, "记录") && !strings.Contains(line, "开发验证") {
			t.Fatal("truncated title", line)
		}
	}
	ctx := t.Context()
	q := Args{Op: "find", Query: "开发验证", Limit: 20}
	all := map[string]bool{}
	for {
		page, err := g.s.readTool(ctx, "bot", "two", q)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range page.Items {
			if all[n.ID] {
				t.Fatal("duplicate")
			}
			all[n.ID] = true
		}
		if page.Next == "" {
			break
		}
		q.Cursor = page.Next
	}
	if len(all) != 75 {
		t.Fatal(len(all))
	}
	q.Query = "different"
	if _, err := g.s.readTool(ctx, "bot", "two", q); err == nil {
		t.Fatal("query mismatch accepted")
	}
}

func TestOversizedTitleKeepsAddressAndReferencedParentVisibility(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	title := strings.Repeat("校验原始文件📌", 1800)
	first := g.add("one", title)
	snapshot, p := g.project("two", Projection{}, true)
	if !strings.Contains(snapshot, first) || strings.Contains(snapshot, moreHint) || !strings.Contains(snapshot, title) {
		t.Fatalf("incomplete overview: %q", snapshot)
	}
	second := g.add("one", title)
	change, _ := g.project("two", p, false)
	if !strings.Contains(change, second) || !strings.Contains(change, moreHint) || strings.Contains(change, "校验") {
		t.Fatalf("lost oversized increment: %q", change)
	}
	join := g.add("one", "合并", first, second)
	get, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: join})
	if err != nil || !slices.Equal(get.Node.Refs, []string{first, second}) {
		t.Fatalf("author order lost: %v %+v", err, get.Node)
	}
	if _, err = g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{first}}); err != nil {
		t.Fatal(err)
	}
	page, err := g.s.readTool(ctx, "bot", "two", Args{Op: "overview"})
	if err != nil || len(page.Items) != 2 || page.Items[1].ID != join || !slices.Equal(page.Items[1].Refs, []string{second}) {
		t.Fatalf("deleted record in overview: %v", err)
	}
}

func TestDeleteAndRestoreDuringFanout(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	first := g.add("one", "保留原始输入")
	parent := g.add("one", "双端同步")
	_, p := g.project("two", Projection{}, true)
	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{first}}); err != nil {
		t.Fatal(err)
	}
	for i := range 120 {
		g.add("child", fmt.Sprintf("并行验收 %d", i), parent)
	}
	msg, p := g.project("two", p, false)
	if !strings.Contains(msg, "Prior directory changed") || strings.Contains(msg, "保留原始输入") {
		t.Fatal(msg)
	}
	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "restore", IDs: []string{first}}); err != nil {
		t.Fatal(err)
	}
	msg, next := g.project("two", p, false)
	if !strings.Contains(msg, first) || !strings.Contains(msg, "restored") {
		t.Fatal(msg)
	}
	if repeat, _ := g.project("two", next, false); repeat != "" {
		t.Fatalf("repeated notice: %s", repeat)
	}
}

func TestUnboundedRootDirectoryAndTwoThousandCharacterDelta(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	first := g.add("one", "最早的工作")
	for i := range 220 {
		g.add("one", fmt.Sprintf("独立项目 %03d", i))
	}
	hidden := g.add("private", "不可见")
	deleted := g.add("one", "已删除")
	if _, err := g.s.Manage(ctx, "bot", WorkAction{Op: "delete", IDs: []string{deleted}}); err != nil {
		t.Fatal(err)
	}
	text, p := g.project("two", Projection{}, true)
	if strings.Count(text, "# [") != 221 || !strings.Contains(text, first) ||
		strings.Contains(text, hidden) || strings.Contains(text, deleted) || strings.Contains(text, moreHint) {
		t.Fatalf("wrong directory: %d headings", strings.Count(text, "# ["))
	}
	title := strings.Repeat("复核📌", 580)
	g.add("one", title)
	delta, next := g.project("two", p, false)
	if chars := utf8.RuneCountInString(delta); chars <= 800 || chars > 2000 || !strings.Contains(delta, title) {
		t.Fatalf("expected full title inside 2,000 characters, got %d characters", chars)
	}
	for i := range 100 {
		g.add("one", fmt.Sprintf("项目 %03d %s", i, strings.Repeat("💻", 12)))
	}
	delta, _ = g.project("two", next, false)
	if chars := utf8.RuneCountInString(delta); chars < 1900 || chars > 2000 || !strings.Contains(delta, moreHint) || !strings.HasSuffix(delta, "</work_graph_update>") {
		t.Fatalf("bad overflow at %d characters", chars)
	}
}

func TestWorkIDReplayAcrossNumberingChange(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	legacy := domain.WorkNode{
		ID: AnchorID("w", "one", "legacy"), SessionID: "one", ExecutionID: "legacy",
		Title: "先前的工作", Dependencies: []string{"one"},
	}
	// Reproduce an already committed long-ID node and the original receipt.
	if err := g.store.Update(ctx, func(tx *persistence.Tx) error {
		_, err := tx.WriteWork(ctx, "bot", domain.WorkWrite{Op: "add", Actor: "one", Key: "create/" + legacy.ID, Digest: digest(legacy), Node: legacy})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	result, err := g.s.Execute(ctx, "bot", "one", "legacy", Args{Op: "add", Title: &legacy.Title})
	if err != nil || result.(map[string]any)["id"] != legacy.ID {
		t.Fatalf("legacy receipt: %v %v", result, err)
	}
	first := g.add("one", "接续工作", legacy.ID)
	if first != "w_1" {
		t.Fatalf("first short ID: %s", first)
	}
	got, err := g.s.readTool(ctx, "bot", "two", Args{Op: "get", ID: first})
	if err != nil || len(got.Inputs) != 1 || got.Inputs[0].ID != legacy.ID {
		t.Fatalf("legacy edge: %v %v", got, err)
	}
	// A similarly named custom tool must not attach its receipt to an
	// unrelated short work ID.
	err = g.s.RecordSource(ctx, "bot", domain.WorkSource{ID: "e_bad", Kind: "entry", SessionID: "one", ExecutionID: "another-call", WorkID: first})
	if !domain.IsMissing(err) {
		t.Fatalf("mismatched creation receipt was accepted: %v", err)
	}
}

func TestGraphDeleteAndRestoreOnlyExplicitIDs(t *testing.T) {
	g := graphTest(t)
	ctx := t.Context()
	parent := g.add("one", "project")
	child := g.add("child", "result", parent)
	title := "collected later"
	group := g.apply("one", "collect", Args{Op: "add", Title: &title, Includes: []string{parent, child}})["id"].(string)
	del := Args{Op: "delete", IDs: []string{group, parent}}
	for range 2 {
		changed := g.apply("one", "delete", del)["changed"].([]string)
		if !slices.Equal(changed, []string{group, parent}) {
			t.Fatalf("unexpected removal: %v", changed)
		}
	}
	if _, err := g.s.ValidateRefs(ctx, "bot", "one", []string{child}); err != nil {
		t.Fatalf("member or downstream work was removed: %v", err)
	}
	restored := g.apply("one", "restore", Args{Op: "restore", IDs: []string{parent}})["changed"].([]string)
	if !slices.Equal(restored, []string{parent}) {
		t.Fatalf("restored unrelated items: %v", restored)
	}
	visible, err := g.s.readTool(ctx, "bot", "one", Args{Op: "get", ID: child})
	if err != nil || len(visible.Inputs) != 1 || visible.Inputs[0].ID != parent || len(visible.Topics) != 0 {
		t.Fatalf("unexpected links after restore: %+v, %v", visible, err)
	}
	trash, err := g.s.Owner(ctx, "bot", View{Query: domain.WorkQuery{Filter: "trash"}})
	if err != nil || len(trash.Nodes) != 1 || trash.Nodes[0].ID != group {
		t.Fatalf("remaining trash: %+v, %v", trash, err)
	}
}
