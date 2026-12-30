import type { WorkPoint } from './work-layout'

// Membership can be recorded after the work. Resolve nested topics before
// walking the timeline and give a shared item just one place on the map.
function topics(rows: WorkPoint[], ids: Set<string>, shared: Set<string>) {
  const owner = new Map<string, string>()
  for (const { id, includes } of rows) {
    if (!includes?.length) continue
    if (!owner.has(id)) owner.set(id, id)
    for (const child of includes) {
      if (!ids.has(child)) continue
      const prior = owner.get(child)
      if (prior && prior !== child && prior !== id) shared.add(child)
      else owner.set(child, id)
    }
  }
  // Topic membership is acyclic. Compress each path once, including
  // deeply nested topics, without recursing on the JavaScript stack.
  for (const [id, parent] of owner) {
    let head = parent
    while (owner.get(head) !== head) head = owner.get(head)!
    let child = id
    while (owner.get(child) !== head) {
      const next = owner.get(child)!
      owner.set(child, head)
      child = next
    }
  }
  return owner
}

// A fork may survive deletion of its original goal. Keep the remaining
// siblings together when they cite the same absent parent or join directly
// before any of them has established an independent line of work.
function siblings(rows: WorkPoint[], ids: Set<string>, owner: Map<string, string>, shared: Set<string>) {
  const bare = new Set<string>()
  const origins = new Map<string, string>()
  for (const { id, refs } of rows) {
    if (!owner.has(id) && !refs.some(ref => ids.has(ref))) {
      if (!refs.length) bare.add(id)
      else if (refs.length === 1) {
        const origin = refs[0]!
        if (!origins.has(origin)) origins.set(origin, id)
        owner.set(id, origins.get(origin)!)
      }
    }
    if (refs.length > 1 && !owner.has(id) && refs.every(ref => bare.has(ref))) {
      // A common join alone is a layout hint, not proof of ownership.
      for (const ref of refs) {
        owner.set(ref, refs[0]!)
        shared.add(ref)
      }
    }
    for (const ref of refs) bare.delete(ref)
  }
}

// Regions are only a visual partition. Cross-links never merge established
// projects. No membership is written to a node or added to its references.
export function workRegions(rows: WorkPoint[]) {
  const groups = new Map<string, WorkPoint[]>()
  const shared = new Set<string>()
  const ids = new Set<string>()
  let roots = 0, hasTopics = false, incomplete = false
  for (const row of rows) {
    if (!row.refs.length) roots++
    else if (!row.refs.every(id => ids.has(id))) incomplete = true
    if (row.includes?.length) hasTopics = true
    ids.add(row.id)
  }
  if (!hasTopics && roots === 1 && !incomplete) {
    groups.set(rows[0]!.id, rows)
    return { groups, shared }
  }
  const owner = topics(rows, ids, shared)
  siblings(rows, ids, owner, shared)
  for (const item of rows) {
    const assigned = owner.get(item.id)
    let region = assigned || item.id
    let largest = 0
    if (!assigned) {
      for (const id of item.refs) {
        const source = owner.get(id)
        if (!source) continue
        const size = groups.get(source)?.length ?? 0
        if (size > largest) { region = source; largest = size }
      }
      owner.set(item.id, region)
    }
    const group = groups.get(region)
    if (group) group.push(item)
    else groups.set(region, [item])
    let cross = false
    for (const id of item.refs) {
      const source = owner.get(id)
      if (!assigned && (!source || shared.has(id))) shared.add(item.id)
      if (source && source !== region) {
        shared.add(id)
        cross = true
      }
    }
    if (cross && !assigned) {
      // A dependency of a different project must survive a region action.
      // Protect both sides of a join regardless of its display location.
      for (const id of item.refs) shared.add(id)
      shared.add(item.id)
    }
  }
  return { groups, shared }
}
