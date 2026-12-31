package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/persistence"
)

const imReplyWatchKind = "im_reply_watch"
const imReplyReminderKind = "im.reply_reminder"

var errIMReplyAdmissionBusy = errors.New("IM reply reconciliation is awaiting Host admission")

type imReplyInput struct {
	ID             string `json:"id"`
	Version        uint64 `json:"version"`
	ConversationID string `json:"conversation_id,omitempty"`
}

// One replaceable operation per root retains only unresolved direct input IDs.
// Registering at admission deliberately excludes all pre-upgrade chat history.
type imReplyWatch struct {
	AgentID        string           `json:"agent_id"`
	SessionID      string           `json:"session_id"`
	BindingID      string           `json:"binding_id"`
	ConversationID string           `json:"conversation_id"`
	Members        []domain.ChatRef `json:"members,omitempty"`
	Inputs         []imReplyInput   `json:"inputs,omitempty"`
	Missed         []imReplyInput   `json:"missed,omitempty"`
	CheckedVersion uint64           `json:"checked_version,omitempty"`
	ReminderID     string           `json:"reminder_id,omitempty"`
	RunID          string           `json:"run_id,omitempty"`
}

// Changing the routing set stops the current work. Reminders from that
// configuration must never reactivate in the new one.
func (watch *imReplyWatch) matches(record domain.Session) bool {
	return watch.BindingID == record.BindingID && watch.ConversationID == record.ConversationID && slices.Equal(watch.Members, record.ChatBindings)
}

// Called only by IM delivery under the runtime admission lock, before accepting
// the input. Web input IDs, even matching a trigger suffix, never register here.
func (r *runtime) watchIMReply(ctx context.Context, inputID string, observation messages.Metadata, trigger *core.Message) error {
	if trigger == nil || observation.Source != "im" {
		return nil
	}
	var source messages.Metadata
	if json.Unmarshal(trigger.Metadata, &source) != nil || source.Source != "im.trigger" || source.EventID != observation.EventID || source.ConversationID != observation.ConversationID {
		return nil
	}
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return err
	}
	if _, ok := record.ChatFor(observation.ConversationID); !ok || record.SubagentParentID != "" {
		return nil
	}
	direct, err := r.service.Store.IsDirectObservation(ctx, observation.EventID, observation.ConversationID)
	if err != nil || !direct {
		return err
	}
	var watch imReplyWatch
	if err := r.service.Store.Maintenance(ctx, imReplyWatchKind, r.id, &watch); err != nil && !domain.IsMissing(err) {
		return err
	}
	if !watch.matches(record) {
		watch = imReplyWatch{AgentID: r.agentID, SessionID: r.id, BindingID: record.BindingID, ConversationID: record.ConversationID, Members: record.ChatBindings}
	}
	for _, input := range watch.Inputs {
		if input.ID == inputID {
			return nil
		}
	}
	input := imReplyInput{ID: inputID, Version: r.core.Load().State().Version}
	if len(watch.Members) > 0 {
		input.ConversationID = observation.ConversationID
	}
	watch.Inputs = append(watch.Inputs, input)
	watch.CheckedVersion = 0
	if err := r.service.Store.SaveMaintenance(ctx, imReplyWatchKind, r.id, "pending", watch); err != nil {
		return err
	}
	r.service.wakeSubagents(r.id)
	return nil
}

