<script setup lang="ts">
import { computed, onActivated, onDeactivated, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, useDelayedPending } from '@astral/ui'
import { useSession } from '../composables/useSession'
import type { SessionState } from '../lib/session-state'
import type { TranscriptPosition } from '../lib/transcript-position'
import type { WorkOrigin } from '../lib/work-graph'
import Transcript from './Transcript.vue'
import WorkOriginal from './work/WorkOriginal.vue'
import { modelUnavailableLabel } from '../lib/model-availability'

const props = withDefaults(defineProps<{ sessionID: string; viewing?: boolean; assignment?: WorkOrigin | 'latest' }>(), { viewing: true, assignment: undefined })
const emit = defineEmits<{ follow: [target: 'latest' | undefined] }>()
const { t } = useI18n()
const active = ref(true)
onActivated(() => { active.value = true })
onDeactivated(() => { active.value = false })
const visible = computed(() => active.value && props.viewing)
const history = computed(() => props.assignment === 'latest' ? undefined : props.assignment)
const id = computed(() => visible.value && !history.value ? props.sessionID : '')
const live = useSession(id)
// useSession restores a cached reading position synchronously. A graph jump
// overrides it once, so scrolling up afterwards still pauses normal following.
watch([id, () => props.assignment], ([session, target]) => {
  if (!session || target !== 'latest') return
  live.state.value.scrollPosition = undefined
  emit('follow', undefined)
}, { immediate: true })
const view = computed(() => live.state.value.view)
const error = computed(() => live.error.value || view.value?.error || (view.value?.model_available === false ? modelUnavailableLabel(view.value.model_unavailable_reason, t) : ''))
const waiting = useDelayedPending(() => !!id.value && !view.value && !live.error.value)
function rememberPosition(state: SessionState, position: TranscriptPosition) { state.scrollPosition = position }
</script>
<template>
  <div class="subagent-surface-body">
    <div
      v-if="error"
      class="subagent-surface-error"
      role="alert"
    >
      <p class="text-danger">
        {{ error }}
      </p>
      <Button
        v-if="live.error.value"
        size="small"
        @click="live.reconnect"
      >
        {{ t('retry') }}
      </Button>
    </div>
    <WorkOriginal
      v-if="visible && history"
      :key="history.entry_id || history.input_id"
      :origin="history"
      in-subagent
      @close="emit('follow', 'latest')"
    />
    <Transcript
      v-else-if="view"
      :key="sessionID"
      :state="live.state.value"
      :session-i-d="sessionID"
      :load-older="live.older"
      :loading-history="live.loadingHistory.value"
      readonly
      @position="rememberPosition"
    />
    <div
      v-else-if="waiting"
      class="subagent-surface-loading"
      role="status"
      :aria-label="t('loading')"
    >
      <span class="spinner" />
    </div>
  </div>
</template>
