import { describe, expect, it } from 'vitest'
import { compactBudget, compactPath, showCompactTitle, visibleTitles } from './work-density'
import { layoutWork, nodeHeight, nodeWidth } from './work-layout'

const root = { id: 'w_1', refs: [], time: 0 }
const leaves = Array.from({ length: 10 }, (_, i) => ({ id: 'w_' + (i + 2), refs: [root.id], time: i + 1 }))

describe('work graph semantic zoom', () => {
  it.each([320, 540])('shows the topic and readable titles instead of a row of ellipses at %ipx', width => {
    const layout = layoutWork([root, ...leaves], { width, height: 700 })
    const budget = compactBudget(.45)
    const label = '智能工具的技术趋势与用户研究'
    expect(layout.points.filter(p => showCompactTitle(p, label, true, budget)).map(p => p.id)).toEqual([root.id])
    expect(showCompactTitle(layout.points[1]!, '调研', true, budget)).toBe(true)
    expect(showCompactTitle(layout.points[1]!, '调研用户习惯', true, compactBudget(.58))).toBe(true)
  })

  it('keeps a merge visible even when its predecessors are dots', () => {
    const join = { id: 'w_12', time: 12, refs: leaves.map(p => p.id) }
    const layout = layoutWork([root, ...leaves, join], { width: 540, height: 700 })
    expect(showCompactTitle(layout.points.at(-1)!, '多方验证后的判断依据', false, compactBudget(.38))).toBe(true)
  })

  it.each([320, 540])('connects a hidden leaf label to its actual dot at %ipx', width => {
    const edge = layoutWork([root, ...leaves], { width, height: 700 }).edges[0]!
    expect(compactPath(edge, new Set())).toBe(edge.path)
    expect(compactPath(edge, new Set([edge.to.id]))).toBe(edge.path + 'L' +
      (edge.to.x + nodeWidth / 2) + ' ' + (edge.to.y + nodeHeight / 2))
  })

  it('prioritizes the focused area across row and column boundaries', () => {
    const active = { left: 210, top: 33, width: 132, priority: 1 }
    const other = { left: 12, top: 4, width: 226, priority: 0 }
    const adjacent = { left: 342, top: 56, width: 112, priority: 0 }
    expect(visibleTitles([other, active, adjacent])).toEqual([active, adjacent])
  })
})
