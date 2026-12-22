import { h, type CSSProperties, type VNodeChild } from 'vue'
import { clamp, color, handler, numberStyle, record, text, type Props } from '../renderer/values'

const inline = new Set(['span', 'b', 'i', 'strong', 'em', 'small', 'code', 'sub', 'sup', 'br'])
const blocks = new Set(['div', 'p', 'section', 'ul', 'ol', 'li', 'label', 'h1', 'h2', 'h3', 'h4'])
const alignments = ['start', 'end', 'center', 'stretch', 'baseline', 'flex-start', 'flex-end'] as const
const positions = ['start', 'end', 'center', 'space-between', 'space-around', 'space-evenly', 'flex-start', 'flex-end'] as const

function choice<T extends string>(value: unknown, choices: readonly T[]): T | undefined {
  return choices.find(s => s === value)
}

function appearance(p: Props) {
  const style = record(p.style)
  // Explicitly build presentation properties. Generated styles cannot affect
  // stacking, place overlay elements, select DOM nodes or load resources.
  const size = p.size ?? style.fontSize
  const weight = p.weight ?? style.fontWeight
  const css: CSSProperties = {
    color: color(p.color ?? style.color),
    backgroundColor: color(p.background ?? style.backgroundColor ?? style.background),
    fontSize: size === 'sm' ? '13px' : size === 'lg' ? '18px' : numberStyle(size, 11, 36),
    fontWeight: weight === 'bold' ? 600 : weight === 'medium' ? 500 : weight === undefined ? undefined : clamp(weight, 300, 800, 400),
    borderRadius: numberStyle(style.borderRadius),
    textAlign: choice(style.textAlign, ['start', 'center', 'end', 'left', 'right'] as const),
    display: choice(style.display, ['block', 'inline', 'flex', 'inline-flex'] as const),
    flexDirection: choice(style.flexDirection, ['row', 'column'] as const),
    flexWrap: p.wrap === false ? 'nowrap' : choice(style.flexWrap, ['wrap', 'nowrap'] as const),
    alignItems: choice(p.align ?? style.alignItems, alignments),
    justifyContent: choice(p.justify ?? style.justifyContent, positions),
    padding: numberStyle(p.padding ?? style.padding),
    gap: numberStyle(p.gap ?? style.gap),
  }
  return css
}

export function layout(tag: string, p: Props, children: VNodeChild[]) {
  if (tag === 'Divider' || tag === 'hr') return h('hr', { class: 'separator' })
  if (tag === 'Stat') {
    return h('div', { class: 'live-stat' }, [
      h('span', { class: 'muted' }, text(p.label)),
      h('div', { class: 'live-number', style: { color: color(p.color) } }, [
        text(p.value), p.unit ? h('span', { class: 'live-unit' }, text(p.unit)) : null,
      ]),
    ])
  }
  let element = 'div'
  const style = appearance(p)
  let cls = ''
  switch (tag) {
    case 'Stack': cls = 'live-stack'; break
    case 'Box': cls = 'live-stack live-box'; break
    case 'Row': cls = 'live-row'; break
    case 'Grid': {
      const columns = Math.floor(clamp(p.columns, 1, 12, 2))
      // Only multi-column grids should reflow at narrow widths.
      cls = columns === 1 ? 'live-stack' : 'live-grid'
      if (columns > 1) style.gridTemplateColumns = 'repeat(' + columns + ', minmax(0, 1fr))'
      break
    }
    case 'Text': element = 'span'; break
    case 'Heading': element = 'h' + Math.floor(clamp(p.level, 1, 4, 3)); break
    default:
      if (!inline.has(tag) && !blocks.has(tag)) throw new TypeError('Unsupported element')
      element = tag
  }
  const click = handler(p.onClick)
  if (click) {
    return h(element, {
      style, class: cls, role: 'button', tabindex: 0, 'aria-label': text(p['aria-label']) || undefined,
      onClick: (ev: Event) => { ev.stopPropagation(); click() },
      onKeydown: (ev: KeyboardEvent) => {
        if (ev.target !== ev.currentTarget || (ev.key !== 'Enter' && ev.key !== ' ')) return
        ev.preventDefault()
        click()
      },
    }, children)
  }
  return h(element, { style, class: cls || undefined }, children)
}
