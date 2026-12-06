package harness

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const subagentModelChangeKind = "subagent_model_change"

type subagentModelChange struct {
	RootID        string              `json:"root_id"`
	Selection     core.ModelSelection `json:"selection"`
	SessionIDs    []string            `json:"session_ids"`
	PriorityBatch *string             `json:"priority_batch,omitempty"`
}

// A parent controls one direct child. Composer uses selectSubagentModels for
// its separate, explicit operation over the complete delegation tree.
func (s *Service) selectDirectSubagentModel(ctx context.Context, parent, id string, selection core.ModelSelection) error {
	unlock, err := s.lockSessionTree(ctx, parent)
	if err != nil {
		return err
	}
	defer unlock()
	if err := s.requireRunnable(ctx, parent); err != nil {
		return err
	}
	if err := s.requireRunnable(ctx, id); err != nil {
		return err
	}
	if _, err := s.Models.ResolveSelection(ctx, selection); err != nil {
		return err
	}
	record, err := s.subagentRecord(ctx, parent, id)
	if err != nil {
		return err
	}
	release, err := s.LockAgent(ctx, record.AgentID)
	if err != nil {
		return err
	}
	defer release()
	if err := s.reconcileSessionModelChangesLocked(ctx, record); err != nil {
		return err
	}
	if err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := saveSubagentModelSelection(ctx, tx, id, selection); err != nil {
			return err
		}
		return removeAgentModelPrioritySessions(ctx, tx, record.AgentID, nil, func(candidate string) bool { return candidate == id })
	}); err != nil {
		return err
	}
	if err := s.setPreferredModel(ctx, id, selection); err != nil {
		return err
	}
	s.notify(id)
	s.wakeSubagents(id)
	child := s.acquireCachedRuntime(id)
	if child == nil {
		return nil
	}
	defer child.releaseRuntime()
	select {
	case <-child.ready:
		if child.openErr != nil {
			return nil
		}
	default:
		return nil
	}
	child.mu.Lock()
	err = child.syncSubagentModel(ctx)
	child.mu.Unlock()
	if errors.Is(err, core.ErrBusy) {
		return nil
	}
	return err
}

func (s *Service) selectSubagentModels(ctx context.Context, id string, selection core.ModelSelection) error {
	return s.applySubagentModelSelection(ctx, id, selection, false)
}

// SelectModelReasoning applies a reasoning-only change for the observed model.
// A concurrent selection of a different model takes precedence over this edit.
func (s *Service) SelectModelReasoning(ctx context.Context, id, profileID string, reasoning *core.ReasoningOptions) error {
	return s.applySubagentModelSelection(ctx, id, core.ModelSelection{ID: profileID, Reasoning: reasoning}, true)
}

func (s *Service) applySubagentModelSelection(ctx context.Context, id string, selection core.ModelSelection, keepModel bool) error {
	unlock, err := s.lockSessionTree(ctx, id)
	if err != nil {
		return err
	}
	resume, err := s.applySubagentModelSelectionLocked(ctx, id, selection, keepModel)
	unlock()
	if err != nil || !resume {
		return err
	}
	return s.resumeIMSession(ctx, id)
}

func (s *Service) applySubagentModelSelectionLocked(ctx context.Context, id string, selection core.ModelSelection, keepModel bool) (bool, error) {
	var root domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &root); err != nil {
		return false, err
	}
	release, err := s.LockAgent(ctx, root.AgentID)
	if err != nil {
		return false, err
	}
	defer release()
	if err := persistence.CheckSessionRunnable(ctx, root, s.Store); err != nil {
		return false, err
	}
	if _, err := s.Models.ResolveSelection(ctx, selection); err != nil {
		return false, err
	}
	if err := s.reconcileSessionModelChangesLocked(ctx, root); err != nil {
		return false, err
	}
	childIDs, err := s.Store.SessionSubtreeIDs(ctx, root.AgentID, id)
	if err != nil {
		return false, err
	}
	for _, childID := range childIDs {
		if err := s.reconcileTreeModelChangesLocked(ctx, childID); err != nil {
			return false, err
		}
	}
	change := subagentModelChange{RootID: id, Selection: selection, SessionIDs: append([]string{id}, childIDs...)}
	r, err := s.openAcquired(ctx, id)
	if err != nil {
		return false, err
	}
	defer r.releaseRuntime()
	changed, err := s.commitSubagentModelSelection(ctx, r, root.AgentID, &change, keepModel)
	if err != nil {
		s.wakeSubagents(id) // Uncertain Core writes retain their recovery intent.
		return false, err
	}
	s.notify(id)
	if err = s.persistSubagentModelChange(ctx, root.AgentID, change); err != nil {
		return false, err
	}
	for _, childID := range change.SessionIDs[1:] {
		child := s.acquireCachedRuntime(childID)
		if child == nil {
			continue // An unopened child uses its updated saved configuration.
		}
		select {
		case <-child.ready:
			if child.openErr != nil {
				child.releaseRuntime()
				continue
			}
		default:
			child.releaseRuntime()
			continue
		}
		child.mu.Lock()
		err = child.requireRunnable(ctx)
		if err == nil {
			err = child.syncSubagentModel(ctx)
		}
		child.mu.Unlock()
		child.releaseRuntime()
		if persistence.IsSessionArchived(err) || domain.IsMissing(err) {
			continue
		}
		if err != nil && !errors.Is(err, core.ErrBusy) {
			return false, err
		}
	}
	return changed && root.SubagentParentID == "", nil
}

