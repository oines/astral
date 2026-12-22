<script setup lang="ts">
import { h, inject } from 'vue'
import type { CodeBlockNodeProps } from 'markstream-vue'
import { useI18n } from 'vue-i18n'
import { InteractiveSurface, type RenderImage } from '@astral/intelligent-ui'
import { markdownSource } from '../lib/markdown'
import LiveImage from './LiveImage.vue'

defineOptions({ inheritAttrs: false })
defineProps<{ node: CodeBlockNodeProps['node'] }>()
const { t } = useI18n()
const context = inject(markdownSource)
const image: RenderImage = (src, alt, fit, svg) => h(LiveImage, { src, alt, fit, svg })
</script>
<template>
  <InteractiveSurface
    v-if="context?.assistantReply && node.type === 'code_block' && node.language === 'jsx live'"
    :key="context.sessionID"
    :source="node.code"
    :streaming="!!node.loading"
    :image="image"
  >
    <template #fallback>
      <details class="live-fallback">
        <summary>{{ t('liveUnavailable') }}</summary>
        <pre><code>{{ node.code }}</code></pre>
      </details>
    </template>
  </InteractiveSurface>
  <pre v-else><code>{{ node.code }}</code></pre>
</template>
<style scoped>
.live-fallback { color: var(--muted); font-size: 13px; }
.live-fallback summary { cursor: pointer; }
.live-fallback pre { white-space: pre-wrap; overflow-wrap: anywhere; }
</style>
