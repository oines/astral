package persistence

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/oines/astral/internal/domain"
	_ "modernc.org/sqlite"
)

type Store struct {
	writeDB   *sql.DB
	readDB    *sql.DB
	cipher    cipher.AEAD
	cursorKey []byte
	postgres  *postgresStore
	queries   *queries
	Directory string
	changes   changeSignal
	usage     usageWriter
}

// FormatVersion is the current Astral Host database schema version.
const FormatVersion = 9

var schema = fmt.Sprintf(`
CREATE TABLE IF NOT EXISTS documents(kind TEXT NOT NULL,id TEXT NOT NULL,revision INTEGER NOT NULL,data BLOB NOT NULL,PRIMARY KEY(kind,id));
CREATE TABLE IF NOT EXISTS versions(kind TEXT NOT NULL,id TEXT NOT NULL,revision INTEGER NOT NULL,data BLOB NOT NULL,PRIMARY KEY(kind,id,revision));
CREATE TABLE IF NOT EXISTS secrets(id TEXT PRIMARY KEY,value BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS observations(sequence INTEGER PRIMARY KEY AUTOINCREMENT,id TEXT NOT NULL UNIQUE,connection_id TEXT NOT NULL,conversation_id TEXT NOT NULL,external_id TEXT NOT NULL,payload BLOB NOT NULL,UNIQUE(connection_id,external_id));
CREATE INDEX IF NOT EXISTS observation_conversation ON observations(conversation_id,sequence);
CREATE TABLE IF NOT EXISTS deliveries(event_id TEXT PRIMARY KEY,session_id TEXT NOT NULL,state TEXT NOT NULL,error TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS operations(id TEXT PRIMARY KEY,kind TEXT NOT NULL,state TEXT NOT NULL,data BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outbox_keys(intent_key TEXT PRIMARY KEY,outbox_id TEXT NOT NULL);
%s
%s
%s
PRAGMA user_version=%d;
`, auxiliaryUsageSchema, workGraphSchema, workMembershipSchema, FormatVersion)

func Open(directory string) (*Store, error) {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return nil, err
	}
	directory, err := filepath.Abs(directory)
	if err != nil {
		return nil, err
	}
	keyPath := filepath.Join(directory, "master.key")
	key, err := os.ReadFile(keyPath)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, 32)
		if _, err = rand.Read(key); err != nil {
			return nil, err
		}
		file, createErr := os.OpenFile(keyPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if createErr != nil {
			return nil, createErr
		}
		_, err = file.Write(key)
		closeErr := file.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
	} else if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("invalid master key: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(directory, "astral.db")
	uri := migrationURI(path, runtime.GOOS)
	uri.RawQuery = url.Values{
		"_txlock": {"immediate"},
		"_pragma": {"busy_timeout(5000)", "synchronous(FULL)", "foreign_keys(ON)", "cache_size(-2048)"},
	}.Encode()
	writeDB, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	writeDB.SetMaxOpenConns(1)
	fail := func(err error) (*Store, error) { _ = writeDB.Close(); return nil, err }
	var version int
	if err = writeDB.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if version != 0 && version != FormatVersion {
		return fail(fmt.Errorf("unsupported Astral database schema %d; stop Astral and run the newer program's migrate command before starting", version))
	}
	if version == 0 {
		var tables int
		if err = writeDB.QueryRow("SELECT count(*) FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'").Scan(&tables); err != nil {
			return fail(err)
		}
		if tables != 0 {
			return fail(fmt.Errorf("unsupported unversioned Astral database; initialize a new data directory"))
		}
	}
	var journalMode string
	if err = writeDB.QueryRow("PRAGMA journal_mode=WAL").Scan(&journalMode); err != nil {
		return fail(err)
	}
	if journalMode != "wal" {
		return fail(fmt.Errorf("database requires WAL journal mode, got %q", journalMode))
	}
	if version == 0 {
		tx, beginErr := writeDB.BeginTx(context.Background(), nil)
		if beginErr != nil {
			return fail(beginErr)
		}
		if _, err = tx.ExecContext(context.Background(), schema); err == nil {
			err = initializeMigrationHistory(context.Background(), writeDB, tx, currentMigrationPlan())
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
		if err != nil {
			return fail(err)
		}
	}
	if err = os.Chmod(path, 0600); err != nil {
		return fail(err)
	}
	uri.RawQuery = url.Values{"mode": {"ro"}, "_pragma": {"busy_timeout(5000)", "cache_size(-2048)"}}.Encode()
	readDB, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return fail(err)
	}
	readDB.SetMaxOpenConns(4)
	readDB.SetMaxIdleConns(1)
	readDB.SetConnMaxIdleTime(3 * time.Minute)
	if err := readDB.Ping(); err != nil {
		_ = readDB.Close()
		return fail(err)
	}
	return &Store{writeDB: writeDB, readDB: readDB, cipher: aead, cursorKey: rolloutCursorKey(key), Directory: directory, queries: &sqliteQueries}, nil
}

