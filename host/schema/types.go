// Package schema contains the public data shared by host and the built-in application.
package schema

import (
	"context"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/models"
)

// Services is an opt-in set. The zero value is a model-only workspace.
type Services struct {
	Computers, Channels, Search, Subagents, Recall bool
	// WorkGraph enables Bot-scoped work records, references and context.
	// It is independent of history search and delegation.
	WorkGraph bool
	// Schedules and WakeEndpoints have independent workers. Receiving a new
	// event from a Daemon also requires Computers and a mounted tunnel.
	Schedules, WakeEndpoints bool
	// Sync and publish managed Skills on permanent Computers. Independent
	// of discovery of existing project and user files.
	ManagedSkills bool
}

// SessionScope is determined from stored ownership, including for forks and children.
type SessionScope struct {
	BotID, SessionID, RootSessionID string
}

// SessionConfig binds application behavior to one open session. Callbacks may
// run concurrently, including during previews. Capture services, never a request
// or the context used to open the session. Do not reenter the session from them.
type SessionConfig struct {
	// Instructions is evaluated before sizing and freezing a new request.
	Instructions func(context.Context) (string, error)
	// Tools is evaluated on open and before a fresh run. Change the version
	// whenever the implementation changes. Check live permissions at execution.
	Tools func(context.Context) ([]core.Tool, error)
	// Only one collector may be set. The read-only variant must never retain
	// or modify borrowed data. Return only changes to persist at this boundary.
	CollectContext         core.CollectContext
	CollectContextReadOnly core.CollectContext
	BeforeToolCall         core.BeforeToolCall
	AfterToolCall          core.AfterToolCall
	// These options omit built-in tools from this session's model context.
	// Resource authorization is still enforced independently at execution.
	OmitComputers, OmitSearch, OmitSubagents bool
	OmitWorkGraph                            bool
	// Keep computer tools but let the host supply its own usage guidance.
	OmitComputerInstructions bool
}

type ConfigureSession func(context.Context, SessionScope) (SessionConfig, error)

type Meta struct {
	ID        string    `json:"id"`
	Revision  int64     `json:"revision"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Bot struct {
	Meta
	Name                     string                 `json:"name"`
	Avatar                   string                 `json:"avatar,omitempty"`
	Persona                  string                 `json:"persona,omitempty"`
	DefaultModelID           string                 `json:"default_model_id,omitempty"`
	DefaultReasoning         *core.ReasoningOptions `json:"default_reasoning,omitempty"`
	ModelPriority            []core.ModelSelection  `json:"model_priority,omitempty"`
	ModelAutoRestore         bool                   `json:"model_auto_restore"`
	HandoffEnabled           bool                   `json:"handoff_enabled"`
	IntelligentUIEnabled     bool                   `json:"intelligent_ui_enabled"`
	WorkGraphDisabled        bool                   `json:"work_graph_disabled,omitempty"`
	ProbeModelID             string                 `json:"probe_model_id,omitempty"`
	ProbeReasoning           *core.ReasoningOptions `json:"probe_reasoning,omitempty"`
	ActivitySummaryMode      string                 `json:"activity_summary_mode,omitempty"`
	ActivitySummaryModelID   string                 `json:"activity_summary_model_id,omitempty"`
	ActivitySummaryReasoning *core.ReasoningOptions `json:"activity_summary_reasoning,omitempty"`
	SearchProviderID         string                 `json:"search_provider_id,omitempty"`
	AllowedComputers         []string               `json:"allowed_computers"`
	DefaultComputerID        string                 `json:"default_computer_id,omitempty"`
	Deletion                 bool                   `json:"deletion,omitempty"`
}

type Input struct {
	ID       string   `json:"id"`
	Text     string   `json:"text"`
	Files    []string `json:"files,omitempty"`
	Mode     string   `json:"mode,omitempty"`
	WorkRefs []string `json:"work_refs,omitempty"`
}

type Receipt struct {
	InputID    string    `json:"input_id"`
	SessionID  string    `json:"session_id"`
	Digest     string    `json:"digest"`
	AcceptedAt time.Time `json:"accepted_at"`
	EntryID    string    `json:"entry_id,omitempty"`
	State      string    `json:"state"`
	Error      string    `json:"error,omitempty"`
	RunID      string    `json:"-"`
}

// ModelInfo is the selection metadata common to both APIs.
type ModelInfo struct {
	ID                string                    `json:"id"`
	Name              string                    `json:"name"`
	ModelID           string                    `json:"model_id"`
	ProviderName      string                    `json:"provider_name"`
	ContextWindow     int                       `json:"context_window"`
	MaxInputTokens    int                       `json:"max_input_tokens,omitempty"`
	MaxOutputTokens   int                       `json:"max_output_tokens"`
	Images            string                    `json:"images"`
	DefaultReasoning  core.ReasoningOptions     `json:"default_reasoning"`
	ReasoningControls *models.ReasoningControls `json:"reasoning_controls"`
}

// Model is a workspace profile. ID selects the profile, ModelID identifies
// the upstream model. Available reflects local configuration, not a probe.
type Model struct {
	ModelInfo
	ProviderID        string `json:"provider_id"`
	Available         bool   `json:"available"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
}
