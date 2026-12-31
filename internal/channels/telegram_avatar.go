package channels

import (
	"context"
	"strconv"

	"github.com/oines/astral/internal/domain"
)

// Telegram exposes the current photo on getChat for both private and group
// chats. A Topic shares its chat's photo, not the profile of a participant.
func (t *telegram) chatAvatar(ctx context.Context, chat domain.Conversation) (Download, error) {
	id, err := strconv.ParseInt(chat.ExternalID, 10, 64)
	if err != nil || id == 0 {
		return Download{}, domain.Invalid("invalid Telegram chat ID")
	}
	var result struct {
		ID    int64 `json:"id"`
		Photo struct {
			SmallFileID string `json:"small_file_id"`
		} `json:"photo"`
	}
	if err := t.call(ctx, "getChat", map[string]string{"chat_id": chat.ExternalID}, &result); err != nil {
		return Download{}, err
	}
	if result.ID != id {
		return Download{}, domain.Invalid("Telegram returned a different chat")
	}
	if result.Photo.SmallFileID == "" {
		return Download{}, domain.Missing("Avatar", chat.ID)
	}
	return t.Download(ctx, domain.Attachment{ExternalID: result.Photo.SmallFileID, Kind: "image", Name: "avatar"})
}
