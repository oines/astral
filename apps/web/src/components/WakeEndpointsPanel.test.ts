/* eslint-disable vue/one-component-per-file -- Shared controls are isolated SSR test stubs. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, defineComponent, getCurrentInstance, h, nextTick, reactive, ref, type Component, type Ref } from 'vue'
import { renderToString } from 'vue/server-renderer'
import WakeEndpointsPanel from './WakeEndpointsPanel.vue'
import { wakeBlocked, type WakeEndpoint, type WakePatch } from '../lib/wake-endpoints'
import { mountComponent } from '../test/mount-component'

interface Setup {
  editor?: WakeEndpoint
  draft: { title: string; prompt: string; notes: string; enabled: boolean }
  editorError: string
  begin: (endpoint: WakeEndpoint) => void
  save: () => Promise<void>
  close: () => void
  toggle: (endpoint: WakeEndpoint, enabled: boolean) => Promise<void>
  remove: (endpoint: WakeEndpoint) => Promise<void>
  copyExample: () => Promise<void>
}
interface App {
  activeAgentID: string; authorized: boolean; displayTimezone: string
  agents: Array<{ id: string }>; data: object
  sessions: Array<{ id: string; title: string; agent_id: string; subagent_parent_id?: string; archived?: boolean }>
  computers: Array<{ id: string; name: string }>
}
const fixture = vi.hoisted(() => ({
  setup: undefined as Setup | undefined,
  route: undefined as unknown as { path: string; query: Record<string, unknown> },
  replace: vi.fn(async (_location: { path: string; query: Record<string, unknown> }) => {}),
  app: undefined as unknown as App,
  feed: undefined as unknown as { items: Ref<WakeEndpoint[]>; ready: Ref<boolean>; error: Ref<string>; update: ReturnType<typeof vi.fn>; remove: ReturnType<typeof vi.fn>; refresh: ReturnType<typeof vi.fn> },
  copy: vi.fn(async (_text: string) => true),
}))
vi.mock('../stores/app', () => ({ useAppStore: () => fixture.app }))
vi.mock('vue-router', () => ({ useRoute: () => fixture.route, useRouter: () => ({ replace: fixture.replace }) }))
vi.mock('../composables/useWakeEndpoints', () => ({ useWakeEndpoints: () => fixture.feed }))
vi.mock('../composables/useClipboard', () => ({ useClipboard: () => ({ copy: fixture.copy, copied: false }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string, values: Record<string, unknown> = {}) => `${key}${Object.values(values).length ? ` ${Object.values(values).join(' ')}` : ''}`, locale: { value: 'en' } }) }))
vi.mock('@astral/ui', () => ({
  Button: defineComponent({ setup(_props, { slots, attrs }) {
    let parent = getCurrentInstance()!.parent
    while (!fixture.setup && parent) {
      const state = (parent as unknown as { setupState: Setup }).setupState
      if (typeof state.begin === 'function') fixture.setup = state
      parent = parent.parent
    }
    return () => h('button', attrs, slots.default?.())
  } }),
  SettingsSection: defineComponent({ props: { title: { type: String, default: '' } }, setup(props, { slots }) { return () => h('section', [h('h2', props.title), slots.default?.()]) } }),
  SettingsRow: defineComponent({ props: { label: { type: String, default: '' } }, setup(props, { slots }) { return () => h('div', [h('label', props.label), slots.default?.()]) } }),
  ConfirmPopover: defineComponent({ setup(_props, { slots }) { return () => h('div', slots.trigger?.()) } }),
  Switch: defineComponent({ setup() { return () => h('button') } }),
  useDelayedPending: () => false,
}))
const endpoint: WakeEndpoint = { id: 'wake-mc', agent_id: 'bot', computer_id: 'computer-mc', session_id: 'session', source_session_id: 'session', title: 'Minecraft events', prompt: 'Review the event', notes: '/opt/mc/listener.py, systemd: mc-events', enabled: true, trigger_url: 'http://127.0.0.1:57200/hooks/wake-mc', revision: 4, created_at: '2026-11-08T01:00:00Z', updated_at: '2026-11-08T01:00:00Z' }
async function render() {
  const app = createSSRApp(WakeEndpointsPanel)
  app.component('RouterLink', defineComponent({ setup(_props, { slots }) { return () => h('a', slots.default?.()) } }))
  return renderToString(app)
}
beforeEach(() => {
  fixture.setup = undefined
  fixture.app = reactive({ activeAgentID: 'bot', agents: [{ id: 'bot' }, { id: 'other-bot' }], data: {}, authorized: true, displayTimezone: 'UTC', sessions: [{ id: 'session', agent_id: 'bot', title: 'Minecraft conversation' }, { id: 'child', agent_id: 'bot', title: 'Subagent', subagent_parent_id: 'session' }], computers: [{ id: 'computer-mc', name: 'Minecraft host' }] })
  fixture.route = reactive({ path: '/schedules', query: {} })
  fixture.replace.mockImplementation(async location => { fixture.route.query = location.query })
  fixture.feed = { items: ref([endpoint]), ready: ref(true), error: ref(''), update: vi.fn(async (current: WakeEndpoint, patch: WakePatch) => ({ ...current, ...patch, revision: current.revision + 1 })), remove: vi.fn(async () => {}), refresh: vi.fn(async () => {}) }
  vi.clearAllMocks()
})
afterEach(() => vi.restoreAllMocks())

describe('Agent-created event endpoint management', () => {
  it('opens the linked endpoint in the right Bot once and preserves a draft across SSE refreshes', async () => {
    const linked = { ...endpoint, id: 'other-endpoint', agent_id: 'other-bot' }
    fixture.feed.items.value = [endpoint, linked]
    fixture.route.query = { agent: 'other-bot', endpoint: linked.id }
    await render()
    expect(fixture.app.activeAgentID).toBe('other-bot')
    expect(fixture.setup!.editor?.id).toBe(linked.id)
    fixture.setup!.draft.notes = 'Keep this draft'
    fixture.feed.items.value = [{ ...linked, revision: 5, notes: 'Changed elsewhere' }]; await nextTick()
    expect(fixture.setup!.draft.notes).toBe('Keep this draft')
    fixture.setup!.close(); await nextTick()
    fixture.feed.items.value = [{ ...linked, revision: 6 }]; await nextTick()
    expect(fixture.setup!.editor).toBeUndefined()
    expect(fixture.route.query).toEqual({ agent: 'other-bot' })
  })
  it('never substitutes another endpoint for an expired link', async () => {
    fixture.route.query = { agent: 'bot', endpoint: 'deleted-endpoint' }
    expect(await render()).toContain('automationNotFound')
    expect(fixture.setup!.editor).toBeUndefined()
  })
  it('clears an old endpoint link when opening another inline editor and permits re-entering the original link', async () => {
    fixture.route.query = { agent: 'bot', endpoint: endpoint.id }
    await render()
    fixture.setup!.begin({ ...endpoint, id: 'inline-endpoint' })
    await nextTick()
    expect(fixture.route.query).toEqual({ agent: 'bot' })
    fixture.setup!.close()
    fixture.setup = undefined
    fixture.route.query = { agent: 'bot', endpoint: endpoint.id }
    await render()
    expect(fixture.setup!.editor?.id).toBe(endpoint.id)
  })
  it('lists endpoints and temporary protection separately from manual pause without exposing create or credential controls', async () => {
    vi.spyOn(Date, 'now').mockReturnValue(Date.parse('2026-11-08T03:00:00Z'))
    fixture.feed.items.value = [{ ...endpoint, blocked_until: '2026-11-08T03:01:00Z', last_received_at: '2026-11-08T02:59:59Z' }, { ...endpoint, id: 'other', agent_id: 'other-bot', title: 'Another Bot' }]
    const html = await render()
    expect(html).toContain('Minecraft events')
    expect(html).toContain('Minecraft conversation')
    expect(html).toContain('wakeBlocked')
    expect(html).not.toContain('wakePaused')
    expect(html).not.toContain('Another Bot')
    expect(html).not.toMatch(/wakeCreate|wakeRotate|wakeCredential|wakeReveal/)
    expect(fixture.feed.update).not.toHaveBeenCalled()
  })

  it('reschedules an early expiration timeout even when the clock returns the same millisecond', async () => {
    vi.useFakeTimers()
    const start = Date.parse('2026-11-08T03:00:00Z')
    const clock = vi.spyOn(Date, 'now').mockReturnValue(start)
    const blocked = { ...endpoint, blocked_until: new Date(start + 1).toISOString() }
    fixture.feed.items.value = [blocked]
    const component = { ...WakeEndpointsPanel, render: () => null } as Component
    const mounted = mountComponent(component)
    try {
      const state = (mounted.instance.$ as unknown as { setupState: { now: number } }).setupState
      expect(wakeBlocked(blocked, state.now)).toBe(true)
      vi.advanceTimersByTime(1)
      await nextTick()
      expect(wakeBlocked(blocked, state.now)).toBe(true)
      expect(vi.getTimerCount()).toBe(1)

      clock.mockReturnValue(start + 1)
      vi.advanceTimersByTime(1)
      await nextTick()
      expect(wakeBlocked(blocked, state.now)).toBe(false)
      expect(vi.getTimerCount()).toBe(0)
    } finally {
      mounted.unmount()
      clock.mockRestore()
      vi.useRealTimers()
    }
  })

  it('edits only mutable fields and preserves independent maintenance notes', async () => {
    await render()
    fixture.setup!.begin(endpoint)
    Object.assign(fixture.setup!.draft, { title: 'MC console', prompt: 'Inspect errors', notes: '/srv/mc/events.js', enabled: false })
    await fixture.setup!.save()
    expect(fixture.feed.update).toHaveBeenCalledWith(endpoint, { title: 'MC console', prompt: 'Inspect errors', notes: '/srv/mc/events.js', enabled: false })
    expect(fixture.setup!.editor).toBeUndefined()
  })

  it('pauses without changing the fixed target or receiving Computer', async () => {
    await render()
    await fixture.setup!.toggle(endpoint, false)
    expect(fixture.feed.update).toHaveBeenCalledWith(endpoint, { enabled: false })
  })
  it('blocks re-enabling an archived target while permitting notes edits on a paused endpoint', async () => {
    fixture.app.sessions[0]!.archived = true
    const paused = { ...endpoint, enabled: false }
    fixture.feed.items.value = [paused]
    const html = await render()
    expect(html).toContain('automationArchivedTarget')
    await fixture.setup!.toggle(paused, true)
    expect(fixture.feed.update).not.toHaveBeenCalled()
    fixture.setup!.begin(paused)
    fixture.setup!.draft.notes = 'Updated maintenance path'
    await fixture.setup!.save()
    expect(fixture.feed.update).toHaveBeenCalledWith(paused, expect.objectContaining({ notes: 'Updated maintenance path', enabled: false }))
  })

  it('keeps a conflicting draft and refreshes the latest directory instead of overwriting', async () => {
    await render()
    fixture.setup!.begin(endpoint)
    fixture.setup!.draft.notes = 'Keep this draft'
    fixture.feed.update.mockRejectedValueOnce({ code: 'conflict', message: 'Changed elsewhere' })
    await fixture.setup!.save()
    expect(fixture.feed.update).toHaveBeenCalledOnce()
    expect(fixture.feed.refresh).toHaveBeenCalledOnce()
    expect(fixture.setup!.editor).toBeDefined()
    expect(fixture.setup!.draft.notes).toBe('Keep this draft')
    expect(fixture.setup!.editorError).toBe('wakeConflict')
  })

  it('does not save an old Bot’s editor after switching Bots', async () => {
    await render()
    fixture.setup!.begin(endpoint)
    fixture.app.activeAgentID = 'other-bot'
    await fixture.setup!.save()
    expect(fixture.feed.update).not.toHaveBeenCalled()
    expect(fixture.setup!.editor?.agent_id).toBe('bot')
  })

  it('copies a local anonymous request example with a fresh event ID and no authorization header', async () => {
    await render()
    fixture.setup!.begin(endpoint)
    await fixture.setup!.copyExample()
    const text = fixture.copy.mock.calls[0]![0]
    expect(text).toContain(endpoint.trigger_url)
    expect(text).toContain('event_id')
    expect(text).toContain('wakeExampleText')
    expect(text).not.toContain('Authorization')
    expect(text).not.toContain('ASTRAL_API_TOKEN')
  })

})
