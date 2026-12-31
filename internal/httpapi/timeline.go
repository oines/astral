package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/gateway"
)

// timelineProjection owns its presentation slices. Already-loaded execution details
// are complete: expanding them requires no second network request. Provider
// protocol data and image bytes remain outside the transcript response.
func timelineProjection(entry core.Entry) (core.Entry, string) {
	return projectTimelineEntry(entry, false)
}

func projectTimelineEntry(entry core.Entry, isAnchor bool) (core.Entry, string) {
	entry.Created = nil
	entry.Configuration = nil
	entry.Input = nil
	if entry.Compaction != nil {
		entry.Compaction = &core.CompactionRecord{
			HandoffID:    entry.Compaction.HandoffID,
			Summary:      entry.Compaction.Summary,
			Instructions: entry.Compaction.Instructions,
		}
	}
	entry.Approval = nil
	var visibleMetadata map[string]json.RawMessage
	if entry.Message != nil {
		message := *entry.Message
		var metadata map[string]json.RawMessage
		_ = json.Unmarshal(message.Metadata, &metadata)
		var source string
		_ = json.Unmarshal(metadata["source"], &source)
		external := entry.Kind == core.EntryContext && message.ContextKind == "external.events" && source == "external"
		directIM := false
		if entry.Kind == core.EntryContext && message.Role == core.RoleUser && message.ContextKind == "im.observation" && source == "im" {
			// Direct IM inputs carry the original observation, including during an
			// active run. This identity also exists on history predating XML trigger attributes.
			var eventID string
			_ = json.Unmarshal(metadata["event_id"], &eventID)
			directIM = eventID != "" && entry.InputID == eventID+":trigger"
		}
		// A child receives its assignment as a user message. Only the exact
		// origin may show it, using the same display_text filtering as chat.
		assignment := isAnchor && entry.Kind == core.EntryMessage && message.Role == core.RoleUser && message.ContextKind == "astral.subagent_instruction"
		ordinary := entry.Kind == core.EntryMessage && message.ContextKind == "" && source != "im.trigger" && source != "im.wakeup" && source != "external.trigger"
		if !ordinary && !external && !directIM && !assignment {
			entry.Message = nil
		} else {
			message.Content = timelineContent(message.Content)
			visibleMetadata = map[string]json.RawMessage{}
			for _, key := range []string{"source", "platform", "display_text", "files", "sender", "schedule", "external", "accepted_at", "work_anchor", "work_refs", "work_id"} {
				if value, ok := metadata[key]; ok {
					visibleMetadata[key] = value
				}
			}
			if directIM {
				visibleMetadata["im_trigger"] = json.RawMessage("true")
				if id, ok := metadata["conversation_id"]; ok {
					visibleMetadata["conversation_id"] = id
				}
				visibleMetadata["display_text"] = imTimelineDisplayText(metadata, message.Content)
			}
			message.Metadata = nil
			if len(visibleMetadata) > 0 {
				message.Metadata, _ = json.Marshal(visibleMetadata)
			}
			if _, ok := visibleMetadata["display_text"]; ok && message.Role == core.RoleUser {
				for i := range message.Content {
					if message.Content[i].Type == "text" {
						message.Content[i].Text = ""
					}
				}
			}
			entry.Message = &message
		}
	}
	if entry.Tool != nil {
		tool := *entry.Tool
		tool.Invocation.Binding = timelineToolTarget(tool.Invocation)
		tool.Invocation.Call.Metadata = nil
		// Arguments and Host/tool-owned Details are actual execution UI data,
		// including output, patch, search results and exit status. Do not truncate.
		if tool.Result != nil {
			result := *tool.Result
			result.Content = timelineContent(result.Content)
			tool.Result = &result
		}
		entry.Tool = &tool
	}
	return entry, visibleTimelineUnit(entry, visibleMetadata)
}

// Historical IM documents can have a platform filename but no caption or
// local FileRef. Show the name without exposing the internal model envelope.
func imTimelineDisplayText(metadata map[string]json.RawMessage, content []core.Content) json.RawMessage {
	var display string
	if raw := metadata["display_text"]; json.Unmarshal(raw, &display) == nil && display != "" {
		return raw
	}
	hasPreview := slices.ContainsFunc(content, func(part core.Content) bool { return part.Type == "image" })
	var attachments []struct{ Name, Kind string }
	_ = json.Unmarshal(metadata["attachments"], &attachments)
	var names []string
	for _, attachment := range attachments {
		if hasPreview && attachment.Kind == "image" {
			continue
		}
		name := attachment.Name
		if name == "" {
			name = attachment.Kind
		}
		if name != "" {
			names = append(names, name)
		}
	}
	text, _ := json.Marshal(strings.Join(names, "\n"))
	return text
}

