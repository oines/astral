package persistence

import (
	"context"
	"encoding/json"
	"time"

	"github.com/oines/astral/internal/domain"
)

func (tx *Tx) eraseWork(ctx context.Context, agentID, id string, revision int64, now time.Time) (domain.WorkNode, error) {
	w := tx.store.workSQL()
	key := ChangeKey{Kind: WorkGraphKind, ID: agentID}
	// Preserve incoming references as evidence of a missing target. Never
	// rewrite someone else's decision to imply the reference did not exist.
	refs, members, nodes := w.refs, w.members, w.nodes
	if !w.pg {
		// A revision-key scan would revisit the whole Bot for each item.
		refs += " INDEXED BY work_inputs_of"
		members += " INDEXED BY work_members_of"
		nodes += " INDEXED BY work_versions"
	}
	for _, table := range []string{refs, members, w.deps, nodes} {
		if _, err := tx.execKey(ctx, key, "DELETE FROM "+table+" WHERE "+w.scope("")+"agent_id=$1 AND id=$2", agentID, id); err != nil {
			return domain.WorkNode{}, err
		}
	}
	n := domain.WorkNode{ID: id, Action: "purge", Revision: revision, DeletedAt: &now, UpdatedAt: now, ObservedAt: now}
	raw, err := json.Marshal(n)
	if err != nil {
		return n, err
	}
	_, err = tx.execKey(ctx, key, "INSERT INTO "+w.nodes+
		" (agent_id,id,revision,deleted,archived,pinned,session_id,created_ns,data) VALUES ($1,$2,$3,2,0,0,'',0,$4)", agentID, id, revision, raw)
	return n, err
}

// Erase all versions that contain material from a deleted session. Source
// IDs and workspace scope come from the dependency index, never the client.
func (tx *Tx) purgeSessionWork(ctx context.Context, sessionID string) error {
	if err := tx.DeleteMaintenance(ctx, workScanKind, sessionID); err != nil {
		return err
	}
	w := tx.store.workSQL()
	query := "SELECT d.agent_id,d.id,CASE WHEN n.id IS NULL THEN 0 ELSE 1 END FROM " + w.deps + " d LEFT JOIN " +
		w.nodes + " n ON " + w.scope("n") + "n.agent_id=d.agent_id AND n.id=d.id AND n.superseded=0 WHERE " +
		w.scope("d") + "d.session_id=$1 ORDER BY d.agent_id,d.id LIMIT 256"
	type target struct {
		agent, id string
		isNode    int
	}
	now := time.Now().UTC()
	var head int64
	var bot string
	for {
		var items []target
		err := tx.store.each(ctx, tx.tx, query, []any{sessionID}, func(r scanner) error {
			var row target
			if err := r.Scan(&row.agent, &row.id, &row.isNode); err != nil {
				return err
			}
			items = append(items, row)
			return nil
		})
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.isNode == 1 {
				if bot != item.agent {
					bot = item.agent
					head, err = tx.WorkHead(ctx, bot)
					if err != nil {
						return err
					}
				}
				head++
				if _, err = tx.eraseWork(ctx, bot, item.id, head, now); err != nil {
					return err
				}
			} else {
				for _, table := range []string{w.refs, w.deps, w.sources} {
					if _, err = tx.execKey(ctx, ChangeKey{Kind: WorkGraphKind, ID: item.agent},
						"DELETE FROM "+table+" WHERE "+w.scope("")+"agent_id=$1 AND id=$2", item.agent, item.id); err != nil {
						return err
					}
				}
			}
		}
		if len(items) < 256 {
			return nil
		}
	}
}

func (tx *Tx) purgeAgentWork(ctx context.Context, agentID string) error {
	delete(tx.workSequences, agentID)
	if err := tx.DeleteMaintenance(ctx, workSequenceKind, agentID); err != nil {
		return err
	}
	w := tx.store.workSQL()
	for _, table := range []string{w.refs, w.members, w.deps, w.sources, w.receipts, w.nodes} {
		_, err := tx.execKey(ctx, ChangeKey{Kind: WorkGraphKind, ID: agentID}, "DELETE FROM "+table+" WHERE "+w.scope("")+"agent_id=$1", agentID)
		if err != nil {
			return err
		}
	}
	return nil
}
