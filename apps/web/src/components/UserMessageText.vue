<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useResizeObserver } from '@vueuse/core'
import { useI18n } from 'vue-i18n'

const MAX_COLLAPSED_HEIGHT = 320
const props = defineProps<{ text: string }>()
const emit = defineEmits<{ expand: [] }>()
const { t } = useI18n()
const body = ref<HTMLElement>()
const expanded = ref(false)
const collapsible = ref(false)
// The 24px line height keeps this many characters below the threshold even at
// one character per line, including the vertical padding and a final newline.
const needsMeasurement = computed(() => props.text.length >= 13)

function measure() {
  const el = needsMeasurement.value ? body.value : undefined
  collapsible.value = Boolean(el && el.scrollHeight > MAX_COLLAPSED_HEIGHT + 36)
}

function toggle() {
  emit('expand')
  expanded.value = !expanded.value
}

useResizeObserver(() => needsMeasurement.value ? body.value : undefined, measure)
watch([body, () => props.text], measure, { flush: 'post' })
</script>
<template>
  <div
    class="user-text-shell"
    :class="{ collapsible, collapsed: collapsible && !expanded }"
  >
    <div
      ref="body"
      class="user-text"
    >
      {{ text }}
    </div>
    <button
      v-if="collapsible"
      type="button"
      class="user-text-toggle"
      :aria-expanded="expanded"
      @click="toggle"
    >
      {{ t(expanded ? 'showLess' : 'showMore') }}
    </button>
  </div>
</template>
