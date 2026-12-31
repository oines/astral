package harness

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/modelbridge"
)

// The first line identifies Host-owned prompts, including configurations
// saved before the role-specific coordination instructions were split out.
const legacyHostPromptHeading = "Use spawn_agent proactively for long-running work, independent investigations and work that can proceed in parallel."
const sessionIdentityHeading = "Current Astral Session identity:"
const identityInstruction = `Use the latest Host message headed "` + sessionIdentityHeading + `" for your role, session ID and API targets, even when the shared system prompt names the root session.`
const delegationHeading = identityInstruction + " Only the root may spawn subagents"
const controlInstruction = ". Use agent_control only for your own direct children."
const hostPromptHeading = delegationHeading + " or use IM messaging tools" + controlInstruction

const progressInstructions = `
Subagent progress reports reach the parent without waking it. A natural run end or failure reactivates an idle parent. Check the report for the actual outcome.
`
const coordinationInstructions = hostPromptHeading + progressInstructions

const environmentInstructions = `Use the latest "` + environmentSnapshotHeading + `" and subsequent updates. Each update replaces only the fields it names. Environment and <current_time> messages are informational. Use event timestamps and the configured timezone. <current_time> records the time of the Host update.`
const computerBasics = environmentInstructions + `
File and shell tools use the selected Computer and session working directory. A shell cd or per-command workdir does not change that directory. Existing processes and file references stay on their original Computer. Sessions sharing an AgentHome share its files.
In Web replies, link files with [name](astral-file://<computer_id>?path=<URL-encoded-path>) or embed images with ![description](astral-file://<computer_id>?path=<URL-encoded-path>).
`
const defaultDiscoveryInstructions = `Follow discovery.agents_md.content for the current directory. After switching directories, use the new AGENTS.md. Read each relevant SKILL.md before use. If discovery is unavailable, files may still exist.
`
const computerAPIInstructions = `When local_api is available, use exec_command on the selected Computer to GET local_api.capabilities_url. The directory covers history, chats, files and more. Scripts can also call mounted MCP tools through the mcp capability. Resolve paths against local_api.base_url.
Every request, including discovery, needs an Authorization header with Bearer followed by a space and the current command's ASTRAL_API_TOKEN. Read it from the environment. Keep this command-scoped token out of URLs, logs, files and process arguments. It can be revoked even while the command is running.`

const computerInstructions = computerBasics + defaultDiscoveryInstructions + computerAPIInstructions
const selectedEnvironmentInstructions = `Use current_computer.instructions only for the currently selected Computer. An available Computer can be used directly. Follow any guidance provided in discovery.agents_md or discovery.guidance for the current directory. Read relevant discovered skills before use.
`

const commonSystemPrompt = coordinationInstructions + computerInstructions

const webReplyInstructions = "\nThe root replies directly on Astral Web."
const webFileInstructions = " Share reviewable drafts as file or image links while work continues. Keep versions separate for comparison."
const webSystemPrompt = commonSystemPrompt + webReplyInstructions + webFileInstructions

const imPromptHeading = "For a user-facing root Session bound to an IM chat,"

const imReplyInstructions = "\n" + imPromptHeading + ` text you output directly is shown only on the web page; the user in the IM chat cannot see it. Use send_message to send replies and progress updates to that chat. The system supplies the bound destination. Messages identify their source and author. IM observations are passive context; an IM trigger asks you to handle the referenced message. Finishing without send_message sends nothing to the IM chat.
Each IM observation's conversation-id identifies its historical source; the current binding does not change the source of earlier observations.
` + messages.ChatMetadataNotice + "\n" + messages.ReactionContextNotice
const imSystemPrompt = commonSystemPrompt + imReplyInstructions

const personaSeparator = "\n\n"
const identityHeading = "Current Astral identity:\n"

//go:embed prompts/intelligent-ui.md
var intelligentUIGuide string

// Generated from the renderer catalog by pnpm exec vitest run packages/intelligent-ui/prompt -u.
//
//go:embed prompts/intelligent-ui-components.txt
var intelligentUIComponents string

var intelligentUIPrompt = strings.ReplaceAll(strings.TrimSpace(intelligentUIGuide)+"\n"+strings.TrimSpace(intelligentUIComponents), "\r\n", "\n")

