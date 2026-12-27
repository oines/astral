package harness

import (
	"context"
	"encoding/json"
	"errors"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/schedule"
)

// LockAgent keeps creation, including Core Fork creation, on one side of the
// durable deletion boundary. Callers must release it before deleting a Bot.
func (s *Service) LockAgent(ctx context.Context, id string) (func(), error) {
	s.agentMu.RLock()
	if err := s.agentAvailable(ctx, id); err != nil {
		s.agentMu.RUnlock()
		return nil, err
	}
	return s.agentMu.RUnlock, nil
}

func (s *Service) agentAvailable(ctx context.Context, id string) error {
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", id, &agent); err != nil {
		return err
	}
	if agent.Deletion {
		return domain.Missing("Bot", id)
	}
	return nil
}

func availableAgent(ctx context.Context, tx *persistence.Tx, id string) error {
	var agent domain.Agent
	if err := tx.Get(ctx, "agents", id, &agent); err != nil {
		return err
	}
	if agent.Deletion {
		return domain.Missing("Bot", id)
	}
	return nil
}

type agentIMCleanup interface {
	CheckAgentDeletion(context.Context, string) error
	DeleteAgentData(context.Context, string) error
}

// DeleteAgent records one irreversible intent before removing any owned data.
// A retry ignores the old confirmation revision only after that intent exists.
func (s *Service) DeleteAgent(ctx context.Context, id string, revision int64) error {
	release, err := s.agentDeleteLocks.Lock(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if _, ok := s.CoreStore.(core.SessionDeleter); !ok {
		return domain.Conflict("this history store does not support permanent Bot deletion")
	}
	s.agentMu.Lock()
	err = s.checkAgentDeletion(ctx, id, revision)
	if err == nil {
		err = s.sealAgentSessionsForDeletion(ctx, id, revision)
	}
	s.agentMu.Unlock()
	if err != nil {
		return err
	}
	var agent domain.Agent
	if err = s.Store.Get(ctx, "agents", id, &agent); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	// Deletion intent seals existing Sessions against further registration.
	// Use the durable Bot owner even when a retry already removed a Session.
	if err := s.cleanupTemporaryComputers(ctx, func(c domain.Computer) bool { return c.OwnerAgentID == id }); err != nil {
		return err
	}
	// A restart without Channels has no IM workers to join. PurgeAgentData
	// still erases the account records for a previously committed deletion.
	if im, ok := s.IM.(agentIMCleanup); ok {
		if err = im.DeleteAgentData(ctx, id); err != nil {
			return err
		}
	}
	items, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return err
	}
	for _, item := range items {
		var session domain.Session
		if err = json.Unmarshal(item.Data, &session); err != nil {
			return err
		}
		if session.AgentID == id {
			if err = s.deleteSession(ctx, session.ID, session.Revision, true, ""); err != nil {
				return err
			}
		}
	}
	if err = s.Recall.DeleteAgent(ctx, id); err != nil {
		return err
	}
	err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var current domain.Agent
		if err := tx.Get(ctx, "agents", id, &current); err != nil {
			return err
		}
		if !current.Deletion {
			return domain.Conflict("Bot deletion intent is missing")
		}
		if err := tx.PurgeAgentData(ctx, id); err != nil {
			return err
		}
		if err := schedule.PurgeAgent(ctx, tx, id); err != nil {
			return err
		}
		if err := tx.Purge(ctx, "agents", id, current.Revision); err != nil {
			return err
		}
		var setup Onboarding
		if err := tx.Get(ctx, "onboarding", "owner", &setup); err != nil && !domain.IsMissing(err) {
			return err
		}
		if setup.AgentID == id && !setup.Completed {
			setup.Completed = true
			return tx.Save(ctx, "onboarding", &setup.Meta, &setup)
		}
		return nil
	})
	if err == nil && s.StorageChanged != nil {
		s.StorageChanged()
	}
	return err
}

func (s *Service) sealAgentSessionsForDeletion(ctx context.Context, id string, revision int64) error {
	items, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return err
	}
	var ids []string
	for _, item := range items {
		var session domain.Session
		if err := json.Unmarshal(item.Data, &session); err != nil {
			return err
		}
		if session.AgentID == id && session.Deletion == nil {
			ids = append(ids, session.ID)
		}
	}
	unlock, err := s.lockArchiveAdmissions(ctx, ids)
	if err != nil {
		return err
	}
	defer unlock()
	// Host and Core may share the last connection in a bounded pool.
	// Admissions are sealed, so resolve rollout ownership before the Host transaction.
	rollouts := make(map[string]string, len(ids))
	for _, sessionID := range ids {
		state, err := s.CoreStore.LoadState(ctx, sessionID)
		if err != nil && !errors.Is(err, core.ErrNotFound) {
			return err
		}
		rollouts[sessionID] = state.RolloutID
	}
	return s.beginAgentDeletion(ctx, id, revision, rollouts)
}

