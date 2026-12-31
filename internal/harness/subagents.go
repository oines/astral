package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/workgraph"
)

const identityKind = "astral.identity"
const subagentUpdateKind = "astral.subagent"
const maxSubagentDepth = 1
const delegationWorkVersion = "astral-4"

type subagentSettings struct {
	domain.Meta
	// Legacy records may contain a full Configuration and MessageTool. Decode
	// only the mutable selection; every new request uses the shared root source.
	Configuration       subagentConfiguration `json:"configuration"`
	InheritContext      bool                  `json:"inherit_context"`
	ForkEntryID         string                `json:"fork_entry_id,omitempty"`
	Task                string                `json:"task"`
	WorkID              string                `json:"work_id,omitempty"`
	SpawnDigest         string                `json:"spawn_digest,omitempty"`
	Started             bool                  `json:"started"`
	ArchiveStoppedRunID string                `json:"archive_stopped_run_id,omitempty"`
}

type subagentConfiguration struct {
	Selection core.ModelSelection `json:"selection"`
}

type SpawnAgentInput struct {
	WorkTitle      string                 `json:"work_title,omitempty"`
	Refs           []string               `json:"refs,omitempty"`
	Name           string                 `json:"name,omitempty"`
	Task           string                 `json:"task"`
	InheritContext bool                   `json:"inherit_context,omitempty"`
	Model          string                 `json:"model,omitempty"`
	Reasoning      *core.ReasoningOptions `json:"reasoning,omitempty"`
	ComputerID     string                 `json:"computer_id,omitempty"`
}
type AgentControlInput struct {
	WorkTitle string                 `json:"work_title,omitempty"`
	Refs      []string               `json:"refs,omitempty"`
	AgentID   string                 `json:"agent_id,omitempty"`
	Input     string                 `json:"input,omitempty"`
	Signal    string                 `json:"signal,omitempty"`
	Model     string                 `json:"model,omitempty"`
	Reasoning *core.ReasoningOptions `json:"reasoning,omitempty"`
}
type SubagentView struct {
	WorkTitle       string              `json:"work_title,omitempty"`
	WorkID          string              `json:"work_id,omitempty"`
	SessionID       string              `json:"session_id"`
	ParentSessionID string              `json:"parent_session_id"`
	Title           string              `json:"title"`
	Name            string              `json:"name"`
	Selection       core.ModelSelection `json:"selection"`
	Status          string              `json:"status"`
	Error           string              `json:"error,omitempty"`
}

// Build both schemas once. Graph-disabled sessions retain their original
// parameter set and descriptions.
func delegationSchemas(properties map[string]map[string]any, graphDescriptions map[string]string, spawn bool) (json.RawMessage, json.RawMessage) {
	params := map[string]any{"type": "object", "properties": properties, "additionalProperties": false}
	if spawn {
		params["required"] = []string{"task"}
	}
	plain := encode(params)
	// Match spawn_agent: an empty model string keeps the current selection.
	delete(properties["model"], "minLength")
	for name, field := range properties {
		field["description"] = graphDescriptions[name]
	}
	properties["work_title"] = workStringSchema(graphDescriptions["work_title"])
	properties["refs"] = workIDsSchema(graphDescriptions["refs"])
	return plain, encode(params)
}

type spawnAgentTool struct{ runtime *runtime }

var spawnAgentToolParams, spawnAgentToolWorkParams = delegationSchemas(map[string]map[string]any{
	"name":            {"type": "string", "maxLength": 100, "description": "Always give a short, stable role name in the user's language."},
	"task":            {"type": "string", "minLength": 1, "description": "Give the task, constraints and expected result. Include any new instructions from this turn."},
	"inherit_context": {"type": "boolean", "description": "Defaults to false. Set true to copy history up to the message before this tool batch. The assistant message issuing these calls and all results from this batch are excluded."},
	"model":           {"type": "string", "description": "Omit model and reasoning to inherit the parent's active model and reasoning. To override, use a profile id from GET /v1/models. current_model.id identifies the upstream model."},
	"reasoning":       subagentReasoningSchema(),
	"computer_id":     {"type": "string", "description": "Defaults to the current Computer and working directory. A different Computer starts in its own default directory."},
}, map[string]string{
	"name":            "A short, stable role name in the user's language.",
	"task":            "Give the goal, essential context, constraints and expected result. Include applicable user instructions. Leave room for independent judgment.",
	"work_title":      "Optional. Give a direction worth resuming a short, natural title in the user's language. Name its purpose. Omit for routine execution and one-off checks.",
	"refs":            "Only with work_title. Cite confirmed work or evidence IDs that motivated this direction.",
	"inherit_context": "Default false. Set true to copy parent history up to the message before this tool batch. The batch and its results are excluded.",
	"model":           "Omit model and reasoning to inherit the parent's active settings. To override, use a profile ID from GET /v1/models. current_model.id identifies the underlying model.",
	"reasoning":       "Requires model. Use reasoning_controls from GET /v1/models. Omit for profile defaults or pass {} for API defaults.",
	"computer_id":     "Defaults to the current Computer and working directory. Another Computer starts in its default directory.",
}, true)

func (t spawnAgentTool) Definition() core.ToolDefinition {
	definition := core.ToolDefinition{
		Name: "spawn_agent", Version: "astral-2",
		Description: "Start a persistent subagent asynchronously. A queued result confirms creation. Use the returned session_id as agent_control.agent_id for follow-ups.",
		Parameters:  spawnAgentToolParams,
	}
	if t.runtime.registersWorkGraph() {
		definition.Version = delegationWorkVersion
		definition.Parameters = spawnAgentToolWorkParams
		definition.Description = `Start a persistent subagent asynchronously. Queued confirms creation. Use session_id for follow-ups via agent_control.

By default, delegation creates no graph entry. Providing work_title creates one and returns work_id.`
	}
	definition.Parameters = slices.Clone(definition.Parameters)
	return definition
}
func (t spawnAgentTool) Execute(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
	var input SpawnAgentInput
	if err := json.Unmarshal(inv.Call.Arguments, &input); err != nil {
		return core.ToolExecution{}, notExecuted("invalid_subagent", err)
	}
	result, err := t.runtime.service.spawnSubagent(ctx, t.runtime, inv, input)
	if err != nil {
		return core.ToolExecution{}, notExecuted("subagent_creation", err)
	}
	return subagentToolResult(result), nil
}

type agentControlTool struct{ runtime *runtime }

