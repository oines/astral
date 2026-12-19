package harness

import (
	"context"

	core "github.com/oines/astral-core"
)

// A fork initially inherits the parent's Core configuration. Only its own
// runtime can authorize input once the Host opens the child.
func (r *runtime) bindToolSession(id string) core.ToolSession {
	if id != r.id {
		return nil
	}
	return hostToolSession{r}
}

type hostToolSession struct{ r *runtime }

func (t hostToolSession) InjectContext(ctx context.Context, input core.Input) (core.InputReceipt, error) {
	r := t.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return core.InputReceipt{}, err
	}
	r.touch()
	return r.injectPassiveLocked(ctx, input, false)
}

func (t hostToolSession) Steer(ctx context.Context, input core.Input) (core.InputReceipt, error) {
	return t.enqueue(ctx, input, core.InputSteer)
}

func (t hostToolSession) FollowUp(ctx context.Context, input core.Input) (core.InputReceipt, error) {
	return t.enqueue(ctx, input, core.InputFollowUp)
}

func (t hostToolSession) enqueue(ctx context.Context, input core.Input, kind core.InputKind) (core.InputReceipt, error) {
	r := t.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return core.InputReceipt{}, err
	}
	r.touch()
	receipt, err := r.enqueueInputLocked(ctx, input, kind, false)
	if err == nil {
		r.service.notify(r.id)
	}
	return receipt, err
}

func (t hostToolSession) Continue(ctx context.Context) (*core.Run, error) {
	r := t.r
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	r.touch()
	return r.activateLocked(ctx, false)
}
