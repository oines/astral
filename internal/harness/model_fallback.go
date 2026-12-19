package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	models "github.com/oines/astral-core/models"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
)

const modelFallbackKind = "model_fallback"

var (
	modelFallbackTick          = 250 * time.Millisecond
	modelFallbackProbeDelay    = 60 * time.Second
	modelFallbackProbeTimeout  = 4 * time.Minute
	errModelFallbackRunPending = errors.New("model fallback has not classified this terminal Run yet")
)

// This is Host operation state, not conversation history. The user's preferred
// selection is independent of the target currently serving an unfinished task.
type modelFallbackState struct {
	SessionID         string               `json:"session_id"`
	AgentID           string               `json:"agent_id"`
	Epoch             uint64               `json:"epoch"`
	Phase             string               `json:"phase"`
	Resumable         bool                 `json:"resumable,omitempty"`
	Preferred         core.ModelSelection  `json:"preferred"`
	SubagentBaseline  *core.ModelSelection `json:"subagent_baseline,omitempty"`
	Active            core.ModelSelection  `json:"active"`
	Tried             []string             `json:"tried,omitempty"`
	FailureKind       string               `json:"failure_kind,omitempty"`
	FailureMessage    string               `json:"failure_message,omitempty"`
	FailedModelID     string               `json:"failed_model_id,omitempty"`
	FailedRunID       string               `json:"failed_run_id,omitempty"`
	ObservedRunID     string               `json:"observed_run_id,omitempty"`
	SuppressedRuns    []string             `json:"suppressed_runs,omitempty"`
	NextProbeAt       time.Time            `json:"next_probe_at,omitempty"`
	PreferredFailedAt time.Time            `json:"preferred_failed_at,omitzero"`
	PendingRestore    bool                 `json:"pending_restore,omitempty"`
	RetryUntil        time.Time            `json:"retry_until,omitzero"`
	Truncated         *truncatedCompaction `json:"truncated_compaction,omitempty"`
}

// A model switch writes a configuration entry. Only new messages or a
// committed summary constitute progress past a truncated summary request.
type truncatedCompaction struct {
	LastMessageID string `json:"last_message_id"`
	CompactionID  string `json:"compaction_id"`
}

func (state *modelFallbackState) observeFailedAttempt(attempt core.ModelAttempt, branch core.Projection) {
	state.FailedModelID, _, _ = strings.Cut(attempt.Input.Model.ID, "~")
	state.FailedRunID = attempt.RunID
	if attempt.Purpose == "compaction" && attempt.Outcome.Reply != nil && attempt.Outcome.Reply.Message.FinishReason == core.FinishLength {
		state.Truncated = &truncatedCompaction{branch.LastMessageID, branch.CompactionID}
		state.PendingRestore = false
	}
}

func (state *modelFallbackState) checkCompactionProgress(branch core.Projection) {
	if before := state.Truncated; before != nil && (before.CompactionID != branch.CompactionID || before.LastMessageID != branch.LastMessageID) {
		state.Truncated = nil
	}
}

type modelFallbackProbe struct {
	cancel context.CancelFunc
}

// The scheduler retains only routing/deadline metadata, never history or the
// growing suppressed-Run list. Its queue lock is independent of operation locks;
// it is always released before reading Store or acquiring a runtime lock.
type modelFallbackScheduleState struct {
	id, agentID, phase       string
	degraded, pendingRestore bool
	nextProbeAt              time.Time
}

type modelFallbackScheduleUpdate struct {
	state   modelFallbackScheduleState
	refresh bool
}

func fallbackScheduleState(state modelFallbackState) modelFallbackScheduleState {
	return modelFallbackScheduleState{id: state.SessionID, agentID: state.AgentID, phase: state.Phase,
		degraded:       state.Truncated == nil && state.Active.ID != "" && !jsonEqual(state.Active, state.Preferred),
		pendingRestore: state.PendingRestore, nextProbeAt: state.NextProbeAt}
}

func (s *Service) queueModelFallback(update modelFallbackScheduleUpdate) {
	if update.state.id == "" || s.modelFallbackWake == nil {
		return
	}
	s.modelFallbackScheduleMu.Lock()
	// A later durable-state save may coalesce with a terminal wake, but must
	// not erase the explicit one-shot reconcile before the worker consumes it.
	update.refresh = update.refresh || s.modelFallbackUpdates[update.state.id].refresh
	s.modelFallbackUpdates[update.state.id] = update
	s.modelFallbackScheduleMu.Unlock()
	select {
	case s.modelFallbackWake <- struct{}{}:
	default:
	}
}

func (s *Service) wakeModelFallback(id string) {
	s.queueModelFallback(modelFallbackScheduleUpdate{state: modelFallbackScheduleState{id: id}, refresh: true})
}

func fallbackArmed(state modelFallbackState) bool {
	return state.Phase == "active" || state.Phase == "failed" || state.Phase == "switching" || state.Phase == "waiting"
}

// Lock order: treeLocks, then r.mu, then modelFallbackMu. The scheduler
// releases modelFallbackScheduleMu before touching the runtime.
func (s *Service) saveModelFallback(ctx context.Context, state modelFallbackState) error {
	phase := state.Phase
	if !fallbackArmed(state) {
		phase = "complete"
	}
	if err := s.Store.SaveMaintenance(ctx, modelFallbackKind, state.SessionID, phase, state); err != nil {
		return err
	}
	// Fallback state changes concern this Session only. A coarse Store watch
	// would rescan every settled child whenever an unrelated root takes a turn.
	s.wakeSubagents(state.SessionID)
	s.wakeExternal(state.SessionID)
	s.queueModelFallback(modelFallbackScheduleUpdate{state: fallbackScheduleState(state)})
	return nil
}

func (s *Service) modelFallbackSelection(ctx context.Context, id string, baseline core.ModelSelection) (core.ModelSelection, error) {
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil {
		if domain.IsMissing(err) {
			return baseline, nil
		}
		return core.ModelSelection{}, err
	}
	if state.Active.ID != "" {
		return state.Active, nil
	}
	return baseline, nil
}

func (s *Service) modelPreferredSelection(ctx context.Context, id string, baseline core.ModelSelection) (core.ModelSelection, error) {
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil {
		if domain.IsMissing(err) {
			return baseline, nil
		}
		return core.ModelSelection{}, err
	}
	if state.Preferred.ID != "" {
		return state.Preferred, nil
	}
	return baseline, nil
}

