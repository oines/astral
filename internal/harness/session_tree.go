package harness

import (
	"context"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/keylock"
)

// Delegation ownership is immutable. Forked sibling Sessions start their own
// trees, even when their retained history contains earlier shared entries.
func (s *Service) sessionTreeID(ctx context.Context, id string) (string, error) {
	seen := map[string]bool{}
	for {
		if seen[id] {
			return "", domain.Conflict("cyclic subagent relationship")
		}
		seen[id] = true
		var record domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
			return "", err
		}
		if record.SubagentParentID == "" {
			return id, nil
		}
		id = record.SubagentParentID
	}
}

func (s *Service) lockSessionTree(ctx context.Context, id string) (func(), error) {
	root, err := s.sessionTreeID(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.treeLocks.Lock(ctx, root)
}

// A delivery may yield the tree while Core compacts. Its caller can detect that
// another operation could have advanced the checkpoint during that interval.
type sessionTreeLease struct {
	locks  *keylock.Locks
	id     string
	unlock func()
	yields int
}

func (s *Service) acquireSessionTree(ctx context.Context, root string) (*sessionTreeLease, error) {
	unlock, err := s.treeLocks.Lock(ctx, root)
	if err != nil {
		return nil, err
	}
	return &sessionTreeLease{locks: &s.treeLocks, id: root, unlock: unlock}, nil
}

func (lease *sessionTreeLease) release() {
	if lease.unlock != nil {
		lease.unlock()
		lease.unlock = nil
	}
}

func (lease *sessionTreeLease) resume(ctx context.Context) error {
	unlock, err := lease.locks.Lock(ctx, lease.id)
	if err == nil {
		lease.unlock = unlock
		lease.yields++
	}
	return err
}
