<script setup lang="ts">
import { computed, onActivated, onBeforeUnmount, onDeactivated, onMounted, ref, shallowRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { getModelUsage } from '@astral/sdk'
import { Button, Select, SettingsSection, useDelayedPending } from '@astral/ui'
import { useAppStore } from '../../../stores/app'
import { errorText, request } from '../../../lib/api'
import { hitLabel, summarizeUsage, type UsageOverview } from '../../../lib/model-usage'
import UsageChart from './UsageChart.vue'
import UsageCount from './UsageCount.vue'
import UsageSources from './UsageSources.vue'

const app = useAppStore()
const { t } = useI18n()
const data = shallowRef<UsageOverview>()
const error = ref('')
const loading = ref(false)
const waiting = useDelayedPending(loading)
const range = ref('30')
const periods = computed(() => [
  { value: '1', label: t('usageToday') },
  ...[7, 30].map(n => ({ value: String(n), label: t('usageDays', { n }) })),
])
const usage = computed(() => data.value && summarizeUsage(data.value, Number(range.value)))
const botNames = computed(() => new Map(app.agents.map(bot => [bot.id, bot.name])).set('', t('usageSystem')))
const modelNames = computed(() => {
  const labels = new Map<string, string>()
  const providers = new Map<string, string>()
  const seen = new Set<string>()
  const duplicates = new Set<string>()
  const current = new Map(app.models.map(m => [m.id, m]))
  for (const [key, profile] of usage.value?.profiles ?? []) {
    const model = current.get(profile.profile_id)
    const same = model && (!profile.model_id || model.model_id === profile.model_id) &&
      (!profile.provider_id || model.provider_id === profile.provider_id)
    const label = (same && model.name) || profile.model_id || profile.profile_id || t('usageModel')
    labels.set(key, label)
    providers.set(key, (same && model.provider_name) || profile.provider_id || profile.profile_id)
    if (seen.has(label)) duplicates.add(label)
    seen.add(label)
  }
  for (const [key, label] of labels) {
    if (duplicates.has(label)) labels.set(key, providers.get(key) + ' / ' + label)
  }
  return labels
})

let controller: AbortController | undefined
let visible = false
async function load() {
  controller?.abort()
  const current = new AbortController()
  controller = current
  loading.value = true
  error.value = ''
  try {
    const next = await request(getModelUsage({ query: { days: 30 }, signal: current.signal }))
    if (!current.signal.aborted) data.value = next
  } catch (e) {
    if (!current.signal.aborted) error.value = errorText(e)
  } finally {
    if (!current.signal.aborted) loading.value = false
  }
}
function activate() {
  if (visible) return
  visible = true
  void load()
}
function stop() {
  controller?.abort()
  visible = false
  loading.value = false
  data.value = undefined
}
onMounted(activate)
onActivated(activate)
onDeactivated(stop)
onBeforeUnmount(stop)
watch(() => app.timezone, () => { if (visible) void load() })
</script>
<template>
  <div class="settings-sections">
    <header class="settings-title">
      <h1>{{ t('modelUsage') }}</h1>
      <Select
        v-model="range"
        :options="periods"
        :label="t('usageRange')"
      />
    </header>
    <div
      v-if="error"
      class="row error-box"
      role="alert"
    >
      {{ error }}
      <Button @click="load">
        {{ t('retry') }}
      </Button>
    </div>
    <span
      v-else-if="waiting && !data"
      class="spinner"
      role="status"
      :aria-label="t('loading')"
    />
    <template v-if="usage">
      <SettingsSection>
        <dl
          class="totals"
          aria-live="polite"
        >
          <div>
            <dt>{{ t('usageTokens') }}</dt>
            <dd><UsageCount :row="usage.total" /></dd>
          </div>
          <div>
            <dt>{{ t('usageCache') }}</dt>
            <dd>{{ hitLabel(usage.total) }}</dd>
          </div>
        </dl>
        <p
          v-if="data?.partial || usage.total.reported < usage.total.requests"
          class="muted small incomplete"
        >
          {{ t('usagePartial') }}
        </p>
        <UsageChart
          v-if="usage.total.tokens"
          :rows="usage.points"
          :hourly="range === '1'"
        />
        <p
          v-else-if="!usage.total.requests && !data?.partial"
          class="empty"
        >
          {{ t('usageNoData') }}
        </p>
      </SettingsSection>
      <template v-if="usage.total.requests">
        <UsageSources
          title="Bot"
          :names="botNames"
          :rows="usage.bots"
          :total="usage.total.tokens"
        />
        <UsageSources
          :title="t('usageModel')"
          :names="modelNames"
          :rows="usage.models"
          :total="usage.total.tokens"
        />
      </template>
    </template>
  </div>
</template>
<style scoped>
.totals { display: grid; grid-template-columns: repeat(2, minmax(0, 1fr)); gap: 16px; margin: 0; padding: var(--settings-group-padding) 0; }
.totals dt { font-size: 13px; color: var(--muted); }
.totals dd { margin: 4px 0 0; font-size: 22px; font-weight: 550; letter-spacing: -.4px; font-variant-numeric: tabular-nums; line-height: 1.35; }
.incomplete { margin-bottom: var(--settings-row-padding); }
@container settings (max-width: 420px) {
  .totals dd { font-size: 19px; }
  .totals dt { font-size: 12px; }
}
</style>
