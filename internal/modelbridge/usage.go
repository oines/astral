package modelbridge

import (
	"context"
	"math"
	"strings"

	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
)

// UsageProfile identifies the original model and, only when still comparable,
// its current published or configured token prices. No credentials are read.
type UsageProfile struct {
	ProfileID, ModelID, ProviderID string
	InputPrice, OutputPrice        *float64
}

func (b *Bridge) UsageProfile(ctx context.Context, ref string) UsageProfile {
	id, _, versioned := strings.Cut(ref, "~")
	result := UsageProfile{ProfileID: id}
	if !versioned {
		return result
	}
	p, provider, err := b.snapshot(ctx, ref)
	if err != nil {
		return result
	}
	result.ModelID, result.ProviderID = p.ModelID, p.ProviderID
	preset := integration.FindPreset(provider.PresetID)
	if preset == nil || preset.Category != "api" {
		return result
	}
	var current domain.ModelProfile
	var connection domain.Provider
	if b.Store.Get(ctx, "models", id, &current) != nil || current.ModelID != p.ModelID || current.ProviderID != p.ProviderID ||
		b.Store.Get(ctx, "providers", p.ProviderID, &connection) != nil || connection.PresetID != provider.PresetID || connection.BaseURL != provider.BaseURL {
		return result
	}
	values, _, err := current.Effective()
	if err == nil && values.InputPrice != nil && values.OutputPrice != nil && *values.InputPrice >= 0 && *values.OutputPrice >= 0 {
		result.InputPrice, result.OutputPrice = values.InputPrice, values.OutputPrice
	}
	return result
}

func (p UsageProfile) Estimate(input, output int64) *float64 {
	if p.InputPrice == nil || p.OutputPrice == nil {
		return nil
	}
	inputRate, outputRate := *p.InputPrice, *p.OutputPrice
	cost := float64(input)/1e6*inputRate + float64(output)/1e6*outputRate
	if math.IsInf(cost, 0) || math.IsNaN(cost) {
		return nil
	}
	return &cost
}
