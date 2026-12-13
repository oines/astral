package recall

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

func TestV2DatabaseRebuildsAutomaticallyToV3(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s1", "agent")
	f.append(t, "s1", message(core.RoleUser, "v2索引升级到v3自动重建验证"))

	path := filepath.Join(f.store.Directory, "recall.db")
	rawDB, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = rawDB.Exec(`CREATE TABLE v2_marker(x INT); PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	if err = rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	page := search(t, f, SearchRequest{Query: "自动重建"})
	if len(page.Hits) != 1 {
		t.Fatalf("expected 1 hit after v2->v3 rebuild, got %+v", page)
	}
	db, release, err := f.recall.acquireDatabase(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	var version, marker int
	if err = db.QueryRowContext(f.ctx, "PRAGMA user_version").Scan(&version); err != nil || version != 3 {
		t.Fatalf("expected user_version=3, got %d (%v)", version, err)
	}
	if err = db.QueryRowContext(f.ctx, "SELECT count(*) FROM sqlite_master WHERE name='v2_marker'").Scan(&marker); err != nil || marker != 0 {
		t.Fatalf("v2 marker survived rebuild: %d (%v)", marker, err)
	}
}

func TestSearchSinglePageWritesZeroSnapshotsAndMultiPagePersistsCursor(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s1", "agent")
	f.append(t, "s1",
		message(core.RoleUser, "zero-write-token first"),
		message(core.RoleAssistant, "zero-write-token second"),
		message(core.RoleUser, "zero-write-token third"),
	)

	// Single-page flat & grouped searches must NOT create any rows in snapshots.
	p1 := search(t, f, SearchRequest{Query: "zero-write-token", Limit: 10})
	if len(p1.Hits) != 3 || p1.NextCursor != "" {
		t.Fatalf("single-page flat search mismatch: %+v", p1)
	}
	g1 := search(t, f, SearchRequest{Query: "zero-write-token", GroupBy: "session", MaxPerSession: 2, Limit: 10})
	if len(g1.Hits) != 2 || g1.NextCursor != "" {
		t.Fatalf("single-page grouped search mismatch: %+v", g1)
	}
	var snapCount int
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT count(*) FROM snapshots").Scan(&snapCount); err != nil || snapCount != 0 {
		t.Fatalf("single-page searches should write 0 snapshots, got %d (%v)", snapCount, err)
	}

	// Multi-page search lazily persists a snapshot only when emitting NextCursor.
	mp1 := search(t, f, SearchRequest{Query: "zero-write-token", Limit: 2})
	if len(mp1.Hits) != 2 || mp1.NextCursor == "" {
		t.Fatalf("multi-page flat search page 1 mismatch: %+v", mp1)
	}
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT count(*) FROM snapshots").Scan(&snapCount); err != nil || snapCount != 1 {
		t.Fatalf("multi-page search should lazily persist 1 snapshot, got %d (%v)", snapCount, err)
	}
	mp2 := search(t, f, SearchRequest{Cursor: mp1.NextCursor, Limit: 2})
	if len(mp2.Hits) != 1 || mp2.NextCursor != "" {
		t.Fatalf("multi-page flat search page 2 mismatch: %+v", mp2)
	}
}

func TestRolloutMetaLinearForkedVisibilityAndOnPath(t *testing.T) {
	f := newFixture(t)
	f.session(t, "parent", "agent")
	prefix := f.append(t, "parent",
		message(core.RoleUser, "shared-prefix-alpha one"),
		message(core.RoleAssistant, "shared-prefix-beta two"),
	)
	// First search indexes parent as strictly linear (min_fork_seq IS NULL).
	if p := search(t, f, SearchRequest{Query: "shared-prefix"}); len(p.Hits) != 2 {
		t.Fatalf("linear prefix search failed: %+v", p)
	}
	var minFork sql.NullInt64
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT min_fork_seq FROM rollout_meta WHERE rollout_id='parent'").Scan(&minFork); err != nil || minFork.Valid {
		t.Fatalf("linear rollout should have NULL min_fork_seq, got %+v (%v)", minFork, err)
	}

	// Append on parent, fork sibling from prefix[0], and append distinct post-fork markers.
	parentOnly := f.append(t, "parent", message(core.RoleUser, "branch-secret parent-only-gamma"))
	f.fork(t, "parent", "sibling", prefix[0].ID)
	sibOnly := f.append(t, "sibling", message(core.RoleUser, "branch-secret sibling-only-delta"))

	// Search restricted to parent must see prefix[0..1] + parentOnly, NEVER sibOnly.
	pHits := search(t, f, SearchRequest{Query: "branch-secret", SessionIDs: []string{"parent"}})
	if len(pHits.Hits) != 1 || !strings.Contains(pHits.Hits[0].Text, "parent-only-gamma") {
		t.Fatalf("parent post-fork search leaked or missed: %+v", pHits.Hits)
	}
	// Search restricted to sibling must see prefix[0] + sibOnly, NEVER prefix[1] or parentOnly.
	sPrefix := search(t, f, SearchRequest{Query: "shared-prefix", SessionIDs: []string{"sibling"}})
	if len(sPrefix.Hits) != 1 || !strings.Contains(sPrefix.Hits[0].Text, "shared-prefix-alpha") {
		t.Fatalf("sibling linear-prefix visibility mismatch (must stop at fork head_seq): %+v", sPrefix.Hits)
	}
	sPost := search(t, f, SearchRequest{Query: "branch-secret", SessionIDs: []string{"sibling"}})
	if len(sPost.Hits) != 1 || !strings.Contains(sPost.Hits[0].Text, "sibling-only-delta") {
		t.Fatalf("sibling post-fork search leaked or missed: %+v", sPost.Hits)
	}

	// Verify rollout_meta recorded the fork sequence at prefix[0]'s committed sequence.
	var wantForkSeq int64
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT sequence FROM entries WHERE rollout_id='parent' AND id=?", prefix[0].ID).Scan(&wantForkSeq); err != nil {
		t.Fatal(err)
	}
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT min_fork_seq FROM rollout_meta WHERE rollout_id='parent'").Scan(&minFork); err != nil || !minFork.Valid || minFork.Int64 != wantForkSeq {
		t.Fatalf("expected min_fork_seq=%d, got %+v (%v)", wantForkSeq, minFork, err)
	}

	// Verify onPath fast-path & post-fork cross-branch rejection directly.
	ok, err := onPath(f.ctx, f.recall.db, "parent", sibOnly[0].ID, prefix[0].ID)
	if err != nil || !ok {
		t.Fatalf("expected prefix[0] on sibling path: ok=%v err=%v", ok, err)
	}
	ok, err = onPath(f.ctx, f.recall.db, "parent", sibOnly[0].ID, prefix[1].ID)
	if err != nil || ok {
		t.Fatalf("prefix[1] must NOT be on sibling path: ok=%v err=%v", ok, err)
	}
	ok, err = onPath(f.ctx, f.recall.db, "parent", sibOnly[0].ID, parentOnly[0].ID)
	if err != nil || ok {
		t.Fatalf("parentOnly must NOT be on sibling path: ok=%v err=%v", ok, err)
	}

	// Verify Read(around=prefix[0], after=5) crosses the fork boundary accurately on each branch!
	pAlpha := search(t, f, SearchRequest{Query: "shared-prefix-alpha", SessionIDs: []string{"parent"}})
	sAlpha := search(t, f, SearchRequest{Query: "shared-prefix-alpha", SessionIDs: []string{"sibling"}})
	pRead, err := f.recall.Read(f.ctx, "agent", "parent", ReadRequest{Around: pAlpha.Hits[0].Ref, Before: intPtr(0), After: intPtr(5)})
	if err != nil || len(pRead.Items) != 3 || !strings.Contains(pRead.Items[2].Text, "parent-only-gamma") {
		t.Fatalf("parent Read across fork failed: err=%v items=%+v", err, pRead.Items)
	}
	sRead, err := f.recall.Read(f.ctx, "agent", "sibling", ReadRequest{Around: sAlpha.Hits[0].Ref, Before: intPtr(0), After: intPtr(5)})
	if err != nil || len(sRead.Items) != 2 || !strings.Contains(sRead.Items[1].Text, "sibling-only-delta") {
		t.Fatalf("sibling Read across fork failed: err=%v items=%+v", err, sRead.Items)
	}
}

func TestThreeColumnFTSScopeIsolation(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s1", "agent")
	tc, tr := toolPair("s1", "a_tool", "c_iso", "exec_command", map[string]any{"cmd": "echo col-scope-needle"}, "tool-log col-scope-needle", false)
	evt := core.User("event col-scope-needle")
	evt.ContextKind = "astral.subagent"
	f.append(t, "s1",
		message(core.RoleUser, "dialogue col-scope-needle"),
		tc, tr,
		core.Entry{Kind: core.EntryContext, Message: &evt},
	)

	dlg := search(t, f, SearchRequest{Query: "col-scope-needle", Scope: "dialogue"})
	if len(dlg.Hits) != 1 || dlg.Hits[0].Kind != "message" {
		t.Fatalf("dialogue scope mismatch: %+v", dlg.Hits)
	}
	tool := search(t, f, SearchRequest{Query: "col-scope-needle", Scope: "tool"})
	if len(tool.Hits) != 2 {
		t.Fatalf("tool scope expected 2 hits (call+result), got %+v", tool.Hits)
	}
	ev := search(t, f, SearchRequest{Query: "col-scope-needle", Scope: "event"})
	if len(ev.Hits) != 1 || ev.Hits[0].Role != "system" {
		t.Fatalf("event scope mismatch: %+v", ev.Hits)
	}
	all := search(t, f, SearchRequest{Query: "col-scope-needle", Scope: "all"})
	if len(all.Hits) != 4 {
		t.Fatalf("all scope expected 4 hits, got %+v", all.Hits)
	}
	// Dialogue hit must still outrank tool and event hits in scope=all.
	if all.Hits[0].Kind != "message" {
		t.Fatalf("expected dialogue hit ranked #1 in scope=all, got %+v", all.Hits[0])
	}
}

func TestBackgroundWarmupAndNotifySession(t *testing.T) {
	f := newFixture(t)
	f.session(t, "s_warm", "agent")
	entries := f.append(t, "s_warm", message(core.RoleUser, "background-warmup-needle"))
	f.session(t, "s_deleted", "other")
	f.append(t, "s_deleted", message(core.RoleUser, "deleted-bot-must-not-warm"))
	markAgentDeleting(t, f, "other")

	bgCtx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	f.recall.StartBackground(bgCtx)

	// Wait for startup warmup to populate head cache for active agent without any Search call.
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, ok := f.recall.cachedHeadSeq("s_warm", entries[0].ID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("background warmup did not index s_warm within timeout")
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Deleted agent's session must NOT have been indexed by warmup.
	var deletedCount int
	if err := f.recall.db.QueryRowContext(f.ctx, "SELECT count(*) FROM entries WHERE rollout_id='s_deleted'").Scan(&deletedCount); err != nil || deletedCount != 0 {
		t.Fatalf("background warmup indexed deleting agent: %d (%v)", deletedCount, err)
	}

	// Append a new message and notify background indexer; verify incremental catch-up.
	newer := f.append(t, "s_warm", message(core.RoleAssistant, "background-incremental-needle"))
	f.recall.NotifySession("s_warm")
	deadline = time.Now().Add(5 * time.Second)
	for {
		if _, ok := f.recall.cachedHeadSeq("s_warm", newer[0].ID); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("NotifySession did not incrementally index new head within timeout")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Close must stop background goroutine cleanly.
	if err := f.recall.Close(); err != nil {
		t.Fatal(err)
	}
	// Post-close NotifySession is a safe no-op.
	f.recall.NotifySession("s_warm")
	var _ = domain.Agent{}
}
