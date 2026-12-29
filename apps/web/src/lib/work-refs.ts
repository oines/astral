import { object } from './api'
import type { Entry } from './types'
import type { WorkOrigin } from './work-graph'
import type { InjectionKey, Ref } from 'vue'

export interface WorkLookup {
  child_session_id?: string
  session_id?: string
  entry_id?: string
  execution_id?: string
}
export interface WorkRef { id: string; title: string; sessionID?: string }
export interface WorkSelection { quoted?: WorkRef[] }
export function workReferences(draft: WorkSelection, additions: WorkRef[] = []): WorkRef[] {
  return [...new Map([...(draft.quoted || []), ...additions].map(ref => [ref.id, ref])).values()]
}
export function removeWorkRef(draft: WorkSelection, id: string) {
  draft.quoted = draft.quoted?.filter(item => item.id !== id)
}
// Work IDs are local to one Bot. A late action cannot target another draft.
export interface WorkScope { bot: string; session: string }
export function ownsWorkDraft(scope: WorkScope, target: { agent_id: string; id: string }) {
  return scope.bot === target.agent_id && scope.session === target.id
}
export interface WorkChat {
  writable: Readonly<Ref<boolean>>
  quote(scope: WorkScope, refs: WorkRef[]): void
  original(scope: WorkScope, origin: WorkOrigin): void
}
export const workChat: InjectionKey<WorkChat> = Symbol('Work graph composer')

// A node can point to the assistant entry that launched several tools.
// Resolve the precise invocation first; never highlight an adjacent call.
export function workEntry(entries: Record<string, Entry>, origin: WorkOrigin) {
  if (origin.execution_id) {
    return Object.values(entries).find(e => e.tool?.invocation.execution_id === origin.execution_id)
  }
  if (origin.entry_id) return entries[origin.entry_id]
  if (origin.input_id) return Object.values(entries).find(e => e.input_id === origin.input_id && e.message)
}

// Read only typed message/tool metadata supplied by the host. Never infer
// associations from tool text, assistant markdown or adjacent turns.
export function entryWorkIDs(entry: Entry): string[] {
  const meta = object(entry.message?.metadata)
  const result = object(entry.tool?.result?.details)
  const name = entry.tool?.invocation.call.name
  const ids: unknown[] = [meta.work_id, ...Array.isArray(meta.work_refs) ? meta.work_refs : []]
  if (name === 'spawn_agent' || name === 'agent_control') ids.push(result.work_id)
  if (name === 'work') ids.push(result.id)
  return [...new Set(ids.filter((id): id is string => typeof id === 'string' && /^w_[\w-]+$/.test(id)))]
}
