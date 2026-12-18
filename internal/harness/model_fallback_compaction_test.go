package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const (
	fallbackCompactHistory = "ORIGINAL_PUBLIC_HISTORY_7826"
	fallbackCompactTool    = "COMPLETED_LOCAL_READ_9153"
	fallbackCompactFailed  = "FAILED_SUMMARY_MUST_NOT_ENTER_CONTEXT_2671"
	fallbackCompactSummary = "Recovered summary preserves the original public historical observations."
)

func TestModelFallbackObserverSettlesWhenMaintenanceEnds(t *testing.T) {
	maintenanceStarted := make(chan struct{})
	allowSummary := make(chan struct{})
	finishSummary := sync.OnceFunc(func() { close(allowSummary) })
	f := newFixture(t, 0, func(ctx context.Context, index int, _ map[string]any) any {
		if index == 3 {
			close(maintenanceStarted)
			select {
			case <-allowSummary:
			case <-ctx.Done():
				return nil
			}
		}
		return fallbackCompactText(fallbackCompactSummary)
	})
	defer finishSummary()
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	r, err := f.service.open(ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	observed := r.core.Load()
	var last *core.Run
	for i, input := range []string{strings.Repeat("Record an observation before compaction. ", 2500), "Complete another turn."} {
		result, err := observed.Prompt(ctx, core.Input{ID: fmt.Sprintf("maintenance-run-%d", i), Message: core.User(input)})
		if err != nil {
			t.Fatal(err)
		}
		last = result.Run
		if result, err := last.Wait(ctx); err != nil || result.Status != "completed" {
			t.Fatalf("seed Run: %+v, %v", result, err)
		}
	}
	if err := r.prepareModelFallback(ctx, nil); err != nil {
		t.Fatal(err)
	}
	compacted := make(chan error, 1)
	go func() {
		_, err := observed.Compact(ctx, "Summarize earlier observations.")
		compacted <- err
	}()
	select {
	case <-maintenanceStarted:
	case err := <-compacted:
		t.Fatalf("maintenance ended before the observer started: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	r.acpRun.Store(last)
	r.observeModelFallbackRun(last)
	eventually(t, ctx, func() bool { return r.acpRun.Load() == nil })
	// Keep maintenance open across the observer's post-Wait check. There is no
	// successor Run to produce a second RunEnd after the summary is released.
	time.Sleep(50 * time.Millisecond)
	if r.runtimeUsers.Load() == 0 || !observed.Snapshot().Maintenance {
		t.Fatal("waiting observer did not hold its runtime during maintenance")
	}
	finishSummary()
	select {
	case err := <-compacted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	eventually(t, ctx, func() bool { return r.runtimeUsers.Load() == 0 })
	var state modelFallbackState
	if err := f.store.Maintenance(ctx, modelFallbackKind, r.id, &state); err != nil || state.Phase != "complete" || state.ObservedRunID != last.ID() {
		t.Fatalf("maintenance completion did not settle the original Run: %+v, %v", state, err)
	}
	f.service.evictIdleRuntimes(time.Now().Add(2 * idleRuntimeTTL))
	if _, err := r.snapshot(); err != core.ErrClosed {
		t.Fatalf("observer kept the idle runtime: %v", err)
	}
}

// Omit synthetic usage so both the initial request and its successor exercise
// the real SDK estimator instead of trusting the small fixture usage anchor.
func fallbackCompactText(text string) any {
	reply := textReply(text).(map[string]any)
	delete(reply, "usage")
	return reply
}

func fallbackCompactGeneration(request map[string]any) bool {
	messages, _ := request["messages"].([]any)
	for _, value := range messages {
		message, _ := value.(map[string]any)
		if message["role"] == "system" {
			text, _ := message["content"].(string)
			return strings.Contains(text, hostPromptHeading)
		}
	}
	return false
}

func fallbackCompactFixture(t *testing.T, largeBackup bool) (*fixture, domain.ModelProfile, core.RuntimeState) {
	t.Helper()
	f := newFixture(t, 1, func(context.Context, int, map[string]any) any {
		t.Error("model request escaped the offline transport")
		return nil
	})
	toolPath := filepath.Join(f.daemons[0].Hello.Home, "fallback-compaction-read.txt")
	if err := os.WriteFile(toolPath, []byte(fallbackCompactTool), 0600); err != nil {
		t.Fatal(err)
	}
	var seedTool atomic.Bool
	var seedToolCalls atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		if seedTool.Load() && seedToolCalls.Add(1) == 1 {
			return modelFallbackTestResponse(request, 200, string(encode(toolReply("completed-before-compaction", "read", map[string]any{"path": toolPath})))), nil
		}
		return modelFallbackTestResponse(request, 200, string(encode(fallbackCompactText("Recorded public history and the completed local read.")))), nil
	})
	// Actual Host admission seeds two sizeable history groups, then executes a
	// real Computer read. Its result is in the recent tail retained by Compact.
	for i := range 2 {
		text := fallbackCompactHistory + strings.Repeat(" Public historical observations preserve completed work and local file facts. ", 1600)
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: fmt.Sprintf("compact-history-%d", i), Text: text}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
	}
	seedTool.Store(true)
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "compact-completed-tool", Text: "Read the bounded local fixture before continuing."}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, f.session.ID)
	if seedToolCalls.Load() != 2 {
		t.Fatalf("seed did not complete exactly one tool: model calls=%d", seedToolCalls.Load())
	}
	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore()
	view, err := session.InspectContext(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	if view.EstimatedInput < 30000 || session.State().Branch.CompactionID != "" {
		t.Fatalf("seed must be substantial, uncompressed history: tokens=%d compaction=%s", view.EstimatedInput, session.State().Branch.CompactionID)
	}
	var primary domain.ModelProfile
	if err := f.store.Get(f.ctx, "models", f.agent.DefaultModelID, &primary); err != nil {
		t.Fatal(err)
	}
	// Keep the complete history inside the window but beyond its dynamic
	// compaction trigger (15% of the window, capped at 32,768 tokens).
	headroom := min(12000, view.EstimatedInput/8)
	window := view.EstimatedInput + headroom
	primary.Overrides = map[string]json.RawMessage{"context_window": encode(window)}
	if err := f.service.Models.SaveProfile(f.ctx, &primary); err != nil {
		t.Fatal(err)
	}
	backup := anotherModel(t, f)
	if largeBackup {
		window += 128000
	}
	backup.Overrides = map[string]json.RawMessage{"context_window": encode(window)}
	if err := f.service.Models.SaveProfile(f.ctx, &backup); err != nil {
		t.Fatal(err)
	}
	f.agent.ModelPriority = []core.ModelSelection{{ID: primary.ID}, {ID: backup.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	// Verify the profile update still resolves the ordinary production model.
	resolved, err := f.service.Models.ResolveSelection(f.ctx, core.ModelSelection{ID: primary.ID})
	if err != nil || resolved.Model.Spec().ContextWindow != view.EstimatedInput+headroom {
		t.Fatalf("primary model did not use the calibrated window: %v", err)
	}
	return f, backup, session.State()
}

func TestModelFallbackAutomaticCompactionFailureRetriesSummaryOnNextModel(t *testing.T) {
	testModelFallbackAutomaticCompaction(t, false)
}

func TestModelFallbackAutomaticCompactionFailureSkipsSummaryForLargerModel(t *testing.T) {
	testModelFallbackAutomaticCompaction(t, true)
}

func testModelFallbackAutomaticCompaction(t *testing.T, largeBackup bool) {
	t.Helper()
	f, backup, before := fallbackCompactFixture(t, largeBackup)
	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore()
	original, err := session.History().Get(f.ctx, before.Branch.HeadID)
	if err != nil {
		t.Fatal(err)
	}
	originalJSON := string(encode(original))
	var primarySummaries, backupSummaries, backupGenerations atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		decoded, raw := modelFallbackTestRequest(t, request)
		generation := fallbackCompactGeneration(decoded)
		if strings.Contains(raw, fallbackCompactFailed) {
			t.Error("failed summary diagnostics entered a later model request")
		}
		if decoded["model"] == "fixture" {
			primarySummaries.Add(1)
			if generation || !strings.Contains(raw, fallbackCompactHistory) {
				t.Error("primary must fail while summarizing the original history, before ordinary generation")
			}
			body := encode(map[string]any{"error": map[string]any{"message": "quota exhausted " + fallbackCompactFailed, "code": "insufficient_quota"}})
			return modelFallbackTestResponse(request, 402, string(body)), nil
		}
		if decoded["model"] != backup.ModelID {
			t.Errorf("unexpected candidate: %v", decoded["model"])
		}
		if !generation {
			backupSummaries.Add(1)
			if !strings.Contains(raw, fallbackCompactHistory) {
				t.Error("fallback summary lost the original uncompressed history")
			}
			return modelFallbackTestResponse(request, 200, string(encode(fallbackCompactText(fallbackCompactSummary)))), nil
		}
		backupGenerations.Add(1)
		if !strings.Contains(raw, fallbackCompactTool) || !strings.Contains(raw, "continue-after-summary-failure") {
			t.Error("recovery lost the completed tool result or original driving input")
		}
		if largeBackup && !strings.Contains(raw, fallbackCompactHistory) {
			t.Error("large backup did not receive the original uncompressed history")
		}
		if !largeBackup && !strings.Contains(raw, fallbackCompactSummary) {
			t.Error("small backup did not use its successful summary")
		}
		return modelFallbackTestResponse(request, 200, string(encode(fallbackCompactText("Finished the original task after summary failure.")))), nil
	})
	receipt, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "continue-after-summary-failure", Text: "continue-after-summary-failure: finish using the completed local read."})
	if err != nil || receipt.Error != "" {
		t.Fatalf("submit: %v %s", err, receipt.Error)
	}
	f.idle(t, f.session.ID)
	wantSummaries := int64(1)
	if largeBackup {
		wantSummaries = 0
	}
	if primarySummaries.Load() != 1 || backupSummaries.Load() != wantSummaries || backupGenerations.Load() != 1 {
		t.Fatalf("unexpected model calls: primary summaries=%d backup summaries=%d generations=%d", primarySummaries.Load(), backupSummaries.Load(), backupGenerations.Load())
	}
	page, err := session.Attempts().Scan(f.ctx, core.AttemptQuery{Limit: 100, MaxBytes: 16 << 20})
	if err != nil {
		t.Fatal(err)
	}
	var failedSummaries, completedSummaries, completedGenerations int
	for _, attempt := range page.Attempts {
		if attempt.Version <= before.Version {
			continue
		}
		if attempt.Outcome == nil {
			t.Fatal("attempt was not finalized")
		}
		switch {
		case attempt.Purpose == "compaction" && attempt.Outcome.Status == "failed":
			failedSummaries++
		case attempt.Purpose == "compaction" && attempt.Outcome.Status == "completed":
			completedSummaries++
		case attempt.Purpose == "generation" && attempt.Outcome.Status == "completed":
			completedGenerations++
		default:
			t.Fatalf("unexpected measured attempt: purpose=%s outcome=%s", attempt.Purpose, attempt.Outcome.Status)
		}
	}
	if failedSummaries != 1 || completedSummaries != int(wantSummaries) || completedGenerations != 1 {
		t.Fatalf("attempt audit differs from wire calls: failed summaries=%d completed summaries=%d generations=%d", failedSummaries, completedSummaries, completedGenerations)
	}
	compactions, err := session.History().Scan(f.ctx, core.Query{Kind: core.EntryCompaction, Limit: 100})
	if err != nil || len(compactions.Entries) != int(wantSummaries) {
		t.Fatalf("failed summary was adopted or successful summary was lost: count=%d err=%v", len(compactions.Entries), err)
	}
	for _, entry := range compactions.Entries {
		if entry.Compaction.Summary != fallbackCompactSummary {
			t.Fatalf("unexpected committed summary: %q", entry.Compaction.Summary)
		}
	}
	stillOriginal, err := session.History().Get(f.ctx, before.Branch.HeadID)
	if err != nil || string(encode(stillOriginal)) != originalJSON {
		t.Fatalf("recovery rewrote the original archived history: %v", err)
	}
	tools, err := session.History().Scan(f.ctx, core.Query{Kind: core.EntryToolStarted, Limit: 100})
	if err != nil || len(tools.Entries) != 1 || tools.Entries[0].Tool.Invocation.Call.ID != "completed-before-compaction" {
		t.Fatalf("recovery replayed a completed tool: count=%d err=%v", len(tools.Entries), err)
	}
	input, err := session.LookupInput(f.ctx, receipt.InputID)
	if err != nil || input.State != core.InputApplied {
		t.Fatalf("original driving input was lost: %+v %v", input, err)
	}
	selection, err := f.service.ModelSelection(f.ctx, f.session.ID)
	if err != nil || selection.ID != backup.ID {
		t.Fatalf("recovery ended on the wrong model: %+v %v", selection, err)
	}
}

