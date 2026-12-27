package persistence

import (
	"context"
	"encoding/json"
	"strconv"

	"github.com/oines/astral/internal/domain"
)

// SubagentActivityHeads returns one latest journal fact per direct child and
// the corresponding cursor from the same snapshot. Resume only needs these
// identities and this cursor, never a replay of the earlier transitions.
func (s *Store) SubagentActivityHeads(ctx context.Context, parent string) (domain.SubagentActivityPage, error) {
	page := domain.SubagentActivityPage{Cursor: "0"}
	err := s.each(ctx, nil, s.queries.activityHeads, []any{SubagentActivityKind, parent, SubagentActivityKind, parent}, func(row scanner) error {
		var revision uint64
		var raw []byte
		if err := row.Scan(&revision, &raw); err != nil {
			return err
		}
		var record struct {
			Activity domain.SubagentActivity `json:"activity"`
		}
		if err := json.Unmarshal(raw, &record); err != nil {
			return err
		}
		page.Activities = append(page.Activities, record.Activity)
		page.Cursor = strconv.FormatUint(revision, 10)
		return nil
	})
	return page, err
}

// DirectSubagentIDs reads the current association records, including children
// which have been registered but have not yet written a Run to the journal.
func (s *Store) DirectSubagentIDs(ctx context.Context, parent, botID string) ([]string, error) {
	var ids []string
	err := s.each(ctx, nil, s.queries.directSubagentIDs, []any{parent, botID}, func(row scanner) error {
		var id string
		if err := row.Scan(&id); err != nil {
			return err
		}
		ids = append(ids, id)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ids, nil
}
