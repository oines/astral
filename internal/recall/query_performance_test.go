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
	service := New(store, history, store.Directory)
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
	addFTS, err := tx.PrepareContext(ctx, "INSERT INTO blocks_fts(rowid,dialogue,tool,event) VALUES(?,?,'','')")
	if err != nil {
		b.Fatal(err)
	}
	defer addFTS.Close()
	addMeta, err := tx.PrepareContext(ctx, "INSERT INTO rollout_meta(rollout_id,head_id,head_seq,min_fork_seq) VALUES(?,?,?,NULL)")
	if err != nil {
		b.Fatal(err)
	}
	defer addMeta.Close()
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
		if _, err = addMeta.ExecContext(ctx, session, previous, recordsPerSession); err != nil {
			b.Fatal(err)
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
	b.Run("SearchSinglePage", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "performance-needle", Limit: 50})
			if err != nil || len(page.Hits) != 25 || page.NextCursor != "" {
				b.Fatalf("search single page: hits=%d cursor=%t err=%v", len(page.Hits), page.NextCursor != "", err)
			}
		}
	})
	b.Run("SearchGrouped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "performance-needle", GroupBy: "session", MaxPerSession: 2, Limit: 20})
			if err != nil || len(page.Hits) != 10 || page.NextCursor != "" {
				b.Fatalf("search grouped: hits=%d cursor=%t err=%v", len(page.Hits), page.NextCursor != "", err)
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

	service := New(store, history, store.Directory)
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

// Mirror production topology observed on live server:
// 140 linear sessions + 1 giant 20,000-entry forked rollout with 6 branches,
// with 75% of common-term occurrences living in tool logs (not dialogue).
func BenchmarkRecallProductionTopology(b *testing.B) {
	store, err := persistence.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	history := indexedBenchmarkHistory{states: map[string]core.RuntimeState{}}
	service := New(store, history, store.Directory)
	b.Cleanup(func() { _ = service.Close() })

	const (
		agentID            = "prod-topo"
		linearSessions     = 140
		linearEntries      = 200
		giantRollout       = "giant-forked-rollout"
		giantPrefixEntries = 20000
		forkBranches       = 6
		branchEntries      = 200
	)
	ctx := b.Context()
	if err = store.Update(ctx, func(tx *persistence.Tx) error {
		agent := domain.Agent{Meta: domain.Meta{ID: agentID}, Name: agentID}
		if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			return err
		}
		for i := range linearSessions {
			id := fmt.Sprintf("lin-%03d", i)
			item := domain.Session{Meta: domain.Meta{ID: id}, AgentID: agentID, Title: id, Source: "web"}
			if err := tx.Save(ctx, "sessions", &item.Meta, &item); err != nil {
				return err
			}
		}
		for i := range forkBranches {
			id := fmt.Sprintf("fork-%02d", i)
			item := domain.Session{Meta: domain.Meta{ID: id}, AgentID: agentID, Title: id, Source: "im"}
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
	addBlock, err := tx.PrepareContext(ctx, "INSERT INTO blocks VALUES(NULL,?,?,0,?,?,?,?,?,0,0,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addBlock.Close()
	addFTS, err := tx.PrepareContext(ctx, "INSERT INTO blocks_fts(rowid,dialogue,tool,event) VALUES(?,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addFTS.Close()
	addMeta, err := tx.PrepareContext(ctx, "INSERT INTO rollout_meta(rollout_id,head_id,head_seq,min_fork_seq) VALUES(?,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addMeta.Close()

	base := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	plainDlg := "常规会话内容讨论与状态确认，检查服务运行正常。"
	hitDlg := "这是一份重要的架构方案调研文档，涵盖部署与容灾策略。"
	toolNoise := "exec_command output: 部署 方案 调研 检查日志 status=ok duration_ms=15"
	plainTok := tokenizeForIndex(plainDlg)
	hitTok := tokenizeForIndex(hitDlg)
	toolTok := tokenizeForIndex(toolNoise)
	postForkHit := "分支专属部署方案验收结论 post-fork-marker"
	postForkTok := tokenizeForIndex(postForkHit)

	insertRow := func(rollout, entryID, parentID, writerID string, seq int, at int64, isTool bool, body, toks string) {
		if _, err = addEntry.ExecContext(ctx, rollout, entryID, parentID, writerID, seq, at, at); err != nil {
			b.Fatal(err)
		}
		kind, role, toolName, scope := "message", "user", "", "dialogue"
		dTok, tTok := toks, ""
		if isTool {
			kind, role, toolName, scope = "tool_result", "tool", "exec_command", "tool"
			dTok, tTok = "", toks
		}
		res, execErr := addBlock.ExecContext(ctx, rollout, entryID, kind, role, toolName, "", "", scope, utf8.RuneCountInString(body), body)
		if execErr != nil {
			b.Fatal(execErr)
		}
		rowID, _ := res.LastInsertId()
		if _, err = addFTS.ExecContext(ctx, rowID, dTok, tTok, ""); err != nil {
			b.Fatal(err)
		}
	}

	// 140 linear sessions
	for i := range linearSessions {
		sid := fmt.Sprintf("lin-%03d", i)
		var prev string
		for j := range linearEntries {
			eid := fmt.Sprintf("%s-e%04d", sid, j)
			at := base + int64(i*linearEntries+j)*int64(time.Millisecond)
			if j%10 == 0 {
				insertRow(sid, eid, prev, sid, j+1, at, true, toolNoise, toolTok)
			} else if i%10 == 0 && j == 100 {
				insertRow(sid, eid, prev, sid, j+1, at, false, hitDlg, hitTok)
			} else {
				insertRow(sid, eid, prev, sid, j+1, at, false, plainDlg, plainTok)
			}
			prev = eid
		}
		if _, err = addMeta.ExecContext(ctx, sid, prev, linearEntries, nil); err != nil {
			b.Fatal(err)
		}
		history.states[sid] = core.RuntimeState{RolloutID: sid, Branch: core.Projection{HeadID: prev}}
	}

	// 1 giant 20,000-entry forked rollout with 6 branches after seq=20000
	var prev string
	var earlyEntryID string
	for j := range giantPrefixEntries {
		eid := fmt.Sprintf("gp-%05d", j)
		at := base + int64(100000+j)*int64(time.Millisecond)
		if j == 50 {
			earlyEntryID = eid
			insertRow(giantRollout, eid, prev, "fork-00", j+1, at, false, hitDlg, hitTok)
		} else if j%20 == 0 {
			insertRow(giantRollout, eid, prev, "fork-00", j+1, at, true, toolNoise, toolTok)
		} else if j%2000 == 0 {
			insertRow(giantRollout, eid, prev, "fork-00", j+1, at, false, hitDlg, hitTok)
		} else {
			insertRow(giantRollout, eid, prev, "fork-00", j+1, at, false, plainDlg, plainTok)
		}
		prev = eid
	}
	forkParentID := prev
	seqCounter := giantPrefixEntries
	var lastHead string
	for f := range forkBranches {
		sid := fmt.Sprintf("fork-%02d", f)
		branchPrev := forkParentID
		for j := range branchEntries {
			seqCounter++
			eid := fmt.Sprintf("fb-%02d-%04d", f, j)
			at := base + int64(200000+seqCounter)*int64(time.Millisecond)
			if j == branchEntries-5 {
				insertRow(giantRollout, eid, branchPrev, sid, seqCounter, at, false, postForkHit, postForkTok)
			} else if j%5 == 0 {
				insertRow(giantRollout, eid, branchPrev, sid, seqCounter, at, true, toolNoise, toolTok)
			} else {
				insertRow(giantRollout, eid, branchPrev, sid, seqCounter, at, false, plainDlg, plainTok)
			}
			branchPrev = eid
		}
		lastHead = branchPrev
		history.states[sid] = core.RuntimeState{RolloutID: giantRollout, Branch: core.Projection{HeadID: branchPrev}}
	}
	if _, err = addMeta.ExecContext(ctx, giantRollout, lastHead, seqCounter, giantPrefixEntries); err != nil {
		b.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}

	// Warm head cache once (simulating steady-state running server)
	warmPage, err := service.Search(ctx, agentID, SearchRequest{Query: "方案", GroupBy: "session", MaxPerSession: 2, Limit: 20})
	if err != nil || len(warmPage.Hits) == 0 {
		b.Fatalf("warmup search failed: hits=%d err=%v", len(warmPage.Hits), err)
	}
	earlyRef := encode(reference{
		Version: 1, SessionID: "fork-00", RolloutID: giantRollout,
		HeadID: history.states["fork-00"].Branch.HeadID, EntryID: earlyEntryID, Part: 0, Start: 0, End: 10,
	})

	b.Run("SearchCommonDialogueGrouped", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "方案", GroupBy: "session", MaxPerSession: 2, Limit: 30})
			if err != nil || len(page.Hits) == 0 {
				b.Fatalf("search grouped: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b.Run("SearchCommonDialogueFlat", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "调研", Limit: 30})
			if err != nil || len(page.Hits) == 0 {
				b.Fatalf("search flat: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b.Run("SearchPostForkMarker", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "post-fork-marker", Limit: 20})
			if err != nil || len(page.Hits) != forkBranches {
				b.Fatalf("search post-fork: hits=%d err=%v", len(page.Hits), err)
			}
		}
	})
	b5, a20 := 5, 20
	b.Run("OutlineAroundEarlyInGiantFork", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Outline(ctx, agentID, "fork-00", OutlineRequest{View: "steps", Around: earlyRef, BeforeCount: &b5, AfterCount: &a20})
			if err != nil || len(page.Items) == 0 {
				b.Fatalf("outline around early: items=%d err=%v", len(page.Items), err)
			}
		}
	})
	b2, a2 := 2, 2
	b.Run("ReadAroundEarlyInGiantFork", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Read(ctx, agentID, "fork-00", ReadRequest{Around: earlyRef, Before: &b2, After: &a2})
			if err != nil || len(page.Items) != 5 {
				b.Fatalf("read around early: items=%d err=%v", len(page.Items), err)
			}
		}
	})
}
