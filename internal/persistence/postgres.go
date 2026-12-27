package persistence

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

type postgresStore struct {
	schema     string
	lockWriter string
}

// postgresSchema uses a bounded identifier independent of user input syntax,
// case folding and PostgreSQL's identifier truncation. No search_path changes
// are made on shared connections.
func postgresSchema(namespace string) string {
	digest := sha256.Sum256([]byte(namespace))
	return fmt.Sprintf("astral_host_%x", digest[:24])
}

// OpenPostgres opens one Workspace in a pool owned by the caller. A Workspace
// has a single running Host, which owns its in-process change subscriptions.
func OpenPostgres(ctx context.Context, pool *sql.DB, namespace string, key []byte) (*Store, error) {
	if pool == nil || strings.TrimSpace(namespace) == "" || len(key) != 32 {
		return nil, errors.New("PostgreSQL Host storage requires a pool, namespace and 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pg := &postgresStore{schema: postgresSchema(namespace)}
	pg.lockWriter = "SELECT pg_advisory_xact_lock(hashtextextended('" + pg.schema + "',0))"
	if err := pg.prepare(ctx, pool, key); err != nil {
		return nil, err
	}
	return &Store{writeDB: pool, readDB: pool, cipher: aead, cursorKey: rolloutCursorKey(key), postgres: pg, queries: postgresQueries(pg.schema)}, nil
}

func (p *postgresStore) prepare(ctx context.Context, pool *sql.DB, key []byte) error {
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Serialize first creation even if two callers race to open the namespace.
	if _, err := tx.ExecContext(ctx, p.lockWriter); err != nil {
		return err
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("astral/host/postgres/key-check/v1/" + p.schema))
	check := mac.Sum(nil)
	var exists bool
	if err := tx.QueryRowContext(ctx, "SELECT to_regnamespace($1) IS NOT NULL", p.schema).Scan(&exists); err != nil {
		return err
	}
	if !exists {
		if _, err := tx.ExecContext(ctx, strings.ReplaceAll(postgresSchemaV1, "@", p.schema)); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO "+p.schema+".host_meta(version,key_check) VALUES(1,$1)", check); err != nil {
			return err
		}
	} else {
		var version int
		var stored []byte
		if err := tx.QueryRowContext(ctx, "SELECT version,key_check FROM "+p.schema+".host_meta").Scan(&version, &stored); err != nil {
			return err
		}
		if version != 1 {
			return fmt.Errorf("unsupported PostgreSQL Host schema version %d", version)
		}
		if !hmac.Equal(stored, check) {
			return errors.New("incorrect PostgreSQL Host key for this namespace")
		}
	}
	return tx.Commit()
}

// PostgresSchema identifies this handle's physical schema for administrative
// accounting. SQLite handles have no PostgreSQL schema.
func (s *Store) PostgresSchema() string {
	if s.postgres != nil {
		return s.postgres.schema
	}
	return ""
}
