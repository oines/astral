//go:build !daemon

package host

import (
	"context"
	"encoding/json"
	"time"
)

// TryCloseIdle closes an idle workspace without interrupting accepted work.
// A false result leaves it running. On success the owner must arrange a wake
// by next (unless zero), then reopen with ResumeFromIdle. A connected device,
// live request, enabled IM connection or unfinished delivery pins its runtime.
// As with Close, the caller must not invoke this inside a session callback.
func (w *Workspace) TryCloseIdle(ctx context.Context) (next time.Time, closed bool, err error) {
	ctx, leave, err := w.enter(ctx)
	if err != nil {
		return time.Time{}, false, err
	}
	defer func() {
		leave()
		if closed {
			err = w.Close()
		}
	}()
	// Do not hold the admission lock while waiting for a worker or a SQL
	// connection. A concurrent request invalidates the inspection.
	w.mu.Lock()
	start := w.admissions
	w.mu.Unlock()
	if w.inFlight.Load() != 1 || (w.runtime.Hub != nil && w.runtime.Hub.RequiresRuntime()) {
		return
	}
	if w.runtime.Channels != nil {
		for _, kind := range []string{"connections", "bindings"} {
			rows, readErr := w.runtime.Store.List(ctx, kind)
			if readErr != nil {
				return time.Time{}, false, readErr
			}
			for _, row := range rows {
				var record struct{ Enabled bool }
				if err = json.Unmarshal(row.Data, &record); err != nil || record.Enabled {
					return
				}
			}
		}
		rows, readErr := w.runtime.Store.OutboxWork(ctx)
		if readErr != nil || len(rows) > 0 {
			return time.Time{}, false, readErr
		}
	}
	return w.runtime.Harness.TrySealIdle(ctx, func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.admissions != start || w.inFlight.Load() != 1 || w.life.Err() != nil || ctx.Err() != nil {
			return false
		}
		w.cancel()
		return true
	})
}
