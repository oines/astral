<script setup lang="ts">
import { onMounted, onBeforeUnmount, ref } from 'vue'

const viewport = ref<HTMLSpanElement>()
const text = ref<HTMLSpanElement>()
const distance = ref(0)
let observer: ResizeObserver | undefined
onMounted(() => {
  const clip = viewport.value!
  const content = text.value!
  observer = new ResizeObserver(() => {
    distance.value = Math.max(0, content.offsetWidth - clip.clientWidth)
  })
  observer.observe(clip)
  observer.observe(content)
})
onBeforeUnmount(() => observer?.disconnect())
</script>

<template>
  <span
    ref="viewport"
    class="name-clip"
  ><span
    ref="text"
    :class="{ scrolling: distance > 1 }"
    :style="distance > 1 ? { '--distance': -distance + 'px', '--duration': Math.max(4, distance / 18) + 's' } : undefined"
  ><slot /></span></span>
</template>

<style scoped>
.name-clip { display: block; min-width: 0; overflow: hidden; white-space: nowrap; }
.name-clip > span { display: block; width: max-content; }
@media (prefers-reduced-motion: no-preference) {
  .scrolling { animation: read-name var(--duration) linear .8s infinite alternate; }
}
@media (prefers-reduced-motion: reduce) {
  .name-clip { overflow-x: auto; scrollbar-width: none; }
}
@keyframes read-name {
  0%, 17% { transform: translateX(0); }
  83%, 100% { transform: translateX(var(--distance)); }
}
</style>
