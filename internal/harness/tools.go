package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/standardtools"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/search"
)

type hostTool struct {
	core.Tool
	runtime *runtime
}

type preparingHostTool struct {
	hostTool
	core.ToolArgumentPreparer
}

type processHandle struct {
	domain.Meta
	RuntimeID  string                  `json:"runtime_id"`
	AgentID    string                  `json:"agent_id"`
	SessionID  string                  `json:"session_id"`
	InternalID int                     `json:"internal_id"`
	Binding    domain.ExecutionBinding `json:"binding"`
	Retired    bool                    `json:"retired"`
}

func (r *runtime) hostTools() []core.Tool {
	var tools []core.Tool
	for _, tool := range r.tools.Tools() {
		wrapped := hostTool{Tool: tool, runtime: r}
		if preparer, ok := tool.(core.ToolArgumentPreparer); ok {
			tools = append(tools, preparingHostTool{wrapped, preparer})
		} else {
			tools = append(tools, wrapped)
		}
	}
	tools = append(tools,
		spawnAgentTool{runtime: r}, agentControlTool{runtime: r},
		sendMessageTool{runtime: r},
		core.ToolFunc{Spec: core.ToolDefinition{Name: "switch_computer", Version: "astral-1", Description: "Switch Computers or change the session working directory. Call alone. Existing processes and file references stay on their original Computer.", Exclusive: true,
			Parameters: json.RawMessage(`{"type":"object","properties":{"computer_id":{"type":"string","minLength":1,"description":"Choose an available ID from allowed_computers. Use current_computer.id to change directories on this Computer."},"cwd":{"type":"string","description":"An existing absolute directory on the target. Omit or leave empty to reset to the default, normally the Bot's home. A temporary Computer uses its startup directory when available."}},"required":["computer_id"],"additionalProperties":false}`)},
			Run: func(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
				var args struct {
					ComputerID string `json:"computer_id"`
					CWD        string `json:"cwd"`
				}
				if err := json.Unmarshal(inv.Call.Arguments, &args); err != nil {
					return core.ToolExecution{}, notExecuted("invalid_computer", err)
				}
				r.mu.Lock()
				b, err := r.selectComputer(ctx, args.ComputerID, args.CWD)
				r.mu.Unlock()
				if err != nil {
					return core.ToolExecution{}, notExecuted("computer_selection", err)
				}
				result := map[string]string{"computer_id": b.ComputerID, "cwd": b.CWD, "agent_home": b.AgentHome, "shell": b.Shell}
				if b.APIURL != "" && r.service.Hub.ComputerAPIEnabled(b.ComputerID) {
					result["api_url"] = b.APIURL
				}
				return resultJSON(result), nil
			}},
		core.ToolFunc{Spec: core.ToolDefinition{Name: "web_search", Version: "astral-3", Description: "Search the web with the Bot's configured provider. Results include titles, URLs and summaries of up to 2,000 characters each, plus dates and authors when available. Read the source page if needed. For bulk filtering or untruncated summaries, use POST /v1/web-search when the Computer API offers it. Unsupported filters return an error.",
			Parameters: json.RawMessage(`{"type":"object","properties":{"query":{"type":"string","minLength":1,"description":"Search terms. A query alone uses provider defaults."},"domains":{"type":"array","items":{"type":"string"},"description":"Domain names only, such as example.com. Omit schemes, paths, ports, wildcards and IP addresses."},"recency":{"type":"integer","minimum":1,"description":"Past N days. Some providers accept only specific day counts."},"limit":{"type":"integer","minimum":1,"description":"Requested number of results, where supported. Omit for the provider default."}},"required":["query"],"additionalProperties":false}`)},
			Run: func(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
				var args search.Request
				if err := r.requireRunnable(ctx); err != nil {
					return core.ToolExecution{}, notExecuted("session_archived", err)
				}
				if err := json.Unmarshal(inv.Call.Arguments, &args); err != nil {
					return core.ToolExecution{}, notExecuted("invalid_search", err)
				}
				response, err := r.service.Search.Search(ctx, r.agentID, args)
				if err != nil {
					return core.ToolExecution{}, &core.ToolError{Code: "search_failed", Outcome: core.OutcomeFailed, Cause: err}
				}
				return webSearchResult(response), nil
			}},
	)
	return append(tools, r.mountedTools()...)
}