// Derive this once from the Host key, independent of the backing database.
// Keep the original domain label so existing pagination cursors survive upgrades.
func rolloutCursorKey(key []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("astral/gateway/rollout-cursor/v1"))
	return mac.Sum(nil)
}

func (s *Store) RolloutCursorKey() ([]byte, error) {
	if len(s.cursorKey) != sha256.Size {
		return nil, errors.New("invalid Host key for rollout pagination")
	}
	return append([]byte(nil), s.cursorKey...), nil
}

func (s *Store) Close() error {
	s.usage.close()
	if s.postgres != nil {
		return nil // The embedding host owns the shared pool.
	}
	return errors.Join(s.readDB.Close(), s.writeDB.Close())
}

type Record struct {
	ID       string          `json:"id"`
	Revision int64           `json:"revision"`
	Data     json.RawMessage `json:"data"`
}

func (s *Store) get(ctx context.Context, tx *sql.Tx, kind, id string, revision int64, target any) error {
	var data []byte
	query, args := s.queries.get, []any{kind, id}
	if revision > 0 {
		query = s.queries.version
		args = append(args, revision)
	}
	err := s.scan(ctx, tx, query, args, &data)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Missing(kind, id)
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}
func (s *Store) Get(ctx context.Context, kind, id string, target any) error {
	if s.postgres != nil {
		switch kind {
		case "agents", "sessions", "session_groups", "models", "providers", "preferences", "computers":
			return s.hotDocument(ctx, documentKey{ChangeKey: ChangeKey{Kind: kind, ID: id}}, target)
		}
	}
	return s.get(ctx, nil, kind, id, 0, target)
}
func (s *Store) Version(ctx context.Context, kind, id string, revision int64, target any) error {
	if s.postgres != nil && revision > 0 && (kind == "providers" || kind == "models") {
		return s.hotDocument(ctx, documentKey{ChangeKey: ChangeKey{Kind: kind, ID: id}, version: revision}, target)
	}
	return s.get(ctx, nil, kind, id, revision, target)
}

func (s *Store) documents(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]Record, error) {
	records := []Record{}
	err := s.each(ctx, tx, query, args, func(row scanner) error {
		var r Record
		if err := row.Scan(&r.ID, &r.Revision, &r.Data); err != nil {
			return err
		}
		records = append(records, r)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return records, nil
}

func (s *Store) List(ctx context.Context, kind string) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.list, kind)
}

// Deleting returns only unfinished Bot or Session deletions for startup recovery.
func (s *Store) Deleting(ctx context.Context, kind string) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.deleting, kind)
}

// Retained lists historical configuration as well as current documents for
// permanent resource cleanup; it is not an API for restoring deleted records.
func (s *Store) Retained(ctx context.Context, kind string) ([]Record, error) {
	return s.documents(ctx, nil, s.queries.retained, kind, kind)
}

type Tx struct {
	tx            *sql.Tx
	store         *Store
	undo          []func()
	changed       bool
	allChanges    bool
	changedKeys   map[ChangeKey]struct{}
	workSequences map[string]int64
}

