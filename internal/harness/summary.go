package harness

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// SessionSummary is a directory entry, not a loaded execution view. Reading it
// must not open a Core Session, restore tools or load conversation history.
type SessionSummary struct {
	domain.Session
	Selection              core.ModelSelection    `json:"selection"`
	ProfileID              string                 `json:"profile_id,omitempty"`
	Reasoning              *core.ReasoningOptions `json:"reasoning,omitempty"`
	Status                 string                 `json:"status"`
	RunID                  string                 `json:"run_id,omitempty"`
	Error                  string                 `json:"error,omitempty"`
	ModelAvailable         bool                   `json:"model_available"`
	ModelUnavailableReason string                 `json:"model_unavailable_reason,omitempty"`
}

func (s *Service) storedSession(ctx context.Context, id string) (domain.Session, error) {
	var record domain.Session
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed {
		return record, core.ErrClosed
	}
	if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return record, err
	}
	if record.Deletion != nil {
		return record, domain.Missing("Session", id)
	}
	return record, s.agentAvailable(ctx, record.AgentID)
}

func (s *Service) Summary(ctx context.Context, id string) (SessionSummary, error) {
	record, err := s.storedSession(ctx, id)
	if err != nil {
		return SessionSummary{}, err
	}
	return s.summary(ctx, record, s.Models.Availability, nil, nil)
}

// Summaries reads the directory once. Shared Agent and model checks belong to
// this read only; later requests must observe changed resource availability.
func (s *Service) Summaries(ctx context.Context) ([]SessionSummary, error) {
	records, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return nil, err
	}
	return s.summarizeSessions(ctx, records)
}

// BotSummaries shares the directory projection after narrowing the storage
// query. Parent authorization is enforced by the Bot API before listing its
// direct children.
func (s *Service) BotSummaries(ctx context.Context, botID, parentID string) ([]SessionSummary, error) {
	records, err := s.Store.BotSessionRecords(ctx, botID, parentID)
	if err != nil {
		return nil, err
	}
	return s.summarizeSessions(ctx, records)
}

func (s *Service) summarizeSessions(ctx context.Context, records []persistence.Record) ([]SessionSummary, error) {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	reader, batch := s.CoreStore.(core.SessionMetadataReader)
	agents := map[string]error{}
	type availability struct {
		available bool
		reason    string
	}
	models := map[string]availability{}
	modelAvailability := func(ctx context.Context, id string) (bool, string) {
		value, ok := models[id]
		if !ok {
			if batch {
				return false, "model_missing"
			}
			value.available, value.reason = s.Models.Availability(ctx, id)
			models[id] = value
		}
		return value.available, value.reason
	}
	// A cold directory must not load tools, prompts or message bodies. Read
	// committed facts in bounded pages. A live snapshot takes precedence below.
	var metadata map[string]core.SessionMetadata
	var pauses map[[2]string]string

	if batch && len(records) > 0 {
		rows, err := s.Store.List(ctx, "agents")
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			var bot struct{ Deletion bool }
			if !closed && json.Unmarshal(row.Data, &bot) == nil && !bot.Deletion {
				agents[row.ID] = nil
			}
		}
		profiles, err := s.Models.ListProfiles(ctx)
		if err != nil {
			return nil, err
		}
		for _, p := range profiles {
			models[p.ID] = availability{p.Available != nil && *p.Available, p.UnavailableReason}
		}
		if im, ok := s.IM.(interface {
			IMDeliveryErrors(context.Context) (map[[2]string]string, error)
		}); ok {
			pauses, err = im.IMDeliveryErrors(ctx)
			if err != nil {
				return nil, err
			}
		}
	}
	views := make([]SessionSummary, 0, len(records))
	const batchSize = 512
	for i, stored := range records {
		if batch && i%batchSize == 0 {
			chunk := records[i:min(len(records), i+batchSize)]
			ids := make([]string, len(chunk))
			for j, rec := range chunk {
				ids[j] = rec.ID
			}
			var err error
			metadata, err = reader.ReadSessionMetadata(ctx, ids)
			if err != nil {
				return nil, err
			}
		}
		var record domain.Session
		if err := json.Unmarshal(stored.Data, &record); err != nil {
			return nil, err
		}
		if record.Deletion != nil {
			continue
		}
		agentErr, checked := agents[record.AgentID]
		if !checked {
			if closed || batch {
				agentErr = core.ErrClosed
			} else {
				agentErr = s.agentAvailable(ctx, record.AgentID)
			}
			agents[record.AgentID] = agentErr
		}
		var view SessionSummary
		viewErr := agentErr
		if viewErr == nil {
			view, viewErr = s.summary(ctx, record, modelAvailability, metadata, pauses)
		}
		if viewErr != nil {
			// A broken historical configuration must not hide other Sessions.
			view = SessionSummary{Session: record, Status: "needs_attention",
				Error: "This Session could not be opened. Check its Agent and model configuration."}
		}
		views = append(views, view)
	}
	return views, nil
}

