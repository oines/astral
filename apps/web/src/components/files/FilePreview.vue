<script setup lang="ts">
import { useAstralConnection } from '../../connection'
import { computed, inject, nextTick, onActivated, onBeforeUnmount, onDeactivated, onErrorCaptured, onMounted, ref, shallowRef, watch, type Component } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, useDelayedPending } from '@astral/ui'
import { Check, Copy, Download, ExternalLink, MessageCircle, RefreshCw } from '@astral/icons'
import { previewFileURL, type PreviewFile } from '../../lib/computer-file'
import { quoteTarget } from '../../lib/file-quote'
import { errorText } from '../../lib/api'
import { useFilePreview } from '../../composables/useFilePreview'
import { useFileReveal } from '../../composables/useFileReveal'
import { useClipboard } from '../../composables/useClipboard'
import { selectFilePreview } from './preview-registry'
import { createPreviewScrollState } from './preview-scroll'
import DownloadFilePreview from './renderers/DownloadFilePreview.vue'
const connectionConfig = useAstralConnection()

const props = withDefaults(defineProps<{ file: PreviewFile; sessionID: string; computerName?: string }>(), { computerName: '' })
const { t } = useI18n()
const target = inject(quoteTarget, undefined)
function quote() {
  const focus = target?.quoteFile(props.sessionID, props.file)
  if (focus) void nextTick(focus)
}
const scrollHost = ref<HTMLElement>()
const scroll = createPreviewScrollState(() => scrollHost.value)
onMounted(scroll.activate)
onActivated(scroll.activate)
onDeactivated(scroll.deactivate)
onBeforeUnmount(scroll.deactivate)
watch([() => props.sessionID, () => props.file.computer_id, () => props.file.path], scroll.reset, { flush: 'sync' })
const { preview, busy, error, reload } = useFilePreview(() => props.file, () => props.sessionID)
const { copy, copied } = useClipboard()
const copying = ref(false)
const copyConfirmed = ref(false)
const copyError = ref('')
let copyGeneration = 0
const copyLabel = computed(() => preview.value?.partial ? 'filesCopyPreview' : 'filesCopyContent')
function resetCopy() {
  copyGeneration++
  copied.value = false
  copying.value = false
  copyConfirmed.value = false
  copyError.value = ''
}
// The shared clipboard's timer expires this feedback. A late copy from an old
// file may update its ref, but can never confirm the current file's action.
watch(copied, value => { if (!value) copyConfirmed.value = false }, { flush: 'sync' })
watch([() => props.sessionID, () => props.file.id, () => props.file.revision, () => props.file.version, () => props.file.path], resetCopy, { flush: 'sync' })
onDeactivated(resetCopy)
onBeforeUnmount(resetCopy)
async function copyContent() {
  const content = preview.value?.content
  if (content === undefined || busy.value || copying.value) return
  const generation = ++copyGeneration
  copying.value = true
  copyError.value = ''
  try {
    const success = await copy(content)
    if (generation === copyGeneration) copyConfirmed.value = success
  } catch (cause) { if (generation === copyGeneration) copyError.value = errorText(cause) }
  finally { if (generation === copyGeneration) copying.value = false }
}
const rendererError = ref('')
const rendererGeneration = ref(0)
watch([busy, preview], ([loading, resource]) => {
  if (loading || !resource) scroll.suspend()
  else void scroll.resume()
}, { immediate: true, flush: 'sync' })
watch([() => props.sessionID, () => props.file.id], () => { rendererError.value = ''; rendererGeneration.value++ }, { flush: 'sync' })
onErrorCaptured(cause => {
  rendererError.value = errorText(cause)
  scroll.suspend()
  return false
})
async function refresh() {
  if (busy.value) return
  resetCopy()
  scroll.record()
  const identity = `${props.sessionID}\u0000${props.file.id}`
  const retryingRenderer = Boolean(rendererError.value)
  const loaded = await reload()
  if (!loaded || identity !== `${props.sessionID}\u0000${props.file.id}`) return
  rendererError.value = ''
  if (retryingRenderer || renderer.value?.refreshRemount) rendererGeneration.value++
}
const waiting = useDelayedPending(() => busy.value ? `${props.sessionID}:${props.file.id}` : false)
const renderer = computed(() => preview.value && selectFilePreview(preview.value))
const rendererComponent = shallowRef<Component>()
watch([renderer, rendererGeneration], ([next]) => {
  if (!next) { rendererComponent.value = undefined; return }
  try { rendererComponent.value = next.createComponent?.() || next.component }
  catch (cause) { rendererError.value = errorText(cause) }
}, { immediate: true })
const format = computed(() => {
  if (!preview.value || !renderer.value) return ''
  return renderer.value.format?.(preview.value) || t(renderer.value.labelKey)
})
const native = useFileReveal(() => ({ computerID: props.file.computer_id, sessionID: props.sessionID, ...(props.file.id ? { fileID: props.file.id } : { path: props.file.path, directory: false }) }))
</script>
<template>
  <section
    class="file-preview"
    :aria-busy="busy || undefined"
  >
    <div class="file-preview-toolbar">
      <div class="file-preview-source small muted">
        <span :title="computerName || file.computer_id">{{ computerName || file.computer_id }}</span>
        <span
          v-if="format"
          class="file-preview-format"
        >{{ format }}</span>
      </div>
      <div class="row">
        <Button
          v-if="target?.canQuote(sessionID)"
          variant="ghost"
          size="icon"
          class="file-preview-quote"
          :aria-label="t('workspaceQuoteFile')"
          :title="t('workspaceQuoteFile')"
          @click="quote"
        >
          <MessageCircle />
          <span>{{ t('workspaceQuoteFile') }}</span>
        </Button>
        <Button
          variant="ghost"
          size="icon"
          :busy="busy"
          :aria-label="t('filesRefreshPreview')"
          :title="t('filesRefreshPreview')"
          @click="refresh"
        >
          <RefreshCw />
        </Button>
        <Button
          v-if="preview?.content !== undefined"
          variant="ghost"
          size="icon"
          :busy="copying"
          :disabled="busy"
          :aria-label="t(copyLabel)"
          :title="t(copyLabel)"
          @click="copyContent"
        >
          <Check v-if="copied && copyConfirmed" /><Copy v-else />
        </Button>
        <Button
          v-if="native.available.value"
          variant="ghost"
          size="icon"
          :busy="native.busy.value"
          :aria-label="t(native.labelKey.value)"
          :title="t(native.labelKey.value)"
          @click="native.reveal"
        >
          <ExternalLink />
        </Button>
        <a
          :href="connectionConfig.resource(previewFileURL(file, sessionID, true))"
          class="button button-ghost button-icon"
          :aria-label="t('download')"
          :title="t('download')"
        ><Download /></a>
      </div>
    </div>
    <div
      ref="scrollHost"
      class="file-preview-content"
      @scroll.passive="scroll.record"
    >
      <p
        class="file-preview-path small muted mono"
        tabindex="0"
      >
        {{ file.path }}
      </p>
      <div
        v-if="error || rendererError || copyError || native.error.value"
        class="file-preview-error"
        role="alert"
      >
        <p class="error-box">
          {{ error || (rendererError ? t('filesPreviewFailed') : copyError || native.error.value) }}
        </p>
        <Button
          v-if="error || rendererError"
          :busy="busy"
          size="small"
          @click="refresh"
        >
          {{ t('retry') }}
        </Button>
      </div>
      <div
        v-if="waiting"
        class="file-preview-loading"
        role="status"
        :aria-label="t('loading')"
      >
        <span
          class="spinner"
          aria-hidden="true"
        />
      </div>
      <p
        v-if="preview?.partial && preview.content !== undefined"
        class="notice"
      >
        {{ t('previewPartial') }}
      </p>
      <DownloadFilePreview
        v-if="rendererError"
        :message="t('filesPreviewDownload')"
      />
      <component
        :is="rendererComponent"
        v-else-if="preview && renderer"
        :key="`${file.id}:${rendererGeneration}`"
        :preview="preview"
        :session-i-d="sessionID"
      />
    </div>
  </section>