// setPreferredModel changes intent without starting work. In particular, a
// bulk model update must not revive a stopped or exhausted task.
func (s *Service) setPreferredModel(ctx context.Context, id string, selection core.ModelSelection) error {
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state)
	if err != nil && !domain.IsMissing(err) {
		return err
	}
	if state.SessionID == "" {
		var session domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &session); err != nil {
			return err
		}
		state = modelFallbackState{SessionID: id, AgentID: session.AgentID, Phase: "complete"}
	}
	baselineChanged := false
	var settings subagentSettings
	if settingsErr := s.Store.Get(ctx, "subagent_settings", id, &settings); settingsErr == nil {
		baselineChanged = state.SubagentBaseline == nil || !jsonEqual(*state.SubagentBaseline, settings.Configuration.Selection)
		baseline := settings.Configuration.Selection
		state.SubagentBaseline = &baseline
	} else if !domain.IsMissing(settingsErr) {
		return settingsErr
	}
	// A manual selection may retry this exact cooldown for this Session
	// alone. A later outage (or config revision) has a different deadline.
	retryUntil := s.modelRetryAt(ctx, selection.ID)
	if !retryUntil.After(time.Now()) && jsonEqual(state.Preferred, selection) && jsonEqual(state.Active, selection) && len(state.Tried) == 0 && state.FailureKind == "" && state.Phase != "waiting" && state.Phase != "switching" && state.Phase != "failed" {
		if baselineChanged {
			return s.saveModelFallback(ctx, state)
		}
		return nil
	}
	state.Epoch++
	state.Preferred, state.Active = selection, selection
	state.RetryUntil = retryUntil
	state.Tried = nil
	state.FailureKind, state.FailureMessage, state.FailedModelID = "", "", ""
	state.NextProbeAt = time.Time{}
	state.PreferredFailedAt, state.PendingRestore, state.Truncated = time.Time{}, false, nil
	if state.Phase == "switching" || state.Phase == "waiting" || state.Phase == "failed" {
		state.Phase = "switching"
	}
	if probe, ok := s.modelFallbackProbes[id]; ok {
		probe.cancel()
		delete(s.modelFallbackProbes, id)
	}
	return s.saveModelFallback(ctx, state)
}

// Saved child settings are a durable manual choice. Remember the last seen
// value separately from Active so a request does not undo an automatic fallback.
// The explicit setter snapshots saved settings before a bulk/tree writer replaces
// them, which also prevents the old saved choice from reverting accepted intent.
func (s *Service) modelFallbackSubagentSelection(ctx context.Context, id string) (core.ModelSelection, error) {
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	desired, err := s.desiredSubagentModel(ctx, id)
	if err != nil {
		return core.ModelSelection{}, err
	}
	var state modelFallbackState
	err = s.Store.Maintenance(ctx, modelFallbackKind, id, &state)
	if err != nil && !domain.IsMissing(err) {
		return core.ModelSelection{}, err
	}
	if state.SessionID == "" {
		var session domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &session); err != nil {
			return core.ModelSelection{}, err
		}
		state = modelFallbackState{SessionID: id, AgentID: session.AgentID, Preferred: desired, Active: desired, Phase: "complete"}
	}
	if state.SubagentBaseline == nil || !jsonEqual(*state.SubagentBaseline, desired) {
		if !jsonEqual(state.Preferred, desired) {
			state.Epoch++
			state.Preferred, state.Active, state.Tried = desired, desired, nil
			state.FailureKind, state.FailureMessage, state.FailedModelID = "", "", ""
			state.NextProbeAt = time.Time{}
			state.PreferredFailedAt, state.PendingRestore, state.Truncated = time.Time{}, false, nil
			if state.Phase == "switching" || state.Phase == "waiting" || state.Phase == "failed" {
				state.Phase = "switching"
			}
			if probe, ok := s.modelFallbackProbes[id]; ok {
				probe.cancel()
				delete(s.modelFallbackProbes, id)
			}
		}
		baseline := desired
		state.SubagentBaseline = &baseline
		if err := s.saveModelFallback(ctx, state); err != nil {
			return core.ModelSelection{}, err
		}
	}
	return state.Active, nil
}

func (r *runtime) initializeModelFallback(ctx context.Context, preferred, active core.ModelSelection) error {
	s := r.service
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var previous modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, r.id, &previous); err == nil {
		return nil
	} else if !domain.IsMissing(err) {
		return err
	}
	state := modelFallbackState{SessionID: r.id, AgentID: r.agentID, Preferred: preferred, Active: active, Phase: "complete"}
	if active.ID != "" && !jsonEqual(active, preferred) {
		state.markPreferredFailed(time.Now())
	}
	return s.saveModelFallback(ctx, state)
}

// prepareModelFallback starts a logical task with r.mu held. An idle probe
// releases admission and rechecks it before committing the next selection.
func (r *runtime) prepareModelFallback(ctx context.Context, refreshPersistence func() context.Context) error {
	snapshot, err := r.snapshot()
	if err != nil {
		return err
	}
	if snapshot.Running || snapshot.Maintenance {
		return nil
	}
	s := r.service
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	err = s.Store.Maintenance(ctx, modelFallbackKind, r.id, &state)
	if err != nil && !domain.IsMissing(err) {
		return err
	}
	state.Truncated = nil // A new user task or explicit Continue can retry.
	if state.Preferred.ID == "" {
		state.Preferred = r.core.Load().Configuration().Selection
	}
	if state.Active.ID == "" || jsonEqual(state.Active, state.Preferred) {
		state.Active, state.Tried = state.Preferred, nil
	} else {
		var agent domain.Agent
		if err := s.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
			return err
		}
		if agent.ModelAutoRestore && !s.preferredModelRecovered(ctx, state) && !time.Now().Before(state.NextProbeAt) {
			if _, probing := s.modelFallbackProbes[r.id]; probing {
				return core.ErrBusy
			}
			probeCtx, cancel := context.WithTimeout(s.ctx, min(4*time.Second, modelFallbackProbeTimeout))
			probe := &modelFallbackProbe{cancel: cancel}
			s.modelFallbackProbes[r.id] = probe
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			probeErr := r.probeModel(probeCtx, state.Preferred, state.PreferredFailedAt)
			cancel()
			r.mu.Lock()
			s.modelFallbackMu.Lock()
			if s.modelFallbackProbes[r.id] == probe {
				delete(s.modelFallbackProbes, r.id)
			}
			if refreshPersistence != nil {
				ctx = refreshPersistence()
			}
			if err := s.ctx.Err(); err != nil {
				return err
			}
			if err := r.requireRunnable(ctx); err != nil {
				return err
			}
			snapshot, err := r.snapshot()
			if err != nil {
				return err
			}
			if snapshot.Running || snapshot.Maintenance || snapshot.Stopping {
				return core.ErrBusy
			}
			var current modelFallbackState
			if err := s.Store.Maintenance(ctx, modelFallbackKind, r.id, &current); err != nil {
				return err
			}
			if current.Epoch != state.Epoch {
				return core.ErrBusy
			}
			if err := s.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
				return err
			}
			if probeErr == nil {
				current.PendingRestore = true
			} else {
				current.markPreferredFailed(time.Now())
			}
			state = current
			state.Truncated = nil
		}
		state.Tried = nil
		state.PendingRestore = agent.ModelAutoRestore && s.preferredModelRecovered(ctx, state)
		if agent.ModelAutoRestore && !state.PendingRestore {
			state.Tried = []string{state.Preferred.ID}
		}
	}
	// A direct Continue after exhaustion is an explicit retry. Newly
	// accepted inputs still skip outages confirmed by other Sessions.
	if state.Phase == "exhausted" && refreshPersistence == nil {
		state.RetryUntil = s.modelRetryAt(ctx, state.Active.ID)
	}
	state.SessionID, state.AgentID = r.id, r.agentID
	state.Epoch++
	state.Phase, state.Resumable = "active", false
	state.FailureKind, state.FailureMessage, state.FailedModelID, state.FailedRunID = "", "", "", ""
	if r.subagent == nil {
		state.SuppressedRuns = nil
	}
	state.ObservedRunID = ""
	if state.PendingRestore {
		if s.fallbackModelAvailable(ctx, state.Preferred.ID) {
			if err := r.core.Load().SelectModel(ctx, state.Preferred); err != nil {
				return err
			}
			state.restorePreferred()
		} else {
			state.markPreferredFailed(time.Now())
			state.Tried = []string{state.Preferred.ID}
		}
	}
	// Skip a known outage before starting the Run, including for an existing
	// Session, a queued child or a previously selected backup. Preserve intent.
	if until := s.modelRetryAt(ctx, state.Active.ID); until.After(time.Now()) && !state.RetryUntil.Equal(until) {
		var agent domain.Agent
		if err := s.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
			return err
		}
		if state.Active.ID == state.Preferred.ID {
			state.markPreferredFailed(time.Now())
			state.NextProbeAt = until
			state.Tried = []string{state.Preferred.ID}
		}
		if next := s.nextModelFallbackCandidate(ctx, state, agent); next.ID != "" {
			state.Active = next
		}
	}
	s.cancelModelFallbackProbeLocked(r.id)
	return s.saveModelFallback(ctx, state)
}