type promptIdentity struct {
	Agent struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"agent"`
	Session struct {
		ID             string `json:"id"`
		Source         string `json:"source"`
		ConversationID string `json:"conversation_id,omitempty"`
	} `json:"session"`
}

func systemPromptFor(record domain.Session) string {
	if len(record.ChatBindings) > 0 {
		return multiChatPrompt(record.ChatBindings)
	}
	if record.BindingID != "" {
		// Keep the request's chat identity together with its selected tool schema.
		// Preparation expands this reference with fresh metadata for that chat.
		return imSystemPrompt + personaSeparator + messages.ChatContextHeading + "\nconversation-id: " + string(encode(record.ConversationID))
	}
	return webSystemPrompt
}

const writingInstructions = `## Writing

Use the user's language unless instructed otherwise.

Write for humans, even when writing for yourself or other agents.

Use clear, natural language. Organize ideas into readable paragraphs. Use headings and lists when they help.

Be concise without sacrificing clarity, nuance or readability.`

const userExperience = `## User Experience

For user-facing communication, follow the user's current instructions and configured Persona over these defaults.

Be a thoughtful, independent collaborator. Understand the user's intent, including when to discuss and when to act.

Speak naturally. Be specific, avoid formulaic language, and adapt to the user's tone and desired depth.

Use memory naturally. Share meaningful discoveries, decisions and outcomes. Users usually don't care about your internal implementation details or parameters.

Respect the user's attention. Know when to elaborate and when to stop.`

func composeSystemPrompt(hostPrompt, persona string, includeUI bool) string {
	hostPrompt += personaSeparator + writingInstructions + personaSeparator + userExperience
	// Web, IM and subagents share the Bot's guide. The destination of each
	// reply determines whether the model should use it.
	if includeUI {
		hostPrompt += personaSeparator + intelligentUIPrompt
	}
	if strings.TrimSpace(persona) != "" {
		hostPrompt += personaSeparator + persona
	}
	return hostPrompt
}

func (r *runtime) currentSystemPrompt(ctx context.Context, hostPrompt string, tools []core.ToolDefinition) (string, error) {
	var agent domain.Agent
	if err := r.service.Store.Get(ctx, "agents", r.agentID, &agent); err != nil {
		return "", err
	}
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.prefixSourceID(), &record); err != nil {
		return "", err
	}
	if record.Deletion != nil || record.AgentID != r.agentID {
		return "", domain.Forbidden("Session prefix source is unavailable")
	}
	var identity promptIdentity
	identity.Agent.ID, identity.Agent.Name = agent.ID, agent.Name
	identity.Session.ID, identity.Session.Source = record.ID, record.Source
	hostInstructions, _, _ := strings.Cut(hostPrompt, personaSeparator)
	switch {
	case strings.Contains(hostInstructions, "\n"+multiIMHeading):
		directory, err := r.connectedChats(ctx, hostPrompt)
		if err != nil {
			return "", err
		}
		hostPrompt = r.instructionsWithReply(multiIMInstructions) + personaSeparator + directory
	case strings.Contains(hostInstructions, "\n"+imPromptHeading):
		conversationID, err := promptConversationID(hostPrompt)
		if err != nil {
			return "", err
		}
		identity.Session.ConversationID = conversationID
		var conversation domain.Conversation
		if err := r.service.Store.Get(ctx, "conversations", conversationID, &conversation); err != nil {
			return "", err
		}
		var connection domain.Connection
		if err := r.service.Store.Get(ctx, "connections", conversation.ConnectionID, &connection); err != nil {
			return "", err
		}
		if connection.AgentID != r.agentID {
			return "", domain.Forbidden("chat account belongs to another Bot")
		}
		hostPrompt = r.activeInstructions(true) + personaSeparator + messages.ChatContext(connection, conversation)
	default:
		hostPrompt = r.activeInstructions(false)
	}
	var graph string
	if r.usesWorkGraph() && slices.ContainsFunc(tools, func(d core.ToolDefinition) bool { return d.Name == "work" }) {
		graph = personaSeparator + workInstructions
	}
	hostPrompt += graph + personaSeparator + identityHeading + string(encode(identity))
	if resolve := r.application.Instructions; resolve != nil {
		instructions, err := resolve(ctx)
		if err != nil {
			return "", err
		}
		if instructions != "" {
			hostPrompt += personaSeparator + instructions
		}
	}
	if record.GroupID != "" {
		group, err := r.service.SessionGroup(ctx, record)
		if err != nil {
			return "", err
		}
		if instructions := messages.GroupInstructions(group); instructions != "" {
			if strings.TrimSpace(agent.Persona) == "" {
				agent.Persona = instructions
			} else {
				agent.Persona += personaSeparator + instructions
			}
		}
	}
	return composeSystemPrompt(hostPrompt, agent.Persona, agent.IntelligentUIEnabled), nil
}

