import { markRaw, toRaw } from 'vue'
import type { ActivityStatus, Entry, ProcessStatus, SessionEvent, SessionView, Snapshot } from './types'
import type { TranscriptPosition } from './transcript-position'
import { carryTranscriptIdentity, reconcileTranscriptGroups } from './transcript-identity'
import { object } from './api'
import type { SubagentActivity } from './subagents'
import { compareEventTime } from './event-time'
import { deltaBytes } from './run-progress'
import { countSessionEntry, startSessionHistorySize } from './session-cache'

export interface PreviewPart { type: string; text: string; tool?: SessionEvent['tool_preview'] }
export interface Preview { runID: string; parts: Record<number, PreviewPart>; interrupted?: boolean; outputBytes?: number }
export interface LiveTool { name: string; text: string; started: boolean; ended: boolean; outputEnd?: number }
export interface SessionState {
  epoch: string
  sequence: number
  historyRevision: number
  view?: SessionView
  activityStatus?: ActivityStatus
  activityBoundary?: number
  activitySequence?: number
  entries: Record<string, Entry>
  trace: Record<string, Entry>
  previews: Record<string, Preview>
  tools: Record<string, LiveTool>
  processes: Record<string, ProcessStatus>
  completedAttempts: Set<string>
  completedRuns: Set<string>
  historyCursor?: string
  historyStartTime?: number
  historyGaps?: Array<{ start: number; end: number; activityAfter?: number }>
  traceCursor?: string
  scrollPosition?: TranscriptPosition
  subagentActivity?: Record<string, SubagentActivity>
  subagentActivityCursor?: string
  subagentActivityNextCursor?: string
  subagentActivityBoundary?: { sequence: number; cursor?: string }
}
export function emptyState(): SessionState {
  const state: SessionState = { epoch: '', sequence: 0, historyRevision: 0, entries: {}, trace: {}, previews: {}, tools: {}, processes: {}, completedAttempts: new Set(), completedRuns: new Set(), subagentActivity: {} }
  startSessionHistorySize(state)
  return state
}
export function addSubagentActivity(state: SessionState, activities: SubagentActivity[] = [], cursor?: string) {
  const retained = state.subagentActivity ??= {}
  let changed = false
  for (const activity of activities) {
    if (retained[activity.id]) continue
    retained[activity.id] = markRaw(activity)
    changed = true
  }
  if (changed) state.historyRevision++
  if (cursor && (state.subagentActivityCursor === undefined || Number(cursor) > Number(state.subagentActivityCursor))) state.subagentActivityCursor = cursor
}
export function addEntry(state: SessionState, entry: Entry, history = false) {
  // Entries are immutable facts. Replayed snapshots/pages must neither replace
  // their objects nor invalidate every rendered historical group.
  const existing = state.trace[entry.id] ?? state.entries[entry.id]
  const accepted = existing ?? markRaw(entry)
  const inHistory = history || ['message', 'context', 'compaction'].includes(accepted.kind)
  const start = history ? historyEntryTime(accepted) : undefined
  const expanded = start !== undefined && (state.historyStartTime === undefined || start < state.historyStartTime)
  if (expanded) state.historyStartTime = start
  if (state.trace[entry.id] && (!inHistory || state.entries[entry.id])) {
    if (expanded) state.historyRevision++
    return
  }
  state.trace[entry.id] = accepted
  countSessionEntry(state, accepted, !existing, inHistory && !state.entries[entry.id])
  if (!existing) durableHistory.get(toRaw(state))?.pending.push(accepted)
  state.historyRevision++
  if (inHistory) state.entries[entry.id] = accepted
  entry = accepted
  const attempt = entry.generation?.attempt_id
  if (attempt) { state.completedAttempts.add(attempt); delete state.previews[attempt] }
  if (entry.run && entry.run.status !== 'started') {
    state.completedRuns.add(entry.run.id)
    for (const [id, p] of Object.entries(state.previews)) if (p.runID === entry.run.id) delete state.previews[id]
  }
  if (entry.tool) {
    const id = entry.tool.invocation.execution_id
    const previous = state.tools[id]
    state.tools[id] = {
      name: entry.tool.invocation.call.name,
      text: previous?.text ?? '',
      outputEnd: previous?.outputEnd,
      started: previous?.started || entry.kind === 'tool_started' || Boolean(entry.tool.result),
      ended: previous?.ended || Boolean(entry.tool.result) || Boolean(entry.tool.control),
    }
  }
}
export function fromSnapshot(snapshot: Snapshot): SessionState {
  const state = emptyState()
  state.epoch = snapshot.epoch
  state.view = snapshot.view
  state.sequence = snapshot.view.event_sequence
  state.historyCursor = snapshot.history.next_cursor
  state.traceCursor = snapshot.trace.next_cursor
  for (const entry of snapshot.trace.entries ?? []) addEntry(state, entry)
  for (const entry of snapshot.history.entries ?? []) addEntry(state, entry, true)
  addSubagentActivity(state, snapshot.subagent_activity, snapshot.subagent_activity_cursor)
  state.subagentActivityNextCursor = snapshot.subagent_activity_next_cursor
  for (const process of snapshot.processes ?? []) state.processes[process.execution_id] = process
  return state
}
export function interruptPreviews(state: SessionState) {
  state.activityStatus = undefined
  // Core subscriptions only carry future deltas. A reconnect cannot recover a
  // missing middle segment, so keep the last known prefix frozen until commit.
  for (const preview of Object.values(state.previews)) preview.interrupted = true
  const attempt = state.view?.attempt
  if (attempt?.state === 'running' && attempt.attempt_id && !state.completedAttempts.has(attempt.attempt_id)) {
    const preview = state.previews[attempt.attempt_id] ??= { runID: attempt.run_id ?? state.view?.run_id ?? '', parts: {}, outputBytes: state.view?.run_progress ? 0 : undefined }
    preview.interrupted = true
  }
}
// Reconnection refreshes durable facts without throwing away pages the reader
// already loaded. Live output belongs to one server runtime and active run only.
export function reconcileSnapshot(previous: SessionState, snapshot: Snapshot): SessionState {
  const next = fromSnapshot(snapshot)
  const overlap = (snapshot.history.entries ?? []).some(entry => previous.entries[entry.id])
  const changed = Object.keys(next.trace).some(id => !previous.trace[id]) || Object.keys(next.entries).some(id => !previous.entries[id]) || Object.keys(next.subagentActivity ?? {}).some(id => !previous.subagentActivity?.[id])
  for (const id of Object.keys(next.trace)) next.trace[id] = previous.trace[id] ?? previous.entries[id] ?? next.trace[id]!
  for (const id of Object.keys(next.entries)) next.entries[id] = next.trace[id]!
  startSessionHistorySize(next, previous)
  for (const [id, entry] of Object.entries(next.trace)) {
    countSessionEntry(next, entry, !previous.trace[id], Boolean(next.entries[id] && !previous.entries[id]))
  }
  next.entries = { ...previous.entries, ...next.entries }
  next.trace = { ...previous.trace, ...next.trace }
  if (previous.historyStartTime !== undefined) next.historyStartTime = Math.min(previous.historyStartTime, next.historyStartTime ?? Infinity)
  next.historyGaps = previous.historyGaps
  const activityOverlap = Object.keys(next.subagentActivity ?? {}).some(id => previous.subagentActivity?.[id])
  for (const [id, activity] of Object.entries(next.subagentActivity ?? {})) next.subagentActivity![id] = previous.subagentActivity?.[id] ?? activity
  next.subagentActivity = { ...previous.subagentActivity, ...next.subagentActivity }
  next.subagentActivityBoundary = previous.subagentActivityBoundary
  if (activityOverlap) next.subagentActivityNextCursor = previous.subagentActivityNextCursor
  else if (previous.subagentActivityCursor && Number(next.subagentActivityNextCursor ?? 0) > Number(previous.subagentActivityCursor)) {
    next.subagentActivityBoundary ??= { sequence: Number(previous.subagentActivityCursor), cursor: previous.subagentActivityNextCursor }
  }
  next.historyRevision = previous.historyRevision + Number(changed)
  next.scrollPosition = previous.scrollPosition
  carryTranscriptIdentity(previous, next)
  if (overlap && snapshot.history.next_cursor) next.historyCursor = previous.historyCursor
  if (previous.epoch !== next.epoch) { if (previous.epoch) interruptPreviews(next); return next }
  for (const id of previous.completedAttempts) next.completedAttempts.add(id)
  for (const id of previous.completedRuns) next.completedRuns.add(id)
  for (const [id, tool] of Object.entries(previous.tools)) {
    const current = next.tools[id]
    next.tools[id] = current ? { ...current, text: tool.text, outputEnd: tool.outputEnd, ended: tool.ended || current.ended } : tool
  }
  for (const [id, process] of Object.entries(previous.processes ?? {})) {
    if (!next.processes[id] && !process.running) next.processes[id] = process
  }
  const currentAttempt = next.view?.attempt
  for (const [id, preview] of Object.entries(previous.previews)) {
    if (currentAttempt && (currentAttempt.state === 'retrying' || currentAttempt.attempt_id !== id)) continue
    if (preview.runID === next.view?.run_id && !next.completedAttempts.has(id) && !next.completedRuns.has(preview.runID)) next.previews[id] = preview
  }
  if (previous.epoch) interruptPreviews(next)
  return next
}
export function applyEvent(state: SessionState, envelope: SessionEvent): boolean {
  if (envelope.epoch !== state.epoch) return false
  addSubagentActivity(state, envelope.subagent_activity, envelope.subagent_activity_cursor)
  if (envelope.process) {
    state.processes ??= {}
    state.processes[envelope.process.execution_id] = envelope.process
  }
  const e = envelope.core
  if (e && e.sequence <= state.sequence) return true
  if (envelope.view && envelope.view.event_sequence >= (state.view?.event_sequence ?? 0)) state.view = envelope.view
  if (envelope.entry) addEntry(state, envelope.entry)
  applyActivity(state, envelope)
  if (!e) return true
  state.sequence = e.sequence
  if (e.attempt && state.view && e.sequence >= state.view.event_sequence && !state.completedRuns.has(e.run_id ?? '')) {
    state.view = { ...state.view, attempt: e.attempt, event_sequence: e.sequence }
  }
  if (e.type === 'run_end' && e.run_id) {
    state.completedRuns.add(e.run_id)
    for (const [id, p] of Object.entries(state.previews)) if (p.runID === e.run_id) delete state.previews[id]
  }
  if (e.attempt_id && ['attempt_failed', 'attempt_end', 'message_end', 'retry'].includes(e.type)) {
    state.completedAttempts.add(e.attempt_id)
    delete state.previews[e.attempt_id]
  }
  if (e.type === 'message_update' && e.attempt_id && e.model && !state.completedAttempts.has(e.attempt_id) && !state.completedRuns.has(e.run_id ?? '')) {
    const m = e.model
    if (m.content_index !== undefined && ['text_delta', 'reasoning_delta', 'tool_call_delta'].includes(m.type)) {
      const p: Preview = state.previews[e.attempt_id] ??= { runID: e.run_id ?? '', parts: {}, outputBytes: state.view?.run_progress ? 0 : undefined }
      // RunProgress samples this counter on its own timer. It must not
      // invalidate Vue subscriptions or schedule renders for every delta.
      const preview = toRaw(p)
      if (m.text && preview.outputBytes !== undefined) preview.outputBytes += deltaBytes(m.text)
      // Keep a disconnected preview frozen. A token estimate can still
      // advance on new fragments until the committed usage replaces it.
      if (preview.interrupted) return true
      const part = p.parts[m.content_index] ??= { type: m.type, text: '' }
      if (m.type === 'tool_call_delta') {
        // Retain the bounded display hint only. Argument fragments still
        // count toward run progress, without repainting the transcript.
        if (envelope.tool_preview) part.tool = markRaw(envelope.tool_preview)
      } else {
        part.text += m.text ?? ''
      }
    }
  }
  if (e.execution_id && e.type.startsWith('tool_execution')) {
    const tool = state.tools[e.execution_id] ??= { name: '', text: '', started: false, ended: false }
    if (e.type === 'tool_execution_start') tool.started = true
    if (e.type === 'tool_execution_end') tool.ended = true
    if (e.progress?.text) {
      tool.outputEnd = (tool.outputEnd ?? tool.text.length) + e.progress.text.length
      tool.text = (tool.text + e.progress.text).slice(-128_000)
    }
  }
  return true
}
function applyActivity(state: SessionState, envelope: SessionEvent) {
  const current = state.activityStatus
  const activeRun = state.view?.run_id
  const e = envelope.core
  if (!activeRun || state.view?.status === 'stopping' || state.completedRuns.has(activeRun) || (e?.type === 'run_end' && e.run_id === activeRun)) {
    if (current) state.activityStatus = undefined
    return
  }
  if (current && current.run_id !== activeRun) state.activityStatus = undefined
  if (e?.run_id === activeRun) {
    const committed = envelope.entry?.message
    const hasText = (e.model?.type === 'text_delta' && !!e.model.text)
      || (committed?.role === 'assistant' && committed.content?.some(part => part.type === 'text' && part.text))
    // A failed attempt may publish a new rule status at the same sequence. A
    // text delta or a body-only commit closes the segment, leaving only a clear.
    const boundary = hasText || e.type === 'attempt_start' ? e.sequence : e.type === 'attempt_failed' ? e.sequence - 1 : undefined
    if (boundary !== undefined) {
      state.activityBoundary = boundary
      if (current && current.core_sequence <= boundary) state.activityStatus = undefined
    }
  }
  const next = envelope.activity_status
  if (!next || next.run_id !== activeRun) return
  if (state.activityBoundary !== undefined && (next.core_sequence < state.activityBoundary || (next.core_sequence === state.activityBoundary && next.text))) return
  if (next.seq <= (state.activitySequence ?? 0) || (current?.run_id === activeRun && next.segment < current.segment)) return
  state.activitySequence = next.seq
  state.activityStatus = next.state === 'working' && next.text ? markRaw(next) : undefined
}
export function messageText(entry: Entry): string {
  const m = entry.message
  if (!m || m.is_error || (m.role === 'assistant' && ['error', 'cancelled'].includes(m.finish_reason ?? ''))) return ''
  const metadata = object(m.metadata)
  if (m.role === 'user') {
    if (typeof metadata.display_text === 'string') return metadata.display_text
    if (m.context_kind === 'im.observation') return ''
  }
  return (m.content ?? []).filter(p => p.type === 'text').map(p => p.text ?? '').join('\n')
}
export function scheduledMessage(entry: Entry) {
  const meta = object(entry.message?.metadata)
  if (meta.source !== 'schedule') return undefined
  const schedule = object(meta.schedule)
  return { title: typeof schedule.title === 'string' ? schedule.title : '', deliveredAt: typeof meta.accepted_at === 'string' ? meta.accepted_at : entry.time }
}
export function externalMessage(entry: Entry) {
  const meta = object(entry.message?.metadata)
  if (meta.source !== 'external') return undefined
  const external = object(meta.external)
  const computers = [...new Set((Array.isArray(external.sources) ? external.sources : []).map(source => {
    const record = object(source)
    return typeof record.computer_name === 'string' ? record.computer_name : typeof record.computer_id === 'string' ? record.computer_id : ''
  }).filter(Boolean))]
  return { title: typeof external.title === 'string' ? external.title : '', computers, deliveredAt: typeof meta.accepted_at === 'string' ? meta.accepted_at : entry.time }
}
function conversationMessage(entry: Entry) {
  const message = entry.message
  if (entry.kind === 'context' && message?.context_kind === 'external.events' && externalMessage(entry)) return message
  if (!message) return
  const metadata = object(message.metadata)
  if (entry.kind === 'context' && message.context_kind === 'im.observation' && message.role === 'user' && metadata.source === 'im' && metadata.im_trigger === true) return message
  if (entry.kind !== 'message' || message.context_kind && message.context_kind !== 'astral.subagent_instruction') return
  if (metadata.source === 'im.trigger' || metadata.source === 'im.wakeup' || metadata.source === 'im.reply_reminder') return
  return message
}
export function visibleEntry(entry: Entry) {
  const message = conversationMessage(entry)
  if (!message || message.is_error) return false
  if (message.role === 'assistant') return Boolean(messageText(entry))
  if (message.role !== 'user') return false
  const files = object(message.metadata).files
  return Boolean(messageText(entry)) || Boolean(message.content?.some(p => p.type === 'image')) || (Array.isArray(files) && files.length > 0)
}
function historyEntryTime(entry: Entry): number | undefined {
  const message = conversationMessage(entry)
  const assistantProcess = message?.role === 'assistant' && !message.is_error && !['error', 'cancelled'].includes(message.finish_reason ?? '') && message.content?.some(part => part.type === 'reasoning' && part.text || part.type === 'tool_call' && part.tool_call)
  if (!entry.tool && !entry.compaction && !visibleEntry(entry) && !assistantProcess) return
  const time = Date.parse(entry.time)
  return Number.isFinite(time) ? time : 0
}
// Trace tails can extend further than the paged conversation. Only readable
// main-history records establish where child activity can safely join it.
export function historyPageStart(entries: Entry[]): number | undefined {
  let start: number | undefined
  for (const entry of entries) {
    const time = historyEntryTime(entry)
    if (time !== undefined) start = Math.min(start ?? Infinity, time)
  }
  return start
}
export function sortedEntries(entries: Record<string, Entry>): Entry[] {
  return Object.values(entries).sort((a, b) => a.sequence - b.sequence)
}
export type TranscriptRow = { kind: 'message'; entry: Entry } | { kind: 'activity'; runID: string }
export function transcriptRows(state: SessionState): TranscriptRow[] {
  const messages = sortedEntries(state.entries).filter(visibleEntry)
  const activities = new Map<string, number>()
  for (const entry of messages) {
    if (entry.message?.role === 'assistant' && entry.run_id && !activities.has(entry.run_id)) activities.set(entry.run_id, entry.sequence - 0.5)
  }
  for (const entry of sortedEntries(state.trace)) {
    if (entry.run && entry.run.status !== 'started' && !activities.has(entry.run.id)) activities.set(entry.run.id, entry.sequence)
  }
  if (state.view?.run_id && !activities.has(state.view.run_id)) activities.set(state.view.run_id, Infinity)
  return [
    ...messages.map(entry => ({ order: entry.sequence, row: { kind: 'message' as const, entry } })),
    ...Array.from(activities, ([runID, order]) => ({ order, row: { kind: 'activity' as const, runID } })),
  ].sort((a, b) => a.order - b.order).map(item => item.row)
}

