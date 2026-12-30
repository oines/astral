package persistence

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func rejectWork(t *testing.T, s *Store, cmd domain.WorkWrite) {
	t.Helper()
	before, err := s.WorkHead(t.Context(), workBot)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Update(t.Context(), func(tx *Tx) error { _, err := tx.WriteWork(t.Context(), workBot, cmd); return err })
	var de *domain.Error
	if !errors.As(err, &de) || de.Status < 400 || de.Status > 409 {
		t.Fatalf("expected rejection of %+v, got %v", cmd, err)
	}
	if head, err := s.WorkHead(t.Context(), workBot); err != nil || before != head {
		t.Fatalf("failed edit advanced head to %d from %d: %v", head, before, err)
	}
}

func edit(id string, p domain.WorkPatch) domain.WorkWrite {
	return domain.WorkWrite{Op: "update", Node: domain.WorkNode{ID: id}, Actor: "main", Patch: p}
}
func TestWorkGraphTopicVisibilityAndHistory(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		addGraph(t, s, "w_one")
		addGraph(t, s, "w_two")
		saveGraph(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{ID: "w_hidden", SessionID: "private", Title: "hidden"}})
		saveGraph(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{ID: "w_group", SessionID: "main", Title: "group", Includes: []string{"w_two", "w_hidden", "w_one", "w_two"}}})
		saveGraph(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{ID: "w_secret", SessionID: "private", Title: "secret", Includes: []string{"w_two"}}})
		q := domain.WorkQuery{Allowed: []string{"main"}}
		checkGraph(t, s, domain.WorkQuery{MemberOf: "w_two"}, "w_secret", "w_group")
		q.MemberOfIDs = []string{"w_one", "w_two"}
		checkGraph(t, s, q, "w_group")
		q.MemberOfIDs = []string{"w_hidden"}
		checkGraph(t, s, q)
		q.MemberOfIDs = nil
		q.Filter = "roots"
		checkGraph(t, s, q, "w_group")
		nodes, err := s.WorkNodes(ctx, workBot, q)
		if err != nil || !slices.Equal(nodes[0].Includes, []string{"w_two", "w_one"}) {
			t.Fatal(nodes, err)
		}
		var headers []WorkHeading
		if err := s.WorkHeadings(ctx, workBot, q, func(h WorkHeading) { headers = append(headers, h) }); err != nil || len(headers) != 1 || !slices.Equal(headers[0].Includes, []string{"w_two", "w_one"}) {
			t.Fatal(headers, err)
		}
		cmd := edit("w_group", domain.WorkPatch{RemoveIncludes: []string{"w_two"}, IfVersion: 1})
		cmd.Key = "drop"
		newVersion := saveGraph(t, s, cmd)[0]
		if !slices.Equal(newVersion.Includes, []string{"w_hidden", "w_one"}) || newVersion.Version != 2 {
			t.Fatal(newVersion)
		}
		if replay := saveGraph(t, s, cmd)[0]; replay.Revision != newVersion.Revision {
			t.Fatal(replay)
		}
		previous, err := s.WorkPrevious(ctx, workBot, "w_group", newVersion.Revision)
		if err != nil || previous.Version != 1 || previous.CreatedAt != newVersion.CreatedAt || !slices.Equal(previous.Includes, []string{"w_two", "w_hidden", "w_one"}) {
			t.Fatal(previous, err)
		}
		checkGraph(t, s, q, "w_group", "w_two")
		q.Limit, q.Offset = 1, 1
		headers = nil
		if err := s.WorkHeadings(ctx, workBot, q, func(h WorkHeading) { headers = append(headers, h) }); err != nil || len(headers) != 1 || headers[0].ID != "w_two" {
			t.Fatal(headers, err)
		}
		q.Limit, q.Offset = 0, 0
		q.At = previous.Revision
		checkGraph(t, s, q, "w_group")
		q.At = 0
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{"w_group"}})
		checkGraph(t, s, q, "w_two", "w_one")
		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: []string{"w_group"}})
		checkGraph(t, s, q, "w_group", "w_two")
		if err := s.Update(ctx, func(tx *Tx) error { return tx.PurgeSessionDeliveries(ctx, "private") }); err != nil {
			t.Fatal(err)
		}
		checkGraph(t, s, q, "w_group", "w_two")
		checkGraph(t, s, domain.WorkQuery{MemberOf: "w_two"})
	})
}
func TestWorkGraphUpdateVersionsAndCycles(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		a := addGraph(t, s, "w_a")
		b := addGraph(t, s, "w_b", "w_a")
		addGraph(t, s, "w_c")
		addGraph(t, s, "w_d", "w_c")
		before, after := "r_before", "r_after"
		if err := s.Update(ctx, func(tx *Tx) error {
			for i, id := range []string{before, after} {
				if err := tx.PutWorkSource(ctx, workBot, domain.WorkSource{ID: id, SessionID: "main", Kind: "report", CreatedAt: a.CreatedAt.Add(time.Duration(i*2-1) * time.Hour)}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		name := "corrected"
		for _, p := range []domain.WorkPatch{
			{Title: &name}, {Title: &name, IfVersion: 2}, {RemoveRefs: []string{"w_a"}}, {AddRefs: []string{"w_c"}}, {AddRefs: []string{after}},
			{AddRefs: []string{"w_b"}}, {AddIncludes: []string{"w_a"}}, {AddIncludes: []string{"w_b"}},
			{IfVersion: 1, AddRefs: []string{before}, RemoveRefs: []string{before}},
		} {
			rejectWork(t, s, edit("w_b", p))
		}
		rejectWork(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{SessionID: "main", Title: "bad", Refs: []string{"w_d"}, Includes: []string{"w_c"}}})
		cmd := edit("w_b", domain.WorkPatch{Title: &name, IfVersion: 1, AddIncludes: []string{"w_c"}, AddRefs: []string{before}})
		cmd.Key = "update"
		row := saveGraph(t, s, cmd)[0]
		if row.Title != name || row.CreatedAt != b.CreatedAt || row.Version != 2 || row.Actor != "main" || !slices.Equal(row.Refs, []string{"w_a", before}) {
			t.Fatal(row)
		}
		// w_a -> w_b -> w_c -> w_d mixes cause, membership and cause again.
		rejectWork(t, s, edit("w_d", domain.WorkPatch{AddIncludes: []string{"w_a"}}))
		rejectWork(t, s, edit("w_c", domain.WorkPatch{AddIncludes: []string{"w_b"}}))
		if rows := saveGraph(t, s, edit("w_b", domain.WorkPatch{AddRefs: []string{before}})); len(rows) != 0 {
			t.Fatal(rows)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{"w_c"}})
		checkGraph(t, s, domain.WorkQuery{Filter: "roots"}, "w_d", "w_a")
		rejectWork(t, s, edit("w_d", domain.WorkPatch{AddIncludes: []string{"w_a"}}))
		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: []string{"w_c"}})
		saveGraph(t, s, edit("w_b", domain.WorkPatch{RemoveIncludes: []string{"w_c"}, IfVersion: 2}))
		saveGraph(t, s, edit("w_d", domain.WorkPatch{AddIncludes: []string{"w_a"}}))
		rejectWork(t, s, edit("w_c", domain.WorkPatch{AddRefs: []string{"w_b"}}))
		replay := saveGraph(t, s, cmd)[0]
		if replay.Revision != row.Revision || !slices.Equal(replay.Includes, row.Includes) {
			t.Fatal(replay)
		}
	})
}
func TestWorkGraphEditPreservesRestrictions(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		saveGraph(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{ID: "w_private", SessionID: "private", Title: "hidden"}})
		addGraph(t, s, "w_a")
		addGraph(t, s, "w_b", "w_a")
		if err := s.Update(ctx, func(tx *Tx) error {
			return tx.PutWorkSource(ctx, workBot, domain.WorkSource{ID: "r_c", SessionID: "main", WorkID: "w_b", Kind: "report"})
		}); err != nil {
			t.Fatal(err)
		}
		addGraph(t, s, "w_d", "r_c")
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}}, "w_d", "w_b", "w_a")
		x := edit("w_a", domain.WorkPatch{AddRefs: []string{"w_private"}})
		x.Node.Dependencies = []string{"private"}
		saveGraph(t, s, x)
		saveGraph(t, s, edit("w_a", domain.WorkPatch{RemoveRefs: []string{"w_private"}, IfVersion: 2}))
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}})
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}, At: 4})
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"private", "main"}}, "w_a", "w_d", "w_b", "w_private")
	})
}

