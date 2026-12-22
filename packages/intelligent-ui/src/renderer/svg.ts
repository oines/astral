import { h, type VNodeChild } from 'vue'
import type { LiveNode, RenderImage } from '../ir'
import { motion } from './motion'
import { color, DisplayError, finite, handler, record, text, type Props } from './values'

// Only inert shapes and local paint servers. No foreignObject, use, filters,
// style strings, external references or DOM event values. The restricted
// motion module constructs numeric animations independently of this path.
const shapes = new Set('svg g rect circle ellipse line polyline polygon path text tspan title desc image'.split(' '))
const resources = new Set('defs clipPath linearGradient radialGradient marker stop'.split(' '))
const lengths = new Set('x y x1 y1 x2 y2 dx dy cx cy r rx ry fx fy fr width height refX refY markerWidth markerHeight stroke-width stroke-dashoffset stroke-miterlimit font-size letter-spacing offset pathLength textLength baseline-shift'.split(' '))
const keywords = new Set('text-anchor dominant-baseline alignment-baseline font-weight font-style stroke-linecap stroke-linejoin vector-effect fill-rule clip-rule preserveAspectRatio gradientUnits spreadMethod markerUnits orient clipPathUnits paint-order shape-rendering text-rendering lengthAdjust'.split(' '))
const paints = new Set('stroke fill color stop-color'.split(' '))
const urls = new Set('marker-start marker-mid marker-end clip-path'.split(' '))
const opacity = new Set('opacity fill-opacity stroke-opacity stop-opacity'.split(' '))
const kebab = new Set('fontWeight fontStyle fontFamily strokeWidth strokeLinecap strokeLinejoin strokeDasharray strokeDashoffset strokeMiterlimit fontSize fillOpacity strokeOpacity stopColor stopOpacity textAnchor dominantBaseline alignmentBaseline baselineShift vectorEffect fillRule clipRule clipPath markerStart markerMid markerEnd letterSpacing paintOrder shapeRendering textRendering pointerEvents'.split(' '))
const idPattern = /^[a-zA-Z_][a-zA-Z0-9_.-]{0,79}$/
const fragment = /^url\(#([a-zA-Z_][a-zA-Z0-9_.-]{0,79})\)$/
const numericList = /^[\d.,+\- eE]+$/
const pointerEvents = ['onMouseEnter', 'onMouseLeave', 'onMouseOver', 'onMouseOut', 'onMouseDown', 'onMouseMove', 'onMouseUp',
  'onPointerEnter', 'onPointerLeave', 'onPointerDown', 'onPointerMove', 'onPointerUp', 'onPointerCancel'] as const
const styleKeys = ['width', 'height', 'color', 'fill', 'stroke', 'opacity', 'cursor', ...kebab]

function attr(name: string, value: unknown, scope: string, inDefinition: boolean) {
  if (lengths.has(name)) {
    if (typeof value === 'number' && Number.isFinite(value) && Math.abs(value) <= 1e6) return value
    if (typeof value === 'string' && value.length <= 24 && /^[-+]?\d*\.?\d+(?:e[+-]?\d{1,2})?(?:%|px|em)?$/i.test(value)
      && Math.abs(parseFloat(value)) <= 1e6) return value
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
  if (name === 'role' && (v === 'img' || v === 'group')) return v
  if (name === 'cursor' && /^(?:pointer|grab|grabbing|crosshair|default)$/.test(v)) return v
  if (name === 'pointer-events' && /^(?:none|all|auto|stroke|fill|visiblePainted)$/.test(v)) return v
  if (name === 'font-family' && /^(?:system-ui|sans-serif|serif|(?:ui-)?monospace|inherit)$/i.test(v)) return v
  if (keywords.has(name) && /^[a-z0-9. -]{1,48}$/i.test(v)) return v
  if (name === 'd' && v.length <= 32768 && /^[aAcChHlLmMqQsStTvVzZ\d.+,\- eE\t\n\r]+$/.test(v)) return v
  if (name === 'points' && v.length <= 32768 && numericList.test(v)) return v
  if ((name === 'viewBox' || name === 'stroke-dasharray' || name === 'rotate') && v.length <= 128 && numericList.test(v)) return v
  if ((name === 'transform' || name === 'gradientTransform') && v.length <= 512 &&
    /^(?:(?:matrix|translate|scale|rotate|skewX|skewY)\([\d.,+\- eE]+\)[, ]*)+$/.test(v.trim())) return v
  if (name === 'aria-label') return v
}

function point(ev: MouseEvent) {
  const el = ev.currentTarget as SVGElement
  const root = el?.ownerSVGElement ?? (el as SVGSVGElement)
  const matrix = root?.getScreenCTM?.()
  if (!matrix) return
  const { x, y } = new DOMPoint(ev.clientX, ev.clientY).matrixTransform(matrix.inverse())
  if (Number.isFinite(x) && Number.isFinite(y)) return { x, y }
}

function drawEvents(props: Props, attrs: Record<string, unknown>) {
  const click = handler(props.onClick)
  if (click) {
    attrs.role = 'button'
    attrs.tabindex = 0
    attrs.onClick = (ev: MouseEvent) => { ev.stopPropagation(); click(point(ev)) }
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
      if (name === 'onPointerDown' && props.onPointerMove && !el.hasPointerCapture(ev.pointerId)) el.setPointerCapture(ev.pointerId)
      const position = point(ev)
      if (position) event(position)
    }
  }
  if (props.onPointerUp) attrs.onPointercancel ??= attrs.onPointerup
  if (props.onPointerMove && props.onPointerDown) attrs.class = 'live-drag'
}

function cssLength(value: unknown) {
  const n = finite(value)
  if (n !== undefined) return n + 'px'
  return typeof value === 'string' ? value : undefined
}

function pixels(value: unknown) {
  const n = finite(typeof value === 'string' ? value.replace(/px$/, '') : value)
  return n !== undefined && n > 0 ? n : undefined
}

export function draw(node: LiveNode, scope: string, image: RenderImage | undefined, budget = { remaining: 16 }, defining = false, nested = false): VNodeChild {
  const { type, props } = node
  if (type === '#unavailable') throw new DisplayError(text(props.reason))
  if (!shapes.has(type) && !resources.has(type)) throw new TypeError('Unsupported SVG element')
  const inDefinition = defining || resources.has(type)
  const attrs: Record<string, unknown> = { key: node.key }
  let interactive = false
  // JSX presentation attributes and their equivalent object-style spellings
  // follow the same narrow SVG rules. Never forward the original style object.
  const collect = (source: Props, keys: readonly string[]) => {
    for (const key of keys) {
      if (source[key] === undefined) continue
      if (key.startsWith('on')) { interactive = true; continue }
      const name = key === 'viewbox' ? 'viewBox' : kebab.has(key) ? key.replace(/[A-Z]/g, c => '-' + c.toLowerCase()) : key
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
  if (interactive && !inDefinition) drawEvents(props, attrs)
  if (type === 'svg') {
    const width = pixels(attrs.width), height = pixels(attrs.height)
    if (!attrs.viewBox && width && height) attrs.viewBox = '0 0 ' + width + ' ' + height
    if (!nested) {
      const icon = width && height && width <= 64 && height <= 64
      attrs.class = [icon ? 'live-icon' : 'live-drawing', width && 'live-sized', attrs.class]
    }
    // SVG presentation attributes have lower priority than the app's global
    // icon defaults. Only project sanitized dimensions back into CSS.
    const limit = pixels(record(props.style).maxWidth)
    attrs.style = {
      width: cssLength(attrs.width) ?? (height && attrs.viewBox ? 'auto' : '100%'),
      height: !nested && attrs.viewBox && width ? 'auto' : cssLength(attrs.height) ?? 'auto',
      maxWidth: limit ? 'min(100%, ' + limit + 'px)' : undefined,
      aspectRatio: width && height ? width + ' / ' + height : undefined,
      strokeWidth: attrs['stroke-width'] ?? (nested ? 'inherit' : 1),
    }
  }
  const children = node.children.map(child => {
    if (typeof child === 'string') return child
    if (!inDefinition && (child.type === 'animate' || child.type === 'animateTransform')) return motion(child, type, budget)
    return draw(child, scope, image, budget, inDefinition, true)
  })
  return h(type, attrs, children)
}
