import { readFileSync } from 'node:fs'
import { expect, it } from 'vitest'

it('overrides descendant cursors and selection only while the workspace splitter is dragging', () => {
  const css = readFileSync(new URL('../style.css', import.meta.url), 'utf8')
  const rule = css.match(/\.chat-workspace\.resizing-surface\s+\*\s*\{([^}]+)\}/)?.[1]
  expect(rule).toMatch(/user-select:\s*none\s*!important/)
  expect(rule).toMatch(/cursor:\s*col-resize\s*!important/)
  expect(css).not.toMatch(/:has\([^)]*\.surface-resize/)
})
