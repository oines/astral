package channels

import (
	"context"
	"errors"
	"net/http"

	"github.com/oines/astral/internal/domain"
)

func (q *qqbot) chatAvatar(ctx context.Context, chat domain.Conversation) (Download, error) {
	// QQ group info has no group portrait. The author avatar in group events
	// belongs to an individual member, and a group OpenID is not a QQ number.
	kind, id, err := qqTarget(chat.ExternalID)
	if err != nil || kind != "private" || chat.Kind != kind || chat.TopicID != "" {
		return Download{}, domain.Missing("Avatar", chat.ID)
	}
	var user struct {
		Avatar string `json:"avatar"`
	}
	if err = q.call(ctx, http.MethodGet, "/v2/users/"+id+"/info", nil, &user); err != nil {
		var api *qqAPIError
		if errors.As(err, &api) && api.Code == 40184001 { // No current friend relationship.
			return Download{}, domain.Missing("Avatar", chat.ID)
		}
		return Download{}, err
	}
	if user.Avatar == "" {
		return Download{}, domain.Missing("Avatar", chat.ID)
	}
	return downloadChatAvatar(ctx, q.client, user.Avatar, "qlogo.cn")
}
