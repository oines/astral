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
	err := s.readDB.QueryRowContext(ctx, `SELECT data FROM documents WHERE kind='bindings'
		AND COALESCE(json_extract(data,'$.conversation_id'),'') = ?
		AND json_extract(data,'$.enabled') = 1 ORDER BY id LIMIT 1`, conversationID).Scan(&data)
	if errors.Is(err, sql.ErrNoRows) {
		return binding, nil
	}
	if err != nil {
		return binding, err
	}
	err = json.Unmarshal(data, &binding)
	return binding, err
}
