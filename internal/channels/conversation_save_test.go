package channels

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func TestSaveConversationPublishesMetadataOnlyAfterSuccess(t *testing.T) {
	ctx := t.Context()
	store, err := persistence.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	s := Service{Store: store}
	agent := domain.Agent{Meta: domain.Meta{ID: "bot"}}
	connection := domain.Connection{Meta: domain.Meta{ID: "connection"}, AgentID: agent.ID}
	prior := domain.Conversation{Meta: domain.Meta{ID: "conversation"}, ConnectionID: connection.ID,
		Title: "Initial title", Kind: "group", ProactiveEnabled: true, ObservationContextDisabled: true}
	// Let the transaction save the chat, then fail when decoding Session data
	// to update bound titles. Both the write and its new metadata must roll back.
	invalid := struct {
		domain.Meta
		Title bool `json:"title"`
	}{Meta: domain.Meta{ID: "fixture-invalid-session"}}
	binding := domain.ConversationBinding{Meta: domain.Meta{ID: "binding"}, AgentID: agent.ID, ConversationID: prior.ID, SessionID: invalid.ID, Enabled: true}
	if err := store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.Save(ctx, "bindings", &binding.Meta, &binding); err != nil {
			return err
		}
		if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			return err
		}
		if err := tx.Save(ctx, "connections", &connection.Meta, &connection); err != nil {
			return err
		}
		if err := tx.Save(ctx, "conversations", &prior.Meta, &prior); err != nil {
			return err
		}
		return tx.Save(ctx, "sessions", &invalid.Meta, &invalid)
	}); err != nil {
		t.Fatal(err)
	}
	input := domain.Conversation{Meta: domain.Meta{ID: prior.ID}, ConnectionID: connection.ID, Title: "New title", Kind: "group"}
	original := input
	var invalidSession *json.UnmarshalTypeError
	if err := s.saveConversation(ctx, &input); !errors.As(err, &invalidSession) || input != original {
		t.Fatalf("failed save changed input or returned the wrong error: %+v, %v", input, err)
	}
	var durable domain.Conversation
	if err := store.Get(ctx, "conversations", prior.ID, &durable); err != nil || durable.Revision != prior.Revision || durable.Title != prior.Title {
		t.Fatalf("failed save changed the durable conversation: %+v, %v", durable, err)
	}
	if err := store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.Purge(ctx, "bindings", binding.ID, binding.Revision); err != nil {
			return err
		}
		return tx.Purge(ctx, "sessions", invalid.ID, invalid.Revision)
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.saveConversation(ctx, &input); err != nil || input.Revision != prior.Revision+1 || !input.ProactiveEnabled || !input.ObservationContextDisabled {
		t.Fatalf("committed save did not publish metadata: %+v, %v", input, err)
	}
	if err := s.saveConversation(ctx, &original); err != nil || original != input {
		t.Fatalf("unchanged read did not publish current metadata: %+v, %v", original, err)
	}
}
