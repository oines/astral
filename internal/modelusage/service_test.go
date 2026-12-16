package modelusage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"testing"
	"time"

	core "github.com/oines/astral-core"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/timezone"
)

// Deliberately exposes no other Core operations.
type pages struct {
	rows    map[string][]core.ModelAttempt
	failed  map[string]error
	queries map[string][]core.AttemptQuery
}

func (p *pages) ScanAttempts(ctx context.Context, id string, q core.AttemptQuery) (core.AttemptPage, error) {
	p.queries[id] = append(p.queries[id], q)
	if err := ctx.Err(); err != nil {
		return core.AttemptPage{}, err
	}
	if err := p.failed[id]; err != nil {
		return core.AttemptPage{}, err
	}
	if !q.Reverse || q.Limit <= 0 || q.Limit > 128 || q.MaxBytes <= 0 || q.MaxBytes > 16<<20 {
		return core.AttemptPage{}, core.ErrInvalid
	}
	n, _ := strconv.Atoi(q.Cursor)
	source := p.rows[id]
	last := min(n+q.Limit, len(source))
	page := core.AttemptPage{Attempts: source[n:last]}
	if last < len(source) {
		page.Next = strconv.Itoa(last)
	}
	return page, nil
}

func fixture(t *testing.T, records ...domain.Session) (*Service, *pages) {
	t.Helper()
	store, err := persistence.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	save := func(kind string, meta *domain.Meta, item any) {
		if err := store.Save(t.Context(), kind, meta, item); err != nil {
			t.Fatal(err)
		}
	}
	agent := domain.Agent{Meta: domain.Meta{ID: "bot"}}
	save("agents", &agent.Meta, &agent)
	prefs := struct {
		domain.Meta
		Timezone string `json:"timezone"`
	}{domain.Meta{ID: "owner"}, "America/New_York"}
	save("preferences", &prefs.Meta, &prefs)
	for _, record := range records {
		record.AgentID = "bot"
		save("sessions", &record.Meta, &record)
	}
	reader := &pages{rows: map[string][]core.ModelAttempt{}, failed: map[string]error{}, queries: map[string][]core.AttemptQuery{}}
	s := New(store, reader, timezone.New(store))
	s.now = func() time.Time { return time.Date(2026, 3, 9, 6, 0, 0, 0, time.UTC) }
	return s, reader
}

func session(id string) domain.Session {
	return domain.Session{Meta: domain.Meta{ID: id}, Title: "Title " + id}
}
func attempt(id string, when time.Time, input, output int, cache *int) core.ModelAttempt {
	return core.ModelAttempt{ID: id, Purpose: "generation", StartedAt: when, Input: core.RequestInput{Model: core.ModelSpec{ID: "profile~1~1"}}, Outcome: &core.AttemptOutcome{Status: "completed", Usage: core.Usage{Available: true, InputTokens: input, OutputTokens: output, CachedInputTokens: cache}}}
}

func TestCalendarAndAttributionAcrossForksAndSubagents(t *testing.T) {
	child, fork, deleted := session("child"), session("fork"), session("deleted")
	child.SubagentParentID = "main"
	fork.ParentSessionID = "main"
	fork.Archived = true
	deleted.Deletion = &domain.SessionDeletion{}
	legacy := session("legacy")
	legacy.SubagentParentID = "child"
	s, p := fixture(t, session("main"), child, legacy, fork, deleted)
	// 2026-03-08 is 23 hours long in this location. 04:00 UTC already
	// belongs to March 9 but 04:00 UTC the day before is still March 7.
	p.rows["child"] = []core.ModelAttempt{attempt("c", s.now().Add(-2*time.Hour), 100, 20, new(70))}
	p.rows["legacy"] = []core.ModelAttempt{attempt("d", s.now().Add(-26*time.Hour), 400, 60, nil)}
	p.rows["fork"] = []core.ModelAttempt{attempt("f", s.now().Add(-3*time.Hour), 0, 50, new(0))}
	p.rows["deleted"] = []core.ModelAttempt{attempt("x", s.now(), 1, 0, nil)}
	data, err := s.Overview(t.Context(), 7)
	if err != nil || data.Partial || len(data.Sessions) != 4 || len(data.Buckets) != 3 || data.Days[0] != "2026-03-03" || data.Days[6] != "2026-03-09" || data.Timezone != "America/New_York" {
		t.Fatalf("unexpected overview: %+v %v", data, err)
	}
	for _, row := range data.Sessions {
		want := "main"
		if row.ID == "fork" {
			want = "fork"
		}
		if row.RootID != want || row.AgentID != "bot" {
			t.Fatalf("bad root %+v", row)
		}
	}
	for i, want := range []string{"2026-03-07", "2026-03-08", "2026-03-09"} {
		if data.Buckets[i].Day != want {
			t.Fatalf("bad day %d: %+v", i, data.Buckets)
		}
	}
	if len(p.queries["deleted"]) != 0 {
		t.Fatal("read a deleting session")
	}
	if _, err = s.Timeline(t.Context(), "deleted", Query{Days: 30}); !domain.IsMissing(err) {
		t.Fatalf("deleting session visible: %v", err)
	}
}

