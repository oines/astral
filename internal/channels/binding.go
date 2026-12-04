package channels

import (
	"context"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func (s *Service) activeBinding(ctx context.Context, conversationID string) (domain.ConversationBinding, error) {
	return s.Store.ActiveConversationBinding(ctx, conversationID)
}

// Bind selects an existing unbound Session or creates one for this account's
// Agent. A manual binding starts at the current archive head, without replay.
func (s *Service) Bind(ctx context.Context, conversationID, sessionID string) (domain.ConversationBinding, error) {
	return s.changeBinding(ctx, conversationID, sessionID, nil, nil)
}

func (s *Service) changeBinding(ctx context.Context, conversationID, sessionID string, first *domain.Observation, reset *ResetStorageRequest) (domain.ConversationBinding, error) {
	var conversation domain.Conversation
	if err := s.Store.Get(ctx, "conversations", conversationID, &conversation); err != nil {
		return domain.ConversationBinding{}, err
	}
	var connection domain.Connection
	if err := s.Store.Get(ctx, "connections", conversation.ConnectionID, &connection); err != nil {
		return domain.ConversationBinding{}, err
	}
	release, err := s.Harness.LockAgent(ctx, connection.AgentID)
	if err != nil {
		return domain.ConversationBinding{}, err
	}
	defer release()
	s.bindings.Lock()
	old, err := s.activeBinding(ctx, conversationID)
	if err == nil && old.ID != "" && first != nil {
		_, err = s.archiveEvent(ctx, *first)
	}
	s.bindings.Unlock()
	if err != nil {
		return old, err
	}
	if reset != nil && (old.ID == "" || old.SessionID != reset.SessionID || old.Revision != reset.Revision) {
		return old, domain.Conflict("聊天绑定已改变，请刷新后重试。")
	}
	if old.ID != "" && (first != nil || sessionID == old.SessionID) {
		return old, nil
	}
	var agent domain.Agent
	if err = s.Store.Get(ctx, "agents", connection.AgentID, &agent); err != nil {
		return domain.ConversationBinding{}, err
	}
	var record domain.Session
	var stop []string
	if old.ID != "" {
		stop = append(stop, old.SessionID)
	}
	if sessionID != "" {
		if err = s.Store.Get(ctx, "sessions", sessionID, &record); err != nil {
			return domain.ConversationBinding{}, err
		}
		if err := checkBindingSession(ctx, s.Store, agent.ID, record); err != nil {
			return domain.ConversationBinding{}, err
		}
		stop = append(stop, sessionID)
	} else {
		// A received trigger needs a durable inbox even when the model is
		// temporarily unavailable. Session initialization follows the commit.
		if first == nil {
			if _, err := s.Harness.FirstAvailableAgentModel(ctx, agent); err != nil {
				return domain.ConversationBinding{}, err
			}
		}
		record = domain.Session{Meta: domain.Meta{ID: domain.ID("session")}, AgentID: agent.ID, Source: "im", ComputerID: agent.DefaultComputerID}
	}
	binding := domain.ConversationBinding{Meta: domain.Meta{ID: domain.ID("binding")}, ConversationID: conversation.ID, AgentID: agent.ID, SessionID: record.ID, Enabled: true}
	created := false
	err = s.Harness.WithStoppedSessions(ctx, stop, func() error {
		s.bindings.Lock()
		defer s.bindings.Unlock()
		s.gate.Lock()
		defer s.gate.Unlock()
		active, err := s.activeBinding(ctx, conversationID)
		if err != nil {
			return err
		}
		if active.ID != old.ID || active.Revision != old.Revision {
			if active.ID != "" && first != nil {
				binding = active
				_, err = s.archiveEvent(ctx, *first)
				return err
			}
			if reset == nil && active.ID != "" && active.SessionID == sessionID {
				binding = active
				return nil
			}
			if reset != nil {
				return domain.Conflict("聊天绑定已改变，请刷新后重试。")
			}
			return domain.Conflict("binding changed; reload before rebinding")
		}
		var current domain.Connection
		if err := s.Store.Get(ctx, "connections", connection.ID, &current); err != nil {
			return err
		}
		if first != nil && (!current.Enabled || current.AccessMode != "all") {
			return domain.Conflict("automatic chat access is no longer enabled")
		}
		err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
			if err := tx.RequireActiveAgent(ctx, agent.ID); err != nil {
				return err
			}
			if first != nil {
				// Both records commit together, so pruning and restart see the
				// trigger protected by this binding's first unread sequence.
				if _, err := archiveEventTx(ctx, tx, *first); err != nil {
					return err
				}
				sequence, err := tx.ObservationSequence(ctx, first.ID)
				if err != nil {
					return err
				}
				binding.StartSequence = sequence - 1
			} else {
				head, err := tx.ObservationHead(ctx, conversationID)
				if err != nil {
					return err
				}
				binding.StartSequence = head
			}
			if old.ID != "" {
				old.Enabled = false
				if err := tx.Save(ctx, "bindings", &old.Meta, &old); err != nil {
					return err
				}
				var previous domain.Session
				if err := tx.Get(ctx, "sessions", old.SessionID, &previous); err != nil {
					return err
				}
				clearSessionBinding(&previous)
				if reset != nil {
					record.Private = previous.Private
					previous.Archived = true
				}
				if err := tx.Save(ctx, "sessions", &previous.Meta, &previous); err != nil {
					return err
				}
			}
			if sessionID != "" {
				if err := tx.Get(ctx, "sessions", sessionID, &record); err != nil {
					return err
				}
				if err := checkBindingSession(ctx, tx, agent.ID, record); err != nil {
					return err
				}
			}
			record.ConversationID, record.BindingID, record.ChannelPlatform = conversationID, binding.ID, connection.Platform
			record.Title, record.TitleSource = conversation.Title, "conversation"
			if err := tx.Save(ctx, "sessions", &record.Meta, &record); err != nil {
				return err
			}
			return tx.Save(ctx, "bindings", &binding.Meta, &binding)
		})
		created = err == nil
		return err
	})
	if err == nil && created {
		err = s.Harness.InitializeSession(ctx, binding.SessionID)
	}
	return binding, err
}

