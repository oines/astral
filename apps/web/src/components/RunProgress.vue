<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { exactTokens, formatTokens } from '../lib/format-tokens'
import { liveOutput } from '../lib/run-progress'
import type { SessionState } from '../lib/session-state'

const props = defineProps<{ state: SessionState }>()
const { t, locale } = useI18n()
const seconds = ref(0)
const tokens = ref(0)
const estimated = ref(false)
const startedAt = computed(() => Date.parse(props.state.view?.run_progress?.started_at ?? ''))
const elapsed = computed(() => {
  const s = seconds.value % 60
  const m = Math.floor(seconds.value / 60) % 60
  const h = Math.floor(seconds.value / 3600)
  return h ? t('runElapsedHours', { h, m, s }) : m ? t('runElapsedMinutes', { m, s }) : t('runElapsedSeconds', { s })
})
const fullOutput = computed(() => t(estimated.value ? 'runOutputEstimate' : 'runOutput', { count: exactTokens(tokens.value, locale.value) }))

// Read counters at a bounded cadence. Streaming changes never subscribe the
// transcript or historical process rows to a clock or a formatted token count.
let timer: ReturnType<typeof setTimeout> | undefined
let active = false
function update() {
  clearTimeout(timer)
  if (!active || document.hidden) return
  const output = liveOutput(props.state)
  if (!output || !Number.isFinite(startedAt.value)) return
  tokens.value = output.tokens
  estimated.value = output.estimated
  const ms = Math.max(0, Date.now() - startedAt.value)
  seconds.value = Math.floor(ms / 1000)
  timer = setTimeout(update, props.state.view?.attempt?.state === 'running' ? 250 : 1000 - ms % 1000)
}
function start() {
  if (active) return
  active = true
  update()
  document.addEventListener('visibilitychange', update)
}
function stop() {
  active = false
  clearTimeout(timer)
  document.removeEventListener('visibilitychange', update)
}
watch([() => props.state.view?.run_progress, () => props.state.view?.attempt], update, { flush: 'post' })
onMounted(start)
onActivated(start)
onDeactivated(stop)
onBeforeUnmount(stop)
</script>
<template>
  <span
    v-if="seconds || tokens"
    class="run-progress"
    aria-live="off"
  >
    <span v-if="seconds">{{ elapsed }}</span>
    <span
      v-if="tokens"
      :title="fullOutput"
      :aria-label="fullOutput"
    >↓ {{ estimated ? '≈' : '' }}{{ formatTokens(tokens, locale) }} tokens</span>
  </span>
</template>
<style scoped>
.run-progress { display: inline-flex; gap: 6px; flex-shrink: 0; color: var(--muted); font-size: 12px; font-variant-numeric: tabular-nums; white-space: nowrap; }
.run-progress::before, .run-progress > span + span::before { content: '·'; }
.run-progress > span + span::before { margin-right: 6px; }
@container chat (max-width: 480px) {
  .run-progress { order: 1; flex-basis: 100%; padding-left: 20px; flex-wrap: wrap; row-gap: 0; }
  .run-progress::before { display: none; }
}
</style>
