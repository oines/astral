<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { useTimeoutFn } from '@vueuse/core'
import { useI18n } from 'vue-i18n'
import { Button, ConfirmPopover, useDelayedPending } from '@astral/ui'
import { randomID } from '../../lib/browser'
import { errorText } from '../../lib/api'
import { useWorkAPI, type WorkEdit, type WorkPage } from '../../lib/work-graph'

const props = defineProps<{ bot: string; botName: string; revision: number; total: number }>()
const emit = defineEmits<{ change: [affectedIds: string[], op: string] }>()
const { t } = useI18n()
const { read, write } = useWorkAPI(props.bot)
const action = shallowRef<WorkEdit>()
const op = computed(() => action.value?.op || '')
const confirm = computed(() => op.value === 'empty_trash' ? 'emptyTrash' : ['clear', 'purge'].includes(op.value) ? op.value : '')
const count = ref(0)
const anchor = shallowRef<HTMLElement>()
const error = ref('')
const busy = ref(false)
const pending = useDelayedPending(busy)
const undoIds = shallowRef<string[]>([])
const toast = ref(false)
const expire = useTimeoutFn(() => { toast.value = false }, 5000, { immediate: false })
const controller = new AbortController()
onScopeDispose(() => controller.abort())
function close() {
  if (busy.value) return
  error.value = ''
  action.value = undefined
  anchor.value = undefined
}
async function execute() {
  const { signal } = controller
  const current = action.value
  if (busy.value || !current) return
  busy.value = true
  error.value = ''
  try {
    if (current.op === 'export') await download(signal)
    else {
      const page = await write(current)
      if (signal.aborted) return
      const affected = page.affected_ids ?? []
      if (current.op === 'delete' || current.op === 'clear') {
        // Only offer to restore work that this deletion actually moved.
        const requested = new Set(current.ids)
        undoIds.value = current.op === 'clear' ? affected : affected.filter(id => requested.has(id))
        toast.value = !!undoIds.value.length
        if (toast.value) expire.start()
      }
      emit('change', affected, current.op)
    }
  } catch (e) {
    if (!signal.aborted) error.value = errorText(e)
    return
  } finally { busy.value = false }
  close()
}
async function download(signal: AbortSignal) {
  let cursor: string | undefined
  let snapshot: number | undefined
  // Build the download from page-sized blobs, releasing decoded objects
  // between reads. No full graph array is retained in the view.
  const chunks: BlobPart[] = ['{"agent_id":', JSON.stringify(props.bot), ',"pages":[']
  do {
    const page: WorkPage = await read({ filter: 'all', cursor, limit: 150 }, signal)
    if (snapshot !== undefined && page.revision !== snapshot) throw new Error(t('work.exportChanged'))
    snapshot = page.revision
    if (cursor) chunks.push(',')
    chunks.push(new Blob([JSON.stringify({ nodes: page.nodes, sources: page.sources })]))
    cursor = page.next_cursor
  } while (cursor)
  chunks.push('],"revision":' + snapshot + '}')
  const url = URL.createObjectURL(new Blob(chunks, { type: 'application/json' }))
  const link = document.createElement('a')
  link.href = url
  link.download = props.botName + '-work-graph.json'
  link.click()
  setTimeout(() => URL.revokeObjectURL(url), 1000)
}
function start(op: string, ids: string[], origin?: HTMLElement) {
  if (busy.value || action.value) return
  expire.stop()
  toast.value = false
  if (op !== 'export') undoIds.value = []
  count.value = op === 'empty_trash' || op === 'clear' ? props.total : ids.length
  anchor.value = origin
  const scope = op === 'clear' || op === 'empty_trash' ? { if_revision: props.revision } : { ids }
  action.value = { op, key: randomID(), ids_only: true, ...scope }
  if (!confirm.value) void execute()
}
function undo() {
  if (!undoIds.value.length || action.value) return false
  start('restore', undoIds.value)
  return true
}
defineExpose({ start, busy, undo })
</script>
<template>
  <div
    v-if="toast"
    class="work-feedback popover row"
    role="status"
    @pointerenter="expire.stop()"
    @pointerleave="expire.start()"
    @focusin="expire.stop()"
    @focusout="expire.start()"
  >
    <span>{{ t('work.deleted', undoIds.length) }}</span>
    <Button
      size="small"
      @click="undo"
    >
      {{ t('work.undo') }}
    </Button>
  </div>
  <div
    v-else-if="!confirm && (error || pending)"
    class="work-feedback popover row"
  >
    <span
      v-if="pending"
      class="spinner"
    />
    <template v-if="error">
      <p
        class="text-danger"
        role="alert"
      >
        {{ error }}
      </p>
      <Button
        size="small"
        variant="ghost"
        @click="close"
      >
        {{ t('cancel') }}
      </Button>
      <Button
        size="small"
        @click="execute"
      >
        {{ t('retry') }}
      </Button>
    </template>
  </div>
  <ConfirmPopover
    :open="!!confirm"
    :anchor="anchor"
    :busy="busy"
    :error="error"
    :cancel-label="t('cancel')"
    :title="confirm ? t('work.' + confirm + 'Confirm', { count: count, bot: botName }) : ''"
    :description="confirm ? t('work.' + confirm + 'Description', { count }) : undefined"
    :confirm-label="confirm ? t(op === 'empty_trash' ? 'work.emptyTrashAction' : 'work.' + op) : ''"
    @update:open="!$event && close()"
    @confirm="execute"
  />
</template>
<style scoped>
.work-feedback { position: absolute; z-index: 2; bottom: 16px; left: 50%; transform: translateX(-50%); max-width: calc(100% - 24px); padding-left: 12px; font-size: 13px; }

.work-feedback p { overflow-wrap: anywhere; }
</style>
