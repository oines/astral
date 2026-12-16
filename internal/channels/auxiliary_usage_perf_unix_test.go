//go:build darwin || linux

package channels

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelusage"
	"github.com/oines/astral/internal/testkit"
	"github.com/oines/astral/internal/testkit/perf"
)

// TestAuxiliaryUsageResources uses the real Host database, Bridge, SDK,
// loopback provider and dashboard service. Run one case per process so that
// the OS high-water mark is comparable. The old source uses the same test
// via a Go overlay; only its expected counts differ.
func TestAuxiliaryUsageResources(t *testing.T) {
	scenario := os.Getenv("ASTRAL_AUX_PERF")
	if scenario == "" {
		t.Skip("set ASTRAL_AUX_PERF to probe, parallel, invalid or verify")
	}
	const width, batchSize, batches = 8, 128, 8
	workers := width
	switch scenario {
	case "probe":
		workers = 1
	case "parallel", "invalid", "verify":
	default:
		t.Fatal("unknown auxiliary performance case")
	}
	baseline := os.Getenv("ASTRAL_AUX_PERF_BASELINE") == "1"
	p := testkit.New(t, 0, func(_ context.Context, _ int, request map[string]any) any {
		if !strings.Contains(string(testkit.JSON(request["tools"])), `"name":"decide"`) {
			t.Error("unexpected model generation")
		}
		reply := testkit.Tool("decide", map[string]bool{"participate": false})
		if scenario == "invalid" {
			// Billable response, but there is no valid participation decision.
			reply = testkit.Text("invalid decision").(map[string]any)
		}
		reply["usage"] = map[string]any{"prompt_tokens": 200, "completion_tokens": 5,
			"prompt_tokens_details": map[string]any{"cached_tokens": 125}}
		return reply
	})
	var call func(int) error
	if scenario == "verify" {
		profiles := make([]string, width)
		for i := range profiles {
			profile := p.Profile
			profile.Name, profile.ModelID = fmt.Sprintf("Verification %d", i), fmt.Sprintf("fixture-%d", i)
			profile.Meta = domain.Meta{}
			profile.Overrides = p.Profile.Recommendations
			if err := p.Harness.Models.SaveProfile(p.Context, &profile); err != nil {
				t.Fatal(err)
			}
			profiles[i] = profile.ID
		}
		call = func(i int) error {
			verdict, err := p.Harness.Models.Verify(p.Context, profiles[i])
			if err != nil || verdict.ToolReplay != "supported" || verdict.ToolCalling != "supported" {
				return fmt.Errorf("verification failed: %+v (%v)", verdict, err)
			}
			return nil
		}
	} else {
		service := New(p.Store, p.Harness)
		bot := newBot(t)
		connection := bot.connection(t, service, p.Agent.ID)
		bindings := make([]domain.ConversationBinding, width)
		for i := range bindings {
			bindings[i] = createBinding(t, p, service, connection, fmt.Sprintf("-%d", 100+i), "")
		}
		view := core.Context{Request: core.Request{Messages: []core.Message{
			{Role: core.RoleUser, ContextKind: "summary", Content: core.Text(strings.Repeat("Synthetic prior summary. ", 16))},
			{Role: core.RoleUser, ContextKind: "im.observation", Content: core.Text(strings.Repeat("Synthetic group activity. ", 16))},
		}}}
		call = func(i int) error {
			participate, err := service.shouldParticipate(p.Context, bindings[i], view)
			if participate || (err != nil) != (scenario == "invalid") {
				return fmt.Errorf("unexpected decision: participate=%v err=%v", participate, err)
			}
			return nil
		}
		defer func() {
			if bot.sends.Load() != 0 || p.Requests.Load() != width+batchSize*batches {
				t.Errorf("unexpected sends or requests: %d / %d", bot.sends.Load(), p.Requests.Load())
			}
		}()
	}

	overview := modelusage.New(p.Store, p.CoreStore, p.Harness.Timezone)
	read := func() modelusage.Overview {
		result, err := overview.Overview(p.Context, 30)
		if err != nil || result.Partial {
			t.Fatalf("overview incomplete: %v", err)
		}
		return result
	}
	sum := func(v modelusage.Overview) modelusage.Counts {
		var c modelusage.Counts
		for _, b := range v.Buckets {
			c.Requests += b.Requests
			c.ReportedRequests += b.ReportedRequests
			c.InputTokens += b.InputTokens
			c.OutputTokens += b.OutputTokens
			c.CacheKnownInputTokens += b.CacheKnownInputTokens
			c.CachedInputTokens += b.CachedInputTokens
		}
		return c
	}
	// Warm up the connection, model adapter and each binding or profile.
	for i := range width {
		if err := call(i); err != nil {
			t.Fatal(err)
		}
	}
	initial := sum(read())
	check := func(value modelusage.Overview, operations int64) {
		expected := initial
		if !baseline {
			expected.Requests += operations
			expected.ReportedRequests += operations
			expected.OutputTokens += 5 * operations
			if scenario == "verify" {
				// testkit returns a tool call without usage, followed by a
				// reply with 20 input / 5 output tokens and no cache data.
				expected.Requests += operations
				expected.InputTokens += 20 * operations
			} else {
				expected.InputTokens += 200 * operations
				expected.CacheKnownInputTokens += 200 * operations
				expected.CachedInputTokens += 125 * operations
			}
		}
		if got := sum(value); got != expected {
			t.Fatalf("dashboard got %+v, expected %+v after %d operations", got, expected, operations)
		}
	}

	path := filepath.Join(p.Store.Directory, "astral.db")
	database, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()
	checkpoint := func() {
		var busy, frames, done int
		if err := database.QueryRowContext(p.Context, "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &frames, &done); err != nil || busy != 0 {
			t.Fatalf("checkpoint busy=%d frames=%d done=%d err=%v", busy, frames, done, err)
		}
	}
	checkpoint()
	t.Logf("aux-config scenario=%s baseline=%t procs=%d go=%s initial=%+v", scenario, baseline, runtime.GOMAXPROCS(0), runtime.Version(), initial)
	emit := func(phase string, n int, before, after perf.Sample, elapsed []int64) {
		runtime.GC()
		alive := perf.Read()
		metrics := perf.Difference(before, after)
		metrics["phase"], metrics["iteration"], metrics["scenario"] = phase, n, scenario
		metrics["heap_gc"], metrics["rss_gc"], metrics["latencies_ns"] = alive.HeapAlloc, alive.ResidentBytes, elapsed
		for _, suffix := range []string{"", "-wal", "-shm"} {
			file, err := os.Stat(path + suffix)
			if err != nil {
				t.Fatal(err)
			}
			metrics["host"+suffix] = file.Size()
			metrics["allocated_host"+suffix] = file.Sys().(*syscall.Stat_t).Blocks * 512
		}
		raw, err := json.Marshal(metrics)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("aux-sample %s", raw)
	}
	start := perf.Read()
	emit("initial", 0, start, start, nil)
	for n := 1; n <= batches; n++ {
		latency := make([]int64, batchSize)
		failures := make([]error, workers)
		var group sync.WaitGroup
		runtime.GC()
		before := perf.Read()
		for lane := range workers {
			group.Go(func() {
				for i := lane; i < batchSize; i += workers {
					begin := time.Now()
					if err := call(i % width); err != nil {
						failures[lane] = err
						return
					}
					latency[i] = time.Since(begin).Nanoseconds()
				}
			})
		}
		group.Wait()
		// Individual latency measures response delivery. Batch totals must also
		// include all writes from those responses, including the last commit.
		if err := p.Store.FlushAuxiliaryUsage(p.Context); err != nil {
			t.Fatal(err)
		}
		after := perf.Read()
		for _, failure := range failures {
			if failure != nil {
				t.Fatal(failure)
			}
		}
		emit("write", n, before, after, latency)
		check(read(), int64(n*batchSize))
	}
	snapshot := perf.Read()
	checkpoint()
	emit("checkpoint", 0, snapshot, perf.Read(), nil)
	for n := range 16 {
		runtime.GC()
		before := perf.Read()
		value := read()
		after := perf.Read()
		check(value, batches*batchSize)
		emit("read", n, before, after, nil)
	}
	runtime.KeepAlive(call)
	runtime.KeepAlive(overview)
}
