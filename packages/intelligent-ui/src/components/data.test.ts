import { describe, expect, it } from 'vitest'
import { isVNode, type VNode, type VNodeChild } from 'vue'
import { DisplayError } from '../renderer/values'
import { chart, table } from './data'

function nodes(tree: VNodeChild, tag: string): VNode[] {
  if (!isVNode(tree)) return []
  if (tree.type === tag) return [tree]
  return Array.isArray(tree.children) ? tree.children.flatMap(child => nodes(child, tag)) : []
}

function horizontal(values: (number | string)[]) {
  const figure = chart({ data: values.map((x, y) => [x, y]) }, () => {})
  return nodes(figure, 'text').filter(tick => tick.props?.y === 193)
}

describe('chart scales and label identity', () => {
  it('distinguishes close values, including four-digit years and millisecond timestamps', () => {
    for (const values of [[2020, 2021, 2022, 2023], [1001, 1002], [1740213671123, 1740213828756], [1 + Number.EPSILON, 1 + 2 * Number.EPSILON]]) {
      const labels = horizontal(values).map(tick => tick.children)
      expect(labels).toEqual([String(values[0]), String(values.at(-1))])
    }
    expect(horizontal([2024, 2024]).map(tick => tick.children)).toEqual(['2024'])
  })

  it('preserves monthly dates, categorical identifiers and names with shared prefixes', () => {
    for (const values of [['2019-01', '2019-02', '2019-03'], ['001', '002'], ['一季度', '二季度', '三季度', '四季度']]) {
      expect(horizontal(values).map(tick => tick.children)).toEqual(values)
    }
    const long = ['2024-01-01T00:02:00', '2024-02-01T00:02:00']
    const ticks = horizontal(long)
    expect(ticks[0]!.children).not.toEqual(ticks[1]!.children)
    expect(ticks.map(tick => tick.props?.['aria-label'])).toEqual(long)
  })

  it('keeps extreme scales finite and point titles exact', () => {
    const figure = chart({ type: 'scatter', data: [[0, -1e-30], [1, 0], [20, 2e-30]] }, () => {})
    expect(nodes(figure, 'title').map(t => t.children)).toEqual(['0 · -1e-30', '1 · 0', '20 · 2e-30'])
    expect(nodes(figure, 'text').every(t => String(t.children).length < 10)).toBe(true)
    const bars = chart({ type: 'bar', data: [Number.MIN_VALUE, 0] }, () => {})
    expect(nodes(bars, 'rect').every(r => Number.isFinite(r.props?.height))).toBe(true)
    const labels = nodes(bars, 'text').map(t => t.children)
    expect(new Set(labels).size).toBe(labels.length)
  })

  it('does not substitute a second metric or a positional label for an invalid observation', () => {
    for (const row of [{ x: 3, y: null, value: 999 }, { x: NaN, y: 2 }, [null, 2], [{}, 2], [2, Infinity]]) {
      expect(() => chart({ data: [row] }, () => {})).toThrow(DisplayError)
    }
    expect(() => chart({ data: [{ y: 1 }], y: ['sales', 'cost'] }, () => {})).toThrow(DisplayError)
    expect(() => chart({ data: Array(3) }, () => {})).toThrow(DisplayError)
  })
})

describe('generated tables', () => {
  it('uses explicit object fields regardless of titles or record order, and allows missing individual values', () => {
    const columns = [{ key: 'month', label: '月份' }, { accessorKey: 'amount', header: '金额' }, { dataIndex: 'paid', title: '已付' }]
    const rows = [{ paid: false, amount: 0, month: '五月' }, { month: '六月', amount: 1234.5 }]
    const result = table({ columns, rows }, () => {})
    expect(nodes(result, 'th').map(n => n.children)).toEqual(['月份', '金额', '已付'])
    expect(nodes(result, 'td').map(n => n.children)).toEqual(['五月', '0', 'false', '六月', '1234.5', ''])
    const positional = table({ columns: ['月份', '金额'], rows: [['五月', 0]] }, () => {})
    expect(nodes(positional, 'td').map(n => n.children)).toEqual(['五月', '0'])
  })

  it('reports unmatched fields and invalid data rather than presenting a blank or unrelated column', () => {
    const rows = [{ amount: 123, month: '五月' }]
    for (const columns of [['月份', '收入'], ['month', 'income'], [{ label: '收入' }]]) {
      expect(() => table({ columns, rows }, () => {})).toThrow(DisplayError)
    }
    for (const value of [Infinity, NaN, { cost: 123 }]) {
      expect(() => table({ columns: ['金额'], rows: [[value]] }, () => {})).toThrow(DisplayError)
    }
    expect(() => table({ columns: Array(2), rows }, () => {})).toThrow(DisplayError)
    expect(() => table({ columns: ['month'], rows: Array(1) }, () => {})).toThrow(DisplayError)
  })
})