func TestCoverageAndTimelinePreserveMissingFieldsAndExplicitZero(t *testing.T) {
	s, p := fixture(t, session("one"))
	rows := []core.ModelAttempt{
		attempt("known", s.now(), 100, 3, new(80)),
		attempt("zero", s.now(), 10, 0, new(0)),
		attempt("unknown", s.now(), 500, 4, nil),
		attempt("missing-output", s.now(), 8, 0, new(3)),
		attempt("missing-input", s.now(), 0, 17, nil),
		attempt("failed", s.now(), 10, 1, new(2)),
		attempt("invalid-cache", s.now(), 12, 2, new(30)),
		attempt("unavailable", s.now(), 50, 60, new(0)),
		attempt("pending", s.now(), 0, 0, nil),
	}
	rows[1].Purpose = "compaction"
	rows[3].Outcome.Usage.OutputMissing = true
	rows[4].Outcome.Usage.InputMissing = true
	rows[5].Outcome.Status = "failed"
	rows[7].Outcome.Usage.Available = false
	rows[8].Outcome = nil
	p.rows["one"] = rows
	result, err := s.Overview(t.Context(), 30)
	want := Counts{Requests: 9, ReportedRequests: 5, InputTokens: 640, OutputTokens: 27, CachedInputTokens: 85, CacheKnownInputTokens: 128}
	var sum Counts
	for _, b := range result.Buckets {
		sum.merge(b.Counts)
	}
	if err != nil || len(result.Buckets) != 2 || result.Buckets[0].Purpose != "" ||
		result.Buckets[1].Purpose != "compaction" || result.Buckets[1].InputTokens != 10 || sum != want {
		t.Fatalf("coverage lost: %+v %v", result.Buckets, err)
	}
	page, err := s.Timeline(t.Context(), "one", Query{Days: 30})
	if err != nil || len(page.Items) != len(rows) {
		t.Fatalf("timeline %+v %v", page, err)
	}
	items := page.Items
	if items[1].Purpose != "compaction" || items[1].OutputTokens == nil || *items[1].OutputTokens != 0 || items[1].CachedInputTokens == nil || *items[1].CachedInputTokens != 0 || items[2].CachedInputTokens != nil || items[3].OutputTokens != nil || items[4].InputTokens != nil || items[5].Status != "failed" || items[6].CachedInputTokens != nil || items[7].Reported || items[8].Status != "pending" {
		t.Fatalf("incorrect request projection %+v", items)
	}
}

