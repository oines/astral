package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	core "github.com/oines/astral-core"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

func (s *Service) SaveAgent(ctx context.Context, agent *domain.Agent) error {
	if agent.Revision == 0 {
		return s.CreateAgent(ctx, agent)
	}
	return s.UpdateAgent(ctx, agent)
}

func (s *Service) CreateAgent(ctx context.Context, agent *domain.Agent) error {
	if agent.Revision != 0 {
		return domain.Invalid("a new Bot cannot have a revision")
	}
	return s.saveAgent(ctx, agent)
}

func (s *Service) UpdateAgent(ctx context.Context, agent *domain.Agent) error {
	if agent.ID == "" || agent.Revision <= 0 {
		return domain.Invalid("updating a Bot requires its ID and positive revision")
	}
	return s.saveAgent(ctx, agent)
}

func (s *Service) saveAgent(ctx context.Context, agent *domain.Agent) error {
	if agent.Deletion {
		return domain.Invalid("Bot deletion is managed by the delete operation")
	}
	s.agentMu.RLock()
	defer s.agentMu.RUnlock()
	if strings.TrimSpace(agent.Persona) == "" {
		agent.Persona = ""
	}
	if agent.AllowedComputers == nil {
		agent.AllowedComputers = []string{}
	}
	if strings.TrimSpace(agent.Name) == "" {
		return domain.Invalid("Agent name is required")
	}
	if agent.DefaultComputerID != "" && !agent.AllowsComputer(agent.DefaultComputerID) {
		return domain.Invalid("default Computer must be allowed for this Agent")
	}
	var previous domain.Agent
	if agent.Revision > 0 {
		if err := s.Store.Get(ctx, "agents", agent.ID, &previous); err != nil {
			return err
		}
		if previous.Deletion {
			return domain.Missing("Bot", agent.ID)
		}
	}
	if err := s.validateAgentModels(ctx, agent, previous); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, id := range agent.AllowedComputers {
		if seen[id] {
			return domain.Invalid("duplicate allowed Computer")
		}
		seen[id] = true

	}
	if agent.ID == "" {
		agent.ID = domain.ID("agent")
	}
	err := s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var current domain.Agent
		if agent.Revision != 0 {
			if err := tx.Get(ctx, "agents", agent.ID, &current); err != nil {
				return err
			}
			if current.Deletion {
				return domain.Missing("Bot", agent.ID)
			}
			if current.Revision != agent.Revision {
				return domain.Conflict("this record changed; reload it before saving")
			}
		}
		// Legacy references may outlive their search service. They must not
		// block unrelated edits, but a new selection must exist at commit time.
		if agent.SearchProviderID != "" && (agent.Revision == 0 || agent.SearchProviderID != current.SearchProviderID) {
			var search domain.SearchProvider
			if err := tx.Get(ctx, "search", agent.SearchProviderID, &search); err != nil {
				return err
			}
		}
		for _, id := range agent.AllowedComputers {
			var computer domain.Computer
			if err := tx.Get(ctx, "computers", id, &computer); err != nil {
				return err
			}
			if err := computer.CheckAssignment(); err != nil {
				return err
			}
		}
		return tx.Save(ctx, "agents", &agent.Meta, agent)
	})
	if err == nil && s.WorkGraph != nil && previous.WorkGraphDisabled != agent.WorkGraphDisabled {
		s.mu.Lock()
		for _, r := range s.runtimes {
			if r.agentID == agent.ID {
				r.setWorkPolicy(agent)
			}
		}
		s.mu.Unlock()
	}
	if err == nil && s.Hub != nil {
		s.Hub.ReconcileAgentCommands(ctx, agent.ID)
	}
	return err
}

