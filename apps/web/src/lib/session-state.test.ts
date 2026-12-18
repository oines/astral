import { describe, expect, it } from 'vitest'
import { addEntry, applyEvent, emptyState, fromSnapshot, reconcileSnapshot, durableTranscriptGroups, liveTranscriptGroups, messageText, scheduledMessage, transcriptGroups, transcriptRows, visibleEntry } from './session-state'
import type { ActivityStatus, CoreEvent, Entry, SessionEvent, SessionView, Snapshot } from './types'
import { deltaBytes, liveOutput } from './run-progress'

function entry(id: string, sequence: number, rest: Partial<Entry>): Entry {
  return { id, sequence, kind: 'message', session_id: 'session', version: 7, time: '2026-10-21T00:00:00Z', ...rest }
}
const view: SessionView = {
  id: 'session', agent_id: 'agent', revision: 1, created_at: '', updated_at: '', title: 'Work',
  archived: false, pinned: false, source: 'web', rollout_id: 'rollout', head_id: 'head',
  status: 'running', can_continue: false, model_available: true, model_fallback_active: false, run_id: 'run', selection: { id: 'model' }, approvals: [], pending: [], unresolved: [], event_sequence: 0,
}
function snapshot(history: Entry[] = [], trace: Entry[] = []): Snapshot {
  return { epoch: 'server-a', view, history: { entries: history, head_id: 'head' }, trace: { entries: trace, head_id: 'head' }, subagent_activity: [], subagent_activity_cursor: '0' }
}
function event(sequence: number, rest: Partial<CoreEvent>) {
  return { epoch: 'server-a', core: { sequence, session_id: 'session', run_id: 'run', type: 'message_update', attempt_id: 'attempt', ...rest } }
}

function activity(seq: number, core_sequence: number, rest: Partial<ActivityStatus> = {}): SessionEvent {
  return { epoch: 'server-a', activity_status: { run_id: 'run', segment: 1, state: 'working', text: 'Checking files', source: 'native_reasoning', seq, core_sequence, ...rest } }
}

describe('live generation counters', () => {
  function liveSnapshot(): Snapshot {
    const current = snapshot()
    current.view = {
      ...view,
      run_progress: { started_at: '2026-10-21T00:00:00Z', output_tokens: 42 },
      attempt: { run_id: 'run', attempt_id: 'attempt', state: 'running', purpose: 'generation', attempt: 1, max_attempts: 5 },
    }
    return current
  }
  it('combines only the current generation with committed usage, without retaining streamed JSON', () => {
    const state = fromSnapshot(liveSnapshot())
    expect(liveOutput(state)).toEqual({ tokens: 42, estimated: false })
    const fragments = ['你好🎵', 'aé', '{"file":"']
    expect(deltaBytes(fragments.join(''))).toBe(new TextEncoder().encode(fragments.join('')).length)
    for (const [i, type] of ['reasoning_delta', 'text_delta', 'tool_call_delta'].entries()) {
      const e = event(i + 1, { model: { type, content_index: i, text: fragments[i] } })
      applyEvent(state, e)
      applyEvent(state, e)
    }
    expect(liveOutput(state)).toEqual({ tokens: 48, estimated: true })
    expect(state.previews.attempt!.parts[2]).toEqual({ type: 'tool_call_delta', text: '' })
    expect(transcriptGroups(state).at(-1)?.status).toBe('working')
    applyEvent(state, event(4, { type: 'tool_execution_update', execution_id: 'exec', progress: { text: 'not generated' } }))
    expect(liveOutput(state)?.tokens).toBe(48)
    const accepted = entry('accepted', 1, {
      run_id: 'run', usage: { available: true, output_tokens: 4 },
      generation: { attempt_id: 'attempt', configuration_id: 'cfg', context_digest: 'digest', model: { id: 'model', context_window: 1000, max_output_tokens: 100 } },
      message: { role: 'assistant', content: [{ type: 'tool_call', tool_call: { id: 'call', name: 'read', arguments: { file: 'hello' } } }] },
    })
    const next = { ...state.view!, event_sequence: 5, run_progress: { ...state.view!.run_progress!, output_tokens: 46 } }
    applyEvent(state, { ...event(5, { type: 'committed' }), entry: accepted, view: next })
    expect(liveOutput(state)).toEqual({ tokens: 46, estimated: false })
    expect(state.entries.accepted?.message?.content?.[0]?.tool_call?.arguments).toEqual({ file: 'hello' })
  })
  it('discards failed attempts and ignores compaction, but keeps a missing report marked as estimated', () => {
    const state = fromSnapshot(liveSnapshot())
    const model = { type: 'text_delta', content_index: 0, text: 'test' }
    applyEvent(state, event(1, { model }))
    expect(liveOutput(state)?.tokens).toBe(43)
    applyEvent(state, event(2, { type: 'attempt_failed' }))
    expect(liveOutput(state)).toEqual({ tokens: 42, estimated: false })
    state.view!.attempt = { ...state.view!.attempt!, attempt_id: 'compact', purpose: 'compaction' }
    applyEvent(state, event(3, { attempt_id: 'compact', model }))
    expect(liveOutput(state)?.tokens).toBe(42)
    state.view!.run_progress!.estimated = true
    expect(liveOutput(state)?.estimated).toBe(true)
  })
  it('resumes counting after reconnect while keeping a partial body frozen', () => {
    const state = fromSnapshot(liveSnapshot())
    const model = { type: 'text_delta', content_index: 0, text: 'test' }
    applyEvent(state, event(1, { model }))
    const boundary = liveSnapshot()
    boundary.view.event_sequence = 2
    const next = reconcileSnapshot(state, boundary)
    applyEvent(next, event(3, { model }))
    expect(next.previews.attempt?.parts[0]?.text).toBe('test')
    expect(liveOutput(next)).toEqual({ tokens: 44, estimated: true })
    const newRun = liveSnapshot()
    newRun.view.run_id = 'another'
    newRun.view.run_progress!.output_tokens = 0
    expect(liveOutput(reconcileSnapshot(next, newRun))).toEqual({ tokens: 0, estimated: false })
  })
})

