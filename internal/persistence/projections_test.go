package persistence

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestSessionDirectoryAndActivity(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		for _, row := range []domain.Session{
			{Meta: domain.Meta{ID: "root"}, AgentID: "bot", CWD: "/docs", Title: "Start here"},
			{Meta: domain.Meta{ID: "private"}, AgentID: "bot", CWD: "/docs", Private: true},
			{Meta: domain.Meta{ID: "child"}, AgentID: "bot", SubagentParentID: "root", Private: true},
			{Meta: domain.Meta{ID: "nested"}, AgentID: "bot", SubagentParentID: "child"},
			{Meta: domain.Meta{ID: "other"}, AgentID: "other", CWD: "/docs"},
		} {
			if err := s.Save(ctx, "sessions", &row.Meta, row); err != nil {
				t.Fatal(err)
			}
		}
		if records, err := s.BotSessionRecords(ctx, "bot", ""); err != nil || len(records) != 1 || records[0].ID != "root" {
			t.Fatalf("root records: %+v %v", records, err)
		}
		if rows, err := s.ListVisibleBotSessions(ctx, "bot", "/docs", "", 3); err != nil || len(rows) != 1 || rows[0].Title != "Start here" {
			t.Fatalf("visible sessions: %+v %v", rows, err)
		}
		if rows, err := s.SessionSubtreeIDs(ctx, "bot", "root"); err != nil || !slices.Equal(rows, []string{"child", "nested"}) {
			t.Fatalf("subtree: %v %v", rows, err)
		}
		if rows, err := s.DirectSubagentIDs(ctx, "root", "bot"); err != nil || !slices.Equal(rows, []string{"child"}) {
			t.Fatalf("direct children: %v %v", rows, err)
		}
		if rows, err := s.SessionAccessRecords(ctx, "bot", []string{"nested"}); err != nil || len(rows) != 3 {
			t.Fatalf("ancestry: %+v %v", rows, err)
		}
		if rows, err := s.SessionAccessRecords(ctx, "bot", nil); err != nil || len(rows) != 4 {
			t.Fatalf("all bot records: %+v %v", rows, err)
		}
		meta := domain.Meta{ID: "root"}
		for i, id := range []string{"first", "second", "first"} {
			record := map[string]any{"activity": domain.SubagentActivity{ChildSessionID: id, Sequence: uint64(i + 1)}}
			if err := s.Save(ctx, SubagentActivityKind, &meta, record); err != nil {
				t.Fatal(err)
			}
		}
		page, err := s.SubagentActivityHeads(ctx, "root")
		if err != nil || len(page.Activities) != 2 || page.Cursor != "3" || page.Activities[0].Sequence != 2 {
			t.Fatalf("heads: %+v %v", page, err)
		}
		for _, tc := range []struct {
			reverse bool
			cursor  string
			want    uint64
		}{{true, "", 3}, {true, "3", 2}, {false, "1", 2}} {
			page, err = s.SubagentActivities(ctx, "root", tc.cursor, 1, tc.reverse)
			if err != nil || len(page.Activities) != 1 || page.Activities[0].Sequence != tc.want {
				t.Fatalf("journal %v: %+v %v", tc, page, err)
			}
		}
		if err := s.Update(ctx, func(tx *Tx) error { return tx.PurgeSubagentActivities(ctx, "root") }); err != nil {
			t.Fatal(err)
		}
	})
}

