package harness

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const subagentWorkerLimit = 8
const subagentRetryDelay = 500 * time.Millisecond

// Worker-owned routing contains only IDs. Durable Host changes rebuild it;
// records, Core state and message bodies are always read by reconciliation.
type subagentWork struct {
	parents  map[string]string
	bindings map[string]string
	waiting  map[string]map[string]struct{}
}

func newSubagentWork() *subagentWork {
	return &subagentWork{parents: map[string]string{}, bindings: map[string]string{}, waiting: map[string]map[string]struct{}{}}
}

func (w *subagentWork) clearWaiting(id string) {
	parent := w.parents[id]
	delete(w.waiting[parent], id)
	if len(w.waiting[parent]) == 0 {
		delete(w.waiting, parent)
	}
}

func (w *subagentWork) forget(id string) {
	w.clearWaiting(id)
	delete(w.parents, id)
	delete(w.bindings, id)
}

func (w *subagentWork) setParent(id, parent string) {
	if w.parents[id] != parent {
		w.clearWaiting(id)
	}
	w.parents[id] = parent
}

func (w *subagentWork) observe(record domain.Session, err error) {
	w.setParent(record.ID, record.SubagentParentID)
	if err == nil {
		w.clearWaiting(record.ID)
	} else if errors.Is(err, errSubagentReportsPending) {
		if w.waiting[record.SubagentParentID] == nil {
			w.waiting[record.SubagentParentID] = map[string]struct{}{}
		}
		w.waiting[record.SubagentParentID][record.ID] = struct{}{}
	}
}

func (w *subagentWork) affected(dirty map[string]struct{}) map[string]struct{} {
	var result map[string]struct{}
	for id := range dirty {
		w.route(id, func(affected string) {
			if result == nil {
				result = map[string]struct{}{}
			}
			result[affected] = struct{}{}
		})
	}
	return result
}

func (w *subagentWork) route(id string, add func(string)) {
	if _, tracked := w.parents[id]; tracked {
		add(id)
	}
	for child := range w.waiting[id] {
		add(child)
	}
}

func (w *subagentWork) root(id string) string {
	root := id
	for range len(w.parents) {
		parent := w.parents[root]
		if parent == "" {
			return root
		}
		root = parent
	}
	return root
}

func (s *Service) reconcileSubagentIDs(ctx context.Context, work *subagentWork, dirty map[string]struct{}) error {
	var failures []error
	for id := range work.affected(dirty) {
		result := s.reconcileSubagentSession(ctx, id)
		result.observe(work)
		if result.retry() {
			failures = append(failures, result.err)
		}
	}
	return errors.Join(failures...)
}

type subagentSessionResult struct {
	id     string
	record domain.Session
	err    error
}

func (r subagentSessionResult) observe(work *subagentWork) {
	if r.record.ID != "" {
		work.observe(r.record, r.err)
	} else if r.err == nil {
		work.forget(r.id)
	}
}

func (r subagentSessionResult) retry() bool {
	return r.err != nil && !errors.Is(r.err, core.ErrBusy) && !errors.Is(r.err, errSubagentReportsPending)
}

// The worker also reconciles persisted model choices in a model-only workspace.
// Route only work whose driver is enabled, including when reopening old data.
func (s *Service) tracksSession(record domain.Session) bool {
	return record.Deletion == nil && !record.Archived && (record.SubagentParentID != "" || record.BindingID != "") && s.driverEnabled(record)
}

func (s *Service) reconcileSubagentSession(ctx context.Context, id string) subagentSessionResult {
	result := subagentSessionResult{id: id}
	var record domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &record); domain.IsMissing(err) {
		return result
	} else if err != nil {
		result.err = err
		return result
	}
	if !s.tracksSession(record) {
		return result
	}
	result.record = record
	if record.SubagentParentID == "" {
		result.err = s.reconcileIMReply(ctx, record)
	} else {
		result.err = s.reconcileSubagent(ctx, record)
	}
	return result
}

type subagentTaskKey struct {
	id    string
	agent bool
}

type subagentTask struct {
	sessions map[string]struct{}
	models   map[string]struct{}
}

func (t *subagentTask) addSession(id string) {
	if t.sessions == nil {
		t.sessions = map[string]struct{}{}
	}
	t.sessions[id] = struct{}{}
}

