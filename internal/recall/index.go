package recall

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	core "github.com/oines/astral-core"
	"github.com/oines/astral-core/standardtools"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/keylock"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/persistence"
	_ "modernc.org/sqlite"
)

const (
	recallSchemaVersion = 3
	toolFTSHeadRunes    = 1536
	toolFTSTailRunes    = 512
	webSearchFTSMax     = 512
	maxHeadCacheEntries = 8192
)

type headKey struct {
	rollout string
	head    string
}

type Service struct {
	directory   string
	store       *persistence.Store
	core        core.Store
	mu          sync.RWMutex
	db          *sql.DB
	closed      bool
	rollouts    keylock.Locks
	indexSlots  chan struct{}
	publishLock chan struct{} // Serializes SQLite publish transactions without busy-timeout contention.
	snapshots   sync.Mutex    // Serializes publication with erasure of Recall snapshots.

	headsMu      sync.RWMutex
	indexedHeads map[headKey]int64

	bgMu      sync.Mutex
	bgStarted bool
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
	bgDirty   map[string]struct{}
	bgWake    chan struct{}
}

func New(store *persistence.Store, history core.Store, directory string) *Service {
	// Each staging job leases one connection. Keep extra connections available
	// for concurrent indexed reads, snapshot writes and deletion during backfill.
	return &Service{
		directory: directory, store: store,
		core:         history,
		indexSlots:   make(chan struct{}, 4),
		publishLock:  make(chan struct{}, 1),
		indexedHeads: make(map[headKey]int64),
	}
}

func (s *Service) cachedHeadSeq(rollout, head string) (int64, bool) {
	s.headsMu.RLock()
	seq, ok := s.indexedHeads[headKey{rollout: rollout, head: head}]
	s.headsMu.RUnlock()
	return seq, ok
}

func (s *Service) cacheHeadSeq(rollout, head string, seq int64) {
	if rollout == "" || head == "" {
		return
	}
	s.headsMu.Lock()
	if len(s.indexedHeads) >= maxHeadCacheEntries {
		clear(s.indexedHeads)
	}
	s.indexedHeads[headKey{rollout: rollout, head: head}] = seq
	s.headsMu.Unlock()
}

func (s *Service) invalidateRolloutHeads(rollout string) {
	if rollout == "" {
		return
	}
	s.headsMu.Lock()
	for k := range s.indexedHeads {
		if k.rollout == rollout {
			delete(s.indexedHeads, k)
		}
	}
	s.headsMu.Unlock()
}

func (s *Service) clearHeadCache() {
	s.headsMu.Lock()
	clear(s.indexedHeads)
	s.headsMu.Unlock()
}

