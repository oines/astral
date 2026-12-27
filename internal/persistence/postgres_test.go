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

	_ "github.com/jackc/pgx/v5/stdlib"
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
	return db
}

func postgresNamespace(t *testing.T, pool *sql.DB) string {
	t.Helper()
	ns := "host-tests/" + rand.Text()
	t.Cleanup(func() {
		if _, err := pool.Exec("DROP SCHEMA IF EXISTS " + postgresSchema(ns) + " CASCADE"); err != nil {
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
	if err := pool.QueryRow("SELECT value FROM "+postgresSchema(a)+".secrets WHERE id=$1", secretID).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte("private")) {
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
	if _, err := pool.Exec("UPDATE " + postgresSchema(a) + ".host_meta SET version=99"); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPostgres(ctx, pool, a, keyA); err == nil {
		t.Fatal("accepted unknown schema version")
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