func checkBindingSession(ctx context.Context, store persistence.SessionAccessReader, agentID string, session domain.Session) error {
	if session.AgentID != agentID {
		return domain.Forbidden("Session belongs to a different Agent")
	}
	if session.SubagentParentID != "" {
		return domain.Forbidden("Subagent Sessions cannot be bound to IM chats")
	}
	if session.BindingID != "" {
		return domain.Conflict("Session is already bound to another chat")
	}
	if session.Deletion != nil {
		return domain.Conflict("Session is being permanently deleted")
	}
	return persistence.CheckSessionRunnable(ctx, session, store)
}

func clearSessionBinding(session *domain.Session) {
	session.ConversationID, session.BindingID, session.ChannelPlatform = "", "", ""
	session.TitleSource = domain.TitleManual
}

func (s *Service) Unbind(ctx context.Context, id string, revision int64) error {
	var binding domain.ConversationBinding
	if err := s.Store.Get(ctx, "bindings", id, &binding); err != nil {
		return err
	}
	if binding.Revision != revision {
		return domain.Conflict("binding changed; reload before unbinding")
	}
	return s.Harness.WithStoppedSessions(ctx, []string{binding.SessionID}, func() error {
		s.bindings.Lock()
		defer s.bindings.Unlock()
		s.gate.Lock()
		defer s.gate.Unlock()
		current, _, connection, err := s.target(ctx, binding.AgentID, binding.SessionID, binding.ConversationID)
		if err != nil {
			return err
		}
		if current.ID != id || current.Revision != revision {
			return domain.Conflict("binding changed; reload before unbinding")
		}
		if connection.AccessMode == "all" {
			return domain.Conflict("switch this account to specified chats before removing a chat")
		}
		return s.Store.Update(ctx, func(tx *persistence.Tx) error {
			binding.Enabled = false
			if err := tx.Save(ctx, "bindings", &binding.Meta, &binding); err != nil {
				return err
			}
			var session domain.Session
			if err := tx.Get(ctx, "sessions", binding.SessionID, &session); err != nil {
				return err
			}
			if session.BindingID != binding.ID {
				return domain.Conflict("binding changed; reload before unbinding")
			}
			clearSessionBinding(&session)
			return tx.Save(ctx, "sessions", &session.Meta, &session)
		})
	})
}

func (s *Service) target(ctx context.Context, agentID, sessionID, conversationID string) (domain.ConversationBinding, domain.Conversation, domain.Connection, error) {
	var binding domain.ConversationBinding
	var conversation domain.Conversation
	var connection domain.Connection
	if conversationID == "" {
		var session domain.Session
		if err := s.Store.Get(ctx, "sessions", sessionID, &session); err != nil {
			return binding, conversation, connection, err
		}
		if session.AgentID != agentID {
			return binding, conversation, connection, domain.Forbidden("Session is outside the current Agent view")
		}
		conversationID = session.ConversationID
		if conversationID == "" {
			return binding, conversation, connection, domain.Invalid("this Session has no default chat")
		}
	}
	if err := s.Store.Get(ctx, "conversations", conversationID, &conversation); err != nil {
		return binding, conversation, connection, err
	}
	if err := s.Store.Get(ctx, "connections", conversation.ConnectionID, &connection); err != nil {
		return binding, conversation, connection, err
	}
	if connection.AgentID != agentID {
		return binding, conversation, connection, domain.Forbidden("account is outside the current Agent view")
	}
	var err error
	binding, err = s.activeBinding(ctx, conversationID)
	if err != nil {
		return binding, conversation, connection, err
	}
	if err := authorizeBindingPrivacy(ctx, s.Store, binding); err != nil {
		return binding, conversation, connection, err
	}
	if connection.AccessMode != "all" && !binding.Enabled {
		return binding, conversation, connection, domain.Forbidden("chat is not in the account's specified list")
	}
	if !connection.Enabled {
		return binding, conversation, connection, domain.Offline("the chat account is disabled")
	}
	return binding, conversation, connection, nil
}

