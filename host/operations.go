//go:build !daemon

package host

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
)

type Meta = schema.Meta
type Bot = schema.Bot
type Model = schema.Model
type Input = schema.Input
type Receipt = schema.Receipt

// Direct calls are trusted application operations. The embedding application
// authorizes its caller before invoking them. HTTP exposure is independent.
func (w *Workspace) CreateBot(ctx context.Context, b Bot) (Bot, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Bot{}, err
	}
	defer leave()
	err = w.runtime.Harness.CreateAgent(ctx, (*domain.Agent)(&b))
	return b, err
}

// UpdateBot requires an existing ID and matching positive revision.
func (w *Workspace) UpdateBot(ctx context.Context, b Bot) (Bot, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Bot{}, err
	}
	defer leave()
	err = w.runtime.Harness.UpdateAgent(ctx, (*domain.Agent)(&b))
	return b, err
}

func (w *Workspace) DeleteBot(ctx context.Context, id string, revision int64) error {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return err
	}
	defer leave()
	return w.runtime.Harness.DeleteAgent(ctx, id, revision)
}

// CreateSession returns the new session ID. The bot must have an available model.
func (w *Workspace) CreateSession(ctx context.Context, botID, title string) (string, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return "", err
	}
	defer leave()
	session, err := w.runtime.Harness.CreateSession(ctx, botID, title)
	return session.ID, err
}

// Submit deduplicates the same input ID and content within a session.
func (w *Workspace) Submit(ctx context.Context, sessionID string, input Input) (Receipt, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer leave()
	receipt, err := w.runtime.Harness.Submit(ctx, sessionID, harness.InputRequest(input))
	return Receipt(receipt), err
}

func (w *Workspace) Receipt(ctx context.Context, sessionID, inputID string) (Receipt, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return Receipt{}, err
	}
	defer leave()
	receipt, err := w.runtime.Harness.Receipt(ctx, sessionID, inputID)
	return Receipt(receipt), err
}

// ListModels lists configured profiles including disabled ones. It neither
// fetches remote catalogs nor exposes credentials.
func (w *Workspace) ListModels(ctx context.Context) ([]Model, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return nil, err
	}
	defer leave()
	return w.runtime.Harness.Models.WorkspaceModels(ctx)
}

// CallModel calls a workspace model profile without a Bot or Session. Supply
// profileID separately and leave request.ModelID and ModelRevision unset.
// Pass nil for emit to receive just the reply. Only usage counters are saved.
func (w *Workspace) CallModel(ctx context.Context, profileID string, request core.Request, emit func(core.ModelEvent)) (core.Reply, error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return core.Reply{}, err
	}
	defer leave()
	return w.runtime.Harness.Models.CallModel(ctx, profileID, request, emit)
}