export type ProcessItem =
  | { kind: 'reasoning'; key: string; text: string; streaming?: boolean }
  | { kind: 'tool'; key: string; entry: Entry }
export type TranscriptBlock =
  | { kind: 'text'; key: string; text: string; streaming?: boolean }
  | { kind: 'subagent-status'; key: string; activity: SubagentActivity; workID?: string }
  | { kind: 'process'; key: string; items: ProcessItem[]; active?: boolean }
export interface TranscriptGroup {
  key: string
  role: 'user' | 'assistant' | 'compaction'
  runID?: string
  entries: Entry[]
  blocks: TranscriptBlock[]
  status?: string
  statusParams?: Record<string, string | number>
  active?: boolean
}

export function executionStatus(view: SessionView, fallback = 'working', responding = false): Pick<TranscriptGroup, 'status' | 'statusParams'> {
  if (view.status === 'stopping') return { status: 'stopping' }
  const attempt = view.attempt
  if (attempt?.state === 'retrying') return {
    status: attempt.purpose === 'compaction' ? 'retryingCompaction' : 'retryingModel',
    statusParams: { attempt: attempt.attempt + 1, max: attempt.max_attempts, time: attempt.next_retry_at ?? '' },
  }
  if (attempt?.state === 'running') {
    if (attempt.attempt <= 1 || responding) return { status: attempt.purpose === 'compaction' ? 'compacting' : fallback }
    return {
      status: attempt.purpose === 'compaction' ? 'compactionAttempt' : 'modelAttempt',
      statusParams: { attempt: attempt.attempt, max: attempt.max_attempts },
    }
  }
  return { status: fallback }
}
export function durableTranscriptGroups(state: SessionState): TranscriptGroup[] {
  const raw = toRaw(state)
  const previous = durableHistory.get(raw)
  const revision = state.historyRevision
  const history = state.historyCursor
  const start = state.historyStartTime
  const gaps = state.historyGaps
  const hasActivities = Boolean(Object.keys(state.subagentActivity ?? {}).length)
  const scopeChanged = !previous || previous.history !== history || previous.start !== start || previous.gaps !== gaps
  if (previous && !hasActivities && !scopeChanged && previous.revision === revision) return previous.groups

  const tail = previous && !hasActivities && !scopeChanged && previous.canAppend
    && revision === previous.revision + previous.pending.length
    && previous.pending.every((entry, index) => {
      const prior = index === 0 ? previous.tail.at(-1) : previous.pending[index - 1]
      return (!prior || entry.sequence > prior.sequence) && toolBelongsToTail(state, entry, previous.tail[0])
    })
  const entries = tail ? [...previous.tail, ...previous.pending] : sortedEntries({ ...state.trace, ...state.entries })
  const prefix = tail ? previous.groups.slice(0, previous.boundary) : []
  const groups = [...prefix, ...buildDurableGroups(state, entries)]
  const boundary = Math.max(0, groups.findLastIndex(group => group.role === 'user' || group.role === 'compaction'))
  const first = groups[boundary]?.role !== 'assistant' ? groups[boundary]?.entries[0] : undefined
  const firstIndex = first ? entries.indexOf(first) : -1
  const nextTail = firstIndex > 0 ? entries.slice(firstIndex) : entries
  // A tool can complete after the user boundary even though the originating
  // assistant message is earlier. The full path is needed for that linkage.
  const canAppend = !hasActivities
    && nextTail.every(entry => toolBelongsToTail(state, entry, first))
  durableHistory.set(raw, { groups, boundary, revision, history, start, gaps, canAppend, tail: nextTail, pending: [] })
  return groups
}

