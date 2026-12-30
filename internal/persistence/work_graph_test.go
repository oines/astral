package persistence

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

const workBot = "bot"

func saveGraph(t *testing.T, s *Store, cmd domain.WorkWrite) []domain.WorkNode {
	t.Helper()
	var result []domain.WorkNode
	err := s.Update(t.Context(), func(tx *Tx) error {
		var e error
		result, e = tx.WriteWork(t.Context(), workBot, cmd)
		return e
	})
	if err != nil {
		t.Fatalf("%s %v: %v", cmd.Op, cmd.IDs, err)
	}
	return result
}
func addGraph(t *testing.T, s *Store, id string, refs ...string) domain.WorkNode {
	t.Helper()
	return saveGraph(t, s, domain.WorkWrite{Op: "add", Key: "add/" + id, Node: domain.WorkNode{ID: id, SessionID: "main", Title: "供应商 " + id, Refs: refs}})[0]
}
func checkGraph(t *testing.T, s *Store, q domain.WorkQuery, ids ...string) {
	t.Helper()
	got, err := s.WorkNodes(t.Context(), workBot, q)
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, n := range got {
		keys = append(keys, n.ID)
	}
	if !slices.Equal(keys, ids) {
		t.Fatalf("query %+v returned %v, want %v", q, keys, ids)
	}
	if q.Limit == 0 && q.Offset == 0 {
		if count, err := s.WorkCount(t.Context(), workBot, q); err != nil || count != len(ids) {
			t.Fatalf("count %d instead of %d: %v", count, len(ids), err)
		}
	}
}

func TestWorkGraphVersionAndAccess(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		watcher := s.Watch(ChangeKey{Kind: WorkGraphKind, ID: workBot})
		defer watcher.Close()
		a := addGraph(t, s, "w_a")
		addGraph(t, s, "w_b", "w_a")
		addGraph(t, s, "w_c", "w_b")
		if repeated := addGraph(t, s, "w_a"); repeated.Revision != a.Revision || watcher.Version() != 3 {
			t.Fatal("same creation was written twice")
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "roots"}, "w_a")
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{}})
		checkGraph(t, s, domain.WorkQuery{IDs: []string{}})
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}, Search: "供应商 W_", Limit: 1, Offset: 1}, "w_b")
		checkGraph(t, s, domain.WorkQuery{SessionID: "main", Ref: "w_b"}, "w_c")
		checkGraph(t, s, domain.WorkQuery{Targets: []string{"w_a", "w_b"}}, "w_c", "w_b")
		checkGraph(t, s, domain.WorkQuery{Since: a.Revision}, "w_c", "w_b")
		if err := s.Update(ctx, func(tx *Tx) error {
			_, err := tx.WriteWork(ctx, workBot, domain.WorkWrite{Op: "delete", IDs: []string{"w_a", "missing"}})
			return err
		}); !domain.IsMissing(err) {
			t.Fatal("invalid batch accepted", err)
		}
		batch := domain.WorkWrite{Op: "delete", IDs: []string{"w_b", "w_c"}, Key: "batch"}
		deleted := saveGraph(t, s, batch)
		checkGraph(t, s, domain.WorkQuery{Filter: "active"}, "w_a")
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"}, "w_b", "w_c")
		checkGraph(t, s, domain.WorkQuery{Filter: "trash", At: 3})
		checkGraph(t, s, domain.WorkQuery{Filter: "changes", History: true, IDs: []string{"w_b"}}, "w_b", "w_b")
		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: batch.IDs})
		if replay := saveGraph(t, s, batch); replay[0].DeletedAt == nil || replay[0].Revision != deleted[0].Revision {
			t.Fatalf("wrong replay: %+v", replay)
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "overview"}, "w_c", "w_b", "w_a")
		if err := s.Update(ctx, func(tx *Tx) error {
			batch.IDs = []string{"w_a"}
			_, err := tx.WriteWork(ctx, workBot, batch)
			return err
		}); err == nil {
			t.Fatal("conflicting operation key accepted")
		}
		for _, op := range []string{"archive", "trash", "recover"} {
			if err := s.Update(ctx, func(tx *Tx) error {
				_, err := tx.WriteWork(ctx, workBot, domain.WorkWrite{Op: op, IDs: []string{"w_a"}})
				return err
			}); err == nil {
				t.Fatalf("obsolete action %q accepted", op)
			}
		}
		if _, err := s.WorkNodes(ctx, workBot, domain.WorkQuery{Filter: "archived"}); err == nil {
			t.Fatal("obsolete filter accepted")
		}
	})
}

