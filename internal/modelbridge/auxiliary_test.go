package modelbridge

import (
	"context"
	"errors"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

type auxiliaryLog struct {
	calls []AuxiliaryUsage
	err   error
}

func (l *auxiliaryLog) Record(_ context.Context, u AuxiliaryUsage) error {
	l.calls = append(l.calls, u)
	return l.err
}

func TestAuxiliaryUsageSurvivesPartialFailureAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	log := &auxiliaryLog{err: errors.New("recorder unavailable")}
	b := Bridge{UsageRecorder: log}
	source := AuxiliaryCall{Purpose: PurposeTitle, SessionID: "session", AgentID: "bot"}
	cached := 9
	usage := core.Usage{Available: true, InputTokens: 20, OutputMissing: true, CachedInputTokens: &cached}
	var invoked time.Time
	model := core.ModelFunc{
		Specification: core.ModelSpec{ID: "profile~1~2"},
		Generate: func(ctx context.Context, _ core.Request, _ func(core.ModelEvent)) (core.Reply, error) {
			invoked = time.Now()
			cancel()
			return core.Reply{Usage: usage}, ctx.Err()
		},
	}
	selected := AuxiliaryModel{ResolvedModel: core.ResolvedModel{Model: model},
		identity: auxiliaryIdentity{profileID: "profile", modelID: "actual", providerID: "connection"}}
	before := time.Now()
	reply, err := b.CallAuxiliary(ctx, source, selected, core.Request{Messages: []core.Message{core.User("prompt")}})
	if !errors.Is(err, context.Canceled) || reply.Usage != usage || len(log.calls) != 1 {
		t.Fatalf("got error %v, usage %+v, records %+v", err, reply.Usage, log.calls)
	}
	got := log.calls[0]
	if got.StartedAt.Before(before) || got.StartedAt.After(invoked) || got.ProfileID != "profile" ||
		got.ModelID != "actual" || got.ProviderID != "connection" ||
		got.SessionID != source.SessionID || got.AgentID != source.AgentID || got.Purpose != source.Purpose || got.Usage != usage {
		t.Fatalf("unexpected record %+v", got)
	}
}

type rejectingValidator struct{ core.ModelFunc }

func (m rejectingValidator) ValidateRequest(context.Context, core.Request) error {
	return errors.New("request rejected before sending")
}

func TestAuxiliaryPreparationAndMissingUsage(t *testing.T) {
	log := &auxiliaryLog{err: errors.New("recorder unavailable")}
	b := Bridge{UsageRecorder: log}
	source := AuxiliaryCall{Purpose: PurposeGroupProbe, SessionID: "s", AgentID: "a"}
	model := rejectingValidator{core.ModelFunc{
		Specification: core.ModelSpec{ID: "probe~1~2"},
		Generate: func(context.Context, core.Request, func(core.ModelEvent)) (core.Reply, error) {
			return core.Reply{Message: core.Message{Role: core.RoleAssistant, Content: core.Text("invalid decision"), FinishReason: core.FinishStop}}, nil
		},
	}}
	selected := AuxiliaryModel{ResolvedModel: core.ResolvedModel{Model: model}}
	req := core.Request{Messages: []core.Message{core.User("question")}}
	if _, err := b.CallAuxiliary(t.Context(), source, selected, req); err == nil || len(log.calls) != 0 {
		t.Fatalf("local failure recorded or validation skipped: %v %+v", err, log.calls)
	}
	reply, err := b.StreamAuxiliary(t.Context(), source, selected, req)
	if err != nil || reply.Message.FinishReason != core.FinishStop || len(log.calls) != 1 || log.calls[0].Usage.Available {
		t.Fatalf("direct response with no usage: %v %+v", err, log.calls)
	}
}
