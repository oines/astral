//go:build !daemon

package computers

import (
	"context"
	"slices"
	"strings"

	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
)

// Discover uses a boot-pinned authorized connection and an explicit capability.
// Old daemons are reported as unsupported, never scanned via the Server's disk.
func (h *Hub) Discover(ctx context.Context, b domain.ExecutionBinding) (EnvironmentDiscovery, error) {
	return h.DiscoverWithOptions(ctx, b, nil)
}

// DiscoverWithOptions replaces every default source when options are supplied.
// An empty selection disables discovery without sending an RPC.
func (h *Hub) DiscoverWithOptions(ctx context.Context, b domain.ExecutionBinding, options *schema.DiscoveryOptions) (EnvironmentDiscovery, error) {
	peer, err := h.Peer(ctx, b)
	if err != nil {
		return EnvironmentDiscovery{}, err
	}
	method := EnvironmentDiscoveryCapability
	if options != nil {
		if len(options.SkillRoots) == 0 && len(options.GuidanceFiles) == 0 {
			return emptyDiscovery(b), nil
		}
		method = customDiscoveryCapability
	}
	h.mu.RLock()
	active := h.live[b.ComputerID]
	current := active != nil && active.peer == peer
	supported := current && slices.Contains(active.hello.Capabilities, method)
	botShared := current && slices.Contains(active.hello.Capabilities, ManagedSkillsCapability)
	h.mu.RUnlock()
	if !supported {
		result := UnavailableDiscovery("unsupported", "This Computer's daemon does not support the requested environment discovery.")
		result.ComputerID, result.CWD = b.ComputerID, b.CWD
		return result, nil
	}
	var result EnvironmentDiscovery
	if err = peer.JSON(ctx, method, Call{Binding: b, Discovery: options}, &result); err != nil {
		return EnvironmentDiscovery{}, err
	}
	if err = h.Validate(ctx, b); err != nil {
		return EnvironmentDiscovery{}, err
	}
	if result.ComputerID != b.ComputerID || result.CWD != b.CWD {
		return EnvironmentDiscovery{}, domain.Invalid("environment discovery returned a different execution binding")
	}
	if !botShared || h.Skills == nil {
		filterLegacySkills(&result, h.Skills != nil)
	}
	return result, nil
}

// Older Daemons can return stale installations even with sync disabled.
// When enabled, retain built-ins but never server-wide legacy shared skills.
func filterLegacySkills(result *EnvironmentDiscovery, keepBuiltin bool) {
	hidden := func(scope string) bool {
		return scope == sharedSkillScope || (!keepBuiltin && scope == builtinSkillScope)
	}
	var legacyRoots []string
	result.SkillRoots = slices.DeleteFunc(result.SkillRoots, func(root DiscoveryRoot) bool {
		if !hidden(root.Scope) {
			return false
		}
		legacyRoots = append(legacyRoots, root.Path)
		return true
	})
	result.Skills = slices.DeleteFunc(result.Skills, func(skill DiscoveredSkill) bool {
		return hidden(skill.Scope)
	})
	result.Issues = slices.DeleteFunc(result.Issues, func(issue DiscoveryIssue) bool {
		if !keepBuiltin && issue.Code == "managed_skills_unavailable" {
			return true
		}
		for _, root := range legacyRoots {
			// The Daemon's path syntax can differ from the Server's.
			if issue.Path == root || strings.HasPrefix(issue.Path, root+"/") || strings.HasPrefix(issue.Path, root+"\\") {
				return true
			}
		}
		return false
	})
	if result.Status == "partial" && len(result.Issues) == 0 {
		result.Status = "ok"
	}
}