func (state *modelFallbackState) markPreferredFailed(now time.Time) {
	state.PreferredFailedAt = now
	state.NextProbeAt = now.Add(modelFallbackProbeDelay)
	state.PendingRestore = false
}

func (state *modelFallbackState) restorePreferred() {
	state.Active, state.Tried = state.Preferred, nil
	state.PendingRestore = false
	state.NextProbeAt = time.Time{}
}

func (s *Service) cancelModelFallbackProbeLocked(id string) {
	if probe, ok := s.modelFallbackProbes[id]; ok {
		probe.cancel()
		delete(s.modelFallbackProbes, id)
	}
}

func (r *runtime) abandonModelFallbackStart(ctx context.Context) error {
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s := r.service
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(persist, modelFallbackKind, r.id, &state); err != nil {
		return err
	}
	if state.Phase != "active" || state.ObservedRunID != "" {
		return nil
	}
	state.Phase = "complete"
	return s.saveModelFallback(persist, state)
}

func (s *Service) cancelModelFallback(ctx context.Context, id string) error {
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state)
	if err != nil && !domain.IsMissing(err) {
		return err
	}
	s.cancelModelFallbackProbeLocked(id)
	if state.SessionID == "" {
		return nil
	}
	state.Epoch++
	state.Phase = "cancelled"
	state.FailureKind, state.FailedRunID = "", ""
	state.PendingRestore = false
	return s.saveModelFallback(ctx, state)
}

func (s *Service) ModelFallbackPending(ctx context.Context, id string) (bool, error) {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return false, nil
	}
	live := s.runtimes[id]
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil {
		if domain.IsMissing(err) {
			return false, nil
		}
		return false, err
	}
	if state.Phase == "active" && state.ObservedRunID != "" {
		if live != nil && live.core.Load() != nil {
			var session domain.Session
			if err := s.Store.Get(ctx, "sessions", id, &session); err != nil || session.Deletion != nil {
				return false, err
			}
			snapshot, snapshotErr := live.snapshot()
			if snapshotErr != nil && !errors.Is(snapshotErr, core.ErrClosed) {
				return false, snapshotErr
			}
			if snapshot.Running || snapshot.Maintenance {
				return true, nil
			}
		}
		coreState, coreErr := s.CoreStore.LoadState(ctx, id)
		if coreErr != nil && !errors.Is(coreErr, core.ErrNotFound) {
			return false, coreErr
		}
		last := coreState.LastRun
		if last == nil || last.ID != state.ObservedRunID {
			return true, nil
		}
		if last.Status != "completed" && (last.Status != "cancelled" || state.Resumable) {
			return true, nil
		}
		// The observed Run is terminal. Release admission even if an ACP
		// attachment cancelled it and the background worker has not caught up.
		s.cancelModelFallbackProbeLocked(id)
		if state.PendingRestore {
			return false, nil // The Run observer owns the safe selection boundary.
		}
		state.Phase = "complete"
		return false, s.saveModelFallback(ctx, state)
	}
	return fallbackArmed(state), nil
}

// A terminal failure is held until the fallback decision is durable. Only
// intermediate failed Runs are consumed silently by child-report delivery.
func (s *Service) suppressModelFallbackRun(ctx context.Context, id, runID string) (bool, error) {
	coreState, coreErr := s.CoreStore.LoadState(ctx, id)
	if coreErr != nil && !errors.Is(coreErr, core.ErrNotFound) {
		return false, coreErr
	}
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil {
		if domain.IsMissing(err) {
			return false, nil
		}
		return false, err
	}
	if slices.Contains(state.SuppressedRuns, runID) {
		return true, nil
	}
	terminalPending := fallbackArmed(state) && state.FailedRunID == runID ||
		state.Phase == "active" && coreState.LastRun != nil && coreState.LastRun.ID == runID && coreState.LastRun.Status == "failed"
	if terminalPending {
		state.checkCompactionProgress(coreState.Branch)
		// Final single/exhausted-model failures can be decided synchronously.
		// Reporting must not require a polling worker merely to release an
		// already-final terminal Run after a restart.
		var agent domain.Agent
		if err := s.Store.Get(ctx, "agents", state.AgentID, &agent); err != nil {
			return false, err
		}
		if !agent.ModelAutoRestore || state.Truncated != nil {
			failedID := state.FailedModelID
			if failedID == "" {
				attempts, err := s.CoreStore.ScanAttempts(ctx, id, core.AttemptQuery{Reverse: true, Limit: 1})
				if err != nil {
					return false, err
				}
				if len(attempts.Attempts) > 0 && attempts.Attempts[0].RunID == runID {
					failedID, _, _ = strings.Cut(attempts.Attempts[0].Input.Model.ID, "~")
				} else {
					failedID = state.Active.ID
				}
			}
			remaining := false
			for _, candidate := range modelFallbackCandidates(state.Preferred, agent) {
				if candidate.ID == failedID || slices.Contains(state.Tried, candidate.ID) {
					continue
				}
				remaining = remaining || s.fallbackModelAvailable(ctx, candidate.ID)
			}
			if !remaining {
				state.Phase = "exhausted"
				return false, s.saveModelFallback(ctx, state)
			}
		}
		return false, errModelFallbackRunPending
	}
	return false, nil
}