func (s *Service) reconcileIMReply(ctx context.Context, record domain.Session) error {
	if err := s.requireRunnable(ctx, record.ID); err != nil {
		if persistence.IsSessionArchived(err) || domain.IsMissing(err) {
			return s.Store.DeleteMaintenance(ctx, imReplyWatchKind, record.ID)
		}
		return err
	}
	var watch imReplyWatch
	if err := s.Store.Maintenance(ctx, imReplyWatchKind, record.ID, &watch); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	clear := func() error { return s.Store.DeleteMaintenance(ctx, imReplyWatchKind, record.ID) }
	r, err := s.openAcquired(ctx, record.ID)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	if !r.mu.TryLock() {
		// A read-only Host callback may release mu without another Core commit.
		// Retain the existing worker's bounded error retry for that narrow case.
		return errIMReplyAdmissionBusy
	}
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		if persistence.IsSessionArchived(err) || domain.IsMissing(err) {
			return nil
		}
		return err
	}
	// Admission may have replaced the watch while this worker was opening.
	watch = imReplyWatch{}
	if err = s.Store.Maintenance(ctx, imReplyWatchKind, record.ID, &watch); domain.IsMissing(err) {
		return nil
	} else if err != nil {
		return err
	}
	var current domain.Session
	if err = s.Store.Get(ctx, "sessions", record.ID, &current); err != nil {
		return err
	}
	if current.Deletion != nil || !watch.matches(current) {
		return clear()
	}
	snapshot, err := r.snapshot()
	if err != nil {
		return err
	}
	if snapshot.Running || snapshot.Maintenance || snapshot.Stopping {
		return nil
	}
	state := snapshot.State
	if state.LastRun == nil {
		return nil
	}
	if pending, err := s.ModelFallbackPending(ctx, record.ID); err != nil || pending {
		// A failed Core Run can be an internal fallback boundary. Keep the
		// direct-input watch until the logical task completes or really stops.
		return err
	}
	if state.LastRun.Status == "cancelled" || state.LastRun.Status == "failed" {
		return clear()
	}
	if watch.ReminderID != "" {
		return r.resumeIMReply(ctx, &watch)
	}
	if state.LastRun.Status != "completed" || state.PendingInputs[core.InputSteer]+state.PendingInputs[core.InputFollowUp] != 0 || watch.CheckedVersion == state.Version {
		return nil
	}
	// Attempt metadata pins the actual generation boundary without rebuilding
	// its context/images. A final idle flush after that boundary is not a read.
	attempts, err := s.CoreStore.ScanAttempts(ctx, record.ID, core.AttemptQuery{Purpose: "generation", Reverse: true, Limit: 1, MaxBytes: 1 << 20})
	if err != nil {
		return err
	}
	if len(attempts.Attempts) == 0 || attempts.Attempts[0].RunID != state.LastRun.ID || attempts.Attempts[0].Outcome == nil || attempts.Attempts[0].Outcome.Status != "completed" {
		return nil
	}
	consumed, err := s.consumedIMReplies(ctx, state, watch.Inputs, attempts.Attempts[0].Version)
	if err != nil {
		return err
	}
	watch.CheckedVersion = state.Version
	if len(consumed) == 0 {
		return s.Store.SaveMaintenance(ctx, imReplyWatchKind, record.ID, "pending", watch)
	}
	// One bounded reverse scan accounts for all chats. A send to chat A
	// after chat B's request cannot discharge the obligation to B.
	lastSend := make(map[string]uint64)
	earliest := ^uint64(0)
	for _, input := range watch.Inputs {
		if sequence := consumed[input.ID]; sequence != 0 {
			lastSend[input.tool()] = 0
			earliest = min(earliest, sequence)
		}
	}
	if len(lastSend) > 0 {
		if err = s.lastIMSendAttempts(ctx, state, earliest, lastSend); err != nil {
			return err
		}
	}
	remaining := watch.Inputs[:0]
	for _, input := range watch.Inputs {
		sequence, ok := consumed[input.ID]
		if !ok {
			remaining = append(remaining, input)
		} else if sequence > lastSend[input.tool()] {
			watch.RunID = state.LastRun.ID
			watch.ReminderID = "im_reply_reminder_" + watch.RunID
			if len(watch.Members) > 0 {
				watch.Missed = append(watch.Missed, input)
			}
		}
	}
	watch.Inputs = remaining
	if len(watch.Inputs) == 0 && watch.ReminderID == "" {
		return clear()
	}
	if err := s.Store.SaveMaintenance(ctx, imReplyWatchKind, record.ID, "pending", watch); err != nil {
		return err
	}
	if watch.ReminderID != "" {
		return r.resumeIMReply(ctx, &watch)
	}
	return nil
}

func (s *Service) consumedIMReplies(ctx context.Context, state core.RuntimeState, inputs []imReplyInput, generationVersion uint64) (map[string]uint64, error) {
	wanted := make(map[string]uint64, len(inputs))
	before := state.Version
	for _, input := range inputs {
		wanted[input.ID] = input.Version
		before = min(before, input.Version)
	}
	consumed := map[string]uint64{}
	var cursor string
	for len(wanted) > 0 {
		page, err := s.CoreStore.Scan(ctx, state.RolloutID, core.Query{SessionID: state.SessionID, Kind: core.EntryInputConsumed, Reverse: true, Cursor: cursor, Limit: 64, MaxBytes: 1 << 20})
		if err != nil {
			return nil, err
		}
		for _, row := range page.Records {
			entry := row.Entry
			if entry.Version <= before {
				return consumed, nil
			}
			if entry.Input == nil || entry.Version > generationVersion {
				continue
			}
			id := entry.Input.ID
			// An idle handoff consumes this small direct driver after its passive
			// observation was applied outside the generation's own Run.
			if _, ok := wanted[id]; !ok {
				id = strings.TrimSuffix(id, ":wakeup")
			}
			if registered, ok := wanted[id]; ok && entry.Version > registered {
				consumed[id] = 0
				if entry.RunID == state.LastRun.ID {
					consumed[id] = entry.Sequence
				}
				// A different Run's old observation cannot turn a later Probe,
				// Web input or subagent notification into a direct reply request.
				delete(wanted, id)
			}
		}
		if page.Next == "" {
			break
		}
		cursor = page.Next
	}
	return consumed, nil
}

