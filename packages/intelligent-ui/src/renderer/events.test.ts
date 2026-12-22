import { createSSRApp, type VNode } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { LiveNode } from '../ir'
import { renderTree } from './index'

const el = (type: string, props: LiveNode['props'], ...children: LiveNode[]): LiveNode => ({ type, props, children })
function root(node: LiveNode) {
  const tree = renderTree([node], { id: 'event' }) as VNode
  return (tree.children as VNode[])[0]!
}

describe('scope of local interactions', () => {
  it('allows local submission without transmitting form attributes or enabling host submission', async () => {
    const submit = vi.fn()
    const target = { ownerDocument: {}, elements: ['private'] }
    const form = el('form', { action: 'https://invalid', method: 'post', target: '_blank', onSubmit: submit },
      el('button', { formAction: 'https://invalid', form: 'host' }),
      el('Button', { type: 'button', onClick: vi.fn() }),
      el('input', { type: 'submit', value: '提交' }))
    const view = root(form)
    const children = view.children as VNode[]
    expect(children.map(button => button.props?.type)).toEqual(['submit', 'button', 'submit'])
    expect(children[0]?.props?.disabled).toBe(false)
    const html = await renderToString(createSSRApp(() => view))
    expect(html).toContain('<form')
    expect(html).not.toMatch(/invalid|action=|target=|method=|form="host"/i)
    const ev = { currentTarget: target, target, type: 'submit', preventDefault: vi.fn(), stopPropagation: vi.fn() }
    view.props!.onSubmit(ev)
    expect(ev.preventDefault).toHaveBeenCalledOnce()
    expect(ev.stopPropagation).toHaveBeenCalledOnce()
    expect(submit.mock.calls[0]![0]).toEqual({ type: 'submit', target: {}, currentTarget: {} })
    root(el('form', {})).props!.onSubmit(ev)
    expect(ev.preventDefault).toHaveBeenCalledTimes(2)
    expect(root(el('button', { type: 'submit' })).props!.type).toBe('button')
    expect(() => root(el('form', {}, form))).toThrow(TypeError)
  })

  it('uses local focused keys, ignores composition, and activates a custom button once', () => {
    const key = vi.fn(), click = vi.fn()
    const box = root(el('Box', { onKeyDown: key, onClick: click }))
    expect(box.props!.tabindex).toBe(0)
    const target = { ownerDocument: {}, composing: false }
    const ev = { currentTarget: target, target, key: 'Enter', type: 'keydown', preventDefault: vi.fn(), stopPropagation: vi.fn() }
    for (const override of [{ isComposing: true }, { keyCode: 229 }, { target: {} }]) box.props!.onKeydown({ ...ev, ...override })
    expect(key).not.toHaveBeenCalled()
    box.props!.onKeydown(ev)
    box.props!.onKeydown({ ...ev, key: ' ' })
    box.props!.onKeydown({ ...ev, key: ' ', repeat: true })
    box.props!.onKeydown({ ...ev, key: 'ArrowLeft', code: 'ArrowLeft', shiftKey: true })
    expect(click).toHaveBeenCalledTimes(2)
    expect(key.mock.calls.at(-1)![0]).toMatchObject({ key: 'ArrowLeft', code: 'ArrowLeft', shiftKey: true })
    expect(ev.preventDefault).toHaveBeenCalledTimes(3)
    expect(root(el('div', {})).props?.tabindex).toBeUndefined()
  })

  it('provides focus values and lazy plain bounds without exposing the native target', () => {
    const focus = vi.fn(), blur = vi.fn()
    const input = root(el('Input', { onFocus: focus, onBlur: blur, onChange: vi.fn() }))
    const rect = { x: 1, y: 2, left: 1, top: 2, bottom: 14, right: 42, width: 41, height: 12 }
    const target = { value: 'A', getBoundingClientRect: vi.fn(() => ({ ...rect, toJSON: vi.fn() })), ownerDocument: {} }
    const ev = { target, currentTarget: target, relatedTarget: {}, preventDefault: vi.fn(), stopPropagation: vi.fn() }
    input.props!.onFocus(ev)
    input.props!.onBlur(ev)
    const [data, actions, bounds] = focus.mock.calls[0]!
    expect(data.target.value).toBe('A')
    expect(data.currentTarget.ownerDocument).toBeUndefined()
    expect(data.relatedTarget).toBeUndefined()
    expect(data.preventDefault).toBeUndefined()
    expect(blur.mock.calls[0]![0]).toEqual(data)
    expect(target.getBoundingClientRect).not.toHaveBeenCalled()
    expect(bounds()).toEqual(rect)
    actions.preventDefault()
    actions.stopPropagation()
    expect(ev.preventDefault).toHaveBeenCalledOnce()
    expect(ev.stopPropagation).toHaveBeenCalledOnce()
  })

  it('captures a touch drag for mouse handlers and releases the gesture on cancel', () => {
    const start = vi.fn(), move = vi.fn(), end = vi.fn()
    const view = root(el('div', { onMouseDown: start, onMouseMove: move, onMouseUp: end }))
    const target = { hasPointerCapture: () => false, setPointerCapture: vi.fn(), ownerDocument: {} }
    const ev = { currentTarget: target, pointerType: 'touch', pointerId: 7, offsetX: 5, offsetY: 9, clientX: 25, clientY: 57, preventDefault: vi.fn() }
    view.props!.onPointerdown(ev)
    expect(target.setPointerCapture).toHaveBeenCalledWith(7)
    expect(ev.preventDefault).toHaveBeenCalledOnce()
    view.props!.onPointermove(ev)
    view.props!.onPointercancel(ev)
    expect(start).toHaveBeenCalledOnce()
    expect(move.mock.calls[0]![0]).toMatchObject({ x: 5, y: 9, clientX: 25, clientY: 57, pointerType: 'touch' })
    expect(end).toHaveBeenCalledOnce()
    view.props!.onPointermove({ ...ev, pointerType: 'mouse' })
    view.props!.onMousemove(ev)
    expect(move).toHaveBeenCalledTimes(2)
  })
})
