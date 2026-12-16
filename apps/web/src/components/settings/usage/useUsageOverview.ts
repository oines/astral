import { onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch, type Ref } from 'vue'
import { getModelUsage } from '@astral/sdk'
import { errorText, request } from '../../../lib/api'
import type { UsageOverview } from '../../../lib/model-usage'

// Focus and visibility often fire together. Keep ordinary range switches local.
const focusRefreshMs = 30_000

export function useUsageOverview(timezone: () => string, range: Ref<string>) {
  const data = shallowRef<UsageOverview>()
  const error = ref('')
  const loading = ref(false)
  let controller: AbortController | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let active = false
  let loadedAt = 0
  let nextDay = 0

  async function load() {
    controller?.abort()
    const current = new AbortController()
    controller = current
    const started = Date.now()
    loading.value = true
    error.value = ''
    try {
      const next = await request(getModelUsage({ query: { days: 30 }, signal: current.signal }))
      if (current.signal.aborted) return
      clearTimeout(timer)
      data.value = next
      loadedAt = Date.now()
      nextDay = Date.parse(next.next_day_at)
      // Use the server's calendar boundary. An expired response crossing
      // midnight needs one fresh read, but a skewed clock must not spin.
      if (nextDay > started) timer = setTimeout(refreshDay, Math.max(0, nextDay - loadedAt))
    } catch (e) {
      if (!current.signal.aborted) {
        if (Date.now() >= nextDay) data.value = undefined
        error.value = errorText(e)
      }
    } finally {
      if (!current.signal.aborted) {
        controller = undefined
        loading.value = false
      }
    }
  }

  function refreshDay() {
    if (active && !document.hidden && !loading.value && Date.now() >= nextDay) void load()
  }
  function resume() {
    if (!active || document.hidden || loading.value) return
    if (Date.now() - loadedAt >= focusRefreshMs) void load()
    else refreshDay()
  }
  function activate() {
    if (active) return
    active = true
    window.addEventListener('focus', resume)
    document.addEventListener('visibilitychange', resume)
    void load()
  }
  function stop() {
    active = false
    window.removeEventListener('focus', resume)
    document.removeEventListener('visibilitychange', resume)
    clearTimeout(timer)
    controller?.abort()
    loading.value = false
    data.value = undefined
  }
  onMounted(activate)
  onActivated(activate)
  onDeactivated(stop)
  onBeforeUnmount(stop)
  watch(timezone, () => {
    nextDay = 0
    if (active) void load()
  })
  watch(range, refreshDay)
  return { data, error, loading, load }
}
