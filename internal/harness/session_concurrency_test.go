package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/wake"
)

const blockedHistoryMarker = "PARALLEL_PASSIVE_HISTORY_5913"
const independentChildTask = "Finish the independent delegated task PARALLEL_CHILD_1273."
const independentChildReport = "PARALLEL_REPORTED_RESULT_1273"

func seedConcurrentSession(t *testing.T, f *fixture, id, marker string) View {
	t.Helper()
	var view View
	for i := range 2 {
		text := marker + strings.Repeat(" Public historical observations preserve completed work and local file facts.", 2000)
		if _, err := f.service.Submit(f.ctx, id, InputRequest{ID: fmt.Sprintf("parallel-seed-%d", i), Text: text}); err != nil {
			t.Fatal(err)
		}
		view = f.idle(t, id)
	}
	return view
}

func putSessionInsideCompactionReserve(t *testing.T, f *fixture) {
	t.Helper()
	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer releaseCore()
	view, err := session.InspectContext(f.ctx)
	if err != nil || view.EstimatedInput < 30000 || session.State().Branch.CompactionID != "" {
		t.Fatalf("need substantial uncompacted history: tokens=%d err=%v", view.EstimatedInput, err)
	}
	var profile domain.ModelProfile
	if err := f.store.Get(f.ctx, "models", f.agent.DefaultModelID, &profile); err != nil {
		t.Fatal(err)
	}
	// Preserve a valid old request while leaving less than the default 16K
	// reserve. The next passive input must enter Core's real compaction path.
	profile.Overrides = map[string]json.RawMessage{"context_window": encode(view.EstimatedInput + 12000)}
	if err := f.service.Models.SaveProfile(f.ctx, &profile); err != nil {
		t.Fatal(err)
	}
}

func awaitSessionSignal(t *testing.T, ctx context.Context, signal <-chan struct{}, description string) {
	t.Helper()
	select {
	case <-signal:
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", description, ctx.Err())
	}
}

func requireConcurrentSessionOperation(t *testing.T, ctx context.Context, description string, operation func() error) {
	t.Helper()
	finished := make(chan error, 1)
	go func() { finished <- operation() }()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatalf("%s: %v", description, err)
		}
	case <-ctx.Done():
		// The caller unblocks the model on failure. Join this operation before
		// the fixture tears down the stores it could still be using.
		t.Cleanup(func() {
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Errorf("%s did not exit after releasing the model", description)
			}
		})
		t.Fatalf("%s waited for a different operation: %v", description, ctx.Err())
	}
}

