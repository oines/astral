package persistence

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestStoreReadPoolSeesCommittedStateWhileWriterIsActive(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "host #100%"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if s.writeDB.Stats().MaxOpenConnections != 1 || s.readDB.Stats().MaxOpenConnections != 4 {
		t.Fatal("unexpected SQLite pool limits")
	}
	reader, err := s.readDB.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	if _, err := reader.ExecContext(ctx, "CREATE TABLE read_pool_must_not_write (id TEXT)"); err == nil {
		t.Fatal("read pool accepted a schema write")
	}
	checkSnapshot(t, s)
	if s.readDB.Stats().OpenConnections < 2 {
		t.Fatal("concurrent read did not use a second read connection")
	}
}

func TestPostgresReadSnapshot(t *testing.T) {
	pool := postgresPool(t)
	s, err := OpenPostgres(t.Context(), pool, postgresNamespace(t, pool), make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	checkSnapshot(t, s)
}

func checkSnapshot(t *testing.T, s *Store) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const id = "bot"
	base := domain.Agent{Meta: domain.Meta{ID: id}, Name: "committed"}
	if err := s.Save(ctx, "agents", &base.Meta, &base); err != nil {
		t.Fatal(err)
	}

	staged, commit := make(chan struct{}), make(chan struct{})
	completed := make(chan error, 1)
	go func() {
		completed <- s.Update(ctx, func(tx *Tx) error {
			var next domain.Agent
			if err := tx.Get(ctx, "agents", id, &next); err != nil {
				return err
			}
			next.Name = "staged"
			if err := tx.Save(ctx, "agents", &next.Meta, &next); err != nil {
				return err
			}
			var own domain.Agent
			if err := tx.Get(ctx, "agents", id, &own); err != nil {
				return err
			}
			if own.Name != next.Name || own.Revision != next.Revision {
				return fmt.Errorf("transaction could not read its own staged update: %+v", own)
			}
			close(staged)
			select {
			case <-commit:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
	}()
	select {
	case <-staged:
	case err := <-completed:
		t.Fatalf("writer exited before staging the update: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// A read outside the transaction must only see committed state.
	var current domain.Agent
	if err := s.Get(ctx, "agents", id, &current); err != nil || current.Name != base.Name || current.Revision != base.Revision {
		t.Fatalf("concurrent read returned %+v, %v", current, err)
	}
	if err := s.View(ctx, func(tx *ReadTx) error {
		var initial, stillCurrent domain.Agent
		if err := tx.Get(ctx, "agents", id, &initial); err != nil {
			return err
		}
		close(commit)
		if err := <-completed; err != nil {
			return err
		}
		if err := tx.Get(ctx, "agents", id, &stillCurrent); err != nil {
			return err
		}
		if initial.Revision != base.Revision || stillCurrent.Revision != initial.Revision || stillCurrent.Name != initial.Name {
			return fmt.Errorf("read transaction changed snapshots: before %+v, after %+v", initial, stillCurrent)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.Get(ctx, "agents", id, &current); err != nil || current.Name != "staged" || current.Revision != base.Revision+1 {
		t.Fatalf("read after commit returned %+v, %v", current, err)
	}
}
