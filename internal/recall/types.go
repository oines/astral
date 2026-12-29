// Package recall provides read-only, Bot-scoped access to durable conversation
// history. Its SQLite database is a disposable text index, never a source of
// execution state. No operation opens a model or a Session runtime.
package recall

import "time"

type Session struct {
	ID               string    `json:"id"`
	Title            string    `json:"title"`
	Source           string    `json:"source"`
	ComputerID       string    `json:"computer_id,omitempty"`
	CWD              string    `json:"cwd,omitempty"`
	ConversationID   string    `json:"conversation_id,omitempty"`
	ChannelPlatform  string    `json:"channel_platform,omitempty"`
	ParentSessionID  string    `json:"parent_session_id,omitempty"`
	SubagentParentID string    `json:"subagent_parent_id,omitempty"`
	Archived         bool      `json:"archived"`
	CreatedAt        time.Time `json:"created_at"`
	LastActivityAt   time.Time `json:"last_activity_at"`
	HeadID           string    `json:"head_id,omitempty"`
}

type ListRequest struct {
	Cursor         string
	Limit          int
	Source         string
	ComputerID     string
	CWD            string
	ConversationID string
	Archived       *bool
	Title          string
}

type SessionPage struct {
	Items      []Session `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

type SearchRequest struct {
	Query          string     `json:"query,omitempty" description:"Plain text, not an FTS expression. Required on the first page. Words are ANDed by default; ASCII/Latin terms match by word prefix, separator-delimited segments and camelCase sub-tokens (not arbitrary mid-word suffixes), while Chinese terms of 2+ characters match contiguous substrings via 2-grams. phrase requires the entire query to match consecutively."`
	Match          string     `json:"match,omitempty" enum:"all,any,phrase" description:"Default all. all/any split on Unicode whitespace and match within one text part, not across a whole Session."`
	CaseSensitive  bool       `json:"case_sensitive,omitempty"`
	Scope          string     `json:"scope,omitempty" enum:"dialogue,all,tool,event" description:"Use tool for tool logs or all to include dialogue and system events too. Defaults to dialogue unless kinds, tool_names, or the tool or system role is specified, in which case it defaults to all."`
	SessionIDs     []string   `json:"session_ids,omitempty" description:"Omit to search this Bot's accessible sessions, including archived sessions, inherited Fork history and earlier turns in the current session before compaction."`
	Source         string     `json:"source,omitempty"`
	ComputerID     string     `json:"computer_id,omitempty" description:"Filter Sessions bound to a specific Computer ID."`
	CWD            string     `json:"cwd,omitempty" description:"Filter Sessions whose working directory equals or sits under this path."`
	ConversationID string     `json:"conversation_id,omitempty"`
	Archived       *bool      `json:"archived,omitempty"`
	Roles          []string   `json:"roles,omitempty" description:"Optional user, assistant, tool or system role filter."`
	Kinds          []string   `json:"kinds,omitempty" description:"message, observation, tool_call, tool_result, attachment, summary, event. Default excludes summary; original pre-compaction history remains searchable."`
	ToolNames      []string   `json:"tool_names,omitempty" description:"Optional list of tool names to filter tool calls and results within the selected scope."`
	After          *time.Time `json:"after,omitempty" description:"Inclusive original entry time, RFC3339."`
	Before         *time.Time `json:"before,omitempty" description:"Exclusive original entry time, RFC3339."`
	Order          string     `json:"order,omitempty" enum:"relevance,newest,oldest" description:"Default relevance (BM25 + dialogue weighting; best-effort ranking across pages if concurrent writes update corpus statistics). Use newest or oldest for strictly deterministic chronological pagination."`
	GroupBy        string     `json:"group_by,omitempty" enum:"session" description:"Optional session folding. When set to session, returns at most max_per_session top passages per Session ordered by each Session's best score, with session_match_count."`
	MaxPerSession  int        `json:"max_per_session,omitempty" description:"Passages kept per Session when group_by=session. Default 2; 1–10."`
	ContextChars   int        `json:"context_chars,omitempty" description:"Target passage width in Unicode code points, including the match. Default 600; 32–4096."`
	Limit          int        `json:"limit,omitempty" description:"Passages per page, default 50; 1–200. All remaining matches can be paged through."`
	Cursor         string     `json:"cursor,omitempty" description:"Resume a fixed search snapshot with cursor and optional limit only. Cursors expire after 24 hours; source references do not."`
}

type SearchPage struct {
	Hits       []Hit  `json:"hits"`
	NextCursor string `json:"next_cursor,omitempty"`
}

// Offsets always refer to the returned text part, in Unicode code points.
// Ref is an address into immutable source history, not an index row ID.
type Excerpt struct {
	EntryID         string    `json:"entry_id"`
	SourceSessionID string    `json:"source_session_id"`
	Part            int       `json:"part"`
	Kind            string    `json:"kind"`
	Role            string    `json:"role"`
	Sender          string    `json:"sender,omitempty"`
	ToolName        string    `json:"tool_name,omitempty"`
	IsError         bool      `json:"is_error,omitempty"`
	Time            time.Time `json:"time"`
	Text            string    `json:"text"`
	Start           int       `json:"start"`
	End             int       `json:"end"`
	TotalChars      int       `json:"total_chars"`
	Ref             string    `json:"ref"`
	ReadURL         string    `json:"read_url"`
}

type Hit struct {
	WorkIDs           []string `json:"work_ids,omitempty"`
	SessionID         string   `json:"session_id"`
	SessionTitle      string   `json:"session_title"`
	SessionMatchCount int      `json:"session_match_count,omitempty" description:"Matching blocks in this Session when group_by=session (exact for standard word/2-char-CJK queries; candidate count for phrase or case-sensitive queries)."`
	Excerpt
	MatchCount int `json:"match_count"`
}

type ReadRequest struct {
	Cursor string
	Around string
	Limit  int
	Before *int
	After  *int
	Offset *int
	Length int
}

type HistoryPage struct {
	SessionID   string    `json:"session_id"`
	HeadID      string    `json:"head_id"`
	Items       []Excerpt `json:"items"`
	OlderCursor string    `json:"older_cursor,omitempty"`
	NewerCursor string    `json:"newer_cursor,omitempty"`
}

type OutlineRequest struct {
	Around      string
	Cursor      string
	View        string // steps (default), dialogue, user
	After       *time.Time
	Before      *time.Time
	BeforeCount *int
	AfterCount  *int
	Limit       int
}

type OutlineItem struct {
	WorkIDs        []string  `json:"work_ids,omitempty"`
	ResultWorkIDs  []string  `json:"result_work_ids,omitempty"`
	EntryID        string    `json:"entry_id"`
	Time           time.Time `json:"time"`
	Kind           string    `json:"kind"`
	Role           string    `json:"role"`
	Sender         string    `json:"sender,omitempty"`
	ToolName       string    `json:"tool_name,omitempty"`
	IsError        bool      `json:"is_error,omitempty"`
	ChildSessionID string    `json:"child_session_id,omitempty"`
	Preview        string    `json:"preview"`
	Chars          int       `json:"chars"`
	Ref            string    `json:"ref"`
	ReadURL        string    `json:"read_url" description:"Read this item's text. For a paired tool step this reads the call."`
	ResultChars    int       `json:"result_chars,omitempty"`
	ResultRef      string    `json:"result_ref,omitempty"`
	ResultReadURL  string    `json:"result_read_url,omitempty" description:"Read the saved result of a paired tool call. Use offset and length for long results."`
}

type OutlinePage struct {
	SessionID    string        `json:"session_id"`
	SessionTitle string        `json:"session_title,omitempty"`
	HeadID       string        `json:"head_id"`
	View         string        `json:"view"`
	Items        []OutlineItem `json:"items"`
	OlderCursor  string        `json:"older_cursor,omitempty"`
	NewerCursor  string        `json:"newer_cursor,omitempty"`
}
