<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { exactTokens, tokenAxis } from '../../../lib/format-tokens'
import { hasTokens, hitLabel, type UsageTotal } from '../../../lib/model-usage'
const props = defineProps<{ rows: UsageTotal[]; hourly: boolean }>()
const { t, locale } = useI18n()
const top = computed(() => {
  const largest = Math.max(1, ...props.rows.map(row => row.tokens))
  const step = 10 ** Math.floor(Math.log10(largest))
  return Math.ceil(largest / (step * 2)) * step * 2
})
const axis = computed(() => tokenAxis(top.value, locale.value))
const ticks = computed(() => {
  const n = props.rows.length
  if (n <= 7) return props.rows.map((_, i) => i)
  return [0, Math.round(n / 4), Math.round(n / 2), Math.round(n * .75), n - 1]
})
function label(i: number) {
  const value = props.rows[i]!.id
  return props.hourly ? value : value.slice(5).split('-').map(Number).join('/')
}
const active = ref(-1)
watch(() => props.rows, () => { active.value = -1 }, { flush: 'sync' })
const point = computed(() => props.rows[active.value])
const center = (index: number) => (index + .5) * 100 / props.rows.length
const position = (i: number) => ({ left: center(i) + '%', width: 100 / props.rows.length + '%' })
const exact = (value: number) => exactTokens(value, locale.value)
function inspect(event: PointerEvent | MouseEvent) {
  const box = (event.currentTarget as HTMLElement).getBoundingClientRect()
  const index = Math.floor((event.clientX - box.left) / box.width * props.rows.length)
  active.value = Math.max(0, Math.min(props.rows.length - 1, index))
}
function key(event: KeyboardEvent) {
  if (event.key === 'Escape') { active.value = -1; return }
  if (!['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return
  event.preventDefault()
  const last = props.rows.length - 1
  if (event.key === 'Home') active.value = 0
  if (event.key === 'End') active.value = last
  if (event.key === 'ArrowRight') active.value = Math.min(last, active.value + 1)
  if (event.key === 'ArrowLeft') active.value = active.value < 0 ? last : Math.max(0, active.value - 1)
}
</script>
<template>
  <div class="chart">
    <div class="bars">
      <div
        v-for="v in [0, .5, 1]"
        :key="v"
        class="rule"
        :style="{ bottom: v * 100 + '%' }"
      >
        <span>{{ axis(top * v) }}</span>
      </div>
      <!-- Keep the move transition's layout measurements out of pointer updates. -->
      <TransitionGroup
        v-memo="[rows]"
        name="columns"
      >
        <div
          v-for="(row, i) in rows"
          :key="row.id"
          class="column"
          :style="position(i)"
        >
          <i :style="{ transform: 'scaleY(' + row.tokens / top + ')' }" />
        </div>
      </TransitionGroup>
      <div
        v-if="point"
        class="column selected"
        :style="position(active)"
      >
        <i :style="{ transform: 'scaleY(' + point.tokens / top + ')' }" />
      </div>
      <div class="labels">
        <span
          v-for="i in ticks"
          :key="i"
          :style="{ left: 'clamp(14px,' + center(i) + '%,100% - 16px)' }"
        >{{ label(i) }}</span>
      </div>
      <button
        type="button"
        class="inspect"
        :aria-label="t(hourly ? 'usageHourChart' : 'usageDayChart')"
        @pointermove="inspect"
        @pointerleave="$event.pointerType === 'mouse' && (active = -1)"
        @click="$event.detail ? inspect($event) : active = rows.length - 1"
        @blur="active = -1"
        @keydown="key"
      />
      <div
        v-if="point"
        role="status"
        class="detail"
        :class="{ before: center(active) > 50 }"
        :style="{ '--point': center(active) + '%' }"
      >
        <strong>{{ label(active) }}
          <span>{{ hasTokens(point) ? exact(point.tokens) + ' Tokens' : t('usageUnreported') }}</span>
        </strong>
        <template v-if="point.tokens || point.reported">
          <div v-if="point.known || !point.input">
            <span>{{ t('usageHit') }}</span>{{ exact(point.hit) }}
          </div>
          <div v-if="point.known || !point.input">
            <span>{{ t('usageMiss') }}</span>{{ exact(point.known - point.hit) }}
          </div>
          <div v-if="point.input > point.known">
            <span>{{ t('usageUnknown') }}</span>{{ exact(point.input - point.known) }}
          </div>
          <div><span>{{ t('usageOutput') }}</span>{{ exact(point.output) }}</div>
          <div><span>{{ t('usageCache') }}</span>{{ hitLabel(point) }}</div>
        </template>
      </div>
    </div>
  </div>
</template>
<style scoped>
.chart { border-top: 1px solid var(--panel-line); padding: 24px 2px 40px 54px; font-size: 11px; color: var(--muted); font-variant-numeric: tabular-nums; }
.bars { display: flex; position: relative; height: 148px; }
.rule { position: absolute; width: 100%; height: 1px; background: var(--panel-line); }
.rule span { position: absolute; right: calc(100% + 8px); transform: translateY(-50%); white-space: nowrap; }
.column { display: flex; justify-content: center; position: absolute; inset-block: 0; translate: -50% 0; }
.column i { width: min(65%, 38px); transform-origin: bottom; border-radius: 2px 2px 0 0; background: color-mix(in srgb, var(--accent) 76%, var(--bg)); }
.selected i { background: var(--accent); }
@media (prefers-reduced-motion: no-preference) {
  .column:not(.selected) i { transition: transform var(--motion-panel) var(--ease-out); }
  .columns-move { transition: transform var(--motion-panel) var(--ease-out); }
  .columns-enter-active { transition: opacity var(--motion-normal) ease; }
  .columns-leave-active { transition: opacity var(--motion-fast) ease; }
  .columns-enter-from, .columns-leave-to { opacity: 0; }
}
.labels { position: absolute; inset: calc(100% + 8px) 0 auto; }
.labels span { position: absolute; transform: translateX(-50%); white-space: nowrap; }
.inspect { position: absolute; inset: 0; height: 100%; width: 100%; border: none; padding: 0; background: transparent; cursor: crosshair; touch-action: pan-y; }
.detail { --width: min(226px, 100% + 50px); position: absolute; top: 0; left: min(var(--point) + 12px, 100% - var(--width)); z-index: 1; width: var(--width); padding: 11px 14px; display: grid; gap: 4px; color: var(--ink); background: var(--raised); border: 1px solid var(--panel-line); border-radius: var(--radius-panel); box-shadow: var(--popover-shadow); pointer-events: none; font-size: 12px; }
.detail.before { left: max(-50px, var(--point) - var(--width) - 12px); }
.detail strong, .detail div { display: flex; align-items: center; justify-content: space-between; gap: 8px; }
.detail strong { font-size: 13px; font-weight: 550; margin-bottom: 3px; }
.detail div span { color: var(--muted); }
@container settings (max-width: 440px) {
  .labels span:nth-child(even) { display: none; }
}
</style>
