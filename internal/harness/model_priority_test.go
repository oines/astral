package harness

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestAgentModelPriorityPreservesLegacyClientsAndUnavailableSlots(t *testing.T) {
	f, original, provider, replacement := agentModelRecoveryFixture(t)
	first := core.ModelSelection{ID: original.ID, Reasoning: f.agent.DefaultReasoning}
	second := core.ModelSelection{ID: replacement.ID}
	f.agent.ModelPriority = []core.ModelSelection{first, second}
	f.agent.ModelAutoRestore = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Models.DeleteProvider(f.ctx, provider.ID, provider.Revision); err != nil {
		t.Fatal(err)
	}
	// Reordering keeps the old unavailable reference, rather than forcing the
	// user to repair or discard it before any other configuration change.
	f.agent.ModelPriority = []core.ModelSelection{second, first}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal("reordering an unavailable existing slot failed:", err)
	}
	if f.agent.DefaultModelID != replacement.ID || !reflect.DeepEqual(f.agent.DefaultReasoning, second.Reasoning) {
		t.Fatalf("legacy default did not project the first entry: %+v", f.agent)
	}
	// Legacy callers omit model_priority; changing unrelated fields must keep
	// the complete chain, including unavailable references and recovery policy.
	legacy := f.agent
	legacy.ModelPriority = nil
	legacy.Name = "Legacy client rename"
	if err := f.service.SaveAgent(f.ctx, &legacy); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacy.ModelPriority, f.agent.ModelPriority) || !legacy.ModelAutoRestore {
		t.Fatalf("legacy edit lost model policy: %+v", legacy)
	}
	// A legacy default reasoning update replaces the first pair only.
	legacy.DefaultReasoning = &core.ReasoningOptions{}
	if err := f.service.SaveAgent(f.ctx, &legacy); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(legacy.ModelPriority[0].Reasoning, legacy.DefaultReasoning) || !reflect.DeepEqual(legacy.ModelPriority[1], first) {
		t.Fatal("legacy default change discarded trailing entries")
	}
	if f.count() != 0 {
		t.Fatal("saving model policy dispatched a model request")
	}
}

