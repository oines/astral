package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/keylock"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/workgraph"
)

// A Core commit only marks a session dirty. No payloads or media survive the
// callback, and no Host transaction runs under the Core session lock.
type workSourceWorker struct {
	s     *Service
	mu    sync.Mutex
	dirty map[string]bool
	wake  chan struct{}
	done  chan struct{}
	locks keylock.Locks
}

type workSourceCursor struct {
	Rollout string `json:"rollout"`
	Head    string `json:"head"`
}

func newWorkSourceWorker(s *Service) *workSourceWorker {
	return &workSourceWorker{s: s, dirty: map[string]bool{}, wake: make(chan struct{}, 1)}
}

func (w *workSourceWorker) notify(id string) {
	w.mu.Lock()
	w.dirty[id] = true
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Work IDs are allocated by the Bot's store. Only a successful creation
// receipt identifies the work this call created. In particular, update also
// returns an id, and a child inspection returns no assignment at all.
func createdWorkID(e *core.Entry) string {
	if e.Kind != core.EntryToolResult || e.Tool == nil || e.Tool.Result == nil || e.Tool.Result.IsError {
		return ""
	}
	switch e.Tool.Invocation.Call.Name {
	case "work":
		var a struct {
			Op string `json:"op"`
		}
		var result struct {
			ID string `json:"id"`
		}
		if json.Unmarshal(e.Tool.Invocation.Call.Arguments, &a) == nil && a.Op == "add" && json.Unmarshal(e.Tool.Result.Details, &result) == nil {
			return result.ID
		}
	case "spawn_agent", "agent_control":
		var result struct {
			WorkID string `json:"work_id"`
		}
		if json.Unmarshal(e.Tool.Result.Details, &result) == nil {
			return result.WorkID
		}
	}
	return ""
}

func (w *workSourceWorker) committed(id string, entries []core.Entry) {
	for i := range entries {
		e := &entries[i]
		if createdWorkID(e) != "" || e.InputID != "" && e.Message != nil && e.Message.Role == core.RoleUser &&
			(e.Message.ContextKind == subagentUpdateKind || bytes.Contains(e.Message.Metadata, []byte(`"work_refs"`)) || bytes.Contains(e.Message.Metadata, []byte(`"work_id"`))) {
			w.notify(id)
			return
		}
	}
}

func (w *workSourceWorker) run(ctx context.Context) {
	// Only sessions that used the graph have a durable checkpoint. Opening
	// an old workspace must not trigger a backfill of its chat transcripts.
	for {
		ids, err := w.s.Store.WorkScanSessions(ctx)
		if err == nil {
			for _, id := range ids {
				w.notify(id)
			}
			break
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		}
		w.mu.Lock()
		batch := w.dirty
		w.dirty = map[string]bool{}
		w.mu.Unlock()
		var retry []string
		for id := range batch {
			if ctx.Err() != nil {
				return
			}
			if err := w.sync(ctx, id, false); err != nil && !domain.IsMissing(err) && !errors.Is(err, core.ErrNotFound) {
				retry = append(retry, id)
			}
		}
		if len(retry) > 0 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(time.Second):
			}
			for _, id := range retry {
				w.notify(id)
			}
		}
	}
}

// Join only this writer before a tool references a just-applied input or
// report. Unrelated sessions and model preparation never wait for this worker.
func (r *runtime) prepareWorkSources(ctx context.Context, refs ...string) error {
	return r.service.workSources.sync(ctx, r.id, true, refs...)
}

// SyncWorkSources makes a just-applied anchor available to Recall even if
// this session has not called work yet. It never opens or runs the session.
func (s *Service) SyncWorkSources(ctx context.Context, sessionID string) error {
	return s.SyncWorkAnchor(ctx, sessionID, "")
}

// SyncWorkAnchor resolves an older user or report ID only on demand. Other
// sessions' anchors must come from their own authorized, indexed sources.
func (s *Service) SyncWorkAnchor(ctx context.Context, sessionID, id string) error {
	if scope, scoped := persistence.CurrentSessionScope(ctx); scoped && scope.SessionID != sessionID {
		return domain.Missing("work sources", sessionID)
	}
	if !s.WorkGraphAvailable(sessionID) {
		return domain.Missing("work sources", sessionID)
	}
	return s.workSources.sync(ctx, sessionID, true, id)
}

