import type { Session } from './types'

export function linkedIDs(s: Session) {
  return s.chat_bindings?.length ? s.chat_bindings.map(b => b.conversation_id) : s.conversation_id && s.binding_id ? [s.conversation_id] : []
}

export function linkedSessionIndex(sessions: Session[], bot: string) {
  const index = new Map<string, Session>()
  for (const s of sessions) {
    if (s.agent_id !== bot || !s.binding_id || s.deletion || s.archived || s.subagent_parent_id) continue
    for (const id of linkedIDs(s)) index.set(id, s)
  }
  return index
}

export function sessionCandidates(sessions: Session[], source: Session, mode: 'history' | 'switch' | 'move') {
  return sessions.filter(s => {
    if (s.agent_id !== source.agent_id || s.id === source.id || s.deletion || s.subagent_parent_id || s.archived) return false
    if (mode === 'history') return !s.binding_id && !!source.chat_thread_id && source.chat_thread_id === s.chat_thread_id
    return mode === 'move' || !s.binding_id
  }).sort((a, b) => b.updated_at.localeCompare(a.updated_at))
}