func TestAgentModelPriorityRejectsDuplicatesAndNewUnavailableChoices(t *testing.T) {
	f, original, provider, replacement := agentModelRecoveryFixture(t)
	f.agent.ModelPriority = []core.ModelSelection{{ID: original.ID, Reasoning: f.agent.DefaultReasoning}, {ID: replacement.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Models.DeleteProvider(f.ctx, provider.ID, provider.Revision); err != nil {
		t.Fatal(err)
	}
	invalidTopP := 2.0
	for _, selections := range [][]core.ModelSelection{
		{{ID: replacement.ID}, {ID: replacement.ID}},
		{{ID: ""}},
		{{ID: original.ID, Reasoning: &core.ReasoningOptions{Effort: "low"}}},
		{{ID: replacement.ID}, {ID: "missing-profile"}},
		{{ID: replacement.ID, Options: core.GenerationOptions{TopP: &invalidTopP}}},
	} {
		candidate := f.agent
		candidate.ModelPriority = selections
		if err := f.service.SaveAgent(f.ctx, &candidate); err == nil {
			t.Fatalf("accepted invalid model priority: %+v", selections)
		}
		var saved domain.Agent
		if err := f.store.Get(f.ctx, "agents", f.agent.ID, &saved); err != nil || !reflect.DeepEqual(saved, f.agent) {
			t.Fatalf("rejected edit changed saved Bot: %+v, %v", saved, err)
		}
	}
	f.agent.ModelPriority = []core.ModelSelection{}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal("could not clear model priority:", err)
	}
	if f.agent.DefaultModelID != "" || f.agent.DefaultReasoning != nil || len(AgentModelPriority(f.agent)) != 0 {
		t.Fatalf("clearing priority retained legacy default: %+v", f.agent)
	}
	if _, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err == nil {
		t.Fatal("applied an empty model priority")
	}
}

func TestApplyAgentModelPriorityUpdatesAllSessionsWithoutStartingThem(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("applying model priority started a model request")
		return textReply("unexpected")
	})
	replacement := anotherModel(t, f)
	otherRoot, err := f.service.CreateSession(f.ctx, f.agent.ID, "Another root")
	if err != nil {
		t.Fatal(err)
	}
	otherBot := domain.Agent{Name: "Other Bot", DefaultModelID: f.agent.DefaultModelID}
	if err = f.service.SaveAgent(f.ctx, &otherBot); err != nil {
		t.Fatal(err)
	}
	otherBotSession, err := f.service.CreateSession(f.ctx, otherBot.ID, "Unaffected")
	if err != nil {
		t.Fatal(err)
	}
	// A persisted child can be queued and not yet have a Core Session. The
	// bulk action must also update its saved selection without running it.
	parent, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	subagentRecoveryStopWorker(f)
	child := subagentTestSpawn(t, f, parent, "bulk-queued", "Queued work", false)
	if _, readErr := f.coreStore.LoadState(f.ctx, child.SessionID); !errors.Is(readErr, core.ErrNotFound) {
		t.Fatalf("queued child was unexpectedly initialized: %v", readErr)
	}
	preferred, readErr := f.service.PreferredModelSelection(f.ctx, child.SessionID)
	if readErr != nil || preferred.ID != f.agent.DefaultModelID {
		t.Fatalf("could not inspect a queued child's saved preference: %+v %v", preferred, readErr)
	}
	wanted := core.ModelSelection{ID: replacement.ID}
	f.agent.ModelPriority = []core.ModelSelection{wanted, {ID: f.agent.DefaultModelID}}
	if err = f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	updated, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID)
	if err != nil || updated != 3 {
		t.Fatalf("bulk apply: updated=%d err=%v", updated, err)
	}
	for _, id := range []string{f.session.ID, otherRoot.ID, child.SessionID} {
		selection, readErr := f.service.ModelSelection(f.ctx, id)
		if readErr != nil || !reflect.DeepEqual(selection, wanted) {
			t.Fatalf("Session %s retained old selection: %+v %v", id, selection, readErr)
		}
		view, readErr := f.service.View(f.ctx, id)
		if readErr != nil || view.Status == "running" {
			t.Fatalf("bulk apply activated Session %s: %+v %v", id, view, readErr)
		}
	}
	selection, err := f.service.ModelSelection(f.ctx, otherBotSession.ID)
	if err != nil || selection.ID != otherBot.DefaultModelID {
		t.Fatal("bulk apply changed another Bot")
	}
	var settings subagentSettings
	if err = f.store.Get(f.ctx, "subagent_settings", child.SessionID, &settings); err != nil || !reflect.DeepEqual(settings.Configuration.Selection, wanted) {
		t.Fatalf("queued subagent retained stale configuration: %+v %v", settings.Configuration.Selection, err)
	}
	if updated, err = f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err != nil || updated != 3 {
		t.Fatalf("bulk retry: updated=%d err=%v", updated, err)
	}
	if f.count() != 0 {
		t.Fatal("bulk application dispatched a request")
	}
}

func TestApplyAgentModelPriorityRecoversCursorWithoutRevivingStoppedSession(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("recovering a model preference change started inference")
		return textReply("unexpected")
	})
	second, err := f.service.CreateSession(f.ctx, f.agent.ID, "Second root")
	if err != nil {
		t.Fatal(err)
	}
	target := anotherModel(t, f)
	wanted := core.ModelSelection{ID: target.ID}
	if err = f.service.Stop(f.ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	// Simulate the durable boundary after the first Session was updated but
	// before the next Session. Reopening must resume the remaining absolute
	// preference changes while preserving the stopped task's cancellation.
	if err = f.service.SelectModel(f.ctx, f.session.ID, target.ID); err != nil {
		t.Fatal(err)
	}
	change := agentModelPriorityChange{AgentID: f.agent.ID, Selection: wanted, SessionIDs: []string{f.session.ID, second.ID}, Cursor: 1}
	if err = f.store.SaveMaintenance(f.ctx, agentModelPriorityChangeKind, f.agent.ID, "running", change); err != nil {
		t.Fatal(err)
	}
	f.restart(t)
	eventually(t, f.ctx, func() bool {
		var pending agentModelPriorityChange
		return domain.IsMissing(f.store.Maintenance(f.ctx, agentModelPriorityChangeKind, f.agent.ID, &pending))
	})
	for _, id := range change.SessionIDs {
		selection, readErr := f.service.ModelSelection(f.ctx, id)
		if readErr != nil || !reflect.DeepEqual(selection, wanted) {
			t.Fatalf("recovered preference for %s: %+v %v", id, selection, readErr)
		}
	}
	var stopped modelFallbackState
	if err = f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &stopped); err != nil || stopped.Phase != "cancelled" {
		t.Fatalf("bulk recovery revived a stopped Session: %+v %v", stopped, err)
	}
	if pending, readErr := f.service.ModelFallbackPending(f.ctx, f.session.ID); readErr != nil || pending {
		t.Fatalf("stopped task became pending: %v %v", pending, readErr)
	}
	if f.count() != 0 {
		t.Fatal("bulk recovery dispatched inference")
	}
}