func TestIncrementalScanAndIncompleteRequestReconciliation(t *testing.T) {
	s, p := fixture(t, session("work"), session("old"))
	for i := range 300 {
		p.rows["work"] = append(p.rows["work"], attempt(strconv.Itoa(i), s.now(), 5, 1, nil))
	}
	p.rows["old"] = []core.ModelAttempt{attempt("old", s.now().AddDate(0, -2, 0), 50, 30, nil)}
	check := func(want, reported, output int64) {
		t.Helper()
		data, err := s.Overview(t.Context(), 30)
		if err != nil || data.Partial || len(data.Buckets) != 1 || data.Buckets[0].Requests != want || data.Buckets[0].ReportedRequests != reported || data.Buckets[0].OutputTokens != output {
			t.Fatalf("bad incremental totals %+v %v", data, err)
		}
	}
	check(300, 300, 300)
	if len(p.queries["work"]) < 3 || len(p.queries["old"]) != 1 {
		t.Fatal("did not stop at the date boundary or page through history")
	}
	p.queries = map[string][]core.AttemptQuery{}
	check(300, 300, 300)
	if len(p.queries["work"]) != 1 || p.queries["work"][0].Limit != 1 {
		t.Fatalf("rescanned a settled history: %+v", p.queries)
	}
	next := attempt("pending", s.now(), 10, 20, nil)
	p.rows["work"] = append([]core.ModelAttempt{next}, p.rows["work"]...)
	p.rows["work"][0].Outcome = nil
	check(301, 300, 300)
	p.rows["work"][0].Outcome = next.Outcome
	check(301, 301, 320)
	check(301, 301, 320)
	p.failed["work"] = core.ErrBudget
	result, err := s.Overview(t.Context(), 30)
	if err != nil || !result.Partial {
		t.Fatalf("unreadable attempt silently ignored: %+v %v", result, err)
	}
	if _, err = s.Timeline(t.Context(), "work", Query{Days: 30}); !errors.Is(err, core.ErrBudget) {
		t.Fatalf("timeline silently truncated: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Overview(ctx, 30); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored cancellation: %v", err)
	}
}

func TestFilteredRequestPagesMatchTheSelectedDay(t *testing.T) {
	s, p := fixture(t, session("one"))
	for i := range 14 {
		a := attempt(fmt.Sprint(i), s.now().Add(-time.Duration(i)*time.Hour), 6, 2, nil)
		if i%2 == 0 {
			a.Input.Model.ID = "other"
		}
		p.rows["one"] = append(p.rows["one"], a)
	}
	q := Query{Days: 7, Day: "2026-03-08", ProfileID: "profile", Limit: 2}
	var got []string
	for {
		page, err := s.Timeline(t.Context(), "one", q)
		if err != nil || len(page.Items) > q.Limit {
			t.Fatalf("bad page: %+v %v", page, err)
		}
		for _, r := range page.Items {
			got = append(got, r.ID)
		}
		if page.Next == "" {
			break
		}
		q.Cursor = page.Next
	}
	if !reflect.DeepEqual(got, []string{"3", "5", "7", "9", "11", "13"}) {
		t.Fatalf("mismatched results: %v", got)
	}
}

func TestCurrentPriceDoesNotGuessSubscriptionOrUnknownCharges(t *testing.T) {
	s, p := fixture(t, session("one"))
	ctx := t.Context()
	provider := domain.Provider{Meta: domain.Meta{ID: "provider"}, PresetID: "deepseek"}
	model := domain.ModelProfile{Meta: domain.Meta{ID: "profile"}, ProviderID: provider.ID, ModelID: "original", Overrides: map[string]json.RawMessage{"input_price": json.RawMessage("2"), "output_price": json.RawMessage("3")}}
	if err := s.store.Save(ctx, "providers", &provider.Meta, &provider); err != nil {
		t.Fatal(err)
	}
	save := func() {
		t.Helper()
		if err := s.store.Save(ctx, "models", &model.Meta, &model); err != nil {
			t.Fatal(err)
		}
	}
	save()
	p.rows["one"] = []core.ModelAttempt{attempt("a", s.now(), 1_000_000, 2_000_000, new(500_000))}
	check := func(want *float64) {
		t.Helper()
		result, err := s.Overview(ctx, 7)
		if err != nil || len(result.Buckets) != 1 {
			t.Fatalf("missing bucket: %+v %v", result, err)
		}
		got := result.Buckets[0]
		if got.ModelID != "original" || got.ProviderID != provider.ID || !reflect.DeepEqual(got.EstimatedCost, want) {
			t.Fatalf("bad estimate %+v", got)
		}
	}
	check(new(8.0))
	model.Overrides["input_price"] = json.RawMessage("0")
	save()
	check(new(6.0))
	delete(model.Overrides, "input_price")
	save()
	check(nil)
	model.Overrides["input_price"] = json.RawMessage("2")
	model.ModelID = "replacement"
	save()
	check(nil)
	model.ModelID = "original"
	save()
	provider.PresetID = "codex"
	if err := s.store.Save(ctx, "providers", &provider.Meta, &provider); err != nil {
		t.Fatal(err)
	}
	p.rows["one"][0].Input.Model.ID = "profile~1~2"
	s.cached = nil
	check(nil)
}

