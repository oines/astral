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
	if s.postgres != nil && hotMaintenance(kind) {
		return s.hotDocument(ctx, documentKey{ChangeKey: ChangeKey{Kind: kind, ID: id}}, target)
	}
	return s.maintenance(ctx, nil, kind, id, target)
}

func (tx *Tx) Maintenance(ctx context.Context, kind, id string, target any) error {
	return tx.store.maintenance(ctx, tx.tx, kind, id, target)
}

func (s *Store) maintenance(ctx context.Context, tx *sql.Tx, kind, id string, target any) error {
	var raw []byte
	err := s.scan(ctx, tx, s.queries.maintenance, []any{kind, kind + ":" + id}, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Missing(kind, id)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, target)
}

func (s *Store) PendingMaintenance(ctx context.Context, kind string) ([]json.RawMessage, error) {
	result := []json.RawMessage{}
	err := s.each(ctx, nil, s.queries.pendingMaintenance, []any{kind + ":", kind + ";", kind}, func(row scanner) error {
		var raw json.RawMessage
		if err := row.Scan(&raw); err != nil {
			return err
		}
		result = append(result, raw)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// DeleteMaintenance participates in the same transaction as resource removal.
func (tx *Tx) DeleteMaintenance(ctx context.Context, kind, id string) error {
	_, err := tx.execKey(ctx, ChangeKey{Kind: kind, ID: id}, tx.store.queries.deleteMaintenance, kind, kind+":"+id)
	return err
}

func (s *Store) DeleteMaintenance(ctx context.Context, kind, id string) error {
	_, err := s.execKey(ctx, ChangeKey{Kind: kind, ID: id}, s.queries.deleteMaintenance, kind, kind+":"+id)
	return err
}

func (tx *Tx) purgeSessionOperations(ctx context.Context, id string, kinds ...string) error {
	for _, kind := range kinds {
		if _, err := tx.exec(ctx, tx.store.queries.purgeSessionOperations, kind+":", kind+";", kind, id); err != nil {
			return err
		}
	}
	return nil
}
