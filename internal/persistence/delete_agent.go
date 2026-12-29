package persistence

import (
	"context"
	"encoding/json"

	"github.com/oines/astral/internal/domain"
)

// PurgeSessionDeliveries removes routes after Core and Recall have been erased.
func (tx *Tx) PurgeSessionDeliveries(ctx context.Context, id string) error {
	if err := tx.purgeSessionWork(ctx, id); err != nil {
		return err
	}
	if _, err := tx.exec(ctx, tx.store.queries.purgeSessionUsage, id); err != nil {
		return err
	}
	if err := tx.DeleteMaintenance(ctx, "session_archive", id); err != nil {
		return err
	}
	if err := tx.purgeSessionWake(ctx, id); err != nil {
		return err
	}
	if err := tx.purgeSessionOperations(ctx, id, "im_inbox_pause", "im_inbox_resume", "im_direct_handoff"); err != nil {
		return err
	}
	_, err := tx.exec(ctx, tx.store.queries.purgeSessionDeliveries, id)
	return err
}

// PurgeAgentData erases owned current documents and all revisions, including
// accounts previously deleted from the current configuration. Ownership is
// collected before deleting records so retained receipts cannot become orphans.
func (tx *Tx) PurgeAgentData(ctx context.Context, agentID string) error {
	if err := tx.purgeAgentWork(ctx, agentID); err != nil {
		return err
	}
	if _, err := tx.exec(ctx, tx.store.queries.purgeAgentUsage, agentID); err != nil {
		return err
	}
	type document struct {
		kind, id                                 string
		agent, connection, conversation, binding string
		credentials                              []string
	}
	// Keep large message and prompt fields inside the database. Credential names
	// include provider-specific *_credential_id fields on retained revisions.
	rows, err := tx.tx.QueryContext(ctx, tx.store.queries.agentOwnership)
	if err != nil {
		return err
	}
	var documents []document
	for rows.Next() {
		var d document
		var credentials []byte
		if err = rows.Scan(&d.kind, &d.id, &d.agent, &d.connection, &d.conversation, &d.binding, &credentials); err != nil {
			break
		}
		if err = json.Unmarshal(credentials, &d.credentials); err != nil {
			break
		}
		documents = append(documents, d)
	}
	if err == nil {
		err = rows.Err()
	}
	if err = closeRows(rows, err); err != nil {
		return err
	}
	key := func(kind, id string) string { return kind + "\x00" + id }
	owned := map[string]bool{}
	connections, conversations, bindings := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for changed := true; changed; {
		changed = false
		for _, d := range documents {
			if d.kind == "agents" || d.kind == "sessions" || d.kind == "onboarding" {
				continue
			}
			matches := d.agent == agentID || connections[d.connection] || conversations[d.conversation] || bindings[d.binding]
			matches = matches || d.kind == "channel_cursors" && connections[d.id] || (d.kind == "inbox_cursors" || d.kind == "probe_cursors") && bindings[d.id]
			if !matches || owned[key(d.kind, d.id)] {
				continue
			}
			owned[key(d.kind, d.id)], changed = true, true
			switch d.kind {
			case "connections":
				connections[d.id] = true
			case "conversations":
				conversations[d.id] = true
			case "bindings":
				bindings[d.id] = true
			}
		}
	}
	credentials := map[string]bool{}
	retainedCredentials := map[string]bool{}
	for _, d := range documents {
		for _, id := range d.credentials {
			if id == "" {
				continue
			}
			if owned[key(d.kind, d.id)] {
				credentials[id] = true
			} else {
				retainedCredentials[id] = true
			}
		}
	}
	for id := range connections {
		if _, err = tx.exec(ctx, tx.store.queries.purgeConnectionDeliveries, id); err != nil {
			return err
		}
		if _, err = tx.exec(ctx, tx.store.queries.purgeObservations, id); err != nil {
			return err
		}
	}
	var outboxIDs []string
	for _, d := range documents {
		if !owned[key(d.kind, d.id)] {
			continue
		}
		if d.kind == "outbox" {
			outboxIDs = append(outboxIDs, d.id)
		}
		for _, query := range tx.store.queries.purgeRecords {
			if _, err = tx.exec(ctx, query, d.kind, d.id); err != nil {
				return err
			}
		}
		delete(owned, key(d.kind, d.id))
	}
	if len(outboxIDs) > 0 {
		ids, err := json.Marshal(outboxIDs)
		if err != nil {
			return err
		}
		if _, err := tx.exec(ctx, tx.store.queries.purgeOutboxKeys, string(ids)); err != nil {
			return err
		}
	}
	for id := range credentials {
		if !retainedCredentials[id] {
			if err = tx.DeleteSecret(ctx, id); err != nil {
				return err
			}
		}
	}
	_, err = tx.exec(ctx, tx.store.queries.purgeAgentOperations, agentID)
	return err
}

func closeRows(rows interface{ Close() error }, err error) error {
	closeErr := rows.Close()
	if err != nil {
		return err
	}
	return closeErr
}

// RequireActiveAgent is checked inside resource-creation transactions so a
// caller that resolved configuration before deletion cannot resurrect data.
func (tx *Tx) RequireActiveAgent(ctx context.Context, id string) error {
	return requireActiveAgent(ctx, tx, id)
}

// PurgeUnownedWeixinWire is used only by an explicitly requested maintenance
// operation. Attributed cache entries are never eligible for this cleanup.
func (tx *Tx) PurgeUnownedWeixinWire(ctx context.Context, id string) error {
	var current struct {
		domain.Meta
		ConnectionID string `json:"connection_id"`
	}
	if err := tx.Get(ctx, "weixin_wire", id, &current); err != nil {
		return err
	}
	rows, err := tx.tx.QueryContext(ctx, tx.store.queries.weixinWire, id, id)
	if err != nil {
		return err
	}
	credentials := map[string]bool{}
	for rows.Next() {
		var raw []byte
		var record struct {
			ConnectionID string `json:"connection_id"`
			CredentialID string `json:"credential_id"`
		}
		if err = rows.Scan(&raw); err != nil {
			break
		}
		if err = json.Unmarshal(raw, &record); err != nil {
			break
		}
		if record.ConnectionID != "" {
			err = domain.Conflict("an attributed Weixin cache cannot be removed as anonymous data")
			break
		}
		if record.CredentialID != "" {
			credentials[record.CredentialID] = true
		}
	}
	if err == nil {
		err = rows.Err()
	}
	if err = closeRows(rows, err); err != nil {
		return err
	}
	if err = tx.Purge(ctx, "weixin_wire", id, current.Revision); err != nil {
		return err
	}
	for credential := range credentials {
		var references int
		if err = tx.tx.QueryRowContext(ctx, tx.store.queries.weixinReferences, credential, credential).Scan(&references); err != nil {
			return err
		}
		if references == 0 {
			if err = tx.DeleteSecret(ctx, credential); err != nil {
				return err
			}
		}
	}
	return nil
}
