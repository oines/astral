import { toRaw } from 'vue'
import type { SessionState } from './session-state'
import type { Entry } from './types'

export interface HistoryBoundary { sequence: number; cursor?: string }
export interface CachedSession { state: SessionState; historyBoundary?: HistoryBoundary }

// A conservative retained-size estimate, counting shared Entry objects once.
// Stop as soon as a state cannot fit; large chats need no serialization copy.
function retainedBytes(value: unknown, limit: number, historyBytes?: number) {
  const root = toRaw(value)
  const stack: unknown[] = [root]
  const seen = new Set<object>()
  let bytes = historyBytes ?? 0
  while (stack.length && bytes <= limit) {
    const value = stack.pop()
    if (typeof value === 'string') { bytes += value.length * 2; continue }
    if (typeof value === 'number' || typeof value === 'boolean') { bytes += 8; continue }
    if (!value || typeof value !== 'object') continue
    const raw = toRaw(value)
    if (seen.has(raw)) continue
    seen.add(raw)
    bytes += 64
    if (raw instanceof Set || Array.isArray(raw)) for (const item of raw) stack.push(item)
    else if (raw instanceof Map) for (const [key, item] of raw) stack.push(key, item)
    else for (const [key, item] of Object.entries(raw)) {
      bytes += key.length * 2 + 16
      if (historyBytes === undefined || raw !== root || key !== 'trace' && key !== 'entries') stack.push(item)
    }
  }
  return bytes
}

export function sessionBytes(state: SessionState, limit = Infinity) {
  return retainedBytes(state, limit)
}

const DEFAULT_CACHE_BYTES = 32 * 1024 * 1024
const entrySizes = new WeakMap<Entry, number>()
const historySizes = new WeakMap<SessionState, number>()

// Keep immutable timeline facts off the cache admission path. Separate wire
// entries can be counted independently even when some nested data is shared.
export function startSessionHistorySize(state: SessionState, previous?: SessionState) {
  historySizes.set(toRaw(state), previous ? historySizes.get(toRaw(previous)) ?? 128 : 128)
}

export function countSessionEntry(state: SessionState, entry: Entry, traceAdded: boolean, historyAdded: boolean) {
  if (!traceAdded && !historyAdded) return
  const raw = toRaw(state)
  let size = historySizes.get(raw) ?? 128
  const keyBytes = 16 + entry.id.length * 2
  if (traceAdded) {
    const rawEntry = toRaw(entry)
    let entryBytes = entrySizes.get(rawEntry)
    if (entryBytes === undefined) {
      entryBytes = retainedBytes(rawEntry, DEFAULT_CACHE_BYTES)
      entrySizes.set(rawEntry, entryBytes)
    }
    size += keyBytes + entryBytes
  }
  if (historyAdded) size += keyBytes
  historySizes.set(raw, size)
}

export function cachedSessionBytes(state: SessionState, limit: number) {
  return retainedBytes(state, limit, limit <= DEFAULT_CACHE_BYTES ? historySizes.get(toRaw(state)) : undefined)
}

export function createSessionCache(maxSessions = 8, maxBytes = DEFAULT_CACHE_BYTES, estimateBytes: (state: SessionState, limit: number) => number = sessionBytes) {
  const sessions = new Map<string, { value: CachedSession; bytes: number }>()
  let bytes = 0
  function remove(id: string) {
    const cached = sessions.get(id)
    if (cached) { sessions.delete(id); bytes -= cached.bytes }
    return cached?.value
  }
  function put(id: string, value: CachedSession) {
    remove(id)
    const size = estimateBytes(value.state, maxBytes)
    if (!value.state.view || size > maxBytes || maxSessions < 1) return
    sessions.set(id, { value, bytes: size })
    bytes += size
    while (sessions.size > maxSessions || bytes > maxBytes) remove(sessions.keys().next().value!)
  }
  return {
    put,
    // Active state leaves the LRU. Its growth is measured when it leaves the
    // page again, so cached byte totals never rely on a changing live object.
    take: remove,
    remove,
    removeAgent(id: string) { for (const [sessionID, cached] of sessions) if (cached.value.state.view?.agent_id === id) remove(sessionID) },
    clear() { sessions.clear(); bytes = 0 },
    get size() { return sessions.size },
    get bytes() { return bytes },
  }
}
