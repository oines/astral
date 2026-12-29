import { describe, expect, it } from 'vitest'
import { intersects, layoutWork, neighborhood, nodeHeight, nodeWidth } from './work-layout'

const input = [
  { id: 'a', time: 100, refs: [] },
  { id: 'b', time: 110, refs: ['a'] },
  { id: 'c', time: 120, refs: ['a', 'offscreen'] },
  { id: 'd', time: 130, refs: ['b', 'c'] },
  { id: 'e', time: 140, refs: [] },
]
describe('work layout', () => {
  it.each([false, true])('centers the fork and final join on the same axis (vertical: %s)', vertical => {
    const rows = [[], ['0'], ['0'], ['0'], ['2', '3'], ['4'], ['1', '5']]
    const data = rows.map((refs, time) => ({ id: String(time), refs, time }))
    const coordinates = layoutWork(data, vertical).points.map(p => vertical ? p.x : p.y)
    const step = coordinates[2]!
    expect(coordinates).toEqual([step, 0, step, 2 * step, 1.5 * step, 1.5 * step, step])
  })
  it.each([false, true])('draws only explicit edges in time order (vertical: %s)', vertical => {
    const layout = layoutWork(input, vertical)
    expect(layout.edges.map(edge => [edge.from.id, edge.to.id])).toEqual([['a', 'b'], ['a', 'c'], ['b', 'd'], ['c', 'd']])
    expect(layout.edges.every(edge => vertical ? edge.from.y < edge.to.y : edge.from.x < edge.to.x)).toBe(true)
    expect(new Set(layout.points.map(item => [item.x, item.y].join()))).toHaveLength(5)
    expect(layout.points.map(item => item.root)).toEqual(['a', 'a', 'a', 'a', 'e'])
    expect(neighborhood(layout, ['c'])).toEqual(new Set(['a', 'c', 'd']))
    expect(layout.points.filter(point => intersects({ x: 0, y: 0, w: nodeWidth, h: nodeHeight }, point)).map(point => point.id)).toEqual(['a'])
  })
  it('preserves the layout on a cross-region merge and compresses idle time', () => {
    const before = layoutWork(input, false)
    const after = layoutWork([...input, { id: 'f', refs: ['e', 'd'], time: 999999999 }], false)
    for (const { id, x, y, root } of before.points) expect(after.points).toContainEqual(expect.objectContaining({ id, x, y, root }))
    expect(after.width - before.width).toBeLessThan(300)
  })
})

it('retains every explicit edge and a unique position across a wide 10k delegation', () => {
  const fanout = Array.from({ length: 10000 }, (_, n) => ({ id: String(n), time: n, refs: n ? ['0'] : [] }))
  const layout = layoutWork(fanout, false)
  expect(layout.edges.length).toBe(fanout.length - 1)
  expect(new Set(layout.points.slice(1).map(item => item.y)).size).toBe(fanout.length - 1)
  expect(layout.points.every(point => point.root === '0')).toBe(true)
})