// Opt-in full Host lifecycle repetition. The transport retains counters only;
// historical model bodies are not retained by the fixture receiver. Resource
// measurements for the entire case are collected by the shared test runner.
func TestModelFallbackRepeatedPerformance(t *testing.T) {
	if os.Getenv("ASTRAL_FALLBACK_PERF") != "1" {
		t.Skip("set ASTRAL_FALLBACK_PERF=1 for repeated offline fallback work")
	}
	output := os.Getenv("ASTRAL_PERFORMANCE_OUTPUT")
	if !filepath.IsAbs(output) {
		t.Fatal("ASTRAL_PERFORMANCE_OUTPUT must be an absolute output directory")
	}
	steps := 100
	if value := os.Getenv("ASTRAL_FALLBACK_PERF_STEPS"); value != "" {
		var err error
		steps, err = strconv.Atoi(value)
		if err != nil || steps < 1 || steps > 10000 {
			t.Fatal("ASTRAL_FALLBACK_PERF_STEPS must be between 1 and 10000")
		}
	}
	f := newFixture(t, 1, func(context.Context, int, map[string]any) any {
		t.Error("model request escaped the offline performance transport")
		return nil
	})
	toolPath := filepath.Join(f.daemons[0].Hello.Home, "repeated-fallback-read.txt")
	const resultMarker = "REPEATED_FALLBACK_COMPLETED_READ_7712"
	if err := os.WriteFile(toolPath, []byte(resultMarker), 0600); err != nil {
		t.Fatal(err)
	}
	backup := anotherModel(t, f)
	for _, id := range []string{f.agent.DefaultModelID, backup.ID} {
		var profile domain.ModelProfile
		if err := f.store.Get(f.ctx, "models", id, &profile); err != nil {
			t.Fatal(err)
		}
		profile.Overrides = map[string]json.RawMessage{"context_window": encode(1000000)}
		if err := f.service.Models.SaveProfile(f.ctx, &profile); err != nil {
			t.Fatal(err)
		}
	}
	f.agent.ModelPriority = []core.ModelSelection{{ID: f.agent.DefaultModelID}, {ID: backup.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	var currentStep, backupThisStep, primaryCalls, backupCalls atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		decoded, raw := modelFallbackTestRequest(t, request)
		if !fallbackCompactGeneration(decoded) {
			t.Error("repeated small-context control unexpectedly compacted")
		}
		if decoded["model"] == "fixture" {
			primaryCalls.Add(1)
			return modelFallbackTestResponse(request, 402, `{"error":{"message":"quota exhausted","code":"insufficient_quota"}}`), nil
		}
		if decoded["model"] != backup.ModelID {
			t.Errorf("unexpected repeated fallback model: %v", decoded["model"])
		}
		backupCalls.Add(1)
		if backupThisStep.Add(1) == 1 {
			id := fmt.Sprintf("repeated-fallback-read-%04d", currentStep.Load())
			return modelFallbackTestResponse(request, 200, string(encode(toolReply(id, "read", map[string]any{"path": toolPath})))), nil
		}
		if !strings.Contains(raw, resultMarker) {
			t.Error("continuation lost the completed tool result")
		}
		return modelFallbackTestResponse(request, 200, string(encode(fallbackCompactText("Completed this repeated fallback task.")))), nil
	})
	var samples []map[string]any
	sample := func(step int) {
		t.Helper()
		var memory goruntime.MemStats
		goruntime.ReadMemStats(&memory)
		f.service.modelFallbackMu.Lock()
		var state modelFallbackState
		err := f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &state)
		_, probe := f.service.modelFallbackProbes[f.session.ID]
		f.service.modelFallbackMu.Unlock()
		if err != nil && step != 0 {
			t.Fatal(err)
		}
		if step > 0 && (fallbackArmed(state) || probe) {
			t.Fatalf("completed repetition retained active recovery: phase=%s probe=%v", state.Phase, probe)
		}
		value := map[string]any{
			"step": step, "heap_alloc_bytes": memory.HeapAlloc, "heap_inuse_bytes": memory.HeapInuse,
			"total_alloc_bytes": memory.TotalAlloc, "gc_count": memory.NumGC, "forced_gc_count": memory.NumForcedGC, "goroutines": goruntime.NumGoroutine(),
			"maintenance_json_bytes": len(encode(state)), "suppressed_runs": len(state.SuppressedRuns),
			"primary_requests": primaryCalls.Load(), "backup_requests": backupCalls.Load(),
		}
		samples = append(samples, value)
		t.Logf("FALLBACK_PERFORMANCE_SAMPLE %s", encode(value))
	}
	sample(0)
	for step := 1; step <= steps; step++ {
		currentStep.Store(int64(step))
		backupThisStep.Store(0)
		id := fmt.Sprintf("repeated-fallback-input-%04d", step)
		receipt, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: "Read the local fixture once, then finish this bounded task."})
		if err != nil || receipt.Error != "" {
			t.Fatalf("step %d: submit: %v %s", step, err, receipt.Error)
		}
		f.idle(t, f.session.ID)
		if primaryCalls.Load() != 1 || backupCalls.Load() != int64(2*step) || backupThisStep.Load() != 2 {
			t.Fatalf("step %d repeated or replaced work: primary=%d backup=%d this backup=%d", step, primaryCalls.Load(), backupCalls.Load(), backupThisStep.Load())
		}
		if step%20 == 0 || step == steps {
			sample(step)
		}
	}
	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore()
	seen := make(map[string]bool, steps)
	for cursor := ""; ; {
		tools, err := session.History().Scan(f.ctx, core.Query{Kind: core.EntryToolStarted, Cursor: cursor, Limit: 100, MaxBytes: 1 << 20})
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range tools.Entries {
			id := entry.Tool.Invocation.Call.ID
			if seen[id] {
				t.Fatalf("completed tool was executed twice: %s", id)
			}
			seen[id] = true
		}
		cursor = tools.NextCursor
		if cursor == "" {
			break
		}
	}
	if len(seen) != steps {
		t.Fatalf("completed tools were repeated or omitted: got=%d want=%d", len(seen), steps)
	}
	result, err := os.OpenFile(filepath.Join(output, "repeated.json"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = json.NewEncoder(result).Encode(map[string]any{
		"success": true, "steps": steps, "samples": samples,
		"total_requests": primaryCalls.Load() + backupCalls.Load(), "primary_requests": primaryCalls.Load(), "backup_requests": backupCalls.Load(),
		"completed_tools": len(seen), "scope": "real Host Submit, Core, SDK, SQLite and loopback Computer; offline model transport retains counters only",
	})
	closeErr := result.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("write repeated performance result: %v %v", err, closeErr)
	}
}

