import { h, type VNodeChild } from 'vue'
import type { LiveNode, RenderImage } from '../ir'
import { color, finite, handler, record, text, type Props } from './values'

// Only inert shapes and local paint servers. No foreignObject, use, filters,
// style strings, animation attributes, external references or DOM event values.
const shapes = new Set('svg g rect circle ellipse line polyline polygon path text tspan title desc image'.split(' '))
const resources = new Set('defs clipPath linearGradient radialGradient marker stop'.split(' '))
const lengths = new Set('x y x1 y1 x2 y2 dx dy cx cy r rx ry fx fy fr width height refX refY markerWidth markerHeight stroke-width stroke-dashoffset font-size letter-spacing offset pathLength'.split(' '))
const keywords = new Set('text-anchor dominant-baseline alignment-baseline font-weight font-style stroke-linecap stroke-linejoin vector-effect fill-rule clip-rule preserveAspectRatio gradientUnits markerUnits orient clipPathUnits paint-order'.split(' '))
const paints = new Set('stroke fill color stop-color'.split(' '))
const urls = new Set('marker-start marker-mid marker-end clip-path'.split(' '))
const opacity = new Set('opacity fill-opacity stroke-opacity stop-opacity'.split(' '))
const kebab = new Set('fontWeight fontStyle strokeWidth strokeLinecap strokeLinejoin strokeDasharray strokeDashoffset fontSize fillOpacity strokeOpacity stopColor stopOpacity textAnchor dominantBaseline alignmentBaseline vectorEffect fillRule clipRule clipPath markerStart markerMid markerEnd letterSpacing paintOrder'.split(' '))
const idPattern = /^[a-zA-Z_][a-zA-Z0-9_.-]{0,79}$/
const fragment = /^url\(#([a-zA-Z_][a-zA-Z0-9_.-]{0,79})\)$/
const numericList = /^[\d.,+\- eE]+$/
const pointerEvents = ['onMouseEnter', 'onMouseLeave', 'onPointerDown', 'onPointerMove', 'onPointerUp'] as const
const styleKeys = ['color', 'fill', 'stroke', 'strokeWidth', 'opacity', 'fillOpacity', 'strokeOpacity', 'fontSize', 'fontWeight', 'textAnchor'] as const

function attr(name: string, value: unknown, scope: string, inDefinition: boolean) {
  if (lengths.has(name)) {
    if (typeof value === 'number' && Number.isFinite(value) && Math.abs(value) <= 1e6) return value
    if (typeof value === 'string' && value.length <= 24 && /^[-+]?\d*\.?\d+(?:e[+-]?\d{1,2})?(?:%|px|em)?$/i.test(value)) return value
    return
  }
  if (opacity.has(name)) return finite(value)
  const v = text(value)
  if (!v) return
  if (paints.has(name) || urls.has(name)) {
    const match = fragment.exec(v)
    if (match && !inDefinition) return 'url(#' + scope + match[1] + ')'
    if (paints.has(name)) return color(v)
    return
  }
  if (name === 'id' && idPattern.test(v)) return scope + v
  if (keywords.has(name) && /^[a-z0-9. -]{1,48}$/i.test(v)) return v
  if (name === 'd' && v.length <= 32768 && /^[aAcChHlLmMqQsStTvVzZ\d.+,\- eE\t\n\r]+$/.test(v)) return v
  if (name === 'points' && v.length <= 32768 && numericList.test(v)) return v
  if ((name === 'viewBox' || name === 'stroke-dasharray') && v.length <= 128 && numericList.test(v)) return v
  if ((name === 'transform' || name === 'gradientTransform') && v.length <= 512 && /^[a-z0-9.(),+\- ]+$/i.test(v)) return v
  if (name === 'aria-label') return v
}

function drawEvents(props: Props, attrs: Record<string, unknown>) {
  const click = handler(props.onClick)
  if (click) {
    attrs.role = 'button'
    attrs.tabindex = 0
    attrs.onClick = (ev: MouseEvent) => { ev.stopPropagation(); click() }
    attrs.onKeydown = (ev: KeyboardEvent) => {
      if (ev.key !== 'Enter' && ev.key !== ' ') return
      ev.preventDefault()
      ev.stopPropagation()
      click()
    }
  }
  for (const name of pointerEvents) {
    const event = handler(props[name])
    if (!event) continue
    attrs['on' + name[2] + name.slice(3).toLowerCase()] = (ev: PointerEvent) => {
      const el = ev.currentTarget as SVGElement
      const root = el.ownerSVGElement ?? (el as SVGSVGElement)
      const matrix = root.getScreenCTM()
      if (!matrix) return
      if (name === 'onPointerDown' && props.onPointerMove && !el.hasPointerCapture(ev.pointerId)) el.setPointerCapture(ev.pointerId)
      const { x, y } = new DOMPoint(ev.clientX, ev.clientY).matrixTransform(matrix.inverse())
      if (Number.isFinite(x) && Number.isFinite(y)) event({x, y})
    }
  }
  if (props.onPointerUp) attrs.onPointercancel = attrs.onPointerup
  if (props.onPointerMove && props.onPointerDown) attrs.class = 'live-drag'
}

export function draw(node: LiveNode, scope: string, image: RenderImage | undefined, defining = false): VNodeChild {
  const { type, props } = node
  if (!shapes.has(type) && !resources.has(type)) throw new TypeError('Unsupported SVG element')
  const inDefinition = defining || resources.has(type)
  const attrs: Record<string, unknown> = { key: node.key }
  // JSX presentation attributes and their equivalent object-style spellings
  // follow the same narrow SVG rules. Never forward the original style object.
  const collect = (source: Props, keys: readonly string[]) => {
    for (const key of keys) {
      if (source[key] === undefined) continue
      const name = kebab.has(key) ? key.replace(/[A-Z]/g, c => '-' + c.toLowerCase()) : key
      const value = attr(name, source[key], scope, inDefinition)
      if (value !== undefined) attrs[name] = value
    }
  }
  collect(props, Object.keys(props))
  if (props.style) collect(record(props.style), styleKeys)
  if (type === 'image') {
    const src = text(props.href ?? props.xlinkHref ?? props.src)
    return image?.(src, text(props.alt ?? props['aria-label']), undefined, attrs) ?? null
  }
  if (!inDefinition) drawEvents(props, attrs)
  if (type === 'svg') {
    attrs.class = ['live-drawing', attrs.class]
    if (!attrs.viewBox) {
      const w = finite(props.width), height = finite(props.height)
      if (w && height) attrs.viewBox = '0 0 ' + w + ' ' + height
    }
  }
  const children = node.children.map(child => typeof child === 'string' ? child : draw(child, scope, image, inDefinition))
  return h(type, attrs, children)
}
