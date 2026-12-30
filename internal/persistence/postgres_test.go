package persistence

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/oines/astral/internal/domain"
)

func postgresPool(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("ASTRAL_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set ASTRAL_TEST_POSTGRES to run PostgreSQL contract tests")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := MigratePostgres(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func postgresNamespace(t *testing.T, pool *sql.DB) string {
	t.Helper()
	ns := "host-tests/" + rand.Text()
	t.Cleanup(func() {
		if err := DeletePostgresNamespace(context.Background(), pool, ns); err != nil {
			t.Error(err)
		}
	})
	return ns
}

func RunStoreContract(t *testing.T, check func(*testing.T, *Store)) {
	t.Helper()
	t.Run("SQLite", func(t *testing.T) {
		s, err := Open(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		check(t, s)
	})
	t.Run("Postgres", func(t *testing.T) {
		pool := postgresPool(t)
		s, err := OpenPostgres(t.Context(), pool, postgresNamespace(t, pool), bytes.Repeat([]byte{1}, 32))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		check(t, s)
	})
}

func TestPostgresWorkspaceIsolationAndReopen(t *testing.T) {
	ctx := t.Context()
	pool := postgresPool(t)
	pool.SetMaxOpenConns(1)
	a, b := postgresNamespace(t, pool), postgresNamespace(t, pool)
	keyA, keyB := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	open := func(ns string, key []byte) *Store {
		t.Helper()
		s, err := OpenPostgres(ctx, pool, ns, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	first, second := open(a, keyA), open(b, keyB)
	watch := second.Watch(ChangeKey{Kind: "agents", ID: "bot"})
	defer watch.Close()
	changed := watch.Changes()
	var secretID string
	if err := first.Update(ctx, func(tx *Tx) error {
		var err error
		if secretID, err = tx.PutSecret(ctx, "private"); err != nil {
			return err
		}
		bot := domain.Agent{Meta: domain.Meta{ID: "bot"}, Name: "first"}
		return tx.Save(ctx, "agents", &bot.Meta, &bot)
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
		t.Fatal("another workspace invalidated our watcher")
	default:
	}
	if _, err := second.Secret(ctx, secretID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("foreign secret: %v", err)
	}
	bot := domain.Agent{Meta: domain.Meta{ID: "bot"}, Name: "second"}
	if err := second.Save(ctx, "agents", &bot.Meta, &bot); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("local commit failed to notify watcher")
	}
	var sealed []byte
	if err := first.scan(ctx, nil, postgresQueries.secret, []any{secretID}, &sealed); err != nil || bytes.Contains(sealed, []byte("private")) {
		t.Fatalf("expected encrypted credential: %v", err)
	}
	mac := hmac.New(sha256.New, keyA)
	_, _ = mac.Write([]byte("astral/gateway/rollout-cursor/v1"))
	cursor, err := first.RolloutCursorKey()
	if err != nil || !bytes.Equal(cursor, mac.Sum(nil)) {
		t.Fatalf("cursor derivation: %v", err)
	}
	cursor[0] ^= 1
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPostgres(ctx, pool, a, keyB); err == nil {
		t.Fatal("opened with wrong key")
	}
	if err := second.Get(ctx, "agents", "bot", &bot); err != nil || bot.Name != "second" {
		t.Fatalf("sibling unavailable: %v, %+v", err, bot)
	}
	first = open(a, keyA)
	if err := first.Get(ctx, "agents", "bot", &bot); err != nil || bot.Name != "first" {
		t.Fatalf("wrong workspace: %v, %+v", err, bot)
	}
	if value, err := first.Secret(ctx, secretID); err != nil || value != "private" {
		t.Fatalf("credential missing: %v", err)
	}
	if cursor, err = first.RolloutCursorKey(); err != nil || !bytes.Equal(cursor, mac.Sum(nil)) {
		t.Fatal("changed cursor key across reopen")
	}
	for _, ns := range []string{"", "   "} {
		if _, err := OpenPostgres(ctx, pool, ns, keyA); err == nil {
			t.Fatal("accepted empty namespace")
		}
	}
	if _, err := OpenPostgres(ctx, pool, a, keyA[:16]); err == nil {
		t.Fatal("accepted short key")
	}
	if err := DeletePostgresNamespace(ctx, pool, a); err != nil {
		t.Fatal(err)
	}
	if err := second.Get(ctx, "agents", "bot", &bot); err != nil || bot.Name != "second" {
		t.Fatalf("sibling after deletion: %v %+v", err, bot)
	}
	first = open(a, keyB)
	if err := first.Get(ctx, "agents", "bot", &bot); !domain.IsMissing(err) {
		t.Fatalf("namespace not empty: %v", err)
	}
	if _, err := first.Secret(ctx, secretID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("prior secret still exists: %v", err)
	}
}

func TestConcurrentDocumentRevisions(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		base := domain.Agent{Meta: domain.Meta{ID: "bot"}, Name: "initial"}
		if err := s.Save(ctx, "agents", &base.Meta, &base); err != nil {
			t.Fatal(err)
		}
		ready := make(chan struct{})
		results := make(chan error, 2)
		for i := range 2 {
			go func() {
				next := base
				next.Name = fmt.Sprintf("writer-%d", i)
				<-ready
				err := s.Save(ctx, "agents", &next.Meta, &next)
				if err != nil && next.Meta != base.Meta {
					err = errors.New("failed transaction modified caller metadata")
				}
				results <- err
			}()
		}
		close(ready)
		a, b := <-results, <-results
		if a == nil {
			a, b = b, a
		}
		var conflict *domain.Error
		if b != nil || !errors.As(a, &conflict) || conflict.Status != 409 {
			t.Fatalf("want one winner and one conflict, got %v and %v", a, b)
		}
		var current, first, second domain.Agent
		if err := s.Get(ctx, "agents", "bot", &current); err != nil || current.Revision != 2 || !strings.HasPrefix(current.Name, "writer-") {
			t.Fatalf("current value: %+v, %v", current, err)
		}
		if err := s.Version(ctx, "agents", "bot", 1, &first); err != nil || first.Name != "initial" {
			t.Fatalf("base revision: %+v, %v", first, err)
		}
		if err := s.Version(ctx, "agents", "bot", 2, &second); err != nil || second.Name != current.Name {
			t.Fatalf("committed revision: %+v, %v", second, err)
		}
	})
}

func TestDeletingOnlyListsRecoveryWork(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		for _, kind := range []string{"agents", "sessions"} {
			for _, id := range []string{"z", "stay", "a"} {
				meta := domain.Meta{ID: id}
				data := map[string]any{}
				if kind == "agents" {
					data["deletion"] = id != "stay"
				} else if id != "stay" {
					data["deletion"] = map[string]string{"step": "pending"}
				}
				if err := s.Save(ctx, kind, &meta, data); err != nil {
					t.Fatal(err)
				}
			}
			rows, err := s.Deleting(ctx, kind)
			if err != nil || len(rows) != 2 || rows[0].ID != "a" || rows[1].ID != "z" {
				t.Fatalf("%s recovery: %v, %v", kind, rows, err)
			}
		}
	})
}

func TestPostgresRuntimeScope(t *testing.T) {
	ctx := t.Context()
	pool := postgresPool(t)
	pool.SetMaxOpenConns(1)
	var admin, bypass bool
	if err := pool.QueryRow("SELECT rolsuper,rolbypassrls FROM pg_roles WHERE rolname=current_user").Scan(&admin, &bypass); err != nil {
		t.Fatal(err)
	}
	if admin {
		// CI uses an ephemeral server with a superuser. Exercise FORCE RLS
		// through a disposable non-owner role without any DDL privileges.
		role := "astral_host_test_" + strings.ToLower(rand.Text())
		if _, err := pool.Exec("CREATE ROLE " + role + " NOLOGIN"); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := pool.Exec("RESET ROLE; REVOKE ALL ON ALL TABLES IN SCHEMA astral_host FROM " + role + "; REVOKE USAGE ON SCHEMA astral_host FROM " + role + "; DROP ROLE " + role); err != nil {
				t.Error(err)
			}
		})
		if _, err := pool.Exec("GRANT USAGE ON SCHEMA astral_host TO " + role + "; GRANT SELECT,INSERT,UPDATE,DELETE ON ALL TABLES IN SCHEMA astral_host TO " + role + "; SET ROLE " + role); err != nil {
			t.Fatal(err)
		}
	} else if bypass {
		t.Skip("test needs a non-BYPASSRLS role or a disposable server with superuser access")
	}

	open := func() *Store {
		s, err := OpenPostgres(ctx, pool, postgresNamespace(t, pool), make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	a, b := open(), open()
	for i, s := range []*Store{a, b} {
		meta := domain.Meta{ID: "same"}
		if err := s.Save(ctx, "agents", &meta, map[string]int{"value": i}); err != nil {
			t.Fatal(err)
		}
		var got struct{ Value int }
		if err := s.Get(ctx, "agents", "same", &got); err != nil || got.Value != i {
			t.Fatalf("scope %d: %+v %v", i, got, err)
		}
		addGraph(t, s, "w_root")
		addGraph(t, s, "w_next", "w_root")
		saveGraph(t, s, domain.WorkWrite{Op: "add", Key: "topic", Node: domain.WorkNode{SessionID: "shared", Title: "topic", Includes: []string{"w_root"}}})
		if err := s.Update(ctx, func(tx *Tx) error {
			return tx.PutWorkSource(ctx, workBot, domain.WorkSource{ID: "u_1", Kind: "input", SessionID: "shared"})
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.View(ctx, func(r *ReadTx) error {
			var n int
			for table, want := range map[string]int{"work_nodes": 3, "work_sources": 1, "work_refs": 1, "work_dependencies": 4, "work_receipts": 3, "work_members": 1} {
				if err := r.tx.QueryRowContext(ctx, "SELECT count(*) FROM astral_host."+table).Scan(&n); err != nil {
					return err
				}
				if n != want {
					return fmt.Errorf("RLS scope %d saw %d rows in %s, want %d", i, n, table, want)
				}
			}
			if err := r.tx.QueryRowContext(ctx, "SELECT count(*) FROM astral_host.documents").Scan(&n); err != nil {
				return err
			}
			if n != 1 {
				return fmt.Errorf("RLS exposed %d documents", n)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	err := a.Update(ctx, func(tx *Tx) error {
		_, err := tx.tx.ExecContext(ctx, `INSERT INTO astral_host.documents(namespace_key,kind,id,revision,data)
			VALUES(decode($1,'hex'),'agents','foreign',1,'{}')`, b.postgres.scope)
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("expected RLS rejection of another workspace: %v", err)
	}

	if records, err := b.List(ctx, "agents"); err != nil || len(records) != 1 {
		t.Fatalf("after rollback: %v %v", records, err)
	}
	// A read batch, a write, and a rollback all used the same physical connection.
	var unscoped int
	if err := pool.QueryRow("SELECT count(*) FROM astral_host.documents").Scan(&unscoped); err != nil || unscoped != 0 {
		t.Fatalf("unscoped read after pool reuse: %d %v", unscoped, err)
	}
	if _, err := pool.Exec(`INSERT INTO astral_host.documents(kind,id,revision,data) VALUES('agents','unscoped',1,'{}')`); err == nil {
		t.Fatal("unscoped insert succeeded")
	}
}

func TestPostgresObservationOrderIsLocalToWorkspace(t *testing.T) {
	pool := postgresPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	open := func() *Store {
		s, err := OpenPostgres(ctx, pool, postgresNamespace(t, pool), make([]byte, 32))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	a, b := open(), open()
	event := func(id string) domain.Observation {
		return domain.Observation{ID: id, ConnectionID: "conn", ConversationID: "chat", ExternalEventID: id, Kind: "message.created", MessageID: id}
	}
	// While a writer is open in A, B can archive the very same IDs.
	if err := a.Update(ctx, func(tx *Tx) error {
		if inserted, err := tx.Archive(ctx, event("first")); err != nil || !inserted {
			return fmt.Errorf("first A: %v %v", inserted, err)
		}
		if inserted, err := b.Archive(ctx, event("first")); err != nil || !inserted {
			return fmt.Errorf("first B: %v %v", inserted, err)
		}
		if inserted, err := b.Archive(ctx, event("second")); err != nil || !inserted {
			return fmt.Errorf("second B: %v %v", inserted, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if inserted, err := a.Archive(ctx, event("second")); err != nil || !inserted {
		t.Fatalf("second A: %v %v", inserted, err)
	}
	for _, s := range []*Store{a, b} {
		rows, err := s.Observations(ctx, "chat", 0, 10)
		if err != nil || len(rows) != 2 || rows[0].Sequence != 1 || rows[1].Sequence != 2 {
			t.Fatalf("IM order: %+v %v", rows, err)
		}
	}
}

func TestPostgresIndependentWritersShareAdmission(t *testing.T) {
	pool := postgresPool(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := OpenPostgres(ctx, pool, postgresNamespace(t, pool), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	// Hold an atomic writer open. Another independent mutation can finish
	// but a read/modify/write transaction must wait for both to commit.
	tx, err := pool.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, setAtomicWriter, s.postgres.scope); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveMaintenance(ctx, "test", "other", "pending", "independent"); err != nil {
		t.Fatal(err)
	}
	limited, stop := context.WithTimeout(ctx, 150*time.Millisecond)
	defer stop()
	err = s.Update(limited, func(*Tx) error {
		t.Fatal("exclusive writer bypassed a pending atomic mutation")
		return nil
	})
	if err == nil || limited.Err() == nil {
		t.Fatalf("expected a blocked update, got %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := s.Update(ctx, func(tx *Tx) error {
		return tx.DeleteMaintenance(ctx, "test", "other")
	}); err != nil {
		t.Fatal(err)
	}
}
