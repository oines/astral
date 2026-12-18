package harness

import (
	_ "embed"

	"github.com/oines/astral/internal/domain"
)

//go:embed prompts/im-compaction.md
var imCompactionPrompt string

func (r *runtime) compactionPromptFor(record domain.Session) string {
	// A child shares its root’s tool prefix, but summarizes its own work.
	if r.subagent == nil && record.SubagentParentID == "" && record.BindingID != "" {
		return imCompactionPrompt
	}
	// An unset Host override leaves the Core default in effect.
	return ""
}
