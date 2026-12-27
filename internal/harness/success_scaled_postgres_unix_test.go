//go:build (darwin || linux) && astral_prepared_execution

package harness

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"net"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/oines/astral-core/store/postgres"
	"github.com/oines/astral/internal/persistence"
)

type scaledPostgres struct {
	host                      *persistence.Store
	history                   *postgres.Store
	observer                  *sql.DB
	name                      string
	sent, received, exchanges atomic.Uint64
	backendPIDs               []int
}

// One exchange starts at the first write following a response. Multiple
// writes flushing a large batch count as one, independently per socket.
type scaledPostgresConn struct {
	net.Conn
	metrics *scaledPostgres
	waiting atomic.Bool
}

type pgWire struct {
	Sent      uint64 `json:"sent_bytes"`
	Received  uint64 `json:"received_bytes"`
	Exchanges uint64 `json:"exchanges"`
}

func (c *scaledPostgresConn) Write(b []byte) (int, error) {
	if !c.waiting.Swap(true) {
		c.metrics.exchanges.Add(1)
	}
	n, err := c.Conn.Write(b)
	c.metrics.sent.Add(uint64(n))
	return n, err
}

func (c *scaledPostgresConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if n > 0 {
		c.metrics.received.Add(uint64(n))
		c.waiting.Store(false)
	}
	return n, err
}

func (p *scaledPostgres) wireSince(start pgWire) pgWire {
	return pgWire{p.sent.Load() - start.Sent, p.received.Load() - start.Received, p.exchanges.Load() - start.Exchanges}
}

func newScaledPostgres(t *testing.T, dsn string) *scaledPostgres {
	t.Helper()
	p := &scaledPostgres{name: "astral-scaled-" + rand.Text()}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	p.observer = stdlib.OpenDB(*cfg.Copy())
	t.Cleanup(func() { _ = p.observer.Close() })
	cfg.RuntimeParams["application_name"] = p.name
	dial := cfg.DialFunc
	cfg.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		c, err := dial(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		return &scaledPostgresConn{Conn: c, metrics: p}, nil
	}
	pool := stdlib.OpenDB(*cfg)
	t.Cleanup(func() { _ = pool.Close() })
	const concurrency = 4
	pool.SetMaxOpenConns(concurrency)
	pool.SetMaxIdleConns(concurrency)
	// Pin the set of server processes before measuring their OS counters.
	func() {
		for range concurrency {
			conn, err := pool.Conn(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
		}
	}()

	if err = postgres.Initialize(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	if err = persistence.MigratePostgres(t.Context(), pool); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		if err := postgres.DeleteNamespace(ctx, pool, p.name); err != nil {
			t.Error(err)
		}
		if err := persistence.DeletePostgresNamespace(ctx, pool, p.name); err != nil {
			t.Error(err)
		}
	})
	p.host, err = persistence.OpenPostgres(t.Context(), pool, p.name, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	p.history, err = postgres.Open(t.Context(), pool, p.name)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// Observe relation sizes and WAL using a separate connection, outside the
// timed rounds. WAL positions include concurrent writes anywhere on the cluster.
func (p *scaledPostgres) snapshot(t *testing.T) map[string]any {
	t.Helper()
	ctx := t.Context()
	var host, history, wal, count, refs, payload int64
	tx, err := p.observer.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT set_config('astral.namespace_key',encode(sha256(convert_to($1::text,'UTF8')),'hex'),true)", p.name); err != nil {
		t.Fatal(err)
	}
	err = tx.QueryRowContext(ctx, `SELECT
		(SELECT SUM(pg_total_relation_size(oid))::bigint FROM pg_class WHERE relnamespace=to_regnamespace($1) AND relkind IN ('r','S')),
		(SELECT SUM(pg_total_relation_size(oid))::bigint FROM pg_class WHERE relnamespace=to_regnamespace($2) AND relkind IN ('r','S')),
		pg_wal_lsn_diff(pg_current_wal_insert_lsn(),'0/0')::bigint,
		count(*),COALESCE(SUM(refs),0)::bigint,COALESCE(SUM(octet_length(data)),0)::bigint
		FROM astral_core.payloads WHERE namespace_key=sha256(convert_to($3::text,'UTF8'))`, "astral_host", "astral_core", p.name).Scan(&host, &history, &wal, &count, &refs, &payload)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{"host_bytes": host, "core_bytes": history, "cluster_wal_position": wal, "payload_count": count, "payload_refs": refs, "payload_bytes": payload}
	if os.Getenv("ASTRAL_SCALED_LOCAL_POSTGRES") == "1" {
		rows, err := p.observer.QueryContext(ctx, `SELECT pid FROM pg_stat_activity WHERE application_name=$1 OR backend_type IN ('walwriter','background writer','checkpointer') ORDER BY pid`, p.name)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var pids []int
		args := []string{"testdata/measure_postgres.py"}
		for rows.Next() {
			var pid int
			if err := rows.Scan(&pid); err != nil {
				t.Fatal(err)
			}
			pids = append(pids, pid)
			args = append(args, strconv.Itoa(pid))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		if len(pids) != 7 || p.backendPIDs != nil && !slices.Equal(p.backendPIDs, pids) {
			t.Fatalf("expected same four client backends and three server writers: %v, %v", p.backendPIDs, pids)
		}
		p.backendPIDs = pids
		data, err := exec.CommandContext(ctx, "python3", args...).CombinedOutput()
		if err != nil || !json.Valid(data) {
			t.Fatalf("local PostgreSQL resource sampler: %v %s", err, data)
		}
		out["server_processes"] = json.RawMessage(data)
	}
	return out
}
