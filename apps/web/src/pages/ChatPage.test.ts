/* eslint-disable vue/one-component-per-file -- Shared controls and Composer are isolated SSR stubs. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createRenderer, createSSRApp, defineComponent, getCurrentInstance, h, nextTick, reactive, ref, ssrContextKey, type Component, type PropType } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { hostKey, resolveHost } from '../host'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Agent, Profile, SessionView } from '../lib/types'
import ChatPage from './ChatPage.vue'

const fixture = vi.hoisted(() => ({ agents: [] as Agent[], availableModels: [] as Profile[], views: [] as SessionView[], current: undefined as SessionView | undefined, restore: undefined as undefined | (() => Promise<void>), presentation: vi.fn() }))
const compactSession = vi.hoisted(() => vi.fn(async () => ({ data: { ok: true } })))
vi.mock('../stores/chat-links', () => ({ useChatLinks: () => ({}) }))
vi.mock('@astral/sdk', async importOriginal => ({ ...await importOriginal<object>(), compactSession }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../stores/app', () => ({ useAppStore: () => reactive({ agents: fixture.agents, availableModels: fixture.availableModels, activeAgentID: 'bot', sessions: [], sidebar: false, presentation: fixture.presentation }) }))
vi.mock('../stores/surface', () => ({ useSurfaceStore: () => ({ close: vi.fn(), setSession: vi.fn() }) }))
vi.mock('../composables/useSession', () => ({ useSession: () => ({ state: ref({ view: fixture.current }), error: ref(''), connection: ref('connected'), loadingHistory: ref(false), older: vi.fn() }) }))
vi.mock('../components/Sidebar.vue', () => ({ default: { render: () => null } }))
vi.mock('../components/Transcript.vue', () => ({ default: { render: () => null } }))
vi.mock('../components/ChatLoading.vue', () => ({ default: { render: () => null } }))
vi.mock('../components/ContextSurface.vue', () => ({ default: { render: () => null } }))
vi.mock('./SchedulesPage.vue', () => ({ default: { render: () => null } }))
vi.mock('@astral/ui', async importOriginal => ({ ...await importOriginal<object>(), Button: defineComponent({ setup(_props, { attrs, slots }) {
  const state = (getCurrentInstance()!.parent! as unknown as { setupState: { restore?: () => Promise<void> } }).setupState
  if (state.restore) fixture.restore = state.restore
  return () => h('button', attrs, slots.default?.())
} }) }))
vi.mock('../components/Composer.vue', () => ({ default: defineComponent({ props: { view: { type: Object as PropType<SessionView>, required: true }, allowModelReselect: Boolean }, setup(props) {
  fixture.views.push(props.view as SessionView)
  return () => h('div', { 'data-composer-model': props.view.profile_id, 'data-allow-reselect': props.allowModelReselect })
} }) }))

beforeEach(() => {
  fixture.agents = [{ id: 'bot', revision: 1, created_at: '', updated_at: '', name: 'Bot', default_model_id: 'disabled', default_reasoning: { effort: 'high' }, allowed_computers: [], model_auto_restore: false, handoff_enabled: false, intelligent_ui_enabled: false, model_priority: [{ id: 'disabled', reasoning: { effort: 'high' } }, { id: 'available', reasoning: { effort: 'low' } }] }]
  fixture.availableModels = [{ id: 'available', available: true }] as Profile[]
  fixture.views = []
  fixture.current = undefined
  fixture.restore = undefined
  compactSession.mockClear()
  fixture.presentation.mockReset().mockResolvedValue(undefined)
  vi.stubGlobal('window', { addEventListener: vi.fn(), removeEventListener: vi.fn() })
})
let unmount: (() => void) | undefined
afterEach(() => { unmount?.(); unmount = undefined; vi.unstubAllGlobals() })
async function routerAt(path: string) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/', component: { render: () => null } }, { path: '/sessions/:id', component: { render: () => null } }] })
  await router.push(path)
  return router
}
async function render(path = '/') {
  return renderToString(createSSRApp(ChatPage).use(await routerAt(path)))
}

describe('starting conversations with an ordered model policy', () => {
  it('shows the live fallback model and allows reselecting it in the existing Session', async () => {
    fixture.current = { id: 'active', agent_id: 'bot', profile_id: 'available', reasoning: { effort: 'low' }, model_fallback_active: true } as SessionView
    const html = await render('/sessions/active')
    expect(html).toContain('data-composer-model="available"')
    expect(html).toContain('data-allow-reselect="true"')
  })
  it('opens an archived URL as readable history with export and an explicit restore action', async () => {
    fixture.current = { id: 'sealed', agent_id: 'bot', title: 'Old session', archived: true } as SessionView
    const html = await render('/sessions/sealed')
    expect(html).toContain('archiveReadOnly')
    expect(html).toContain('restoreSession')
    expect(html).toContain('/api/v1/sessions/sealed/rollout')
    expect(html).not.toContain('data-composer-model')
    expect(fixture.presentation).not.toHaveBeenCalled()
    expect(fixture.restore).toBeTypeOf('function')
    await fixture.restore!()
    expect(fixture.presentation).toHaveBeenCalledWith('sealed', { archived: false })
    expect(fixture.views).toEqual([])
  })
  it('keeps history and restore available without rollout export', async () => {
    fixture.current = { id: 'sealed', agent_id: 'bot', archived: true } as SessionView
    const app = createSSRApp(ChatPage).use(await routerAt('/sessions/sealed'))
    app.provide(hostKey, resolveHost({ features: { diagnostics: false } }))
    const html = await renderToString(app)
    expect(html).toContain('archiveReadOnly')
    expect(html).toContain('restoreSession')
    expect(html).not.toContain('/rollout')
  })
  it('keeps Composer available when the preferred resource is disabled but an alternative is usable', async () => {
    const html = await render()
    expect(html).toContain('data-composer-model="available"')
    expect(html).not.toContain('welcome-setup')
    expect(fixture.views[0]).toMatchObject({ agent_id: 'bot', model_available: true, profile_id: 'available', reasoning: { effort: 'low' }, selection: { id: 'available', reasoning: { effort: 'low' } } })
    expect(fixture.agents[0]!.default_model_id).toBe('disabled')
  })
  it('uses the legacy default model when no ordered policy was saved', async () => {
    fixture.agents[0]!.model_priority = undefined
    fixture.agents[0]!.default_model_id = 'available'
    await render()
    expect(fixture.views[0]).toMatchObject({ profile_id: 'available', reasoning: { effort: 'high' } })
  })
  it('keeps setup available if none of this Bot’s candidates can be used', async () => {
    fixture.availableModels = [{ id: 'unrelated', available: true }] as Profile[]
    const html = await render()
    expect(html).toContain('welcome-setup')
    expect(fixture.views).toEqual([])
  })
})

describe('manual context compaction', () => {
  it.each([false, true])('keeps the second session independent when the first request fails: %s', async fails => {
    // Run the actual route watchers and submission handler without a browser DOM.
    const router = await routerAt('/sessions/a')
    const renderer = createRenderer<object, object>({
      createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
      insert() {}, remove() {}, setText() {}, setElementText() {},
      parentNode: () => null, nextSibling: () => null, patchProp() {},
    })
    const component = { ...ChatPage, render: () => null } as unknown as Component
    const app = renderer.createApp(component).use(router)
    app.provide(ssrContextKey, {})
    app.mount({})
    unmount = () => app.unmount()
    const state = (app._instance as unknown as { setupState: {
      id: string; compact: boolean; compacting: boolean; instructions: string; error: string; doCompact: () => Promise<void>;
    } }).setupState

    let finishA!: () => void
    let finishB!: () => void
    const pendingA = new Promise<void>(resolve => { finishA = resolve })
    const pendingB = new Promise<void>(resolve => { finishB = resolve })
    compactSession.mockImplementationOnce(async () => {
      await pendingA
      if (fails) throw new Error('A failed')
      return { data: { ok: true } }
    }).mockImplementationOnce(async () => { await pendingB; return { data: { ok: true } } })

    state.compact = true
    state.instructions = 'Notes for A'
    const requestA = state.doCompact()
    expect(state.compacting).toBe(true)
    await state.doCompact()
    expect(compactSession).toHaveBeenCalledOnce()

    await router.push('/sessions/b')
    await nextTick()
    expect(state).toMatchObject({ id: 'b', compact: false, compacting: false, instructions: '', error: '' })
    state.compact = true
    state.instructions = 'Notes for B'
    const requestB = state.doCompact()
    expect(compactSession).toHaveBeenNthCalledWith(1, { path: { id: 'a' }, body: { instructions: 'Notes for A' } })
    expect(compactSession).toHaveBeenNthCalledWith(2, { path: { id: 'b' }, body: { instructions: 'Notes for B' } })

    finishA()
    await requestA
    expect(state).toMatchObject({ compact: true, compacting: true, instructions: 'Notes for B', error: '' })

    finishB()
    await requestB
    expect(state).toMatchObject({ compact: false, compacting: false, error: '' })
  })
})
