package persistence

import (
	"context"
	"database/sql"

	"github.com/jackc/pgx/v5"
)

// Transactional reads already have a pinned connection and scope. Standalone
// PostgreSQL reads must consume the result inside the borrowed connection.
func (s *Store) scan(ctx context.Context, tx *sql.Tx, query string, args []any, dest ...any) error {
	if tx != nil {
		return tx.QueryRowContext(ctx, query, args...).Scan(dest...)
	}
	if s.postgres == nil {
		return s.readDB.QueryRowContext(ctx, query, args...).Scan(dest...)
	}
	return s.postgresBatch(ctx, setNamespace, query, args, func(b pgx.BatchResults) error {
		return b.QueryRow().Scan(dest...)
	})
}

type scanner interface {
	Scan(...any) error
}

func (s *Store) each(ctx context.Context, tx *sql.Tx, query string, args []any, visit func(scanner) error) error {
	if tx == nil && s.postgres != nil {
		return s.postgresBatch(ctx, setNamespace, query, args, func(b pgx.BatchResults) error {
			rows, err := b.Query()
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				if err := visit(rows); err != nil {
					return err
				}
			}
			return rows.Err()
		})
	}
	var reader interface {
		QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	} = s.readDB
	if tx != nil {
		reader = tx
	}
	rows, err := reader.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := visit(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
