<script lang="ts">
import { defineAsyncComponent } from 'vue'
import { setCustomComponents, enableKatex, enableMermaid } from 'markstream-vue'
import MarkdownLink from './MarkdownLink.vue'
import MarkdownImage from './MarkdownImage.vue'

const common = { link: MarkdownLink, image: MarkdownImage }
setCustomComponents('astral', common)
const live = defineAsyncComponent(() => import('./InteractiveReply.vue'))
setCustomComponents('astral-reply', {
  ...common,
  'jsx live': live,
  'tsx live': live,
})
enableKatex()
enableMermaid()
</script>
<script setup lang="ts">
import { computed, provide, useTemplateRef, type ComponentPublicInstance } from 'vue'
import MarkdownRender from 'markstream-vue'
import 'katex/dist/katex.min.css'
import { configureMarkdown, markdownSource, mightContainCurrency } from '../lib/markdown'
import { useReplyText } from '../composables/useReplyText'
import { useAppStore } from '../stores/app'
const props = defineProps<{ content: string; sessionID: string; streaming?: boolean; assistantReply?: boolean; interactive?: boolean }>()
const app = useAppStore()
const renderer = useTemplateRef<ComponentPublicInstance>('renderer')
const message = useReplyText(props, () => renderer.value?.$el)
provide(markdownSource, computed(() => ({ sessionID: props.sessionID, assistantReply: props.assistantReply === true })))
const markdownIt = computed(() => mightContainCurrency(message.value) ? configureMarkdown : undefined)
</script>
<template>
  <MarkdownRender
    ref="renderer"
    :custom-id="assistantReply && interactive ? 'astral-reply' : 'astral'"
    html-policy="escape"
    mode="chat"
    :content="message"
    :custom-markdown-it="markdownIt"
    :is-dark="app.dark"
    :typewriter="false"
    :smooth-streaming="false"
    :fade="false"
    :batch-rendering="false"
    :viewport-priority="false"
    :defer-nodes-until-visible="false"
    :node-virtual="false"
    :show-tooltips="false"
    :final="!streaming"
    class="markdown"
  />
</template>
<style>
.markdown ::highlight(astral-start) { color: color-mix(in srgb, var(--ink) 16%, transparent); }
.markdown ::highlight(astral-light) { color: color-mix(in srgb, var(--ink) 41%, transparent); }
.markdown ::highlight(astral-medium) { color: color-mix(in srgb, var(--ink) 70%, transparent); }
.markdown ::highlight(astral-near) { color: color-mix(in srgb, var(--ink) 90%, transparent); }
</style>
