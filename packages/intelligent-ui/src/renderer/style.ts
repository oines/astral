import type { CSSProperties } from 'vue'
import { clamp, color, finite, record, type Props } from './values'

// Models can supply familiar JSX styles, but the host owns positioning,
// stacking, resources and motion. Parse complete values, never CSS text.
const keywords: Record<string, readonly string[]> = {
  display: ['block', 'inline', 'inline-block', 'flex', 'inline-flex', 'grid', 'inline-grid'],
  flexDirection: ['row', 'column', 'row-reverse', 'column-reverse'],
  flexWrap: ['wrap', 'nowrap'],
  alignItems: ['start', 'end', 'center', 'stretch', 'baseline', 'flex-start', 'flex-end'],
  alignSelf: ['auto', 'start', 'end', 'center', 'stretch', 'baseline', 'flex-start', 'flex-end'],
  justifyContent: ['start', 'end', 'center', 'space-between', 'space-around', 'space-evenly', 'flex-start', 'flex-end'],
  justifyItems: ['start', 'end', 'center', 'stretch'],
  textAlign: ['start', 'end', 'center', 'left', 'right'],
  textDecoration: ['none', 'underline', 'line-through'],
  fontStyle: ['normal', 'italic'],
  fontVariantNumeric: ['tabular-nums', 'proportional-nums'],
  whiteSpace: ['normal', 'pre-wrap', 'pre-line'],
  borderStyle: ['solid', 'dashed', 'dotted', 'none'],
  cursor: ['default', 'pointer', 'grab', 'grabbing', 'crosshair', 'move', 'ew-resize', 'ns-resize'],
}
const spacing = /^(?:padding|margin)(?:Top|Left|Right|Bottom|Inline|Block)?$|^(?:rowGap|columnGap|gap)$/
const dimensions = /^(?:(?:min|max)(?:Width|Height)|width|height|flexBasis)$/
const borders = /^border(?:Top|Left|Right|Bottom)?$/

function length(value: unknown, max: number, percent = false) {
  if (typeof value === 'number') return Number.isFinite(value) && value >= 0 && value <= max ? value + 'px' : undefined
  if (typeof value !== 'string' || value.length > 20) return
  const match = /^(\d*\.?\d+)(px|r?em|%)?$/.exec(value)
  if (!match) return
  const n = Number(match[1])
  const unit = match[2] || 'px'
  if (unit === '%') return percent && n <= 100 ? n + '%' : undefined
  if (n * (unit === 'px' ? 1 : 16) <= max) return n + unit
}

function spacingValue(value: unknown, margin: boolean) {
  if (typeof value !== 'string') return length(value, 64)
  if (value.length > 80) return
  const parts = value.trim().split(/\s+/)
  if (parts.length > 4) return
  const sizes = parts.map(v => margin && v === 'auto' ? v : length(v, 64))
  if (sizes.every(Boolean)) return sizes.join(' ')
}

function border(value: unknown) {
  if (value === 0 || value === 'none' || value === '0') return 'none'
  if (typeof value !== 'string' || value.length > 128) return
  const match = /^(?:(\S+)\s+)?(solid|dashed|dotted)(?:\s+(.+))?$/.exec(value)
  if (!match) return
  const width = length(match[1] ?? 1, 8)
  const paint = color(match[3] ?? 'currentColor')
  if (width && paint) return [width, match[2], paint].join(' ')
}

function background(value: unknown) {
  const solid = color(value)
  if (solid || typeof value !== 'string' || value.length > 256) return solid
  // Reconstruct a small, color-only gradient. No image(), var() fallback,
  // arbitrary functions or external references enter the style property.
  const match = /^linear-gradient\((.+)\)$/.exec(value)
  if (!match) return
  const parts = match[1]!.split(/,(?![^()]*\))/).map(s => s.trim())
  const direction = /^(?:-?\d{1,3}deg|to (?:top|bottom|left|right))$/.test(parts[0]!) ? parts.shift() : '180deg'
  if (parts.length < 2 || parts.length > 4) return
  const stops = []
  for (const stop of parts) {
    const offset = /\s+((?:100|\d{1,2})%)$/.exec(stop)
    const paint = color(offset ? stop.slice(0, offset.index) : stop)
    if (!paint) return
    stops.push(offset ? paint + ' ' + offset[1] : paint)
  }
  return 'linear-gradient(' + direction + ', ' + stops.join(', ') + ')'
}