var agentControlToolParams, agentControlToolWorkParams = delegationSchemas(map[string]map[string]any{
	"agent_id":  {"type": "string", "description": "Use the child's session_id from spawn_agent or its report."},
	"input":     {"type": "string", "minLength": 1, "description": "Send a new instruction. It steers an active run or resumes an idle session."},
	"model":     {"type": "string", "minLength": 1, "description": "Omit to keep this child's selection. A profile id from GET /v1/models changes only this child, before any new input. Changing it alone starts no work. Requests already in flight keep their original model."},
	"reasoning": subagentReasoningSchema(),
	"signal":    {"type": "string", "enum": []string{"stop", "delete"}, "description": "stop interrupts the current run and preserves history. delete permanently removes the child and its descendants. Use either signal with agent_id alone."},
}, map[string]string{
	"agent_id":   "The child's session_id from spawn_agent or its report.",
	"input":      "Steer an active run or resume an idle session.",
	"work_title": "With input, creates a new work item and returns work_id. Give it a short, natural title in the user's language. Omit for follow-ups and routine steps.",
	"refs":       "Only with work_title. Cite the work or evidence that prompted the new assignment.",
	"model":      "Omit to keep the child's settings. A profile ID from GET /v1/models changes this child before new input. Existing requests keep their model. A change alone starts no work.",
	"reasoning":  "Requires model. Use reasoning_controls from GET /v1/models. Omit for profile defaults or pass {} for API defaults.",
	"signal":     "Use with agent_id alone. stop interrupts the run and preserves history. delete permanently removes the child session and its descendants.",
}, false)

func (t agentControlTool) Definition() core.ToolDefinition {
	definition := core.ToolDefinition{
		Name: "agent_control", Version: "astral-2",
		Description: "To continue work, pass agent_id and input. Pass agent_id alone to inspect one direct child, or {} to list them. The returned selection is the saved configuration and may differ from the active fallback model.",
		Parameters:  agentControlToolParams,
	}
	if t.runtime.registersWorkGraph() {
		definition.Version = delegationWorkVersion
		definition.Parameters = agentControlToolWorkParams
		definition.Description = `Inspect or control a direct child. Use {} to list children or agent_id alone to inspect one. The saved selection may differ from the active fallback model.

For follow-ups, send agent_id and input. Only add work_title to start a distinct assignment worth keeping in the graph.`
	}
	definition.Parameters = slices.Clone(definition.Parameters)
	return definition
}

func subagentReasoningSchema() map[string]any {
	return map[string]any{"type": "object", "description": "Requires model. Use a reasoning_controls option from GET /v1/models when available. Omit for the profile defaults or pass {} for API defaults.", "properties": map[string]any{
		"enabled":       map[string]any{"type": "boolean"},
		"effort":        map[string]any{"type": "string"},
		"budget_tokens": map[string]any{"type": "integer", "minimum": 0},
	}, "additionalProperties": false}
}

func (t agentControlTool) Execute(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
	var input AgentControlInput
	if err := json.Unmarshal(inv.Call.Arguments, &input); err != nil {
		return core.ToolExecution{}, notExecuted("invalid_subagent", err)
	}
	if !t.runtime.usesWorkGraph() && (input.WorkTitle != "" || input.Refs != nil) {
		return core.ToolExecution{}, notExecuted("invalid_subagent", domain.Invalid("Use only arguments listed in the current tool definition."))
	}
	result, err := t.runtime.service.controlSubagent(ctx, t.runtime.id, inv.ExecutionID, input)
	if err != nil {
		return core.ToolExecution{}, notExecuted("subagent_control", err)
	}
	return subagentToolResult(result), nil
}

func subagentToolResult(result any) core.ToolExecution {
	// Shadow the legacy title alias only in model content. Keep the original
	// client receipt intact, even for old sessions with an empty title.
	type modelView struct {
		*SubagentView
		Title *string `json:"title,omitempty"`
	}
	switch v := result.(type) {
	case SubagentView:
		return resultJSONWithDetails(modelView{SubagentView: &v}, result)
	case []SubagentView:
		content := make([]modelView, len(v))
		for i := range content {
			content[i].SubagentView = &v[i]
		}
		return resultJSONWithDetails(content, result)
	default:
		return resultJSON(result) // deletion receipt
	}
}

func (s *Service) subagentRecord(ctx context.Context, parent, id string) (domain.Session, error) {
	return s.ownedSubagentRecord(ctx, parent, id, false)
}

func (s *Service) ownedSubagentRecord(ctx context.Context, parent, id string, allowDeleting bool) (domain.Session, error) {
	var record domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return record, err
	}
	if record.SubagentParentID != parent {
		return record, domain.Forbidden("only a direct parent can manage this subagent")
	}
	if record.Deletion != nil && !allowDeleting {
		return record, domain.Missing("Session", id)
	}
	var owner domain.Session
	if err := s.Store.Get(ctx, "sessions", parent, &owner); err != nil {
		return record, err
	}
	if owner.Deletion != nil || owner.AgentID != record.AgentID {
		return record, domain.Forbidden("subagent parent is unavailable")
	}
	return record, nil
}
func (s *Service) subagentView(ctx context.Context, record domain.Session) (SubagentView, error) {
	view, err := s.View(ctx, record.ID)
	if err != nil {
		return SubagentView{}, err
	}
	var settings subagentSettings
	if err = s.Store.Get(ctx, "subagent_settings", record.ID, &settings); err != nil {
		return SubagentView{}, err
	}
	return SubagentView{SessionID: record.ID, ParentSessionID: record.SubagentParentID, Title: record.Title, Name: record.Title, Selection: settings.Configuration.Selection, Status: view.Status, Error: view.Error}, nil
}

