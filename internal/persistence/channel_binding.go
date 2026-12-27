package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/oines/astral/internal/domain"
)

func (s *Store) ActiveConversationBinding(ctx context.Context, conversationID string) (domain.ConversationBinding, error) {
	var binding domain.ConversationBinding
	var data []byte
	err := s.readDB.QueryRowContext(ctx, s.queries.conversationBinding, conversationID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, nil
	}
	if err != nil {
		return binding, err
	}
	err = json.Unmarshal(data, &binding)
	return binding, err
}
