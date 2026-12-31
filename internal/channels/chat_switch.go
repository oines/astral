package channels

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/persistence"
)

// LinkChat moves one chat, never its history. A stale source must not silently
// remove that chat from another session chosen by a concurrent owner.
func (s *Service) LinkChat(ctx context.Context, sessionID, conversationID, previousSessionID string) (domain.Session, error) {
	if sessionID == "" || conversationID == "" {
		return domain.Session{}, domain.Invalid("session and conversation are required")
	}
	return s.transferChat(ctx, sessionID, conversationID, previousSessionID)
}

// SplitChat keeps the channel connected but gives it a new independent context.
func (s *Service) SplitChat(ctx context.Context, sessionID, conversationID string) (domain.Session, error) {
	if sessionID == "" || conversationID == "" {
		return domain.Session{}, domain.Invalid("session and conversation are required")
	}
	return s.transferChat(ctx, "", conversationID, sessionID)
}

func (s *Service) transferChat(ctx context.Context, to, conversation, from string) (domain.Session, error) {
	b, err := s.setBinding(ctx, conversation, to, bindingChange{from: &from})
	var result domain.Session
	if err == nil {
		err = s.Store.Get(ctx, "sessions", b.SessionID, &result)
	}
	return result, err
}

// SwitchChats changes the active session of the entire linked set atomically.
// A blank target creates a new session. Old deliveries keep their original IDs.
func (s *Service) SwitchChats(ctx context.Context, sessionID, targetID string) (domain.Session, error) {
	return s.switchChats(ctx, sessionID, targetID, nil)
}

type passiveOverflow struct {
	binding  domain.ConversationBinding
	sequence int64
	checked  map[string]int64
}

