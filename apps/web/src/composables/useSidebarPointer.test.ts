import { afterEach, describe, expect, it, vi } from 'vitest'
import { effectScope } from 'vue'
import { useSidebarPointer } from './useSidebarPointer'

function fire(target: EventTarget, type: string, init: Partial<PointerEvent> & { key?: string } = {}) {
  const event = Object.assign(new Event(type, { cancelable: true }), {
    pointerId: 1, isPrimary: true, button: 0, buttons: 1, clientX: 20, clientY: 40, detail: 1, ...init,
  })
  target.dispatchEvent(event)
  return event
}

const scopes: ReturnType<typeof effectScope>[] = []
afterEach(() => {
  for (const scope of scopes.splice(0)) scope.stop()
  vi.unstubAllGlobals()
})

function setup() {
  const scope = effectScope()
  scopes.push(scope)
  const win = new EventTarget()
  vi.stubGlobal('window', win)
  const list = Object.assign(new EventTarget(), {
    setPointerCapture: vi.fn(), hasPointerCapture: vi.fn(() => true), releasePointerCapture: vi.fn(),
  })
  const row = Object.assign(new EventTarget(), { closest: () => list })
  const handlers = { start: vi.fn(), move: vi.fn(), drop: vi.fn(), cancel: vi.fn() }
  const pointer = scope.run(useSidebarPointer)!
  row.addEventListener('pointerdown', e => pointer.press(e as PointerEvent, handlers))
  function press(init?: Partial<PointerEvent>) {
    fire(list, 'pointerdown', init)
    return fire(row, 'pointerdown', init)
  }
  function drag() {
    press()
    fire(win, 'pointermove', { clientX: 26 })
  }
  return { win, list, press, drag, pointer, handlers, scope }
}

describe('sidebar pointer gestures', () => {
  it('preserves clicks at the threshold and ignores non-primary buttons and pointers', () => {
    const { win, list, press, handlers } = setup()
    for (const init of [{ isPrimary: false }, { button: 2 }]) {
      press(init)
      fire(win, 'pointermove', { clientX: 80 })
      fire(win, 'pointerup')
    }
    expect(press().defaultPrevented).toBe(false)
    expect(fire(win, 'pointermove', { clientX: 23, clientY: 44 }).defaultPrevented).toBe(false)
    fire(win, 'pointerup')
    expect(fire(list, 'click').defaultPrevented).toBe(false)
    expect(list.setPointerCapture).not.toHaveBeenCalled()
    for (const handler of Object.values(handlers)) expect(handler).not.toHaveBeenCalled()
  })

  it('captures on the list and drops once with release coordinates, without activating the row', () => {
    const { win, list, handlers, drag } = setup()
    drag()
    expect(list.setPointerCapture).toHaveBeenCalledExactlyOnceWith(1)
    fire(win, 'pointermove', { clientX: 27, clientY: 65 })
    fire(win, 'pointermove', { pointerId: 2 })
    fire(win, 'pointerup', { pointerId: 2 })
    fire(win, 'pointerup', { clientX: 31, clientY: 75 })
    fire(list, 'lostpointercapture')
    fire(win, 'pointerup')
    expect(handlers.start).toHaveBeenCalledOnce()
    expect(handlers.move.mock.calls).toEqual([[26, 40], [27, 65]])
    expect(handlers.drop).toHaveBeenCalledExactlyOnceWith(31, 75)
    expect(handlers.cancel).not.toHaveBeenCalled()
    expect(list.releasePointerCapture).toHaveBeenCalledExactlyOnceWith(1)
    expect(fire(list, 'click', { detail: 0 }).defaultPrevented).toBe(false)
    expect(fire(list, 'click').defaultPrevented).toBe(true)
    expect(fire(list, 'click').defaultPrevented).toBe(false)
  })

  it.each(['Escape', 'blur', 'lostpointercapture', 'pointercancel', 'cancel', 'unmount'])('cancels once on %s and ignores later movement', reason => {
    const { win, list, handlers, drag, press, pointer, scope } = setup()
    drag()
    if (reason === 'Escape') expect(fire(win, 'keydown', { key: 'Escape' }).defaultPrevented).toBe(true)
    else if (reason === 'unmount') scope.stop()
    else if (reason === 'cancel') pointer.cancel()
    else if (reason === 'lostpointercapture') fire(list, reason)
    else fire(win, reason)
    fire(win, 'pointermove', { clientY: 140 })
    fire(win, 'pointerup')
    expect(handlers.cancel).toHaveBeenCalledOnce()
    expect(handlers.move).toHaveBeenCalledOnce()
    expect(handlers.drop).not.toHaveBeenCalled()
    if (reason === 'Escape') expect(fire(list, 'click').defaultPrevented).toBe(true)
    if (reason !== 'unmount') {
      press()
      fire(win, 'pointerup')
    }
    expect(fire(list, 'click').defaultPrevented).toBe(false)
  })

  it('leaves the next gesture usable if the browser refuses capture', () => {
    const { list, handlers, drag } = setup()
    list.setPointerCapture.mockImplementationOnce(() => { throw new Error('inactive pointer') })
    drag()
    expect(handlers.start).not.toHaveBeenCalled()
    drag()
    expect(handlers.start).toHaveBeenCalledOnce()
  })
})