function columns(value: unknown) {
  if (typeof value !== 'string' || value.length > 160) return
  const input = value.trim().replace(/\s*,\s*/g, ',')
  // One bounded repeat, or up to twelve explicit tracks. Never pass nested
  // repeat() or free-form grid line names through to the layout engine.
  const repeat = /^repeat\(([1-9]|1[0-2]|auto-fit|auto-fill),(.+)\)$/.exec(input)
  const tracks = repeat ? [repeat[2]!] : input.split(/\s+/)
  if (tracks.length > 12) return
  for (const track of tracks) {
    const minmax = /^minmax\(([\d.]+(?:px|r?em|%)?),([\d.]+fr)\)$/.exec(track)
    if (minmax) {
      if (!length(minmax[1], 1024, true) || !/^\d{0,2}\.?\d{1,3}fr$/.test(minmax[2]!)) return
      if (repeat?.[1]?.startsWith('auto') && parseFloat(minmax[1]!) < 1) return
    } else if (track !== 'auto' && !/^\d{0,2}\.?\d{1,3}fr$/.test(track) && !length(track, 1024, true)) return
  }
  return input
}

function property(name: string, value: unknown) {
  if (typeof value !== 'number' && typeof value !== 'string') return
  if (Object.hasOwn(keywords, name)) return typeof value === 'string' && keywords[name]!.includes(value) ? value : undefined
  if (spacing.test(name)) return spacingValue(value, name.startsWith('margin'))
  if (dimensions.test(name)) return value === 'auto' ? value : length(value, 1024, true)
  if (borders.test(name)) return border(value)
  switch (name) {
    case 'background': return background(value)
    case 'backgroundColor': case 'borderColor': case 'color': case 'accentColor':
      return color(value)
    case 'borderWidth': return length(value, 8)
    case 'borderRadius': return length(value, 1000, true)
    case 'fontSize': {
      const size = length(value, 36)
      if (size && parseFloat(size) * (size.endsWith('em') ? 16 : 1) >= 11) return size.replace(/(\d)em$/, '$1rem')
      return
    }
    case 'fontWeight': return value === 'bold' ? 600 : value === 'medium' ? 500 : clamp(value, 300, 800, 400)
    case 'lineHeight': return finite(value) !== undefined ? clamp(value, 1, 3, 1.5) : length(value, 64)
    case 'opacity': return clamp(value, 0, 1, 1)
    case 'flexShrink': case 'flexGrow': return clamp(value, 0, 12, 1)
    case 'flex': return /^(?:auto|none|\d(?: \d(?: (?:auto|\d{1,3}(?:px|%)?))?)?)$/.test(String(value)) ? value : undefined
    case 'gridTemplateColumns': return columns(value)
    case 'fontFamily': return /^(?:ui-)?monospace$/.test(String(value)) ? 'ui-monospace, monospace' : undefined
  }
}

export function appearance(p: Props) {
  const style = record(p.style)
  const css: Record<string, string | number> = {}
  function set(name: string, value: unknown) {
    const result = property(name, value)
    if (result !== undefined) css[name] = result
  }
  if (p.style) {
    const keys = Object.keys(style)
    if (keys.length > 64) throw new RangeError('Too many style properties')
    for (const name of keys) set(name, style[name])
  }
  if (p.size != null) set('fontSize', p.size === 'sm' ? 13 : p.size === 'lg' ? 18 : p.size)
  if (p.weight != null) set('fontWeight', p.weight)
  if (p.align != null) set('alignItems', p.align)
  if (p.justify != null) set('justifyContent', p.justify)
  if (p.wrap != null) set('flexWrap', p.wrap ? 'wrap' : 'nowrap')
  for (const name of ['color', 'gap', 'padding', 'background']) if (p[name] != null) set(name, p[name])
  return css as CSSProperties
}