func (s *Service) Close() error {
	s.stopBackground()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.clearHeadCache()
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

const schema = `
CREATE TABLE IF NOT EXISTS entries (
 rollout_id TEXT NOT NULL, id TEXT NOT NULL, parent_id TEXT NOT NULL,
 writer_id TEXT NOT NULL, sequence INTEGER NOT NULL, time INTEGER NOT NULL,
 activity_at INTEGER NOT NULL, PRIMARY KEY(rollout_id,id)
);
CREATE INDEX IF NOT EXISTS entries_rollout_seq ON entries(rollout_id,sequence,id);
CREATE TABLE IF NOT EXISTS rollout_meta (
 rollout_id TEXT PRIMARY KEY,
 head_id TEXT NOT NULL,
 head_seq INTEGER NOT NULL,
 min_fork_seq INTEGER
);
CREATE TABLE IF NOT EXISTS blocks (
 id INTEGER PRIMARY KEY,
 rollout_id TEXT NOT NULL,
 entry_id TEXT NOT NULL,
 part INTEGER NOT NULL,
 kind TEXT NOT NULL,
 role TEXT NOT NULL,
 tool_name TEXT NOT NULL,
 call_id TEXT NOT NULL,
 sender TEXT NOT NULL,
 is_error INTEGER NOT NULL,
 is_self INTEGER NOT NULL,
 scope TEXT NOT NULL,
 chars INTEGER NOT NULL,
 text TEXT NOT NULL,
 UNIQUE(rollout_id,entry_id,part)
);
CREATE INDEX IF NOT EXISTS blocks_send_msg ON blocks(rollout_id,entry_id) WHERE tool_name='send_message';
CREATE INDEX IF NOT EXISTS blocks_tool_call_id ON blocks(rollout_id,call_id) WHERE kind='tool_call';
CREATE INDEX IF NOT EXISTS blocks_tool_result_call ON blocks(rollout_id,call_id) WHERE kind='tool_result';
CREATE VIRTUAL TABLE IF NOT EXISTS blocks_fts USING fts5(
 dialogue,
 tool,
 event,
 content='',
 contentless_delete=1,
 tokenize='unicode61 remove_diacritics 0'
);
CREATE TABLE IF NOT EXISTS snapshots (
 id TEXT PRIMARY KEY, agent_id TEXT NOT NULL, kind TEXT NOT NULL,
 request BLOB NOT NULL, expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS snapshot_expiry ON snapshots(expires_at);
CREATE INDEX IF NOT EXISTS snapshot_agent ON snapshots(agent_id);
CREATE TABLE IF NOT EXISTS catalog_heads (
 rollout_id TEXT NOT NULL, head_id TEXT NOT NULL, activity_at INTEGER NOT NULL,
 PRIMARY KEY(rollout_id,head_id)
);
CREATE TABLE IF NOT EXISTS snapshot_sessions (
 snapshot_id TEXT NOT NULL REFERENCES snapshots(id) ON DELETE CASCADE,
 session_id TEXT NOT NULL, rollout_id TEXT NOT NULL, head_id TEXT NOT NULL,
 head_seq INTEGER NOT NULL, activity_at INTEGER NOT NULL, data BLOB NOT NULL,
 PRIMARY KEY(snapshot_id,session_id)
);
CREATE INDEX IF NOT EXISTS snapshot_session ON snapshot_sessions(session_id);
CREATE INDEX IF NOT EXISTS snapshot_rollout ON snapshot_sessions(rollout_id);
CREATE INDEX IF NOT EXISTS snapshot_snap_rollout ON snapshot_sessions(snapshot_id,rollout_id);
PRAGMA user_version=3;
`

func (s *Service) acquireDatabase(ctx context.Context) (*sql.DB, func(), error) {
	return s.acquireIndex(ctx, true)
}

func (s *Service) indexPath() string { return filepath.Join(s.directory, "recall.db") }

// Keep the pool available throughout an operation, excluding Close and Reclaim.
// A deletion may skip an absent index, but must reopen a persisted one even
// when this workspace no longer runs background indexing.
func (s *Service) acquireIndex(ctx context.Context, create bool) (*sql.DB, func(), error) {
	for {
		s.mu.RLock()
		if s.closed {
			s.mu.RUnlock()
			return nil, nil, core.ErrClosed
		}
		if s.db != nil {
			return s.db, s.mu.RUnlock, nil
		}
		if !create {
			if _, err := os.Stat(s.indexPath()); err != nil {
				s.mu.RUnlock()
				if os.IsNotExist(err) {
					return nil, nil, ctx.Err()
				}
				return nil, nil, err
			}
		}
		s.mu.RUnlock()
		s.mu.Lock()
		_, err := s.database(ctx)
		s.mu.Unlock()
		if err != nil {
			return nil, nil, err
		}
	}
}

func openRecallSQLite(path string) (*sql.DB, error) {
	uriPath := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(uriPath) >= 2 && uriPath[1] == ':' {
		uriPath = "/" + uriPath
	}
	uri := url.URL{Scheme: "file", Path: uriPath}
	options := url.Values{}
	options.Set("_txlock", "immediate")
	for _, pragma := range []string{"journal_mode(WAL)", "synchronous(NORMAL)", "busy_timeout(15000)", "foreign_keys(ON)", "cache_size(-4096)"} {
		options.Add("_pragma", pragma)
	}
	db, err := sql.Open("sqlite", uri.String()+"?"+options.Encode())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(6)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(3 * time.Minute)
	return db, nil
}

// Called under mu. Index schema versions are separate from Core's format.
func (s *Service) database(ctx context.Context) (*sql.DB, error) {
	if s.closed {
		return nil, core.ErrClosed
	}
	if s.db != nil {
		return s.db, nil
	}
	path := s.indexPath()
	db, err := openRecallSQLite(path)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*sql.DB, error) { _ = db.Close(); return nil, err }
	var version int
	if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err != nil {
		return fail(err)
	}
	if version > 0 && version < recallSchemaVersion {
		// Disposable older index: recreate cleanly on disk so old pages
		// are immediately reclaimed without paying a full VACUUM copy.
		if err = db.Close(); err != nil {
			return nil, err
		}
		for _, suffix := range []string{"", "-wal", "-shm"} {
			if rmErr := os.Remove(path + suffix); rmErr != nil && !os.IsNotExist(rmErr) {
				return nil, rmErr
			}
		}
		s.clearHeadCache()
		db, err = openRecallSQLite(path)
		if err != nil {
			return nil, err
		}
		version = 0
	}
	if version != 0 && version != recallSchemaVersion {
		return fail(fmt.Errorf("unsupported recall index %d; remove recall.db while the server is stopped to rebuild it", version))
	}
	if _, err = db.ExecContext(ctx, schema); err != nil {
		return fail(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		return fail(err)
	}
	s.db = db
	return db, nil
}

type block struct {
	part     int
	kind     string
	role     string
	tool     string
	callID   string
	sender   string
	isError  bool
	isSelf   bool
	scope    string
	chars    int
	text     string
	ftsInput string
}

// extract defines version 2 of the stable text-part projection. It indexes
// committed content once, skips control-plane noise (environment/identity/model
// notices, triggers, reaction acks, image preview hints), separates dialogue/
// tool/event scopes, and trims verbose tool logs only for FTS while keeping
// blocks.text complete and untruncated.
func extract(e core.Entry) []block {
	var result []block
	add := func(b block) {
		if b.text == "" {
			return
		}
		b.part = len(result)
		b.chars = utf8.RuneCountInString(b.text)
		result = append(result, b)
	}
	if e.Message != nil {
		m := e.Message
		if m.Role == core.RoleDeveloper || m.Failed() || isIgnoredContextKind(m.ContextKind) || e.Kind == core.EntryContext && m.ContextKind == core.HandoffReminderKind {
			return nil
		}
		var metadata messages.Metadata
		_ = json.Unmarshal(m.Metadata, &metadata)
		if metadata.Source == "im.trigger" || metadata.Source == "external.trigger" {
			return nil
		}
		sender := senderLabel(metadata.Sender)
		kind, role, scope, isSelf := classifyMessage(e.Kind, m, metadata)
		display := metadata.Source == "web" || metadata.Source == "acp" || metadata.Source == "im" || metadata.Source == "schedule" || metadata.Source == "external" ||
			metadata.Source == "parent" && m.ContextKind == "astral.subagent_instruction"

		for i, part := range m.Content {
			switch part.Type {
			case "text":
				text := part.Text
				if display && i == 0 {
					if metadata.DisplayText != "" || metadata.Source == "web" || metadata.Source == "acp" || metadata.Source == "im" {
						text = metadata.DisplayText
					}
				}
				if metadata.Source == "im" && i > 0 && isIMBoilerplateText(text) {
					continue
				}
				if kind == "observation" && isNoiseObservation(part.Text, text) {
					continue
				}
				ftsIn := text
				if isSelf {
					ftsIn = ""
				} else if scope == "event" {
					ftsIn = headTailRunes(text, toolFTSHeadRunes, toolFTSTailRunes)
				}
				add(block{
					kind: kind, role: role, sender: sender,
					isSelf: isSelf, scope: scope, text: text, ftsInput: ftsIn,
				})
			case "tool_call":
				if part.ToolCall == nil {
					continue
				}
				tc := part.ToolCall
				rawArgs := string(tc.Arguments)
				if domain.IsMessageTool(tc.Name) {
					text := extractSendMessageText(tc.Arguments)
					if text == "" {
						text = rawArgs
					}
					add(block{
						kind: "tool_call", role: string(m.Role), tool: tc.Name, callID: tc.ID,
						scope: "dialogue", text: text, ftsInput: text,
					})
					continue
				}
				ftsIn := headTailRunes(rawArgs, toolFTSHeadRunes, toolFTSTailRunes)
				add(block{
					kind: "tool_call", role: string(m.Role), tool: tc.Name, callID: tc.ID,
					scope: "tool", text: rawArgs, ftsInput: ftsIn,
				})
			}
		}
		if display && !isSelf {
			for _, file := range metadata.Files {
				txt := file.DisplayName + "\n" + file.MediaType + "\n" + file.Path
				add(block{kind: "attachment", role: role, sender: sender, scope: "dialogue", text: txt, ftsInput: txt})
			}
			for _, attachment := range metadata.Attachments {
				txt := attachment.Name + "\n" + attachment.MediaType + "\n" + attachment.Ref
				add(block{kind: "attachment", role: role, sender: sender, scope: "dialogue", text: txt, ftsInput: txt})
			}
		}
	}
	if e.Tool != nil && e.Tool.Result != nil {
		toolName := e.Tool.Invocation.Call.Name
		callID := e.Tool.Invocation.Call.ID
		isErr := e.Tool.Result.IsError
		for _, part := range e.Tool.Result.Content {
			if part.Type != "text" || part.Text == "" {
				continue
			}
			var ftsIn string
			if toolName == "web_search" {
				part.Text, ftsIn = extractWebSearchFTS(part.Text, e.Tool.Result.Details)
			} else {
				ftsIn = headTailRunes(part.Text, toolFTSHeadRunes, toolFTSTailRunes)
			}
			add(block{
				kind: "tool_result", role: "tool", tool: toolName, callID: callID,
				isError: isErr, scope: "tool", text: part.Text, ftsInput: ftsIn,
			})
		}
	}
	if e.Compaction != nil && e.Compaction.Summary != "" {
		add(block{
			kind: "summary", role: "assistant", scope: "dialogue",
			text: e.Compaction.Summary, ftsInput: e.Compaction.Summary,
		})
	}
	return result
}

func isIgnoredContextKind(kind string) bool {
	switch kind {
	case standardtools.CommandCompletionKind, "astral.work_graph", "astral.environment", "astral.identity", "astral.model", "astral.time", "im.trigger", "im.reply_reminder", "external.wakeup":
		return true
	default:
		return false
	}
}

func classifyMessage(entryKind core.EntryKind, m *core.Message, meta messages.Metadata) (kind, role, scope string, isSelf bool) {
	role = string(m.Role)
	if meta.Source == "schedule" || m.ContextKind == "astral.subagent" || m.ContextKind == "external.events" {
		return "event", "system", "event", false
	}
	if m.ContextKind == "astral.subagent_instruction" {
		return "message", "user", "dialogue", false
	}
	if entryKind == core.EntryContext {
		if m.ContextKind == "im.observation" || meta.Source == "im" {
			if meta.Self {
				return "observation", "assistant", "event", true
			}
			return "observation", "user", "dialogue", false
		}
		return "observation", role, "dialogue", false
	}
	return "message", role, "dialogue", false
}

func senderLabel(s domain.Sender) string {
	if s.Name != "" {
		return s.Name
	}
	if s.Username != "" {
		return s.Username
	}
	return s.ID
}

func isIMBoilerplateText(text string) bool {
	return strings.HasPrefix(text, "[IM image file-id=") ||
		strings.HasPrefix(text, "[Sticker ") ||
		strings.HasPrefix(text, "[Animated sticker") ||
		strings.HasPrefix(text, "[Video sticker")
}

func isNoiseObservation(rawXML, display string) bool {
	trimmed := strings.TrimSpace(display)
	if trimmed == "" {
		return true
	}
	if strings.HasPrefix(trimmed, "Telegram accepted the bot's reaction") {
		return true
	}
	if strings.HasPrefix(rawXML, "<event ") && strings.Contains(rawXML, `kind="message.reaction`) {
		return true
	}
	if isIMBoilerplateText(trimmed) {
		return true
	}
	return false
}

func extractSendMessageText(raw json.RawMessage) string {
	var payload struct {
		Text  string `json:"text"`
		Parts []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"parts"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return ""
	}
	if payload.Text != "" {
		return payload.Text
	}
	var parts []string
	for _, p := range payload.Parts {
		if p.Text != "" {
			parts = append(parts, p.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func extractWebSearchFTS(raw string, details json.RawMessage) (string, string) {
	var payload struct {
		Query   string `json:"query"`
		Results []struct {
			Title string `json:"title"`
		} `json:"results"`
	}
	// Recall verifies every hit against its stored text. For array results
	// reuse the UI projection with the query, without re-encoding the list.
	// Older entries already have the query in their original text.
	var err error
	if strings.HasPrefix(strings.TrimSpace(raw), "[") {
		if len(details) > 0 {
			err = json.Unmarshal(details, &payload)
			if err == nil {
				raw = string(details)
			}
		} else {
			err = json.Unmarshal([]byte(raw), &payload.Results)
		}
	} else {
		err = json.Unmarshal([]byte(raw), &payload)
	}
	if err != nil {
		return raw, headTailRunes(raw, webSearchFTSMax, 0)
	}
	var b strings.Builder
	writePart := func(s string) {
		if s == "" {
			return
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s)
	}
	writePart(payload.Query)
	for _, r := range payload.Results {
		writePart(r.Title)
		if b.Len() >= webSearchFTSMax*2 {
			break
		}
	}
	return raw, headTailRunes(b.String(), webSearchFTSMax, 0)
}

func (s *Service) activeAgent(ctx context.Context, id string) error {
	if id == "" {
		return domain.Forbidden("an Agent view is required")
	}
	var agent domain.Agent
	if err := s.store.Get(ctx, "agents", id, &agent); err != nil {
		return err
	}
	if agent.Deletion {
		return domain.Missing("Bot", id)
	}
	return nil
}

func (s *Service) authorize(ctx context.Context, agentID, id string) (domain.Session, error) {
	if err := s.activeAgent(ctx, agentID); err != nil {
		return domain.Session{}, err
	}
	return s.authorizeSession(ctx, agentID, id)
}

func (s *Service) authorizeSession(ctx context.Context, agentID, id string) (domain.Session, error) {
	var session domain.Session
	if err := s.store.Get(ctx, "sessions", id, &session); err != nil {
		return session, err
	}
	return session, authorizeRecord(ctx, agentID, session, s.store)
}

func authorizeRecord(ctx context.Context, agentID string, session domain.Session, ancestry persistence.SessionAccessReader) error {
	if session.Deletion != nil {
		return domain.Missing("Session", session.ID)
	}
	if agentID == "" || session.AgentID != agentID {
		return domain.Forbidden("Session is outside the current Agent view")
	}
	return persistence.CheckSessionAccess(ctx, session, ancestry)
}

func summary(record domain.Session, head string, activity int64, conversationID string) Session {
	if len(record.ChatBindings) > 0 {
		// There is no default chat. If a query selected one, show that one.
		match, _ := record.ChatFor(conversationID)
		record.ConversationID, record.ChannelPlatform = match.ConversationID, match.Platform
	}
	last := record.CreatedAt
	if at := time.Unix(0, activity).UTC(); activity != 0 && at.After(last) {
		last = at
	}
	return Session{
		ID: record.ID, Title: record.Title, Source: record.Source,
		ComputerID: record.ComputerID, CWD: record.CWD,
		ConversationID: record.ConversationID, ChannelPlatform: record.ChannelPlatform,
		ParentSessionID: record.ParentSessionID, SubagentParentID: record.SubagentParentID,
		Archived: record.Archived, CreatedAt: record.CreatedAt, LastActivityAt: last, HeadID: head,
	}
}
