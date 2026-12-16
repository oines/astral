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

const before = '2026-09-05T23:59:59-04:00'
// Santiago skips local midnight. The browser's own time zone is irrelevant.
const rollover = '2026-09-06T01:00:00-03:00'
const tomorrow = '2026-09-07T00:00:00-03:00'
const response = (end: string) => ({ data: { next_day_at: end } })
function holdResponse() {
  let resolve!: (value: ReturnType<typeof response>) => void
  const promise = new Promise<ReturnType<typeof response>>(done => { resolve = done })
  return { promise, resolve }
}
let visibility: EventTarget & { hidden: boolean }
let cleanup: (() => void) | undefined

beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(before))
  visibility = Object.assign(new EventTarget(), { hidden: false })
  vi.stubGlobal('document', visibility)
  vi.stubGlobal('window', new EventTarget())
  fetchUsage.mockReset().mockResolvedValue(response(tomorrow))
})
afterEach(() => {
  cleanup?.()
  cleanup = undefined
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

async function mount() {
  const zone = ref('America/Santiago')
  const range = ref('30')
  let view!: ReturnType<typeof useUsageOverview>
  cleanup = mountComponent(defineComponent({
    setup() {
      view = useUsageOverview(() => zone.value, range)
      return () => null
    },
  })).unmount
  await vi.advanceTimersByTimeAsync(0)
  return { view, zone, range }
}

it('refreshes at the server day boundary and keeps range switches local', async () => {
  fetchUsage.mockResolvedValueOnce(response(rollover))
  const { view, range } = await mount()
  range.value = '1'
  await vi.advanceTimersByTimeAsync(999)
  expect(fetchUsage).toHaveBeenCalledTimes(1)
  await vi.advanceTimersByTimeAsync(1)
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  expect(view.data.value?.next_day_at).toBe(tomorrow)
  await vi.advanceTimersByTimeAsync(12 * 3600_000)
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  cleanup?.()
  cleanup = undefined
  expect(vi.getTimerCount()).toBe(0)
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(2)
})

it('catches up after a hidden midnight and deduplicates focus events', async () => {
  fetchUsage.mockResolvedValueOnce(response(rollover))
  await mount()
  visibility.hidden = true
  await vi.advanceTimersByTimeAsync(2000)
  expect(fetchUsage).toHaveBeenCalledTimes(1)
  visibility.hidden = false
  visibility.dispatchEvent(new Event('visibilitychange'))
  window.dispatchEvent(new Event('focus'))
  await vi.advanceTimersByTimeAsync(0)
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  await vi.advanceTimersByTimeAsync(30_000)
  window.dispatchEvent(new Event('focus'))
  expect(fetchUsage).toHaveBeenCalledTimes(3)
})

it('ignores obsolete responses after a timezone change and cancels requests on unmount', async () => {
  const pending = holdResponse()
  fetchUsage.mockReturnValueOnce(pending.promise)
  const { view, zone } = await mount()
  const first = fetchUsage.mock.calls[0]![0].signal
  zone.value = 'UTC'
  await nextTick()
  expect(first.aborted).toBe(true)
  pending.resolve(response(rollover))
  await vi.advanceTimersByTimeAsync(1000)
  expect(view.data.value?.next_day_at).toBe(tomorrow)
  expect(fetchUsage).toHaveBeenCalledTimes(2)
  const last = holdResponse()
  fetchUsage.mockReturnValueOnce(last.promise)
  void view.load()
  cleanup?.()
  cleanup = undefined
  expect(fetchUsage.mock.calls[2]![0].signal.aborted).toBe(true)
  last.resolve(response(tomorrow))
  await vi.advanceTimersByTimeAsync(0)
  expect(view.data.value).toBeUndefined()
  expect(vi.getTimerCount()).toBe(0)
})

it('revalidates a response that crossed midnight without looping on clock skew', async () => {
  const pending = holdResponse()
  fetchUsage.mockResolvedValue(response(rollover)).mockReturnValueOnce(pending.promise)
  await mount()
  await vi.advanceTimersByTimeAsync(2000)
  pending.resolve(response(rollover))
  await vi.advanceTimersByTimeAsync(60_000)
  expect(fetchUsage).toHaveBeenCalledTimes(2)
})