func TestPrivateUsageCacheFollowsLifecycle(t *testing.T) {
	private := session("main")
	private.Private = true
	s, p := fixture(t, private)
	ctx := t.Context()
	query := Query{Days: 30}
	empty := func() {
		t.Helper()
		got, err := s.Overview(ctx, 30)
		if err != nil || got.Partial || got.Sessions == nil || len(got.Sessions) != 0 || got.Buckets == nil || len(got.Buckets) != 0 || len(s.cached) != 0 {
			t.Fatalf("empty directory retained usage: %+v, err %v", got, err)
		}
	}
	empty()
	if page, err := s.Timeline(ctx, "main", query); err != nil || page.Items == nil || len(page.Items) != 0 {
		t.Fatalf("empty timeline: %+v %v", page, err)
	}
	p.rows["main"] = []core.ModelAttempt{
		attempt("b", s.now(), 2, 3, nil), attempt("a", s.now(), 1, 2, nil),
	}
	initial, err := s.Overview(ctx, 30)
	if err != nil || len(s.cached) != 1 || len(initial.Buckets) != 1 {
		t.Fatalf("owner usage was not available: %+v %v", initial, err)
	}
	scoped := persistence.WithSessionScope(ctx, "bot", "main")
	if _, err := s.Overview(scoped, 30); err == nil {
		t.Fatal("non-owner saw the usage overview")
	}
	if _, err := s.Timeline(scoped, "main", query); err == nil {
		t.Fatal("non-owner saw the request timeline")
	}

	// A new, unanswered attempt must not freeze the last valid cache. Its
	// later failure can still have real provider usage.
	failed := attempt("retry", s.now(), 10, 3, new(6))
	failed.Outcome.Status = "failed"
	p.rows["main"] = append([]core.ModelAttempt{failed}, p.rows["main"]...)
	p.rows["main"][0].Outcome = nil
	pending, err := s.Overview(ctx, 30)
	if err != nil || pending.Buckets[0].Requests != 3 || pending.Buckets[0].ReportedRequests != 2 {
		t.Fatalf("pending merged incorrectly: %+v %v", pending, err)
	}
	p.rows["main"][0].Outcome = failed.Outcome
	finished, err := s.Overview(ctx, 30)
	if err != nil || finished.Buckets[0].Requests != 3 || finished.Buckets[0].ReportedRequests != 3 || finished.Buckets[0].CachedInputTokens != 6 {
		t.Fatalf("failure did not refresh: %+v %v", finished, err)
	}
	restarted := New(s.store, p, s.zone)
	restarted.now = s.now
	if got, err := restarted.Overview(ctx, 30); err != nil || !reflect.DeepEqual(got, finished) {
		t.Fatalf("restart differs: %+v %v", got, err)
	}
	// Mark the Host record for deletion but leave the Core data readable.
	// A cached aggregate must never make a deleted Session visible.
	if err := s.store.Get(ctx, "sessions", "main", &private); err != nil {
		t.Fatal(err)
	}
	private.Deletion = &domain.SessionDeletion{RolloutID: "rollout"}
	if err := s.store.Save(ctx, "sessions", &private.Meta, &private); err != nil {
		t.Fatal(err)
	}
	empty()
	if _, err := s.Timeline(ctx, "main", query); !domain.IsMissing(err) {
		t.Fatalf("deleted timeline visible: %v", err)
	}
}

func TestTimezoneChangeAndMidnightInvalidateUsageCache(t *testing.T) {
	s, p := fixture(t, session("main"))
	p.rows["main"] = []core.ModelAttempt{
		attempt("current", s.now(), 10, 2, nil),
		attempt("previous", s.now().Add(-3*time.Hour), 8, 1, nil),
	}
	result, err := s.Overview(t.Context(), 7)
	if err != nil || len(result.Buckets) != 2 {
		t.Fatalf("missing day before zone change: %v %v", result, err)
	}
	var prefs struct {
		domain.Meta
		Timezone string `json:"timezone"`
	}
	if err := s.store.Get(t.Context(), "preferences", "owner", &prefs); err != nil {
		t.Fatal(err)
	}
	prefs.Timezone = "UTC"
	if err := s.store.Save(t.Context(), "preferences", &prefs.Meta, &prefs); err != nil {
		t.Fatal(err)
	}
	result, err = s.Overview(t.Context(), 7)
	if err != nil || len(result.Buckets) != 1 || result.Buckets[0].Requests != 2 {
		t.Fatalf("stale local dates: %v %v", result, err)
	}
	next := s.now().AddDate(0, 0, 7)
	s.now = func() time.Time { return next }
	result, err = s.Overview(t.Context(), 7)
	if err != nil || len(result.Buckets) != 0 {
		t.Fatalf("expired usage: %v %v", result, err)
	}
}

