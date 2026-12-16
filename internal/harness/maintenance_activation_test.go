package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
)

func TestSubmitDuringPassiveMaintenanceActivatesAfterInjectContext(t *testing.T) {
	const submitMarker = "ACTIVATE_AFTER_PASSIVE_INJECT"
	entered, release, ranSubmitted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	signalEntered := sync.OnceFunc(func() { close(entered) })
	signalRan := sync.OnceFunc(func() { close(ranSubmitted) })
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) && strings.Contains(raw, blockedHistoryMarker) {
			signalEntered()
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return fallbackCompactText("Passive compaction summary.")
		}
		if fallbackCompactGeneration(request) && strings.Contains(raw, submitMarker) {
			signalRan()
		}
		return fallbackCompactText("Completed request.")
	})

	seedConcurrentSession(t, f, f.session.ID, blockedHistoryMarker)
	putSessionInsideCompactionReserve(t, f)

	observation := messages.Observation(
		domain.Observation{ID: "passive-trigger-compaction", MessageID: "passive-trigger-compaction", Text: "Passive observation entering compaction."},
		domain.Connection{},
		domain.Conversation{Meta: domain.Meta{ID: "source-chat"}},
		nil,
		"",
	)
	delivered := make(chan error, 1)
	go func() {
		_, err := f.service.Deliver(f.ctx, f.session.ID, observation, nil)
		delivered <- err
	}()

	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "passive InjectContext maintenance")

	if view, err := f.service.View(ctx, f.session.ID); err != nil || view.Status != "compacting" {
		t.Fatalf("expected compacting view during passive InjectContext: status=%q err=%v", view.Status, err)
	}

	receipt, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "submit-during-passive", Text: submitMarker})
	if err != nil || receipt.Error != "" {
		t.Fatalf("submit during passive maintenance failed: receipt=%+v err=%v", receipt, err)
	}

	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-delivered:
		if err != nil {
			t.Fatalf("passive Deliver failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for passive Deliver: %v", ctx.Err())
	}

	view := f.idle(t, f.session.ID)
	awaitSessionSignal(t, ctx, ranSubmitted, "submitted input to run automatically after passive maintenance")
	if len(view.Pending) != 0 {
		t.Fatalf("submitted input remained queued after passive maintenance: %+v", view.Pending)
	}
	stored, err := f.coreStore.LookupInput(ctx, f.session.ID, "submit-during-passive")
	if err != nil || stored.State != core.InputApplied {
		t.Fatalf("submitted input was not applied: %+v err=%v", stored, err)
	}
}

func TestSubmitDuringSubagentPassiveReportActivatesParent(t *testing.T) {
	const submitMarker = "ACTIVATE_AFTER_SUBAGENT_REPORT"
	entered, release, ranSubmitted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	signalEntered := sync.OnceFunc(func() { close(entered) })
	signalRan := sync.OnceFunc(func() { close(ranSubmitted) })
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) && strings.Contains(raw, blockedHistoryMarker) {
			signalEntered()
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return fallbackCompactText("Parent summary after child progress report.")
		}
		if fallbackCompactGeneration(request) && strings.Contains(raw, submitMarker) {
			signalRan()
		}
		return fallbackCompactText("Done.")
	})

	seedConcurrentSession(t, f, f.session.ID, blockedHistoryMarker)
	putSessionInsideCompactionReserve(t, f)
	subagentRecoveryStopWorker(f)
	parent, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	child := subagentTestSpawn(t, f, parent, "child-passive-report", "Produce one progress message.", false)
	var childRecord domain.Session
	if err := f.store.Get(f.ctx, "sessions", child.SessionID, &childRecord); err != nil {
		t.Fatal(err)
	}

	reportEntry := core.Entry{
		ID:      "child-progress-1",
		RunID:   "child-run-1",
		Time:    time.Now().UTC(),
		Kind:    core.EntryMessage,
		Message: &core.Message{Role: core.RoleAssistant, Content: core.Text("Intermediate progress report.")},
	}
	delivered := make(chan error, 1)
	go func() {
		delivered <- f.service.deliverSubagentEntry(f.ctx, childRecord, reportEntry)
	}()

	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "subagent passive report compaction")

	receipt, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "submit-during-subagent-report", Text: submitMarker})
	if err != nil || receipt.Error != "" {
		t.Fatalf("submit during subagent passive report failed: receipt=%+v err=%v", receipt, err)
	}

	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-delivered:
		if err != nil {
			t.Fatalf("deliverSubagentEntry failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for deliverSubagentEntry: %v", ctx.Err())
	}

	view := f.idle(t, f.session.ID)
	awaitSessionSignal(t, ctx, ranSubmitted, "parent Submit to run automatically after subagent passive report")
	if len(view.Pending) != 0 {
		t.Fatalf("submitted input remained queued: %+v", view.Pending)
	}
}

