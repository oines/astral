//go:build darwin || linux

package persistence

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/testkit/perf"
)

// Opt-in storage fixture. Measure real graph writes in batches followed by
// single durable updates. Half of the nodes form a wide fan-out, the other
// half a deep chain. The restricted branch has an additional private origin.
func TestWorkGraphStorageFootprint(t *testing.T) {
	size, _ := strconv.Atoi(os.Getenv("ASTRAL_WORK_GRAPH_PERF"))
	if size < 1000 {
		t.Skip("set ASTRAL_WORK_GRAPH_PERF to the graph size (>=1000)")
	}
	ctx := t.Context()
	var s *Store
	var err error
	if os.Getenv("ASTRAL_WORK_GRAPH_BACKEND") == "postgres" {
		pool := postgresPool(t)
		pool.SetMaxOpenConns(1)
		s, err = OpenPostgres(ctx, pool, postgresNamespace(t, pool), make([]byte, 32))
	} else {
		s, err = Open(t.TempDir())
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	db := filepath.Join(s.Directory, "astral.db")
	length := func(p string) int64 {
		if s.postgres != nil {
			var n int64
			if err := s.readDB.QueryRowContext(ctx, "SELECT sum(pg_total_relation_size(oid))::bigint FROM pg_class WHERE relnamespace='astral_host'::regnamespace AND relkind='r' AND relname LIKE 'work_%'").Scan(&n); err != nil {
				t.Fatal(err)
			}
			return n
		}
		fi, e := os.Stat(p)
		if os.IsNotExist(e) {
			return 0
		}
		if e != nil {
			t.Fatal(e)
		}
		return fi.Size()
	}
	checkpoint := func() {
		if s.postgres != nil {
			return
		}
		if _, err := s.writeDB.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			t.Fatal(err)
		}
	}
	measure := func(label string, n int, run func(int) error) {
		t.Helper()
		checkpoint()
		durations := make([]int64, n)
		previous := length(db)
		var pgStart map[string]any
		if s.postgres != nil {
			pgStart = workPGSnapshot(t, s)
		}
		runtime.GC()
		before := perf.Read()
		for i := range n {
			start := time.Now()
			if err := run(i); err != nil {
				t.Fatal(label, err)
			}
			durations[i] = time.Since(start).Nanoseconds()
		}
		after := perf.Read()
		var wal int64
		if s.postgres == nil {
			wal = length(db + "-wal")
		}
		checkpoint()
		runtime.GC()
		retained := perf.Read()
		slices.Sort(durations)
		result := perf.Difference(before, after)
		result["fixture"] = label
		result["size"] = size
		result["samples"] = n
		if s.postgres != nil {
			result["pg_start"] = pgStart
			result["pg_end"] = workPGSnapshot(t, s)
		}
		result["post_gc_heap_bytes"] = retained.HeapAlloc
		result["p50_ns"] = durations[(n-1)/2]
		result["p95_ns"] = durations[(n*95+99)/100-1]
		result["max_ns"] = durations[n-1]
		result["db_growth"] = length(db) - previous
		if s.postgres == nil {
			result["wal_file_bytes"] = wal
			result["disk_writes_with_checkpoint"] = retained.DiskWriteBytes - before.DiskWriteBytes
		}
		raw, _ := json.Marshal(result)
		t.Log(string(raw))
	}
	id := func(i int) string { return fmt.Sprintf("w_%d", i+1) }
	insert := func(tx *Tx, i int) error {
		n := domain.WorkNode{SessionID: "main", Title: "验证同步时保留两份冲突副本", ExecutionID: fmt.Sprintf("exec_%d", i)}
		if i >= size/2 {
			if i > size/2 {
				n.Refs = []string{id(i - 1)}
			}
		} else if i > 0 {
			n.Refs = []string{id(0)}
			if i%2 == 0 {
				n.Dependencies = []string{"main", "private"}
			}
		}
		_, err := tx.WriteWork(ctx, workBot, domain.WorkWrite{Op: "add", Node: n, Actor: "main", Key: fmt.Sprintf("create/w_%024x", i), Digest: "fixture"})
		return err
	}
	const page = 256
	measure("seed", (size+page-1)/page, func(batch int) error {
		return s.Update(ctx, func(tx *Tx) error {
			for i := batch * page; i < min(size, (batch+1)*page); i++ {
				if err := insert(tx, i); err != nil {
					return err
				}
			}
			return nil
		})
	})
	measure("single-write", 32, func(i int) error {
		return s.Update(ctx, func(tx *Tx) error { return insert(tx, size+i) })
	})
	allowed := []string{"main"}
	ids := []string{id(0), id(size / 2)}
	for _, item := range []struct {
		name string
		q    domain.WorkQuery
		want int
	}{
		{"overview", domain.WorkQuery{Allowed: allowed, Filter: "overview", Limit: 150}, 150},
		{"roots", domain.WorkQuery{Allowed: allowed, Filter: "roots", Limit: 150}, 2},
		{"priority", domain.WorkQuery{Allowed: allowed, Filter: "structural", Since: 5, Limit: 16}, 1},
		{"access-page", domain.WorkQuery{Allowed: allowed, Ref: id(0), Limit: 20}, 20},
		{"recent-changes", domain.WorkQuery{Allowed: allowed, Filter: "changes", Since: int64(size), Limit: 40}, 32},
		{"at-revision", domain.WorkQuery{At: int64(size / 2), Limit: 150}, 150},
	} {
		measure(item.name, 20, func(i int) error {
			nodes, err := s.WorkNodes(ctx, workBot, item.q)
			if err == nil && len(nodes) != item.want {
				return fmt.Errorf("unexpected rows %d", len(nodes))
			}
			return err
		})
	}
	measure("folded-count", 10, func(i int) error {
		counts, err := s.WorkCounts(ctx, workBot, allowed, ids)
		if err == nil && (counts[ids[0]] != min(WorkCountLimit, size/2/2) || counts[ids[1]] != 1) {
			return fmt.Errorf("unexpected counts %v", counts)
		}
		return err
	})
	measure("delta-count", 20, func(i int) error {
		count, err := s.WorkCount(ctx, workBot, domain.WorkQuery{Allowed: allowed, Filter: "changes", Since: int64(size)})
		if err == nil && count != 32 {
			return fmt.Errorf("unexpected delta %d", count)
		}
		return err
	})
}

// PG counters include backends and writers, not the Go client. Only sample
// PIDs on an explicitly selected local, isolated test server.
func workPGSnapshot(t *testing.T, s *Store) map[string]any {
	t.Helper()
	ctx := t.Context()
	var lsn int64
	if err := s.readDB.QueryRowContext(ctx, "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0')::bigint").Scan(&lsn); err != nil {
		t.Fatal(err)
	}
	result := map[string]any{"wal": lsn}
	if os.Getenv("ASTRAL_SCALED_LOCAL_POSTGRES") != "1" {
		return result
	}
	rows, err := s.readDB.QueryContext(ctx, "SELECT pid FROM pg_stat_activity WHERE pid=pg_backend_pid() OR backend_type IN ('walwriter','background writer','checkpointer') ORDER BY pid")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	args := []string{"../harness/testdata/measure_postgres.py"}
	for rows.Next() {
		var pid int
		if err := rows.Scan(&pid); err != nil {
			t.Fatal(err)
		}
		args = append(args, strconv.Itoa(pid))
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	data, err := exec.CommandContext(ctx, "python3", args...).CombinedOutput()
	if err != nil || !json.Valid(data) {
		t.Fatalf("PG sampler failed: %s, %v", data, err)
	}
	result["processes"] = json.RawMessage(data)
	return result
}
