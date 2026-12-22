import { createSSRApp, h, type VNode } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { LiveChild, LiveNode } from '../ir'
import { Compiler } from '../compiler'
import { Program } from '../program'
import { renderTree, type RenderOptions } from './index'
import catalog from '../components/catalog.json'

function el(type: string, props: LiveNode['props'] = {}, ...children: LiveChild[]): LiveNode {
  return { type, props, children }
}

function markup(node: LiveNode, options: RenderOptions = { id: 'example' }) {
  return renderToString(createSSRApp(() => renderTree([node], options)))
}

function child(node: LiveNode): VNode {
  const wrapper = renderTree([node], { id: 'example' }) as VNode
  return (wrapper.children as VNode[])[0]!
}

describe('interactive JSX controls', () => {
  it('renders every prompt component, with local values and accessible labels', async () => {
    const props = { value: 3, checked: true, label: 'setting', options: ['A', 'B'], columns: ['name'], rows: [['Ada']], data: [1, 2, 3], onChange: vi.fn() }
    const tree = el('Stack', {}, ...Object.keys(catalog).map(tag => el(tag, props, 'visible')))
    const html = await markup(tree)
    expect(html).toContain('type="range"')
    expect(html).toContain('role="switch"')
    expect(html).toContain('<select')
    expect(html).toContain('aria-label="setting"')
    expect(html).toContain('<polyline')
    expect(html).toContain('<td>Ada</td>')
  })

  it('passes plain slider values or a reduced input target without DOM event access', () => {
    const onChange = vi.fn()
    const event = { currentTarget: { value: '8', valueAsNumber: 8, checked: false, ownerDocument: {} } }
    child(el('Slider', { onChange })).props!.onInput(event)
    child(el('input', { type: 'range', onChange })).props!.onInput(event)
    expect(onChange.mock.calls[0]).toEqual([8])
    const target = { value: '8', valueAsNumber: 8, checked: false }
    expect(onChange.mock.calls[1]).toEqual([{ target, currentTarget: target }])
  })

  it('keeps one-column grids stacked and announces slider units', async () => {
    const html = await markup(el('Grid', { columns: 1 },
      el('Slider', { label: '保留量', value: 0, unit: ' 组', onChange: vi.fn() }), el('Text', {}, '说明')))
    expect(html).toContain('class="live-stack"')
    expect(html).not.toContain('live-grid')
    expect(html).toContain('aria-valuetext="0 组"')
  })

  it('does not forward browser events from buttons or actions', () => {
    const onClick = vi.fn()
    const event = { currentTarget: { ownerDocument: {} }, stopPropagation: vi.fn() }
    child(el('Button', { onClick })).props!.onClick(event)
    child(el('Box', { onClick })).props!.onClick(event)
    expect(onClick.mock.calls).toEqual([[], []])
  })

  it('accepts object records and scales scatter coordinates by value', async () => {
    const table = await markup(el('Table', { columns: ['day', 'total'], rows: [{day: 'Thu', total: 2}] }))
    expect(table).toContain('<td>Thu</td><td>2</td>')
    const chart = await markup(el('Chart', { type: 'scatter', data: [[0, 2], [1, 3], [20, 4]] }))
    const xs = [...chart.matchAll(/cx="([^"]+)"/g)].map(match => Number(match[1]))
    expect(xs).toHaveLength(3)
    expect((xs[1]! - xs[0]!) / (xs[2]! - xs[0]!)).toBeCloseTo(.05)
    expect(chart).not.toContain('polyline')
  })

  it('bounds data-driven expansion cumulatively across the surface', () => {
    const rows = Array(200).fill([])
    const table = el('Table', { columns: Array(12).fill('x'), rows })
    expect(() => child(el('Stack', {}, table, table))).toThrow(RangeError)
    expect(() => child(el('Table', { columns: Array(100).fill('x'), rows: [{ x: 'a'.repeat(4096) }] }))).toThrow(RangeError)
    expect(() => child(el('Select', { options: Array(500).fill('x') }))).toThrow(RangeError)
  })
})

