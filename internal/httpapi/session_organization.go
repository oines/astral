package httpapi

import (
	"net/http"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/httpcontract"
)

type ChatLinkInput struct {
	ConversationID    string `json:"conversation_id"`
	PreviousSessionID string `json:"previous_session_id,omitempty"`
}
type ChatSwitchInput struct {
	TargetID string `json:"target_id,omitempty"`
}

func (a *API) registerSessionGroups() {
	h := a.Config.Harness
	route[harness.GroupInput, domain.SessionGroup](a, "POST", "/session-groups", "saveSessionGroup", "Sessions", func(r *http.Request, in harness.GroupInput) (domain.SessionGroup, error) {
		return h.SaveSessionGroup(r.Context(), in)
	})
	route[httpcontract.Empty, httpcontract.OK](a, "DELETE", "/session-groups/{id}", "deleteSessionGroup", "Sessions", func(r *http.Request, _ httpcontract.Empty) (httpcontract.OK, error) {
		return httpcontract.OK{OK: true}, h.DeleteSessionGroup(r.Context(), r.PathValue("id"), revision(r))
	}, httpcontract.Parameter{Name: "revision", Type: "integer", Required: true})
}

func (a *API) registerSessionChats() {
	c := a.Config.Channels
	route[ChatLinkInput, domain.Session](a, "POST", "/sessions/{id}/chats", "linkSessionChat", "Channels", func(r *http.Request, in ChatLinkInput) (domain.Session, error) {
		return c.LinkChat(r.Context(), r.PathValue("id"), in.ConversationID, in.PreviousSessionID)
	})
	route[ChatSwitchInput, domain.Session](a, "POST", "/sessions/{id}/chats/switch", "switchSessionChats", "Channels", func(r *http.Request, in ChatSwitchInput) (domain.Session, error) {
		return c.SwitchChats(r.Context(), r.PathValue("id"), in.TargetID)
	})
	route[httpcontract.Empty, domain.Session](a, "POST", "/sessions/{id}/chats/{chat}/split", "splitSessionChat", "Channels", func(r *http.Request, _ httpcontract.Empty) (domain.Session, error) {
		return c.SplitChat(r.Context(), r.PathValue("id"), r.PathValue("chat"))
	})
}