func (s *Service) spawnSubagent(ctx context.Context, parent *runtime, inv core.Invocation, input SpawnAgentInput) (SubagentView, error) {
	if strings.TrimSpace(input.Task) == "" {
		return SubagentView{}, domain.Invalid("subagent task is required")
	}
	if input.Model == "" && input.Reasoning != nil {
		return SubagentView{}, domain.Invalid("reasoning requires an explicit model")
	}
	if !parent.usesWorkGraph() && (input.WorkTitle != "" || input.Refs != nil) {
		return SubagentView{}, domain.Invalid("Use only arguments listed in the current tool definition.")
	}
	if input.WorkTitle != "" && strings.TrimSpace(input.WorkTitle) == "" {
		return SubagentView{}, domain.Invalid("a work title must contain text")
	}
	unlockTree, err := s.lockSessionTree(ctx, parent.id)
	if err != nil {
		return SubagentView{}, err
	}
	defer unlockTree()
	var source domain.Session
	if err := s.Store.Get(ctx, "sessions", parent.id, &source); err != nil {
		return SubagentView{}, err
	}
	if err := persistence.CheckSessionRunnable(ctx, source, s.Store); err != nil {
		return SubagentView{}, err
	}
	release, err := s.LockAgent(ctx, source.AgentID)
	if err != nil {
		return SubagentView{}, err
	}
	defer release()
	if err := s.reconcileSessionModelChangesLocked(ctx, source); err != nil {
		return SubagentView{}, err
	}
	if err := s.applyPendingAgentModelPriorityLocked(ctx, source); err != nil {
		return SubagentView{}, err
	}
	id := "session_subagent_" + digest([]string{parent.id, inv.ExecutionID})[:32]
	var existing domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &existing); err == nil {
		if existing.SubagentParentID != parent.id || existing.Deletion != nil {
			return SubagentView{}, domain.Conflict("subagent identity is unavailable")
		}
		view, err := s.subagentView(ctx, existing)
		if err == nil && parent.usesWorkGraph() {
			var original subagentSettings
			if err := s.Store.Get(ctx, "subagent_settings", id, &original); err != nil {
				return SubagentView{}, err
			}
			if original.SpawnDigest != "" && original.SpawnDigest != digest(input) {
				return SubagentView{}, domain.Conflict("delegation ID was already used for different content")
			}
			view.WorkID = original.WorkID
			if original.WorkID != "" {
				view.WorkTitle = input.WorkTitle
			}
		}
		return view, err
	} else if !domain.IsMissing(err) {
		return SubagentView{}, err
	}
	// A previously committed v3 call may have refs and no work_title.
	// Honor its original receipt above, but reject new ambiguous calls.
	if input.WorkTitle == "" && input.Refs != nil {
		return SubagentView{}, domain.Invalid("omit refs for routine work or supply work_title to record a direction")
	}
	depth := 0
	for ancestor := source; ; {
		if ancestor.Deletion != nil {
			return SubagentView{}, domain.Conflict("this subagent tree is being deleted")
		}
		if ancestor.SubagentParentID == "" {
			break
		}
		depth++
		if depth >= maxSubagentDepth {
			return SubagentView{}, domain.Conflict("subagent depth limit reached: only root -> subagent is allowed; subagents cannot spawn further agents")
		}
		var next domain.Session
		if err = s.Store.Get(ctx, "sessions", ancestor.SubagentParentID, &next); err != nil {
			return SubagentView{}, err
		}
		ancestor = next
	}
	selected, err := s.selectionAtState(ctx, parent.id, parent.core.Load().State())
	if err != nil {
		return SubagentView{}, err
	}
	var configuration subagentConfiguration
	if err = json.Unmarshal(selected.value, &configuration.Selection); err != nil {
		return SubagentView{}, err
	}
	if parent.subagent != nil {
		settings, err := s.childMetadata(ctx, parent.id)
		if err != nil {
			return SubagentView{}, err
		}
		if err = json.Unmarshal(settings.selection, &configuration.Selection); err != nil {
			return SubagentView{}, err
		}
	}
	forkHead := parent.core.Load().Head()
	if inv.AssistantID != "" {
		state := parent.core.Load().State()
		assistant, readErr := s.CoreStore.Get(ctx, state.RolloutID, inv.AssistantID)
		if readErr != nil {
			return SubagentView{}, readErr
		}
		forkHead = assistant.Entry.ParentID
	}
	if input.Model != "" {
		configuration.Selection = core.ModelSelection{ID: input.Model, Reasoning: input.Reasoning}
		if _, err = s.Models.ResolveSelection(ctx, configuration.Selection); err != nil {
			return SubagentView{}, err
		}
	}
	computerID, cwd := source.ComputerID, source.CWD
	if input.ComputerID != "" && input.ComputerID != computerID {
		computerID, cwd = input.ComputerID, ""
	}
	if computerID != "" {
		var agent domain.Agent
		if err = s.Store.Get(ctx, "agents", source.AgentID, &agent); err != nil {
			return SubagentView{}, err
		}
		var computer domain.Computer
		if err = s.Store.Get(ctx, "computers", computerID, &computer); err != nil {
			return SubagentView{}, domain.Forbidden("Computer is not allowed for this Bot")
		}
		if !domain.ComputerAllowedForSession(agent, source, computer) {
			return SubagentView{}, domain.Forbidden("Computer is not allowed for this Session")
		}
	}
	title := strings.TrimSpace(input.Name)
	if len([]rune(title)) > 100 {
		return SubagentView{}, domain.Invalid("subagent name must be at most 100 characters")
	}
	for _, char := range title {
		if unicode.IsControl(char) {
			return SubagentView{}, domain.Invalid("subagent name must be a single line without control characters")
		}
	}
	if title == "" {
		records, err := s.Store.List(ctx, "sessions")
		if err != nil {
			return SubagentView{}, err
		}
		usedNames := map[string]bool{}
		for _, row := range records {
			var existing domain.Session
			if err = json.Unmarshal(row.Data, &existing); err != nil {
				return SubagentView{}, err
			}
			if existing.AgentID == source.AgentID && existing.SubagentParentID != "" {
				usedNames[existing.Title] = true
			}
		}
		codes := []string{"松塔", "海鸥", "北斗", "云杉", "青石", "远帆", "白鹭", "山雀"}
		for {
			token := domain.ID("agent")
			title = codes[int(token[len(token)-1])%len(codes)] + "-" + strings.ToUpper(token[len(token)-6:])
			if !usedNames[title] {
				break
			}
		}
	}
	record := domain.Session{Meta: domain.Meta{ID: id}, AgentID: source.AgentID, Title: title, TitleSource: domain.TitleManual, Source: "subagent", SubagentParentID: source.ID, ComputerID: computerID, CWD: cwd, Private: source.Private}
	settings := subagentSettings{Meta: domain.Meta{ID: id}, Configuration: configuration, InheritContext: input.InheritContext, ForkEntryID: forkHead, Task: input.Task}
	if settings.InheritContext && forkHead == "" {
		return SubagentView{}, domain.Conflict("no committed parent history is available to fork")
	}
	if parent.usesWorkGraph() {
		// Text reports remain independently citable even when the assignment
		// needs no work item. Establish the parent source cursor before launch.
		if err := parent.prepareWorkSources(ctx, input.Refs...); err != nil {
			return SubagentView{}, err
		}
		settings.SpawnDigest = digest(input)
	}
	err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var current domain.Session
		if err := tx.Get(ctx, "sessions", source.ID, &current); err != nil {
			return err
		}
		if current.Deletion != nil {
			return domain.Conflict("parent Session is being deleted")
		}
		record.Private = current.Private
		if err := availableAgent(ctx, tx, source.AgentID); err != nil {
			return err
		}
		if err := tx.Save(ctx, "sessions", &record.Meta, &record); err != nil {
			return err
		}
		if input.WorkTitle != "" {
			workID, err := s.WorkGraph.Delegate(ctx, tx, source.AgentID, parent.id, inv.ExecutionID, id, "subagent_initial_"+id, input.WorkTitle, input.Refs)
			if err != nil {
				return err
			}
			settings.WorkID = workID
		}
		return tx.Save(ctx, "subagent_settings", &settings.Meta, &settings)
	})
	if err != nil {
		return SubagentView{}, err
	}
	// The durable creation is the tool result. Initialization and the first Run
	// are reconciled asynchronously, including after a crash before this signal.
	s.notify(id)
	s.wakeSubagents(id)
	return SubagentView{SessionID: id, ParentSessionID: source.ID, Title: title, Name: title, Selection: configuration.Selection, Status: "queued", WorkID: settings.WorkID, WorkTitle: input.WorkTitle}, nil
}

