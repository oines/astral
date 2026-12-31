import type { AstralInternalDomainSessionGroup, AstralInternalHttpapiSessionPresentation } from '@astral/sdk'
import type { Session } from './types'
import { hasScheduledSession, type Schedule } from './schedules'
import type { WakeEndpoint } from './wake-endpoints'

export interface SessionAutomation { id: string; title: string; kind: 'schedule' | 'event' }
export interface SessionAutomations { timed: SessionAutomation[]; events: SessionAutomation[] }
export function previewSessionAutomations(items: SessionAutomations, limit = 6) {
  const result: SessionAutomation[] = []
  for (let index = 0; result.length < limit && index < Math.max(items.timed.length, items.events.length); index++) {
    if (items.timed[index]) result.push(items.timed[index]!)
    if (items.events[index] && result.length < limit) result.push(items.events[index]!)
  }
  return result
}
export function indexSessionAutomations(schedules: Schedule[], endpoints: WakeEndpoint[]) {
  const index = new Map<string, SessionAutomations>()
  function add(sessionID: string, item: SessionAutomation) {
    let value = index.get(sessionID)
    if (!value) { value = { timed: [], events: [] }; index.set(sessionID, value) }
    value[item.kind === 'schedule' ? 'timed' : 'events'].push(item)
  }
  for (const schedule of schedules) if (hasScheduledSession(schedule)) add(schedule.session_id!, { id: schedule.id, title: schedule.title, kind: 'schedule' })
  for (const endpoint of endpoints) if (endpoint.enabled) add(endpoint.session_id, { id: endpoint.id, title: endpoint.title, kind: 'event' })
  return index
}

export const platformGroups = ['telegram', 'qq', 'weixin', 'feishu'] as const
export function platformGroup(platform?: string) {
  if (!platform) return undefined
  return platformGroups.find(value => platform === value || platform.startsWith(`${value}.`))
}
export function visibleSidebarSessions(sessions: Session[]) {
  return sessions.filter(session => !session.subagent_parent_id && !session.archived && !session.deletion)
}

export type SessionGroup = Pick<AstralInternalDomainSessionGroup, 'id' | 'agent_id' | 'name' | 'instructions' | 'revision'>

export interface SidebarLayout {
  sections?: string[]
  folders?: string[]
  collapsed?: string[]
  orders?: Record<string, string[]>
  tasks?: string[]
}

export interface SidebarSection {
  id: string
  group?: SessionGroup
  folders?: SidebarSection[]
  items: SidebarItem[]
}

export type SidebarItem =
  | { id: string; key: string; session: Session; task?: undefined }
  | { id: string; key: string; task: Schedule; session?: undefined }

export type SessionPatch = AstralInternalHttpapiSessionPresentation

export function groupKey(id: string) { return 'group:' + id }
export function taskKey(id: string) { return 'task:' + id }
export function sessionKey(session: Session) {
  // The first IM binding can reuse the Web session ID as its thread ID.
  // Its retired history and current thread can later coexist in one section.
  if (session.binding_id && session.chat_thread_id) return 'session:' + session.chat_thread_id
  return (session.chat_thread_id ? 'past:' : 'session:') + session.id
}

export function chatSection(session: Session) {
  if (!session.binding_id) return
  if ((session.chat_bindings?.length ?? 0) > 1) return 'sidebarLinked'
  const platform = platformGroup(session.channel_platform || session.chat_bindings?.[0]?.platform)
  return platform ? 'platform_' + platform : undefined
}

export function sessionMatches(session: Session, query: string, chats: Record<string, string>) {
  if (!query || session.title.toLocaleLowerCase().includes(query)) return true
  const matches = (id: string) => chats[id]?.toLocaleLowerCase().includes(query)
  return !!(session.conversation_id && matches(session.conversation_id) || session.chat_bindings?.some(chat => matches(chat.conversation_id)))
}

interface SidebarOptions {
  groups?: SessionGroup[]
  layout?: SidebarLayout
  tasks?: Schedule[]
  chatTitles?: Record<string, string>
  query?: string
}

function ranks(keys: string[] = []) {
  const positions = new Map(keys.map((key, position) => [key, position]))
  return (key: string) => positions.get(key) ?? Number.MAX_SAFE_INTEGER
}