func (r *runtime) syncBusinessConfig(ctx context.Context) error {
	if _, err := r.readableCore(); err != nil {
		return err
	}
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return err
	}
	if record.Deletion != nil {
		return domain.Missing("Session", r.id)
	}
	if err := r.service.agentAvailable(ctx, record.AgentID); err != nil {
		return err
	}
	if r.subagent != nil {
		if err := r.syncSubagentModel(ctx); err != nil {
			return err
		}
		if err := r.service.Store.Get(ctx, "sessions", r.prefixSourceID(), &record); err != nil {
			return err
		}
		if record.Deletion != nil || record.AgentID != r.agentID {
			return domain.Forbidden("subagent prefix source is unavailable")
		}
	}
	if err := r.syncBindingConfig(ctx, record); err != nil {
		return err
	}
	if err := r.syncApplicationTools(ctx, record); err != nil {
		return err
	}
	if err := r.syncMCPConfig(ctx, record); err != nil {
		return err
	}
	if r.workRegistryChanged() {
		if err := r.replaceTools(ctx, record, r.mcpDefinitions, r.applicationTools); err != nil {
			return err
		}
	}
	configuration := r.core.Load().Configuration()
	selection, err := r.service.modelFallbackSelection(ctx, r.id, configuration.Selection)
	if err != nil {
		return err
	}
	if !jsonEqual(configuration.Selection, selection) {
		if err := r.core.Load().SelectModel(ctx, selection); err != nil {
			return err
		}
		configuration.Selection = selection
	}
	definitions := r.configuredTools(record)
	hostPrompt := systemPromptFor(record)
	if configuration.SystemPrompt != hostPrompt || !slices.EqualFunc(configuration.Tools, definitions, sameToolDefinition) {
		configuration.SystemPrompt = hostPrompt
		configuration.Tools = definitions
		if err := r.core.Load().Configure(ctx, configuration); err != nil {
			return err
		}
	}
	return nil
}
func (r *runtime) configuredTools(record domain.Session) []core.ToolDefinition {
	tools := r.hostTools()
	definitions := make([]core.ToolDefinition, 0, len(tools))
	for _, tool := range tools {
		if _, builtin := tool.(sendMessageTool); builtin && record.BindingID == "" {
			continue
		}
		definitions = append(definitions, tool.Definition())
	}
	return definitions
}
func jsonEqual(a, b any) bool { return string(encode(a)) == string(encode(b)) }

// Built-in schemas are already compact JSON. A custom tool can return
// differently formatted JSON, so retain the previous normalization there.
func sameToolDefinition(a, b core.ToolDefinition) bool {
	return a.Name == b.Name && a.Version == b.Version && a.Description == b.Description &&
		a.Sequential == b.Sequential && a.Exclusive == b.Exclusive && a.MayEndRun == b.MayEndRun &&
		(bytes.Equal(a.Parameters, b.Parameters) || jsonEqual(a.Parameters, b.Parameters))
}

// Passive admission can precede Continue after an application update. Compare
// only declarations first: normal deliveries need no execution snapshot or
// configuration write, including while a large tool invocation is in flight.
func (r *runtime) syncIdlePrefix(ctx context.Context) error {
	session, err := r.readableCore()
	if err != nil {
		return err
	}
	if r.workRegistryChanged() {
		snapshot, err := r.snapshot()
		if err != nil || snapshot.Running || snapshot.Maintenance {
			return err
		}
		return r.syncBusinessConfig(ctx)
	}
	registered := map[string]core.ToolDefinition{}
	for _, tool := range r.hostTools() {
		definition := tool.Definition()
		registered[definition.Name] = definition
	}
	for _, saved := range session.Configuration().Tools {
		if definition, found := registered[saved.Name]; !found || !sameToolDefinition(definition, saved) {
			snapshot, err := r.snapshot()
			if err != nil || snapshot.Running || snapshot.Maintenance {
				return err
			}
			return r.syncBusinessConfig(ctx)
		}
	}
	return nil
}

func (s *Service) SelectModel(ctx context.Context, id, profileID string, reasoning ...*core.ReasoningOptions) error {
	selection := core.ModelSelection{ID: profileID}
	if len(reasoning) > 0 {
		selection.Reasoning = reasoning[0]
	}
	return s.selectSubagentModels(ctx, id, selection)
}

func (s *Service) SelectComputer(ctx context.Context, id, computerID, cwd string) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	snapshot, err := r.snapshot()
	if err != nil {
		return err
	}
	if snapshot.Running || snapshot.Maintenance {
		return domain.Conflict("stop the Session before changing its Computer")
	}
	_, err = r.selectComputer(ctx, computerID, cwd, false)
	if err == nil {
		err = r.refreshEnvironment(ctx)
	}
	return err
}

