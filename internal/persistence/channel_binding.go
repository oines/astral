package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/oines/astral/internal/domain"
)

func (s *Store) ActiveConversationBinding(ctx context.Context, conversationID string) (domain.ConversationBinding, error) {
	return s.activeConversationBinding(ctx, nil, conversationID)
}

func (tx *Tx) ActiveConversationBinding(ctx context.Context, conversationID string) (domain.ConversationBinding, error) {
	return tx.store.activeConversationBinding(ctx, tx.tx, conversationID)
}

func (s *Store) activeConversationBinding(ctx context.Context, tx *sql.Tx, conversationID string) (domain.ConversationBinding, error) {
	var binding domain.ConversationBinding
	var data []byte
	err := s.scan(ctx, tx, s.queries.conversationBinding, []any{conversationID}, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, nil
	}
	if err != nil {
		return binding, err
	}
	err = json.Unmarshal(data, &binding)
	return binding, err
}

// Closing a binding preserves it for old sends and history. Pollers and chat
// catalogs only need current routes, even after many session switches.
func (s *Store) ActiveConversationBindings(ctx context.Context) ([]domain.ConversationBinding, error) {
	return s.activeConversationBindings(ctx, nil)
}

func (r *ReadTx) ActiveConversationBindings(ctx context.Context) ([]domain.ConversationBinding, error) {
	return r.store.activeConversationBindings(ctx, r.tx)
}

func (s *Store) activeConversationBindings(ctx context.Context, tx *sql.Tx) ([]domain.ConversationBinding, error) {
	query := `SELECT data FROM documents WHERE kind='bindings' AND json_extract(data,'$.enabled')=1 ORDER BY id`
	if s.postgres != nil {
		query = `SELECT data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='bindings' AND astral_host.fields(data)->>'enabled'='true' ORDER BY id`
	}
	var rows []domain.ConversationBinding
	err := s.each(ctx, tx, query, nil, func(row scanner) error {
		var raw []byte
		if err := row.Scan(&raw); err != nil {
			return err
		}
		var binding domain.ConversationBinding
		if err := json.Unmarshal(raw, &binding); err != nil {
			return err
		}
		rows = append(rows, binding)
		return nil
	})
	return rows, err
}
