import { workRegions } from './work-regions.ts'

export interface WorkPoint {
  id: string
  time: number
  refs: string[]
  includes?: string[]
}
export interface WorkPosition extends WorkPoint {
  x: number
  y: number
  root: string
  region: string
  junction: boolean
  parallel?: boolean
  hasChildren?: boolean
  folded?: number
  spacing?: number
}
export interface WorkPlacement {
  flow: 'right' | 'down' | 'tree'
  laneGap: number
  stepGap: number
}
export interface WorkViewport {
  width: number
  height: number
  previous?: Map<string, WorkPlacement>
  locked?: boolean
}
export interface WorkRegion extends WorkRect {
  id: string
  ids: string[]
  selectable: string[]
  placement?: WorkPlacement
}
export interface WorkEdge {
  from: WorkPosition
  to: WorkPosition
  path: string
  flow: WorkPlacement['flow']
  cross?: boolean
  weak?: boolean
  folded?: boolean
}
export interface WorkLayout {
  points: WorkPosition[]
  edges: WorkEdge[]
  regions: WorkRegion[]
  hiddenBy: Map<string, string>
  width: number
  height: number
}
export const nodeWidth = 184
export const nodeHeight = 52
const columnWidth = nodeWidth + 64
const laneHeight = nodeHeight + 52
const cardStep = nodeWidth + 16

export function workColumns(width: number) {
  // Reserve the same 14px margin used by the initial fit on both sides.
  return Math.max(1, Math.floor((width - 28 + 16) / cardStep))
}

interface Branch { count: number; low: number; high: number }

// A join spans all visible inputs, even if their shared origin was deleted.
// A shared row/column keeps its assigned slots to avoid collisions.
function balance(points: WorkPosition[], positions: Map<string, WorkPosition>, branches: Map<string, Branch>) {
  const spans = new Map<string, [number, number]>()
  for (let i = 0; i < points.length; i++) {
    const p = points[i]!
    const branch = branches.get(p.id)
    if (branch?.count !== 1) p.junction = true
    if (p.x === points[i - 1]?.x || p.x === points[i + 1]?.x) {
      p.parallel = true
      continue
    }
    let low = Infinity, high = -Infinity
    for (const id of p.refs) {
      const parent = positions.get(id)
      if (parent?.region !== p.region) continue
      const span = spans.get(id)
      low = Math.min(low, span?.[0] ?? parent.y)
      high = Math.max(high, span?.[1] ?? parent.y)
    }
    if (low < high) {
      spans.set(p.id, [low, high])
      p.y = (low + high) / 2
    } else if (branch && branch.low < branch.high) {
      p.y = (branch.low + branch.high) / 2
    }
  }
}

interface RegionBlock {
  region: WorkRegion
  items: WorkPosition[]
}

// The layout worker can reuse the last set of relative node positions.
// Do not retain links, rendered content or a history of previous layouts.
export interface WorkMeasurements {
  width: number
  height: number
  blocks: Map<string, RegionBlock>
}

function reuseBlock(old: RegionBlock, region: WorkRegion, items: WorkPosition[], placement: WorkPlacement) {
  const prior = old.region.placement
  if (!prior || prior.flow !== placement.flow || prior.laneGap !== placement.laneGap ||
    prior.stepGap !== placement.stepGap || old.items.length !== items.length) return false
  for (let i = 0; i < items.length; i++) {
    const a = items[i]!, b = old.items[i]!
    if (a.id !== b.id || a.time !== b.time || a.refs.length !== b.refs.length ||
      a.refs.some((id, j) => id !== b.refs[j])) return false
  }
  for (let i = 0; i < items.length; i++) {
    const p = items[i]!, prev = old.items[i]!
    p.x = prev.x - old.region.x
    p.y = prev.y - old.region.y
    p.root = prev.root
    p.junction = prev.junction
    if (prev.parallel) p.parallel = true
    if (prev.spacing) p.spacing = prev.spacing
  }
  region.w = old.region.w
  region.h = old.region.h
  region.placement = prior
  return true
}

