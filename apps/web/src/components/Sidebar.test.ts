/* eslint-disable vue/one-component-per-file -- Shared menu primitives are isolated SSR test stubs. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { computed, createSSRApp, defineComponent, getCurrentInstance, h, provide, reactive, toRef } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { createMemoryHistory, createRouter } from 'vue-router'
import Sidebar from './Sidebar.vue'
import SidebarGroupHeader from './SidebarGroupHeader.vue'
import { connectionKey, createConnection } from '../connection'
import type { Session } from '../lib/types'
import type { SessionGroup } from '../lib/sidebar-groups'
import { createSoftwareUpdates, softwareUpdatesKey } from '../composables/useSoftwareUpdates'
import type { SoftwareUpdateState } from '../lib/software-updates'

const fixture = vi.hoisted(() => ({
  app: undefined as unknown as { agents: Array<{ id: string; name: string }>; activeAgentID: string; sessionGroups: SessionGroup[]; chatTitles: Record<string, string>; sessions: Session[]; schedules: []; wakeEndpoints: []; statuses: Record<string, { status?: string }>; sidebar: boolean; data: { version: string } },
  choose: undefined as undefined | ((value: string) => void),
  selected: '',
  menu: undefined as undefined | { agentMenuOpen: boolean },
  manage: undefined as undefined | (() => void),
  dismiss: undefined as undefined | (() => void),
  dismissedVersion: '',
}))
vi.mock('@vueuse/core', async original => ({ ...await original<object>(), useLocalStorage: () => toRef(fixture, 'dismissedVersion') }))
vi.mock('../stores/app', () => ({ useAppStore: () => fixture.app }))
vi.mock('../composables/useSessionTitles', () => ({ useSessionTitles: () => ({ titles: {}, typing: {} }) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh' } }) }))
vi.mock('./SessionChatMenu.vue', () => ({ default: defineComponent(() => () => null) }))
vi.mock('@astral/ui', () => ({
  Collapse: defineComponent({ props: { open: Boolean }, setup(props, { slots }) { return () => props.open ? h('div', slots.default?.()) : null } }),
  MenuSub: defineComponent(() => () => null),
  MenuSeparator: 'hr',
  useDelayedPending: (pending: () => boolean) => computed(pending),
  Menu: defineComponent({ setup: (_props, { slots }) => {
    if (getCurrentInstance()!.attrs.class === 'sidebar-agent-menu') fixture.menu = (getCurrentInstance()!.parent! as unknown as { setupState: { agentMenuOpen: boolean } }).setupState
    return () => h('div', [slots.trigger?.(), slots.default?.()])
  } }),
  MenuRadioGroup: defineComponent({
    props: { modelValue: { type: String, default: '' } }, emits: ['update:modelValue'],
    setup(props, { emit, slots }) {
      fixture.choose = value => emit('update:modelValue', value)
      fixture.selected = props.modelValue
      return () => h('div', slots.default?.())
    },
  }),
  MenuRadioItem: defineComponent({ setup: (_props, { slots }) => () => h('div', slots.default?.()) }),
  MenuItem: defineComponent({ setup: (_props, { slots }) => () => {
    const children = slots.default?.()
    if (children?.[0]?.props?.class === 'menu-item' && children[0]?.props?.to?.query?.agent) fixture.manage = children[0].props.onClick
    return children
  } }),
  MenuItemIndicator: defineComponent({ setup: (_props, { slots }) => () => h('span', slots.default?.()) }),
  Modal: defineComponent({ setup: () => () => null }),
  Button: defineComponent({ setup(_props, { attrs, slots }) {
    if (attrs['aria-label'] === 'desktopUpdateDismiss') fixture.dismiss = attrs.onClick as () => void
    return () => h('button', slots.default?.())
  } }),
}))

beforeEach(() => {
  fixture.app = reactive({ agents: [{ id: 'bot-a', name: 'Personal' }, { id: 'bot-b', name: 'Team' }], activeAgentID: 'bot-a', sessionGroups: [], chatTitles: {}, sessions: [], schedules: [], wakeEndpoints: [], statuses: {}, sidebar: true, data: { version: 'test' } })
  fixture.choose = undefined
  fixture.menu = undefined; fixture.manage = undefined
  fixture.dismiss = undefined; fixture.dismissedVersion = ''
})

afterEach(() => vi.unstubAllGlobals())

describe('the sidebar Bot menu', () => {
  it('offers one group creation button in the Groups heading even before the first folder', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const html = await renderToString(createSSRApp(Sidebar).use(router))
    expect(html.match(/sidebar-add-group/g)).toHaveLength(1)
    expect(html.indexOf('sidebar-add-group')).toBeGreaterThan(html.indexOf('data-section-toggle="sidebarGroups"'))
    expect(html).not.toContain('sidebar-new-in')
    expect(html).not.toContain('noSessions')
  })
  it('marks an idle root as active while its subagent works without changing the root’s actual state or listing children', async () => {
    const root: Session = { id: 'root', agent_id: 'bot-a', title: 'Root work', source: 'web', archived: false, pinned: false, revision: 1, created_at: '', updated_at: '' }
    fixture.app.sessions = [root, { ...root, id: 'child', title: 'Child work', subagent_parent_id: root.id }]
    fixture.app.statuses = { root: { status: 'idle' }, child: { status: 'running' } }
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/sessions/root')
    const html = await renderToString(createSSRApp(Sidebar).use(router))
    expect(html).toContain('data-sidebar-section="recent"')
    expect(html).not.toContain('data-sidebar-section="now"')
    expect(html).not.toContain('sidebarActivity')
    expect(html).not.toContain('sidebarHistory')
    expect(html).toContain('Root work')
    expect(html).toContain('running-dot')
    expect(html).toContain('stopAndArchive')
    expect(html).not.toContain('Child work')
    expect(fixture.app.statuses.root?.status).toBe('idle')
  })
  it('shows activity only for reachable roots, counting another Bot’s working children once', async () => {
    const root: Session = { id: 'remote', agent_id: 'bot-b', title: 'Remote work', source: 'web', archived: false, pinned: false, revision: 1, created_at: '', updated_at: '' }
    const child = { ...root, id: 'child', title: 'Delegated work', subagent_parent_id: root.id }
    fixture.app.sessions = [root, child, { ...child, id: 'sibling' }, { ...child, id: 'orphan', subagent_parent_id: 'missing' }]
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const render = () => renderToString(createSSRApp(Sidebar).use(router))
    expect(await render()).not.toContain('sidebarActivity')

    fixture.app.statuses = { child: { status: 'running' }, sibling: { status: 'compacting' } }
    const active = await render()
    expect(active).toContain('aria-label="sidebarActivity 1"')
    expect(active).toContain('Remote work')
    expect(active).not.toContain('Delegated work')
    expect(fixture.app.activeAgentID).toBe('bot-a')

    fixture.app.statuses = { child: { status: 'idle' }, sibling: { status: 'idle' } }
    expect(await render()).not.toContain('sidebarActivity')
    fixture.app.statuses.orphan = { status: 'running' }
    expect(await render()).not.toContain('sidebarActivity')
  })
  it('counts only other Bots and recomputes the list when the current Bot changes', async () => {
    const local: Session = { id: 'mine', agent_id: 'bot-a', title: 'Local', source: 'web', archived: false, pinned: false, revision: 1, created_at: '', updated_at: '' }
    fixture.app.sessions = [local, { ...local, id: 'remote', agent_id: 'bot-b', title: 'Remote' }, { ...local, id: 'remote2', agent_id: 'bot-b', title: 'Second' }]
    fixture.app.statuses = { mine: { status: 'running' }, remote: { status: 'stopping' }, remote2: { status: 'compacting' } }
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const render = () => renderToString(createSSRApp(Sidebar).use(router))
    const first = await render()
    expect(first).toContain('aria-label="sidebarActivity 2"')
    expect(first).toContain('class="popover-label">Team')
    expect(first).not.toContain('class="popover-label">Personal')
    fixture.app.activeAgentID = 'bot-b'
    const second = await render()
    expect(second).toContain('aria-label="sidebarActivity 1"')
    expect(second).toContain('class="popover-label">Personal')
    expect(second).not.toContain('class="popover-label">Team')
    fixture.app.statuses.mine = { status: 'idle' }
    expect(await render()).not.toContain('sidebarActivity')
  })
  it('shows each chat row’s platform and prefers a distinct second platform for linked chats', async () => {
    const qq: Session = { id: 'qq', agent_id: 'bot-a', title: 'Community', source: 'im', channel_platform: 'qq', binding_id: 'qq-chat', archived: false, pinned: false, revision: 1, created_at: '', updated_at: '' }
    fixture.app.chatTitles = { a: '开发群', b: '反馈群', c: 'Community' }
    fixture.app.sessions = [
      qq, { ...qq, id: 'pinned', pinned: true, channel_platform: 'telegram', binding_id: 'tg-chat' },
      { ...qq, id: 'wx', channel_platform: 'weixin', binding_id: 'wx-chat' },
      { ...qq, id: 'linked', binding_id: 'first', chat_bindings: [
        { binding_id: 'first', conversation_id: 'a', platform: 'qq.napcat' },
        { binding_id: 'second', conversation_id: 'b', platform: 'qq.bot' },
        { binding_id: 'third', conversation_id: 'c', platform: 'telegram' },
      ] },
    ]
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const resourceURL = vi.fn((url: string) => url)
    const { connection, close } = createConnection({ resourceURL }, vi.fn())
    const html = await renderToString(createSSRApp(Sidebar).use(router).provide(connectionKey, connection))
    close()
    // QQ and Telegram supply the visible pair. Skip the hidden second QQ
    // binding and the icon-only Weixin row entirely.
    const avatars = resourceURL.mock.calls.map(([url]) => url).filter(url => url.endsWith('/avatar'))
    expect(avatars.sort()).toEqual(
      ['first', 'qq-chat', 'tg-chat', 'third'].map(id => '/api/v1/bindings/' + id + '/avatar'),
    )
    expect(html.match(/class="chat-photo"/g)).toHaveLength(4)
    expect(html).toContain('data-sidebar-section="platform_qq"')
    expect(html.match(/alt="QQ"/g)).toHaveLength(2)
    expect(html.match(/alt="Telegram"/g)).toHaveLength(2)
    expect(html).toMatch(/aria-label="sidebarLinks"[^>]*>3<\/span>/)
    expect(html).toContain('aria-description="QQ · 开发群\nQQ · 反馈群\nTelegram · Community"')
    expect(html).toContain('title="Community · Personal\nQQ · 开发群\nQQ · 反馈群\nTelegram · Community"')
    fixture.app.sessions = [{
      ...qq, chat_bindings: Array.from({ length: 9 }, (_, i) => ({
        binding_id: 'chat-' + i, conversation_id: String(i), platform: 'qq',
      })),
    }]
    vi.stubGlobal('CSS', { supports: () => true })
    vi.stubGlobal('HTMLElement', class { showPopover() {} })
    fixture.app.chatTitles = Object.fromEntries(Array.from({ length: 9 }, (_, i) => [String(i), 'Group ' + i]))
    const long = await renderToString(createSSRApp(Sidebar).use(router))
    expect(long.match(/alt="QQ"/g)).toHaveLength(2)
    expect(long).toContain('popover="auto"')
    expect(long).not.toContain('title="Community · Personal')
    expect(long).toContain('QQ · Group 5\n+3')
    expect(long).not.toContain('QQ · Group 6')
  })
  it('only repeats chat identities on collapsed platform or linked headers', async () => {
    const session: Session = {
      id: 'mixed', agent_id: 'bot-a', title: 'Chats', source: 'im', binding_id: 'b1',
      archived: false, pinned: false, revision: 1, created_at: '', updated_at: '',
      chat_bindings: [
        { binding_id: 'b1', conversation_id: 'a', platform: 'qq' },
        { binding_id: 'b2', conversation_id: 'b', platform: 'telegram' },
      ],
    }
    const render = (id: string, expanded: boolean) => renderToString(createSSRApp(SidebarGroupHeader, {
      section: { id, items: [{ id: session.id, key: session.id, session }] },
      expanded, active: false, first: true, last: true, searching: false,
    }))
    expect(await render('platform_qq', false)).toContain('alt="QQ"')
    expect(await render('platform_qq', true)).not.toContain('sidebar-chat-icon')
    const collapsed = await render('sidebarLinked', false)
    expect(collapsed).toMatch(/alt="QQ".*alt="Telegram"/)
    expect(collapsed).not.toContain('chat-photo')
    expect(await render('sidebarLinked', true)).not.toContain('sidebar-chat-icon')
    expect(await render('pinned', false)).not.toContain('sidebar-chat-icon')
  })
  it('renders actionable empty groups for this Bot and only the first page of long sections', async () => {
    const group = { id: 'custom', agent_id: 'bot-a', name: 'A newly created group', revision: 1 }
    fixture.app.sessionGroups = [group, { ...group, id: 'other', name: 'Other group', agent_id: 'bot-b' }]
    fixture.app.sessions = Array.from({ length: 80 }, (_, index) => ({
      id: String(index), agent_id: 'bot-a', title: 'Session ' + index, source: 'web', archived: false, pinned: false, revision: 1,
      created_at: '', updated_at: '', ...(index >= 20 ? { binding_id: 'b' + index, channel_platform: 'qq' } : {}),
    }))
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    const html = await renderToString(createSSRApp(Sidebar).use(router))
    expect(html).toContain('A newly created group')
    expect(html).toMatch(/data-sidebar-section="sidebarGroups".*data-sidebar-section="group:custom".*sidebar-folder-icon.*data-group-menu="group:custom".*sidebar-new-in/s)
    expect(html).toContain('sidebar-root-session')
    expect(html).not.toContain('Other group')
    expect(html.match(/data-sidebar-item=/g)).toHaveLength(50)
    expect(html).not.toContain('Session 19')
    expect(html).not.toContain('Session 79')
    expect(html.match(/class="sidebar-more"/g)).toHaveLength(2)
  })
  it('keeps Bot switching and opens the selected Bot settings from the bottom action', async () => {
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/sessions/from-another-bot')
    function render() { return renderToString(createSSRApp(Sidebar).use(router)) }
    function manageHref(html: string) {
      const link = [...html.matchAll(/<a\b[^>]*href="([^"]+)"[^>]*>(.*?)<\/a>/gs)].find(match => match[2]?.includes('manageBot'))
      expect(link).toBeDefined()
      return link![1]!
    }

    let html = await render()
    expect(fixture.selected).toBe('bot-a')
    expect(manageHref(html)).toBe('/settings/agents?agent=bot-a')
    expect(html.indexOf('sidebar-agent-separator')).toBeLessThan(html.indexOf('manageBot'))

    fixture.choose!('bot-b')
    await vi.waitFor(() => expect(router.currentRoute.value.path).toBe('/'))
    html = await render()
    expect(fixture.selected).toBe('bot-b')
    expect(manageHref(html)).toBe('/settings/agents?agent=bot-b')
    await router.push(manageHref(html))
    expect(router.currentRoute.value.path).toBe('/settings/agents')
    expect(router.currentRoute.value.query).toEqual({ agent: 'bot-b' })
    expect(fixture.app.activeAgentID).toBe('bot-b')
  })
  it('closes the Bot menu through its actual link callback and hides the mobile sidebar', async () => {
    vi.stubGlobal('window', { innerWidth: 390 })
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    await renderToString(createSSRApp(Sidebar).use(router))
    fixture.menu!.agentMenuOpen = true
    expect(fixture.manage).toBeTypeOf('function')
    fixture.manage!()
    expect(fixture.menu!.agentMenuOpen).toBe(false)
    expect(fixture.app.sidebar).toBe(false)
    expect(fixture.app.activeAgentID).toBe('bot-a')
  })

})

describe('sidebar software updates', () => {
  async function render(state: Omit<SoftwareUpdateState, 'currentVersion'>, waiting = false) {
    vi.stubGlobal('window', {})
    const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
    await router.push('/')
    return renderToString(createSSRApp({
      setup() {
        const updates = createSoftwareUpdates()
        updates.state.value = { ...state, currentVersion: '0.1.0' }
        updates.waiting.value = waiting
        provide(softwareUpdatesKey, updates)
        return () => h(Sidebar)
      },
    }).use(router))
  }

  it('keeps update and restart separate from the settings link and hides the installed version', async () => {
    const html = await render({ phase: 'available', version: '0.1.1' })
    expect(html).toMatch(/sidebar-footer.*sidebar-settings.*<\/a>.*<button[^>]*sidebar-update/s)
    expect(html).not.toContain('vtest')
    expect(html).toContain('aria-label="desktopUpdateUpdate"')
    expect(html).toContain('desktopUpdateHint')
  })

  it('dismisses just this version’s notice and keeps the action after reopening the sidebar', async () => {
    const available = { phase: 'available', version: '0.1.1' } as const
    await render(available)
    fixture.dismiss!()
    const again = await render(available)
    expect(again).not.toContain('desktopUpdateHint')
    expect(again).not.toContain('desktopUpdateDismiss')
    expect(again).toContain('aria-label="desktopUpdateUpdate"')
    expect(await render({ ...available, version: '0.1.2' })).toContain('desktopUpdateHint')
  })

  it('does not invite an update during a check, on manual installations or after a failed check', async () => {
    for (const phase of ['idle', 'checking', 'current', 'unavailable', 'error'] as const) {
      const html = await render({ phase, retry: 'check' })
      expect(html).toContain('sidebar-settings')
      expect(html).not.toContain('vtest')
      expect(html).not.toContain('sidebar-update')
    }
  })

  it('only shows a real download percentage and disables further updates through restart', async () => {
    const html = await render({ phase: 'downloading', percent: 63.7 })
    expect(html).toContain('role="progressbar"')
    expect(html).toContain('aria-valuenow="63"')
    expect(html).toContain('63%')
    expect(html).not.toContain('desktopUpdateUpdate')
    for (const status of [
      await render({ phase: 'downloading' }),
      await render({ phase: 'installing', percent: 100 }),
      await render({ phase: 'downloading', percent: 63 }, true),
    ]) {
      expect(status).toContain('indeterminate')
      expect(status).not.toContain('aria-valuenow')
    }
  })

  it('keeps update failures visible with a retry action', async () => {
    const html = await render({ phase: 'error', retry: 'update', error: 'Invalid signature' })
    expect(html).toContain('role="alert"')
    expect(html).toContain('Invalid signature')
    expect(html).toContain('aria-label="desktopUpdateRetryUpdate"')
  })
})
