package harness

import (
	"context"
	"time"
)

// TrySealIdle asks the owner to close admission at the final idle check.
// Never hold Service.mu while testing a runtime:
// an admitted tool or a fallback probe may need it to finish.
func (s *Service) TrySealIdle(ctx context.Context, stop func() bool) (time.Time, bool, error) {
	if s.WakeEndpoints != nil && s.WakeEndpoints.Pending() {
		return time.Time{}, false, nil
	}
	s.mu.Lock()
	revision := s.DirectoryRevision()
	all := make([]*runtime, 0, len(s.runtimes))
	for _, r := range s.runtimes {
		all = append(all, r)
	}
	s.mu.Unlock()
	for _, r := range all {
		if !r.mu.TryLock() {
			return time.Time{}, false, nil
		}
		idle := r.eligibleForEviction()
		r.mu.Unlock()
		if !idle {
			return time.Time{}, false, nil
		}
	}
	if s.options.Services.Subagents || s.options.Services.Channels {
		answer := make(chan bool, 1)
		select {
		case s.subagentIdle <- answer:
			if !<-answer {
				return time.Time{}, false, nil
			}
		default:
			return time.Time{}, false, nil
		}
	}
	for _, kind := range []string{modelFallbackKind, agentModelPriorityChangeKind, subagentModelChangeKind} {
		tasks, err := s.Store.PendingMaintenance(ctx, kind)
		if err != nil || len(tasks) != 0 {
			return time.Time{}, false, err
		}
	}
	seal := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.ctx.Err() != nil || s.closed || revision != s.DirectoryRevision() || len(all) != len(s.runtimes) {
			return false
		}
		for _, r := range all {
			if s.runtimes[r.id] != r || r.runtimeUsers.Load() != 0 {
				return false
			}
		}
		if !stop() {
			return false
		}
		s.closed = true
		return true
	}
	if s.Schedules != nil {
		return s.Schedules.TrySuspend(ctx, seal)
	}
	if ctx.Err() != nil {
		return time.Time{}, false, ctx.Err()
	}
	return time.Time{}, seal(), nil
}