func resultJSON(value any) core.ToolExecution {
	return resultJSONWithDetails(value, value)
}

func resultJSONWithDetails(content, details any) core.ToolExecution {
	return core.ToolExecution{Result: &core.ToolResult{Content: core.Text(string(encode(content))), Details: encode(details), Outcome: core.OutcomeSucceeded}}
}

func notExecuted(code string, err error) error {
	return &core.ToolError{Code: code, Outcome: core.OutcomeNotExecuted, Cause: err}
}

func (t hostTool) Definition() core.ToolDefinition {
	def := t.Tool.Definition()
	def.Version = "astral-2/" + def.Version
	return def
}
func (t hostTool) Bind(ctx context.Context, inv core.Invocation) (json.RawMessage, error) {
	r := t.runtime
	if err := r.requireRunnable(ctx); err != nil {
		return nil, notExecuted("session_archived", err)
	}
	if inv.SessionID != r.id {
		return nil, notExecuted("session_mismatch", domain.Forbidden("tool belongs to another Session"))
	}
	if t.Definition().Name == "write_stdin" {
		mapped, handle, err := t.translate(ctx, inv)
		if err != nil {
			return nil, err
		}
		if err = r.service.Hub.Validate(ctx, handle.Binding); err != nil {
			return nil, notExecuted("original_computer", err)
		}
		original, err := t.Tool.(core.TargetedTool).Bind(ctx, mapped)
		if err != nil {
			return nil, err
		}
		if !jsonEqual(json.RawMessage(original), json.RawMessage(encode(handle.Binding))) {
			return nil, notExecuted("process_binding", domain.Conflict("original process binding changed"))
		}
		return original, nil
	}
	b, err := r.currentBinding(ctx)
	if err != nil {
		return nil, notExecuted("computer_unavailable", err)
	}
	return encode(b), nil
}

