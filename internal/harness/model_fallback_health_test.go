package harness

import (
	"context"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func endModelCooldown(t *testing.T, f *fixture, id string) {
	t.Helper()
	ref, _, err := f.service.Models.Selection(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	h := &f.service.modelHealth
	h.mu.Lock()
	delete(h.failures, ref)
	if p := h.probes[ref]; p != nil && !p.next.IsZero() {
		delete(h.probes, ref)
	}
	h.mu.Unlock()
}

func TestModelHealthSharedAcrossSessionsAndBots(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("unexpected network request")
		return nil
	})
	primary := f.agent.DefaultModelID
	backup := anotherModel(t, f)
	f.agent.ModelPriority = []core.ModelSelection{{ID: primary}, {ID: backup.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	var calls, backups atomic.Int64
	var recovered atomic.Bool
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		fields, _ := modelFallbackTestRequest(t, request)
		if fields["model"] == "fixture" {
			calls.Add(1)
			if !recovered.Load() {
				return modelFallbackTestResponse(request, 402, `{"error":{"message":"quota exhausted","code":"insufficient_quota"}}`), nil
			}
		} else {
			backups.Add(1)
		}
		return modelFallbackTestResponse(request, 200, string(encode(textReply("Done.")))), nil
	})
	existing, err := f.service.CreateSession(f.ctx, f.agent.ID, "Already open")
	if err != nil {
		t.Fatal(err)
	}
	send := func(id, input, want string) {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: input, Text: "Continue."}); err != nil {
			t.Fatal(err)
		}
		view := f.idle(t, id)
		if view.LastRun == nil || view.LastRun.Status != "completed" || view.ProfileID != want || view.ModelFallbackActive != (want == backup.ID) {
			t.Fatalf("session %s did not finish on %s: %v %+v", id, want, view.ProfileID, view.LastRun)
		}
	}
	send(f.session.ID, "first", backup.ID)
	send(existing.ID, "first", backup.ID)
	other := f.agent
	other.ID, other.Revision, other.Name = "", 0, "Other Bot"
	other.ModelAutoRestore = true
	if err := f.service.SaveAgent(f.ctx, &other); err != nil {
		t.Fatal(err)
	}
	task, err := f.service.CreateSession(f.ctx, other.ID, "New task")
	if err != nil {
		t.Fatal(err)
	}
	send(task.ID, "first", backup.ID)
	if calls.Load() != 1 || backups.Load() != 3 {
		t.Fatalf("got %d primary requests and %d backup requests", calls.Load(), backups.Load())
	}
	// A manual retry on one Session clears only this configuration's
	// cooldown on success. Each Bot still has its own restore preference.
	recovered.Store(true)
	if err := f.service.SelectModel(f.ctx, f.session.ID, primary); err != nil {
		t.Fatal(err)
	}
	send(f.session.ID, "manual-retry", primary)
	send(task.ID, "restore-enabled", primary)
	send(existing.ID, "restore-disabled", backup.ID)
	if calls.Load() != 3 || backups.Load() != 4 {
		t.Fatalf("unexpected automatic probe or switch: primary=%d backup=%d", calls.Load(), backups.Load())
	}
}

func TestModelHealthAllCandidatesCooling(t *testing.T) {
	for _, auto := range []bool{false, true} {
		phase := "exhausted"
		if auto {
			phase = "waiting"
		}
		t.Run(phase, func(t *testing.T) {
			f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Normal request.") })
			f.agent.ModelAutoRestore = auto
			if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
				t.Fatal(err)
			}
			ref, _, err := f.service.Models.Selection(f.ctx, f.agent.DefaultModelID)
			if err != nil {
				t.Fatal(err)
			}
			f.service.modelHealth.failed(ref, &core.ModelError{Code: "rate_limited", RetryAfter: 5 * time.Minute})
			if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "during-outage", Text: "Continue."}); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(f.ctx, 3*time.Second)
			defer cancel()
			eventually(t, ctx, func() bool {
				var state modelFallbackState
				return f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &state) == nil && state.Phase == phase
			})
			if f.count() != 0 {
				t.Fatal("request reached cooling model")
			}
			if auto {
				if err := f.service.Stop(f.ctx, f.session.ID); err != nil {
					t.Fatal(err)
				}
				f.restart(t)
				if !f.service.fallbackModelAvailable(f.ctx, f.agent.DefaultModelID) {
					t.Fatal("process-local outage survived restart")
				}
			}
			if err := f.service.Continue(f.ctx, f.session.ID); err != nil {
				t.Fatal(err)
			}
			if view := f.idle(t, f.session.ID); view.LastRun.Status != "completed" || f.count() != 1 {
				t.Fatalf("explicit retry could not complete: %v, calls=%d", view.LastRun, f.count())
			}
		})
	}
}

