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
	return describe(ctx, schema.ComputerScope{
		SessionScope: schema.SessionScope{BotID: r.agentID, SessionID: r.id, RootSessionID: r.prefixSourceID()},
		ComputerID:   id,
	})
}

// Only a session's working directory uses the application's default. Explicit
// file and cross-computer paths keep their existing AgentHome semantics.
func (r *runtime) workingDirectory(ctx context.Context, id, cwd string) (string, error) {
	if cwd != "" || r.service.options.DescribeComputer == nil {
		return cwd, nil
	}
	if err := r.service.Hub.CheckAccess(ctx, domain.ExecutionBinding{AgentID: r.agentID, SessionID: r.id, ComputerID: id}); err != nil {
		return "", err
	}
	env, err := r.describeComputer(ctx, id)
	return env.DefaultCWD, err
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
	cwd, err := r.workingDirectory(ctx, record.ComputerID, record.CWD)
	if err != nil {
		return domain.ExecutionBinding{}, err
	}
	hub := r.service.Hub
	var b domain.ExecutionBinding
	var release func()
	if executionID == "" || hub.AcquireComputer == nil {
		b, err = hub.Bind(ctx, r.agentID, r.id, record.ComputerID, cwd)
	} else {
		b, release, err = hub.Acquire(ctx, r.agentID, r.id, record.ComputerID, cwd)
	}
	if err == nil {
		err = r.rememberBinding(ctx, b)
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