interface DurableHistory {
  groups: TranscriptGroup[]
  boundary: number
  revision: number
  history?: string
  start?: number
  gaps?: SessionState['historyGaps']
  canAppend: boolean
  tail: Entry[]
  pending: Entry[]
}
const durableHistory = new WeakMap<SessionState, DurableHistory>()

function toolBelongsToTail(state: SessionState, entry: Entry, first: Entry | undefined) {
  if (!entry.tool || !first) return true
  const assistantID = entry.tool.invocation.assistant_id
  const assistant = state.trace[assistantID] ?? state.entries[assistantID]
  return !!assistant && assistant.sequence >= first.sequence
}

function buildDurableGroups(state: SessionState, entries: Entry[]): TranscriptGroup[] {
  // Durable messages own accepted content. Attempts are separate execution
  // records; tool lifecycle entries may repeat the same invocation.
  const tools = new Map<string, Entry>()
  let handoffs: Set<string> | undefined
  let assignments: Map<string, string> | undefined
  for (const entry of entries) {
    if (entry.tool) tools.set(entry.tool.invocation.execution_id, entry)
    if (entry.compaction?.handoff_id) (handoffs ??= new Set()).add(entry.compaction.handoff_id)
    // A reused child can have ordinary runs between tracked assignments.
    // Only the host's report identifies a work item for this exact run.
    if (entry.message?.context_kind === 'astral.subagent') {
      const meta = object(entry.message.metadata)
      if (meta.work_anchor && typeof meta.child_session_id === 'string' && typeof meta.run_id === 'string') {
        const key = meta.child_session_id + ':' + meta.run_id
        const id = typeof meta.work_id === 'string' ? meta.work_id : ''
        assignments ??= new Map()
        assignments.set(key, assignments.has(key) && assignments.get(key) !== id ? '' : id)
      }
    }
  }
  const calls = new Map<string, Entry>()
  for (const entry of tools.values()) {
    const invocation = entry.tool!.invocation
    calls.set(`${invocation.assistant_id}:${invocation.call.id}`, entry)
  }
  const groups: TranscriptGroup[] = []
  const shownTools = new Set<string>()
  function assistant(runID: string | undefined, key: string) {
    let group = groups.at(-1)
    if (group?.role !== 'assistant' || group.runID !== runID) {
      const boundary = group && group.role !== 'assistant' ? group.key : 'start'
      group = { key: runID ? `run:${runID}:${boundary}` : key, role: 'assistant', runID, entries: [], blocks: [] }
      groups.push(group)
    }
    return group
  }
  function process(group: TranscriptGroup, item?: ProcessItem) {
    const last = group.blocks.at(-1)
    const block: Extract<TranscriptBlock, { kind: 'process' }> = last?.kind === 'process' ? last : {
      kind: 'process' as const,
      key: `${group.key}:process:${group.blocks.filter(block => block.kind !== 'process').length}`,
      items: [],
    }
    if (block !== last) group.blocks.push(block)
    if (item) block.items.push(item)
    return block
  }
  function tool(entry: Entry) {
    const invocation = entry.tool!.invocation
    // Only a committed checkpoint replaces the exclusive handoff call. A
    // failed or interrupted attempt still needs its own tool details.
    if (handoffs?.has(invocation.assistant_id)) return
    if (shownTools.has(invocation.execution_id)) return
    shownTools.add(invocation.execution_id)
    const group = assistant(invocation.run_id, `run:${invocation.run_id}:${entry.id}`)
    process(group, { kind: 'tool', key: invocation.execution_id, entry })
  }
  const activities = Object.values(state.subagentActivity ?? {}).map(activity => ({ activity, time: Date.parse(activity.time) }))
    .filter(({ activity, time }) => {
      if (!Number.isFinite(time)) return true
      if (state.historyCursor && (state.historyStartTime === undefined || time < state.historyStartTime)) return false
      return !state.historyGaps?.some(gap => (gap.activityAfter === undefined || activity.sequence > gap.activityAfter) && time > gap.start && time < gap.end)
    })
    .sort((a, b) => compareEventTime(a.activity.time, b.activity.time) || a.activity.sequence - b.activity.sequence)
  let activityIndex = 0
  function activityRow(activity: SubagentActivity) {
    let group = groups.at(-1)
    if (group?.role !== 'assistant') {
      group = { key: `subagent-status:${activity.id}`, role: 'assistant', entries: [], blocks: [] }
      groups.push(group)
    }
    const workID = assignments?.get(activity.child_session_id + ':' + activity.run_id) || undefined
    group.blocks.push({ kind: 'subagent-status', key: `subagent-status:${activity.id}`, activity, workID })
  }
  for (const entry of entries) {
    while (activityIndex < activities.length && compareEventTime(activities[activityIndex]!.activity.time, entry.time) < 0) activityRow(activities[activityIndex++]!.activity)
    const message = conversationMessage(entry)
    if (entry.kind === 'compaction' && entry.compaction) {
      groups.push({ key: `compaction:${entry.id}`, role: 'compaction', entries: [entry], blocks: [] })
    } else if (message?.role === 'user' && visibleEntry(entry)) {
      groups.push({ key: entry.id, role: 'user', entries: [entry], blocks: [] })
    } else if (entry.kind === 'message' && message?.role === 'assistant' && !message.is_error && !['error', 'cancelled'].includes(message.finish_reason ?? '')) {
      const group = assistant(entry.run_id, `run:${entry.run_id}:${entry.id}`)
      // The hidden call is an incomplete batch boundary. Leave the fork
      // action anchored to the preceding reply, while keeping its reasoning.
      if (!handoffs?.has(entry.id)) group.entries.push(entry)
      for (const [index, part] of (message.content ?? []).entries()) {
        const key = `${entry.generation?.attempt_id || entry.id}:${index}`
        if (part.type === 'text' && part.text) group.blocks.push({ kind: 'text', key, text: part.text })
        else if (part.type === 'reasoning' && part.text) process(group, { kind: 'reasoning', key, text: part.text })
        else if (part.type === 'tool_call' && part.tool_call) {
          const execution = calls.get(`${entry.id}:${part.tool_call.id}`)
          if (execution) tool(execution)
        }
      }
    } else if (entry.tool) {
      tool(tools.get(entry.tool.invocation.execution_id)!)
    } else if (entry.run?.status === 'cancelled') {
      assistant(entry.run.id, `run:${entry.run.id}:${entry.id}`).status = 'stopped'
    }
  }
  while (activityIndex < activities.length) activityRow(activities[activityIndex++]!.activity)
  return groups
}

