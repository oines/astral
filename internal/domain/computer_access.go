package domain

import "slices"

// RootSessionID returns the owning root Session identity for a Session or its
// direct subagent.
func RootSessionID(session Session) string {
	if session.SubagentParentID != "" {
		return session.SubagentParentID
	}
	return session.ID
}

// ComputerAllowedForSession reports whether the given Session may use the given
// Computer. Permanent Computers follow Agent.AllowedComputers; temporary
// Computers are scoped strictly to their owning root Session and its subagents.
func ComputerAllowedForSession(agent Agent, session Session, computer Computer) bool {
	if computer.ID == "" || computer.Revoked {
		return false
	}
	if computer.Temporary {
		if computer.OwnerSessionID == "" || computer.OwnerAgentID == "" {
			return false
		}
		return session.AgentID == computer.OwnerAgentID && RootSessionID(session) == computer.OwnerSessionID
	}
	return agent.AllowsComputer(computer.ID)
}

// AllowsComputer checks the permanent grant only. Sessions must additionally
// validate current revocation and the root of a temporary attachment.
func (a Agent) AllowsComputer(id string) bool {
	return slices.Contains(a.AllowedComputers, id)
}

// CheckAssignment is shared by onboarding and ordinary Bot changes.
func (c Computer) CheckAssignment() error {
	if c.Revoked {
		return Invalid("a revoked Computer cannot be assigned")
	}
	if c.Temporary {
		return Invalid("a temporary Computer belongs only to its Session")
	}
	return nil
}
