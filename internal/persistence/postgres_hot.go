package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/oines/astral/internal/domain"
)

// A running workspace has one writer (this Store). Only non-transactional
// lookups of small, frequently reread configuration documents participate.
// Store immutable bytes, never a caller's mutable value or a secret. Limit
// retention to 32 x 4 KiB; a large catalog or history cannot fill the heap.
type hotDocuments struct {
	generation uint64
	docs       map[documentKey][]byte
}

type documentKey struct {
	ChangeKey
	version int64
}

// Called under changes.mu, after commit and before notifying subscribers.
func (h *hotDocuments) invalidate(keys []ChangeKey) {
	h.generation++
	if len(keys) == 0 {
		clear(h.docs)
	}
	for _, k := range keys {
		if k.ID == "" {
			clear(h.docs)
			return
		}
		delete(h.docs, documentKey{ChangeKey: k})
		if k.Kind == "models" || k.Kind == "providers" {
			for stored := range h.docs {
				if stored.ChangeKey == k {
					delete(h.docs, stored)
				}
			}
		}
	}
}

func hotMaintenance(kind string) bool {
	return kind == "model_fallback" || kind == "agent_model_priority"
}

func (s *Store) hotDocument(ctx context.Context, key documentKey, target any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h := &s.postgres.hot
	s.changes.mu.Lock()
	gen := h.generation
	raw, hit := h.docs[key]
	s.changes.mu.Unlock()
	if !hit {
		var err error
		switch {
		case key.version > 0:
			err = s.scan(ctx, nil, s.queries.version, []any{key.Kind, key.ID, key.version}, &raw)
		case hotMaintenance(key.Kind):
			err = s.scan(ctx, nil, s.queries.maintenance, []any{key.Kind, key.Kind + ":" + key.ID}, &raw)
		default:
			err = s.scan(ctx, nil, s.queries.get, []any{key.Kind, key.ID}, &raw)
		}
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if len(raw) <= 4096 && len(key.ID) <= 256 && (err == nil || key.Kind == "preferences" || key.Kind == "agent_model_priority") {
			s.changes.mu.Lock()
			// An in-flight SELECT must never repopulate after a newer commit.
			if h.generation == gen {
				if h.docs == nil {
					h.docs = make(map[documentKey][]byte)
				}
				if len(h.docs) >= 32 {
					clear(h.docs)
				}
				h.docs[key] = raw
			}
			s.changes.mu.Unlock()
		}
	}
	if raw == nil {
		return domain.Missing(key.Kind, key.ID)
	}
	return json.Unmarshal(raw, target)
}
