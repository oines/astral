package workgraph

import (
	"context"
	"strings"

	"github.com/oines/astral/internal/domain"
)

// Resolve maps a public handle to one immutable, authorized location. A
// delegation's anchor is the parent's actual call, not a later report or an
// arbitrary child message. Recall validates the captured history path again.
func (s *Service) Resolve(ctx context.Context, bot, session, id string) (domain.WorkSource, error) {
	var zero domain.WorkSource
	if session == "" {
		return zero, unavailable()
	}
	a, err := permission(ctx, s.store, bot, session)
	if err != nil {
		return zero, err
	}
	if !strings.HasPrefix(id, "w_") {
		return a.source(id)
	}
	n, err := a.node(id)
	if err != nil {
		return zero, err
	}
	if n.ExecutionID == "" {
		return zero, unavailable()
	}
	items, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{SessionID: n.SessionID, ExecutionID: n.ExecutionID, WorkID: n.ID, Limit: 1})
	if err != nil {
		return zero, err
	}
	if len(items) == 0 {
		return zero, unavailable()
	}
	return items[0], a.authorize(items[0].SessionID, items[0].Dependencies)
}

// Cite registers the exact location returned by Recall on demand. A search
// that returns hundreds of hits must never create hundreds of database rows.
func (s *Service) Cite(ctx context.Context, bot, caller string, source domain.WorkSource) (string, error) {
	if caller == "" || source.SessionID == "" || source.EntryID == "" {
		return "", unavailable()
	}
	a, err := permission(ctx, s.store, bot, caller)
	if err != nil {
		return "", err
	}
	if err = a.visible(source.SessionID); err != nil {
		return "", err
	}
	source.ID = AnchorID("e", source.SessionID, digest(source))
	if err = s.RecordSource(ctx, bot, source); err != nil {
		return "", err
	}
	return source.ID, nil
}

type Location struct {
	SessionID, EntryID string
	Part               int
}

// Related is a batch reverse lookup for a bounded page of Recall results.
// Match the accessible branch, entry AND part: a single assistant message may
// issue several unrelated parallel commands.
func (s *Service) Related(ctx context.Context, bot, session string, locations []Location) (map[Location][]string, error) {
	if len(locations) == 0 || session == "" {
		return nil, nil
	}
	if h, err := s.Head(ctx, bot); err != nil || h == 0 {
		return nil, err
	}
	allowed, err := s.visibleSessions(ctx, bot, session)
	if err != nil {
		return nil, err
	}
	var entries []string
	wanted := make(map[Location]bool)
	for _, p := range locations {
		entries = append(entries, p.EntryID)
		wanted[p] = true
	}
	sources, err := s.store.WorkSources(ctx, bot, domain.WorkQuery{EntryIDs: unique(entries), Allowed: allowed, Limit: len(entries) * 4})
	if err != nil {
		return nil, err
	}
	pos := make(map[string]Location)
	linked := make(map[Location][]string)
	var refs, explicit []string
	for _, src := range sources {
		p := Location{src.SessionID, src.EntryID, src.Part}
		if !wanted[p] {
			continue
		}
		pos[src.ID] = p
		refs = append(refs, src.ID)
		if src.WorkID != "" {
			linked[p] = append(linked[p], src.WorkID)
		}
		for _, id := range src.Refs {
			if strings.HasPrefix(id, "w_") {
				linked[p] = append(linked[p], id)
			}
		}
		explicit = append(explicit, linked[p]...)
	}
	if len(refs) == 0 {
		return nil, nil
	}
	if len(explicit) > 0 {
		visible, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{Allowed: allowed, IDs: unique(explicit), Limit: len(explicit)})
		if err != nil {
			return nil, err
		}
		live := map[string]bool{}
		for _, n := range visible {
			live[n.ID] = true
		}
		for point, ids := range linked {
			kept := ids[:0]
			for _, id := range ids {
				if live[id] {
					kept = append(kept, id)
				}
			}
			linked[point] = kept
		}
	}
	dependents, err := s.store.WorkNodes(ctx, bot, domain.WorkQuery{Targets: refs, Allowed: allowed, Limit: len(refs) * 4})
	if err != nil {
		return nil, err
	}
	for _, n := range dependents {
		for _, id := range n.Refs {
			if p, ok := pos[id]; ok {
				linked[p] = append(linked[p], n.ID)
			}
		}
	}
	for point, ids := range linked {
		linked[point] = unique(ids)
	}
	return linked, nil
}
