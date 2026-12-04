import { afterEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref, watch, type Ref } from 'vue'
import { mountComponent } from '../test/mount-component'
import { useMessageDay } from './useSharedNow'

let unmount: (() => void) | undefined
afterEach(() => {
  unmount?.()
  unmount = undefined
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function mountDay(zone: Ref<string>) {
  let day!: ReturnType<typeof useMessageDay>
  let initial!: typeof day.value
  const updates = vi.fn()
  const app = mountComponent(defineComponent({
    setup() {
      day = useMessageDay(() => zone.value)
      initial = day.value
      watch(day, updates)
      return () => h('time', String(day.value.day))
    },
  }))
  unmount = app.unmount
  return { initial, day, updates }
}

describe('the shared message day', () => {
  it('preserves the day reference on mount and changes it at the selected timezone midnight', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-03T15:59:30Z'))
    const document = { addEventListener: vi.fn(), removeEventListener: vi.fn() }
    vi.stubGlobal('document', document)
    const zone = ref('Asia/Singapore')
    const { initial, day, updates } = mountDay(zone)
    await nextTick()
    expect(day.value).toBe(initial)
    expect(updates).not.toHaveBeenCalled()

    zone.value = 'Asia/Hong_Kong'
    await nextTick()
    expect(day.value).toBe(initial)
    vi.advanceTimersByTime(60_000)
    await nextTick()
    expect(day.value.day).toBe(initial.day + 1)
    expect(updates).toHaveBeenCalledOnce()

    unmount?.()
    unmount = undefined
    expect(vi.getTimerCount()).toBe(0)
    expect(document.removeEventListener).toHaveBeenCalledTimes(2)
  })

  it('can mount and release without browser visibility and interval APIs', () => {
    vi.stubGlobal('document', undefined)
    vi.stubGlobal('setInterval', undefined)
    const { initial, day } = mountDay(ref('UTC'))
    expect(day.value).toBe(initial)
  })
})
