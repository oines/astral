package modelusage

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

// An attempt normally contains references and adapter configuration. A failed
// attempt may include a large output. Retry only an indivisible record, never
// lift the bound for the rest of the scan.
func (s *Service) page(ctx context.Context, id, cursor string, limit int) (core.AttemptPage, error) {
	query := core.AttemptQuery{Reverse: true, Cursor: cursor, Limit: limit, MaxBytes: 1 << 20}
	for {
		page, err := s.reader.ScanAttempts(ctx, id, query)
		if errors.Is(err, core.ErrInvalid) {
			return core.AttemptPage{}, domain.Invalid("invalid usage cursor")
		}
		if errors.Is(err, core.ErrBudget) && query.MaxBytes < 16<<20 {
			query.MaxBytes *= 4
			query.Limit = 1
			continue
		}
		if err == nil && page.Next != "" && (page.Next == cursor || len(page.Attempts) == 0) {
			err = core.ErrCorrupt
		}
		return page, err
	}
}

type key struct {
	day, ref, purpose string
}

type rollup struct {
	head   string
	counts map[key]Counts
	hours  []hourCounts
}

// Only today's active hours are retained, across all models in the Session.
// Reverse scans usually continue in the most recently appended hour.
type hourCounts struct {
	hour int
	Counts
}

func (r *rollup) hour(n int) *Counts {
	for i := len(r.hours) - 1; i >= 0; i-- {
		if r.hours[i].hour == n {
			return &r.hours[i].Counts
		}
	}
	r.hours = append(r.hours, hourCounts{hour: n})
	return &r.hours[len(r.hours)-1].Counts
}

func usageOf(a *core.ModelAttempt) core.Usage {
	if a.Outcome == nil {
		return core.Usage{InputMissing: true, OutputMissing: true}
	}
	return normalize(a.Outcome.Usage)
}

func normalize(u core.Usage) core.Usage {
	if !u.Available {
		return core.Usage{InputMissing: true, OutputMissing: true}
	}
	u.InputMissing = u.InputMissing || u.InputTokens < 0
	u.OutputMissing = u.OutputMissing || u.OutputTokens < 0
	if u.InputMissing || u.CachedInputTokens != nil && (*u.CachedInputTokens < 0 || *u.CachedInputTokens > u.InputTokens) {
		u.CachedInputTokens = nil
	}
	return u
}

func (r *rollup) add(local time.Time, today, ref, purpose string, u core.Usage) {
	if r.counts == nil {
		r.counts = make(map[key]Counts)
	}
	if purpose == "generation" {
		purpose = ""
	}
	k := key{local.Format(time.DateOnly), ref, purpose}
	row := r.counts[k]
	row.add(u)
	r.counts[k] = row
	if k.day == today {
		r.hour(local.Hour()).add(u)
	}
}

func (c *Counts) add(u core.Usage) {
	c.Requests++
	if !u.InputMissing && !u.OutputMissing {
		c.ReportedRequests++
	}
	if !u.InputMissing {
		c.InputTokens += int64(u.InputTokens)
	}
	if !u.OutputMissing {
		c.OutputTokens += int64(u.OutputTokens)
	}
	if u.CachedInputTokens != nil {
		c.CacheKnownInputTokens += int64(u.InputTokens)
		c.CachedInputTokens += int64(*u.CachedInputTokens)
	}
}

func (c *Counts) merge(b Counts) {
	c.Requests += b.Requests
	c.ReportedRequests += b.ReportedRequests
	c.InputTokens += b.InputTokens
	c.OutputTokens += b.OutputTokens
	c.CachedInputTokens += b.CachedInputTokens
	c.CacheKnownInputTokens += b.CacheKnownInputTokens
}

func (s *Service) aggregate(ctx context.Context, period window, today, id string, previous rollup) (rollup, error) {
	result := rollup{}
	// Probe the most recent attempt first. Cold Sessions outside the range
	// and unchanged Sessions need one record, regardless of history size.
	cursor, limit := "", 1
	for {
		page, err := s.page(ctx, id, cursor, limit)
		if err != nil {
			return rollup{}, err
		}
		if cursor == "" && page.Next != "" && len(page.Attempts) > 0 {
			// Single-record Sessions never need additional pages. Caching
			// them would retain a map without avoiding a single read.
			result.head = page.Attempts[0].ID
		}
		for i := range page.Attempts {
			a := &page.Attempts[i]
			if a.ID == previous.head && previous.head != "" {
				if result.counts == nil {
					return previous, nil
				}
				for k, prior := range previous.counts {
					row := result.counts[k]
					row.merge(prior)
					result.counts[k] = row
				}
				for _, prior := range previous.hours {
					result.hour(prior.hour).merge(prior.Counts)
				}
				return result, nil
			}
			if a.StartedAt.Before(period.start) {
				return result, nil
			}
			if !a.StartedAt.Before(period.end) {
				result.head = ""
				continue
			}
			if a.Outcome == nil {
				result.head = ""
			}
			result.add(a.StartedAt.In(period.start.Location()), today, a.Input.Model.ID, a.Purpose, usageOf(a))
		}
		if page.Next == "" {
			return result, nil
		}
		cursor, limit = page.Next, 128
	}
}

