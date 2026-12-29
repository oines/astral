//go:build !daemon && (darwin || linux)

package host

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/store/postgres"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/testkit/perf"
)

// Count driver operations associated with a single HTTP request. One batch
// may execute multiple SQL statements in a single network exchange.
type densityTrace struct{}
type densityCounts struct{ queries, batches atomic.Int64 }

func (densityTrace) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if c, ok := ctx.Value(densityTrace{}).(*densityCounts); ok {
		c.queries.Add(1)
	}
	return ctx
}
func (densityTrace) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}
func (densityTrace) TraceBatchStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceBatchStartData) context.Context {
	if c, ok := ctx.Value(densityTrace{}).(*densityCounts); ok {
		c.queries.Add(int64(d.Batch.Len()))
		c.batches.Add(1)
	}
	return ctx
}
func (densityTrace) TraceBatchQuery(context.Context, *pgx.Conn, pgx.TraceBatchQueryData) {}
func (densityTrace) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData)     {}

// The disposable database is initialized separately. The test itself runs
// with an ordinary DML role, including when the test uses just one connection.
func densityPool(t *testing.T) *sql.DB {
	cfg, err := pgx.ParseConfig(os.Getenv("ASTRAL_TEST_POSTGRES"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Tracer = densityTrace{}
	pool := stdlib.OpenDB(*cfg)
	pool.SetMaxOpenConns(4)
	pool.SetMaxIdleConns(4)
	t.Cleanup(func() { _ = pool.Close() })
	var restricted bool
	if err = pool.QueryRow(`SELECT NOT (rolsuper OR rolbypassrls OR has_database_privilege(current_database(),'CREATE')
		OR has_schema_privilege('astral_host','CREATE') OR has_schema_privilege('astral_core','CREATE'))
		FROM pg_roles WHERE rolname=current_user`).Scan(&restricted); err != nil || !restricted {
		t.Fatalf("use a DML-only role on an initialized database: %v", err)
	}
	return pool
}

func densityConfig(t *testing.T, pool *sql.DB, dir string) Config {
	ns := "density/" + rand.Text()
	key := sha256.Sum256([]byte(ns))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		if err := errors.Join(postgres.DeleteNamespace(ctx, pool, ns), persistence.DeletePostgresNamespace(ctx, pool, ns)); err != nil {
			t.Error(err)
		}
	})
	return Config{Directory: dir, Postgres: &Postgres{Pool: pool, Namespace: ns, Key: key[:]}, HTTP: HTTP{Authorize: owner, Routes: Routes{Sessions: true, Overview: true, Models: true, ListBots: true}}}
}

