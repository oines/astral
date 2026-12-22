import { cloneVNode, h, isVNode, type VNodeChild } from 'vue'
import type { LiveChild, LiveNode, RenderImage } from '../ir'
import catalog from '../components/catalog.json'
import { control } from '../components/controls'
import { chart, table } from '../components/data'
import { layout } from '../components/layout'
import { draw } from './svg'
import { DisplayError, text, type Props } from './values'
import './style.css'

export interface RenderOptions {
  id: string
  image?: RenderImage
  fallback?: (reason: string) => VNodeChild
}

const controls = new Set(['Slider', 'Switch', 'Checkbox', 'Button', 'Input', 'Select', 'Tabs', 'button', 'input', 'textarea', 'select'])

// Enforce the same component prop surface presented to the model. HTML aliases
// and SVG tags are handled by separate positive lists in the render functions.
function componentProps(type: string, props: Props): Props {
  if (!Object.hasOwn(catalog, type)) return props
  const filtered: Record<string, unknown> = {}
  const names: string[] = catalog[type as keyof typeof catalog]
  for (const name of names) if (Object.hasOwn(props, name)) filtered[name] = props[name]
  for (const key of Object.keys(props)) {
    if (key === 'style' || key === 'aria-label' || key === 'aria-pressed' || key === 'tabIndex' ||
      (type === 'Button' && key === 'type') || /^on[A-Z]/.test(key)) filtered[key] = props[key]
  }
  return filtered
}

export function renderTree(children: readonly LiveChild[], options: RenderOptions): VNodeChild {
  // Array-backed components can expand a single source node into many elements.
  // Share their allowance across this entire answer block.
  let remaining = 4096
  let characters = 262144
  let diagram = 0
  const motion = { remaining: 16 }
  function reserve(count: number, length = 0) {
    remaining -= count
    characters -= length
    if (remaining < 0 || characters < 0) throw new RangeError('Too many rendered items')
  }
  function unit(node: LiveNode, inForm: boolean): VNodeChild {
    const tag = node.type
    const p = componentProps(tag, node.props)
    switch (tag) {
      case 'svg': return draw(node, options.id + '-' + diagram++ + '-', options.image, motion)
      case 'img':
      case 'Image': {
        const alt = text(p.alt)
        return options.image?.(text(p.src), alt, p.fit === 'cover' ? 'cover' : 'contain') ?? alt
      }
      case 'Table': return table(p, reserve)
      case 'Chart': return chart(p, reserve)
      default: {
        if (tag === 'form' && inForm) throw new TypeError('Nested forms are not supported')
        const content = node.children.map(child => render(child, inForm || tag === 'form'))
        return controls.has(tag) ? control(tag, p, content, reserve, inForm) : layout(tag, p, content)
      }
    }
  }
  function unavailable(reason: string) {
    return h('span', { class: 'live-unavailable' }, [options.fallback?.(reason) ?? '—'])
  }
  function render(node: LiveChild, inForm: boolean): VNodeChild {
    if (typeof node === 'string') return node
    let result: VNodeChild
    try {
      result = node.type === '#unavailable' ? unavailable(text(node.props.reason)) : unit(node, inForm)
    } catch (error) {
      if (!(error instanceof DisplayError)) throw error
      result = unavailable(error.message)
    }
    return node.key !== undefined && isVNode(result) ? cloneVNode(result, { key: node.key }) : result
  }
  return h('div', { class: 'astral-live' }, children.map(child => render(child, false)))
}
