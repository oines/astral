package recall

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

type delayedRecallIndex struct {
	core.Store
	rollout string
	pages   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (s *delayedRecallIndex) Scan(ctx context.Context, rollout string, query core.Query) (core.Page, error) {
	if rollout == s.rollout && query.PathHead != "" && s.pages.Add(1) == 2 {
		close(s.entered)
		select {
		case <-s.release:
		case <-ctx.Done():
			return core.Page{}, ctx.Err()
		}
	}
	return s.Store.Scan(ctx, rollout, query)
}

func appendRecallHistory(t *testing.T, f *fixture, id, word string, count int) []core.Entry {
	t.Helper()
	entries := make([]core.Entry, count)
	for i := range entries {
		entries[i] = message(core.RoleUser, fmt.Sprintf("%s history entry %d", word, i))
	}
	return f.append(t, id, entries...)
}

func TestSlowIndexDoesNotBlockUnrelatedRolloutOperations(t *testing.T) {
	f := newFixture(t)
	f.session(t, "slow", "slow-bot")
	appendRecallHistory(t, f, "slow", "needle", indexPageSize+9)
	f.session(t, "search", "other-bot")
	appendRecallHistory(t, f, "search", "independent", 2)
	f.session(t, "read", "other-bot")
	appendRecallHistory(t, f, "read", "readable", 1)
	f.session(t, "remove", "removed-bot")
	appendRecallHistory(t, f, "remove", "removed", 2)
	if page, err := f.recall.Search(f.ctx, "removed-bot", SearchRequest{Query: "removed"}); err != nil || len(page.Hits) != 2 {
		t.Fatalf("seed deleted index: %+v, %v", page, err)
	}
	delayed := &delayedRecallIndex{Store: f.core, rollout: "slow", entered: make(chan struct{}), release: make(chan struct{})}
	f.recall.core = delayed
	unblock := sync.OnceFunc(func() { close(delayed.release) })
	defer unblock()
	slow := make(chan error, 1)
	go func() {
		page, err := f.recall.Search(f.ctx, "slow-bot", SearchRequest{Query: "needle"})
		if err == nil && len(page.Hits) != indexPageSize+9 {
			err = fmt.Errorf("slow search returned %d hits", len(page.Hits))
		}
		slow <- err
	}()
	select {
	case <-delayed.entered:
	case err := <-slow:
		t.Fatalf("slow index exited before its second source page: %v", err)
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
	markAgentDeleting(t, f, "removed-bot")
	independent := []func() error{
		func() error { return f.recall.DeleteSession(f.ctx, "remove", "remove") },
		func() error {
			page, err := f.recall.Search(f.ctx, "other-bot", SearchRequest{Query: "independent", SessionIDs: []string{"search"}})
			if err == nil && len(page.Hits) != 2 {
				return fmt.Errorf("independent search returned %d hits", len(page.Hits))
			}
			return err
		},
		func() error {
			page, err := f.recall.Read(f.ctx, "other-bot", "read", ReadRequest{})
			if err == nil && (len(page.Items) != 1 || page.Items[0].Text != "readable history entry 0") {
				return fmt.Errorf("independent read returned %+v", page.Items)
			}
			return err
		},
	}
	finished := make(chan error, len(independent))
	for _, run := range independent {
		go func() { finished <- run() }()
	}
	for range independent {
		select {
		case err := <-finished:
			if err != nil {
				t.Fatal(err)
			}
		case err := <-slow:
			t.Fatalf("slow search exited before unrelated work finished: %v", err)
		case <-f.ctx.Done():
			t.Fatal("an unrelated operation waited for the slow Rollout")
		}
	}
	var removed int
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT count(*) FROM entries WHERE rollout_id='remove'").Scan(&removed); err != nil || removed != 0 {
		t.Fatalf("independent deletion left %d entries: %v", removed, err)
	}
	unblock()
	select {
	case err := <-slow:
		if err != nil {
			t.Fatal(err)
		}
	case <-f.ctx.Done():
		t.Fatal(f.ctx.Err())
	}
}

func TestInterruptedIndexKeepsOnlyCompleteAncestryAndCanResume(t *testing.T) {
	f := newFixture(t)
	f.session(t, "one", "agent")
	const failHead = "fail-this-index-head"
	entryCount := indexPageSize + 3
	appendRecallHistory(t, f, "one", "needle", entryCount-1)
	head := message(core.RoleAssistant, "needle last")
	head.ID = failHead
	f.append(t, "one", head)
	db, release, err := f.recall.acquireDatabase(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(f.ctx, `CREATE TRIGGER fail_index BEFORE INSERT ON entries
 WHEN new.id='fail-this-index-head' BEGIN SELECT raise(ABORT,'interrupted index'); END`)
	release()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.recall.Search(f.ctx, "agent", SearchRequest{Query: "needle"}); err == nil {
		t.Fatal("partial source index was reported as a search result")
	}
	var indexed, missingParents int
	if err = db.QueryRowContext(f.ctx, `SELECT count(*),sum(CASE WHEN e.parent_id<>'' AND p.id IS NULL THEN 1 ELSE 0 END)
 FROM entries e LEFT JOIN entries p ON e.rollout_id=p.rollout_id AND e.parent_id=p.id`).Scan(&indexed, &missingParents); err != nil || indexed == 0 || indexed >= entryCount || missingParents != 0 {
		t.Fatalf("partial commit left invalid ancestry: %d indexed, %d missing parents, %v", indexed, missingParents, err)
	}
	if _, err = db.ExecContext(f.ctx, "DROP TRIGGER fail_index"); err != nil {
		t.Fatal(err)
	}
	if page := search(t, f, SearchRequest{Query: "needle"}); len(page.Hits) != entryCount {
		t.Fatalf("retry returned %d hits, want %d", len(page.Hits), entryCount)
	}
}

func TestDeletingSharedRolloutInvalidatesSearchCursor(t *testing.T) {
	f := newFixture(t)
	f.session(t, "parent", "agent")
	entries := appendRecallHistory(t, f, "parent", "needle", 2)
	f.fork(t, "parent", "child", entries[0].ID)
	page := search(t, f, SearchRequest{Query: "needle", SessionIDs: []string{"parent"}, Limit: 1})
	if page.NextCursor == "" {
		t.Fatal("fixture did not create a cursor")
	}
	if err := f.recall.DeleteSession(f.ctx, "child", "parent"); err != nil {
		t.Fatal(err)
	}
	_, err := f.recall.Search(f.ctx, "agent", SearchRequest{Cursor: page.NextCursor})
	var expired *domain.Error
	if !errors.As(err, &expired) || expired.Code != "cursor_expired" {
		t.Fatalf("cursor referencing a purged projection returned %v", err)
	}
	if got := search(t, f, SearchRequest{Query: "needle", SessionIDs: []string{"parent"}}); len(got.Hits) != 2 {
		t.Fatalf("a new search did not rebuild the remaining branch: %+v", got)
	}
}
