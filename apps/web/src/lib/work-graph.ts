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

export function applyWorkDelta(page: WorkPage, delta: WorkPage, options: WorkQuery) {
  const rows = page.nodes || []
  const updates = delta.nodes || []
  const status = delta.statuses
  if (page.revision === delta.revision && !updates.length) {
    if (!status || !rows.some(row => Object.hasOwn(status, row.id) && status[row.id] !== (row.status || ''))) return page
    return { ...page, nodes: rows.map(row => Object.hasOwn(status, row.id) ? { ...row, status: status[row.id] } : row) }
  }
  // A new page boundary, revoked source or a filtered view must be
  // re-evaluated by the server. Never infer permissions from a client filter.
  if (options.child_session_id || options.entry_id || options.execution_id || options.anchor || options.q || options.ids
    || options.filter === 'trash' || !updates.length || delta.next_cursor || page.next_cursor
    || updates.some(row => row.deleted_at || !row.title)) return
  const nodes = new Map(rows.map(node => [node.id, node]))
  for (const node of updates) {
    if (options.session_id && options.session_id !== node.session_id) nodes.delete(node.id)
    else nodes.set(node.id, node)
  }
  if (nodes.size > 150) return
  const sources = new Map([...(page.sources || []), ...(delta.sources || [])].map(item => [item.id, item]))
  if (sources.size > 300) return
  return {
    ...page, revision: delta.revision, sources: [...sources.values()],
    nodes: [...nodes.values()].sort((a, b) => b.revision - a.revision),
  }
}
