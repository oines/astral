package harness

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	core "github.com/oines/astral-core"
	"github.com/oines/astral/host/schema"
	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/messages"
	"github.com/oines/astral/internal/persistence"
	"github.com/oines/astral/internal/workgraph"
)

type InputRequest schema.Input

type PendingEdit struct {
	Text *string `json:"text,omitempty"`
	Mode string  `json:"mode,omitempty"`
}

// The Composer owns only messages submitted through Web and ACP. Other
// drivers (including scheduled prompts with display text) share the same
// Core queue, but their delivery belongs to the originating service.
func pendingOwnerMetadata(input core.InputRecord) (messages.Metadata, bool) {
	var metadata messages.Metadata
	if input.Message == nil || json.Unmarshal(input.Message.Metadata, &metadata) != nil {
		return messages.Metadata{}, false
	}
	return metadata, (metadata.Source == "web" || metadata.Source == "acp") &&
		(len(metadata.Files) != 0 || strings.TrimSpace(metadata.DisplayText) != "")
}

func (r *runtime) pendingOwnerInput(ctx context.Context, id string) (core.InputReceipt, messages.Metadata, error) {
	receipt, err := r.core.Load().LookupInput(ctx, id)
	if err != nil {
		return core.InputReceipt{}, messages.Metadata{}, err
	}
	metadata, ok := pendingOwnerMetadata(receipt.InputRecord)
	if receipt.State != core.InputPending || !ok {
		return core.InputReceipt{}, messages.Metadata{}, core.ErrNotFound
	}
	return receipt, metadata, nil
}

// UpdatePending changes one accepted input. Attachments are already frozen;
// editing its text never reads them from the Computer again.
func (s *Service) UpdatePending(ctx context.Context, id, inputID string, edit PendingEdit) error {
	if edit.Mode != "" && edit.Mode != "steer" && edit.Mode != "follow_up" {
		return domain.Invalid("input mode must be steer or follow_up")
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	var message *core.Message
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	receipt, metadata, err := r.pendingOwnerInput(ctx, inputID)
	if err != nil {
		return err
	}
	if len(metadata.WorkRefs) != 0 {
		if _, err := r.validateInputWorkRefs(ctx, metadata.WorkRefs); err != nil {
			return err
		}
	}
	if edit.Text != nil {
		if strings.TrimSpace(*edit.Text) == "" && len(metadata.Files) == 0 {
			return domain.Invalid("message or attachment is required")
		}
		metadata.DisplayText = *edit.Text
		updated := messages.OwnerMessage(metadata, receipt.AcceptedAt, receipt.Message.Content[1:])
		if metadata.Source == "web" {
			// Preserve the original delivery hint even if a different client edits the queue.
			for _, reminder := range []string{messages.WebReplyReminder, messages.MultiWebReplyReminder} {
				if strings.HasSuffix(receipt.Message.Content[0].Text, "\n"+reminder) {
					updated.Content[0].Text += "\n" + reminder
					break
				}
			}
		}
		message = &updated
	}
	if err = r.core.Load().UpdateQueuedInput(ctx, inputID, core.InputKind(edit.Mode), message); err != nil {
		return err
	}
	if edit.Mode == "steer" {
		err = r.continueLocked(ctx)
		if errors.Is(err, core.ErrBusy) || errors.Is(err, core.ErrNotContinuable) {
			err = nil
		}
	}
	s.notify(id)
	return err
}

func (s *Service) RemovePending(ctx context.Context, id, inputID string) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	if _, _, err = r.pendingOwnerInput(ctx, inputID); err != nil {
		return err
	}
	if err = r.core.Load().ClearQueuedInput(ctx, inputID); err != nil {
		return err
	}
	r.clearPendingActivationIfQueueEmptyLocked()
	s.notify(id)
	return nil
}

func (s *Service) MovePending(ctx context.Context, id, inputID, beforeID string) error {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	if _, _, err = r.pendingOwnerInput(ctx, inputID); err != nil {
		return err
	}
	if beforeID != "" {
		if _, _, err = r.pendingOwnerInput(ctx, beforeID); err != nil {
			return err
		}
	}
	if err = r.core.Load().MoveQueuedInput(ctx, inputID, beforeID); err != nil {
		return err
	}
	s.notify(id)
	return nil
}