func TestModelHealthChildrenAndFallbackCandidatesSkipCoolingModels(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("Hello.") })
	parent := subagentTestSeed(t, f)
	a := f.agent.DefaultModelID
	b := anotherModel(t, f)
	c := b
	c.Meta, c.ModelID, c.Name = domain.Meta{}, "fixture-third", "Third"
	declareFixtureModelRecommendations(t, f, &c)
	if err := f.service.Models.SaveProfile(f.ctx, &c); err != nil {
		t.Fatal(err)
	}
	f.agent.ModelPriority = []core.ModelSelection{{ID: a}, {ID: b.ID}, {ID: c.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	ref, _, err := f.service.Models.Selection(f.ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.service.modelHealth.failed(ref, &core.ModelError{Code: "transport"})
	var primary, skipped atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		fields, _ := modelFallbackTestRequest(t, request)
		switch fields["model"] {
		case "fixture":
			primary.Add(1)
			return modelFallbackTestResponse(request, 401, `{"error":{"message":"invalid API key","code":"invalid_api_key"}}`), nil
		case "fixture-next":
			skipped.Add(1)
		}
		return modelFallbackTestResponse(request, 200, string(encode(textReply("Done.")))), nil
	})
	first := subagentTestSpawn(t, f, parent, "child-first", "Run the first task.", false)
	subagentTestFinished(t, f, first.SessionID)
	second, err := f.service.spawnSubagent(f.ctx, parent, core.Invocation{SessionID: parent.id, ExecutionID: "child-second"}, SpawnAgentInput{Task: "Run with the same preferred configuration.", Model: a})
	if err != nil {
		t.Fatal(err)
	}
	subagentTestFinished(t, f, second.SessionID)
	for _, id := range []string{first.SessionID, second.SessionID} {
		var state modelFallbackState
		if err := f.store.Maintenance(f.ctx, modelFallbackKind, id, &state); err != nil || state.Preferred.ID != a || state.Active.ID != c.ID {
			t.Fatalf("child lost model intent: %#v, %v", state, err)
		}
	}
	if primary.Load() != 1 || skipped.Load() != 0 {
		t.Fatalf("children and parent sent primary %d times, cooling backup %d times", primary.Load(), skipped.Load())
	}
}

