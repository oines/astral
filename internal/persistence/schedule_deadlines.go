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
	var deadlines []ScheduleDeadline
	err := s.each(ctx, nil, s.queries.scheduleDeadlines, []any{zone}, func(row scanner) error {
		var deadline ScheduleDeadline
		var at sql.NullString
		if err := row.Scan(&deadline.ID, &at); err != nil {
			return err
		}
		if at.Valid {
			var err error
			deadline.At, err = time.Parse(time.RFC3339Nano, at.String)
			if err != nil {
				return err
			}
		}
		deadlines = append(deadlines, deadline)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return deadlines, nil
}