export function liveTranscriptGroups(state: SessionState, durable: TranscriptGroup[]): TranscriptGroup[] {
  // Copy only the tail that may receive live blocks. Historical groups keep
  // their identity and never need rebuilding for a model text delta.
  const groups = [...durable]
  const tail = groups.at(-1)
  if (tail?.role === 'assistant') groups[groups.length - 1] = { ...tail, blocks: tail.blocks.map(block => block.kind === 'process' ? { ...block, items: [...block.items] } : block) }
  function assistant(runID: string | undefined, key: string) {
    let group = groups.at(-1)
    if (group?.role !== 'assistant' || group.runID !== runID) {
      const boundary = group && group.role !== 'assistant' ? group.key : 'start'
      group = { key: runID ? `run:${runID}:${boundary}` : key, role: 'assistant', runID, entries: [], blocks: [] }
      groups.push(group)
    }
    return group
  }
  function process(group: TranscriptGroup, item?: ProcessItem) {
    const last = group.blocks.at(-1)
    const block: Extract<TranscriptBlock, { kind: 'process' }> = last?.kind === 'process' ? last : { kind: 'process', key: `${group.key}:process:${group.blocks.filter(block => block.kind !== 'process').length}`, items: [] }
    if (block !== last) group.blocks.push(block)
    if (item) block.items.push(item)
    return block
  }
  const runID = state.view?.run_id
  for (const [attempt, preview] of Object.entries(state.previews)) {
    const group = assistant(preview.runID, `run:${preview.runID}:live`)
    for (const [index, part] of Object.entries(preview.parts).sort(([a], [b]) => Number(a) - Number(b))) {
      const key = `${attempt}:${index}`
      if (part.type === 'text_delta' && part.text) group.blocks.push({ kind: 'text', key, text: part.text, streaming: true })
      else if (part.type === 'reasoning_delta' && part.text) process(group, { kind: 'reasoning', key, text: part.text, streaming: true })
    }
  }
  if (runID && !state.completedRuns.has(runID)) {
    const group = assistant(runID, `run:${runID}:live`)
    group.active = true
    const attempt = state.view!.attempt
    const responding = attempt?.purpose === 'generation' && (!!state.previews[attempt.attempt_id] || state.completedAttempts.has(attempt.attempt_id))
    Object.assign(group, executionStatus(state.view!, 'working', responding))
    process(group).active = true
  } else if (state.view && ['compacting', 'stopping'].includes(state.view.status) && !runID) {
    const group: TranscriptGroup = { key: 'maintenance', role: 'assistant', entries: [], blocks: [], active: true, ...executionStatus(state.view, 'compacting') }
    process(group).active = true
    groups.push(group)
  }
  return reconcileTranscriptGroups(state, groups.filter(group => group.role !== 'assistant' || group.blocks.length || group.status))
}

export function transcriptGroups(state: SessionState): TranscriptGroup[] {
  return liveTranscriptGroups(state, durableTranscriptGroups(state))
}
