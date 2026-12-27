package modelbridge

import (
	"context"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

// AvailableModel exposes selection metadata without connection configuration,
// credentials or the Owner's raw recommendation and override documents.
type AvailableModel schema.ModelInfo

func (b *Bridge) AvailableProfiles(ctx context.Context) ([]AvailableModel, error) {
	var result []AvailableModel
	err := b.walkProfiles(ctx, func(count int) {
		result = make([]AvailableModel, 0, count)
	}, func(profile domain.ModelProfile, values domain.ModelValues) {
		if profile.Available == nil || !*profile.Available {
			return
		}
		result = append(result, AvailableModel(modelInfo(profile, values)))
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func modelInfo(profile domain.ModelProfile, values domain.ModelValues) schema.ModelInfo {
	return schema.ModelInfo{
		ID: profile.ID, Name: profile.Name, ModelID: profile.ModelID, ProviderName: profile.ProviderName,
		ContextWindow: values.ContextWindow, MaxInputTokens: values.MaxInputTokens, MaxOutputTokens: values.MaxOutputTokens,
		Images: values.Images, DefaultReasoning: values.Defaults.Reasoning, ReasoningControls: profile.ReasoningControls,
	}
}

func (b *Bridge) WorkspaceModels(ctx context.Context) ([]schema.Model, error) {
	var result []schema.Model
	err := b.walkProfiles(ctx, func(count int) { result = make([]schema.Model, 0, count) }, func(profile domain.ModelProfile, values domain.ModelValues) {
		result = append(result, schema.Model{ModelInfo: modelInfo(profile, values), ProviderID: profile.ProviderID, Available: profile.Available != nil && *profile.Available, UnavailableReason: profile.UnavailableReason})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