func fallbackErrorKind(err error) string {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, core.ErrOutcomeUnknown) {
		return ""
	}
	if errors.Is(err, core.ErrBudget) {
		return "context_budget"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "request_timeout"
	}
	var classified *core.ModelError
	if errors.As(err, &classified) && classified.Code != "" {
		return classified.Code
	}
	var api *models.APIError
	if errors.As(err, &api) && api.Kind != "" {
		return string(api.Kind)
	}
	return "model_request_failed"
}

// A fallback successor can fail to synchronize its configuration before Core
// starts a Run. Record that failure at the Host admission boundary.
func (r *runtime) recordModelFallbackFailure(ctx context.Context, selection core.ModelSelection, failure error) error {
	return r.saveModelFallbackFailure(ctx, selection, failure, "", 0)
}

// Check the terminal Run and task epoch under the same lock as the durable write.
func (r *runtime) saveModelFallbackFailure(ctx context.Context, selection core.ModelSelection, failure error, terminalRunID string, epoch uint64) error {
	if r == nil || r.service == nil || r.service.Store == nil {
		return nil
	}
	kind := fallbackErrorKind(failure)
	if kind == "" || r.service.ctx != nil && r.service.ctx.Err() != nil || r.core.Load() == nil {
		return nil
	}
	s := r.service
	persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(persist, modelFallbackKind, r.id, &state); err != nil {
		if domain.IsMissing(err) {
			return nil // inspection and passive creation do not start a task
		}
		return err
	}
	if !fallbackArmed(state) {
		return nil
	}
	snapshot, snapshotErr := r.snapshot()
	if snapshotErr != nil || snapshot.Stopping {
		return nil
	}
	if terminalRunID != "" && (state.Epoch != epoch || state.FailedRunID == terminalRunID ||
		snapshot.Running || snapshot.State.LastRun == nil || snapshot.State.LastRun.ID != terminalRunID) {
		return nil
	}
	state.checkCompactionProgress(snapshot.State.Branch)
	if terminalRunID != "" {
		var classified *core.ModelError
		var api *models.APIError
		modelFailure := errors.Is(failure, core.ErrBudget) || errors.As(failure, &classified) || errors.As(failure, &api)
		attempts, err := s.CoreStore.ScanAttempts(persist, r.id, core.AttemptQuery{Reverse: true, Limit: 1})
		if err != nil {
			return err
		}
		if len(attempts.Attempts) > 0 {
			attempt := attempts.Attempts[0]
			if attempt.RunID == terminalRunID && attempt.Outcome != nil && attempt.Outcome.Status == "failed" {
				state.observeFailedAttempt(attempt, snapshot.State.Branch)
				selection.ID = state.FailedModelID
				s.modelHealth.failed(attempt.Input.Model.ID, failure)
				modelFailure = true
			}
		}
		if !modelFailure {
			return nil
		}
	}
	runID := snapshot.RunID
	if runID == "" && snapshot.State.LastRun != nil && snapshot.State.LastRun.Status == "failed" {
		runID = snapshot.State.LastRun.ID
	}
	state.Phase = "failed"
	state.RetryUntil = time.Time{}
	state.FailureKind, state.FailureMessage = kind, failure.Error()
	state.FailedModelID, state.FailedRunID = selection.ID, runID
	if state.FailedModelID == "" {
		state.FailedModelID = state.Active.ID
	}
	if state.FailedModelID == state.Preferred.ID {
		state.markPreferredFailed(time.Now())
	}
	if err := s.saveModelFallback(persist, state); err != nil {
		return err
	}
	s.notify(r.id)
	return nil
}

// A provider context-overflow response may be served by a later configured
// candidate. Preserve its diagnostic cause, but stop Core's same-model overflow
// repair in that case so the Host can advance the ordered policy once.
func (r *runtime) modelFallbackCallError(ctx context.Context, selection core.ModelSelection, failure error) error {
	if r == nil || r.service == nil || r.service.Store == nil {
		return failure
	}
	var classified *core.ModelError
	if !errors.As(failure, &classified) || !classified.ContextOverflow {
		return failure
	}
	s := r.service
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	var agent domain.Agent
	if s.Store.Maintenance(context.WithoutCancel(ctx), modelFallbackKind, r.id, &state) != nil || !fallbackArmed(state) ||
		s.Store.Get(context.WithoutCancel(ctx), "agents", r.agentID, &agent) != nil {
		return failure
	}
	for _, candidate := range modelFallbackCandidates(state.Preferred, agent) {
		if candidate.ID == selection.ID || slices.Contains(state.Tried, candidate.ID) {
			continue
		}
		if s.fallbackModelAvailable(ctx, candidate.ID) {
			return &core.ModelError{Code: classified.Code, Message: failure.Error(), Cause: failure}
		}
	}
	return failure
}

// Successful requests publish a process-local signal and give any recovery
// confirmed during request preparation another safe selection boundary.
func (r *runtime) recordModelFallbackSuccess(ctx context.Context, ref string) {
	s := r.service
	s.modelHealth.succeeded(ref)
	if !r.mu.TryLock() {
		return
	}
	defer r.mu.Unlock()
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if s.Store.Maintenance(ctx, modelFallbackKind, r.id, &state) == nil && state.PendingRestore {
		_ = r.applyPendingModelRestoreLocked(ctx, &state)
	}
}

func (r *runtime) observeModelFallbackRun(run *core.Run) {
	if run == nil {
		return
	}
	s := r.service
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.modelFallbackWorkers.Add(1)
	r.runtimeUsers.Add(1)
	s.mu.Unlock()
	observed := r.core.Load()
	s.modelFallbackMu.Lock()
	var armed modelFallbackState
	persist, persistCancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
	if s.Store.Maintenance(persist, modelFallbackKind, r.id, &armed) == nil && fallbackArmed(armed) && armed.ObservedRunID != run.ID() {
		armed.ObservedRunID = run.ID()
		_ = s.saveModelFallback(persist, armed)
	}
	persistCancel()
	s.modelFallbackMu.Unlock()
	observedEpoch := armed.Epoch
	go func() {
		defer s.modelFallbackWorkers.Done()
		defer r.releaseRuntime()
		result, err := run.Wait(s.ctx)
		r.acpRun.CompareAndSwap(run, nil)
		if s.ctx.Err() != nil {
			return
		}
		defer s.wakeExternal(r.id)
		defer s.wakeModelFallback(r.id)
		defer r.applyModelPriorityAtRunEnd(s.ctx)
		defer s.Recall.NotifySession(r.id)
		r.mu.Lock()
		var session domain.Session
		readErr := s.Store.Get(s.ctx, "sessions", r.id, &session)
		if readErr != nil || session.Deletion != nil || session.Archived || r.core.Load() != observed {
			r.mu.Unlock()
			return
		}
		defer func() {
			if s.ctx.Err() == nil {
				r.applyIdleMCP()
			}
		}()
		if err != nil {
			if result.Status == "failed" {
				_ = r.saveModelFallbackFailure(s.ctx, core.ModelSelection{}, err, run.ID(), observedEpoch)
			}
			r.mu.Unlock()
			return
		}
		r.mu.Unlock()
		s.followModelFallbackSuccessors(r, observed, observedEpoch)
	}()
}

