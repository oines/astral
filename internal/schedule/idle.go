package schedule

import (
	"context"
	"time"
)

// TrySuspend excludes dispatch from the last deadline read through the
// owner's admission seal. A failed attempt leaves all timers untouched.
func (s *Service) TrySuspend(ctx context.Context, seal func() bool) (time.Time, bool, error) {
	if !s.dispatchGate.TryLock() {
		return time.Time{}, false, nil
	}
	defer s.dispatchGate.Unlock()
	deadlines, err := s.deadlines(ctx)
	if err != nil {
		return time.Time{}, false, err
	}
	var next time.Time
	for _, d := range deadlines {
		// A pending claim or zone change requires reconciliation first.
		if d.At.IsZero() {
			return time.Time{}, false, nil
		}
		if next.IsZero() || d.At.Before(next) {
			next = d.At
		}
	}
	if ctx.Err() != nil {
		return time.Time{}, false, ctx.Err()
	}
	if !next.IsZero() && !next.After(s.now()) {
		return time.Time{}, false, nil
	}
	if !seal() {
		return time.Time{}, false, nil
	}
	s.suspended = true
	return next, true, nil
}