// InputReceipt is a presentation of Core's authoritative receipt. There is no
// Host admission journal or history scan to reconstruct input state.
type InputReceipt schema.Receipt

func digest(value any) string { sum := sha256.Sum256(encode(value)); return hex.EncodeToString(sum[:]) }
func (r *runtime) receiptView(receipt core.InputReceipt) InputReceipt {
	return InputReceipt{InputID: receipt.ID, SessionID: r.id, Digest: receipt.Digest, AcceptedAt: receipt.AcceptedAt, EntryID: receipt.EntryID, State: string(receipt.State)}
}
func (r *runtime) existingReceipt(ctx context.Context, id, hash string) (InputReceipt, bool, error) {
	receipt, err := r.core.Load().LookupInput(ctx, id)
	if err == nil {
		if receipt.Digest != hash {
			return InputReceipt{}, false, domain.Conflict("input ID was already used for different content")
		}
		return r.receiptView(receipt), true, nil
	}
	if errors.Is(err, core.ErrNotFound) {
		return InputReceipt{}, false, nil
	}
	return InputReceipt{}, false, err
}
func (s *Service) Submit(ctx context.Context, id string, input InputRequest) (receipt InputReceipt, err error) {
	return s.submit(ctx, id, input, nil, nil)
}

func (r *runtime) validateInputWorkRefs(ctx context.Context, refs []string) ([]string, error) {
	if !r.usesWorkGraph() {
		return nil, domain.Invalid("work references are unavailable in this Session")
	}
	return r.service.WorkGraph.ValidateRefs(ctx, r.agentID, r.id, refs)
}

type acpPromptKey struct{}
type acpPromptAdmission struct {
	clientName string
	runID      string
}

func (s *Service) SubmitACP(ctx context.Context, id string, input InputRequest, clientName string, images ...ACPImage) (InputReceipt, error) {
	admission := &acpPromptAdmission{clientName: clientName}
	receipt, err := s.submit(context.WithValue(ctx, acpPromptKey{}, admission), id, input, admission, images)
	receipt.RunID = admission.runID
	return receipt, err
}

