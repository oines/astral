package httpapi

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"time"

	core "github.com/oines/astral-core"

	"github.com/oines/astral/internal/computers"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/filestream"
	"github.com/oines/astral/internal/gateway"
	"github.com/oines/astral/internal/harness"
	"github.com/oines/astral/internal/httpcontract"
	"github.com/oines/astral/internal/persistence"
)

type Snapshot struct {
	Epoch                      string                    `json:"epoch"`
	View                       harness.View              `json:"view"`
	History                    gateway.HistoryPage       `json:"history"`
	Trace                      gateway.HistoryPage       `json:"trace"`
	SubagentActivity           []domain.SubagentActivity `json:"subagent_activity"`
	SubagentActivityCursor     string                    `json:"subagent_activity_cursor"`
	SubagentActivityNextCursor string                    `json:"subagent_activity_next_cursor,omitempty"`
	Processes                  []harness.ProcessStatus   `json:"processes,omitempty"`
}
type Event struct {
	ToolPreview            *harness.ToolPreview      `json:"tool_preview,omitempty"`
	Epoch                  string                    `json:"epoch"`
	Core                   *core.Event               `json:"core,omitempty"`
	Entry                  *core.Entry               `json:"entry,omitempty"`
	View                   *harness.View             `json:"view,omitempty"`
	SubagentActivity       []domain.SubagentActivity `json:"subagent_activity,omitempty"`
	SubagentActivityCursor string                    `json:"subagent_activity_cursor,omitempty"`
	Process                *harness.ProcessStatus    `json:"process,omitempty"`
	ActivityStatus         *harness.ActivityStatus   `json:"activity_status,omitempty"`
}

type Resync struct {
	Reason string `json:"reason"`
}

const sessionTimelineOperation = "sessionTimeline"

func (a *API) stream(suffix, id, content string, handler http.HandlerFunc, botSession func(*http.Request) string) {
	path := "/api/v1" + suffix
	op := httpcontract.Operation{Method: "GET", Path: path, ID: id, Tag: "Streams", Auth: true, ContentType: content, Query: []httpcontract.Parameter{{Name: "session_id"}, {Name: "download", Type: "boolean"}}}
	switch id {
	case "sessionEvents":
		op.Events = map[string]reflect.Type{"snapshot": reflect.TypeFor[Snapshot](), "state": reflect.TypeFor[Event](), "event": reflect.TypeFor[Event](), "resync": reflect.TypeFor[Resync]()}
	case "sessionProcessOutput":
		op.Events = map[string]reflect.Type{"snapshot": reflect.TypeFor[harness.ProcessOutputSnapshot](), "update": reflect.TypeFor[harness.ProcessOutputUpdate](), "done": reflect.TypeFor[harness.ProcessOutputUpdate]()}
	}
	describe := a.Contract.Describe
	if id == "fileContent" {
		describe = a.Contract.DescribeContent
	}
	describe(op)
	a.mux.HandleFunc("GET "+path, handler)
	if botSession != nil && a.botMux != nil {
		describe(a.botRawRoute(op, handler, botSession))
	}
}

