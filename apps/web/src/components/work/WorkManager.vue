<script setup lang="ts">
import { computed, onScopeDispose, ref, shallowRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, ConfirmPopover, useDelayedPending } from '@astral/ui'
import { randomID } from '../../lib/browser'
import { errorText } from '../../lib/api'
import { useWorkAPI, type WorkEdit, type WorkPage } from '../../lib/work-graph'

const props = defineProps<{ bot: string; botName: string; revision: number }>()
const emit = defineEmits<{ change: [] }>()
const { t } = useI18n()
const { read, write } = useWorkAPI(props.bot)
const action = shallowRef<WorkEdit>()
const op = computed(() => action.value?.op || '')
const confirm = computed(() => ['clear', 'purge', 'delete'].includes(op.value))
const anchor = shallowRef<HTMLElement>()
const error = ref('')
const busy = ref(false)
const pending = useDelayedPending(busy)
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
  if (busy.value || !action.value) return
  busy.value = true
  error.value = ''
  try {
    if (op.value === 'export') await download(signal)
    else {
      await write(action.value)
      if (!signal.aborted) emit('change')
    }
  } catch (e) { if (!signal.aborted) error.value = errorText(e) }
  finally { busy.value = false }
  if (!error.value) close()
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
function start(op: string, ids: string[], origin: HTMLElement) {
  if (busy.value) return
  close()
  anchor.value = origin
  action.value = { op, key: randomID(), ...(op === 'clear' ? { if_revision: props.revision } : { ids }) }
  if (!confirm.value) void execute()
}
defineExpose({ start })
</script>
<template>
  <div
    v-if="!confirm && (error || pending)"
    class="work-feedback"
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
    :open="confirm"
    :anchor="anchor"
    :busy="busy"
    :error="error"
    :cancel-label="t('cancel')"
    :title="confirm ? t('work.' + op + 'Confirm', { count: action?.ids?.length, bot: botName }) : ''"
    :description="confirm ? t('work.' + op + 'Description') : undefined"
    :confirm-label="confirm ? t(op === 'delete' ? 'work.moveToTrash' : 'work.' + op) : ''"
    @update:open="!$event && close()"
    @confirm="execute"
  />
</template>
<style scoped>
.work-feedback { display: flex; gap: 8px; align-items: center; padding: 8px 12px; }
</style>
