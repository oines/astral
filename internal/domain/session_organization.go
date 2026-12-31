package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// SessionGroup belongs to a Bot. It changes instructions, never visibility.
type SessionGroup struct {
	Meta
	AgentID      string `json:"agent_id"`
	Name         string `json:"name"`
	Instructions string `json:"instructions,omitempty"`
}

// ChatRef is the routing identity. Names and access rules live on the
// conversation and its account. Multi-chat sessions carry the full list.
type ChatRef struct {
	BindingID      string `json:"binding_id"`
	ConversationID string `json:"conversation_id"`
	Platform       string `json:"platform"`
}

func (s Session) Chats() []ChatRef {
	if len(s.ChatBindings) != 0 {
		return s.ChatBindings
	}
	if s.BindingID == "" {
		return nil
	}
	return []ChatRef{{BindingID: s.BindingID, ConversationID: s.ConversationID, Platform: s.ChannelPlatform}}
}

func (s Session) HasChatBinding(id string) bool {
	if id == "" {
		return false
	}
	if id == s.BindingID {
		return true
	}
	for _, c := range s.ChatBindings {
		if c.BindingID == id {
			return true
		}
	}
	return false
}

func (s Session) ChatFor(conversationID string) (ChatRef, bool) {
	if s.BindingID != "" && s.ConversationID == conversationID {
		return ChatRef{BindingID: s.BindingID, ConversationID: s.ConversationID, Platform: s.ChannelPlatform}, true
	}
	for _, c := range s.ChatBindings {
		if c.ConversationID == conversationID {
			return c, true
		}
	}
	return ChatRef{}, false
}

// SetChats preserves the indexed binding fields for existing directory and
// access checks. The first member is not an implicit recipient in a group.
func (s *Session) SetChats(chats []ChatRef) {
	s.ChatBindings = nil
	s.BindingID, s.ConversationID, s.ChannelPlatform = "", "", ""
	if len(chats) == 0 {
		return
	}
	s.BindingID, s.ConversationID, s.ChannelPlatform = chats[0].BindingID, chats[0].ConversationID, chats[0].Platform
	if len(chats) > 1 {
		s.HasSharedChatHistory = true
		s.ChatBindings = append([]ChatRef(nil), chats...)
	}
}

const messageToolPrefix = "send_message_to_"

// Tool names are stable across title changes and do not expose user-supplied text.
func MessageToolName(conversationID string) string {
	key := sha256.Sum256([]byte(conversationID))
	return messageToolPrefix + hex.EncodeToString(key[:8])
}

func IsMessageTool(name string) bool {
	return name == "send_message" || strings.HasPrefix(name, messageToolPrefix)
}