func (a *API) streamRoutes() {
	a.stream("/sessions/{id}/events", "sessionEvents", "text/event-stream", a.events, sessionPathID)
	if a.hasComputers() {
		a.stream("/sessions/{id}/processes/{execution}/output", "sessionProcessOutput", "text/event-stream", a.processOutput, sessionPathID)
	}
	a.stream("/sessions/{id}/entries/{entry}/images/{index}", "historyImage", "application/octet-stream", a.historyImage, sessionPathID)
	sessionRoute[httpcontract.Empty, gateway.HistoryPage](a, "GET", "/sessions/{id}/timeline", sessionTimelineOperation, "Sessions", func(r *http.Request, _ httpcontract.Empty) (gateway.HistoryPage, error) {
		query := r.URL.Query()
		page := gateway.HistoryPage{Entries: []core.Entry{}}
		anchor, reference := query.Get("around_entry"), query.Get("around_reference")
		if anchor != "" || reference != "" {
			if botID(r) != "" || query.Get("trace") != "true" || query.Has("activity_cursor") || query.Has("cursor") || anchor != "" && reference != "" {
				return page, domain.Invalid("An entry window requires an Owner trace without cursors")
			}
			return timelineWindow(r.Context(), a.Config.Harness.CoreStore, r.PathValue("id"), anchor, reference, limit(r, 60))
		}
		view := historyView(r, "timeline")
		cursor, err := a.historyCursor(r, view)
		if err != nil {
			return page, err
		}
		if !query.Has("activity_cursor") || cursor != "" || query.Get("trace") == "true" {
			page, err = timelineHistory(r.Context(), a.Config.Harness.CoreStore, r.PathValue("id"), cursor, limit(r, 60), query.Get("trace") == "true")
			if err != nil {
				return page, err
			}
			page.NextCursor = a.historyNextCursor(r, view, page.NextCursor)
		}
		if query.Has("activity_cursor") && query.Get("trace") != "true" {
			activity, err := a.Config.Harness.SubagentActivities(r.Context(), r.PathValue("id"), query.Get("activity_cursor"), limit(r, 60), true)
			if err != nil {
				return page, err
			}
			page.SubagentActivity, page.SubagentActivityCursor, page.SubagentActivityNextCursor = activity.Activities, activity.Cursor, activity.NextCursor
		}
		return page, nil
	}, httpcontract.Parameter{Name: "around_entry", Description: "Read a bounded Owner trace window around a committed entry."},
		httpcontract.Parameter{Name: "around_reference", Description: "Center an Owner trace on an applied input or tool execution."},
		httpcontract.Parameter{Name: "cursor"}, httpcontract.Parameter{Name: "activity_cursor"}, httpcontract.Parameter{Name: "limit", Type: "integer"}, httpcontract.Parameter{Name: "trace", Type: "boolean"})

	// Event schemas are part of the contract even though EventSource has its own
	// lifecycle and must not be represented as a normal JSON mutation.
	sessionRoute[httpcontract.Empty, Snapshot](a, "GET", "/sessions/{id}/snapshot", "sessionSnapshot", "Sessions", func(r *http.Request, _ httpcontract.Empty) (Snapshot, error) {
		return a.snapshot(r)
	})
	sharedBotRoute[httpcontract.Empty, Event](a, "GET", "/event-schema", "eventSchema", "System", func(r *http.Request, _ httpcontract.Empty) (Event, error) {
		return Event{Epoch: a.Config.Harness.RuntimeID}, nil
	})
}
func (a *API) snapshot(r *http.Request) (Snapshot, error) {
	snapshot, err := a.Config.Harness.Snapshot(r.Context(), r.PathValue("id"))
	if err != nil {
		return Snapshot{}, err
	}
	return a.snapshotAt(r, snapshot.EventSequence)
}

