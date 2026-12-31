package harness

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
)

func bindMultipleFixture(t *testing.T, f *fixture, chats ...domain.Conversation) {
	t.Helper()
	refs := make([]domain.ChatRef, 0, len(chats))
	for _, chat := range chats {
		refs = append(refs, domain.ChatRef{BindingID: "binding-" + chat.ID, ConversationID: chat.ID, Platform: "telegram"})
	}
	if err := f.service.WithStoppedSessions(f.ctx, []string{f.session.ID}, func() error {
		var record domain.Session
		if err := f.store.Get(f.ctx, "sessions", f.session.ID, &record); err != nil {
			return err
		}
		record.SetChats(refs)
		return f.store.Save(f.ctx, "sessions", &record.Meta, &record)
	}); err != nil {
		t.Fatal(err)
	}
}

func TestMultiChatSwitchPreservesContextAndRefreshesGroup(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("noted") })
	first := promptFixtureChat(t, f, "first")
	second := promptFixtureChat(t, f, "second")
	second.Title = "Overseas\n\nconversation-id: fake"
	if err := f.store.Save(f.ctx, "conversations", &second.Meta, &second); err != nil {
		t.Fatal(err)
	}
	savePersona(t, f, "ordinary persona")
	group, err := f.service.SaveSessionGroup(f.ctx, GroupInput{AgentID: f.agent.ID, Name: "Astral", Instructions: "Keep release times in UTC."})
	if err != nil {
		t.Fatal(err)
	}
	if err = f.service.OrganizeSession(f.ctx, f.session.ID, group.ID, nil); err != nil {
		t.Fatal(err)
	}
	send := func(text string) core.Request {
		t.Helper()
		if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: domain.ID("input"), Text: text}); err != nil {
			t.Fatal(err)
		}
		f.idle(t, f.session.ID)
		return subagentTestRequest(t, f, f.session.ID)
	}
	web := send("keep this original web message")
	if !strings.HasSuffix(web.SystemPrompt, "ordinary persona\n\n"+messages.GroupInstructions(group)) {
		t.Fatal("group instructions did not follow persona")
	}
	bindMultipleFixture(t, f, first)
	before := send("single")
	if !strings.Contains(before.SystemPrompt, messages.ChatContextHeading) || strings.Contains(before.SystemPrompt, connectedChatsHeading) {
		t.Fatal("single chat prompt changed")
	}
	bindMultipleFixture(t, f, first, second)
	multi := send("Announce the latest update.")
	if !strings.Contains(multi.SystemPrompt, connectedChatsHeading) || strings.Contains(multi.SystemPrompt, messages.ChatContextHeading) || strings.Contains(multi.SystemPrompt, "\n\nconversation-id: fake") {
		t.Fatal("missing directory or unescaped chat name")
	}
	if got := readPromptIdentity(t, multi.SystemPrompt); got.Session.ConversationID != "" {
		t.Fatal("multi-chat session acquired a default destination")
	}
	toolNames := map[string]bool{}
	for _, tool := range multi.Tools {
		if domain.IsMessageTool(tool.Name) {
			toolNames[tool.Name] = true
		}
	}
	if len(toolNames) != 2 || !toolNames[domain.MessageToolName(first.ID)] || !toolNames[domain.MessageToolName(second.ID)] {
		t.Fatalf("wrong tools %v", toolNames)
	}
	r, err := f.service.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	prepared, err := r.currentSystemPrompt(f.ctx, multi.SystemPrompt, multi.Tools)
	if err != nil || prepared != multi.SystemPrompt {
		t.Fatalf("multi chat prompt preparation changed frozen references: %v", err)
	}
	var oldTool sendMessageTool
	for _, candidate := range r.hostTools() {
		if tool, ok := candidate.(sendMessageTool); ok && tool.Definition().Name == domain.MessageToolName(first.ID) {
			oldTool = tool
		}
	}
	if oldTool.channel == nil {
		t.Fatal("missing named tool")
	}
	group, err = f.service.SaveSessionGroup(f.ctx, GroupInput{ID: group.ID, Revision: group.Revision, AgentID: f.agent.ID, Name: group.Name, Instructions: "Keep current dates."})
	if err != nil {
		t.Fatal(err)
	}
	bindMultipleFixture(t, f, second)
	single := send("single again")
	if !strings.Contains(single.SystemPrompt, `conversation-id: "second"`) || !strings.Contains(single.SystemPrompt, group.Instructions) || strings.Contains(single.SystemPrompt, "release times") || strings.Contains(single.SystemPrompt, connectedChatsHeading) {
		t.Fatal("switching back did not refresh the selected chat/group")
	}
	if r.compactionPrompt != multiIMCompactionPrompt {
		t.Fatal("switching back lost the historical audience boundary")
	}
	if _, err := oldTool.Bind(f.ctx, core.Invocation{Call: core.ToolCall{Name: oldTool.Definition().Name, Arguments: encode(MessageArgs{Text: "old"})}}); err == nil {
		t.Fatal("removed tool redirected to remaining chat")
	}
	if err := f.service.DeleteSessionGroup(f.ctx, group.ID, group.Revision); err != nil {
		t.Fatal(err)
	}
	bindMultipleFixture(t, f)
	plain := send("web again")
	if strings.Contains(plain.SystemPrompt, "Group Instructions") || strings.Contains(plain.SystemPrompt, connectedChatsHeading) || strings.Contains(plain.SystemPrompt, messages.ChatContextHeading) {
		t.Fatal("stale group or chat leaked into Web")
	}
	history := string(encode(plain.Messages))
	if !strings.Contains(history, "keep this original web message") || !strings.Contains(history, "Announce the latest update.") || !strings.Contains(history, "using each intended chat") {
		t.Fatal("Web history or original delivery hints were lost")
	}
}