describe('live activity summaries', () => {
  it('clears the previous segment when text starts and rejects a queued summary from that segment', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, activity(1, 5))
    expect(state.activityStatus?.text).toBe('Checking files')
    applyEvent(state, event(7, { model: { type: 'text_delta', content_index: 0, text: 'A response' } }))
    applyEvent(state, activity(2, 6))
    expect(state.activityStatus).toBeUndefined()
    applyEvent(state, activity(3, 7, { text: undefined, source: undefined }))
    applyEvent(state, activity(5, 8, { segment: 2, text: 'Reading results' }))
    applyEvent(state, activity(4, 8, { segment: 2, text: 'Out of order' }))
    expect(state.activityStatus?.text).toBe('Reading results')
    applyEvent(state, event(10, { type: 'run_end' }))
    applyEvent(state, activity(6, 9, { segment: 2 }))
    expect(state.activityStatus).toBeUndefined()
  })

  it('ignores activity for another run, clears it on Stop and refreshes it after a reconnect', () => {
    let state = fromSnapshot(snapshot())
    applyEvent(state, activity(1, 3, { run_id: 'previous' }))
    expect(state.activityStatus).toBeUndefined()
    applyEvent(state, activity(11, 4))
    applyEvent(state, { epoch: 'server-a', view: { ...view, status: 'stopping', event_sequence: 5 } })
    applyEvent(state, activity(12, 6))
    expect(state.activityStatus).toBeUndefined()

    state = reconcileSnapshot(state, snapshot())
    applyEvent(state, activity(1, 6, { segment: 2 }))
    expect(state.activityStatus).toMatchObject({ seq: 1, segment: 2 })
    state = reconcileSnapshot(state, { ...snapshot(), epoch: 'server-b' })
    expect(state.activityStatus).toBeUndefined()
    expect(applyEvent(state, activity(13, 7))).toBe(false)
  })

  it('clears an old segment when an adapter commits a reply without streaming text', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, activity(1, 3))
    applyEvent(state, {
      ...event(4, { type: 'entry_committed' }),
      entry: entry('reply', 4, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Committed answer' }] } }),
    })
    expect(state.activityStatus).toBeUndefined()
    applyEvent(state, activity(2, 3))
    expect(state.activityStatus).toBeUndefined()
  })
})

