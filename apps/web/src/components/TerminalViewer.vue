<script setup lang="ts">
import { onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { Terminal } from '@xterm/xterm'
import { FitAddon } from '@xterm/addon-fit'
import '@xterm/xterm/css/xterm.css'
import { useAppStore } from '../stores/app'
import type { ProcessOutputPosition } from '../composables/useProcessOutput'
const props = defineProps<{ content: string; position?: ProcessOutputPosition; inline?: boolean; follow?: boolean }>()
const app = useAppStore()
const host = ref<HTMLElement>()
const height = ref(72)
const terminal = new Terminal({ disableStdin: true, convertEol: true, fontSize: 12, lineHeight: 1.35, fontFamily: 'SFMono-Regular, Consolas, monospace', cursorBlink: false, scrollback: 10000, theme: { background: '#212121', foreground: '#ececec', cursor: '#212121' } })
const fit = new FitAddon()
let observer: ResizeObserver | undefined
let shown = ''
let lastPosition: ProcessOutputPosition | undefined
let completeRows = 0
let lineLength = 0
function theme() {
  const style = getComputedStyle(document.documentElement)
  const background = props.inline ? style.getPropertyValue('--bg').trim() : '#212121'
  const muted = style.getPropertyValue('--muted').trim() || '#888888'
  terminal.options.theme = {
    background,
    foreground: props.inline ? style.getPropertyValue('--ink').trim() : '#ececec',
    cursor: background,
    scrollbarSliderBackground: props.inline ? `${muted}47` : '#ffffff38',
    scrollbarSliderHoverBackground: props.inline ? `${muted}7a` : '#ffffff5c',
    scrollbarSliderActiveBackground: props.inline ? `${muted}a3` : '#ffffff80',
  }
}
function measureOutput(chunk: string, replace = false) {
  if (!props.inline) return
  if (replace) { completeRows = 0; lineLength = 0 }
  const columns = Math.max(terminal.cols, 1)
  const rows = (length: number) => Math.max(1, Math.ceil(length / columns))
  let start = 0
  while (completeRows < 18) {
    const newline = chunk.indexOf('\n', start)
    if (newline < 0) { lineLength += chunk.length - start; break }
    completeRows += rows(lineLength + newline - start)
    lineLength = 0
    start = newline + 1
  }
  height.value = Math.max(52, Math.min(300, (completeRows + rows(lineLength)) * 17 + 8))
}
function fitToHost() {
  const before = terminal.cols
  const readingTop = props.inline && !props.follow && terminal.buffer.active.viewportY === 0
  fit.fit()
  if (terminal.cols !== before) measureOutput(shown, true)
  if (readingTop && terminal.buffer.active.viewportY !== 0) terminal.scrollToTop()
}
function update(initial = false) {
  const { content, position } = props
  let replace = initial
  let chunk = content
  if (!initial && position && lastPosition && position.generation === lastPosition.generation) {
    const appended = position.end - lastPosition.end
    if (appended >= 0 && appended <= content.length) chunk = content.slice(content.length - appended)
    else replace = true
  } else if (!initial && (position?.generation ?? 0) === (lastPosition?.generation ?? 0) && content.startsWith(shown)) {
    chunk = content.slice(shown.length)
  } else {
    replace = true
  }
  const buffer = terminal.buffer.active
  const readingTop = props.inline && !props.follow && (initial || buffer.viewportY === 0 && buffer.baseY > 0)
  if (replace && !initial) terminal.reset()
  shown = content
  lastPosition = position
  measureOutput(chunk, replace)
  if (chunk) terminal.write(chunk, readingTop ? () => terminal.scrollToTop() : undefined)
}
onMounted(() => {
  if (!host.value) return
  theme()
  terminal.loadAddon(fit)
  terminal.open(host.value)
  fitToHost()
  update(true)
  observer = new ResizeObserver(fitToHost)
  observer.observe(host.value)
})
watch([() => props.content, () => props.position], () => update())
watch(() => app.dark, theme)
onBeforeUnmount(() => { observer?.disconnect(); terminal.dispose() })
</script>
<template>
  <div
    ref="host"
    class="terminal-viewer"
    :class="{ 'terminal-inline': inline }"
    :style="inline ? { height: `${height}px` } : undefined"
  />
</template>
<style scoped>
.terminal-viewer :deep(.xterm-scrollable-element > .shadow) { display: none !important; box-shadow: none !important; }
.terminal-viewer :deep(.xterm-scrollable-element > .scrollbar.vertical) { width: 8px !important; }
.terminal-viewer :deep(.xterm-scrollable-element > .scrollbar.vertical > .slider) { width: 4px !important; left: 2px !important; border-radius: 999px; }
.terminal-viewer :deep(.xterm-scrollable-element > .scrollbar.horizontal) { height: 8px !important; }
.terminal-viewer :deep(.xterm-scrollable-element > .scrollbar.horizontal > .slider) { height: 4px !important; top: 2px !important; border-radius: 999px; }
</style>
