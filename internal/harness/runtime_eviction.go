package harness

import (
	"context"
	"log/slog"
	"slices"
	"time"

	core "github.com/oines/astral-core"
)

const (
	idleRuntimeLimit = 16
	idleRuntimeTTL   = 10 * time.Minute
	idleRuntimeGrace = 2 * time.Minute
)

var runtimeClockStart = time.Now()

func (r *runtime) touch() {
	r.lastActive.Store(time.Since(runtimeClockStart).Nanoseconds())
}

func (r *runtime) releaseRuntime() {
	r.touch()
	r.runtimeUsers.Add(-1)
}

func (s *Service) acquireCachedRuntime(id string) *runtime {
	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.runtimes[id]
	if r != nil {
		r.touch()
		r.runtimeUsers.Add(1)
	}
	return r
}

func (s *Service) reapIdleRuntimes() {
	defer close(s.reaperDone)
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-timer.C:
			s.evictIdleRuntimes(now)
		}
	}
}

func (s *Service) evictIdleRuntimes(now time.Time) {
	elapsed := now.Sub(runtimeClockStart)
	old, cold := (elapsed - idleRuntimeTTL).Nanoseconds(), (elapsed - idleRuntimeGrace).Nanoseconds()
	type candidate struct {
		runtime *runtime
		last    int64
	}
	var candidates []candidate
	s.mu.Lock()
	for _, r := range s.runtimes {
		if last := r.lastActive.Load(); last <= old || len(s.runtimes) > idleRuntimeLimit && last <= cold {
			candidates = append(candidates, candidate{r, last})
		}
	}
	s.mu.Unlock()
	slices.SortFunc(candidates, func(left, right candidate) int {
		switch {
		case left.last < right.last:
			return -1
		case left.last > right.last:
			return 1
		default:
			return 0
		}
	})
	for _, candidate := range candidates {
		r := candidate.runtime
		if !r.mu.TryLock() {
			continue
		}
		evicted := r.eligibleForEviction() && s.detachIdleRuntime(r, old, cold)
		if evicted {
			r.retire()
		}
		r.mu.Unlock()
		if evicted {
			ctx, cancel := context.WithTimeout(context.WithoutCancel(s.ctx), 5*time.Second)
			if err := r.closeCore(ctx); err != nil {
				slog.Warn("close idle Session", "session_id", r.id, "error", err)
			}
			if r.tools != nil {
				if err := r.tools.Close(ctx); err != nil {
					slog.Warn("close idle Session tools", "session_id", r.id, "error", err)
				}
			}
			cancel()
		}
	}
}

func (r *runtime) eligibleForEviction() bool {
	select {
	case <-r.ready:
	default:
		return false
	}
	if r.openErr != nil || r.runtimeUsers.Load() != 0 || len(r.passiveInputs) != 0 || r.compacting.Load() > 0 || r.activateAfterMaintenance.Load() || r.acpRun.Load() != nil {
		return false
	}
	if r.titleDone != nil {
		select {
		case <-r.titleDone:
		default:
			return false
		}
	}
	if r.hasActiveProcessObservers() {
		return false
	}
	s := r.service
	s.mcpMu.Lock()
	mounted := s.mcpMounts[r.prefixSourceID()] != nil
	s.mcpMu.Unlock()
	s.modelFallbackMu.Lock()
	_, probing := s.modelFallbackProbes[r.id]
	s.modelFallbackMu.Unlock()
	if mounted || probing {
		return false
	}
	snapshot, err := r.snapshot()
	return err == nil && !snapshot.Running && !snapshot.Maintenance && !snapshot.Stopping &&
		snapshot.State.PendingInputs[core.InputSteer]+snapshot.State.PendingInputs[core.InputFollowUp]+snapshot.State.PendingInputs[core.InputContext] == 0
}

func (s *Service) detachIdleRuntime(r *runtime, old, cold int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.runtimes[r.id] != r || r.runtimeUsers.Load() != 0 {
		return false
	}
	if last := r.lastActive.Load(); last > old && (last > cold || len(s.runtimes) <= idleRuntimeLimit) {
		return false
	}
	delete(s.runtimes, r.id)
	return true
}