export function layoutWork(input: WorkPoint[], view: WorkViewport, columns = workColumns(view.width), folded: string[] = [], cache?: WorkMeasurements): WorkLayout {
  const ordered = [...input].sort((a, b) => a.time - b.time || Number(a.id.slice(2)) - Number(b.id.slice(2)))
  const previous = cache && cache.width === view.width && cache.height === view.height ? cache.blocks : undefined
  if (cache) {
    cache.blocks = new Map()
    cache.width = view.width
    cache.height = view.height
  }
  const layout: WorkLayout = { points: [], regions: [], edges: [], width: 0, height: 0, hiddenBy: new Map() }
  if (ordered.every(row => !row.refs.length && !row.includes?.length)) {
    arrange(layout, [], ordered.map(row => toPosition(row, row.id)), new Set(), columns)
    return layout
  }
  const { groups, shared } = workRegions(ordered)
  const positions = new Map<string, WorkPosition>()
  const collapsed = new Set(folded)
  const blocks: RegionBlock[] = []
  const separate: WorkPosition[] = []
  const redirected = new Map<string, string[]>()
  const placements = new Map<string, WorkPlacement>()

  for (const [id, rows] of groups) {
    const items: WorkPosition[] = []
    for (const row of rows) {
      // Stop folding at joins, topic boundaries and shared evidence. The
      // surrogate line to the next join is dashed and never becomes a ref.
      let refs = row.refs
      if (refs.length === 1 && !shared.has(row.id) && row.id !== id) {
        const source = refs[0]!
        const parent = positions.get(layout.hiddenBy.get(source) ?? source)
        if (parent?.region === id) {
          parent.hasChildren = true
          if (collapsed.has(parent.id)) {
            layout.hiddenBy.set(row.id, parent.id)
            parent.folded = (parent.folded ?? 0) + 1
            continue
          }
        }
      }
      if (layout.hiddenBy.size && refs.some(ref => layout.hiddenBy.has(ref))) {
        redirected.set(row.id, refs)
        refs = [...new Set(refs.map(ref => layout.hiddenBy.get(ref) ?? ref))]
      }
      const point = toPosition(row, id, refs)
      positions.set(row.id, point)
      items.push(point)
    }
    if (rows.length === 1) { separate.push(items[0]!); continue }
    const ids = rows.map(p => p.id)
    const selectable = shared.size ? ids.filter(id => !shared.has(id)) : ids
    const region: WorkRegion = { id, x: 0, y: 0, w: 0, h: 0, ids, selectable }
    // Fold shortcuts and topic membership can change outside this block.
    const reusable = cache && groups.size > 1 && !folded.length && !items.some(p => p.includes?.length)
    const old = reusable && previous?.get(id)
    const placement = view.previous?.get(id)
    if (!old || !placement || !reuseBlock(old, region, items, placement)) measure(items, region, positions, view, columns)
    if (region.placement) placements.set(id, region.placement)
    const block = { region, items }
    if (reusable) cache.blocks.set(id, block)
    blocks.push(block)
  }

  arrange(layout, blocks, separate, shared, columns)
  for (const to of layout.points) {
    const placement = placements.get(to.region)
    const original = redirected.get(to.id)
    const actual = original && new Set(original)
    for (const id of to.refs) {
      const from = positions.get(id)
      if (!from) continue
      const cross = from.region !== to.region
      const flow = cross || !placement ? (Math.abs(from.x - to.x) < nodeWidth + 40 ? 'down' : 'right') : placement.flow
      const edge: WorkEdge = { from, to, flow, path: path(from, to, flow) }
      if (cross) edge.cross = true
      if (actual && !actual.has(id)) edge.folded = true
      if (cross) edge.weak = true
      else if (to.refs.length > 1 && placement) {
        const between = flow === 'down' ? to.y - from.y - nodeHeight : to.x - from.x - nodeWidth
        if (between > placement.stepGap) edge.weak = true
      }
      layout.edges.push(edge)
    }
    if (original) to.refs = original
  }
  return layout
}

function toPosition(row: WorkPoint, region: string, refs = row.refs): WorkPosition {
  return { ...row, refs, region, root: row.id, x: 0, y: 0, junction: true }
}