func (r *runtime) selectComputer(ctx context.Context, id, cwd string, requireBinding bool) (domain.ExecutionBinding, error) {
	if err := r.requireRunnable(ctx); err != nil {
		return domain.ExecutionBinding{}, err
	}
	if !r.usesComputers() {
		return domain.ExecutionBinding{}, domain.Offline("Computers disabled")
	}
	hub := r.service.Hub
	if cwd == "" && r.service.options.DescribeComputer != nil {
		env, err := r.computerDefaults(ctx, id)
		if err != nil {
			return domain.ExecutionBinding{}, err
		}
		cwd = env.DefaultCWD
		// Selecting a disconnected, on-demand Computer is passive. Explicit
		// paths and tool calls still require validation on the real device.
		if !requireBinding && hub.AcquireComputer != nil && env.Available != nil && *env.Available {
			var computer domain.Computer
			if err := r.service.Store.Get(ctx, "computers", id, &computer); err != nil {
				return domain.ExecutionBinding{}, err
			}
			if !hub.Status(computer).Online {
				if err := hub.CheckAccess(ctx, domain.ExecutionBinding{AgentID: r.agentID, SessionID: r.id, ComputerID: id}); err != nil {
					return domain.ExecutionBinding{}, err
				}
				if err := validateDefaultCWD(computer, cwd); err != nil {
					return domain.ExecutionBinding{}, err
				}
				return domain.ExecutionBinding{}, r.saveComputerSelection(ctx, id, cwd)
			}
		}
	}
	b, release, err := hub.Acquire(ctx, r.agentID, r.id, id, cwd)
	if release != nil {
		defer release()
	}
	if err != nil {
		return b, err
	}
	return b, r.saveComputerSelection(ctx, b.ComputerID, b.CWD)
}

func (r *runtime) saveComputerSelection(ctx context.Context, id, cwd string) error {
	r.environmentMu.Lock()
	defer r.environmentMu.Unlock()
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return err
	}
	record.ComputerID, record.CWD = id, cwd
	if err := r.service.Store.Save(ctx, "sessions", &record.Meta, &record); err != nil {
		return err
	}
	r.service.notify(r.id)
	return nil
}

func (r *runtime) continueLocked(ctx context.Context) error {
	return r.continueRunLocked(ctx, false)
}

func (r *runtime) continueRunLocked(ctx context.Context, accepted bool) error {
	_, err := r.startRunLocked(ctx, accepted)
	return err
}

func (r *runtime) startRunLocked(ctx context.Context, accepted bool) (*core.Run, error) {
	var refreshPersistence func() context.Context
	if accepted {
		durable := context.WithoutCancel(ctx)
		var cancel context.CancelFunc
		refreshPersistence = func() context.Context {
			if cancel != nil {
				cancel()
			}
			ctx, cancel = context.WithTimeout(durable, 5*time.Second)
			return ctx
		}
		refreshPersistence()
		defer func() { cancel() }()
	}
	if err := r.requireRunnable(ctx); err != nil {
		return nil, err
	}
	snapshot, err := r.snapshot()
	if err != nil {
		return nil, err
	}
	if snapshot.Running || snapshot.Maintenance {
		return nil, core.ErrBusy
	}
	if pending, err := r.service.ModelFallbackPending(ctx, r.id); err != nil {
		return nil, err
	} else if pending {
		return nil, core.ErrBusy
	}
	if err := r.finishInterruptedTools(ctx); err != nil {
		return nil, err
	}
	if err := r.prepareModelFallback(ctx, refreshPersistence); err != nil {
		return nil, err
	}
	if err := r.syncBusinessConfig(ctx); err != nil {
		return nil, errors.Join(err, r.abandonModelFallbackStart(ctx))
	}
	run, err := r.core.Load().Continue(ctx)
	if err == nil {
		r.activateAfterMaintenance.Store(false)
		if admission, ok := ctx.Value(acpPromptKey{}).(*acpPromptAdmission); ok {
			admission.runID = run.ID()
			r.acpRun.Store(run)
		}
		r.observeModelFallbackRun(run)
	} else {
		err = errors.Join(err, r.abandonModelFallbackStart(ctx))
	}
	r.service.notify(r.id)
	return run, err
}

func (s *Service) StopACPRun(ctx context.Context, id, runID string) error {
	r, err := s.openAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	if run := r.acpRun.Load(); run != nil && run.ID() == runID {
		run.Cancel()
	}
	return nil
}