// The watermark must be captured before parallel reads. A newer View may
// observe a commit that an earlier history page has not seen; advertising that
// newer event sequence would make the browser discard its queued committed event.
func (a *API) snapshotAt(r *http.Request, watermark uint64) (Snapshot, error) {
	h := a.Config.Harness
	snapshot := Snapshot{Epoch: h.RuntimeID}
	var viewErr, historyErr, traceErr, activityErr, processErr error
	var reads sync.WaitGroup
	reads.Add(5)
	go func() { defer reads.Done(); snapshot.View, viewErr = h.View(r.Context(), r.PathValue("id")) }()
	go func() {
		defer reads.Done()
		snapshot.History, historyErr = timelineHistory(r.Context(), h.CoreStore, r.PathValue("id"), "", 60, false)
	}()
	go func() {
		defer reads.Done()
		var activity domain.SubagentActivityPage
		activity, activityErr = h.SubagentActivities(r.Context(), r.PathValue("id"), "", 60, true)
		snapshot.SubagentActivity, snapshot.SubagentActivityCursor, snapshot.SubagentActivityNextCursor = activity.Activities, activity.Cursor, activity.NextCursor
	}()
	go func() {
		defer reads.Done()
		snapshot.Trace, traceErr = timelineHistory(r.Context(), h.CoreStore, r.PathValue("id"), "", 60, true)
	}()
	go func() {
		defer reads.Done()
		snapshot.Processes, processErr = h.SessionProcesses(r.Context(), r.PathValue("id"))
	}()
	reads.Wait()
	if viewErr != nil {
		return snapshot, viewErr
	}
	if historyErr != nil {
		return snapshot, historyErr
	}
	if traceErr != nil {
		return snapshot, traceErr
	}
	if activityErr != nil {
		return snapshot, activityErr
	}
	if processErr != nil {
		return snapshot, processErr
	}
	snapshot.View.EventSequence = min(snapshot.View.EventSequence, watermark)

	// History already includes accepted messages and tool results. Avoid sending
	// those bodies a second time in the operational tail.
	seen := map[string]bool{}
	for _, entry := range snapshot.History.Entries {
		seen[entry.ID] = true
	}
	trace := snapshot.Trace.Entries[:0]
	for _, entry := range snapshot.Trace.Entries {
		if !seen[entry.ID] {
			trace = append(trace, entry)
		}
	}
	snapshot.Trace.Entries = trace
	snapshot.History.NextCursor = a.historyNextCursor(r, "timeline", snapshot.History.NextCursor)
	snapshot.Trace.NextCursor = a.historyNextCursor(r, "timeline/trace", snapshot.Trace.NextCursor)
	return snapshot, nil
}
func (a *API) events(w http.ResponseWriter, r *http.Request) {
	h := a.Config.Harness
	subscription, err := h.SubscribeSession(r.Context(), r.PathValue("id"), 256)
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	// Subscribe first: a commit during snapshot reads is queued, then reconciled
	// by its persistent Entry ID. A reconnect always receives a fresh snapshot.
	defer subscription.Close()
	hostChanges := h.WatchSession(r.PathValue("id"))
	defer hostChanges.Close()
	resources := h.Store.Watch(
		persistence.ChangeKey{Kind: "sessions", ID: r.PathValue("id")},
		persistence.ChangeKey{Kind: "agents"},
		persistence.ChangeKey{Kind: "models"},
		persistence.ChangeKey{Kind: "providers"},
		persistence.ChangeKey{Kind: "im_inbox_pause"},
	)
	defer resources.Close()
	resourceChanges := resources.Changes()
	activityWatch := h.Store.Watch(persistence.ChangeKey{Kind: persistence.SubagentActivityKind, ID: r.PathValue("id")})
	defer activityWatch.Close()
	activityChanges := activityWatch.Changes()
	processChanges, stopProcessWatch := h.WatchProcesses(r.PathValue("id"))
	defer stopProcessWatch()
	boundary, err := h.Snapshot(r.Context(), r.PathValue("id"))
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	snapshot, err := a.snapshotAt(r, boundary.EventSequence)
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(kind, id string, value any) bool {
		raw, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return false
		}
		_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if id != "" {
			if _, err = fmt.Fprintf(w, "id: %s\n", id); err != nil {
				return false
			}
		}
		if _, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw); err != nil {
			return false
		}
		return controller.Flush() == nil
	}
	if !send("snapshot", h.RuntimeID, snapshot) {
		return
	}
	sentCoreSequence := boundary.EventSequence
	var pendingActivity harness.ActivityStatus
	var toolPreviews harness.ToolPreviews
	sendActivity := func() bool {
		if pendingActivity.Seq == 0 || pendingActivity.CoreSequence > sentCoreSequence {
			return true
		}
		ok := send("event", "", Event{Epoch: h.RuntimeID, ActivityStatus: &pendingActivity})
		pendingActivity = harness.ActivityStatus{}
		return ok
	}
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	lastView, _ := json.Marshal(snapshot.View)
	activityCursor := snapshot.SubagentActivityCursor
	refreshActivity := func() bool {
		for {
			page, err := h.SubagentActivities(r.Context(), r.PathValue("id"), activityCursor, 100, false)
			if err != nil {
				_ = send("resync", "", Resync{Reason: "Subagent activity changed"})
				return false
			}
			if len(page.Activities) == 0 {
				return true
			}
			if !send("event", "", Event{Epoch: h.RuntimeID, SubagentActivity: page.Activities, SubagentActivityCursor: page.Cursor}) {
				return false
			}
			activityCursor = page.Cursor
			if page.NextCursor == "" {
				return true
			}
		}
	}
	refresh := func() bool {
		view, viewErr := h.View(r.Context(), r.PathValue("id"))
		if viewErr != nil {
			_ = send("resync", "", Resync{Reason: "Session view changed"})
			return false
		}
		raw, _ := json.Marshal(view)
		if string(raw) == string(lastView) {
			return true
		}
		lastView = raw
		return send("state", "", Event{Epoch: h.RuntimeID, View: &view})
	}
	for {
		select {
		case <-r.Context().Done():
			return
		case <-activityChanges:
			activityChanges = activityWatch.Changes()
			if !refreshActivity() {
				return
			}
		case status, ok := <-processChanges:
			if !ok {
				return
			}
			s := status
			if !send("event", "", Event{Epoch: h.RuntimeID, Process: &s}) {
				return
			}
		case _, ok := <-hostChanges.C:
			if !ok || !refresh() {
				return
			}
		case <-resourceChanges:
			// Rearm before reading: a write during View must remain pending.
			resourceChanges = resources.Changes()
			if !refresh() {
				return
			}
		case frame, ok := <-subscription.Events:
			if !ok {
				_ = send("resync", "", Resync{Reason: "event subscription ended; reconnect to reconcile durable history"})
				return
			}
			if frame.Activity != nil {
				pendingActivity = *frame.Activity
				if !sendActivity() {
					return
				}
				continue
			}
			event := *frame.Core
			preview := toolPreviews.Observe(&event)
			// Durable content is sent once in Entry. Model events only need their
			// ordered text deltas; opaque provider payloads are not UI data.
			event.Message = nil
			if event.Progress != nil {
				progress := *event.Progress
				progress.Details = nil
				event.Progress = &progress
			}
			if event.Model != nil {
				model := *event.Model
				model.Data = nil
				model.Metadata = nil
				event.Model = &model
			}
			envelope := Event{Epoch: h.RuntimeID, Core: &event, ToolPreview: preview}
			refreshView := event.Type == core.EventRunStart || event.Type == core.EventRunEnd || event.Type == core.EventApproval || event.Type == core.EventContextApplied || event.Attempt != nil || event.Type == core.EventMaintenanceStart || event.Type == core.EventMaintenanceEnd
			if frame.Entry != nil {
				entry, unit := timelineProjection(*frame.Entry)
				if unit != "" || entry.Run != nil {
					envelope.Entry = &entry
				}
				refreshView = refreshView || entryChangesView(entry)
			}
			if refreshView {
				view, viewErr := h.View(r.Context(), r.PathValue("id"))
				if viewErr != nil {
					_ = send("resync", "", Resync{Reason: "Session view changed"})
					return
				}
				envelope.View = &view
				lastView, _ = json.Marshal(view)
			}
			if !send("event", fmt.Sprintf("%s:%d", h.RuntimeID, event.Sequence), envelope) {
				return
			}
			sentCoreSequence = max(sentCoreSequence, event.Sequence)
			if !sendActivity() {
				return
			}
		case <-keepalive.C:
			_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if _, err = io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			if controller.Flush() != nil {
				return
			}
		}
	}
}