func TestModelPrioritySkipsBusySessionAndKeepsNewerExplicitChoice(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	var enteredOnce, releaseOnce sync.Once
	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		if _, generation := request["tools"]; !generation {
			enteredOnce.Do(func() { close(entered) })
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return textReply("Retained compaction context.")
		}
		return textReply("Original generation.")
	})
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	busy := subagentTestSeed(t, f)
	if _, err := f.service.Submit(f.ctx, busy.id, InputRequest{
		ID: "priority-compaction-history", Text: strings.Repeat("Context to retain during blocked model selection. ", 2500),
	}); err != nil {
		t.Fatal(err)
	}
	f.idle(t, busy.id)
	// The manual reconciliation below controls which durable boundary wins.
	subagentRecoveryStopWorker(f)
	original := f.agent.DefaultModelID
	bulk := core.ModelSelection{ID: anotherModel(t, f).ID}
	idle, err := f.service.CreateSession(f.ctx, f.agent.ID, "Idle sibling")
	if err != nil {
		t.Fatal(err)
	}
	otherBot := domain.Agent{Name: "Independent Bot", DefaultModelID: original}
	if err := f.service.SaveAgent(f.ctx, &otherBot); err != nil {
		t.Fatal(err)
	}
	other, err := f.service.CreateSession(f.ctx, otherBot.ID, "Independent Session")
	if err != nil {
		t.Fatal(err)
	}
	f.agent.ModelPriority = []core.ModelSelection{bulk}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	compacted := make(chan error, 1)
	go func() {
		_, err := busy.core.Load().Compact(ctx, "Keep the original history.")
		compacted <- err
	}()
	select {
	case <-entered:
	case err := <-compacted:
		t.Fatalf("compaction ended before the blocked model call: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	independent := make(chan error, 1)
	go func() {
		updated, err := f.service.ApplyAgentModelPriority(ctx, f.agent.ID)
		if err != nil || updated != 1 {
			independent <- fmt.Errorf("bulk update while compacting = %d, %v", updated, err)
			return
		}
		if err := f.service.SelectModel(ctx, other.ID, bulk.ID); err != nil {
			independent <- err
			return
		}
		r, err := f.service.open(ctx, other.ID)
		if err == nil {
			_, err = f.service.spawnSubagent(ctx, r, core.Invocation{SessionID: r.id, ExecutionID: "priority-isolation"}, SpawnAgentInput{Task: "This Bot stays independent."})
		}
		independent <- err
	}()
	select {
	case err := <-independent:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("busy Session blocked model changes or Spawn in another tree:", ctx.Err())
	}
	if selection := sessionSelection(t, f, idle.ID); !reflect.DeepEqual(selection, bulk) {
		t.Fatalf("bulk update left idle Session on %+v", selection)
	}
	var pending agentModelPriorityChange
	if err := f.store.Maintenance(ctx, agentModelPriorityChangeKind, f.agent.ID, &pending); err != nil || !reflect.DeepEqual(pending.pending(), []string{busy.id}) {
		t.Fatalf("busy Session should be the sole pending preference: %+v %v", pending, err)
	}
	if preferred, err := f.service.PreferredModelSelection(ctx, busy.id); err != nil || preferred.ID != original {
		t.Fatalf("busy preference changed before its Core selection: %+v %v", preferred, err)
	}
	if err := f.service.SelectModel(ctx, busy.id, original); !errors.Is(err, core.ErrBusy) {
		t.Fatalf("explicit selection succeeded during compaction: %v", err)
	}
	var afterBusy agentModelPriorityChange
	if err := f.store.Maintenance(ctx, agentModelPriorityChangeKind, f.agent.ID, &afterBusy); err != nil || !reflect.DeepEqual(afterBusy, pending) {
		t.Fatalf("failed explicit selection removed pending work: %+v %v", afterBusy, err)
	}
	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-compacted:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := f.service.SelectModel(ctx, busy.id, original); err != nil {
		t.Fatal(err)
	}
	if err := f.store.Maintenance(ctx, agentModelPriorityChangeKind, f.agent.ID, &afterBusy); !domain.IsMissing(err) {
		t.Fatalf("new explicit choice did not discard older bulk work: %+v %v", afterBusy, err)
	}
	if updated, err := f.service.applyAgentModelPriorityChange(ctx, pending); err != nil || updated != 0 {
		t.Fatalf("stale retry applied superseded work: updated=%d err=%v", updated, err)
	}
	if selection := sessionSelection(t, f, busy.id); selection.ID != original {
		t.Fatalf("stale bulk retry changed explicit selection: %+v", selection)
	}
}

func TestApplyModelPriorityRejectsAnUnavailableFirstSelection(t *testing.T) {
	f, profile, provider, _ := agentModelRecoveryFixture(t)
	if err := f.service.Models.DeleteProvider(f.ctx, provider.ID, provider.Revision); err != nil {
		t.Fatal(err)
	}
	if updated, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err == nil || updated != 0 {
		t.Fatalf("applying unavailable profile %s updated %d sessions: %v", profile.ID, updated, err)
	}
	var change agentModelPriorityChange
	if err := f.store.Maintenance(f.ctx, agentModelPriorityChangeKind, f.agent.ID, &change); !domain.IsMissing(err) {
		t.Fatalf("rejected priority application left a batch: %+v, %v", change, err)
	}
}

func TestModelPriorityWorkerLeavesOwnedBatchToInitiatingPass(t *testing.T) {
	s := &Service{}
	const agentID = "agent"
	release, err := s.modelPriorityRuns.Lock(t.Context(), agentID)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	task := &subagentTask{}
	task.addModel(agentID)
	result := s.runSubagentTask(t.Context(), subagentTaskKey{id: agentID, agent: true}, task)
	if len(result.modelRetry) != 0 {
		t.Fatalf("worker scheduled retries for a batch owned by the initiating pass: %v", result.modelRetry)
	}
}

type priorityPausedIM struct {
	imResumeRecorder
	paused atomic.Bool
}

func (r *priorityPausedIM) ResumeIMSession(ctx context.Context, _ string) error {
	defer r.count.Add(1)
	// An unrelated worker may briefly own the admission lock. If the caller
	// itself owns it, the callback cannot acquire it before its timeout.
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for !r.runtime.mu.TryLock() {
		select {
		case <-ctx.Done():
			r.locked.Store(true)
			return ctx.Err()
		case <-ticker.C:
		}
	}
	r.runtime.mu.Unlock()
	r.paused.Store(false)
	return nil
}

func (r *priorityPausedIM) IMDeliveryError(context.Context, string) (string, error) {
	if r.paused.Load() {
		return "Model provider quota exhausted", nil
	}
	return "", nil
}

func TestApplyModelPriorityWaitsForRunningTaskAndResumesIM(t *testing.T) {
	started, finish := make(chan struct{}), make(chan struct{})
	var closeFinish sync.Once
	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		if request["model"] != "fixture" {
			t.Errorf("running task switched to %v", request["model"])
		}
		close(started)
		select {
		case <-finish:
			return textReply("Original task completed.")
		case <-ctx.Done():
			return nil
		}
	})
	t.Cleanup(func() { closeFinish.Do(func() { close(finish) }) })
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	im := &priorityPausedIM{imResumeRecorder: imResumeRecorder{runtime: r}}
	f.service.IM = im
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "priority-inflight", Text: "Complete the original task."}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	im.paused.Store(true)
	var before modelFallbackState
	if err := f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &before); err != nil {
		t.Fatal(err)
	}
	backup := anotherModel(t, f)
	f.agent.ModelPriority = []core.ModelSelection{{ID: backup.ID}}
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	if updated, err := f.service.ApplyAgentModelPriority(f.ctx, f.agent.ID); err != nil || updated != 0 {
		t.Fatalf("applying to a running Session: updated=%d err=%v", updated, err)
	}
	var during modelFallbackState
	if err := f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &during); err != nil ||
		during.Epoch != before.Epoch || during.Preferred.ID != before.Preferred.ID || im.count.Load() != 1 {
		t.Fatalf("application changed an active model, task epoch, or IM state: before=%+v during=%+v resumes=%d err=%v", before, during, im.count.Load(), err)
	}
	closeFinish.Do(func() { close(finish) })
	eventually(t, f.ctx, func() bool { return im.count.Load() == 2 })
	if im.locked.Load() || im.paused.Load() {
		t.Fatal("applying priority at the idle boundary did not resume IM outside the runtime lock")
	}
	if selection := sessionSelection(t, f, f.session.ID); selection.ID != backup.ID || f.count() != 1 {
		t.Fatalf("incorrect final selection or unexpected model request: selection=%s calls=%d", selection.ID, f.count())
	}
	var change agentModelPriorityChange
	if err := f.store.Maintenance(f.ctx, agentModelPriorityChangeKind, f.agent.ID, &change); !domain.IsMissing(err) {
		t.Fatalf("Run end did not acknowledge the priority batch: %+v, %v", change, err)
	}
}
