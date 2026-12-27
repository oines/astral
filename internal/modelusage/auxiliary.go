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

func (r Recorder) Record(_ context.Context, u modelbridge.AuxiliaryUsage) error {
	system := u.Purpose == modelbridge.PurposeModelVerification || u.Purpose == modelbridge.PurposeDirect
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
	// A cancelled request may still report billable usage. Only copy its
	// counters and identity, never its context or provider response.
	return r.Store.QueueAuxiliaryUsage(start, source, domain.TokenCounts(counts))
}

// A Probe can finish without advancing the Core attempt cursor. Merge into
// the response, never into the cached Core rollup.
func (s *Service) appendAuxiliary(ctx context.Context, period window, sessions map[string]domain.Session, today string, out *Overview, addBucket func(bucketKey, Counts)) error {
	return s.store.ScanAuxiliaryUsage(ctx, period.start, period.end, func(start time.Time, record persistence.AuxiliarySource, raw domain.TokenCounts) {
		counts := Counts(raw)
		if record.SessionID != "" {
			session, ok := sessions[record.SessionID]
			if !ok || session.AgentID != record.AgentID {
				return
			}
		}
		local := start.In(period.start.Location())
		day := local.Format(time.DateOnly)
		if day == today {
			out.TodayHours[local.Hour()].merge(counts)
		}
		addBucket(bucketKey{
			day: day, agentID: record.AgentID,
			profileID: record.ProfileID, modelID: record.ModelID, providerID: record.ProviderID,
		}, counts)
	})
}
