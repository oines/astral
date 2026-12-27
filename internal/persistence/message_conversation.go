package persistence

import (
	"context"
	"encoding/json"

	"github.com/oines/astral/internal/domain"
)

// MessageConversation resolves a message's archived source within one account.
// externalChatID is required for chat-local IDs (Telegram) and may be empty for
// account-wide IDs (Feishu). Reactions and other notices never prove membership.
func (s *Store) MessageConversation(ctx context.Context, connectionID, externalChatID, messageID string) (domain.Conversation, error) {
	var result domain.Conversation
	if connectionID == "" || messageID == "" {
		return result, domain.Missing("message source", messageID)
	}
	found := false
	err := s.each(ctx, nil, s.queries.messageConversation, []any{connectionID, externalChatID, externalChatID, connectionID, messageID}, func(row scanner) error {
		if found {
			return domain.Conflict("message has ambiguous archived chat membership")
		}
		var raw []byte
		if err := row.Scan(&raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &result); err != nil {
			return err
		}
		found = true
		return nil
	})
	if err != nil {
		return domain.Conversation{}, err
	}
	if !found {
		return result, domain.Missing("message source", messageID)
	}
	return result, nil
}
