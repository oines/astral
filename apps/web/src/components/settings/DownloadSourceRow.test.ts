import { expect, it, vi } from 'vitest'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { resetDownloadSourceState, useDownloadSource } from '../../lib/download-source'
import DownloadSourceRow from './DownloadSourceRow.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

it('offers the existing daemon only for temporary Computers and leaves the shared mirror intact', async () => {
  const source = useDownloadSource()
  source.preset.value = 'custom'
  source.customURL.value = 'https://mirror.example/'
  const temporary = await renderToString(createSSRApp(DownloadSourceRow, { existing: true }))
  expect(temporary).toContain('temporaryComputer.source')
  expect(temporary).toContain('temporaryComputer.alreadyDownloaded')
  expect(temporary).not.toContain('downloadSource.customLabel')
  const permanent = await renderToString(createSSRApp(DownloadSourceRow))
  expect(permanent).toContain('downloadSource.label')
  expect(permanent).not.toContain('temporaryComputer.alreadyDownloaded')
  expect(permanent).toContain('https://mirror.example/')
  resetDownloadSourceState()
})