// A region may contain an older diagram and unrelated members that were
// collected under a topic later. A topic never creates a causal arrow.
function measure(items: WorkPosition[], region: WorkRegion, positions: Map<string, WorkPosition>, view: WorkViewport, columns: number) {
  let diagram = items
  const cards: WorkPosition[] = []
  let heading: WorkPosition | undefined
  if (items.some(p => p.includes?.length)) {
    const active = new Set<string>()
    for (const p of items) for (const id of p.refs) {
      if (positions.get(id)?.region === region.id) { active.add(id); active.add(p.id) }
    }
    diagram = []
    for (const p of items) {
      if (active.has(p.id)) diagram.push(p)
      else if (p.id === region.id) heading = p
      else cards.push(p)
    }
    if (heading) {
      items.splice(items.indexOf(heading), 1)
      items.unshift(heading)
    }
  }
  const grid = placeCards(cards, columns)
  const graph = timeline(diagram, positions, region, view)
  region.w = Math.max(graph.width, grid.width, nodeWidth)
  if (heading) {
    heading.x = (region.w - nodeWidth) / 2
    region.h = nodeHeight
  }
  if (diagram.length) {
    const top = heading ? nodeHeight + 24 : 0
    for (const p of diagram) { p.x += (region.w - graph.width) / 2; p.y += top }
    region.h = top + graph.height
  }
  if (cards.length) {
    const top = region.h + (diagram.length ? 52 : heading ? 24 : 0)
    for (const p of cards) { p.x += (region.w - grid.width) / 2; p.y += top }
    region.h = top + grid.height
  }
}

// Start with a readable grid. As the map grows, fill a new column on the
// right, then two rows below. Old cells never change when a new one arrives.
function columnAt(i: number, columns: number, rows = columns * 2) {
  if (i < columns * rows) return i % columns
  if (i < rows * rows / 2) return Math.floor(i / rows)
  const side = Math.floor(Math.sqrt(i / 2))
  const offset = i - 2 * side * side
  return offset < side * 2 ? side : (offset - side * 2) % (side + 1)
}

function placeCards(cards: WorkPosition[], columns: number) {
  // Independent records still wrap to the panel for the first two dozen.
  const rows = Math.max(columns, Math.ceil(12 / columns)) * 2
  const tops: number[] = []
  let width = 0, height = 0
  for (let i = 0; i < cards.length; i++) {
    const slot = columnAt(i, columns, rows)
    const card = cards[i]!
    card.x = slot * cardStep
    card.y = tops[slot] ?? 0
    card.spacing = nodeHeight + 16
    tops[slot] = card.y + nodeHeight + 16
    width = Math.max(width, card.x + nodeWidth)
    height = Math.max(height, card.y + nodeHeight)
  }
  return { width, height }
}

// Pack regions into columns independent of zoom. Reserve title space above
// each area and use local coordinates so changes don't reflow other diagrams.
function arrange(layout: WorkLayout, blocks: RegionBlock[], cards: WorkPosition[], shared: Set<string>, columns: number) {
  const slots = columns < 4 ? 2 : 3
  const widths: number[] = []
  const tops: number[] = []
  for (let i = 0; i < blocks.length; i++) {
    const slot = columnAt(i, slots)
    widths[slot] = Math.max(widths[slot] ?? nodeWidth + 2 * columnWidth, blocks[i]!.region.w)
  }
  let x = 0
  const starts = widths.map(w => { const start = x; x += w + 208; return start })
  for (let i = 0; i < blocks.length; i++) {
    const { items, region } = blocks[i]!
    const slot = columnAt(i, slots)
    region.x = starts[slot]!
    region.y = tops[slot] ?? 0
    tops[slot] = region.y + Math.max(region.h, laneHeight + nodeHeight) + 184
    for (const point of items) {
      point.x += region.x
      point.y += region.y
      layout.points.push(point)
    }
    layout.regions.push(region)
    layout.width = Math.max(layout.width, region.x + region.w)
    layout.height = Math.max(layout.height, region.y + region.h)
  }
  const top = blocks.length ? layout.height + 184 : 0
  const grid = placeCards(cards, columns)
  if (cards.length) {
    layout.width = Math.max(layout.width, grid.width)
    layout.height = top + grid.height
  }
  for (const card of cards) {
    card.y += top
    layout.points.push(card)
    const ids = [card.id]
    layout.regions.push({ id: card.id, ids, selectable: shared.has(card.id) ? [] : ids, x: card.x, y: card.y, w: nodeWidth, h: nodeHeight })
  }
}

