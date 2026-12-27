//go:build !daemon

package host

import (
	"context"

	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
)

// Provider describes a workspace connection. Its ID determines the connection
// scope. Credentials are separate from configuration and never returned.
type Provider struct {
	Meta
	Name    string
	Enabled *bool
	Config  integration.ProviderConfig
}

// SaveProvider creates a connection or replaces its configuration at Revision.
// A nil key or headers argument leaves the corresponding credential unchanged.
func (w *Workspace) SaveProvider(ctx context.Context, in Provider, key *string, headers *map[string]string) (Meta, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Meta{}, err
	}
	defer leave()
	c := in.Config
	if c.ConnectionScope != "" && c.ConnectionScope != in.ID {
		return Meta{}, domain.Invalid("connection scope must match provider ID")
	}
	p := domain.Provider{Meta: in.Meta, Name: in.Name, Enabled: in.Enabled, PresetID: c.PresetID, Protocol: c.Protocol, Dialect: c.Dialect, BaseURL: c.BaseURL, ReasoningFormat: c.ReasoningFormat, ReasoningMapping: c.ReasoningMapping}
	if err := w.runtime.Harness.Models.SaveProvider(ctx, &p, key, headers); err != nil {
		return Meta{}, err
	}
	return p.Meta, nil
}

// ModelProfile uses Core's model configuration and a workspace-local provider.
type ModelProfile struct {
	Meta
	Name, ProviderID string
	Enabled          *bool
	Config           integration.ModelConfig
}

// SaveModel applies the same model validation and revision checks as Settings.
func (w *Workspace) SaveModel(ctx context.Context, in ModelProfile) (Meta, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Meta{}, err
	}
	defer leave()
	c := in.Config
	m := domain.ModelProfile{Meta: in.Meta, Name: in.Name, Enabled: in.Enabled, ProviderID: in.ProviderID, ModelID: c.ModelID, Protocol: c.Protocol, Dialect: c.Dialect, RecommendationTarget: c.RecommendationTarget, Recommendations: c.Recommendations, Overrides: c.Overrides}
	if err := w.runtime.Harness.Models.SaveProfile(ctx, &m); err != nil {
		return Meta{}, err
	}
	return m.Meta, nil
}
