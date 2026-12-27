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

func (s *Service) configureApplication(ctx context.Context, scope schema.SessionScope) (schema.SessionConfig, []core.Tool, error) {
	config, err := s.options.ConfigureSession(ctx, scope)
	if err != nil {
		return config, nil, err
	}
	if config.CollectContext != nil && config.CollectContextReadOnly != nil {
		return config, nil, domain.Invalid("configure only one context collector")
	}
	tools, err := resolveApplicationTools(ctx, config)
	return config, tools, err
}

func resolveApplicationTools(ctx context.Context, config schema.SessionConfig) ([]core.Tool, error) {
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
	}
	return tools, nil
}

func (r *runtime) syncApplicationTools(ctx context.Context, record domain.Session) error {
	if r.application.Tools == nil || r.creationSetup(ctx) != nil {
		return nil
	}
	next, err := resolveApplicationTools(ctx, r.application)
	if err != nil {
		return err
	}
	if slices.EqualFunc(next, r.applicationTools, func(a, b core.Tool) bool { return jsonEqual(a.Definition(), b.Definition()) }) {
		return nil
	}
	return r.replaceTools(ctx, record, r.mcpDefinitions, next)
}

func (r *runtime) collectRequestContext(ctx context.Context, b core.ContextBoundary) ([]core.Message, error) {
	messages, err := r.collectContext(ctx, b)
	if err != nil {
		return nil, err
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