func (s *Service) followModelFallbackSuccessors(r *runtime, observed *core.Session, epoch uint64) {
	if s.finishModelFallbackIfCompleted(s.ctx, r, observed, epoch) {
		return
	}
	// Core may start a queued successor or enter maintenance before the
	// observer runs. Subscribe before rechecking the idle boundary.
	for s.ctx.Err() == nil {
		subscription := observed.Subscribe(32)
		if s.finishModelFallbackIfCompleted(s.ctx, r, observed, epoch) {
			subscription.Close()
			return
		}
		finished := false
		func() {
			defer subscription.Close()
			for {
				select {
				case <-s.ctx.Done():
					finished = true
					return
				case event, ok := <-subscription.C:
					if !ok {
						finished = errors.Is(subscription.Err(), core.ErrClosed)
						return
					}
					if event.Type != core.EventRunEnd && event.Type != core.EventMaintenanceEnd {
						continue
					}
					s.wakeModelFallback(r.id)
					s.wakeExternal(r.id)
					if s.finishModelFallbackIfCompleted(s.ctx, r, observed, epoch) {
						finished = true
						return
					}
				}
			}
		}()
		if finished {
			return
		}
	}
}

func (s *Service) finishModelFallbackIfCompleted(ctx context.Context, r *runtime, observed *core.Session, epoch uint64) bool {
	if ctx.Err() != nil {
		return true
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var session domain.Session
	if err := s.Store.Get(ctx, "sessions", r.id, &session); err != nil || session.Deletion != nil || session.Archived || r.core.Load() != observed {
		return true
	}
	snapshot, snapshotErr := r.snapshot()
	if snapshotErr != nil {
		return true
	}
	if snapshot.Running || snapshot.Maintenance {
		return false
	}
	last := snapshot.State.LastRun
	if last == nil || last.Status != "completed" {
		if last != nil && last.Status == "failed" {
			if failure := modelFallbackInternalBudgetError(last.Error); failure != nil {
				_ = r.saveModelFallbackFailure(ctx, observed.Configuration().Selection, failure, last.ID, epoch)
			}
		}
		return true
	}
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	var state modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, r.id, &state); err != nil ||
		!fallbackArmed(state) || state.Epoch != epoch || state.ObservedRunID == "" {
		return true
	}
	if state.PendingRestore {
		_ = r.applyPendingModelRestoreLocked(ctx, &state)
	}
	state.Phase = "complete"
	s.cancelModelFallbackProbeLocked(r.id)
	_ = s.saveModelFallback(ctx, state)
	s.notify(r.id)
	return true
}

func (s *Service) modelFallbackDeadline(state modelFallbackScheduleState) (time.Time, int64) {
	now := time.Now()
	switch state.phase {
	case "failed", "switching":
		return now, 0
	case "active":
		if !state.degraded || state.pendingRestore {
			return time.Time{}, 0
		}
	case "waiting":
		if state.pendingRestore {
			return now, 0
		}
	default:
		return time.Time{}, 0
	}
	var agent domain.Agent
	if err := s.Store.Get(s.ctx, "agents", state.agentID, &agent); err != nil {
		if domain.IsMissing(err) {
			return time.Time{}, 0
		}
		return now.Add(modelFallbackTick), 0
	}
	if agent.Deletion || !agent.ModelAutoRestore {
		if state.phase == "waiting" {
			return now, agent.Revision // Exhaust or cancel promptly.
		}
		return time.Time{}, agent.Revision
	}
	if state.nextProbeAt.IsZero() {
		return now, agent.Revision
	}
	return state.nextProbeAt, agent.Revision
}

func modelFallbackShortRetry(err error) bool {
	var configuration *domain.Error
	return err != nil && !errors.Is(err, context.Canceled) && !errors.As(err, &configuration)
}

func (s *Service) startModelFallbackWorker() {
	s.modelFallbackWorkers.Add(1)
	go s.runModelFallbackWorker(s.reconcileModelFallback)
}

