<script setup lang="ts">
import { computed, onMounted, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button } from '@astral/ui'
import type { SessionView } from '../lib/types'
import { exactTokens, formatTokens } from '../lib/format-tokens'

const props = defineProps<{ usage?: SessionView['context_usage']; ratio?: number; disabled: boolean; autofocus?: boolean }>()
const emit = defineEmits<{ compact: [] }>()
const { t, locale } = useI18n()
const exact = ref(false)
function quantities(format: typeof formatTokens) {
  const { input_tokens: used, context_window: capacity } = props.usage ?? {}
  return [used, capacity].map(value => value == null ? '—' : format(value, locale.value)).join(' / ') + ' tokens'
}
const full = computed(() => quantities(exactTokens))
const panel = ref<HTMLElement>()
onMounted(() => { if (props.autofocus) panel.value?.focus() })
</script>
<template>
  <div
    ref="panel"
    class="context-menu"
    tabindex="-1"
  >
    <strong>{{ t('context') }} <span>{{ ratio === undefined ? '—' : `${ratio}%` }}</span></strong>
    <div class="context-meter">
      <span :style="{ width: `${ratio ?? 0}%` }" />
    </div>
    <button
      v-if="usage"
      type="button"
      class="muted context-count"
      :title="full"
      :aria-pressed="exact"
      @click="exact = !exact"
    >
      {{ exact ? full : quantities(formatTokens) }}
    </button>
    <p
      v-if="!usage"
      class="muted small"
    >
      {{ t('contextNotReported') }}
    </p>
    <Button
      variant="secondary"
      size="small"
      :disabled="disabled"
      @click="emit('compact')"
    >
      {{ t('compact') }}
    </Button>
  </div>
</template>
<style scoped>
.context-count { padding: 0; border: 0; background: none; text-align: left; font-variant-numeric: tabular-nums; }
</style>
