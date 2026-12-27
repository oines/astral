package harness

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

type MessageArgs struct {
	domain.MessageOptions
	Text        string                `json:"text"`
	ReplyTo     string                `json:"reply_to,omitempty"`
	Attachments []string              `json:"attachments,omitempty"`
	Parts       []domain.OutboundPart `json:"parts,omitempty"`
}

type MessageTarget struct {
	BindingID      string                   `json:"binding_id"`
	ConversationID string                   `json:"conversation_id"`
	Source         *domain.ExecutionBinding `json:"source,omitempty"`
}

type Messenger interface {
	MessageTool(context.Context, string, string) (core.ToolDefinition, error)
	SendMessage(context.Context, string, string, string, MessageTarget, MessageArgs) ([]domain.Outbox, error)
}

type sendMessageTool struct{ runtime *runtime }

func (t sendMessageTool) Definition() core.ToolDefinition {
	if t.runtime != nil && t.runtime.messageTool.Name != "" {
		return t.runtime.messageTool
	}
	return DefaultMessageTool()
}

// DefaultMessageTool is registered while a Session has no IM binding; it is
// omitted from model requests until a destination has been selected.
func DefaultMessageTool() core.ToolDefinition {
	return core.ToolDefinition{Name: "send_message", Version: "astral-4", Sequential: true,
		Description: "Sends text and attachments to this Session's bound IM chat.",
		Parameters:  json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"},"reply_to":{"type":"string"},"attachments":{"type":"array","items":{"type":"string","minLength":1}}},"required":["text"],"additionalProperties":false}`)}
}

func (r *runtime) messageToolFor(ctx context.Context, record domain.Session) (core.ToolDefinition, error) {
	if record.BindingID == "" || r.service.IM == nil {
		return DefaultMessageTool(), nil
	}
	return r.service.IM.MessageTool(ctx, record.AgentID, record.ConversationID)
}

// Core registers immutable tool declarations and compaction policy. A stopped
// binding change opens the same committed Session with its new configuration,
// keeping the tool backend (including running Computer processes) and history.
func (r *runtime) syncBindingConfig(ctx context.Context, record domain.Session) error {
	definition, err := r.messageToolFor(ctx, record)
	prompt := r.compactionPromptFor(record)
	if err != nil || reflect.DeepEqual(definition, r.messageTool) && prompt == r.compactionPrompt {
		return err
	}
	if err = r.closeCoreForReopen(ctx, true); err != nil {
		return err
	}
	r.imInspector = nil
	previousTool, previousPrompt := r.messageTool, r.compactionPrompt
	r.messageTool, r.compactionPrompt = definition, prompt
	if err = r.reopenCore(ctx, r.coreConfig(record)); err != nil {
		r.messageTool, r.compactionPrompt = previousTool, previousPrompt
		return err
	}
	return nil
}

func (t sendMessageTool) Bind(ctx context.Context, inv core.Invocation) (json.RawMessage, error) {
	r := t.runtime
	if r.subagent != nil {
		return nil, notExecuted("subagent_forbidden", domain.Forbidden("only the user-facing root Session can send messages"))
	}
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return nil, err
	}
	if record.BindingID == "" {
		return nil, notExecuted("chat_unbound", domain.Conflict("this Session has no bound chat"))
	}
	var args MessageArgs
	if err := json.Unmarshal(inv.Call.Arguments, &args); err != nil {
		return nil, err
	}
	target := MessageTarget{BindingID: record.BindingID, ConversationID: record.ConversationID}
	needsComputer := false
	for _, attachment := range args.Attachments {
		needsComputer = needsComputer || !strings.HasPrefix(attachment, "astral-file://")
	}
	for _, part := range args.Parts {
		needsComputer = needsComputer || part.Path != ""
	}
	if needsComputer {
		source, err := r.bindComputer(ctx, inv.ExecutionID)
		if err != nil {
			return nil, notExecuted("computer_unavailable", err)
		}
		target.Source = &source
	}
	return encode(target), nil
}

func (t sendMessageTool) Execute(ctx context.Context, inv core.Invocation, _ func(core.ToolProgress)) (core.ToolExecution, error) {
	if hub := t.runtime.service.Hub; hub != nil && hub.AcquireComputer != nil {
		defer hub.FinishToolUse(inv.ExecutionID)
	}
	if err := t.runtime.requireRunnable(ctx); err != nil {
		return core.ToolExecution{}, notExecuted("session_archived", err)
	}
	var args MessageArgs
	if err := json.Unmarshal(inv.Call.Arguments, &args); err != nil {
		return core.ToolExecution{}, err
	}
	var target MessageTarget
	if err := json.Unmarshal(inv.Binding, &target); err != nil {
		return core.ToolExecution{}, err
	}
	r := t.runtime
	if r.subagent != nil {
		return core.ToolExecution{}, notExecuted("subagent_forbidden", domain.Forbidden("only the user-facing root Session can send messages"))
	}
	if r.service.IM == nil {
		return core.ToolExecution{}, notExecuted("im_unavailable", domain.Offline("IM service is unavailable"))
	}
	if hub := r.service.Hub; target.Source != nil && hub != nil && hub.AcquireComputer != nil {
		if err := hub.StartToolUse(ctx, inv.ExecutionID, *target.Source); err != nil {
			return core.ToolExecution{}, notExecuted("computer_unavailable", err)
		}
	}
	receipts, err := r.service.IM.SendMessage(ctx, r.agentID, r.id, inv.ExecutionID, target, args)
	return messageSendResult(receipts, err), nil
}

func messageSendResult(receipts []domain.Outbox, err error) core.ToolExecution {
	sent := err == nil
	result := struct {
		Sent       *bool    `json:"sent"`
		Error      string   `json:"error,omitempty"`
		MessageIDs []string `json:"message_ids,omitempty"`
	}{Sent: &sent}
	for _, receipt := range receipts {
		result.MessageIDs = append(result.MessageIDs, receipt.PlatformMessageIDs...)
		if err != nil && (receipt.Status == "unknown" || receipt.Status == "dispatching" || receipt.Status == "pending") {
			result.Sent = nil
		}
	}
	outcome := core.OutcomeSucceeded
	if err != nil {
		outcome, result.Error = core.OutcomeFailed, err.Error()
		for _, receipt := range receipts {
			if receipt.Error != "" {
				result.Error = receipt.Error
				break
			}
		}
	}
	return core.ToolExecution{Result: &core.ToolResult{Content: core.Text(string(encode(result))), Outcome: outcome, IsError: err != nil}}
}
