import { h } from 'vue'
import { color, DisplayError, finite, record, text, type Props, type Reserve } from '../renderer/values'

export function table(p: Props, reserve: Reserve) {
  if (p.rows != null && !Array.isArray(p.rows)) throw new DisplayError('table')
  if (p.columns != null && !Array.isArray(p.columns)) throw new DisplayError('table')
  const rows: unknown[] = Array.isArray(p.rows) ? p.rows : []
  const columns: unknown[] = Array.isArray(p.columns) ? p.columns : Object.keys(record(rows[0]))
  if (rows.length && !columns.length) throw new DisplayError('table')
  reserve((rows.length + 1) * (columns.length + 1))
  function cell(value: unknown) {
    const s = text(value)
    if (value != null && value !== '' && !s) throw new DisplayError('table')
    reserve(0, s.length)
    return s
  }
  // Visit empty slots, too. Skipping one would shift the displayed column
  // or let an unvalidated observation reach the scale calculations.
  const fields = Array.from(columns, column => {
    const c = record(column)
    const key = text(c.key ?? c.accessorKey ?? c.dataIndex ?? column)
    const label = cell(c.label ?? c.header ?? c.title ?? key)
    if ((!key || !label) && typeof column !== 'string') throw new DisplayError('table')
    return { key, label, found: false }
  })
  const body = Array.from(rows, row => {
    if (!row || typeof row !== 'object') throw new DisplayError('table')
    const item = Array.isArray(row) ? row : record(row)
    return h('tr', fields.map((field, i) => {
      if (Array.isArray(item)) {
        if (Object.hasOwn(item, i)) field.found = true
        return h('td', cell(item[i]))
      }
      if (!Object.hasOwn(item, field.key)) return h('td', '')
      field.found = true
      return h('td', cell(item[field.key]))
    }))
  })
  // Optional values may be absent on individual rows. An unmatched column
  // cannot be filled by guessing at the order of an object's properties.
  if (rows.length && fields.some(field => !field.found)) throw new DisplayError('table')
  return h('div', { class: 'live-table' }, [
    h('table', [
      h('thead', [h('tr', fields.map(field => h('th', { scope: 'col' }, field.label)))]),
      h('tbody', body),
    ]),
  ])
}

const tickFormat = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 3, notation: 'compact' })

function verticalTick(n: number) {
  const compact = tickFormat.format(n)
  return compact.length <= 7 ? compact : n.toExponential(1).replace('.0e', 'e')
}

// Estimate the required label space without measuring the DOM during a drag.
function labelWidth(label: string) {
  if (label.length > 16) return Infinity
  return label.replace(/[^\x20-\x7e]|[WM]/gu, '00').length * 9
}

// Prefer fewer ticks to dropping the distinguishing part of a label.
function categoryTicks(points: { label: string }[], plot: number) {
  const count = points.length
  const indexes = count <= 4 ? points.map((_, i) => i) : [0, Math.floor(count / 2), count - 1]
  const limit = plot / Math.min(count, 4) - 12
  const selected = count > 2 && indexes.some(i => labelWidth(points[i]!.label) > limit) ? [0, count - 1] : indexes
  const ticks = selected.map(i => {
    const label = points[i]!.label
    let display = label
    if (labelWidth(label) > 144) {
      const start = Array.from(label.slice(0, 6)).slice(0, 3)
      const end = Array.from(label.slice(-8)).slice(-4)
      display = start.join('') + '…' + end.join('')
    }
    return { i, label, display }
  })
  // Two long timestamps can share both their prefix and suffix. Show the
  // differing part and retain the complete value on the point and tick.
  const [a, b] = ticks
  if (a && b && a.display === b.display && a.label !== b.label) {
    let at = 0
    while (at < a.label.length && a.label.codePointAt(at) === b.label.codePointAt(at)) {
      at += a.label.codePointAt(at)! > 0xffff ? 2 : 1
    }
    for (const tick of ticks) {
      const part = Array.from(tick.label.slice(at, at + 12)).slice(0, 6).join('')
      tick.display = '…' + part + (at + part.length < tick.label.length ? '…' : '')
    }
  }
  return ticks
}

function numericTicks(lo: number, hi: number) {
  const values = lo === hi ? [lo] : [lo, hi]
  const short = values.map(n => String(n).length <= 16 || Number.isInteger(n) ? String(n) : String(Number(n.toPrecision(10))))
  const distinct = short.length === 1 || short[0] !== short[1]
  return values.map((n, i) => ({ i, label: String(n), display: distinct ? short[i]! : String(n) }))
}

