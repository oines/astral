package harness

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/oines/astral/internal/domain"
	"github.com/oines/astral/internal/persistence"
)

const (
	processMemoryBufferBytes    = 128 * 1024
	processPersistedOutputBytes = 64 * 1024
	maxRetainedEndedProcesses   = 16
	processOutputKind           = "process_outputs"
)

// ProcessStatus describes the live or persisted terminal state of an
// asynchronous exec_command process without transferring its output body.
type ProcessStatus struct {
	ExecutionID string `json:"execution_id"`
	Running     bool   `json:"running"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Error       string `json:"error,omitempty"`
	HasOutput   bool   `json:"has_output,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// ProcessOutputSnapshot is the initial payload returned when a reader expands
// an asynchronous exec_command process to inspect its output.
type ProcessOutputSnapshot struct {
	ExecutionID string `json:"execution_id"`
	Running     bool   `json:"running"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Error       string `json:"error,omitempty"`
	Output      string `json:"output"`
	Truncated   bool   `json:"truncated,omitempty"`
}

// ProcessOutputUpdate represents an incremental output chunk or terminal state
// emitted to an active expanded output subscriber.
type ProcessOutputUpdate struct {
	Chunk     string `json:"chunk,omitempty"`
	Reset     bool   `json:"reset,omitempty"`
	Output    string `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Done      bool   `json:"done,omitempty"`
	ExitCode  *int   `json:"exit_code,omitempty"`
	Error     string `json:"error,omitempty"`
}

type processOutputRecord struct {
	domain.Meta
	SessionID   string `json:"session_id"`
	ExecutionID string `json:"execution_id"`
	RuntimeID   string `json:"runtime_id"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	Error       string `json:"error,omitempty"`
	Output      string `json:"output"`
	Truncated   bool   `json:"truncated,omitempty"`
}

type processObserver struct {
	runtime     *runtime
	sessionID   string
	executionID string

	mu           sync.Mutex
	buf          []byte
	head         int
	length       int
	baseOffset   int64
	truncated    bool
	async        bool
	exited       bool
	exitCode     *int
	exitErr      string
	outputClosed bool
	closedCh     chan struct{}
	finalizing   bool
	persisted    bool
	endedAt      time.Time
	subs         map[chan struct{}]struct{}
}

func newProcessObserver(r *runtime, executionID string) *processObserver {
	return &processObserver{
		runtime:     r,
		sessionID:   r.id,
		executionID: executionID,
		closedCh:    make(chan struct{}),
		subs:        map[chan struct{}]struct{}{},
	}
}

func (o *processObserver) append(chunk []byte) {
	if len(chunk) == 0 {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	size := len(o.buf)
	needed := min(processMemoryBufferBytes, o.length+len(chunk))
	if needed > size {
		size = min(processMemoryBufferBytes, max(4096, 2*size, needed))
		buffer := make([]byte, size)
		copy(buffer, o.buf)
		o.buf = buffer
	}
	drop := max(0, o.length+len(chunk)-size)
	if drop > 0 {
		old := min(drop, o.length)
		o.head = (o.head + old) % size
		o.length -= old
		chunk = chunk[drop-old:]
		o.baseOffset += int64(drop)
		o.truncated = true
	}
	tail := (o.head + o.length) % size
	copied := copy(o.buf[tail:], chunk)
	copy(o.buf, chunk[copied:])
	o.length += len(chunk)
	if drop > 0 {
		cut := o.runeStartLocked(0, o.length)
		o.head = (o.head + cut) % size
		o.length -= cut
		o.baseOffset += int64(cut)
	}
	o.notifySubscribersLocked()
}

func (o *processObserver) runeStartLocked(start, end int) int {
	for start < end && !utf8.RuneStart(o.buf[(o.head+start)%len(o.buf)]) {
		start++
	}
	return start
}

// Leave an incomplete UTF-8 sequence at the write position for the next read.
func (o *processObserver) outputEndLocked() int {
	for i := o.length - 1; i >= max(0, o.length-utf8.UTFMax); i-- {
		b := o.buf[(o.head+i)%len(o.buf)]
		if utf8.RuneStart(b) {
			var suffix [utf8.UTFMax]byte
			for j := i; j < o.length; j++ {
				suffix[j-i] = o.buf[(o.head+j)%len(o.buf)]
			}
			if !utf8.FullRune(suffix[:o.length-i]) {
				return i
			}
			break
		}
	}
	return o.length
}

func (o *processObserver) outputLocked(start, end int) string {
	start = o.runeStartLocked(start, end)
	if start == end {
		return ""
	}
	at := (o.head + start) % len(o.buf)
	count := end - start
	if at+count <= len(o.buf) {
		return string(o.buf[at : at+count])
	}
	var out strings.Builder
	out.Grow(count)
	out.Write(o.buf[at:])
	out.Write(o.buf[:count-(len(o.buf)-at)])
	return out.String()
}

func (o *processObserver) closeOutput() {
	o.mu.Lock()
	if !o.outputClosed {
		o.outputClosed = true
		close(o.closedCh)
		o.notifySubscribersLocked()
	}
	o.mu.Unlock()
}

func (o *processObserver) notifySubscribersLocked() {
	for ch := range o.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (o *processObserver) statusLocked() ProcessStatus {
	var code *int
	if o.exitCode != nil {
		v := *o.exitCode
		code = &v
	}
	return ProcessStatus{
		ExecutionID: o.executionID,
		Running:     !o.exited,
		ExitCode:    code,
		Error:       o.exitErr,
		HasOutput:   o.outputEndLocked() > 0,
		Truncated:   o.truncated,
	}
}

func (o *processObserver) snapshotLocked() (ProcessOutputSnapshot, int64) {
	var code *int
	if o.exitCode != nil {
		v := *o.exitCode
		code = &v
	}
	end := o.outputEndLocked()
	return ProcessOutputSnapshot{
		ExecutionID: o.executionID,
		Running:     !o.exited,
		ExitCode:    code,
		Error:       o.exitErr,
		Output:      o.outputLocked(0, end),
		Truncated:   o.truncated,
	}, o.baseOffset + int64(end)
}

func (o *processObserver) markAsync() {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.async {
		return
	}
	o.async = true
	if o.exited {
		go o.finalizeAsync()
		return
	}
	// Serialize the running notification with exit. Only finalizeAsync
	// publishes terminal status, after the output has drained.
	o.runtime.service.publishProcessStatus(o.sessionID, o.statusLocked())
}

func (o *processObserver) markExited(code int, err error) {
	o.mu.Lock()
	if o.exited {
		o.mu.Unlock()
		return
	}
	o.exited = true
	o.endedAt = time.Now()
	if err == nil {
		v := code
		o.exitCode = &v
	} else {
		if code != 0 {
			v := code
			o.exitCode = &v
		}
		o.exitErr = err.Error()
	}
	async := o.async
	o.notifySubscribersLocked()
	o.mu.Unlock()

	if async {
		go o.finalizeAsync()
	}
}

func (o *processObserver) finalizeAsync() {
	// Briefly wait for the final bytes draining from Output() so the persisted
	// terminal snapshot captures the tail of the process output.
	select {
	case <-o.closedCh:
	case <-time.After(200 * time.Millisecond):
	}

	o.mu.Lock()
	if o.finalizing {
		o.mu.Unlock()
		return
	}
	o.finalizing = true
	status := o.statusLocked()
	end := o.outputEndLocked()
	start := max(0, end-processPersistedOutputBytes)
	output := o.outputLocked(start, end)
	truncated := o.truncated || start > 0
	status.Truncated = truncated
	var code *int
	if o.exitCode != nil {
		v := *o.exitCode
		code = &v
	}
	errText := o.exitErr
	o.notifySubscribersLocked()
	o.mu.Unlock()

	o.runtime.service.publishProcessStatus(o.sessionID, status)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	record := processOutputRecord{
		Meta:        domain.Meta{ID: o.executionID},
		SessionID:   o.sessionID,
		ExecutionID: o.executionID,
		RuntimeID:   o.runtime.service.RuntimeID,
		ExitCode:    code,
		Error:       errText,
		Output:      output,
		Truncated:   truncated,
	}
	if err := o.runtime.service.Store.SaveCurrent(ctx, processOutputKind, &record.Meta, &record); err != nil {
		return
	}
	o.mu.Lock()
	// Give the tool time to post its completion before an idle runtime can be evicted.
	o.runtime.touch()
	o.persisted = true
	o.mu.Unlock()
	o.runtime.pruneEndedObservers()
}

// ProcessOutputSubscription streams incremental output from a live observer.
type ProcessOutputSubscription struct {
	observer *processObserver
	ch       chan struct{}
	offset   int64
	once     sync.Once
}

// Next waits for new output or completion, coalescing rapid writes into one update.
func (s *ProcessOutputSubscription) Next(ctx context.Context) (ProcessOutputUpdate, bool) {
	if s == nil || s.observer == nil {
		return ProcessOutputUpdate{}, false
	}
	for {
		update, ready := s.readPending()
		if ready {
			return update, true
		}
		select {
		case <-ctx.Done():
			return ProcessOutputUpdate{}, false
		case _, ok := <-s.ch:
			if !ok {
				return ProcessOutputUpdate{}, false
			}
			// Coalesce bursts briefly to keep SSE traffic and browser painting smooth.
			timer := time.NewTimer(120 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ProcessOutputUpdate{}, false
			case <-timer.C:
			}
		}
	}
}

func (s *ProcessOutputSubscription) readPending() (ProcessOutputUpdate, bool) {
	o := s.observer
	o.mu.Lock()
	defer o.mu.Unlock()

	end := o.outputEndLocked()
	endOffset := o.baseOffset + int64(end)
	var update ProcessOutputUpdate
	hasChange := false
	if s.offset < o.baseOffset {
		update.Reset = true
		update.Output = o.outputLocked(0, end)
		update.Truncated = o.truncated
		s.offset = endOffset
		hasChange = true
	} else if endOffset > s.offset {
		start := int(s.offset - o.baseOffset)
		update.Chunk = o.outputLocked(start, end)
		update.Truncated = o.truncated
		s.offset = endOffset
		hasChange = true
	}
	if o.exited && (o.outputClosed || o.finalizing) {
		update.Done = true
		if o.exitCode != nil {
			v := *o.exitCode
			update.ExitCode = &v
		}
		update.Error = o.exitErr
		update.Truncated = o.truncated
		hasChange = true
	}
	return update, hasChange
}

func (s *ProcessOutputSubscription) Close() {
	if s == nil || s.observer == nil {
		return
	}
	s.once.Do(func() {
		o := s.observer
		o.mu.Lock()
		delete(o.subs, s.ch)
		close(s.ch)
		o.mu.Unlock()
		o.runtime.pruneEndedObservers()
		o.runtime.releaseRuntime()
	})
}

type observedOutput struct {
	io.ReadCloser
	observer *processObserver
}

func (o *observedOutput) Read(p []byte) (int, error) {
	n, err := o.ReadCloser.Read(p)
	if n > 0 {
		o.observer.append(p[:n])
	}
	if err != nil {
		o.observer.closeOutput()
	}
	return n, err
}

func (o *observedOutput) Close() error {
	o.observer.closeOutput()
	return o.ReadCloser.Close()
}

func (r *runtime) registerObserver(executionID string) *processObserver {
	obs := newProcessObserver(r, executionID)
	r.processMu.Lock()
	if r.processObservers == nil {
		r.processObservers = map[string]*processObserver{}
	}
	r.processObservers[executionID] = obs
	r.processMu.Unlock()
	return obs
}

// Wait can finish just after the SDK yields a terminal and before Execute
// returns. Only the initial result can tell us whether to keep the observer.
func (r *runtime) finishProcessStart(executionID string, yielded bool) {
	r.processMu.Lock()
	obs := r.processObservers[executionID]
	if !yielded {
		delete(r.processObservers, executionID)
	}
	r.processMu.Unlock()
	if yielded && obs != nil {
		obs.markAsync()
	}
}

func (r *runtime) hasActiveProcessObservers() bool {
	r.processMu.Lock()
	defer r.processMu.Unlock()
	for _, obs := range r.processObservers {
		obs.mu.Lock()
		active := !obs.exited || (obs.async && !obs.persisted) || len(obs.subs) != 0
		obs.mu.Unlock()
		if active {
			return true
		}
	}
	return false
}

func (r *runtime) pruneEndedObservers() {
	r.processMu.Lock()
	defer r.processMu.Unlock()
	var ended []*processObserver
	for _, obs := range r.processObservers {
		obs.mu.Lock()
		isEnded := obs.async && obs.exited && obs.persisted && len(obs.subs) == 0
		obs.mu.Unlock()
		if isEnded {
			ended = append(ended, obs)
		}
	}
	if len(ended) <= maxRetainedEndedProcesses {
		return
	}
	// Evict oldest ended observers; their bounded terminal snapshot is already persisted.
	for len(ended) > maxRetainedEndedProcesses {
		oldestIdx := 0
		for i := 1; i < len(ended); i++ {
			if ended[i].endedAt.Before(ended[oldestIdx].endedAt) {
				oldestIdx = i
			}
		}
		delete(r.processObservers, ended[oldestIdx].executionID)
		ended = append(ended[:oldestIdx], ended[oldestIdx+1:]...)
	}
}

func (r *runtime) liveProcessStatuses() []ProcessStatus {
	r.processMu.Lock()
	observers := make([]*processObserver, 0, len(r.processObservers))
	for _, obs := range r.processObservers {
		observers = append(observers, obs)
	}
	r.processMu.Unlock()

	var statuses []ProcessStatus
	for _, obs := range observers {
		obs.mu.Lock()
		if obs.async {
			statuses = append(statuses, obs.statusLocked())
		}
		obs.mu.Unlock()
	}
	return statuses
}

func (s *Service) publishProcessStatus(sessionID string, status ProcessStatus) {
	s.processWatchMu.Lock()
	defer s.processWatchMu.Unlock()
	for ch := range s.processWatchers[sessionID] {
		select {
		case ch <- status:
		default:
			// Drop stale queued status in favor of the newest transition.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- status:
			default:
			}
		}
	}
}

// WatchProcesses subscribes to asynchronous process lifecycle updates for a Session.
func (s *Service) WatchProcesses(sessionID string) (<-chan ProcessStatus, func()) {
	ch := make(chan ProcessStatus, 32)
	s.processWatchMu.Lock()
	if s.processWatchers == nil {
		s.processWatchers = map[string]map[chan ProcessStatus]struct{}{}
	}
	if s.processWatchers[sessionID] == nil {
		s.processWatchers[sessionID] = map[chan ProcessStatus]struct{}{}
	}
	s.processWatchers[sessionID][ch] = struct{}{}
	s.processWatchMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.processWatchMu.Lock()
			if group := s.processWatchers[sessionID]; group != nil {
				delete(group, ch)
				if len(group) == 0 {
					delete(s.processWatchers, sessionID)
				}
			}
			s.processWatchMu.Unlock()
		})
	}
	return ch, cancel
}

// SessionProcesses returns live asynchronous process statuses merged with
// bounded persisted terminal records for the given Session.
func (s *Service) SessionProcesses(ctx context.Context, sessionID string) ([]ProcessStatus, error) {
	byID := map[string]ProcessStatus{}

	s.mu.Lock()
	r := s.runtimes[sessionID]
	s.mu.Unlock()
	if r != nil {
		for _, status := range r.liveProcessStatuses() {
			byID[status.ExecutionID] = status
		}
	}

	rows, err := s.Store.ProcessOutputSummaries(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	for _, rec := range rows {
		if _, exists := byID[rec.ExecutionID]; exists {
			continue
		}
		byID[rec.ExecutionID] = ProcessStatus{
			ExecutionID: rec.ExecutionID,
			Running:     false,
			ExitCode:    rec.ExitCode,
			Error:       rec.Error,
			HasOutput:   rec.HasOutput,
			Truncated:   rec.Truncated,
		}
	}

	out := make([]ProcessStatus, 0, len(byID))
	for _, status := range byID {
		out = append(out, status)
	}
	return out, nil
}

// ObserveProcessOutput returns the current output snapshot for an asynchronous
// process and, when the process is still live in memory, an incremental stream.
func (s *Service) ObserveProcessOutput(ctx context.Context, sessionID, executionID string) (ProcessOutputSnapshot, *ProcessOutputSubscription, error) {
	// Ensure the Session exists and is accessible.
	var record domain.Session
	if err := s.Store.Get(ctx, "sessions", sessionID, &record); err != nil {
		return ProcessOutputSnapshot{}, nil, err
	}
	if record.Deletion != nil {
		return ProcessOutputSnapshot{}, nil, domain.Missing("Session", sessionID)
	}

	if r := s.acquireCachedRuntime(sessionID); r != nil {
		r.processMu.Lock()
		obs := r.processObservers[executionID]
		if obs != nil {
			obs.mu.Lock()
			snap, offset := obs.snapshotLocked()
			var sub *ProcessOutputSubscription
			if !obs.exited || !obs.outputClosed {
				ch := make(chan struct{}, 1)
				obs.subs[ch] = struct{}{}
				r.runtimeUsers.Add(1)
				sub = &ProcessOutputSubscription{observer: obs, ch: ch, offset: offset}
			}
			obs.mu.Unlock()
			r.processMu.Unlock()
			r.releaseRuntime()
			return snap, sub, nil
		}
		r.processMu.Unlock()
		r.releaseRuntime()
	}

	var stored processOutputRecord
	if err := s.Store.Get(ctx, processOutputKind, executionID, &stored); err != nil {
		return ProcessOutputSnapshot{}, nil, err
	}
	if stored.SessionID != sessionID {
		return ProcessOutputSnapshot{}, nil, domain.Missing("process output", executionID)
	}
	return ProcessOutputSnapshot{
		ExecutionID: stored.ExecutionID,
		Running:     false,
		ExitCode:    stored.ExitCode,
		Error:       stored.Error,
		Output:      stored.Output,
		Truncated:   stored.Truncated,
	}, nil, nil
}

func purgeSessionProcessOutputs(ctx context.Context, tx *persistence.Tx, sessionID string) error {
	return tx.PurgeSessionProcesses(ctx, sessionID)
}
