import { describe, expect, it, vi } from 'vitest'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { emptyState, type ProcessItem } from '../lib/session-state'
import ActivityLine from './ActivityLine.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../stores/app', () => ({ useAppStore: () => ({ computers: [] }) }))
vi.mock('@astral/ui', () => ({ Collapse: { render: () => null } }))
vi.mock('./Markdown.vue', () => ({ default: { render: () => null } }))
vi.mock('./ProcessStep.vue', () => ({ default: { render: () => null } }))
vi.mock('./ToolCall.vue', async () => {
  const { h } = await import('vue')
  return { default: { render: () => h('div', { class: 'direct-tool' }) } }
})

function render(active: boolean, items: ProcessItem[], runningTool = false) {
  const state = emptyState()
  state.activityStatus = { run_id: 'run', segment: 1, state: 'working', text: 'Checking files', source: 'native_reasoning', seq: 1, core_sequence: 1 }
  if (runningTool) state.tools['exec'] = { name: 'read_file', text: '', started: true, ended: false }
  return renderToString(createSSRApp(ActivityLine, { sessionID: 'session', active, items, state }))
}

describe('ActivityLine summaries', () => {
  it('shows the live summary and restores the process overview on an inactive line', async () => {
    const items: ProcessItem[] = [{ kind: 'reasoning', key: 'thought', text: 'Original thought' }]
    expect(await render(true, items)).toContain('>Checking files<')
    const completed = await render(false, items)
    expect(completed).toContain('>thinkingProcess<')
    expect(completed).not.toContain('Checking files')
  })

  it('preserves the expanded control for a single directly rendered tool', async () => {
    const tool: ProcessItem = { kind: 'tool', key: 'exec', entry: {
      id: 'tool', kind: 'tool_started', sequence: 1, session_id: 'session', time: '', version: 7,
      tool: { invocation: { assistant_id: 'assistant', execution_id: 'exec', run_id: 'run', session_id: 'session', turn_id: 'turn', call: { id: 'call', name: 'read_file', arguments: {} } } },
    } }
    const html = await render(true, [tool], true)
    expect(html).toContain('class="direct-tool"')
    expect(html).not.toContain('Checking files')
  })

  it('reports a foreground command wait in preference to a stale summary', async () => {
    const items: ProcessItem[] = [
      { kind: 'reasoning', key: 'why', text: 'Start tests' },
      { kind: 'tool', key: 'exec', entry: {
        id: 'cmd', kind: 'tool_started', sequence: 1, session_id: 'session', time: '', version: 7,
        tool: { invocation: { assistant_id: 'assistant', execution_id: 'exec', run_id: 'run', session_id: 'session', turn_id: 'turn', call: { id: 'call', name: 'exec_command', arguments: { cmd: 'go test' } } } },
      } },
    ]
    expect(await render(true, items, true)).toContain('>waitingCommand<')
    expect(await render(true, items)).toContain('>Checking files<')
  })
})

describe('current model request', () => {
  it('shows a real wait, streamed tool preparation and a neutral interrupted state', async () => {
    const state = emptyState()
    state.view = {
      id: 'session', agent_id: 'bot', revision: 1, title: '', source: 'web', created_at: '', updated_at: '',
      archived: false, pinned: false, model_available: true, model_fallback_active: false,
      selection: { id: 'test' }, rollout_id: 'history', head_id: 'head', can_continue: false,
      pending: [], approvals: [], unresolved: [], status: 'running', run_id: 'run', event_sequence: 1,
      attempt: { run_id: 'run', attempt_id: 'a', state: 'running', purpose: 'generation', attempt: 1, max_attempts: 5 },
    }
    const items: ProcessItem[] = [{ kind: 'reasoning', key: 'a:0', text: 'Partial reasoning', streaming: true }]
    const line = (status?: string) => renderToString(createSSRApp(ActivityLine, { state, active: true, items, sessionID: 'session', status }))
    state.activityStatus = { run_id: 'run', segment: 1, state: 'working', text: 'Old heading', source: 'native_reasoning', seq: 1, core_sequence: 1 }
    expect(await line()).toContain('>waitingModel<')
    state.activityStatus = undefined
    const preview = state.previews.a = { runID: 'run', parts: { 0: { type: 'reasoning_delta', text: 'Partial reasoning' } } }
    expect(await line()).toContain('>activityRule.thinking<')
    state.previews.a.interrupted = true
    expect(await line()).toContain('>working<')
    state.previews.a = { ...preview, interrupted: false, parts: { ...preview.parts, 1: { type: 'tool_call_delta', text: '', tool: { name: 'edit', filename: 'controller.go' } } } }
    const editing = await line()
    expect(editing).toContain('>toolActivity.prepareEdit<')
    expect(editing).toContain('>controller.go<')
    expect(editing).not.toContain('activityRule.thinking')
    expect(await line('Stopping')).toContain('>Stopping<')
  })
})
