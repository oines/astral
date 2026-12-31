package channels

import (
	"context"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/testkit"
)

func linkedSession(t *testing.T, p *testkit.Platform, id string) domain.Session {
	t.Helper()
	var v domain.Session
	if err := p.Store.Get(p.Context, "sessions", id, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestChatLinkTransferSplitAndRotate(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return testkit.Text("unexpected") })
	s := New(p.Store, p.Harness)
	ctx := p.Context
	account := newBot(t).connection(t, s, p.Agent.ID)
	a := createBinding(t, p, s, account, "-100", "")
	b := createBinding(t, p, s, account, "-200", "")
	c := createBinding(t, p, s, account, "-100", "7")
	shared, err := s.LinkChat(ctx, a.SessionID, b.ConversationID, b.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if shared.ID != a.SessionID || len(shared.ChatBindings) != 2 || !shared.HasChatBinding(a.ID) || shared.HasChatBinding(b.ID) {
		t.Fatalf("linked sessions=%+v", shared)
	}
	if old := linkedSession(t, p, b.SessionID); old.BindingID != "" || !old.HistoryOnly || old.Archived {
		t.Fatalf("displaced: %+v", old)
	}
	if _, err := s.LinkChat(ctx, c.SessionID, b.ConversationID, b.SessionID); err == nil {
		t.Fatal("stale source transferred chat")
	}
	if _, _, _, err = s.target(ctx, p.Agent.ID, a.SessionID, ""); err == nil {
		t.Fatal("implicit destination was accepted")
	}
	if _, err = s.ResetStorageChat(ctx, a.ConversationID, ResetStorageRequest{a.SessionID, a.Revision}); err == nil {
		t.Fatal("reset of one channel would delete other histories")
	}
	shared, err = s.LinkChat(ctx, a.SessionID, c.ConversationID, c.SessionID)
	if err != nil || len(shared.Chats()) != 3 {
		t.Fatalf("link topic: %+v %v", shared, err)
	}
	group, err := p.Harness.SaveSessionGroup(ctx, harness.GroupInput{AgentID: p.Agent.ID, Name: "Release", Instructions: "Keep technical details internal."})
	if err != nil {
		t.Fatal(err)
	}
	shared.GroupID, shared.Pinned, shared.Private, shared.Title, shared.TitleSource = group.ID, true, true, "Owner's project", domain.TitleManual
	if err = p.Store.Save(ctx, "sessions", &shared.Meta, &shared); err != nil {
		t.Fatal(err)
	}
	var chat domain.Conversation
	if err = p.Store.Get(ctx, "conversations", a.ConversationID, &chat); err != nil {
		t.Fatal(err)
	}
	chat.Title = "new remote title"
	if err = s.saveConversation(ctx, &chat); err != nil {
		t.Fatal(err)
	}
	if got := linkedSession(t, p, shared.ID); got.Title != shared.Title {
		t.Fatal("incoming title replaced owner's title")
	}
	fresh, err := s.SwitchChats(ctx, shared.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == shared.ID || !fresh.Private || !fresh.Pinned || fresh.GroupID != group.ID || fresh.Title != shared.Title || fresh.ChatThreadID != shared.ChatThreadID || len(fresh.Chats()) != 3 {
		t.Fatalf("fresh = %+v", fresh)
	}
	if old := linkedSession(t, p, shared.ID); old.BindingID != "" || !old.HistoryOnly || old.Pinned || old.GroupID != "" || !old.Private {
		t.Fatalf("retired=%+v", old)
	}
	for _, v := range shared.Chats() {
		active, err := s.activeBinding(ctx, v.ConversationID)
		if err != nil || active.SessionID != fresh.ID || !fresh.HasChatBinding(active.ID) || active.ID == v.BindingID {
			t.Fatalf("new binding = %+v %v", active, err)
		}
	}
	if _, err = s.Enqueue(ctx, p.Agent.ID, shared.ID, SendRequest{BindingID: a.ID, IntentID: "stale-send", ConversationID: a.ConversationID, Text: "late"}); err == nil {
		t.Fatal("stale send accepted")
	}
	restored, err := s.SwitchChats(ctx, fresh.ID, shared.ID)
	if err != nil || restored.ID != shared.ID || restored.HistoryOnly || !restored.Pinned || restored.GroupID != group.ID || len(restored.Chats()) != 3 || restored.ChatThreadID != fresh.ChatThreadID {
		t.Fatalf("restore=%+v %v", restored, err)
	}
	split, err := s.SplitChat(ctx, shared.ID, a.ConversationID)
	if err != nil || !split.Private || len(split.Chats()) != 1 || split.ConversationID != a.ConversationID || split.ChatThreadID == restored.ChatThreadID {
		t.Fatalf("split=%+v %v", split, err)
	}
	current := linkedSession(t, p, shared.ID)
	if len(current.ChatBindings) != 2 || current.ConversationID != b.ConversationID || current.Title != shared.Title {
		t.Fatalf("remaining=%+v", current)
	}
	last, err := s.activeBinding(ctx, c.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Unbind(ctx, last.ID, last.Revision); err != nil {
		t.Fatal(err)
	}
	current = linkedSession(t, p, shared.ID)
	if current.ChatBindings != nil || len(current.Chats()) != 1 || current.ConversationID != b.ConversationID || !current.HasSharedChatHistory {
		t.Fatalf("single=%+v", current)
	}
	if _, _, _, err = s.target(ctx, p.Agent.ID, shared.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.SplitChat(ctx, shared.ID, b.ConversationID); err == nil {
		t.Fatal("split a single chat")
	}
	active, err := p.Store.ActiveConversationBindings(ctx)
	if err != nil || len(active) != 2 {
		t.Fatalf("inbox worker list included old bindings: %+v %v", active, err)
	}
	for _, binding := range active {
		if !binding.Enabled || (!split.HasChatBinding(binding.ID) && !current.HasChatBinding(binding.ID)) {
			t.Fatalf("stale inbox %v", binding)
		}
	}
	if p.Requests.Load() != 0 {
		t.Fatal("binding edits invoked a model")
	}
}

func TestChatLinkGuardsAndIndependentReuse(t *testing.T) {
	p := testkit.New(t, 0, func(context.Context, int, map[string]any) any { return nil })
	s := New(p.Store, p.Harness)
	ctx := p.Context
	account := newBot(t).connection(t, s, p.Agent.ID)
	first := createBinding(t, p, s, account, "-100", "")
	next, err := s.SwitchChats(ctx, first.SessionID, "")
	if err != nil {
		t.Fatal(err)
	}
	second := createBinding(t, p, s, account, "-200", "")
	reused, err := s.LinkChat(ctx, first.SessionID, second.ConversationID, second.SessionID)
	if err != nil || reused.ChatThreadID == next.ChatThreadID || !reused.HasSharedChatHistory {
		t.Fatalf("reusing a retired context linked unrelated histories: %+v %v", reused, err)
	}
	other := p.Agent
	other.Meta = domain.Meta{}
	if err := p.Harness.SaveAgent(ctx, &other); err != nil {
		t.Fatal(err)
	}
	foreign, err := p.Harness.CreateSession(ctx, other.ID, "Other Bot")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.LinkChat(ctx, foreign.ID, first.ConversationID, next.ID); err == nil {
		t.Fatal("cross-Bot link accepted")
	}
	if _, err := s.SwitchChats(ctx, next.ID, foreign.ID); err == nil {
		t.Fatal("cross-Bot switch accepted")
	}
	if _, err := s.SwitchChats(ctx, next.ID, reused.ID); err == nil {
		t.Fatal("switch to already linked session accepted")
	}
	if active, err := s.activeBinding(ctx, first.ConversationID); err != nil || active.SessionID != next.ID {
		t.Fatalf("rejected action changed the source: %+v %v", active, err)
	}
}

func TestSharedProbeFiltersSourcesAndUsesGroupInstructions(t *testing.T) {
	var wire string
	p := testkit.New(t, 0, func(_ context.Context, _ int, req map[string]any) any {
		wire = string(encoded(req["messages"]))
		return testkit.Tool("decide", map[string]bool{"participate": false})
	})
	ctx := p.Context
	s := New(p.Store, p.Harness)
	account := newBot(t).connection(t, s, p.Agent.ID)
	a := createBinding(t, p, s, account, "-100", "")
	b := createBinding(t, p, s, account, "-200", "")
	shared, err := s.LinkChat(ctx, a.SessionID, b.ConversationID, b.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	group, err := p.Harness.SaveSessionGroup(ctx, harness.GroupInput{AgentID: p.Agent.ID, Name: "Shared", Instructions: "GROUP_SENTINEL"})
	if err != nil {
		t.Fatal(err)
	}
	shared.GroupID = group.ID
	if err := p.Store.Save(ctx, "sessions", &shared.Meta, &shared); err != nil {
		t.Fatal(err)
	}
	second, err := s.activeBinding(ctx, b.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	for i, item := range []domain.ConversationBinding{a, second} {
		event, _ := activeDeliveryArchive(t, p, item, []string{"OTHER_CHAT", "RIGHT_CHAT"}[i], "")
		if err := s.deliver(ctx, item, event); err != nil {
			t.Fatal(err)
		}
	}
	view, err := p.Harness.ReadContext(ctx, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	view.Request.Messages = append(view.Request.Messages, core.Message{Role: core.RoleUser, ContextKind: "summary", Content: core.Text("UNSCOPED_SUMMARY")})
	if _, err := s.shouldParticipate(ctx, second, view); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(wire, "RIGHT_CHAT") || !strings.Contains(wire, "GROUP_SENTINEL") || strings.Contains(wire, "OTHER_CHAT") || strings.Contains(wire, "UNSCOPED_SUMMARY") {
		t.Fatalf("wrong probe audience %s", wire)
	}
}

func TestPassiveSummaryOverflowRotatesIdleGroupAndKeepsUnread(t *testing.T) {
	p, s, b, failed, calls := unavailableFixtureWithPending(t, 8)
	ctx := p.Context
	failed.Store(false)
	if err := p.Store.Get(ctx, "models", p.Profile.ID, &p.Profile); err != nil {
		t.Fatal(err)
	}
	p.Profile.Recommendations["context_window"] = testkit.JSON(16384)
	p.Profile.Recommendations["max_output_tokens"] = testkit.JSON(512)
	if err := p.Harness.Models.SaveProfile(ctx, &p.Profile); err != nil {
		t.Fatal(err)
	}
	_, latest := activeDeliveryArchive(t, p, b, "after-overflow", "mention")
	done := make(chan struct{})
	worker, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	go func() { defer close(done); s.inbox(worker, b) }()
	<-done
	current, err := s.activeBinding(ctx, b.ConversationID)
	if err != nil || current.ID == b.ID || current.SessionID == b.SessionID || current.StartSequence >= latest || current.StartSequence == 0 {
		t.Fatalf("overflow failed to retain the next direct request: %+v, %v", current, err)
	}
	previous := linkedSession(t, p, b.SessionID)
	if !previous.HistoryOnly || previous.Archived || previous.BindingID != "" || calls.Load() != 0 {
		t.Fatalf("wrong old session %+v, model calls %d", previous, calls.Load())
	}
}

// The channel directory and request below come from the real Host. Only
// Telegram's HTTP endpoint and the model transport are local fixtures.
func TestTwoQQGroupsAndTelegramShareWebSession(t *testing.T) {
	requests := make(chan map[string]any, 4)
	p := testkit.New(t, 0, func(_ context.Context, _ int, req map[string]any) any {
		requests <- req
		return testkit.Text("Web only")
	})
	ctx := p.Context
	s := New(p.Store, p.Harness)
	qq := domain.Connection{Meta: domain.Meta{ID: domain.ID("connection")}, AgentID: p.Agent.ID, Name: "QQ", Adapter: "qq.napcat", Platform: "qq", AccessMode: "specified", Enabled: true}
	if err := p.Store.Save(ctx, "connections", &qq.Meta, &qq); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, title := range []string{"dev", "community"} {
		chat := domain.Conversation{Meta: domain.Meta{ID: domain.ID("conversation")}, Title: title, ConnectionID: qq.ID, Kind: "group", ExternalID: "group:" + title}
		if err := p.Store.Save(ctx, "conversations", &chat.Meta, &chat); err != nil {
			t.Fatal(err)
		}
		if _, err := s.LinkChat(ctx, p.Session.ID, chat.ID, ""); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, chat.ID)
	}
	tg := newBot(t)
	account := tg.connection(t, s, p.Agent.ID)
	chat, err := s.ResolveConversation(ctx, account.ID, "-900", "")
	if err != nil {
		t.Fatal(err)
	}
	ids = append(ids, chat.ID)
	shared, err := s.LinkChat(ctx, p.Session.ID, chat.ID, "")
	if err != nil || len(shared.ChatBindings) != 3 || shared.Title != p.Session.Title {
		t.Fatalf("shared = %+v %v", shared, err)
	}
	for i, id := range ids {
		b, err := s.activeBinding(ctx, id)
		if err != nil || b.SessionID != p.Session.ID || shared.ChatBindings[i].BindingID != b.ID {
			t.Fatalf("route %d = %+v %v", i, b, err)
		}
		ev, _ := activeDeliveryArchive(t, p, b, "context-from-"+id, "")
		if err = s.deliver(ctx, b, ev); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := p.Harness.Submit(ctx, p.Session.ID, harness.InputRequest{ID: "owner", Text: "WEB_OWNER_INPUT"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, p.Session.ID)
	var req map[string]any
	select {
	case req = <-requests:
	default:
		t.Fatal("no model request")
	}
	history := string(encoded(req["messages"]))
	tools := string(encoded(req["tools"]))
	if !strings.Contains(history, "WEB_OWNER_INPUT") || strings.Contains(tools, `"name":"send_message"`) {
		t.Fatal("missing Owner input or ambiguous send tool")
	}
	for _, id := range ids {
		if !strings.Contains(history, "context-from-"+id) || !strings.Contains(tools, domain.MessageToolName(id)) {
			t.Fatalf("omitted %s from shared context or tools", id)
		}
	}
	receipts, err := s.Enqueue(ctx, p.Agent.ID, p.Session.ID, SendRequest{IntentID: "tg-only", BindingID: shared.ChatBindings[2].BindingID, ConversationID: chat.ID, Text: "test"})
	if err != nil || len(receipts) != 1 || receipts[0].ConversationID != chat.ID || receipts[0].ConnectionID != account.ID {
		t.Fatalf("wrong outgoing target %v %v", receipts, err)
	}
	if err := s.dispatch(ctx, receipts[0].ID); err != nil || tg.sends.Load() != 1 {
		t.Fatalf("TG-only delivery: %v", err)
	}
}

// The B-group mention has left the Core input queue and advanced its own
// inbox cursor. A group's passive overflow must not silently retire it.
func TestSharedOverflowHonorsAppliedDirectObservationInOtherChat(t *testing.T) {
	p := testkit.New(t, 0, func(_ context.Context, _ int, request map[string]any) any {
		if !strings.Contains(string(encoded(request["messages"])), "UNREAD_IN_SECOND") {
			t.Error("next generation did not receive the pending mention")
		}
		return testkit.Text("Seen")
	})
	ctx := p.Context
	s := New(p.Store, p.Harness)
	account := newBot(t).connection(t, s, p.Agent.ID)
	first := createBinding(t, p, s, account, "-100", "")
	original := createBinding(t, p, s, account, "-200", "")
	shared, err := s.LinkChat(ctx, first.SessionID, original.ConversationID, original.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.activeBinding(ctx, original.ConversationID)
	if err != nil {
		t.Fatal(err)
	}
	var chat domain.Conversation
	if err := p.Store.Get(ctx, "conversations", second.ConversationID, &chat); err != nil {
		t.Fatal(err)
	}
	event, seq := activeDeliveryArchive(t, p, second, "UNREAD_IN_SECOND", "mention")
	session, release, err := p.Harness.Core(ctx, shared.ID)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := session.InjectContext(ctx, core.Input{ID: event.ID + ":trigger", Contexts: []core.Message{messages.Observation(event, account, chat, nil, "")}})
	release()
	if err != nil || receipt.State != core.InputApplied {
		t.Fatalf("expected an applied observation, got %+v %v", receipt, err)
	}
	position := cursor{Meta: domain.Meta{ID: second.ID}, Sequence: seq}
	if err = s.Store.SaveCurrent(ctx, "inbox_cursors", &position.Meta, &position); err != nil {
		t.Fatal(err)
	}
	_, overflowSeq := activeDeliveryArchive(t, p, first, "PASSIVE_IN_FIRST", "")
	pause := func() {
		t.Helper()
		boundary, err := s.inboxBoundary(ctx, first)
		if err != nil {
			t.Fatal(err)
		}
		if err = s.pauseInboxFailure(ctx, first, boundary, core.ErrCompactionInputTooLarge); err != nil {
			t.Fatal(err)
		}
	}
	pause()
	if err := s.checkPassiveQueue(ctx, shared.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = s.switchChats(ctx, shared.ID, "", &passiveOverflow{binding: first, sequence: overflowSeq}); err == nil || !strings.Contains(err.Error(), "direct IM request") {
		t.Fatalf("rotated past an applied but unread mention: %v", err)
	}
	for _, binding := range []domain.ConversationBinding{first, second} {
		if got, err := s.activeBinding(ctx, binding.ConversationID); err != nil || got.ID != binding.ID {
			t.Fatalf("unexpected rebind: %+v %v", got, err)
		}
	}
	if paused, err := s.pausedInbox(ctx, first); err != nil || !paused || p.Requests.Load() != 0 {
		t.Fatalf("rotation disturbed the pause: paused=%v requests=%d error=%v", paused, p.Requests.Load(), err)
	}
	if _, err = p.Harness.Submit(ctx, shared.ID, harness.InputRequest{ID: "continue", Text: "read the request"}); err != nil {
		t.Fatal(err)
	}
	p.Idle(t, shared.ID)
	// The handoff worker hasn't run yet. Real generation evidence should
	// let rotation proceed even though the durable marker still lags.
	if pos, err := s.handoffPosition(ctx, second); err != nil || pos >= seq {
		t.Fatalf("fixture unexpectedly advanced: %d %v", pos, err)
	}
	pause()
	fresh, err := s.switchChats(ctx, shared.ID, "", &passiveOverflow{binding: first, sequence: overflowSeq})
	if err != nil || fresh.ID == shared.ID || len(fresh.Chats()) != 2 {
		t.Fatalf("consumed direct observation prevented rotation: %+v %v", fresh, err)
	}
	if got, err := s.activeBinding(ctx, second.ConversationID); err != nil || got.SessionID != fresh.ID || got.StartSequence != seq {
		t.Fatalf("replacement lost B group's cursor: %+v %v", got, err)
	}
}