func TestWorkGraphLegacyArchive(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		addGraph(t, s, "w_a")
		b := addGraph(t, s, "w_b", "w_a")
		addGraph(t, s, "w_c", "w_b")
		if err := s.Update(ctx, func(tx *Tx) error {
			for _, id := range []string{"w_b", "w_c"} {
				if err := tx.PutWorkSource(ctx, workBot, domain.WorkSource{ID: "r_" + id, Kind: "report", SessionID: "main", WorkID: id}); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		// Reproduce the previous writer: an archived revision with a private
		// reason restricted all versions, dependents and derived sources.
		ids := []string{b.ID}
		n := saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: ids})[0]
		archivedAt := n.DeletedAt
		n.DeletedAt, n.Action, n.Actor = nil, "archive", "private"
		raw, err := json.Marshal(struct {
			domain.WorkNode
			ArchivedAt *time.Time `json:"archived_at"`
			Reason     string     `json:"reason"`
		}{n, archivedAt, "private reason"})
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Update(ctx, func(tx *Tx) error {
			key := ChangeKey{Kind: WorkGraphKind, ID: workBot}
			w := s.workSQL()
			if _, err := tx.execKey(ctx, key, "UPDATE "+w.nodes+" SET archived=1,deleted=0,data=$3 WHERE "+
				w.scope("")+"agent_id=$1 AND revision=$2", workBot, n.Revision, raw); err != nil {
				return err
			}
			return tx.indexWork(ctx, key, b.ID, n.Revision, nil, []string{"private"}, n.Dependencies)
		}); err != nil {
			t.Fatal(err)
		}

		for _, filter := range []string{"", "all", "active", "overview"} {
			checkGraph(t, s, domain.WorkQuery{Filter: filter}, "w_c", "w_a")
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "roots"}, "w_c", "w_a")
		checkGraph(t, s, domain.WorkQuery{Search: b.Title})
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"}, b.ID)
		checkGraph(t, s, domain.WorkQuery{Filter: "trash", Allowed: []string{"main"}})
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}, At: 3}, "w_a")
		legacy, err := s.WorkNode(ctx, workBot, b.ID)
		if err != nil || legacy.DeletedAt == nil || !legacy.DeletedAt.Equal(*archivedAt) || legacy.Action != "delete" {
			t.Fatalf("legacy archive not in trash: %+v %v", legacy, err)
		}
		if _, err := s.WorkSource(ctx, workBot, "r_w_b"); !domain.IsMissing(err) {
			t.Fatal("archived source visible by ID", err)
		}
		if items, err := s.WorkSources(ctx, workBot, domain.WorkQuery{Allowed: []string{"main"}}); err != nil || len(items) > 0 {
			t.Fatalf("leaked derived source %+v %v", items, err)
		}
		if counts, err := s.WorkCounts(ctx, workBot, []string{"main"}, []string{"w_a", "w_b"}); err != nil || len(counts) != 0 {
			t.Fatalf("leaked counts %v: %v", counts, err)
		}

		restored := saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: ids})[0]
		if restored.DeletedAt != nil || restored.Title != b.Title || !slices.Equal(restored.Refs, b.Refs) {
			t.Fatalf("restore changed original work: %+v", restored)
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"})
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main"}}, "w_a")
		checkGraph(t, s, domain.WorkQuery{Allowed: []string{"main", "private"}}, b.ID, "w_c", "w_a")
		checkGraph(t, s, domain.WorkQuery{Ref: "w_a"}, b.ID)
		checkGraph(t, s, domain.WorkQuery{At: 3, Ref: "w_a"}, b.ID)
		if counts, err := s.WorkCounts(ctx, workBot, nil, []string{"w_a", "w_b"}); err != nil || counts["w_a"] != 1 || counts["w_b"] != 1 {
			t.Fatalf("counts %v: %v", counts, err)
		}
		if sources, err := s.WorkSources(ctx, workBot, domain.WorkQuery{WorkID: b.ID}); err != nil || len(sources) != 1 {
			t.Fatalf("restored sources %v: %v", sources, err)
		}
	})
}