func (w *workSourceWorker) sync(ctx context.Context, id string, create bool, refs ...string) error {
	unlock, err := w.locks.Lock(ctx, id)
	if err != nil {
		return err
	}
	defer unlock()
	s := w.s
	saved, err := s.Store.WorkScan(ctx, id)
	if err != nil || saved == "" && !create {
		return err
	}
	// Includes recovery of dormant sessions after restart. An old checkpoint
	// must not cause any history reads while its Bot is paused.
	if !create && !s.WorkGraphAvailable(id) {
		return nil
	}
	var cursor workSourceCursor
	if saved != "" {
		if err = json.Unmarshal([]byte(saved), &cursor); err != nil {
			return err
		}
	}
	stop := cursor.Head
	// Live sessions expose the confirmed branch head without copying an
	// in-flight tool batch. Recovery needs only the last local history key,
	// not an execution checkpoint or an opened runtime.
	var head string
	if live := s.acquireCachedRuntime(id); live != nil {
		if session := live.core.Load(); session != nil {
			cursor.Rollout, head = session.RolloutID(), session.Head()
		}
		live.releaseRuntime()
	}
	if head == "" && cursor.Rollout != "" {
		last, readErr := s.CoreStore.Scan(ctx, cursor.Rollout, core.Query{SessionID: id, HistoryOnly: true, Reverse: true, Limit: 1, MaxBytes: 128 << 20})
		if readErr != nil || len(last.Records) == 0 {
			return readErr
		}
		head = last.Records[0].Entry.ID
	} else if head == "" {
		state, readErr := s.CoreStore.LoadState(ctx, id)
		if readErr != nil {
			return readErr
		}
		cursor.Rollout, head = state.RolloutID, state.Branch.HeadID
	}
	if head == "" {
		return nil
	}
	var pending map[string]bool
	var origin domain.Session
	for _, ref := range refs {
		if !strings.HasPrefix(ref, "u_") && !strings.HasPrefix(ref, "r_") {
			continue
		}
		if origin.ID == "" {
			if err := s.Store.Get(ctx, "sessions", id, &origin); err != nil {
				return err
			}
		}
		if _, err := s.Store.WorkSource(ctx, origin.AgentID, ref); domain.IsMissing(err) {
			if pending == nil {
				pending = map[string]bool{}
			}
			pending[ref] = true
		} else if err != nil {
			return err
		}
	}
	if stop == head && len(pending) == 0 {
		return nil
	}
	var sources []domain.WorkSource
	if stop != "" && head != stop {
		q := core.Query{PathHead: head, StopID: stop, Limit: 32, MaxBytes: 128 << 20}
		for {
			page, err := s.CoreStore.Scan(ctx, cursor.Rollout, q)
			if err != nil {
				return err
			}
			for i := range page.Records {
				e := &page.Records[i].Entry
				if e.SessionID != id || e.ID == stop {
					continue
				}
				src, err := w.source(ctx, cursor.Rollout, head, e)
				if err != nil {
					return err
				}
				if src.ID != "" {
					sources = append(sources, src)
					delete(pending, src.ID)
				}
			}
			if page.Next == "" {
				break
			}
			if q.Cursor == page.Next {
				return core.ErrCorrupt
			}
			q.Cursor = page.Next
		}
	}
	// Discovery gets a small recent sample. An explicit anchor instead
	// requests just that input, regardless of how much time has elapsed.
	if stop == "" || len(pending) > 0 {
		found, err := w.findApplied(ctx, id, cursor.Rollout, head, pending)
		if err != nil {
			return err
		}
		sources = append(sources, found...)
	}
	if stop == head && len(sources) == 0 {
		return nil
	}
	return s.Store.Update(ctx, func(tx *persistence.Tx) error {
		var session domain.Session
		if err := tx.Get(ctx, "sessions", id, &session); err != nil {
			return err
		}
		if session.Deletion != nil {
			return nil
		}
		var bot domain.Agent
		if err := tx.Get(ctx, "agents", session.AgentID, &bot); err != nil {
			return err
		}
		if bot.WorkGraphDisabled || bot.Deletion {
			return nil
		}
		for i := len(sources) - 1; i >= 0; i-- {
			err := s.WorkGraph.RecordSourceTx(ctx, tx, session.AgentID, sources[i])
			// A source may have been erased or revoked while the batch
			// was queued. Never restore it or block unrelated disclosures.
			if err != nil && !domain.IsMissing(err) {
				return err
			}
		}
		cursor.Head = head
		return tx.SetWorkScan(ctx, id, string(encode(cursor)))
	})
}

