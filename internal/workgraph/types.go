// Package workgraph presents the Bot's authorized work records to the model
// and owner. Only explicit references constitute evidence.
package workgraph

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/timezone"
)

type Service struct {
	sources *persistence.Watcher
	store   *persistence.Store
	zone    *timezone.Service
	history core.Store
	commits *persistence.Watcher
	grants  *persistence.Watcher
	quiet   map[string]quietCheck
	mu      sync.Mutex
	heads   map[string]headState
}
type headState struct {
	generation uint64
	revision   int64
}

func (s *Service) Close() {
	if s != nil && s.commits != nil {
		s.commits.Close()
		s.grants.Close()
		s.sources.Close()
	}
}

func New(store *persistence.Store, history core.Store) *Service {
	s := &Service{store: store, history: history, zone: timezone.New(store), heads: make(map[string]headState)}
	if store != nil {
		s.grants = store.Watch(persistence.ChangeKey{Kind: "agents"}, persistence.ChangeKey{Kind: "sessions"}, persistence.ChangeKey{Kind: "preferences"})
		s.quiet = make(map[string]quietCheck)
		s.sources = store.Watch(persistence.ChangeKey{Kind: "work_source"})
		s.commits = store.Watch(persistence.ChangeKey{Kind: persistence.WorkGraphKind})
	}
	return s
}

type Args struct {
	Op             string    `json:"op"`
	ID             string    `json:"id,omitempty"`
	IDs            []string  `json:"ids,omitempty"`
	Title          *string   `json:"title,omitempty"`
	Note           *string   `json:"note,omitempty"`
	Refs           *[]string `json:"refs,omitempty"`
	Includes       []string  `json:"includes,omitempty"`
	AddRefs        []string  `json:"add_refs,omitempty"`
	RemoveRefs     []string  `json:"remove_refs,omitempty"`
	AddIncludes    []string  `json:"add_includes,omitempty"`
	RemoveIncludes []string  `json:"remove_includes,omitempty"`
	IfVersion      int64     `json:"if_version,omitempty"`
	Depth          *int      `json:"depth,omitempty"`
	Query          string    `json:"query,omitempty"`
	Direction      string    `json:"direction,omitempty"`
	Trash          bool      `json:"trash,omitempty"`
	Limit          int       `json:"limit,omitempty"`
	Cursor         string    `json:"cursor,omitempty"`
}

type Projection struct {
	Revision    int64    `json:"revision"`
	IDs         []string `json:"ids,omitempty"`
	Fingerprint string   `json:"fingerprint,omitempty"`
}

func AnchorID(kind, sessionID, inputID string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{kind, sessionID, inputID}, "\x00")))
	return kind + "_" + hex.EncodeToString(sum[:12])
}
