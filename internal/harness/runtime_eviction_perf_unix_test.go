//go:build darwin || linux

package harness

import (
	"fmt"
	"os"
	goruntime "runtime"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

// TestIdleRuntimeImageRetention can run from the same source on a version
// before eviction exists and on a version that supports it.
func TestIdleRuntimeImageRetention(t *testing.T) {
	if os.Getenv("ASTRAL_IDLE_RUNTIME_PERF") != "1" {
		t.Skip("set ASTRAL_IDLE_RUNTIME_PERF=1 to measure 50 image sessions")
	}
	f := newFixture(t, 0, nil)
	sample := func(stage string) {
		goruntime.GC()
		var stats goruntime.MemStats
		goruntime.ReadMemStats(&stats)
		f.service.mu.Lock()
		count := len(f.service.runtimes)
		f.service.mu.Unlock()
		t.Logf("%s runtimes=%d live_heap=%d total_alloc=%d mallocs=%d rss=%d peak_rss=%d", stage, count,
			stats.HeapAlloc, stats.TotalAlloc, stats.Mallocs, longMemoryRSS(), longMemoryPeakRSS())
	}
	start := time.Now()
	image := longMemoryPNG()
	var ids []string
	for i := range 50 {
		session := f.session
		if i > 0 {
			var err error
			session, err = f.service.CreateSession(f.ctx, f.agent.ID, "Image retention fixture")
			if err != nil {
				t.Fatal(err)
			}
		}
		ids = append(ids, session.ID)
		r, err := f.service.open(f.ctx, session.ID)
		if err != nil {
			t.Fatal(err)
		}
		message := core.User("Keep these images in the active context.")
		message.ContextKind = "astral.fixture"
		for j := range 8 {
			message.Content = append(message.Content, core.Content{Type: "image", MediaType: "image/png",
				Data: longMemoryImage(image, i*8+j)})
		}
		if _, err := r.core.Load().InjectContext(f.ctx, core.Input{ID: fmt.Sprintf("image-context-%d", i), Contexts: []core.Message{message}}); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("Opened 50 image sessions in %s", time.Since(start))
	evict := func() {
		if reaper, ok := any(f.service).(interface{ evictIdleRuntimes(time.Time) }); ok {
			at := time.Now()
			reaper.evictIdleRuntimes(at.Add(20 * time.Minute))
			t.Logf("Eviction completed in %s", time.Since(at))
		}
	}
	sample("warm")
	evict()
	sample("idle")
	for range 2 {
		start = time.Now()
		for _, id := range ids {
			read, err := f.service.ReadContext(f.ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			imageCount := 0
			for _, message := range read.Request.Messages {
				for _, part := range message.Content {
					if part.Type == "image" && len(part.Data) > 0 {
						imageCount++
					}
				}
			}
			if imageCount != 8 {
				t.Fatalf("reopen %s: got %d images, want 8", id, imageCount)
			}
		}
		t.Logf("Read 50 image windows in %s", time.Since(start))
		evict()
		sample("after repeat")
	}
}
