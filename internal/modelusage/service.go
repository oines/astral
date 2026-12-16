package modelusage

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	core "github.com/oines/astral-core"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/timezone"
)

// Only the public attempt page reader is needed. Never open a Session or
// reconstruct a prompt to render the usage views.
type attemptReader interface {
	ScanAttempts(context.Context, string, core.AttemptQuery) (core.AttemptPage, error)
}

type Service struct {
	store  *persistence.Store
	reader attemptReader
	zone   *timezone.Service
	now    func() time.Time

	// Dashboard scans are serialized separately from all execution paths.
	// This also bounds peak allocations for concurrent refreshes.
	scan   chan struct{}
	cached map[string]rollup
	window window
}

func New(store *persistence.Store, reader attemptReader, zone *timezone.Service) *Service {
	return &Service{store: store, reader: reader, zone: zone, now: time.Now, scan: make(chan struct{}, 1)}
}

type window struct {
	firstDate  time.Time // civil date carried in UTC for calendar arithmetic
	start, end time.Time
}

func calendarWindow(first time.Time, days int, zone *time.Location) window {
	return window{
		firstDate: first,
		start:     dayStart(first, zone),
		end:       dayStart(first.AddDate(0, 0, days), zone),
	}
}

// Start with the offset before the requested date so a repeated midnight
// resolves to its first occurrence. If midnight was skipped, the new zone
// starts at the first representable time of that day.
func dayStart(date time.Time, zone *time.Location) time.Time {
	_, before := date.Add(-24 * time.Hour).In(zone).Zone()
	start := date.Add(-time.Duration(before) * time.Second).In(zone)
	_, offset := start.Zone()
	if offset == before {
		return start
	}
	transition, _ := start.ZoneBounds()
	midnight := date.Add(-time.Duration(offset) * time.Second).In(zone)
	if midnight.Before(transition) {
		return transition
	}
	return midnight
}

func (s *Service) period(ctx context.Context, days int) (window, error) {
	if _, scoped := persistence.CurrentSessionScope(ctx); scoped {
		return window{}, domain.Forbidden("Model usage is available only to the owner.")
	}
	zone, err := s.zone.Location(ctx)
	if err != nil {
		return window{}, err
	}
	y, m, d := s.now().In(zone).Date()
	first := time.Date(y, m, d-days+1, 0, 0, 0, 0, time.UTC)
	return calendarWindow(first, days, zone), nil
}

// The directory snapshot is short-lived. The potentially slow Core reads below
// do not hold a Host transaction, hydrate transcripts, or observe live streams.
func (s *Service) directory(ctx context.Context) (map[string]domain.Session, error) {
	var sessions map[string]domain.Session
	err := s.store.View(ctx, func(tx *persistence.ReadTx) error {
		rows, err := tx.List(ctx, "sessions")
		if err != nil {
			return err
		}
		sessions = make(map[string]domain.Session, len(rows))
		active := make(map[string]bool)
		for _, row := range rows {
			var record domain.Session
			if err := json.Unmarshal(row.Data, &record); err != nil {
				return err
			}
			if record.Deletion != nil {
				continue
			}
			if _, seen := active[record.AgentID]; !seen {
				err := tx.RequireActiveAgent(ctx, record.AgentID)
				if err != nil && !domain.IsMissing(err) {
					return err
				}
				active[record.AgentID] = err == nil
			}
			if active[record.AgentID] {
				sessions[record.ID] = record
			}
		}
		return nil
	})
	return sessions, err
}

func rootOf(sessions map[string]domain.Session, item domain.Session) string {
	// A Fork's ParentSessionID is deliberately not a delegation relationship.
	for depth := 0; item.SubagentParentID != ""; depth++ {
		parent, ok := sessions[item.SubagentParentID]
		if !ok || parent.AgentID != item.AgentID || depth >= len(sessions) {
			return ""
		}
		item = parent
	}
	return item.ID
}

type catalog map[string]modelbridge.UsageProfile

func (c catalog) profile(ctx context.Context, store *persistence.Store, ref string) modelbridge.UsageProfile {
	if p, ok := c[ref]; ok {
		return p
	}
	p := (&modelbridge.Bridge{Store: store}).UsageProfile(ctx, ref)
	c[ref] = p
	return p
}

// A cached rollup stores only compact counts. Prices and Session names always
// come from the current request. No background scanner or execution hook.
const maxCachedBuckets = 16_384

func (s *Service) Overview(ctx context.Context, days int) (Overview, error) {
	select {
	case s.scan <- struct{}{}:
		defer func() { <-s.scan }()
	case <-ctx.Done():
		return Overview{}, ctx.Err()
	}
	period, err := s.period(ctx, days)
	if err != nil {
		return Overview{}, err
	}
	records, err := s.directory(ctx)
	if err != nil {
		return Overview{}, err
	}
	result := Overview{
		Timezone: period.start.Location().String(), NextDayAt: period.end, Days: make([]string, days),
		TodayHours: make([]Counts, 24), Sessions: []Session{}, Buckets: []Bucket{},
	}
	for i := range result.Days {
		result.Days[i] = period.firstDate.AddDate(0, 0, i).Format(time.DateOnly)
	}
	if s.window != period {
		s.cached = nil
	}
	next := map[string]rollup{}
	available := maxCachedBuckets
	profiles := catalog{}
	included := map[string]bool{}
	include := func(id, root string) {
		if !included[id] {
			record := records[id]
			result.Sessions = append(result.Sessions, Session{ID: id, RootID: root, AgentID: record.AgentID, Title: record.Title})
			included[id] = true
		}
	}
	if err := s.appendAuxiliary(ctx, period, records, &result, include); err != nil {
		if ctx.Err() != nil {
			return Overview{}, ctx.Err()
		}
		result.Partial = true
	}
	for id, record := range records {
		if err := ctx.Err(); err != nil {
			return Overview{}, err
		}
		root := rootOf(records, record)
		if root == "" {
			result.Partial = true
			continue
		}
		old := s.cached[id]
		row, err := s.aggregate(ctx, period, result.Days[days-1], id, old)
		if err != nil {
			// A freshly created Host session can have no Core data yet.
			if !errors.Is(err, core.ErrNotFound) {
				result.Partial = true
			}
			continue
		}
		if len(row.counts) == 0 {
			continue
		}
		include(root, root)
		include(id, root)
		for _, h := range row.hours {
			result.TodayHours[h.hour].merge(h.Counts)
		}
		result.Buckets = row.appendBuckets(ctx, s.store, profiles, id, result.Buckets)
		if row.head == "" {
			// The latest attempt is still mutable. Keep the last settled prefix.
			row = old
		}
		if cost := len(row.counts) + len(row.hours); cost > 0 && cost <= available {
			next[id] = row
			available -= cost
		}
	}
	if err := ctx.Err(); err != nil {
		return Overview{}, err
	}
	s.cached, s.window = next, period
	slices.SortFunc(result.Sessions, compareSession)
	slices.SortFunc(result.Buckets, compareBucket)
	return result, nil
}