func TestIMProjectionsAndIdempotency(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		binding := domain.ConversationBinding{Meta: domain.Meta{ID: "binding"}, ConversationID: "chat", Enabled: true}
		if err := s.Save(ctx, "bindings", &binding.Meta, &binding); err != nil {
			t.Fatal(err)
		}
		if found, err := s.ActiveConversationBinding(ctx, "chat"); err != nil || found.ID != binding.ID {
			t.Fatalf("binding: %+v %v", found, err)
		}
		file := domain.Attachment{Ref: "img", Name: "转发\x00\x01N\\u0000.png"}
		event := domain.Observation{ID: "event", ConnectionID: "connection", ConversationID: "chat", ExternalEventID: "42", MessageID: "msg", Kind: "message.created", Trigger: "mention", Text: "Hello 你好", ReplyID: "previous", ReplyParts: []domain.MessagePart{{Type: "text", Text: "earlier"}}, ReplyAttachments: []domain.Attachment{file}}
		if err := s.Update(ctx, func(tx *Tx) error {
			if inserted, err := tx.Archive(ctx, event); err != nil || !inserted {
				return fmt.Errorf("first archive: %v, %v", inserted, err)
			}
			seq, err := tx.ObservationSequence(ctx, "event")
			if err != nil {
				return err
			}
			if head, err := tx.ObservationHead(ctx, "chat"); err != nil || head != seq {
				return fmt.Errorf("head=%d sequence=%d %v", head, seq, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		event.ID = "replay"
		if added, err := s.Archive(ctx, event); err != nil || added {
			t.Fatalf("same connection replay inserted: %v, %v", added, err)
		}
		event.ConnectionID = "other"
		event.ConversationID = "other"
		if added, err := s.Archive(ctx, event); err != nil || !added {
			t.Fatalf("independent account: %v, %v", added, err)
		}
		if ok, err := s.IsDirectObservation(ctx, "event", "chat"); err != nil || !ok {
			t.Fatalf("direct message: %v, %v", ok, err)
		}
		if id, err := s.RecentInboundMessage(ctx, "chat"); err != nil || id != "msg" {
			t.Fatalf("recent: %s, %v", id, err)
		}
		if rows, err := s.SearchObservations(ctx, "chat", 0, 10, "hElLo"); err != nil || len(rows) != 1 {
			t.Fatalf("search: %+v, %v", rows, err)
		}
		if source, quoted, err := s.MessagePartsSource(ctx, "chat", "previous"); err != nil || !quoted || source.ID != "event" {
			t.Fatalf("quoted: %+v, %v", source, err)
		}
		if found, err := s.MessageAttachment(ctx, "chat", "previous", "img"); err != nil || found.Name != file.Name {
			t.Fatalf("quoted attachment: %+v, %v", found, err)
		}
		if _, err := s.MessageAttachment(ctx, "chat", "msg", "img"); !domain.IsMissing(err) {
			t.Fatalf("quoted attachment rebound: %v", err)
		}
		sizes, err := s.ConversationStorageBytes(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if info, err := s.ConversationArchiveInfo(ctx, "chat"); err != nil || info.Bytes == 0 || info.Bytes != sizes["chat"] {
			t.Fatalf("archive: %+v, %v", info, err)
		}
		for _, session := range []string{"owner", "other"} {
			if err := s.SaveDelivery(ctx, Delivery{EventID: "event", SessionID: session, State: "routed"}); err != nil {
				t.Fatal(err)
			}
			if err := s.Update(ctx, func(tx *Tx) error {
				intent, err := tx.ClaimIntent(ctx, "send", session)
				if err != nil || intent != "owner" {
					return fmt.Errorf("intent: %s %v", intent, err)
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
		}
		if d, err := s.Delivery(ctx, "event"); err != nil || d.SessionID != "owner" {
			t.Fatalf("delivery was reassigned: %+v %v", d, err)
		}
		if _, err := s.Delivery(ctx, "missing"); !errors.Is(err, ErrDeliveryMissing) {
			t.Fatalf("missing route: %v", err)
		}
	})
}

func TestUsageScheduleAndCleanup(t *testing.T) {
	RunStoreContract(t, func(t *testing.T, s *Store) {
		ctx := t.Context()
		slot := time.Unix(1700000000, 0).UTC()
		session := domain.Session{Meta: domain.Meta{ID: "root"}, AgentID: "bot"}
		if err := s.Save(ctx, "sessions", &session.Meta, &session); err != nil {
			t.Fatal(err)
		}
		for _, agent := range []string{"bot", "wrong", "bot"} {
			if err := s.QueueAuxiliaryUsage(slot, AuxiliarySource{SessionID: session.ID, AgentID: agent}, domain.TokenCounts{Requests: 1}); err != nil {
				t.Fatal(err)
			}
			if err := s.FlushAuxiliaryUsage(ctx); err != nil {
				t.Fatal(err)
			}
		}
		var requests int64
		if err := s.ScanAuxiliaryUsage(ctx, slot, slot.Add(time.Hour), func(_ time.Time, _ AuxiliarySource, c domain.TokenCounts) { requests += c.Requests }); err != nil || requests != 2 {
			t.Fatalf("usage: %d, %v", requests, err)
		}
		for _, item := range []struct {
			kind, id string
			data     map[string]any
		}{
			{"schedules", "due", map[string]any{"enabled": true, "next_run_at": slot}},
			{"schedules", "pending", map[string]any{"pending_delivery": true}},
			{"schedules", "review", map[string]any{"timing": map[string]string{"kind": "cron"}, "calculated_timezone": "UTC"}},
			{"wake_endpoints", "ep", map[string]any{"session_id": session.ID, "computer_id": "computer"}},
			{"outbox", "out", map[string]any{"group_id": "group"}},
			{"skills/source", "manifest", map[string]any{"agent_id": "bot"}},
		} {
			if err := s.Save(ctx, item.kind, &domain.Meta{ID: item.id}, item.data); err != nil {
				t.Fatal(err)
			}
		}
		if rows, err := s.ScheduleDeadlines(ctx, "Asia/Shanghai"); err != nil || len(rows) != 3 || !rows[0].At.Equal(slot) || !rows[1].At.IsZero() {
			t.Fatalf("deadlines: %+v %v", rows, err)
		}
		if rows, err := s.OutboxGroup(ctx, "group"); err != nil || len(rows) != 1 || rows[0].ID != "out" {
			t.Fatalf("group: %+v %v", rows, err)
		}
		if err := s.View(ctx, func(tx *ReadTx) error {
			rows, err := tx.ListKindNamespace(ctx, "skills")
			if err != nil || len(rows) != 1 || rows[0].ID != "manifest" {
				return fmt.Errorf("namespace: %+v %v", rows, err)
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveMaintenance(ctx, "wake_status", "ep", "pending", map[string]any{"endpoint_id": "ep"}); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveMaintenance(ctx, "wake_receipt", "receipt", "complete", map[string]any{"expires_at": 123}); err != nil {
			t.Fatal(err)
		}
		if err := s.PruneWakeReceipts(ctx, 124); err != nil {
			t.Fatal(err)
		}
		if err := s.Maintenance(ctx, "wake_receipt", "receipt", &map[string]any{}); !domain.IsMissing(err) {
			t.Fatalf("expired receipt: %v", err)
		}
		if pending, err := s.PendingMaintenance(ctx, "wake_status"); err != nil || len(pending) != 1 {
			t.Fatalf("pending: %+v, %v", pending, err)
		}
		if err := s.Update(ctx, func(tx *Tx) error {
			if err := tx.PurgeComputerWakeEndpoints(ctx, "computer"); err != nil {
				return err
			}
			return tx.PurgeSessionDeliveries(ctx, session.ID)
		}); err != nil {
			t.Fatal(err)
		}
		if pending, err := s.PendingMaintenance(ctx, "wake_status"); err != nil || len(pending) != 0 {
			t.Fatalf("orphan status: %+v, %v", pending, err)
		}
	})
}