// Run state and background updates never change a row's home. The caller scopes
// the directory and the saved layout to the selected Bot before grouping.
export function sidebarGroups(sessions: Session[], {
  groups, layout = {}, tasks = [], chatTitles = {}, query = '',
}: SidebarOptions = {}): SidebarSection[] {
  const sections = new Map<string, SidebarSection>()
  function add(id: string, group?: SessionGroup) { sections.set(id, { id, group, items: [] }) }
  add('pinned')
  for (const group of groups ?? []) add(groupKey(group.id), group)
  add('recent')
  add('sidebarLinked')
  for (const platform of platformGroups) add('platform_' + platform)
  if (query) add('sidebarHistory')

  const pinned = new Set(layout.tasks)
  for (const task of tasks) {
    if (pinned.has(task.id) && (!query || task.title.toLocaleLowerCase().includes(query))) {
      sections.get('pinned')!.items.push({ id: task.id, key: taskKey(task.id), task })
    }
  }
  const times = new Map<string, number>()
  for (const session of sessions) {
    if (session.subagent_parent_id || session.archived || session.deletion) continue
    const custom = session.group_id && sections.get(groupKey(session.group_id))
    if (!sessionMatches(session, query, chatTitles) && !(custom && custom.group?.name.toLocaleLowerCase().includes(query))) continue
    const pastChat = session.history_only && (session.chat_thread_id || session.source === 'im')
    const hidden = pastChat || (session.source === 'schedule' && !session.owner_activity_at)
    const section = session.pinned ? 'pinned' : custom ? custom.id : chatSection(session) ?? (hidden ? 'sidebarHistory' : 'recent')
    const target = sections.get(section)
    if (!target) continue
    const key = sessionKey(session)
    target.items.push({ id: session.id, key, session })
    const time = section === 'recent' ? session.owner_activity_at || session.created_at : session.created_at
    times.set(key, Date.parse(time) || 0)
  }
  const result: SidebarSection[] = []
  const folders: SidebarSection[] = []
  for (const section of sections.values()) {
    if (!section.items.length && !(section.group && (!query || section.group.name.toLocaleLowerCase().includes(query)))) continue
    if (section.group) folders.push(section)
    else result.push(section)
    if (section.items.length < 2) continue
    const position = ranks(section.id === 'recent' ? [] : layout.orders?.[section.id])
    section.items.sort((a, b) => position(a.key) - position(b.key) || (times.get(b.key) ?? 0) - (times.get(a.key) ?? 0))
  }
  // A Bot always has a place to create its first folder. A search only
  // includes the section when a folder or one of its sessions matched.
  const order = layout.sections ?? []
  if (groups && (!query || folders.length)) {
    // Older layouts interleave folders with the built-in sections. Use the
    // first surviving folder's position and preserve the order within it.
    const rank = ranks(layout.folders ?? order)
    folders.sort((a, b) => rank(a.id) - rank(b.id))
    const index = result[0]?.id === 'pinned' ? 1 : 0
    result.splice(index, 0, { id: 'sidebarGroups', folders, items: [] })
  }
  const rank = ranks(order)
  const first = order.find(id => id === 'sidebarGroups' || sections.get(id)?.group)
  // A saved order from before the first folder has no slot for Groups yet.
  const groupRank = rank(first ?? 'recent')
  const sectionRank = (id: string) => id === 'sidebarGroups' ? groupRank : rank(id)
  result.sort((a, b) => sectionRank(a.id) - sectionRank(b.id))
  return result
}

export function reordered(items: string[], moving: string, anchor?: string, after = false) {
  if (moving === anchor) return items
  const next = items.filter(key => key !== moving)
  const at = anchor ? next.indexOf(anchor) : -1
  next.splice(at < 0 ? next.length : at + Number(after), 0, moving)
  return next
}

function defaultDestination(session: Session) {
  return session.binding_id ? chatSection(session) : 'recent'
}

// Missing destinations are shortcuts outside the list so grabbing a row never moves it.
export function dragDestinations(session: Session, sections: SidebarSection[]): SidebarSection[] {
  const targets: SidebarSection[] = []
  for (const id of ['pinned', defaultDestination(session)]) {
    if (id && !sections.some(section => section.id === id)) targets.push({ id, items: [] })
  }
  return targets
}

// An undefined patch means the target has no such meaning for the row: a
// platform header is never a way to create a binding or to disconnect a chat.
export function placement(session: Session, section: SidebarSection): SessionPatch | undefined {
  if (section.id === 'pinned') return { pinned: true }
  if (section.group) return { group_id: section.group.id, pinned: false }
  if (section.id === defaultDestination(session)) {
    return { group_id: '', pinned: false }
  }
}