func (s *Service) controlSubagent(ctx context.Context, parent, execution string, input AgentControlInput) (any, error) {
	if input.WorkTitle != "" || input.Refs != nil {
		if s.WorkGraph == nil || input.AgentID == "" || strings.TrimSpace(input.Input) == "" || strings.TrimSpace(input.WorkTitle) == "" {
			return nil, domain.Invalid("omit refs for a follow-up or provide agent_id, input and work_title for a new work item")
		}
	}
	if input.Model == "" && input.Reasoning != nil {
		return nil, domain.Invalid("reasoning requires an explicit model")
	}
	if input.AgentID == "" {
		if input.Input != "" || input.Signal != "" || input.Model != "" {
			return nil, domain.Invalid("agent_id is required")
		}
		records, err := s.Store.List(ctx, "sessions")
		if err != nil {
			return nil, err
		}
		result := []SubagentView{}
		for _, row := range records {
			var v domain.Session
			if err = json.Unmarshal(row.Data, &v); err != nil {
				return nil, err
			}
			if v.SubagentParentID == parent && v.Deletion == nil {
				view, e := s.subagentView(ctx, v)
				if e != nil {
					return nil, e
				}
				result = append(result, view)
			}
		}
		return result, nil
	}
	if input.Signal != "" && (input.Input != "" || input.Model != "") {
		return nil, domain.Invalid("choose signal or input/selection")
	}
	record, err := s.ownedSubagentRecord(ctx, parent, input.AgentID, input.Signal == "delete")
	if err != nil {
		return nil, err
	}
	if input.Input != "" || input.Model != "" {
		if err := s.requireRunnable(ctx, parent); err != nil {
			return nil, err
		}
		if err := persistence.CheckSessionRunnable(ctx, record, s.Store); err != nil {
			return nil, err
		}
	}
	if input.WorkTitle != "" {
		if err := s.workSources.sync(ctx, parent, true, input.Refs...); err != nil {
			return nil, err
		}
		if _, err := s.WorkGraph.ValidateRefs(ctx, record.AgentID, parent, input.Refs); err != nil {
			return nil, err
		}
	}
	if input.Model != "" {
		if err = s.selectDirectSubagentModel(ctx, parent, record.ID, core.ModelSelection{ID: input.Model, Reasoning: input.Reasoning}); err != nil {
			return nil, err
		}
	}
	switch input.Signal {
	case "":
		if input.Input != "" {
			r, err := s.openAcquired(ctx, record.ID)
			if err != nil {
				return nil, err
			}
			defer r.releaseRuntime()
			r.mu.Lock()
			defer r.mu.Unlock()
			if err = r.startSubagentLocked(ctx); err != nil {
				return nil, err
			}
			activation := subagentActivation{Input: core.Input{ID: "subagent_instruction_" + execution, Digest: digest(input)}}
			var workID string
			if input.WorkTitle != "" {
				// A child created before the graph was enabled has no
				// checkpoint yet. Establish it before admitting new work.
				if r.usesWorkGraph() {
					if err := r.prepareWorkSources(ctx); err != nil {
						return nil, err
					}
				}
				if _, _, err = r.existingReceipt(ctx, activation.Input.ID, activation.Input.Digest); err != nil {
					return nil, err
				}
				err = s.Store.Update(ctx, func(tx *persistence.Tx) error {
					var addErr error
					workID, addErr = s.WorkGraph.Delegate(ctx, tx, record.AgentID, parent, execution, record.ID, activation.Input.ID, input.WorkTitle, input.Refs)
					if addErr != nil {
						return addErr
					}
					activation.Input.Message = r.subagentInstruction(input.Input, parent, workID)
					return tx.SaveMaintenance(ctx, "subagent_activation", record.ID, "running", activation)
				})
			} else {
				activation.Input.Message = r.subagentInstruction(input.Input, parent, "")
				err = s.Store.SaveMaintenance(ctx, "subagent_activation", record.ID, "running", activation)
			}
			if err != nil {
				return nil, err
			}
			err = r.activateSubagentLocked(ctx, &activation)
			if err != nil {
				return nil, err
			}
			status := "queued"
			snapshot, snapshotErr := r.snapshot()
			if snapshotErr != nil {
				return nil, snapshotErr
			}
			if snapshot.Running {
				status = "running"
			}
			var settings subagentSettings
			if err = s.Store.Get(ctx, "subagent_settings", record.ID, &settings); err != nil {
				return nil, err
			}
			return SubagentView{SessionID: record.ID, ParentSessionID: parent, Title: record.Title, Name: record.Title, Selection: settings.Configuration.Selection, Status: status, WorkID: workID, WorkTitle: input.WorkTitle}, nil
		}
	case "stop":
		if err = s.Stop(ctx, record.ID); err != nil {
			return nil, err
		}
	case "delete":
		if err = s.deleteSubagent(ctx, parent, record.ID); err != nil {
			return nil, err
		}
		return map[string]any{"session_id": record.ID, "deleted": true}, nil
	default:
		return nil, domain.Invalid("unknown subagent signal")
	}
	return s.subagentView(ctx, record)
}

const rootCommunication = `Before substantial work, briefly explain your approach.

Keep the user informed as you work. Share meaningful discoveries, decisions, blockers and changes of direction, roughly every 2–3 tool steps when useful.

Explain why they matter and what you plan to do next. If work remains, share your progress alongside your next tool call. Text alone may end your run.`

const rootCoordinationInstructions = `Stay responsive to the user. Proactively delegate long, independent or parallel work at any stage. Give each subagent an actionable task. Use inherit_context to hand over work in progress.

Continue your own useful work. When none remains, end your run and let completion notifications bring you back. Never poll, sleep or ask subagents to wait just to keep a run alive. Reuse subagents through agent_control.`

const reportFindings = "Explain what you found, why it matters, and what remains uncertain. Include supporting evidence"

const subagentCoordinationInstructions = `Work only for your direct parent. Your output goes to them automatically. Report in text. You do not need to produce Intelligent UI. Do not contact the user, use IM messaging tools or delegate further.

Before substantial work, briefly state your approach. Report meaningful findings, milestones, blockers and changes of plan as you go, roughly every 2–3 tool steps when useful. Include progress with your next tool call if work remains. Text alone may end your run.

Continue without awaiting acknowledgment. You may wait for your own operations and run bounded checks. Never poll or sleep just to stay active.

` + reportFindings + `.

If blocked, state what you completed, what prevents progress and what you need. Then end your run without further calls. Your parent can resume this session.`

const ownOutcome = "Stay responsive to the user. Own the outcome."
const integrateFindings = "Consider what the findings reveal together. Verify the result. Keep decisions that change future work and cite what shaped them."
const soloWorkInstructions = ownOutcome + personaSeparator + integrateFindings

const rootWorkInstructions = ownOutcome + personaSeparator + `Delegate long, independent or parallel work proactively. Ask for help framing a problem as well as solving it.

Use work_title only for directions worth resuming. For related branches, reuse or establish a shared goal and cite it in refs. In spawn_agent and agent_control, pair refs with work_title. If the connection becomes clear later, group the work then.` + personaSeparator + integrateFindings + personaSeparator + `Reuse subagents through agent_control. Keep working while you can. When only pending reports can help, end your run and let completion notifications bring you back. Never poll, sleep or ask others to wait just to stay active.`

const childWorkInstructions = `Work for your direct parent. Report in text. Your output reaches them automatically. Do not contact the user, use IM messaging tools or delegate further.

An assignment with a work_id is already recorded. Cite it in refs for lasting findings.

Without a work_id, report discoveries to your parent and let them decide what to keep.

Flag evidence that challenges the approach. Briefly state your plan before substantial work. Share useful progress roughly every 2–3 tool calls. If work remains, report alongside your next call. Text alone may end your run.

Continue without awaiting acknowledgment. Wait only for your own operations or bounded checks.

` + reportFindings + ` and cite relevant work when helpful.

If blocked, say what remains and what you need. Then end your run.`