func TestSubmitDuringCompactActivatesAfterCompaction(t *testing.T) {
	const submitMarker = "ACTIVATE_AFTER_MANUAL_COMPACT"
	entered, release, ranSubmitted := make(chan struct{}), make(chan struct{}), make(chan struct{})
	signalEntered := sync.OnceFunc(func() { close(entered) })
	signalRan := sync.OnceFunc(func() { close(ranSubmitted) })
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) {
			signalEntered()
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return textReply("Manual compaction summary.")
		}
		if strings.Contains(raw, submitMarker) {
			signalRan()
		}
		return textReply("Completed turn.")
	})

	for i, text := range []string{strings.Repeat("Retain history for manual compaction. ", 2500), "Second turn."} {
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("seed"), Text: text}); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		f.idle(t, f.session.ID)
	}

	compacted := make(chan error, 1)
	go func() {
		compacted <- f.service.Compact(f.ctx, f.session.ID, "Keep key context.")
	}()

	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "manual Compact model request")

	receipt, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "submit-during-compact", Text: submitMarker})
	if err != nil || receipt.Error != "" {
		t.Fatalf("submit during Compact failed: receipt=%+v err=%v", receipt, err)
	}

	releaseOnce.Do(func() { close(release) })
	select {
	case err := <-compacted:
		if err != nil {
			t.Fatalf("Compact failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for Compact: %v", ctx.Err())
	}

	view := f.idle(t, f.session.ID)
	awaitSessionSignal(t, ctx, ranSubmitted, "submitted input to run automatically after Compact")
	if len(view.Pending) != 0 {
		t.Fatalf("submitted input remained queued after Compact: %+v", view.Pending)
	}
	stored, err := f.coreStore.LookupInput(ctx, f.session.ID, "submit-during-compact")
	if err != nil || stored.State != core.InputApplied {
		t.Fatalf("submitted input was not applied: %+v err=%v", stored, err)
	}
}

func TestStopDuringCompactCancelsDeferredSubmitActivation(t *testing.T) {
	const submitMarker = "MUST_NOT_RUN_AFTER_STOP"
	entered, release := make(chan struct{}), make(chan struct{})
	signalEntered := sync.OnceFunc(func() { close(entered) })
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		raw := string(encode(request))
		if !fallbackCompactGeneration(request) {
			signalEntered()
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return textReply("Should have been cancelled.")
		}
		if strings.Contains(raw, submitMarker) {
			t.Error("deferred submit unexpectedly started after Stop")
		}
		return textReply("Completed turn.")
	})

	for i, text := range []string{strings.Repeat("Retain history before cancelled compaction. ", 2500), "Second turn."} {
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("seed"), Text: text}); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		f.idle(t, f.session.ID)
	}

	compacted := make(chan error, 1)
	go func() {
		compacted <- f.service.Compact(f.ctx, f.session.ID, "Keep context.")
	}()

	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "manual Compact model request")

	if _, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "submit-before-stop", Text: submitMarker}); err != nil {
		t.Fatal(err)
	}
	if err := f.service.Stop(ctx, f.session.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-compacted:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancelled Compact, got %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for cancelled Compact: %v", ctx.Err())
	}

	stored, err := f.coreStore.LookupInput(ctx, f.session.ID, "submit-before-stop")
	if err != nil || stored.State != core.InputPending {
		t.Fatalf("expected stopped queued input to stay pending: %+v err=%v", stored, err)
	}
	view, err := f.service.View(ctx, f.session.ID)
	if err != nil || view.Status == "running" || view.Status == "compacting" {
		t.Fatalf("unexpected active view after Stop: status=%q err=%v", view.Status, err)
	}
}

