package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// AgentModelPriority also reads Bots saved before ordered model selection was
// introduced. The first entry remains projected into the legacy default fields
// for callers that have not yet adopted model_priority.
func AgentModelPriority(agent domain.Agent) []core.ModelSelection {
	if len(agent.ModelPriority) > 0 {
		return append([]core.ModelSelection(nil), agent.ModelPriority...)
	}
	if agent.DefaultModelID != "" {
		return []core.ModelSelection{{ID: agent.DefaultModelID, Reasoning: agent.DefaultReasoning}}
	}
	return []core.ModelSelection{}
}

const agentModelPriorityChangeKind = "agent_model_priority"

type agentModelPriorityChange struct {
	AgentID    string              `json:"agent_id"`
	BatchID    string              `json:"batch_id,omitempty"`
	Selection  core.ModelSelection `json:"selection"`
	SessionIDs []string            `json:"session_ids"`
	Cursor     int                 `json:"cursor,omitempty"` // Legacy batches acknowledged by position.
}

var errAgentModelPriorityPending = errors.New("model priority is waiting for busy Sessions")
var errAgentModelPriorityLock = errors.New("model priority is waiting for Session admission")

func (change agentModelPriorityChange) pending() []string {
	return change.SessionIDs[min(change.Cursor, len(change.SessionIDs)):]
}

// ApplyAgentModelPriority replaces individual preferences for existing Sessions
// without starting a Run. Busy Sessions remain in the durable set for retry.
func (s *Service) ApplyAgentModelPriority(ctx context.Context, id string) (int, error) {
	release, err := s.modelPriorityRuns.Lock(ctx, id)
	if err != nil {
		return 0, err
	}
	retry := false
	defer func() {
		release()
		if retry {
			s.wakeSubagents()
		}
	}()
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", id, &agent); err != nil {
		return 0, err
	}
	if agent.Deletion {
		return 0, domain.Missing("Bot", id)
	}
	priority := AgentModelPriority(agent)
	if len(priority) == 0 {
		return 0, domain.Invalid("choose a model before applying it to all Sessions")
	}
	if _, err := s.Models.ResolveSelection(ctx, priority[0]); err != nil {
		return 0, err
	}
	rows, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return 0, err
	}
	change := agentModelPriorityChange{AgentID: id, BatchID: domain.ID("model_priority"), Selection: priority[0]}
	for _, row := range rows {
		var session domain.Session
		if err = json.Unmarshal(row.Data, &session); err != nil {
			return 0, err
		}
		if session.AgentID == id && session.Deletion == nil {
			if err := persistence.CheckSessionRunnable(ctx, session, s.Store); persistence.IsSessionArchived(err) || domain.IsMissing(err) {
				continue
			} else if err != nil {
				return 0, err
			}
			change.SessionIDs = append(change.SessionIDs, session.ID)
		}
	}
	if err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := availableAgent(ctx, tx, id); err != nil {
			return err
		}
		if len(change.SessionIDs) == 0 {
			return tx.DeleteMaintenance(ctx, agentModelPriorityChangeKind, id)
		}
		return tx.SaveMaintenance(ctx, agentModelPriorityChangeKind, id, "running", change)
	}); err != nil {
		return 0, err
	}
	updated, err := s.applyAgentModelPriorityChange(ctx, change)
	retry = err != nil && !errors.Is(err, errAgentModelPriorityPending)
	if errors.Is(err, errAgentModelPriorityPending) || errors.Is(err, errAgentModelPriorityLock) {
		err = nil
	}
	return updated, err
}

