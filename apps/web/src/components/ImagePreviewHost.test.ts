import { createPinia, setActivePinia } from 'pinia'
import { h, type Component } from 'vue'
import { expect, it, vi } from 'vitest'
import { useImagePreviewStore } from '../stores/image-preview'
import { mountComponent } from '../test/mount-component'
const resolveFile = vi.hoisted(() => vi.fn())
import type { FileRef } from '../lib/types'
import ImagePreviewHost from './ImagePreviewHost.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('../composables/useFileService', () => ({ useFileService: () => ({ resolveFile }) }))

const source: FileRef = { id: 'upload', revision: 1, created_at: '', updated_at: '', agent_id: 'bot', computer_id: 'source',
  path: '/art/海报.png', display_name: '海报.png', media_type: 'image/png', size: 123, version: 'v1' }

it('discards a late reference after navigating to a different image, retaining the selected version and focus', async () => {
  setActivePinia(createPinia())
  const images = useImagePreviewStore()
  const focus = vi.fn()
  const target = { canQuote: () => true, quoteFile: vi.fn(() => focus) }
  const quote = { target, sessionID: 'session', file: source }
  images.show([{ src: '/legacy', quote: { ...quote, file: { id: 'old' } } }, { src: '/latest', quote }])
  const host = mountComponent({ ...ImagePreviewHost, render: () => h('div') } as Component)
  try {
    const { quote: apply, restoreFocus } = (host.instance.$ as unknown as { setupState: {
      quote: () => Promise<void>; restoreFocus: (event: Event) => void
    } }).setupState
    let release!: (value: FileRef) => void
    vi.mocked(resolveFile).mockReturnValueOnce(new Promise(resolve => { release = resolve }))
    expect(resolveFile).not.toHaveBeenCalled()
    const pending = apply()
    expect(resolveFile).toHaveBeenCalledWith('old', 'session', expect.any(AbortSignal))
    images.index = 1
    expect(vi.mocked(resolveFile).mock.calls[0]![2]?.aborted).toBe(true)
    release({ ...source, id: 'old' })
    await pending
    expect(target.quoteFile).not.toHaveBeenCalled()
    expect(images.open).toBe(true)
    await apply()
    expect(target.quoteFile).toHaveBeenCalledWith('session', source)
    expect(resolveFile).toHaveBeenCalledOnce()
    expect(images.open).toBe(false)
    expect(focus).not.toHaveBeenCalled()
    const event = new Event('closeAutoFocus', { cancelable: true })
    restoreFocus(event)
    expect(event.defaultPrevented).toBe(true)
    expect(focus).toHaveBeenCalledOnce()
  } finally { host.unmount() }
})
