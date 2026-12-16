<script setup lang="ts">
import { useI18n } from 'vue-i18n'
import { SettingsSection } from '@astral/ui'
import { hitLabel, type UsageTotal } from '../../../lib/model-usage'
import UsageCount from './UsageCount.vue'

defineProps<{ title: string; rows: UsageTotal[]; names: Map<string, string>; total: number }>()
const { t } = useI18n()
</script>
<template>
  <SettingsSection
    class="usage-sources"
    :title="title"
  >
    <template #actions>
      <div class="metric-labels">
        <span>{{ t('usageTokens') }}</span>
        <span>{{ t('usageRate') }}</span>
      </div>
    </template>
    <TransitionGroup name="source">
      <div
        v-for="row in rows"
        :key="row.id"
        class="resource-row"
      >
        <div class="source">
          <strong>{{ names.get(row.id) || row.id || title }}</strong>
          <div
            v-if="total"
            class="track"
            aria-hidden="true"
          >
            <i :style="{ transform: 'scaleX(' + row.tokens / total + ')' }" />
          </div>
        </div>
        <div class="amount">
          <UsageCount :row="row" />
        </div>
        <div>{{ hitLabel(row) }}</div>
      </div>
    </TransitionGroup>
  </SettingsSection>
</template>
<style scoped>
.usage-sources { --amount-width: clamp(90px, 23cqw, 160px); --rate-width: clamp(64px, 16cqw, 116px); --source-gap: 12px; }
.resource-row, .metric-labels { display: grid; grid-template-columns: var(--amount-width) var(--rate-width); gap: var(--source-gap); text-align: end; }
.metric-labels { color: var(--muted); padding-right: calc(var(--settings-group-padding) + 1px); font-size: 12px; }
.resource-row { grid-template-columns: minmax(0, 1fr) var(--amount-width) var(--rate-width); font-size: 13px; font-variant-numeric: tabular-nums; }
.source { text-align: left; min-width: 0; display: grid; gap: 6px; overflow-wrap: anywhere; }
.track { width: min(100%, 240px); height: 3px; background: var(--surface); border-radius: 2px; overflow: hidden; }
.track i { display: block; height: 100%; transform-origin: left; background: var(--accent); border-radius: inherit; }
@media (prefers-reduced-motion: no-preference) {
  .track i, .source-move { transition: transform var(--motion-panel) var(--ease-out); }
  .source-enter-active { transition: opacity var(--motion-normal) ease; }
  .source-enter-from { opacity: 0; }
}
@container settings (max-width: 460px) {
  .usage-sources { --source-gap: 6px; }
  .resource-row, .resource-row strong { font-size: 12px; }
}
</style>