func (s *Service) reconcileAgentModelPriorityChange(ctx context.Context, agentID string) error {
	// The initiating pass owns the batch and wakes the worker on errors that
	// need a retry. Running Sessions apply the selection at their Run boundary.
	release, locked := s.modelPriorityRuns.TryLock(agentID)
	if !locked {
		return nil
	}
	defer release()
	var change agentModelPriorityChange
	err := s.Store.Maintenance(ctx, agentModelPriorityChangeKind, agentID, &change)
	if domain.IsMissing(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.applyAgentModelPriorityChange(ctx, change)
	return err
}

func (s *Service) applyAgentModelPriorityChange(ctx context.Context, change agentModelPriorityChange) (int, error) {
	updated := 0
	var failures []error
	busy, contended := false, false
	for _, id := range change.pending() {
		if err := ctx.Err(); err != nil {
			return updated, err
		}
		applied, err := s.applyAgentModelPrioritySession(ctx, change, id)
		switch {
		case errors.Is(err, core.ErrBusy):
			busy = true
		case errors.Is(err, errAgentModelPriorityLock):
			contended = true
		case err != nil:
			failures = append(failures, err)
		case applied:
			updated++
		}
	}
	if len(change.pending()) == 0 {
		return updated, s.Store.Update(ctx, func(tx *persistence.Tx) error {
			return removeAgentModelPrioritySessions(ctx, tx, change.AgentID, &change.BatchID, nil)
		})
	}
	if len(failures) > 0 {
		return updated, errors.Join(failures...)
	}
	if contended {
		return updated, errAgentModelPriorityLock
	}
	if busy {
		return updated, errAgentModelPriorityPending
	}
	return updated, nil
}

func (s *Service) applyAgentModelPrioritySession(ctx context.Context, change agentModelPriorityChange, id string) (bool, error) {
	applied, err := s.applyAgentModelPrioritySessionLocked(ctx, change, id)
	if applied && err == nil {
		var paused string
		paused, err = s.imDeliveryError(ctx, id)
		if err == nil && paused != "" {
			err = s.resumeIMSession(ctx, id)
		}
	}
	return applied, err
}

func (s *Service) applyAgentModelPrioritySessionLocked(ctx context.Context, change agentModelPriorityChange, id string) (bool, error) {
	acknowledge := func(tx *persistence.Tx) error {
		return removeAgentModelPrioritySessions(ctx, tx, change.AgentID, &change.BatchID, func(candidate string) bool { return candidate == id })
	}
	rootID, err := s.sessionTreeID(ctx, id)
	if domain.IsMissing(err) {
		return false, s.Store.Update(ctx, acknowledge)
	}
	if err != nil {
		return false, err
	}
	unlock, locked := s.treeLocks.TryLock(rootID)
	if !locked {
		return false, errAgentModelPriorityLock
	}
	defer unlock()
	release, err := s.LockAgent(ctx, change.AgentID)
	if domain.IsMissing(err) {
		return false, s.Store.Update(ctx, acknowledge)
	}
	if err != nil {
		return false, err
	}
	defer release()
	var record domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &record); err == nil && record.AgentID == change.AgentID {
		err = persistence.CheckSessionRunnable(ctx, record, s.Store)
	}
	if domain.IsMissing(err) || persistence.IsSessionArchived(err) || err == nil && record.AgentID != change.AgentID {
		return false, s.Store.Update(ctx, acknowledge)
	}
	if err != nil {
		return false, err
	}
	if err := s.reconcileSessionModelChangesLocked(ctx, record); err != nil {
		return false, err
	}
	return s.applyAgentModelPrioritySelectionLocked(ctx, record, change)
}

func (r *runtime) applyModelPriorityAtRunEnd(ctx context.Context) {
	s := r.service
	var change agentModelPriorityChange
	if err := s.Store.Maintenance(ctx, agentModelPriorityChangeKind, r.agentID, &change); err != nil || !slices.Contains(change.pending(), r.id) {
		return
	}
	if _, err := s.applyAgentModelPrioritySession(ctx, change, r.id); err != nil && !errors.Is(err, core.ErrBusy) {
		s.wakeSubagents()
	}
}

// Spawn inherits its own Session's pending bulk preference when Core can apply
// it immediately. A busy parent still admits the child with its current model.
// The caller holds the tree and Bot admission guards.
func (s *Service) applyPendingAgentModelPriorityLocked(ctx context.Context, record domain.Session) error {
	var change agentModelPriorityChange
	if err := s.Store.Maintenance(ctx, agentModelPriorityChangeKind, record.AgentID, &change); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	_, err := s.applyAgentModelPrioritySelectionLocked(ctx, record, change)
	if errors.Is(err, core.ErrBusy) || errors.Is(err, errAgentModelPriorityLock) {
		return nil
	}
	return err
}

func (s *Service) applyAgentModelPrioritySelectionLocked(ctx context.Context, record domain.Session, change agentModelPriorityChange) (bool, error) {
	id := record.ID
	var current agentModelPriorityChange
	err := s.Store.Maintenance(ctx, agentModelPriorityChangeKind, change.AgentID, &current)
	if domain.IsMissing(err) {
		return false, nil
	}
	if err != nil || current.BatchID != change.BatchID || !slices.Contains(current.pending(), id) {
		return false, err
	}
	r := s.acquireCachedRuntime(id)
	if r == nil {
		r, err = s.openAcquired(ctx, id)
		if err != nil {
			return false, err
		}
		defer r.releaseRuntime()
	} else {
		defer r.releaseRuntime()
		select {
		case <-r.ready:
			if r.openErr != nil {
				return false, r.openErr
			}
		default:
			return false, errAgentModelPriorityLock
		}
	}
	if !r.mu.TryLock() {
		if snapshot, err := r.snapshot(); err == nil && (snapshot.Running || snapshot.Maintenance) {
			return false, core.ErrBusy
		}
		return false, errAgentModelPriorityLock
	}
	defer r.mu.Unlock()
	snapshot, err := r.snapshot()
	if err != nil {
		return false, err
	}
	if snapshot.Running || snapshot.Maintenance {
		return false, core.ErrBusy
	}
	session, err := r.readableCore()
	if err != nil {
		return false, err
	}
	if record.SubagentParentID != "" {
		if err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
			return saveSubagentModelSelection(ctx, tx, id, change.Selection)
		}); err != nil {
			return false, err
		}
	}
	if !jsonEqual(session.Configuration().Selection, change.Selection) {
		if err := session.SelectModel(ctx, change.Selection); err != nil {
			return false, err
		}
	}
	if err = s.setPreferredModel(ctx, id, change.Selection); err != nil {
		return false, err
	}
	if err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		return removeAgentModelPrioritySessions(ctx, tx, change.AgentID, &change.BatchID, func(candidate string) bool { return candidate == id })
	}); err != nil {
		return false, err
	}
	s.notify(id)
	return true, nil
}

