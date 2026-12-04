<script lang="ts">
import { setCustomComponents, enableKatex, enableMermaid } from 'markstream-vue'
import MarkdownLink from './MarkdownLink.vue'
import MarkdownImage from './MarkdownImage.vue'

setCustomComponents('astral', { link: MarkdownLink, image: MarkdownImage })
enableKatex()
enableMermaid()
</script>
<script setup lang="ts">
import { computed, provide } from 'vue'
import MarkdownRender from 'markstream-vue'
import 'katex/dist/katex.min.css'
import { configureMarkdown, markdownSource, mightContainCurrency } from '../lib/markdown'
import { useAppStore } from '../stores/app'
const props = defineProps<{ content: string; sessionID: string; streaming?: boolean; assistantReply?: boolean }>()
const app = useAppStore()
provide(markdownSource, computed(() => ({ sessionID: props.sessionID, assistantReply: props.assistantReply === true })))
const markdownIt = computed(() => mightContainCurrency(props.content) ? configureMarkdown : undefined)
</script>
<template>
  <MarkdownRender
    custom-id="astral"
    html-policy="escape"
    mode="chat"
    :content="content"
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
