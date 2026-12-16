package modelusage

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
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
	day, ref string
}

type rollup struct {
	head   string
	counts map[key]Counts
	hours  *[24]Counts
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

func (r *rollup) add(local time.Time, today, ref string, u core.Usage) {
	if r.counts == nil {
		r.counts = make(map[key]Counts)
	}
	k := key{local.Format(time.DateOnly), ref}
	row := r.counts[k]
	row.add(u)
	r.counts[k] = row
	if k.day == today {
		if r.hours == nil {
			r.hours = new([24]Counts)
		}
		r.hours[local.Hour()].add(u)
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
	(*domain.TokenCounts)(c).Merge(domain.TokenCounts(b))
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
		if cursor == "" && len(page.Attempts) > 0 {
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
				if previous.hours != nil {
					if result.hours == nil {
						copied := *previous.hours
						result.hours = &copied
					} else {
						for hour := range result.hours {
							result.hours[hour].merge(previous.hours[hour])
						}
					}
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
			result.add(a.StartedAt.In(period.start.Location()), today, a.Input.Model.ID, usageOf(a))
		}
		if page.Next == "" {
			return result, nil
		}
		cursor, limit = page.Next, 128
	}
}

func compareBucket(a, b Bucket) int {
	return cmp.Or(
		strings.Compare(a.Day, b.Day),
		strings.Compare(a.AgentID, b.AgentID),
		strings.Compare(a.ProfileID, b.ProfileID),
		strings.Compare(a.ModelID, b.ModelID),
		strings.Compare(a.ProviderID, b.ProviderID),
	)
}
