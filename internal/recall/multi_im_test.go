package recall

import (
	"testing"

	"github.com/oines/astral/internal/domain"
)

func TestMultiChatCatalogFindsSecondaryChatAndIndexesNamedSend(t *testing.T) {
	f := newFixture(t)
	f.session(t, "shared", "agent")
	var record domain.Session
	if err := f.store.Get(f.ctx, "sessions", "shared", &record); err != nil {
		t.Fatal(err)
	}
	record.SetChats([]domain.ChatRef{
		{BindingID: "b1", ConversationID: "c1", Platform: "qq"},
		{BindingID: "b2", ConversationID: "c2", Platform: "telegram"},
	})
	if err := f.store.Save(f.ctx, "sessions", &record.Meta, &record); err != nil {
		t.Fatal(err)
	}
	tool := domain.MessageToolName("c2")
	call, result := toolPair("shared", "send", "ci", tool, map[string]any{"text": "Prepared for launch"}, `{"sent":true}`, false)
	f.append(t, "shared", call, result)
	for _, id := range []string{"", "c1", "c2"} {
		page, err := f.recall.List(f.ctx, "agent", ListRequest{ConversationID: id})
		if err != nil || len(page.Items) != 1 || page.Items[0].ConversationID != id {
			t.Fatalf("filter=%q returned %+v err=%v", id, page, err)
		}
	}
	hits := search(t, f, SearchRequest{Query: "launch", ConversationID: "c2"}).Hits
	if len(hits) != 1 || hits[0].ToolName != tool || hits[0].Text != "Prepared for launch" {
		t.Fatalf("named send missing from dialogue: %+v", hits)
	}
	if other := search(t, f, SearchRequest{Query: "launch", ConversationID: "missing"}); len(other.Hits) != 0 {
		t.Fatalf("unbound chat returned results: %+v", other.Hits)
	}
}