func (s *Service) runModelFallbackWorker(reconcile func(context.Context, string) error) {
	defer s.modelFallbackWorkers.Done()
	// Operation saves notify their exact Session directly. Resource changes
	// can alter an armed task's policy; unrelated writes and settled history
	// must not cause another pending-operation scan.
	resources := s.Store.Watch(persistence.ChangeKey{Kind: "models"}, persistence.ChangeKey{Kind: "providers"})
	defer resources.Close()
	agents := s.Store.Watch(persistence.ChangeKey{Kind: "agents"})
	defer agents.Close()
	resourceChanges, agentChanges := resources.Changes(), agents.Changes()
	type scheduled struct {
		state         modelFallbackScheduleState
		agentRevision int64
		due           time.Time
		blocked       bool
	}
	type completed struct {
		id  string
		err error
	}
	entries := map[string]scheduled{}
	active := map[string]bool{}
	forced := map[string]bool{}
	done := make(chan completed, 256)
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	defer timer.Stop()
	set := func(state modelFallbackScheduleState, restore bool) {
		if state.phase != "active" && state.phase != "failed" && state.phase != "switching" && state.phase != "waiting" {
			delete(entries, state.id)
			delete(forced, state.id)
			return
		}
		due, revision := s.modelFallbackDeadline(state)
		previous, tracked := entries[state.id]
		if tracked && revision != previous.agentRevision && state.phase == "waiting" {
			forced[state.id] = true
		}
		// A queued deadline must not postpone a wake until it is dispatched.
		if forced[state.id] {
			due = time.Now()
		}
		if restore && (state.phase == "active" || state.pendingRestore) {
			// Inspect interrupted Runs once on restart; only the existing
			// Resumable business rule may Continue them.
			due = time.Now()
		}
		entries[state.id] = scheduled{state: state, agentRevision: revision, due: due, blocked: previous.blocked}
	}
	refresh := func(id string, force bool) {
		var state modelFallbackState
		err := s.Store.Maintenance(s.ctx, modelFallbackKind, id, &state)
		if domain.IsMissing(err) {
			delete(entries, id)
			delete(forced, id)
		} else if err != nil {
			entries[id] = scheduled{due: time.Now().Add(modelFallbackTick)}
		} else {
			set(fallbackScheduleState(state), false)
			if entry, ok := entries[id]; ok && force {
				forced[id] = true
				entry.due = time.Now()
				entries[id] = entry
			}
		}
	}
	drain := func() {
		s.modelFallbackScheduleMu.Lock()
		updates := s.modelFallbackUpdates
		s.modelFallbackUpdates = map[string]modelFallbackScheduleUpdate{}
		s.modelFallbackScheduleMu.Unlock()
		for id, update := range updates {
			if update.refresh {
				refresh(id, true)
			} else {
				set(update.state, false)
			}
		}
	}
	restored := false
	var restoreAt time.Time
	for {
		if s.ctx.Err() != nil {
			return
		}
		if !restored && !time.Now().Before(restoreAt) {
			items, err := s.Store.PendingMaintenance(s.ctx, modelFallbackKind)
			if err != nil {
				restoreAt = time.Now().Add(modelFallbackTick)
			} else {
				for _, raw := range items {
					var state modelFallbackState
					if json.Unmarshal(raw, &state) == nil && state.SessionID != "" {
						set(fallbackScheduleState(state), true)
					}
				}
				restored = true
			}
		}
		drain()
		now := time.Now()
		var next time.Time
		if !restored {
			next = restoreAt
		}
		for id, entry := range entries {
			if active[id] || entry.due.IsZero() {
				continue
			}
			if !entry.due.After(now) {
				active[id] = true
				delete(forced, id) // Later explicit wakes remain pending until done.
				s.modelFallbackWorkers.Add(1)
				go func() {
					defer s.modelFallbackWorkers.Done()
					err := reconcile(s.ctx, id)
					select {
					case done <- completed{id, err}:
					case <-s.ctx.Done():
					}
				}()
			} else if next.IsZero() || entry.due.Before(next) {
				next = entry.due
			}
		}
		var due <-chan time.Time
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		if !next.IsZero() {
			timer.Reset(max(time.Until(next), 0))
			due = timer.C
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.modelFallbackWake:
		case <-due:
		case <-resourceChanges:
			resourceChanges = resources.Changes()
			for id, entry := range entries {
				if entry.state.phase == "waiting" || entry.blocked {
					forced[id] = true
					entry.due = time.Now()
					entries[id] = entry
				}
			}
		case <-agentChanges:
			agentChanges = agents.Changes()
			revisions := make(map[string]int64)
			for id, entry := range entries {
				if entry.agentRevision == 0 && !entry.blocked {
					continue
				}
				revision, checked := revisions[entry.state.agentID]
				if !checked {
					revision, _ = s.Store.CurrentRevision(s.ctx, "agents", entry.state.agentID)
					revisions[entry.state.agentID] = revision
				}
				if revision != entry.agentRevision {
					forced[id] = true
					entry.agentRevision = revision
					entry.due = time.Now()
					entries[id] = entry
				}
			}
		case result := <-done:
			delete(active, result.id)
			// A save made while this worker was active must be consumed before
			// its completion. Then reload the durable latest intent once.
			drain()
			refresh(result.id, false)
			if entry, ok := entries[result.id]; ok {
				entry.blocked = result.err != nil && !modelFallbackShortRetry(result.err)
				entries[result.id] = entry
				if forced[result.id] {
					entry.due = time.Now()
					entries[result.id] = entry
				} else if result.err != nil && !modelFallbackShortRetry(result.err) {
					// Configuration/permission failures await a resource change or
					// explicit action; they are not transient storage/admission work.
					if !entry.due.After(time.Now()) {
						entry.due = time.Time{}
						entries[result.id] = entry
					}
				} else if modelFallbackShortRetry(result.err) || !entry.due.IsZero() && !entry.due.After(time.Now()) {
					// Core may still be unwinding a failed Run or in maintenance.
					// Retry only this unresolved target, never every armed task.
					entry.due = time.Now().Add(modelFallbackTick)
					entries[result.id] = entry
				}
			}
		}
	}
}

func modelFallbackCandidates(preferred core.ModelSelection, agent domain.Agent) []core.ModelSelection {
	result := []core.ModelSelection{}
	seen := map[string]bool{}
	for _, selection := range append([]core.ModelSelection{preferred}, AgentModelPriority(agent)...) {
		if selection.ID != "" && !seen[selection.ID] {
			seen[selection.ID] = true
			result = append(result, selection)
		}
	}
	return result
}

func (s *Service) nextModelFallbackCandidate(ctx context.Context, state modelFallbackState, agent domain.Agent) core.ModelSelection {
	for _, candidate := range modelFallbackCandidates(state.Preferred, agent) {
		if slices.Contains(state.Tried, candidate.ID) {
			continue
		}
		if s.fallbackModelAvailable(ctx, candidate.ID) {
			return candidate
		}
	}
	return core.ModelSelection{}
}