func (t hostTool) translate(ctx context.Context, inv core.Invocation) (core.Invocation, processHandle, error) {
	var args standardtools.StdinRequest
	if err := json.Unmarshal(inv.Call.Arguments, &args); err != nil {
		return inv, processHandle{}, notExecuted("process_handle", err)
	}
	var handle processHandle
	if err := t.runtime.service.Store.Get(ctx, "process_handles", strconv.Itoa(args.SessionID), &handle); err != nil {
		return inv, handle, notExecuted("stale_process_handle", domain.Missing("process handle", strconv.Itoa(args.SessionID)))
	}
	if handle.RuntimeID != t.runtime.service.RuntimeID || handle.AgentID != t.runtime.agentID || handle.SessionID != inv.SessionID || handle.Retired {
		return inv, handle, notExecuted("stale_process_handle", domain.Conflict("this process handle is retired or belongs to an earlier Server runtime"))
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(inv.Call.Arguments, &raw); err != nil {
		return inv, handle, err
	}
	raw["session_id"] = encode(handle.InternalID)
	inv.Call.Arguments = encode(raw)
	return inv, handle, nil
}

func (t hostTool) Execute(ctx context.Context, inv core.Invocation, emit func(core.ToolProgress)) (execution core.ToolExecution, callErr error) {
	defer func() {
		if execution.Result != nil && execution.Result.Outcome == core.OutcomeUnknown {
			execution.Result.Content = append(core.Text("The tool response was interrupted; its effects are unconfirmed."), execution.Result.Content...)
			execution.Result.Outcome, execution.Result.IsError = core.OutcomeFailed, true
		}
		var classified *core.ToolError
		if errors.As(callErr, &classified) {
			if classified.Outcome == core.OutcomeUnknown {
				result := *classified
				result.Outcome = core.OutcomeFailed
				result.Message = "The tool response was interrupted; its effects are unconfirmed. " + classified.Error()
				callErr = &result
			}
		} else if errors.Is(callErr, context.Canceled) || errors.Is(callErr, context.DeadlineExceeded) {
			callErr = &core.ToolError{Outcome: core.OutcomeFailed, Message: "The tool response was interrupted; its effects are unconfirmed. " + callErr.Error(), Cause: callErr}
		}
	}()
	r := t.runtime
	original := inv
	if err := r.requireRunnable(ctx); err != nil {
		return core.ToolExecution{}, notExecuted("session_archived", err)
	}
	var handle processHandle
	var err error
	if t.Definition().Name == "write_stdin" {
		inv, handle, err = t.translate(ctx, inv)
		if err != nil {
			return core.ToolExecution{}, err
		}
		if err = r.service.Hub.Validate(ctx, handle.Binding); err != nil {
			return core.ToolExecution{}, notExecuted("original_computer", err)
		}
	}
	var binding domain.ExecutionBinding
	if json.Unmarshal(inv.Binding, &binding) != nil || binding.SessionID != r.id || binding.AgentID != r.agentID {
		return core.ToolExecution{}, notExecuted("invalid_binding", domain.Forbidden("tool has no valid execution binding"))
	}
	// Authorize every dispatch, including interactions with an existing process.
	if err = r.service.Hub.Validate(ctx, binding); err != nil {
		return core.ToolExecution{}, notExecuted("computer_unavailable", err)
	}
	execution, callErr = t.Tool.Execute(ctx, inv, emit)
	if execution.Result == nil {
		return execution, callErr
	}
	result := execution.Result
	if t.Definition().Name == "exec_command" || t.Definition().Name == "write_stdin" {
		persist, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		var command standardtools.CommandResult
		if json.Unmarshal(result.Details, &command) == nil {
			if command.SessionID > 0 {
				internalID := command.SessionID
				if handle.ID == "" {
					handle, err = r.registerHandle(persist, internalID, binding)
					if err != nil {
						r.processMu.Lock()
						process := r.processes[original.ExecutionID]
						r.processMu.Unlock()
						var stopErr error
						if process != nil {
							stopErr = process.Terminate(persist)
						}
						return core.ToolExecution{Result: &core.ToolResult{Content: core.Text("Command started, but its process handle could not be recorded. Termination was requested. Reconcile its effects before repeating."), Outcome: core.OutcomeUnknown}},
							&core.ToolError{Code: "process_handle_unrecorded", Outcome: core.OutcomeUnknown, Cause: errors.Join(err, stopErr)}
					}
				}
				publicID, _ := strconv.Atoi(handle.ID)
				command.SessionID = publicID
				result.Details = encode(command)
				for i := range result.Content {
					if result.Content[i].Type == "text" {
						result.Content[i].Text = strings.Replace(result.Content[i].Text, fmt.Sprintf("Process running with session ID %d\n", internalID), fmt.Sprintf("Process running with session ID %d\n", publicID), 1)
					}
				}
				if t.Definition().Name == "exec_command" {
					r.markProcessAsync(original.ExecutionID)
				}
			} else if handle.ID != "" {
				handle.Retired = true
				if err = r.service.Store.Save(persist, "process_handles", &handle.Meta, &handle); err != nil {
					return execution, errors.Join(callErr, err)
				}
			}
		}
	}
	return execution, callErr
}

func (r *runtime) finishInterruptedTools(ctx context.Context) error {
	_, err := r.snapshotAfterInterruptedTools(ctx)
	return err
}

// Reuse the snapshot already needed to decide whether recovery is allowed.
// Only a resolved tool changes it; ordinary view reads need one Core snapshot.
func (r *runtime) snapshotAfterInterruptedTools(ctx context.Context) (core.SessionSnapshot, error) {
	session := r.core.Load()
	snapshot, err := r.snapshot()
	if err != nil {
		return core.SessionSnapshot{}, err
	}
	if snapshot.Running || snapshot.Maintenance || len(snapshot.Unresolved) == 0 {
		return snapshot, nil
	}
	for _, record := range snapshot.Unresolved {
		result := core.ToolResult{Content: core.Text("The tool request was interrupted; its effects are unconfirmed."), Outcome: core.OutcomeFailed, IsError: true}
		if record.Result != nil {
			result = *record.Result
			result.Content = append(core.Text("The tool response was interrupted; its effects are unconfirmed."), result.Content...)
			result.Outcome, result.IsError = core.OutcomeFailed, true
		}
		if record.Invocation.Call.Name == "send_message" {
			result.Content = core.Text(`{"sent":null,"error":"message send attempt was interrupted"}`)
		}
		if err := session.ResolveTool(ctx, record.Invocation.ExecutionID, core.ToolExecution{Result: &result}); err != nil {
			return core.SessionSnapshot{}, err
		}
	}
	return r.snapshot()
}

func (r *runtime) registerHandle(ctx context.Context, internalID int, b domain.ExecutionBinding) (processHandle, error) {
	handle := processHandle{RuntimeID: r.service.RuntimeID, AgentID: r.agentID, SessionID: r.id, InternalID: internalID, Binding: b}
	err := r.service.Store.Update(ctx, func(tx *persistence.Tx) error {
		var counter struct {
			domain.Meta
			Value int64 `json:"value"`
		}
		err := tx.Get(ctx, "counters", "process", &counter)
		if err != nil && !domain.IsMissing(err) {
			return err
		}
		counter.ID = "process"
		if counter.Value >= 1<<53-1 {
			return domain.Conflict("process handle space exhausted")
		}
		counter.Value++
		if err = tx.Save(ctx, "counters", &counter.Meta, &counter); err != nil {
			return err
		}
		handle.ID = strconv.FormatInt(counter.Value, 10)
		return tx.Save(ctx, "process_handles", &handle.Meta, &handle)
	})
	return handle, err
}

type trackedBackend struct {
	runtime *runtime
	backend standardtools.Backend
}

func (b *trackedBackend) FileSystem(ctx context.Context, inv core.Invocation) (standardtools.FileSystem, error) {
	return b.backend.FileSystem(ctx, inv)
}
func (b *trackedBackend) StartProcess(ctx context.Context, inv core.Invocation, request standardtools.ProcessRequest) (standardtools.Process, error) {
	if err := b.runtime.requireRunnable(ctx); err != nil {
		return nil, err
	}
	process, err := b.backend.StartProcess(ctx, inv, request)
	if err != nil {
		return nil, err
	}
	observer := b.runtime.registerObserver(inv.ExecutionID)
	tracked := &trackedProcess{
		Process:   process,
		runtime:   b.runtime,
		execution: inv.ExecutionID,
		observer:  observer,
		output:    &observedOutput{ReadCloser: process.Output(), observer: observer},
	}
	b.runtime.processMu.Lock()
	b.runtime.processes[inv.ExecutionID] = tracked
	b.runtime.processMu.Unlock()
	return tracked, nil
}

type trackedProcess struct {
	standardtools.Process
	runtime   *runtime
	execution string
	observer  *processObserver
	output    io.ReadCloser
}

func (p *trackedProcess) Output() io.ReadCloser {
	return p.output
}

func (p *trackedProcess) Wait() (int, error) {
	code, err := p.Process.Wait()
	p.runtime.processMu.Lock()
	delete(p.runtime.processes, p.execution)
	p.runtime.processMu.Unlock()
	if p.observer != nil {
		p.observer.markExited(code, err)
	}
	return code, err
}