// Rank once in steps (x) and parallel lanes (y). A transposition has the
// same crossings and joins, so evaluating both views needs no second graph.
function timeline(ordered: WorkPosition[], positions: Map<string, WorkPosition>, region: WorkRegion, view: WorkViewport) {
  if (!ordered.length) return { width: 0, height: 0 }
  const prior = view.previous?.get(region.id)
  const w = Math.max(1, view.width - 36), h = Math.max(1, view.height - 72)
  if (view.locked && prior ? prior.flow === 'tree' : w < (2 * nodeWidth + 48) * .9) {
    const tree = indentTree(ordered, region, w, h, view.locked ? prior : undefined)
    if (tree) return tree
  }
  const { steps, lanes, divisions, branches } = rank(ordered, positions)
  const extra = (divisions?.size ?? 0) * groupGap
  const place = choosePlacement(w, h, steps, lanes, extra, prior, view.locked)
  region.placement = place
  const down = place.flow === 'down'
  const step = (down ? nodeHeight : nodeWidth) + place.stepGap
  const pitch = (down ? nodeWidth : nodeHeight) + place.laneGap
  // Midpoints must include the extra space between groups. In a uniform
  // grid we can balance directly in lane units, including half-lanes.
  if (divisions?.size && branches) {
    const offsets = [0]
    for (let i = 1; i <= lanes; i++) offsets.push(offsets[i - 1]! + pitch + (divisions.has(i) ? groupGap : 0))
    for (const p of ordered) p.y = offsets[p.y]!
    for (const b of branches.values()) {
      b.low = offsets[b.low]!
      b.high = offsets[b.high]!
    }
  }
  if (branches) balance(ordered, positions, branches)
  const unit = extra ? 1 : pitch
  for (const p of ordered) {
    const along = p.x * step
    p.x = down ? p.y * unit : along
    p.y = down ? along : p.y * unit
    if (down ? step < laneHeight : p.parallel) p.spacing = down ? step : pitch
  }
  return {
    width: nodeWidth + (down ? lanes * pitch + extra : steps * step),
    height: nodeHeight + (down ? steps * step : lanes * pitch + extra),
  }
}

const groupGap = 20
const concurrentMs = 120000

function rank(ordered: WorkPosition[], positions: Map<string, WorkPosition>) {
  // Chains and single-source waves don't need occupancy tables or a
  // reverse pass. Preserve the same time buckets as a mixed timeline.
  const first = ordered[0]!
  const last = ordered.length - 1
  const fan = last > 1 && ordered.every((p, i) => !i || p.refs.length === 1 && p.refs[0] === first.id)
  if (fan || ordered.every((p, i) => !i || p.refs.length === 1 && p.refs[0] === ordered[i - 1]!.id)) {
    let steps = 0, lane = 0, lanes = 0, start = first.time
    for (let i = 1; i <= last; i++) {
      const p = ordered[i]!
      if (!fan || i === 1 || p.time - start > concurrentMs) {
        steps++
        lane = 0
        start = p.time
      }
      p.x = steps
      p.y = lane++
      lanes = Math.max(lanes, p.y)
      p.root = first.id
      p.junction = fan || i === last
      if (fan && (p.y || i < last && ordered[i + 1]!.time - start <= concurrentMs)) p.parallel = true
    }
    first.y = lanes / 2
    return { steps, lanes }
  }
  const branches = new Map<string, Branch>()
  const parents: WorkPosition[] = []
  let column = 0, start = ordered[0]!.time, nextLane = 0
  const occupied = new Map<number, number>()
  const divisions = new Set<number>()
  let lastParent: WorkPosition | undefined
  let lastLane = -1
  for (const item of ordered) {
    parents.length = 0
    for (const id of item.refs) {
      const p = positions.get(id)
      if (p?.region === item.region) parents.push(p)
    }
    const parent = parents[0]
    if (item.time - start > concurrentMs || parents.some(p => p.x === column)) {
      column++
      start = item.time
      occupied.clear()
      lastParent = undefined
    }
    let preferred = nextLane
    for (const p of parents) {
      if (p.root === parent?.root) preferred = Math.min(preferred, p.y)
    }
    let lane = preferred
    while (occupied.has(lane)) lane = occupied.get(lane)!
    nextLane = Math.max(nextLane, lane + 1)
    occupied.set(preferred, lane + 1)
    occupied.set(lane, lane + 1)
    item.x = column
    item.y = lane
    item.root = parent?.root || item.id
    item.junction = parents.length !== 1
    // Keep sibling groups together. Continue straight parallel lanes
    // without adding separators between every pair of successors.
    if (parent && lastParent && parent !== lastParent && lane === lastLane + 1 && (branches.get(lastParent.id)?.count ?? 0) > 1) divisions.add(lane)
    lastParent = parent
    lastLane = lane
    for (const source of parents) {
      const branch = branches.get(source.id)
      if (item.root !== source.root) source.junction = true
      else if (!branch) branches.set(source.id, { count: 1, low: lane, high: lane })
      else {
        branch.count++
        branch.low = Math.min(branch.low, lane)
        branch.high = Math.max(branch.high, lane)
      }
    }
  }
  return { steps: column, lanes: nextLane - 1, branches, divisions }
}

