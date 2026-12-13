package recall

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/store/sqlite"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type indexedBenchmarkHistory struct {
	core.Store
	states map[string]core.RuntimeState
}

func (history indexedBenchmarkHistory) LoadState(_ context.Context, session string) (core.RuntimeState, error) {
	if state, ok := history.states[session]; ok {
		return state, nil
	}
	return core.RuntimeState{}, core.ErrNotFound
}

// Measure warm public Search and Read with 200 authorized Sessions and a
// 100,000-entry prebuilt text index. Keep the cold Core backfill out of timing.
func BenchmarkRecallIndexedQueries(b *testing.B) {
	store, err := persistence.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	history := indexedBenchmarkHistory{states: map[string]core.RuntimeState{}}
	service := New(store, history)
	b.Cleanup(func() { _ = service.Close() })
	const agentID, firstSession = "bench", "session-000"
	const sessionCount, recordsPerSession = 200, 500
	ctx := b.Context()
	if err = store.Update(ctx, func(tx *persistence.Tx) error {
		agent := domain.Agent{Meta: domain.Meta{ID: agentID}, Name: agentID}
		if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			return err
		}
		for i := range sessionCount {
			id := fmt.Sprintf("session-%03d", i)
			item := domain.Session{Meta: domain.Meta{ID: id}, AgentID: agentID, Title: id, Source: "web"}
			if err := tx.Save(ctx, "sessions", &item.Meta, &item); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	db, release, err := service.acquireDatabase(ctx)
	if err != nil {
		b.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		release()
		b.Fatal(err)
	}
	defer tx.Rollback()
	defer release()
	addEntry, err := tx.PrepareContext(ctx, "INSERT INTO entries VALUES(?,?,?,?,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addEntry.Close()
	addBlock, err := tx.PrepareContext(ctx, "INSERT INTO blocks VALUES(NULL,?,?,0,'message','user','','','',0,0,'dialogue',?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addBlock.Close()
	addFTS, err := tx.PrepareContext(ctx, "INSERT INTO blocks_fts(rowid,tokens) VALUES(?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addFTS.Close()
	text := strings.Repeat("A retained observation with an everyday subject. 会话记录。 ", 3)
	textChars := utf8.RuneCountInString(text)
	needleText := text + " performance-needle"
	needleChars := utf8.RuneCountInString(needleText)
	textTokens := tokenizeForIndex(text)
	needleTokens := tokenizeForIndex(needleText)
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	var rowID int64
	for i := range sessionCount {
		session := fmt.Sprintf("session-%03d", i)
		var previous string
		for j := range recordsPerSession {
			id := fmt.Sprintf("entry-%03d", j)
			at := base + int64(i*recordsPerSession+j)
			if _, err = addEntry.ExecContext(ctx, session, id, previous, session, j+1, at, at); err != nil {
				b.Fatal(err)
			}
			body, chars, toks := text, textChars, textTokens
			if i%40 == 0 && j%100 == 0 {
				body, chars, toks = needleText, needleChars, needleTokens
			}
			res, execErr := addBlock.ExecContext(ctx, session, id, chars, body)
			if execErr != nil {
				b.Fatal(execErr)
			}
			rowID, _ = res.LastInsertId()
			if _, err = addFTS.ExecContext(ctx, rowID, toks); err != nil {
				b.Fatal(err)
			}
			previous = id
		}
		history.states[session] = core.RuntimeState{RolloutID: session, Branch: core.Projection{HeadID: previous}}
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.Run("Search", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "performance-needle", Limit: 20})
			if err != nil || len(page.Hits) != 20 || page.NextCursor == "" {
				b.Fatalf("search: hits=%d cursor=%t err=%v", len(page.Hits), page.NextCursor != "", err)
			}
		}
	})
	b.Run("Read", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Read(ctx, agentID, firstSession, ReadRequest{Limit: 20})
			if err != nil || len(page.Items) != 20 || page.OlderCursor == "" {
				b.Fatalf("read: items=%d cursor=%t err=%v", len(page.Items), page.OlderCursor != "", err)
			}
		}
	})
}