func (s *Service) submit(ctx context.Context, id string, input InputRequest, acp *acpPromptAdmission, images []ACPImage) (receipt InputReceipt, err error) {
	if input.ID == "" || len(input.ID) > 200 {
		return InputReceipt{}, domain.Invalid("a stable input ID is required")
	}
	hasInlineImages := len(images) > 0
	if strings.TrimSpace(input.Text) == "" && len(input.Files) == 0 && !hasInlineImages {
		return InputReceipt{}, domain.Invalid("message or attachment is required")
	}
	if input.Mode == "" {
		input.Mode = "follow_up"
	}
	if input.Mode != "steer" && input.Mode != "follow_up" {
		return InputReceipt{}, domain.Invalid("input mode must be steer or follow_up")
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return InputReceipt{}, err
	}
	defer r.releaseRuntime()
	if len(input.WorkRefs) > 0 {
		input.WorkRefs, err = r.validateInputWorkRefs(ctx, input.WorkRefs)
		if err != nil {
			return InputReceipt{}, err
		}
		if err := r.prepareWorkSources(ctx); err != nil {
			return InputReceipt{}, err
		}
	}
	prepareOutside := hasInlineImages || len(input.Files) > 0
	if prepareOutside {
		release, err := r.preparingInputs.Lock(ctx, input.ID)
		if err != nil {
			return InputReceipt{}, err
		}
		defer release()
	}
	var hash string
	if hasInlineImages {
		hash = acpImageInputDigest(input, images)
	} else {
		hash = digest(input)
	}
	r.mu.Lock()
	resume := false
	defer func() {
		r.mu.Unlock()
		if err == nil && resume {
			err = s.resumeIMSession(ctx, id)
		}
	}()
	if receipt, exists, err := r.checkSubmitLocked(ctx, input.ID, hash, acp); err != nil || exists {
		return receipt, err
	}
	var computerID string
	if hasInlineImages {
		var record domain.Session
		if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
			return InputReceipt{}, err
		}
		computerID = record.ComputerID
	}
	if prepareOutside {
		r.mu.Unlock()
	}
	message, original, prepareErr := r.prepareSubmitMessage(ctx, input, acp, images)
	if prepareOutside {
		r.mu.Lock()
	}
	if prepareErr != nil {
		return InputReceipt{}, prepareErr
	}
	if prepareOutside {
		if receipt, exists, err := r.checkSubmitLocked(ctx, input.ID, hash, acp); err != nil || exists {
			return receipt, err
		}
		if len(input.WorkRefs) != 0 {
			if _, err := r.validateInputWorkRefs(ctx, input.WorkRefs); err != nil {
				return InputReceipt{}, err
			}
		}
		if hasInlineImages || original != nil {
			var record domain.Session
			if err := s.Store.Get(ctx, "sessions", id, &record); err != nil {
				return InputReceipt{}, err
			}
			if hasInlineImages && record.ComputerID != computerID {
				return InputReceipt{}, domain.Conflict("the Session's Computer changed during image preparation")
			}
			if original != nil {
				if record.ComputerID != original.ComputerID {
					return InputReceipt{}, domain.Conflict("the Session no longer targets the original Computer")
				}
				if err := s.Hub.Validate(ctx, *original); err != nil {
					return InputReceipt{}, err
				}
			}
		}
	}
	_, scoped := persistence.CurrentSessionScope(ctx)
	receipt, err = r.acceptInput(ctx, core.Input{ID: input.ID, Digest: hash, Message: message}, core.InputKind(input.Mode), acp == nil && !scoped)
	if err == nil {
		if acp != nil {
			s.recordOwnerActivity(ctx, id, nil)
		}
		r.maybeGenerateSessionTitle(input.Text)
		resume = true
	}
	return receipt, err
}

func (r *runtime) prepareSubmitMessage(ctx context.Context, input InputRequest, acp *acpPromptAdmission, images []ACPImage) (core.Message, *domain.ExecutionBinding, error) {
	s, id := r.service, r.id
	files := make([]domain.FileRef, 0, len(input.Files))
	for _, uri := range input.Files {
		file, err := s.Files.Get(ctx, r.agentID, uri)
		if err != nil {
			return core.Message{}, nil, err
		}
		files = append(files, file)
	}
	original, err := s.Files.CheckOriginals(ctx, id, files)
	if err != nil {
		return core.Message{}, nil, err
	}
	location, err := s.Timezone.Location(ctx)
	if err != nil {
		return core.Message{}, nil, err
	}
	at := time.Now().In(location)
	var frozen map[string]core.Content
	if len(images) > 0 {
		uploaded, prepared, err := r.uploadACPImages(ctx, images)
		if err != nil {
			return core.Message{}, nil, err
		}
		files, frozen = append(files, uploaded...), prepared
	}
	metadata := messages.Metadata{Source: "web", DeliveryID: input.ID, DisplayText: input.Text, Sender: domain.Sender{ID: "owner", Name: "Owner"}, Files: files, WorkRefs: input.WorkRefs}
	if r.usesWorkGraph() {
		metadata.WorkAnchor = workgraph.AnchorID("u", id, input.ID)
	}
	if acp != nil {
		metadata.Source, metadata.Client = "acp", acp.clientName
	}
	parts := messages.ImageReferences(files)
	if len(images) > 0 {
		for i, part := range parts {
			if image, ok := frozen[part.URL]; ok {
				parts[i] = image
			}
		}
	}
	parts, err = s.Files.FreezeImages(ctx, r.agentID, id, parts)
	if err != nil {
		return core.Message{}, nil, err
	}
	return messages.OwnerMessage(metadata, at, parts), original, nil
}