function gap(space: number, size: number, intervals: number, min: number, max: number) {
  return intervals ? Math.max(min, Math.min(max, Math.floor((space - size) / intervals) - size)) : max
}

function choosePlacement(w: number, h: number, steps: number, lanes: number, extra: number, old?: WorkPlacement, locked = false): WorkPlacement {
  if (locked && old && old.flow !== 'tree') return old
  // Compare readable scale after tightening whitespace, before shrinking type.
  // Prefer rightward flow on ties. A growing diagram must gain at least 20%
  // before switching axes, to avoid flipping at each fork and join.
  const right = Math.min(1, w / (nodeWidth + steps * (nodeWidth + 48)), h / (nodeHeight + lanes * (nodeHeight + 12) + extra))
  const down = Math.min(1, w / (nodeWidth + lanes * (nodeWidth + 12) + extra), h / (nodeHeight + steps * (nodeHeight + 48)))
  const vertical = old?.flow === 'down' ? down * 1.2 >= right : down > right * (old?.flow === 'right' ? 1.2 : 1)
  return vertical ? {
    flow: 'down', stepGap: gap(h, nodeHeight, steps, 48, 64), laneGap: gap(w - extra, nodeWidth, lanes, 12, 24),
  } : {
    flow: 'right', stepGap: gap(w, nodeWidth, steps, 48, 64), laneGap: gap(h - extra, nodeHeight, lanes, 12, 24),
  }
}

// On phone-sized canvases a single-parent fork reads as an indented tree.
// Keep the normal graph whenever indentation would hide a join or cross-link.
export const treeIndent = 44
function indentTree(items: WorkPosition[], region: WorkRegion, w: number, h: number, prior?: WorkPlacement) {
  if (items.length < 3) return
  const root = items[0]!
  const children = new Map<string, WorkPosition[]>()
  for (let i = 1; i < items.length; i++) {
    const p = items[i]!
    const parent = p.refs[0]
    if (p.refs.length !== 1 || !parent) return
    const list = children.get(parent)
    if (list) list.push(p)
    else children.set(parent, [p])
  }
  if (children.size === items.length - 1) return
  const laneGap = prior?.laneGap ?? gap(h, nodeHeight, items.length - 1, 12, 24)
  const pitch = laneGap + nodeHeight
  const stack = [root]
  let row = 0, width = nodeWidth
  while (stack.length) {
    const p = stack.pop()!
    width = Math.max(width, p.x + nodeWidth)
    if (width > Math.max(w / .9, nodeWidth + treeIndent) && !prior) return
    p.y = row++ * pitch
    const list = children.get(p.id)
    if (!list) continue
    for (let i = list.length - 1; i >= 0; i--) {
      const child = list[i]!
      child.x = p.x + treeIndent
      stack.push(child)
    }
  }
  if (row !== items.length) return
  region.placement = { flow: 'tree', laneGap, stepGap: 0 }
  for (const p of items) {
    p.root = root.id
    p.junction = p === root || children.get(p.id)?.length !== 1
    p.spacing = pitch
  }
  return { width, height: nodeHeight + (items.length - 1) * pitch }
}

// Never bundle across regions or between two sets of parallel nodes. In
// either case a shared line could suggest a nonexistent dependency.
function separatePath(from: WorkPosition, to: WorkPosition) {
  return from.region !== to.region || (from.parallel && to.parallel)
}

