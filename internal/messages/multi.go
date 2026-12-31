package messages

import (
	"encoding/json"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const MultiWebReplyReminder = `<reminder>
This message comes from Astral Web. Reply directly here.
Only send to IM chats when explicitly requested, using each intended chat's own tool.
</reminder>`

const MultiIMReplyReminder = "Direct replies appear on Astral Web. Only send to IM destinations specified by the task, using each chat's own tool. There is no default chat."

// IMReplyFor names the channel an optional invitation concerns, without
// turning the invitation into a request to send.
func IMReplyFor(conversationID string) string {
	return "If this conversation needs a reply, use " + domain.MessageToolName(conversationID) + "."
}

// GroupInstructions is shared by main requests and the persona reference
// supplied to the participation evaluator. Group membership grants no access.
func GroupInstructions(group domain.SessionGroup) string {
	if strings.TrimSpace(group.Instructions) == "" {
		return ""
	}
	name, _ := json.Marshal(group.Name)
	return "## Group Instructions\nGroup: " + string(name) + "\n" + group.Instructions
}

// AddressTrigger specializes a trusted Host trigger without modifying the
// input used for deduplication. Conversation IDs survive changes of binding.
func AddressTrigger(trigger core.Message, conversationID string) core.Message {
	if len(trigger.Content) == 0 {
		return trigger
	}
	text, ok := strings.CutSuffix(trigger.Content[0].Text, "\n"+IMDirectReplyInstruction)
	if !ok || !strings.HasPrefix(text, "<im_trigger ") {
		return trigger
	}
	trigger.Content = append([]core.Content(nil), trigger.Content...)
	trigger.Content[0].Text = strings.Replace(text, "<im_trigger ", "<im_trigger conversation-id=\""+Escape(conversationID)+"\" ", 1) +
		"\n请调用 " + domain.MessageToolName(conversationID) + " 回复这条消息。"
	return trigger
}

// The message envelope is Host-rendered, unlike the escaped user text inside
// it. Keep the canonical archive-derived input and its receipt digest intact.
func SelfEcho(observation core.Message) core.Message {
	if len(observation.Content) == 0 || !strings.HasPrefix(observation.Content[0].Text, "<message ") {
		return observation
	}
	observation.Content = append([]core.Content(nil), observation.Content...)
	observation.Content[0].Text = strings.Replace(observation.Content[0].Text, "<message ", `<message self="true" `, 1)
	return observation
}
