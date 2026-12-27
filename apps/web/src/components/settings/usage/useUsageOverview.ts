import { useAstralConnection } from '../../../connection'
import { onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { getModelUsage } from '@astral/sdk'
import { errorText, request } from '../../../lib/api'
import type { UsageOverview } from '../../../lib/model-usage'

// Focus and visibility often fire together. Keep ordinary range switches local.
const focusRefreshMs = 30_000

export function useUsageOverview(timezone: () => string) {
  const { sdk } = useAstralConnection()
  const data = shallowRef<UsageOverview>()
  const error = ref('')
  const loading = ref(false)
  let controller: AbortController | undefined
  let active = false
  let loadedAt = 0

  async function load() {
    controller?.abort()
    const current = new AbortController()
    controller = current
    loading.value = true
    error.value = ''
    try {
      const next = await request(getModelUsage({ ...sdk, query: { days: 30 }, signal: current.signal }))
      if (current.signal.aborted) return
      data.value = next
      loadedAt = Date.now()
    } catch (e) {
      if (!current.signal.aborted) error.value = errorText(e)
    } finally {
      if (!current.signal.aborted) {
        controller = undefined
        loading.value = false
      }
    }
  }

  function resume() {
    if (!active || document.hidden || loading.value) return
    if (Date.now() - loadedAt >= focusRefreshMs) void load()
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
    controller?.abort()
    loading.value = false
    data.value = undefined
  }
  onMounted(activate)
  onActivated(activate)
  onDeactivated(stop)
  onBeforeUnmount(stop)
  watch(timezone, () => {
    if (active) void load()
  })
  return { data, error, loading, load }
}
