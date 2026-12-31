<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import type { AstralInternalDomainQuotaWindow as QuotaWindow } from '@astral/sdk'
import { RefreshCw } from '@astral/icons'
import { useDelayedPending } from '@astral/ui'
import type { ProviderQuotaState } from '../composables/useProviderQuotas'
import { createDateTimeFormatter, formatDateTime } from '../lib/timezone'
import { useAppStore } from '../stores/app'

const props = defineProps<{ providerName: string; state?: ProviderQuotaState; part: 'summary' | 'refresh' | 'details' }>()
defineEmits<{ refresh: [] }>()
const { t, locale } = useI18n()
const app = useAppStore()
const data = computed(() => props.state?.data)
const windows = computed(() => data.value?.windows ?? [])
const balances = computed(() => data.value?.balances ?? [])
const available = computed(() => balances.value.find(item => item.label === 'available') ?? balances.value[0])
const lowest = computed(() => windows.value.reduce<QuotaWindow | undefined>(
  (min, item) => !min || item.remaining_percent < min.remaining_percent ? item : min, undefined,
))
const now = ref(Date.now())
watch(() => props.part === 'details', (visible, _, cleanup) => {
  if (!visible || typeof window === 'undefined') return
  now.value = Date.now()
  const timer = setInterval(() => { now.value = Date.now() }, 15_000)
  cleanup(() => clearInterval(timer))
}, { immediate: true })
const waiting = useDelayedPending(() => props.part === 'refresh' && !!props.state?.loading)
const limited = computed(() => !!props.state?.retryAt)
const refreshError = computed(() => {
  if (!props.state?.error || !data.value) return ''
  const time = timestamp(data.value.checked_at)
  if (!props.state.retryAt) return t('quotaError', { time })
  const retry = formatDateTime(new Date(props.state.retryAt).toISOString(), locale.value, app.displayTimezone, { hourCycle: 'h23', timeStyle: 'medium' })
  return t('quotaRetry', { time, retry })
})
const labels: Record<string, string> = {
  '1d': 'quotaDay', '1w': 'quotaWeek', '1mo': 'quotaMonth', '1y': 'quotaYear', period: 'quotaPeriod', session: 'quotaSession', budget: 'quotaBudget',
  prepaid: 'quotaPrepaid', account: 'quotaAccount', key: 'quotaKey', individual: 'quotaIndividual', booster: 'quotaBooster',
  available: 'quotaAvailable', cash: 'quotaCash', bonus: 'quotaBonus', credit: 'quotaCredit', frozen: 'quotaFrozen',
  credits: 'quotaCredits', quota: 'quotaUnits', tokens: 'quotaTokens', requests: 'quotaRequests', monthly: 'quotaMonthly',
}
function label(value: string) {
  return value.split(':').map(part => labels[part] ? t(labels[part]) : part).join(' · ')
}