func (s *Service) reconcileModelFallback(ctx context.Context, id string) error {
	if err := s.requireRunnable(ctx, id); err != nil {
		if persistence.IsSessionArchived(err) {
			return s.cancelModelFallback(ctx, id)
		}
		if domain.IsMissing(err) {
			return s.Store.DeleteMaintenance(ctx, modelFallbackKind, id)
		}
		return err
	}
	// Scheduler/terminal notifications are hints and can arrive after a probe
	// was postponed. Recheck the durable deadline before opening a cold Core
	// Session; a future waiting detector needs no execution/history window.
	var pending modelFallbackState
	if err := s.Store.Maintenance(ctx, modelFallbackKind, id, &pending); err == nil && pending.Phase == "waiting" && pending.NextProbeAt.After(time.Now()) {
		var agent domain.Agent
		if err := s.Store.Get(ctx, "agents", pending.AgentID, &agent); err == nil && agent.ModelAutoRestore && !agent.Deletion &&
			!s.preferredModelRecovered(ctx, pending) && s.nextModelFallbackCandidate(ctx, pending, agent).ID == "" {
			return nil
		}
	}
	r, err := s.openAcquired(ctx, id)
	if err != nil {
		if domain.IsMissing(err) {
			return s.Store.DeleteMaintenance(ctx, modelFallbackKind, id)
		}
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	if err := r.requireRunnable(ctx); err != nil {
		r.mu.Unlock()
		if persistence.IsSessionArchived(err) || domain.IsMissing(err) {
			return nil
		}
		return err
	}
	s.modelFallbackMu.Lock()
	var state modelFallbackState
	if err = s.Store.Maintenance(ctx, modelFallbackKind, id, &state); err != nil || !fallbackArmed(state) {
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		return err
	}
	var agent domain.Agent
	if err = s.Store.Get(ctx, "agents", r.agentID, &agent); domain.IsMissing(err) || err == nil && agent.Deletion {
		state.Epoch++
		state.Phase, state.NextProbeAt = "cancelled", time.Time{}
		if probe, ok := s.modelFallbackProbes[id]; ok {
			probe.cancel()
			delete(s.modelFallbackProbes, id)
		}
		err = s.saveModelFallback(ctx, state)
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		s.notify(id)
		return err
	} else if err != nil {
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		return err
	}
	snapshot, snapshotErr := r.snapshot()
	if snapshotErr != nil {
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		return snapshotErr
	}
	if snapshot.Stopping {
		state.Phase = "cancelled"
		err = s.saveModelFallback(ctx, state)
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		return err
	}
	state.checkCompactionProgress(snapshot.State.Branch)
	if state.PendingRestore {
		if snapshot.Maintenance {
			err = core.ErrBusy
		} else {
			err = r.applyPendingModelRestoreLocked(ctx, &state)
		}
		if err != nil {
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			if state.Phase == "active" && errors.Is(err, core.ErrBusy) {
				return nil
			}
			return err
		}
	}
	if snapshot.Running || snapshot.Maintenance {
		probe := snapshot.Running && state.Truncated == nil && agent.ModelAutoRestore && !state.PendingRestore && !jsonEqual(state.Active, state.Preferred) && !time.Now().Before(state.NextProbeAt)
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		if probe {
			return s.probePreferredModel(ctx, r, state)
		}
		return nil
	}
	last := snapshot.State.LastRun
	if last != nil && last.Status == "completed" && state.ObservedRunID != "" && state.Phase != "failed" && state.Phase != "switching" && state.Phase != "waiting" {
		state.Phase = "complete"
		s.cancelModelFallbackProbeLocked(id)
		err = s.saveModelFallback(ctx, state)
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		s.notify(id)
		return err
	}
	if !snapshot.CanContinue {
		state.Phase = "complete"
		err = s.saveModelFallback(ctx, state)
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		s.notify(id)
		return err
	}
	if state.Phase == "waiting" {
		if !agent.ModelAutoRestore {
			state.Phase = "exhausted"
			err = s.saveModelFallback(ctx, state)
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			s.notify(id)
			return err
		}
		if s.preferredModelRecovered(ctx, state) {
			state.PendingRestore = true
			err = r.applyPendingModelRestoreLocked(ctx, &state)
			if err != nil || state.Phase == "waiting" {
				s.modelFallbackMu.Unlock()
				r.mu.Unlock()
				return err
			}
		} else if candidate := s.nextModelFallbackCandidate(ctx, state, agent); candidate.ID != "" {
			state.Active, state.Phase = candidate, "switching"
		} else {
			due := !time.Now().Before(state.NextProbeAt)
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			if due {
				return s.probePreferredModel(ctx, r, state)
			}
			return nil
		}
	}
	if state.Phase == "active" && last != nil && last.Status == "failed" {
		if failure := modelFallbackInternalBudgetError(last.Error); failure != nil {
			state.Phase, state.FailureKind, state.FailureMessage = "failed", "context_budget", failure.Error()
			state.FailedRunID, state.FailedModelID = last.ID, state.Active.ID
		} else {
			attempts, attemptErr := r.core.Load().Attempts().Scan(ctx, core.AttemptQuery{Reverse: true, Limit: 1})
			if attemptErr != nil {
				s.modelFallbackMu.Unlock()
				r.mu.Unlock()
				return attemptErr
			}
			if len(attempts.Attempts) > 0 {
				attempt := attempts.Attempts[0]
				if attempt.RunID == last.ID && attempt.Outcome != nil && attempt.Outcome.Status == "failed" {
					state.Phase, state.FailureKind, state.FailureMessage = "failed", "model_response_failed", attempt.Outcome.Error
					state.observeFailedAttempt(attempt, snapshot.State.Branch)
				}
			}
		}
	}
	if state.Phase == "active" {
		if (last == nil || last.Status == "started" || last.Status == "cancelled") && state.Resumable {
			// Only a task already recovering models resumes automatically.
			// Ordinary interrupted work keeps its pre-existing Core semantics.
			state.Phase = "switching"
		} else {
			// Tool/storage/protocol errors not observed at the model boundary
			// must not be turned into an automatic model retry.
			state.Phase = "complete"
			err = s.saveModelFallback(ctx, state)
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			return err
		}
	}
	if state.Phase == "failed" {
		if state.FailedModelID != "" && !slices.Contains(state.Tried, state.FailedModelID) {
			state.Tried = append(state.Tried, state.FailedModelID)
		}
		if state.FailedModelID == state.Preferred.ID && state.PreferredFailedAt.IsZero() {
			state.markPreferredFailed(time.Now())
		}
		if candidate := s.nextModelFallbackCandidate(ctx, state, agent); candidate.ID != "" {
			state.Active, state.Phase, state.Resumable = candidate, "switching", true
			if state.NextProbeAt.IsZero() {
				state.NextProbeAt = time.Now().Add(modelFallbackProbeDelay)
			}
		} else {
			state.Phase = "exhausted"
			if agent.ModelAutoRestore && state.Truncated == nil {
				state.Phase, state.Resumable = "waiting", true
				state.NextProbeAt = time.Now().Add(modelFallbackProbeDelay)
				if r.subagent != nil && state.FailedRunID != "" && !slices.Contains(state.SuppressedRuns, state.FailedRunID) {
					state.SuppressedRuns = append(state.SuppressedRuns, state.FailedRunID)
				}
			}
			err = s.saveModelFallback(ctx, state)
			s.modelFallbackMu.Unlock()
			r.mu.Unlock()
			s.notify(id)
			return err
		}
	}
	if err = s.saveModelFallback(ctx, state); err != nil {
		s.modelFallbackMu.Unlock()
		r.mu.Unlock()
		return err
	}
	s.modelFallbackMu.Unlock()
	err = s.resumeModelFallbackLocked(ctx, r, state)
	r.mu.Unlock()
	return err
}

// r.mu serializes this boundary with Stop and manual model changes. The intent
// was saved first, so a crash after selection or Continue can be reconciled.
func (s *Service) resumeModelFallbackLocked(ctx context.Context, r *runtime, intent modelFallbackState) error {
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	if err := r.core.Load().SelectModel(ctx, intent.Active); err != nil {
		return err
	}
	if err := r.syncBusinessConfig(ctx); err != nil {
		return r.recordModelFallbackFailure(ctx, intent.Active, err)
	}
	s.modelFallbackMu.Lock()
	var current modelFallbackState
	err := s.Store.Maintenance(ctx, modelFallbackKind, r.id, &current)
	if err != nil || current.Epoch != intent.Epoch || !fallbackArmed(current) {
		s.modelFallbackMu.Unlock()
		return err
	}
	// Continue starts its driver asynchronously. Keep model callbacks behind
	// this short operation lock until the successor identity is persisted.
	run, err := r.core.Load().Continue(ctx)
	if err != nil {
		s.modelFallbackMu.Unlock()
		if errors.Is(err, core.ErrBusy) {
			return nil
		}
		return err
	}
	if current.Epoch == intent.Epoch && fallbackArmed(current) {
		if r.subagent != nil && intent.FailedRunID != "" && !slices.Contains(current.SuppressedRuns, intent.FailedRunID) {
			current.SuppressedRuns = append(current.SuppressedRuns, intent.FailedRunID)
		}
		current.Phase, current.Active, current.ObservedRunID = "active", intent.Active, run.ID()
		current.FailureKind, current.FailureMessage, current.FailedModelID, current.FailedRunID = "", "", "", ""
		err = s.saveModelFallback(ctx, current)
	}
	s.modelFallbackMu.Unlock()
	r.observeModelFallbackRun(run)
	s.notify(r.id)
	return err
}

// Detection is an independent SDK call against the preferred model's current
// configuration. It uses no tools, does not change conversation history, and
// never treats TCP connectivity or a cached model listing as recovery.
func (s *Service) probePreferredModel(ctx context.Context, r *runtime, intent modelFallbackState) error {
	probeCtx, cancel := context.WithTimeout(ctx, modelFallbackProbeTimeout)
	defer cancel()
	s.modelFallbackMu.Lock()
	var current modelFallbackState
	err := s.Store.Maintenance(ctx, modelFallbackKind, r.id, &current)
	if err != nil || current.Epoch != intent.Epoch || !fallbackArmed(current) || time.Now().Before(current.NextProbeAt) {
		s.modelFallbackMu.Unlock()
		return err
	}
	if _, probing := s.modelFallbackProbes[r.id]; probing || current.PendingRestore || current.Truncated != nil {
		s.modelFallbackMu.Unlock()
		return nil
	}
	probe := &modelFallbackProbe{cancel: cancel}
	s.modelFallbackProbes[r.id] = probe
	s.modelFallbackMu.Unlock()
	probeErr := r.probeModel(probeCtx, intent.Preferred, intent.PreferredFailedAt)
	r.mu.Lock()
	defer r.mu.Unlock()
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	if s.modelFallbackProbes[r.id] == probe {
		delete(s.modelFallbackProbes, r.id)
	}
	current = modelFallbackState{}
	if err = s.Store.Maintenance(ctx, modelFallbackKind, r.id, &current); err != nil {
		return err
	}
	if current.Epoch != intent.Epoch || !fallbackArmed(current) || current.Truncated != nil {
		return nil
	}
	if probeErr != nil {
		current.markPreferredFailed(time.Now())
		return s.saveModelFallback(ctx, current)
	}
	current.PendingRestore = true
	current.NextProbeAt = time.Time{}
	if err = s.saveModelFallback(ctx, current); err != nil {
		return err
	}
	if err = r.applyPendingModelRestoreLocked(ctx, &current); err != nil {
		if current.Phase == "active" && errors.Is(err, core.ErrBusy) {
			return nil
		}
		return err
	}
	// A waiting task that has recovered becomes switching. The worker
	// resumes it on the next reconciliation with the durable selection.
	return nil
}

// Callers hold r.mu and modelFallbackMu. A busy Core retains the confirmed
// recovery for the next step or Run boundary.
func (r *runtime) applyPendingModelRestoreLocked(ctx context.Context, state *modelFallbackState) error {
	s := r.service
	var agent domain.Agent
	if err := s.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
		return err
	}
	if !agent.ModelAutoRestore || agent.Deletion {
		state.PendingRestore = false
		return s.saveModelFallback(ctx, *state)
	}
	if !s.preferredModelRecovered(ctx, *state) || !s.fallbackModelAvailable(ctx, state.Preferred.ID) {
		state.markPreferredFailed(time.Now())
		return s.saveModelFallback(ctx, *state)
	}
	snapshot, err := r.snapshot()
	if err != nil || snapshot.Stopping {
		return err
	}
	if err := r.core.Load().SelectModel(ctx, state.Preferred); err != nil {
		return err
	}
	state.restorePreferred()
	if state.Phase == "waiting" || state.Phase == "failed" {
		state.Phase = "switching"
	}
	if err := s.saveModelFallback(ctx, *state); err != nil {
		return err
	}
	s.notify(r.id)
	return nil
}