// Each distinct role prompt gets a new revision so existing sessions pick
// it up once, including when a Host changes the available capabilities.
func (r *runtime) coordination(parentID string) (int, string) {
	if parentID != "" {
		if r.usesWorkGraph() {
			return 17, childWorkInstructions
		}
		return 16, subagentCoordinationInstructions
	}
	if r.usesSubagents() {
		if r.usesWorkGraph() {
			return 13, rootWorkInstructions + personaSeparator + rootCommunication
		}
		return 12, rootCoordinationInstructions + personaSeparator + rootCommunication
	}
	if r.usesWorkGraph() {
		return 11, soloWorkInstructions + personaSeparator + rootCommunication
	}
	return 10, rootCommunication
}

type identityMetadata struct {
	SessionID    string `json:"session_id"`
	ParentID     string `json:"parent_session_id,omitempty"`
	CompactionID string `json:"compaction_id,omitempty"`
	Revision     int    `json:"revision,omitempty"`
}

func (r *runtime) identityContext(ctx context.Context, boundary core.ContextBoundary) ([]core.Message, error) {
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return nil, err
	}
	revision, instructions := r.coordination(record.SubagentParentID)
	for i := len(boundary.Context.Request.Messages) - 1; i >= 0; i-- {
		message := boundary.Context.Request.Messages[i]
		if message.ContextKind != identityKind {
			continue
		}
		var metadata identityMetadata
		if json.Unmarshal(message.Metadata, &metadata) == nil && metadata.SessionID == r.id && metadata.ParentID == record.SubagentParentID {
			if metadata.Revision == revision && (boundary.CompactionID == "" || metadata.CompactionID == boundary.CompactionID) {
				return nil, nil
			}
			break
		}
	}
	metadata := identityMetadata{SessionID: r.id, ParentID: record.SubagentParentID, CompactionID: boundary.CompactionID, Revision: revision}
	text := sessionIdentityHeading + " " + r.id
	if record.SubagentParentID != "" {
		text += "\nRole: subagent\nName: " + string(encode(record.Title)) + "\nParent session: " + record.SubagentParentID
	} else {
		text += "\nRole: root"
	}
	if instructions != "" {
		text += "\n\n" + instructions
	}
	return []core.Message{{Role: core.RoleUser, ContextKind: identityKind, Metadata: encode(metadata), Content: core.Text(text)}}, nil
}

type subagentCheckpoint struct {
	AssignmentRunID    string `json:"assignment_run_id,omitempty"`
	AssignmentID       string `json:"assignment_id,omitempty"`
	SharedRun          bool   `json:"shared_run,omitempty"`
	Protocol           int    `json:"protocol,omitempty"`
	Version            uint64 `json:"version"`
	Sequence           uint64 `json:"sequence"`
	Cursor             string `json:"cursor,omitempty"`
	SkipThroughVersion uint64 `json:"skip_through_version,omitempty"`
}

// Only an applied instruction can assign work to a child Run. Once two
// assignments have entered that Run, later reports cannot be attributed
// to either one without an explicit citation.
func (p *subagentCheckpoint) observeAssignment(e core.Entry) {
	if e.Kind != core.EntryMessage || e.Message == nil || e.Message.ContextKind != "astral.subagent_instruction" || e.RunID == "" {
		return
	}
	var m struct {
		WorkID string `json:"work_id"`
	}
	_ = json.Unmarshal(e.Message.Metadata, &m)
	if p.AssignmentRunID != e.RunID {
		p.AssignmentRunID, p.AssignmentID, p.SharedRun = e.RunID, m.WorkID, false
	} else if m.WorkID != "" && m.WorkID != p.AssignmentID {
		p.AssignmentID, p.SharedRun = "", true
	}
}

const subagentDeliveryProtocol = 1

func (s *Service) wakeSubagents(ids ...string) {
	s.subagentWakeMu.Lock()
	defer s.subagentWakeMu.Unlock()
	if len(ids) == 0 {
		s.subagentRescan = true
	}
	for _, id := range ids {
		if id != "" {
			if s.subagentDirty == nil {
				s.subagentDirty = map[string]struct{}{}
			}
			s.subagentDirty[id] = struct{}{}
		}
	}
	if !s.subagentRescan && len(s.subagentDirty) == 0 {
		return
	}
	select {
	case s.subagentWake <- struct{}{}:
	default:
	}
}

func (s *Service) takeSubagentWork() (map[string]struct{}, bool) {
	s.subagentWakeMu.Lock()
	defer s.subagentWakeMu.Unlock()
	dirty, full := s.subagentDirty, s.subagentRescan
	s.subagentDirty, s.subagentRescan = nil, false
	select {
	case <-s.subagentWake:
	default:
	}
	return dirty, full
}

func (s *Service) reconcileSubagents(ctx context.Context) error {
	return s.reconcileSubagentsObserved(ctx, nil)
}

