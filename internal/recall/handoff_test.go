package recall

import (
	"testing"

	core "github.com/oines/astral-core"
)

func TestHandoffRemindersAreNotSearchableUserMessages(t *testing.T) {
	message := core.User("<context_status>reminder</context_status>")
	if len(extract(core.Entry{Kind: core.EntryMessage, Message: &message})) != 1 {
		t.Fatal("a literal tag hid the user's text")
	}
	message.ContextKind = core.HandoffReminderKind
	if len(extract(core.Entry{Kind: core.EntryContext, Message: &message})) != 0 {
		t.Fatal("runtime reminder was indexed as dialogue")
	}
}
