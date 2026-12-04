package harness

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	core "github.com/oines/astral-core"
)

func TestIdleRuntimeEvictionKeepsAdmissionAndSubscriptions(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	s := f.service
	id := f.session.ID
	expire := func() { s.evictIdleRuntimes(time.Now().Add(2 * idleRuntimeTTL)) }

	loaded := func() *runtime {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.runtimes[id]
	}

	r, err := s.openAcquired(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	expire()
	if loaded() != r {
		t.Fatal("runtime in use was evicted")
	}
	sub, err := s.SubscribeSession(f.ctx, id, 256)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.SubscribeSession(f.ctx, id, 16)
	if err != nil {
		t.Fatal(err)
	}
	r.releaseRuntime()
	sub.Close()
	sub.Close()
	if pins := r.runtimeUsers.Load(); pins != 1 {
		t.Fatalf("shared feed should hold one runtime reference, got %d", pins)
	}
	expire()
	if loaded() != r {
		t.Fatal("runtime with a subscriber was evicted")
	}
	second.Close()
	if pins := r.runtimeUsers.Load(); pins != 0 {
		t.Fatalf("closing the last subscriber left %d references", pins)
	}
	s.mu.Lock()
	s.headTimes = map[string]sessionHeadTime{id: {head: "head"}}
	s.selections = map[string]configurationSelection{id: {configuration: "config"}}
	s.childSettings = map[string]subagentMetadata{id: {revision: 17}}
	s.mu.Unlock()
	expire()
	if _, err := r.snapshot(); err != core.ErrClosed {
		t.Fatalf("idle runtime is still readable: %v", err)
	}
	s.mu.Lock()
	memosRetained := s.headTimes[id].head == "head" && s.selections[id].configuration == "config" && s.childSettings[id].revision == 17
	s.mu.Unlock()
	if !memosRetained {
		t.Fatal("eviction discarded cold directory metadata")
	}

	archived, err := s.CreateSession(f.ctx, f.agent.ID, "Archive during eviction")
	if err != nil {
		t.Fatal(err)
	}
	var workers sync.WaitGroup
	workers.Go(func() {
		for range 15 {
			expire()
		}
	})
	workers.Go(func() {
		for i := range 8 {
			if _, err := s.View(f.ctx, id); err != nil {
				t.Error(err)
			}
			sub, err := s.SubscribeSession(f.ctx, id, 16)
			if err != nil {
				t.Error(err)
				return
			}
			sub.Close()
			receipt, err := s.Submit(f.ctx, id, InputRequest{ID: fmt.Sprintf("eviction-input-%d", i), Text: "Continue."})
			if err != nil || receipt.Error != "" {
				t.Errorf("submit during eviction: %+v %v", receipt, err)
			}
		}
	})
	workers.Go(func() {
		archive := true
		if err := s.SaveSessionPresentation(f.ctx, archived.ID, nil, nil, &archive, nil); err != nil {
			t.Error(err)
			return
		}
		if err := f.store.Get(f.ctx, "sessions", archived.ID, &archived); err != nil {
			t.Error(err)
			return
		}
		if err := s.DeleteSession(f.ctx, archived.ID, archived.Revision); err != nil {
			t.Error(err)
		}
	})
	workers.Wait()
	f.idle(t, id)
}

func TestIdleRuntimeCoreLeaseSurvivesCancellationAndReleasesWithoutIt(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	s, id := f.service, f.session.ID
	r, err := s.open(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	_, release, err := s.Core(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	_, releaseBackground, err := s.Core(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	releaseBackground()
	expire := func() { s.evictIdleRuntimes(time.Now().Add(2 * idleRuntimeTTL)) }
	expire()
	if _, err := r.snapshot(); err != nil {
		t.Fatalf("scan lost its Core when its context was canceled: %v", err)
	}
	release()
	release()
	expire()
	if _, err := r.snapshot(); err != core.ErrClosed {
		t.Fatalf("runtime still readable after both releases: %v", err)
	}
}

func TestArchivingColdRuntimeClearsColdMemos(t *testing.T) {
	f := newFixture(t, 0, nil)
	s, id := f.service, f.session.ID
	r, err := s.open(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.headTimes = map[string]sessionHeadTime{id: {head: "head"}}
	s.selections = map[string]configurationSelection{id: {configuration: "config"}}
	s.childSettings = map[string]subagentMetadata{id: {revision: 17}}
	s.mu.Unlock()
	s.evictIdleRuntimes(time.Now().Add(2 * idleRuntimeTTL))
	if _, err := r.snapshot(); err != core.ErrClosed {
		t.Fatalf("archiving fixture should already be cold: %v", err)
	}
	archive := true
	if err := s.SaveSessionPresentation(f.ctx, id, nil, nil, &archive, nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	_, head := s.headTimes[id]
	_, selection := s.selections[id]
	_, settings := s.childSettings[id]
	s.mu.Unlock()
	if head || selection || settings {
		t.Fatalf("archive left cold directory metadata: head=%v selection=%v settings=%v", head, selection, settings)
	}
}

func TestIdleRuntimeCapacityHonorsTwoMinuteGrace(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	s := f.service
	oldest, err := s.open(f.ctx, f.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	for range idleRuntimeLimit {
		created, err := s.CreateSession(f.ctx, f.agent.ID, "Recent runtime")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.open(f.ctx, created.ID); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Now()
	oldest.lastActive.Store(now.Add(-90 * time.Second).Sub(runtimeClockStart).Nanoseconds())
	s.evictIdleRuntimes(now)
	if _, err := oldest.snapshot(); err != nil {
		t.Fatalf("capacity eviction ignored the grace period: %v", err)
	}
	s.evictIdleRuntimes(now.Add(31 * time.Second))
	if _, err := oldest.snapshot(); err != core.ErrClosed {
		t.Fatalf("capacity eviction did not release the expired runtime: %v", err)
	}
}

func TestIdleRuntimeEvictsCompletedProcessAfterOutputIsDurable(t *testing.T) {
	f := newFixture(t, 0, func(context.Context, int, map[string]any) any { return textReply("done") })
	s, id := f.service, f.session.ID
	r, err := s.open(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	const executionID = "evicted-async-process"
	obs := r.registerObserver(executionID)
	obs.markAsync()
	_, sub, err := s.ObserveProcessOutput(f.ctx, id, executionID)
	if err != nil || sub == nil {
		t.Fatalf("live output subscription: %v, %v", sub, err)
	}
	defer sub.Close()
	const tail = "last line\n"
	obs.append([]byte(strings.Repeat("x", processPersistedOutputBytes) + tail))
	obs.markExited(7, nil)
	expire := func() { s.evictIdleRuntimes(time.Now().Add(2 * idleRuntimeTTL)) }
	expire()
	if _, err := r.snapshot(); err != nil {
		t.Fatalf("evicted before the output was closed: %v", err)
	}
	obs.closeOutput()
	eventually(t, f.ctx, func() bool {
		obs.mu.Lock()
		defer obs.mu.Unlock()
		return obs.persisted
	})
	expire()
	if _, err := r.snapshot(); err != nil {
		t.Fatalf("evicted while subscribed to process output: %v", err)
	}
	sub.Close()
	expire()
	if _, err := r.snapshot(); err != core.ErrClosed {
		t.Fatalf("completed, persisted process blocked eviction: %v", err)
	}
	cold, stream, err := s.ObserveProcessOutput(f.ctx, id, executionID)
	wantOutput := strings.Repeat("x", processPersistedOutputBytes-len(tail)) + tail
	if err != nil || stream != nil || cold.Running || cold.ExitCode == nil || *cold.ExitCode != 7 || !cold.Truncated || cold.Output != wantOutput {
		t.Fatalf("cold output lost data: bytes=%d, exit=%v, truncated=%v, err=%v", len(cold.Output), cold.ExitCode, cold.Truncated, err)
	}
}