func TestDistinctTargetsSurviveChangesToOneProfile(t *testing.T) {
	s, p := fixture(t, session("one"))
	ctx := t.Context()
	oldProvider := domain.Provider{Meta: domain.Meta{ID: "original-provider"}, PresetID: "openai"}
	newProvider := domain.Provider{Meta: domain.Meta{ID: "new-provider"}, PresetID: "deepseek"}
	for _, provider := range []domain.Provider{oldProvider, newProvider} {
		if err := s.store.Save(ctx, "providers", &provider.Meta, &provider); err != nil {
			t.Fatal(err)
		}
	}
	model := domain.ModelProfile{Meta: domain.Meta{ID: "same-profile"}}
	for i, target := range []struct{ provider, model string }{{oldProvider.ID, "v1"}, {oldProvider.ID, "v2"}, {newProvider.ID, "v2"}, {newProvider.ID, "v2"}} {
		model.ProviderID = target.provider
		model.ModelID = target.model
		if err := s.store.Save(ctx, "models", &model.Meta, &model); err != nil {
			t.Fatal(err)
		}
		row := attempt(fmt.Sprint(i), s.now(), 100, 30, new(70))
		row.Input.Model.ID = fmt.Sprintf("same-profile~%d~1", model.Revision)
		p.rows["one"] = append([]core.ModelAttempt{row}, p.rows["one"]...)
	}
	unknown := attempt("unknown", s.now(), 10, 3, nil)
	unknown.Input.Model.ID = "same-profile~99~99"
	p.rows["one"] = append(p.rows["one"], unknown)
	data, err := s.Overview(ctx, 30)
	if err != nil || len(data.Buckets) != 4 {
		t.Fatalf("target separation failed: %+v %v", data, err)
	}
	for _, b := range data.Buckets {
		entries, err := s.Timeline(ctx, "one", Query{Days: 30, ProfileID: b.ProfileID, ModelID: &b.ModelID, ProviderID: &b.ProviderID})
		if err != nil || len(entries.Items) != int(b.Requests) {
			t.Fatalf("bucket %+v timeline %+v %v", b, entries, err)
		}
		for _, item := range entries.Items {
			if item.ModelID != b.ModelID || item.ProviderID != b.ProviderID || item.ProfileID != b.ProfileID {
				t.Fatalf("mixed targets: %+v %+v", b, item)
			}
		}
	}
}

func TestSparseFilterReadsBoundedPagesAndPreservesCursor(t *testing.T) {
	s, p := fixture(t, session("one"))
	for i := range 500 {
		row := attempt(strconv.Itoa(i), s.now(), 42, 3, nil)
		if i != 0 && i != 491 && i != 492 {
			row.Input.Model.ID = "other"
		}
		p.rows["one"] = append(p.rows["one"], row)
	}
	q := Query{Days: 7, ProfileID: "profile", Limit: 2}
	first, err := s.Timeline(t.Context(), "one", q)
	if err != nil || len(first.Items) != 2 || first.Items[0].ID != "0" || first.Items[1].ID != "491" || first.Next == "" {
		t.Fatalf("wrong first page %+v %v", first, err)
	}
	if calls := len(p.queries["one"]); calls > 20 {
		t.Fatalf("sparse search issued %d queries", calls)
	}
	q.Cursor = first.Next
	second, err := s.Timeline(t.Context(), "one", q)
	if err != nil || len(second.Items) != 1 || second.Items[0].ID != "492" || second.Next != "" {
		t.Fatalf("skipped the next item: %+v %v", second, err)
	}
}