func (r *runtime) probeModel(ctx context.Context, selection core.ModelSelection, since time.Time) error {
	s := r.service
	probeCtx := modelbridge.WithSessionID(ctx, r.id)
	resolved, err := s.Models.ResolveAuxiliary(probeCtx, selection)
	if err != nil {
		return err
	}
	return s.modelHealth.probe(ctx, resolved.Model.Spec().ID, since, func() error {
		return r.sendModelProbe(probeCtx, selection, resolved)
	})
}

func (r *runtime) sendModelProbe(probeCtx context.Context, selection core.ModelSelection, resolved modelbridge.AuxiliaryModel) error {
	s := r.service
	request, err := modelFallbackProbeRequest(resolved.ResolvedModel)
	if err != nil {
		return err
	}
	call := modelbridge.AuxiliaryCall{Purpose: modelbridge.PurposeModelRecovery, SessionID: r.id, AgentID: r.agentID}
	reply, err := s.Models.CallAuxiliary(probeCtx, call, resolved, request)
	if err != nil {
		return err
	}
	if err := reply.Message.Validate(); err != nil {
		return err
	}
	if reply.Message.Role != core.RoleAssistant || len(reply.Message.Content) == 0 ||
		reply.Message.FinishReason != core.FinishStop && reply.Message.FinishReason != core.FinishLength {
		return core.ErrIncompleteResponse
	}
	if err := probeCtx.Err(); err != nil {
		return err
	}
	// Confirm the same route, model and credential identities are still current.
	latest, err := s.Models.ResolveSelection(probeCtx, selection)
	if err != nil {
		return err
	}
	if latest.Model.Spec() != resolved.Model.Spec() || !jsonEqual(latest.Snapshot, resolved.Snapshot) {
		return errors.New("preferred model changed during recovery detection")
	}
	return nil
}

func modelFallbackProbeRequest(resolved core.ResolvedModel) (core.Request, error) {
	options := resolved.Options
	options.ToolChoice = core.ToolChoice{Mode: "none"}
	options.ResponseFormat, options.Stop = nil, nil
	spec := resolved.Model.Spec()
	output := min(64, spec.MaxOutputTokens)
	if options.Reasoning.Effort != "" || options.Reasoning.Enabled != nil && *options.Reasoning.Enabled {
		output = min(2048, spec.MaxOutputTokens)
	}
	if budget := options.Reasoning.BudgetTokens; budget != nil && *budget > 0 {
		if *budget >= spec.MaxOutputTokens {
			return core.Request{}, domain.Invalid("reasoning budget leaves no output space for recovery detection")
		}
		output = spec.MaxOutputTokens
		if *budget <= spec.MaxOutputTokens-64 {
			output = max(min(2048, spec.MaxOutputTokens), *budget+64)
		}
	}
	return core.Request{ModelID: spec.ID, ModelRevision: spec.Revision, SystemPrompt: "Reply with OK.",
		Messages: []core.Message{core.User("Check that generation is available.")}, Options: options, MaxOutputTokens: output}, nil
}

// Kept separate from provider messages for deterministic local budget errors
// emitted by a Core-created successor Run for which Host has no *Run handle.
func modelFallbackInternalBudgetError(text string) error {
	if strings.HasPrefix(text, core.ErrBudget.Error()) {
		return fmt.Errorf("%w: %s", core.ErrBudget, text)
	}
	return nil
}
