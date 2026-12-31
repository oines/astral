import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { createPinia, disposePinia, setActivePinia } from 'pinia'
import { useQueryCache } from '@pinia/colada'
import { mountComponent } from '../test/mount-component'
import { useProviderQuotas } from './useProviderQuotas'

const sdk = vi.hoisted(() => ({ read: vi.fn(), list: vi.fn() }))
vi.mock('@astral/sdk', () => ({ getProviderQuota: sdk.read }))
vi.mock('@astral/sdk/colada', () => ({ listProvidersQuery: () => ({ key: ['providers'], query: sdk.list }) }))
vi.mock('../stores/app', () => ({ useAppStore: () => ({ authorized: true }) }))

let pinia: ReturnType<typeof createPinia>
const mounted: Array<ReturnType<typeof mountComponent>> = []
function picker() {
  const open = ref(false)
  let quotas!: ReturnType<typeof useProviderQuotas>
  mounted.push(mountComponent(defineComponent({
    setup() {
      quotas = useProviderQuotas(open)
      return () => null
    },
  })))
  return { open, quotas }
}
function response(amount: number) {
  return { data: { checked_at: new Date().toISOString(), status: 'ready', balances: [{ label: 'available', amount, currency: 'CNY' }] } }
}
function pendingResponse() {
  let resolve!: (value: ReturnType<typeof response>) => void
  const promise = new Promise<ReturnType<typeof response>>(done => { resolve = done })
  return { promise, resolve }
}
async function advance(ms = 0) {
  await nextTick()
  await vi.advanceTimersByTimeAsync(ms)
}
const visibility = (hidden: boolean) => {
  Object.assign(document, { hidden })
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  pinia = createPinia()
  setActivePinia(pinia)
  vi.useFakeTimers()
  vi.stubGlobal('window', new EventTarget())
  vi.stubGlobal('document', Object.assign(new EventTarget(), { hidden: false }))
  sdk.list.mockResolvedValue([{ id: 'one', revision: 1 }, { id: 'off', revision: 1, enabled: false }])
  sdk.read.mockImplementation(async () => response(18))
})
afterEach(() => {
  for (const app of mounted.splice(0)) app.unmount()
  disposePinia(pinia)
  vi.unstubAllGlobals()
  vi.useRealTimers()
  vi.resetAllMocks()
})