func TestWorkGraphSources(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		addGraph(t, s, "w_1")
		source := domain.WorkSource{ID: "u_1", Kind: "input", SessionID: "main", WorkID: "w_1", InputID: "input", Refs: []string{"w_2"}}
		if err := s.Update(ctx, func(tx *Tx) error {
			if err := tx.PutWorkSource(ctx, workBot, source); err != nil {
				return err
			}
			source.EntryID = "e1"
			source.Refs = nil
			if err := tx.PutWorkSource(ctx, workBot, source); err != nil {
				return err
			}
			if err := tx.PutWorkSource(ctx, workBot, source); err != nil {
				return err
			}
			return tx.SetWorkScan(ctx, "main", "cursor")
		}); err != nil {
			t.Fatal(err)
		}
		for _, q := range []domain.WorkQuery{
			{SessionID: "main", InputID: "input", Ref: "w_2"}, {EntryID: "e1"}, {WorkID: "w_1"},
			{EntryIDs: []string{"e1"}}, {WorkIDs: []string{"w_1"}, Targets: []string{"w_2"}}, {Targets: []string{"w_2"}},
		} {
			entries, err := s.WorkSources(ctx, workBot, q)
			if err != nil || len(entries) != 1 || entries[0].EntryID != "e1" || !slices.Equal(entries[0].Refs, []string{"w_2"}) {
				t.Fatalf("%+v: %+v %v", q, entries, err)
			}
		}
		if saved, err := s.WorkSource(ctx, workBot, "u_1"); err != nil || saved.ObservedAt.IsZero() {
			t.Fatal(saved, err)
		}
		ids := []string{source.WorkID}
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: ids})
		if entries, err := s.WorkSources(ctx, workBot, domain.WorkQuery{EntryIDs: []string{"e1"}}); err != nil || len(entries) != 0 {
			t.Fatalf("deleted source visible from chat: %+v %v", entries, err)
		}
		if _, err := s.WorkSource(ctx, workBot, source.ID); !domain.IsMissing(err) {
			t.Fatal("deleted source visible by ID", err)
		}
		if err := s.Update(ctx, func(tx *Tx) error {
			if _, err := tx.WorkSource(ctx, workBot, source.ID); !domain.IsMissing(err) {
				return fmt.Errorf("deleted source available as a new reference: %v", err)
			}
			return tx.PutWorkSource(ctx, workBot, source)
		}); err != nil {
			t.Fatal(err)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: ids})
		if saved, err := s.WorkSource(ctx, workBot, source.ID); err != nil || saved.EntryID != source.EntryID {
			t.Fatalf("source did not survive restoration: %+v %v", saved, err)
		}
		if err := s.Update(ctx, func(tx *Tx) error {
			source.EntryID = "other"
			return tx.PutWorkSource(ctx, workBot, source)
		}); err == nil {
			t.Fatal("changed source identity")
		}
		if ids, err := s.WorkScanSessions(ctx); err != nil || !slices.Equal(ids, []string{"main"}) {
			t.Fatal(ids, err)
		}
		if v, err := s.WorkScan(ctx, "main"); err != nil || v != "cursor" {
			t.Fatal(v, err)
		}
		if err := s.Update(ctx, func(tx *Tx) error { return tx.PurgeSessionDeliveries(ctx, "main") }); err != nil {
			t.Fatal(err)
		}
		if _, err := s.WorkSource(ctx, workBot, "u_1"); !domain.IsMissing(err) {
			t.Fatal("source survived", err)
		}
		if ids, err := s.WorkScanSessions(ctx); err != nil || len(ids) != 0 {
			t.Fatal(ids, err)
		}
	})
}

