package harness

import (
	"context"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const handoffReminder = `<context_status>
Context usage: {{used_tokens}} / {{context_window}} tokens ({{usage_percent}}%).
Tokens until automatic compaction: {{tokens_until_compaction}}.
If it would help, consider using handoff at a natural stopping point. If the user has asked you to avoid proactive handoffs, continue without using it.
</context_status>`

// The fresh environment supplies the one history lookup instruction, only
// when the selected Computer actually offers access to session history.
const toolBatchOverflowNotice = "The combined tool output exceeded the context window. Only the saved result passages are available in session history. If you have access, read small sections using result_ref or result_read_url from the session outline. Do not repeat completed actions with side effects."

func (r *runtime) resolveHandoff(ctx context.Context) (*core.HandoffPolicy, error) {
	var bot domain.Agent
	if err := r.service.Store.Get(ctx, "agents", r.agentID, &bot); err != nil {
		return nil, err
	}
	if !bot.HandoffEnabled {
		return nil, nil
	}
	return &core.HandoffPolicy{Reminders: []core.ContextReminder{{Threshold: 0.8, Prompt: handoffReminder}}}, nil
}
