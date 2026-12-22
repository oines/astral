import { h, type VNodeChild } from 'vue'
import { appearance } from '../renderer/style'
import { clamp, color, DisplayError, finite, handler, text, type Props } from '../renderer/values'

const elements = new Set((
  'span b i strong em small code sub sup br kbd mark u s del ins pre blockquote ' +
  'div p section article aside header footer figure figcaption ul ol li dl dt dd label h1 h2 h3 h4 h5 h6 ' +
  'table thead tbody tfoot caption tr th td fieldset legend output progress meter details summary'
).split(' '))

function attributes(tag: string, p: Props) {
  if (tag === 'td' || tag === 'th') {
    return {
      colspan: Math.floor(clamp(p.colSpan ?? p.colspan, 1, 32, 1)),
      rowspan: Math.floor(clamp(p.rowSpan ?? p.rowspan, 1, 128, 1)),
      scope: p.scope === 'row' || p.scope === 'col' ? p.scope : undefined,
    }
  }
  if (tag === 'progress' || tag === 'meter') {
    return { value: finite(p.value), min: finite(p.min), max: finite(p.max) }
  }
  if (tag === 'details') return { open: p.open === true }
}

export function layout(tag: string, p: Props, children: VNodeChild[]) {
  const style = appearance(p)
  if (tag === 'Divider' || tag === 'hr') return h('hr', { class: 'separator', style })
  if (tag === 'Stat') {
    if (typeof p.value === 'number' && !Number.isFinite(p.value)) throw new DisplayError('stat')
    return h('div', { class: 'live-stat', style }, [
      h('span', { class: 'muted' }, text(p.label)),
      h('div', { class: 'live-number', style: { color: color(p.color) } }, [
        text(p.value), p.unit ? h('span', { class: 'live-unit' }, text(p.unit)) : null,
      ]),
    ])
  }
  if (tag === 'option') {
    const label = children.filter(child => typeof child === 'string').join('')
    return h('option', { value: text(p.value ?? label), disabled: !!p.disabled }, label)
  }
  let element = 'div'
  let cls = ''
  switch (tag) {
    case 'Stack': cls = 'live-stack'; break
    case 'Box': cls = 'live-stack live-box'; break
    case 'Row': cls = 'live-row'; break
    case 'Grid': {
      const columns = Math.floor(clamp(p.columns, 1, 12, 2))
      // Only multi-column grids should reflow at narrow widths.
      cls = columns === 1 ? 'live-stack' : 'live-grid'
      if (columns > 1) style.gridTemplateColumns ??= 'repeat(' + columns + ', minmax(0, 1fr))'
      break
    }
    case 'Text': element = 'span'; break
    case 'Heading': element = 'h' + Math.floor(clamp(p.level, 1, 4, 3)); break
    default:
      if (!elements.has(tag)) throw new TypeError('Unsupported element')
      element = tag
  }
  if (tag !== 'Grid' && (style.display === 'grid' || style.display === 'inline-grid')) cls = cls ? cls + ' live-grid' : 'live-grid'
  const click = handler(p.onClick)
  const view = h(element, {
    ...attributes(tag, p), style, class: cls || undefined,
    'aria-label': text(p['aria-label']) || undefined,
    title: text(p.title) || undefined,
    ...click && {
      role: 'button', tabindex: 0,
      onClick: (ev: Event) => { ev.stopPropagation(); click() },
      onKeydown: (ev: KeyboardEvent) => {
        if (ev.target !== ev.currentTarget || (ev.key !== 'Enter' && ev.key !== ' ')) return
        ev.preventDefault()
        click()
      },
    },
  }, children)
  return tag === 'table' ? h('div', { class: 'live-table' }, [view]) : view
}
