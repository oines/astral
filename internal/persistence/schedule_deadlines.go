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
	rows, err := s.readDB.QueryContext(ctx, s.queries.scheduleDeadlines, zone)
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