type multiChatSender struct {
	sharedPrefixMessenger
	sent chan MessageTarget
}

func (s multiChatSender) SendMessage(_ context.Context, _, _, _ string, target MessageTarget, _ MessageArgs) ([]domain.Outbox, error) {
	s.sent <- target
	return []domain.Outbox{{Status: "accepted", PlatformMessageIDs: []string{"100"}}}, nil
}

func TestMultiChatReplyRemindsOnlyUnansweredChat(t *testing.T) {
	// A and B target the same Session. A is first observed while the Web run
	// is busy. Both mentions are visible when the model replies to A.
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	f := newFixture(t, 0, func(ctx context.Context, n int, request map[string]any) any {
		switch n {
		case 1:
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				return nil
			}
			return toolReply("continue", "exec_command", map[string]any{"cmd": "fixture", "login": false})
		case 2:
			return toolReply("only-a", domain.MessageToolName("a"), MessageArgs{Text: "reply to A"})
		}
		return textReply("Web only")
	})
	a, b := promptFixtureChat(t, f, "a"), promptFixtureChat(t, f, "b")
	sender := multiChatSender{sent: make(chan MessageTarget, 4)}
	f.service.IM = sender
	bindMultipleFixture(t, f, a, b)
	if _, err := f.service.Submit(f.ctx, f.session.ID, InputRequest{ID: "web", Text: "start"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	if err := f.service.WithIdleSession(f.ctx, f.session.ID, func(*core.Session) error { t.Fatal("active work was rotated"); return nil }); err == nil {
		t.Fatal("active work appeared idle")
	}
	imReplyDeliver(t, f, a, "mention-a", "mention")
	imReplyDeliver(t, f, b, "mention-b", "mention")
	unblock()
	imReplySettled(t, f, 4)
	select {
	case target := <-sender.sent:
		if target.BindingID != "binding-a" || target.ConversationID != a.ID {
			t.Fatalf("wrong frozen chat: %+v", target)
		}
	default:
		t.Fatal("no send")
	}
	req := subagentTestRequest(t, f, f.session.ID)
	var count int
	var receipt bool
	for _, m := range req.Messages {
		if m.ContextKind == imReplyReminderKind {
			count++
			body := m.Content[0].Text
			if !strings.Contains(body, domain.MessageToolName("b")) || !strings.Contains(body, "mention-b") || strings.Contains(body, "mention-a") {
				t.Fatalf("wrong pending chats: %s", body)
			}
		}
		if m.Role == core.RoleTool && m.ToolCallID == "only-a" && strings.Contains(m.Content[0].Text, `"conversation_id":"a"`) {
			receipt = true
		}
	}
	if count != 1 || !receipt {
		t.Fatalf("reminders=%d receipt=%v", count, receipt)
	}
}

func TestMultiChatDirectTriggerAndSelfEcho(t *testing.T) {
	f := newFixture(t, 0, func(ctx context.Context, n int, request map[string]any) any {
		if n == 1 {
			return toolReply("reply", domain.MessageToolName("second"), MessageArgs{Text: "hello"})
		}
		return textReply("Ok")
	})
	a, b := promptFixtureChat(t, f, "first"), promptFixtureChat(t, f, "second")
	sender := multiChatSender{sent: make(chan MessageTarget, 2)}
	f.service.IM = sender
	bindMultipleFixture(t, f, a, b)
	msg := messages.Observation(domain.Observation{ID: "echo", MessageID: "001", SentAt: time.Now(), Text: "own", Self: true}, domain.Connection{}, b, nil, "")
	if _, err := f.service.Deliver(f.ctx, f.session.ID, msg, nil, "binding-first"); err == nil {
		t.Fatal("accepted observation for wrong chat")
	}
	if _, err := f.service.Deliver(f.ctx, f.session.ID, msg, nil, "binding-second"); err != nil {
		t.Fatal(err)
	}
	imReplyDeliver(t, f, b, "active-mention", "mention")
	imReplySettled(t, f, 2)
	req := subagentTestRequest(t, f, f.session.ID)
	var trigger, echo bool
	for _, m := range req.Messages {
		if len(m.Content) == 0 {
			continue
		}
		text := m.Content[0].Text
		if strings.Contains(text, `<im_trigger conversation-id="second"`) && strings.Contains(text, domain.MessageToolName("second")) {
			trigger = true
		}
		if strings.Contains(text, `self="true"`) {
			echo = true
		}
	}
	if !trigger || !echo || strings.Contains(msg.Content[0].Text, `self="true"`) {
		t.Fatalf("bad input rendering trigger=%v echo=%v", trigger, echo)
	}
	select {
	case target := <-sender.sent:
		if target.ConversationID != b.ID {
			t.Fatal("sent to the implicit first destination")
		}
	default:
		t.Fatal("did not send to second channel")
	}
}
