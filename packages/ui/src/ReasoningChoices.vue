<script setup lang="ts">
import { nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import { ChevronRight } from '@astral/icons'
import { reasoningPages } from './model-picker'

const props = defineProps<{
  value: string
  options: Array<{ value: string; label: string }>
  labels: { reasoning: string; previous: string; next: string }
  busy?: boolean
}>()
const emit = defineEmits<{ choose: [value: string] }>()
const strip = ref<HTMLElement>()
const caption = ref<HTMLElement>()
const page = ref(0)
const pages = ref<number[]>([])
const compact = ref(false)
let observer: ResizeObserver | undefined
function buttons() { return [...strip.value!.querySelectorAll<HTMLButtonElement>('.effort-option')] }

// offsetWidth rounds to whole pixels. Reserve the rounding margin on each
// label so a fractional font advance cannot clip the last button.
function layout() {
  const width = strip.value!.clientWidth
  const items = buttons()
  const size = items.map(button => button.offsetWidth + 2.5)
  const total = size.reduce((a, b) => a + b, 0)
  compact.value = total + caption.value!.offsetWidth + 6 > width
  const starts = total > width ? reasoningPages(size, width - 60) : [0]
  pages.value = starts
  const selected = props.options.findIndex(option => option.value === props.value)
  page.value = Math.max(0, starts.findLastIndex(first => first <= selected))
}
function hidden(index: number) {
  return index < (pages.value[page.value] ?? 0) || index >= (pages.value[page.value + 1] ?? Infinity)
}
function move(event: KeyboardEvent) {
  const items = buttons()
  const index = items.findIndex(item => item === event.target)
  if (index === -1) return
  const target = index + (event.key === 'ArrowLeft' ? -1 : 1)
  if (!items[target]) return
  if (hidden(target)) page.value += target > index ? 1 : -1
  void nextTick(() => items[target]?.focus())
}
function observeChoices() {
  observer?.disconnect()
  observer = new ResizeObserver(layout)
  observer.observe(strip.value!)
  observer.observe(caption.value!)
  for (const button of buttons()) observer.observe(button)
  layout()
}
onMounted(observeChoices)
watch(() => props.options.map(item => item.value).join('\n'), observeChoices, { flush: 'post' })
watch(() => props.value, layout, { flush: 'post' })
onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <div
    ref="strip"
    class="effort"
    role="group"
    :aria-label="labels.reasoning"
    @keydown.left.stop.prevent="move"
    @keydown.right.stop.prevent="move"
  >
    <span
      ref="caption"
      class="caption"
      :class="{ measured: compact }"
    >{{ labels.reasoning }}</span>
    <button
      v-if="pages.length > 1"
      type="button"
      class="step previous"
      :disabled="!page"
      :aria-label="labels.previous"
      @click="page--"
    >
      <ChevronRight aria-hidden="true" />
    </button>
    <button
      v-for="(option, index) in options"
      :key="option.value"
      type="button"
      class="effort-option"
      :class="{ measured: hidden(index) }"
      :aria-pressed="option.value === value"
      :disabled="busy"
      @click="emit('choose', option.value)"
    >
      {{ option.label }}
    </button>
    <button
      v-if="pages.length > 1"
      type="button"
      class="step"
      :disabled="page >= pages.length - 1"
      :aria-label="labels.next"
      @click="page++"
    >
      <ChevronRight aria-hidden="true" />
    </button>
  </div>
</template>

<style scoped>
.effort {
  display: flex;
  flex-wrap: nowrap;
  position: relative;
  align-items: center;
  overflow: hidden;
  gap: 2px;
  margin: 0 8px 0 10px;
  padding-bottom: 9px;
  color: var(--muted);
  font-size: 12px;
  white-space: nowrap;
  animation: effort-in var(--motion-normal) var(--ease-out);
}
.caption { margin-right: 4px; flex: none; }
.measured { visibility: hidden; position: absolute; top: 0; left: 0; }
.effort button {
  flex: none;
  white-space: nowrap;
  min-height: 28px;
  padding: 3px 8px;
  line-height: 18px;
  border-radius: 6px;
  outline-offset: -2px;
}
.effort-option { max-width: calc(100% - 60px); overflow: hidden; text-overflow: ellipsis; color: var(--ink); }
.effort-option:active:not(:disabled), .step:active:not(:disabled) { background: var(--selected); }
.effort-option[aria-pressed='true'] { background: var(--control-active); color: var(--control-on-active); }
.step { display: grid; place-items: center; width: 28px; margin-left: auto; }
.step svg { width: 14px; height: 14px; }
.step.previous { margin-left: 0; margin-right: auto; }
.step.previous svg { transform: rotate(180deg); }
@keyframes effort-in { from { opacity: 0; transform: translateY(-2px); } }
@media (pointer: coarse) {
  .effort button { min-height: 36px; }
}
</style>