function path(from: WorkPosition, to: WorkPosition, flow: WorkPlacement['flow']) {
  if (flow === 'tree') {
    const x = from.x + treeIndent / 2
    return `M${x} ${from.y + nodeHeight}V${to.y + nodeHeight / 2 - 8}q0 8 8 8H${to.x}`
  }
  const vertical = flow === 'down'
  const forward = vertical ? to.y >= from.y : to.x >= from.x
  const x = from.x + (vertical ? nodeWidth / 2 : forward ? nodeWidth : 0)
  const y = from.y + (vertical ? forward ? nodeHeight : 0 : nodeHeight / 2)
  const dx = to.x + (vertical ? nodeWidth / 2 : forward ? 0 : nodeWidth)
  const dy = to.y + (vertical ? forward ? 0 : nodeHeight : nodeHeight / 2)
  const start = `M${x} ${y}`
  if (dx === x) return start + 'V' + dy
  if (dy === y) return start + 'H' + dx

  if (separatePath(from, to)) {
    const mx = (x + dx) / 2, my = (y + dy) / 2
    return start + (vertical ? `C${x} ${my} ${dx} ${my} ${dx} ${dy}` : `C${mx} ${y} ${mx} ${dy} ${dx} ${dy}`)
  }
  // Shared trunks with 12px rounded corners. Use relative commands for the
  // repeated corners to keep large fan-outs cheap to send from the Worker.
  if (vertical) {
    const trunk = start + 'V' + (dy - 38)
    return dx > x ? trunk + 'q0 12 12 12h' + (dx - x - 24) + 'q12 0 12 12v14'
      : trunk + 'q0 12 -12 12h' + (dx - x + 24) + 'q-12 0 -12 12v14'
  }
  const trunk = start + 'H' + (dx - 44)
  return dy > y ? trunk + 'q12 0 12 12v' + (dy - y - 24) + 'q0 12 12 12h20'
    : trunk + 'q12 0 12 -12v' + (dy - y + 24) + 'q0 -12 12 -12h20'
}

export function neighborhood(layout: WorkLayout, ids: string[]) {
  const result = new Set(ids)
  const focus = new Set(ids)
  for (const { from, to, folded } of layout.edges) {
    if (folded) continue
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

// Edges in a fan share their trunk until the last 12px corner. Drawing a
// separate SVG path to every offscreen sibling can turn 10 visible cards
// into thousands of DOM elements. Keep one representative of each identical
// visible fragment, retaining its actual endpoints and its paint style.
export function visibleEdges(layout: WorkLayout, rect: WorkRect, targets: ReadonlySet<string>) {
  const plain: WorkEdge[] = [], highlighted: WorkEdge[] = []
  const { x, y, w, h } = rect
  const horizontal = new Map<number, Map<WorkPosition | undefined, number>>()
  const downward = new Map<number, Map<WorkPosition | undefined, number>>()
  const treeStems = new Map<WorkPosition, number>()
  for (const edge of layout.edges) {
    const { from, to } = edge
    if (Math.max(from.x, to.x) + nodeWidth < x || Math.min(from.x, to.x) > x + w
      || Math.max(from.y, to.y) + nodeHeight < y || Math.min(from.y, to.y) > y + h) continue
    const on = targets.size && (targets.has(from.id) || targets.has(to.id))
    if (edge.flow === 'tree') {
      // Far descendants share the same visible stem; keep one per style.
      if (to.y > y + h) {
        const style = 1 << ((on ? 2 : 0) | (edge.folded ? 1 : 0))
        const mask = treeStems.get(from) ?? 0
        if (mask & style) continue
        treeStems.set(from, mask | style)
      }
    } else if (!separatePath(from, to)) {
      const vertical = edge.flow === 'down'
      const trunks = vertical ? downward : horizontal
      const start = vertical ? y : x, end = start + (vertical ? h : w)
      const low = (vertical ? x : y) - 20, high = low + (vertical ? w : h) + 40
      const a = vertical ? from.x + nodeWidth / 2 : from.y + nodeHeight / 2
      const b = vertical ? to.x + nodeWidth / 2 : to.y + nodeHeight / 2
      const farA = a < low || a > high
      const farB = b < low || b > high
      if (farA || farB) {
        if (Math.max(a, b) < low || Math.min(a, b) > high) continue
        const trunk = vertical ? to.y - 26 : to.x - 32
        if (farA && trunk - 16 > end || farB && trunk + 16 < start) continue
        // The identity of the visible end matters. With both ends off
        // screen the only visible part is the straight trunk itself.
        const anchor = farA ? (farB ? undefined : to) : from
        let ends = trunks.get(trunk)
        if (!ends) { ends = new Map(); trunks.set(trunk, ends) }
        // One bit per direction, visible end and style combination. Avoid
        // building a temporary composite string for every offscreen edge.
        const bit = 1 << ((a < b ? 1 : 0) | (farA ? 2 : 0) | (on ? 4 : 0) | (edge.weak ? 8 : 0) | (edge.folded ? 16 : 0))
        const mask = ends.get(anchor) ?? 0
        if (mask & bit) continue
        ends.set(anchor, mask | bit)
      }
    }
    if (on) highlighted.push(edge)
    else plain.push(edge)
  }
  return plain.concat(highlighted)
}