func (a *API) processOutput(w http.ResponseWriter, r *http.Request) {
	h := a.Config.Harness
	snapshot, sub, err := h.ObserveProcessOutput(r.Context(), r.PathValue("id"), r.PathValue("execution"))
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	if sub != nil {
		defer sub.Close()
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	controller := http.NewResponseController(w)
	send := func(kind string, value any) bool {
		raw, marshalErr := json.Marshal(value)
		if marshalErr != nil {
			return false
		}
		_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
		if _, writeErr := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", kind, raw); writeErr != nil {
			return false
		}
		return controller.Flush() == nil
	}
	if !send("snapshot", snapshot) {
		return
	}
	if sub == nil {
		_ = send("done", harness.ProcessOutputUpdate{Done: true, ExitCode: snapshot.ExitCode, Error: snapshot.Error, Truncated: snapshot.Truncated})
		return
	}
	updates := make(chan harness.ProcessOutputUpdate, 4)
	go func() {
		defer close(updates)
		for {
			update, ok := sub.Next(r.Context())
			if !ok {
				return
			}
			select {
			case updates <- update:
			case <-r.Context().Done():
				return
			}
			if update.Done {
				return
			}
		}
	}()
	keepalive := time.NewTicker(15 * time.Second)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case update, ok := <-updates:
			if !ok {
				return
			}
			if update.Chunk != "" || update.Reset {
				if !send("update", update) {
					return
				}
			}
			if update.Done {
				_ = send("done", update)
				return
			}
		case <-keepalive.C:
			_ = controller.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if _, writeErr := io.WriteString(w, ": keepalive\n\n"); writeErr != nil {
				return
			}
			if controller.Flush() != nil {
				return
			}
		}
	}
}

