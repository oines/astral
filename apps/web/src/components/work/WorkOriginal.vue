<script setup lang="ts">
import { computed, nextTick, onMounted, onScopeDispose, ref, shallowRef, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { sessionTimeline } from '@astral/sdk'
import { ArrowDown, ArrowLeft } from '@astral/icons'
import { Button, useDelayedPending } from '@astral/ui'
import { useAstralConnection } from '../../connection'
import { useAppStore } from '../../stores/app'
import type { WorkOrigin } from '../../lib/work-graph'
import { workEntry } from '../../lib/work-refs'
import { errorText, request } from '../../lib/api'
import { addEntry, emptyState, messageText, visibleEntry, type SessionState } from '../../lib/session-state'
import Transcript from '../Transcript.vue'

// Only used when the original is outside the loaded conversation. Keep its
// page local: no new subscription, change to the live cursor or draft switch.
const props = defineProps<{ origin: WorkOrigin; inSubagent?: boolean }>()
defineEmits<{ close: [] }>()
const { t } = useI18n()
const { sdk } = useAstralConnection()
const app = useAppStore()
const path = { id: props.origin.session_id }
const title = computed(() => app.sessions.find(s => s.id === path.id)?.title || app.sessionViews[path.id]?.title || t('conversation'))
const state = shallowRef<SessionState>()
const transcript = useTemplateRef('transcript')
const loading = ref(false)
const pending = useDelayedPending(loading)
const error = ref('')
const message = ref('')
const controller = new AbortController()
const { signal } = controller
async function load() {
  error.value = ''
  loading.value = true
  try {
    const { entry_id, execution_id, input_id } = props.origin
    if (!entry_id && !execution_id && !input_id) throw new Error(t('work.unavailable'))
    const query = { trace: true, limit: 60, around_entry: execution_id ? undefined : entry_id, around_reference: execution_id || (!entry_id ? input_id : undefined) }
    const page = await request(sessionTimeline({ ...sdk, path, query, signal }))
    if (signal.aborted) return
    const window = emptyState()
    for (const entry of page.entries) addEntry(window, entry, true)
    const target = workEntry(window.entries, props.origin)
    if (!target) throw new Error(t('work.unavailable'))
    // Internal reports may have no corresponding chat bubble.
    if (!target.tool && !visibleEntry(target)) {
      message.value = messageText(target)
      if (!message.value) throw new Error(t('work.unavailable'))
      return
    }
    state.value = window
    await nextTick()
    if (!await transcript.value?.reveal(props.origin) && !signal.aborted) {
      state.value = undefined
      error.value = t('work.unavailable')
    }
  } catch (e) { if (!signal.aborted) error.value = errorText(e) }
  finally { loading.value = false }
}
onMounted(() => void load())
onScopeDispose(() => controller.abort())
</script>
<template>
  <Button
    v-if="inSubagent"
    class="scroll-bottom"
    size="icon"
    :aria-label="t('bottom')"
    :title="t('bottom')"
    @click="$emit('close')"
  >
    <ArrowDown />
  </Button>
  <header
    v-else
    class="work-reading"
  >
    <Button
      size="small"
      variant="ghost"
      @click="$emit('close')"
    >
      <ArrowLeft />{{ t('work.backToChat') }}
    </Button>
    <span class="muted">{{ t('work.sourceChat', { name: title }) }}</span>
  </header>
  <div
    v-if="error"
    role="alert"
    class="chat-error row"
  >
    <p class="text-danger">
      {{ error }}
    </p>
    <Button
      size="small"
      @click="load"
    >
      {{ t('retry') }}
    </Button>
  </div>
  <span
    v-else-if="pending && !state"
    class="spinner"
  />
  <div
    v-else-if="message"
    class="transcript-scroll"
  >
    <div class="transcript">
      <p class="work-source-text work-highlight">
        {{ message }}
      </p>
    </div>
  </div>
  <Transcript
    v-else-if="state"
    ref="transcript"
    :state="state"
    :session-i-d="origin.session_id"
    :load-older="async () => false"
    readonly
    history-window
  />
</template>
<style scoped>
.work-reading { display: flex; align-items: center; gap: 12px; padding: 8px 16px 8px 52px; font-size: 13px; border-bottom: 1px solid var(--panel-line); }
.work-reading > .muted { overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.work-source-text { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
