package harness

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

func (r *runtime) describeComputer(ctx context.Context, id string) (schema.ComputerEnvironment, error) {
	describe := r.service.options.DescribeComputer
	if describe == nil {
		return schema.ComputerEnvironment{}, nil
	}
	if setup := r.creationSetup(ctx); setup != nil && setup.computerID == id {
		return setup.environment, nil
	}
	return describe(ctx, schema.ComputerScope{
		SessionScope: schema.SessionScope{BotID: r.agentID, SessionID: r.id, RootSessionID: r.prefixSourceID()},
		ComputerID:   id,
	})
}

// Verify access before consulting the host about a new execution target.
func (r *runtime) computerDefaults(ctx context.Context, id string) (schema.ComputerEnvironment, error) {
	if err := r.service.Hub.CheckAccess(ctx, domain.ExecutionBinding{AgentID: r.agentID, SessionID: r.id, ComputerID: id}); err != nil {
		return schema.ComputerEnvironment{}, err
	}
	return r.describeComputer(ctx, id)
}

// Passive initialization must not acquire a device. A targeted tool retains
// the acquisition across Core's prepare / authorize / execute boundary.
func (r *runtime) currentBinding(ctx context.Context) (domain.ExecutionBinding, error) {
	return r.bindComputer(ctx, "")
}

func (r *runtime) bindComputer(ctx context.Context, executionID string) (domain.ExecutionBinding, error) {
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return domain.ExecutionBinding{}, err
	}
	if record.ComputerID == "" {
		return domain.ExecutionBinding{}, domain.Conflict("select a Computer before using execution tools")
	}
	if !r.usesComputers() {
		return domain.ExecutionBinding{}, domain.Offline("Computers disabled")
	}
	cwd := record.CWD
	if cwd == "" && r.service.options.DescribeComputer != nil {
		env, err := r.computerDefaults(ctx, record.ComputerID)
		if err != nil {
			return domain.ExecutionBinding{}, err
		}
		cwd = env.DefaultCWD
	}
	hub := r.service.Hub
	var b domain.ExecutionBinding
	var release func()
	var err error
	if executionID == "" || hub.AcquireComputer == nil {
		b, err = hub.Bind(ctx, r.agentID, r.id, record.ComputerID, cwd)
	} else {
		b, release, err = hub.Acquire(ctx, r.agentID, r.id, record.ComputerID, cwd)
	}
	if err == nil {
		err = r.rememberBinding(ctx, record.CWD, b)
	}
	if err == nil && executionID != "" && hub.AcquireComputer != nil {
		hub.PrepareToolUse(ctx, executionID, release)
	} else if release != nil {
		release()
	}
	return b, err
}

func (r *runtime) beforeComputerTool(ctx context.Context, inv core.ToolContext) (decision core.ToolDecision, err error) {
	defer func() {
		if err != nil || decision.Block {
			r.service.Hub.FinishToolUse(inv.ExecutionID)
		}
	}()
	return r.application.BeforeToolCall(ctx, inv)
}
