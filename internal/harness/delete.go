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

// DeleteSession records an irreversible intent before touching Core or recall.
// Every cleanup phase is idempotent, so a retry or server restart can complete
// an interrupted deletion without ever reopening the execution runtime.
func (s *Service) DeleteSession(ctx context.Context, id string, revision int64) error {
	if err := s.deleteSession(ctx, id, revision, false, ""); err != nil {
		return err
	}
	return s.CleanupSessionTemporaryComputers(ctx, id)
}

func (s *Service) deleteSession(ctx context.Context, id string, revision int64, deletingAgent bool, parentID string) error {
	treeID, err := s.sessionTreeID(ctx, id)
	if domain.IsMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	finishDeletion, err := s.deleteLocks.Lock(ctx, treeID)
	if err != nil {
		return err
	}
	defer finishDeletion()
	lease, err := s.acquireSessionTree(ctx, treeID)
	if err != nil {
		return err
	}
	defer lease.release()
	var target domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &target); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	if parentID != "" {
		if _, err := s.ownedSubagentRecord(ctx, parentID, id, true); err != nil {
			if domain.IsMissing(err) {
				return nil
			}
			return err
		}
	}
	if target.Deletion != nil && target.Deletion.TreeRootID != "" {
		return s.deleteSubagentTree(ctx, target.Deletion.TreeRootID, 0, deletingAgent, lease.release)
	}
	items, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return err
	}
	hasChildren := target.SubagentParentID != ""
	for _, item := range items {
		var record domain.Session
		if err = json.Unmarshal(item.Data, &record); err != nil {
			return err
		}
		if record.SubagentParentID == id {
			hasChildren = true
			break
		}
	}
	if hasChildren {
		return s.deleteSubagentTree(ctx, id, revision, deletingAgent, lease.release)
	}
	return s.deleteOneSession(ctx, id, revision, deletingAgent, lease.release)
}

func (s *Service) deleteOneSession(ctx context.Context, id string, revision int64, deletingAgent bool, releaseTree func()) error {
	deleter, ok := s.CoreStore.(core.SessionDeleter)
	if !ok {
		return domain.Conflict("this history store does not support permanent Session deletion")
	}
	var record domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
		if domain.IsMissing(err) {
			return nil
		}
		return err
	}
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", record.AgentID, &agent); err != nil && !domain.IsMissing(err) {
		return err
	}
	deletingAgent = deletingAgent || agent.Deletion
	if record.Deletion == nil {
		state, err := s.CoreStore.LoadState(ctx, id)
		if err != nil && !errors.Is(err, core.ErrNotFound) {
			return err
		}
		unlock, err := s.lockRuntimeAdmissions(ctx, []string{id}, false, func(r *runtime) { r.cancelPassiveLocked(nil) })
		if err != nil {
			return err
		}
		err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
			if err := tx.Get(ctx, "sessions", id, &record); err != nil {
				return err
			}
			if !deletingAgent && record.Revision != revision {
				return domain.Conflict("会话已发生变化，请刷新后重试。")
			}
			if !deletingAgent && !record.Archived {
				return domain.Conflict("请先归档会话，再永久删除。")
			}
			if !deletingAgent && record.BindingID != "" {
				return domain.Conflict("此会话仍绑定平台聊天，请先在 Bot 设置中更换会话。")
			}
			record.Deletion = &domain.SessionDeletion{RolloutID: state.RolloutID}
			return tx.Save(ctx, "sessions", &record.Meta, &record)
		})
		unlock()
		if err != nil {
			return err
		}
	}
	releaseTree()
	if err := s.closeDeletedRuntime(ctx, id); err != nil {
		return err
	}
	if err := deleter.DeleteSession(ctx, id); err != nil {
		if errors.Is(err, core.ErrConflict) && !deletingAgent {
			// Shared Rollout rejection is atomic: restore the unchanged record.
			s.removeDeletedRuntime(id)
			if saveErr := s.Store.Update(ctx, func(tx *persistence.Tx) error {
				if err := tx.Get(ctx, "sessions", id, &record); err != nil {
					return err
				}
				record.Deletion = nil
				return tx.Save(ctx, "sessions", &record.Meta, &record)
			}); saveErr != nil {
				return saveErr
			}
			return domain.Conflict("此会话与其他会话共享历史，不能单独永久删除。")
		}
		return err
	}
	if err := s.Recall.DeleteSession(ctx, id, record.Deletion.RolloutID); err != nil {
		return err
	}
	if err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var current domain.Session
		if err := tx.Get(ctx, "sessions", id, &current); err != nil {
			return err
		}
		if current.Deletion == nil {
			return domain.Conflict("Session deletion intent is missing")
		}
		if err := tx.PurgeSessionDeliveries(ctx, id); err != nil {
			return err
		}
		if err := tx.PurgeSubagentActivities(ctx, id); err != nil {
			return err
		}
		if err := purgeSessionProcessOutputs(ctx, tx, id); err != nil {
			return err
		}
		if err := schedule.PurgeSession(ctx, tx, id); err != nil {
			return err
		}
		if err := tx.DeleteMaintenance(ctx, subagentModelChangeKind, id); err != nil {
			return err
		}
		if err := tx.DeleteMaintenance(ctx, modelFallbackKind, id); err != nil {
			return err
		}
		if err := tx.DeleteMaintenance(ctx, imReplyWatchKind, id); err != nil {
			return err
		}
		return tx.Purge(ctx, "sessions", id, current.Revision)
	}); err != nil {
		return err
	}
	s.removeDeletedRuntime(id)
	if s.Schedules != nil {
		s.Schedules.NotifyChanged()
	}
	s.notify(id)
	if s.StorageChanged != nil {
		s.StorageChanged()
	}
	return nil
}

