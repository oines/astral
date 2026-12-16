package modelusage

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
)

func probeUsage(start time.Time) modelbridge.AuxiliaryUsage {
	return modelbridge.AuxiliaryUsage{
		StartedAt: start, SessionID: "chat", AgentID: "bot", Purpose: modelbridge.PurposeGroupProbe,
		ProfileID: "p", ProviderID: "gateway", ModelID: "small",
		Usage: core.Usage{Available: true, InputTokens: 20, OutputTokens: 4, CachedInputTokens: new(18)},
	}
}

func TestAuxiliaryIndependentOfCoreCacheAndHistory(t *testing.T) {
	child := session("chat")
	child.SubagentParentID = "root"
	s, p := fixture(t, session("root"), child)
	now := s.now()
	p.rows["chat"] = []core.ModelAttempt{attempt("new", now, 100, 5, new(90)), attempt("old", now, 20, 3, nil)}
	ctx := t.Context()
	read := func(s *Service) Overview {
		t.Helper()
		data, err := s.Overview(ctx, 7)
		if err != nil || data.Partial || len(data.Sessions) != 2 || data.Sessions[0].RootID != "root" {
			t.Fatalf("overview %+v %v", data, err)
		}
		return data
	}
	if read(s).TodayHours[2].Requests != 2 || len(s.cached) != 1 {
		t.Fatal("missing warm Core data")
	}
	rec := Recorder{Store: s.store}
	u := probeUsage(now)
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := rec.Record(cancelled, u); err != nil {
		t.Fatal(err)
	}
	if read(s).TodayHours[2].Requests != 3 {
		t.Fatal("probe did not update cached overview")
	}
	// An explicit zero is a known miss. A missing or invalid cache count
	// never adds to the denominator, even within the same time interval.
	for _, cache := range []*int{new(0), nil, new(21)} {
		u.Usage.CachedInputTokens = cache
		if err := rec.Record(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	u.Usage.OutputMissing = true
	u.Usage.CachedInputTokens = new(8)
	u.ModelID = "new-target"
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	u.Purpose = modelbridge.PurposeActivitySummary
	u.Usage = core.Usage{}
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	got := read(s)
	want := Counts{Requests: 8, ReportedRequests: 6, InputTokens: 220, OutputTokens: 24, CachedInputTokens: 116, CacheKnownInputTokens: 160}
	if got.TodayHours[2] != want || len(got.Buckets) != 4 {
		t.Fatalf("wrong totals %+v", got)
	}
	var sum Counts
	for _, b := range got.Buckets {
		sum.merge(b.Counts)
	}
	if sum != want {
		t.Fatalf("daily and hourly mismatch %+v", sum)
	}
	if !reflect.DeepEqual(read(s), got) || !reflect.DeepEqual(read(restartAtFixtureClock(s)), got) {
		t.Fatal("cached or cold reload double counted or dropped usage")
	}
	page, err := s.Timeline(ctx, "chat", Query{Days: 7, Limit: 20})
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("auxiliary records leaked into execution history: %+v %v", page, err)
	}
}

func restartAtFixtureClock(s *Service) *Service {
	restarted := New(s.store, s.reader, s.zone)
	restarted.now = s.now
	return restarted
}

func TestAuxiliaryAttributionAndErasure(t *testing.T) {
	s, p := fixture(t, session("chat"))
	p.failed["chat"] = core.ErrNotFound // independent of an initialized Core ledger
	ctx := t.Context()
	rec := Recorder{Store: s.store}
	u := probeUsage(s.now())
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	wrong := u
	wrong.AgentID = "different"
	// Ownership is checked in the write transaction. A mismatched source must
	// never increment the existing row, even if the same batch has valid data.
	if err := rec.Record(ctx, wrong); err != nil {
		t.Fatal(err)
	}
	system := u
	system.Purpose = modelbridge.PurposeModelVerification
	if err := rec.Record(ctx, system); err == nil {
		t.Fatal("model verification assigned to chat")
	}
	system.SessionID, system.AgentID = "", ""
	if err := rec.Record(ctx, system); err != nil {
		t.Fatal(err)
	}
	first, err := s.Overview(ctx, 7)
	if err != nil || first.Partial || len(first.Buckets) != 2 || first.Buckets[0].SessionID != "" || len(first.Sessions) != 1 || first.TodayHours[2].Requests != 2 {
		t.Fatalf("overview %+v %v", first, err)
	}
	err = s.store.Update(ctx, func(tx *persistence.Tx) error {
		var c domain.Session
		if err := tx.Get(ctx, "sessions", u.SessionID, &c); err != nil {
			return err
		}
		c.Deletion = &domain.SessionDeletion{}
		if err := tx.Save(ctx, "sessions", &c.Meta, &c); err != nil {
			return err
		}
		return tx.PurgeSessionDeliveries(ctx, u.SessionID)
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	got, err := s.Overview(ctx, 7)
	if err != nil || len(got.Sessions) != 0 || len(got.Buckets) != 1 || got.Buckets[0].SessionID != "" || got.TodayHours[2].Requests != 1 {
		t.Fatalf("erasure %+v %v", got, err)
	}
	var rows int
	err = s.store.ScanAuxiliaryUsage(ctx, s.now().Add(-time.Hour), s.now().Add(time.Hour), func(_ time.Time, src persistence.AuxiliarySource, _ domain.TokenCounts) {
		if src.SessionID != "" {
			t.Error("retained deleted session")
		}
		rows++
	})
	if err != nil || rows != 1 {
		t.Fatalf("retained %d usage rows, err %v", rows, err)
	}
}

func TestAuxiliaryParallelAndLocalTime(t *testing.T) {
	s, _ := fixture(t, session("chat"))
	ctx := t.Context()
	rec := Recorder{Store: s.store}
	at := time.Date(2026, 3, 9, 5, 15, 0, 0, time.UTC)
	const count = 40
	var group sync.WaitGroup
	for worker := range 4 {
		group.Go(func() {
			for i := range count / 4 {
				if err := rec.Record(ctx, probeUsage(at.Add(time.Duration(i+worker)*time.Second))); err != nil {
					t.Error(err)
					return
				}
			}
		})
	}
	group.Wait()
	if err := rec.Record(ctx, probeUsage(at.Add(-time.Nanosecond))); err != nil {
		t.Fatal(err)
	}
	if err := rec.Record(ctx, probeUsage(at.AddDate(0, 0, -8))); err != nil {
		t.Fatal(err)
	}
	got, err := s.Overview(ctx, 7)
	if err != nil || len(got.Buckets) != 1 || got.TodayHours[1].Requests != count+1 {
		t.Fatalf("wrong merged hours: %+v %v", got, err)
	}
	var prefs struct {
		domain.Meta
		Timezone string `json:"timezone"`
	}
	if err := s.store.Get(ctx, "preferences", "owner", &prefs); err != nil {
		t.Fatal(err)
	}
	prefs.Timezone = "Asia/Kathmandu"
	if err := s.store.Save(ctx, "preferences", &prefs.Meta, &prefs); err != nil {
		t.Fatal(err)
	}
	got, err = s.Overview(ctx, 7)
	if err != nil || got.TodayHours[10].Requests != 1 || got.TodayHours[11].Requests != count || got.TodayHours[11].CachedInputTokens != count*18 {
		t.Fatalf("quarter-hour zone: %+v %v", got, err)
	}
}

func TestAuxiliaryArchivedUsageSurvivesUntilBotPurge(t *testing.T) {
	archived := session("chat")
	archived.Archived = true
	s, _ := fixture(t, archived)
	ctx := t.Context()
	rec := Recorder{Store: s.store}
	u := probeUsage(s.now())
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	u.SessionID, u.AgentID, u.Purpose = "", "", modelbridge.PurposeModelVerification
	if err := rec.Record(ctx, u); err != nil {
		t.Fatal(err)
	}
	if data, err := s.Overview(ctx, 7); err != nil || len(data.Buckets) != 2 || data.TodayHours[2].Requests != 2 {
		t.Fatalf("missing archived usage: %+v %v", data, err)
	}
	if err := s.store.Update(ctx, func(tx *persistence.Tx) error { return tx.PurgeAgentData(ctx, "bot") }); err != nil {
		t.Fatal(err)
	}
	data, err := s.Overview(ctx, 7)
	if err != nil || len(data.Buckets) != 1 || data.Buckets[0].SessionID != "" || data.TodayHours[2].Requests != 1 {
		t.Fatalf("expected only the system usage: %+v %v", data, err)
	}
}
