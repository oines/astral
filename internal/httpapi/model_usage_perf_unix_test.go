//go:build darwin || linux

package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"testing"

	"github.com/oines/astral/internal/auth"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/modelusage"
	"github.com/oines/astral/internal/testkit"
	"github.com/oines/astral/internal/testkit/perf"
)

// Exercise the Owner HTTP boundary over actual SQLite attempts. The first
// request is cold for the aggregation service, not for OS filesystem caches.
func TestModelUsageResources(t *testing.T) {
	if os.Getenv("ASTRAL_MODEL_USAGE_PERF") != "1" {
		t.Skip("set ASTRAL_MODEL_USAGE_PERF=1 to measure the usage endpoints")
	}
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return testkit.Text("done") })
	const sessions, turns = 32, 64
	var target string
	for index := range sessions {
		record, err := p.Harness.CreateSession(p.Context, p.Agent.ID, fmt.Sprintf("Usage %d", index))
		if err != nil {
			t.Fatal(err)
		}
		target = record.ID
		for n := range turns {
			if _, err := p.Harness.Submit(p.Context, record.ID, harness.InputRequest{ID: fmt.Sprintf("input-%d-%d", index, n), Text: "Count tokens"}); err != nil {
				t.Fatal(err)
			}
			p.Idle(t, record.ID)
		}
	}
	if err := p.Harness.Close(p.Context); err != nil {
		t.Fatal(err)
	}
	p.Harness = harness.New(p.Store, p.CoreStore, p.Harness.Models, p.Hub)
	authentication, err := auth.New(p.Store, &auth.Config{DesktopToken: "desktop-test-key"})
	if err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	defer func() {
		if server != nil {
			server.Close()
		}
	}()
	for i := range 20 {
		label, path := "warm", "/api/v1/usage/models?days=30"
		if i < 5 {
			label = "cold"
			if server != nil {
				server.Close()
			}
			server = httptest.NewServer(New(Config{Harness: p.Harness, Auth: authentication}))
		} else if i >= 15 {
			label, path = "timeline", "/api/v1/sessions/"+target+"/usage?days=30&limit=50"
		}
		var overview modelusage.Overview
		var timeline modelusage.Page
		var result any = &overview
		if label == "timeline" {
			result = &timeline
		}
		runtime.GC()
		start := perf.Read()
		response := request(t, p.Context, server, http.MethodGet, path, nil, true)
		err := json.NewDecoder(response.Body).Decode(result)
		response.Body.Close()
		end := perf.Read()
		var count int64
		for _, b := range overview.Buckets {
			count += b.Requests
		}
		if err != nil || response.StatusCode != http.StatusOK || overview.Partial ||
			(label != "timeline" && count != sessions*turns) || (label == "timeline" && (len(timeline.Items) != 50 || timeline.Next == "")) {
			t.Fatalf("HTTP %d: count %d, partial %v, err %v", response.StatusCode, count, overview.Partial, err)
		}
		runtime.GC()
		after := perf.Read()
		t.Logf("read=%d phase=%s sessions=%d attempts=%d wall_us=%d cpu_us=%d allocated=%d heap_gc=%d peak_rss=%d resident=%d io_available=%t read_bytes=%d write_bytes=%d",
			i, label, sessions, sessions*turns, end.CapturedAt.Sub(start.CapturedAt).Microseconds(), (end.CPUNS-start.CPUNS)/1000,
			end.TotalAlloc-start.TotalAlloc, after.HeapAlloc, after.PeakRSSBytes, after.ResidentBytes,
			end.IOAvailable, end.DiskReadBytes-start.DiskReadBytes, end.DiskWriteBytes-start.DiskWriteBytes)
	}
}