function amount(value: number, currency: string, compact = false) {
  const short = compact && Math.abs(value) >= (currency === 'credits' ? 1000 : 10000)
  const options: Intl.NumberFormatOptions = { maximumFractionDigits: compact ? 2 : 6 }
  if (/^[A-Z]{3}$/.test(currency)) Object.assign(options, { style: 'currency', currency, currencyDisplay: 'narrowSymbol' })
  if (short) Object.assign(options, { notation: 'compact', maximumSignificantDigits: 3 })
  const smallest = 10 ** -(options.maximumFractionDigits ?? 2)
  const tiny = value !== 0 && Math.abs(value) < smallest
  const formatted = new Intl.NumberFormat(locale.value, options).format(tiny ? Math.sign(value) * smallest : value)
  const unit = compact && currency === 'credits' ? t('quotaCreditsShort') : label(currency)
  return (tiny ? value > 0 ? '<' : '>' : '') + (options.style ? formatted : `${formatted} ${unit}`.trim())
}
const summary = computed(() => available.value ? amount(available.value.amount, available.value.currency, true) : '')
function count(item: QuotaWindow) {
  if (item.remaining === undefined) return ''
  const unit = item.unit ?? ''
  const remaining = amount(item.remaining, item.total !== undefined && !/^[A-Z]{3}$/.test(unit) ? '' : unit)
  return t('quotaRemaining', { value: item.total === undefined ? remaining : `${remaining} / ${amount(item.total, unit)}` })
}
function percent(value: number) {
  if (value > 0 && value < 1) return '<1%'
  if (value > 99 && value < 100) return '>99%'
  return `${Math.round(value)}%`
}
function tone(value: number) {
  return value <= 10 ? 'critical' : value <= 25 ? 'low' : 'healthy'
}
function timestamp(value: string, weekday = false) {
  if (weekday) {
    const day = createDateTimeFormatter(locale.value, app.displayTimezone, { weekday: 'short' }, false).format(new Date(value))
    return day + ' ' + formatDateTime(value, locale.value, app.displayTimezone, { hourCycle: 'h23', hour: '2-digit', minute: '2-digit' })
  }
  return formatDateTime(value, locale.value, app.displayTimezone, {
    month: 'numeric', day: 'numeric',
    hourCycle: 'h23', hour: '2-digit', minute: '2-digit',
  })
}
function nextChange(item: QuotaWindow) {
  if (!item.resets_at) return ''
  const minutes = Math.ceil((Date.parse(item.resets_at) - now.value) / 60_000)
  const { reset_kind: kind } = item
  if (!Number.isFinite(minutes)) return ''
  if (minutes <= 0) return kind === 'expiry' ? t('quotaExpired') : ''
  if (minutes <= 360) {
    const h = Math.floor(minutes / 60)
    const m = minutes % 60
    const time = t(h && m ? 'quotaHoursMinutes' : h ? 'quotaHours' : 'quotaMinutes', { h, m })
    return t(kind === 'expiry' ? 'quotaExpiresIn' : kind === 'recovery' ? 'quotaRecoverIn' : 'quotaResetIn', { time })
  }
  const time = timestamp(item.resets_at, minutes < 6 * 1440)
  return t(kind === 'expiry' ? 'quotaExpiresAt' : kind === 'recovery' ? 'quotaRecoverAt' : 'quotaResetAt', { time })
}
</script>
<template>
  <div
    v-if="data && part === 'details'"
    class="quota-details"
  >
    <div
      v-if="windows.length"
      class="quota-windows"
    >
      <div
        v-for="(item, index) in windows"
        :key="[item.label, item.unit, index].join(':')"
        class="quota-window"
      >
        <span>{{ label(item.label) }}</span>
        <span
          aria-hidden="true"
          class="quota-bar"
          :data-level="tone(item.remaining_percent)"
          :style="{ '--remaining': item.remaining_percent + '%' }"
          :data-empty="item.remaining_percent === 0 || undefined"
        />
        <span
          class="quota-percent"
          role="meter"
          :aria-label="label(item.label)"
          aria-valuemin="0"
          aria-valuemax="100"
          :aria-valuenow="item.remaining_percent"
          :aria-valuetext="t('quotaRemaining', { value: percent(item.remaining_percent) })"
        >{{ percent(item.remaining_percent) }}</span>
        <span class="quota-time">{{ nextChange(item) }}</span>
        <span
          v-if="item.remaining !== undefined"
          class="quota-count"
        >{{ count(item) }}</span>
      </div>
    </div>
    <div
      v-for="(item, index) in balances"
      :key="[item.label, item.currency, index].join(':')"
      class="quota-balance"
    >
      <span>{{ label(item.label) }}</span>
      <span>{{ amount(item.amount, item.currency) }}</span>
    </div>
    <p
      v-if="refreshError"
      class="quota-error"
      role="status"
    >
      {{ refreshError }}
    </p>
  </div>
  <button
    v-else-if="data && part === 'refresh'"
    type="button"
    class="quota-refresh"
    :class="{ limited }"
    :aria-label="t('quotaRefresh', { name: providerName })"
    :aria-busy="state?.loading || undefined"
    :aria-disabled="state?.loading || limited || undefined"
    @click="!state?.loading && !limited && $emit('refresh')"
  >
    <span
      v-if="waiting"
      class="spinner"
      aria-hidden="true"
    />
    <RefreshCw
      v-else
      aria-hidden="true"
    />
  </button>
  <span
    v-else-if="data && (lowest || available)"
    class="quota-summary"
    role="img"
    :aria-label="t('quotaRemaining', { value: lowest ? percent(lowest.remaining_percent) : summary })"
  >
    <span
      v-if="lowest"
      aria-hidden="true"
      class="quota-bar"
      :data-level="tone(lowest.remaining_percent)"
      :style="{ '--remaining': lowest.remaining_percent + '%' }"
      :data-empty="lowest.remaining_percent === 0 || undefined"
    />
    <span
      v-else
      class="quota-amount"
    >{{ summary }}</span>
  </span>