// Keep only explicit UI display identifiers from historical tool bindings.
// Send destinations freeze their target chat; file tools freeze their execution
// Computer and CWD so clicking a path opens the right file in the workspace.
func timelineToolTarget(inv core.Invocation) json.RawMessage {
	if domain.IsMessageTool(inv.Call.Name) {
		var target struct {
			BindingID      string `json:"binding_id,omitempty"`
			ConversationID string `json:"conversation_id"`
		}
		if json.Unmarshal(inv.Binding, &target) != nil || target.ConversationID == "" {
			return nil
		}
		visible, _ := json.Marshal(target)
		return visible
	}
	switch inv.Call.Name {
	case "read", "read_file", "write", "write_file", "edit", "edit_file", "apply_patch":
		var target struct {
			ComputerID string `json:"computer_id"`
			CWD        string `json:"cwd,omitempty"`
		}
		if json.Unmarshal(inv.Binding, &target) != nil || target.ComputerID == "" {
			return nil
		}
		visible, _ := json.Marshal(target)
		return visible
	default:
		return nil
	}
}

func timelineContent(content []core.Content) []core.Content {
	out := append([]core.Content(nil), content...)
	for i := range out {
		part := &out[i]
		part.Data = nil
		metadata := part.Metadata
		part.Metadata = nil
		if part.Type == "image" {
			var dimensions struct {
				Width  int `json:"width,omitempty"`
				Height int `json:"height,omitempty"`
			}
			if json.Unmarshal(metadata, &dimensions) == nil && (dimensions.Width > 0 || dimensions.Height > 0) {
				part.Metadata, _ = json.Marshal(dimensions)
			}
			if strings.HasPrefix(part.URL, "data:") {
				part.URL = ""
			}
		}
		if part.ToolCall != nil {
			call := *part.ToolCall
			call.Metadata = nil
			part.ToolCall = &call
		}
	}
	return out
}

// A visible unit is a message or a tool execution, not an internal input,
// environment or configuration event. Run facts are retained for terminal state
// reconciliation without consuming the visible-content budget.
func visibleTimelineUnit(entry core.Entry, metadata map[string]json.RawMessage) string {
	if entry.Compaction != nil {
		return "compaction:" + entry.ID
	}
	if entry.Tool != nil {
		id := entry.Tool.Invocation.ExecutionID
		if id == "" {
			id = entry.ID
		}
		return "tool:" + id
	}
	if entry.Message != nil {
		message := entry.Message
		if message.IsError || message.Failed() {
			return ""
		}
		var display string
		_ = json.Unmarshal(metadata["display_text"], &display)
		var files []json.RawMessage
		_ = json.Unmarshal(metadata["files"], &files)
		if display != "" || len(files) > 0 {
			return "message:" + entry.ID
		}
		for _, part := range message.Content {
			if part.Type == "image" || part.Text != "" || part.ToolCall != nil {
				return "message:" + entry.ID
			}
		}
	}
	return ""
}

const timelinePageBytes = 8 << 20
const timelineScanBytes = 64 << 20
const timelineScanEntries = 1024
const timelineScanPage = 64

type timelineSizedStore interface {
	ScanSized(context.Context, string, core.Query) (core.Page, int, error)
}

func scanTimelinePage(ctx context.Context, store core.Store, rollout string, query core.Query) (core.Page, int, error) {
	sized, ok := store.(timelineSizedStore)
	if !ok {
		page, err := store.Scan(ctx, rollout, query)
		return page, 0, err
	}
	page, entryBytes, err := sized.ScanSized(ctx, rollout, query)
	if err != nil {
		return page, 0, err
	}
	bytes := entryBytes + len(page.Records)*len(`{"entry":}`)
	for _, record := range page.Records {
		if record.Projection != nil {
			encoded, err := json.Marshal(record.Projection)
			if err != nil {
				return core.Page{}, 0, err
			}
			bytes += len(`,"projection":`) + len(encoded)
		}
	}
	return page, bytes, nil
}

