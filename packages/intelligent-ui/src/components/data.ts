import { h } from 'vue'
import { color, DisplayError, finite, record, text, type Props, type Reserve } from '../renderer/values'

export function table(p: Props, reserve: Reserve) {
  if (p.rows != null && !Array.isArray(p.rows)) throw new DisplayError('table')
  const rows: unknown[] = Array.isArray(p.rows) ? p.rows : []
  const columns: unknown[] = Array.isArray(p.columns) ? p.columns : Object.keys(record(rows[0]))
  if (rows.length && !columns.length) throw new DisplayError('table')
  reserve((rows.length + 1) * (columns.length + 1))
  function cell(value: unknown) {
    if (typeof value === 'number' && !Number.isFinite(value)) throw new DisplayError('table')
    const s = text(value)
    reserve(0, s.length)
    return s
  }
  const fields = columns.map(column => {
    const c = record(column)
    return { key: text(c.key ?? column), label: cell(c.label ?? c.key ?? column) }
  })
  return h('div', { class: 'live-table' }, [
    h('table', [
      h('thead', [h('tr', fields.map(field => h('th', { scope: 'col' }, field.label)))]),
      h('tbody', rows.map(row => h('tr', fields.map(({ key }, index) => {
        const value = Array.isArray(row) ? row[index] : Object.hasOwn(record(row), key) ? record(row)[key] : undefined
        return h('td', cell(value))
      })))),
    ]),
  ])
}

const tickFormat = new Intl.NumberFormat(undefined, { maximumSignificantDigits: 3, notation: 'compact' })

// Small, dependency-free data series. Use a bounded coordinate space,
// even when data has extreme values or no variation.
export function chart(p: Props, reserve: Reserve) {
  if (p.data != null && !Array.isArray(p.data)) throw new DisplayError('chart')
  const data: unknown[] = Array.isArray(p.data) ? p.data : []
  if (!data.length) return null
  reserve(data.length * 2 + 12)
  const xKey = text(p.x) || 'x'
  const yKey = text(p.y) || 'y'
  const points = data.map((row, i) => {
    const item = record(row)
    // A named series cannot silently borrow a different field, even when
    // the row also provides a plausible-looking default "value".
    const x = Array.isArray(row) ? row[0] : p.x ? item[xKey] : item.x ?? item.label ?? item.name
    const y = finite(Array.isArray(row) ? row[1] : typeof row === 'number' ? row : p.y ? item[yKey] : item.y ?? item.value)
    if (y === undefined || Math.abs(y) > 1e15 || (p.x && x == null && typeof row !== 'number') ||
      (typeof x === 'number' && (!Number.isFinite(x) || Math.abs(x) > 1e15))) throw new DisplayError('chart')
    const label = text(x ?? i + 1)
    reserve(0, label.length)
    return { label, x: finite(x), y }
  })
  const values = points.map(pt => pt.y)
  const min = Math.min(0, ...values)
  const max = Math.max(0, ...values) || (min < 0 ? 0 : 1)
  const paint = color(p.color) ?? 'var(--accent)'
  const bar = p.type === 'bar'
  const line = p.type !== 'scatter' && !bar
  if (p.type && !['bar', 'line', 'area', 'scatter'].includes(text(p.type))) throw new DisplayError('chart')
  const width = 400, x0 = 62, y0 = 16, height = 152, plot = width - x0 - 12
  const step = plot / points.length
  const scaleY = (value: number) => y0 + height * (1 - (value - min) / (max - min))
  const base = scaleY(0)
  const xs = points.map(pt => pt.x)
  const continuous = !bar && xs.every((n): n is number => n !== undefined && Math.abs(n) <= 1e15)
  const lo = continuous ? Math.min(...xs) : 0
  const hi = continuous ? Math.max(...xs) : 0
  const coords = points.map((pt, i) => ({
    x: x0 + (continuous ? hi === lo ? plot / 2 : (pt.x! - lo) / (hi - lo) * plot : (i + .5) * step),
    y: scaleY(pt.y),
  }))
  const labels = continuous ? [String(lo), ...(lo === hi ? [] : [String(hi)])] : points.map(pt => pt.label)
  const label = text(p.label)
  const ticks = [min, (max + min) / 2, max]
  return h('figure', { class: 'live-chart' }, [
    label ? h('figcaption', label) : null,
    h('svg', { class: 'live-drawing', viewBox: '0 0 400 206', role: 'img', 'aria-label': label || yKey, fill: 'currentColor' }, [
      ...ticks.map(v => h('g', [
        h('line', { x1: x0, x2: width - 8, y1: scaleY(v), y2: scaleY(v), stroke: 'var(--panel-line)' }),
        h('text', { x: x0 - 8, y: scaleY(v) + 5, 'text-anchor': 'end' }, tickFormat.format(v)),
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
      ...labels.flatMap((name, i) => {
        const first = i === 0, last = i === labels.length - 1
        if (labels.length > 4 && !first && !last && i !== Math.floor(labels.length / 2)) return []
        const pos = continuous && labels.length > 1 ? (first ? x0 : width - 12) : coords[i]!.x
        const anchor = pos < x0 + 40 ? 'start' : pos > width - 48 ? 'end' : 'middle'
        const display = continuous ? tickFormat.format(Number(name)) : name.length > 5 ? name.slice(0, 4) + '…' : name
        return h('text', { x: pos, y: 193, 'text-anchor': anchor }, display)
      }),
    ]),
  ])
}
