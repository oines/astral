package persistence

import (
	"context"
	"database/sql"

	"github.com/oines/astral/internal/domain"
)

// ReadTx exposes the current documents in a single read snapshot.
type ReadTx struct {
	tx    *sql.Tx
	store *Store
}

func (s *Store) View(ctx context.Context, fn func(*ReadTx) error) error {
	opts := &sql.TxOptions{ReadOnly: true}
	if s.postgres != nil {
		opts.Isolation = sql.LevelRepeatableRead
	}
	tx, err := s.readDB.BeginTx(ctx, opts)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if s.postgres != nil {
		if _, err := tx.ExecContext(ctx, setNamespace, s.postgres.scope); err != nil {
			return err
		}
	}
	if err := fn(&ReadTx{tx: tx, store: s}); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *ReadTx) Get(ctx context.Context, kind, id string, target any) error {
	return r.store.get(ctx, r.tx, kind, id, 0, target)
}

func (r *ReadTx) List(ctx context.Context, kind string) ([]Record, error) {
	return r.store.documents(ctx, r.tx, r.store.queries.list, kind)
}

func (r *ReadTx) RequireActiveAgent(ctx context.Context, id string) error {
	return requireActiveAgent(ctx, r, id)
}

func requireActiveAgent(ctx context.Context, reader SessionAccessReader, id string) error {
	var agent domain.Agent
	if err := reader.Get(ctx, "agents", id, &agent); err != nil {
		return err
	}
	if agent.Deletion {
		return domain.Missing("Bot", id)
	}
	return nil
}

type KindRecord struct {
	Kind string
	Record
}

// ListKindNamespace returns documents whose kind starts with namespace + "/".
func (r *ReadTx) ListKindNamespace(ctx context.Context, namespace string) ([]KindRecord, error) {
	// '/' and '0' are adjacent in the primary key's binary order.
	rows, err := r.tx.QueryContext(ctx, r.store.queries.namespace, namespace+"/", namespace+"0")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []KindRecord
	for rows.Next() {
		var row KindRecord
		if err := rows.Scan(&row.Kind, &row.ID, &row.Revision, &row.Data); err != nil {
			return nil, err
		}
		records = append(records, row)
	}
	return records, rows.Err()
}

// ModelRecords reads the model directory and its connection metadata in one
// snapshot. Do not fetch credential contents. PostgreSQL uses a single query,
// avoiding a separate BEGIN, scope binding and COMMIT for every directory.
func (s *Store) ModelRecords(ctx context.Context) (profiles, providers []Record, err error) {
	if s.postgres == nil {
		err = s.View(ctx, func(tx *ReadTx) error {
			var e error
			profiles, e = tx.List(ctx, "models")
			if e != nil || len(profiles) == 0 {
				return e
			}
			providers, e = tx.List(ctx, "providers")
			return e
		})
		return
	}
	err = s.each(ctx, nil, `SELECT kind,id,revision,data FROM astral_host.documents
 WHERE namespace_key=astral_host.scope() AND kind IN ('models','providers')
 ORDER BY kind,id`, nil, func(row scanner) error {
		var kind string
		var rec Record
		if err := row.Scan(&kind, &rec.ID, &rec.Revision, &rec.Data); err != nil {
			return err
		}
		if kind == "models" {
			profiles = append(profiles, rec)
		} else {
			providers = append(providers, rec)
		}
		return nil
	})
	return
}