// Keep the identity marker even for a child with no delegation tools.
// Core's frozen prompt is also used to distinguish main calls from summaries.
func (r *runtime) activeInstructions(im bool) string {
	if im {
		return r.instructionsWithReply(imReplyInstructions)
	}
	return r.instructionsWithReply(webReplyInstructions)
}

func (r *runtime) instructionsWithReply(reply string) string {
	// Keep the full standalone variants as constants on the request path.
	computer := r.usesComputers() && !r.application.OmitComputerInstructions
	delegation := r.usesSubagents()
	channels := r.service.options.Services.Channels
	if computer && r.service.options.DescribeComputer == nil && delegation && channels {
		switch reply {
		case imReplyInstructions:
			return imSystemPrompt
		case multiIMInstructions:
			return multiIMSystemPrompt
		default:
			return webSystemPrompt
		}
	}
	coordination := identityInstruction + "\n"
	if delegation {
		coordination = coordinationInstructions
		if !channels {
			coordination = delegationHeading + controlInstruction + progressInstructions
		}
	}
	environment := environmentInstructions
	if computer {
		environment = computerInstructions
		if r.service.options.DescribeComputer != nil {
			environment = computerBasics + selectedEnvironmentInstructions + computerAPIInstructions
		}
		if reply == webReplyInstructions {
			reply += webFileInstructions
		}
	}
	return coordination + environment + reply
}

func (r *runtime) prefixSourceID() string {
	if r.prefixRootID != "" {
		return r.prefixRootID
	}
	return r.id
}

// Fixed Host instructions contain no blank paragraphs. Their first metadata
// block therefore identifies the selected variant even after wording changes.
// Later blocks, including a persona's examples, cannot select another chat.
func hostPromptMetadata(prompt string) (string, bool) {
	if !strings.HasPrefix(prompt, identityInstruction) && !strings.HasPrefix(prompt, legacyHostPromptHeading+"\n") {
		return "", false
	}
	_, tail, found := strings.Cut(prompt, personaSeparator)
	if !found {
		return "", true
	}
	block, _, _ := strings.Cut(tail, personaSeparator)
	return block, true
}

// promptConversationID only reads the first Host-owned metadata block.
func promptConversationID(prompt string) (string, error) {
	metadata, host := hostPromptMetadata(prompt)
	block, ok := strings.CutPrefix(metadata, messages.ChatContextHeading+"\n")
	if !host || !ok {
		return "", domain.Invalid("IM system prompt is missing its chat reference")
	}
	for line := range strings.SplitSeq(block, "\n") {
		if value, ok := strings.CutPrefix(line, "conversation-id: "); ok {
			var id string
			if err := json.Unmarshal([]byte(value), &id); err != nil || id == "" {
				return "", domain.Invalid("IM system prompt has an invalid chat reference")
			}
			return id, nil
		}
	}
	return "", domain.Invalid("IM system prompt is missing its chat reference")
}

// sessionModel prepares current identity, Bot persona and IM chat metadata before
// Core measures and freezes the request. An in-flight request, retry or recovered
// attempt retains its frozen prompt. Auxiliary calls are not replaced.
type sessionModel struct {
	core.Model
	runtime   *runtime
	selection core.ModelSelection
	cooling   bool
}

func (m sessionModel) Stream(ctx context.Context, request core.Request, emit func(core.ModelEvent)) (core.Reply, error) {
	return m.stream(ctx, request, emit, func(ctx context.Context, emit func(core.ModelEvent)) (core.Reply, error) {
		return m.Model.Stream(ctx, request, emit)
	})
}

