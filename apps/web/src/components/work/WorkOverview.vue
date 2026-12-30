<script setup lang="ts">
import { computed, shallowRef, useTemplateRef, watchPostEffect } from 'vue'
import type { WorkLayout, WorkRegion } from '../../lib/work-layout'
import { nodeHeight, nodeWidth, treeIndent } from '../../lib/work-layout'
import { visibleTitles } from '../../lib/work-density'
import type { WorkNode } from '../../lib/work-graph'
import { useAppStore } from '../../stores/app'

const props = defineProps<{
  layout: WorkLayout; nodes: Map<string, WorkNode>; selected: Set<string>
  x: number; y: number; width: number; height: number; scale: number
}>()
const emit = defineEmits<{
  pick: [region: WorkRegion, additive: boolean]
  enter: [region: WorkRegion]
  menu: [region: WorkRegion, event: MouseEvent | KeyboardEvent]
}>()
const app = useAppStore()
const map = useTemplateRef('map')
const hover = shallowRef<string>()
function inspect(event: PointerEvent) {
  if (event.buttons || event.pointerType === 'touch') return
  const x = (event.offsetX - props.x) / props.scale
  const y = (event.offsetY - props.y) / props.scale
  hover.value = props.layout.regions.find(r => x >= r.x && x <= r.x + r.w && y >= r.y && y <= r.y + r.h)?.id
}
// Thousands of tiny nodes are drawn on one surface. Only readable region
// titles get DOM elements. At extreme scales keep a sparse set of labels.
const active = computed(() => {
  const running = new Set<string>()
  for (const p of props.layout.points) if (props.nodes.get(p.id)?.status === 'running') running.add(p.region)
  return running
})
const labels = computed(() => {
  const output = []
  const { scale, width, height, x, y, nodes, selected } = props
  for (const r of props.layout.regions) {
    const px = x + r.x * scale, py = y + r.y * scale
    const w = r.w * scale, h = r.h * scale
    if (px > width || px + w < 0 || py > height + 30 || py + h < 0) continue
    const node = nodes.get(r.id)
    if (!node) continue
    const single = r.ids.length === 1
    const reveal = hover.value === r.id
    const picked = !!selected.size && !!r.selectable.length && r.selectable.every(id => selected.has(id))
    const area = Math.min(width - Math.max(10, px) - 8, Math.max(640 * scale, w) + 160 * scale)
    const dense = single || (scale * nodeWidth < 24 || area < 104) && props.layout.regions.length > 4
    const priority = reveal ? 3 : picked ? 2 : active.value.has(r.id) ? 1 : 0
    if (dense && !priority && scale < .13 && props.layout.regions.length > 4) continue
    const left = Math.max(10, Math.min(width - 96, px))
    const top = Math.max(6, py - 28)
    const titleWidth = Math.min(width - left, reveal ? 220 : Math.max(110, Math.min(area, 288)))
    output.push({
      left, top, width: titleWidth, priority,
      r, active: picked, single, dense, reveal, title: node.title,
      style: { left: left - 8 + 'px', top: top - 5 + 'px', width: titleWidth + 'px',
        '--area-w': Math.max(0, px + w - left + 16) + 'px', '--area-h': Math.max(24, py + h - top + 15) + 'px' },
    })
  }
  return visibleTitles(output)
})
const miniature = computed(() => {
  const lines = new Path2D()
  const dots = new Path2D()
  for (const { from, to, weak, flow } of props.layout.edges) {
    if (weak) continue
    lines.moveTo(from.x, from.y)
    if (flow === 'tree') {
      const left = from.x + treeIndent / 2 - nodeWidth / 2
      lines.lineTo(left, from.y)
      lines.lineTo(left, to.y)
    }
    lines.lineTo(to.x, to.y)
  }
  for (const p of props.layout.points) {
    if (p.junction) dots.rect(p.x - 22, p.y - 22, 44, 44)
  }
  const highlights = props.layout.points.filter(p => props.selected.has(p.id) || props.nodes.get(p.id)?.status === 'running')
  return { lines, dots, highlights }
})
watchPostEffect(() => {
  const el = map.value
  const ctx = el?.getContext('2d')
  if (!ctx || !el) return
  const { width, height, scale, x, y, layout, selected, nodes } = props
  const ratio = Math.min(window.devicePixelRatio, 2)
  if (el.width !== Math.round(width * ratio)) el.width = Math.round(width * ratio)
  if (el.height !== Math.round(height * ratio)) el.height = Math.round(height * ratio)
  ctx.setTransform(ratio, 0, 0, ratio, 0, 0)
  ctx.clearRect(0, 0, width, height)
  const dark = app.dark
  const ink = dark ? '#efefe9' : '#343431'
  const muted = dark ? '#979794' : '#85857e'
  const bg = dark ? '#222221' : '#fcfcfb'
  const cx = x + nodeWidth * scale / 2, cy = y + nodeHeight * scale / 2
  if (scale < .07 && layout.regions.length > 24) {
    // At subpixel lane spacing, reuse the real topology with two batched
    // draws. This also keeps narrow or very long regions recognizable.
    const micro = miniature.value
    ctx.save()
    ctx.translate(cx, cy)
    ctx.scale(scale, scale)
    ctx.strokeStyle = muted
    ctx.lineWidth = .7 / scale
    ctx.globalAlpha = .62
    ctx.stroke(micro.lines)
    ctx.fillStyle = ink
    ctx.fill(micro.dots)
    ctx.restore()
    for (const p of micro.highlights) {
      ctx.fillStyle = nodes.get(p.id)?.status === 'running' ? '#3283dc' : ink
      ctx.beginPath()
      ctx.arc(cx + p.x * scale, cy + p.y * scale, selected.has(p.id) ? 1.9 : 3, 0, 2 * Math.PI)
      ctx.fill()
    }
    return
  }
  const size = Math.max(.8, Math.min(3, scale * 17))
  ctx.lineWidth = Math.min(1.25, size * .52)
  for (const { from, to, weak, folded, flow } of layout.edges) {
    const ax = cx + from.x * scale, ay = cy + from.y * scale
    const bx = cx + to.x * scale, by = cy + to.y * scale
    const left = flow === 'tree' ? x + (from.x + treeIndent / 2) * scale : Math.min(ax, bx)
    if (left > width || Math.min(ay, by) > height || Math.max(ax, bx) < 0 || Math.max(ay, by) < 0) continue
    const on = selected.has(from.id) || selected.has(to.id)
    ctx.strokeStyle = on ? ink : muted
    ctx.globalAlpha = on ? .95 : weak ? .16 : .65
    if (folded) ctx.setLineDash([3, 3])
    ctx.beginPath()
    ctx.moveTo(ax, ay)
    if (flow === 'tree') {
      ctx.arcTo(left, ay, left, by, size * 2)
      ctx.arcTo(left, by, bx, by, size * 2)
      ctx.lineTo(bx, by)
    } else if (from.parallel && to.parallel || weak) {
      if (flow === 'down') ctx.bezierCurveTo(ax, (ay + by) / 2, bx, (ay + by) / 2, bx, by)
      else ctx.bezierCurveTo((ax + bx) / 2, ay, (ax + bx) / 2, by, bx, by)
    } else {
      const mx = (ax + bx) / 2, my = (ay + by) / 2
      const radius = Math.min(Math.abs(ax - bx) / 3, Math.abs(ay - by) / 3, size * 2)
      if (flow === 'down') {
        ctx.arcTo(ax, my, bx, my, radius)
        ctx.arcTo(bx, my, bx, by, radius)
      } else {
        ctx.arcTo(mx, ay, mx, by, radius)
        ctx.arcTo(mx, by, bx, by, radius)
      }
      ctx.lineTo(bx, by)
    }
    ctx.stroke()
    if (folded) ctx.setLineDash([])
  }
  ctx.globalAlpha = 1
  for (const p of layout.points) {
    const px = cx + p.x * scale, py = cy + p.y * scale
    if (px < -5 || py < -5 || px > width + 5 || py > height + 5) continue
    const status = nodes.get(p.id)?.status
    const on = selected.has(p.id)
    ctx.beginPath()
    ctx.arc(px, py, p.junction || status ? size * 1.35 : size, 0, 2 * Math.PI)
    ctx.fillStyle = status === 'running' ? '#3283dc' : status === 'failed' ? '#d43c30' : on ? ink : bg
    ctx.strokeStyle = status ? ctx.fillStyle : on || p.junction ? ink : muted
    ctx.fill()
    ctx.stroke()
  }
})
</script>
<template>
  <canvas
    ref="map"
    class="work-mini"
    aria-hidden="true"
    @pointermove="inspect"
  />
  <button
    v-for="label in labels"
    :key="label.r.id"
    class="work-region"
    :class="{ single: label.single, reveal: label.reveal, dense: label.dense }"
    type="button"
    :style="label.style"
    :aria-pressed="label.active"
    :aria-label="label.title"
    :data-work="label.r.id"
    @pointerleave="hover = undefined"
    @click="emit('pick', label.r, $event.shiftKey)"
    @dblclick.left.exact="emit('enter', label.r)"
    @contextmenu.prevent="emit('menu', label.r, $event)"
    @keydown.shift.f10.prevent.stop="emit('menu', label.r, $event)"
  >
    <span>{{ label.title }}</span>
  </button>
</template>
<style scoped>
.work-mini { position: absolute; inset: 0; width: 100%; height: 100%; }
.work-region { position: absolute; display: block; padding: 5px 8px; text-align: left; font-size: 13px; line-height: 18px; font-weight: 550; }
.work-region span { display: block; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.work-region::after { content: ''; position: absolute; inset: 0 auto auto 0; width: max(100%, var(--area-w)); height: var(--area-h); border-radius: var(--radius-panel); pointer-events: none; }
.work-region.reveal { z-index: 1; }
.work-region.dense span, .work-region.reveal span { width: fit-content; max-width: 100%; padding: 2px 6px; border-radius: 6px; background: var(--raised); box-shadow: var(--control-shadow); }
.work-region:not(.single)::after { pointer-events: auto; }
.work-region:hover::after { box-shadow: inset 0 0 0 1px var(--panel-line); }
.work-region[aria-pressed=true]::after { box-shadow: inset 0 0 0 1.5px var(--control-active); }
</style>