func (s *Service) summary(ctx context.Context, record domain.Session, modelAvailability func(context.Context, string) (bool, string), metadata map[string]core.SessionMetadata, pauses map[[2]string]string) (SessionSummary, error) {
	id := record.ID
	view := SessionSummary{Session: record, Status: "idle"}
	s.mu.Lock()
	r := s.runtimes[id]
	s.mu.Unlock()
	var state core.RuntimeState
	var snapshot *core.SessionSnapshot
	var pendingActivation bool
	var err error
	if r != nil {
		select {
		case <-r.ready:
			if r.openErr == nil {
				// Read pendingActivation before snapshot: finishMaintenanceLocked starts
				// Core's Run before clearing the flag, so reading in reverse order avoids
				// observing a transient idle gap between maintenance and Run startup.
				pendingActivation = r.activateAfterMaintenance.Load()
				// The short lifecycle gate excludes closed windows without waiting
				// for Host admission/compaction. Unavailable handles use cold state.
				value, snapshotErr := r.snapshot()
				if snapshotErr == nil {
					// Manual compaction can wait for the model before its first
					// durable commit; it already owns the maintenance slot.
					if r.compacting.Load() > 0 && !value.Running {
						value.Maintenance = true
					}
					snapshot = &value
					state = value.State
				}
			}
		default:
		}
	}
	facts, found := metadata[id]
	if metadata != nil && snapshot == nil && !found {
		return view, core.ErrNotFound
	}
	if snapshot == nil && found && facts.Err != nil {
		return view, facts.Err
	}
	if !found || (snapshot != nil && (facts.Version != state.Version || facts.Err != nil)) {
		if snapshot == nil {
			state, err = s.CoreStore.LoadState(ctx, id)
			if err != nil {
				return view, err
			}
		}
		selection, err := s.selectionAtState(ctx, id, state)
		if err != nil {
			return view, err
		}
		facts = core.SessionMetadata{LastRun: state.LastRun, HasPendingApproval: state.HasPendingApproval(), HasUnresolved: len(state.Branch.Unresolved) > 0}
		if err := json.Unmarshal(selection.value, &facts.Selection); err != nil {
			return view, err
		}
		if state.Branch.HeadID != "" {
			facts.HeadTime, err = s.sessionHeadTime(ctx, id, state.RolloutID, state.Branch.HeadID)
			if err != nil {
				return view, err
			}
		}
	}
	if facts.HeadTime.After(view.UpdatedAt) {
		view.UpdatedAt = facts.HeadTime
	}
	view.Selection = facts.Selection
	view.ProfileID, view.Reasoning = view.Selection.ID, view.Selection.Reasoning
	view.ModelAvailable, view.ModelUnavailableReason = modelAvailability(ctx, view.ProfileID)
	attention := facts.HasUnresolved || facts.HasPendingApproval
	if facts.LastRun != nil && facts.LastRun.Status == "failed" {
		view.Error = facts.LastRun.Error
	}
	if snapshot != nil {
		if view.Error == "" {
			view.Error = snapshot.Error
		}
		if snapshot.Running {
			view.Status, view.RunID, view.Error = "running", snapshot.RunID, ""
		} else if pendingActivation && !snapshot.Maintenance && !snapshot.Stopping {
			view.Status, view.Error = "running", ""
		}
		if snapshot.Maintenance {
			view.Status = "compacting"
		}
		if snapshot.Stopping {
			view.Status = "stopping"
		}
	}
	resolved := !facts.HasUnresolved && facts.LastRun != nil && strings.HasPrefix(facts.LastRun.Error, core.ErrOutcomeUnknown.Error())
	if resolved {
		view.Error = ""
	}
	working := snapshot != nil && (snapshot.Running || snapshot.Maintenance || pendingActivation)
	if !working && view.Error == "" && record.BindingID != "" {
		if pauses != nil {
			view.Error = pauses[[2]string{id, record.BindingID}]
			for _, chat := range record.ChatBindings {
				if view.Error != "" {
					break
				}
				view.Error = pauses[[2]string{id, chat.BindingID}]
			}
		} else if view.Error, err = s.imDeliveryError(ctx, id); err != nil {
			return view, err
		}
		attention = attention || view.Error != ""
	}
	if attention || !working && (!view.ModelAvailable || !resolved && (view.Error != "" || facts.LastRun != nil && (facts.LastRun.Status == "failed" || facts.LastRun.Status == "started"))) {
		view.Status = "needs_attention"
	}
	return view, nil
}