func TestTodayHoursUseSameScanAndOnlyToday(t *testing.T) {
	child := session("child")
	child.SubagentParentID = "root"
	s, p := fixture(t, session("root"), child, session("older"))
	ctx := t.Context()
	other := domain.Agent{Meta: domain.Meta{ID: "second-bot"}}
	if err := s.store.Save(ctx, "agents", &other.Meta, &other); err != nil {
		t.Fatal(err)
	}
	peer := session("separate")
	peer.AgentID = other.ID
	if err := s.store.Save(ctx, "sessions", &peer.Meta, &peer); err != nil {
		t.Fatal(err)
	}
	// Today begins at 04:00 UTC in New York, two hours before the fixture clock.
	now := s.now()
	yesterday := now.Add(-2*time.Hour - time.Second)
	p.rows["root"] = []core.ModelAttempt{
		attempt("fresh", now, 120, 3, new(90)),
		attempt("midnight", now.Add(-2*time.Hour), 20, 1, new(0)),
		attempt("old", yesterday, 1000, 1, nil),
	}
	p.rows["child"] = []core.ModelAttempt{attempt("child", now, 80, 4, nil)}
	p.rows["child"][0].Input.Model.ID = "other"
	p.rows["separate"] = []core.ModelAttempt{attempt("other-bot", now.Add(-time.Hour), 5, 6, nil)}
	p.rows["older"] = []core.ModelAttempt{attempt("previous", yesterday, 11, 2, nil), attempt("before", yesterday.Add(-time.Hour), 30, 5, nil)}
	want := make([]Counts, 24)
	want[0] = Counts{Requests: 1, ReportedRequests: 1, InputTokens: 20, OutputTokens: 1, CacheKnownInputTokens: 20}
	want[1] = Counts{Requests: 1, ReportedRequests: 1, InputTokens: 5, OutputTokens: 6}
	want[2] = Counts{Requests: 2, ReportedRequests: 2, InputTokens: 200, OutputTokens: 7, CachedInputTokens: 90, CacheKnownInputTokens: 120}
	check := func() {
		t.Helper()
		got, err := s.Overview(ctx, 30)
		if err != nil || got.Partial || !reflect.DeepEqual(got.TodayHours, want) {
			t.Fatalf("today %+v, wanted %+v: %v", got.TodayHours, want, err)
		}
		var hours, day Counts
		for _, h := range got.TodayHours {
			hours.merge(h)
		}
		for _, b := range got.Buckets {
			if b.Day == got.Days[len(got.Days)-1] {
				day.merge(b.Counts)
			}
		}
		if hours != day {
			t.Fatalf("hour totals %+v disagree with day %+v", hours, day)
		}
	}
	check()
	if len(p.queries["root"]) != 2 || len(p.queries["child"]) != 1 || len(p.queries["older"]) != 2 || len(s.cached["older"].hours) != 0 || len(s.cached["root"].hours) != 2 {
		t.Fatal("hourly summary read extra pages or retained unused hours")
	}
	check()
	if len(p.queries["root"]) != 3 {
		t.Fatal("warm overview read more than the head")
	}
	// A mutable attempt is counted now and reconciles its usage on completion.
	next := attempt("new", now.Add(time.Minute), 33, 4, new(7))
	p.rows["root"] = append([]core.ModelAttempt{next}, p.rows["root"]...)
	p.rows["root"][0].Outcome = nil
	want[2].Requests++
	check()
	p.rows["root"][0].Outcome = next.Outcome
	want[2].ReportedRequests++
	want[2].InputTokens += 33
	want[2].OutputTokens += 4
	want[2].CachedInputTokens += 7
	want[2].CacheKnownInputTokens += 33
	check()
	check()
	s.now = func() time.Time { return now.AddDate(0, 0, 1) }
	clear(want)
	check()
}

func TestTodayHoursHandleDST(t *testing.T) {
	s, p := fixture(t, session("work"))
	today := time.Date(2026, 3, 8, 9, 0, 0, 0, time.UTC)
	s.now = func() time.Time { return today }
	p.rows["work"] = []core.ModelAttempt{attempt("after", today.Add(-2*time.Hour), 20, 0, nil), attempt("before", today.Add(-3*time.Hour), 10, 0, nil)}
	spring, err := s.Overview(t.Context(), 7)
	if err != nil || len(spring.TodayHours) != 24 || spring.TodayHours[1].InputTokens != 10 || spring.TodayHours[2].Requests != 0 || spring.TodayHours[3].InputTokens != 20 {
		t.Fatalf("spring forward %+v %v", spring.TodayHours, err)
	}
	today = time.Date(2026, 11, 1, 8, 0, 0, 0, time.UTC)
	p.rows["work"] = []core.ModelAttempt{attempt("second", today.Add(-2*time.Hour), 20, 0, nil), attempt("first", today.Add(-3*time.Hour), 10, 0, nil)}
	fall, err := s.Overview(t.Context(), 7)
	if err != nil || len(fall.TodayHours) != 24 || fall.TodayHours[1].Requests != 2 || fall.TodayHours[1].InputTokens != 30 {
		t.Fatalf("fall back %+v %v", fall.TodayHours, err)
	}
}

