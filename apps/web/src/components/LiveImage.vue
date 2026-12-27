<script setup lang="ts">
import { useAstralConnection } from '../connection'
import { computed, inject, shallowRef, useTemplateRef } from 'vue'
import { useI18n } from 'vue-i18n'
import { quoteTarget } from '../lib/file-quote'
import { markdownSource } from '../lib/markdown'
import { liveImage } from '../lib/reply-image'
import { useImagePreviewStore } from '../stores/image-preview'
const connectionConfig = useAstralConnection()

defineOptions({ inheritAttrs: false })
const props = defineProps<{ src: string; alt: string; fit?: string; svg?: Readonly<Record<string, unknown>> }>()
const context = inject(markdownSource)
const target = inject(quoteTarget, undefined)
const viewer = useImagePreviewStore()
const { t } = useI18n()
const media = useTemplateRef<HTMLImageElement | SVGImageElement>('media')
const failed = shallowRef<ReturnType<typeof liveImage>>()
const resolved = computed(() => context?.value.assistantReply
  ? liveImage(props.src, context.value.sessionID, window.location.origin, connectionConfig.resource, connectionConfig.url('/')) : undefined)
const image = computed(() => failed.value === resolved.value ? undefined : resolved.value)
const fallback = computed(() => [props.alt, t('imageLoadFailed')].filter(Boolean).join(' · '))
const geometry = computed(() => {
  const attrs: Record<string, string | number> = {}
  for (const name of ['x', 'y', 'width', 'height', 'transform', 'clip-path', 'preserveAspectRatio', 'opacity']) {
    const value = props.svg?.[name]
    if (typeof value === 'string' || typeof value === 'number') attrs[name] = value
  }
  return attrs
})
// Key only the image itself. Keep the focus target and geometry stable as
// the selected source changes, and ignore errors from a previous request.
function onError(event: Event) {
  if (media.value === event.currentTarget) failed.value = resolved.value
}
function open() {
  const item = image.value
  if (!item || !context) return
  viewer.show([{
    src: item.src, downloadUrl: item.downloadUrl, name: props.alt || t('imagePreviewTitle'),
    quote: item.file && target ? { target, sessionID: context.value.sessionID, file: item.file } : undefined,
  }])
}
</script>
<template>
  <g
    v-if="svg"
    :role="image ? 'button' : 'img'"
    :tabindex="image ? 0 : undefined"
    :aria-label="image ? alt || t('imagePreviewTitle') : fallback"
    @click.stop="open"
    @keydown.enter.stop.prevent="open"
    @keydown.space.stop.prevent="open"
  >
    <image
      v-if="image"
      :key="image.src"
      ref="media"
      v-bind="geometry"
      :href="image.src"
      referrerpolicy="no-referrer"
      @error="onError"
    />
    <rect
      v-else
      v-bind="geometry"
      fill="var(--surface)"
      stroke="var(--field-line)"
      stroke-dasharray="4 3"
    >
      <title>{{ fallback }}</title>
    </rect>
  </g>
  <button
    v-else
    type="button"
    class="live-image"
    :disabled="!image"
    :aria-label="image ? alt || t('imagePreviewTitle') : fallback"
    @click="open"
  >
    <img
      v-if="image"
      :key="image.src"
      ref="media"
      :src="image.src"
      :alt="alt"
      :style="{ objectFit: fit === 'cover' ? 'cover' : 'contain' }"
      referrerpolicy="no-referrer"
      loading="lazy"
      decoding="async"
      @error="onError"
    >
    <span v-else>{{ fallback }}</span>
  </button>
</template>
<style scoped>
.live-image { display: grid; place-items: center; grid-template: minmax(0, 1fr) / minmax(0, 1fr); border: none; background: transparent; padding: 0; width: 100%; aspect-ratio: 16/9; max-height: 420px; border-radius: var(--radius-control); overflow: hidden; cursor: zoom-in; }
.live-image img { display: block; width: 100%; height: 100%; }
.live-image:disabled { cursor: default; opacity: 1; background: var(--surface); color: var(--muted); font-size: 13px; }
.live-image span { padding: 8px; }
</style>