describe('workspace provider quota lifecycle', () => {
  it('shares the directory and numbers, pauses while hidden and refreshes external changes on focus and reopen', async () => {
    const first = picker()
    const second = picker()
    await advance()
    expect(sdk.list).not.toHaveBeenCalled()
    first.open.value = true
    second.open.value = true
    await advance()
    expect(sdk.list).toHaveBeenCalledTimes(1)
    expect(sdk.read).toHaveBeenCalledTimes(1)
    expect(first.quotas.providers.value.map(p => p.id)).toEqual(['one', 'off'])
    expect(first.quotas.get('off')).toBeUndefined()
    expect(second.quotas.get('one')?.data?.balances?.[0]?.amount).toBe(18)
    await advance(29_000)
    window.dispatchEvent(new Event('focus'))
    expect(sdk.read).toHaveBeenCalledTimes(1)
    visibility(true)
    await advance(90_000)
    expect(sdk.read).toHaveBeenCalledTimes(1)
    sdk.read.mockImplementation(async () => response(50))
    visibility(false)
    window.dispatchEvent(new Event('focus'))
    await advance()
    expect(sdk.read).toHaveBeenCalledTimes(2)
    expect(first.quotas.get('one')?.data?.balances?.[0]?.amount).toBe(50)
    second.open.value = false
    await advance(60_000)
    expect(sdk.read).toHaveBeenCalledTimes(3)
    first.open.value = false
    await advance(120_000)
    expect(sdk.read).toHaveBeenCalledTimes(3)
    second.open.value = true
    await advance()
    expect(sdk.read).toHaveBeenCalledTimes(4)
  })

  it('respects retry limits and refreshes only one connection without clearing its last good balance', async () => {
    const { open, quotas } = picker()
    open.value = true
    await advance()
    sdk.read.mockResolvedValueOnce({ data: { status: 'unavailable', retry_after_seconds: 75 } })
    quotas.refresh('one')
    quotas.refresh('one')
    await advance()
    expect(sdk.read).toHaveBeenLastCalledWith(expect.objectContaining({ path: { id: 'one' }, query: { refresh: true } }))
    expect(quotas.get('one')?.data?.balances?.[0]?.amount).toBe(18)
    expect(quotas.get('one')?.error).toBe('unavailable')
    await advance(74_999)
    window.dispatchEvent(new Event('focus'))
    quotas.refresh('one')
    expect(sdk.read).toHaveBeenCalledTimes(2)
    await advance(1)
    expect(sdk.read).toHaveBeenCalledTimes(3)
    expect(quotas.get('one')?.error).toBeUndefined()
  })

  it('rechecks expiring periods without assuming renewal, and ignores unavailable sources', async () => {
    const { open, quotas } = picker()
    sdk.read.mockResolvedValueOnce({ data: { checked_at: new Date().toISOString(), status: 'ready', windows: [
      { label: '5h', remaining_percent: 0, resets_at: new Date(Date.now() + 9000).toISOString() },
    ] } }).mockResolvedValueOnce({ data: { status: 'unsupported' } })
    open.value = true
    await advance(9999)
    expect(quotas.get('one')?.data?.windows?.[0]?.remaining_percent).toBe(0)
    await advance(120_000)
    expect(sdk.read).toHaveBeenCalledTimes(2)
    expect(quotas.get('one')?.data).toBeUndefined()
  })

  it('forgets replaced credentials immediately and ignores responses from an old revision', async () => {
    const { open, quotas } = picker()
    open.value = true
    await advance()
    const old = pendingResponse()
    sdk.read.mockReturnValueOnce(old.promise).mockResolvedValueOnce(response(95))
    quotas.refresh('one')
    const cache = useQueryCache()
    cache.setQueryData(['providers'], [{ id: 'one', revision: 2 }])
    expect(quotas.get('one')?.data).toBeUndefined()
    await advance()
    old.resolve(response(7))
    await advance()
    expect(quotas.get('one')?.data?.balances?.[0]?.amount).toBe(95)
    cache.setQueryData(['providers'], [])
    expect(quotas.get('one')).toBeUndefined()
  })

  it('does not discard a fresh balance when only the provider name changes', async () => {
    const { open, quotas } = picker()
    sdk.list.mockResolvedValue([{ id: 'one', revision: 2, replay_revision: 1 }])
    open.value = true
    await advance()
    useQueryCache().setQueryData(['providers'], [{ id: 'one', name: 'Renamed', revision: 3, replay_revision: 1 }])
    expect(quotas.get('one')?.data?.balances?.[0]?.amount).toBe(18)
    expect(sdk.read).toHaveBeenCalledTimes(1)
    sdk.read.mockResolvedValueOnce({ data: { status: 'forbidden' } })
    quotas.refresh('one')
    await advance(120_000)
    expect(quotas.get('one')?.data).toBeUndefined()
    expect(sdk.read).toHaveBeenCalledTimes(2)
  })

  it('discovers a newly configured external budget on a later open without polling empty connections', async () => {
    const { open, quotas } = picker()
    sdk.read.mockResolvedValueOnce({ data: { status: 'unsupported' } })
    open.value = true
    await advance(10 * 60_000)
    window.dispatchEvent(new Event('focus'))
    await advance(6 * 60_000)
    expect(sdk.read).toHaveBeenCalledTimes(1)
    expect(quotas.get('one')?.data).toBeUndefined()
    open.value = false
    await advance()
    open.value = true
    await advance()
    expect(sdk.read).toHaveBeenCalledTimes(2)
    expect(quotas.get('one')?.data?.balances?.[0]?.amount).toBe(18)
  })

  it('limits concurrency and stops dispatching queued requests when the picker closes', async () => {
    const { open } = picker()
    const pending = pendingResponse()
    sdk.list.mockResolvedValue(Array.from({ length: 10 }, (_, i) => ({ id: String(i), revision: 1 })))
    sdk.read.mockReturnValue(pending.promise)
    open.value = true
    await advance()
    expect(sdk.read).toHaveBeenCalledTimes(4)
    open.value = false
    await advance()
    pending.resolve(response(0))
    await advance(60_000)
    expect(sdk.read).toHaveBeenCalledTimes(4)
  })
})