func TestModelHealthRevisionAndRequestIsolation(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("ok") })
	s := f.service
	id := f.agent.DefaultModelID
	old, _, err := s.Models.Selection(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, failure := range []error{
		core.ErrBudget, core.ErrIncompleteResponse, context.Canceled, context.DeadlineExceeded,
		&core.ModelError{Code: "invalid_request"}, &core.ModelError{Code: "server_error", ContextOverflow: true}, &core.ToolError{Code: "tool_failure"},
	} {
		s.modelHealth.failed(old, failure)
		if !s.fallbackModelAvailable(f.ctx, id) {
			t.Fatalf("local failure disabled model: %v", failure)
		}
	}
	var profile domain.ModelProfile
	var provider domain.Provider
	if err := f.store.Get(f.ctx, "models", id, &profile); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Get(f.ctx, "providers", profile.ProviderID, &provider); err != nil {
		t.Fatal(err)
	}
	other := anotherModel(t, f)
	other.ModelID = profile.ModelID
	declareFixtureModelRecommendations(t, f, &other)
	if err := s.Models.SaveProfile(f.ctx, &other); err != nil {
		t.Fatal(err)
	}
	outage := &core.ModelError{Code: "rate_limited", RetryAfter: 2 * time.Minute}
	s.modelHealth.failed(old, outage)
	if s.fallbackModelAvailable(f.ctx, id) || !s.fallbackModelAvailable(f.ctx, other.ID) || time.Until(s.modelHealth.retryAt(old)) < time.Minute {
		t.Fatal("shared by model name or ignored Retry-After")
	}
	key := "replacement-key"
	if err := s.Models.SaveProvider(f.ctx, &provider, &key, nil); err != nil {
		t.Fatal(err)
	}
	current, _, err := s.Models.Selection(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s.modelHealth.failed(old, outage)
	if !s.fallbackModelAvailable(f.ctx, id) {
		t.Fatal("old error affected new credentials")
	}
	state := modelFallbackState{Preferred: core.ModelSelection{ID: id}, PreferredFailedAt: time.Now()}
	s.modelHealth.failed(current, outage)
	s.modelHealth.succeeded(old)
	if s.fallbackModelAvailable(f.ctx, id) || s.preferredModelRecovered(f.ctx, state) {
		t.Fatal("old success revived new credentials")
	}
	profile.Name = "Updated model"
	if err := s.Models.SaveProfile(f.ctx, &profile); err != nil {
		t.Fatal(err)
	}
	if !s.fallbackModelAvailable(f.ctx, id) {
		t.Fatal("old error affected new profile revision")
	}
}

func TestModelHealthTruncatedCompactionExhaustsWithoutRestoring(t *testing.T) {
	f, backup, before := fallbackCompactFixture(t, false)
	f.agent.ModelAutoRestore = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	ref, _, err := f.service.Models.Selection(f.ctx, f.agent.DefaultModelID)
	if err != nil {
		t.Fatal(err)
	}
	var summaries, backups, retries atomic.Int64
	var retry atomic.Bool
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		fields, raw := modelFallbackTestRequest(t, request)
		if retry.Load() {
			retries.Add(1)
			if fallbackCompactGeneration(fields) {
				if !strings.Contains(raw, fallbackCompactSummary) || !strings.Contains(raw, "cut off at this point") || !strings.Contains(raw, "Continue after compaction.") {
					t.Error("retry lost the partial summary, truncation notice or driving input")
				}
				return modelFallbackTestResponse(request, 200, string(encode(textReply("Finished.")))), nil
			}
			reply := fallbackCompactText(fallbackCompactSummary).(map[string]any)
			reply["choices"].([]any)[0].(map[string]any)["finish_reason"] = "length"
			return modelFallbackTestResponse(request, 200, string(encode(reply))), nil
		}
		if fields["model"] == backup.ModelID {
			backups.Add(1)
			// Another Session can serve short requests on the primary.
			f.service.modelHealth.succeeded(ref)
			return modelFallbackTestResponse(request, 402, `{"error":{"message":"quota exhausted","code":"insufficient_quota"}}`), nil
		}
		summaries.Add(1)
		reply := fallbackCompactText("  ").(map[string]any)
		reply["choices"].([]any)[0].(map[string]any)["finish_reason"] = "length"
		return modelFallbackTestResponse(request, 200, string(encode(reply))), nil
	})
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "incomplete-summary", Text: "Continue after compaction."}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 6*time.Second)
	defer cancel()
	eventually(t, ctx, func() bool {
		var state modelFallbackState
		return f.store.Maintenance(ctx, modelFallbackKind, f.session.ID, &state) == nil && state.Phase == "exhausted" && state.Truncated != nil
	})
	if err := f.service.reconcileModelFallback(ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	state, err := f.coreStore.LoadState(ctx, f.session.ID)
	if err != nil || state.LastRun == nil || state.LastRun.Status != "failed" || state.Branch.CompactionID != before.Branch.CompactionID {
		t.Fatalf("truncation replaced history or lost the failure: %+v %v", state.LastRun, err)
	}
	if !f.service.fallbackModelAvailable(ctx, f.agent.DefaultModelID) {
		t.Fatal("truncated summary disabled primary")
	}
	f.restart(t)
	if err := f.service.reconcileModelFallback(ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	if summaries.Load() != 1 || backups.Load() != 1 {
		t.Fatalf("repeated same compaction: primary %d backup %d", summaries.Load(), backups.Load())
	}
	retry.Store(true)
	if err := f.service.Continue(ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, ctx, func() bool {
		var final modelFallbackState
		return f.store.Maintenance(ctx, modelFallbackKind, f.session.ID, &final) == nil && final.Phase == "complete" && final.Truncated == nil
	})
	if retries.Load() != 2 {
		t.Fatalf("explicit retry sent %d requests, want a single summary and generation", retries.Load())
	}
}

func TestModelHealthConcurrentRecoveryAndStop(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { t.Error("unexpected live transport"); return nil })
	f.agent.ModelAutoRestore = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 8*time.Second)
	defer cancel()
	ready, release := make(chan struct{}), make(chan struct{})
	var probes, requests atomic.Int64
	var recovered atomic.Bool
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		_, raw := modelFallbackTestRequest(t, request)
		if strings.Contains(raw, "Check that generation is available.") {
			if probes.Add(1) == 1 {
				close(ready)
			}
			select {
			case <-release:
				recovered.Store(true)
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		} else {
			requests.Add(1)
		}
		if !recovered.Load() {
			return modelFallbackTestResponse(request, 402, `{"error":{"message":"quota exhausted","code":"insufficient_quota"}}`), nil
		}
		return modelFallbackTestResponse(request, 200, string(encode(textReply("Available.")))), nil
	})
	ids := []string{f.session.ID}
	for range 2 {
		item, err := f.service.CreateSession(ctx, f.agent.ID, "Also waiting")
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, item.ID)
	}
	for _, id := range ids {
		if _, err := f.service.Submit(ctx, id, InputRequest{ID: "wait", Text: "Continue."}); err != nil {
			t.Fatal(err)
		}
		eventually(t, ctx, func() bool {
			var state modelFallbackState
			return f.store.Maintenance(ctx, modelFallbackKind, id, &state) == nil && state.Phase == "waiting"
		})
	}
	makeDue := func(id string) {
		t.Helper()
		f.service.modelFallbackMu.Lock()
		defer f.service.modelFallbackMu.Unlock()
		var state modelFallbackState
		if err := f.store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil {
			t.Fatal(err)
		}
		state.NextProbeAt = time.Now().Add(-time.Second)
		if err := f.service.saveModelFallback(ctx, state); err != nil {
			t.Fatal(err)
		}
	}
	endModelCooldown(t, f, f.agent.DefaultModelID)
	makeDue(ids[0])
	select {
	case <-ready:
	case <-ctx.Done():
		t.Fatal("no recovery request")
	}
	for _, id := range ids[1:] {
		makeDue(id)
	}
	eventually(t, ctx, func() bool {
		f.service.modelFallbackMu.Lock()
		defer f.service.modelFallbackMu.Unlock()
		return len(f.service.modelFallbackProbes) == len(ids)
	})
	if err := f.service.Stop(ctx, ids[2]); err != nil {
		t.Fatal(err)
	}
	close(release)
	for _, id := range ids[:2] {
		eventually(t, ctx, func() bool {
			var state modelFallbackState
			return f.store.Maintenance(ctx, modelFallbackKind, id, &state) == nil && state.Phase == "complete"
		})
	}
	var stopped modelFallbackState
	if err := f.store.Maintenance(ctx, modelFallbackKind, ids[2], &stopped); err != nil || stopped.Phase != "cancelled" || probes.Load() != 1 || requests.Load() != 3 {
		t.Fatalf("wanted one failed request, one shared probe, two continuations, one stopped: %v %s probes=%d requests=%d", err, stopped.Phase, probes.Load(), requests.Load())
	}
}

func TestModelHealthRejectedProbeDoesNotDisableGeneration(t *testing.T) {
	var h modelHealth
	calls := 0
	send := func() error {
		calls++
		return core.ErrIncompleteResponse
	}
	for range 2 {
		if err := h.probe(t.Context(), "model~1~2", time.Time{}, send); err == nil {
			t.Fatal("accepted an invalid recovery reply")
		}
	}
	if calls != 1 || !h.retryAt("model~1~2").IsZero() {
		t.Fatalf("invalid recovery reply caused %d probes or disabled ordinary requests", calls)
	}
}
