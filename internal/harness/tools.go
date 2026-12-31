package harness

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/standardtools"
	"github.com/oines/astral/internal/domain"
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

func (r *runtime) hostTools() []core.Tool {
	var tools []core.Tool
	if r.tools != nil {
		for _, tool := range r.tools.Tools() {
			wrapped := hostTool{Tool: tool, runtime: r}
			if preparer, ok := tool.(core.ToolArgumentPreparer); ok {
				tools = append(tools, preparingHostTool{wrapped, preparer})
			} else {
				tools = append(tools, wrapped)
			}
		}
	}
	if r.usesSubagents() {
		tools = append(tools, spawnAgentTool{runtime: r}, agentControlTool{runtime: r})
	}
	if r.registersWorkGraph() {
		tools = append(tools, workTool{runtime: r})
	}
	if r.service.options.Services.Channels {
		if len(r.messageTools.multi) == 0 {
			tools = append(tools, sendMessageTool{runtime: r})
		}
		for i := range r.messageTools.multi {
			tools = append(tools, sendMessageTool{runtime: r, channel: &r.messageTools.multi[i]})
		}
	}
	if r.tools != nil {
		tools = append(tools, core.ToolFunc{Spec: core.ToolDefinition{Name: "switch_computer", Version: "astral-1", Description: "Switch Computers or change the session working directory. Call alone. Existing processes and file references stay on their original Computer.", Exclusive: true,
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
				// The tool result includes the real AgentHome, Shell and API URL.
				b, err := r.selectComputer(ctx, args.ComputerID, args.CWD, true)
				r.mu.Unlock()
				if err != nil {
					return core.ToolExecution{}, notExecuted("computer_selection", err)
				}
				result := map[string]string{"computer_id": b.ComputerID, "cwd": b.CWD, "agent_home": b.AgentHome, "shell": b.Shell}
				if b.APIURL != "" && r.service.Hub.ComputerAPIEnabled(b.ComputerID) {
					result["api_url"] = b.APIURL
				}
				return resultJSON(result), nil
			}})
	}
	if r.usesSearch() {
		const summary = "Search the web with the Bot's configured provider. Results include titles, URLs and summaries of up to 2,000 characters each, plus dates and authors when available. Read the source page if needed."
		const computerHint = " For bulk filtering or untruncated summaries, use POST /v1/web-search when the Computer API offers it."
		const limits = " Unsupported filters return an error."
		description := summary + limits
		if r.usesComputers() {
			description = summary + computerHint + limits
		}
		tools = append(tools, core.ToolFunc{Spec: core.ToolDefinition{Name: "web_search", Version: "astral-3", Description: description,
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
	}
	tools = append(tools, r.applicationTools...)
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
	if inv.Call.Name == "write_stdin" {
		// The SDK's terminal registry owns the session ID and original
		// execution binding, even after switching Computers.
		original, err := t.Tool.(core.TargetedTool).Bind(ctx, inv)
		if err != nil {
			return nil, err
		}
		if _, err := t.validateBinding(ctx, original); err != nil {
			return nil, err
		}
		return original, nil
	}
	b, err := r.bindComputer(ctx, inv.ExecutionID)
	if err != nil {
		return nil, notExecuted("computer_unavailable", err)
	}
	return encode(b), nil
}

func (t hostTool) validateBinding(ctx context.Context, raw json.RawMessage) (domain.ExecutionBinding, error) {
	r := t.runtime
	var binding domain.ExecutionBinding
	if json.Unmarshal(raw, &binding) != nil || binding.SessionID != r.id || binding.AgentID != r.agentID {
		return binding, notExecuted("invalid_binding", domain.Forbidden("tool has no valid execution binding"))
	}
	if err := r.service.Hub.Validate(ctx, binding); err != nil {
		return binding, notExecuted("computer_unavailable", err)
	}
	return binding, nil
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
	hub := r.service.Hub
	startUse := hub != nil && hub.AcquireComputer != nil && inv.Call.Name != "write_stdin"
	if startUse {
		defer hub.FinishToolUse(inv.ExecutionID)
	}
	if err := r.requireRunnable(ctx); err != nil {
		return core.ToolExecution{}, notExecuted("session_archived", err)
	}
	// Recheck the grant at dispatch, including after a queued approval.
	binding, err := t.validateBinding(ctx, inv.Binding)
	if err != nil {
		return core.ToolExecution{}, err
	}
	if startUse {
		if err := hub.StartToolUse(ctx, inv.ExecutionID, binding); err != nil {
			return core.ToolExecution{}, notExecuted("computer_unavailable", err)
		}
	}
	execution, callErr = t.Tool.Execute(ctx, inv, emit)
	if inv.Call.Name == "exec_command" {
		var result struct {
			SessionID int `json:"session_id"`
		}
		yielded := execution.Result != nil && json.Unmarshal(execution.Result.Details, &result) == nil && result.SessionID > 0
		r.finishProcessStart(inv.ExecutionID, yielded)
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
		if r.service.options.Services.Channels && domain.IsMessageTool(record.Invocation.Call.Name) {
			result.Content = core.Text(`{"sent":null,"error":"message send attempt was interrupted"}`)
		}
		if err := session.ResolveTool(ctx, record.Invocation.ExecutionID, core.ToolExecution{Result: &result}); err != nil {
			return core.SessionSnapshot{}, err
		}
	}
	return r.snapshot()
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
	return &trackedProcess{
		Process:  process,
		observer: observer,
		output:   &observedOutput{ReadCloser: process.Output(), observer: observer},
	}, nil
}

type trackedProcess struct {
	standardtools.Process
	observer *processObserver
	output   io.ReadCloser
}

func (p *trackedProcess) Output() io.ReadCloser {
	return p.output
}

func (p *trackedProcess) Wait() (int, error) {
	code, err := p.Process.Wait()
	p.observer.markExited(code, err)
	return code, err
}
