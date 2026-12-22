import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { describe, expect, it, vi } from 'vitest'
import type { LiveNode } from '../ir'
import { renderTree } from './index'

function illustration(props: LiveNode['props'], type = 'animate', parent = 'circle'): LiveNode {
  const child = { type, props, children: [] }
  return { type: 'svg', props: {}, children: [{ type: parent, props: { r: 2 }, children: [child] }] }
}
const render = (...nodes: LiveNode[]) => renderTree(nodes, { id: 'test' })
const markup = (...nodes: LiveNode[]) => renderToString(createSSRApp(() => render(...nodes)))
const scalar = { attributeName: 'cx', from: '1', to: 30, dur: '1.5s' }

describe('bounded SVG motion', () => {
  it('rebuilds only numeric frames, local timing and finite repeats', async () => {
    const html = await markup(
      illustration({ ...scalar, repeatCount: 'indefinite', begin: 'other.click', onBegin: vi.fn(), style: { fill: 'red' } }),
      illustration({ type: 'rotate', values: '0, 12, 12; 360 12 12', dur: '4000ms', repeatCount: 100 }, 'animateTransform', 'g'),
    )
    expect(html).toContain('<animate ')
    expect(html).toContain('values="1;30"')
    expect(html).toContain('dur="1500ms"')
    expect(html).toContain('repeatCount="3"')
    expect(html).toContain('begin="indefinite"')
    expect(html).toContain('<animateTransform')
    expect(html).toContain('values="0 12 12;360 12 12"')
    expect(html).toContain('repeatCount="2"')
    expect(html).not.toMatch(/other.click|red|onBegin|repeatCount="indefinite"/)
  })

  it('denies external targets, non-numeric attributes and animations inside definitions', () => {
    for (const override of [{ href: '#outside' }, { xlinkHref: 'https://invalid' }, { attributeName: 'href' }, { attributeName: 'fill' }]) {
      expect(() => render(illustration({ ...scalar, ...override }))).toThrow(TypeError)
    }
    expect(() => render(illustration(scalar, 'animate', 'defs'))).toThrow(TypeError)
    expect(() => render(illustration({ type: 'matrix' }, 'animateTransform'))).toThrow(TypeError)
    expect(() => render(...Array(17).fill(illustration(scalar)))).toThrow(RangeError)
  })

  it('keeps shapes static on malformed or excessive timing and geometry', async () => {
    const html = await markup(...[
      { dur: '0.01s' }, { dur: '9min' }, { values: '1;url(#other)' }, { values: '1;2 3' },
      { values: '1;999999' }, { attributeName: 'opacity', values: '0;1;0;1', dur: '300ms' },
    ].map(opts => illustration({ ...scalar, ...opts })))
    expect(html.match(/<circle/g)).toHaveLength(6)
    expect(html).not.toContain('<animate')
  })

  it('respects reduced motion before mounting', async () => {
    vi.stubGlobal('window', { matchMedia: () => ({ matches: true }) })
    try {
      const html = await markup(illustration(scalar))
      expect(html).toContain('<circle')
      expect(html).not.toContain('<animate')
    } finally { vi.unstubAllGlobals() }
  })
})