// Acknowledgements merge with the latest pending set. A newer batch may be
// submitted concurrently, so an old worker must never delete its members.
func removeAgentModelPrioritySessions(ctx context.Context, tx *persistence.Tx, agentID string, batchID *string, remove func(string) bool) error {
	var current agentModelPriorityChange
	err := tx.Maintenance(ctx, agentModelPriorityChangeKind, agentID, &current)
	if domain.IsMissing(err) {
		return nil
	}
	if err != nil || batchID != nil && current.BatchID != *batchID {
		return err
	}
	remaining := current.pending()
	if remove != nil {
		remaining = slices.DeleteFunc(remaining, remove)
	}
	if len(remaining) == 0 {
		return tx.DeleteMaintenance(ctx, agentModelPriorityChangeKind, agentID)
	}
	current.SessionIDs, current.Cursor = remaining, 0
	return tx.SaveMaintenance(ctx, agentModelPriorityChangeKind, agentID, "running", current)
}

func normalizeAgentModelPriority(agent *domain.Agent, previous domain.Agent) error {
	prior := AgentModelPriority(previous)
	legacy := core.ModelSelection{ID: agent.DefaultModelID, Reasoning: agent.DefaultReasoning}
	oldLegacy := core.ModelSelection{ID: previous.DefaultModelID, Reasoning: previous.DefaultReasoning}
	priorityChanged := agent.ModelPriority != nil && !jsonEqual(agent.ModelPriority, prior)
	if !priorityChanged && !jsonEqual(legacy, oldLegacy) {
		// A legacy client can still replace the default without dropping the
		// remaining fallback entries. A duplicate later entry is removed.
		agent.ModelPriority = []core.ModelSelection{}
		if legacy.ID != "" {
			agent.ModelPriority = append(agent.ModelPriority, legacy)
			for i, selection := range prior {
				if i > 0 && selection.ID != legacy.ID {
					agent.ModelPriority = append(agent.ModelPriority, selection)
				}
			}
		} else if legacy.Reasoning != nil {
			return domain.Invalid("a reasoning override requires an explicit model")
		}
	} else if agent.ModelPriority == nil {
		agent.ModelPriority = prior
	}
	seen := map[string]bool{}
	for _, selection := range agent.ModelPriority {
		if selection.ID == "" {
			return domain.Invalid("each model priority entry requires a model")
		}
		if seen[selection.ID] {
			return domain.Invalid("duplicate model in model priority")
		}
		seen[selection.ID] = true
	}
	agent.DefaultModelID, agent.DefaultReasoning = "", nil
	if len(agent.ModelPriority) > 0 {
		agent.DefaultModelID = agent.ModelPriority[0].ID
		agent.DefaultReasoning = agent.ModelPriority[0].Reasoning
	}
	return nil
}

func (s *Service) validateAgentModels(ctx context.Context, agent *domain.Agent, previous domain.Agent) error {
	if err := normalizeAgentModelPriority(agent, previous); err != nil {
		return err
	}
	switch agent.ActivitySummaryMode {
	case "", "follow", "disabled":
		agent.ActivitySummaryModelID, agent.ActivitySummaryReasoning = "", nil
	case "model":
		if agent.ActivitySummaryModelID == "" {
			return domain.Invalid("an activity summary model is required")
		}
		selection := core.ModelSelection{ID: agent.ActivitySummaryModelID, Reasoning: agent.ActivitySummaryReasoning}
		old := core.ModelSelection{ID: previous.ActivitySummaryModelID, Reasoning: previous.ActivitySummaryReasoning}
		if previous.ActivitySummaryMode != "model" || !jsonEqual(selection, old) {
			if _, err := s.Models.ResolveSelection(ctx, selection); err != nil {
				return err
			}
		}
	default:
		return domain.Invalid("activity summary mode must be follow, disabled or model")
	}
	priority := AgentModelPriority(*agent)
	selections := append(priority, core.ModelSelection{ID: agent.ProbeModelID, Reasoning: agent.ProbeReasoning})
	for i, selection := range selections {
		previousSelections := AgentModelPriority(previous)
		if i == len(priority) {
			previousSelections = []core.ModelSelection{{ID: previous.ProbeModelID, Reasoning: previous.ProbeReasoning}}
		}
		unchanged := false
		for _, old := range previousSelections {
			if agent.Revision > 0 && jsonEqual(selection, old) {
				unchanged = true
				break
			}
		}
		// Disabled and removed references retain their positions so the user
		// can repair them without unrelated edits or reordering being blocked.
		if unchanged {
			continue
		}
		if selection.ID == "" {
			if selection.Reasoning != nil {
				return domain.Invalid("a reasoning override requires an explicit model")
			}
			continue
		}
		if _, err := s.Models.ResolveSelection(ctx, selection); err != nil {
			return err
		}
	}
	return nil
}