func entryChangesView(entry core.Entry) bool {
	if entry.IsHistory() {
		return true
	}
	switch entry.Kind {
	case core.EntryApprovalRequested, core.EntryApprovalDecided, core.EntryInputQueued,
		core.EntryInputRequeued, core.EntryInputConsumed, core.EntryInputCleared, core.EntryRun:
		return true
	}
	return false
}
func (a *API) exportRollout(w http.ResponseWriter, r *http.Request) {
	session, release, err := a.Config.Harness.Core(r.Context(), r.PathValue("id"))
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	defer release()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": session.ID() + ".jsonl"}))
	w.Header().Set("Cache-Control", "no-store")
	stream := httpcontract.JSONStream(w, r, http.StatusOK)
	a.streamRollout(r.Context(), session, json.NewEncoder(stream))
	_ = stream.Close()
}

func (a *API) streamRollout(ctx context.Context, session *core.Session, encoder *json.Encoder) {
	state := session.State()
	if err := encoder.Encode(map[string]any{"format": "astral-rollout-export", "version": 2, "session": state}); err != nil {
		return
	}
	// Capture finite attempt membership first. Each observed result already has
	// a durable history node, so scanning history afterwards includes every
	// referenced body even if the Session continues during the export.
	cursor := ""
	attemptsDone := false
	for {
		page, scanErr := session.Attempts().Scan(ctx, core.AttemptQuery{Cursor: cursor, Limit: 20, MaxBytes: 128 << 20})
		if scanErr != nil {
			panic(http.ErrAbortHandler)
		}
		for _, attempt := range page.Attempts {
			if attempt.Version > state.Version {
				attemptsDone = true
				break
			}
			if encoder.Encode(map[string]any{"type": "attempt", "attempt": attempt}) != nil {
				return
			}
		}
		if attemptsDone || page.Next == "" {
			break
		}
		cursor = page.Next
	}
	latest, err := a.Config.Harness.CoreStore.Scan(ctx, session.RolloutID(), core.Query{Reverse: true, Limit: 1, MaxBytes: 128 << 20})
	if err != nil {
		panic(http.ErrAbortHandler)
	}
	if len(latest.Records) == 0 {
		return
	}
	lastSequence := latest.Records[0].Entry.Sequence
	cursor = ""
	for {
		page, scanErr := a.Config.Harness.CoreStore.Scan(ctx, session.RolloutID(), core.Query{Cursor: cursor, Limit: 20, MaxBytes: 128 << 20})
		if scanErr != nil {
			panic(http.ErrAbortHandler)
		}
		for _, record := range page.Records {
			if record.Entry.Sequence > lastSequence {
				return
			}
			if encoder.Encode(map[string]any{"type": "entry", "record": record}) != nil {
				return
			}
		}
		if page.Next == "" {
			return
		}
		cursor = page.Next
	}
}

