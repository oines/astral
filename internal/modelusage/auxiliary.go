package modelusage

import (
	"context"
	"time"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/modelbridge"
	"github.com/oines/astral/internal/persistence"
)

// Recorder has no dependency on the HTTP service, its cache or its scan lock.
type Recorder struct{ Store *persistence.Store }

func (r Recorder) Record(ctx context.Context, u modelbridge.AuxiliaryUsage) error {
	system := u.Purpose == modelbridge.PurposeModelVerification
	if u.StartedAt.IsZero() || u.ProfileID == "" || u.ModelID == "" || u.ProviderID == "" || u.Purpose == "" ||
		(u.SessionID == "") != system || (u.AgentID == "") != system {
		return domain.Invalid("invalid auxiliary usage metadata")
	}
	// Modern timezones include quarter-hour offsets. Keep the counts
	// regroupable by local hour after the installation changes timezone.
	start := u.StartedAt.UTC().Truncate(15 * time.Minute)
	source := persistence.AuxiliarySource{AgentID: u.AgentID, SessionID: u.SessionID, ProfileID: u.ProfileID, ModelID: u.ModelID, ProviderID: u.ProviderID, Purpose: string(u.Purpose)}
	var counts Counts
	counts.add(normalize(u.Usage))
	// Cancellation can race a billable response. Bound the extra wait even
	// when the provider's original deadline has already expired.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 250*time.Millisecond)
	defer cancel()
	return r.Store.AddAuxiliaryUsage(ctx, start, source, domain.TokenCounts(counts))
}

// A Probe can finish without advancing the Core attempt cursor. Merge into
// the response, never into the cached Core rollup.
func (s *Service) appendAuxiliary(ctx context.Context, period window, sessions map[string]domain.Session, out *Overview, include func(id, root string)) error {
	type daily struct {
		day string
		persistence.AuxiliarySource
	}
	indices := make(map[daily]int)
	today := out.Days[len(out.Days)-1]
	return s.store.ScanAuxiliaryUsage(ctx, period.start, period.end, func(start time.Time, record persistence.AuxiliarySource, raw domain.TokenCounts) {
		counts := Counts(raw)
		if record.SessionID != "" {
			session, ok := sessions[record.SessionID]
			if !ok || session.AgentID != record.AgentID {
				return
			}
			root := rootOf(sessions, session)
			if root == "" {
				out.Partial = true
				return
			}
			include(root, root)
			include(record.SessionID, root)
		}
		local := start.In(period.start.Location())
		k := daily{local.Format(time.DateOnly), record}
		if k.day == today {
			out.TodayHours[local.Hour()].merge(counts)
		}
		if index, ok := indices[k]; ok {
			out.Buckets[index].merge(counts)
		} else {
			indices[k] = len(out.Buckets)
			out.Buckets = append(out.Buckets, Bucket{Day: k.day, SessionID: record.SessionID, Purpose: record.Purpose,
				ProfileID: record.ProfileID, ModelID: record.ModelID, ProviderID: record.ProviderID, Counts: counts})
		}
	})
}
