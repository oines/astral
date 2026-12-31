package persistence

import "context"

// SessionGroupMembers reads only the records a group removal will edit.
func (tx *Tx) SessionGroupMembers(ctx context.Context, agent, group string) ([]Record, error) {
	query := `SELECT id, revision, data FROM documents WHERE kind='sessions' AND json_extract(data,'$.agent_id')=? AND json_extract(data,'$.group_id')=?`
	if tx.store.postgres != nil {
		query = `SELECT id,revision,data FROM astral_host.documents WHERE namespace_key=astral_host.scope() AND kind='sessions' AND astral_host.fields(data)->>'agent_id'=$1 AND astral_host.fields(data)->>'group_id'=$2`
	}
	return tx.store.documents(ctx, tx.tx, query, agent, group)
}
