import { computed, onActivated, onDeactivated, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { useDocumentVisibility } from '@vueuse/core'
import { errorText } from '../lib/api'
import { mergeWorkMap, useWorkAPI, type WorkNode, type WorkPage, type WorkQuery } from '../lib/work-graph'

export function useWorkGraph(bot: string, viewing: () => boolean, trash: () => boolean) {
  const api = useWorkAPI(bot)
  const active = ref(true)
  const visibility = useDocumentVisibility()
  const displayed = computed(() => active.value && viewing() && visibility.value === 'visible')
  onDeactivated(() => { active.value = false })
  onActivated(() => { active.value = true })

  const page = shallowRef<WorkPage>()
  const error = ref('')
  const loading = ref(false)
  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let watched: string | undefined
  const visibleAgents = shallowRef<string[]>([])
  function cancel() {
    clearTimeout(timer)
    controller?.abort()
    loading.value = false
  }
  async function reload(poll = false, minDelay = 0) {
    cancel()
    if (!displayed.value) return
    controller = new AbortController()
    const { signal } = controller
    if (!poll) loading.value = true
    const current = page.value
    const since = current?.revision || undefined
    const inTrash = trash()
    const query: WorkQuery = { view: 'map', filter: inTrash ? 'trash' : 'active', limit: 500, since }
    if (since && !inTrash) {
      query.watch = Array.from(new Set([...(watched?.split(',') || []), ...visibleAgents.value])).slice(0, 150).join(',') || undefined
    }
    try {
      // Publish a complete, consistent revision. In particular, never let a
      // region selection or a trash batch silently end at a page boundary.
      const [next] = await Promise.all([
        api.read(query, signal),
        minDelay ? new Promise(resolve => setTimeout(resolve, minDelay)) : undefined,
      ])
      while (!signal.aborted && next.next_cursor) {
        const part = await api.read({ ...query, cursor: next.next_cursor, watch: undefined }, signal)
        if (part.revision !== next.revision || part.next_cursor === next.next_cursor) throw new Error('Invalid work graph cursor')
        next.nodes.push(...part.nodes)
        next.next_cursor = part.next_cursor
      }
      if (signal.aborted) return
      const updated = current && since ? mergeWorkMap(current, next, inTrash) : next
      if (updated !== current) {
        page.value = updated
        watched = updated.nodes.filter(n => n.child_session_id && n.status === 'running').slice(0, 150).map(n => n.id).join(',')
      }
      error.value = ''
    } catch (e) {
      if (signal.aborted) return
      error.value = errorText(e)
      page.value = undefined
    } finally {
      if (!signal.aborted) {
        loading.value = false
        timer = setTimeout(() => void reload(true), error.value ? 5000 : 1800)
      }
    }
  }
  watch([displayed, trash], ([show]) => {
    cancel()
    page.value = undefined
    visibleAgents.value = []
    watched = undefined
    error.value = ''
    if (show) void reload()
  }, { immediate: true })
  onScopeDispose(cancel)
  return { page, error, loading, displayed, reload, visibleAgents }
}

// The map intentionally has no descriptions or source bodies. Fetch at
// most one viewport at a time, after a gesture settles. Drop this cache
// with the map so a tab or account switch cannot retain a previous view.
export function useWorkDetails(bot: string, nodes: () => ReadonlyMap<string, WorkNode>) {
  const { read } = useWorkAPI(bot)
  const details = shallowRef(new Map<string, WorkNode>())
  let request: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  function load(ids: string[]) {
    clearTimeout(timer)
    const missing = ids.filter(id => {
      const n = nodes().get(id)
      return n && n.note === undefined && details.value.get(id)?.revision !== n.revision
    }).slice(0, 64)
    if (!missing.length) return
    timer = setTimeout(async () => {
      request?.abort()
      request = new AbortController()
      const { signal } = request
      try {
        const page = await read({ filter: 'active', ids: missing.join(','), limit: missing.length }, signal)
        if (signal.aborted) return
        const next = new Map<string, WorkNode>()
        for (const node of page.nodes) {
          if (node.revision === nodes().get(node.id)?.revision) next.set(node.id, node)
        }
        for (const [id, node] of details.value) {
          if (next.size >= 96) break
          if (!next.has(id) && nodes().get(id)?.revision === node.revision) next.set(id, node)
        }
        details.value = next
      } catch { /* Optional preview. The explicit original action reports access errors. */ }
    }, 80)
  }
  onScopeDispose(() => { clearTimeout(timer); request?.abort() })
  function detail(node: WorkNode) {
    const cached = details.value.get(node.id)
    return cached?.revision === node.revision ? cached : node
  }
  return { load, detail }
}