func (s *Service) reconcileSubagentsObserved(ctx context.Context, observed func(domain.Session, error)) error {
	if err := s.reconcileSubagentModelChanges(ctx); err != nil {
		return err
	}
	items, err := s.Store.List(ctx, "sessions")
	if err != nil {
		return err
	}
	var failures []error
	for _, item := range items {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var record domain.Session
		if err = json.Unmarshal(item.Data, &record); err != nil {
			return err
		}
		if !s.tracksSession(record) {
			continue
		}
		if record.SubagentParentID == "" {
			err = s.reconcileIMReply(ctx, record)
		} else {
			err = s.reconcileSubagent(ctx, record)
		}
		if observed != nil {
			observed(record, err)
		}
		if err != nil {
			// Failed delivery remains unacknowledged and is retried. Runtime errors
			// remain visible in the ordinary Session view, never treated as success.
			// Busy execution and unapplied reports instead await Core/Host changes.
			if !errors.Is(err, core.ErrBusy) && !errors.Is(err, errSubagentReportsPending) {
				failures = append(failures, err)
			}
		}
	}
	return errors.Join(failures...)
}
func (s *Service) reconcileSubagent(ctx context.Context, record domain.Session) error {
	// Serialize admission and its delivery checkpoint with recursive deletion.
	// Take the tree lock before runtime locks, as deletion does when joining
	// runtimes, so no stale report or checkpoint can survive a completed delete.
	rootID, err := s.sessionTreeID(ctx, record.ID)
	if err != nil {
		return err
	}
	lease, err := s.acquireSessionTree(ctx, rootID)
	if err != nil {
		return err
	}
	defer lease.release()
	if err := s.requireRunnable(ctx, record.ID); err != nil {
		if persistence.IsSessionArchived(err) {
			return nil
		}
		return err
	}
	if _, err := s.subagentRecord(ctx, record.SubagentParentID, record.ID); err != nil {
		return err
	}
	// Deliver persisted facts independently of opening or reconfiguring this
	// runtime. A now-unavailable desired model must not hide an earlier failure
	// from its parent, or hold ordinary progress behind a busy model switch.
	r := s.acquireCachedRuntime(record.ID)
	if r != nil {
		defer r.releaseRuntime()
		select {
		case <-r.ready:
			if r.openErr != nil {
				return r.openErr
			}
		default:
			r = nil
		}
	}
	var state core.RuntimeState
	var stateErr error
	if r != nil {
		r.mu.Lock()
		state = r.core.Load().State()
		r.mu.Unlock()
	} else {
		state, stateErr = s.CoreStore.LoadState(ctx, record.ID)
	}
	var deliveryErr error
	if stateErr == nil {
		moreActivity, err := s.recordSubagentActivities(ctx, record, state)
		if err != nil {
			return err
		}
		if moreActivity {
			// Continue bounded historical backfill only while facts remain.
			s.wakeSubagents(record.ID)
		}
		deliveryErr = s.deliverSubagentHistoryLocked(ctx, record, state, lease)
		if deliveryErr != nil && !errors.Is(deliveryErr, errSubagentReportsPending) {
			return deliveryErr
		}
		// A parent's unapplied report must not hold up recovery of an already
		// accepted new instruction for the child. Retry that terminal delivery
		// after reconciling activation below.
	} else if !errors.Is(stateErr, core.ErrNotFound) {
		return stateErr
	}
	if r == nil {
		if errors.Is(stateErr, core.ErrNotFound) {
			metadata, err := s.childMetadata(ctx, record.ID)
			if err != nil {
				return err
			}
			if metadata.started {
				return deliveryErr
			}
		}
		if stateErr == nil {
			needed, err := s.subagentNeedsRuntime(ctx, record, state)
			if err != nil {
				return err
			}
			if !needed {
				return deliveryErr
			}
		}
		var err error
		r, err = s.openAcquired(ctx, record.ID)
		if err != nil {
			return err
		}
		defer r.releaseRuntime()
	}
	r.mu.Lock()
	err = r.syncSubagentModel(ctx)
	if err == nil {
		err = r.startSubagentLocked(ctx)
	}
	if err == nil {
		var activation subagentActivation
		if readErr := s.Store.Maintenance(ctx, "subagent_activation", record.ID, &activation); readErr == nil && !activation.Complete {
			err = r.activateSubagentLocked(ctx, &activation)
		} else if readErr != nil && !domain.IsMissing(readErr) {
			err = readErr
		}
	}
	r.mu.Unlock()
	if err != nil {
		return err
	}
	// A process can stop after durable admission but before Continue starts a
	// Run. Reconcile the stable initial receipt, and interrupted started Runs,
	// without resuming a deliberately cancelled or failed Run.
	r.mu.Lock()
	initial, initialErr := r.core.Load().LookupInput(ctx, "subagent_initial_"+record.ID)
	if initialErr != nil && !errors.Is(initialErr, core.ErrNotFound) {
		r.mu.Unlock()
		return initialErr
	}
	// Use one snapshot for both the durable lifecycle and execution flags. A
	// fast failure between separate reads must not revive the retained input.
	snapshot, snapshotErr := r.snapshot()
	if snapshotErr != nil {
		r.mu.Unlock()
		return snapshotErr
	}
	lastRun := snapshot.State.LastRun
	shouldActivate := initialErr == nil && initial.State == core.InputPending && lastRun == nil
	settings, settingsErr := s.childMetadata(ctx, record.ID)
	if settingsErr != nil {
		r.mu.Unlock()
		return settingsErr
	}
	shouldActivate = shouldActivate || lastRun != nil && lastRun.Status == "started" && lastRun.ID != settings.archiveStoppedRunID
	if shouldActivate && !snapshot.Running && !snapshot.Maintenance && !snapshot.Stopping {
		err = r.continueLocked(ctx)
	}
	r.mu.Unlock()
	if err != nil && !errors.Is(err, core.ErrBusy) && !errors.Is(err, core.ErrNotContinuable) {
		return err
	}
	return s.deliverSubagentHistoryLocked(ctx, record, r.core.Load().State(), lease)
}

// Only a cold child needs durable admission checks. Hot children already own
// their execution state and retain the ordinary synchronization path above.
func (s *Service) subagentNeedsRuntime(ctx context.Context, record domain.Session, state core.RuntimeState) (bool, error) {
	settings, err := s.childMetadata(ctx, record.ID)
	if err != nil {
		return false, err
	}
	if settings.started && state.PendingInputs[core.InputSteer]+state.PendingInputs[core.InputFollowUp] == 0 && (state.LastRun == nil || state.LastRun.ID == settings.archiveStoppedRunID) {
		return false, nil
	}
	if !settings.started || state.LastRun == nil || state.LastRun.Status == "started" || state.CurrentAttemptID != "" || !state.Branch.Complete() || state.PendingInputs[core.InputContext] > 0 {
		return true, nil
	}
	selection, err := s.selectionAtState(ctx, record.ID, state)
	if err != nil {
		return false, err
	}
	active, err := s.modelFallbackSubagentSelection(ctx, record.ID)
	if err != nil {
		return false, err
	}
	if selection.fingerprint != digest(active) {
		return true, nil
	}
	var activation subagentActivation
	if err := s.Store.Maintenance(ctx, "subagent_activation", record.ID, &activation); err == nil {
		return !activation.Complete, nil
	} else if !domain.IsMissing(err) {
		return false, err
	}
	return false, nil
}

