//go:build !daemon

package computers

import (
	"context"
	"slices"
	"strings"

	"github.com/oines/astral/internal/domain"
)

// Discover uses a boot-pinned authorized connection and an explicit capability.
// Old daemons are reported as unsupported, never scanned via the Server's disk.
func (h *Hub) Discover(ctx context.Context, b domain.ExecutionBinding) (EnvironmentDiscovery, error) {
	peer, err := h.Peer(ctx, b)
	if err != nil {
		return EnvironmentDiscovery{}, err
	}
	h.mu.RLock()
	active := h.live[b.ComputerID]
	current := active != nil && active.peer == peer
	supported := current && slices.Contains(active.hello.Capabilities, EnvironmentDiscoveryCapability)
	botShared := current && slices.Contains(active.hello.Capabilities, ManagedSkillsCapability)
	h.mu.RUnlock()
	if !supported {
		result := UnavailableDiscovery("unsupported", "This Computer's daemon does not support environment discovery.")
		result.ComputerID, result.CWD = b.ComputerID, b.CWD
		return result, nil
	}
	var result EnvironmentDiscovery
	if err = peer.JSON(ctx, EnvironmentDiscoveryCapability, Call{Binding: b}, &result); err != nil {
		return EnvironmentDiscovery{}, err
	}
	if err = h.Validate(ctx, b); err != nil {
		return EnvironmentDiscovery{}, err
	}
	if result.ComputerID != b.ComputerID || result.CWD != b.CWD {
		return EnvironmentDiscovery{}, domain.Invalid("environment discovery returned a different execution binding")
	}
	if !botShared {
		filterLegacySharedSkills(&result)
	}
	return result, nil
}

// An older Daemon can discover its legacy server-wide skills even with
// synchronization disabled. Only expose shared skills from a Bot-scoped Daemon.
func filterLegacySharedSkills(result *EnvironmentDiscovery) {
	var legacyRoots []string
	result.SkillRoots = slices.DeleteFunc(result.SkillRoots, func(root DiscoveryRoot) bool {
		if root.Scope != sharedSkillScope {
			return false
		}
		legacyRoots = append(legacyRoots, root.Path)
		return true
	})
	result.Skills = slices.DeleteFunc(result.Skills, func(skill DiscoveredSkill) bool {
		return skill.Scope == sharedSkillScope
	})
	result.Issues = slices.DeleteFunc(result.Issues, func(issue DiscoveryIssue) bool {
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
