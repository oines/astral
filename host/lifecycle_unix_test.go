//go:build !daemon && (darwin || linux)

package host

import (
	"bytes"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/oines/astral/internal/testkit/perf"
)

// Each pair reuses the same stores and Bot ID. Sample only after a warm-up
// so the measurements exclude first creation of schemas and connection pools.
func TestWorkspaceCycles(t *testing.T) {
	if os.Getenv("ASTRAL_WORKSPACE_CYCLES") != "1" {
		t.Skip("set ASTRAL_WORKSPACE_CYCLES=1 for repeated opens")
	}
	t.Run("SQLite", func(t *testing.T) { cycleWorkspaces(t, nil) })
	t.Run("PostgreSQL", func(t *testing.T) { cycleWorkspaces(t, sharedPool(t)) })
}

func cycleWorkspaces(t *testing.T, pool *sql.DB) {
	root := t.TempDir()
	var configs [2]Config
	var bots [2]Bot
	ctx := t.Context()
	for i := range configs {
		name := []string{"alpha", "beta"}[i]
		c := Config{Directory: filepath.Join(root, name)}
		if pool != nil {
			c.Directory = root
			c.Postgres = &Postgres{Pool: pool, Namespace: rand.Text(), Key: bytes.Repeat([]byte{byte(i + 1)}, 32)}
		}
		configs[i] = c
		w := openWorkspace(t, c)
		bot, err := w.CreateBot(ctx, Bot{Meta: Meta{ID: "same"}, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		bots[i] = bot
		if err = w.Close(); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	before := perf.Read()
	var pairs []time.Duration
	for range 25 {
		start := time.Now()
		var wg sync.WaitGroup
		for i, c := range configs {
			wg.Go(func() {
				w, err := Open(ctx, c)
				if err != nil {
					t.Error(err)
					return
				}
				bots[i], err = w.UpdateBot(ctx, bots[i])
				if err != nil {
					t.Error(err)
				}
				if err = w.Close(); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if t.Failed() {
			t.FailNow()
		}
		pairs = append(pairs, time.Since(start))
	}
	after := perf.Read()
	runtime.GC()
	live := perf.Read()
	sort.Slice(pairs, func(i, j int) bool { return pairs[i] < pairs[j] })
	data, err := json.Marshal(map[string]any{"pair_p50_ns": pairs[12], "pair_p95_ns": pairs[23], "resources": perf.Difference(before, after), "post_gc": live})
	if err != nil {
		t.Fatal(err)
	}
	t.Log(string(data))
}
