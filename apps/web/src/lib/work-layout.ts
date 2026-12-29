// Only explicitly listed dependencies become edges. The first incoming edge
// proposes a lane, it never changes the actual reference set.
export interface WorkPoint {
  id: string
  time: number
  refs: string[]
}
export interface WorkPosition extends WorkPoint {
  x: number
  y: number
  root: string
  junction: boolean
}
export interface WorkLayout {
  points: WorkPosition[]
  edges: { from: WorkPosition; to: WorkPosition; path: string }[]
  width: number
  height: number
}
export const nodeWidth = 184
export const nodeHeight = 52
const columnWidth = nodeWidth + 64
const laneHeight = nodeHeight + 52

interface Branch { count: number; low: number; high: number }

// Balance a fork around its origin, and a join around its contributing
// lanes. A shared row/column keeps its assigned slots to avoid collisions.
function balance(points: WorkPosition[], positions: Map<string, WorkPosition>, branches: Map<string, Branch>, vertical: boolean) {
  const axis = vertical ? 'y' : 'x'
  const lane = vertical ? 'x' : 'y'
  const spans = new Map<string, [number, number]>()
  for (let i = 0; i < points.length; i++) {
    const p = points[i]!
    const branch = branches.get(p.id)
    if (branch?.count !== 1) p.junction = true
    if (p[axis] === points[i - 1]?.[axis] || p[axis] === points[i + 1]?.[axis]) continue
    let low = Infinity, high = -Infinity
    for (const id of p.refs) {
      const parent = positions.get(id)
      if (!parent || parent.root !== p.root) continue
      const span = spans.get(id)
      low = Math.min(low, span?.[0] ?? parent[lane])
      high = Math.max(high, span?.[1] ?? parent[lane])
    }
    if (low < high) {
      spans.set(p.id, [low, high])
      p[lane] = (low + high) / 2
    } else if (branch && branch.low < branch.high) {
      p[lane] = (branch.low + branch.high) / 2
    }
  }
}

export function layoutWork(input: WorkPoint[], vertical: boolean): WorkLayout {
  const ordered = [...input].sort((a, b) => a.time - b.time)
  const positions = new Map<string, WorkPosition>()
  const edges: WorkLayout['edges'] = []
  const branches = new Map<string, Branch>()
  const parents: WorkPosition[] = []
  let column = 0, start = ordered[0]?.time ?? 0, nextLane = 0
  const occupied = new Map<number, number>()
  const width = vertical ? nodeWidth + 16 : columnWidth
  for (const item of ordered) {
    parents.length = 0
    for (const id of item.refs) {
      const p = positions.get(id)
      if (p) parents.push(p)
    }
    const parent = parents[0]
    // Preserve the relative order of events while allowing concurrent work
    // to share a column. Long idle periods consume no additional columns.
    if (item.time - start > 120000 || parents.some(p => (vertical ? p.y : p.x) === column * (vertical ? laneHeight : width))) {
      column++
      start = item.time
      occupied.clear()
    }
    // Jump past whole occupied ranges, including large fan-outs from one parent.
    // A repeated fan-out and merge should stay within its own region even
    // when reports arrive in reverse order. Cross-region links never move it.
    let preferred = nextLane
    for (const p of parents) {
      if (p.root === parent?.root) preferred = Math.min(preferred, vertical ? p.x / width : p.y / laneHeight)
    }
    let lane = preferred
    while (occupied.has(lane)) lane = occupied.get(lane)!
    nextLane = Math.max(nextLane, lane + 1)
    occupied.set(preferred, lane + 1)
    occupied.set(lane, lane + 1)
    const point: WorkPosition = {
      ...item,
      x: (vertical ? lane : column) * width,
      y: (vertical ? column : lane) * laneHeight,
      root: parent?.root || item.id, junction: parents.length !== 1,
    }
    positions.set(item.id, point)
    for (const source of parents) {
      const branch = branches.get(source.id)
      const pos = vertical ? point.x : point.y
      if (branch) branch.count++
      if (point.root !== source.root) {
        source.junction = true
      } else if (!branch) {
        branches.set(source.id, { count: 1, low: pos, high: pos })
      } else {
        branch.low = Math.min(branch.low, pos)
        branch.high = Math.max(branch.high, pos)
      }
    }
  }
  const points = [...positions.values()]
  balance(points, positions, branches, vertical)
  for (const point of points) {
    for (const id of point.refs) {
      const from = positions.get(id)
      if (!from) continue
      const x = from.x + (vertical ? nodeWidth / 2 : nodeWidth)
      const y = from.y + (vertical ? nodeHeight : nodeHeight / 2)
      const dx = point.x + (vertical ? nodeWidth / 2 : 0)
      const dy = point.y + (vertical ? 0 : nodeHeight / 2)
      // Keep long links in their lane until the final gap. Straight ends
      // give every arrow the same tangent at the node boundary.
      let path = `M${x} ${y}`
      if (dx === x) path += `V${dy}`
      else if (dy === y) path += `H${dx}`
      else if (vertical) path += `V${dy - 48}c0 34,${dx - x} 10,${dx - x} 40v8`
      else path += `H${dx - 60}c42 0,14 ${dy - y},52 ${dy - y}h8`
      edges.push({ from, to: point, path })
    }
  }
  return {
    points, edges,
    width: Math.max(0, (vertical ? nextLane - 1 : column) * width) + nodeWidth,
    height: Math.max(0, (vertical ? column : nextLane - 1) * laneHeight) + nodeHeight,
  }
}

export function neighborhood(layout: WorkLayout, ids: string[]) {
  const result = new Set(ids)
  const focus = new Set(ids)
  for (const { from, to } of layout.edges) {
    if (focus.has(from.id)) result.add(to.id)
    if (focus.has(to.id)) result.add(from.id)
  }
  return result
}

export interface WorkRect { x: number; y: number; w: number; h: number }
export function intersects(rect: WorkRect, point: WorkPosition) {
  return point.x <= rect.x + rect.w && point.y <= rect.y + rect.h
    && rect.x <= point.x + nodeWidth && rect.y <= point.y + nodeHeight
}
