import { computed, onMounted, ref, shallowReactive, shallowRef, watch, type Ref } from 'vue'
import { defineStore } from 'pinia'
import { useQueryCache } from '@pinia/colada'
import { getProviderQuota, type GetProviderQuotaResponse, type ListProvidersResponse } from '@astral/sdk'
import { listProvidersQuery } from '@astral/sdk/colada'
import { useAstralConnection } from '../connection'
import { request } from '../lib/api'
import { useAppStore } from '../stores/app'

const focusInterval = 30_000
const refreshInterval = 60_000
const rediscoveryInterval = 15 * 60_000
const maxConcurrent = 4

export interface ProviderQuotaState {
  data?: GetProviderQuotaResponse
  loading: boolean
  error?: 'unavailable'
  retryAt?: number
}

interface Entry extends ProviderQuotaState {
  revision: number
  createdAt: string
  checked: number
  due: number
}

function nextCheck(data: GetProviderQuotaResponse, checked: number, now: number) {
  let next = checked + refreshInterval
  for (const item of data.windows ?? []) {
    const reset = Date.parse(item.resets_at || '')
    // A provider can still report the previous period immediately after rollover.
    if (reset > now) next = Math.min(next, reset + 1000)
  }
  return next
}

// One poller per mounted workspace. The directory shares the settings cache, so
// saving a different key discards that connection's old numbers immediately.
const useQuotaStore = defineStore('provider-quotas', () => {
  const { sdk } = useAstralConnection()
  const app = useAppStore()
  const cache = useQueryCache()
  const directory = listProvidersQuery(sdk)
  const empty: ListProvidersResponse = []
  const providers = computed(() => cache.getQueryData<ListProvidersResponse>(directory.key) ?? empty)
  const entries = shallowReactive(new Map<string, Entry>())
  const viewers = ref(0)
  let pending = 0
  let timer: ReturnType<typeof setTimeout> | undefined
  let directoryDue = 0

  const active = () => viewers.value > 0 && app.authorized && !document.hidden

  async function load(id: string, entry: Entry, manual: boolean) {
    pending++
    entry.loading = true
    entry.retryAt = undefined
    let data: GetProviderQuotaResponse | undefined
    try {
      data = await request(getProviderQuota({
        ...sdk, path: { id }, query: manual ? { refresh: true } : undefined,
        cache: 'no-store', signal: AbortSignal.timeout(15_000),
      }))
    } catch { /* A transport failure leaves the last confirmed value visible. */ }
    pending--
    if (entries.get(id) === entry) {
      const now = Date.now()
      entry.loading = false
      entry.checked = now
      entry.retryAt = data?.retry_after_seconds ? now + data.retry_after_seconds * 1000 : undefined
      if (!data || data.status === 'unavailable') {
        entry.error = 'unavailable'
        entry.due = entry.retryAt ?? now + refreshInterval
      } else {
        entry.error = undefined
        entry.data = data.status === 'ready' && (data.windows?.length || data.balances?.length) ? data : undefined
        // Limit clock skew to the server's cache lifetime.
        entry.checked = Math.max(now - focusInterval, Math.min(now, Date.parse(data.checked_at) || now))
        entry.due = entry.data ? nextCheck(data, entry.checked, now) : Infinity
      }
    }
    schedule()
  }

  function schedule() {
    clearTimeout(timer)
    if (!active()) return
    const now = Date.now()
    if (directoryDue <= now) {
      directoryDue = now + refreshInterval
      void cache.refresh(cache.ensure({ ...directory, staleTime: focusInterval })).catch(() => {
        directoryDue = Date.now() + focusInterval
        schedule()
      })
    }
    let next = directoryDue
    for (const [id, entry] of entries) {
      if (entry.loading) continue
      if (entry.due <= now) {
        // Pending requests run this scheduler again on completion.
        if (pending < maxConcurrent) void load(id, entry, false)
      } else next = Math.min(next, entry.due)
    }
    timer = setTimeout(schedule, next - now)
  }

  function resume() {
    if (active()) {
      directoryDue = 0
      const now = Date.now()
      for (const entry of entries.values()) {
        // A budget or permission may have changed outside Astral. Revisit empty
        // connections on a later open or focus, without polling them.
        const interval = entry.due === Infinity ? rediscoveryInterval : focusInterval
        if (!entry.retryAt && now - entry.checked >= interval) entry.due = 0
      }
    }
    schedule()
  }

  watch(providers, list => {
    const enabled = new Set<string>()
    for (const provider of list) {
      if (provider.enabled === false) continue
      enabled.add(provider.id)
      const previous = entries.get(provider.id)
      const revision = provider.replay_revision ?? provider.revision
      if (!previous || previous.revision !== revision || previous.createdAt !== provider.created_at) {
        entries.set(provider.id, shallowReactive({ revision, createdAt: provider.created_at, loading: false, checked: 0, due: 0 }))
      }
    }
    for (const id of entries.keys()) if (!enabled.has(id)) entries.delete(id)
    schedule()
  }, { immediate: true, flush: 'sync' })

  watch(() => app.authorized && viewers.value > 0, (visible, _, cleanup) => {
    if (!visible) return
    document.addEventListener('visibilitychange', resume)
    window.addEventListener('focus', resume)
    window.addEventListener('online', resume)
    resume()
    cleanup(() => {
      clearTimeout(timer)
      document.removeEventListener('visibilitychange', resume)
      window.removeEventListener('focus', resume)
      window.removeEventListener('online', resume)
    })
  })

  function refresh(id: string) {
    const entry = entries.get(id)
    if (entry && active() && !entry.loading && (!entry.retryAt || entry.retryAt <= Date.now())) void load(id, entry, true)
  }
  return { providers, entries, refresh, viewers }
})

export function useProviderQuotas(open: Ref<boolean>) {
  const store = shallowRef<ReturnType<typeof useQuotaStore>>()
  onMounted(() => {
    const quotas = useQuotaStore()
    store.value = quotas
    watch(open, (visible, _, cleanup) => {
      if (!visible) return
      quotas.viewers++
      cleanup(() => { quotas.viewers-- })
    }, { immediate: true })
  })
  return {
    providers: computed(() => store.value?.providers ?? []),
    get: (id: string): ProviderQuotaState | undefined => store.value?.entries.get(id),
    refresh: (id: string) => store.value?.refresh(id),
  }
}
