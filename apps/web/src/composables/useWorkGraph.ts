import { computed, onActivated, onDeactivated, onScopeDispose, ref, shallowRef, watch } from 'vue'
import { useDocumentVisibility } from '@vueuse/core'
import { errorText } from '../lib/api'
import { applyWorkDelta, useWorkAPI, type WorkQuery, type WorkPage } from '../lib/work-graph'

export function useWorkGraph(bot: string, viewing: () => boolean, query: () => WorkQuery) {
  const api = useWorkAPI(bot)
  const active = ref(true)
  const visibility = useDocumentVisibility()
  const displayed = computed(() => active.value && viewing() && visibility.value === 'visible')
  onDeactivated(() => { active.value = false })
  onActivated(() => { active.value = true })

  const page = shallowRef<WorkPage>()
  // Each visit retains the current window and opaque positions only. A
  // graph with a million nodes must not become a million live DOM objects.
  const cursors = ref<string[]>([])
  const error = ref('')
  const loading = ref(false)
  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let latest = 0
  function cancel() {
    clearTimeout(timer)
    controller?.abort()
    loading.value = false
  }
  onScopeDispose(cancel)
  async function fetchPage(mode: 'fresh' | 'poll' | 'older' | 'newer' | 'reload' = 'reload') {
    cancel()
    if (!displayed.value) return
    controller = new AbortController()
    const { signal } = controller
    const options = query()
    if (mode === 'fresh') { cursors.value = []; error.value = '' }
    if (mode !== 'poll') loading.value = true
    try {
      if (mode === 'poll' && page.value) {
        const watch = page.value.nodes.filter(node => node.child_session_id).slice(0, 150).map(node => node.id).join(',')
        const delta = await api.read({ filter: 'all', since: latest || undefined, watch: watch || undefined, limit: latest ? 150 : 1 }, signal)
        if (signal.aborted) return
        const same = latest === delta.revision
        // A report or a resolved transcript anchor can arrive without a
        // Work edit. This notification is only meaningful for a live view.
        const sourcesChanged = delta.source_version !== page.value.source_version
        latest = delta.revision
        if (!sourcesChanged && !error.value) {
          if (same && !latest) return
          if (cursors.value.length) {
            // New work cannot move the user out of a historical window.
            if (same || !delta.next_cursor && delta.nodes.length && delta.nodes.every(n => n.title && !n.deleted_at)) return
            cursors.value = []
          } else {
            const merged = applyWorkDelta(page.value, delta, options)
            if (merged) { page.value = merged; return }
          }
        }
      }
      const next = cursors.value.slice()
      if (mode === 'older' && page.value?.next_cursor) next.push(page.value.next_cursor)
      if (mode === 'newer') next.pop()
      if (mode === 'reload') next.length = 0
      const result = await api.read({ ...options, cursor: next.at(-1), limit: 150 }, signal)
      if (signal.aborted) return
      cursors.value = next
      page.value = result
      if (!next.length) latest = result.revision
      error.value = ''
    } catch (e) {
      if (signal.aborted) return
      error.value = errorText(e)
      page.value = undefined
      cursors.value = []
    } finally {
      if (!signal.aborted) {
        loading.value = false
        timer = setTimeout(() => void fetchPage('poll'), error.value ? 5000 : 1800)
      }
    }
  }
  watch([displayed, query], ([show]) => {
    cancel()
    page.value = undefined
    cursors.value = []
    if (show) void fetchPage('fresh')
  }, { immediate: true })
  return { page, error, loading, displayed, previous: computed(() => !!cursors.value.length), older: () => fetchPage('older'), newer: () => fetchPage('newer'), reload: () => fetchPage() }
}
