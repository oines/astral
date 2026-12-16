import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { defineComponent, nextTick, ref } from 'vue'
import { mountComponent } from '../../../test/mount-component'
import { useUsageOverview } from './useUsageOverview'

const fetchUsage = vi.hoisted(() => vi.fn())
vi.mock('@astral/sdk', () => ({ getModelUsage: fetchUsage }))
vi.mock('../../../lib/api', () => ({
  errorText: (e: Error) => e.message,
  request: async (pending: Promise<{ data: unknown }>) => (await pending).data,
}))

const response = (timezone: string) => ({ data: { timezone } })
function holdResponse() {
  let resolve!: (value: ReturnType<typeof response>) => void
  const promise = new Promise<ReturnType<typeof response>>(done => { resolve = done })
  return { promise, resolve }
}
let visibility: EventTarget & { hidden: boolean }
let cleanup: (() => void) | undefined

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-09-05T12:00:00Z'))
  visibility = Object.assign(new EventTarget(), { hidden: false })
  vi.stubGlobal('document', visibility)
  vi.stubGlobal('window', new EventTarget())
  fetchUsage.mockReset().mockResolvedValue(response('UTC'))
})
afterEach(() => {
  cleanup?.()
  cleanup = undefined
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

async function mount() {
  const zone = ref('America/Santiago')
  let view!: ReturnType<typeof useUsageOverview>
  cleanup = mountComponent(defineComponent({
    setup() {
      view = useUsageOverview(() => zone.value)
      return () => null
    },
  })).unmount
  await vi.advanceTimersByTimeAsync(0)
  return { view, zone }
}

it('refreshes on focus after 30 seconds and deduplicates paired events', async () => {
  await mount()
  expect(fetchUsage).toHaveBeenCalledTimes(1)
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(1)
  await vi.advanceTimersByTimeAsync(30_000)
  visibility.dispatchEvent(new Event('visibilitychange'))
  window.dispatchEvent(new Event('focus'))
  await vi.advanceTimersByTimeAsync(0)
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(2)
})

it('ignores obsolete responses after a timezone change and cancels requests on unmount', async () => {
  const pending = holdResponse()
  fetchUsage.mockReturnValueOnce(pending.promise)
  const { view, zone } = await mount()
  const first = fetchUsage.mock.calls[0]![0].signal
  zone.value = 'UTC'
  await nextTick()
  expect(first.aborted).toBe(true)
  pending.resolve(response('America/Santiago'))
  await vi.advanceTimersByTimeAsync(0)
  expect(view.data.value?.timezone).toBe('UTC')
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  const last = holdResponse()
  fetchUsage.mockReturnValueOnce(last.promise)
  void view.load()
  cleanup?.()
  cleanup = undefined
  expect(fetchUsage.mock.calls[2]![0].signal.aborted).toBe(true)
  last.resolve(response('UTC'))
  await vi.advanceTimersByTimeAsync(0)
  expect(view.data.value).toBeUndefined()
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(3)
})
