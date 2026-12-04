package recall

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

type indexedBenchmarkHistory struct {
	core.Store
	states map[string]core.RuntimeState
}

func (history indexedBenchmarkHistory) LoadState(_ context.Context, session string) (core.RuntimeState, error) {
	if state, ok := history.states[session]; ok {
		return state, nil
	}
	return core.RuntimeState{}, core.ErrNotFound
}

// Measure warm public Search and Read with 200 authorized Sessions and a
// 100,000-entry prebuilt text index. Keep the cold Core backfill out of timing.
func BenchmarkRecallIndexedQueries(b *testing.B) {
	store, err := persistence.Open(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.Close() })
	history := indexedBenchmarkHistory{states: map[string]core.RuntimeState{}}
	service := New(store, history)
	b.Cleanup(func() { _ = service.Close() })
	const agentID, firstSession = "bench", "session-000"
	const sessionCount, recordsPerSession = 200, 500
	ctx := b.Context()
	if err = store.Update(ctx, func(tx *persistence.Tx) error {
		agent := domain.Agent{Meta: domain.Meta{ID: agentID}, Name: agentID}
		if err := tx.Save(ctx, "agents", &agent.Meta, &agent); err != nil {
			return err
		}
		for i := range sessionCount {
			id := fmt.Sprintf("session-%03d", i)
			item := domain.Session{Meta: domain.Meta{ID: id}, AgentID: agentID, Title: id, Source: "web"}
			if err := tx.Save(ctx, "sessions", &item.Meta, &item); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		b.Fatal(err)
	}
	db, release, err := service.acquireDatabase(ctx)
	if err != nil {
		b.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		release()
		b.Fatal(err)
	}
	defer tx.Rollback()
	defer release()
	addEntry, err := tx.PrepareContext(ctx, "INSERT INTO entries VALUES(?,?,?,?,?,?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addEntry.Close()
	addBlock, err := tx.PrepareContext(ctx, "INSERT INTO blocks VALUES(NULL,?,?,0,'message','user','',?,?)")
	if err != nil {
		b.Fatal(err)
	}
	defer addBlock.Close()
	text := strings.Repeat("A retained observation with an everyday subject. 会话记录。 ", 3)
	base := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC).UnixNano()
	for i := range sessionCount {
		session := fmt.Sprintf("session-%03d", i)
		var previous string
		for j := range recordsPerSession {
			id := fmt.Sprintf("entry-%03d", j)
			at := base + int64(i*recordsPerSession+j)
			if _, err = addEntry.ExecContext(ctx, session, id, previous, session, j+1, at, at); err != nil {
				b.Fatal(err)
			}
			body := text
			if i%40 == 0 && j%100 == 0 {
				body += " performance-needle"
			}
			if _, err = addBlock.ExecContext(ctx, session, id, body, fold(body)); err != nil {
				b.Fatal(err)
			}
			previous = id
		}
		history.states[session] = core.RuntimeState{RolloutID: session, Branch: core.Projection{HeadID: previous}}
	}
	if _, err = tx.ExecContext(ctx, "INSERT INTO blocks_fts(rowid,folded) SELECT id,folded FROM blocks"); err != nil {
		b.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		b.Fatal(err)
	}
	b.Run("Search", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Search(ctx, agentID, SearchRequest{Query: "performance-needle", Limit: 20})
			if err != nil || len(page.Hits) != 20 || page.NextCursor == "" {
				b.Fatalf("search: hits=%d cursor=%t err=%v", len(page.Hits), page.NextCursor != "", err)
			}
		}
	})
	b.Run("Read", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			page, err := service.Read(ctx, agentID, firstSession, ReadRequest{Limit: 20})
			if err != nil || len(page.Items) != 20 || page.OlderCursor == "" {
				b.Fatalf("read: items=%d cursor=%t err=%v", len(page.Items), page.OlderCursor != "", err)
			}
		}
	})
}
