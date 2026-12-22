import { cloneVNode, h, isVNode, type VNodeChild } from 'vue'
import type { LiveChild, RenderImage } from '../ir'
import catalog from '../components/catalog.json'
import { control } from '../components/controls'
import { chart, table } from '../components/data'
import { layout } from '../components/layout'
import { draw } from './svg'
import { text, type Props } from './values'
import './style.css'

export interface RenderOptions {
  id: string
  image?: RenderImage
}

const controls = new Set(['Slider', 'Switch', 'Checkbox', 'Button', 'Input', 'Select', 'Tabs', 'button', 'input'])

// Enforce the same component prop surface presented to the model. HTML aliases
// and SVG tags are handled by separate positive lists in the render functions.
function componentProps(type: string, props: Props): Props {
  if (!Object.hasOwn(catalog, type)) return props
  const filtered: Record<string, unknown> = {}
  const names: string[] = catalog[type as keyof typeof catalog]
  for (const name of names) if (props[name] !== undefined) filtered[name] = props[name]
  for (const key of ['style', 'aria-label', 'onClick']) if (props[key] !== undefined) filtered[key] = props[key]
  return filtered
}

export function renderTree(children: readonly LiveChild[], options: RenderOptions): VNodeChild {
  // Array-backed components can expand a single source node into many elements.
  // Share their allowance across this entire answer block.
  let remaining = 4096
  let characters = 262144
  let diagram = 0
  function reserve(count: number, length = 0) {
    remaining -= count
    characters -= length
    if (remaining < 0 || characters < 0) throw new RangeError('Too many rendered items')
  }
  function render(node: LiveChild): VNodeChild {
    if (typeof node === 'string') return node
    const tag = node.type
    const p = componentProps(tag, node.props)
    let result: VNodeChild
    switch (tag) {
      case 'svg': return draw(node, options.id + '-' + diagram++ + '-', options.image)
      case 'img':
      case 'Image': {
        const alt = text(p.alt)
        result = options.image?.(text(p.src), alt, p.fit === 'cover' ? 'cover' : 'contain') ?? alt
        break
      }
      case 'Table': result = table(p, reserve); break
      case 'Chart': result = chart(p, reserve); break
      default: {
        const content = node.children.map(render)
        result = controls.has(tag) ? control(tag, p, content, reserve) : layout(tag, p, content)
      }
    }
    return node.key !== undefined && isVNode(result) ? cloneVNode(result, { key: node.key }) : result
  }
  return h('div', { class: 'astral-live' }, children.map(render))
}
