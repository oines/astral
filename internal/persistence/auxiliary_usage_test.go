package persistence

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/oines/astral/internal/domain"
)

func TestUsageWriterBoundsBacklogAndCoalescesWhileSQLiteIsBusy(t *testing.T) {
	store, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ctx := t.Context()
	slot := time.Unix(1800000000, 0)
	count := domain.TokenCounts{Requests: 1, ReportedRequests: 1, InputTokens: 10, CachedInputTokens: 3, CacheKnownInputTokens: 10}
	send := func(i int) error {
		return store.QueueAuxiliaryUsage(slot, AuxiliarySource{ProfileID: strconv.Itoa(i), ModelID: "m", ProviderID: "p", Purpose: "model_verification"}, count)
	}
	// Hold the single writer so the first group stays in-flight throughout.
	err = store.Update(ctx, func(_ *Tx) error {
		waits := store.writeDB.Stats().WaitCount
		if err := send(-1); err != nil {
			return err
		}
		deadline := time.Now().Add(time.Second)
		for store.writeDB.Stats().WaitCount == waits {
			if time.Now().After(deadline) {
				return errors.New("first batch did not reach SQLite")
			}
			time.Sleep(time.Millisecond)
		}
		for i := range maxUsageKeys {
			if err := send(i); err != nil {
				return err
			}
		}
		if err := send(maxUsageKeys); !errors.Is(err, errUsageIncomplete) {
			t.Errorf("expected a full queue, got %v", err)
		}
		for range 300 {
			if err := send(0); err != nil {
				return err
			}
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if err := store.FlushAuxiliaryUsage(cancelled); !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled reader: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var groups int
	var total domain.TokenCounts
	err = store.ScanAuxiliaryUsage(ctx, slot, slot.Add(time.Hour), func(_ time.Time, _ AuxiliarySource, c domain.TokenCounts) { groups++; total.Merge(c) })
	n := int64(maxUsageKeys + 301)
	if !errors.Is(err, errUsageIncomplete) || groups != maxUsageKeys+1 || total.Requests != n || total.ReportedRequests != n || total.InputTokens != 10*n || total.CachedInputTokens != 3*n || total.CacheKnownInputTokens != 10*n {
		t.Fatalf("unexpected persisted totals: groups=%d counts=%+v err=%v", groups, total, err)
	}
	if err := store.ScanAuxiliaryUsage(ctx, slot.Add(time.Hour), slot.AddDate(0, 0, 1), func(time.Time, AuxiliarySource, domain.TokenCounts) { t.Error("outside interval") }); err != nil {
		t.Fatal(err)
	}
}

func TestUsageWriterFlushesOnClose(t *testing.T) {
	dir := t.TempDir()
	store, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	slot := time.Unix(1800000000, 0)
	submit := func() error {
		return store.QueueAuxiliaryUsage(slot, AuxiliarySource{ProfileID: "model", ModelID: "m", ProviderID: "p", Purpose: "model_verification"}, domain.TokenCounts{Requests: 1})
	}
	for range 500 {
		if err := submit(); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if err := submit(); err == nil {
		t.Fatal("accepted usage after closing")
	}
	reopened, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	var requests int64
	err = reopened.ScanAuxiliaryUsage(t.Context(), slot, slot.Add(time.Hour), func(_ time.Time, _ AuxiliarySource, c domain.TokenCounts) { requests += c.Requests })
	if err != nil || requests != 500 {
		t.Fatalf("reopened with %d requests: %v", requests, err)
	}
}