func (s *Service) Continue(ctx context.Context, id string) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	err = r.continueLocked(ctx)
	r.mu.Unlock()
	if err == nil {
		err = s.resumeIMSession(ctx, id)
	}
	return err
}
func (s *Service) Stop(ctx context.Context, id string) error {
	r, err := s.openAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	// Cancel before waiting for admission: an in-flight maintenance operation
	// can need this cancellation to release r.mu. Recheck after locking so a
	// fallback successor admitted in that gap is stopped as well.
	r.core.Load().Cancel()
	r.stopActivity()
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cancelPassiveLocked(nil)
	wakeErr := s.stopWakeSession(ctx, id)
	r.externalInspector, r.externalBatchID = nil, ""
	if err := s.cancelModelFallback(ctx, id); err != nil {
		return errors.Join(wakeErr, err)
	}
	r.core.Load().Cancel()
	r.stopActivity()
	err = s.Store.DeleteMaintenance(ctx, imReplyWatchKind, id)
	s.notify(id)
	return errors.Join(wakeErr, err)
}
func (s *Service) Compact(ctx context.Context, id, instructions string) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	err = r.requireRunnable(ctx)
	if err == nil {
		err = r.syncBusinessConfig(ctx)
	}
	if err == nil {
		r.compacting.Add(1)
		s.directoryRevision.Add(1)
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	completed := false
	defer func() {
		if !completed {
			r.mu.Lock()
			r.compacting.Add(-1)
			s.directoryRevision.Add(1)
			r.finishMaintenanceLocked(s.ctx, false)
			r.mu.Unlock()
		}
	}()
	// Core exposes maintenance state and owns cancellation. The HTTP handler
	// may wait, while the operation is tied to the service rather than its client.
	_, err = r.core.Load().Compact(s.ctx, instructions)
	s.Recall.NotifySession(id)
	r.applyModelPriorityAtRunEnd(s.ctx)
	r.mu.Lock()
	r.compacting.Add(-1)
	completed = true
	r.finishMaintenanceLocked(s.ctx, err == nil)
	r.mu.Unlock()
	s.notify(id)
	s.wakeModelFallback(id)
	if err == nil {
		err = s.resumeIMSession(ctx, id)
	}
	return err
}
func (s *Service) ClearPending(ctx context.Context, id, kind string) error {
	if kind != "steer" && kind != "follow_up" && kind != "all" {
		return domain.Invalid("unknown pending-input kind")
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	// All Host drivers enter under r.mu. Core may consume items meanwhile,
	// but no new driver can enter the checked kinds before the atomic clear.
	session := r.core.Load()
	queued, err := session.PeekQueuedInputs(ctx)
	if err != nil {
		return err
	}
	owner, internal := map[core.InputKind]bool{}, map[core.InputKind]bool{}
	for _, input := range queued {
		if kind != "all" && string(input.Kind) != kind {
			continue
		}
		if _, ok := pendingOwnerMetadata(input); ok {
			owner[input.Kind] = true
		} else {
			internal[input.Kind] = true
		}
	}
	for k := range owner {
		if internal[k] {
			return domain.Conflict("remove queued messages individually while other work is pending")
		}
	}
	switch {
	case owner[core.InputSteer] && owner[core.InputFollowUp]:
		err = session.ClearQueuedInputs(ctx)
	case owner[core.InputSteer]:
		err = session.ClearSteering(ctx)
	case owner[core.InputFollowUp]:
		err = session.ClearFollowUps(ctx)
	default:
		return nil
	}
	if err == nil {
		r.clearPendingActivationIfQueueEmptyLocked()
	}
	s.notify(id)
	return err
}
func (s *Service) DecideApproval(ctx context.Context, id, approvalID string, decision core.ApprovalDecision) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	err = r.core.Load().DecideApproval(ctx, approvalID, decision)
	s.notify(id)
	return err
}

func (s *Service) Fork(ctx context.Context, id, head, title, newID string) (domain.Session, error) {
	unlockTree, err := s.lockSessionTree(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	defer unlockTree()
	var source domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &source); err != nil {
		return domain.Session{}, err
	}
	release, err := s.LockAgent(ctx, source.AgentID)
	if err != nil {
		return domain.Session{}, err
	}
	defer release()
	parent, err := s.openAcquired(ctx, id)
	if err != nil {
		return domain.Session{}, err
	}
	defer parent.releaseRuntime()
	parent.mu.Lock()
	defer parent.mu.Unlock()
	var record domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return record, err
	}
	if record.Deletion != nil {
		return record, domain.Missing("Session", id)
	}
	if record.SubagentParentID != "" {
		return record, domain.Forbidden("subagent history is read-only; its parent manages delegation")
	}
	if newID == "" {
		return record, domain.Invalid("a stable target Session ID is required for Fork retries")
	}
	var existing domain.Session
	if found := s.Store.Get(ctx, "sessions", newID, &existing); found == nil {
		if existing.ParentSessionID != id || existing.ForkEntryID != head {
			return existing, domain.Conflict("Fork target already belongs to another request")
		}
		return existing, nil
	} else if !domain.IsMissing(found) {
		return record, found
	}
	record.Meta = domain.Meta{ID: newID}
	record.Source, record.ConversationID, record.BindingID, record.ChannelPlatform = "web", "", "", ""
	record.Pinned, record.Archived = false, false
	record.ParentSessionID, record.ForkEntryID = id, head
	if record.ComputerID != "" {
		var comp domain.Computer
		if err := s.Store.Get(ctx, "computers", record.ComputerID, &comp); err == nil && comp.Temporary {
			record.ComputerID, record.CWD = "", ""
		}
	}
	record.TitleSource = domain.TitleManual
	if strings.TrimSpace(title) != "" {
		record.Title = title
	} else {
		record.Title += " · fork"
	}
	child, err := parent.core.Load().Fork(ctx, head, core.ForkOptions{ID: newID, Mode: core.ForkDetached})
	if err != nil {
		return record, err
	}
	if err = child.Close(ctx); err != nil {
		return record, err
	}
	if err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := availableAgent(ctx, tx, record.AgentID); err != nil {
			return err
		}
		return tx.Save(ctx, "sessions", &record.Meta, &record)
	}); err != nil {
		return record, err
	}
	s.notify(record.ID)
	return record, nil
}