func (s *Service) closeDeletedRuntime(ctx context.Context, id string) error {
	// The durable deletion intent has already committed. Drop volatile event
	// delivery ownership before joining callbacks; stale workers must not
	// recreate maintenance rows after permanent delivery cleanup.
	if s.WakeEndpoints != nil {
		s.WakeEndpoints.ForgetSession(id)
	}
	if err := s.cancelModelFallback(ctx, id); err != nil {
		return err
	}
	r := s.acquireCachedRuntime(id)
	if r == nil {
		return nil
	}
	defer r.releaseRuntime()
	select {
	case <-r.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	r.retire()
	r.mu.Lock()
	titleCancel, titleDone := r.titleCancel, r.titleDone
	r.mu.Unlock()
	if titleCancel != nil {
		titleCancel()
		select {
		case <-titleDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	// A running tool can need r.mu while observing cancellation. The durable
	// intent already blocks new admissions, so never hold it while joining Core.
	if err := r.closeCore(ctx); err != nil {
		return err
	}
	if r.tools != nil {
		return r.tools.Close(ctx)
	}
	return nil
}

func (s *Service) removeDeletedRuntime(id string) {
	if s.Hub != nil {
		s.Hub.ForgetSessionGrants(id)
	}
	if s.WakeEndpoints != nil {
		s.WakeEndpoints.ForgetSession(id)
	}
	s.removeRuntime(id)
}

func (s *Service) removeRuntime(id string) {
	s.mu.Lock()
	delete(s.runtimes, id)
	s.clearColdMemosLocked(id)
	s.mu.Unlock()
}

func (s *Service) clearColdMemosLocked(id string) {
	delete(s.headTimes, id)
	delete(s.selections, id)
	delete(s.childSettings, id)
}

// ResumeSessionDeletions runs before serving requests or starting IM workers.
func (s *Service) ResumeSessionDeletions(ctx context.Context) error {
	if err := s.ResumeSessionArchives(ctx); err != nil {
		return err
	}
	agents, err := s.Store.Deleting(ctx, "agents")
	if err != nil {
		return err
	}
	for _, item := range agents {
		var agent domain.Agent
		if err = json.Unmarshal(item.Data, &agent); err != nil {
			return err
		}
		if agent.Deletion {
			if err = s.DeleteAgent(ctx, agent.ID, agent.Revision); err != nil {
				return err
			}
		}
	}
	items, err := s.Store.Deleting(ctx, "sessions")
	if err != nil {
		return err
	}
	for _, item := range items {
		var record domain.Session
		if err = json.Unmarshal(item.Data, &record); err != nil {
			return err
		}
		if record.Deletion != nil {
			if err = s.DeleteSession(ctx, record.ID, record.Revision); err != nil {
				return err
			}
		}
	}
	return nil
}
