package harness

import (
	"context"
	"errors"

	core "github.com/oines/astral-core"
)

type passiveAdmission struct {
	session  *core.Session
	ctx      context.Context
	cancel   context.CancelFunc
	childID  string
	external bool
}

// Runtime admission protects permission checks and the handoff to Core. Its
// synchronous passive maintenance can then run without Host locks.
func (r *runtime) preparePassiveLocked(ctx context.Context, childID string, external bool) (*passiveAdmission, error) {
	if err := r.requireRunnable(ctx); err != nil {
		return nil, err
	}
	if err := r.service.agentAvailable(ctx, r.agentID); err != nil {
		return nil, err
	}
	if err := r.syncIdlePrefix(ctx); err != nil {
		return nil, err
	}
	session, err := r.readableCore()
	if err != nil {
		return nil, err
	}
	operation, cancel := context.WithCancel(ctx)
	admission := &passiveAdmission{session: session, ctx: operation, cancel: cancel, childID: childID, external: external}
	if r.passiveInputs == nil {
		r.passiveInputs = make(map[*passiveAdmission]struct{})
	}
	r.passiveInputs[admission] = struct{}{}
	return admission, nil
}

func (r *runtime) finishPassiveLocked(admission *passiveAdmission) {
	admission.cancel()
	delete(r.passiveInputs, admission)
}

// Cancel first, then cross Core's commit lock. A write already started can
// finish before the Host seals admission, and later writes see cancellation.
// Neither step awaits the model request.
func (r *runtime) cancelPassiveLocked(matches func(*passiveAdmission) bool) {
	var sessions map[*core.Session]struct{}
	for admission := range r.passiveInputs {
		if matches == nil || matches(admission) {
			admission.cancel()
			if sessions == nil {
				sessions = make(map[*core.Session]struct{})
			}
			sessions[admission.session] = struct{}{}
		}
	}
	for session := range sessions {
		_ = session.Head()
	}
}

func (a *passiveAdmission) inject(input core.Input) (core.InputReceipt, error) {
	receipt, err := a.session.InjectContext(a.ctx, input)
	if err != nil {
		err = errors.Join(err, a.ctx.Err())
	}
	return receipt, err
}

// Caller holds runtime.mu on entry and return. Any follow-on Host mutation
// must recheck the persisted owner/binding and the captured Core handle.
func (r *runtime) injectPassiveLocked(ctx context.Context, input core.Input, external bool) (InputReceipt, error) {
	admission, err := r.preparePassiveLocked(ctx, "", external)
	if err != nil {
		return InputReceipt{}, err
	}
	r.mu.Unlock()
	receipt, err := admission.inject(input)
	r.mu.Lock()
	r.finishPassiveLocked(admission)
	if err == nil {
		r.service.notify(r.id)
	}
	return r.receiptView(receipt), err
}
