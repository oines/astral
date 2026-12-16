<script setup lang="ts">
import { computed, ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { formatTokens, exactTokens } from '../../../lib/format-tokens'
import { hasTokens, type UsageTotal } from '../../../lib/model-usage'
const props = defineProps<{ row: UsageTotal }>()
const { t, locale } = useI18n()
const expanded = ref(false)
const exact = computed(() => exactTokens(props.row.tokens, locale.value))
</script>
<template>
  <button
    v-if="hasTokens(row)"
    type="button"
    :aria-pressed="expanded"
    :title="exact + ' Tokens'"
    @click="expanded = !expanded"
  >
    {{ expanded ? exact : formatTokens(row.tokens, locale) }}
  </button>
  <span
    v-else
    :title="t('usageUnreported')"
  >—</span>
</template>
<style scoped>
button { border: 0; padding: 0; background: transparent; color: inherit; font: inherit; text-align: inherit; max-width: 100%; overflow-wrap: anywhere; }
</style>
