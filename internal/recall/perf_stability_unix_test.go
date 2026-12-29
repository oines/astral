//go:build darwin || linux

package recall

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/store/sqlite"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/testkit/perf"
)

func TestRecallRepeatedRunResourceStability(t *testing.T) {
	if testing.Short() {
		t.Skip("skip resource stability test in short mode")
	}
	const (
		agentID         = "stability-agent"
		sessionCount    = 20
		turnsPerSession = 40
	)
	dir := t.TempDir()
	store, err := persistence.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	history, err := sqlite.Open(filepath.Join(dir, "core.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer history.Close()
	ctx := t.Context()
	agent := domain.Agent{Meta: domain.Meta{ID: agentID}, Name: agentID}
	if err = store.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
		t.Fatal(err)
	}
	webDump := strings.Repeat(`{"title":"WMS 白皮书","url":"https://example.com/wms","summary":"仓储管理系统波次策略与库存周转分析内容详情。"}`+"\n", 120)
	cmdDump := strings.Repeat("INFO 2026-12-06 worker processed batch item status=ok latency_ms=12\n", 60)
	clock := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for s := range sessionCount {
		sid := fmt.Sprintf("stab-%03d", s)
		rec := domain.Session{Meta: domain.Meta{ID: sid}, AgentID: agentID, Title: sid, Source: "web"}
		if err = store.Save(ctx, "sessions", &rec.Meta, &rec); err != nil {
			t.Fatal(err)
		}
		entries := make([]core.Entry, 0, turnsPerSession*5+2)
		var head string
		add := func(e core.Entry) {
			clock = clock.Add(time.Second)
			e.ID = fmt.Sprintf("%s-e%04d", sid, len(entries))
			e.SessionID, e.Version, e.Time = sid, 1, clock
			if e.IsHistory() {
				e.ParentID, head = head, e.ID
			}
			entries = append(entries, e)
		}
		add(core.Entry{Kind: core.EntryCreated, Created: &core.CreationRecord{FormatVersion: core.FormatVersion, SessionID: sid, RolloutID: sid}})
		add(core.Entry{Kind: core.EntryConfiguration, Configuration: &core.Configuration{Selection: core.ModelSelection{ID: "model"}}})
		for turn := range turnsPerSession {
			uText := fmt.Sprintf("常规任务 %d", turn)
			if s == 3 && turn == 10 {
				uText = "帮我做一份商用 WMS 调研文档"
			}
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleUser, Content: core.Text(uText)}})
			toolName, args, resText := "exec_command", json.RawMessage(`{"cmd":"go test ./..."}`), cmdDump
			if turn%4 == 0 {
				toolName, args, resText = "web_search", json.RawMessage(`{"query":"WMS 调研"}`), webDump
			}
			callID := fmt.Sprintf("c-%d-%d", s, turn)
			call := core.ToolCall{ID: callID, Name: toolName, Arguments: args}
			asstID := fmt.Sprintf("%s-e%04d", sid, len(entries))
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleAssistant, Content: []core.Content{{Type: "tool_call", ToolCall: &call}}, FinishReason: core.FinishToolCalls}})
			add(core.Entry{Kind: core.EntryToolResult, Tool: &core.ToolRecord{
				Invocation: core.Invocation{SessionID: sid, AssistantID: asstID, ExecutionID: callID, Call: call},
				Result:     &core.ToolResult{Content: core.Text(resText), Outcome: core.OutcomeSucceeded},
			}})
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleAssistant, Content: core.Text("完成。")}})
		}
		if _, err = history.Commit(ctx, sid, core.Commit{ID: "init-" + sid, ExpectedVersion: 0, Entries: entries}); err != nil {
			t.Fatal(err)
		}
	}

	service := New(store, history, store.Directory)
	defer service.Close()

	// Cold backfill measurement.
	runtime.GC()
	b0 := perf.Read()
	first, err := service.Search(ctx, agentID, SearchRequest{Query: "WMS 调研", GroupBy: "session", Limit: 10})
	if err != nil || len(first.Hits) == 0 {
		t.Fatalf("cold backfill failed: %v", err)
	}
	runtime.GC()
	b1 := perf.Read()

	hitRef, hitSID := first.Hits[0].Ref, first.Hits[0].SessionID
	runBatch := func(n int) (perf.Sample, perf.Sample) {
		runtime.GC()
		start := perf.Read()
		b5, a40 := 5, 40
		zero := 0
		for range n {
			if _, err := service.Search(ctx, agentID, SearchRequest{Query: "WMS 调研", GroupBy: "session", Limit: 10}); err != nil {
				t.Fatal(err)
			}
			if _, err := service.Outline(ctx, agentID, hitSID, OutlineRequest{View: "steps", Around: hitRef, BeforeCount: &b5, AfterCount: &a40}); err != nil {
				t.Fatal(err)
			}
			if _, err := service.Read(ctx, agentID, hitSID, ReadRequest{Around: hitRef, Before: &zero, After: &zero, Length: 4000}); err != nil {
				t.Fatal(err)
			}
		}
		runtime.GC()
		end := perf.Read()
		return start, end
	}

	r1a, r1b := runBatch(50)
	r2a, r2b := runBatch(50)

	dbInfo, _ := os.Stat(filepath.Join(dir, "recall.db"))
	walInfo, _ := os.Stat(filepath.Join(dir, "recall.db-wal"))
	var walSize int64
	if walInfo != nil {
		walSize = walInfo.Size()
	}

	report := map[string]any{
		"backfill":  perf.Difference(b0, b1),
		"round1_50": perf.Difference(r1a, r1b),
		"round2_50": perf.Difference(r2a, r2b),
		"db_bytes":  dbInfo.Size(),
		"wal_bytes": walSize,
	}
	raw, _ := json.MarshalIndent(report, "", "  ")
	t.Logf("STABILITY_REPORT\n%s", raw)

	// Guard against runaway live heap growth between repeated rounds.
	if int64(r2b.HeapAlloc)-int64(r1b.HeapAlloc) > 4<<20 {
		t.Fatalf("live heap grew >4MiB across repeated rounds: round1=%d round2=%d", r1b.HeapAlloc, r2b.HeapAlloc)
	}
}