</template>
<style scoped>
.file-preview { display: flex; flex-direction: column; min-width: 0; min-height: 0; height: 100%; container: file-preview / inline-size; }
.file-preview-toolbar { flex: none; display: flex; align-items: center; gap: 8px; padding: 8px 10px 8px 20px; box-shadow: inset 0 -1px var(--line); }
.file-preview-toolbar .row { flex: none; gap: 2px; margin-left: auto; }
.file-preview-source { min-width: 0; display: flex; align-items: center; line-height: 18px; }
.file-preview-source > span { white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
.file-preview-format, .file-preview-quote span { display: none; }
@container file-preview (min-width: 500px) {
  .file-preview-format { display: block; flex: none; }
  .file-preview-format::before { content: ' · '; white-space: pre; }
  .file-preview-quote { width: auto; padding-inline: 10px; }
  .file-preview-quote :deep(svg) { display: none; }
  .file-preview-quote span { display: inline; }
}
.file-preview-content { display: flex; flex-direction: column; flex: 1; min-height: 0; gap: 14px; padding: 12px 20px 24px; overflow: auto; }
.file-preview-path { min-width: 0; flex-shrink: 0; white-space: nowrap; overflow-x: auto; overflow-y: hidden; margin: 0; }
.file-preview-error { display: flex; align-items: flex-start; gap: 12px; }
.file-preview-error p { flex: 1; min-width: 0; }
.file-preview-loading { display: grid; place-items: center; min-height: 80px; }
.file-preview :deep(video), .file-preview :deep(audio) { width: 100%; }
.file-preview :deep(.code-viewer) { flex: 1; min-height: 240px; }
</style>