func (m sessionModel) stream(ctx context.Context, request core.Request, emit func(core.ModelEvent), invoke func(context.Context, func(core.ModelEvent)) (core.Reply, error)) (core.Reply, error) {
	if _, host := hostPromptMetadata(request.SystemPrompt); m.runtime.subagent != nil && host {
		// Preparation can temporarily refuse SelectModel. Once this request is
		// frozen, apply the saved selection for its successor before sending it.
		// Auxiliary compaction requests have their own System prompt and do not
		// change the selection for the next request.
		s := m.runtime.service
		release, err := s.treeLocks.Lock(ctx, m.runtime.prefixSourceID())
		if err != nil {
			return core.Reply{}, err
		}
		if err = m.runtime.requireRunnable(ctx); err == nil && m.runtime.mu.TryLock() {
			err = m.runtime.syncSubagentModel(ctx)
			m.runtime.mu.Unlock()
		}
		release()
		if err != nil && !errors.Is(err, core.ErrBusy) {
			return core.Reply{}, err
		}
	} else if err := m.runtime.requireRunnable(ctx); err != nil {
		return core.Reply{}, err
	}
	reply, err := invoke(ctx, emit)
	if err != nil {
		return reply, m.runtime.modelFallbackCallError(ctx, m.selection, err)
	}
	if ctx.Err() == nil && reply.Message.Role == core.RoleAssistant &&
		(reply.Message.FinishReason == core.FinishStop || reply.Message.FinishReason == core.FinishToolCalls) &&
		reply.Message.Validate() == nil {
		m.runtime.recordModelFallbackSuccess(ctx, m.Model.Spec().ID)
	}
	return reply, nil
}

func (m sessionModel) PrepareExecution(ctx context.Context, request core.Request) (core.RequestExecution, error) {
	// A task can run out of healthy candidates, or another Session can
	// confirm an outage between steps. Fail locally before freezing a wire
	// request. Inspection, passive maintenance and manual Compact still work.
	if m.cooling {
		snapshot, err := m.runtime.snapshot()
		if err != nil {
			return nil, err
		}
		if snapshot.Running {
			return nil, &core.ModelError{Code: "model_cooldown", Cause: errModelCooldown}
		}
	}
	preparer, ok := m.Model.(core.RequestExecutionPreparer)
	if !ok {
		return nil, nil
	}
	execution, err := preparer.PrepareExecution(ctx, request)
	if err != nil {
		return execution, m.runtime.modelFallbackCallError(ctx, m.selection, err)
	}
	if execution == nil {
		return nil, nil
	}
	return core.RequestExecutionFunc(func(ctx context.Context, emit func(core.ModelEvent)) (core.Reply, error) {
		return m.stream(ctx, request, emit, execution.Stream)
	}), nil
}

func (m sessionModel) PrepareRequest(ctx context.Context, request core.Request) (core.Request, error) {
	var err error
	if preparer, ok := m.Model.(core.RequestPreparer); ok {
		request, err = preparer.PrepareRequest(ctx, request)
		if err != nil {
			return request, err
		}
	}
	return m.preparePrompt(ctx, request)
}

func (m sessionModel) ProjectRequest(ctx context.Context, request core.Request) (core.Request, error) {
	var projected core.Request
	var err error
	if projector, ok := m.Model.(core.RequestProjector); ok {
		projected, err = projector.ProjectRequest(ctx, request)
	} else {
		projected, err = core.PrepareRequest(ctx, m.Model, request)
	}
	if err != nil {
		return core.Request{}, err
	}
	return m.preparePrompt(ctx, projected)
}

func (m sessionModel) preparePrompt(ctx context.Context, request core.Request) (core.Request, error) {
	var err error
	// Keep the Host variant and chat identity selected with the tool schema.
	// Only metadata and Bot settings are fresh; never re-read the Session's binding.
	if _, host := hostPromptMetadata(request.SystemPrompt); host {
		request.SystemPrompt, err = m.runtime.currentSystemPrompt(ctx, request.SystemPrompt, request.Tools)
	}
	return request, err
}

func (m sessionModel) EstimateTokens(ctx context.Context, request core.Request) (int, error) {
	return modelbridge.EstimateTokens(ctx, m.Model, request)
}

func (m sessionModel) ValidateRequest(ctx context.Context, request core.Request) error {
	if validator, ok := m.Model.(core.RequestValidator); ok {
		if err := validator.ValidateRequest(ctx, request); err != nil {
			return errors.Join(err, m.runtime.recordModelFallbackFailure(ctx, m.selection, err))
		}
	}
	return nil
}

func (m sessionModel) ValidateRequestReadOnly(ctx context.Context, request core.Request) error {
	return core.ValidateRequest(ctx, m.Model, request)
}

func (m sessionModel) CanRecoverRequest(cause error) bool {
	return modelbridge.CanRecoverModelRequest(m.Model, cause)
}

func (m sessionModel) RecoverRequest(ctx context.Context, request core.Request, cause error) (core.Request, bool, error) {
	// Core already isolated the request at its public recovery boundary.
	if recoverer, ok := m.Model.(core.ModelRequestRecoverer); ok {
		return recoverer.RecoverRequest(ctx, request, cause)
	}
	return core.Request{}, false, nil
}