</template>
<style scoped>
.quota-summary {
  display: flex;
  align-items: center;
  min-width: 0;
  flex: 0 0 68px;
  font-variant-numeric: tabular-nums;
  font-weight: 400;
}
.quota-refresh {
  display: grid;
  place-items: center;
  width: 100%;
  height: 100%;
  border-radius: var(--radius-control);
  color: var(--muted);
}
.quota-refresh:focus-visible { outline-offset: -3px; }
.quota-refresh:active:not([aria-disabled]) { color: var(--ink); transform: scale(.94); }
.quota-refresh[aria-disabled] { cursor: default; }
.quota-refresh.limited { opacity: .5; }
.quota-refresh svg { width: 15px; height: 15px; }
.quota-amount {
  flex: 1;
  min-width: 0;
  font-size: 12px;
  line-height: 16px;
  font-weight: 500;
  text-align: var(--quota-align, right);
  white-space: nowrap;
  overflow: hidden;
  text-overflow: ellipsis;
  color: var(--ink);
}

.quota-bar {
  --charge: color-mix(in srgb, var(--success) 44%, #0ccc77);
  position: relative;
  width: 100%;
  height: 5px;
  overflow: hidden;
  border-radius: 10px;
  background: color-mix(in srgb, var(--muted) 18%, transparent);
}
.quota-bar[data-level=low] { --charge: #e19920; }
.quota-bar[data-level=critical] {
  --charge: color-mix(in srgb, var(--danger) 55%, #fb5147);
  background: color-mix(in srgb, var(--charge) 20%, transparent);
}
.quota-bar::before, .quota-bar::after {
  content: '';
  position: absolute;
  inset: 0 auto 0 0;
  width: max(1px, var(--remaining));
  border-radius: inherit;
  background: var(--charge);
  transition: width var(--motion-normal) var(--ease-out), background var(--motion-fast) ease;
}
.quota-bar::before {
  opacity: .32;
  transition: width var(--motion-panel) var(--ease-out) var(--motion-fast);
}
.quota-bar[data-empty]::before, .quota-bar[data-empty]::after { width: 0; }
.quota-details { font-size: 12px; line-height: 17px; font-variant-numeric: tabular-nums; overflow-x: auto; overscroll-behavior: contain; scrollbar-width: thin; }
.quota-windows {
  display: grid;
  grid-template-columns: max-content minmax(24px, 1fr) minmax(38px, max-content) max-content;
  white-space: nowrap;
  column-gap: 7px;
}
.quota-window {
  display: grid;
  grid-template-columns: subgrid;
  grid-column: 1 / -1;
  align-items: center;
  padding: 4px 0;
}
.quota-window .quota-bar { height: 4px; }
.quota-percent { white-space: nowrap; text-align: right; font-weight: 550; }
.quota-time { text-align: right; white-space: nowrap; color: var(--muted); }
.quota-count { grid-column: 1 / -1; color: var(--muted); margin-top: 3px; }
.quota-balance {
  white-space: nowrap;
  display: flex;
  align-items: baseline;
  justify-content: space-between;
  gap: 8px;
  padding: 4px 0;
}
.quota-balance > :first-child { color: var(--muted); }
.quota-balance > :last-child { font-weight: 500; text-align: right; }
.quota-error { margin: 4px 0; color: var(--danger); }
@media (prefers-reduced-motion: reduce) {
  .quota-bar::before, .quota-bar::after { transition: none; }
}
</style>
