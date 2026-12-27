//go:build !daemon

package computers

import (
	"context"
	"sync"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

// Acquire is for actual use. Passive probes call Bind directly. The callback
// can wait for a Daemon connection, so never invoke it under a Hub lock.
// Bind rechecks authorization after preparation, even on a cached grant.
func (h *Hub) Acquire(ctx context.Context, botID, sessionID, id, cwd string) (domain.ExecutionBinding, func(), error) {
	var release func()
	if h.AcquireComputer != nil {
		target := domain.ExecutionBinding{AgentID: botID, SessionID: sessionID, ComputerID: id}
		var err error
		if release, err = h.acquireTarget(ctx, target); err != nil {
			return target, nil, err
		}
	}
	b, err := h.Bind(ctx, botID, sessionID, id, cwd)
	if err != nil && release != nil {
		release()
		release = nil
	}
	return b, release, err
}

func (h *Hub) acquireTarget(ctx context.Context, b domain.ExecutionBinding) (func(), error) {
	var session domain.Session
	if err := h.authorizeSession(ctx, b, &session); err != nil {
		return nil, err
	}
	scope := schema.ComputerScope{SessionScope: schema.SessionScope{
		BotID: b.AgentID, SessionID: b.SessionID, RootSessionID: domain.RootSessionID(session),
	}, ComputerID: b.ComputerID}
	return h.AcquireComputer(ctx, scope)
}

// A tool binding is durably prepared before approval. Only its release
// function lives in memory. A cancelled run (including failed preparation)
// drops unclaimed uses. Execution owns the use until it finishes or hands
// it to a long-lived process. Never persist a callback in the binding.
type toolUses struct {
	mu   sync.Mutex
	byID map[string]*toolUse
}

type toolUse struct {
	release func()
	stop    func() bool
}

func (h *Hub) PrepareToolUse(ctx context.Context, id string, release func()) {
	if release == nil {
		// Distinguish a successful pass-through from a restored tool.
		release = func() {}
	}
	uses := &h.toolUses
	uses.mu.Lock()
	defer uses.mu.Unlock()
	if uses.byID == nil {
		uses.byID = make(map[string]*toolUse)
	}
	use := &toolUse{release: release}
	uses.byID[id] = use
	use.stop = context.AfterFunc(ctx, func() {
		uses.mu.Lock()
		pending := uses.byID[id] == use && use.stop != nil
		if pending {
			delete(uses.byID, id)
		}
		uses.mu.Unlock()
		if pending {
			release()
		}
	})
}

// StartToolUse disarms preflight cancellation. A dispatched mutation must
// settle even on cancellation. The caller defers FinishToolUse.
func (h *Hub) StartToolUse(ctx context.Context, id string, binding domain.ExecutionBinding) error {
	uses := &h.toolUses
	uses.mu.Lock()
	use := uses.byID[id]
	if use != nil && use.stop != nil {
		use.stop()
		use.stop = nil
	}
	uses.mu.Unlock()
	if use != nil || ctx.Err() != nil {
		return ctx.Err()
	}

	// Core can resume a prepared tool without calling Bind again. Acquire
	// only for the exact original grant, never rebind to a different boot.
	if err := h.Validate(ctx, binding); err != nil {
		return err
	}
	release, err := h.acquireTarget(ctx, binding)
	if err != nil {
		return err
	}
	if err = h.Validate(ctx, binding); err != nil {
		if release != nil {
			release()
		}
		return err
	}
	if release != nil {
		uses.mu.Lock()
		if uses.byID == nil {
			uses.byID = make(map[string]*toolUse)
		}
		uses.byID[id] = &toolUse{release: release}
		uses.mu.Unlock()
	}
	return nil
}

func (h *Hub) takeToolUse(id string) func() {
	uses := &h.toolUses
	uses.mu.Lock()
	defer uses.mu.Unlock()
	if use := uses.byID[id]; use != nil {
		delete(uses.byID, id)
		if use.stop != nil {
			use.stop()
		}
		return use.release
	}
	return nil
}

func (h *Hub) FinishToolUse(id string) {
	if release := h.takeToolUse(id); release != nil {
		release()
	}
}