type UploadedAttachment struct {
	File domain.FileRef `json:"file"`
	URI  string         `json:"uri"`
}

func (a *API) upload(w http.ResponseWriter, r *http.Request) {
	if err := a.requireOwnerManagedSession(r); err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	h := a.Config.Harness
	var session domain.Session
	if err := h.Store.Get(r.Context(), "sessions", r.PathValue("id"), &session); err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	computerID := r.URL.Query().Get("computer_id")
	if computerID == "" {
		computerID = session.ComputerID
	}
	b, releaseB, err := h.Hub.Acquire(r.Context(), session.AgentID, session.ID, computerID, "")
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	if releaseB != nil {
		defer releaseB()
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		httpcontract.Failure(w, r, domain.Invalid("attachment filename is required"))
		return
	}
	// The embedding host may impose an account-specific http.MaxBytesReader.
	// Preserve its read error through the transfer so partial uploads are cancelled.
	ref, err := h.Files.Upload(r.Context(), b, name, r.Body)
	if err != nil {
		var oversized *http.MaxBytesError
		switch {
		case errors.As(err, &oversized):
			limit := fmt.Sprintf("%d bytes", oversized.Limit)
			if oversized.Limit%(1<<20) == 0 {
				limit = fmt.Sprintf("%d MiB", oversized.Limit>>20)
			}
			err = &domain.Error{Status: http.StatusRequestEntityTooLarge, Code: "attachment_too_large", Message: "Attachment exceeds the upload limit of " + limit + "."}
		case errors.Is(err, io.ErrUnexpectedEOF):
			err = domain.Invalid("Attachment upload interrupted before all bytes were received.")
		}
		httpcontract.Failure(w, r, err)
		return
	}
	httpcontract.JSON(w, 200, UploadedAttachment{File: ref, URI: filestream.URL(ref)})
}
func (a *API) fileContent(w http.ResponseWriter, r *http.Request) {
	h := a.Config.Harness
	var ref domain.FileRef
	if err := h.Store.Get(r.Context(), "files", r.PathValue("id"), &ref); err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	if bot := botID(r); bot != "" && ref.AgentID != bot {
		httpcontract.Failure(w, r, domain.Missing("File", ref.ID))
		return
	}
	sessionID := r.URL.Query().Get("session_id")
	if sessionID == "" {
		httpcontract.Failure(w, r, domain.Invalid("Session is required for source Computer access"))
		return
	}
	b, releaseB, err := h.Hub.Acquire(r.Context(), ref.AgentID, sessionID, ref.ComputerID, "")
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	if releaseB != nil {
		defer releaseB()
	}
	a.streamComputerFile(w, r, computers.Call{Binding: b, Path: ref.Path, Version: ref.Version}, ref.DisplayName, &ref.Size)
}

