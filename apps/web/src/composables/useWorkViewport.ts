import { computed, onBeforeUnmount, ref, shallowRef, watch, type ShallowRef } from 'vue'
import { useElementSize } from '@vueuse/core'
import { useAuthStore } from '../stores/auth'
import { useAstralConnection } from '../connection'
import { intersects, layoutWork, neighborhood, nodeHeight, nodeWidth, workColumns, type WorkLayout, type WorkPlacement, type WorkPoint, type WorkPosition, type WorkRegion, type WorkViewport } from '../lib/work-layout'
import type { WorkNode } from '../lib/work-graph'

export interface MapProps {
  bot: string
  session: string
  points: WorkPoint[]
  nodes: Map<string, WorkNode>
  focus: string[]
  selected: string[]
}
interface Camera { id: string; x: number; y: number; scale: number }

function significantResize(w: number, h: number, oldW: number, oldH: number) {
  return Math.abs(w - oldW) >= oldW * .15 || Math.abs(h - oldH) >= oldH * .15
}

export function useWorkViewport(props: MapProps, viewport: Readonly<ShallowRef<HTMLElement | null>>) {
  const { width, height } = useElementSize(viewport)
  const layout = shallowRef<WorkLayout>(layoutWork([], { width: 0, height: 0 }))
  const positions = computed(() => new Map(layout.value.points.map(p => [p.id, p])))
  const regions = computed(() => new Map(layout.value.regions.map(r => [r.id, r])))
  const panX = ref(0), panY = ref(0), scale = ref(1)
  const bounds = computed(() => ({
    x: -panX.value / scale.value, y: -panY.value / scale.value,
    w: width.value / scale.value, h: height.value / scale.value,
  }))
  const follow = ref(true)
  const fresh = shallowRef(new Set<string>())
  const account = useAuthStore().status?.username
  const scope = [useAstralConnection().url(''), account, props.bot]
  const foldKey = 'astral.work.folds.' + JSON.stringify(scope)
  // A tiny zoom chosen for the old single-axis map can hide the very first
  // readable view of a region. Keep fold choices independent of the camera.
  const cameraKey = 'astral.work.view.v2.' + JSON.stringify([...scope, props.session])
  let initial: Camera | undefined
  const folded = shallowRef<string[]>([])
  try {
    const ids: unknown = JSON.parse(localStorage.getItem(foldKey) || '[]')
    if (Array.isArray(ids)) folded.value = ids.filter(id => typeof id === 'string' && props.nodes.has(id))
    const view = JSON.parse(sessionStorage.getItem(cameraKey) || 'null')
    if (view && props.nodes.has(view.id) && Number.isFinite(view.x) && Number.isFinite(view.y) && view.scale > 0 && view.scale <= 2.5) initial = view
  } catch { /* Storage is optional for embedded clients. */ }
  watch(folded, ids => {
    try { localStorage.setItem(foldKey, JSON.stringify(ids)) } catch { /* Keep the in-memory state. */ }
  })
  const activity = computed(() => {
    const ids: string[] = []
    let recent: WorkNode | undefined, running: WorkNode | undefined
    for (const n of props.nodes.values()) {
      if (n.status === 'running') {
        ids.push(n.id)
        if (!running || running.session_id !== props.session && n.session_id === props.session) running = n
      }
      if (!recent && n.session_id === props.session) recent = n
    }
    return { ids, initial: running || recent || props.nodes.values().next().value }
  })
  function branch(id: string) { return positions.value.get(id) }
  function visibleID(id: string) { return layout.value.hiddenBy.get(id) ?? id }
  // The render window includes overscan. Count only actual running items,
  // using the viewport itself and counting hidden children individually.
  const runningAway = computed(() => {
    let count = 0
    for (const id of activity.value.ids) {
      const p = branch(id)
      if (p ? !intersects(bounds.value, p) : layout.value.hiddenBy.has(id)) count++
    }
    return count
  })
  function regionTitle(id: string) {
    const region = branch(visibleID(id))?.region
    return region && region !== id ? props.nodes.get(region)?.title : undefined
  }
  function nearest() {
    let best: WorkPosition | undefined, distance = Infinity
    const x = (width.value / 2 - panX.value) / scale.value - nodeWidth / 2
    const y = (height.value / 2 - panY.value) / scale.value - nodeHeight / 2
    for (const p of layout.value.points) {
      if (!props.nodes.has(p.id)) continue
      const d = (p.x - x) ** 2 + (p.y - y) ** 2
      if (d < distance) { distance = d; best = p }
    }
    return best
  }
  function capture(id?: string): Camera | undefined {
    // Keep the card being read under the pointer. A selection left behind
    // after a pan should no longer pull the camera back to another region.
    const target = props.selected.length === 1 ? props.selected[0] : props.focus[0]
    const point = target && branch(target)
    const p = (id && branch(id)) || (point && intersects(bounds.value, point) ? point : nearest())
    if (!p) return
    return { id: p.id, x: (panX.value - width.value / 2) / scale.value + p.x, y: (panY.value - height.value / 2) / scale.value + p.y, scale: scale.value }
  }
  function restore(c?: Camera) {
    const p = c && branch(visibleID(c.id))
    if (!c || !p) return false
    scale.value = c.scale
    panX.value = width.value / 2 + (c.x - p.x) * c.scale
    panY.value = height.value / 2 + (c.y - p.y) * c.scale
    return true
  }
  let previous: Camera | undefined
  let animation = 0
  let reveal: (() => void) | undefined
  function interrupt() {
    if (animation) cancelAnimationFrame(animation)
    animation = 0
    reveal = undefined
    follow.value = false
  }
  function position(x: number, y: number, k: number, smooth = false) {
    if (animation) cancelAnimationFrame(animation)
    const ox = panX.value, oy = panY.value, ok = scale.value
    const start = performance.now()
    function apply(t: number) {
      const f = 1 - (1 - t) ** 3
      panX.value = ox + (x - ox) * f
      panY.value = oy + (y - oy) * f
      scale.value = ok + (k - ok) * f
      animation = t < 1 ? requestAnimationFrame(now => apply(Math.min(1, Math.max(0, now - start) / 220))) : 0
    }
    apply(smooth && !matchMedia('(prefers-reduced-motion: reduce)').matches ? 0 : 1)
  }
  function frame(rect: { x: number; y: number; w: number; h: number }, anchor?: WorkPosition, fit = false, smooth = false) {
    const { x, y, w, h } = rect
    if (!width.value || !height.value || !w || !h) return
    const k = Math.max(fit ? .00001 : .9, Math.min(1, (width.value - 36) / w, (height.value - 72) / h))
    function align(view: number, start: number, size: number, target: number, margin: number) {
      const min = view - margin - (start + size) * k, max = margin - start * k
      return Math.round(min >= max || !anchor ? (min + max) / 2 : Math.max(min, Math.min(max, view / 2 - target * k)))
    }
    position(align(width.value, x, w, (anchor?.x ?? 0) + nodeWidth / 2, 16),
      align(height.value, y, h, (anchor?.y ?? 0) + nodeHeight / 2, 20), k, smooth)
  }
  function fit() {
    interrupt()
    reveal = () => frame({ x: 0, y: 0, w: layout.value.width, h: layout.value.height }, undefined, true, true)
    requestLayout(true)
  }
  function center(ids: string[] = [], smooth = false) {
    const map = layout.value
    if (!map.points.length) return
    const current = activity.value.initial && branch(visibleID(activity.value.initial.id))
    const target = branch(visibleID(ids[0] || '')) || current || map.points[0]!
    if (!ids.length) {
      const region = regions.value.get(target.region)
      if (region && map.regions.length > 1 && (map.width > width.value * 1.15 || map.height > height.value * 1.15)) {
        frame(region, target, false, smooth)
      } else frame({ x: 0, y: 0, w: map.width, h: map.height }, target, false, smooth)
      return
    }
    const near = neighborhood(map, ids)
    for (const id of ids) for (const child of props.nodes.get(id)?.includes ?? []) near.add(child)
    for (const p of props.nodes.values()) if (p.includes?.some(id => near.has(id))) near.add(p.id)
    frame(extent(near, target), target, false, smooth)
  }
  function extent(ids: Iterable<string>, target: WorkPosition) {
    let x = target.x, y = target.y, right = x, bottom = y
    for (const id of ids) {
      const p = branch(id)
      if (!p) continue
      x = Math.min(x, p.x); y = Math.min(y, p.y)
      right = Math.max(right, p.x); bottom = Math.max(bottom, p.y)
    }
    return { x, y, w: right - x + nodeWidth, h: bottom - y + nodeHeight }
  }
  function enter(region: WorkRegion) {
    interrupt()
    frame(region, branch(region.id), false, true)
  }
  let folding: string | undefined
  function toggleFold(id: string) {
    interrupt()
    folding = id
    folded.value = folded.value.includes(id) ? folded.value.filter(item => item !== id) : [...folded.value, id]
  }
  function expandAll() { folded.value = [] }
  function expandFor(ids: string[], resume: () => void) {
    if (!folded.value.length) return false
    const containing = new Set(ids.map(id => layout.value.hiddenBy.get(id)))
    const next = folded.value.filter(id => !containing.has(id))
    if (next.length === folded.value.length) return false
    reveal = resume
    folded.value = next
    return true
  }
  function jump(ids: string[], smooth = true) {
    interrupt()
    if (expandFor(ids, () => jump(ids, smooth))) return
    if (ids.some(id => props.nodes.has(id) && !branch(id))) { reveal = () => jump(ids, smooth); return }
    center(ids, smooth)
  }
  function locateRunning() {
    interrupt()
    const { ids } = activity.value
    if (!ids.length || expandFor(ids, locateRunning)) return
    // A newly arrived run may still be waiting for the layout worker.
    if (ids.some(id => !branch(id))) { reveal = locateRunning; return }
    // Fit the visible runs too, so moving to one group never hides another.
    const target = branch(ids[0]!)
    if (target) frame(extent(ids, target), undefined, true, true)
  }
  function zoom(dx: number, x = width.value / 2, y = height.value / 2) {
    interrupt()
    const next = Math.min(2.5, Math.max(Math.min(.08, (width.value - 36) / (layout.value.width || 1), (height.value - 72) / (layout.value.height || 1)), scale.value * dx, .00001))
    panX.value = x - (x - panX.value) * next / scale.value
    panY.value = y - (y - panY.value) * next / scale.value
    scale.value = next
  }
  let worker: Worker | undefined
  let workerFailed = false
  let serial = 0
  let mounted = false
  let timer: ReturnType<typeof setTimeout> | undefined
  let measuredWidth = 0, measuredHeight = 0
  function receive(next: WorkLayout) {
    if (animation) cancelAnimationFrame(animation)
    animation = 0
    const resized = width.value !== measuredWidth || height.value !== measuredHeight
    measuredWidth = width.value
    measuredHeight = height.value
    const old = layout.value
    const anchor = !follow.value && mounted ? capture(folding) : undefined
    folding = undefined
    fresh.value = mounted ? new Set(next.points.filter(p => !positions.value.has(p.id) && !old.hiddenBy.has(p.id)).map(p => p.id)) : new Set()
    layout.value = next
    if (!next.points.length) { mounted = false; reveal = undefined; return }
    if (!mounted) {
      mounted = true
      if (restore(initial)) follow.value = false
      else center()
      initial = undefined
      if (props.focus.length) { previous = capture(); jump(props.focus, false); return }
      if (!reveal) return
    }
    if (reveal) {
      const resume = reveal
      reveal = undefined
      resume()
    } else if (!restore(anchor)) center(props.focus)
    else if (resized) {
      // A rotation can move the anchor from the edge to the middle. Once
      // the whole diagram fits, avoid pushing other cards off the screen.
      const w = next.width * scale.value, h = next.height * scale.value
      if (w <= width.value - 24 && h <= height.value - 24) {
        panX.value = Math.round((width.value - w) / 2)
        panY.value = Math.round((height.value - h) / 2)
      }
    }
  }
  function invalidate() {
    clearTimeout(timer)
    serial++
  }
  function requestLayout(reset = false) {
    invalidate()
    const w = width.value, h = height.value
    if (!w || !h) return
    const view: WorkViewport = { width: w, height: h }
    const slots = workColumns(w)
    const data = props.points
    if (data.length < 32 && worker) {
      worker?.terminate()
      worker = undefined
    }
    if (!data.length) {
      receive(layoutWork([], view))
      return
    }
    // Re-evaluate direction after a significant resize (including full
    // screen). Live additions instead inherit the current reading direction.
    if (!reset && mounted && !significantResize(w, h, measuredWidth, measuredHeight)) {
      const placements = new Map<string, WorkPlacement>()
      for (const r of layout.value.regions) if (r.placement) placements.set(r.id, r.placement)
      view.previous = placements
      view.locked = !follow.value
    }
    if (data.length < 32 || typeof Worker === 'undefined' || workerFailed) {
      receive(layoutWork(data, view, slots, folded.value))
      return
    }
    if (!worker) {
      worker = new Worker(new URL('../lib/work-layout.worker.ts', import.meta.url), { type: 'module' })
      worker.onerror = () => {
        worker?.terminate()
        worker = undefined
        workerFailed = true
        requestLayout()
      }
    }
    worker.onmessage = receiveWorker(view.locked === false)
    worker.postMessage({ serial, points: data, view, columns: slots, folded: folded.value })
  }
  // Keep prior layouts and placement maps out of the Worker's event closure.
  function receiveWorker(automatic: boolean) {
    return ({ data }: MessageEvent<{ serial: number; layout: WorkLayout }>) => {
      if (data.serial !== serial) return
      // A reader may have started a gesture while an automatic layout was in flight.
      if (automatic && !follow.value) requestLayout()
      else receive(data.layout)
    }
  }
  watch([() => props.points, width, height, folded], ([data, w, h, folds], [, oldW, oldH, oldFolds]) => {
    if (!w || !h) { invalidate(); return }
    const resizing = w !== oldW || h !== oldH
    if (resizing && oldW && oldH) {
      panX.value += (w - oldW) / 2
      panY.value += (h - oldH) / 2
    }
    // Sidebar/full-screen jumps are a single geometry change. Reframe
    // immediately so the user never clicks a temporarily clipped diagram.
    if (!mounted || !data.length || folds !== oldFolds || !oldW || !oldH || significantResize(w, h, oldW, oldH)) {
      requestLayout()
      return
    }
    // Wait for a splitter drag to settle and batch simultaneous branches.
    invalidate()
    timer = setTimeout(() => requestLayout(), resizing ? 110 : 48)
  }, { immediate: true })
  watch(() => props.selected, ids => { if (ids.length) interrupt() }, { immediate: true })
  watch(() => props.focus, (ids, old) => {
    if (!mounted) return
    if (ids.length) {
      if (!old.length) previous = capture()
      jump(ids)
    } else if (old.length) {
      interrupt()
      if (!restore(previous)) center()
      previous = undefined
    }
  })
  onBeforeUnmount(() => {
    invalidate()
    worker?.terminate()
    if (animation) cancelAnimationFrame(animation)
    if (!mounted || !width.value || !height.value) return
    try {
      const view = previous || (!follow.value && capture())
      if (view) sessionStorage.setItem(cameraKey, JSON.stringify(view))
      else sessionStorage.removeItem(cameraKey)
    } catch { /* The graph works without storage. */ }
  })
  return { width, height, layout, panX, panY, scale, bounds, follow, fresh, runningAway, positions, regions, folded,
    branch, visibleID, regionTitle, interrupt, fit, zoom, center, enter, locateRunning, toggleFold, expandAll }
}