func TestPassiveSubagentSummaryLeavesOtherSessionTreesRunnable(t *testing.T) {
	entered, cancelled, independentReport := make(chan struct{}), make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	signalEntry := sync.OnceFunc(func() { close(entered) })
	signalCancellation := sync.OnceFunc(func() { close(cancelled) })
	signalReport := sync.OnceFunc(func() { close(independentReport) })
	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) && strings.Contains(raw, blockedHistoryMarker) {
			signalEntry()
			select {
			case <-ctx.Done():
				signalCancellation()
				return nil
			case <-release:
			}
		}
		if strings.Contains(raw, independentChildReport) && fallbackCompactGeneration(request) {
			signalReport()
		}
		if strings.Contains(raw, independentChildTask) {
			return fallbackCompactText(independentChildReport)
		}
		return fallbackCompactText("Completed the synthetic work.")
	})
	seedConcurrentSession(t, f, f.session.ID, blockedHistoryMarker)
	otherBot := domain.Agent{Name: "Independent Bot", DefaultModelID: f.agent.DefaultModelID}
	if err := f.service.SaveAgent(f.ctx, &otherBot); err != nil {
		t.Fatal(err)
	}
	other, err := f.service.CreateSession(f.ctx, otherBot.ID, "Independent Session")
	if err != nil {
		t.Fatal(err)
	}
	otherView := seedConcurrentSession(t, f, other.ID, "Independent history.")
	otherParent, err := f.service.open(f.ctx, other.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := anotherModel(t, f)
	putSessionInsideCompactionReserve(t, f)
	parent, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	child := subagentTestSpawn(t, f, parent, "parallel-blocked-child", "Report the result to the parent with a full history.", false)
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "passive report compaction")

	requireConcurrentSessionOperation(t, ctx, "viewing the Session while its passive report summarizes history", func() error {
		view, err := f.service.View(ctx, f.session.ID)
		if err == nil && view.Status != "compacting" {
			return fmt.Errorf("expected compacting, got %s", view.Status)
		}
		return err
	})
	requireConcurrentSessionOperation(t, ctx, "selecting the independent Session's model", func() error {
		return f.service.SelectModel(ctx, other.ID, next.ID)
	})
	requireConcurrentSessionOperation(t, ctx, "forking the independent Session", func() error {
		forkID := domain.ID("session")
		fork, err := f.service.Fork(ctx, other.ID, otherView.HeadID, "Fork during passive compaction", forkID)
		if err == nil && (fork.ID != forkID || fork.ParentSessionID != other.ID) {
			return fmt.Errorf("wrong Fork: %+v", fork)
		}
		return err
	})
	requireConcurrentSessionOperation(t, ctx, "compacting the independent Session", func() error {
		return f.service.Compact(ctx, other.ID, "Retain the independent history.")
	})
	requireConcurrentSessionOperation(t, ctx, "starting the independent subagent", func() error {
		_, err := f.service.spawnSubagent(ctx, otherParent, core.Invocation{SessionID: other.ID, ExecutionID: "parallel-independent-child"}, SpawnAgentInput{Task: independentChildTask, Name: "Independent subagent"})
		return err
	})
	awaitSessionSignal(t, ctx, independentReport, "the independent parent to receive and use its subagent's report")

	archived := true
	requireConcurrentSessionOperation(t, ctx, "archiving the tree during its blocked passive report", func() error {
		return f.service.SaveSessionPresentation(ctx, f.session.ID, nil, nil, &archived, nil)
	})
	awaitSessionSignal(t, ctx, cancelled, "the archived Session's model request to be cancelled")
	state, err := f.coreStore.LoadState(ctx, f.session.ID)
	if err != nil || state.Branch.CompactionID != "" {
		t.Fatalf("archived Session adopted a cancelled summary: %+v %v", state.Branch, err)
	}
	for _, entry := range subagentTestEntries(t, f, f.session.ID) {
		if entry.Message != nil && entry.Message.ContextKind == subagentUpdateKind {
			t.Fatalf("archived Session applied the blocked report: %+v", entry)
		}
	}
	childState, err := f.coreStore.LoadState(ctx, child.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	var checkpoint subagentCheckpoint
	if err := f.store.Maintenance(ctx, "subagent_delivery", child.SessionID, &checkpoint); err != nil || checkpoint.Version != childState.Version || checkpoint.SkipThroughVersion != childState.Version {
		t.Fatalf("archive did not seal the report watermark: %+v child version=%d err=%v", checkpoint, childState.Version, err)
	}
	var record domain.Session
	if err := f.store.Get(ctx, "sessions", f.session.ID, &record); err != nil {
		t.Fatal(err)
	}
	requireConcurrentSessionOperation(t, ctx, "deleting the archived tree", func() error {
		return f.service.DeleteSession(ctx, record.ID, record.Revision)
	})
	requireConcurrentSessionOperation(t, ctx, "joining any remaining report delivery", func() error {
		subagentRecoveryStopWorker(f)
		return nil
	})
	if err := f.store.Maintenance(ctx, "subagent_delivery", child.SessionID, &checkpoint); !domain.IsMissing(err) {
		t.Fatalf("deleted Session left a report watermark: %v", err)
	}
	if _, err := f.coreStore.LoadState(ctx, record.ID); !errors.Is(err, core.ErrNotFound) {
		t.Fatalf("deleted Session retained Core state: %v", err)
	}
}

func TestWakeWorkerDeliversAnotherSessionsEventDuringPassiveCompaction(t *testing.T) {
	const independentEvent = "PARALLEL_EXTERNAL_EVENT_3411"
	entered, observed := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	signalEntry := sync.OnceFunc(func() { close(entered) })
	signalObserved := sync.OnceFunc(func() { close(observed) })
	f := newFixture(t, 1, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) && strings.Contains(raw, blockedHistoryMarker) {
			signalEntry()
			select {
			case <-ctx.Done():
				return nil
			case <-release:
			}
		}
		if strings.Contains(raw, independentEvent) && fallbackCompactGeneration(request) {
			signalObserved()
		}
		return fallbackCompactText("Received the event.")
	})
	seedConcurrentSession(t, f, f.session.ID, blockedHistoryMarker)
	putSessionInsideCompactionReserve(t, f)
	other, err := f.service.CreateSession(f.ctx, f.agent.ID, "Independent webhook target")
	if err != nil {
		t.Fatal(err)
	}
	endpoint := func(sessionID, title string) domain.WakeEndpoint {
		t.Helper()
		scope := persistence.WithSessionScope(f.ctx, f.agent.ID, sessionID)
		scope = wake.WithComputerID(scope, f.daemons[0].Credentials.ComputerID)
		result, err := f.service.WakeEndpoints.Create(scope, f.agent.ID, wake.CreateInput{Title: title})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	blockedEndpoint := endpoint(f.session.ID, "Blocked target")
	otherEndpoint := endpoint(other.ID, "Independent target")
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	if _, err := f.service.WakeEndpoints.Accept(ctx, blockedEndpoint.ComputerID, blockedEndpoint.ID, wake.Event{EventID: "parallel-wake-blocked", Text: "An event for the full Session."}); err != nil {
		t.Fatal(err)
	}
	awaitSessionSignal(t, ctx, entered, "the first event's passive compaction")
	if _, err := f.service.WakeEndpoints.Accept(ctx, otherEndpoint.ComputerID, otherEndpoint.ID, wake.Event{EventID: "parallel-wake-independent", Text: independentEvent}); err != nil {
		t.Fatal(err)
	}
	awaitSessionSignal(t, ctx, observed, "the second Session's model to read its external event")
}