func TestWorkGraphLifecycle(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		addGraph(t, s, "w_a")
		addGraph(t, s, "w_b")
		addGraph(t, s, "w_d", "w_a")
		addGraph(t, s, "w_merge", "w_d", "w_b")
		addGraph(t, s, "w_next", "w_merge")
		// An explicit selection must leave even its unshared descendants intact.
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{"w_a", "w_b"}})
		checkGraph(t, s, domain.WorkQuery{}, "w_next", "w_merge", "w_d")
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"}, "w_a", "w_b")
		checkGraph(t, s, domain.WorkQuery{At: 5}, "w_next", "w_merge", "w_d", "w_b", "w_a")
		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: []string{"w_a"}})
		saveGraph(t, s, domain.WorkWrite{Op: "purge", IDs: []string{"w_b"}})
		if n, err := s.WorkNode(ctx, workBot, "w_b"); !domain.IsMissing(err) {
			t.Fatal(n, err)
		}
		checkGraph(t, s, domain.WorkQuery{History: true, IDs: []string{"w_b"}})
		checkGraph(t, s, domain.WorkQuery{Filter: "changes", Since: 8}, "w_b")
		checkGraph(t, s, domain.WorkQuery{Filter: "changes", Allowed: []string{"main"}, Since: 8})
		if err := s.Update(ctx, func(tx *Tx) error {
			_, err := tx.WriteWork(ctx, workBot, domain.WorkWrite{Op: "add", Key: "add/w_b", Node: domain.WorkNode{ID: "w_b", Title: "供应商 w_b", SessionID: "main"}})
			return err
		}); err == nil {
			t.Fatal("recreated erased record")
		}
		saveGraph(t, s, domain.WorkWrite{Op: "clear", IfRevision: 9})
		checkGraph(t, s, domain.WorkQuery{})
		if err := s.Update(ctx, func(tx *Tx) error { return tx.PurgeSessionDeliveries(ctx, "main") }); err != nil {
			t.Fatal(err)
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"})
		checkGraph(t, s, domain.WorkQuery{History: true})
		if err := s.Update(ctx, func(tx *Tx) error { return tx.PurgeAgentData(ctx, workBot) }); err != nil {
			t.Fatal(err)
		}
		if head, err := s.WorkHead(ctx, workBot); err != nil || head != 0 {
			t.Fatal(head, err)
		}
	})
}

func TestWorkGraphMigration(t *testing.T) {
	ctx := t.Context()
	dir, db := migrationFixtureAt(t, 7)
	execMigrationSQL(t, db, "CREATE INDEX work_roots ON documents(id)")
	if err := Migrate(ctx, dir); err == nil {
		t.Fatal("did not detect index conflict")
	}
	if status, err := InspectMigration(ctx, dir); err != nil || status.Current != 7 {
		t.Fatal(status, err)
	}
	execMigrationSQL(t, db, "DROP INDEX work_roots")
	if err := Migrate(ctx, dir); err != nil {
		t.Fatal(err)
	}
	st, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	addGraph(t, st, "w_a")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	execMigrationSQL(t, db, "DROP TABLE work_sources")
	if _, err := InspectMigration(ctx, dir); !errors.Is(err, errMigrationFormat) {
		t.Fatalf("incomplete work schema accepted: %v", err)
	}
}