// timelineHistory follows exactly the Store's branch path / current-writer trace
// semantics. Presentation filtering happens while consuming raw pages, so an
// invisible context backlog does not turn one screen into many network trips.
func timelineHistory(ctx context.Context, store core.Store, id, cursor string, limit int, trace bool) (gateway.HistoryPage, error) {
	state, err := store.LoadState(ctx, id)
	if err != nil {
		return gateway.HistoryPage{}, err
	}
	head := state.Branch.HeadID
	result := gateway.HistoryPage{Entries: []core.Entry{}, HeadID: head}
	if !trace && head == "" {
		return result, nil
	}
	limit = max(1, min(limit, 200))
	query := core.Query{Cursor: cursor, Limit: timelineScanPage, MaxBytes: 8 << 20}
	if trace {
		query.SessionID = id
		query.Reverse = true
	} else {
		query.PathHead = head
		query.HistoryOnly = true
	}
	units := map[string]bool{}
	scanned, rawBytes, responseBytes := 0, 0, 0
	for {
		page, pageBytes, err := scanTimelinePage(ctx, store, state.RolloutID, query)
		if errors.Is(err, core.ErrBudget) {
			// Preserve a complete single large record, matching the old history API's
			// maximum record budget. Page bytes are a soft ceiling for this one case.
			large := query
			large.Limit = 1
			large.MaxBytes = 128 << 20
			page, pageBytes, err = scanTimelinePage(ctx, store, state.RolloutID, large)
		}
		if err != nil {
			return gateway.HistoryPage{}, err
		}
		progress := query.Cursor
		// Most pages fit within the remaining raw budget. The SQLite store
		// already measured their decoded entries during the read. Re-encode a
		// record only when a page can cross the boundary or lacks byte counts.
		countRecords := pageBytes == 0 || pageBytes >= timelineScanBytes-rawBytes
		if !countRecords {
			rawBytes += pageBytes
		}
		for index, record := range page.Records {
			entry, unit := timelineProjection(record.Entry)
			include := unit != "" && !units[unit] || unit == "" && entry.Run != nil
			var encoded []byte
			if include {
				encoded, err = json.Marshal(entry)
				if err != nil {
					return gateway.HistoryPage{}, err
				}
				if len(result.Entries) > 0 && responseBytes+len(encoded) > timelinePageBytes {
					// No record at or beyond progress has been consumed. The next request
					// starts with this entire record; never cut text to fit the page.
					result.NextCursor = progress
					return result, nil
				}
			}
			scanned++
			if countRecords {
				raw, err := json.Marshal(record)
				if err != nil {
					return gateway.HistoryPage{}, err
				}
				rawBytes += len(raw)
			}
			if trace {
				progress = strconv.FormatUint(record.Entry.Sequence, 10)
			} else {
				progress = record.Entry.ParentID
			}
			if include {
				result.Entries = append(result.Entries, entry)
				responseBytes += len(encoded)
				if unit != "" {
					units[unit] = true
				}
			}
			if len(units) >= limit || scanned >= timelineScanEntries || rawBytes >= timelineScanBytes || responseBytes >= timelinePageBytes {
				if index < len(page.Records)-1 || page.Next != "" {
					result.NextCursor = progress
				}
				return result, nil
			}
		}
		if page.Next == "" {
			return result, nil
		}
		if len(page.Records) == 0 || page.Next == query.Cursor {
			return gateway.HistoryPage{}, core.ErrCorrupt
		}
		query.Cursor = page.Next
	}
}

// timelineWindow anchors on the original writer and reads two bounded pages.
// A trace is writer-local: a shared Rollout is never sufficient authorization.
func timelineWindow(ctx context.Context, store core.Store, id, anchor, reference string, limit int) (gateway.HistoryPage, error) {
	var result gateway.HistoryPage
	state, err := store.LoadState(ctx, id)
	if err != nil {
		return result, err
	}
	// A parallel tool's result can be far outside the assistant message's
	// window. Resolve its own committed row without walking the whole chat.
	var at core.Record
	if reference != "" {
		hits, err := store.Scan(ctx, state.RolloutID, core.Query{SessionID: id, Reference: reference, Reverse: true, HistoryOnly: true, Limit: 1, MaxBytes: timelineScanBytes})
		if err != nil {
			return result, err
		}
		if len(hits.Records) == 0 {
			return result, domain.Missing("Session reference", reference)
		}
		at = hits.Records[0]
		anchor = at.Entry.ID
	} else {
		at, err = store.Get(ctx, state.RolloutID, anchor)
		if err != nil {
			return result, err
		}
	}
	if at.Entry.SessionID != id {
		return result, domain.Missing("Session entry", anchor)
	}
	result.HeadID = state.Branch.HeadID
	query := core.Query{SessionID: id, Cursor: strconv.FormatUint(at.Entry.Sequence, 10), Limit: max(1, min(limit/2, 60)), MaxBytes: timelinePageBytes / 2, HistoryOnly: true}
	newer, err := store.Scan(ctx, state.RolloutID, query)
	if err != nil && !errors.Is(err, core.ErrBudget) {
		return result, err
	}
	query.Reverse = true
	older, err := store.Scan(ctx, state.RolloutID, query)
	if err != nil && !errors.Is(err, core.ErrBudget) {
		return result, err
	}
	seen := map[string]bool{}
	add := func(e core.Entry) {
		entry, key := projectTimelineEntry(e, e.ID == anchor)
		if e.ID == anchor && e.Kind == core.EntryContext && e.Message != nil && (e.Message.ContextKind == "astral.subagent" || e.Message.ContextKind == "astral.subagent_instruction") {
			message := *e.Message
			message.Metadata = nil
			message.Content = timelineContent(message.Content)
			entry.Message = &message
			key = "message:" + anchor
		}
		if key != "" && !seen[key] {
			result.Entries = append(result.Entries, entry)
			seen[key] = true
		}
	}
	for i := len(newer.Records) - 1; i >= 0; i-- {
		add(newer.Records[i].Entry)
	}
	add(at.Entry)
	for _, r := range older.Records {
		add(r.Entry)
	}
	return result, nil
}
