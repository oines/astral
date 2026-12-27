package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/oines/astral/internal/domain"
)

// Maintenance stores replaceable operation progress without retaining a new
// configuration version for every page or poll. The existing operations table
// is Host-owned and its identity is namespaced by kind.
func (s *Store) SaveMaintenance(ctx context.Context, kind, id, state string, value any) error {
	return s.saveMaintenance(ctx, changeWriter{exec: s.execKey, key: ChangeKey{Kind: kind, ID: id}}, kind, id, state, value)
}

func (tx *Tx) SaveMaintenance(ctx context.Context, kind, id, state string, value any) error {
	return tx.store.saveMaintenance(ctx, changeWriter{exec: tx.execKey, key: ChangeKey{Kind: kind, ID: id}}, kind, id, state, value)
}

func (s *Store) saveMaintenance(ctx context.Context, writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, kind, id, state string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = writer.ExecContext(ctx, s.queries.saveMaintenance, kind+":"+id, kind, state, raw)
	return err
}
func (s *Store) Maintenance(ctx context.Context, kind, id string, target any) error {
	return s.maintenance(ctx, s.readDB, kind, id, target)
}

func (tx *Tx) Maintenance(ctx context.Context, kind, id string, target any) error {
	return tx.store.maintenance(ctx, tx.tx, kind, id, target)
}

func (s *Store) maintenance(ctx context.Context, reader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, kind, id string, target any) error {
	var raw []byte
	err := reader.QueryRowContext(ctx, s.queries.maintenance, kind, kind+":"+id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Missing(kind, id)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func (s *Store) PendingMaintenance(ctx context.Context, kind string) ([]json.RawMessage, error) {
	rows, err := s.readDB.QueryContext(ctx, s.queries.pendingMaintenance, kind+":", kind+";", kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []json.RawMessage{}
	for rows.Next() {
		var raw json.RawMessage
		if err = rows.Scan(&raw); err != nil {
			return nil, err
		}
		result = append(result, raw)
	}
	return result, rows.Err()
}

// DeleteMaintenance participates in the same transaction as resource removal.
func (tx *Tx) DeleteMaintenance(ctx context.Context, kind, id string) error {
	_, err := tx.execKey(ctx, ChangeKey{Kind: kind, ID: id}, tx.store.queries.deleteMaintenance, kind, kind+":"+id)
	return err
}

func (s *Store) DeleteMaintenance(ctx context.Context, kind, id string) error {
	return s.Update(ctx, func(tx *Tx) error { return tx.DeleteMaintenance(ctx, kind, id) })
}

func (tx *Tx) purgeSessionOperations(ctx context.Context, id string, kinds ...string) error {
	for _, kind := range kinds {
		if _, err := tx.exec(ctx, tx.store.queries.purgeSessionOperations, kind+":", kind+";", kind, id); err != nil {
			return err
		}
	}
	return nil
}
