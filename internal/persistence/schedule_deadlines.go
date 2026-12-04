package persistence

import (
	"context"
	"database/sql"
	"time"
)

// ScheduleDeadline requires immediate work when At is zero, either to
// resolve a pending claim or to recalculate a cron in the current timezone.
type ScheduleDeadline struct {
	ID string
	At time.Time
}

func (s *Store) ScheduleDeadlines(ctx context.Context, zone string) ([]ScheduleDeadline, error) {
	rows, err := s.readDB.QueryContext(ctx, `
		SELECT id, CASE WHEN needs_review THEN NULL ELSE next_run_at END
		FROM (
			SELECT id,
				COALESCE(json_type(data, '$.pending_delivery'), 'null') <> 'null'
					OR (json_extract(data, '$.timing.kind') = 'cron'
						AND COALESCE(json_extract(data, '$.calculated_timezone'), '') <> ?) AS needs_review,
				CASE WHEN json_extract(data, '$.enabled') THEN json_extract(data, '$.next_run_at') END AS next_run_at
			FROM documents WHERE kind = 'schedules'
		)
		WHERE needs_review OR next_run_at IS NOT NULL ORDER BY id`, zone)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var deadlines []ScheduleDeadline
	for rows.Next() {
		var deadline ScheduleDeadline
		var at sql.NullString
		if err := rows.Scan(&deadline.ID, &at); err != nil {
			return nil, err
		}
		if at.Valid {
			deadline.At, err = time.Parse(time.RFC3339Nano, at.String)
			if err != nil {
				return nil, err
			}
		}
		deadlines = append(deadlines, deadline)
	}
	return deadlines, rows.Err()
}
