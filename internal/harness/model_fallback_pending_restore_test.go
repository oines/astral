package harness

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

func TestWaitingFallbackRetriesConfirmedRestoreAfterBusyCore(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any {
		t.Error("a request escaped the offline transport")
		return nil
	})
	f.agent.ModelAutoRestore = true
	if err := f.service.SaveAgent(f.ctx, &f.agent); err != nil {
		t.Fatal(err)
	}
	const instructions = "Retain the history before the waiting task."
	compacting, finish := make(chan struct{}), make(chan struct{})
	var finishOnce sync.Once
	t.Cleanup(func() { finishOnce.Do(func() { close(finish) }) })
	var unavailable atomic.Bool
	var probes atomic.Int64
	f.service.Models.HTTPClient.Transport = modelRecoveryTransport(func(request *http.Request) (*http.Response, error) {
		_, raw := modelFallbackTestRequest(t, request)
		switch {
		case strings.Contains(raw, "Check that generation is available."):
			probes.Add(1)
		case strings.Contains(raw, instructions):
			close(compacting)
			select {
			case <-finish:
			case <-request.Context().Done():
				return nil, request.Context().Err()
			}
		case unavailable.Load():
			return modelFallbackTestResponse(request, http.StatusPaymentRequired, `{"error":{"message":"synthetic quota exhausted","code":"insufficient_quota"}}`), nil
		}
		return modelFallbackTestResponse(request, http.StatusOK, string(encode(textReply("Completed.")))), nil
	})
	for _, id := range []string{"history-one", "history-two"} {
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: id, Text: strings.Repeat("An earlier observation for compaction. ", 1500)}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
	}
	unavailable.Store(true)
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "waiting-task", Text: "Finish the task after quota recovers."}); err != nil {
		t.Fatal(err)
	}
	var waiting modelFallbackState
	eventually(t, f.ctx, func() bool {
		return f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &waiting) == nil && waiting.Phase == "waiting"
	})
	r, err := f.service.openAcquired(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer r.releaseRuntime()
	done := make(chan error, 1)
	go func() {
		// Core maintenance has no Host Run-end notification to trigger recovery.
		_, err := r.core.Load().Compact(f.ctx, instructions)
		done <- err
	}()
	select {
	case <-compacting:
	case err := <-done:
		t.Fatalf("compaction never reached the busy boundary: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	unavailable.Store(false)
	schedulerSetProbeAt(t, f, time.Now().Add(-time.Second))
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	if err := f.service.probePreferredModel(ctx, r, waiting); !errors.Is(err, core.ErrBusy) {
		t.Fatalf("a successful probe against a busy waiting session must request retry: %v", err)
	}
	var pending modelFallbackState
	if err := f.store.Maintenance(ctx, modelFallbackKind, r.id, &pending); err != nil ||
		pending.Phase != "waiting" || !pending.PendingRestore || !pending.NextProbeAt.IsZero() {
		t.Fatalf("confirmed recovery was not retained while Core was busy: %+v, %v", pending, err)
	}
	if err := f.service.reconcileModelFallback(ctx, r.id); !errors.Is(err, core.ErrBusy) {
		t.Fatalf("waiting restoration must report busy to the scheduler: %v", err)
	}
	finishOnce.Do(func() { close(finish) })
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	// No explicit wake after maintenance: the queued retry must continue the task.
	eventually(t, ctx, func() bool {
		var state modelFallbackState
		return f.store.Maintenance(ctx, modelFallbackKind, r.id, &state) == nil &&
			state.Phase == "complete" && !state.PendingRestore && state.ObservedRunID != waiting.ObservedRunID
	})
	if view := f.idle(t, r.id); view.LastRun == nil || view.LastRun.Status != "completed" || probes.Load() != 1 {
		t.Fatalf("waiting task did not finish after a single successful probe: last run=%+v, probes=%d", view.LastRun, probes.Load())
	}
}