describe('interactive JSX presentation boundary', () => {
  it('dispatches viewBox coordinates instead of exposing native SVG events', () => {
    vi.stubGlobal('DOMPoint', class {
      constructor(readonly x: number, readonly y: number) {}
      matrixTransform(scale: number) { return { x: this.x / scale, y: this.y / scale } }
    })
    try {
      const move = vi.fn()
      const svg = child(el('svg', {}, el('rect', { onPointerDown: move, onPointerMove: move })))
      const rect = (svg.children as VNode[])[0]!
      const target = {
        ownerSVGElement: { getScreenCTM: () => ({ inverse: () => 2 }) },
        setPointerCapture: vi.fn(), hasPointerCapture: () => false,
      }
      rect.props!.onPointerdown({ currentTarget: target, pointerId: 40, clientX: 42, clientY: 24 })
      expect(target.setPointerCapture).toHaveBeenCalledWith(40)
      expect(move.mock.calls).toEqual([[{ x: 21, y: 12 }]])
    } finally { vi.unstubAllGlobals() }
  })

  it('keeps keyboard selection while an incomplete drawing gains more nodes', () => {
    const compiler = new Compiler()
    const changed = vi.fn()
    const program = new Program(changed)
    const partial = 'const [n,setN] = useState(1)\n<svg viewBox="0 0 400 48"><g onClick={() => setN(3)}><text>{n}</text></g>'
    const initial = program.render(compiler.update(partial, true)!)
    const group = (child(initial[0] as LiveNode).children as VNode[])[0]!
    expect(group.props?.tabindex).toBe(0)
    const keydown = { key: 'Enter', preventDefault: vi.fn(), stopPropagation: vi.fn() }
    group.props!.onKeydown(keydown)
    expect(keydown.preventDefault).toHaveBeenCalled()
    expect(changed).toHaveBeenCalledWith(false)
    const complete = compiler.update(partial + '<rect width={n * 60} height={24} /></svg>', false)!
    const updated = program.render(complete)
    const nodes = child(updated[0] as LiveNode).children as VNode[]
    expect(nodes[1]?.props?.width).toBe(180)
  })

  it('allows geometry and namespaced internal SVG paint references', async () => {
    const tree = el('svg', { viewBox: '0 0 100 100' },
      el('defs', {}, el('linearGradient', { id: 'gradient' }, el('stop', { offset: '10%', stopColor: '#03a' }))),
      el('g', { transform: 'translate(5,8)' }, el('path', { d: 'M0 0 L10 20', strokeWidth: 2, stroke: 'url(#gradient)' })),
      el('text', { fontSize: 16, x: 10, y: 20, fill: 'muted' }, 'phase'))
    const html = await markup(el('Row', {}, tree, tree))
    expect(html).toContain('id="example-0-gradient"')
    expect(html).toContain('stroke="url(#example-1-gradient)"')
    expect(html).toContain('stroke-width="2"')
    expect(html).toContain('fill="var(--muted)"')
    expect(html).toContain('stop-color="#03a"')
    expect(html).toContain('transform="translate(5,8)"')
  })

  it('allows image loading only through the host image callback', async () => {
    const src = 'https://cdn.invalid/pic.jpg'
    const tree = el('Stack', {}, el('Image', { src, alt: 'A' }), el('img', { src }), el('svg', {},
      el('image', { href: src, onload: 'not allowed', x: 12, y: 9, width: 20, height: 25 })))
    expect(await markup(tree)).not.toContain('cdn.invalid')
    const image = vi.fn<NonNullable<RenderOptions['image']>>((url, alt, fit, attrs) => attrs ? h('image', { href: url, ...attrs }) : h('img', { src: url, alt, style: { objectFit: fit } }))
    const html = await markup(tree, { id: 'safe', image })
    expect(image).toHaveBeenCalledTimes(3)
    expect(html).toContain('href="https://cdn.invalid/pic.jpg"')
    expect(html).toContain('width="20"')
    expect(html).not.toContain('onload')
  })

  it('blocks active elements, raw HTML, remote SVG resources and arbitrary styles', async () => {
    for (const tag of ['iframe', 'script', 'object', 'a', 'style', 'form']) expect(() => child(el(tag))).toThrow()
    for (const tag of ['foreignObject', 'script', 'style', 'use', 'animate', 'filter']) {
      expect(() => child(el('svg', {}, el(tag)))).toThrow()
    }
    const untrusted = {
      href: 'https://invalid', fill: 'url(https://invalid)', stroke: 'url(javascript:invalid)', clipPath: 'url(//invalid)',
      style: { background: 'url(https://invalid)', position: 'fixed', filter: 'url(invalid)', color: 'var(--invalid)' },
      innerHTML: '<input>', onclick: 'invalid', onClick: 'invalid', class: 'invalid',
    }
    const html = await markup(el('Box', untrusted,
      el('input', {type: 'file', ...untrusted}),
      el('svg', {}, el('rect', untrusted)), '<b>literal</b>'))
    expect(html).not.toMatch(/invalid|fixed|type="file"|<b>/)
    expect(html).toContain('&lt;b&gt;literal&lt;/b&gt;')
  })
})
