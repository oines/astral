<script setup lang="ts">
import { computed, onBeforeUnmount, ref, shallowRef, useId, useTemplateRef, watch } from 'vue'
import { useElementSize, useEventListener, useTimeoutFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '../../stores/app'
import { intersects, layoutWork, neighborhood, nodeHeight, nodeWidth, type WorkLayout, type WorkPoint, type WorkRect } from '../../lib/work-layout'
import { workAge, type WorkNode } from '../../lib/work-graph'

const props = defineProps<{ points: WorkPoint[]; nodes: Map<string, WorkNode>; selected: string[]; focus: string[] }>()
const emit = defineEmits<{
  select: [ids: string[], additive: boolean]
  menu: [id: string, event: MouseEvent | KeyboardEvent]
  focus: [id: string]
}>()
const { t, locale } = useI18n()
const app = useAppStore()
const viewport = useTemplateRef('viewport')
const marker = 'work-direction-' + useId()
const { width, height } = useElementSize(viewport)
const vertical = computed(() => width.value < 480 || width.value < 740 && props.points.length > 3)
const layout = shallowRef<WorkLayout>(layoutWork([], false))
const panX = ref(0), panY = ref(0), scale = ref(1)
const follow = ref(true)
const panning = ref(false)
const selected = computed(() => new Set(props.selected))
const related = computed(() => neighborhood(layout.value, props.focus.length ? props.focus : props.selected))
const bounds = computed(() => ({
  x: -panX.value / scale.value, y: -panY.value / scale.value,
  w: width.value / scale.value, h: height.value / scale.value,
}))
const points = computed(() => layout.value.points.filter(p => props.nodes.has(p.id) && intersects(bounds.value, p)))
const edges = computed(() => {
  const { x, y, w, h } = bounds.value
  // Draw the selected paths last so a shared arrowhead stays highlighted.
  const plain = [], highlighted = []
  for (const edge of layout.value.edges) {
    const { from, to } = edge
    if (Math.max(from.x, to.x) + nodeWidth < x || Math.min(from.x, to.x) > x + w
      || Math.max(from.y, to.y) + nodeHeight < y || Math.min(from.y, to.y) > y + h) continue
    if (related.value.has(from.id) && related.value.has(to.id)) highlighted.push(edge)
    else plain.push(edge)
  }
  return plain.concat(highlighted)
})
const transform = computed(() => `translate(${panX.value}px,${panY.value}px) scale(${scale.value})`)
const hover = shallowRef<{ id: string; clipped: boolean }>()
const preview = useTemplateRef('preview')
const { width: previewWidth } = useElementSize(preview, undefined, { box: 'border-box' })
const delay = useTimeoutFn((id: string, button: HTMLElement) => {
  if (!button.isConnected || panning.value || box.value) return
  const label = button.querySelector('span')!
  hover.value = { id, clipped: !label.clientHeight || label.scrollHeight > label.clientHeight || label.scrollWidth > label.clientWidth }
}, 240, { immediate: false })
function show(id: string, event: PointerEvent | FocusEvent) {
  if (event instanceof PointerEvent && (event.buttons || event.pointerType === 'touch')) return
  if (event instanceof FocusEvent && !(event.currentTarget as HTMLElement).matches(':focus-visible')) return
  delay.start(id, event.currentTarget as HTMLElement)
}
function hide() {
  delay.stop()
  hover.value = undefined
}
useEventListener('keydown', e => { if (e.key === 'Escape') hide() })
const tip = computed(() => {
  const p = hover.value && layout.value.points.find(p => p.id === hover.value?.id)
  const node = p && props.nodes.get(p.id)
  if (!p || !node) return
  const title = hover.value?.clipped ? node.title : ''
  const note = node.note?.trim()
  if (!title && !note) return
  // Place the preview on the roomier side. Reserve space for the inset,
  // gap, padding and the optional time row before counting complete lines.
  const top = panY.value + p.y * scale.value
  const bottom = top + nodeHeight * scale.value
  const above = top > height.value - bottom
  const space = Math.floor(Math.max(top, height.value - bottom)) - 12 - 8 - 24 - (title && note ? 6 : 0)
  if (space < 20) return
  const time = space >= 64 ? workAge(node.created_at, locale.value, app.displayTimezone) : ''
  const lines = Math.floor((space - (time ? 24 : 0)) / 20)
  const centerX = panX.value + (p.x + nodeWidth / 2) * scale.value
  const left = Math.max(12, Math.min(centerX - previewWidth.value / 2, width.value - previewWidth.value - 12))
  return {
    title, note, time, lines,
    style: {
      left: Math.round(left) + 'px',
      top: (above ? Math.floor(top) - 8 : Math.ceil(bottom) + 8) + 'px',
      transform: above ? 'translateY(-100%)' : undefined,
      visibility: previewWidth.value ? 'visible' as const : 'hidden' as const,
    },
  }
})

function center(focus: string[] = []) {
  if (!width.value || !height.value || !layout.value.points.length) return
  const ids = neighborhood(layout.value, focus)
  const subset = layout.value.points.filter(p => ids.has(p.id))
  const group = subset.length ? subset : layout.value.points
  let x = Infinity, y = Infinity, maxX = 0, maxY = 0
  for (const p of group) {
    x = Math.min(x, p.x); y = Math.min(y, p.y)
    maxX = Math.max(maxX, p.x + nodeWidth); maxY = Math.max(maxY, p.y + nodeHeight)
  }
  scale.value = Math.max(.74, Math.min(1, (width.value - 28) / (maxX - x), (height.value - 40) / (maxY - y)))
  const last = group.at(-1)!
  const fitX = width.value / 2 - (maxX + x) * scale.value / 2
  const fitY = height.value / 2 - (maxY + y) * scale.value / 2
  const anchor = subset.find(p => focus.includes(p.id)) || last
  panX.value = Math.round(fitX + x * scale.value >= 13 ? fitX : width.value / 2 - (anchor.x + nodeWidth / 2) * scale.value)
  panY.value = Math.round(fitY + y * scale.value >= 13 ? fitY : height.value / 2 - (anchor.y + nodeHeight / 2) * scale.value)
}
let worker: Worker | undefined
let serial = 0
function receive(next: WorkLayout) {
  layout.value = next
  if (follow.value) center(props.focus)
}
function dispose() { worker?.terminate(); worker = undefined; serial++ }
onBeforeUnmount(dispose)
watch([() => props.points, vertical], ([data, tall]) => {
  if (!data.length) { dispose(); layout.value = layoutWork([], tall); return }
  const current = ++serial
  if (data.length < 32 || typeof Worker === 'undefined') { receive(layoutWork(data, tall)); return }
  if (!worker) {
    worker = new Worker(new URL('../../lib/work-layout.worker.ts', import.meta.url), { type: 'module' })
    worker.onmessage = ({ data }: MessageEvent<{ serial: number; layout: WorkLayout }>) => {
      if (data.serial === serial) receive(data.layout)
    }
    worker.onerror = () => { dispose(); receive(layoutWork(props.points, vertical.value)) }
  }
  worker.postMessage({ serial: current, points: data, vertical: tall })
}, { immediate: true })
watch(vertical, () => center(props.focus))
watch([width, height], ([w], [oldWidth]) => {
  if (follow.value || Math.abs(w - oldWidth) > 300) center(props.focus)
})
watch(() => props.focus, ids => { if (ids.length) { follow.value = false; center(ids) } })
function zoom(dx: number, x = width.value / 2, y = height.value / 2) {
  follow.value = false
  const next = Math.min(2.5, Math.max(.28, scale.value * dx))
  panX.value = x - (x - panX.value) * next / scale.value
  panY.value = y - (y - panY.value) * next / scale.value
  scale.value = next
}
function position(event: MouseEvent) {
  const box = viewport.value!.getBoundingClientRect()
  return { x: event.clientX - box.left, y: event.clientY - box.top }
}
function wheel(event: WheelEvent) {
  follow.value = false
  hide()
  // Chromium reports a trackpad pinch as a Ctrl-wheel gesture. Pixel
  // scrolling moves both axes, including ordinary two-finger swipes.
  if (event.ctrlKey || event.metaKey || event.deltaMode !== WheelEvent.DOM_DELTA_PIXEL) {
    const p = position(event)
    const delta = event.deltaMode === WheelEvent.DOM_DELTA_PIXEL ? event.deltaY : event.deltaY * 24
    zoom(Math.exp(-Math.max(-120, Math.min(120, delta)) * .005), p.x, p.y)
    return
  }
  panX.value -= event.deltaX
  panY.value -= event.deltaY
}
const longPress = useTimeoutFn((id: string, event: PointerEvent) => {
  if (drag?.pointer === event.pointerId && !panning.value) {
    drag = undefined
    emit('menu', id, event)
  }
}, 500, { immediate: false })
function openMenu(id: string, event: MouseEvent | KeyboardEvent) {
  hide()
  longPress.stop()
  emit('menu', id, event)
}
const fingers = new Map<number, { x: number; y: number }>()
let drag: { pointer: number; x: number; y: number; dx: number; dy: number; select: boolean; node: boolean } | undefined
const box = ref<WorkRect>()
function start(event: PointerEvent) {
  hide()
  if (event.button !== 0 && event.button !== 1) return
  const node = (event.target as Element).closest<HTMLElement>('.work-node')
  const pt = position(event)
  if (event.pointerType === 'touch') fingers.set(event.pointerId, pt)
  if (fingers.size > 1) {
    longPress.stop()
    viewport.value!.setPointerCapture(event.pointerId)
    drag = undefined
    box.value = undefined
    panning.value = true
    follow.value = false
    return
  }
  // A press on a node remains a normal click until the pointer moves.
  if (!node) viewport.value!.focus({ preventScroll: true })
  if (event.pointerType === 'touch' && node?.dataset.work) longPress.start(node.dataset.work, event)
  const select = event.shiftKey && event.button === 0 && !node && event.pointerType !== 'touch'
  const handle = node ?? viewport.value!
  handle.setPointerCapture(event.pointerId)
  drag = { pointer: event.pointerId, ...pt, dx: panX.value, dy: panY.value, select, node: !!node }
}
function move(event: PointerEvent) {
  if (!drag && !fingers.size) return
  const pt = position(event)
  const old = fingers.get(event.pointerId)
  if (old) {
    fingers.set(event.pointerId, pt)
    if (fingers.size === 2) {
      const other = [...fingers.values()].find(p => p !== pt)!
      const before = Math.hypot(old.x - other.x, old.y - other.y)
      if (before) zoom(Math.hypot(pt.x - other.x, pt.y - other.y) / before, (old.x + other.x) / 2, (old.y + other.y) / 2)
      panX.value += (pt.x - old.x) / 2
      panY.value += (pt.y - old.y) / 2
      return
    }
  }
  if (!drag || drag.pointer !== event.pointerId) return
  const dx = pt.x - drag.x, dy = pt.y - drag.y
  if (!panning.value && !box.value && Math.hypot(dx, dy) < 4) return
  follow.value = false
  hide()
  longPress.stop()
  if (drag.select) {
    box.value = { x: Math.min(pt.x, drag.x), y: Math.min(pt.y, drag.y), w: Math.abs(dx), h: Math.abs(dy) }
  } else {
    if (!panning.value) viewport.value!.setPointerCapture(event.pointerId)
    panning.value = true
    panX.value = drag.dx + dx
    panY.value = drag.dy + dy
  }
}
function end(event: PointerEvent) {
  longPress.stop()
  fingers.delete(event.pointerId)
  if (drag && drag.pointer !== event.pointerId) return
  if (drag && event.type === 'pointerup') {
    const rect = box.value
    if (rect) {
      const world = { x: (rect.x - panX.value) / scale.value, y: (rect.y - panY.value) / scale.value, w: rect.w / scale.value, h: rect.h / scale.value }
      const ids = points.value.filter(p => intersects(world, p)).map(p => p.id)
      emit('select', [...new Set([...props.selected, ...ids])], false)
    } else if (!panning.value && !drag.node && event.button === 0 && !event.shiftKey) {
      emit('select', [], false)
    }
  }
  drag = undefined
  box.value = undefined
  panning.value = false
}
function key(event: KeyboardEvent) {
  const id = (event.target as HTMLElement).dataset.work
  if (id && (event.key === 'ContextMenu' || event.shiftKey && event.key === 'F10')) {
    event.preventDefault()
    openMenu(id, event)
    return
  }
  if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', '+', '-', '0'].includes(event.key)) return
  event.preventDefault()
  hide()
  follow.value = false
  if (event.key === '+' || event.key === '-') zoom(event.key === '+' ? 1.2 : 1 / 1.2)
  if (event.key === '0') { follow.value = true; center() }
  if (event.key === 'ArrowLeft') panX.value += 80
  if (event.key === 'ArrowRight') panX.value -= 80
  if (event.key === 'ArrowUp') panY.value += 80
  if (event.key === 'ArrowDown') panY.value -= 80
}
function pick(id: string, event: MouseEvent) {
  hide()
  follow.value = false
  emit('select', [id], event.shiftKey)
}
</script>
<template>
  <div
    ref="viewport"
    class="work-canvas"
    :class="{ panning, selecting: !!box }"
    :style="{ backgroundPosition: panX + 'px ' + panY + 'px' }"
    tabindex="0"
    role="region"
    :aria-label="t('work.name')"
    @wheel.prevent="wheel"
    @pointerdown="start"
    @pointermove="move"
    @pointerup="end"
    @pointercancel="end"
    @keydown="key"
    @lostpointercapture.self="end"
  >
    <div
      class="work-plane"
      :style="{ transform }"
    >
      <svg
        class="work-lines"
        aria-hidden="true"
        :width="layout.width"
        :height="layout.height"
      >
        <defs>
          <marker
            :id="marker"
            viewBox="0 0 8 8"
            refX="8"
            refY="4"
            markerWidth="6"
            markerHeight="6"
            orient="auto"
          >
            <path
              d="M0 0L8 4L0 8Z"
              fill="context-stroke"
              stroke="none"
            />
          </marker>
        </defs>
        <path
          v-for="edge in edges"
          :key="edge.from.id + ':' + edge.to.id"
          :d="edge.path"
          :marker-end="'url(#' + marker + ')'"
          :class="{ highlighted: related.has(edge.from.id) && related.has(edge.to.id) }"
          vector-effect="non-scaling-stroke"
        />
      </svg>
      <button
        v-for="p in points"
        :key="p.id"
        :data-work="p.id"
        aria-haspopup="menu"
        type="button"
        class="work-node"
        :style="{ left: p.x + 'px', top: p.y + 'px', width: nodeWidth + 'px', height: nodeHeight + 'px' }"
        :class="[nodes.get(p.id)?.status, { selected: selected.has(p.id) || focus.includes(p.id), related: related.has(p.id), compact: scale < .68 && !p.junction && !related.has(p.id) }]"
        :aria-pressed="selected.has(p.id)"
        :aria-label="nodes.get(p.id)?.title"
        :aria-description="[nodes.get(p.id)?.status && t('work.' + nodes.get(p.id)?.status), nodes.get(p.id)?.note].filter(Boolean).join(' · ')"
        @pointerenter="show(p.id, $event)"
        @pointerleave="hide"
        @focus="show(p.id, $event)"
        @blur="hide"
        @click="pick(p.id, $event)"
        @dblclick="emit('focus', p.id)"
        @contextmenu.prevent="openMenu(p.id, $event)"
      >
        <i />
        <span>{{ nodes.get(p.id)?.title }}</span>
      </button>
    </div>
    <div
      v-if="tip"
      ref="preview"
      class="work-tip"
      role="tooltip"
      :style="tip.style"
    >
      <strong
        v-if="tip.title"
        :style="{ WebkitLineClamp: Math.min(4, tip.lines) }"
      >{{ tip.title }}</strong>
      <span
        v-if="tip.note && (!tip.title || tip.lines > 4)"
        :style="{ WebkitLineClamp: tip.lines - (tip.title ? 4 : 0) }"
      >{{ tip.note }}</span>
      <time v-if="tip.time">{{ tip.time }}</time>
    </div>
    <div
      v-if="box"
      class="work-box"
      :style="{ left: box.x + 'px', top: box.y + 'px', width: box.w + 'px', height: box.h + 'px' }"
    />
  </div>
</template>
<style scoped>
.work-canvas { cursor: grab; position: relative; flex: 1; min-width: 0; min-height: 0; overflow: hidden; touch-action: none; user-select: none; -webkit-touch-callout: none; outline-offset: -2px; background: radial-gradient(var(--panel-line) .65px, transparent .85px) 0 0 / 24px 24px; }
.work-canvas.panning, .work-canvas.panning .work-node { cursor: grabbing; }
.work-canvas.selecting { cursor: crosshair; }
.work-plane { position: absolute; inset: 0; transform-origin: 0 0; }
.work-lines { position: absolute; overflow: visible; pointer-events: none; fill: none; stroke: color-mix(in srgb, var(--field-line) 80%, var(--muted)); stroke-width: 1.5; }
.work-lines .highlighted { stroke: var(--control-active); stroke-width: 1.75; }
.work-node { display: flex; align-items: center; gap: 8px; position: absolute; color: var(--ink); background: var(--raised); border: 1px solid var(--panel-line); border-radius: var(--radius-panel); padding: 0 12px; font-size: 13px; font-weight: 500; line-height: 18px; text-align: left; box-shadow: var(--control-shadow); }
.work-node span { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; min-width: 0; overflow: hidden; overflow-wrap: anywhere; text-wrap: balance; }
.work-node i { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--subtle); }
.work-node.running i { background: #3283dc; box-shadow: 0 0 0 4px #3283dc1c; }
.work-node.failed i { background: var(--danger); border-radius: 2px; transform: rotate(45deg); }
.work-node.related, .work-node:hover { border-color: var(--focus-ring); }
.work-node.selected { border-color: var(--ink); box-shadow: 0 0 0 .5px var(--ink), 0 0 0 4px var(--focus-halo); }
.work-node.selected:not(.running, .failed) i { background: var(--ink); }
.work-node.compact { border-color: transparent; background: transparent; box-shadow: none; justify-content: center; }
.work-node.compact span { display: none; }
.work-node.compact::before { content: ''; position: absolute; left: 0; right: 0; height: 1px; background: var(--field-line); z-index: -1; }
.work-tip { position: absolute; z-index: 1; width: max-content; max-width: min(324px, 100% - 24px); pointer-events: none; border-radius: var(--radius-panel); padding: 12px 14px; color: var(--ink); background: var(--raised); box-shadow: inset 0 0 0 1px var(--panel-line), var(--popover-shadow); font-size: 13px; line-height: 20px; }
.work-tip strong, .work-tip span { display: -webkit-box; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; white-space: pre-line; text-wrap: pretty; }
.work-tip strong { font-weight: 600; text-wrap: balance; }
.work-tip strong + span { margin-top: 6px; }
.work-tip time { display: block; margin-top: 6px; color: var(--muted); font-size: 12px; line-height: 18px; white-space: nowrap; }
.work-box { position: absolute; border: 1px solid var(--focus-ring); background: var(--focus-halo); pointer-events: none; }
</style>
