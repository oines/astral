import type { AstralInternalDomainConversation as Chat, AstralInternalHttpapiConnectionView as Account } from '@astral/sdk'
import type { Session } from './types'

export function linkedIDs(s: Session) {
  if (!s.binding_id) return []
  if (s.chat_bindings?.length) return s.chat_bindings.filter(b => b.binding_id && b.conversation_id).map(b => b.conversation_id)
  return s.conversation_id ? [s.conversation_id] : []
}

export function linkedSessionIndex(sessions: Session[], bot: string) {
  const index = new Map<string, Session>()
  for (const s of sessions) {
    if (s.agent_id !== bot || !s.binding_id || s.deletion || s.archived || s.subagent_parent_id) continue
    for (const id of linkedIDs(s)) index.set(id, s)
  }
  return index
}

// Only a live session binding makes a discovered chat eligible, in either
// account mode. Chat metadata may stay cached after the owner unlinks it.
export function linkedChatDirectory(accounts: Account[], chats: ReadonlyMap<string, Chat>, owners: ReadonlyMap<string, Session>, sessionID: string, mode: 'add' | 'manage') {
  const byAccount = new Map<string, Chat[]>()
  for (const [id, owner] of owners) {
    if ((owner.id === sessionID) !== (mode === 'manage')) continue
    const chat = chats.get(id)
    if (!chat) continue
    const rows = byAccount.get(chat.connection_id)
    if (rows) rows.push(chat)
    else byAccount.set(chat.connection_id, [chat])
  }
  return accounts.flatMap(account => {
    const items = byAccount.get(account.id)
    return items ? [{ account, items }] : []
  })
}

export function sessionCandidates(sessions: Session[], source: Session, mode: 'history' | 'switch' | 'move') {
  return sessions.filter(s => {
    if (s.agent_id !== source.agent_id || s.id === source.id || s.deletion || s.subagent_parent_id || s.archived) return false
    if (mode === 'history') return !s.binding_id && !!source.chat_thread_id && source.chat_thread_id === s.chat_thread_id
    return mode === 'move' || !s.binding_id
  }).sort((a, b) => b.updated_at.localeCompare(a.updated_at))
}