func (r *runtime) checkSubmitLocked(ctx context.Context, inputID, hash string, acp *acpPromptAdmission) (InputReceipt, bool, error) {
	if err := r.requireRunnable(ctx); err != nil {
		return InputReceipt{}, false, err
	}
	if receipt, exists, err := r.existingReceipt(ctx, inputID, hash); err != nil || exists {
		return receipt, exists, err
	}
	if acp == nil {
		return InputReceipt{}, false, nil
	}
	snapshot, err := r.snapshot()
	if err != nil {
		return InputReceipt{}, false, err
	}
	if snapshot.Running || snapshot.Maintenance || snapshot.State.PendingInputs[core.InputSteer]+snapshot.State.PendingInputs[core.InputFollowUp] != 0 {
		return InputReceipt{}, false, domain.Conflict("the Session already has active or queued work")
	}
	if pending, err := r.service.ModelFallbackPending(ctx, r.id); err != nil || pending {
		if err != nil {
			return InputReceipt{}, false, err
		}
		return InputReceipt{}, false, domain.Conflict("the Session is recovering its model connection")
	}
	return InputReceipt{}, false, nil
}

// Deliver keeps idle direct triggers atomic. During a running turn, all IM
// messages are observations for its next request rather than another driver.
func (s *Service) Deliver(ctx context.Context, id string, observation core.Message, trigger *core.Message, bindingID ...string) (InputReceipt, error) {
	var target domain.Session
	if err := s.Store.Get(ctx, "sessions", id, &target); err != nil {
		return InputReceipt{}, err
	}
	if target.SubagentParentID != "" {
		return InputReceipt{}, domain.Forbidden("new IM context is only delivered to user-facing root Sessions")
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return InputReceipt{}, err
	}
	defer r.releaseRuntime()
	var metadata messages.Metadata
	if err = json.Unmarshal(observation.Metadata, &metadata); err != nil || metadata.EventID == "" {
		return InputReceipt{}, domain.Invalid("observation needs an event identity")
	}
	inputID := metadata.EventID
	if trigger != nil {
		inputID += ":trigger"
	}
	hash := digest(struct {
		Observation core.Message
		Trigger     *core.Message
	}{observation, trigger})
	needsFreeze := slices.ContainsFunc(observation.Content, func(part core.Content) bool {
		return part.Type == "image" && len(part.Data) == 0
	})
	if needsFreeze {
		release, err := r.preparingInputs.Lock(ctx, inputID)
		if err != nil {
			return InputReceipt{}, err
		}
		defer release()
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	check := func() (InputReceipt, bool, error) {
		if err := r.requireRunnable(ctx); err != nil {
			return InputReceipt{}, false, err
		}
		if len(bindingID) > 0 {
			var session domain.Session
			if err := s.Store.Get(ctx, "sessions", id, &session); err != nil {
				return InputReceipt{}, false, err
			}
			chat, ok := session.ChatFor(metadata.ConversationID)
			if !ok || chat.BindingID != bindingID[0] {
				return InputReceipt{}, false, domain.Conflict("the inbound binding is no longer active")
			}
		}
		return r.existingReceipt(ctx, inputID, hash)
	}
	if receipt, exists, err := check(); err != nil || exists {
		return receipt, err
	}
	kind, skipObservation, err := r.deliveryKindLocked(ctx, metadata.EventID, observation, trigger)
	if err != nil {
		return InputReceipt{}, err
	}
	frozen := observation
	if needsFreeze && !skipObservation {
		r.mu.Unlock()
		var freezeErr error
		frozen.Content, freezeErr = s.Files.FreezeImages(ctx, r.agentID, id, slices.Clone(observation.Content))
		r.mu.Lock()
		if freezeErr != nil {
			return InputReceipt{}, freezeErr
		}
		if receipt, exists, err := check(); err != nil || exists {
			return receipt, err
		}
		kind, skipObservation, err = r.deliveryKindLocked(ctx, metadata.EventID, observation, trigger)
		if err != nil {
			return InputReceipt{}, err
		}
	}
	input := core.Input{ID: inputID, Digest: hash}
	if !skipObservation {
		if metadata.Self && len(r.messageTools.multi) > 0 {
			frozen = messages.SelfEcho(frozen)
		}
		input.Contexts = []core.Message{frozen}
	}
	if kind == core.InputSteer {
		input.Message = *trigger
		if len(r.messageTools.multi) > 0 {
			input.Message = messages.AddressTrigger(input.Message, metadata.ConversationID)
		}
	}
	if err := r.watchIMReply(ctx, inputID, metadata, trigger); err != nil {
		return InputReceipt{}, err
	}
	var receipt InputReceipt
	session := r.core.Load()
	if kind == core.InputContext {
		var passive core.InputReceipt
		passive, err = r.injectPassiveLocked(ctx, input, false)
		receipt = r.receiptView(passive)
	} else {
		receipt, err = r.accept(ctx, input, kind)
	}
	if err == nil && kind == core.InputSteer {
		r.maybeGenerateSessionTitle(metadata.DisplayText)
	}
	if err == nil && trigger != nil && kind == core.InputContext {
		if err = r.requireRunnable(ctx); err != nil {
			return receipt, err
		}
		if session != r.core.Load() {
			return receipt, core.ErrClosed
		}
		if len(bindingID) > 0 {
			var current domain.Session
			if err = s.Store.Get(ctx, "sessions", id, &current); err != nil {
				return receipt, err
			}
			if !current.HasChatBinding(bindingID[0]) {
				return receipt, domain.Conflict("the inbound binding is no longer active")
			}
		}
		if pending, checkErr := s.ModelFallbackPending(ctx, id); checkErr != nil || pending {
			return receipt, checkErr
		}
		// A new explicit message can resume a stopped queue or an attempt left
		// by a crash. Passive delivery makes it available to the resumed run.
		snapshot, snapshotErr := r.snapshot()
		if snapshotErr != nil {
			return receipt, snapshotErr
		}
		if snapshot.Running || snapshot.Maintenance || snapshot.Stopping {
			return receipt, nil
		}
		stopped, checkErr := IMInputStopped(ctx, r.core.Load(), s.CoreStore, inputID)
		if checkErr != nil {
			return receipt, checkErr
		}
		if !stopped {
			err = r.continueLocked(ctx)
			if errors.Is(err, core.ErrBusy) || errors.Is(err, core.ErrNotContinuable) {
				err = nil
			}
		}
	}
	return receipt, err
}

func (r *runtime) deliveryKindLocked(ctx context.Context, eventID string, observation core.Message, trigger *core.Message) (core.InputKind, bool, error) {
	if trigger == nil {
		return core.InputContext, false, nil
	}
	session := r.core.Load()
	canProbe, err := r.service.IMCanProbe(ctx, r.id, session)
	if err != nil || !canProbe {
		return core.InputContext, false, err
	}
	prior, err := session.LookupInput(ctx, eventID)
	if errors.Is(err, core.ErrNotFound) {
		return core.InputSteer, false, nil
	}
	if err != nil {
		return "", false, err
	}
	passiveHash := digest(struct {
		Observation core.Message
		Trigger     *core.Message
	}{Observation: observation})
	if prior.Digest != passiveHash {
		return "", false, domain.Conflict("referenced observation has different content")
	}
	if prior.State != core.InputApplied {
		return "", false, domain.Conflict("referenced observation has not been applied yet")
	}
	return core.InputSteer, true, nil
}

type IMWakeup struct {
	InputID string
	Message core.Message
}

// WakeObservations hands off a page of direct observations under the same Host
// admission lock. Frozen request evidence is shared across recovery pages,
// rather than reconstructing the same history for every recovered message.
// A busy observation ends the batch so the caller can retain its scan position.
func (s *Service) WakeObservations(ctx context.Context, id string, inputs []IMWakeup, bindingID string) ([]IMWakeStatus, error) {
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return nil, err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	var record domain.Session
	if err = s.Store.Get(ctx, "sessions", id, &record); err != nil {
		return nil, err
	}
	if err := persistence.CheckSessionRunnable(ctx, record, s.Store); err != nil {
		return nil, err
	}
	if !record.HasChatBinding(bindingID) {
		return nil, domain.Conflict("the inbound binding is no longer active")
	}
	inspector := r.imInspector
	statuses := make([]IMWakeStatus, 0, len(inputs))
	for _, input := range inputs {
		// Starting work can reopen Core when the binding configuration changes.
		if inspector == nil || inspector.session != r.core.Load() {
			inspector = NewIMInspector(r.core.Load(), s.CoreStore)
			r.imInspector = inspector
		}
		if len(record.ChatBindings) > 0 {
			var metadata messages.Metadata
			if err := json.Unmarshal(input.Message.Metadata, &metadata); err != nil {
				return nil, err
			}
			if chat, ok := record.ChatFor(metadata.ConversationID); !ok || chat.BindingID != bindingID {
				return nil, domain.Conflict("the trigger belongs to a different binding")
			}
			input.Message = messages.AddressTrigger(input.Message, metadata.ConversationID)
		}
		status, err := r.wakeObservation(ctx, input.InputID, input.Message, inspector)
		if err != nil {
			return statuses, err
		}
		if status == IMWakeNeedsContext {
			if err = r.resumeContextLocked(ctx); err != nil {
				return statuses, err
			}
			status = IMWakeBusy
		}
		statuses = append(statuses, status)
		if status == IMWakeBusy {
			break
		}
	}
	return statuses, nil
}

func (r *runtime) wakeObservation(ctx context.Context, inputID string, trigger core.Message, inspector *IMInspector) (IMWakeStatus, error) {
	handled, err := inspector.Handled(ctx, inputID)
	if err != nil || handled {
		return IMWakeCovered, err
	}
	if pending, err := r.service.ModelFallbackPending(ctx, r.id); err != nil || pending {
		return IMWakeBusy, err
	}
	wakeupID := inputID + ":wakeup"
	var metadata messages.Metadata
	if err = json.Unmarshal(trigger.Metadata, &metadata); err != nil {
		return "", err
	}
	metadata.DeliveryID = wakeupID
	trigger.Metadata = encode(metadata)
	status, err := admitIMWakeup(ctx, r.core.Load(), r.service.CoreStore, core.Input{ID: wakeupID, Message: trigger}, []string{inputID}, true, inspector)
	if err != nil {
		return "", err
	}
	if status == IMWakeAccepted || status == IMWakeExisting {
		err = r.continueRunLocked(ctx, true)
		if errors.Is(err, core.ErrBusy) {
			return IMWakeBusy, nil
		}
		if errors.Is(err, core.ErrNotContinuable) {
			err = nil
		}
	}
	return status, err
}
func (r *runtime) accept(ctx context.Context, input core.Input, kind core.InputKind) (InputReceipt, error) {
	return r.acceptInput(ctx, input, kind, false)
}

func (r *runtime) acceptInput(ctx context.Context, input core.Input, kind core.InputKind, fromWeb bool) (InputReceipt, error) {
	receipt, err := r.enqueueInputLocked(ctx, input, kind, fromWeb)
	value := r.receiptView(receipt)
	if err != nil {
		return value, err
	}
	_, launchErr := r.activateLocked(ctx, true)
	if launchErr != nil && !errors.Is(launchErr, core.ErrBusy) && !errors.Is(launchErr, core.ErrNotContinuable) {
		value.Error = launchErr.Error()
	}
	r.service.notify(r.id)
	return value, nil
}

func (r *runtime) enqueueInputLocked(ctx context.Context, input core.Input, kind core.InputKind, fromWeb bool) (core.InputReceipt, error) {
	var record domain.Session
	if err := r.service.Store.Get(ctx, "sessions", r.id, &record); err != nil {
		return core.InputReceipt{}, err
	}
	if record.Deletion != nil {
		return core.InputReceipt{}, domain.Missing("Session", r.id)
	}
	if err := persistence.CheckSessionRunnable(ctx, record, r.service.Store); err != nil {
		return core.InputReceipt{}, err
	}
	if err := r.service.agentAvailable(ctx, record.AgentID); err != nil {
		return core.InputReceipt{}, err
	}
	// Use the binding at acceptance, after any unlocked attachment preparation.
	if fromWeb && record.BindingID != "" {
		reminder := messages.WebReplyReminder
		if len(record.ChatBindings) > 0 {
			reminder = messages.MultiWebReplyReminder
		}
		input.Message.Content[0].Text += "\n" + reminder
	}
	session, err := r.readableCore()
	if err != nil {
		return core.InputReceipt{}, err
	}
	var receipt core.InputReceipt
	if kind == core.InputSteer {
		receipt, err = session.Steer(ctx, input)
	} else {
		receipt, err = session.FollowUp(ctx, input)
	}
	if err == nil && fromWeb {
		r.service.recordOwnerActivity(ctx, r.id, &record)
	}
	return receipt, err
}

func (r *runtime) activateLocked(ctx context.Context, accepted bool) (*core.Run, error) {
	// Acceptance is durable. An already active worker will reach the next
	// eligible boundary; a completed/idle worker is explicitly activated here.
	// When Core is busy only with Host-tracked maintenance (InjectContext or
	// Compact), hand activation to that maintenance completion so accepted
	// driving inputs are not stranded on an idle Session.
	run, launchErr := r.startRunLocked(ctx, accepted)
	if errors.Is(launchErr, core.ErrBusy) {
		if snapshot, snapErr := r.snapshot(); snapErr == nil && !snapshot.Running {
			if r.maintenanceTrackedLocked() {
				// A just-finished Run can still look active to fallback during
				// maintenance. Recheck it at the maintenance boundary.
				r.activateAfterMaintenance.Store(true)
			} else if !snapshot.Maintenance {
				if pending, fbErr := r.service.ModelFallbackPending(ctx, r.id); fbErr == nil && !pending {
					run, launchErr = r.startRunLocked(ctx, accepted)
				}
			}
		}
	}
	return run, launchErr
}
func (s *Service) Receipt(ctx context.Context, sessionID, inputID string) (InputReceipt, error) {
	if _, err := s.storedSession(ctx, sessionID); err != nil {
		return InputReceipt{}, err
	}
	receipt, err := s.CoreStore.LookupInput(ctx, sessionID, inputID)
	if errors.Is(err, core.ErrNotFound) {
		return InputReceipt{}, domain.Missing("inputs", inputID)
	}
	return InputReceipt{InputID: receipt.ID, SessionID: sessionID, Digest: receipt.Digest, AcceptedAt: receipt.AcceptedAt, EntryID: receipt.EntryID, State: string(receipt.State)}, err
}

// ResumeContext re-admits an already durable item to resume Core's passive
// maintenance after Host recovery. It neither reconstructs media nor drives a turn.
func (s *Service) ResumeContext(ctx context.Context, id string) error {
	if err := s.requireRunnable(ctx, id); err != nil {
		return err
	}
	if _, err := s.storedSession(ctx, id); err != nil {
		return err
	}
	state, err := s.CoreStore.LoadState(ctx, id)
	if err != nil || state.PendingInputs[core.InputContext] == 0 {
		return err
	}
	r, err := s.openRunnableAcquired(ctx, id)
	if err != nil {
		return err
	}
	defer r.releaseRuntime()
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	snapshot, err := r.snapshot()
	if err != nil {
		return err
	}
	if !snapshot.Running && !snapshot.Maintenance {
		if err = r.syncBusinessConfig(ctx); err != nil {
			return err
		}
	}
	return r.resumeContextLocked(ctx)
}

func (r *runtime) resumeContextLocked(ctx context.Context) error {
	if err := r.requireRunnable(ctx); err != nil {
		return err
	}
	if r.core.Load().State().PendingInputs[core.InputContext] == 0 {
		return nil
	}
	page, err := r.service.CoreStore.Pending(ctx, r.id, core.PendingQuery{Kind: core.EntryInputQueued, InputKind: core.InputContext, Limit: 1, MaxBytes: 128 << 20})
	if err != nil || len(page.Records) == 0 {
		return err
	}
	q := page.Records[0].Entry.Input
	_, err = r.injectPassiveLocked(ctx, core.Input{ID: q.ID, Digest: q.Digest, Contexts: q.Contexts}, false)
	return err
}