func (s *Service) commitSubagentModelSelection(ctx context.Context, r *runtime, agentID string, change *subagentModelChange, keepModel bool) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, scoped := persistence.CurrentSessionScope(ctx); scoped {
		var current domain.Session
		if err := s.Store.Get(ctx, "sessions", r.id, &current); err != nil {
			return false, err
		}
		if err := persistence.CheckSessionAccess(ctx, current, s.Store); err != nil {
			return false, err
		}
	}
	session, err := r.readableCore()
	if err != nil {
		return false, err
	}
	active := session.Configuration().Selection
	if keepModel && active.ID != change.Selection.ID {
		return false, domain.Conflict("the Session model changed; reload its configuration")
	}
	previous, err := s.modelPreferredSelection(ctx, r.id, active)
	if err != nil {
		return false, err
	}
	changed := !jsonEqual(previous, change.Selection) || !jsonEqual(active, change.Selection)

	// Recovery propagates only after a durable Core write. Capture the older
	// bulk batch in the same transaction so recovery never prunes a newer one.
	err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var pending agentModelPriorityChange
		if err := tx.Maintenance(ctx, agentModelPriorityChangeKind, agentID, &pending); err == nil {
			change.PriorityBatch = &pending.BatchID
		} else if !domain.IsMissing(err) {
			return err
		}
		return tx.SaveMaintenance(ctx, subagentModelChangeKind, r.id, "running", change)
	})
	if err != nil {
		return false, err
	}
	err = session.SelectModel(ctx, change.Selection)
	if errors.Is(err, core.ErrBusy) || errors.Is(err, core.ErrClosed) || errors.Is(err, core.ErrInvalid) {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		err = errors.Join(err, s.Store.DeleteMaintenance(cleanup, subagentModelChangeKind, r.id))
		cancel()
	}
	return changed, err
}

func saveSubagentModelSelection(ctx context.Context, tx *persistence.Tx, id string, selection core.ModelSelection) error {
	var settings subagentSettings
	if err := tx.Get(ctx, "subagent_settings", id, &settings); err != nil {
		return err
	}
	if jsonEqual(settings.Configuration.Selection, selection) {
		return nil
	}
	settings.Configuration.Selection = selection
	return tx.Save(ctx, "subagent_settings", &settings.Meta, &settings)
}

// The caller holds the tree lock. Desired child selections and acknowledgement
// share one Host transaction; a crash cannot leave an untracked partial tree.
func (s *Service) persistSubagentModelChange(ctx context.Context, agentID string, change subagentModelChange) error {
	runnable := make(map[string]bool, len(change.SessionIDs))
	for _, id := range change.SessionIDs {
		var record domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &record); domain.IsMissing(err) {
			continue
		} else if err != nil {
			return err
		}
		if err := persistence.CheckSessionRunnable(ctx, record, s.Store); domain.IsMissing(err) || persistence.IsSessionArchived(err) {
			continue
		} else if err != nil {
			return err
		}
		if record.AgentID != agentID {
			continue
		}
		if err := s.setPreferredModel(ctx, id, change.Selection); err != nil {
			return err
		}
		runnable[id] = true
	}
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		for _, id := range change.SessionIDs {
			if !runnable[id] {
				continue
			}
			var record domain.Session
			if err := tx.Get(ctx, "sessions", id, &record); domain.IsMissing(err) {
				continue
			} else if err != nil {
				return err
			}
			if record.SubagentParentID == "" {
				continue
			}
			if err := saveSubagentModelSelection(ctx, tx, id, change.Selection); err != nil {
				return err
			}
		}
		if change.PriorityBatch != nil {
			if err := removeAgentModelPrioritySessions(ctx, tx, agentID, change.PriorityBatch, func(id string) bool { return runnable[id] }); err != nil {
				return err
			}
		}
		return tx.DeleteMaintenance(ctx, subagentModelChangeKind, change.RootID)
	})
}

