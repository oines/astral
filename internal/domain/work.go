package domain

import "time"

// WorkNode is a statement about work. SessionID and creation order stay
// immutable across revisions. Execution status is derived at read time.
type WorkNode struct {
	ID             string     `json:"id"`
	SessionID      string     `json:"session_id"`
	Title          string     `json:"title"`
	Note           string     `json:"note,omitempty"`
	Refs           []string   `json:"refs,omitempty"`
	Includes       []string   `json:"includes,omitempty"`
	Dependencies   []string   `json:"-"`
	ChildSessionID string     `json:"child_session_id,omitempty"`
	InputID        string     `json:"input_id,omitempty"`
	ExecutionID    string     `json:"execution_id,omitempty"`
	EntryID        string     `json:"entry_id,omitempty"`
	Version        int64      `json:"version"`
	Revision       int64      `json:"revision"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	ObservedAt     time.Time  `json:"observed_at"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	DeleteBatch    int64      `json:"delete_batch,omitempty"`
	Actor          string     `json:"actor,omitempty"`
	Action         string     `json:"action,omitempty"`
	Status         string     `json:"status,omitempty"`
}

// WorkSource points into a readable branch. It never contains the transcript.
type WorkSource struct {
	ObservedAt     time.Time `json:"observed_at"`
	RunID          string    `json:"run_id,omitempty"`
	CallID         string    `json:"call_id,omitempty"`
	ID             string    `json:"id"`
	Kind           string    `json:"kind"`
	SessionID      string    `json:"session_id"`
	EntryID        string    `json:"entry_id,omitempty"`
	InputID        string    `json:"input_id,omitempty"`
	ExecutionID    string    `json:"execution_id,omitempty"`
	RolloutID      string    `json:"rollout_id,omitempty"`
	HeadID         string    `json:"head_id,omitempty"`
	WorkID         string    `json:"work_id,omitempty"`
	ChildSessionID string    `json:"child_session_id,omitempty"`
	Part           int       `json:"part,omitempty"`
	Start          int       `json:"start,omitempty"`
	End            int       `json:"end,omitempty"`
	Refs           []string  `json:"refs,omitempty"`
	Dependencies   []string  `json:"-"`
	CreatedAt      time.Time `json:"created_at"`
}

// WorkQuery is internal. An unrestricted owner query has a nil Allowed set.
// An explicitly empty set must never match any record.
type WorkQuery struct {
	MemberOf                                                                              string
	MemberOfIDs                                                                           []string
	EntryIDs, WorkIDs, Targets                                                            []string
	Allowed, IDs                                                                          []string
	SessionID, ChildSessionID, EntryID, ExecutionID, InputID, WorkID, Ref, Search, Filter string
	After, Before                                                                         *time.Time
	Since, At                                                                             int64
	Offset, Limit                                                                         int
	History                                                                               bool
	// A lightweight map uses a revision seek rather than repeatedly
	// skipping all earlier pages of a Bot's history.
	Compact        bool  `json:",omitempty"`
	BeforeRevision int64 `json:",omitempty"`
}

// WorkPatch changes a record, never its origin or creation order.
type WorkPatch struct {
	Title, Note                 *string
	AddRefs, RemoveRefs         []string
	AddIncludes, RemoveIncludes []string
	IfVersion                   int64
}

type WorkWrite struct {
	Op, Actor, Key, Digest string
	Node                   WorkNode
	Patch                  WorkPatch `json:",omitzero"`
	IDs                    []string
	IDsOnly                bool `json:"-"`
	IfRevision             int64
}
