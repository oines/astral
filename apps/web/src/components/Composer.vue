<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { useAstralNavigation } from '../navigation'
import { computed, nextTick, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { createSession, continueSession, decideApproval, disconnectTemporaryComputer, inputReceipt, movePending, referenceAttachment, removePending, updatePending, selectComputer, selectModel, stopSession, submitInput, uploadAttachment } from '@astral/sdk'
import { ArrowUp, ArrowDown, Square, Plus, X, CircleAlert, Monitor, File, ChevronDown, Check, Bot, ListEnd, CornerDownRight, Trash2, Ellipsis, Pencil, Settings2, Terminal } from '@astral/icons'
import { Button, Popover, useDelayedPending } from '@astral/ui'
import type { Computer, SessionView } from '../lib/types'
import { clone, errorText, fileURL, request } from '../lib/api'
import { ownsWorkDraft, workReferences, removeWorkRef, type WorkRef, type WorkScope } from '../lib/work-refs'
import { prepareInputAttempt, sameInputContent } from '../lib/input-attempt'
import { useAppStore } from '../stores/app'
import ModelSelection from './ModelSelection.vue'
import ComposerContext from './ComposerContext.vue'
import ComposerWorkRefs from './ComposerWorkRefs.vue'
import TemporaryComputerDialog from './TemporaryComputerDialog.vue'
import type { ModelSelection as Selection } from '../lib/model-reasoning'
import { modelUnavailableLabel } from '../lib/model-availability'
import { useImagePreviewStore } from '../stores/image-preview'
import { useSurfaceStore } from '../stores/surface'
import { filePathName } from '../composables/useFileService'
import type { FileRef } from '../lib/types'
import type { PreviewFile } from '../lib/computer-file'
import { revealOverflowLabel } from '../lib/overflow-label'
import { formatDateTime } from '../lib/timezone'
const connectionConfig = useAstralConnection()
const { sdk } = connectionConfig
const nav = useAstralNavigation()
const props = defineProps<{ view: SessionView; live: boolean; allowModelReselect?: boolean }>()
const showConnection = useDelayedPending(() => !props.live)
const emit = defineEmits<{ compact: []; started: [id: string] }>()
const { features, settings } = useAstralHost()
const app = useAppStore()
const images = useImagePreviewStore()
const surface = useSurfaceStore()
const { t, locale } = useI18n()
const homeKey = () => `new:${props.view.agent_id}${props.view.group_id ? ':' + props.view.group_id : ''}`
const draftKey = props.view.id || homeKey()
if (!app.drafts[draftKey]) app.drafts[draftKey] = { text: '', files: [] }
const draft = app.drafts[draftKey]!
const workEnabled = computed(() => app.workGraphEnabled && props.view.agent_id === app.activeAgentID)
const workRefs = computed(() => workEnabled.value ? draft.quoted || [] : [])
// Keep a large selection out of the typing path. Preserve its order on send.
const workIDs = computed(() => workRefs.value.map(item => item.id))
const text = computed({ get: () => draft.text, set: value => { draft.text = value } })
const files = computed({ get: () => draft.files, set: value => { draft.files = value } })
const attempt = computed({ get: () => draft.attempt, set: value => { draft.attempt = value } })
const homeSelection = computed({ get: () => draft.selection || {}, set: value => { draft.selection = value } })
const view = computed(() => props.view.id ? props.view : { ...(draft.session || props.view), ...homeSelection.value })
const busy = ref(false)
const uploading = ref(false)
const addingFiles = useDelayedPending(uploading)
const error = ref('')
const pick = ref<HTMLInputElement>()
const textarea = ref<HTMLTextAreaElement>()
const mode = ref(app.data?.preferences.running_input || 'follow_up')
type Pending = SessionView['pending'][number]
function fileName(file: FileRef) { return file.display_name.trim() || filePathName(file.path).trim() || t('workspaceFile') }
function inlineImage(file: FileRef) {
  // Large originals have no upload size limit. Wait for an explicit preview
  // before fetching an image beyond the visual input budget.
  return features.attachments && features.inlineFileImages && file.media_type.startsWith('image/') &&
    (!file.source_boot_id || file.size <= 20 * 1024 * 1024)
}
const pendingRows = computed(() => view.value.pending?.map(pending => {
  const { display_text, files } = pending.metadata
  const label = display_text.trim() || files?.map(fileName).join(locale.value === 'zh' ? '、' : ', ')
  return { pending, label }
}))
const editing = ref<{ id: string; text: string; files: NonNullable<Pending['metadata']['files']> }>()
const composerText = computed({ get: () => editing.value?.text ?? text.value, set: value => { if (editing.value) editing.value.text = value; else text.value = value } })
const attachments = computed(() => editing.value?.files ?? files.value.map(item => item.file))
const queueBusy = ref(false)
const dragging = ref('')
const dropBefore = ref<string | undefined>()
const fileDrag = ref(false)
const showContext = ref(false)
const contextTrigger = ref<HTMLButtonElement>()
const contextInMenu = ref(false)
function openActions(open: boolean) {
  showContext.value = false
  // The menu is portaled outside the chat container. Follow the visibility
  // selected by its container query without maintaining a second breakpoint.
  if (open) contextInMenu.value = !contextTrigger.value?.getClientRects().length
}
const sendLabel = computed(() => editing.value ? t('save') : !text.value.trim() && !files.value.length && canContinue.value ? t('continue') : retrying.value ? t('retry') : running.value ? t(mode.value === 'follow_up' ? 'queueMessage' : 'steerNow') : t('send'))
const inputContent = computed(() => ({
  text: text.value, files: files.value.map(file => file.uri), mode: mode.value,
  ...(workIDs.value.length ? { work_refs: workIDs.value } : {}),
}))
const retrying = computed(() => !busy.value && attempt.value && sameInputContent(attempt.value, inputContent.value))
watch(inputContent, () => { if (!busy.value) error.value = '' })
watch(() => app.data?.preferences.running_input, value => { if (value) mode.value = value })
const running = computed(() => ['running', 'stopping', 'compacting'].includes(view.value.status))
const selectedProfile = computed(() => app.models.find(model => model.id === view.value.profile_id))
const modelAvailable = computed(() => !!selectedProfile.value?.available && (!props.view.id || view.value.model_available))
const unavailableReason = computed(() => selectedProfile.value?.unavailable_reason || view.value.model_unavailable_reason || 'model_missing')
const canContinue = computed(() => view.value.can_continue && !workRefs.value.length)
const continuing = computed(() => !editing.value && !composerText.value.trim() && !attachments.value.length && canContinue.value)
const agent = computed(() => app.agents.find(a => a.id === view.value.agent_id))
const isRootSession = computed(() => !view.value.subagent_parent_id)
const rootSessionID = computed(() => view.value.subagent_parent_id || view.value.id)
const computers = computed(() => app.computers.filter(c => {
  if (c.revoked) return false
  if (c.temporary) {
    return Boolean(rootSessionID.value) && c.owner_session_id === rootSessionID.value && c.owner_agent_id === view.value.agent_id
  }
  return Boolean(agent.value?.allowed_computers.includes(c.id))
}))
const contextUsage = computed(() => view.value.context_usage)
const ratio = computed(() => contextUsage.value?.context_window ? Math.min(100, Math.round(contextUsage.value.input_tokens / contextUsage.value.context_window * 100)) : undefined)
const computer = computed(() => computers.value.find(c => c.id === view.value.computer_id))
const modelBusy = computed(() => app.selectingModelIDs.has(view.value.id))
const temporaryDialogOpen = ref(false)
const disconnectingID = ref('')

function canQuote(sessionID: string) {
  return (features.attachments || features.files) && !!sessionID && sessionID === draftKey && props.view.id === sessionID && isRootSession.value &&
    !view.value.archived && !busy.value && !uploading.value && !queueBusy.value && !editing.value
}
function quoteFile(sessionID: string, file: PreviewFile) {
  if (!canQuote(sessionID)) return
  if (file.id ? !features.attachments || file.agent_id !== view.value.agent_id : !features.files) return
  if (file.id && (file.version || !file.media_type.startsWith('image/'))) {
    const uri = `astral-file://${file.computer_id}/${file.id}`
    if (!files.value.some(item => item.uri === uri)) files.value.push({ file, uri })
  } else {
    // Live Computer paths are editable references, not frozen uploads.
    const name = app.computers.find(c => c.id === file.computer_id)?.name
    const computer = name && name !== file.computer_id ? `${name} (${file.computer_id})` : file.computer_id
    const path = /[\r\n]/.test(file.path) ? JSON.stringify(file.path) : file.path
    const line = t('workspacePathReference', { computer, path })
    if (!text.value.split('\n').includes(line)) {
      const separator = text.value && !text.value.endsWith('\n') ? '\n' : ''
      text.value += separator + line + '\n'
    }
  }
  return () => {
    const input = textarea.value
    if (!input || !canQuote(sessionID)) return
    input.focus({ preventScroll: true })
    input.setSelectionRange(input.value.length, input.value.length)
  }
}
const canReferenceWork = computed(() => workEnabled.value && !view.value.archived && isRootSession.value && !busy.value && !editing.value)
function quoteWork(scope: WorkScope, refs: WorkRef[]) {
  if (!canReferenceWork.value || !ownsWorkDraft(scope, props.view)) return false
  draft.quoted = workReferences(draft, refs)
  void nextTick(() => textarea.value?.focus({ preventScroll: true }))
  return true
}
defineExpose({ canQuote, quoteFile, canReferenceWork, quoteWork })

function temporaryComputerDetail(c: Computer) {
  const parts: string[] = []
  if (c.initial_cwd) parts.push(c.initial_cwd)
  if (c.expires_at) {
    parts.push(t('temporaryComputer.expiresAt', {
      time: formatDateTime(c.expires_at, locale.value, app.displayTimezone, { timeStyle: 'short' }),
    }))
  }
  return parts.join(locale.value === 'zh' ? '，' : ', ')
}

async function ensureSessionForTemporary(): Promise<string> {
  await ensureSession()
  return view.value.id
}

async function disconnectTemporary(id: string) {
  if (view.value.archived || disconnectingID.value) return
  disconnectingID.value = id
  try {
    await action(async () => {
      await request(disconnectTemporaryComputer({ ...sdk, path: { id } }))
      if (homeSelection.value.computer_id === id) {
        delete draft.selection?.computer_id
      }
      if (draft.session?.computer_id === id) {
        draft.session.computer_id = ''
      }
      await app.refresh()
    })
  } finally {
    disconnectingID.value = ''
  }
}
function previewAttachment(file: FileRef) {
  if (file.media_type.startsWith('image/')) {
    const imageFiles = attachments.value.filter(item => item.id === file.id || inlineImage(item))
    images.show(imageFiles.map(item => ({ src: connectionConfig.resource(fileURL(item.id, view.value.id)), downloadUrl: connectionConfig.resource(fileURL(item.id, view.value.id, true)), name: item.display_name })), imageFiles.findIndex(item => item.id === file.id))
  } else surface.open({ kind: 'file', id: file.id, sessionID: view.value.id, ref: file })
}
async function action(fn: () => Promise<unknown>) {
  if (view.value.archived) return
  error.value = ''
  try { await fn() } catch (e) { error.value = errorText(e) }
}
async function ensureSession() {
  if (props.view.id) return
  const desired = { ...view.value }
  const explicitModel = homeSelection.value.profile_id ? clone({ profile_id: homeSelection.value.profile_id, reasoning: homeSelection.value.reasoning }) : undefined
  if (!draft.session) {
    const created = await request(createSession({ ...sdk, body: { agent_id: desired.agent_id, title: '', ...(desired.group_id && { group_id: desired.group_id }) } }))
    draft.session = created
  }
  const session = draft.session
  if (features.selectComputer && desired.computer_id && desired.computer_id !== session.computer_id) {
    await request(selectComputer({ ...sdk, path: { id: session.id }, body: { computer_id: desired.computer_id } }))
    session.computer_id = desired.computer_id
  }
  // A matching active fallback model does not confirm the user's preference.
  if (explicitModel) {
    await request(selectModel({ ...sdk, path: { id: session.id }, body: explicitModel }))
    session.profile_id = explicitModel.profile_id
    session.reasoning = explicitModel.reasoning
  }
  draft.selection = undefined
}
async function changeComputer(id: string) {
  if (view.value.archived || uploading.value || busy.value) return
  if (!props.view.id) { homeSelection.value = { ...homeSelection.value, computer_id: id }; return }
  await action(async () => { await request(selectComputer({ ...sdk, path: { id: view.value.id }, body: { computer_id: id } })); if (draft.session) draft.session.computer_id = id })
}
function originalSourceChanged(file: FileRef) {
  const pc = computer.value
  return file.source_boot_id && (!pc?.online || file.computer_id !== pc.id || file.source_boot_id !== pc.boot_id)
}
async function send(overrideMode?: string) {
  if (view.value.archived) return
  if (editing.value) {
    const edit = editing.value
    await queueAction(async () => {
      await request(updatePending({ ...sdk, path: { id: view.value.id, input: edit.id }, body: { text: edit.text } }))
      editing.value = undefined
    })
    return
  }
  if (!props.live || busy.value || uploading.value) return
  if (!text.value.trim() && !files.value.length) {
    if (canContinue.value) {
      busy.value = true
      try { await action(() => request(continueSession({ ...sdk, path: { id: view.value.id } }))) }
      finally { busy.value = false }
    }
    return
  }
  if (!modelAvailable.value) return
  busy.value = true
  error.value = ''
  try {
    const quotes = workRefs.value
    await ensureSession()
    const sessionID = view.value.id
    const current = await prepareInputAttempt(attempt.value, { ...inputContent.value, mode: overrideMode || mode.value }, async id => {
      const result = await inputReceipt({ ...sdk, path: { id: sessionID, input: id }, throwOnError: false })
      if (result.response?.status !== 404 && result.error) throw result.error
      return result.data
    })
    if (quotes.length && quotes !== workRefs.value) return
    if (files.value.some(({ file }) => originalSourceChanged(file))) throw new Error(t('originalComputerChanged'))
    attempt.value = current
    try {
      await request(submitInput({ ...sdk, path: { id: sessionID }, body: current }))
    } catch (e) {
      // A transport failure can happen after durable acceptance. Reconcile by
      // the same input ID before showing a retry that reuses the exact payload.
      const receipt = await request(inputReceipt({ ...sdk, path: { id: sessionID, input: current.id } })).catch(() => undefined)
      if (receipt?.input_id !== current.id || receipt.session_id !== sessionID) throw e
    }
    text.value = ''
    files.value = []
    draft.quoted = undefined
    attempt.value = undefined
    if (!props.view.id) {
      const id = view.value.id
      draft.session = undefined
      emit('started', id)
    }
  } catch (e) { error.value = errorText(e) }
  finally { busy.value = false }
}
function attachmentTarget() {
  const pc = computer.value
  return { id: view.value.computer_id, bootID: pc?.boot_id || '', local: pc?.local && pc.kind === 'local' && !pc.container }
}
let pickerTarget: ReturnType<typeof attachmentTarget> | undefined
function chooseFiles() {
  pickerTarget = attachmentTarget()
  pick.value?.click()
}
async function upload(event: Event) {
  const input = event.target as HTMLInputElement
  const selected = Array.from(input.files ?? [])
  input.value = ''
  await uploadFiles(selected, pickerTarget)
}
async function uploadFiles(selected: globalThis.File[], target = attachmentTarget()) {
  if (view.value.archived) return
  if (!selected.length || uploading.value || busy.value || editing.value || !target.id) return
  const computerID = target.id
  const desktop = globalThis.window?.astralDesktop
  function checkTarget() {
    const current = attachmentTarget()
    if (view.value.archived || draftKey !== (props.view.id || homeKey()) || current.id !== computerID || current.local !== target.local ||
      (desktop && !computer.value) || (target.local && target.bootID !== current.bootID)) throw new Error(t('attachmentComputerChanged'))
  }
  uploading.value = true
  error.value = ''
  try {
    checkTarget()
    await ensureSession()
    const path = { id: view.value.id }
    for (const file of selected) {
      checkTarget()
      let original: string | undefined
      if (desktop && target.local) {
        // Only a pathless clipboard image falls through to upload. A stale
        // registration or a missing file must never turn into a copy.
        try { original = await desktop.files.originalPath(file, computerID, target.bootID) }
        catch { throw new Error(t('originalFileUnavailable')) }
        checkTarget()
      }
      const result = original
        ? await request(referenceAttachment({ ...sdk, path, body: { computer_id: computerID, boot_id: target.bootID, path: original } }))
        : await request(uploadAttachment({ ...sdk, path, query: { name: file.name, computer_id: computerID }, body: file }))
      checkTarget()
      if (original && (result.file.computer_id !== computerID || result.file.source_boot_id !== target.bootID)) throw new Error(t('attachmentComputerChanged'))
      if (original && result.file.size !== file.size) throw new Error(t('originalFileUnavailable'))
      files.value.push(result)
    }
  } catch (e) { error.value = `${t('attachmentError')}: ${errorText(e)}` }
  finally { uploading.value = false }
}
function paste(event: ClipboardEvent) {
  const selected = Array.from(event.clipboardData?.files ?? [])
  if (!features.attachments || !selected.length || editing.value) return
  event.preventDefault()
  void uploadFiles(selected)
}
function dragFiles(event: DragEvent) {
  if (!features.attachments || !event.dataTransfer?.types.includes('Files') || editing.value) return
  event.preventDefault()
  event.dataTransfer.dropEffect = 'copy'
  fileDrag.value = true
}
function dropFiles(event: DragEvent) {
  fileDrag.value = false
  if (!features.attachments || !event.dataTransfer?.files.length || editing.value) return
  event.preventDefault()
  void uploadFiles(Array.from(event.dataTransfer.files))
}
function keyboard(event: KeyboardEvent) {
  // Safari can end composition before the confirming Enter keydown while
  // retaining keyCode 229. Leave that key to the input method.
  if (event.isComposing || event.keyCode === 229) return
  if (event.key === 'Escape' && editing.value) { editing.value = undefined; return }
  if (event.key === 'Enter' && !event.shiftKey && !event.altKey) { event.preventDefault(); void send(event.metaKey || event.ctrlKey ? 'steer' : undefined) }
}
async function queueAction(fn: () => Promise<unknown>) {
  if (view.value.archived || queueBusy.value) return
  queueBusy.value = true
  try { await action(fn) } finally { queueBusy.value = false }
}
async function editPending(pending: Pending) {
  editing.value = { id: pending.id, text: pending.metadata.display_text, files: pending.metadata.files ?? [] }
  await nextTick()
  textarea.value?.focus()
}
async function deletePending(id: string) {
  await queueAction(async () => {
    await request(removePending({ ...sdk, path: { id: view.value.id, input: id } }))
    if (editing.value?.id === id) editing.value = undefined
  })
}
function moveInput(id: string, beforeID = '') {
  return queueAction(() => request(movePending({ ...sdk, path: { id: view.value.id, input: id }, body: { before_id: beforeID } })))
}
function dragStart(event: DragEvent, id: string) {
  dragging.value = id
  event.dataTransfer!.effectAllowed = 'move'
  event.dataTransfer!.setData('text/plain', id)
}
function dragOver(event: DragEvent, index: number) {
  if (!dragging.value) return
  event.preventDefault()
  event.dataTransfer!.dropEffect = 'move'
  const bounds = (event.currentTarget as HTMLElement).getBoundingClientRect()
  dropBefore.value = view.value.pending[index + (event.clientY > bounds.top + bounds.height / 2 ? 1 : 0)]?.id ?? ''
}
function dragEnd() { dragging.value = ''; dropBefore.value = undefined }
function dropInput(event: DragEvent) {
  if (!dragging.value || dropBefore.value === undefined) return
  event.preventDefault()
  void moveInput(dragging.value, dropBefore.value)
  dragEnd()
}
async function toggleQueue() {
  const next = mode.value === 'follow_up' ? 'steer' : 'follow_up'
  await action(async () => { await app.preferences({ running_input: next }); mode.value = next })
}
async function changeModel(selection: Selection) {
  if (view.value.archived || modelBusy.value) return
  if (!props.view.id) { homeSelection.value = { ...homeSelection.value, ...selection }; return }
  const targetID = view.value.id
  const selectingIDs = app.selectingModelIDs
  selectingIDs.add(targetID)
  error.value = ''
  try {
    await request(selectModel({ ...sdk, path: { id: targetID }, body: selection }))
    if (view.value.id === targetID && draft.session?.id === targetID) Object.assign(draft.session, selection)
    void app.refreshSessions?.().catch(() => undefined)
  } catch (e) {
    if (view.value.id === targetID) error.value = errorText(e)
  } finally {
    selectingIDs.delete(targetID)
  }
}
watch(() => props.view.agent_id, () => { homeSelection.value = {}; error.value = '' })
</script>
<template>
  <div
    v-if="!view.archived"
    class="composer-area"
  >
    <div
      v-if="view.approvals?.length"
      class="takeover stack"
    >
      <div
        v-for="approval in view.approvals"
        :key="approval.ID"
        class="stack"
      >
        <h3 class="row">
          <CircleAlert />{{ t('approval') }}
        </h3>
        <p>{{ approval.Request.prompt }}</p>
        <pre>{{ JSON.stringify(approval.Invocation.call, null, 2) }}</pre>
        <div class="row">
          <Button
            variant="primary"
            @click="action(() => request(decideApproval({ ...sdk, path: { id: view.id, approval: approval.ID }, body: { decision: { approved: true } } })))"
          >
            {{ t('allow') }}
          </Button>
          <Button @click="action(() => request(decideApproval({ ...sdk, path: { id: view.id, approval: approval.ID }, body: { decision: { approved: false } } })))">
            {{ t('deny') }}
          </Button>
        </div>
      </div>
    </div>
    <p
      v-if="!modelAvailable"
      class="muted small"
      role="status"
    >
      {{ modelUnavailableLabel(unavailableReason, t) }}{{ t('selectAvailableModelHint') }}
    </p>
    <p
      v-else-if="view.error"
      class="muted small"
      role="status"
    >
      {{ view.error }}
    </p>
    <div
      v-if="error"
      class="error-box"
    >
      {{ error }}
    </div>
    <div class="composer-stack">
      <div
        v-if="pendingRows?.length"
        class="pending-inputs"
        :class="{ 'drop-at-end': dragging && dropBefore === '' }"
        role="list"
        :aria-label="t('queuedMessages')"
        @drop="dropInput"
      >
        <div
          v-for="({ pending, label }, index) in pendingRows"
          :key="pending.id"
          class="pending-input"
          :class="{ dragging: dragging === pending.id, 'drop-before': dragging && dropBefore === pending.id, editing: editing?.id === pending.id }"
          role="listitem"
          :draggable="!queueBusy"
          @dragstart="dragStart($event, pending.id)"
          @dragover="dragOver($event, index)"
          @dragend="dragEnd"
        >
          <ListEnd
            class="queue-icon"
            :aria-label="t('dragToReorder')"
          />
          <span
            class="pending-text"
            :title="label"
          >{{ label }}</span>
          <button
            type="button"
            class="queue-steer"
            :disabled="queueBusy || pending.kind === 'steer'"
            :title="t('steer')"
            @click="queueAction(() => request(updatePending({ ...sdk, path: { id: view.id, input: pending.id }, body: { mode: 'steer' } })))"
          >
            <CornerDownRight /><span>{{ t(pending.kind === 'steer' ? 'applying' : 'steerNow') }}</span>
          </button>
          <button
            type="button"
            class="queue-action"
            :aria-label="t('delete')"
            :title="t('delete')"
            :disabled="queueBusy"
            @click="deletePending(pending.id)"
          >
            <Trash2 />
          </button>
          <Popover
            side="top"
            align="end"
            :label="t('common.more')"
          >
            <template #trigger>
              <button
                type="button"
                class="queue-action"
                :aria-label="t('common.more')"
                :disabled="queueBusy"
              >
                <Ellipsis />
              </button>
            </template>
            <template #default="{ close }">
              <button
                v-if="pending.metadata.source === 'web' || pending.metadata.source === 'acp'"
                type="button"
                class="menu-item"
                @click="editPending(pending); close()"
              >
                <Pencil />{{ t('editMessage') }}
              </button>
              <button
                type="button"
                class="menu-item"
                :disabled="index === 0"
                @click="moveInput(pending.id, view.pending[index - 1]?.id); close()"
              >
                <ArrowUp />{{ t('moveUp') }}
              </button>
              <button
                type="button"
                class="menu-item"
                :disabled="index === view.pending.length - 1"
                @click="moveInput(pending.id, view.pending[index + 2]?.id); close()"
              >
                <ArrowDown />{{ t('moveDown') }}
              </button>
              <button
                type="button"
                class="menu-item"
                @click="toggleQueue(); close()"
              >
                <ListEnd />{{ t(mode === 'follow_up' ? 'disableQueue' : 'enableQueue') }}
              </button>
            </template>
          </Popover>
        </div>
      </div>
      <div
        v-if="!editing && (workRefs.length || surface.graphFull)"
        class="work-compose-target muted"
      >
        {{ t('work.destination', { bot: agent?.name, session: view.title || t('newSession') }) }}
      </div>
      <form
        class="composer-form"
        :class="{ 'file-drag': fileDrag }"
        @submit.prevent="send()"
        @dragover="dragFiles"
        @dragleave.self="fileDrag = false"
        @drop="dropFiles"
      >
        <div class="composer">
          <div
            v-if="editing"
            class="composer-editing"
          >
            <Pencil />{{ t('editMessage') }}<button
              type="button"
              :aria-label="t('cancel')"
              @click="editing = undefined"
            >
              <X />
            </button>
          </div>
          <div
            v-if="attachments.length || addingFiles || !editing && workRefs.length"
            class="attachment-tray"
          >
            <ComposerWorkRefs
              v-if="!editing && workRefs.length"
              :items="workRefs"
              :busy="busy"
              @locate="surface.graph(view.agent_id, [$event])"
              @remove="removeWorkRef(draft, $event)"
              @clear="draft.quoted = undefined"
            />
            <span
              v-for="(file, i) in attachments"
              :key="file.id"
              class="attachment-chip"
              :class="{ 'attachment-image': inlineImage(file) }"
              :title="file.source_boot_id ? file.path : undefined"
            >
              <button
                v-if="inlineImage(file)"
                type="button"
                class="attachment-preview-image"
                :aria-label="t('previewImage', { name: fileName(file) })"
                @click="previewAttachment(file)"
              >
                <img
                  :src="connectionConfig.resource(fileURL(file.id, view.id))"
                  :alt="fileName(file)"
                >
              </button>
              <button
                v-else
                type="button"
                class="attachment-preview-file"
                :disabled="!features.attachments"
                @click="previewAttachment(file)"
              ><File /><span>{{ fileName(file) }}</span></button>
              <small
                v-if="file.source_boot_id"
                class="attachment-original"
              >{{ t('originalFile') }}</small>
              <button
                v-if="!busy && !editing"
                type="button"
                class="attachment-remove"
                :aria-label="t('delete')"
                @click="files.splice(i, 1)"
              ><X /></button>
            </span>
            <span
              v-if="addingFiles"
              class="attachment-chip muted"
            ><span class="spinner" />{{ t('upload') }}</span>
          </div>
          <div class="composer-input-row">
            <input
              v-if="features.attachments"
              ref="pick"
              type="file"
              hidden
              multiple
              @change="upload"
            >
            <Popover
              side="top"
              :label="showContext ? t('context') : t('common.more')"
              @update:open="openActions"
            >
              <template #trigger>
                <button
                  type="button"
                  class="composer-add"
                  :aria-label="t(features.attachments ? 'attach' : 'common.more')"
                  :title="t(features.attachments ? 'attach' : 'common.more')"
                >
                  <Plus />
                </button>
              </template>
              <template #default="{ close }">
                <ComposerContext
                  v-if="showContext"
                  autofocus
                  :usage="contextUsage"
                  :ratio="ratio"
                  :disabled="running || !modelAvailable"
                  @compact="emit('compact'); close()"
                />
                <template v-else>
                  <button
                    v-if="features.attachments"
                    type="button"
                    class="menu-item"
                    :disabled="!view.computer_id || uploading || busy || Boolean(editing)"
                    @click="chooseFiles(); close()"
                  >
                    <Plus />{{ t('attach') }}
                  </button>
                  <button
                    type="button"
                    class="menu-item"
                    @click="toggleQueue(); close()"
                  >
                    <ListEnd />{{ t(mode === 'follow_up' ? 'disableQueue' : 'enableQueue') }}
                  </button>
                  <button
                    v-if="view.id && contextInMenu"
                    type="button"
                    class="menu-item"
                    @click="showContext = true"
                  >
                    <span
                      class="context-ring"
                      :style="{ '--progress': `${ratio ?? 0}%` }"
                    ><span /></span>{{ t('context') }}
                  </button>
                </template>
              </template>
            </Popover>
            <textarea
              ref="textarea"
              v-model="composerText"
              :placeholder="t('message')"
              :aria-label="t('message')"
              :readonly="busy || queueBusy"
              rows="1"
              @keydown="keyboard"
              @paste="paste"
            />
            <span
              v-if="showConnection"
              class="composer-connection"
              role="status"
            ><span class="spinner" /><span>{{ t('reconnecting') }}</span></span>
            <div class="composer-submit-actions">
              <Button
                v-if="editing"
                class="composer-cancel"
                variant="ghost"
                size="small"
                @click="editing = undefined"
              >
                {{ t('cancel') }}
              </Button>
              <Button
                v-if="running && !composerText.trim() && !attachments.length && !editing"
                class="composer-stop"
                variant="primary"
                size="icon"
                :aria-label="t('stop')"
                :title="t('stop')"
                :disabled="view.status === 'stopping'"
                @click="action(() => request(stopSession({ ...sdk, path: { id: view.id } })))"
              >
                <Square />
              </Button>
              <Button
                v-else
                class="composer-send"
                type="submit"
                variant="primary"
                size="icon"
                :aria-label="showConnection ? t('reconnecting') : sendLabel"
                :title="showConnection ? t('reconnecting') : sendLabel"
                :busy="busy || queueBusy"
                :disabled="uploading || (!editing && !modelAvailable && !continuing) || (!composerText.trim() && !attachments.length && (Boolean(editing) || !canContinue)) || !live"
              >
                <span
                  v-if="showConnection"
                  class="composer-send-connecting"
                  aria-hidden="true"
                ><span class="spinner" /></span>
                <span class="composer-send-icon"><Check v-if="editing" /><ListEnd v-else-if="running && mode === 'follow_up'" /><ArrowUp v-else /></span>
              </Button>
            </div>
          </div>
        </div>
        <div class="composer-environment">
          <div class="composer-environment-left">
            <Popover
              v-if="features.selectComputer && (features.computers || computers.length)"
              side="top"
              :label="t('computer')"
            >
              <template #trigger>
                <button
                  type="button"
                  class="composer-picker computer-picker"
                  :aria-label="t('computer')"
                  @pointerenter="revealOverflowLabel($event, 'span')"
                  @focus="revealOverflowLabel($event, 'span')"
                >
                  <Monitor /><span>{{ computer?.name || t('missing') }}</span><span
                    v-if="computer?.temporary"
                    class="composer-temp-tag"
                  >{{ t('temporaryComputer.badge') }}</span><ChevronDown />
                </button>
              </template>
              <template #default="{ close }">
                <div class="popover-label">
                  {{ t('computer') }}
                </div>
                <div
                  v-for="c in computers"
                  :key="c.id"
                  class="computer-menu-row"
                >
                  <button
                    type="button"
                    class="menu-item computer-menu-choice"
                    :disabled="running || uploading || busy"
                    @click="changeComputer(c.id); close()"
                  >
                    <Monitor />
                    <span class="computer-menu-text">
                      <span class="computer-menu-name">
                        {{ c.name }}<span
                          v-if="c.temporary"
                          class="composer-temp-tag"
                        >{{ t('temporaryComputer.badge') }}</span><small
                          v-if="!c.online"
                          class="muted"
                        > · {{ t('offline') }}</small>
                      </span>
                      <small
                        v-if="c.temporary && temporaryComputerDetail(c)"
                        class="computer-menu-detail muted"
                      >{{ temporaryComputerDetail(c) }}</small>
                    </span>
                    <Check v-if="view.computer_id === c.id" />
                  </button>
                  <button
                    v-if="features.computers && c.temporary && !view.archived"
                    type="button"
                    class="computer-menu-disconnect"
                    :disabled="disconnectingID === c.id"
                    @click.stop="disconnectTemporary(c.id)"
                  >
                    {{ t('temporaryComputer.disconnect') }}
                  </button>
                </div>
                <hr
                  v-if="features.computers"
                  class="separator"
                >
                <button
                  v-if="features.computers && isRootSession && !view.archived"
                  type="button"
                  class="menu-item"
                  @click="temporaryDialogOpen = true; close()"
                >
                  <Terminal />{{ t('temporaryComputer.action') }}
                </button>
                <RouterLink
                  v-if="features.computers && settings.includes('agents')"
                  class="menu-item"
                  :to="{ path: nav.settings('agents'), query: { agent: view.agent_id, tab: 'computers' } }"
                  @click="close()"
                >
                  <Settings2 />{{ t('manageComputers') }}
                </RouterLink>
              </template>
            </Popover>
            <div class="composer-agent">
              <Bot /><span
                :title="view.id ? t('agentLocked') : agent?.name"
              >{{ agent?.name }}</span>
            </div>
          </div>
          <div class="composer-environment-right">
            <ModelSelection
              :model-value="view.profile_id || ''"
              :reasoning="view.reasoning"
              :unavailable-reason="view.model_unavailable_reason"
              :busy="modelBusy"
              :allow-reselect="allowModelReselect"
              composer
              @select="changeModel"
            />
            <Popover
              v-if="view.id"
              side="top"
              align="end"
              :label="t('context')"
            >
              <template #trigger>
                <button
                  ref="contextTrigger"
                  type="button"
                  class="context-button"
                  :title="`${t('context')}: ${ratio === undefined ? '—' : `${ratio}%`}`"
                  :aria-label="t('context')"
                >
                  <span
                    class="context-ring"
                    :style="{ '--progress': `${ratio ?? 0}%` }"
                  ><span /></span>
                </button>
              </template>
              <ComposerContext
                :usage="contextUsage"
                :ratio="ratio"
                :disabled="running || !modelAvailable"
                @compact="emit('compact')"
              />
            </Popover>
          </div>
        </div>
      </form>
    </div>
    <TemporaryComputerDialog
      v-if="temporaryDialogOpen && isRootSession && !view.archived"
      v-model:open="temporaryDialogOpen"
      :session-id="view.id"
      :ensure-session="ensureSessionForTemporary"
    />
  </div>
</template>