// Keep Core's configuration validation and error semantics while reusing the
// state already read for this cold directory entry. This adapter is local to
// the lookup; it does not cache state or configuration across requests.
type configurationStateStore struct {
	core.Store
	id    string
	state core.RuntimeState
	stamp *time.Time
}

func (s configurationStateStore) LoadState(ctx context.Context, id string) (core.RuntimeState, error) {
	if err := ctx.Err(); err != nil {
		return core.RuntimeState{}, err
	}
	if id == s.id {
		return s.state, nil
	}
	return s.Store.LoadState(ctx, id)
}

func (s configurationStateStore) Get(ctx context.Context, rollout, id string) (core.Record, error) {
	record, err := s.Store.Get(ctx, rollout, id)
	if err == nil && s.stamp != nil && rollout == s.state.RolloutID && id == s.state.Branch.ConfigurationID {
		*s.stamp = record.Entry.Time
	}
	return record, err
}

func (s *Service) configurationAtState(ctx context.Context, id string, state core.RuntimeState) (core.Configuration, error) {
	var stamp time.Time
	value, err := core.ReadConfiguration(ctx, configurationStateStore{Store: s.CoreStore, id: id, state: state, stamp: &stamp}, id)
	if err == nil && state.Branch.HeadID == state.Branch.ConfigurationID {
		s.mu.Lock()
		if s.headTimes == nil {
			s.headTimes = map[string]sessionHeadTime{}
		}
		s.headTimes[id] = sessionHeadTime{head: state.Branch.HeadID, time: stamp}
		s.mu.Unlock()
	}
	return value, err
}

// One small immutable selection per Session. Never retain the configuration's
// SystemPrompt or tools. Callers decode their own Selection value so response
// mutation cannot change the memo used by another query or reconciler.
type configurationSelection struct {
	rollout, configuration string
	value                  json.RawMessage
	fingerprint            string
}

func (s *Service) selectionAtState(ctx context.Context, id string, state core.RuntimeState) (configurationSelection, error) {
	s.mu.Lock()
	cached, ok := s.selections[id]
	s.mu.Unlock()
	if ok && core.SupportsFormat(state.FormatVersion) && cached.rollout == state.RolloutID && cached.configuration == state.Branch.ConfigurationID {
		return cached, nil
	}
	configuration, err := s.configurationAtState(ctx, id, state)
	if err != nil {
		return configurationSelection{}, err
	}
	value, err := json.Marshal(configuration.Selection)
	if err != nil {
		return configurationSelection{}, err
	}
	cached = configurationSelection{rollout: state.RolloutID, configuration: state.Branch.ConfigurationID, value: value, fingerprint: digest(configuration.Selection)}
	s.mu.Lock()
	if s.selections == nil {
		s.selections = map[string]configurationSelection{}
	}
	s.selections[id] = cached
	s.mu.Unlock()
	return cached, nil
}

type sessionHeadTime struct {
	head string
	time time.Time
}

// Core exposes complete records rather than a header-only query. Retain only
// one immutable head identity and timestamp per Session, discarding its body
// immediately so an unchanged directory does not decode that body again.
func (s *Service) sessionHeadTime(ctx context.Context, id, rollout, head string) (time.Time, error) {
	s.mu.Lock()
	cached, ok := s.headTimes[id]
	s.mu.Unlock()
	if ok && cached.head == head {
		return cached.time, nil
	}
	record, err := s.CoreStore.Get(ctx, rollout, head)
	if err != nil {
		return time.Time{}, err
	}
	stamp := record.Entry.Time
	s.mu.Lock()
	if s.headTimes == nil {
		s.headTimes = map[string]sessionHeadTime{}
	}
	s.headTimes[id] = sessionHeadTime{head: head, time: stamp}
	s.mu.Unlock()
	return stamp, nil
}