func densityOpen(t *testing.T, c Config) *Workspace {
	t.Helper()
	w, err := Open(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func densityClose(t *testing.T, w *Workspace) {
	t.Helper()
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}

type densitySample struct {
	perf.Sample
	fd, relations, schemas int
	stored, wal            int64
}

func densityRead(t *testing.T, pool *sql.DB) densitySample {
	var m densitySample
	if err := pool.QueryRow(`SELECT count(*),count(DISTINCT relnamespace),coalesce(sum(pg_total_relation_size(c.oid)),0),
		(pg_current_wal_insert_lsn()-'0/0'::pg_lsn)::bigint
		FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
		WHERE relkind='r' AND (nspname LIKE 'astral_host%' OR nspname LIKE 'astral_core%')`).Scan(&m.relations, &m.schemas, &m.stored, &m.wal); err != nil {
		t.Fatal(err)
	}
	fds, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	m.fd = len(fds)
	runtime.GC()
	m.Sample = perf.Read()
	return m
}

func densityReport(t *testing.T, label string, before densitySample, times []time.Duration, pool *sql.DB, fields map[string]any) densitySample {
	end := perf.Read()
	after := densityRead(t, pool)
	d := perf.Difference(before.Sample, end)
	d["phase"], d["fds"], d["goroutines"], d["post_gc"], d["pool"] = label, after.fd, after.Goroutines, after.HeapAlloc, pool.Stats().OpenConnections
	d["tables"], d["schemas"], d["storage_delta"], d["wal_delta"] = after.relations, after.schemas, after.stored-before.stored, after.wal-before.wal
	if n := len(times); n > 0 {
		slices.Sort(times)
		d["n"], d["p50_ns"], d["p95_ns"] = n, times[(n-1)/2], times[(95*n-1)/100]
	}
	for k, v := range fields {
		d[k] = v
	}
	data, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(data))
	return after
}

func TestPostgresDensity(t *testing.T) {
	v := os.Getenv("ASTRAL_PG_DENSITY")
	if v == "" || os.Getenv("ASTRAL_TEST_POSTGRES") == "" {
		t.Skip("set ASTRAL_PG_DENSITY and ASTRAL_TEST_POSTGRES on a disposable DML-only database")
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || n > 100000 {
		t.Fatal("choose 1..100000 namespaces")
	}
	t.Run("Resident", func(t *testing.T) { densityResident(t, n) })
	t.Run("Directory", densityDirectory)
	t.Run("Deletion", densityDeletion)
	t.Run("Active", densityActive)
}

func densityResident(t *testing.T, n int) {
	pool, dir := densityPool(t), t.TempDir()
	ctx := t.Context()
	before := densityRead(t, pool)
	configs := make([]Config, 0, min(n, 64))
	for i := range n {
		c := densityConfig(t, pool, dir)
		if i < cap(configs) {
			configs = append(configs, c)
		}
		s, err := persistence.OpenPostgres(ctx, pool, c.Postgres.Namespace, c.Postgres.Key)
		if err != nil {
			t.Fatal(err)
		}
		agent := domain.Agent{Meta: domain.Meta{ID: "same"}, Name: c.Postgres.Namespace}
		if err := s.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	after := densityReport(t, "namespaces", before, nil, pool, map[string]any{"count": n})
	if before.relations != after.relations || before.schemas != after.schemas {
		t.Fatal("workspace created database objects")
	}
	for round := range 3 {
		var active []*Workspace
		var opens []time.Duration
		for _, c := range configs {
			start := time.Now()
			w := densityOpen(t, c)
			opens = append(opens, time.Since(start))
			active = append(active, w)
			var bot domain.Agent
			if err := w.runtime.Store.Get(ctx, "agents", "same", &bot); err != nil || bot.Name != c.Postgres.Namespace {
				t.Fatalf("cross-workspace read: %v", err)
			}
		}
		after = densityReport(t, "resident", after, opens, pool, map[string]any{"cycle": round + 1})
		for _, w := range active {
			densityClose(t, w)
		}
		after = densityReport(t, "closed", after, nil, pool, map[string]any{"cycle": round + 1})
	}
}

func densitySeed(t *testing.T, w *Workspace, from, to int, endpoint string) {
	ctx := t.Context()
	rt := w.runtime
	if from == 0 {
		p := domain.Provider{Meta: domain.Meta{ID: "p"}, Dialect: "openai", Protocol: "openai-completions", BaseURL: endpoint, Name: "fixture"}
		k := "fake"
		if err := rt.Harness.Models.SaveProvider(ctx, &p, &k, nil); err != nil {
			t.Fatal(err)
		}
		m := domain.ModelProfile{Meta: domain.Meta{ID: "model"}, ProviderID: p.ID, Name: "test", ModelID: "test", Recommendations: map[string]json.RawMessage{"context_window": []byte("32768"), "max_output_tokens": []byte("1024"), "streaming": []byte("false")}}
		if err := rt.Harness.Models.SaveProfile(ctx, &m); err != nil {
			t.Fatal(err)
		}
		if _, err := w.CreateBot(ctx, Bot{Meta: Meta{ID: "bot"}, Name: w.runtime.Harness.RuntimeID, DefaultModelID: m.ID}); err != nil {
			t.Fatal(err)
		}
	}
	for i := from; i < to; i++ {
		r := domain.Session{Meta: domain.Meta{ID: fmt.Sprintf("id-%06d", i)}, Title: fmt.Sprintf("trial %d", i), AgentID: "bot", Source: "web"}
		if err := rt.Store.Save(ctx, "sessions", &r.Meta, &r); err != nil {
			t.Fatal(err)
		}
		if err := rt.Harness.InitializeSession(ctx, r.ID); err != nil {
			t.Fatal(err)
		}
	}
}

func densityDirectory(t *testing.T) {
	pool := densityPool(t)
	c := densityConfig(t, pool, t.TempDir())
	count := 0
	for _, n := range []int{1, 100, 1000} {
		before := densityRead(t, pool)
		for count < n {
			w := densityOpen(t, c)
			next := min(n, count+64)
			densitySeed(t, w, count, next, "http://127.0.0.1:1")
			count = next
			densityClose(t, w)
		}
		densityReport(t, "seed", before, nil, pool, map[string]any{"sessions": n})
		w := densityOpen(t, c)
		etag := ""
		for _, phase := range []string{"full", "conditional"} {
			before = densityRead(t, pool)
			var samples []time.Duration
			var counts, batches []int64
			var output, status int
			for i := range 21 {
				trace := new(densityCounts)
				req := httptest.NewRequestWithContext(context.WithValue(t.Context(), densityTrace{}, trace), "GET", "/api/v1/sessions", nil)
				if phase == "conditional" {
					req.Header.Set("If-None-Match", etag)
				}
				rec := httptest.NewRecorder()
				start := time.Now()
				w.ServeHTTP(rec, req)
				samples = append(samples, time.Since(start))
				counts = append(counts, trace.queries.Load())
				batches = append(batches, trace.batches.Load())
				output, status = rec.Body.Len(), rec.Code
				if phase == "conditional" {
					if rec.Code != 304 || output != 0 || trace.queries.Load() != 0 {
						t.Fatalf("idle request: http=%d bytes=%d sql=%d", rec.Code, output, trace.queries.Load())
					}
				} else {
					etag = rec.Header().Get("ETag")
					if rec.Code != 200 || etag == "" || trace.queries.Load() > 20+8*int64((n+511)/512) {
						t.Fatalf("directory: http=%d tag=%q sql=%d %.200s", rec.Code, etag, trace.queries.Load(), rec.Body.String())
					}
					if i == 0 {
						var rows []struct {
							Status         string
							ModelAvailable bool `json:"model_available"`
						}
						if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil || len(rows) != n {
							t.Fatalf("directory rows=%d, err=%v", len(rows), err)
						}
						for _, r := range rows {
							if r.Status != "idle" || !r.ModelAvailable {
								t.Fatalf("unexpected status %+v", r)
							}
						}
					}
				}
			}
			densityReport(t, phase, before, samples, pool, map[string]any{"sessions": n, "queries": counts, "batches": batches, "bytes": output, "status": status})
		}
		var record domain.Session
		if err := w.runtime.Store.Get(t.Context(), "sessions", "id-000000", &record); err != nil {
			t.Fatal(err)
		}
		record.Title = fmt.Sprintf("changed-at-%d", n)
		if err := w.runtime.Store.Save(t.Context(), "sessions", &record.Meta, &record); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/api/v1/sessions", nil)
		req.Header.Set("If-None-Match", etag)
		rec := httptest.NewRecorder()
		w.ServeHTTP(rec, req)
		if rec.Code != 200 || rec.Header().Get("ETag") == etag || !strings.Contains(rec.Body.String(), record.Title) {
			t.Fatal("stale directory after commit")
		}
		densityClose(t, w)
	}
}

func densityDeletion(t *testing.T) {
	pool := densityPool(t)
	dir := t.TempDir()
	for _, limit := range []int{1, 2} {
		pool.SetMaxOpenConns(limit)
		var ws []*Workspace
		for range 3 {
			w := densityOpen(t, densityConfig(t, pool, dir))
			densitySeed(t, w, 0, 1, "http://127.0.0.1:1")
			ws = append(ws, w)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		var wg sync.WaitGroup
		waits := pool.Stats().WaitCount
		start := time.Now()
		for _, w := range ws[:2] {
			wg.Go(func() {
				if err := w.DeleteBot(ctx, "bot", 1); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		cancel()
		t.Logf("delete limit=%d elapsed=%s waits=%d", limit, time.Since(start), pool.Stats().WaitCount-waits)
		for i, w := range ws {
			var rec domain.Session
			err := w.runtime.Store.Get(t.Context(), "sessions", "id-000000", &rec)
			_, historyErr := w.runtime.CoreStore.LoadState(t.Context(), "id-000000")
			if i == 2 && (err != nil || historyErr != nil) || i != 2 && (!domain.IsMissing(err) || !errors.Is(historyErr, core.ErrNotFound)) {
				t.Fatalf("namespace %d: host=%v core=%v", i, err, historyErr)
			}
			densityClose(t, w)
		}
	}
	var count int
	if err := pool.QueryRow("SELECT (SELECT count(*) FROM astral_host.documents)+(SELECT count(*) FROM astral_core.sessions)").Scan(&count); err != nil || count != 0 {
		t.Fatalf("unscoped pool reuse returned %d rows: %v", count, err)
	}
}

// Compare a single hot workspace with the same parallelism spread across
// workspaces. Run real submissions through the SDK and observe durable RunEnd.
func densityActive(t *testing.T) {
	const turns = 10
	pool := densityPool(t)
	for _, shape := range [][2]int{{1, 1}, {1, 16}, {16, 1}} {
		n, sessions := shape[0], shape[1]
		t.Run(fmt.Sprintf("%dx%d", n, sessions), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			var requests atomic.Int64
			srv := httptest.NewServer(http.HandlerFunc(func(out http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				tag := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")[0]
				if err != nil || tag == "" || !strings.Contains(string(body), "workspace-"+tag) {
					t.Errorf("wrong workspace input at %q, %v", r.URL.Path, err)
				}
				requests.Add(1)
				out.Header().Set("Content-Type", "application/json")
				fmt.Fprint(out, `{"id":"reply","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"done"}}]}`)
			}))
			defer srv.Close()
			dir := t.TempDir()
			start := make(chan struct{})
			times := make([]time.Duration, n*sessions*turns)
			var wg sync.WaitGroup
			for i := range n {
				w := densityOpen(t, densityConfig(t, pool, dir))
				defer densityClose(t, w)
				tag := fmt.Sprintf("%03d", i)
				densitySeed(t, w, 0, sessions, srv.URL+"/"+tag)
				for j := range sessions {
					id := fmt.Sprintf("id-%06d", j)
					sub, err := w.runtime.Harness.SubscribeSession(ctx, id, 128)
					if err != nil {
						t.Fatal(err)
					}
					defer sub.Close()
					wg.Go(func() {
						select {
						case <-start:
						case <-ctx.Done():
							return
						}
						for turn := range turns {
							input := Input{ID: fmt.Sprint("in-", turn), Text: "workspace-" + tag}
							at := time.Now()
							receipt, err := w.Submit(ctx, id, input)
							if err != nil || receipt.Error != "" {
								t.Errorf("submit: %v %s", err, receipt.Error)
								return
							}
						events:
							for {
								select {
								case <-ctx.Done():
									t.Error(ctx.Err())
									return
								case e, ok := <-sub.Events:
									if !ok {
										t.Error("subscription closed")
										return
									}
									if e.Core != nil && e.Core.Type == core.EventRunEnd {
										if e.Core.Status != "completed" || e.Core.Error != "" {
											t.Errorf("run: %s %s", e.Core.Status, e.Core.Error)
											return
										}
										break events
									}
								}
							}
							times[(i*sessions+j)*turns+turn] = time.Since(at)
						}
					})
				}
			}
			before := densityRead(t, pool)
			waits := pool.Stats().WaitCount
			close(start)
			wg.Wait()
			if requests.Load() != int64(len(times)) {
				t.Fatalf("got %d requests, expected %d", requests.Load(), len(times))
			}
			densityReport(t, "active", before, times, pool, map[string]any{"workspaces": n, "sessions_each": sessions, "pool_waits": pool.Stats().WaitCount - waits})
		})
	}
}
