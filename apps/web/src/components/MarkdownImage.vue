<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { computed, inject } from 'vue'
import { ImageNode, type ImageNodeProps } from 'markstream-vue'
import { useI18n } from 'vue-i18n'
import { File } from '@astral/icons'
import { markdownSource } from '../lib/markdown'
import { quoteTarget } from '../lib/file-quote'
import { canOpenFile } from '../lib/computer-file'
import { replyImage } from '../lib/reply-image'
import { useImagePreviewStore } from '../stores/image-preview'
const { features } = useAstralHost()
const connectionConfig = useAstralConnection()

defineOptions({ inheritAttrs: false })
const props = defineProps<ImageNodeProps>()
const source = inject(markdownSource, undefined)
const target = inject(quoteTarget, undefined)
const images = useImagePreviewStore()
const { t } = useI18n()
const reference = computed(() => {
  const src = props.node.src
  if (!source?.value.assistantReply || !src?.startsWith('astral-file:')) return
  return canOpenFile(src, features) ? replyImage(src, source.value.sessionID, connectionConfig.resource) : undefined
})
function imageURL() {
  const src = props.node.src
  if (!src || props.node.loading) return ''
  if (src.startsWith('astral-file:')) return reference.value?.src ?? ''
  // Raw relative/same-origin API URLs in untrusted Markdown must not initiate
  // authenticated file reads. Uploaded attachments render outside Markdown.
  if (!source?.value.assistantReply || !features.files || !features.attachments || !features.inlineFileImages) {
    const base = typeof window === 'undefined' ? 'http://localhost' : window.location.href
    try {
      const url = new URL(src, base)
      const api = new URL(connectionConfig.url('/api/'), base)
      if ((url.origin === new URL(base).origin || url.origin === api.origin) && /\/api(?:\/|$)/.test(decodeURIComponent(url.pathname))) return ''
    } catch { return '' }
  }
  return src
}
const node = computed(() => ({ ...props.node, src: imageURL() }))
function open(event: Event) {
  if (!node.value.src) return
  event.preventDefault()
  event.stopPropagation()
  const context = source?.value
  const file = reference.value?.file
  images.show([{
    src: node.value.src,
    downloadUrl: reference.value?.downloadUrl ?? node.value.src,
    name: props.node.alt || t('imagePreviewTitle'),
    quote: target && context?.assistantReply && file ? { target, sessionID: context.sessionID, file } : undefined,
  }])
}
</script>
<template>
  <span v-if="!node.src">{{ node.alt }}</span>
  <button
    v-else-if="reference && !features.inlineFileImages"
    type="button"
    class="file-chip"
    @click="open"
  >
    <File /><span>{{ node.alt || t('imagePreviewTitle') }}</span>
  </button>
  <span
    v-else
    @click.capture="open"
    @keydown.enter.capture="open"
    @keydown.space.capture="open"
  ><ImageNode
    :node="node"
    :fallback-src="fallbackSrc"
    :lazy="lazy"
    :use-placeholder="usePlaceholder"
    v-bind="$attrs"
  /></span>
</template>