func (s *Service) VisibleConnections(ctx context.Context, agentID string) ([]domain.Connection, error) {
	all, err := list[domain.Connection](ctx, s.Store, "connections")
	if err != nil {
		return nil, err
	}
	out := []domain.Connection{}
	for _, c := range all {
		if c.AgentID == agentID {
			c.CredentialID, c.Config = "", nil
			out = append(out, c)
		}
	}
	return out, nil
}

func (s *Service) VisibleConversations(ctx context.Context, agentID string) ([]domain.Conversation, error) {
	out := []domain.Conversation{}
	err := s.Store.View(ctx, func(tx *persistence.ReadTx) error {
		conversations, err := list[domain.Conversation](ctx, tx, "conversations")
		if err != nil {
			return err
		}
		connections, err := list[domain.Connection](ctx, tx, "connections")
		if err != nil {
			return err
		}
		bindings, err := list[domain.ConversationBinding](ctx, tx, "bindings")
		if err != nil {
			return err
		}
		access := make(map[string]string, len(connections))
		for _, connection := range connections {
			if connection.AgentID == agentID && connection.Enabled {
				access[connection.ID] = connection.AccessMode
			}
		}
		bound := make(map[string]domain.ConversationBinding, len(bindings))
		for _, binding := range bindings {
			if binding.Enabled && !bound[binding.ConversationID].Enabled {
				bound[binding.ConversationID] = binding
			}
		}
		for _, conversation := range conversations {
			mode, enabled := access[conversation.ConnectionID]
			binding := bound[conversation.ID]
			if enabled && (mode == "all" || binding.Enabled) && authorizeBindingPrivacy(ctx, tx, binding) == nil {
				out = append(out, conversation)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Service) AuthorizeConversation(ctx context.Context, agentID, conversationID string) error {
	_, _, _, err := s.target(ctx, agentID, "", conversationID)
	return err
}

func authorizeBindingPrivacy(ctx context.Context, reader persistence.SessionAccessReader, binding domain.ConversationBinding) error {
	if _, scoped := persistence.CurrentSessionScope(ctx); !scoped || !binding.Enabled {
		return nil
	}
	var session domain.Session
	if err := reader.Get(ctx, "sessions", binding.SessionID, &session); err != nil {
		return err
	}
	if err := persistence.CheckSessionAccess(ctx, session); err != nil {
		return domain.Missing("Conversation", binding.ConversationID)
	}
	return nil
}

// ResolveForAgent permits discovery without activating a Session. In specified
// mode only an existing authorized chat can be returned, even by a new alias.
func (s *Service) ResolveForAgent(ctx context.Context, agentID, connectionID, externalID, topicID string) (domain.Conversation, error) {
	var connection domain.Connection
	if err := s.Store.Get(ctx, "connections", connectionID, &connection); err != nil {
		return domain.Conversation{}, err
	}
	if connection.AgentID != agentID {
		return domain.Conversation{}, domain.Forbidden("account is outside the current Agent view")
	}
	if !connection.Enabled {
		return domain.Conversation{}, domain.Offline("the chat account is disabled")
	}
	adapter, err := s.adapter(ctx, connection)
	if err != nil {
		return domain.Conversation{}, err
	}
	conversation, err := adapter.ResolveConversation(ctx, externalID, topicID)
	if err != nil {
		return conversation, err
	}
	bound, err := s.activeBinding(ctx, conversation.ID)
	if err != nil {
		return domain.Conversation{}, err
	}
	if err := authorizeBindingPrivacy(ctx, s.Store, bound); err != nil {
		return domain.Conversation{}, err
	}
	if connection.AccessMode != "all" {
		if err := s.AuthorizeConversation(ctx, agentID, conversation.ID); err != nil {
			return domain.Conversation{}, err
		}
	}
	err = s.saveConversation(ctx, &conversation)
	return conversation, err
}
