import { messageCalendarDay } from './message-time'
import type { WorkNode } from './work-graph'

export interface TrashGroup {
  key: string
  nodes: WorkNode[]
  date: string
  timestamp: number
  title: string
  label?: 'trashCleared' | 'trashMultiple'
}

export interface TrashRow extends TrashGroup {
  member?: boolean
  heading?: 'trashToday' | 'trashYesterday' | 'trashEarlier'
}

function single(node: WorkNode, groupTime?: number): TrashGroup {
  const date = node.deleted_at || node.updated_at
  return { key: node.id, nodes: [node], title: node.title, date, timestamp: groupTime ?? Date.parse(date) }
}

// A name helps identify the deletion. It never changes the set of IDs restored.
function describe(group: TrashGroup) {
  const { nodes } = group
  nodes.sort((a, b) => a.revision - b.revision)
  if (nodes[0]!.action === 'clear') {
    group.label = 'trashCleared'
    return
  }
  const ids = new Set(nodes.map(n => n.id))
  const members = new Set<string>()
  for (const n of nodes) if (n.includes) for (const id of n.includes) members.add(id)
  const roots = nodes.filter(n => !members.has(n.id) && !n.refs?.some(id => ids.has(id)))
  group.title = (roots[0] ?? nodes[0]!).title
  if (roots.length > 1) group.label = 'trashMultiple'
}

export function trashGroups(nodes: readonly WorkNode[]) {
  const batches = new Map<number, TrashGroup>()
  const groups: TrashGroup[] = []
  // Old entries with no batch are independent, even with identical timestamps.
  for (const node of nodes) {
    const batch = node.delete_batch
    const group = batch && batches.get(batch)
    if (group) group.nodes.push(node)
    else {
      const item = single(node)
      if (batch) batches.set(batch, item)
      groups.push(item)
    }
  }
  for (const group of batches.values()) {
    if (group.nodes.length < 2) continue
    group.key = 'batch:' + group.nodes[0]!.delete_batch
    describe(group)
  }
  // The server normally supplies newest first. Revisions break sub-ms ties.
  return groups.sort((a, b) => b.timestamp - a.timestamp || b.nodes[0]!.revision - a.nodes[0]!.revision)
}

// Locate the two calendar boundaries once without formatting every row.
// Day length can vary on daylight-saving transitions.
function firstBefore(groups: TrashGroup[], day: number, zone: string) {
  let lo = 0, hi = groups.length
  while (lo < hi) {
    const mid = (lo + hi) >>> 1
    if (messageCalendarDay(new Date(groups[mid]!.timestamp), zone).day < day) hi = mid
    else lo = mid + 1
  }
  return lo
}

export function trashRows(groups: TrashGroup[], expanded: ReadonlySet<string>, query: string, today: number, zone: string) {
  const needle = query.trim().toLowerCase()
  // Search returns individual matching records. Never quietly restore or purge
  // the rest of an operation when only a subset was shown.
  const items: TrashGroup[] = needle ? [] : groups
  if (needle) {
    for (const group of groups) {
      for (const node of group.nodes) {
        if (node.title.toLowerCase().includes(needle)) items.push(group.nodes.length === 1 ? group : single(node, group.timestamp))
      }
    }
  }
  const yesterday = firstBefore(items, today, zone)
  const earlier = firstBefore(items, today - 1, zone)
  const rows: TrashRow[] = []
  items.forEach((item, index) => {
    const heading = index === earlier ? 'trashEarlier' : index === yesterday ? 'trashYesterday' : !index ? 'trashToday' : undefined
    rows.push(heading ? { ...item, heading } : item)
    if (item.nodes.length > 1 && expanded.has(item.key)) {
      for (const node of item.nodes) rows.push({ ...single(node, item.timestamp), member: true })
    }
  })
  return rows
}

export function trashSelection(selected: ReadonlySet<string>, rows: TrashRow[], index: number, anchor?: string) {
  const next = new Set(selected)
  const from = anchor ? rows.findIndex(row => row.key === anchor) : -1
  if (from >= 0 && from !== index) {
    for (let i = Math.min(index, from); i <= Math.max(index, from); i++) {
      for (const node of rows[i]!.nodes) next.add(node.id)
    }
  } else {
    const { nodes } = rows[index]!
    const remove = nodes.every(node => next.has(node.id))
    for (const node of nodes) {
      if (remove) next.delete(node.id)
      else next.add(node.id)
    }
  }
  return next
}
