import { onScopeDispose } from 'vue'

interface Gesture {
  start(): void
  move(x: number, y: number): void
  drop(x: number, y: number): void
  cancel(): void
}

export function useSidebarPointer() {
  let stop: (() => void) | undefined
  let clickGuard: AbortController | undefined

  // A release can still click the source, including after Escape. A new
  // press starts a fresh interaction even if the browser skipped that click.
  function suppressClick(list: HTMLElement, id: number) {
    clickGuard?.abort()
    const guard = clickGuard = new AbortController()
    const options = { capture: true, signal: guard.signal }
    list.addEventListener('pointerdown', () => guard.abort(), options)
    list.addEventListener('click', event => {
      if (!event.detail || ('pointerId' in event && event.pointerId !== id)) return
      guard.abort()
      event.preventDefault()
      event.stopImmediatePropagation()
    }, options)
  }

  function press(event: PointerEvent, handlers: Gesture) {
    if (!event.isPrimary || event.button !== 0 || stop) return
    const source = event.currentTarget as HTMLElement
    const list = source.closest<HTMLElement>('.session-list') ?? source
    const { pointerId: id, clientX: x, clientY: y } = event
    const listeners = new AbortController()
    const options = { capture: true, signal: listeners.signal }
    let dragging = false

    function finish(release?: PointerEvent) {
      listeners.abort()
      stop = undefined
      if (!dragging) return
      if (list.hasPointerCapture(id)) list.releasePointerCapture(id)
      if (release) handlers.drop(release.clientX, release.clientY)
      else handlers.cancel()
    }
    stop = () => finish()
    window.addEventListener('pointermove', e => {
      if (e.pointerId !== id) return
      if (!(e.buttons & 1)) return finish()
      if (!dragging) {
        if (Math.hypot(e.clientX - x, e.clientY - y) <= 5) return
        // The list survives even when the row is hidden or moves to a new group.
        try { list.setPointerCapture(id) } catch { return finish() }
        dragging = true
        suppressClick(list, id)
        handlers.start()
      }
      e.preventDefault()
      handlers.move(e.clientX, e.clientY)
    }, options)
    window.addEventListener('pointerup', e => { if (e.pointerId === id) finish(e) }, options)
    window.addEventListener('pointercancel', e => { if (e.pointerId === id) finish() }, options)
    list.addEventListener('lostpointercapture', e => {
      if (e.target === list && e.pointerId === id) finish()
    }, options)
    window.addEventListener('keydown', e => {
      if (e.key !== 'Escape') return
      if (dragging) {
        e.preventDefault()
        e.stopPropagation()
      }
      finish()
    }, options)
    window.addEventListener('blur', stop, { signal: listeners.signal })
  }

  function cancel() { stop?.() }
  onScopeDispose(() => { cancel(); clickGuard?.abort() })
  return { press, cancel }
}
