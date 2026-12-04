package modelbridge

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models"
	"github.com/oines/astral/internal/domain"
)

// AvailableModel exposes selection metadata without connection configuration,
// credentials or the Owner's raw recommendation and override documents.
type AvailableModel struct {
	ID                string                    `json:"id"`
	Name              string                    `json:"name"`
	ModelID           string                    `json:"model_id"`
	ProviderName      string                    `json:"provider_name"`
	ContextWindow     int                       `json:"context_window"`
	MaxInputTokens    int                       `json:"max_input_tokens,omitempty"`
	MaxOutputTokens   int                       `json:"max_output_tokens"`
	Images            string                    `json:"images"`
	DefaultReasoning  core.ReasoningOptions     `json:"default_reasoning"`
	ReasoningControls *models.ReasoningControls `json:"reasoning_controls"`
}

func (b *Bridge) AvailableProfiles(ctx context.Context) ([]AvailableModel, error) {
	var result []AvailableModel
	err := b.walkProfiles(ctx, func(count int) {
		result = make([]AvailableModel, 0, count)
	}, func(profile domain.ModelProfile, values domain.ModelValues) {
		if profile.Available == nil || !*profile.Available {
			return
		}
		result = append(result, AvailableModel{
			ID: profile.ID, Name: profile.Name, ModelID: profile.ModelID, ProviderName: profile.ProviderName,
			ContextWindow: values.ContextWindow, MaxInputTokens: values.MaxInputTokens, MaxOutputTokens: values.MaxOutputTokens,
			Images: values.Images, DefaultReasoning: values.Defaults.Reasoning, ReasoningControls: profile.ReasoningControls,
		})
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
