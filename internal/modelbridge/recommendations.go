package modelbridge

import (
	"context"
	"encoding/json"

	"github.com/oines/astral-core/models/integration"
	"github.com/oines/astral/internal/domain"
)

func rebaseProfileRecommendations(profile *domain.ModelProfile, provider domain.Provider) error {
	model, err := integration.RebaseModelConfig(sdkProvider(provider), sdkModel(*profile))
	if err != nil {
		return err
	}
	profile.Recommendations, profile.RecommendationTarget = model.Recommendations, model.RecommendationTarget
	profile.RecommendationSources = integration.RebaseSources(profile.RecommendationSources, profile.Recommendations)
	if len(profile.RecommendationSources) == 0 {
		profile.RecommendationSources = nil
	}
	return nil
}

func (b *Bridge) prepareRouteRecommendations(ctx context.Context, old, next domain.Provider) (map[integration.RecommendationTarget]Discovery, error) {
	records, err := b.Store.List(ctx, "models")
	if err != nil {
		return nil, err
	}
	profiles, err := profilesFor(records, next.ID)
	if err != nil {
		return nil, err
	}
	catalog := integration.Catalog{Public: b.ModelCatalog}
	prepared := map[integration.RecommendationTarget]Discovery{}
	for _, profile := range profiles {
		if !hasCatalogRecommendations(profile) {
			continue
		}
		previous, target, err := providerRecommendationTargets(profile, old, next)
		if err != nil {
			return nil, err
		}
		if previous == target {
			continue
		}
		if _, found := prepared[target]; found {
			continue
		}
		provider := sdkProvider(next)
		if target.Protocol != provider.Protocol {
			provider.ReasoningFormat, provider.ReasoningMapping = "", nil
		}
		provider.Protocol, provider.Dialect = target.Protocol, target.Dialect
		item, err := catalog.Recommend(ctx, provider, profile.ModelID)
		if err != nil {
			return nil, err
		}
		prepared[target] = item
	}
	return prepared, nil
}

func hasCatalogRecommendations(profile domain.ModelProfile) bool {
	return len(profile.Recommendations) > 0 && (profile.CatalogAt != nil || profile.CatalogSource != "" || len(profile.RecommendationSources) > 0)
}

func providerRecommendationTargets(profile domain.ModelProfile, old, next domain.Provider) (previous, target integration.RecommendationTarget, err error) {
	model := sdkModel(profile)
	previous, err = integration.RecommendationTargetFor(sdkProvider(old), model)
	if err != nil {
		return previous, target, err
	}
	target, err = integration.RecommendationTargetFor(sdkProvider(next), model)
	return previous, target, err
}

func rebaseProviderProfile(profile *domain.ModelProfile, old, next domain.Provider, public map[integration.RecommendationTarget]Discovery) (bool, error) {
	previous, target, err := providerRecommendationTargets(*profile, old, next)
	if err != nil || previous == target {
		return false, err
	}
	var item Discovery
	if public != nil && hasCatalogRecommendations(*profile) {
		var found bool
		item, found = public[target]
		if !found {
			return false, domain.Conflict("models changed while saving the provider; reload it before saving")
		}
	}
	before := profile.Recommendations
	if profile.RecommendationTarget == nil {
		profile.RecommendationTarget = &previous
	}
	if profile.RecommendationTarget.ModelID != target.ModelID {
		before = nil
	}
	if err := rebaseProfileRecommendations(profile, next); err != nil {
		return false, err
	}
	if item.RecommendationTarget != nil && *item.RecommendationTarget == target {
		restorePublicRecommendations(profile, before, item)
	}
	profile.Verification = nil
	return true, nil
}

func restorePublicRecommendations(profile *domain.ModelProfile, before map[string]json.RawMessage, item Discovery) {
	restored := map[string]json.RawMessage{}
	for field := range before {
		if _, kept := profile.Recommendations[field]; kept {
			continue
		}
		if value, available := item.Recommendations[field]; available {
			profile.Recommendations[field] = value
			restored[field] = value
		}
	}
	for field, source := range integration.RebaseSources(item.RecommendationSources, restored) {
		if profile.RecommendationSources == nil {
			profile.RecommendationSources = map[string]domain.RecommendationSource{}
		}
		profile.RecommendationSources[field] = source
	}
}
