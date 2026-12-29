// Public hooks describe the host's devices. A workspace owns its own hooks.
package schema

import "context"

// ComputerScope identifies the target of an operation. In particular, a file
// can belong to a different Computer from the session's current selection.
type ComputerScope struct {
	SessionScope
	ComputerID string
}

// AcquireComputer runs for active use after authorization. Return when the
// device is ready to bind (WaitComputer can wait for an authenticated peer).
// A nil release is fine. A successful non-nil release runs once after use,
// including asynchronous processes, transfers and failures. The context only
// bounds acquisition. Callbacks may run concurrently, even for one Computer.
// Do not reenter a session from a callback. Pass through ordinary devices by
// returning nil, nil. The host owns provisioning and idle policy.
type AcquireComputer func(context.Context, ComputerScope) (release func(), err error)

// DescribeComputer is a passive, read-only lookup, including for disconnected
// targets. It may run on each model request for each allowed Computer. Use
// local metadata, never provision a device here or reenter the session.
type DescribeComputer func(context.Context, ComputerScope) (ComputerEnvironment, error)

// ComputerEnvironment has zero-value defaults for regular Astral Computers.
// Fields are model-visible. Never put credentials here.
type ComputerEnvironment struct {
	// DefaultCWD is an existing absolute directory on the target. Explicit
	// session directories take precedence. AgentHome is unchanged.
	DefaultCWD string
	// Instructions apply only while this Computer is selected.
	Instructions string
	// Available overrides the model's view of usability. It does not change
	// authentication, authorization, or the actual Online connection state.
	Available *bool
	// nil preserves standard discovery. An empty options value disables it.
	Discovery *DiscoveryOptions
}

// DiscoveryOptions selects absolute paths on the Computer. By default these
// replace all sources. Restricting discovery does not restrict filesystem access.
type DiscoveryOptions struct {
	// IncludeDefaults keeps the home, project and authorized managed sources,
	// then appends the host's paths to the same scan.
	IncludeDefaults bool     `json:"include_defaults,omitempty"`
	SkillRoots      []string `json:"skill_roots,omitempty"`
	GuidanceFiles   []string `json:"guidance_files,omitempty"`
}
