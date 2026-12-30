package persistence

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	setNamespace = "SELECT set_config('astral.namespace_key',$1,true)"
	// Atomic statements may run in parallel, but must not interleave with
	// multi-step updates. The observation_head row orders IM cursors.
	writerKey       = "hashtextextended('astral_host/'||$1,0)"
	setAtomicWriter = setNamespace + ", pg_advisory_xact_lock_shared(" + writerKey + ")"
	setWriter       = setNamespace + ", pg_advisory_xact_lock(" + writerKey + ")"
)

type postgresStore struct {
	scope string
	hot   hotDocuments
}

func postgresNamespaceKey(namespace string) (string, error) {
	if strings.TrimSpace(namespace) == "" || !utf8.ValidString(namespace) || strings.IndexByte(namespace, 0) >= 0 {
		return "", errors.New("invalid PostgreSQL workspace namespace")
	}
	key := sha256.Sum256([]byte(namespace))
	return hex.EncodeToString(key[:]), nil
}

// MigratePostgres installs the shared Host tables once per database. The
// application can then use a separate role with only schema usage and DML.
func MigratePostgres(ctx context.Context, pool *sql.DB) error {
	if pool == nil {
		return errors.New("missing PostgreSQL pool")
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(hashtextextended('astral_host/migrate',0))"); err != nil {
		return err
	}
	var exists, legacy bool
	if err = tx.QueryRowContext(ctx, `SELECT to_regnamespace('astral_host') IS NOT NULL,
 EXISTS(SELECT FROM pg_namespace WHERE nspname ~ '^astral_host_[0-9a-f]{48}$')`).Scan(&exists, &legacy); err != nil {
		return err
	}
	if legacy {
		return errors.New("found pre-release Host schemas; migrate their contents before using shared tables")
	}
	if !exists {
		if _, err = tx.ExecContext(ctx, postgresSchemaV1); err != nil {
			return err
		}
	}
	var version int
	if err = tx.QueryRowContext(ctx, "SELECT version FROM astral_host.format").Scan(&version); err != nil {
		return err
	}
	if version == 1 {
		if _, err = tx.ExecContext(ctx, postgresSchemaV2); err != nil {
			return err
		}
		version = 2
	}
	if version == 2 {
		if _, err = tx.ExecContext(ctx, postgresSchemaV3); err != nil {
			return err
		}
		version = 3
	}
	if version != 3 {
		return fmt.Errorf("unsupported PostgreSQL Host schema version %d", version)
	}
	return tx.Commit()
}

// OpenPostgres binds a workspace in a shared pgx stdlib pool. Migration is
// separate. Each workspace has one running Host with local change subscriptions.
func OpenPostgres(ctx context.Context, pool *sql.DB, namespace string, key []byte) (*Store, error) {
	if pool == nil || len(key) != 32 {
		return nil, errors.New("PostgreSQL Host storage requires a pool and 32-byte key")
	}
	scope, err := postgresNamespaceKey(namespace)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	pg := &postgresStore{scope: scope}
	s := &Store{writeDB: pool, readDB: pool, cipher: aead, cursorKey: rolloutCursorKey(key), postgres: pg, queries: &postgresQueries}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("astral/host/postgres/key-check/v1/" + scope))
	check := mac.Sum(nil)
	err = s.Update(ctx, func(tx *Tx) error {
		var version int
		var stored []byte
		if err := tx.tx.QueryRowContext(ctx, `SELECT version, (SELECT key_check FROM astral_host.workspaces
			WHERE namespace_key=astral_host.scope()) FROM astral_host.format`).Scan(&version, &stored); err != nil {
			return err
		}
		if version != 3 {
			return fmt.Errorf("unsupported PostgreSQL Host schema version %d", version)
		}
		if stored == nil {
			_, err := tx.tx.ExecContext(ctx, "INSERT INTO astral_host.workspaces(key_check) VALUES($1)", check)
			return err
		}
		if !hmac.Equal(stored, check) {
			return errors.New("incorrect PostgreSQL Host key for this namespace")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s, nil
}

// DeletePostgresNamespace permanently deletes this workspace's Host rows.
// Stop its runtime first. Core history has an independent lifecycle.
func DeletePostgresNamespace(ctx context.Context, pool *sql.DB, namespace string) error {
	if pool == nil {
		return errors.New("missing PostgreSQL pool")
	}
	scope, err := postgresNamespaceKey(namespace)
	if err != nil {
		return err
	}
	tx, err := pool.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, setWriter, scope); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, "DELETE FROM astral_host.workspaces WHERE namespace_key=astral_host.scope()"); err != nil {
		return err
	}
	return tx.Commit()
}

// PostgresSchema is the shared schema for administrative accounting.
func (s *Store) PostgresSchema() string {
	if s.postgres != nil {
		return "astral_host"
	}
	return ""
}

// A pgx batch runs in one implicit transaction. Bind scope and read in
// a single round trip without keeping state on an idle pooled connection.
// Scan within Raw so neither the driver nor borrowed rows can escape.
func (s *Store) postgresBatch(ctx context.Context, bind, query string, args []any, read func(pgx.BatchResults) error) error {
	c, err := s.readDB.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return c.Raw(func(driver any) (err error) {
		conn, ok := driver.(*stdlib.Conn)
		if !ok {
			return errors.New("PostgreSQL Host storage requires pgx/v5/stdlib")
		}
		batch := &pgx.Batch{}
		batch.Queue(bind, s.postgres.scope)
		batch.Queue(query, args...)
		results := conn.Conn().SendBatch(ctx, batch)
		defer func() {
			if closeErr := results.Close(); err == nil {
				err = closeErr
			}
		}()
		if _, err := results.Exec(); err != nil {
			return err
		}
		return read(results)
	})
}

// Keep a single-statement mutation and its workspace binding in the same
// implicit transaction. Do not publish a change until the batch is closed.
func (s *Store) postgresExec(ctx context.Context, key ChangeKey, query string, args []any) (sql.Result, error) {
	var result driver.RowsAffected
	err := s.postgresBatch(ctx, setAtomicWriter, query, args, func(b pgx.BatchResults) error {
		tag, err := b.Exec()
		result = driver.RowsAffected(tag.RowsAffected())
		return err
	})
	if err != nil {
		s.notifyChanges(key) // The response may have been lost after commit.
		return nil, err
	}
	if result != 0 {
		s.notifyChanges(key)
	}
	return result, nil
}
