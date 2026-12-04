import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, reactive, type Component } from 'vue'
import { mountComponent } from '../test/mount-component'
import type { ProcessOutputPosition } from '../composables/useProcessOutput'
import TerminalViewer from './TerminalViewer.vue'

const fixture = vi.hoisted(() => {
  const buffer = { viewportY: 0, baseY: 0 }
  return {
    buffer, fit: vi.fn(), reset: vi.fn(), write: vi.fn((_text: string, done?: () => void) => done?.()),
    scrollToTop: vi.fn(() => { buffer.viewportY = 0 }),
  }
})
vi.mock('../stores/app', () => ({ useAppStore: () => ({ dark: false }) }))
vi.mock('@xterm/addon-fit', () => ({ FitAddon: class { fit = fixture.fit } }))
vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    options = {}
    cols = 80
    buffer = { active: fixture.buffer }
    scrollToTop = fixture.scrollToTop
    reset = fixture.reset
    write = fixture.write
    open() {}
    loadAddon() {}
    dispose() {}
  },
}))

let unmount: (() => void) | undefined
let fitHost: (() => void) | undefined
beforeEach(() => {
  fixture.buffer.viewportY = fixture.buffer.baseY = 0
  vi.stubGlobal('document', { documentElement: {} })
  vi.stubGlobal('getComputedStyle', () => ({ getPropertyValue: () => '' }))
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { fitHost = callback }
    observe() {}
    disconnect() {}
  })
})
afterEach(() => {
  unmount?.()
  unmount = fitHost = undefined
  vi.unstubAllGlobals()
  vi.resetAllMocks()
  fixture.write.mockImplementation((_text, done) => done?.())
  fixture.scrollToTop.mockImplementation(() => { fixture.buffer.viewportY = 0 })
})

function mount(content: string, follow: boolean, position?: ProcessOutputPosition) {
  const props = reactive({ inline: true, content, follow, position })
  // The server-compiled template only needs a host element for xterm's lifecycle.
  const component = { ...TerminalViewer, render: () => h('div', { ref: 'host' }) } as Component
  const mounted = mountComponent(defineComponent({ setup: () => () => h(component, props) }))
  unmount = mounted.unmount
  return props
}

describe('terminal output and reading position', () => {
  it('appends an intact delta and resets when a rolling buffer skipped characters', async () => {
    const content = 'a'.repeat(128_000)
    const props = mount(content, true, { generation: 1, end: content.length })
    props.content = content.slice(1) + 'b'
    props.position = { generation: 1, end: content.length + 1 }
    await nextTick()
    expect(fixture.reset).not.toHaveBeenCalled()
    expect(fixture.write).toHaveBeenLastCalledWith('b', undefined)

    // An equal prefix is not proof of continuity when the server offset has a gap.
    const retained = props.content
    props.position = { generation: 1, end: content.length * 2 + 2 }
    await nextTick()
    expect(fixture.reset).toHaveBeenCalledOnce()
    expect(fixture.write).toHaveBeenLastCalledWith(retained, undefined)
  })

  it('keeps the running viewport in place when the command finishes with a final chunk', async () => {
    const props = mount('running output\n', true)
    fixture.buffer.viewportY = fixture.buffer.baseY = 12
    props.follow = false
    props.content += 'finished\n'
    await nextTick()
    expect(fixture.buffer.viewportY).toBe(12)
    expect(fixture.scrollToTop).not.toHaveBeenCalled()
  })

  it('keeps the first line of completed output visible when fitting shrinks the viewport', () => {
    mount('finished output\n', false)
    fixture.fit.mockImplementationOnce(() => { fixture.buffer.viewportY = fixture.buffer.baseY = 3 })
    fitHost?.()
    expect(fixture.buffer.viewportY).toBe(0)
    expect(fixture.scrollToTop).toHaveBeenCalledTimes(2)
  })
})
