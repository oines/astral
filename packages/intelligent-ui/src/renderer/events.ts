import type { LiveEvent } from '../ir'
import { handler, type Props } from './values'

const pointerNames = ['Enter', 'Leave', 'Over', 'Out', 'Down', 'Move', 'Up', 'Cancel'] as const
const activate = new Set(['Enter', ' '])

function fields(target: EventTarget | null) {
  const el = target as (HTMLInputElement & { selectedIndex?: number }) | null
  if (!el || typeof el.value !== 'string') return {}
  return {
    value: el.value, checked: !!el.checked, selectedIndex: el.selectedIndex,
    valueAsNumber: Number.isFinite(el.valueAsNumber) ? el.valueAsNumber : null,
  }
}

// Actions and geometry stay outside the plain event data. The interpreter
// wraps them in expiring handles, only reading layout if a handler requests it.
export function send(fn: LiveEvent, ev: Event, data: Props = {}) {
  const el = ev.currentTarget as Element
  const target = fields(ev.target)
  return fn({
    type: ev.type, target, currentTarget: ev.target === el ? target : fields(el), ...data,
  }, {
    preventDefault: () => ev.preventDefault(),
    stopPropagation: () => ev.stopPropagation(),
  }, el?.getBoundingClientRect ? () => {
    const { x, y, left, top, right, bottom, width, height } = el.getBoundingClientRect()
    return { x, y, left, top, right, bottom, width, height }
  } : undefined)
}

function modifiers(ev: KeyboardEvent | MouseEvent) {
  return { altKey: ev.altKey, ctrlKey: ev.ctrlKey, metaKey: ev.metaKey, shiftKey: ev.shiftKey }
}

function pointer(fn: LiveEvent, ev: PointerEvent, svg: boolean) {
  let x = ev.offsetX, y = ev.offsetY
  if (svg) {
    const el = ev.currentTarget as SVGElement
    const matrix = (el.ownerSVGElement ?? (el as SVGSVGElement)).getScreenCTM?.()
    if (matrix) {
      const point = new DOMPoint(ev.clientX, ev.clientY).matrixTransform(matrix.inverse())
      if (!Number.isFinite(point.x) || !Number.isFinite(point.y)) return
      x = point.x
      y = point.y
    }
  }
  return send(fn, ev, {
    x, y, offsetX: ev.offsetX, offsetY: ev.offsetY, clientX: ev.clientX, clientY: ev.clientY,
    button: ev.button, buttons: ev.buttons, pointerType: ev.pointerType, pointerId: ev.pointerId, ...modifiers(ev),
  })
}

function capture(ev: PointerEvent) {
  const el = ev.currentTarget as Element
  if (!el.setPointerCapture || el.hasPointerCapture(ev.pointerId)) return
  // A pointer can already have been cancelled by the platform.
  try { el.setPointerCapture(ev.pointerId) }
  catch (error) { if (!(error instanceof DOMException && error.name === 'NotFoundError')) throw error }
}

function composing(ev: KeyboardEvent) {
  return ev.isComposing || ev.keyCode === 229 || (ev.target as { composing?: boolean } | null)?.composing
}

export function events(p: Props, kind: 'control' | 'layout' | 'svg' | 'form'): Record<string, unknown> {
  const attrs: Record<string, unknown> = {}
  const svg = kind === 'svg'
  const custom = svg || kind === 'layout'
  const click = handler(p.onClick)
  const down = handler(p.onKeyDown), up = handler(p.onKeyUp)
  const focus = handler(p.onFocus), blur = handler(p.onBlur)
  if (custom && (click || down || up || focus || blur || p.tabIndex === 0)) attrs.tabindex = 0
  if (click && custom) attrs.role = 'button'
  if (click) attrs.onClick = (ev: PointerEvent) => {
    if (pointer(click, ev, svg) === false) ev.preventDefault()
  }
  if (focus) attrs.onFocus = (ev: FocusEvent) => send(focus, ev)
  if (blur) attrs.onBlur = (ev: FocusEvent) => send(blur, ev)
  if (down || (custom && click)) attrs.onKeydown = (ev: KeyboardEvent) => {
    if (composing(ev) || (custom && ev.target !== ev.currentTarget)) return
    if (down && send(down, ev, { key: ev.key, code: ev.code, repeat: ev.repeat, ...modifiers(ev) }) === false) {
      ev.preventDefault()
      return
    }
    if (custom && click && !ev.defaultPrevented && activate.has(ev.key)) {
      ev.preventDefault()
      ev.stopPropagation()
      if (!ev.repeat) send(click, ev, { type: 'click' })
    }
  }
  if (up) attrs.onKeyup = (ev: KeyboardEvent) => {
    if (composing(ev) || (custom && ev.target !== ev.currentTarget)) return
    send(up, ev, { key: ev.key, code: ev.code, repeat: ev.repeat, ...modifiers(ev) })
  }
  if (kind === 'form') {
    const submit = handler(p.onSubmit)
    attrs.onSubmit = (ev: SubmitEvent) => {
      ev.preventDefault()
      ev.stopPropagation()
      if (submit) send(submit, ev)
    }
  }

  if (!Object.keys(p).some(name => name.startsWith('onPointer') || name.startsWith('onMouse'))) return attrs
  const drag = (p.onPointerDown || p.onMouseDown) && (p.onPointerMove || p.onMouseMove)
  if (drag) attrs.class = 'live-drag'
  for (const suffix of pointerNames) {
    const mouse = handler(p['onMouse' + suffix])
    const touch = handler(p['onPointer' + suffix])
    if (!mouse && !touch) continue
    const lower = suffix.toLowerCase()
    if (mouse) attrs['onMouse' + lower] = (ev: PointerEvent) => pointer(mouse, ev, svg)
    attrs['onPointer' + lower] = (ev: PointerEvent) => {
      if (drag && suffix === 'Down') capture(ev)
      if (touch) return pointer(touch, ev, svg)
      // Give a mouse-only illustration touch support without dispatching a
      // second synthetic mouse-down after a tap.
      if (mouse && ev.pointerType !== 'mouse') {
        if (suffix === 'Down') ev.preventDefault()
        return pointer(mouse, ev, svg)
      }
    }
  }
  if (drag) attrs.onPointercancel ??= (ev: PointerEvent) => {
    const end = handler(p.onPointerUp) ?? handler(p.onMouseUp)
    if (end) pointer(end, ev, svg)
  }
  return attrs
}