func (t *subagentTask) addModel(id string) {
	if t.models == nil {
		t.models = map[string]struct{}{}
	}
	t.models[id] = struct{}{}
}

type subagentTaskResult struct {
	key        subagentTaskKey
	sessions   []subagentSessionResult
	modelRetry []string
}

func (s *Service) runSubagentTask(ctx context.Context, key subagentTaskKey, task *subagentTask) subagentTaskResult {
	result := subagentTaskResult{key: key}
	reconcileModel := s.reconcileTreeModelChanges
	if key.agent {
		reconcileModel = s.reconcileAgentModelPriorityChange
	}
	for id := range task.models {
		if ctx.Err() != nil {
			return result
		}
		if err := reconcileModel(ctx, id); err != nil && !errors.Is(err, errAgentModelPriorityPending) {
			result.modelRetry = append(result.modelRetry, id)
		}
	}
	for id := range task.sessions {
		if ctx.Err() != nil {
			break
		}
		result.sessions = append(result.sessions, s.reconcileSubagentSession(ctx, id))
	}
	return result
}

func (s *Service) loadSubagentRoutes(ctx context.Context, work *subagentWork) ([]string, error) {
	if !s.options.Services.Subagents && !s.options.Services.Channels {
		return nil, nil
	}
	rows, err := s.Store.ActiveSessionRoutes(ctx)
	if err != nil {
		return nil, err
	}
	parents := make(map[string]string)
	bindings := make(map[string]string)
	for _, row := range rows {
		var record domain.Session
		if err := json.Unmarshal(row.Data, &record); err != nil {
			return nil, err
		}
		if s.tracksSession(record) {
			parents[record.ID] = record.SubagentParentID
			if record.BindingID != "" {
				bindings[record.ID] = record.BindingID
			}
		}
	}
	for id := range work.parents {
		if _, exists := parents[id]; !exists {
			work.forget(id)
		}
	}
	var changed []string
	for id, parent := range parents {
		previous, ok := work.parents[id]
		if !ok || previous != parent || work.bindings[id] != bindings[id] {
			changed = append(changed, id)
		}
		work.setParent(id, parent)
	}
	work.bindings = bindings
	return changed, nil
}

func (s *Service) queueSubagentModels(ctx context.Context, queue func(subagentTaskKey) *subagentTask) error {
	changes, err := s.Store.PendingMaintenance(ctx, subagentModelChangeKind)
	if err != nil {
		return err
	}
	for _, raw := range changes {
		var change subagentModelChange
		if err := json.Unmarshal(raw, &change); err != nil {
			return err
		}
		root, err := s.sessionTreeID(ctx, change.RootID)
		if domain.IsMissing(err) {
			root = change.RootID // Let recovery remove the orphaned intent.
		} else if err != nil {
			return err
		}
		queue(subagentTaskKey{id: root}).addModel(change.RootID)
	}
	changes, err = s.Store.PendingMaintenance(ctx, agentModelPriorityChangeKind)
	if err != nil {
		return err
	}
	for _, raw := range changes {
		var change agentModelPriorityChange
		if err := json.Unmarshal(raw, &change); err != nil {
			return err
		}
		queue(subagentTaskKey{id: change.AgentID, agent: true}).addModel(change.AgentID)
	}
	return nil
}

