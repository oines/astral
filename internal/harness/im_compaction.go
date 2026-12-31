package harness

import (
	_ "embed"

	"github.com/oines/astral/internal/domain"
)

//go:embed prompts/im-compaction.md
var imCompactionPrompt string

var multiIMCompactionPrompt = imCompactionPrompt + `
当历史涉及多个聊天时，保留重要消息的来源、受众、各处已发送的内容和待回复事项。
曾经的发送目标不代表当前的授权。
`

func (r *runtime) compactionPromptFor(record domain.Session) string {
	// A child shares its root’s tool prefix, but summarizes its own work.
	if r.subagent == nil && record.SubagentParentID == "" && record.BindingID != "" {
		if record.HasSharedChatHistory || len(record.ChatBindings) > 0 {
			return multiIMCompactionPrompt
		}
		return imCompactionPrompt
	}
	// An unset Host override leaves the Core default in effect.
	return ""
}
