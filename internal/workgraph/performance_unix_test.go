//go:build darwin || linux

package workgraph

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/testkit/perf"
)

// Exercise real storage, caller scopes and projection across concurrent
// consumers. No provider or running Astral installation is needed.
func TestWorkGraphParallelProjectionCost(t *testing.T) {
	if os.Getenv("ASTRAL_WORK_FANOUT") == "" {
		t.Skip("set ASTRAL_WORK_FANOUT=1")
	}
	g := graphTest(t)
	ctx := t.Context()
	const readers = 50
	var sessions [readers]string
	for i := range readers {
		sessions[i] = fmt.Sprintf("reader-%d", i)
		row := domain.Session{Meta: domain.Meta{ID: sessions[i]}, AgentID: "bot", Source: "subagent", SubagentParentID: "one"}
		if err := g.store.Save(ctx, "sessions", &row.Meta, &row); err != nil {
			t.Fatal(err)
		}
	}
	first := g.add("one", "本地写入")
	second := g.add("one", "双端同步")
	if err := g.store.Update(ctx, func(tx *persistence.Tx) error {
		for i := range 10000 {
			n := domain.WorkNode{Title: fmt.Sprintf("验证 %d", i), SessionID: "two", Refs: []string{first}}
			if _, err := tx.WriteWork(ctx, "bot", domain.WorkWrite{Op: "add", Node: n, Actor: "two"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	var checkpoints [readers]Projection
	measure := func(label string, iterations int, firstPage bool) {
		t.Helper()
		times := make([]int64, readers*iterations)
		sizes := make([]int, readers*iterations)
		runtime.GC()
		before := perf.Read()
		start := time.Now()
		var wg sync.WaitGroup
		for i := range readers {
			wg.Go(func() {
				for turn := range iterations {
					k := i*iterations + turn
					then := time.Now()
					msg, p, err := g.s.Project(ctx, "bot", sessions[i], checkpoints[i], firstPage, nil)
					times[k] = time.Since(then).Nanoseconds()
					if err != nil {
						t.Error(err)
						return
					}
					sizes[k] = utf8.RuneCountInString(msg)
					if label == "increment" && (!strings.Contains(msg, "(+30 new)") || !strings.Contains(msg, "双端汇合")) {
						t.Errorf("lost a branch %q", msg)
						return
					}
					if label == "many-roots" && strings.Count(msg, "独立方向") != 1000 {
						t.Error("incomplete root directory")
						return
					}
					if !firstPage && label != "increment" && msg != "" {
						t.Errorf("repeated graph %s", msg)
						return
					}
					checkpoints[i] = p
				}
			})
		}
		wg.Wait()
		wall := time.Since(start)
		after := perf.Read()
		runtime.GC()
		retained := perf.Read()
		slices.Sort(times)
		total := 0
		for _, n := range sizes {
			total += n
		}
		m := perf.Difference(before, after)
		m["stage"] = label
		m["calls"] = len(times)
		m["p50_ns"] = times[(len(times)-1)/2]
		m["p95_ns"] = times[(95*len(times)+99)/100-1]
		m["max_ns"] = times[len(times)-1]
		m["added_chars"] = total
		m["wall_ns"] = wall.Nanoseconds()
		m["post_gc_heap_bytes"] = retained.HeapAlloc
		raw, _ := json.Marshal(m)
		t.Log(string(raw))
	}
	measure("initial", 1, true)
	for i := range 30 {
		g.add("two", fmt.Sprintf("新测试 %d", i), first)
	}
	g.add("two", "双端汇合", first, second)
	measure("increment", 1, false)
	measure("steady", 1000, false)
	// A received change outside the audience is not a reason to repeat a
	// full database lookup for each of the next thousand ordinary turns.
	g.add("private", "hidden")
	measure("hidden", 10, false)
	// A wide set of independent projects must not disappear behind the
	// recent sample or the explicit tool's normal pagination.
	if err := g.store.Update(ctx, func(tx *persistence.Tx) error {
		for i := range 1000 {
			n := domain.WorkNode{Title: fmt.Sprintf("独立方向 %04d", i), SessionID: "one"}
			if _, err := tx.WriteWork(ctx, "bot", domain.WorkWrite{Op: "add", Node: n, Actor: "one"}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	measure("many-roots", 1, true)
	measure("steady-after-roots", 1000, false)
}