func (s *Service) reconcileSubagentModelChanges(ctx context.Context) error {
	changes, err := s.Store.PendingMaintenance(ctx, subagentModelChangeKind)
	if err != nil {
		return err
	}
	var failures []error
	for _, raw := range changes {
		var change subagentModelChange
		if err = json.Unmarshal(raw, &change); err != nil {
			return err
		}
		if err = s.reconcileTreeModelChanges(ctx, change.RootID); err != nil {
			failures = append(failures, err)
		}
	}
	changes, err = s.Store.PendingMaintenance(ctx, agentModelPriorityChangeKind)
	if err != nil {
		return errors.Join(append(failures, err)...)
	}
	for _, raw := range changes {
		var change agentModelPriorityChange
		if err = json.Unmarshal(raw, &change); err != nil {
			return err
		}
		if err = s.reconcileAgentModelPriorityChange(ctx, change.AgentID); err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

func (s *Service) reconcileTreeModelChanges(ctx context.Context, targetID string) error {
	unlock, err := s.lockSessionTree(ctx, targetID)
	if domain.IsMissing(err) {
		return s.Store.DeleteMaintenance(ctx, subagentModelChangeKind, targetID)
	}
	if err != nil {
		return err
	}
	defer unlock()
	var target domain.Session
	if err = s.Store.Get(ctx, "sessions", targetID, &target); domain.IsMissing(err) {
		return s.Store.DeleteMaintenance(ctx, subagentModelChangeKind, targetID)
	}
	if err != nil {
		return err
	}
	release, err := s.LockAgent(ctx, target.AgentID)
	if domain.IsMissing(err) {
		return s.Store.DeleteMaintenance(ctx, subagentModelChangeKind, targetID)
	}
	if err != nil {
		return err
	}
	defer release()
	return s.reconcileSessionModelChangesLocked(ctx, target)
}

// Recover older intents that could affect this Session before writing a new
// selection. An intent in a sibling branch cannot change this Session.
func (s *Service) reconcileSessionModelChangesLocked(ctx context.Context, target domain.Session) error {
	if target.SubagentParentID != "" {
		var parent domain.Session
		if err := s.Store.Get(ctx, "sessions", target.SubagentParentID, &parent); err != nil {
			return err
		}
		if err := s.reconcileSessionModelChangesLocked(ctx, parent); err != nil {
			return err
		}
	}
	return s.reconcileTreeModelChangesLocked(ctx, target.ID)
}

func (s *Service) reconcileTreeModelChangesLocked(ctx context.Context, targetID string) error {
	var change subagentModelChange
	if err := s.Store.Maintenance(ctx, subagentModelChangeKind, targetID, &change); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	var root domain.Session
	err := s.Store.Get(ctx, "sessions", targetID, &root)
	if err == nil {
		err = persistence.CheckSessionRunnable(ctx, root, s.Store)
	}
	if domain.IsMissing(err) || persistence.IsSessionArchived(err) {
		return s.Store.DeleteMaintenance(ctx, subagentModelChangeKind, targetID)
	}
	if err != nil {
		return err
	}
	configuration, err := core.ReadConfiguration(ctx, s.CoreStore, targetID)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	if err == nil && jsonEqual(configuration.Selection, change.Selection) {
		return s.persistSubagentModelChange(ctx, root.AgentID, change)
	}
	return s.Store.DeleteMaintenance(ctx, subagentModelChangeKind, targetID)
}

func (s *Service) desiredSubagentModel(ctx context.Context, id string) (core.ModelSelection, error) {
	settings, err := s.childMetadata(ctx, id)
	if err != nil {
		return core.ModelSelection{}, err
	}
	var desired core.ModelSelection
	err = json.Unmarshal(settings.selection, &desired)
	return desired, err
}

// All live Core writes hold r.mu. Tree-wide writers take treeLocks first.
func (r *runtime) syncSubagentModel(ctx context.Context) error {
	selection, err := r.service.modelFallbackSubagentSelection(ctx, r.id)
	if err != nil {
		return err
	}
	current, err := r.service.selectionAtState(ctx, r.id, r.core.Load().State())
	if err != nil {
		return err
	}
	if current.fingerprint == digest(selection) {
		return nil
	}

	if err := r.core.Load().SelectModel(ctx, selection); err != nil {
		return err
	}
	r.service.notify(r.id)
	return nil
}