func (s *Store) Update(ctx context.Context, fn func(*Tx) error) error {
	var options *sql.TxOptions
	if s.postgres != nil {
		options = &sql.TxOptions{Isolation: sql.LevelReadCommitted}
	}
	tx, err := s.writeDB.BeginTx(ctx, options)
	if err != nil {
		return err
	}
	unit := &Tx{tx: tx, store: s}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
			for i := len(unit.undo) - 1; i >= 0; i-- {
				unit.undo[i]()
			}
		}
	}()
	// A Workspace's writers must observe prior commits before running their
	// callbacks. In particular, the order assigned to IM observations must
	// agree with commit order or an inbox could skip a late commit.
	if s.postgres != nil {
		if _, err = tx.ExecContext(ctx, setWriter, s.postgres.scope); err != nil {
			return err
		}
	}
	if err = fn(unit); err != nil {
		return err
	}
	if err = unit.saveWorkSequences(ctx); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		// A connection failure can hide a successful commit.
		if s.postgres != nil && unit.changed {
			s.notifyChanges()
		}
		return err
	}
	committed = true
	if unit.changed {
		unit.publishChanges()
	}
	return nil
}
func (tx *Tx) Get(ctx context.Context, kind, id string, target any) error {
	return tx.store.get(ctx, tx.tx, kind, id, 0, target)
}
func (tx *Tx) List(ctx context.Context, kind string) ([]Record, error) {
	return tx.store.documents(ctx, tx.tx, tx.store.queries.list, kind)
}
func (tx *Tx) Save(ctx context.Context, kind string, meta *domain.Meta, value any) error {
	return tx.save(ctx, kind, meta, value, true)
}

// SaveCurrent updates a document and its optimistic revision without appending
// another historical copy. Only callers with no consumers of prior revisions
// should use it. Existing revisions remain available for retention and purge.
func (tx *Tx) SaveCurrent(ctx context.Context, kind string, meta *domain.Meta, value any) error {
	return tx.save(ctx, kind, meta, value, false)
}

func (tx *Tx) save(ctx context.Context, kind string, meta *domain.Meta, value any, retainRevision bool) error {
	if meta.ID == "" {
		return domain.Invalid("record ID is required")
	}
	previous := *meta
	now := time.Now().UTC()
	if meta.CreatedAt.IsZero() {
		meta.CreatedAt = now
	}
	meta.UpdatedAt = now
	meta.Revision++
	data, err := json.Marshal(value)
	if err != nil {
		*meta = previous
		return err
	}
	// The metadata argument is authoritative even when value was passed by
	// value and therefore still contains its previous revision.
	var object map[string]json.RawMessage
	if err = json.Unmarshal(data, &object); err != nil || object == nil {
		*meta = previous
		return domain.Invalid("record must be a JSON object")
	}
	metaJSON, _ := json.Marshal(meta)
	var metaFields map[string]json.RawMessage
	_ = json.Unmarshal(metaJSON, &metaFields)
	for key, value := range metaFields {
		object[key] = value
	}
	data, err = json.Marshal(object)
	if err != nil {
		*meta = previous
		return err
	}
	var result sql.Result
	if previous.Revision == 0 {
		result, err = tx.execKey(ctx, ChangeKey{Kind: kind, ID: meta.ID}, tx.store.queries.insertDocument, kind, meta.ID, meta.Revision, data)
	} else {
		result, err = tx.execKey(ctx, ChangeKey{Kind: kind, ID: meta.ID}, tx.store.queries.updateDocument, meta.Revision, data, kind, meta.ID, previous.Revision)
	}
	if err != nil {
		*meta = previous
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		*meta = previous
		return err
	}
	if count != 1 {
		*meta = previous
		return domain.Conflict("this record changed; reload it before saving")
	}
	if retainRevision {
		if _, err = tx.execKey(ctx, ChangeKey{Kind: kind, ID: meta.ID}, tx.store.queries.insertVersion, kind, meta.ID, meta.Revision, data); err != nil {
			*meta = previous
			return err
		}
	}
	tx.undo = append(tx.undo, func() { *meta = previous })
	return nil
}

func (s *Store) Save(ctx context.Context, kind string, meta *domain.Meta, value any) error {
	previous := *meta
	err := s.Update(ctx, func(tx *Tx) error { return tx.Save(ctx, kind, meta, value) })
	if err != nil {
		*meta = previous
	}
	return err
}

// SaveCurrent is the one-document form of Tx.SaveCurrent.
func (s *Store) SaveCurrent(ctx context.Context, kind string, meta *domain.Meta, value any) error {
	return s.Update(ctx, func(tx *Tx) error { return tx.SaveCurrent(ctx, kind, meta, value) })
}
func (tx *Tx) Delete(ctx context.Context, kind, id string, revision int64) error {
	result, err := tx.execKey(ctx, ChangeKey{Kind: kind, ID: id}, tx.store.queries.deleteDocument, kind, id, revision)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.Conflict("record is missing or changed")
	}
	return nil
}