func (s *Service) deliverSubagentHistoryLocked(ctx context.Context, record domain.Session, state core.RuntimeState, lease *sessionTreeLease) error {
	var persisted subagentCheckpoint
	if err := s.Store.Maintenance(ctx, "subagent_delivery", record.ID, &persisted); err != nil && !domain.IsMissing(err) {
		return err
	}
	checkpoint := persisted
	if checkpoint.Protocol != subagentDeliveryProtocol {
		// Earlier builds advanced past failed Runs without notifying the parent.
		// Rescan once on upgrade; authoritative input receipts deduplicate reports
		// and completed Runs that were already delivered.
		checkpoint = subagentCheckpoint{Protocol: subagentDeliveryProtocol}
	}
	if checkpoint.Version == state.Version {
		return nil
	}
	cursor := checkpoint.Cursor
	for {
		page, err := s.CoreStore.Scan(ctx, state.RolloutID, core.Query{SessionID: record.ID, Cursor: cursor, Limit: core.DefaultPageSize, MaxBytes: 128 << 20})
		if err != nil {
			return err
		}
		for _, entry := range page.Records {
			if entry.Entry.Sequence <= checkpoint.Sequence {
				continue
			}
			fact := entry.Entry
			if fact.Message != nil && fact.Message.ContextKind == "astral.subagent_instruction" && s.WorkGraphAvailable(record.ID) {
				checkpoint.observeAssignment(fact)
			}
			terminal := fact.Run != nil && (fact.Run.Status == "completed" || fact.Run.Status == "failed")
			reported := fact.Message != nil && fact.Message.Role == core.RoleAssistant
			if fact.Version > checkpoint.SkipThroughVersion && (terminal || reported) {
				yields := lease.yields
				assignment := ""
				if fact.RunID == checkpoint.AssignmentRunID && !checkpoint.SharedRun {
					assignment = checkpoint.AssignmentID
				}
				if err = s.deliverSubagentEntryLocked(ctx, record, fact, lease, assignment); err != nil {
					return err
				}
				if lease.yields != yields {
					var current subagentCheckpoint
					if err = s.Store.Maintenance(ctx, "subagent_delivery", record.ID, &current); err != nil && !domain.IsMissing(err) {
						return err
					}
					if current != persisted {
						s.wakeSubagents(record.ID)
						return errSubagentReportsPending
					}
				}
			}
			checkpoint.Sequence = fact.Sequence
			if terminal || reported {
				suppressID := ""
				if fact.Run != nil && fact.Run.Status == "failed" {
					suppressID = fact.RunID
				}
				if err = s.saveSubagentCheckpoint(ctx, record.ID, checkpoint, suppressID); err != nil {
					return err
				}
				persisted = checkpoint
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
		checkpoint.Cursor = cursor
		if err = s.Store.SaveMaintenance(ctx, "subagent_delivery", record.ID, "running", checkpoint); err != nil {
			return err
		}
		persisted = checkpoint
	}
	checkpoint.Version = state.Version
	return s.Store.SaveMaintenance(ctx, "subagent_delivery", record.ID, "running", checkpoint)
}

func (s *Service) saveSubagentCheckpoint(ctx context.Context, id string, checkpoint subagentCheckpoint, failedRunID string) error {
	if failedRunID == "" {
		return s.Store.SaveMaintenance(ctx, "subagent_delivery", id, "running", checkpoint)
	}
	s.modelFallbackMu.Lock()
	defer s.modelFallbackMu.Unlock()
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var state modelFallbackState
		if err := tx.Maintenance(ctx, modelFallbackKind, id, &state); err != nil && !domain.IsMissing(err) {
			return err
		}
		original := len(state.SuppressedRuns)
		state.SuppressedRuns = slices.DeleteFunc(state.SuppressedRuns, func(runID string) bool { return runID == failedRunID })
		if len(state.SuppressedRuns) != original {
			phase := state.Phase
			if !fallbackArmed(state) {
				phase = "complete"
			}
			if err := tx.SaveMaintenance(ctx, modelFallbackKind, id, phase, state); err != nil {
				return err
			}
		}
		return tx.SaveMaintenance(ctx, "subagent_delivery", id, "running", checkpoint)
	})
}

// Admission, activation and Host acknowledgement are deliberately separate.
// The stable Core input receipt closes crashes between any of these steps.
type subagentActivation struct {
	Input    core.Input `json:"input"`
	Complete bool       `json:"complete"`
}

// Preserve code, quotes and line breaks in the task while keeping the
// assignment boundary unambiguous for the model.
var escapeAssignmentText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

func (r *runtime) subagentInstruction(text, parent, workID string) core.Message {
	message := core.User(text)
	message.ContextKind = "astral.subagent_instruction"
	if parent == "" && workID == "" {
		return message
	}
	meta := map[string]string{"source": "parent"}
	if parent != "" {
		meta["parent_session_id"] = parent
	}
	if workID != "" && r.usesWorkGraph() {
		meta["work_id"] = workID
		meta["display_text"] = text
		message.Content[0].Text = fmt.Sprintf("<assignment work_id=\"%s\">\n%s\n</assignment>", messages.Escape(workID), escapeAssignmentText.Replace(text))
	}
	message.Metadata = encode(meta)
	return message
}

func (r *runtime) startSubagentLocked(ctx context.Context) error {
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	if _, err := r.readableCore(); err != nil {
		return err
	}
	metadata, err := r.service.childMetadata(ctx, r.id)
	if err != nil || metadata.started {
		return err
	}
	var settings subagentSettings
	if err := r.service.Store.Get(ctx, "subagent_settings", r.id, &settings); err != nil {
		return err
	}
	if settings.Started {
		return nil
	}
	// Reconcile a durable fork before initial admission, using the current root
	// prefix and this child's independently selected active fallback model.
	if err := r.syncBusinessConfig(ctx); err != nil {
		return err

	}
	if settings.WorkID != "" && r.usesWorkGraph() {
		if err := r.prepareWorkSources(ctx); err != nil {
			return err
		}
	}
	message := r.subagentInstruction(settings.Task, "", settings.WorkID)
	input := core.Input{ID: "subagent_initial_" + r.id, Digest: digest(settings.Task), Message: message}
	_, exists, err := r.existingReceipt(ctx, input.ID, input.Digest)
	if err != nil {
		return err
	}
	if !exists {
		if _, err = r.accept(ctx, input, core.InputSteer); err != nil {
			return err
		}
	}
	settings.Started = true
	return r.service.Store.Save(ctx, "subagent_settings", &settings.Meta, &settings)
}
func (r *runtime) activateSubagentLocked(ctx context.Context, activation *subagentActivation) error {
	receipt, exists, err := r.existingReceipt(ctx, activation.Input.ID, activation.Input.Digest)
	if err != nil {
		return err
	}
	if !exists {
		receipt, err = r.accept(ctx, activation.Input, core.InputSteer)
	} else if receipt.State == string(core.InputPending) {
		err = r.continueLocked(ctx)
	}
	if err != nil && !errors.Is(err, core.ErrBusy) && !errors.Is(err, core.ErrNotContinuable) {
		return err
	}
	snapshot, snapshotErr := r.snapshot()
	if snapshotErr != nil {
		return snapshotErr
	}
	activation.Complete = receipt.State != string(core.InputPending) || snapshot.Running
	state := "running"
	if activation.Complete {
		state = "complete"
	}
	return r.service.Store.SaveMaintenance(ctx, "subagent_activation", r.id, state, activation)
}
func assistantText(message *core.Message) string {
	if message == nil || message.Role != core.RoleAssistant {
		return ""
	}
	var result strings.Builder
	for _, part := range message.Content {
		if part.Type == "text" {
			result.WriteString(part.Text)
		}
	}
	return result.String()
}
func (s *Service) deliverSubagentEntry(ctx context.Context, child domain.Session, entry core.Entry) error {
	rootID, err := s.sessionTreeID(ctx, child.ID)
	if err != nil {
		return err
	}
	lease, err := s.acquireSessionTree(ctx, rootID)
	if err != nil {
		return err
	}
	defer lease.release()
	return s.deliverSubagentEntryLocked(ctx, child, entry, lease, "")
}

