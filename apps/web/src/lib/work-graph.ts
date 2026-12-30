import { workGraph, manageWorkGraph } from '@astral/sdk'
import type { WorkGraphData, ManageWorkGraphData, WorkGraphResponse, AstralInternalDomainWorkNode, AstralInternalDomainWorkSource } from '@astral/sdk'
import { useAstralConnection } from '../connection'
import { request } from './api'
import { messageCalendarDay } from './message-time'

export type WorkNode = AstralInternalDomainWorkNode
export type WorkSource = AstralInternalDomainWorkSource
export type WorkOrigin = Pick<WorkSource, 'session_id' | 'entry_id' | 'input_id' | 'execution_id' | 'part'>
export type WorkQuery = NonNullable<WorkGraphData['query']>
export type WorkPage = WorkGraphResponse
export type WorkEdit = ManageWorkGraphData['body']

// Expand only on a double-click. Count work refs from the original rows:
// a parent outside the page or search results still protects a shared join.
export function selectDownstream(nodes: ReadonlyMap<string, WorkNode>, root: string) {
  if (!nodes.has(root)) return []
  const children = new Map<string, string[]>()
  const remaining = new Map<string, number>()
  for (const [id, node] of nodes) {
    if (id === root) continue
    let parents = 0
    for (const ref of node.refs ?? []) {
      if (!ref.startsWith('w_')) continue
      parents++
      if (!nodes.has(ref)) continue
      const list = children.get(ref)
      if (list) list.push(id)
      else children.set(ref, [id])
    }
    if (parents) remaining.set(id, parents)
  }
  const ids = [root]
  for (const parent of ids) {
    for (const id of children.get(parent) ?? []) {
      const left = remaining.get(id)! - 1
      remaining.set(id, left)
      if (!left) ids.push(id)
    }
  }
  return ids
}

// Only format visible previews. A minute across midnight is still a minute.
export function workAge(value: string, locale: string, zone: string, now = new Date()) {
  const date = new Date(value)
  const minutes = Math.floor((now.getTime() - date.getTime()) / 60000)
  if (!Number.isFinite(minutes) || date.getUTCFullYear() <= 1 || minutes < -1) return ''
  const zh = locale.startsWith('zh')
  if (minutes < 1) return zh ? '刚刚' : 'Just now'
  const ago = (n: number, unit: string, label: string) => zh ? `${n} ${label}前` : `${n} ${unit}${n === 1 ? '' : 's'} ago`
  if (minutes < 60) return ago(minutes, 'minute', '分钟')
  const days = messageCalendarDay(now, zone).day - messageCalendarDay(date, zone).day
  if (!days) return ago(Math.floor(minutes / 60), 'hour', '小时')
  if (days === 1) return zh ? '昨天' : 'Yesterday'
  if (days < 30) return ago(days, 'day', '天')
  if (days < 365) return ago(Math.min(11, Math.floor(days / 30)), 'month', '个月')
  return ago(Math.floor(days / 365), 'year', '年')
}

export function useWorkAPI(bot: string) {
  const { sdk } = useAstralConnection()
  const path = { id: bot }
  const read = (query: WorkQuery, signal?: AbortSignal): Promise<WorkPage> => request(workGraph({ ...sdk, path, query, signal }))
  const write = (body: WorkEdit): Promise<WorkPage> => request(manageWorkGraph({ ...sdk, path, body }))
  return { read, write }
}

export function mergeWorkMap(page: WorkPage, delta: WorkPage, trash: boolean): WorkPage {
  const statuses = delta.statuses
  if (page.revision === delta.revision && !delta.nodes.length) {
    if (!statuses || !page.nodes.some(n => Object.hasOwn(statuses, n.id) && statuses[n.id] !== (n.status || ''))) return page
    return { ...page, nodes: page.nodes.map(n => Object.hasOwn(statuses, n.id) ? { ...n, status: statuses[n.id] } : n) }
  }
  const nodes = new Map(page.nodes.map(n => [n.id, n]))
  if (statuses) for (const [id, status] of Object.entries(statuses)) {
    const node = nodes.get(id)
    if (node && status !== (node.status || '')) nodes.set(id, { ...node, status })
  }
  for (const node of delta.nodes) {
    if (!node.title || node.action === 'purge' || !!node.deleted_at !== trash) nodes.delete(node.id)
    else nodes.set(node.id, node)
  }
  return { ...delta, nodes: [...nodes.values()].sort((a, b) => b.revision - a.revision) }
}
