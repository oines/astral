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
    expect(onChange.mock.calls[1]![0]).toEqual({ target, currentTarget: target })
  })

  it('keeps one-column grids stacked and announces slider units', async () => {
    const html = await markup(el('Grid', { columns: 1 },
      el('Slider', { label: '保留量', value: 0, unit: ' 组', onChange: vi.fn() }), el('Text', {}, '说明')))
    expect(html).toContain('class="live-stack"')
    expect(html).not.toContain('live-grid')
    expect(html).toContain('aria-valuetext="0 组"')
  })

  it('restores actual native fields when an event transaction fails', () => {
    const onChange = vi.fn(() => false)
    const field = child(el('Slider', { value: 1000, onChange }))
    const slider = (field.children as VNode[]).find(v => v.type === 'input')!
    const range = { value: '2000', valueAsNumber: 2000 }
    slider.props!.onInput({ currentTarget: range })
    expect(onChange).toHaveBeenCalledWith(2000)
    expect(range.value).toBe('1000')

    const checkbox = child(el('input', { type: 'checkbox', checked: true, onChange }))
    const box = { checked: false, ownerDocument: {} }
    checkbox.props!.onChange({ currentTarget: box })
    expect(box.checked).toBe(true)
    const dropdown = child(el('Select', { value: 'Yearly', options: ['Monthly', 'Yearly'], onChange }))
    const select = { selectedIndex: 0, value: '0' }
    dropdown.props!.onChange({ currentTarget: select })
    expect(onChange).toHaveBeenLastCalledWith('Monthly')
    expect(select.selectedIndex).toBe(1)
  })

  it('supports native option values and emits only reduced select fields', async () => {
    const onChange = vi.fn()
    const dropdown = child(el('select', { value: 2, onChange },
      el('option', { value: 1 }, 'A'), el('option', { value: 2 }, 'B')))
    const select = { selectedIndex: 0, value: '1', ownerDocument: {} }
    dropdown.props!.onChange({ currentTarget: select })
    const target = { value: '1', selectedIndex: 0 }
    expect(onChange.mock.calls[0]![0]).toEqual({ target, currentTarget: target })
    expect(select.selectedIndex).toBe(0)
    const html = await markup(el('textarea', { rows: 4, value: 'Notes', onInput: vi.fn() }))
    expect(html).toContain('<textarea')
    expect(html).toContain('rows="4"')
    expect(html).not.toContain('disabled')
  })

  it('does not forward browser events from buttons or actions', () => {
    const onClick = vi.fn()
    const event = { currentTarget: { ownerDocument: {} }, stopPropagation: vi.fn() }
    child(el('Button', { onClick })).props!.onClick(event)
    child(el('Box', { onClick })).props!.onClick(event)
    expect(onClick).toHaveBeenCalledTimes(2)
    for (const [data] of onClick.mock.calls) {
      expect(data).toMatchObject({ target: {}, currentTarget: {} })
      expect(data.currentTarget.ownerDocument).toBeUndefined()
      expect(data.stopPropagation).toBeUndefined()
    }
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

  it('isolates holes, invalid option records and nonnumeric range values without shifting selections', async () => {
    const options = Array(3)
    options[2] = 'C'
    const html = await markup(el('Stack', {},
      el('Select', { options, value: 'C' }),
      el('Tabs', { options, value: 2 }),
      el('Select', { options: [{ label: 'missing value' }] }),
      el('Select', { options: [{ label: ' ', value: 'hidden' }] }),
      el('Slider', { value: options[1] }),
      el('input', { type: 'range', value: NaN }),
      el('Select', { options: [0, false, { label: '请选择', value: '' }] }),
      el('Text', {}, 'Still visible')))
    expect(html.match(/live-unavailable/g)).toHaveLength(6)
    expect(html.match(/<option/g)).toHaveLength(3)
    expect(html).toContain('请选择')
    expect(html).toContain('Still visible')
    expect(html).not.toContain('type="range"')
    const change = vi.fn()
    const field = child(el('input', { type: 'range', value: 42, onChange: change }))
    const target = { valueAsNumber: NaN, value: '' }
    field.props!.onInput({ currentTarget: target })
    expect(target.value).toBe('42')
    expect(change).not.toHaveBeenCalled()
  })

  it('keeps successful siblings and local keys while replacing a broken display unit', async () => {
    const broken = { ...el('Chart', { data: [2, NaN, 8] }), key: 'growth' }
    const fallback = vi.fn((reason: string) => h('em', 'Unavailable ' + reason))
    const tree = el('Stack', {}, el('Stat', { label: '本金', value: 1000 }), broken,
      el('Table', { columns: ['rate'], rows: [[Infinity]] }),
      el('Stat', { value: NaN }),
      el('#unavailable', { reason: 'format' }),
      el('svg', {}, el('g', {}, el('#unavailable', { reason: 'geometry' }))),
      el('Text', {}, 'After'))
    const html = await markup(tree, { id: 'demo', fallback })
    expect(fallback.mock.calls.flat()).toEqual(['chart', 'table', 'stat', 'format', 'geometry'])
    expect(html).toContain('1000')
    expect(html).toContain('Unavailable chart')
    expect(html).toContain('After')
    expect(html).not.toMatch(/NaN|Infinity|polyline|<svg/)
    expect(child(broken).key).toBe('growth')
    expect(() => child(el('Stack', {}, broken, el('script')))).toThrow()
    expect(() => child(el('Stack', {}, broken, el('Chart', { data: Array(3000).fill(1) })))).toThrow(RangeError)
  })

  it('does not replace a missing named numeric series with a different metric', async () => {
    const html = await markup(el('Chart', { y: 'earnings', data: [{ value: 999 }] }))
    expect(html).toContain('live-unavailable')
    expect(html).not.toContain('999')
    const valid = await markup(el('Chart', { type: 'area', data: [{ name: 'Jan', value: 1 }, { name: 'Feb', value: -2 }] }))
    expect(valid).toContain('<polygon')
    expect(valid).toContain('Feb · -2')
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
      expect(move.mock.calls[0]![0]).toMatchObject({ x: 21, y: 12, clientX: 42, clientY: 24 })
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

  it('preserves a fixed SVG viewport independently of its viewBox', async () => {
    const html = await markup(el('svg', { width: 230, height: 86, viewBox: '0 0 460 172' }))
    expect(html).toContain('viewBox="0 0 460 172"')
    expect(html).toContain('live-sized')
    expect(html).toContain('aspect-ratio:230 / 86')
    const inline = await markup(el('svg', { style: { width: '230px', height: 86, maxWidth: 210 } }))
    expect(inline).toContain('viewBox="0 0 230 86"')
    expect(inline).toContain('max-width:min(100%, 210px)')
    expect(await markup(el('svg', { width: '100%', viewBox: '0 0 460 172' }))).not.toContain('live-sized')
  })

  it('supports bounded common JSX layout, typography and native table semantics', async () => {
    const html = await markup(el('section', { style: {
      display: 'grid', gridTemplateColumns: 'repeat(2, minmax(0, 1fr))', width: '100%',
      padding: '8px 12px', marginTop: 4, gap: '1rem', border: '1px solid var(--line)',
      background: 'linear-gradient(90deg, #fff 0%, rgba(1,2,3,.25) 100%)',
    } }, el('article', {}, el('strong', { style: { fontSize: '17px' } }, 'Phase')),
    el('table', {}, el('tbody', {}, el('tr', {}, el('th', { scope: 'row' }, 'Week'), el('td', { colSpan: 2 }, '1')))),
    el('progress', { value: 25, max: 100 })))
    expect(html).toContain('grid-template-columns:repeat(2,minmax(0,1fr))')
    expect(html).toContain('background:linear-gradient(90deg, #fff 0%, rgba(1,2,3,.25) 100%)')
    expect(html).toContain('padding:8px 12px')
    expect(html).toContain('margin-top:4px')
    expect(html).toContain('border:1px solid var(--line)')
    expect(html).toContain('font-size:17px')
    expect(html).toContain('scope="row"')
    expect(html).toContain('colspan="2"')
    expect(html).toContain('<progress')
  })

  it('rejects CSS resource references, layout escapes and unbounded repeats', async () => {
    const html = await markup(el('div', { style: {
      background: 'linear-gradient(red, url(https://invalid))', border: '1px solid var(--unknown)',
      padding: '8px; position: fixed', color: 'var(--accent, url(invalid))', margin: '-200px',
      width: '9999999px', position: 'absolute', animation: 'infinite', zIndex: 1000,
      gridTemplateColumns: 'repeat(100000, repeat(1000, 1fr))', transition: 'all .2s',
    } }))
    expect(html).not.toMatch(/invalid|unknown|fixed|margin|width|absolute|infinite|z-index|repeat|transition/)
    const many = Object.fromEntries(Array.from({ length: 65 }, (_, i) => [i, 1]))
    expect(() => child(el('Box', { style: many }))).toThrow(RangeError)
  })

  it('accepts SVG presentation aliases without yielding arbitrary CSS or external paint', async () => {
    const html = await markup(el('svg', { viewbox: '0 0 120 40', role: 'img' },
      el('path', { d: 'M0 0 L10 10', style: { strokeLinecap: 'round', strokeDasharray: '5 3', pointerEvents: 'none' } }),
      el('text', { style: { fontFamily: 'monospace', textAnchor: 'middle', fill: 'url(https://invalid)' } }, 'A')))
    expect(html).toContain('viewBox="0 0 120 40"')
    expect(html).toContain('stroke-linecap="round"')
    expect(html).toContain('stroke-dasharray="5 3"')
    expect(html).toContain('pointer-events="none"')
    expect(html).toContain('font-family="monospace"')
    expect(html).not.toContain('invalid')
  })

  it('keeps inline icons and nested SVG viewports at their authored size', async () => {
    const icon = el('svg', { width: 18, height: 18 }, el('circle', { cx: 9, cy: 9, r: 8 }))
    const html = await markup(el('Row', {}, icon, el('svg', { viewBox: '0 0 200 60' }, icon)))
    expect(html.match(/live-icon/g)).toHaveLength(1)
    expect(html.match(/live-drawing/g)).toHaveLength(1)
    expect(html.match(/viewBox="0 0 18 18"/g)).toHaveLength(2)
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
    for (const tag of ['iframe', 'script', 'object', 'a', 'style']) expect(() => child(el(tag))).toThrow()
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