func (a *API) streamComputerFile(w http.ResponseWriter, r *http.Request, call computers.Call, displayName string, pinnedSize *int64) {
	hub := a.Config.Harness.Hub
	var selected computers.FileInfo
	var usedStat bool
	if raw := strings.TrimSpace(r.Header.Get("Range")); raw != "" {
		var offset, length int64
		var err error
		pinned := pinnedSize != nil && call.Version != ""
		if pinned {
			selected.Size = *pinnedSize
			offset, length, _, err = httpcontract.ParseRange(raw, selected.Size)
		}
		if !pinned || err != nil {
			// A failed range still goes through the source check before 416,
			// and unversioned files require current metadata.
			if err = hub.JSON(r.Context(), "file.stat", call, &selected); err != nil {
				httpcontract.Failure(w, r, fileBrowserError(err))
				return
			}
			usedStat = true
			offset, length, _, err = httpcontract.ParseRange(raw, selected.Size)
		}
		if err != nil {
			w.Header().Set("Accept-Ranges", "bytes")
			w.Header().Set("Content-Range", fmt.Sprintf("bytes */%d", selected.Size))
			httpcontract.JSON(w, http.StatusRequestedRangeNotSatisfiable, httpcontract.Error{Code: "invalid_range", Message: err.Error()})
			return
		}
		call.Offset, call.Length = offset, &length
	}
	meta, body, err := hub.Call(r.Context(), "file.read", call, nil)
	if err != nil {
		httpcontract.Failure(w, r, fileBrowserError(err))
		return
	}
	defer body.Close()
	var info computers.FileInfo
	if err := json.Unmarshal(meta, &info); err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	if call.Length != nil && (info.Size != selected.Size ||
		usedStat && !info.ModTime.Equal(selected.ModTime) ||
		!usedStat && info.Version != call.Version) {
		httpcontract.Failure(w, r, domain.Conflict("source file changed while selecting its byte range"))
		return
	}
	length := info.Size
	status := http.StatusOK
	if call.Length != nil {
		length, status = *call.Length, http.StatusPartialContent
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", call.Offset, call.Offset+length-1, info.Size))
	}
	w.Header().Set("Accept-Ranges", "bytes")
	w.Header().Set("Content-Length", strconv.FormatInt(length, 10))
	w.Header().Set("Content-Type", info.MediaType)
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "no-store")
	disposition := "attachment"
	download := r.URL.Query().Get("download")
	if download != "1" && download != "true" && inlineFileType(info.MediaType) {
		disposition = "inline"
	}
	if displayName == "" {
		displayName = info.Name
	}
	w.Header().Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": displayName}))
	w.WriteHeader(status)
	if _, err = io.Copy(w, body); err != nil {
		panic(http.ErrAbortHandler)
	}
}

func inlineFileType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	if err != nil {
		return false
	}
	switch mediaType {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif", "application/pdf",
		"audio/aac", "audio/flac", "audio/mp4", "audio/mpeg", "audio/ogg", "audio/wav", "audio/webm", "audio/x-wav",
		"video/mp4", "video/ogg", "video/webm", "video/quicktime":
		return true
	}
	return false
}
func images(value reflect.Value, out *[]core.Content) {
	if !value.IsValid() {
		return
	}
	if value.Kind() == reflect.Pointer || value.Kind() == reflect.Interface {
		if !value.IsNil() {
			images(value.Elem(), out)
		}
		return
	}
	if value.Type() == reflect.TypeFor[core.Content]() {
		part := value.Interface().(core.Content)
		if part.Type == "image" {
			*out = append(*out, part)
		}
		return
	}
	if value.Kind() == reflect.Struct {
		for i := 0; i < value.NumField(); i++ {
			if value.Type().Field(i).IsExported() {
				images(value.Field(i), out)
			}
		}
	}
	if value.Kind() == reflect.Slice || value.Kind() == reflect.Array {
		if value.Type().Elem().Kind() == reflect.Uint8 {
			return
		}
		for i := 0; i < value.Len(); i++ {
			images(value.Index(i), out)
		}
	}
}
func (a *API) historyImage(w http.ResponseWriter, r *http.Request) {
	entry, err := a.readSessionEntry(r, r.PathValue("entry"))
	if err != nil {
		httpcontract.Failure(w, r, err)
		return
	}
	all := []core.Content{}
	images(reflect.ValueOf(entry), &all)
	index, err := strconv.Atoi(r.PathValue("index"))
	if err != nil || index < 0 || index >= len(all) {
		httpcontract.Failure(w, r, domain.Missing("history image", r.PathValue("index")))
		return
	}
	part := all[index]
	if !strings.HasPrefix(part.MediaType, "image/") {
		httpcontract.Failure(w, r, domain.Invalid("history item is not an image"))
		return
	}
	var encoded string
	if json.Unmarshal(part.Data, &encoded) != nil {
		httpcontract.Failure(w, r, domain.Missing("frozen image payload", entry.ID))
		return
	}
	w.Header().Set("Content-Type", part.MediaType)
	w.Header().Set("Cache-Control", "private, max-age=86400, immutable")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'")
	w.Header().Set("X-Astral-Media-Source", "rollout")
	if _, err = io.CopyBuffer(w, base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)), make([]byte, 32<<10)); err != nil {
		panic(http.ErrAbortHandler)
	}
}