func TestUsageCalendarAtMidnightTransitions(t *testing.T) {
	for _, tc := range []struct {
		zone, date string
		start      time.Time
		duration   time.Duration
	}{
		// Santiago skips 00:00, and the Azores have two occurrences of it.
		{"America/Santiago", "2026-09-06", time.Date(2026, 9, 6, 4, 0, 0, 0, time.UTC), 23 * time.Hour},
		{"Atlantic/Azores", "2026-10-25", time.Date(2026, 10, 25, 0, 0, 0, 0, time.UTC), 25 * time.Hour},
	} {
		t.Run(tc.zone, func(t *testing.T) {
			s, p := fixture(t, session("work"))
			ctx := t.Context()
			var prefs struct {
				domain.Meta
				Timezone string `json:"timezone"`
			}
			if err := s.store.Get(ctx, "preferences", "owner", &prefs); err != nil {
				t.Fatal(err)
			}
			prefs.Timezone = tc.zone
			if err := s.store.Save(ctx, "preferences", &prefs.Meta, &prefs); err != nil {
				t.Fatal(err)
			}

			end := tc.start.Add(tc.duration)
			prev := tc.start.Add(-time.Second)
			p.rows["work"] = []core.ModelAttempt{
				attempt("next", end, 1000, 0, nil),
				attempt("last", end.Add(-time.Second), 30, 0, nil),
				attempt("second", tc.start.Add(time.Hour), 20, 0, nil),
				attempt("first", tc.start, 10, 0, nil),
				attempt("previous", prev, 50, 0, nil),
			}
			recorder := Recorder{Store: s.store}
			for _, slot := range []time.Time{tc.start.Add(-15 * time.Minute), tc.start, end} {
				if err := recorder.Record(ctx, modelbridge.AuxiliaryUsage{
					StartedAt: slot, Purpose: modelbridge.PurposeGroupProbe, SessionID: "work", AgentID: "bot",
					ProfileID: "p", ProviderID: "provider", ModelID: "model",
					Usage: core.Usage{Available: true, InputTokens: 5},
				}); err != nil {
					t.Fatal(err)
				}
			}
			s.now = func() time.Time { return prev }
			yesterday, err := s.Overview(ctx, 30)
			if err != nil || !yesterday.NextDayAt.Equal(tc.start) || yesterday.TodayHours[23].InputTokens != 55 {
				t.Fatalf("previous day %+v, err %v", yesterday, err)
			}
			s.now = func() time.Time { return tc.start }
			today, err := s.Overview(ctx, 30)
			if err != nil || !today.NextDayAt.Equal(end) || today.Days[29] != tc.date || len(today.Buckets) != 4 {
				t.Fatalf("transition day %+v, err %v", today, err)
			}
			want := make([]int64, 24)
			want[23] = 30
			if tc.duration == 23*time.Hour {
				want[1], want[2] = 15, 20
			} else {
				want[0] = 35
			}
			for hour, counts := range today.TodayHours {
				if counts.InputTokens != want[hour] {
					t.Fatalf("hour %d got %d, want %d", hour, counts.InputTokens, want[hour])
				}
			}
			page, err := s.Timeline(ctx, "work", Query{Days: 30, Day: tc.date})
			if err != nil || len(page.Items) != 3 || page.Items[0].ID != "last" || page.Items[2].ID != "first" {
				t.Fatalf("timeline %+v, err %v", page, err)
			}
			s.now = func() time.Time { return end.AddDate(0, 0, 28) }
			later, err := s.Overview(ctx, 30)
			if err != nil || later.Days[0] != tc.date || len(later.Buckets) != 4 || later.Buckets[0].Day != tc.date {
				t.Fatalf("first day of range %+v, err %v", later, err)
			}
		})
	}
}