// Small, dependency-free data series. Use a bounded coordinate space,
// even when data has extreme values or no variation.
export function chart(p: Props, reserve: Reserve) {
  if (p.data != null && !Array.isArray(p.data)) throw new DisplayError('chart')
  const data: unknown[] = Array.isArray(p.data) ? p.data : []
  if (!data.length) return null
  reserve(data.length * 2 + 12)
  const xKey = p.x == null ? 'x' : text(p.x)
  const yKey = p.y == null ? 'y' : text(p.y)
  if (!xKey || !yKey) throw new DisplayError('chart')
  const points = Array.from(data, (row, i) => {
    let x: unknown, y: number | undefined
    if (Array.isArray(row)) {
      if (row.length !== 2 || row[0] == null) throw new DisplayError('chart')
      x = row[0]
      y = finite(row[1])
    } else if (typeof row === 'number' || typeof row === 'string') {
      y = finite(row)
    } else {
      // Never pick another metric when a named series is absent or invalid.
      const item = record(row)
      if (Object.hasOwn(item, xKey)) x = item[xKey]
      else if (p.x == null) x = item.label ?? item.name
      if (x == null && (p.x != null || Object.hasOwn(item, xKey))) throw new DisplayError('chart')
      if (Object.hasOwn(item, yKey)) y = finite(item[yKey])
      else if (p.y == null) y = finite(item.value)
    }
    if (y === undefined || Math.abs(y) > 1e15 ||
      (x != null && typeof x !== 'string' && typeof x !== 'number')) throw new DisplayError('chart')
    const label = text(x ?? i + 1)
    reserve(0, label.length)
    if (!label.trim()) throw new DisplayError('chart')
    const numeric = finite(x)
    if (numeric !== undefined && Math.abs(numeric) > 1e15) throw new DisplayError('chart')
    // Preserve identifiers such as 001 and 002 as categories.
    return { label, x: /^0\d/.test(label) ? undefined : numeric, y }
  })
  const values = points.map(pt => pt.y)
  const min = Math.min(0, ...values)
  const max = Math.max(0, ...values) || (min < 0 ? 0 : 1)
  const paint = color(p.color) ?? 'var(--accent)'
  const bar = p.type === 'bar'
  const line = p.type !== 'scatter' && !bar
  if (p.type && !['bar', 'line', 'area', 'scatter'].includes(text(p.type))) throw new DisplayError('chart')
  const width = 400, x0 = 72, y0 = 16, height = 152, plot = width - x0 - 12
  const step = plot / points.length
  const scaleY = (value: number) => y0 + height * (1 - (value - min) / (max - min))
  const base = scaleY(0)
  const xs = points.map(pt => pt.x)
  const continuous = !bar && xs.every((n): n is number => n !== undefined)
  const lo = continuous ? Math.min(...xs) : 0
  const hi = continuous ? Math.max(...xs) : 0
  const coords = points.map((pt, i) => ({
    x: x0 + (continuous ? hi === lo ? plot / 2 : (pt.x! - lo) / (hi - lo) * plot : (i + .5) * step),
    y: scaleY(pt.y),
  }))
  const labels = continuous ? numericTicks(lo, hi) : categoryTicks(points, plot)
  const label = text(p.label)
  const mid = (max + min) / 2
  const ticks = mid === min || mid === max ? [min, max] : [min, mid, max]
  return h('figure', { class: 'live-chart' }, [
    label ? h('figcaption', label) : null,
    h('svg', { class: 'live-drawing', viewBox: '0 0 400 206', role: 'img', 'aria-label': label || yKey, fill: 'currentColor' }, [
      ...ticks.map(v => h('g', [
        h('line', { x1: x0, x2: width - 8, y1: scaleY(v), y2: scaleY(v), stroke: 'var(--panel-line)' }),
        h('text', { x: x0 - 8, y: scaleY(v) + 5, 'text-anchor': 'end' }, verticalTick(v)),
      ])),
      p.type === 'area' ? h('polygon', {
        points: [coords[0]!.x + ',' + base, ...coords.map(pt => pt.x + ',' + pt.y), coords.at(-1)!.x + ',' + base].join(' '),
        fill: paint, 'fill-opacity': .14,
      }) : null,
      line ? h('polyline', { points: coords.map(pt => pt.x + ',' + pt.y).join(' '), fill: 'none', stroke: paint, 'stroke-width': 2.5, 'stroke-linejoin': 'round' }) : null,
      ...coords.map(({ x, y }, i) => {
        const pt = points[i]!
        const title = h('title', pt.label + ' · ' + pt.y)
        if (bar) {
          const w = Math.min(60, step * .76)
          return h('rect', { x: x - w / 2, y: Math.min(base, y), width: w, height: Math.abs(y - base), rx: Math.min(3, w / 4), fill: paint }, [title])
        }
        return h('circle', { cx: x, cy: y, r: line && step < 8 ? 1.5 : 4, fill: paint }, [title])
      }),
      ...labels.map(({ i, label, display }) => {
        if (display !== label) reserve(0, label.length)
        const ends = continuous && labels.length === 2
        const half = Math.min(74, labelWidth(display) / 2)
        const center = Math.max(x0 + half, Math.min(width - 12 - half, coords[i]!.x))
        const pos = ends ? (i === 0 ? x0 : width - 12) : center
        const anchor = ends ? (i === 0 ? 'start' : 'end') : 'middle'
        return h('text', {
          x: pos, y: 193, 'text-anchor': anchor, 'aria-label': display === label ? undefined : label,
          ...continuous && display.length > 16 && { textLength: 148, lengthAdjust: 'spacingAndGlyphs' },
        }, display)
      }),
    ]),
  ])
}
