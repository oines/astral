//go:build darwin || linux

package persistence

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"golang.org/x/sys/unix"
)

// Use the same fixture with the old versioned path and SaveCurrent. The
// opt-in pass measures writes with FULL durability and defers automatic
// checkpointing so the actual WAL growth is visible before a manual checkpoint.
func TestOutboxCurrentWriteFootprint(t *testing.T) {
	mode := os.Getenv("ASTRAL_CURRENT_WRITE_PERF")
	if mode != "versioned" && mode != "current" {
		t.Skip("set ASTRAL_CURRENT_WRITE_PERF=versioned or current")
	}
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := t.Context()
	save := store.Save
	if mode == "current" {
		current, ok := any(store).(interface {
			SaveCurrent(context.Context, string, *domain.Meta, any) error
		})
		if !ok {
			t.Fatal("SaveCurrent missing")
		}
		save = current.SaveCurrent
	}
	if _, err = store.writeDB.ExecContext(ctx, "PRAGMA wal_autocheckpoint=0; PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	database := filepath.Join(store.Directory, "astral.db")
	fileSize := func(path string) int64 {
		t.Helper()
		stat, err := os.Stat(path)
		if os.IsNotExist(err) {
			return 0
		}
		if err != nil {
			t.Fatal(err)
		}
		return stat.Size()
	}
	usage := func() unix.Rusage {
		t.Helper()
		var usage unix.Rusage
		if err := unix.Getrusage(unix.RUSAGE_SELF, &usage); err != nil {
			t.Fatal(err)
		}
		return usage
	}
	beforeDB, beforeWAL := fileSize(database), fileSize(database+"-wal")
	const messages = 128
	text := strings.Repeat("outbox message body ", 2560)
	durations := make([]time.Duration, 0, messages*3)
	runtime.GC()
	var before, after, retained runtime.MemStats
	runtime.ReadMemStats(&before)
	beforeUsage := usage()
	started := time.Now()
	for i := range messages {
		item := domain.Outbox{Meta: domain.Meta{ID: fmt.Sprintf("outbox-%03d", i)}, Parts: []domain.OutboxPart{{Type: "text", Text: text}}}
		for _, status := range []string{"pending", "dispatching", "accepted"} {
			item.Status = status
			start := time.Now()
			if err := save(ctx, "outbox", &item.Meta, &item); err != nil {
				t.Fatal(err)
			}
			durations = append(durations, time.Since(start))
		}
	}
	elapsed := time.Since(started)
	endUsage := usage()
	runtime.ReadMemStats(&after)
	runtime.GC()
	runtime.ReadMemStats(&retained)
	walGrowth := fileSize(database+"-wal") - beforeWAL
	if _, err = store.writeDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		t.Fatal(err)
	}
	var currentRows, revisions int
	if err = store.readDB.QueryRowContext(ctx, "SELECT count(*) FROM documents WHERE kind='outbox'").Scan(&currentRows); err != nil || currentRows != messages {
		t.Fatalf("current rows: %d, %v", currentRows, err)
	}
	wantRevisions := len(durations)
	if mode == "current" {
		wantRevisions = 0
	}
	if err = store.readDB.QueryRowContext(ctx, "SELECT count(*) FROM versions WHERE kind='outbox'").Scan(&revisions); err != nil || revisions != wantRevisions {
		t.Fatalf("history revisions: %d, %v", revisions, err)
	}
	peakRSS := uint64(endUsage.Maxrss)
	if runtime.GOOS == "linux" {
		peakRSS *= 1024
	}
	slices.Sort(durations)
	output, err := json.Marshal(map[string]any{
		"mode": mode, "messages": messages, "message_body_bytes": len(text), "writes": len(durations), "retained_revisions": revisions,
		"wall_ns": elapsed.Nanoseconds(), "process_cpu_ns": endUsage.Utime.Nano() + endUsage.Stime.Nano() - beforeUsage.Utime.Nano() - beforeUsage.Stime.Nano(),
		"p50_ns": durations[len(durations)/2].Nanoseconds(), "p95_ns": durations[(len(durations)*95+99)/100-1].Nanoseconds(), "max_ns": durations[len(durations)-1].Nanoseconds(),
		"total_alloc_bytes": after.TotalAlloc - before.TotalAlloc, "mallocs": after.Mallocs - before.Mallocs,
		"post_gc_heap_bytes": retained.HeapAlloc, "peak_rss_bytes": peakRSS,
		"wal_growth_bytes": walGrowth, "db_growth_after_checkpoint_bytes": fileSize(database) - beforeDB,
		"input_blocks": endUsage.Inblock - beforeUsage.Inblock, "output_blocks": endUsage.Oublock - beforeUsage.Oublock,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(output))
}