// Purge removes the current document and all historical revisions together.
func (tx *Tx) Purge(ctx context.Context, kind, id string, revision int64) error {
	if err := tx.Delete(ctx, kind, id, revision); err != nil {
		return err
	}
	_, err := tx.execKey(ctx, ChangeKey{Kind: kind, ID: id}, tx.store.queries.deleteVersions, kind, id)
	return err
}
func (s *Store) Secret(ctx context.Context, id string) (string, error) {
	if id == "" {
		return "", nil
	}
	var sealed []byte
	if err := s.scan(ctx, nil, s.queries.secret, []any{id}, &sealed); err != nil {
		return "", err
	}
	if len(sealed) < s.cipher.NonceSize() {
		return "", errors.New("corrupt credential")
	}
	plain, err := s.cipher.Open(nil, sealed[:s.cipher.NonceSize()], sealed[s.cipher.NonceSize():], []byte(id))
	return string(plain), err
}
func (tx *Tx) PutSecret(ctx context.Context, value string) (string, error) {
	id := domain.ID("credential")
	nonce := make([]byte, tx.store.cipher.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	sealed := tx.store.cipher.Seal(nonce, nonce, []byte(value), []byte(id))
	_, err := tx.execKey(ctx, ChangeKey{Kind: "secrets", ID: id}, tx.store.queries.putSecret, id, sealed)
	return id, err
}

// DeleteSecret is idempotent so interrupted resource deletion can resume.
func (tx *Tx) DeleteSecret(ctx context.Context, id string) error {
	if id == "" {
		return nil
	}
	_, err := tx.execKey(ctx, ChangeKey{Kind: "secrets", ID: id}, tx.store.queries.deleteSecret, id)
	return err
}

// RotateSecret refreshes an OAuth token without changing the identity of its
// authorization grant. Normal API-key edits always use PutSecret and a new
// provider revision instead.
func (s *Store) RotateSecret(ctx context.Context, id, value string) error {
	return s.rotateSecret(ctx, changeWriter{exec: s.execKey, key: ChangeKey{Kind: "secrets", ID: id}}, id, value)
}

// RotateSecret participates in the caller's resource-liveness transaction.
func (tx *Tx) RotateSecret(ctx context.Context, id, value string) error {
	return tx.store.rotateSecret(ctx, changeWriter{exec: tx.execKey, key: ChangeKey{Kind: "secrets", ID: id}}, id, value)
}

func (s *Store) rotateSecret(ctx context.Context, writer interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, id, value string) error {
	nonce := make([]byte, s.cipher.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	sealed := s.cipher.Seal(nonce, nonce, []byte(value), []byte(id))
	result, err := writer.ExecContext(ctx, s.queries.rotateSecret, sealed, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return domain.Missing("credential", id)
	}
	return nil
}

type Delivery struct {
	EventID   string `json:"event_id"`
	SessionID string `json:"session_id"`
	State     string `json:"state"`
	Error     string `json:"error,omitempty"`
}
type StoredObservation struct {
	Sequence    int64              `json:"sequence"`
	Observation domain.Observation `json:"observation"`
}

func (s *Store) Archive(ctx context.Context, event domain.Observation) (bool, error) {
	return s.archive(ctx, changeWriter{exec: s.execKey, key: ChangeKey{Kind: "observations", ID: event.ConversationID}}, event)
}
func (tx *Tx) Archive(ctx context.Context, event domain.Observation) (bool, error) {
	return tx.store.archive(ctx, changeWriter{exec: tx.execKey, key: ChangeKey{Kind: "observations", ID: event.ConversationID}}, event)
}
func (s *Store) archive(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, event domain.Observation) (bool, error) {
	raw, err := json.Marshal(event)
	if err != nil {
		return false, err
	}
	result, err := db.ExecContext(ctx, s.queries.archive, event.ID, event.ConnectionID, event.ConversationID, event.ExternalEventID, raw)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
func (s *Store) Observations(ctx context.Context, conversation string, after int64, limit int) ([]StoredObservation, error) {
	return s.SearchObservations(ctx, conversation, after, limit, "")
}

func (s *Store) SearchObservations(ctx context.Context, conversation string, after int64, limit int, query string) ([]StoredObservation, error) {
	if limit < 1 || limit > 500 {
		limit = 100
	}
	result := []StoredObservation{}
	err := s.each(ctx, nil, s.queries.searchObservations, []any{conversation, after, PrunedObservation, query, query, limit}, func(row scanner) error {
		var item StoredObservation
		var raw []byte
		if err := row.Scan(&item.Sequence, &raw); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &item.Observation); err != nil {
			return err
		}
		result = append(result, item)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}
func (s *Store) SaveDelivery(ctx context.Context, d Delivery) error {
	_, err := s.execKey(ctx, ChangeKey{Kind: "deliveries", ID: d.SessionID}, s.queries.saveDelivery,
		d.EventID, d.SessionID, d.State, d.Error)
	return err
}

// ErrDeliveryMissing distinguishes a pending or excluded archived event from
// a missing observation. Its presentation is determined by the IM service.
var ErrDeliveryMissing = errors.New("delivery record not found")

func (s *Store) Delivery(ctx context.Context, eventID string) (Delivery, error) {
	var d Delivery
	err := s.scan(ctx, nil, s.queries.delivery, []any{eventID}, &d.EventID, &d.SessionID, &d.State, &d.Error)
	if errors.Is(err, sql.ErrNoRows) {
		return Delivery{}, ErrDeliveryMissing
	}
	return d, err
}
func (tx *Tx) ClaimIntent(ctx context.Context, key, id string) (string, error) {
	_, err := tx.execKey(ctx, ChangeKey{Kind: "outbox_keys", ID: key}, tx.store.queries.intentClaim, key, id)
	if err != nil {
		return "", err
	}
	var existing string
	err = tx.tx.QueryRowContext(ctx, tx.store.queries.intent, key).Scan(&existing)
	return existing, err
}

func (s *Store) Intent(ctx context.Context, key string) (string, error) {
	var id string
	err := s.scan(ctx, nil, s.queries.intent, []any{key}, &id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", domain.Missing("send intent", key)
	}
	return id, err
}
func (s *Store) ObservationHead(ctx context.Context, conversation string) (int64, error) {
	return s.observationHead(ctx, nil, conversation)
}
func (tx *Tx) ObservationHead(ctx context.Context, conversation string) (int64, error) {
	return tx.store.observationHead(ctx, tx.tx, conversation)
}
func (s *Store) observationHead(ctx context.Context, tx *sql.Tx, conversation string) (int64, error) {
	var sequence int64
	err := s.scan(ctx, tx, s.queries.observationHead, []any{conversation}, &sequence)
	return sequence, err
}

func (s *Store) ObservationSequence(ctx context.Context, id string) (int64, error) {
	return s.observationSequence(ctx, nil, id)
}
func (tx *Tx) ObservationSequence(ctx context.Context, id string) (int64, error) {
	return tx.store.observationSequence(ctx, tx.tx, id)
}
func (s *Store) observationSequence(ctx context.Context, tx *sql.Tx, id string) (int64, error) {
	var sequence int64
	err := s.scan(ctx, tx, s.queries.observationSequence, []any{id}, &sequence)
	return sequence, err
}

func (s *Store) Message(ctx context.Context, conversation, messageID string) (domain.Observation, error) {
	var raw []byte
	var event domain.Observation
	err := s.scan(ctx, nil, s.queries.message, []any{conversation, messageID}, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return event, domain.Missing("message", messageID)
	}
	if err == nil {
		err = json.Unmarshal(raw, &event)
	}
	return event, err
}

func (s *Store) MessageAttachment(ctx context.Context, conversation, messageID, ref string) (domain.Attachment, error) {
	var raw []byte
	var attachment domain.Attachment
	// A received same-chat reply can carry source attachment metadata even if
	// the original message predates our archive. It remains a quoted reference,
	// never a fabricated message or an attachment owned by the reply itself.
	err := s.scan(ctx, nil, s.queries.attachment, []any{conversation, messageID, ref, conversation, messageID, ref}, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return attachment, domain.Missing("attachment", ref)
	}
	if err == nil {
		err = json.Unmarshal(raw, &attachment)
	}
	return attachment, err
}
func (s *Store) Observation(ctx context.Context, id string) (domain.Observation, error) {
	var raw []byte
	var event domain.Observation
	err := s.scan(ctx, nil, s.queries.observation, []any{id, PrunedObservation}, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return event, domain.Missing("observation", id)
	}
	if err == nil {
		err = json.Unmarshal(raw, &event)
	}
	return event, err
}
