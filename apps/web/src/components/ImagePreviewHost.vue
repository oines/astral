<script setup lang="ts">
import { computed, onBeforeUnmount, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, ImageViewer, type ImageViewerLabels } from '@astral/ui'
import { useImagePreviewStore } from '../stores/image-preview'
import { useFileService } from '../composables/useFileService'
import { errorText } from '../lib/api'
const { resolveFile } = useFileService()

const images = useImagePreviewStore()
const { t } = useI18n()
const source = computed(() => images.items[images.index]?.quote)
const resolving = ref(false)
const error = ref('')
let request: AbortController | undefined
let focusDraft: (() => void) | undefined
onBeforeUnmount(() => request?.abort())
watch(source, () => {
  request?.abort()
  request = undefined
  resolving.value = false
  error.value = ''
}, { flush: 'sync' })
async function quote() {
  const current = source.value
  if (!current || resolving.value || !current.target.canQuote(current.sessionID)) return
  error.value = ''
  const file = current.file
  if ('path' in file) {
    focusDraft = current.target.quoteFile(current.sessionID, file)
  } else {
    // A legacy Markdown image contains only its ID. Resolve the existing
    // metadata on demand, never fetch the image body to build a draft.
    const controller = new AbortController()
    request = controller
    resolving.value = true
    try {
      const ref = await resolveFile(file.id, current.sessionID, controller.signal)
      if (controller.signal.aborted) return
      focusDraft = current.target.quoteFile(current.sessionID, ref)
    } catch (cause) {
      if (!controller.signal.aborted) error.value = errorText(cause)
      return
    } finally {
      if (!controller.signal.aborted) resolving.value = false
    }
  }
  if (focusDraft) images.close()
}
function restoreFocus(event: Event) {
  if (!focusDraft) return
  event.preventDefault()
  focusDraft()
  focusDraft = undefined
}
const labels = computed<ImageViewerLabels>(() => ({
  title: t('imagePreviewTitle'), close: t('close'), previous: t('previousImage'), next: t('nextImage'),
  zoomIn: t('zoomInImage'), zoomOut: t('zoomOutImage'), fit: t('fitImage'),
  download: t('downloadImage'), downloadPreview: t('downloadImagePreview'), loading: t('loadingImage'),
  failed: t('imageLoadFailed'), originalUnavailable: t('originalImageUnavailable'), retry: t('retry'),
}))
</script>
<template>
  <ImageViewer
    :open="images.open"
    :items="images.items"
    :index="images.index"
    :labels="labels"
    @update:open="!$event && images.close()"
    @update:index="images.index = $event"
    @close-auto-focus="restoreFocus"
  >
    <template #actions="{ ready }">
      <Button
        v-if="source?.target.canQuote(source.sessionID)"
        data-image-viewer-controls
        class="image-quote"
        variant="ghost"
        :busy="resolving"
        :disabled="!ready"
        @click="quote"
      >
        {{ t('workspaceQuoteFile') }}
      </Button>
    </template>
    <template #feedback>
      <p
        v-if="error"
        class="error-box image-quote-error"
        data-image-viewer-controls
        role="alert"
      >
        {{ error }}
      </p>
    </template>
  </ImageViewer>
</template>
<style scoped>
.image-quote { background: var(--raised); min-height: 44px; }
.image-quote-error { margin: 8px auto 0; max-width: calc(100% - 32px); }
</style>