// Scan only tiny consumption records. Loading every original queued input
// would also reconstruct all its image attachments. After an ID matches,
// read the exact committed message (never a pending or withdrawn draft).
func (w *workSourceWorker) findApplied(ctx context.Context, session, rollout, head string, wanted map[string]bool) ([]domain.WorkSource, error) {
	var found []domain.WorkSource
	targeted := len(wanted) > 0
	q := core.Query{SessionID: session, Kind: core.EntryInputConsumed, Reverse: true, Limit: 8}
	if targeted {
		q.Limit = core.DefaultPageSize
	}
	for {
		page, err := w.s.CoreStore.Scan(ctx, rollout, q)
		if err != nil {
			return nil, err
		}
		for i := range page.Records {
			input := page.Records[i].Entry.Input
			if input == nil || input.ID == "" {
				continue
			}
			if targeted && !wanted[workgraph.AnchorID("u", session, input.ID)] && !wanted[workgraph.AnchorID("r", session, input.ID)] {
				continue
			}
			kind := core.EntryMessage
			if input.Kind == core.InputContext {
				kind = core.EntryContext
			}
			matches, err := w.s.CoreStore.Scan(ctx, rollout, core.Query{SessionID: session, Reference: input.ID, Kind: kind, Limit: 1, MaxBytes: 128 << 20})
			if err != nil {
				return nil, err
			}
			if len(matches.Records) == 0 {
				continue
			}
			e := &matches.Records[0].Entry
			if e.SessionID != session || e.InputID != input.ID {
				continue
			}
			src, err := w.source(ctx, rollout, head, e)
			if err != nil {
				return nil, err
			}
			if src.ID == "" || targeted && !wanted[src.ID] {
				continue
			}
			found = append(found, src)
			delete(wanted, src.ID)
			if targeted && len(wanted) == 0 {
				return found, nil
			}
		}
		if !targeted || page.Next == "" {
			return found, nil
		}
		if page.Next == q.Cursor {
			return nil, core.ErrCorrupt
		}
		q.Cursor = page.Next
	}
}

func (w *workSourceWorker) source(ctx context.Context, rollout, head string, e *core.Entry) (domain.WorkSource, error) {
	var src domain.WorkSource
	if e.InputID != "" && e.Message != nil && e.Message.Role == core.RoleUser {
		var m struct {
			Anchor string   `json:"work_anchor"`
			Refs   []string `json:"work_refs"`
			WorkID string   `json:"work_id"`
			Child  string   `json:"child_session_id"`
			RunID  string   `json:"run_id"`
			Source string   `json:"source"`
		}
		if json.Unmarshal(e.Message.Metadata, &m) != nil {
			return src, nil
		}
		switch {
		case e.Message.ContextKind == subagentUpdateKind && m.Anchor != "" && m.Child != "":
			src.Kind, src.ID = "report", workgraph.AnchorID("r", e.SessionID, e.InputID)
			src.ChildSessionID, src.RunID, src.WorkID = m.Child, m.RunID, m.WorkID
		case e.Message.ContextKind == "astral.subagent_instruction" && m.WorkID != "":
			src.Kind, src.ID = "delegation", workgraph.AnchorID("e", e.SessionID, e.ID+":0")
			src.WorkID, src.RunID = m.WorkID, e.RunID
		case (m.Source == "web" || m.Source == "acp") && m.Anchor != "":
			src.Kind, src.ID = "user", workgraph.AnchorID("u", e.SessionID, e.InputID)
			src.Refs, src.RunID = m.Refs, e.RunID
		case m.Source == "im" && e.Message.ContextKind == "im.observation":
			src.Kind, src.ID = "user", workgraph.AnchorID("u", e.SessionID, e.InputID)
			src.RunID = e.RunID
		default:
			return src, nil
		}
		src.InputID, src.EntryID = e.InputID, e.ID
	} else if id := createdWorkID(e); id != "" {
		inv := e.Tool.Invocation
		assistant, err := w.s.CoreStore.Get(ctx, rollout, inv.AssistantID)
		if err != nil {
			return src, err
		}
		if assistant.Entry.SessionID != e.SessionID || assistant.Entry.Message == nil {
			return src, nil
		}
		part, ok := workCallPart(assistant.Entry.Message, inv.Call.ID)
		if !ok {
			return src, nil
		}
		src.Kind, src.EntryID, src.Part = "entry", inv.AssistantID, part
		src.ID = workgraph.AnchorID("e", e.SessionID, inv.AssistantID+":"+strconv.Itoa(part))
		src.WorkID = id
		src.ExecutionID, src.RunID, src.CallID = inv.ExecutionID, e.RunID, inv.Call.ID
	} else {
		return src, nil
	}
	src.SessionID, src.RolloutID, src.HeadID, src.CreatedAt = e.SessionID, rollout, head, e.Time
	return src, nil
}

// Recall indexes assistant text and tool calls, excluding reasoning and
// other provider-only blocks. Call ID disambiguates parallel delegations.
func workCallPart(m *core.Message, callID string) (int, bool) {
	index := 0
	for _, part := range m.Content {
		if part.Type == "tool_call" && part.ToolCall != nil {
			if part.ToolCall.ID == callID {
				return index, true
			}
			index++
		} else if part.Type == "text" && part.Text != "" {
			index++
		}
	}
	return 0, false
}
