package channels

import (
	"context"

	"github.com/oines/astral/internal/domain"
)

// The chat's own avatar is optional, including for p2p. Do not request
// contacts access or substitute the bot's or a group member's portrait.
func (f *feishu) chatAvatar(ctx context.Context, chat domain.Conversation) (Download, error) {
	if chat.ConnectionID != f.connection.ID {
		return Download{}, domain.Forbidden("Feishu chat belongs to a different account")
	}
	info, err := f.chatInfo(ctx, chat.ExternalID, chat.TopicID)
	if err != nil {
		return Download{}, err
	}
	if info.Avatar == "" || info.kind() != chat.Kind || chat.Kind == "" {
		return Download{}, domain.Missing("Avatar", chat.ID)
	}
	return downloadChatAvatar(ctx, f.client, info.Avatar, "byteimg.com", "feishucdn.com", "larksuitecdn.com", "feishu.cn", "larksuite.com")
}
