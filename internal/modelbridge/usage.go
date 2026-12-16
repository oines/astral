package modelbridge

import (
	"context"
	"strings"
)

// UsageProfile identifies the original model without reading credentials.
type UsageProfile struct {
	ProfileID, ModelID, ProviderID string
}

func (b *Bridge) UsageProfile(ctx context.Context, ref string) UsageProfile {
	id, _, versioned := strings.Cut(ref, "~")
	result := UsageProfile{ProfileID: id}
	if !versioned {
		return result
	}
	p, _, err := b.snapshot(ctx, ref)
	if err != nil {
		return result
	}
	result.ModelID, result.ProviderID = p.ModelID, p.ProviderID
	return result
}
