import { ref, shallowRef } from 'vue'
import { defineStore } from 'pinia'
import type { ImageViewerItem } from '@astral/ui'
import type { QuoteTarget } from '../lib/file-quote'
import type { PreviewFile } from '../lib/computer-file'

interface PreviewImage extends ImageViewerItem {
  quote?: { target: QuoteTarget; sessionID: string; file: PreviewFile | { id: string } }
}

export const useImagePreviewStore = defineStore('image-preview', () => {
  const items = shallowRef<PreviewImage[]>([])
  const index = ref(0)
  const open = ref(false)
  function show(images: PreviewImage[], selected = 0) {
    if (!images.length) return
    items.value = images
    index.value = Math.max(0, Math.min(images.length - 1, selected))
    open.value = true
  }
  function close() {
    open.value = false
    items.value = []
    index.value = 0
  }
  return { items, index, open, show, close }
})