func (s *Service) subagentWorker() {
	defer s.subagentWorkers.Done()
	ctx := s.ctx
	var running sync.WaitGroup
	defer running.Wait()

	routes := s.Store.Watch(persistence.ChangeKey{Kind: "sessions"})
	defer routes.Close()
	execution := s.Store.Watch(
		persistence.ChangeKey{Kind: "subagent_settings"},
		persistence.ChangeKey{Kind: "agents"},
		persistence.ChangeKey{Kind: "models"},
		persistence.ChangeKey{Kind: "providers"},
		persistence.ChangeKey{Kind: "subagent_activation"},
	)
	defer execution.Close()
	models := s.Store.Watch(
		persistence.ChangeKey{Kind: subagentModelChangeKind},
		persistence.ChangeKey{Kind: agentModelPriorityChangeKind},
	)
	defer models.Close()
	routeChanges, execChanges, modelChanges := routes.Changes(), execution.Changes(), models.Changes()
	work := newSubagentWork()
	pending := map[subagentTaskKey]*subagentTask{}
	// Collect new notifications while a tree runs. A parent can reach idle
	// before the result identifying a waiting child comes back to the scheduler.
	active := map[subagentTaskKey]map[string]struct{}{}
	retryAt := map[subagentTaskKey]time.Time{}
	done := make(chan subagentTaskResult, subagentWorkerLimit)
	queue := func(key subagentTaskKey) *subagentTask {
		if pending[key] == nil {
			pending[key] = &subagentTask{}
		}
		return pending[key]
	}
	queueSession := func(id string) {
		queue(subagentTaskKey{id: work.root(id)}).addSession(id)
	}
	queueDirty := func(dirty map[string]struct{}) {
		for id := range dirty {
			if deferred, running := active[subagentTaskKey{id: work.root(id)}]; running {
				deferred[id] = struct{}{}
				continue
			}
			work.route(id, queueSession)
		}
	}

	refreshRoutes, refreshModels, changedExecution := true, true, false
	var routeRetry, modelRetry time.Time
	timer := time.NewTimer(time.Hour)
	timer.Stop()
	defer timer.Stop()
	for ctx.Err() == nil {
		dirty, full := s.takeSubagentWork()
		now := time.Now()
		if refreshRoutes || full || !routeRetry.IsZero() && !routeRetry.After(now) {
			refreshRoutes, routeRetry = false, time.Time{}
			if changed, err := s.loadSubagentRoutes(ctx, work); err != nil {
				routeRetry = now.Add(subagentRetryDelay)
			} else {
				for _, id := range changed {
					queueSession(id)
				}
			}
		}
		if changedExecution || full {
			changedExecution = false
			for id := range work.parents {
				queueSession(id)
			}
		}
		if refreshModels || full || !modelRetry.IsZero() && !modelRetry.After(now) {
			refreshModels, modelRetry = false, time.Time{}
			if err := s.queueSubagentModels(ctx, queue); err != nil {
				modelRetry = now.Add(subagentRetryDelay)
			}
		}
		queueDirty(dirty)
		var next time.Time
		useDeadline := func(at time.Time) {
			if !at.IsZero() && (next.IsZero() || at.Before(next)) {
				next = at
			}
		}
		useDeadline(routeRetry)
		useDeadline(modelRetry)
		for key, task := range pending {
			if len(active) >= subagentWorkerLimit {
				break
			}
			if _, running := active[key]; running {
				continue
			}
			if at := retryAt[key]; at.After(now) {
				useDeadline(at)
				continue
			}
			delete(pending, key)
			delete(retryAt, key)
			active[key] = map[string]struct{}{}
			running.Go(func() { done <- s.runSubagentTask(ctx, key, task) })
		}
		timer.Stop()
		var deadline <-chan time.Time
		if !next.IsZero() {
			timer.Reset(max(time.Until(next), 0))
			deadline = timer.C
		}
		select {
		case <-ctx.Done():
			return
		case check := <-s.subagentIdle:
			// The worker owns the retry and delivery queues. Check its pending
			// signals too: a queued child may not have a runtime yet.
			idle := len(active) == 0 && len(pending) == 0 && len(work.waiting) == 0 && next.IsZero()
			select {
			case <-routeChanges:
				idle = false
			case <-execChanges:
				idle = false
			case <-modelChanges:
				idle = false
			case <-s.subagentWake:
				idle = false
			default:
			}
			check <- idle
		case <-s.subagentWake:
		case <-routeChanges:
			routeChanges, refreshRoutes = routes.Changes(), true
		case <-execChanges:
			execChanges, changedExecution = execution.Changes(), true
		case <-modelChanges:
			modelChanges, refreshModels = models.Changes(), true
		case <-deadline:
		case result := <-done:
			deferred := active[result.key]
			delete(active, result.key)
			for _, session := range result.sessions {
				if _, exists := work.parents[session.id]; exists {
					session.observe(work)
					if session.retry() {
						queue(result.key).addSession(session.id)
						retryAt[result.key] = time.Now().Add(subagentRetryDelay)
					}
				}
			}
			for _, id := range result.modelRetry {
				queue(result.key).addModel(id)
				retryAt[result.key] = time.Now().Add(subagentRetryDelay)
			}
			queueDirty(deferred)
		}
	}
}