func TestPostgresWorkGraphNamespace(t *testing.T) {
	pool := postgresPool(t)
	open := func(ns string) *Store {
		s, err := OpenPostgres(t.Context(), pool, ns, bytes.Repeat([]byte{4}, 32))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	a := open(postgresNamespace(t, pool))
	b := open(postgresNamespace(t, pool))
	addGraph(t, a, "w_a")
	addGraph(t, b, "w_a")
	saveGraph(t, a, domain.WorkWrite{Op: "delete", IDs: []string{"w_a"}})
	checkGraph(t, b, domain.WorkQuery{Filter: "active"}, "w_a")
	if err := a.Update(t.Context(), func(tx *Tx) error { return tx.PurgeAgentData(t.Context(), workBot) }); err != nil {
		t.Fatal(err)
	}
	checkGraph(t, a, domain.WorkQuery{})
	checkGraph(t, b, domain.WorkQuery{}, "w_a")
}

func TestWorkGraphShortIDs(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		add := func(key string) domain.WorkWrite {
			return domain.WorkWrite{Op: "add", Key: key, Node: domain.WorkNode{SessionID: "main", Title: key}}
		}
		first := saveGraph(t, s, add("first"))[0]
		if first.ID != "w_1" || saveGraph(t, s, add("first"))[0].ID != first.ID {
			t.Fatal("new or retried work did not resolve to w_1")
		}
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{first.ID}})
		rollback := errors.New("cancel delegation")
		if err := s.Update(ctx, func(tx *Tx) error {
			if _, err := tx.WriteWork(ctx, workBot, add("cancelled")); err != nil {
				return err
			}
			return rollback
		}); !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		if second := saveGraph(t, s, add("second"))[0]; second.ID != "w_2" {
			t.Fatalf("retry, revision or rollback consumed an ID: %s", second.ID)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "clear"})
		if third := saveGraph(t, s, add("third"))[0]; third.ID != "w_3" {
			t.Fatalf("unexpected ID after clear: %s", third.ID)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{"w_3"}})
		saveGraph(t, s, domain.WorkWrite{Op: "purge", IDs: []string{"w_1", "w_2", "w_3"}})

		// All prior records are gone. Independent writers must continue the
		// same sequence and a concurrent retry must not take a second number.
		ready := make(chan struct{})
		results := make(chan error, 5)
		for _, key := range []string{"a", "b", "c", "d", "a"} {
			go func() {
				<-ready
				results <- s.Update(ctx, func(tx *Tx) error {
					_, err := tx.WriteWork(ctx, workBot, add(key))
					return err
				})
			}()
		}
		close(ready)
		for range cap(results) {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
		saveGraph(t, s, add("last"))
		checkGraph(t, s, domain.WorkQuery{}, "w_8", "w_7", "w_6", "w_5", "w_4")
	})
}

// Concurrent bots reuse every identifier, including operation keys. Each sees
// only its own changes, even under a shared writer or Postgres pool.
func TestWorkGraphConcurrentBots(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		const bots = 12
		const writes = 16
		ctx := t.Context()
		ready := make(chan struct{})
		run := func(bot string) error {
			<-ready
			for i := range writes {
				node := domain.WorkNode{SessionID: "same", Title: bot}
				if i > 0 {
					node.Refs = []string{"w_1"}
				}
				err := s.Update(ctx, func(tx *Tx) error {
					_, err := tx.WriteWork(ctx, bot, domain.WorkWrite{Op: "add", Key: fmt.Sprintf("create/%d", i), Node: node})
					return err
				})
				if err != nil {
					return err
				}
				rows, err := s.WorkNodes(ctx, bot, domain.WorkQuery{Allowed: []string{"same"}, Filter: "overview", Limit: 4})
				if err != nil {
					return err
				}
				if len(rows) == 0 || rows[0].ID != fmt.Sprintf("w_%d", i+1) || rows[0].Title != bot || rows[0].Revision != int64(i+1) {
					return fmt.Errorf("bot %s write %d: %v", bot, i, rows)
				}
			}
			counts, err := s.WorkCounts(ctx, bot, nil, []string{"w_1"})
			if err != nil {
				return err
			}
			if counts["w_1"] != writes-1 {
				return fmt.Errorf("unexpected counts for %s: %v", bot, counts)
			}
			return nil
		}
		results := make(chan error, bots)
		for i := range bots {
			go func() { results <- run(fmt.Sprintf("bot_%02d", i)) }()
		}
		close(ready)
		for range bots {
			if err := <-results; err != nil {
				t.Error(err)
			}
		}
	})
}

func TestWorkSequenceSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	add := func(key string) string {
		t.Helper()
		s, err := Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		return saveGraph(t, s, domain.WorkWrite{Op: "add", Key: key, Node: domain.WorkNode{SessionID: "main", Title: "跨重启"}})[0].ID
	}
	first, retry, second := add("first"), add("first"), add("second")
	if first != "w_1" || retry != first || second != "w_2" {
		t.Fatalf("work IDs across reopen: first=%q retry=%q second=%q", first, retry, second)
	}
}

func TestWorkGraphMapAndSelection(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		base := addGraph(t, s, "w_base")
		title := "原文\x00\\u0000\x01"
		n := saveGraph(t, s, domain.WorkWrite{Op: "add", Actor: "actor", Node: domain.WorkNode{
			Title: title, Note: "long note", SessionID: "two", ExecutionID: "execution", EntryID: "entry",
			ChildSessionID: "child", InputID: "input", Includes: []string{base.ID}, Dependencies: []string{"history"},
		}})[0]
		ids := []string{base.ID, n.ID}
		page, err := s.WorkNodes(ctx, workBot, domain.WorkQuery{Compact: true})
		if err != nil || len(page) != 2 {
			t.Fatal(page, err)
		}
		got := page[0]
		if got.Title != title || got.Note != "" || got.Actor != "" || got.EntryID != "" || got.ExecutionID != "" ||
			!slices.Equal(got.Includes, n.Includes) || got.ChildSessionID != "child" || got.InputID != "input" {
			t.Fatalf("map row lost topology or included detail %+v", got)
		}
		if origins, err := s.WorkOrigins(ctx, workBot, ids, false); err != nil || !slices.Equal(origins, []string{"history", "main", "two"}) {
			t.Fatal(origins, err)
		}
		cmd := domain.WorkWrite{Op: "delete", Key: "first-delete", IDs: ids}
		first := saveGraph(t, s, cmd)
		batch := first[0].Revision
		if first[0].DeleteBatch != batch || first[1].DeleteBatch != batch || saveGraph(t, s, cmd)[1].DeleteBatch != batch {
			t.Fatalf("not one persistent deletion %+v", first)
		}
		if _, err = s.WorkOrigins(ctx, workBot, ids, false); !domain.IsMissing(err) {
			t.Fatalf("deleted selection still usable: %v", err)
		}
		if origins, err := s.WorkOrigins(ctx, workBot, ids, true); err != nil || len(origins) != 3 {
			t.Fatal(origins, err)
		}
		one := saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: []string{n.ID}})[0]
		if one.DeleteBatch != 0 || one.DeletedAt != nil || one.Note == "" {
			t.Fatal(one)
		}
		next := saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{n.ID}})[0]
		if next.DeleteBatch == batch || next.DeleteBatch == 0 {
			t.Fatalf("reused old delete batch: %+v", next)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "purge", IDs: []string{base.ID}})
		if _, err := s.WorkOrigins(ctx, workBot, ids, true); !domain.IsMissing(err) {
			t.Fatalf("purged selection still usable: %v", err)
		}
	})
}