func TestWorkGraphMemberMigrationKeepsHistory(t *testing.T) {
	ctx := t.Context()
	dir, db := migrationFixtureAt(t, 8)
	execMigrationSQL(t, db, `INSERT INTO work_nodes(agent_id,id,revision,session_id,created_ns,archived,pinned,deleted,data)
		VALUES ('bot','w_old',1,'main',1,0,0,0,CAST('{"id":"w_old","title":"original","session_id":"main","version":1,"revision":1}' AS BLOB));
		INSERT INTO work_dependencies(agent_id,id,session_id) VALUES ('bot','w_old','main');`)
	if err := Migrate(ctx, dir); err != nil {
		t.Fatal(err)
	}
	s, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	old, err := s.WorkNode(ctx, workBot, "w_old")
	if err != nil || old.Title != "original" || old.Version != 1 || len(old.Includes) != 0 {
		t.Fatal(old, err)
	}
	w := saveGraph(t, s, domain.WorkWrite{Op: "add", Node: domain.WorkNode{SessionID: "main", Title: "new topic", Includes: []string{old.ID}}})[0]
	checkGraph(t, s, domain.WorkQuery{Filter: "roots"}, w.ID)
	checkGraph(t, s, domain.WorkQuery{At: 1, Filter: "roots"}, old.ID)
}

func TestWorkGraphConcurrentPatches(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		addGraph(t, s, "w_a")
		addGraph(t, s, "w_b")
		addGraph(t, s, "w_c")
		errs := make(chan error, 4)
		for _, id := range []string{"w_a", "w_b", "w_a", "w_b"} {
			go func() {
				errs <- s.Update(ctx, func(tx *Tx) error {
					_, err := tx.WriteWork(ctx, workBot, edit("w_c", domain.WorkPatch{AddIncludes: []string{id}}))
					return err
				})
			}()
		}
		for range cap(errs) {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
		n, err := s.WorkNode(ctx, workBot, "w_c")
		if err != nil || n.Version != 3 || len(n.Includes) != 2 || !slices.Contains(n.Includes, "w_a") || !slices.Contains(n.Includes, "w_b") {
			t.Fatal(n, err)
		}
		rejectWork(t, s, edit("w_c", domain.WorkPatch{RemoveIncludes: []string{"w_a"}, IfVersion: 2}))
	})
}
