import { describe, expect, it } from 'vitest'
import { dragDestinations, indexSessionAutomations, placement, reordered, sessionKey, sidebarGroups, visibleSidebarSessions } from './sidebar-groups'
import type { Session } from './types'
import type { Schedule } from './schedules'
import type { WakeEndpoint } from './wake-endpoints'

function session(id: string, extra: Partial<Session> = {}): Session {
  return { id, agent_id: 'bot', title: id, source: 'web', archived: false, pinned: false, revision: 1, created_at: '', updated_at: '', ...extra }
}
function task(sessionID: string, extra: Partial<Schedule> = {}): Schedule {
  return { id: 'task-' + sessionID, agent_id: 'bot', session_mode: 'existing', session_id: sessionID, title: sessionID, prompt: 'Prompt', enabled: true, timing: { kind: 'cron', cron: '0 9 * * *' }, next_run_at: '2026-11-01T09:00:00Z', revision: 1, created_at: '', updated_at: '', ...extra }
}
const group = { id: 'shared', name: 'Astral', agent_id: 'bot', revision: 1, instructions: 'Speak Chinese' }
const linked = [
  { conversation_id: 'a', platform: 'qq', binding_id: 'ba' },
  { conversation_id: 'b', platform: 'qq', binding_id: 'bb' },
]
function rows(...args: Parameters<typeof sidebarGroups>) {
  return sidebarGroups(...args).flatMap(section => section.folders ?? [section])
    .map(section => [section.id, section.items.map(row => row.id)])
}
describe('sidebar conversation groups', () => {
  it('keeps the create entry for a Bot with zero folders and filters folders independently during search', () => {
    expect(sidebarGroups([], { groups: [] })).toEqual([{ id: 'sidebarGroups', items: [], folders: [] }])
    const layout = { sections: ['recent', 'platform_qq'] }
    expect(sidebarGroups([session('r')], { groups: [], layout }).map(s => s.id)).toEqual(['sidebarGroups', 'recent'])
    expect(sidebarGroups([], { groups: [group], query: 'missing' })).toEqual([])
    const match = sidebarGroups([], { groups: [group], query: 'astral' })
    expect(match).toMatchObject([{ id: 'sidebarGroups', folders: [{ group, items: [] }] }])
  })
  it('uses the first remaining folder as the legacy section position and keeps folder sorting independent', () => {
    const groups = [group, { ...group, id: 'b' }]
    const sessions = [session('p', { pinned: true }), session('r'), session('qq', { binding_id: 'b', channel_platform: 'qq' })]
    const layout = { sections: ['group:deleted', 'recent', 'group:b', 'pinned', 'group:shared', 'platform_qq'] }
    const sections = sidebarGroups(sessions, { groups, layout })
    expect(sections.map(s => s.id)).toEqual(['recent', 'sidebarGroups', 'pinned', 'platform_qq'])
    expect(sections[1]?.folders?.map(s => s.id)).toEqual(['group:b', 'group:shared'])
    const moved = sidebarGroups(sessions, { groups, layout: { ...layout, folders: ['group:shared', 'group:b'] } })
    expect(moved[1]?.folders?.map(s => s.id)).toEqual(['group:shared', 'group:b'])
    expect(moved[1]?.items).toEqual([])
    expect(placement(sessions[0]!, moved[1]!)).toBeUndefined()
  })
  it('hides subagents, deleted and archived sessions even when pinned, while retaining ordinary forks', () => {
    const sessions = [
      session('root'),
      session('shared-child', { subagent_parent_id: 'root', parent_session_id: 'root' }),
      session('detached-child', { subagent_parent_id: 'root' }),
      session('nested-child', { subagent_parent_id: 'shared-child' }),
      session('archived', { archived: true, pinned: true }),
      session('fork', { parent_session_id: 'root' }),
    ]
    expect(visibleSidebarSessions(sessions).map(value => value.id)).toEqual(['root', 'fork'])
    expect(rows(sessions)).toEqual([['recent', ['root', 'fork']]])
  })
  it('keeps generated sessions in history until the owner contributes to them', () => {
    const daily = task('', { session_mode: 'new', session_id: undefined, last_session_id: 'latest' })
    const sessions = [session('latest', { source: 'schedule' }), session('old', { history_only: true, chat_thread_id: 'original' }), session('asked', { source: 'schedule', owner_activity_at: '2026-01-01' })]
    expect(rows(sessions, { tasks: [daily] })).toEqual([['recent', ['asked']]])
    expect(rows(sessions, { tasks: [daily], layout: { tasks: [daily.id] } })).toEqual([['pinned', ['task-']], ['recent', ['asked']]])
    expect(rows(sessions, { query: 'latest' })).toEqual([['sidebarHistory', ['latest']]])
  })
  it('keeps ordinary sessions in Recent until archived, including ones previously hidden by hand', () => {
    const ordinary = session('work', { history_only: true })
    expect(rows([ordinary])).toEqual([['recent', ['work']]])
    expect(rows([{ ...ordinary, archived: true }], { query: 'work' })).toEqual([])
    expect(rows([{ ...ordinary, chat_thread_id: 'thread' }], { query: 'work' })).toEqual([['sidebarHistory', ['work']]])
  })
  it('preserves the automation markers while keeping rows in their homes', () => {
    const endpoint = (id: string, target: string, enabled = true): WakeEndpoint => ({ id, agent_id: 'bot', session_id: target, source_session_id: target, computer_id: 'pc', title: id, enabled, revision: 1, created_at: '', updated_at: '' })
    const endpoints = [endpoint('event-live', 'live'), { ...endpoint('event-only', 'event'), blocked_until: '2099-01-01T00:00:00Z' }, endpoint('disabled', 'paused', false)]
    const index = indexSessionAutomations([task('live'), task('ended', { next_run_at: undefined })], endpoints)
    expect(index.get('live')).toMatchObject({ timed: [{ title: 'live' }], events: [{ title: 'event-live' }] })
    expect(index.has('event')).toBe(true)
    expect(index.has('ended')).toBe(false)
    expect(index.has('paused')).toBe(false)
    expect(rows([session('live'), session('event'), session('paused')])).toEqual([['recent', ['live', 'event', 'paused']]])
  })
  it('assigns exactly one home with manual pins and groups taking precedence over platform and linked chats', () => {
    const chats = { binding_id: 'ba', channel_platform: 'qq', chat_bindings: linked }
    const sessions = [session('pin', { ...chats, group_id: group.id, pinned: true }), session('custom', { ...chats, group_id: group.id }), session('multi', chats), session('ordinary')]
    expect(rows(sessions, { groups: [group] })).toEqual([['pinned', ['pin']], ['group:shared', ['custom']], ['recent', ['ordinary']], ['sidebarLinked', ['multi']]])
    expect(rows(sessions, { query: 'beta', groups: [group], chatTitles: { b: 'Beta users' } })).toEqual([['pinned', ['pin']], ['group:shared', ['custom']], ['sidebarLinked', ['multi']]])
  })
  it('groups only current bindings by platform, combining both QQ adapters and omitting empty automatic groups', () => {
    expect(rows([
      session('napcat', { binding_id: '1', channel_platform: 'qq.napcat' }),
      session('official', { binding_id: '2', channel_platform: 'qq.bot' }),
      session('telegram', { binding_id: '3', channel_platform: 'telegram' }),
      session('weixin', { binding_id: '4', channel_platform: 'weixin' }),
      session('feishu', { binding_id: '5', channel_platform: 'feishu' }),
      session('unbound', { source: 'im', channel_platform: 'telegram' }),
    ])).toEqual([['recent', ['unbound']], ['platform_telegram', ['telegram']], ['platform_qq', ['napcat', 'official']], ['platform_weixin', ['weixin']], ['platform_feishu', ['feishu']]])
    expect(rows([], { groups: [group] })).toEqual([['group:shared', []]])
    expect(rows([])).toEqual([])
  })
  it('orders recent by owner activity, ignoring maintenance and manual sorting', () => {
    expect(rows([session('old', { created_at: '2026-01-01', updated_at: '2026-12-31' }), session('new', { owner_activity_at: '2026-01-02' })], { layout: { orders: { recent: ['session:old'] } } })).toEqual([['recent', ['new', 'old']]])
  })
  it('preserves manual order across IM rotation and supports reordering in both directions', () => {
    const first = session('initial', { chat_thread_id: 't', binding_id: 'a', pinned: true })
    const next = { ...first, id: 'rotated', binding_id: 'b' }
    const layout = { sections: ['recent', 'pinned'], orders: { pinned: [sessionKey(first)] } }
    expect(rows([session('another', { pinned: true }), next, session('recent')], { layout })).toEqual([['recent', ['recent']], ['pinned', ['rotated', 'another']]])
    expect(reordered(['a', 'b', 'c'], 'a', 'b', true)).toEqual(['b', 'a', 'c'])
    expect(reordered(['a', 'b', 'c'], 'c', 'b')).toEqual(['a', 'c', 'b'])
  })
  it('keeps the original Web row key through first binding and activation of a replacement session', () => {
    const web = session('original')
    const bound = session('original', { binding_id: 'b', chat_thread_id: 'original' })
    const active = session('new', { binding_id: 'fresh', chat_thread_id: 'original' })
    const old = session('original', { chat_thread_id: 'original', history_only: true })
    expect(sessionKey(web)).toBe(sessionKey(bound))
    expect(sessionKey(bound)).toBe(sessionKey(active))
    expect(sessionKey(active)).not.toBe(sessionKey(old))
  })
  it('never edits IM bindings on drop, and preserves the current group on pin', () => {
    const s = session('a', { binding_id: 'ba', channel_platform: 'qq', group_id: group.id })
    expect(placement(s, { id: 'pinned', items: [] })).toEqual({ pinned: true })
    expect(placement(s, { id: 'recent', items: [] })).toBeUndefined()
    expect(placement(s, { id: 'sidebarLinked', items: [] })).toBeUndefined()
    expect(placement(s, { id: 'platform_telegram', items: [] })).toBeUndefined()
    expect(placement(s, { id: 'platform_qq', items: [] })).toEqual({ pinned: false, group_id: '' })
    expect(placement(s, { id: 'group:shared', items: [], group })).toEqual({ pinned: false, group_id: group.id })
  })
  it.each([
    ['recent', session('web')],
    ['recent', session('unbound', { source: 'im', channel_platform: 'qq' })],
    ['platform_qq', session('napcat', { binding_id: 'ba', channel_platform: 'qq.napcat' })],
    ['platform_qq', session('single', { binding_id: 'ba', chat_bindings: linked.slice(0, 1) })],
    ['sidebarLinked', session('multi', { binding_id: 'ba', channel_platform: 'qq', chat_bindings: linked })],
  ] as const)('offers only missing shortcuts and places the dropped session in %s', (home, item) => {
    const grouped = { ...item, group_id: group.id }
    const sections = sidebarGroups([grouped], { groups: [group] })
    const shortcuts = dragDestinations(grouped, sections)
    expect(shortcuts.map(section => section.id)).toEqual(['pinned', home])
    expect(sections.map(section => section.id)).toEqual(['sidebarGroups'])
    expect(sections[0]?.folders?.map(folder => folder.id)).toEqual(['group:shared'])
    for (const target of shortcuts) {
      const moved = { ...grouped, ...placement(grouped, target) }
      const destination = sidebarGroups([moved], { groups: [group] }).find(section => section.items.length)
      expect(destination?.id).toBe(target.id)
    }
    expect(dragDestinations(grouped, [shortcuts[0]!]).map(section => section.id)).toEqual([home])
    expect(dragDestinations(grouped, shortcuts)).toEqual([])
    for (const id of ['recent', 'platform_qq', 'sidebarLinked'].filter(id => id !== home)) {
      expect(placement(grouped, { id, items: [] })).toBeUndefined()
    }
  })
  it('does not route an unrecognized active IM binding into Recent', () => {
    const item = session('unknown', { binding_id: 'ba' })
    expect(placement(item, { id: 'recent', items: [] })).toBeUndefined()
    expect(dragDestinations(item, [])).toEqual([{ id: 'pinned', items: [] }])
  })
})