func TestWorkGraphEmptyTrash(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		const count = 257 // Exercises a second page in the same transaction.
		err := s.Update(ctx, func(tx *Tx) error {
			for range count {
				if _, err := tx.WriteWork(ctx, workBot, domain.WorkWrite{Op: "add", Node: domain.WorkNode{SessionID: "main", Title: "old"}}); err != nil {
					return err
				}
			}
			if _, err := tx.WriteWork(ctx, "other", domain.WorkWrite{Op: "add", Node: domain.WorkNode{ID: "w_2", SessionID: "other", Title: "other"}}); err != nil {
				return err
			}
			_, err := tx.WriteWork(ctx, "other", domain.WorkWrite{Op: "delete", IDs: []string{"w_2"}})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		addGraph(t, s, "w_live", "w_2")
		ids := make([]string, count)
		for i := range ids {
			ids[i] = fmt.Sprintf("w_%d", i+1)
		}
		old := saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: ids})
		// Old delete batches and archived rows can still exist on disk.
		if err := s.Update(ctx, func(tx *Tx) error {
			w := s.workSQL()
			for i, n := range old[:3] {
				archived, deleted := 0, 1
				var archivedAt *time.Time
				if i == 2 {
					archived, deleted = 1, 0
					archivedAt, n.DeletedAt, n.Action = n.DeletedAt, nil, "archive"
				}
				raw, err := json.Marshal(struct {
					domain.WorkNode
					Batch   int64      `json:"delete_batch"`
					Archive *time.Time `json:"archived_at,omitempty"`
				}{n, old[0].Revision, archivedAt})
				if err != nil {
					return err
				}
				_, err = tx.execKey(ctx, ChangeKey{Kind: WorkGraphKind, ID: workBot}, "UPDATE "+w.nodes+" SET archived=$3,deleted=$4,data=$5 WHERE "+w.scope("")+"agent_id=$1 AND revision=$2", workBot, n.Revision, archived, deleted, raw)
				if err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}

		saveGraph(t, s, domain.WorkWrite{Op: "restore", IDs: []string{old[0].ID}})
		checkGraph(t, s, domain.WorkQuery{}, old[0].ID, "w_live")
		saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{old[0].ID}})
		head, err := s.WorkHead(ctx, workBot)
		if err != nil {
			t.Fatal(err)
		}
		rejectWork(t, s, domain.WorkWrite{Op: "empty_trash"})
		rejectWork(t, s, domain.WorkWrite{Op: "empty_trash", IfRevision: head - 1})
		rejectWork(t, s, domain.WorkWrite{Op: "empty_trash", IfRevision: head, IDs: []string{"w_1"}})

		cmd := domain.WorkWrite{Op: "empty_trash", Key: "empty", IfRevision: head}
		if rows := saveGraph(t, s, cmd); len(rows) != 0 {
			t.Fatal("bulk cleanup returned deleted records")
		}
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"})
		checkGraph(t, s, domain.WorkQuery{}, "w_live")
		checkGraph(t, s, domain.WorkQuery{IDs: ids, History: true})
		if n, err := s.WorkNode(ctx, workBot, "w_live"); err != nil || !slices.Equal(n.Refs, []string{"w_2"}) {
			t.Fatal(n, err)
		}
		if n, err := s.WorkNode(ctx, "other", "w_2"); err != nil || n.DeletedAt == nil {
			t.Fatal(n, err)
		}
		if latest, err := s.WorkHead(ctx, workBot); err != nil || latest != head+count {
			t.Fatal(latest, err)
		}
		saveGraph(t, s, domain.WorkWrite{Op: "empty_trash", IfRevision: head + count})
		if latest, err := s.WorkHead(ctx, workBot); err != nil || latest != head+count {
			t.Fatal("empty trash changed revision", latest, err)
		}
		newest := saveGraph(t, s, domain.WorkWrite{Op: "delete", IDs: []string{"w_live"}})[0]
		saveGraph(t, s, cmd)
		checkGraph(t, s, domain.WorkQuery{Filter: "trash"}, "w_live")
		cmd.IfRevision = newest.Revision
		rejectWork(t, s, cmd)
	})
}
