<script setup lang="ts">
import { computed, ref, shallowRef, useId, useTemplateRef, watch, watchPostEffect } from 'vue'
import { useElementSize, useEventListener, useTimeoutFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { Button } from '@astral/ui'
import { FolderTree, ArrowRight, ChevronRight } from '@astral/icons'
import { useAppStore } from '../../stores/app'
import { useWorkDetails } from '../../composables/useWorkGraph'
import { useWorkViewport, type MapProps } from '../../composables/useWorkViewport'
import { intersects, neighborhood, nodeHeight, nodeWidth, visibleEdges, type WorkRegion, type WorkRect } from '../../lib/work-layout'
import { compactBudget, compactPath, showCompactTitle } from '../../lib/work-density'
import { selectDownstream, workAge, type WorkNode } from '../../lib/work-graph'
import WorkOverview from './WorkOverview.vue'
import WorkMarkdown from './WorkMarkdown.vue'

const props = defineProps<MapProps>()
const emit = defineEmits<{
  select: [ids: string[], additive: boolean]
  menu: [id: string, event: MouseEvent | KeyboardEvent]
  original: [node: WorkNode]
  watchAgents: [ids: string[]]
}>()
const { t, locale } = useI18n()
const app = useAppStore()
const viewport = useTemplateRef('viewport')
const marker = 'work-direction-' + useId()
const { width, height, layout, panX, panY, scale, bounds, fresh, runningAway, positions, regions, folded,
  branch, regionTitle, interrupt, fit, zoom, enter, locateRunning, toggleFold, expandAll } = useWorkViewport(props, viewport)
const { load, detail } = useWorkDetails(props.bot, () => props.nodes)
const hasFolds = computed(() => folded.value.length > 0)
function fade(ids: string[]) {
  if (!ids.length || matchMedia('(prefers-reduced-motion: reduce)').matches) return
  const removed = new Set(ids)
  for (const node of viewport.value?.querySelectorAll<HTMLElement>('[data-work]') || []) {
    if (removed.has(node.dataset.work!)) node.animate([{ opacity: 1 }, { opacity: 0 }], { duration: 145 })
  }
}
defineExpose({ fit, hasFolds, toggleFold, expandAll, branch, regionTitle, fade })
const panning = ref(false)
const selected = computed(() => new Set(props.selected))
const focusIDs = computed(() => props.selected.length ? props.selected : props.focus)
const targets = computed(() => props.selected.length ? selected.value : new Set(props.focus))
const near = computed(() => focusIDs.value.length === 1 ? neighborhood(layout.value, focusIDs.value) : undefined)
function linked(from: string, to: string) {
  return targets.value.has(from) || targets.value.has(to)
}
const topics = computed(() => {
  const result = new Map<string, string[]>()
  for (const node of props.nodes.values()) {
    const members = node.includes?.filter(id => props.nodes.has(id))
    if (members?.length) result.set(node.id, members)
  }
  return result
})
const grouped = computed(() => {
  const result = new Set<string>()
  if (!targets.value.size) return result
  for (const [id, members] of topics.value) {
    if (targets.value.has(id)) for (const member of members) result.add(member)
    if (members.some(member => targets.value.has(member))) result.add(id)
  }
  return result
})
const overview = computed(() => scale.value < (layout.value.regions.length > 1 ? .39 : .28))
const compact = computed(() => scale.value < .68)
const close = computed(() => scale.value >= 1.3)
// Reuse a padded window across small gestures. A wheel tick normally only
// moves the plane, without visiting every work record or changing the DOM.
const windowRect = computed<WorkRect>(prior => {
  const { x, y, w, h } = bounds.value
  if (prior && x >= prior.x && y >= prior.y && x + w <= prior.x + prior.w && y + h <= prior.y + prior.h
    && prior.w < w * 2 + 384 && prior.h < h * 2 + 384) return prior
  return { x: x - 128, y: y - 104, w: w + 256, h: h + 208 }
})
const points = computed(() => {
  if (overview.value) return []
  const rect = windowRect.value
  return layout.value.points.filter(p => props.nodes.has(p.id) && intersects(rect, p))
})
const edges = computed(() => overview.value ? [] : visibleEdges(layout.value, windowRect.value, targets.value))
// Reconsider labels only when the visible window or a whole character of
// space changes. Ordinary trackpad motion just transforms the plane.
const budget = computed(() => compactBudget(scale.value))
const dots = computed(() => {
  const ids = new Set<string>()
  if (!compact.value) return ids
  for (const p of points.value) {
    if (targets.value.has(p.id) || p.folded || topics.value.has(p.id)) continue
    const node = props.nodes.get(p.id)!
    if (!showCompactTitle(p, node.title, !!node.status || grouped.value.has(p.id), budget.value)) ids.add(p.id)
  }
  return ids
})
function enterRegion(r: WorkRegion) {
  emit('select', [], false)
  enter(r)
}
function pickRegion(r: WorkRegion, additive: boolean) {
  if (!r.selectable.length) return enterRegion(r)
  if (layout.value.hiddenBy.size && r.selectable.some(id => layout.value.hiddenBy.has(id))) expandAll()
  viewport.value?.focus({ preventScroll: true })
  interrupt()
  const prior = selected.value
  if (additive && !r.selectable.every(id => prior.has(id))) emit('select', [...new Set([...prior, ...r.selectable])], false)
  else emit('select', r.selectable, additive)
}
function regionMenu(r: WorkRegion, event: MouseEvent | KeyboardEvent) {
  const id = r.selectable[0]
  if (!id) return
  if (!r.selectable.every(id => selected.value.has(id))) pickRegion(r, false)
  const target = event.currentTarget as HTMLElement
  // Wait for the parent to publish the region selection before opening.
  queueMicrotask(() => {
    if (target.isConnected) emit('menu', id, event)
  })
}
// Keep the transform out of the card render effect. During a swipe within
// the padded viewport we only move the existing elements.
const plane = useTemplateRef('plane')
watchPostEffect(() => {
  if (viewport.value) viewport.value.style.backgroundPosition = panX.value + 'px ' + panY.value + 'px'
  if (plane.value) plane.value.style.transform = `translate(${panX.value}px,${panY.value}px) scale(${scale.value})`
})
watchPostEffect(() => {
  plane.value?.style.setProperty('--k', String(scale.value))
  plane.value?.style.setProperty('--inverse', String(1 / scale.value))
})
const hover = shallowRef<{ id: string; clipped: boolean; expanded: boolean; h: number }>()
// Pin the preview to the actual footprint of the current semantic node.
watch(points, rows => emit('watchAgents', rows.filter(p => props.nodes.get(p.id)?.child_session_id).map(p => p.id)))
watch([close, points, () => hover.value?.id], ([detailed, rows, id]) => {
  load([...(id ? [id] : []), ...(detailed ? rows.map(p => p.id) : [])])
}, { immediate: true })
function note(id: string) {
  const n = props.nodes.get(id)
  return n && detail(n).note?.trim()
}
// Only the expanded card instantiates the Markdown parser. Keep common
// inline marks and link destinations out of the short canvas labels.
function notePreview(text?: string) {
  return text?.replace(/!?\[([^[\]\n]*)\]\([^\n)]*\)/g, '$1')
    .replace(/^(?:#{1,6}|>) +|\*\*|~~|`+/gm, '').replace(/^[-*+] +/gm, '• ')
}
const tooltip = useTemplateRef('tooltip')
const tipBody = useTemplateRef('tipBody')
const tipLine = 22
const tipPadding = 16
const tipGap = 8
const { width: previewWidth } = useElementSize(tooltip, undefined, { box: 'border-box' })
const delay = useTimeoutFn((id: string, button: HTMLElement, keyboard: boolean) => {
  if (!button.isConnected || panning.value || box.value) return
  const label = button.querySelector('.work-title')!
  const clipped = !label.clientHeight || label.scrollHeight > label.clientHeight || label.scrollWidth > label.clientWidth
  hover.value = { id, clipped, expanded: keyboard, h: button.getBoundingClientRect().height }
}, 240, { immediate: false })
const dismiss = useTimeoutFn(hide, 120, { immediate: false })
function show(id: string, event: PointerEvent | FocusEvent) {
  if (event instanceof PointerEvent && (event.buttons || event.pointerType === 'touch')) return
  if (event instanceof FocusEvent && !(event.currentTarget as HTMLElement).matches(':focus-visible')) return
  dismiss.stop()
  if (hover.value?.id === id) {
    if (event instanceof FocusEvent) expand()
    return
  }
  hover.value = undefined
  delay.start(id, event.currentTarget as HTMLElement, event instanceof FocusEvent)
}
function expand() {
  if (hover.value && !hover.value.expanded) hover.value = { ...hover.value, expanded: true }
}
function leave() {
  delay.stop()
  if (hover.value) dismiss.start()
}
function hide() {
  delay.stop()
  dismiss.stop()
  hover.value = undefined
}
useEventListener('keydown', event => {
  if (event.key !== 'Escape') return
  // Dismiss the preview before Escape can close the entire side panel.
  if (tip.value) event.preventDefault()
  hide()
}, { capture: true })
const tip = computed(() => {
  const p = hover.value && positions.value.get(hover.value.id)
  const node = p && props.nodes.get(p.id)
  if (!p || !node) return
  const title = hover.value?.clipped ? node.title : ''
  const note = detail(node).note?.trim()
  if (!title && !note) return
  // Keep the edge next to the node fixed while expanding. Reserve full
  // lines for the title, description and optional time row.
  const top = panY.value + (p.y + nodeHeight / 2) * scale.value - hover.value!.h / 2
  const bottom = top + hover.value!.h
  const above = top > height.value - bottom
  const room = Math.floor(Math.max(top, height.value - bottom)) - 12 - 8
  const gap = title && note ? tipGap : 0
  const capacity = Math.min(16, Math.floor((room - tipPadding * 2 - gap) / tipLine))
  if (capacity < 1) return
  const time = capacity >= 3 ? workAge(node.created_at, locale.value, app.displayTimezone) : ''
  const lines = Math.min(4, capacity - (time ? 1 : 0))
  const start = panX.value + p.x * scale.value
  const end = start + nodeWidth * scale.value
  const left = Math.round(Math.max(12, Math.min((start + end - previewWidth.value) / 2, width.value - previewWidth.value - 12)))
  return {
    title, note, sessionID: node.session_id, time, above, lines, heading: title ? Math.min(note && lines > 1 ? 2 : 4, lines) : 0,
    style: {
      left: left + 'px',
      '--tip-line': tipLine + 'px',
      '--tip-padding': tipPadding + 'px',
      '--tip-gap': tipGap + 'px',
      '--body-height': capacity * tipLine + gap + 'px',
      // Join both hit areas across the gap, even for a zoomed node or
      // a preview pushed sideways by the canvas edge.
      '--bridge-left': Math.min(0, start - left) + 'px',
      '--bridge-right': Math.min(0, left + previewWidth.value - end) + 'px',
      top: (above ? Math.floor(top) - 8 : Math.ceil(bottom) + 8) + 'px',
      transform: above ? 'translateY(-100%)' : undefined,
      visibility: previewWidth.value ? 'visible' as const : 'hidden' as const,
    },
  }
})

function position(event: MouseEvent) {
  const box = viewport.value!.getBoundingClientRect()
  return { x: event.clientX - box.left, y: event.clientY - box.top }
}
function wheel(event: WheelEvent) {
  interrupt()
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
    if ((event.target as Element).closest('.work-region')) {
      const r = layout.value.regions.find(r => r.id === id)
      if (r) regionMenu(r, event)
    } else emit('menu', id, event)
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
  const node = (event.target as Element).closest<HTMLElement>('.work-node,.work-region')
  const pt = position(event)
  if (event.pointerType === 'touch') fingers.set(event.pointerId, pt)
  if (fingers.size > 1) {
    longPress.stop()
    viewport.value!.setPointerCapture(event.pointerId)
    drag = undefined
    box.value = undefined
    panning.value = true
    interrupt()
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
  interrupt()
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
      const ids = overview.value
        ? layout.value.regions.filter(r => r.x < world.x + world.w && r.x + r.w > world.x && r.y < world.y + world.h && r.y + r.h > world.y).flatMap(r => r.selectable)
        : points.value.filter(p => intersects(world, p)).map(p => p.id)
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
  if (event.key === 'Delete' || event.key === 'Backspace') hide()
  const id = (event.target as HTMLElement).dataset.work
  const body = tipBody.value
  if (body && hover.value?.expanded && hover.value.id === id && (event.key === 'PageDown' || event.key === 'PageUp')) {
    event.preventDefault()
    body.scrollTop += (event.key === 'PageDown' ? 1 : -1) * Math.max(tipLine, body.clientHeight - 2 * tipLine)
    return
  }
  if (id && (event.key === 'ContextMenu' || event.shiftKey && event.key === 'F10')) {
    event.preventDefault()
    const region = overview.value && layout.value.regions.find(r => r.id === id)
    if (region) regionMenu(region, event)
    else openMenu(id, event)
    return
  }
  if (!['ArrowLeft', 'ArrowRight', 'ArrowUp', 'ArrowDown', '+', '-', '0'].includes(event.key)) return
  event.preventDefault()
  hide()
  interrupt()
  if (event.key === '+' || event.key === '-') zoom(event.key === '+' ? 1.2 : 1 / 1.2)
  if (event.key === '0') fit()
  if (event.key === 'ArrowLeft') panX.value += 80
  if (event.key === 'ArrowRight') panX.value -= 80
  if (event.key === 'ArrowUp') panY.value += 80
  if (event.key === 'ArrowDown') panY.value -= 80
}
function pick(id: string, event: MouseEvent) {
  // Some browsers leave focus in the composer when clicking a button.
  const node = event.currentTarget as HTMLElement
  node.focus({ preventScroll: true })
  hide()
  interrupt()
  if (branch(id)?.folded && !event.shiftKey) { toggleFold(id); return }
  emit('select', [id], event.shiftKey)
}
function selectBranch(id: string) {
  const ids = selectDownstream(props.nodes, id)
  if (hasFolds.value && ids.some(n => layout.value.hiddenBy.has(n))) expandAll()
  emit('select', ids, false)
}
</script>
<template>
  <div
    ref="viewport"
    class="work-canvas"
    :class="{ panning, selecting: !!box }"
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
    <WorkOverview
      v-if="overview"
      :layout="layout"
      :nodes="nodes"
      :selected="selected"
      :x="panX"
      :y="panY"
      :width="width"
      :height="height"
      :scale="scale"
      @pick="pickRegion"
      @enter="enterRegion"
      @menu="regionMenu"
    />
    <div
      v-show="!overview"
      ref="plane"
      class="work-plane"
      :class="{ compact, close }"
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
            markerWidth="5"
            markerHeight="5"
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
          :d="compact ? compactPath(edge, dots) : edge.path"
          :marker-end="'url(#' + marker + ')'"
          :class="{ highlighted: !edge.folded && linked(edge.from.id, edge.to.id), weak: edge.weak,
                    dim: near && !linked(edge.from.id, edge.to.id), dashed: edge.folded, grow: fresh.has(edge.to.id) }"
          pathLength="1"
          vector-effect="non-scaling-stroke"
        />
      </svg>
      <div
        v-for="p in points"
        :key="p.id"
        class="work-card"
        :class="{ dim: near && !near.has(p.id) && !grouped.has(p.id), fresh: fresh.has(p.id),
                  dot: dots.has(p.id), down: regions.get(p.region)?.placement?.flow === 'down' ||
                    (p.hasChildren && regions.get(p.region)?.placement?.flow === 'tree'),
                  detailed: close && note(p.id), tight: !p.refs.length || (p.spacing ?? 104) < 88 }"
        :style="{ left: p.x + nodeWidth / 2 + 'px', top: p.y + nodeHeight / 2 + 'px', '--spacing': p.spacing }"
      >
        <button
          :data-work="p.id"
          aria-haspopup="menu"
          type="button"
          class="work-node"
          :class="[nodes.get(p.id)?.status, {
            selected: selected.has(p.id),
            focused: !selected.size && targets.has(p.id),
            grouped: grouped.has(p.id),
          }]"
          :aria-pressed="selected.has(p.id)"
          :aria-label="nodes.get(p.id)?.title"
          :aria-description="[topics.has(p.id) && t('work.topic'), grouped.has(p.id) && t('work.sameTopic'), nodes.get(p.id)?.status && t('work.' + nodes.get(p.id)?.status), note(p.id)].filter(Boolean).join(' · ')"
          @pointerenter="show(p.id, $event)"
          @pointerleave="leave"
          @focus="show(p.id, $event)"
          @blur="!tooltip?.matches(':hover') && hide()"
          @click="pick(p.id, $event)"
          @dblclick.left.exact="selectBranch(p.id)"
          @contextmenu.prevent="openMenu(p.id, $event)"
        >
          <span class="work-heading">
            <FolderTree
              v-if="topics.has(p.id)"
              aria-hidden="true"
              class="work-topic"
            />
            <i v-if="!topics.has(p.id) || nodes.get(p.id)?.status" />
            <span class="work-title">{{ nodes.get(p.id)?.title }}</span>
            <span
              v-if="p.folded"
              class="work-folded"
              :aria-label="t('work.folded', p.folded)"
            ><ChevronRight />{{ p.folded }}</span>
          </span>
          <template v-if="close && note(p.id)">
            <span class="work-note">{{ notePreview(note(p.id)) }}</span>
            <time>{{ workAge(nodes.get(p.id)!.created_at, locale, app.displayTimezone) }}</time>
          </template>
        </button>
        <button
          v-if="close && note(p.id)"
          type="button"
          class="work-open"
          @pointerdown.stop
          @click.stop="hide(); emit('original', nodes.get(p.id)!)"
        >
          {{ t('work.original') }} ↗
        </button>
      </div>
    </div>
    <Button
      v-if="runningAway"
      size="small"
      class="work-locate-current"
      @pointerdown.stop
      @click="viewport?.focus({ preventScroll: true }); locateRunning()"
    >
      <i />{{ t('work.runningAway', runningAway) }}<ArrowRight />
    </Button>
    <div
      v-if="tip"
      :key="hover?.id"
      ref="tooltip"
      class="work-tip"
      :class="{ above: tip.above, expanded: hover?.expanded }"
      role="tooltip"
      :style="tip.style"
      @pointerenter="dismiss.stop(); expand()"
      @pointerleave="leave"
      @pointerdown.stop
      @wheel.stop
    >
      <div
        ref="tipBody"
        class="work-tip-body"
        tabindex="-1"
      >
        <strong
          v-if="tip.title"
          :style="{ WebkitLineClamp: tip.heading }"
        >{{ tip.title }}</strong>
        <WorkMarkdown
          v-if="tip.note && hover?.expanded"
          :content="tip.note"
          :session-i-d="tip.sessionID"
        />
        <span
          v-else-if="tip.note && tip.lines > tip.heading"
          :style="{ WebkitLineClamp: tip.lines - tip.heading }"
        >{{ notePreview(tip.note) }}</span>
        <time v-if="tip.time">{{ tip.time }}</time>
      </div>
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
.work-lines { position: absolute; overflow: visible; pointer-events: none; fill: none; stroke: color-mix(in srgb, var(--field-line) 66%, var(--muted)); stroke-width: 1.35; }
.work-lines > path { transition: opacity .12s, stroke .12s; }
.work-lines .weak { opacity: .27; }
.work-lines .dim { opacity: .16; }
.work-lines .dashed { stroke-dasharray: .035 .025; }
.work-lines .highlighted { opacity: 1; stroke: var(--control-active); stroke-width: 1.65; }
.work-card { position: absolute; width: calc(184px * var(--k)); transform: translate(-50%, -50%) scale(var(--inverse)); transition: opacity .12s, left .24s ease-out, top .24s ease-out; }
.work-card.dim:not(.dot) { background: var(--bg); border-radius: var(--radius-panel); }
.work-card.dim:not(:hover, :focus-within) > button { opacity: .36; }
.work-node:not(:focus-visible) { outline: none; }
.work-node { display: flex; flex-direction: column; justify-content: center; width: 100%; height: calc(52px * var(--k)); color: var(--ink); background: var(--raised); border: 1px solid var(--panel-line); border-radius: var(--radius-panel); padding: 0 clamp(8px, 12px * var(--k), 16px); font-weight: 500; text-align: left; box-shadow: var(--control-shadow); }
.work-heading { display: flex; align-items: center; gap: 8px; width: 100%; }
.work-title, .work-note { display: -webkit-box; -webkit-box-orient: vertical; -webkit-line-clamp: 2; min-width: 0; overflow: hidden; overflow-wrap: anywhere; font-size: clamp(11px, 13px * var(--k), 15px); line-height: 1.34; text-wrap: pretty; }
.work-node i, .work-locate-current i { flex: none; width: 6px; height: 6px; border-radius: 50%; background: var(--subtle); }
.work-node.running i, .work-locate-current i { background: #3283dc; box-shadow: 0 0 0 4px #3283dc1c; }
.work-node.failed i { background: #d43c30; border-radius: 2px; transform: rotate(45deg); }
.work-node.focused, .work-node:hover { border-color: var(--focus-ring); }
.work-topic { flex: none; width: 15px; height: 15px; color: var(--muted); }
.work-node.grouped:not(.selected) { border: 1px dashed var(--focus-ring); }
.work-node.selected, .work-node.focused { border-color: var(--ink); box-shadow: 0 0 0 .5px var(--ink), 0 0 0 4px var(--focus-halo); }
.work-node.selected:not(.running, .failed) i { background: var(--ink); }
.work-folded { font-size: 11px; margin-left: auto; display: flex; align-items: center; gap: 1px; }
.work-folded svg { width: 13px; height: 13px; }
.compact .work-node { height: max(16px, 52px * var(--k)); padding-inline: 5px; border-radius: 6px; }
.compact .work-title { font-size: 11px; line-height: 13px; -webkit-line-clamp: clamp(1, round(down, (52 * var(--k) - 4) / 13, 1), 2); }
.compact .work-heading { gap: 4px; }
.compact .work-heading i { width: 4px; height: 4px; }
.dot .work-node { border-color: transparent; background: transparent; box-shadow: none; }
.dot .work-heading { justify-content: center; }
.dot .work-title { display: none; }
.compact .dot .work-heading i { width: 7px; height: 7px; box-shadow: 0 0 0 2px var(--bg); }
.close .work-card:not(.down) .work-node { height: auto; }
.close .work-node { padding-block: 12px; }
.detailed .work-title { display: block; white-space: nowrap; text-overflow: ellipsis; font-size: 14px; line-height: 18px; font-weight: 550; }
/* Reserve a complete title, footer and gutters before fitting whole lines.
   Vertical edges use the top/bottom ports, so those cards keep their height. */
.detailed { --room: calc(var(--spacing, 104) * var(--k) - 8); --chrome: 76; }
.work-note { font-size: 13px; line-height: 22px; white-space: pre-line; margin: 8px 0; font-weight: 400; -webkit-line-clamp: clamp(1, round(down, (var(--room) - var(--chrome)) / 22, 1), 5); }
.tight.detailed { --chrome: 50; }
.tight.detailed .work-note { margin: 3px 0; }
.tight.detailed .work-node { padding-block: 4px; }
.down.detailed { --room: calc(52 * var(--k)); --chrome: 45; }
.down.detailed .work-note { margin: 2px 0; }
.down.detailed .work-node { padding-block: 2px 3px; }
.down.detailed .work-node time { margin-top: auto; }
.work-node time, .work-open { font-size: 12px; font-weight: 400; line-height: 16px; white-space: nowrap; color: var(--muted); }
.work-open { position: absolute; right: 12px; bottom: 8px; padding: 4px; }
.tight .work-open, .down .work-open { bottom: 0; }
.work-open:hover { color: var(--ink); }
.work-locate-current { position: absolute; bottom: 16px; right: 16px; gap: 8px; padding-inline-start: 14px; font-variant-numeric: tabular-nums; background: var(--raised); border-color: var(--panel-line); box-shadow: var(--control-shadow); }
.work-locate-current svg { width: 14px; }
@container work (max-width: 620px) {
  :global(.work-feedback ~ .work-body .work-locate-current) { bottom: calc(var(--control-small-height) + 44px); }
}
@media (prefers-reduced-motion: no-preference) {
  .work-card.fresh { animation: work-appear .16s ease-out; }
  .work-lines .grow:not(.dashed) { animation: work-grow .22s ease-out; }
  .work-node.running i { animation: work-running 2.8s ease-in-out infinite; }
}
@keyframes work-appear { from { opacity: 0; } }
@keyframes work-grow { from { stroke-dasharray: 1; stroke-dashoffset: 1; } to { stroke-dasharray: 1; stroke-dashoffset: 0; } }
@keyframes work-running { 50% { box-shadow: 0 0 0 2px #3283dc0d; } }
.work-tip { position: absolute; z-index: 1; width: max-content; max-width: min(420px, 100% - 24px); padding-block: var(--tip-padding); border-radius: var(--radius-panel); color: var(--ink); background: var(--raised); box-shadow: inset 0 0 0 1px var(--panel-line), var(--popover-shadow); font-size: 13px; line-height: var(--tip-line); cursor: default; }
.work-tip::before { content: ''; position: absolute; left: var(--bridge-left); right: var(--bridge-right); bottom: 100%; height: 9px; }
.work-tip.above::before { bottom: auto; top: 100%; }
.work-tip-body { max-height: var(--body-height); overflow-y: auto; overscroll-behavior: contain; padding-inline: var(--tip-padding); cursor: text; user-select: text; -webkit-user-select: text; }
.work-tip-body > strong, .work-tip-body > span { display: -webkit-box; -webkit-box-orient: vertical; overflow: hidden; overflow-wrap: anywhere; white-space: pre-line; text-wrap: pretty; }
.work-tip.expanded .work-tip-body > strong { display: block; overflow: visible; }
.work-tip-body > strong { font-size: 14px; font-weight: 600; }
.work-tip-body > strong + :is(span, .work-markdown) { margin-top: var(--tip-gap); }
.work-tip time { display: block; margin-top: 6px; color: var(--muted); font-size: 12px; line-height: calc(var(--tip-line) - 6px); white-space: nowrap; }
.work-box { position: absolute; border: 1px solid var(--focus-ring); background: var(--focus-halo); pointer-events: none; }
</style>