// Only a real passive group compaction overflow may retire the old history.
// All other failures (including quota and generic budget errors) keep their
// pause. The old inbox is cancelled on commit, so finish initialization under
// a bounded context independent of that worker.
func (s *Service) rotateOverflow(ctx context.Context, b domain.ConversationBinding, sequence int64) bool {
	var chat domain.Conversation
	if err := s.Store.Get(ctx, "conversations", b.ConversationID, &chat); err != nil || (chat.Kind != "group" && chat.Kind != "topic") {
		return false
	}
	if ctx.Err() != nil {
		return false
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	_, err := s.switchChats(finish, b.SessionID, "", &passiveOverflow{binding: b, sequence: sequence})
	if err != nil {
		slog.WarnContext(ctx, "Could not rotate after passive IM compaction overflow", "session_id", b.SessionID, "error", err)
	}
	return err == nil
}

// An unflushed direct mention, external event or subagent report must never
// be silently put aside by automatic rotation. Inspect only on overflow.
func (s *Service) checkPassiveQueue(ctx context.Context, id string) error {
	var cursor string
	for {
		page, err := s.Harness.CoreStore.Pending(ctx, id, core.PendingQuery{Kind: core.EntryInputQueued, InputKind: core.InputContext, Cursor: cursor, Limit: 64, MaxBytes: 8 << 20})
		if err != nil {
			return err
		}
		for _, row := range page.Records {
			input := row.Entry.Input
			if input == nil || strings.HasSuffix(input.ID, ":trigger") || len(input.Contexts) != 1 || input.Contexts[0].ContextKind != "im.observation" {
				return domain.Conflict("pending work needs the original session")
			}
		}
		if page.Next == "" {
			return nil
		}
		cursor = page.Next
	}
}

func (s *Service) switchChats(ctx context.Context, sessionID, targetID string, overflow *passiveOverflow) (domain.Session, error) {
	var source, target domain.Session
	if sessionID == "" || sessionID == targetID {
		return target, domain.Invalid("choose a different session")
	}
	if err := s.Store.Get(ctx, "sessions", sessionID, &source); err != nil {
		return target, err
	}
	if source.BindingID == "" || source.Archived || source.Deletion != nil || source.SubagentParentID != "" {
		return target, domain.Conflict("请选择已绑定聊天的活动会话。")
	}
	release, err := s.Harness.LockAgent(ctx, source.AgentID)
	if err != nil {
		return target, err
	}
	defer release()
	load := func(reader persistence.SessionAccessReader) error {
		target = domain.Session{}
		if err := reader.Get(ctx, "sessions", targetID, &target); err != nil {
			return err
		}
		return checkBindingSession(ctx, reader, source.AgentID, target, false)
	}
	stop := []string{sessionID}
	if targetID != "" {
		if err := load(s.Store); err != nil {
			return target, err
		}
		stop = append(stop, targetID)
	} else {
		var agent domain.Agent
		if err := s.Store.Get(ctx, "agents", source.AgentID, &agent); err != nil {
			return target, err
		}
		if _, err := s.Harness.FirstAvailableAgentModel(ctx, agent); err != nil {
			return target, err
		}
		target = domain.Session{Meta: domain.Meta{ID: domain.ID("session")}, AgentID: source.AgentID, Source: "im", ComputerID: agent.DefaultComputerID}
	}
	change := func() error {
		s.bindings.Lock()
		defer s.bindings.Unlock()
		s.gate.Lock()
		defer s.gate.Unlock()
		return s.Store.Update(ctx, func(tx *persistence.Tx) error {
			if err := tx.RequireActiveAgent(ctx, source.AgentID); err != nil {
				return err
			}
			var previous domain.Session
			if err := tx.Get(ctx, "sessions", sessionID, &previous); err != nil {
				return err
			}
			if previous.Deletion != nil || previous.Archived || previous.AgentID != source.AgentID || !slices.Equal(source.Chats(), previous.Chats()) {
				return domain.Conflict("聊天绑定已改变，请刷新后重试。")
			}
			if targetID != "" {
				if err := load(tx); err != nil {
					return err
				}
			}
			if previous.ChatThreadID == "" {
				previous.ChatThreadID = previous.ID
			}
			if targetID == "" {
				target.Title, target.TitleSource = previous.Title, previous.TitleSource
			}
			if targetID == "" || (target.ChatThreadID == previous.ChatThreadID && target.HistoryOnly) {
				// Switching back to a prior context preserves the sidebar entry.
				target.GroupID, target.Pinned = previous.GroupID, previous.Pinned
			}
			if target.ChatThreadID != "" && target.ChatThreadID != previous.ChatThreadID {
				target.HasSharedChatHistory = true
			}
			target.ChatThreadID, target.HistoryOnly = previous.ChatThreadID, false
			if previous.Private && !target.Private {
				target.Private = true
				if targetID != "" {
					if err := tx.SyncDescendantPrivacy(ctx, target); err != nil {
						return err
					}
				}
			}
			chats := slices.Clone(previous.Chats())
			for i, chat := range chats {
				var old domain.ConversationBinding
				if err := tx.Get(ctx, "bindings", chat.BindingID, &old); err != nil {
					return err
				}
				if !old.Enabled || old.SessionID != previous.ID || old.AgentID != previous.AgentID || old.ConversationID != chat.ConversationID {
					return domain.Conflict("聊天绑定已改变，请刷新后重试。")
				}
				var start int64
				var err error
				if overflow == nil {
					start, err = tx.ObservationHead(ctx, chat.ConversationID)
				} else {
					start, err = overflow.start(ctx, tx, old)
				}
				if err != nil {
					return err
				}
				if err := endBinding(ctx, tx, &old); err != nil {
					return err
				}
				fresh := domain.ConversationBinding{Meta: domain.Meta{ID: domain.ID("binding")}, AgentID: previous.AgentID, ConversationID: chat.ConversationID, SessionID: target.ID, Enabled: true, StartSequence: start}
				if err := tx.Save(ctx, "bindings", &fresh.Meta, &fresh); err != nil {
					return err
				}
				chats[i].BindingID = fresh.ID
			}
			target.SetChats(chats)
			previous.SetChats(nil)
			previous.Pinned, previous.GroupID, previous.HistoryOnly = false, "", true
			if previous.TitleSource == "conversation" {
				previous.TitleSource = domain.TitleManual
			}
			if err := tx.Save(ctx, "sessions", &previous.Meta, &previous); err != nil {
				return err
			}
			return tx.Save(ctx, "sessions", &target.Meta, &target)
		})
	}
	if overflow == nil {
		err = s.Harness.WithStoppedSessions(ctx, stop, change)
	} else {
		if !source.HasChatBinding(overflow.binding.ID) {
			return target, domain.Conflict("chat changed after passive maintenance")
		}
		err = s.Harness.WithIdleSession(ctx, sessionID, func(session *core.Session) error {
			if err := s.checkPassiveQueue(ctx, sessionID); err != nil {
				return err
			}
			if err := s.checkRotationHandoffs(ctx, source, session, overflow); err != nil {
				return err
			}
			return change()
		})
	}
	if err == nil {
		err = s.Harness.InitializeSession(ctx, target.ID)
	}
	return target, err
}

// A busy root can apply a direct observation before the model sees it. That
// input has left Core's queue, but the inbox cursor can already include it.
// Inspect just the unconfirmed gap for every chat while admission is locked.
func (s *Service) checkRotationHandoffs(ctx context.Context, source domain.Session, session *core.Session, overflow *passiveOverflow) error {
	inspector := harness.NewIMInspector(session, s.Harness.CoreStore)
	overflow.checked = make(map[string]int64, len(source.Chats()))
	for _, ref := range source.Chats() {
		var binding domain.ConversationBinding
		if err := s.Store.Get(ctx, "bindings", ref.BindingID, &binding); err != nil {
			return err
		}
		through, err := overflow.cutoff(ctx, s.Store, binding)
		if err != nil {
			return err
		}
		after, err := s.handoffPosition(ctx, binding)
		if err != nil {
			return err
		}
		for after < through {
			page, err := s.Store.Observations(ctx, ref.ConversationID, after, 100)
			if err != nil {
				return err
			}
			if len(page) == 0 {
				return domain.Conflict("cannot verify all delivered chat messages")
			}
			for _, item := range page {
				if item.Sequence > through {
					return domain.Conflict("chat cursor no longer matches the archive")
				}
				event := item.Observation
				if event.Trigger != "" && !event.Self {
					handled, err := inspector.Handled(ctx, event.ID+":trigger")
					if err != nil {
						return err
					}
					if !handled {
						return domain.Conflict("a direct IM request is awaiting a model response")
					}
				}
				after = item.Sequence
				if after == through {
					break
				}
			}
		}
		overflow.checked[ref.BindingID] = through
	}
	return nil
}

func (e *passiveOverflow) cutoff(ctx context.Context, reader persistence.SessionAccessReader, old domain.ConversationBinding) (int64, error) {
	var pos cursor
	if err := reader.Get(ctx, "inbox_cursors", old.ID, &pos); err != nil && !domain.IsMissing(err) {
		return 0, err
	}
	start := max(old.StartSequence, pos.Sequence)
	if e.binding.ID == old.ID {
		start = max(start, e.sequence)
	}
	return start, nil
}

// Carry forward each archive cursor on automatic rotation. Unread messages
// can already be waiting behind the triggering observation in any of the chats.
func (e *passiveOverflow) start(ctx context.Context, tx *persistence.Tx, old domain.ConversationBinding) (int64, error) {
	start, err := e.cutoff(ctx, tx, old)
	if err != nil {
		return 0, err
	}
	if checked, ok := e.checked[old.ID]; !ok || start != checked {
		return 0, domain.Conflict("the inbox advanced during automatic rotation")
	}
	if e.binding.ID == old.ID {
		var pause inboxPause
		if err := tx.Maintenance(ctx, inboxPauseKind, old.ID, &pause); err != nil {
			return 0, err
		}
		if pause.SessionID != old.SessionID || old.Revision != e.binding.Revision {
			return 0, domain.Conflict("chat changed after passive maintenance")
		}
		var profile domain.ModelProfile
		if err := tx.Get(ctx, "models", pause.Model.Selection.ID, &profile); err != nil {
			return 0, err
		}
		if profile.Revision != pause.Model.ModelRevision {
			return 0, domain.Conflict("model changed after passive maintenance")
		}
	}
	return start, nil
}
