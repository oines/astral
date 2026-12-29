<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { computed, inject } from 'vue'
import { useI18n } from 'vue-i18n'
import type { Entry } from '../lib/types'
import { object } from '../lib/api'
import { fileToolTarget, imageDimensions, toolResultImages } from '../lib/tool-presentation'
import { quoteTarget } from '../lib/file-quote'
import { useImagePreviewStore } from '../stores/image-preview'
const connectionConfig = useAstralConnection()
const { features } = useAstralHost()

const props = defineProps<{ entry: Entry; sessionID: string }>()
const { t } = useI18n()
const preview = useImagePreviewStore()
const target = inject(quoteTarget, undefined)
const images = computed(() => toolResultImages(props.entry, props.sessionID, connectionConfig.resource))
const name = computed(() => String(object(props.entry.tool?.invocation.call.arguments).path || t('imagePreviewTitle')))
function open(index: number) {
  const tool = props.entry.tool?.invocation.call.name
  const source = tool === 'read' || tool === 'read_file' ? fileToolTarget(props.entry) : undefined
  // The viewer keeps its frozen image. Only the draft gets the bound path.
  const quote = features.files && source && target?.canQuote(props.sessionID)
    ? { target, sessionID: props.sessionID, file: { computer_id: source.computerID, path: source.path } }
    : undefined
  preview.show(images.value.map(image => ({ src: image.src, downloadUrl: image.src, name: name.value, quote })), index)
}
</script>
<template>
  <div
    v-if="images.length"
    class="message-images"
    :class="{ 'message-images-multiple': images.length > 1 }"
  >
    <div
      v-for="image in images"
      :key="image.index"
      class="message-image"
    >
      <button
        type="button"
        class="message-image-trigger"
        :aria-label="t('previewImage', { name })"
        @click="open(image.index)"
      >
        <img
          :src="image.src"
          :alt="name"
          :width="imageDimensions(image.content).width"
          :height="imageDimensions(image.content).height"
          decoding="async"
          loading="lazy"
        >
      </button>
    </div>
  </div>
</template>
