import { toRaw } from 'vue'
import { useQuery, useQueryCache, type EntryKey } from '@pinia/colada'
import { listComputers, listSessions } from '@astral/sdk'
import { listComputersQuery, listSessionsQuery } from '@astral/sdk/colada'
import { useAstralConnection } from '../connection'

type ReadOptions = { signal: AbortSignal; cache: 'no-store'; throwOnError: false; headers?: Record<string, string> }

// Bind validators to the exact arrays in this app's query cache. Eviction,
// identity changes and local edits all fall back to an unconditional read.
const validators = new WeakMap<object, string>()
function useDirectory<T extends unknown[]>(
  options: { key: EntryKey }, enabled: () => boolean,
  read: (options: ReadOptions) => Promise<{ response?: Response; data?: T; error?: unknown }>,
) {
  const cache = useQueryCache()
  return useQuery({
    ...options, enabled, staleTime: 5000,
    async query({ signal }) {
      const previous = cache.getQueryData<T>(options.key)
      const tag = previous && validators.get(toRaw(previous))
      const { data, error, response } = await read({
        signal, cache: 'no-store', throwOnError: false,
        headers: tag ? { 'If-None-Match': tag } : undefined,
      })
      signal.throwIfAborted()
      if (response?.status === 304 && tag && previous) return previous
      if (!Array.isArray(data)) throw error ?? new Error('Invalid directory response')
      const next = response?.headers.get('ETag')
      if (next) validators.set(data, next)
      return data
    },
  })
}

export function useSessionDirectory(enabled: () => boolean) {
  const { sdk } = useAstralConnection()
  return useDirectory(listSessionsQuery(sdk), enabled, options => listSessions({ ...sdk, ...options }))
}

export function useComputerDirectory(enabled = () => true) {
  const { sdk } = useAstralConnection()
  return useDirectory(listComputersQuery(sdk), enabled, options => listComputers({ ...sdk, ...options }))
}