// Validate delivery and acknowledge it under the tree lock. Only the Core
// passive call yields the tree and the parent's admission lock.
func (s *Service) deliverSubagentEntryLocked(ctx context.Context, child domain.Session, entry core.Entry, lease *sessionTreeLease, assignment string) error {
	text := assistantText(entry.Message)
	natural := entry.Run != nil && entry.Run.Status == "completed"
	failed := entry.Run != nil && entry.Run.Status == "failed"
	if failed {
		suppressed, err := s.suppressModelFallbackRun(ctx, child.ID, entry.RunID)
		if errors.Is(err, errModelFallbackRunPending) {
			return core.ErrBusy
		}
		if err != nil {
			return err
		}
		if suppressed {
			return nil
		}
	}
	terminal := natural || failed
	if text == "" && !terminal {
		return nil
	}
	if _, err := s.subagentRecord(ctx, child.SubagentParentID, child.ID); err != nil {
		return err
	}
	if err := s.requireRunnable(ctx, child.ID); err != nil {
		return err
	}
	parent, err := s.openAcquired(ctx, child.SubagentParentID)
	if err != nil {
		return err
	}
	defer parent.releaseRuntime()
	parent.mu.Lock()
	defer parent.mu.Unlock()
	inputID := "subagent_report_" + child.ID + "_" + entry.ID
	metadata := map[string]string{"source": "subagent", "child_session_id": child.ID, "message_id": entry.ID, "run_id": entry.RunID}
	if terminal {
		inputID = "subagent_run_end_" + child.ID + "_" + entry.RunID
	}
	// Deduplicate the source fact before rendering in the current display zone.
	// An accepted message remains byte-identical after timezone changes or replay.
	hash := digest([]any{child.ID, entry.ID, entry.RunID, entry.Time.UTC(), text, natural})
	if failed {
		hash = digest([]any{child.ID, entry.ID, entry.RunID, entry.Time.UTC(), text, entry.Run.Status, entry.Run.Error})
	}
	receipt, lookupErr := parent.core.Load().LookupInput(ctx, inputID)
	if lookupErr == nil {
		// Earlier development builds hashed the untimestamped rendered message.
		if receipt.Digest != hash {
			var legacy string
			if terminal {
				legacy = fmt.Sprintf("Subagent %s (%s) naturally ended Run %s. Review its reports and decide what to do next. This is a runtime event; no business task outcome has been classified.", child.ID, child.Title, entry.RunID)
			} else {
				legacy = fmt.Sprintf("Subagent %s (%s) reports:\n%s", child.ID, child.Title, text)
			}
			message := core.User(legacy)
			message.ContextKind = subagentUpdateKind
			message.Metadata = encode(metadata)
			if receipt.Digest != digest(message) {
				return domain.Conflict("subagent event input ID was already used for different content")
			}
		}
		// Acceptance and Continue are separate durable boundaries. A retry after a
		// crash must still reconcile activation for this terminal event.
		if terminal && receipt.State == core.InputPending {
			err = parent.continueLocked(ctx)
			if errors.Is(err, core.ErrBusy) || errors.Is(err, core.ErrNotContinuable) {
				snapshot, snapshotErr := parent.snapshot()
				if snapshotErr != nil {
					return snapshotErr
				}
				if !snapshot.Running {
					return errSubagentReportsPending
				}
				return nil
			}
			return err
		}
		return nil
	}
	if !errors.Is(lookupErr, core.ErrNotFound) {
		return lookupErr
	}
	location, err := s.Timezone.Location(ctx)
	if err != nil {
		return err
	}
	at := entry.Time.In(location).Format(time.RFC3339Nano)
	var body string
	if failed {
		body = fmt.Sprintf("Subagent %q (%s) failed run %s at %s.\n\nError: %s", child.Title, child.ID, entry.RunID, at, entry.Run.Error)
		metadata["run_status"] = entry.Run.Status
		metadata["run_error"] = entry.Run.Error
	} else if natural {
		body = fmt.Sprintf("Subagent %q (%s) ended run %s at %s.", child.Title, child.ID, entry.RunID, at)
	} else {
		var citation string
		if parent.usesWorkGraph() {
			anchor := workgraph.AnchorID("r", parent.id, inputID)
			metadata["work_anchor"] = anchor
			citation = `<report work_anchor="` + anchor + `"`
			if assignment != "" {
				metadata["work_id"] = assignment
				citation += ` work_id="` + assignment + `"`
			}
			citation += "/>\n"
		}
		body = fmt.Sprintf("Subagent %q (%s) reports [%s]\n%s%s", child.Title, child.ID, at, citation, text)
	}
	message := core.User(body)
	message.ContextKind = subagentUpdateKind
	metadata["event_time"] = entry.Time.UTC().Format(time.RFC3339Nano)
	message.Metadata = encode(metadata)
	input := core.Input{ID: inputID, Digest: hash, Message: message}
	if !terminal {
		input.Message = core.Message{}
		input.Contexts = []core.Message{message}
		admission, err := parent.preparePassiveLocked(ctx, child.ID, false)
		if err != nil {
			return err
		}
		parent.mu.Unlock()
		lease.release()
		_, injectErr := admission.inject(input)
		lockErr := lease.resume(ctx)
		parent.mu.Lock()
		cleared := parent.finishPassiveLocked(ctx, admission, injectErr == nil && lockErr == nil)
		if injectErr != nil || lockErr != nil {
			if cleared {
				s.notify(parent.id)
			}
			return errors.Join(injectErr, lockErr)
		}
		if _, err = s.subagentRecord(ctx, child.SubagentParentID, child.ID); err != nil {
			return err
		}
		if err = s.requireRunnable(ctx, child.ID); err != nil {
			return err
		}
		if current, err := parent.readableCore(); err != nil || current != admission.session {
			return core.ErrClosed
		}
		s.notify(parent.id)
		return nil
	}
	// Context acceptance is not application. Preserve the passive/driving
	// boundary without copying reports into a second input (which duplicates
	// them). Reconcile again once Core has applied every report before waking.
	cursor := ""
	for {
		page, e := s.CoreStore.Pending(ctx, parent.id, core.PendingQuery{Kind: core.EntryInputQueued, InputKind: core.InputContext, Cursor: cursor, Limit: core.DefaultPageSize, MaxBytes: 128 << 20})
		if e != nil {
			return e
		}
		for _, pending := range page.Records {
			if pending.Entry.Input == nil {
				continue
			}
			for _, context := range pending.Entry.Input.Contexts {
				var source map[string]string
				if context.ContextKind == subagentUpdateKind && json.Unmarshal(context.Metadata, &source) == nil && source["child_session_id"] == child.ID && source["run_id"] == entry.RunID {
					return errSubagentReportsPending
				}
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	kind := core.InputFollowUp
	snapshot, snapshotErr := parent.snapshot()
	if snapshotErr != nil {
		return snapshotErr
	}
	if snapshot.Running {
		kind = core.InputSteer
	}
	_, err = parent.accept(ctx, input, kind)
	if err == nil {
		snapshot, snapshotErr := parent.snapshot()
		if snapshotErr != nil {
			return snapshotErr
		}
		receipt, lookupErr := parent.core.Load().LookupInput(ctx, input.ID)
		if lookupErr != nil {
			return lookupErr
		}
		if receipt.State == core.InputPending && !snapshot.Running {
			return errSubagentReportsPending
		}
	}
	return err
}

var errSubagentReportsPending = errors.New("subagent reports are awaiting context application")

// A tool waiting for a deletion/creation boundary must remain cancellable:
// deletion closes runtimes and joins their executing tools.
func lockSubagentContext(ctx context.Context, mu *sync.Mutex) error {
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if mu.TryLock() {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}