func responsesModelReply(modelName, text string, inputTokens, outputTokens int) string {
	return string(encode(map[string]any{
		"id":     "resp_" + modelName,
		"status": "completed",
		"model":  modelName,
		"output": []any{
			map[string]any{
				"type":              "reasoning",
				"id":                "rs_" + modelName,
				"summary":           []any{map[string]any{"type": "summary_text", "text": "private thought from " + modelName}},
				"encrypted_content": "opaque-" + modelName + "-reasoning",
			},
			map[string]any{
				"type":   "message",
				"id":     "msg_" + modelName,
				"role":   "assistant",
				"status": "completed",
				"content": []any{map[string]any{
					"type":        "output_text",
					"text":        text,
					"annotations": []any{},
				}},
			},
		},
		"usage": map[string]int{
			"input_tokens":  inputTokens,
			"output_tokens": outputTokens,
		},
	}))
}

func TestModelFallbackPriorityRestoreReanchorsAndTriggersAutoCompaction(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("model request escaped the offline transport")
		return nil
	})
	var initial domain.ModelProfile
	if err := f.store.Get(f.ctx, "models", f.agent.DefaultModelID, &initial); err != nil {
		t.Fatal(err)
	}
	var provider domain.Provider
	if err := f.store.Get(f.ctx, "providers", initial.ProviderID, &provider); err != nil {
		t.Fatal(err)
	}
	provider.Protocol, provider.Dialect = "openai-responses", "openai"
	if err := f.service.Models.SaveProvider(f.ctx, &provider, nil, nil); err != nil {
		t.Fatal(err)
	}
	makeProfile := func(existingID, name, modelID string) domain.ModelProfile {
		var profile domain.ModelProfile
		if existingID != "" {
			if err := f.store.Get(f.ctx, "models", existingID, &profile); err != nil {
				t.Fatal(err)
			}
		} else {
			profile.ProviderID = provider.ID
		}
		profile.Name = name
		profile.ModelID = modelID
		profile.Protocol, profile.Dialect = "openai-responses", "openai"
		profile.Recommendations = map[string]json.RawMessage{
			"context_window":    encode(1000000),
			"max_output_tokens": encode(384000),
			"streaming":         encode(false),
			"tool_calling":      encode("supported"),
		}
		profile.Overrides = map[string]json.RawMessage{
			"context_window": encode(384000),
			"streaming":      encode(false),
		}
		declareFixtureModelRecommendations(t, f, &profile)
		if err := f.service.Models.SaveProfile(f.ctx, &profile); err != nil {
			t.Fatal(err)
		}
		return profile
	}
	primary := makeProfile(f.agent.DefaultModelID, "Primary Responses", "deepseek-fixture")
	backup := makeProfile("", "Backup Responses", "gpt-fixture")
	f.agent.ModelPriority = []core.ModelSelection{{ID: primary.ID}, {ID: backup.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err != nil {
		t.Fatal(err)
	}

	var failPrimary atomic.Bool
	var primaryGen, primarySummary, backupGen atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		decoded, _ := modelFallbackTestRequest(t, request)
		modelName, _ := decoded["model"].(string)
		instructions, _ := decoded["instructions"].(string)
		isSummary := !strings.Contains(instructions, hostPromptHeading)
		if modelName == primary.ModelID {
			if isSummary {
				primarySummary.Add(1)
				return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Compacted summary after cross-model switch.", 351000, 300)), nil
			}
			if failPrimary.Load() {
				return modelFallbackTestResponse(request, 402, `{"error":{"message":"quota exhausted","code":"insufficient_quota"}}`), nil
			}
			switch primaryGen.Add(1) {
			case 1:
				return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Primary initial turn.", 240000, 500)), nil
			case 2:
				return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Primary recovered turn 1.", 350000, 500)), nil
			case 3:
				// 352,200 > 384,000 - 32,768 (351,232) while heuristic estimate stays tiny.
				return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Primary recovered turn 2 crosses threshold.", 352000, 200)), nil
			default:
				return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Primary reply after auto-compaction.", 24000, 100)), nil
			}
		}
		if modelName == backup.ModelID {
			if isSummary {
				t.Error("backup model unexpectedly summarized")
			}
			backupGen.Add(1)
			return modelFallbackTestResponse(request, 200, responsesModelReply(modelName, "Backup fallback turn.", 200000, 300)), nil
		}
		t.Errorf("unexpected model %q", modelName)
		return modelFallbackTestResponse(request, 500, `{"error":{"message":"unexpected model"}}`), nil
	})

	submit := func(id, text string) {
		t.Helper()
		receipt, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: text})
		if err != nil || receipt.Error != "" {
			t.Fatalf("submit %s: %v %s", id, err, receipt.Error)
		}
		f.idle(t, f.session.ID)
	}

	// 1. Primary establishes initial reported baseline.
	submit("turn-1", "Start work on primary.")
	view, err := f.service.InspectContext(f.ctx, f.session.ID)
	if err != nil || view.EstimatedInput != 240500 {
		t.Fatalf("turn 1 primary baseline: got %d want 240500 err=%v", view.EstimatedInput, err)
	}

	// 2. Primary fails -> falls back to Backup -> Backup leaves native Responses items in history and builds its own baseline.
	failPrimary.Store(true)
	submit("turn-2", "Continue through automatic fallback.")
	if backupGen.Load() != 1 {
		t.Fatalf("expected one backup generation, got %d", backupGen.Load())
	}
	view, err = f.service.InspectContext(f.ctx, f.session.ID)
	if err != nil || view.EstimatedInput != 200300 {
		t.Fatalf("backup did not establish its own baseline with primary history present: got %d want 200300 err=%v", view.EstimatedInput, err)
	}

	// 3. Primary recovers and user applies model priority -> switches session back to Primary.
	failPrimary.Store(false)
	if _, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err != nil {
		t.Fatal(err)
	}
	// Before Primary replies, Backup's usage must be discarded (different model tokenizer).
	view, err = f.service.InspectContext(f.ctx, f.session.ID)
	if err != nil || view.EstimatedInput >= 50000 {
		t.Fatalf("primary reused backup baseline before replying: got %d err=%v", view.EstimatedInput, err)
	}

	// 4. Primary's first recovered turn immediately establishes a fresh Primary baseline despite Backup's native history.
	submit("turn-3", "First recovered turn on primary.")
	view, err = f.service.InspectContext(f.ctx, f.session.ID)
	if err != nil || view.EstimatedInput != 350500 {
		t.Fatalf("primary did not re-anchor after recovery: got %d want 350500 err=%v", view.EstimatedInput, err)
	}

	// 5. Second recovered turn crosses 384,000 - 32,768 = 351,232. Give this recent
	// turn >20k heuristic tokens so Core's default KeepRecentTokens=20000 retains it
	// while keeping Turns 1..3 (including Backup's native history) compactable.
	// Total heuristic history remains ~30k, so only the remapped 352,200 anchor
	// can trigger automatic compaction.
	submit("turn-4", "Second recovered turn crosses threshold. "+strings.Repeat("Recent turn details retained verbatim after compaction. ", 2000))
	if primarySummary.Load() != 0 {
		t.Fatalf("compacted early: summaries=%d", primarySummary.Load())
	}
	view, err = f.service.InspectContext(f.ctx, f.session.ID)
	if err != nil || view.EstimatedInput != 352200 {
		t.Fatalf("primary baseline lost before threshold turn: got %d want 352200 err=%v", view.EstimatedInput, err)
	}
	sessionView, err := f.service.View(f.ctx, f.session.ID)
	if err != nil || sessionView.ContextUsage == nil || sessionView.ContextUsage.InputTokens != 352000 || sessionView.ContextUsage.ContextWindow != 384000 {
		t.Fatalf("UI context usage mismatch: %+v err=%v", sessionView.ContextUsage, err)
	}

	// 6. Next turn must trigger auto-compaction immediately instead of overshooting 384,000.
	submit("turn-5", "This turn must auto-compact before generation.")
	if primarySummary.Load() != 1 || primaryGen.Load() != 4 {
		t.Fatalf("expected auto-compaction after re-anchored threshold crossing: gen=%d summaries=%d", primaryGen.Load(), primarySummary.Load())
	}
	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore()
	compactionID := session.State().Branch.CompactionID
	if compactionID == "" {
		t.Fatal("missing compaction checkpoint")
	}
	entry, err := session.History().Get(f.ctx, compactionID)
	if err != nil || entry.Compaction == nil || entry.Compaction.InputTokens < 350500 {
		t.Fatalf("compaction summary budget lost remapped primary anchor: %+v err=%v", entry, err)
	}
}