// Measure realistic mixed dialogue + tool + web_search + control-plane workload:
// cold backfill latency, recall.db size, 2-char Chinese search, and multi-term search.
func BenchmarkRecallMixedCorpus(b *testing.B) {
	const (
		agentID         = "mixed-bench"
		sessionCount    = 20
		turnsPerSession = 40 // ~4 entries/turn => ~3,200 entries total
	)
	dir := b.TempDir()
	store, err := persistence.Open(dir)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	history, err := sqlite.Open(filepath.Join(dir, "core.db"))
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = history.Close() })
	ctx := b.Context()
	agent := domain.Agent{Meta: domain.Meta{ID: agentID}, Name: agentID}
	if err = store.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
		b.Fatal(err)
	}

	webDump := strings.Repeat(`{"title":"WMS 白皮书","url":"https://example.com/wms","summary":"仓储管理系统波次策略与库存周转分析内容详情。"}`+"\n", 120) // ~14KB
	cmdDump := strings.Repeat("INFO 2026-12-06 worker processed batch item status=ok latency_ms=12\n", 60)                        // ~4KB
	clock := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)

	for s := range sessionCount {
		sid := fmt.Sprintf("mixed-%03d", s)
		rec := domain.Session{Meta: domain.Meta{ID: sid}, AgentID: agentID, Title: fmt.Sprintf("Session %03d", s), Source: "web", CWD: fmt.Sprintf("/work/proj-%d", s%4)}
		if err = store.Save(ctx, "sessions", &rec.Meta, &rec); err != nil {
			b.Fatal(err)
		}
		entries := make([]core.Entry, 0, turnsPerSession*5+2)
		var head string
		add := func(e core.Entry) {
			clock = clock.Add(time.Second)
			e.ID = fmt.Sprintf("%s-e%04d", sid, len(entries))
			e.SessionID = sid
			e.Version = 1
			e.Time = clock
			if e.IsHistory() {
				e.ParentID = head
				head = e.ID
			}
			entries = append(entries, e)
		}
		add(core.Entry{Kind: core.EntryCreated, Created: &core.CreationRecord{FormatVersion: core.FormatVersion, SessionID: sid, RolloutID: sid}})
		add(core.Entry{Kind: core.EntryConfiguration, Configuration: &core.Configuration{Selection: core.ModelSelection{ID: "model"}}})
		for turn := range turnsPerSession {
			userText := fmt.Sprintf("请帮我处理第 %d 步常规任务，检查配置和日志。", turn)
			asstText := fmt.Sprintf("已完成第 %d 步处理，结果正常。", turn)
			if s == 3 && turn == 10 {
				userText = "帮我做一份商用 WMS 调研文档，重点看波次策略和富勒架构。"
				asstText = "已完成商用 WMS 调研文档，拆成五路并行调研并输出九节报告。"
			} else if s%5 == 0 && turn == 20 {
				userText = "做一份行业调研，看看竞品文档结构。"
			}
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleUser, Content: core.Text(userText)}})
			// Control-plane noise (model switch + identity)
			if turn%5 == 0 {
				m := core.User("Host model switched from A to B.")
				m.ContextKind = "astral.model"
				add(core.Entry{Kind: core.EntryContext, Message: &m})
			}
			// Tool call + result (alternating web_search 14KB and exec_command 4KB)
			toolName := "exec_command"
			args := json.RawMessage(`{"cmd":"go test ./..."}`)
			resText := cmdDump
			if turn%4 == 0 {
				toolName = "web_search"
				args = json.RawMessage(`{"query":"WMS 调研 行业报告"}`)
				resText = webDump
			}
			callID := fmt.Sprintf("call-%d-%d", s, turn)
			call := core.ToolCall{ID: callID, Name: toolName, Arguments: args}
			asstID := fmt.Sprintf("%s-e%04d", sid, len(entries))
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleAssistant, Content: []core.Content{{Type: "tool_call", ToolCall: &call}}, FinishReason: core.FinishToolCalls}})
			add(core.Entry{Kind: core.EntryToolResult, Tool: &core.ToolRecord{
				Invocation: core.Invocation{SessionID: sid, AssistantID: asstID, ExecutionID: callID, Call: call},
				Result:     &core.ToolResult{Content: core.Text(resText), Outcome: core.OutcomeSucceeded},
			}})
			add(core.Entry{Kind: core.EntryMessage, Message: &core.Message{Role: core.RoleAssistant, Content: core.Text(asstText), FinishReason: core.FinishStop}})
		}
		if _, err = history.Commit(ctx, sid, core.Commit{ID: "init-" + sid, ExpectedVersion: 0, Entries: entries}); err != nil {
			b.Fatal(err)
		}
	}

	service := New(store, history)
	b.Cleanup(func() { _ = service.Close() })

	// Measure one-shot cold backfill + disk footprint
	runtime.GC()
	var memBefore, memAfter runtime.MemStats
	runtime.ReadMemStats(&memBefore)
	t0 := time.Now()
	first, err := service.Search(ctx, agentID, SearchRequest{Query: "调研", Limit: 20})
	backfillDur := time.Since(t0)
	if err != nil || len(first.Hits) == 0 {
		b.Fatalf("cold backfill search: hits=%d err=%v", len(first.Hits), err)
	}
	runtime.GC()
	runtime.ReadMemStats(&memAfter)
	info, err := os.Stat(filepath.Join(dir, "recall.db"))
	if err != nil {
		b.Fatal(err)
	}
	var walSize int64
	if wi, werr := os.Stat(filepath.Join(dir, "recall.db-wal")); werr == nil {
		walSize = wi.Size()
	}
	var blocksBytes, ftsBytes, entriesBytes int64
	if db, release, dberr := service.acquireDatabase(ctx); dberr == nil {
		_ = db.QueryRowContext(ctx, `SELECT
			coalesce(sum(CASE WHEN name='blocks' THEN pgsize END),0),
			coalesce(sum(CASE WHEN name LIKE 'blocks_fts%' THEN pgsize END),0),
			coalesce(sum(CASE WHEN name='entries' THEN pgsize END),0)
			FROM dbstat`).Scan(&blocksBytes, &ftsBytes, &entriesBytes)
		release()
	}
	b.Logf("MIXED_METRICS backfill=%s db_bytes=%d wal_bytes=%d blocks_bytes=%d fts_bytes=%d entries_bytes=%d live_heap_delta=%d hits_sample=%d",
		backfillDur, info.Size(), walSize, blocksBytes, ftsBytes, entriesBytes, int64(memAfter.HeapAlloc)-int64(memBefore.HeapAlloc), len(first.Hits))

	b.Run("Search2CharCJK", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "调研", Limit: 20})
			if err != nil || len(page.Hits) == 0 {
				b.Fatalf("2-char CJK search: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b.Run("SearchMultiTerm", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "WMS 调研", Limit: 20})
			if err != nil || len(page.Hits) == 0 {
				b.Fatalf("multi-term search: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b.Run("SearchGrouped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "调研", GroupBy: "session", MaxPerSession: 2, Limit: 10})
			if err != nil || len(page.Hits) == 0 {
				b.Fatalf("grouped search: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b.Run("OutlineSteps", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Outline(ctx, agentID, "mixed-003", OutlineRequest{View: "steps", Limit: 100})
			if err != nil || len(page.Items) == 0 {
				b.Fatalf("outline steps: items=%d err=%v", len(page.Items), err)
			}
		}
	})
	b.Run("OutlineUser", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Outline(ctx, agentID, "mixed-003", OutlineRequest{View: "user", Limit: 100})
			if err != nil || len(page.Items) == 0 {
				b.Fatalf("outline user: items=%d err=%v", len(page.Items), err)
			}
		}
	})
	sampleRef := first.Hits[0].Ref
	sampleSID := first.Hits[0].SessionID
	b5, a40 := 5, 40
	b.Run("OutlineAround", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Outline(ctx, agentID, sampleSID, OutlineRequest{View: "steps", Around: sampleRef, BeforeCount: &b5, AfterCount: &a40})
			if err != nil || len(page.Items) == 0 {
				b.Fatalf("outline around: items=%d err=%v", len(page.Items), err)
			}
		}
	})
}
