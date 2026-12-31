<script lang="ts">
import type { ObjectDirective } from 'vue'

// Native lazy loading can start a whole screenful of extra platform calls.
// Observe only the avatars that have not entered the scrolling list yet.
let observer: IntersectionObserver | undefined
const vChatPhoto: ObjectDirective<HTMLImageElement, string> = {
  mounted(image, { value }) {
    if (typeof IntersectionObserver === 'undefined') {
      image.src = value
      return
    }
    observer ??= new IntersectionObserver(entries => {
      for (const entry of entries) {
        if (!entry.isIntersecting) continue
        const img = entry.target as HTMLImageElement
        observer!.unobserve(img)
        if (img.isConnected && img.dataset.src) img.src = img.dataset.src
        delete img.dataset.src
      }
    }, { rootMargin: '32px 0px' })
    image.dataset.src = value
    observer.observe(image)
  },
  unmounted(image) { observer?.unobserve(image) },
}
</script>

<script setup lang="ts">
import { computed } from 'vue'
import { useAstralConnection } from '../connection'
import { useAstralHost } from '../host'
import ChannelIcon from './ChannelIcon.vue'

const props = defineProps<{ platform: string; binding?: string }>()
const connection = useAstralConnection()
const { features } = useAstralHost()
const url = computed(() => {
  if (!features.channels || !props.binding || props.platform === 'weixin') return
  return connection.resource('/api/v1/bindings/' + encodeURIComponent(props.binding) + '/avatar')
})
function loaded(event: Event) {
  const image = event.currentTarget as HTMLImageElement
  image.classList.add('ready')
}
</script>

<template>
  <span class="chat-avatar">
    <ChannelIcon :platform="platform" />
    <img
      v-if="url"
      :key="url"
      v-chat-photo="url"
      class="chat-photo"
      alt=""
      draggable="false"
      decoding="async"
      fetchpriority="low"
      @load="loaded"
    >
  </span>
</template>

<style scoped>
.chat-avatar {
  flex: none;
  display: inline-grid;
  grid-template: 100% / 100%;
  width: var(--chat-icon-size, 20px);
  height: var(--chat-icon-size, 20px);
  place-items: center;
}
.chat-avatar > :is(.platform-icon, .chat-photo) { grid-area: 1 / 1; width: 100%; height: 100%; }
.chat-photo { border-radius: 50%; object-fit: cover; opacity: 0; }
.chat-photo.ready { opacity: 1; }
.chat-avatar:has(.ready) > .platform-icon { opacity: 0; }
</style>