describe('reconciling live previews with durable history', () => {
  it('does not invent assistant turns for failed retries that produced no output', () => {
    const history = [
      entry('question', 1, { run_id: 'first', message: { role: 'user', content: [{ type: 'text', text: 'Run it' }] } }),
      entry('answer', 2, { run_id: 'first', message: { role: 'assistant', content: [{ type: 'text', text: 'Work completed' }] } }),
    ]
    const failures = Array.from({ length: 5 }, (_, i) => entry(`failure-${i}`, i + 3, { kind: 'run', run: { id: i === 0 ? 'first' : `retry-${i}`, status: 'failed', error: 'delivery failed' } }))
    const restored = snapshot(history, failures)
    restored.view = { ...view, run_id: undefined, status: 'needs_attention', error: 'delivery failed' }
    const groups = transcriptGroups(fromSnapshot(restored))
    expect(groups).toHaveLength(2)
    expect(groups[1]).toMatchObject({ role: 'assistant' })
    expect(groups[1]?.blocks).toEqual([{ kind: 'text', key: 'answer:0', text: 'Work completed' }])
  })

  it('shows retry progress, replaces it on the next attempt, and rejects stale view payloads', () => {
    const state = fromSnapshot(snapshot())
    const attempt = { attempt_id: 'attempt', run_id: 'run', turn_id: 'turn', purpose: 'generation', attempt: 1, max_attempts: 3, state: 'retrying', next_retry_at: '2026-10-22T00:00:10Z' }
    applyEvent(state, event(10, { type: 'retry', attempt }))
    expect(transcriptGroups(state).at(-1)).toMatchObject({ active: true, status: 'retryingModel', statusParams: { attempt: 2, max: 3, time: attempt.next_retry_at } })
    applyEvent(state, event(11, { type: 'attempt_start', attempt_id: 'next', attempt: { ...attempt, attempt_id: 'next', attempt: 2, state: 'running', next_retry_at: undefined } }))
    expect(transcriptGroups(state).at(-1)).toMatchObject({ status: 'modelAttempt', statusParams: { attempt: 2, max: 3 } })
    applyEvent(state, { ...event(9, { type: 'retry', attempt }), view: { ...view, event_sequence: 9, attempt } })
    expect(state.view?.attempt?.attempt_id).toBe('next')
    applyEvent(state, event(12, { attempt_id: 'next', model: { type: 'tool_call_delta', content_index: 0, text: '{' } }))
    expect(transcriptGroups(state).at(-1)?.status).toBe('working')
  })

  it('restores summary retry progress and ignores events preceding the snapshot boundary', () => {
    const restored = snapshot()
    restored.view = { ...view, run_id: undefined, status: 'compacting', event_sequence: 40, attempt: { attempt_id: 'summary', purpose: 'compaction', attempt: 2, max_attempts: 3, state: 'retrying', next_retry_at: '2026-10-22T00:00:10Z' } }
    const state = fromSnapshot(restored)
    applyEvent(state, { ...event(39, { type: 'attempt_start' }), view: { ...view, event_sequence: 39 } })
    expect(transcriptGroups(state).at(-1)).toMatchObject({ status: 'retryingCompaction', statusParams: { attempt: 3, max: 3 } })
    expect(state.view?.status).toBe('compacting')
    expect(state.sequence).toBe(40)
  })
  it('discards failed text and reasoning, tolerates buffered late deltas, and commits only the successful retry', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, event(1, { model: { type: 'text_delta', content_index: 0, text: 'FAILED GHOST' } }))
    applyEvent(state, event(2, { model: { type: 'reasoning_delta', content_index: 1, text: 'unfinished reasoning' } }))
    expect(Object.keys(state.previews)).toEqual(['attempt'])
    applyEvent(state, event(3, { type: 'attempt_failed' }))
    applyEvent(state, event(4, { model: { type: 'text_delta', content_index: 0, text: 'late' } }))
    expect(state.previews).toEqual({})
    applyEvent(state, event(5, { attempt_id: 'retry', model: { type: 'text_delta', content_index: 0, text: 'Actual answer' } }))
    const committed = entry('answer', 12, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Actual answer' }] } })
    applyEvent(state, { ...event(6, { type: 'message_end', attempt_id: 'retry' }), entry: committed })
    applyEvent(state, { ...event(6, { type: 'message_end', attempt_id: 'retry' }), entry: committed })
    expect(state.previews).toEqual({})
    expect(Object.values(state.entries).map(messageText)).toEqual(['Actual answer'])
  })

  it('applies a reconnect snapshot before queued events and never resurrects a completed attempt or run', () => {
    const response = entry('response', 10, { generation: { attempt_id: 'attempt', configuration_id: 'configuration', context_digest: 'digest', model: { id: 'model', context_window: 10000, max_output_tokens: 1000 } }, message: { role: 'assistant', content: [{ type: 'text', text: 'accepted' }] } })
    const runEnd = entry('end', 11, { kind: 'run', run: { id: 'run', status: 'failed' } })
    const state = fromSnapshot(snapshot([], [runEnd, response]))
    applyEvent(state, event(21, { model: { type: 'text_delta', content_index: 0, text: 'stale snapshot race' } }))
    applyEvent(state, event(22, { attempt_id: 'unseen-attempt', model: { type: 'text_delta', content_index: 0, text: 'stale run race' } }))
    expect(state.previews).toEqual({})
    expect(applyEvent(state, { ...event(1, {}), epoch: 'server-b' })).toBe(false)
    expect(state.sequence).toBe(22)
  })

  it('keeps native tool-argument preparation distinct from actual execution', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, event(1, { model: { type: 'tool_call_delta', content_index: 0, text: '{"cmd":"write file"}' } }))
    expect(state.tools).toEqual({})
    applyEvent(state, event(2, { type: 'tool_execution_start', execution_id: 'exec' }))
    applyEvent(state, event(3, { type: 'tool_execution_update', execution_id: 'exec', progress: { text: 'real output\n' } }))
    expect(state.tools.exec).toEqual({ name: '', text: 'real output\n', outputEnd: 12, started: true, ended: false })
    applyEvent(state, event(4, { type: 'tool_execution_end', execution_id: 'exec' }))
    expect(state.tools.exec?.ended).toBe(true)
  })
})