func (s *Service) checkAgentDeletion(ctx context.Context, id string, revision int64) error {
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", id, &agent); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	if agent.Deletion {
		return nil
	}
	if agent.Revision != revision {
		return domain.Conflict("Bot 已发生变化，请刷新后重试。")
	}
	if err := s.checkPrivateAgentRollouts(ctx, id); err != nil {
		return err
	}
	if im, ok := s.IM.(agentIMCleanup); ok {
		return im.CheckAgentDeletion(ctx, id)
	}
	// Legacy IM caches may belong to an account that has since been removed.
	// Require the Channels preflight before committing a new deletion intent.
	connections, err := s.Store.Retained(ctx, "connections")
	if err != nil {
		return err
	}
	for _, item := range connections {
		var connection domain.Connection
		if err = json.Unmarshal(item.Data, &connection); err != nil {
			return err
		}
		if connection.AgentID == id {
			return domain.Conflict("Enable Channels before deleting a Bot with IM account history.")
		}
	}
	return nil
}

// Ordinary shared-history Sessions still cannot be deleted independently.
// Delegated branches are different: the Host knows their complete ownership
// tree and deletes it recursively, including descendants in other Rollouts.
// Check that ownership before recording an irreversible Bot deletion intent.
func (s *Service) checkPrivateAgentRollouts(ctx context.Context, id string) error {
	items, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return err
	}
	sessions := make([]domain.Session, 0, len(items))
	byID := make(map[string]domain.Session, len(items))
	for _, item := range items {
		var session domain.Session
		if err := json.Unmarshal(item.Data, &session); err != nil {
			return err
		}
		sessions = append(sessions, session)
		byID[session.ID] = session
	}
	// ParentSessionID only records a user Fork's historical origin. Only the
	// explicit SubagentParentID relationship grants recursive deletion ownership.
	roots := map[string]string{}
	rootFor := func(session domain.Session) (string, error) {
		path := []string{}
		seen := map[string]bool{}
		root := ""
		for {
			if session.AgentID != id || seen[session.ID] {
				return "", domain.Conflict("子代理归属关系无效，暂时不能永久删除此 Bot。")
			}
			if known := roots[session.ID]; known != "" {
				root = known
				break
			}
			path = append(path, session.ID)
			seen[session.ID] = true
			if session.SubagentParentID == "" {
				root = session.ID
				break
			}
			parent, ok := byID[session.SubagentParentID]
			if !ok {
				return "", domain.Conflict("子代理的父会话不可用，暂时不能永久删除此 Bot。")
			}
			session = parent
		}
		for _, member := range path {
			roots[member] = root
		}
		return root, nil
	}
	rollouts := map[string]string{}
	for _, session := range sessions {
		if session.AgentID != id {
			continue
		}
		root, err := rootFor(session)
		if err != nil {
			return err
		}
		if session.SubagentParentID != "" {
			if _, ok := s.CoreStore.(core.BranchDeleter); !ok {
				return domain.Conflict("this history store does not support recursive subagent deletion")
			}
		}
		state, err := s.CoreStore.LoadState(ctx, session.ID)
		if errors.Is(err, core.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if owner, shared := rollouts[state.RolloutID]; shared && owner != root {
			return domain.Conflict("此 Bot 的会话与其他会话共享历史，暂时不能永久删除。")
		}
		rollouts[state.RolloutID] = root
	}
	if len(rollouts) == 0 {
		return nil
	}
	for _, session := range sessions {
		if session.AgentID == id {
			continue
		}
		state, err := s.CoreStore.LoadState(ctx, session.ID)
		if errors.Is(err, core.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if _, shared := rollouts[state.RolloutID]; shared {
			return domain.Conflict("此 Bot 的会话与其他会话共享历史，暂时不能永久删除。")
		}
	}
	return nil
}

func (s *Service) beginAgentDeletion(ctx context.Context, id string, revision int64, rollouts map[string]string) error {
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var agent domain.Agent
		if err := tx.Get(ctx, "agents", id, &agent); domain.IsMissing(err) {
			return nil
		} else if err != nil {
			return err
		}
		if agent.Deletion {
			return nil
		}
		if agent.Revision != revision {
			return domain.Conflict("Bot 已发生变化，请刷新后重试。")
		}
		agent.Deletion = true
		if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			return err
		}
		items, err := tx.List(ctx, "sessions")
		if err != nil {
			return err
		}
		for _, item := range items {
			var session domain.Session
			if err = json.Unmarshal(item.Data, &session); err != nil {
				return err
			}
			if session.AgentID != id || session.Deletion != nil {
				continue
			}
			rollout, ok := rollouts[session.ID]
			if !ok {
				return domain.Conflict("Bot sessions changed during deletion")
			}
			session.Deletion = &domain.SessionDeletion{RolloutID: rollout}
			if err = tx.Save(ctx, "sessions", &session.Meta, &session); err != nil {
				return err
			}
		}
		for _, kind := range []string{"connections", "bindings"} {
			items, err = tx.List(ctx, kind)
			if err != nil {
				return err
			}
			for _, item := range items {
				if kind == "connections" {
					var connection domain.Connection
					if err = json.Unmarshal(item.Data, &connection); err != nil {
						return err
					}
					if connection.AgentID == id && connection.Enabled {
						connection.Enabled = false
						if err = tx.Save(ctx, kind, &connection.Meta, &connection); err != nil {
							return err
						}
					}
				} else {
					var binding domain.ConversationBinding
					if err = json.Unmarshal(item.Data, &binding); err != nil {
						return err
					}
					if binding.AgentID == id && binding.Enabled {
						binding.Enabled = false
						if err = tx.Save(ctx, kind, &binding.Meta, &binding); err != nil {
							return err
						}
					}
				}
			}
		}
		return nil
	})
}
