<script setup lang="ts">
import { useAstralHost } from '../host'
import { computed, inject } from 'vue'
import { LinkNode, type LinkNodeProps } from 'markstream-vue'
import { useSurfaceStore } from '../stores/surface'
import { markdownSource } from '../lib/markdown'
import { canOpenFile, parseComputerFile } from '../lib/computer-file'
import { fileReferenceID } from '../lib/api'
defineOptions({ inheritAttrs: false })
const props = defineProps<{ node: LinkNodeProps['node']; indexKey: LinkNodeProps['indexKey'] }>()
const source = inject(markdownSource, undefined)
const { features } = useAstralHost()
const surface = useSurfaceStore()
const disabled = computed(() => props.node.href?.startsWith('astral-file:') && !canOpenFile(props.node.href, features))
function open(event: MouseEvent) {
  const href = props.node.href
  if (!href) return
  if (href.startsWith('astral-file:')) {
    event.preventDefault()
    event.stopPropagation()
    const path = parseComputerFile(href)
    if (path) {
      if (!props.node.loading && source?.value.assistantReply) surface.openPath(path, source.value.sessionID)
      return
    }
    const id = fileReferenceID(href)
    if (id && source?.value.sessionID) surface.open({ kind: 'file', id, sessionID: source.value.sessionID })
  } else if (!/^(https?:|mailto:|#)/i.test(href)) {
    event.preventDefault()
    event.stopPropagation()
  } else if (window.astralDesktop && /^https?:/i.test(href)) {
    event.preventDefault()
    void window.astralDesktop.openExternal(href)
  }
}
</script>
<template>
  <span v-if="disabled">{{ node.text || node.href }}</span>
  <span
    v-else
    @click.capture="open"
  ><LinkNode
    :node="node"
    :index-key="indexKey"
    :aria-label="node.text || node.href"
    v-bind="$attrs"
  /></span>
</template>
