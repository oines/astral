package modelbridge

import (
	"context"
	"encoding/json"
	"fmt"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models"
	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// DescribeProfile attaches executable controls for API consumers. An invalid
// saved route is reported on that profile, without hiding other resources.
func (b *Bridge) DescribeProfile(ctx context.Context, profile domain.ModelProfile) domain.ModelProfile {
	var provider domain.Provider
	err := b.Store.Get(ctx, "providers", profile.ProviderID, &provider)
	described, _ := describeProfile(profile, provider, err == nil)
	return described
}

func describeProfile(profile domain.ModelProfile, provider domain.Provider, found bool) (domain.ModelProfile, domain.ModelValues) {
	profile.ReasoningControls, profile.ReasoningError = nil, ""
	available := false
	profile.Available, profile.ProviderName, profile.UnavailableReason = &available, "", ""
	if !found {
		profile.UnavailableReason = "provider_missing"
		return profile, domain.ModelValues{}
	}
	profile.ProviderName = provider.Name
	if err := rebaseProfileRecommendations(&profile, provider); err != nil {
		profile.ReasoningError = err.Error()
		profile.UnavailableReason = "invalid_configuration"
		return profile, domain.ModelValues{}
	}
	ref := Reference(profile, provider)
	resolved, err := integration.Resolve(sdkProvider(provider), sdkModel(profile), core.ModelSpec{ID: ref, Revision: ref})
	if err == nil {
		profile.ReasoningControls = &resolved.Controls
		_, err = models.EncodeReasoning(resolved.Protocol, resolved.Config, resolved.Values.Defaults.Reasoning, resolved.Config.Spec.MaxOutputTokens)
	}
	if err != nil {
		profile.ReasoningError = fmt.Sprintf("reasoning settings: %s", err)
	}
	switch {
	case profile.ReasoningError != "":
		profile.UnavailableReason = "invalid_configuration"
	case profile.Enabled != nil && !*profile.Enabled:
		profile.UnavailableReason = "model_disabled"
	case provider.Enabled != nil && !*provider.Enabled:
		profile.UnavailableReason = "provider_disabled"
	case resolved.Values.ContextWindow <= 0 || resolved.Values.MaxOutputTokens <= 0:
		profile.UnavailableReason = "token_limits_unknown"
	default:
		available = true
	}
	return profile, resolved.Values
}

// Availability describes whether the current selection can start a new request.
// Historical versions remain independently readable after their resource is removed.
func (b *Bridge) Availability(ctx context.Context, profileID string) (bool, string) {
	var profile domain.ModelProfile
	if err := b.Store.Get(ctx, "models", profileID, &profile); err != nil {
		return false, "model_missing"
	}
	profile = b.DescribeProfile(ctx, profile)
	return profile.Available != nil && *profile.Available, profile.UnavailableReason
}

func (b *Bridge) ListProfiles(ctx context.Context) ([]domain.ModelProfile, error) {
	var profiles []domain.ModelProfile
	err := b.walkProfiles(ctx, func(count int) {
		profiles = make([]domain.ModelProfile, 0, count)
	}, func(profile domain.ModelProfile, _ domain.ModelValues) {
		profiles = append(profiles, profile)
	})
	if err != nil {
		return nil, err
	}
	return profiles, nil
}

func (b *Bridge) walkProfiles(ctx context.Context, prepare func(int), visit func(domain.ModelProfile, domain.ModelValues)) error {
	var profiles, connections []persistence.Record
	err := b.Store.View(ctx, func(tx *persistence.ReadTx) error {
		var err error
		profiles, err = tx.List(ctx, "models")
		if err != nil || len(profiles) == 0 {
			return err
		}
		connections, err = tx.List(ctx, "providers")
		return err
	})
	if err != nil {
		return err
	}
	providers := make(map[string]domain.Provider, len(connections))
	for _, record := range connections {
		var provider domain.Provider
		if json.Unmarshal(record.Data, &provider) == nil {
			providers[record.ID] = provider
		}
	}
	prepare(len(profiles))
	for _, record := range profiles {
		var profile domain.ModelProfile
		if err := json.Unmarshal(record.Data, &profile); err != nil {
			return err
		}
		provider, found := providers[profile.ProviderID]
		visit(describeProfile(profile, provider, found))
	}
	return nil
}

// PreviewProfile describes an unsaved draft using its recommendation binding.
// It never saves configuration, retrieves remote metadata or invokes a model.
func (b *Bridge) PreviewProfile(ctx context.Context, profile domain.ModelProfile) domain.ModelProfile {
	return b.DescribeProfile(ctx, profile)
}
