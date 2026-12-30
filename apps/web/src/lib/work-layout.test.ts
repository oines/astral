import { describe, expect, it } from 'vitest'
import { intersects, layoutWork as adaptive, neighborhood, visibleEdges, nodeHeight, nodeWidth, workColumns, type WorkPoint } from './work-layout'

// Exercise both established reading directions even when auto-fit would
// choose the same one for both viewport sizes.
function layoutWork(points: WorkPoint[], vertical: boolean, columns = 3, folded: string[] = []) {
  const placement = vertical ? { flow: 'down' as const, stepGap: 52, laneGap: 16 } : { flow: 'right' as const, stepGap: 64, laneGap: 52 }
  const previous = new Map(points.map(p => [p.id, placement]))
  return adaptive(points, { width: 1024, height: 800, previous, locked: true }, columns, folded)
}

const input = [
  { id: 'a', time: 100, refs: [] },
  { id: 'b', time: 110, refs: ['a'] },
  { id: 'c', time: 120, refs: ['a', 'offscreen'] },
  { id: 'd', time: 130, refs: ['b', 'c'] },
  { id: 'e', time: 140, refs: [] },
]
describe('work layout', () => {
  it.each([320, 390, 460, 620, 1150])('wraps independent work in a %i px panel without changing card size or older positions', width => {
    const data = Array.from({ length: 11 }, (_, i) => ({ id: String(i), time: i * 1000, refs: [] }))
    const before = layoutWork(data.slice(0, 10), width < 740, workColumns(width))
    const after = layoutWork(data, width < 740, workColumns(width))
    expect(after.points.slice(0, 10)).toEqual(before.points)
    expect(after.width).toBeLessThanOrEqual(width - 28)
    expect(after.height).toBeGreaterThan(nodeHeight)
    expect(after.edges).toHaveLength(0)
    for (const point of after.points) {
      expect(after.points.filter(p => intersects({ x: point.x, y: point.y, w: nodeWidth, h: nodeHeight }, p))).toEqual([point])
    }
  })
  it.each([false, true])('keeps the causal diagram separate from independent cards (vertical: %s)', vertical => {
    const graph = layoutWork([...input, { id: 'f', time: 1000000, refs: [] }], vertical)
    const loose = graph.points.slice(-2)
    expect(loose.map(p => p.id)).toEqual(['e', 'f'])
    expect(loose[0]!.y).toBeGreaterThan(Math.max(...graph.points.slice(0, -2).map(p => p.y)) + nodeHeight)
    expect(graph.edges).toHaveLength(4)
    expect(neighborhood(graph, ['f'])).toEqual(new Set(['f']))
  })
  it('places the focused topic over earlier members without rewriting their times or adding causal edges', () => {
    const records = ['past', 'other', 'topic'].map((id, time) => ({ id, time, refs: [] }))
    const graph = layoutWork([...records.slice(0, 2), { ...records[2]!, includes: ['past', 'other'] }], true, 3)
    expect(graph.points[0]).toMatchObject({ id: 'topic', time: 2, y: 0, x: (graph.width - nodeWidth) / 2 })
    expect(graph.points[1]!.y).toBeGreaterThan(nodeHeight)
    expect(graph.edges).toHaveLength(0)
  })
  it.each([false, true])('centers the fork and final join on the same axis (vertical: %s)', vertical => {
    const rows = [[], ['0'], ['0'], ['0'], ['2', '3'], ['4'], ['1', '5']]
    const data = rows.map((refs, time) => ({ id: String(time), refs, time }))
    const coordinates = layoutWork(data, vertical).points.map(p => vertical ? p.x : p.y)
    const step = coordinates[2]!
    expect(coordinates).toEqual([step, 0, step, 2 * step, 1.5 * step, 1.5 * step, step])
  })
  it.each([false, true])('keeps joins centered when the common origin is deleted (vertical: %s)', vertical => {
    const branches = ['a', 'b', 'c', 'd', 'e', 'f']
    const graph = (origin: boolean) => layoutWork([
      ...(origin ? [{ id: 'goal', time: 0, refs: [] }] : []),
      ...branches.map((id, i) => ({ id, time: i + 1, refs: origin ? ['goal'] : [] })),
      { id: 'join', time: 7, refs: branches },
      { id: 'test', time: 8, refs: origin ? ['goal', 'join'] : ['join'] },
      { id: 'decision', time: 9, refs: [...branches, 'join', 'test'] },
    ], vertical)
    const lane = vertical ? 'x' : 'y'
    const before = graph(true).points.map(p => p[lane])
    const after = graph(false).points.map(p => p[lane])
    expect(after).toEqual(before.slice(1))
    const center = (after[0]! + after[5]!) / 2
    expect(after.slice(6)).toEqual([center, center, center])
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

describe('whole work map', () => {
  const rows = (parents: number[][]) => parents.map((refs, time) => ({
    id: 'w_' + time, time, refs: refs.map(id => 'w_' + id),
  }))

  it('honors later nested topics, shows shared work once and excludes it from region actions', () => {
    const items = rows([[], [0], [], [], [], [], [1]])
    const grouped = [
      ...items.slice(0, 3), { ...items[3]!, includes: ['w_0', 'w_1'] },
      { ...items[4]!, includes: ['w_3'] }, { ...items[5]!, includes: ['w_1', 'w_2'] }, items[6]!,
    ]
    const layout = layoutWork(grouped.reverse(), false)
    expect(layout.regions.map(r => r.id)).toEqual(['w_4', 'w_5'])
    expect(layout.points).toHaveLength(items.length)
    expect(new Set(layout.points.map(p => p.id)).size).toBe(items.length)
    expect(layout.regions[0]!.ids).toEqual(['w_0', 'w_1', 'w_3', 'w_4', 'w_6'])
    expect(layout.regions[0]!.selectable).toEqual(['w_0', 'w_3', 'w_4'])
    expect(layout.edges.map(e => [e.from.id, e.to.id])).toEqual([['w_0', 'w_1'], ['w_1', 'w_6']])
  })

  it('keeps mature work regions distinct when a shared decision joins their results', () => {
    const items = rows([[], [0], [], [2], [1, 3], [4]])
    const layout = layoutWork(items, false)
    expect(layout.regions.map(r => r.id)).toEqual(['w_0', 'w_2'])
    expect(layout.regions.flatMap(r => r.selectable)).toEqual(['w_0', 'w_2'])
    expect(layout.edges.filter(e => e.cross).map(e => e.from.id)).toEqual(['w_3'])
    expect(neighborhood(layout, ['w_4'])).toEqual(new Set(['w_1', 'w_3', 'w_4', 'w_5']))
    expect(layout.regions[1]!.x).toBeGreaterThan(layout.regions[0]!.w)
  })

  it('ignores references to a deleted origin when positioning a surviving fork', () => {
    const items = rows([[], [0], [0], [0], [0], [0], [0], [1, 2, 3, 4, 5, 6], [0, 7], [7, 8, 1, 2, 3, 4, 5, 6]])
    const before = layoutWork(items, false)
    const after = layoutWork(items.slice(1), false)
    expect(after.regions).toHaveLength(1)
    expect(after.points.map(p => p.y)).toEqual(before.points.slice(1).map(p => p.y))
    expect(after.points.slice(-3).map(p => p.y)).toEqual([260, 260, 260])
    expect(after.edges.every(e => e.from.id !== 'w_0')).toBe(true)
    expect(after.edges.filter(e => e.to.id === 'w_9' && !e.weak).map(e => e.from.id)).toEqual(['w_8'])
    expect(neighborhood(after, ['w_9']).size).toBe(9)
  })

  it('does not bundle unrelated paths between two parallel stages', () => {
    const layout = layoutWork(rows([[], [0], [0], [1], [1], [2]]), false)
    const paths = layout.edges.filter(edge => edge.to.id === 'w_4' || edge.to.id === 'w_5')
    expect(paths.map(edge => edge.from.id)).toEqual(['w_1', 'w_2'])
    expect(paths.every(edge => edge.path.includes('C'))).toBe(true)
  })

  it.each([false, true])('keeps other regions stable on a new fork, merge, or area (vertical: %s)', vertical => {
    const items = Array.from({ length: 80 }, (_, i) => ({
      id: 'n' + i, time: i, refs: i % 2 ? ['n' + (i - 1)] : [],
    }))
    const before = layoutWork(items.slice(0, 36), vertical)
    const after = layoutWork([...items, { id: 'extra', refs: ['n0'], time: 120 }], vertical)
    for (const p of before.points) {
      if (p.region !== 'n0') expect(after.points.find(q => q.id === p.id)).toMatchObject({ x: p.x, y: p.y })
    }
    for (const [i, region] of after.regions.entries()) {
      expect(after.regions.slice(i + 1).every(r => r.x >= region.x + region.w + 200 || region.x >= r.x + r.w + 200
        || r.y >= region.y + region.h + 180)).toBe(true)
    }
  })

  it('uses a two-dimensional grid for large collections without shifting older items', () => {
    const items = rows(Array.from({ length: 10000 }, () => []))
    const layout = layoutWork(items, true, 1)
    const first = layoutWork(items.slice(0, 100), true, 1)
    expect(layout.points.slice(0, 100)).toEqual(first.points)
    expect(layout.width / layout.height).toBeGreaterThan(1)
    expect(layout.width / layout.height).toBeLessThan(2)
    expect(new Set(layout.points.map(p => [p.x, p.y].join(':'))).size).toBe(items.length)
    expect(layout.regions).toHaveLength(items.length)
  })

  it('folds only exclusive branches and keeps real dependencies distinguishable from shortcuts', () => {
    const items = rows([[], [0], [0], [1], [2], [3, 4], [5]])
    const original = structuredClone(items)
    const folded = layoutWork(items, false, 3, ['w_0'])
    expect(folded.hiddenBy).toEqual(new Map(['w_1', 'w_2', 'w_3', 'w_4'].map(id => [id, 'w_0'])))
    expect(folded.points.map(p => p.id)).toEqual(['w_0', 'w_5', 'w_6'])
    expect(folded.points[0]).toMatchObject({ hasChildren: true, folded: 4 })
    expect(folded.points[1]!.refs).toEqual(['w_3', 'w_4'])
    expect(folded.edges.map(e => [e.from.id, e.to.id, !!e.folded])).toEqual([
      ['w_0', 'w_5', true], ['w_5', 'w_6', false],
    ])
    expect(neighborhood(folded, ['w_0'])).toEqual(new Set(['w_0']))
    expect(folded.regions[0]!.ids).toHaveLength(7)
    expect(items).toEqual(original)
    expect(layoutWork(items, true, 2, ['w_1']).hiddenBy).toEqual(new Map([['w_3', 'w_1']]))
  })

  it('folds multiple regions independently, avoiding duplicate arrows when a shortcut has a direct match', () => {
    const items = rows([[], [0], [0, 1], [], [3], [4]])
    const layout = layoutWork(items, true, 3, ['w_0', 'w_3', 'missing'])
    expect(layout.points.map(p => p.id)).toEqual(['w_0', 'w_2', 'w_3'])
    expect(layout.hiddenBy.size).toBe(3)
    expect(layout.edges.map(e => [e.from.id, e.to.id, !!e.folded])).toEqual([['w_0', 'w_2', false]])
    expect(layout.regions.map(r => r.id)).toEqual(['w_0', 'w_3'])
    expect(layoutWork(items, true).points).toHaveLength(items.length)
  })
})

describe('visible work edges', () => {
  it.each([false, true])('culls offscreen portions of very wide forks without losing visible arrows (vertical: %s)', vertical => {
    const branches = Array.from({ length: 10000 }, (_, i) => ({ id: 'b' + i, time: i + 1, refs: ['source'] }))
    const graph = layoutWork([
      { id: 'source', time: 0, refs: [] }, ...branches,
      { id: 'join', time: 12000, refs: branches.map(p => p.id) },
    ], vertical)
    const root = graph.points[0]!
    const view = vertical ? { x: root.x - 300, y: 0, w: 800, h: 300 } : { x: 0, y: root.y - 280, w: 760, h: 600 }
    const selected = new Set(['b10'])
    const shown = visibleEdges(graph, view, selected)
    const near = branches.filter((_, i) => intersects(view, graph.points[i + 1]!))
    expect(near.length).toBeGreaterThan(2)
    expect(shown.length).toBeLessThan(32)
    for (const { id } of near) {
      expect(shown.some(e => e.from.id === 'source' && e.to.id === id)).toBe(true)
      expect(shown.some(e => e.from.id === id && e.to.id === 'join')).toBe(true)
    }
    expect(shown.slice(-2).every(e => e.from.id === 'b10' || e.to.id === 'b10')).toBe(true)
    expect(shown.every(e => graph.edges.includes(e))).toBe(true)
    expect(graph.edges).toHaveLength(20000)
  })
})

describe('adaptive work areas', () => {
  const panel = { width: 540, height: 700 }
  const start = { id: 'research', refs: [], time: 0 }
  const parallel = [start, ...Array.from({ length: 10 }, (_, i) => ({ id: 'p' + i, refs: [start.id], time: i + 1 }))]
  const series = Array.from({ length: 6 }, (_, i) => ({ id: 's' + i, refs: i ? ['s' + (i - 1)] : [], time: i + 20 }))
  const decision = { id: 'decision', refs: parallel.slice(1).map(p => p.id), time: 16 }

  it('fits ten readable siblings and independently rotates a chain in the same panel', () => {
    const map = adaptive([...parallel, ...series], panel)
    const [fan, chain] = map.regions
    expect(fan).toMatchObject({ w: 432, h: 628, placement: { flow: 'right', laneGap: 12 } })
    expect(chain!.placement?.flow).toBe('down')
    expect(map.edges.every(edge => edge.flow === (edge.to.region === start.id ? 'right' : 'down'))).toBe(true)
    expect(map.points[0]!.y).toBe((fan!.h - nodeHeight) / 2)
    expect(adaptive(series, { width: 1500, height: 560 }).regions[0]!.placement?.flow).toBe('right')
  })

  it('uses indentation only for a real tree and keeps every edge at a convergence', () => {
    const phone = { width: 320, height: 700 }
    const tree = adaptive(parallel, phone)
    expect(tree.regions[0]!.placement?.flow).toBe('tree')
    expect(tree.width).toBeLessThan(phone.width)
    expect(tree.points.slice(1).every((p, i) => p.x > 0 && p.y >= tree.points[i]!.y + nodeHeight + 12)).toBe(true)
    const joined = adaptive([...parallel, decision], phone)
    expect(joined.regions[0]!.placement?.flow).not.toBe('tree')
    expect(joined.edges.filter(e => e.to.id === decision.id)).toHaveLength(10)
    expect(joined.points.at(-1)!.y).toBe(joined.points[0]!.y)
  })

  it('keeps the selected tree stem cheap for a very large branch', () => {
    const rows = Array.from({ length: 10000 }, (_, i) => ({ id: 't' + i, refs: [start.id], time: i + 1 }))
    const map = adaptive([start, ...rows], { width: 320, height: 700 })
    const shown = visibleEdges(map, { x: 0, y: 10000, w: 320, h: 700 }, new Set([start.id]))
    expect(shown.length).toBeLessThan(16)
    expect(shown.length).toBeGreaterThan(9)
  })

  it('keeps prior direction near a tie, switches on a large gain, and honors manual browsing', () => {
    const prior = { flow: 'right' as const, stepGap: 56, laneGap: 18 }
    const previous = new Map([['s0', prior]])
    const view = { ...panel, previous }
    expect(adaptive(series.slice(0, 3), { ...view, width: 655 }).regions[0]!.placement?.flow).toBe('right')
    expect(adaptive(series, view).regions[0]!.placement?.flow).toBe('down')
    expect(adaptive(series, { ...view, locked: true }).regions[0]!.placement).toEqual(prior)
  })

  it('reuses only unchanged measurements and drops old regions on edits, resizes and folding', () => {
    const cache = { width: 0, height: 0, blocks: new Map() }
    const rows = [...parallel, ...series]
    const before = adaptive(rows, panel, 2, [], cache)
    const previous = new Map(before.regions.map(r => [r.id, r.placement!]))
    const view = { ...panel, previous }
    const changed = [...rows, decision]
    const after = adaptive(changed, view, 2, [], cache)
    expect(after.regions[1]!.placement).toBe(before.regions[1]!.placement)
    expect(after).toEqual(adaptive(changed, view, 2))
    const edited = changed.map(n => n.id === 's5' ? { ...n, refs: ['s1'] } : n)
    expect(adaptive(edited, view, 2, [], cache)).toEqual(adaptive(edited, view, 2))
    const wide = { ...view, width: 1450, height: 550 }
    expect(adaptive(edited, wide, 2, [], cache)).toEqual(adaptive(edited, wide, 2))
    expect(adaptive(edited, wide, 2, ['research'], cache)).toEqual(adaptive(edited, wide, 2, ['research']))
    expect(cache.blocks.size).toBe(0)
  })
})
