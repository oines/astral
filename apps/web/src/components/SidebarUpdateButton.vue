<script setup lang="ts">
import { computed, useId } from 'vue'
import { useI18n } from 'vue-i18n'
import { useLocalStorage } from '@vueuse/core'
import { Download, RefreshCw, X } from '@astral/icons'
import { Button, useDelayedPending } from '@astral/ui'
import { useStorageKey } from '../host'
import type { SoftwareUpdateControls } from '../composables/useSoftwareUpdates'

const props = defineProps<{ updates: SoftwareUpdateControls }>()
const { state, action, actionLabel, busy, waiting, phase, progress, failure, act } = props.updates
const { t } = useI18n()
const hintID = useId()
const storageKey = useStorageKey()
const dismissedVersion = useLocalStorage(storageKey('astral:dismissed-update'), '', { writeDefaults: false })
const offeredVersion = computed(() => !busy.value && phase.value === 'available' ? state.value?.version : undefined)
const showHint = computed(() => !!offeredVersion.value && offeredVersion.value !== dismissedVersion.value)
const visible = computed(() => action.value === 'update' || waiting.value ||
  state.value?.operationState === 'running' || phase.value === 'downloading' || phase.value === 'installing')
const failed = computed(() => phase.value === 'error' && !busy.value)
const showRing = useDelayedPending(() => visible.value && busy.value)
const label = computed(() => t(actionLabel.value))
</script>

<template>
  <template v-if="visible">
    <div
      v-if="showRing"
      class="sidebar-update update-ring"
      :class="{ indeterminate: progress === undefined }"
      :role="phase === 'downloading' && !waiting ? 'progressbar' : 'status'"
      :aria-label="label"
      :title="label"
      :aria-valuenow="progress"
    >
      <svg
        viewBox="0 0 40 40"
        fill="none"
        stroke="currentColor"
        stroke-width="3"
        aria-hidden="true"
      >
        <circle
          cx="20"
          cy="20"
          r="17.5"
          opacity=".16"
        />
        <circle
          cx="20"
          cy="20"
          r="17.5"
          pathLength="100"
          stroke-linecap="round"
          stroke-dasharray="100"
          :stroke-dashoffset="progress === undefined ? 73 : 100 - progress"
        />
      </svg>
      <span v-if="progress !== undefined">{{ progress }}%</span>
    </div>
    <Button
      v-else
      class="sidebar-update"
      :class="{ failed }"
      size="icon"
      :disabled="busy"
      :aria-label="label"
      :title="label"
      :aria-describedby="showHint || failed ? hintID : undefined"
      @click="act('update')"
    >
      <RefreshCw
        v-if="failed"
        aria-hidden="true"
      />
      <Download
        v-else
        aria-hidden="true"
      />
    </Button>
    <div
      v-if="showHint"
      class="sidebar-update-hint"
    >
      <div :id="hintID">
        <strong>{{ t('desktopUpdateHint', { version: offeredVersion }) }}</strong>
        {{ t('desktopUpdateInterruption') }}
      </div>
      <Button
        variant="ghost"
        size="icon"
        class="sidebar-update-dismiss"
        :aria-label="t('desktopUpdateDismiss')"
        @click="dismissedVersion = offeredVersion || ''"
      >
        <X aria-hidden="true" />
      </Button>
    </div>
    <p
      v-else-if="failed"
      :id="hintID"
      class="sidebar-update-hint"
      role="alert"
    >
      {{ failure }}
    </p>
    <p
      v-else-if="showRing && progress === undefined"
      class="sidebar-update-hint"
    >
      {{ label }}
    </p>
  </template>
</template>

<style scoped>
.sidebar-update {
  grid-area: 2 / 2;
  display: grid;
  place-items: center;
  width: 36px;
  height: 36px;
  padding: 0;
  border-radius: 50%;
  color: var(--accent);
  background: var(--raised);
  border: var(--hairline) solid var(--line);
}
.sidebar-update > svg { width: 17px; height: 17px; }
.sidebar-update.button:hover:not(:disabled) { background: var(--accent-soft); }
.sidebar-update.failed { color: var(--danger); background: var(--danger-soft); }
.update-ring {
  position: relative;
  border: none;
  background: transparent;
  font-size: 10px;
  font-weight: 600;
  font-variant-numeric: tabular-nums;
  letter-spacing: -.04em;
}
.update-ring > svg { position: absolute; inset: 0; width: 100%; height: 100%; transform: rotate(-90deg); }
@media (prefers-reduced-motion: no-preference) {
  .update-ring.indeterminate > svg { animation: update-rotate 1s linear infinite; }
  .update-ring:not(.indeterminate) circle { transition: stroke-dashoffset .22s linear; }
}
@keyframes update-rotate { to { transform: rotate(270deg); } }
.sidebar-update-hint {
  grid-area: 1 / 1 / 2 / -1;
  display: flex;
  align-items: flex-start;
  justify-content: space-between;
  padding: 8px 0 8px 12px;
  font-size: 12px;
  line-height: 1.5;
  color: var(--muted);
  overflow-wrap: anywhere;
}
.sidebar-update-hint strong { display: block; margin-bottom: 2px; font-weight: 500; color: var(--ink); }
.sidebar-update-hint[role="alert"] { color: var(--danger); max-height: 25dvh; overflow-y: auto; }
.sidebar-update-dismiss { margin-top: -7px; flex: none; color: var(--muted); }
.sidebar-update-dismiss svg { width: 14px; height: 14px; }
@media (pointer: coarse) {
  .sidebar-update, .sidebar-update-dismiss { width: 40px; height: 40px; }
}
</style>
