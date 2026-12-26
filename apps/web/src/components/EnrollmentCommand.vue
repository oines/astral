<script setup lang="ts">
import { computed, useTemplateRef, watch } from 'vue'
import { Check, Copy } from '@astral/icons'
import { Button, useDelayedPending } from '@astral/ui'
import { useI18n } from 'vue-i18n'
import { useClipboard } from '../composables/useClipboard'
import { useEnrollmentShortCommand, type EnrollmentCommandInput } from '../composables/useEnrollmentShortCommand'
import { formatDateTime } from '../lib/timezone'
import { useAppStore } from '../stores/app'

const props = defineProps<EnrollmentCommandInput & { busy: boolean }>()
defineEmits<{ edit: []; regenerate: [] }>()
const { t, locale } = useI18n()
const app = useAppStore()
const { copy, copied } = useClipboard()
const { wantShort, supported, showShort, displayed, claimed, loading, command, shortExpired, timeLeft, error, regenerate } = useEnrollmentShortCommand(props)
const waiting = useDelayedPending(() => loading.value && showShort.value)
const codeIndex = computed(() => showShort.value && command.value ? displayed.value.lastIndexOf(command.value.code) : -1)
watch(displayed, () => { copied.value = false })

// Reveal the first result inside this dialog only. Leave focus, the page and
// subsequent scrolling to the user, even when the countdown or source changes.
const panel = useTemplateRef<HTMLElement>('panel')
watch(() => !!(panel.value && (displayed.value || error.value)), () => {
  const element = panel.value
  const dialog = element?.closest<HTMLElement>('[role="dialog"]')
  if (!element || !dialog) return
  const bounds = element.getBoundingClientRect()
  const bottom = showShort.value ? bounds.bottom : Math.min(bounds.bottom, bounds.top + 100)
  const overflow = bottom - dialog.getBoundingClientRect().bottom
  if (overflow > 0) dialog.scrollTop += overflow + 16
}, { flush: 'post', once: true })
</script>
<template>
  <div
    ref="panel"
    class="enrollment-command"
  >
    <template v-if="enrollment.state === 'expired'">
      <p class="muted">
        {{ t('enrollmentExpired') }}
      </p>
      <Button
        variant="primary"
        :busy="busy"
        @click="$emit('regenerate')"
      >
        {{ t('generateCommand') }}
      </Button>
    </template>
    <p
      v-else-if="enrollment.computer_id"
      class="muted"
    >
      {{ t('computerCommand.waitingOnline') }}
    </p>
    <template v-else>
      <div
        v-if="supported"
        class="row wrap"
      >
        <Button
          v-for="short in [true, false]"
          :key="String(short)"
          :variant="wantShort === short ? 'secondary' : 'ghost'"
          size="small"
          :aria-pressed="wantShort === short"
          @click="wantShort = short"
        >
          {{ t(short ? 'computerCommand.short' : 'computerCommand.full') }}
        </Button>
      </div>
      <div
        v-if="displayed"
        class="row enrollment-code"
      >
        <pre
          class="connection-command"
          :class="{ 'short-command': showShort }"
        ><template v-if="command && codeIndex >= 0">{{ displayed.slice(0, codeIndex) }}<span><strong>{{ command.code }}</strong>{{ displayed.slice(codeIndex + command.code.length) }}</span></template><template v-else>{{ displayed }}</template></pre>
        <Button
          variant="ghost"
          size="icon"
          :aria-label="t(copied ? 'copied' : 'copy')"
          :title="t(copied ? 'copied' : 'copy')"
          @click="copy(displayed)"
        >
          <Check v-if="copied" /><Copy v-else />
        </Button>
      </div>
      <p
        v-if="showShort && error"
        role="alert"
        class="error-box"
      >
        {{ t('computerCommand.shortError') }} {{ error }}
      </p>
      <div class="row between wrap">
        <p
          v-if="showShort && claimed"
          class="muted"
        >
          {{ t('computerCommand.claimed') }}
        </p>
        <template v-else-if="showShort && (error || shortExpired)">
          <p
            v-if="shortExpired"
            class="muted"
          >
            {{ t('computerCommand.shortExpired') }}
          </p>
          <Button
            size="small"
            variant="secondary"
            :busy="loading"
            @click="regenerate"
          >
            {{ t('computerCommand.regenerate') }}
          </Button>
        </template>
        <span
          v-else-if="waiting"
          class="spinner"
          role="status"
          :aria-label="t('loading')"
        />
        <p
          v-else-if="displayed"
          class="muted"
        >
          {{ t('waitingComputer') }} · {{ showShort ? t('computerCommand.countdown', { time: timeLeft }) : t('computerCommand.validUntil', { time: formatDateTime(enrollment.expires_at, locale, app.displayTimezone) }) }}
        </p>
        <Button
          variant="ghost"
          size="small"
          :disabled="busy"
          @click="$emit('edit')"
        >
          {{ t('computerCommand.editConnection') }}
        </Button>
      </div>
    </template>
  </div>
</template>
<style scoped>
.enrollment-command { display: flex; flex-direction: column; gap: var(--settings-row-padding); min-width: 0; font-variant-numeric: tabular-nums; }
.enrollment-code { padding-right: 6px; background: var(--surface); border-radius: var(--radius-panel); gap: 0; align-items: flex-start; }
.enrollment-code .button { margin-top: 7px; flex: none; }
.connection-command { min-width: 0; flex: 1; padding: var(--settings-row-padding); overflow-wrap: anywhere; }
.short-command { font-size: 16px; text-wrap: balance; }
.short-command span { white-space: nowrap; }
.short-command strong { color: var(--accent); font-weight: 650; }
</style>
