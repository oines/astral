package datamigrate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestSpaceCombinesBackupDataAndTemporaryRequirements(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	backup := filepath.Join(root, "backup")
	for _, path := range []string{data, backup} {
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	needs := []spaceNeed{{data, 60, "conversion"}, {backup, 50, "backup"}}
	same := func(string) (diskSpace, error) { return diskSpace{"same-volume", 100}, nil }
	if err := checkSpace(needs, same); err == nil || !strings.Contains(err.Error(), "110") {
		t.Fatalf("overcommitted shared volume: %v", err)
	}
	separate := func(path string) (diskSpace, error) { return diskSpace{path, 100}, nil }
	if err := checkSpace(needs, separate); err != nil {
		t.Fatal(err)
	}
	if err := checkSpace(needs, func(string) (diskSpace, error) { return diskSpace{}, syscall.EIO }); !errors.Is(err, syscall.EIO) {
		t.Fatal("space probe failure ignored")
	}
}

func TestMigrationSpaceReservesConversionOnlyForPendingDatabases(t *testing.T) {
	root := t.TempDir()
	data, backup := filepath.Join(root, "server"), filepath.Join(root, "upgrade-backups")
	for _, dir := range []string{data, backup} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for name, size := range map[string]int{
		"astral.db": 100, "astral.db-wal": 20, "astral.db-journal": 5,
		"core.db": 800, "core.db-wal": 70, "core.db-journal": 5,
		"recall.db": 200, "server.lock": 6,
	} {
		if err := os.WriteFile(filepath.Join(data, name), make([]byte, size), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const tree = 1200 // Both databases, their sidecars and the recall index.
	for _, tc := range []struct {
		name       string
		host, core bool
		converting uint64
	}{
		{"host-only", true, false, 125},
		{"core-only", false, true, 875},
		{"both", true, true, 1000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan := Plan{Pending: true}
			plan.Host.NeedsMigration, plan.Core.NeedsMigration = tc.host, tc.core
			for _, volumes := range []map[string]uint64{
				{"shared": (64 << 20) + 2*tree + 6*tc.converting},
				{data: (64 << 20) + tree + 4*tc.converting, backup: tree, sqliteTempDirectory(): 2 * tc.converting},
			} {
				probe := func(path string) (diskSpace, error) {
					if len(volumes) == 1 {
						path = "shared"
					}
					return diskSpace{path, volumes[path]}, nil
				}
				if err := migrationSpace(t.Context(), data, plan, probe); err != nil {
					t.Fatalf("exact budget rejected: %v", err)
				}
				for path := range volumes {
					volumes[path]--
					if err := migrationSpace(t.Context(), data, plan, probe); err == nil {
						t.Fatalf("accepted a one-byte shortfall on %s", path)
					}
					volumes[path]++
				}
			}
		})
	}
}

func TestJournalWriteENOSPCDoesNotStartConversion(t *testing.T) {
	data := fixture(t)
	data, err := filepath.EvalSymlinks(data)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(data, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	protect := func(path string) error {
		if filepath.Dir(path) == data && strings.HasPrefix(filepath.Base(path), ".migration-") {
			return syscall.ENOSPC
		}
		return protectPrivate(path)
	}
	called := false
	step := func(context.Context, string) error { called = true; return nil }
	if _, err = prepare(context.Background(), data, "test", protect, step, step); !errors.Is(err, syscall.ENOSPC) {
		t.Fatalf("unexpected failure: %v", err)
	}
	if called {
		t.Fatal("conversion ran before durable recovery journal")
	}
	after, err := os.ReadFile(filepath.Join(data, "core.db"))
	if err != nil || string(before) != string(after) {
		t.Fatal("journal failure changed Core data")
	}
}

func TestCancelledConversionLeavesJournalForNextStartupRecovery(t *testing.T) {
	data := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	_, err := prepare(ctx, data, "test", nil, func(context.Context, string) error { cancel(); return context.Canceled }, func(context.Context, string) error { return nil })
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	if _, err = os.Stat(filepath.Join(data, journalName)); err != nil {
		t.Fatalf("lost recovery journal: %v", err)
	}
	upgrade, err := Prepare(context.Background(), data, "retry", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = upgrade.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(data, journalName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("completed retry retained journal")
	}
}
