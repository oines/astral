import { describe, expect, it, vi } from 'vitest'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { createI18n } from 'vue-i18n'
import { toolDetailsEn, toolDetailsZh } from '../i18n/tool-details'
import type { Entry } from '../lib/types'
import CompactionDivider from './CompactionDivider.vue'

vi.mock('../stores/app', () => ({ useAppStore: () => ({ displayTimezone: 'UTC' }) }))
vi.mock('@astral/ui', () => ({ Collapse: { render: () => null } }))
vi.mock('./Markdown.vue', () => ({ default: { render: () => null } }))

describe('context dividers', () => {
  it.each([
    ['en', 'Context compacted', 'Context organized'],
    ['zh', '已压缩上下文', '已整理上下文'],
  ])('labels both kinds of checkpoint in %s with the same timestamp and disclosure', async (locale, compact, handoff) => {
    for (const handoffID of [undefined, 'assistant-id']) {
      const entry: Entry = {
        id: 'checkpoint', sequence: 4, session_id: 'session', kind: 'compaction', time: '2026-11-02T14:32:00Z', version: 1,
        compaction: { handoff_id: handoffID, through_id: 'previous', input_tokens: 1000, model_id: '', summary: 'Resume this work.' },
      }
      const i18n = createI18n({ legacy: false, locale, messages: { en: toolDetailsEn, zh: toolDetailsZh } })
      const html = await renderToString(createSSRApp(CompactionDivider, { entry, sessionID: 'session' }).use(i18n))
      expect(html).toContain(handoffID ? handoff : compact)
      expect(html).toContain('14:32')
      expect(html).toContain('aria-expanded="false"')
    }
  })
})
