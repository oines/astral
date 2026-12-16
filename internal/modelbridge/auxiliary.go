package modelbridge

import (
	"context"
	"log/slog"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models/provider"
	"github.com/oines/astral/internal/domain"
)

type AuxiliaryPurpose string

const (
	PurposeTitle             AuxiliaryPurpose = "title"
	PurposeActivitySummary   AuxiliaryPurpose = "activity_summary"
	PurposeGroupProbe        AuxiliaryPurpose = "group_probe"
	PurposeModelRecovery     AuxiliaryPurpose = "model_recovery"
	PurposeModelVerification AuxiliaryPurpose = "model_verification"
)

// AuxiliaryCall identifies the owner of a direct model call. Verification
// belongs to the workspace and leaves both IDs empty.
type AuxiliaryCall struct {
	Purpose            AuxiliaryPurpose
	SessionID, AgentID string
}

type AuxiliaryUsage struct {
	StartedAt                      time.Time
	Purpose                        AuxiliaryPurpose
	SessionID, AgentID             string
	ProfileID, ModelID, ProviderID string
	Usage                          core.Usage
}

type UsageRecorder interface {
	Record(context.Context, AuxiliaryUsage) error
}

// AuxiliaryModel keeps the model and its attribution together. A profile can
// change while a call is in flight, and verification itself bumps its revision.
type AuxiliaryModel struct {
	core.ResolvedModel
	identity auxiliaryIdentity
}

type auxiliaryIdentity struct {
	profileID, modelID, providerID string
}

func identityOf(p *domain.ModelProfile) auxiliaryIdentity {
	return auxiliaryIdentity{profileID: p.ID, modelID: p.ModelID, providerID: p.ProviderID}
}

func (b *Bridge) ResolveAuxiliary(ctx context.Context, selection core.ModelSelection) (AuxiliaryModel, error) {
	var identity auxiliaryIdentity
	resolved, err := b.resolveSelection(ctx, selection, &identity)
	return AuxiliaryModel{ResolvedModel: resolved, identity: identity}, err
}

// CallAuxiliary prepares and validates a standalone request once.
func (b *Bridge) CallAuxiliary(ctx context.Context, call AuxiliaryCall, selected AuxiliaryModel, req core.Request) (core.Reply, error) {
	return b.auxiliary(ctx, call, selected.identity, func() (core.Reply, error) {
		return provider.Call(ctx, selected.Model, req, nil)
	})
}

// StreamAuxiliary preserves direct streaming for an already prepared probe
// or a capability check that exercises the adapter's native tool replay.
func (b *Bridge) StreamAuxiliary(ctx context.Context, call AuxiliaryCall, selected AuxiliaryModel, req core.Request) (core.Reply, error) {
	return b.auxiliary(ctx, call, selected.identity, func() (core.Reply, error) {
		return selected.Model.Stream(ctx, req, func(core.ModelEvent) {})
	})
}

// Record before the caller checks the shape or usefulness of the response.
// Core already stores its own attempts, so this stays off the shared adapter.
func (b *Bridge) auxiliary(ctx context.Context, call AuxiliaryCall, id auxiliaryIdentity, invoke func() (core.Reply, error)) (core.Reply, error) {
	started := time.Now()
	reply, err := invoke()
	answered := err == nil && reply.Message.Role == core.RoleAssistant && !reply.Message.IsError
	if b.UsageRecorder != nil && (reply.Usage.Available || answered) {
		usage := AuxiliaryUsage{
			StartedAt: started, Purpose: call.Purpose, SessionID: call.SessionID, AgentID: call.AgentID,
			ProfileID: id.profileID, ModelID: id.modelID, ProviderID: id.providerID, Usage: reply.Usage,
		}
		if recordErr := b.UsageRecorder.Record(ctx, usage); recordErr != nil {
			slog.WarnContext(ctx, "failed to record auxiliary model usage", "purpose", call.Purpose)
		}
	}
	return reply, err
}
