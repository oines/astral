package harness

import (
	"context"
	"slices"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

func (s *Service) Services() schema.Services { return s.options.Services }
func (r *runtime) usesComputers() bool       { return r.service.Hub != nil && !r.application.OmitComputers }
func (r *runtime) usesSearch() bool {
	return r.service.options.Services.Search && !r.application.OmitSearch
}
func (r *runtime) usesSubagents() bool {
	return r.service.options.Services.Subagents && !r.application.OmitSubagents
}

// Update the live gate separately from Core's immutable tool registry. A
// session opening concurrently with SaveAgent may have read an older revision.
// The caller holds Service.mu. No store reads are needed on commit callbacks.
func (r *runtime) setWorkPolicy(bot *domain.Agent) {
	if bot.Revision >= r.workPolicyRevision {
		r.workPolicyRevision = bot.Revision
		r.workDisabled.Store(bot.WorkGraphDisabled)
	}
}

func (r *runtime) offersWorkGraph() bool {
	return r != nil && r.service != nil && r.service.WorkGraph != nil && !r.application.OmitWorkGraph
}

func (r *runtime) usesWorkGraph() bool {
	return r.offersWorkGraph() && !r.workDisabled.Load()
}

func (r *runtime) registersWorkGraph() bool {
	return r.offersWorkGraph() && !r.registeredWithoutGraph
}

func (r *runtime) workRegistryChanged() bool {
	return r.offersWorkGraph() && r.registeredWithoutGraph != r.workDisabled.Load()
}

func (s *Service) botWorkGraphEnabled(ctx context.Context, id string) bool {
	var bot domain.Agent
	return s.WorkGraph != nil && s.Store.Get(ctx, "agents", id, &bot) == nil && !bot.Deletion && !bot.WorkGraphDisabled
}

// WorkGraphAvailable checks the command's existing session policy. A custom
// host may opt out per session, so an absent runtime cannot imply permission.
func (s *Service) WorkGraphAvailable(sessionID string) bool {
	if s.WorkGraph == nil {
		return false
	}
	r := s.acquireCachedRuntime(sessionID)
	if r == nil {
		var session domain.Session
		return s.options.ConfigureSession == nil && s.Store.Get(s.ctx, "sessions", sessionID, &session) == nil &&
			session.Deletion == nil && s.botWorkGraphEnabled(s.ctx, session.AgentID)
	}
	defer r.releaseRuntime()
	select {
	case <-r.ready:
		return r.openErr == nil && r.usesWorkGraph()
	default:
		return false
	}
}

func (s *Service) configureApplication(ctx context.Context, scope schema.SessionScope) (schema.SessionConfig, []core.Tool, error) {
	config, err := s.options.ConfigureSession(ctx, scope)
	if err != nil {
		return config, nil, err
	}
	if config.CollectContext != nil && config.CollectContextReadOnly != nil {
		return config, nil, domain.Invalid("configure only one context collector")
	}
	tools, err := s.resolveApplicationTools(ctx, config)
	return config, tools, err
}

func (s *Service) resolveApplicationTools(ctx context.Context, config schema.SessionConfig) ([]core.Tool, error) {
	if config.Tools == nil {
		return nil, nil
	}
	tools, err := config.Tools(ctx)
	if err != nil {
		return nil, err
	}
	for _, t := range tools {
		if t == nil || t.Definition().Version == "" {
			return nil, domain.Invalid("application tools must have a version")
		}
		if s.WorkGraph != nil && !config.OmitWorkGraph && t.Definition().Name == "work" {
			return nil, domain.Invalid("application tool work conflicts with the enabled Work Graph")
		}
	}
	return tools, nil
}

func (r *runtime) syncApplicationTools(ctx context.Context, record domain.Session) error {
	if r.application.Tools == nil || r.creationSetup(ctx) != nil {
		return nil
	}
	next, err := r.service.resolveApplicationTools(ctx, r.application)
	if err != nil {
		return err
	}
	if slices.EqualFunc(next, r.applicationTools, func(a, b core.Tool) bool { return sameToolDefinition(a.Definition(), b.Definition()) }) {
		return nil
	}
	return r.replaceTools(ctx, record, r.mcpDefinitions, next)
}

func (r *runtime) collectRequestContext(ctx context.Context, b core.ContextBoundary) ([]core.Message, error) {
	messages, err := r.collectContext(ctx, b)
	if err != nil {
		return nil, err
	}
	if r.usesWorkGraph() && (b.Reason == "boundary" || b.Reason == "after_compact") {
		messages = r.appendWorkContext(ctx, b, messages)
	}
	collect := r.application.CollectContextReadOnly
	if collect == nil {
		collect = r.application.CollectContext
	}
	if collect == nil {
		return messages, nil
	}
	more, err := collect(ctx, b)
	if err != nil {
		return nil, err
	}
	return append(messages, more...), nil
}