// SaveSessionPresentation changes presentation fields for the Owner.
func (s *Service) SaveSessionPresentation(ctx context.Context, id string, title *string, pinned, archived, private *bool) error {
	return s.saveSessionPresentation(ctx, "", id, title, pinned, archived, private)
}

// SaveAgentSessionPresentation exposes title and archive actions within one Bot.
// Check ownership before opening a runtime so foreign Sessions stay untouched.
func (s *Service) SaveAgentSessionPresentation(ctx context.Context, agentID, id string, title *string, archived *bool) error {
	if agentID == "" {
		return domain.Invalid("Bot identity is required")
	}
	return s.saveSessionPresentation(ctx, agentID, id, title, nil, archived, nil)
}

func (s *Service) saveSessionPresentation(ctx context.Context, agentID, id string, title *string, pinned, archived, private *bool) error {
	if archived != nil {
		err := s.archiveSession(ctx, agentID, id, title, pinned, archived, private)
		if err == nil && *archived {
			return s.CleanupSessionTemporaryComputers(ctx, id)
		}
		return err
	}
	if agentID != "" {
		var record domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
			return err
		}
		if record.AgentID != agentID {
			return domain.Forbidden("Session belongs to another Bot")
		}
		if err := persistence.CheckSessionAccess(ctx, record); err != nil {
			return err
		}
		if record.SubagentParentID != "" {
			return domain.Forbidden("subagents are managed through agent_control")
		}
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	var record domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return err
	}
	if record.Deletion != nil {
		return domain.Missing("Session", id)
	}
	if err := persistence.CheckSessionAccess(ctx, record); err != nil {
		return err
	}
	if err := persistence.CheckSessionRunnable(ctx, record, s.Store); err != nil {
		return err
	}
	if title != nil {
		if record.BindingID != "" {
			return domain.Conflict("a bound Session uses the chat's title")
		}
		if strings.TrimSpace(*title) == "" {
			return domain.Invalid("title cannot be empty")
		}
		record.Title = *title
		record.TitleSource = domain.TitleManual
	}
	if pinned != nil {
		record.Pinned = *pinned
	}
	if private != nil {
		record.Private = *private
	}
	err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		if err := tx.Save(ctx, "sessions", &record.Meta, &record); err != nil {
			return err
		}
		if private == nil {
			return nil
		}
		rows, err := tx.List(ctx, "sessions")
		if err != nil {
			return err
		}
		owned := map[string]bool{id: true}
		remaining := make([]domain.Session, 0, len(rows))
		for _, row := range rows {
			var child domain.Session
			if err = json.Unmarshal(row.Data, &child); err != nil {
				return err
			}
			if child.AgentID == record.AgentID && child.Deletion == nil && child.SubagentParentID != "" {
				remaining = append(remaining, child)
			}
		}
		for len(remaining) > 0 {
			next := remaining[:0]
			changed := false
			for _, child := range remaining {
				if !owned[child.SubagentParentID] {
					next = append(next, child)
					continue
				}
				owned[child.ID] = true
				changed = true
				if child.Private != record.Private {
					child.Private = record.Private
					if err := tx.Save(ctx, "sessions", &child.Meta, &child); err != nil {
						return err
					}
				}
			}
			if !changed {
				break
			}
			remaining = next
		}
		return nil
	})
	s.notify(id)
	return err
}
