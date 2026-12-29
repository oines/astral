package harness

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

// Prepare host-supplied defaults before a new Session becomes visible. A
// failure then needs no deletion or compensation for concurrent client writes.
// Core also collects the environment during creation, so carry only this
// initialization's results through its callbacks. Never cache authorization.
type creationSetup struct {
	scope       schema.SessionScope
	config      schema.SessionConfig
	tools       []core.Tool
	computerID  string
	environment schema.ComputerEnvironment
}

type creationKey struct{}

func (r *runtime) creationSetup(ctx context.Context) *creationSetup {
	setup, _ := ctx.Value(creationKey{}).(*creationSetup)
	if setup == nil || setup.scope.SessionID != r.id || setup.scope.BotID != r.agentID || setup.scope.RootSessionID != r.prefixSourceID() {
		return nil
	}
	return setup
}

func (s *Service) prepareCreation(ctx context.Context, agent domain.Agent, record domain.Session) (context.Context, error) {
	describe := s.options.DescribeComputer
	if s.options.ConfigureSession == nil && (describe == nil || record.ComputerID == "") {
		return ctx, nil
	}
	setup := &creationSetup{scope: schema.SessionScope{BotID: agent.ID, SessionID: record.ID, RootSessionID: record.ID}}
	if s.options.ConfigureSession != nil {
		var err error
		setup.config, setup.tools, err = s.configureApplication(ctx, setup.scope)
		if err != nil {
			return nil, err
		}
	}
	if describe != nil && record.ComputerID != "" && !setup.config.OmitComputers {
		var computer domain.Computer
		err := s.Store.Get(ctx, "computers", record.ComputerID, &computer)
		if err != nil && !domain.IsMissing(err) {
			return nil, err
		}
		if err == nil && domain.ComputerAllowedForSession(agent, record, computer) {
			setup.computerID = computer.ID
			setup.environment, err = describe(ctx, schema.ComputerScope{SessionScope: setup.scope, ComputerID: computer.ID})
			if err != nil {
				return nil, err
			}
			if record.CWD == "" {
				if err := validateDefaultCWD(computer, setup.environment.DefaultCWD); err != nil {
					return nil, err
				}
			}
		}
	}
	return context.WithValue(ctx, creationKey{}, setup), nil
}