func TestFailedCompactPreservesErrorAndDoesNotAutoActivateDeferredSubmit(t *testing.T) {
	const submitMarker = "MUST_NOT_MASK_COMPACT_ERROR"
	entered, release := make(chan struct{}), make(chan struct{})
	signalEntered := sync.OnceFunc(func() { close(entered) })
	var releaseOnce sync.Once
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })

	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		if strings.Contains(string(encode(request)), submitMarker) {
			t.Error("deferred submit unexpectedly started after failed Compact")
		}
		return textReply("Completed turn.")
	})
	base := f.service.Models.HTTPClient.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	f.service.Models.HTTPClient = &http.Client{Transport: modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		raw, err := io.ReadAll(request.Body)
		if err != nil {
			return nil, err
		}
		request.Body = io.NopCloser(bytes.NewReader(raw))
		var decoded map[string]any
		if err := json.Unmarshal(raw, &decoded); err == nil && !fallbackCompactGeneration(decoded) {
			signalEntered()
			select {
			case <-release:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
			return modelFallbackTestResponse(request, http.StatusBadRequest, `{"error":{"message":"compact rejected","type":"invalid_request_error"}}`), nil
		}
		return base.RoundTrip(request)
	})}

	for i, text := range []string{strings.Repeat("Retain history before failed compaction. ", 2500), "Second turn."} {
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("seed"), Text: text}); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		f.idle(t, f.session.ID)
	}

	compacted := make(chan error, 1)
	go func() {
		compacted <- f.service.Compact(f.ctx, f.session.ID, "Keep context.")
	}()

	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	awaitSessionSignal(t, ctx, entered, "failing Compact model request")

	if _, err := f.service.Submit(ctx, f.session.ID, InputRequest{ID: "submit-during-failed-compact", Text: submitMarker}); err != nil {
		t.Fatal(err)
	}
	releaseOnce.Do(func() { close(release) })

	select {
	case err := <-compacted:
		if err == nil {
			t.Fatal("expected Compact to fail")
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for failed Compact: %v", ctx.Err())
	}

	view, err := f.service.View(ctx, f.session.ID)
	if err != nil || view.Status != "needs_attention" || !strings.Contains(view.Error, "HTTP 400") {
		t.Fatalf("expected failed Compact error to remain visible: status=%q err=%q viewErr=%v", view.Status, view.Error, err)
	}
	stored, err := f.coreStore.LookupInput(ctx, f.session.ID, "submit-during-failed-compact")
	if err != nil || stored.State != core.InputPending {
		t.Fatalf("expected queued input to stay pending after failed Compact: %+v err=%v", stored, err)
	}
}

func TestCompactDoesNotAutoStartPreExistingPendingInput(t *testing.T) {
	const oldMarker = "PRE_EXISTING_STOPPED_PENDING_INPUT"
	f := newFixture(t, 0, func(_ context.Context, _ int, request map[string]any) any {
		if fallbackCompactGeneration(request) && strings.Contains(string(encode(request)), oldMarker) {
			t.Error("Compact unexpectedly started pre-existing pending input")
		}
		return textReply("Done.")
	})

	for i, text := range []string{strings.Repeat("Retain history before idle compaction. ", 2500), "Second turn."} {
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("seed"), Text: text}); err != nil {
			t.Fatalf("seed %d: %v", i, err)
		}
		f.idle(t, f.session.ID)
	}

	session, releaseCore, err := f.service.Core(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	message := messages.Web("pre-existing-pending", oldMarker, "Owner", time.Now(), nil)
	if _, err := session.FollowUp(f.ctx, core.Input{ID: "pre-existing-pending", Message: message}); err != nil {
		releaseCore()
		t.Fatal(err)
	}
	releaseCore()

	if err := f.service.Compact(f.ctx, f.session.ID, "Keep history."); err != nil {
		t.Fatalf("Compact failed: %v", err)
	}
	view, err := f.service.View(f.ctx, f.session.ID)
	if err != nil || view.Status != "idle" || len(view.Pending) != 1 {
		t.Fatalf("expected idle session with pre-existing pending input preserved: status=%q pending=%d err=%v", view.Status, len(view.Pending), err)
	}
}
