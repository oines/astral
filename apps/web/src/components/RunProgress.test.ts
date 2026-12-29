import { afterEach, expect, it, vi } from 'vitest'
import { createRenderer, nextTick, reactive, ssrContextKey, type Component } from 'vue'
import { applyEvent, emptyState } from '../lib/session-state'
import RunProgress from './RunProgress.vue'

afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers() })

it('samples deltas, calibrates immediately, and keeps only the elapsed clock running while waiting', async () => {
  vi.stubGlobal('localStorage', { getItem: () => 'zh' })
  const i18n = (await import('../i18n')).createAstralI18n()
  vi.useFakeTimers()
  const visibility = Object.assign(new EventTarget(), { hidden: false })
  vi.stubGlobal('document', visibility)
  const state = reactive(emptyState())
  const progress = { started_at: new Date(Date.now() - 62_000).toISOString(), output_tokens: 16 }
  state.view = {
    id: 'session', agent_id: 'bot', revision: 1, title: '', source: 'web', created_at: '', updated_at: '',
    archived: false, pinned: false, profile_id: 'test', model_available: true, model_fallback_active: false,
    selection: { id: 'test' }, rollout_id: 'history', head_id: 'head', can_continue: false,
    pending: [], approvals: [], unresolved: [], status: 'running', run_id: 'run', event_sequence: 0,
    attempt: { run_id: 'run', attempt_id: 'a', state: 'running', purpose: 'generation', attempt: 1, max_attempts: 2 },
    run_progress: progress,
  }
  const renderer = createRenderer<object, object>({
    createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
    insert() {}, remove() {}, setText() {}, setElementText() {},
    parentNode: () => null, nextSibling: () => null, patchProp() {},
  })
  const component = { ...RunProgress, render: () => null } as unknown as Component
  const app = renderer.createApp(component, { state }).use(i18n)
  app.provide(ssrContextKey, {})
  app.mount({})
  try {
    const counters = (app._instance as unknown as { setupState: { seconds: number; tokens: number; estimated: boolean; elapsed: string; fullOutput: string } }).setupState
    expect(counters.seconds).toBe(62)
    expect(counters.tokens).toBe(16)
    expect(counters.elapsed).toBe('1 分 2 秒')
    applyEvent(state, { epoch: '', core: { session_id: 'session', sequence: 1, type: 'message_update', run_id: 'run', attempt_id: 'a', model: { type: 'tool_call_delta', content_index: 0, text: '123456789' } } })
    expect(counters.tokens).toBe(16)
    vi.advanceTimersByTime(250)
    expect(counters.tokens).toBe(19)
    expect(counters.estimated).toBe(true)
    expect(counters.fullOutput).toBe('本轮已输出约 19 个 Token')
    state.view = { ...state.view, attempt: undefined, run_progress: { ...progress, output_tokens: 18 } }
    await nextTick()
    expect(counters.tokens).toBe(18)
    expect(counters.estimated).toBe(false)
    expect(counters.fullOutput).toBe('本轮已输出 18 个 Token')
    vi.advanceTimersByTime(2000)
    expect(counters.seconds).toBe(64)
    expect(counters.tokens).toBe(18)
    visibility.hidden = true
    visibility.dispatchEvent(new Event('visibilitychange'))
    expect(vi.getTimerCount()).toBe(0)
    vi.advanceTimersByTime(5000)
    visibility.hidden = false
    visibility.dispatchEvent(new Event('visibilitychange'))
    expect(counters.seconds).toBe(69)
  } finally { app.unmount() }
  expect(vi.getTimerCount()).toBe(0)
})
