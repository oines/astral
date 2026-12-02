package harness

import (
	"context"
	"sync/atomic"
	"testing"
)

func TestCancelledACPRunDisarmsOrdinaryModelFallbackBeforeReconcile(t *testing.T) {
	started := make(chan struct{})
	var firstGeneration atomic.Bool
	f := newFixture(t, 0, func(ctx context.Context, _ int, request map[string]any) any {
		if request["tools"] != nil && firstGeneration.CompareAndSwap(false, true) {
			close(started)
			<-ctx.Done()
			return nil
		}
		return textReply("Completed the new prompt.")
	})
	receipt, err := f.service.SubmitACP(f.ctx, f.session.ID, InputRequest{ID: "owner-prompt", Text: "Wait until the owner closes its attachment."}, "Owner")
	if err != nil || receipt.RunID == "" {
		t.Fatalf("submit original ACP prompt: %+v, %v", receipt, err)
	}
	select {
	case <-started:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	run := r.acpRun.Load()
	if run == nil || run.ID() != receipt.RunID {
		t.Fatalf("the active Run did not belong to the original prompt: %+v", run)
	}

	// Leave the Core Run alive while stopping reconciliation. Its durable
	// cancellation below can then precede any cleanup by the Host worker.
	f.service.cancel()
	f.service.modelFallbackWorkers.Wait()
	run.Cancel()
	if result, err := run.Wait(f.ctx); result.Status != "cancelled" {
		t.Fatalf("original Run did not finish cancelled: %+v, %v", result, err)
	}
	var state modelFallbackState
	if err := f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &state); err != nil || state.Phase != "active" || state.ObservedRunID != run.ID() || state.Resumable {
		t.Fatalf("fixture did not preserve the pending fallback record: %+v, %v", state, err)
	}
	resumable := state
	resumable.Resumable = true
	if err := f.store.SaveMaintenance(f.ctx, modelFallbackKind, f.session.ID, "active", resumable); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.service.ModelFallbackPending(f.ctx, f.session.ID); err != nil || !pending {
		t.Fatalf("interrupted resumable fallback was released: pending=%v, %v", pending, err)
	}
	if err := f.store.SaveMaintenance(f.ctx, modelFallbackKind, f.session.ID, "active", state); err != nil {
		t.Fatal(err)
	}
	if pending, err := f.service.ModelFallbackPending(f.ctx, f.session.ID); err != nil || pending {
		t.Fatalf("ordinary cancelled Run still blocks peer admission: pending=%v, %v", pending, err)
	}
	if err := f.store.Maintenance(f.ctx, modelFallbackKind, f.session.ID, &state); err != nil || fallbackArmed(state) {
		t.Fatalf("ordinary cancellation was not durably disarmed: %+v, %v", state, err)
	}
	if receipt, err := f.service.SubmitACP(f.ctx, f.session.ID, InputRequest{ID: "observer-prompt", Text: "I am still attached."}, "Observer"); err != nil || receipt.RunID == "" || receipt.RunID == run.ID() {
		t.Fatalf("peer prompt could not start its own Run: %+v, %v", receipt, err)
	}
}
