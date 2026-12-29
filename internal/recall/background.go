package recall

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
)

const (
	bgDebounce      = 500 * time.Millisecond
	bgWarmupWorkers = 2
)

// StartBackground launches a low-priority background indexer that warms all
// existing Rollouts on startup (most recently updated first) and incrementally
// indexes Sessions notified via NotifySession. Safe to call at most once;
// stopped cleanly by Close.
func (s *Service) StartBackground(ctx context.Context) {
	s.bgMu.Lock()
	if s.bgStarted {
		s.bgMu.Unlock()
		return
	}
	bgCtx, cancel := context.WithCancel(ctx)
	s.bgStarted = true
	s.bgCancel = cancel
	s.bgDirty = make(map[string]struct{})
	s.bgWake = make(chan struct{}, 1)
	s.bgWG.Add(1)
	s.bgMu.Unlock()

	go s.backgroundLoop(bgCtx)
}

// NotifySession schedules an asynchronous incremental index catch-up for a
// Session whose history just grew. It is non-blocking and a no-op if
// StartBackground was not called.
func (s *Service) NotifySession(sessionID string) {
	if sessionID == "" {
		return
	}
	s.bgMu.Lock()
	if !s.bgStarted {
		s.bgMu.Unlock()
		return
	}
	s.bgDirty[sessionID] = struct{}{}
	select {
	case s.bgWake <- struct{}{}:
	default:
	}
	s.bgMu.Unlock()
}

func (s *Service) stopBackground() {
	s.bgMu.Lock()
	cancel := s.bgCancel
	s.bgStarted = false
	s.bgCancel = nil
	s.bgDirty = nil
	s.bgMu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.bgWG.Wait()
}

func (s *Service) backgroundLoop(ctx context.Context) {
	defer s.bgWG.Done()
	// Hosted workspaces can reopen frequently. Searches already fill missing
	// heads on demand, and NotifySession indexes subsequent changes.
	if s.store.PostgresSchema() == "" {
		s.warmupAll(ctx)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.bgWake:
		}
		timer := time.NewTimer(bgDebounce)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		for _, sid := range s.drainDirtySessions() {
			if ctx.Err() != nil {
				return
			}
			s.indexSessionBackground(ctx, sid)
		}
	}
}

func (s *Service) drainDirtySessions() []string {
	s.bgMu.Lock()
	defer s.bgMu.Unlock()
	if len(s.bgDirty) == 0 {
		return nil
	}
	ids := make([]string, 0, len(s.bgDirty))
	for id := range s.bgDirty {
		ids = append(ids, id)
	}
	clear(s.bgDirty)
	return ids
}

func (s *Service) warmupAll(ctx context.Context) {
	agentRows, err := s.store.List(ctx, "agents")
	if err != nil || len(agentRows) == 0 {
		return
	}
	type warmTask struct {
		agentID   string
		sessionID string
		rollout   string
		head      string
		updatedAt time.Time
	}
	type taskKey struct {
		rollout string
		head    string
	}
	seen := map[taskKey]bool{}
	var tasks []warmTask
	for _, row := range agentRows {
		if ctx.Err() != nil {
			return
		}
		var agent domain.Agent
		if json.Unmarshal(row.Data, &agent) != nil || agent.Deletion || agent.ID == "" {
			continue
		}
		sessions, catErr := s.catalog(ctx, agent.ID, nil)
		if catErr != nil {
			continue
		}
		for _, session := range sessions {
			if ctx.Err() != nil {
				return
			}
			state, readErr := s.core.LoadState(ctx, session.ID)
			if readErr != nil || state.Branch.HeadID == "" {
				continue
			}
			if _, ok := s.cachedHeadSeq(state.RolloutID, state.Branch.HeadID); ok {
				continue
			}
			key := taskKey{rollout: state.RolloutID, head: state.Branch.HeadID}
			if seen[key] {
				continue
			}
			seen[key] = true
			at := session.UpdatedAt
			if at.IsZero() {
				at = session.CreatedAt
			}
			tasks = append(tasks, warmTask{
				agentID: agent.ID, sessionID: session.ID,
				rollout: state.RolloutID, head: state.Branch.HeadID, updatedAt: at,
			})
		}
	}
	if len(tasks) == 0 {
		return
	}
	// Warm the most recently active sessions first so searches right after
	// startup hit warm indexes immediately.
	slices.SortFunc(tasks, func(a, b warmTask) int {
		if a.updatedAt.After(b.updatedAt) {
			return -1
		}
		if a.updatedAt.Before(b.updatedAt) {
			return 1
		}
		return 0
	})

	workers := min(bgWarmupWorkers, len(tasks))
	jobs := make(chan warmTask, len(tasks))
	for _, task := range tasks {
		jobs <- task
	}
	close(jobs)
	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for task := range jobs {
				if ctx.Err() != nil {
					return
				}
				db, release, acqErr := s.acquireDatabase(ctx)
				if acqErr != nil {
					return
				}
				_, _ = s.indexAuthorizedRolloutHead(ctx, db, task.agentID, task.sessionID, task.rollout, task.head)
				release()
			}
		}()
	}
	wg.Wait()
}

func (s *Service) indexSessionBackground(ctx context.Context, sessionID string) {
	var session domain.Session
	if err := s.store.Get(ctx, "sessions", sessionID, &session); err != nil {
		return
	}
	if session.Deletion != nil || session.AgentID == "" {
		return
	}
	state, err := s.core.LoadState(ctx, sessionID)
	if err != nil {
		if errors.Is(err, core.ErrNotFound) {
			return
		}
		return
	}
	if state.Branch.HeadID == "" {
		return
	}
	if _, ok := s.cachedHeadSeq(state.RolloutID, state.Branch.HeadID); ok {
		return
	}
	db, release, err := s.acquireDatabase(ctx)
	if err != nil {
		return
	}
	defer release()
	_, _ = s.indexAuthorizedRolloutHead(ctx, db, session.AgentID, sessionID, state.RolloutID, state.Branch.HeadID)
}
