import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp, defineComponent, h, ref } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { createMemoryHistory, createRouter } from 'vue-router'
import type { Session } from '../lib/types'
import type { ChatAction } from '../stores/chat-links'
import SessionChatMenu from './SessionChatMenu.vue'
import SessionChatPanel from './SessionChatPanel.vue'

const fixture = vi.hoisted(() => ({
  app: { activeAgentID: 'bot', sessions: [] as Session[], statuses: {} },
  accounts: [
    { id: 'account', agent_id: 'bot', name: 'QQ account', platform: 'qq', access_mode: 'specified' },
    { id: 'automatic', agent_id: 'bot', name: 'Telegram account', platform: 'telegram', access_mode: 'all' },
    { id: 'other', agent_id: 'other-bot', name: 'Other account', platform: 'qq', access_mode: 'all' },
  ],
  byID: new Map<string, { id: string; title: string; connection_id: string; kind: string }>(),
}))
vi.mock('../stores/app', () => ({ useAppStore: () => fixture.app }))
vi.mock('../stores/chat-links', () => ({ useChatLinks: () => fixture }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: ref('en') }) }))
vi.mock('@astral/ui', () => {
  const wrapper = defineComponent({ setup(_, { slots }) { return () => h('div', slots.default?.()) } })
  return {
    MenuItem: wrapper, MenuSub: wrapper, MenuSubContent: wrapper, MenuSubTrigger: wrapper, MenuPortal: wrapper,
    MenuSeparator: 'hr', Modal: wrapper, Button: wrapper, useDelayedPending: () => ref(false),
  }
})

function session(id: string, extra: Partial<Session> = {}): Session {
  return {
    id, title: id, source: 'im', agent_id: 'bot', created_at: '', updated_at: '', revision: 1,
    pinned: false, archived: false, binding_id: 'b-' + id, conversation_id: id, ...extra,
  }
}
function chat(id: string, connection = 'account') {
  fixture.byID.set(id, { id, title: 'Chat-' + id, connection_id: connection, kind: 'group' })
}
const current = session('current')
const menu = () => renderToString(createSSRApp(SessionChatMenu, { session: current }))
async function panel(kind: ChatAction['kind'] = 'add', details: Partial<ChatAction> = {}) {
  const router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
  await router.push('/')
  return renderToString(createSSRApp(SessionChatPanel, { action: { kind, sessionID: current.id, ...details } }).use(router))
}

beforeEach(() => {
  vi.stubGlobal('window', { matchMedia: () => ({ matches: false }) })
  fixture.byID.clear()
  fixture.app.sessions = [current]
  chat('current')
})
afterEach(() => vi.unstubAllGlobals())

describe('chat choices in the session menu and dialog', () => {
  it('offers only other connected chats for this Bot in both access modes, before limiting the menu', async () => {
    for (let i = 0; i < 20; i++) chat('discovered-' + i)
    chat('manual')
    chat('auto', 'automatic')
    chat('ignored-auto', 'automatic')
    chat('foreign', 'other')
    chat('archived')
    chat('invalid')
    fixture.app.sessions.push(
      session('manual', { chat_bindings: [
        { conversation_id: 'manual', binding_id: 'b-manual', platform: 'qq' },
        { conversation_id: 'auto', binding_id: 'b-auto', platform: 'telegram' },
        { conversation_id: 'invalid', binding_id: '', platform: 'qq' },
      ] }),
      session('foreign', { agent_id: 'other-bot' }),
      session('archived', { archived: true }),
    )
    for (const html of [await menu(), await panel()]) {
      expect(html).toContain('Chat-manual')
      expect(html).toContain('Chat-auto')
      expect(html).not.toMatch(/Chat-(current|discovered|ignored-auto|foreign|archived|invalid)|chatLinks.lookup|<form/)
    }
    const managed = await panel('manage')
    expect(managed).toContain('Chat-current')
    expect(managed).not.toContain('Chat-manual')
  })

  it('drops unlinked chats immediately even if their metadata is cached and rejects stale selections', async () => {
    chat('available')
    fixture.app.sessions.push(session('available'))
    expect(await menu()).toContain('Chat-available')
    expect(await panel()).toContain('Chat-available')
    fixture.app.sessions.pop()
    expect(await menu()).not.toContain('Chat-available')
    const empty = await panel()
    expect(empty).not.toContain('Chat-available')
    expect(empty).toContain('chatLinks.noAvailable')
    expect(empty).toContain('chatLinks.botSettings')
    for (const previousID of ['available', undefined]) {
      const confirm = await panel('link', { chatID: 'available', previousID })
      expect(confirm).toContain('chatLinks.stale')
      expect(confirm).not.toContain('chatLinks.share')
    }
  })
})