func (input imReplyInput) tool() string {
	if input.ConversationID == "" {
		return "send_message"
	}
	return domain.MessageToolName(input.ConversationID)
}

// A started send already has its own reply and recovery semantics, even
// when delivery failed or is uncertain. Do not issue a second automatic send.
func (s *Service) lastIMSendAttempts(ctx context.Context, state core.RuntimeState, after uint64, lastSend map[string]uint64) error {
	remaining := len(lastSend)
	var cursor string
	for {
		page, err := s.CoreStore.Scan(ctx, state.RolloutID, core.Query{SessionID: state.SessionID, Kind: core.EntryToolStarted, Reverse: true, Cursor: cursor, Limit: 64, MaxBytes: 1 << 20})
		if err != nil {
			return err
		}
		for _, row := range page.Records {
			entry := row.Entry
			if entry.Sequence <= after {
				return nil
			}
			if entry.RunID == state.LastRun.ID && entry.Tool != nil {
				name := entry.Tool.Invocation.Call.Name
				if sequence, ok := lastSend[name]; ok && sequence == 0 {
					lastSend[name] = entry.Sequence
					remaining--
					if remaining == 0 {
						return nil
					}
				}
			}
		}
		if page.Next == "" {
			return nil
		}
		cursor = page.Next
	}
}

func (watch *imReplyWatch) reminder() core.Message {
	metadata := messages.Metadata{Source: imReplyReminderKind, DeliveryID: watch.ReminderID, ConversationID: watch.ConversationID}
	body := messages.IMMissedReplyReminder
	if len(watch.Missed) > 0 {
		var text strings.Builder
		text.WriteString("Check each pending IM request independently. Only reply if needed, using its chat's tool. Keep Web replies on the Web unless explicitly requested.")
		for _, input := range watch.Missed {
			eventID := strings.TrimSuffix(input.ID, ":trigger")
			text.WriteString("\n<im_reply_reminder conversation-id=\"" + messages.Escape(input.ConversationID) + "\" event-id=\"" + messages.Escape(eventID) + "\" tool=\"" + input.tool() + "\"/>")
		}
		body = text.String()
		metadata.ConversationID = ""
	}
	message := core.User(body)
	message.ContextKind = imReplyReminderKind
	message.Metadata = encode(metadata)
	return message
}

func (r *runtime) resumeIMReply(ctx context.Context, watch *imReplyWatch) error {
	s := r.service
	receipt, err := r.core.Load().LookupInput(ctx, watch.ReminderID)
	if err != nil && !errors.Is(err, core.ErrNotFound) {
		return err
	}
	if errors.Is(err, core.ErrNotFound) {
		message := watch.reminder()
		receipt, err = r.core.Load().Steer(ctx, core.Input{ID: watch.ReminderID, Message: message})
		if err != nil {
			return err
		}
	}
	if receipt.State == core.InputPending {
		stopped, err := IMInputStopped(ctx, r.core.Load(), s.CoreStore, watch.ReminderID)
		if err != nil {
			return err
		}
		if !stopped {
			if err := r.continueLocked(ctx); err != nil {
				return err
			}
			// Continue only commits Run.started. Retain the recovery identity
			// until asynchronous preparation durably consumes this exact input.
			receipt, err = r.core.Load().LookupInput(ctx, watch.ReminderID)
			if err != nil {
				return err
			}
			if receipt.State == core.InputPending {
				return nil
			}
		}
	}
	watch.ReminderID, watch.RunID, watch.CheckedVersion = "", "", 0
	watch.Missed = nil
	if len(watch.Inputs) == 0 {
		return s.Store.DeleteMaintenance(ctx, imReplyWatchKind, r.id)
	}
	if err := s.Store.SaveMaintenance(ctx, imReplyWatchKind, r.id, "pending", watch); err != nil {
		return err
	}
	s.wakeSubagents(r.id)
	return nil
}
