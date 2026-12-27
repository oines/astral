package recall

import (
	"context"

	"github.com/oines/astral/internal/domain"
)

// DeleteAgent completes the snapshot cleanup after DeleteSession has erased
// each owned Rollout projection. Empty-result snapshots have no Session link,
// so they must be removed by Agent ownership as well. Snapshot publication
// rechecks the durable Host intent under the same publication lock.
func (s *Service) DeleteAgent(ctx context.Context, id string) error {
	var agent domain.Agent
	if err := s.store.Get(ctx, "agents", id, &agent); err != nil {
		if !domain.IsMissing(err) {
			return err
		}
	} else if !agent.Deletion {
		return domain.Conflict("Bot deletion intent is missing")
	}
	db, release, err := s.acquireIndex(ctx, false)
	if err != nil || db == nil {
		return err
	}
	defer release()
	s.snapshots.Lock()
	defer s.snapshots.Unlock()
	_, err = db.ExecContext(ctx, "DELETE FROM snapshots WHERE agent_id=?", id)
	return err
}

// DeleteSession erases its Rollout projection and invalidates snapshots whose
// frozen heads depended on it, including legacy shared-history branches.
func (s *Service) DeleteSession(ctx context.Context, id, rollout string) error {
	db, release, err := s.acquireIndex(ctx, false)
	if err != nil || db == nil {
		return err
	}
	defer release()
	if rollout != "" {
		unlock, err := s.rollouts.Lock(ctx, rollout)
		if err != nil {
			return err
		}
		defer unlock()
	}
	s.snapshots.Lock()
	defer s.snapshots.Unlock()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `DELETE FROM snapshots
 WHERE id IN (SELECT snapshot_id FROM snapshot_sessions WHERE session_id=?)
 OR (kind='search' AND ?<>'' AND id IN (SELECT snapshot_id FROM snapshot_sessions WHERE rollout_id=?))`, id, rollout, rollout); err != nil {
		return err
	}
	if rollout != "" {
		s.invalidateRolloutHeads(rollout)
		if _, err = tx.ExecContext(ctx, "DELETE FROM blocks_fts WHERE rowid IN (SELECT id FROM blocks WHERE rollout_id=?)", rollout); err != nil {
			return err
		}
		for _, table := range []string{"blocks", "entries", "rollout_meta", "catalog_heads"} {
			if _, err = tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE rollout_id=?", rollout); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if rollout != "" {
		s.invalidateRolloutHeads(rollout)
	}
	return nil
}
