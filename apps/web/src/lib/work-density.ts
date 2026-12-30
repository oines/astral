import { nodeHeight, nodeWidth, treeIndent, type WorkEdge, type WorkPosition } from './work-layout'

// The compact card reserves 20px for its border, inset and state dot.
// Use whole 11px characters to avoid measuring DOM text during a gesture.
export function compactBudget(scale: number) {
  const lines = nodeHeight * scale >= 30 ? 2 : 1
  return lines * Math.floor((nodeWidth * scale - 20) / 11)
}

export function showCompactTitle(p: WorkPosition, title: string, active: boolean, budget: number) {
  // Keep landmarks. A row of parallel leaves is not a row of decisions.
  if (p.id === p.region || !p.parallel && (p.refs.length > 1 || p.junction && p.hasChildren)) return true
  if (!p.junction && !active) return false
  for (const char of title) {
    budget -= char.charCodeAt(0) < 128 ? .6 : 1
    if (budget < 0) return false
  }
  return true
}

// The layout terminates edges at card borders. Continue only the actual
// incoming/outgoing edges to the dot, retaining their selection styles.
export function compactPath(edge: WorkEdge, dots: ReadonlySet<string>) {
  const { from, to } = edge
  let path = edge.path
  if (dots.has(from.id)) {
    const x = from.x + nodeWidth / 2, y = from.y + nodeHeight / 2
    if (edge.flow === 'tree') path = `M${x} ${y}H${from.x + treeIndent / 2}V${from.y + nodeHeight}` + path
    else if (edge.flow === 'down') path = `M${x} ${y}V${y + Math.sign(to.y - from.y) * nodeHeight / 2}` + path
    else path = `M${x} ${y}H${x + Math.sign(to.x - from.x) * nodeWidth / 2}` + path
  }
  if (dots.has(to.id)) path += 'L' + (to.x + nodeWidth / 2) + ' ' + (to.y + nodeHeight / 2)
  return path
}

// Labels live in screen space. Reserve the actual span, not just the
// origin: neighbouring regions can have very different aspect ratios.
export function visibleTitles<T extends { left: number; top: number; width: number; priority: number }>(labels: T[]) {
  const rows = new Map<number, T[]>()
  const line = 32
  return labels.sort((a, b) => b.priority - a.priority).filter(label => {
    const index = Math.floor(label.top / line)
    for (let i = index - 1; i <= index + 1; i++) {
      if (rows.get(i)?.some(prev => Math.abs(prev.top - label.top) < line &&
        prev.left < label.left + label.width && label.left < prev.left + prev.width)) return false
    }
    const row = rows.get(index)
    if (row) row.push(label)
    else rows.set(index, [label])
    return true
  })
}