describe('transcript facts', () => {
  it('shows delegated task instructions in the child transcript while keeping passive identity and reports hidden', () => {
    const task = entry('task', 1, { message: { role: 'user', context_kind: 'astral.subagent_instruction', content: [{ type: 'text', text: 'Check recovery without modifying files.' }] } })
    expect(visibleEntry(task)).toBe(true)
    const state = emptyState()
    addEntry(state, task)
    for (const [index, kind] of ['astral.identity', 'astral.subagent'].entries()) addEntry(state, entry(kind, index + 2, { kind: 'context', message: { role: 'user', context_kind: kind, content: [{ type: 'text', text: 'Internal context' }] } }))
    expect(transcriptGroups(state)).toMatchObject([{ role: 'user', entries: [task] }])
  })
  it('shows scheduled prompts as right-side inputs with explicit task provenance and their original text', () => {
    const scheduled = entry('schedule-input', 1, { message: { role: 'user', metadata: { source: 'schedule', display_text: 'Inspect <project>', schedule: { id: 'task', title: 'Daily check', scheduled_at: '2026-10-20T00:00:00Z' } }, content: [{ type: 'text', text: '<message source="schedule">Inspect &lt;project&gt;</message>' }] } })
    expect(visibleEntry(scheduled)).toBe(true)
    expect(messageText(scheduled)).toBe('Inspect <project>')
    expect(scheduledMessage(scheduled)).toEqual({ title: 'Daily check', deliveredAt: scheduled.time })
    const state = emptyState()
    addEntry(state, scheduled)
    expect(transcriptGroups(state)[0]).toMatchObject({ role: 'user', entries: [scheduled] })
    expect(scheduledMessage(entry('manual', 2, { message: { role: 'user', metadata: { source: 'web', display_text: 'Scheduled task' }, content: [] } }))).toBeUndefined()
  })
  it('shows the current result after an interrupted tool call is completed', () => {
    const invocation = { session_id: 'session', execution_id: 'send', run_id: 'run', turn_id: 'turn', assistant_id: 'assistant', call: { id: 'call', name: 'send_message', arguments: { text: 'hello' } } }
    const state = fromSnapshot(snapshot([], [
      entry('result', 1, { kind: 'tool_result', tool: { invocation, needs_resolution: true, result: { outcome: 'unknown', is_error: true } } }),
      entry('run-end', 2, { kind: 'run', run: { id: 'run', status: 'failed' } }),
      entry('completed', 3, { kind: 'tool_resolution', tool: { invocation, result: { outcome: 'failed', is_error: true, content: [{ type: 'text', text: 'Request interrupted' }] } } }),
    ]))
    state.view = { ...view, run_id: 'next-run', last_run: { id: 'next-run', status: 'started' } }
    const group = transcriptGroups(state)[0]
    expect(group?.status).toBeUndefined()
    expect(group?.blocks[0]).toMatchObject({ kind: 'process', items: [{ kind: 'tool', entry: { id: 'completed' } }] })
  })

  it('groups a response with its process while preserving input order and silent turns', () => {
    const state = emptyState()
    addEntry(state, entry('question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Inspect the file' }] } }))
    addEntry(state, entry('commentary', 3, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Checking it now.' }] } }))
    addEntry(state, entry('answer', 6, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'The file is valid.' }] } }))
    addEntry(state, entry('follow-up', 8, { message: { role: 'user', content: [{ type: 'text', text: 'Observe quietly.' }] } }))
    addEntry(state, entry('silent', 12, { kind: 'run', run: { id: 'silent-run', status: 'completed' } }))
    const groups = transcriptGroups(state)
    expect(groups.map(group => [group.role, group.runID, group.entries.map(entry => entry.id)])).toEqual([
      ['user', undefined, ['question']], ['assistant', 'run', ['commentary', 'answer']],
      ['user', undefined, ['follow-up']],
    ])
    state.view = { ...view, run_id: 'live-run' }
    expect(transcriptGroups(state).at(-1)).toMatchObject({ role: 'assistant', runID: 'live-run', entries: [] })
  })

  it('places silent completion before later user input without an empty assistant message', () => {
    const state = emptyState()
    addEntry(state, entry('first', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Observe quietly' }] } }))
    addEntry(state, entry('silent', 4, { kind: 'run', run: { id: 'silent-run', status: 'completed' } }))
    addEntry(state, entry('second', 5, { message: { role: 'user', content: [{ type: 'text', text: 'Now respond' }] } }))
    addEntry(state, entry('answer', 8, { run_id: 'second-run', message: { role: 'assistant', content: [{ type: 'text', text: 'Response' }] } }))
    const rows = transcriptRows(state).map(row => row.kind === 'message' ? row.entry.id : row.runID)
    expect(rows).toEqual(['first', 'silent-run', 'second', 'second-run', 'answer'])
  })

  it('shows user presentation metadata and frozen image entries, but hides trigger XML and failed answers', () => {
    const user = entry('user', 1, { message: { role: 'user', metadata: { display_text: 'Hello <team>' }, content: [{ type: 'text', text: '<prompt>internal envelope</prompt>' }] } })
    expect(messageText(user)).toBe('Hello <team>')
    expect(visibleEntry(entry('image', 2, { message: { role: 'user', content: [{ type: 'image', media_type: 'image/png' }] } }))).toBe(true)
    const fileOnly = entry('file-only', 2, { message: { role: 'user', metadata: { display_text: '', files: [{ id: 'document' }] }, content: [] } })
    expect(visibleEntry(fileOnly)).toBe(true)
    expect(visibleEntry({ ...fileOnly, kind: 'context' })).toBe(false)
    expect(visibleEntry(entry('trigger', 3, { message: { role: 'user', metadata: { source: 'im.trigger' }, content: [{ type: 'text', text: '<trigger/>' }] } }))).toBe(false)
    expect(visibleEntry(entry('failure', 4, { message: { role: 'assistant', finish_reason: 'error', content: [{ type: 'text', text: 'Do not show' }] } }))).toBe(false)
  })

  it.each(['user', 'assistant'])('keeps passive context out of the transcript even with role %s and displayable content', role => {
    const context = [
      entry('environment', 1, { kind: 'context', message: { role, context_kind: 'astral.environment', content: [{ type: 'text', text: 'Current Astral environment snapshot: {}' }] } }),
      entry('observation', 2, { kind: 'context', message: { role, context_kind: 'im.observation', metadata: { source: 'im', display_text: 'A quiet group message' }, content: [{ type: 'text', text: '<message>internal envelope</message>' }, { type: 'image', media_type: 'image/png' }] } }),
      entry('untagged', 3, { kind: 'context', message: { role, content: [{ type: 'text', text: 'Other passive context' }] } }),
      entry('tagged-message', 4, { message: { role, context_kind: 'summary', content: [{ type: 'text', text: 'Model-only summary' }] } }),
    ]
    const restored = snapshot(context, context)
    restored.view = { ...view, status: 'idle', can_continue: false, run_id: undefined }
    const state = fromSnapshot(restored)
    expect(transcriptGroups(state)).toEqual([])
    expect(transcriptRows(state)).toEqual([])
    // Filtering is a presentation rule; history remains available unchanged.
    expect(Object.values(state.entries)).toEqual(context)
    expect(Object.values(state.trace)).toEqual(context)
  })

  it('shows the original IM input once across delivery, reconnect, and older pages', () => {
    const original = entry('im-input', 8, { kind: 'context', message: {
      role: 'user', context_kind: 'im.observation',
      metadata: { source: 'im', im_trigger: true, display_text: 'Read <this> & reply' },
      content: [{ type: 'text', text: '<message>model envelope</message>' }],
    } })
    const wake = entry('driver', 9, { message: { role: 'user', metadata: { source: 'im.trigger' }, content: [{ type: 'text', text: 'Internal activation' }] } })
    const state = fromSnapshot(snapshot([], [wake]))
    applyEvent(state, { ...event(1, { type: 'context_applied' }), entry: original })
    const restored = reconcileSnapshot(state, snapshot([original, wake], [original]))
    const older = entry('old-image', 3, { kind: 'context', message: {
      role: 'user', context_kind: 'im.observation', metadata: { source: 'im', im_trigger: true },
      content: [{ type: 'text', text: '<message>internal image description</message>' }, { type: 'image', media_type: 'image/png' }],
    } })
    addEntry(restored, older, true)
    expect(transcriptGroups(restored).filter(group => group.role === 'user').map(group => group.entries)).toEqual([[older], [original]])
    expect(messageText(original)).toBe('Read <this> & reply')
    expect(messageText(older)).toBe('')
    for (const source of ['im.wakeup', 'im.reply_reminder']) {
      expect(visibleEntry(entry(source, 10, { message: { role: 'user', metadata: { source }, content: [{ type: 'text', text: 'Internal driver' }] } }))).toBe(false)
    }
  })

  it('filters live and paginated context without splitting replies or matching user text', () => {
    const question = entry('question', 3, { message: { role: 'user', content: [{ type: 'text', text: 'Current Astral environment snapshot: explain this label' }] } })
    const commentary = entry('commentary', 4, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Checking now.' }] } })
    const state = fromSnapshot(snapshot([question, commentary]))
    applyEvent(state, { ...event(1, { type: 'context_applied' }), entry: entry('live-context', 5, { kind: 'context', message: { role: 'user', context_kind: 'im.observation', metadata: { display_text: 'Quiet observation' }, content: [{ type: 'image', media_type: 'image/png' }] } }) })
    applyEvent(state, { ...event(2, { type: 'message_end' }), entry: entry('answer', 6, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Done.' }] } }) })
    addEntry(state, entry('older-context', 1, { kind: 'context', message: { role: 'user', context_kind: 'astral.environment', content: [{ type: 'text', text: 'Old snapshot' }] } }), true)
    addEntry(state, entry('trigger', 2, { message: { role: 'user', metadata: { source: 'im.trigger', display_text: 'Internal activation' }, content: [{ type: 'text', text: '<im_trigger/>' }] } }), true)
    expect(transcriptGroups(state).map(group => group.entries.map(entry => entry.id))).toEqual([['question'], ['commentary', 'answer']])
    expect(transcriptRows(state).filter(row => row.kind === 'message').map(row => row.entry.id)).toEqual(['question', 'commentary', 'answer'])
    expect(messageText(question)).toBe('Current Astral environment snapshot: explain this label')
  })
})

describe('ordered transcript process', () => {
  function toolEntry(id: string, sequence: number, assistantID: string, executionID: string, kind = 'tool_result'): Entry {
    return entry(id, sequence, { kind, run_id: 'run', tool: { invocation: { session_id: 'session', run_id: 'run', turn_id: 'turn', assistant_id: assistantID, execution_id: executionID, call: { id: 'reused-call-id', name: 'exec_command', arguments: { cmd: 'pwd' } } }, ...(kind === 'tool_result' ? { result: { outcome: 'succeeded', content: [{ type: 'text', text: 'output' }] } } : {}) } })
  }

  it('keeps the current aggregate mounted through streaming, commits and the next text boundary', () => {
    const state = fromSnapshot(snapshot())
    const initial = transcriptGroups(state)[0]!
    const initialKey = initial.blocks[0]!.key
    applyEvent(state, event(1, { model: { type: 'reasoning_delta', content_index: 0, text: 'Inspecting the workspace' } }))
    expect(transcriptGroups(state)[0]).toMatchObject({ key: initial.key, blocks: [{ key: initialKey, active: true }] })
    applyEvent(state, {
      ...event(2, { type: 'message_end' }),
      entry: entry('thought', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Inspecting the workspace' }] } }),
    })
    expect(transcriptGroups(state)[0]!.blocks[0]).toMatchObject({ key: initialKey, active: true })
    applyEvent(state, event(3, { attempt_id: 'next', model: { type: 'text_delta', content_index: 0, text: 'I found the project.' } }))
    const split = transcriptGroups(state)[0]!.blocks
    expect(split.map(block => block.kind)).toEqual(['process', 'text', 'process'])
    expect(split[0]).not.toHaveProperty('active')
    expect(split[2]).toMatchObject({ active: true, items: [] })
    applyEvent(state, {
      ...event(4, { type: 'message_end', attempt_id: 'next' }),
      entry: entry('commentary', 4, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'I found the project.' }] } }),
    })
    expect(transcriptGroups(state)[0]!.blocks[2]!.key).toBe(split[2]!.key)
  })

  it('keeps earlier shell items live without adding later items across a model reply boundary', () => {
    const state = fromSnapshot(snapshot())
    addEntry(state, toolEntry('old-start', 1, 'first', 'old-shell', 'tool_started'))
    addEntry(state, entry('commentary', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'The command is still running; checking another file.' }] } }))
    addEntry(state, toolEntry('new-start', 3, 'second', 'new-shell', 'tool_started'))
    const before = transcriptGroups(state)[0]!.blocks
    expect(before.map(block => block.kind === 'process' ? block.items.map(item => item.key) : block.kind === 'text' ? block.text : block.activity.id)).toEqual([
      ['old-shell'], 'The command is still running; checking another file.', ['new-shell'],
    ])
    applyEvent(state, event(4, { type: 'tool_execution_update', execution_id: 'old-shell', progress: { text: 'Command is making progress\n' } }))
    expect(state.tools['old-shell']).toMatchObject({ text: 'Command is making progress\n', started: true, ended: false })
    addEntry(state, toolEntry('old-result', 5, 'first', 'old-shell'))
    const after = transcriptGroups(state)[0]!.blocks
    expect(after.map(block => block.key)).toEqual(before.map(block => block.key))
    expect(after[0]).toMatchObject({ items: [{ key: 'old-shell', entry: { id: 'old-result', tool: { result: { outcome: 'succeeded' } } } }] })
    expect(after[2]).toMatchObject({ active: true, items: [{ key: 'new-shell' }] })
    expect(state.tools['old-shell']).toMatchObject({ text: 'Command is making progress\n', ended: true })
    expect(state.tools['new-shell']).toMatchObject({ started: true, ended: false })
  })

  it('keeps reasoning, commentary, tools and final text in their original order, with one item per execution', () => {
    const state = emptyState()
    addEntry(state, entry('first', 2, { run_id: 'run', message: { role: 'assistant', content: [
      { type: 'reasoning', text: 'First thought' }, { type: 'text', text: 'Checking now.' },
      { type: 'tool_call', tool_call: { id: 'reused-call-id', name: 'exec_command', arguments: {} } },
    ] } }))
    addEntry(state, toolEntry('start', 3, 'first', 'exec-1', 'tool_started'))
    addEntry(state, toolEntry('result', 4, 'first', 'exec-1'))
    addEntry(state, entry('second', 5, { run_id: 'run', message: { role: 'assistant', content: [
      { type: 'reasoning', text: 'Next thought' },
      { type: 'tool_call', tool_call: { id: 'reused-call-id', name: 'exec_command', arguments: {} } },
      { type: 'text', text: 'Done.' },
    ] } }))
    addEntry(state, toolEntry('result-2', 6, 'second', 'exec-2'))
    const blocks = transcriptGroups(state)[0]!.blocks
    expect(blocks.map(block => block.kind === 'text' ? block.text : block.kind === 'process' ? block.items.map(item => item.kind === 'reasoning' ? item.text : item.entry.id) : block.activity.id)).toEqual([
      ['First thought'], 'Checking now.', ['result', 'Next thought', 'result-2'], 'Done.',
    ])
  })

  it('retains the prior durable turns when the current tool completes', () => {
    const state = emptyState()
    addEntry(state, entry('first-question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'First question' }] } }))
    addEntry(state, entry('first-answer', 2, { run_id: 'prior', message: { role: 'assistant', content: [{ type: 'text', text: 'First answer' }] } }))
    addEntry(state, entry('next-question', 3, { message: { role: 'user', content: [{ type: 'text', text: 'Next question' }] } }))
    addEntry(state, entry('next-answer', 4, { run_id: 'run', message: { role: 'assistant', content: [
      { type: 'tool_call', tool_call: { id: 'reused-call-id', name: 'exec_command', arguments: {} } },
    ] } }))
    addEntry(state, toolEntry('start', 5, 'next-answer', 'exec', 'tool_started'))
    const before = durableTranscriptGroups(state)
    addEntry(state, toolEntry('result', 6, 'next-answer', 'exec'))
    const after = durableTranscriptGroups(state)
    expect(after[0]).toBe(before[0])
    expect(after[1]).toBe(before[1])
    expect(after.at(-1)?.blocks[0]).toMatchObject({ items: [{ entry: { id: 'result' } }] })
  })

  it('updates a tool in an earlier turn when its result arrives after the next user message', () => {
    const state = emptyState()
    addEntry(state, entry('first-question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'First question' }] } }))
    addEntry(state, entry('first-answer', 2, { run_id: 'run', message: { role: 'assistant', content: [
      { type: 'tool_call', tool_call: { id: 'reused-call-id', name: 'exec_command', arguments: {} } },
    ] } }))
    addEntry(state, toolEntry('start', 3, 'first-answer', 'exec', 'tool_started'))
    addEntry(state, entry('next-question', 4, { message: { role: 'user', content: [{ type: 'text', text: 'Next question' }] } }))
    durableTranscriptGroups(state)
    addEntry(state, toolEntry('result', 5, 'first-answer', 'exec'))
    const after = durableTranscriptGroups(state)
    expect(after).toHaveLength(3)
    expect(after[1]?.blocks[0]).toMatchObject({ items: [{ entry: { id: 'result' } }] })
  })

  it('discards failed attempts and hides opaque reasoning while preserving streaming content order', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, event(1, { attempt_id: 'failed-attempt', model: { type: 'reasoning_delta', content_index: 0, text: 'FAILED REASONING' } }))
    applyEvent(state, event(2, { type: 'attempt_failed', attempt_id: 'failed-attempt' }))
    addEntry(state, entry('opaque', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning' }] } }))
    applyEvent(state, event(3, { model: { type: 'reasoning_delta', content_index: 0, text: 'First' } }))
    applyEvent(state, event(4, { model: { type: 'text_delta', content_index: 1, text: 'Visible text' } }))
    applyEvent(state, event(5, { model: { type: 'reasoning_delta', content_index: 2, text: 'Second' } }))
    const group = transcriptGroups(state)[0]!
    expect(group.blocks.map(block => block.kind)).toEqual(['process', 'text', 'process'])
    expect(JSON.stringify(group.blocks)).not.toContain('FAILED REASONING')
    expect(group).toMatchObject({ active: true, status: 'working' })
  })

  it('uses history tool results when lifecycle trace has been paginated away', () => {
    const historyTool = toolEntry('result-only', 7, 'earlier', 'exec')
    const state = fromSnapshot(snapshot([historyTool], []))
    const group = transcriptGroups(state)[0]!
    expect(group.blocks[0]).toMatchObject({ kind: 'process', items: [{ kind: 'tool', entry: { id: 'result-only' } }] })
  })
})


describe('stable incremental transcript presentation', () => {
  it('deduplicates immutable entries and preserves their identity through pages and snapshots', () => {
    const original = entry('accepted', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Answer' }] } })
    const state = fromSnapshot(snapshot([original]))
    const before = transcriptGroups(state)
    const revision = state.historyRevision
    addEntry(state, structuredClone(original), true)
    expect(state.historyRevision).toBe(revision)
    expect(state.entries.accepted).toBe(original)
    expect(state.trace.accepted).toBe(original)
    state.scrollPosition = { following: false, top: 120, anchor: { key: 'accepted:0', offset: -15 } }
    const restored = reconcileSnapshot(state, snapshot([structuredClone(original)]))
    expect(restored.historyRevision).toBe(revision)
    expect(restored.entries.accepted).toBe(original)
    expect(restored.scrollPosition).toBe(state.scrollPosition)
    expect(transcriptGroups(restored)[0]).toBe(before[0])
  })

  it('can promote an existing trace fact into history without replacing it or invalidating later duplicates', () => {
    const state = emptyState()
    const fact = entry('tool', 2, { kind: 'tool_result' })
    addEntry(state, fact)
    const revision = state.historyRevision
    addEntry(state, structuredClone(fact), true)
    expect(state.entries.tool).toBe(fact)
    expect(state.historyRevision).toBe(revision + 1)
    addEntry(state, structuredClone(fact), true)
    expect(state.historyRevision).toBe(revision + 1)
  })

  it('preserves displayed group and process identities when earlier input and text are prepended', () => {
    const state = fromSnapshot(snapshot([entry('thought', 5, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Current process' }] } })]))
    const before = transcriptGroups(state)[0]!
    const processKey = before.blocks[0]!.key
    addEntry(state, entry('question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Inspect it' }] } }), true)
    addEntry(state, entry('earlier-thought', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Earlier process' }] } }), true)
    addEntry(state, entry('commentary', 3, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Earlier commentary' }] } }), true)
    const after = transcriptGroups(state)[1]!
    expect(after.key).toBe(before.key)
    expect(after.blocks.map(block => block.kind)).toEqual(['process', 'text', 'process'])
    expect(after.blocks[2]!.key).toBe(processKey)
    expect(after.blocks[0]!.key).not.toBe(processKey)
  })

  it('preserves a live group when pagination reveals its preceding user and when it commits', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, event(1, { model: { type: 'reasoning_delta', content_index: 0, text: 'Checking' } }))
    const before = transcriptGroups(state)[0]!
    addEntry(state, entry('question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Inspect it' }] } }), true)
    expect(transcriptGroups(state)[1]!.key).toBe(before.key)
    addEntry(state, entry('thought', 3, { run_id: 'run', generation: { attempt_id: 'attempt', configuration_id: 'cfg', context_digest: 'digest', model: { id: 'model', context_window: 1000, max_output_tokens: 100 } }, message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Checking' }] } }))
    const after = transcriptGroups(state)[1]!
    expect(after.key).toBe(before.key)
    expect(after.blocks[0]!.key).toBe(before.blocks[0]!.key)
  })

  it('keeps separate same-run segments unique while preserving a previously rendered later segment', () => {
    const state = emptyState()
    addEntry(state, entry('later', 6, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Later thought' }] } }))
    const before = transcriptGroups(state)[0]!
    addEntry(state, entry('earlier', 2, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Earlier thought' }] } }), true)
    addEntry(state, entry('steering', 4, { message: { role: 'user', content: [{ type: 'text', text: 'A steering message' }] } }), true)
    const after = transcriptGroups(state)
    expect(new Set(after.map(group => group.key)).size).toBe(after.length)
    expect(after[2]!.key).toBe(before.key)
    expect(after[2]!.blocks[0]!.key).toBe(before.blocks[0]!.key)
  })

  it('reuses unchanged groups after an unrelated durable commit', () => {
    const state = emptyState()
    addEntry(state, entry('question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Hello' }] } }))
    addEntry(state, entry('answer', 2, { run_id: 'first', message: { role: 'assistant', content: [{ type: 'text', text: 'Hello back' }] } }))
    const before = transcriptGroups(state)
    addEntry(state, entry('next-question', 4, { message: { role: 'user', content: [{ type: 'text', text: 'Continue' }] } }))
    const after = transcriptGroups(state)
    expect(after[0]).toBe(before[0])
    expect(after[1]).toBe(before[1])
  })

  it('keeps streamed text identity when the accepted entry arrives', () => {
    const state = fromSnapshot(snapshot())
    applyEvent(state, event(1, { model: { type: 'text_delta', content_index: 0, text: 'Answer' } }))
    const streamingKey = transcriptGroups(state)[0]!.blocks.find(block => block.kind === 'text')!.key
    addEntry(state, entry('accepted', 2, { run_id: 'run', generation: { attempt_id: 'attempt', configuration_id: 'cfg', context_digest: 'digest', model: { id: 'model', context_window: 1000, max_output_tokens: 100 } }, message: { role: 'assistant', content: [{ type: 'text', text: 'Answer' }] } }))
    expect(transcriptGroups(state)[0]!.blocks.find(block => block.kind === 'text')!.key).toBe(streamingKey)
  })

  it('updates the live tail without rebuilding or mutating historical groups', () => {
    const state = fromSnapshot(snapshot([entry('question', 1, { message: { role: 'user', content: [{ type: 'text', text: 'Hello' }] } })]))
    const durable = durableTranscriptGroups(state)
    const before = JSON.stringify(durable)
    const revision = state.historyRevision
    applyEvent(state, event(1, { model: { type: 'text_delta', content_index: 0, text: 'Hello back' } }))
    const groups = liveTranscriptGroups(state, durable)
    expect(groups[0]).toBe(durable[0])
    expect(JSON.stringify(durable)).toBe(before)
    expect(state.historyRevision).toBe(revision)
  })

  it('retains older pages across reconnects but only retains live previews for an active matching runtime', () => {
    const old = fromSnapshot(snapshot([entry('older', 1, { message: { role: 'user', content: [{ type: 'text', text: 'old' }] } })]))
    old.historyCursor = 'older-page'
    applyEvent(old, event(1, { model: { type: 'text_delta', content_index: 0, text: 'partial' } }))
    const next = snapshot([entry('older', 1, { message: { role: 'user', content: [{ type: 'text', text: 'old' }] } })])
    next.history.next_cursor = 'recent-page'
    const joined = reconcileSnapshot(old, next)
    expect(joined.historyCursor).toBe('older-page')
    expect(joined.previews.attempt).toBeDefined()
    next.epoch = 'server-b'
    expect(reconcileSnapshot(old, next).previews).toEqual({})
  })

  it('tracks compaction dividers and async process status across snapshots and events', () => {
    const snap = snapshot([
      entry('q1', 1, { message: { role: 'user', content: [{ type: 'text', text: 'First' }] } }),
      entry('cmp', 2, { kind: 'compaction', time: '2026-11-20T10:00:00Z', compaction: { summary: 'Earlier summary', input_tokens: 1000, model_id: 'm', through_id: 'q1' } }),
      entry('q2', 3, { message: { role: 'user', content: [{ type: 'text', text: 'Second' }] } }),
    ])
    snap.view = { ...snap.view, status: 'idle', run_id: undefined }
    snap.processes = [{ execution_id: 'exec-1', running: true, has_output: true }]
    const state = fromSnapshot(snap)
    expect(transcriptGroups(state).map(group => group.role)).toEqual(['user', 'compaction', 'user'])
    expect(state.processes['exec-1']?.running).toBe(true)

    applyEvent(state, { epoch: 'server-a', process: { execution_id: 'exec-1', running: false, exit_code: 0, has_output: true } })
    expect(state.processes['exec-1']?.running).toBe(false)
    expect(state.processes['exec-1']?.exit_code).toBe(0)
  })
})

describe('handoff checkpoints', () => {
  function handoff(id: string, sequence: number) {
    const call = { id: 'self', name: 'handoff', arguments: { summary: `Resume ${id}` } }
    const invocation = { session_id: 'session', run_id: 'run', turn_id: id, assistant_id: id, execution_id: `exec-${id}`, call }
    const assistant = entry(id, sequence, {
      run_id: 'run', message: { role: 'assistant', content: [{ type: 'reasoning', text: 'Keep the current plan' }, { type: 'tool_call', tool_call: call }] },
    })
    const receipt = entry(`receipt-${id}`, sequence + 1, {
      run_id: 'run', kind: 'tool_result', tool: { invocation, result: { outcome: 'succeeded' } },
    })
    const checkpoint = entry(`checkpoint-${id}`, sequence + 2, {
      run_id: 'run', kind: 'compaction', compaction: { handoff_id: id, summary: call.arguments.summary, input_tokens: 0, model_id: '', through_id: '' },
    })
    return { assistant, receipt, checkpoint }
  }

  it('replaces only the adopted execution, preserving reasoning, failures and the same live Run', () => {
    const rejected = handoff('invalid', 1)
    rejected.receipt.tool!.result = { outcome: 'not_executed', is_error: true, content: [{ type: 'text', text: 'Invalid arguments' }] }
    const { assistant, receipt, checkpoint } = handoff('adopted', 3)
    const state = fromSnapshot(snapshot([rejected.assistant, rejected.receipt, assistant, receipt]))
    // A prepared receipt alone cannot prove the new window was committed.
    expect(transcriptGroups(state)[0]?.blocks[0]).toMatchObject({ items: [{}, { entry: rejected.receipt }, {}, { entry: receipt }] })
    applyEvent(state, { ...event(6, { type: 'committed' }), entry: checkpoint })
    expect(transcriptGroups(state)).toMatchObject([
      { role: 'assistant', blocks: [{ items: [{ kind: 'reasoning' }, { kind: 'tool', entry: rejected.receipt }, { kind: 'reasoning' }] }] },
      { role: 'compaction', entries: [checkpoint] },
      { role: 'assistant', runID: 'run', active: true },
    ])
  })

  it('keeps one divider per handoff after pagination, repeated checkpoints and replay', () => {
    const first = handoff('first', 1)
    const second = handoff('second', 4)
    const state = fromSnapshot(snapshot([second.checkpoint], [second.receipt]))
    const [divider] = transcriptGroups(state)
    expect(divider?.role).toBe('compaction')
    for (const item of [second.receipt, second.assistant, first.checkpoint, first.receipt, first.assistant]) addEntry(state, item, true)
    const complete = transcriptGroups(state)
    expect(complete.map(group => group.role)).toEqual(['assistant', 'compaction', 'assistant', 'compaction', 'assistant'])
    expect(new Set(complete.map(group => group.key)).size).toBe(complete.length)
    expect(complete[3]?.key).toBe(divider?.key)
    expect(complete.flatMap(group => group.blocks.flatMap(block => block.kind === 'process' ? block.items.map(item => item.kind) : []))).toEqual(['reasoning', 'reasoning'])
    const replayed = reconcileSnapshot(state, snapshot([second.checkpoint, second.receipt, second.assistant]))
    expect(transcriptGroups(replayed).map(group => group.key)).toEqual(complete.map(group => group.key))
  })

  it('leaves the preceding reply as the fork target when its handoff is hidden', () => {
    const reply = entry('reply', 1, { run_id: 'run', message: { role: 'assistant', content: [{ type: 'text', text: 'Tests passed.' }] } })
    const { assistant, receipt, checkpoint } = handoff('first', 2)
    const state = fromSnapshot(snapshot([reply, assistant, receipt, checkpoint]))
    expect(transcriptGroups(state)[0]?.entries.at(-1)).toBe(reply)
  })
})