func (r rollup) appendBuckets(ctx context.Context, store *persistence.Store, profiles catalog, id string, out []Bucket) []Bucket {
	// Different revisions of the same profile within a day can share a
	// bucket only while they refer to the same actual model and provider.
	type identity struct{ day, id, model, provider, purpose string }
	indices := make(map[identity]int)
	for k, counts := range r.counts {
		p := profiles.profile(ctx, store, k.ref)
		key := identity{k.day, p.ProfileID, p.ModelID, p.ProviderID, k.purpose}
		var estimate *float64
		if counts.ReportedRequests == counts.Requests {
			estimate = p.Estimate(counts.InputTokens, counts.OutputTokens)
		}
		if ix, ok := indices[key]; ok {
			out[ix].merge(counts)
			if estimate == nil || out[ix].EstimatedCost == nil {
				out[ix].EstimatedCost = nil
			} else {
				out[ix].EstimatedCost = p.Estimate(out[ix].InputTokens, out[ix].OutputTokens)
			}
			continue
		}
		indices[key] = len(out)
		out = append(out, Bucket{Day: k.day, SessionID: id, Purpose: k.purpose, ProfileID: p.ProfileID, ProviderID: p.ProviderID, ModelID: p.ModelID, Counts: counts, EstimatedCost: estimate})
	}
	return out
}

func compareSession(a, b Session) int { return strings.Compare(a.ID, b.ID) }
func compareBucket(a, b Bucket) int {
	return cmp.Or(strings.Compare(a.Day, b.Day), strings.Compare(a.SessionID, b.SessionID), strings.Compare(a.ProfileID, b.ProfileID), strings.Compare(a.ModelID, b.ModelID), strings.Compare(a.ProviderID, b.ProviderID), strings.Compare(a.Purpose, b.Purpose))
}

type Query struct {
	Days                   int
	Day, ProfileID, Cursor string
	ModelID, ProviderID    *string
	Limit                  int
}

func (s *Service) Timeline(ctx context.Context, id string, q Query) (Page, error) {
	period, err := s.period(ctx, q.Days)
	if err != nil {
		return Page{}, err
	}
	zone := period.start.Location()
	if q.Day != "" {
		start, err := time.ParseInLocation(time.DateOnly, q.Day, zone)
		if err != nil || start.Before(period.start) || !start.Before(period.end) {
			return Page{}, domain.Invalid("choose a day within the time range")
		}
		period = window{start, start.AddDate(0, 0, 1)}
	}
	err = s.store.View(ctx, func(tx *persistence.ReadTx) error {
		var record domain.Session
		if err := tx.Get(ctx, "sessions", id, &record); err != nil {
			return err
		}
		if err := persistence.CheckSessionAccess(ctx, record, tx); err != nil {
			return err
		}
		return tx.RequireActiveAgent(ctx, record.AgentID)
	})
	if err != nil {
		return Page{}, err
	}
	if q.Limit < 1 || q.Limit > 100 {
		q.Limit = 50
	}
	profiles := catalog{}
	output := Page{Items: []Request{}}
	cursor := q.Cursor
	for {
		remaining := q.Limit - len(output.Items)
		limit := remaining
		// Sparse filters can leave just one match to find among thousands
		// of attempts. After the first page, a non-empty cursor anchors a
		// stable prefix even when a new attempt starts during this query.
		if cursor != "" && (q.Day != "" || q.ProfileID != "" || q.ProviderID != nil || q.ModelID != nil) {
			limit = max(limit, 32)
		}
		page, err := s.page(ctx, id, cursor, limit)
		if errors.Is(err, core.ErrNotFound) {
			return output, nil
		}
		if err != nil {
			return Page{}, err
		}
		for i := range page.Attempts {
			a := &page.Attempts[i]
			if a.StartedAt.Before(period.start) {
				return output, nil
			}
			if !a.StartedAt.Before(period.end) {
				continue
			}
			profile := profiles.profile(ctx, s.store, a.Input.Model.ID)
			if q.ProfileID != "" && q.ProfileID != profile.ProfileID ||
				q.ModelID != nil && *q.ModelID != profile.ModelID ||
				q.ProviderID != nil && *q.ProviderID != profile.ProviderID {
				continue
			}
			u := usageOf(a)
			item := Request{
				ID: a.ID, StartedAt: a.StartedAt.In(zone), Purpose: a.Purpose, Status: "pending",
				ProfileID: profile.ProfileID, ModelID: profile.ModelID, ProviderID: profile.ProviderID,
				Reported: !u.InputMissing && !u.OutputMissing,
			}
			if a.Outcome != nil {
				item.Status, item.EntryID = a.Outcome.Status, a.Outcome.EntryID
			}
			if !u.InputMissing {
				item.InputTokens = new(u.InputTokens)
			}
			if !u.OutputMissing {
				item.OutputTokens = new(u.OutputTokens)
			}
			item.CachedInputTokens = u.CachedInputTokens
			output.Items = append(output.Items, item)
			if len(output.Items) == q.Limit && i+1 < len(page.Attempts) {
				// The extra rows were read only to search efficiently. Ask the
				// store for its opaque cursor after the last returned item.
				prefix, err := s.page(ctx, id, cursor, i+1)
				if err != nil {
					return Page{}, err
				}
				if len(prefix.Attempts) != i+1 || prefix.Attempts[i].ID != item.ID {
					return Page{}, domain.Conflict("Request history changed. Reload the usage timeline.")
				}
				output.Next = prefix.Next
				return output, ctx.Err()
			}
		}
		if page.Next == "" || len(output.Items) == q.Limit {
			output.Next = page.Next
			return output, ctx.Err()
		}
		cursor = page.Next
	}
}
