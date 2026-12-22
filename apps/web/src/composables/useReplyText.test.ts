import { afterEach, expect, it, vi } from 'vitest'
import { effectScope, nextTick, reactive, type EffectScope } from 'vue'
import { useReplyText } from './useReplyText'

let scope: EffectScope
afterEach(() => { scope.stop(); vi.unstubAllGlobals() })

function fixture(content = '', streaming = true) {
  let now = 0
  let id = 0
  const callbacks = new Map<number, FrameRequestCallback>()
  const motion = { matches: false }
  const highlights = new Map<string, Set<StaticRange>>()
  const props = reactive({ content, streaming, assistantReply: true })
  class TextNode {
    isConnected = true
    get data() { return props.content }
    get length() { return this.data.length }
  }
  const node = new TextNode()
  const leaf = { lastChild: node, classList: { contains: () => true }, closest: vi.fn() }
  const root = () => ({ lastElementChild: leaf }) as unknown as Element
  vi.stubGlobal('window', { matchMedia: () => motion })
  vi.stubGlobal('document', { hidden: false })
  vi.stubGlobal('CSS', { highlights })
  vi.stubGlobal('Text', TextNode)
  vi.stubGlobal('Highlight', Set)
  vi.stubGlobal('StaticRange', class { constructor(init: StaticRangeInit) { Object.assign(this, init) } })
  vi.stubGlobal('performance', { now: () => now })
  vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => { callbacks.set(++id, cb); return id })
  vi.stubGlobal('cancelAnimationFrame', (id: number) => callbacks.delete(id))
  scope = effectScope()
  const message = scope.run(() => useReplyText(props, root))!
  function frame(ms: number) {
    now += ms
    const pending = [...callbacks.values()]
    callbacks.clear()
    pending.forEach(cb => cb(now))
  }
  const ranges = () => [...highlights.values()].flatMap(set => Array.from(set, range => [range.startOffset, range.endOffset]))
  return { props, message, frame, motion, callbacks, ranges, leaf }
}

it('updates Markdown only once per batch, then fades complete graphemes without restarting old text', async () => {
  const { props, message, frame, callbacks, ranges } = fixture('原文')
  props.content += '👩🏽‍💻你好，这里是持续更新的正文。'
  await nextTick()
  expect(message.value).toBe(props.content)
  expect(ranges()).toEqual([[2, props.content.length]])
  frame(36)
  expect(ranges().length).toBeGreaterThan(1)
  expect(ranges().flat().every(pos => pos === 2 || pos >= '原文👩🏽‍💻'.length)).toBe(true)
  props.content += '继续添加文字。'
  await nextTick()
  frame(40)
  expect(ranges().flat()).not.toContain(2)
  frame(72)
  expect(callbacks.size).toBe(0)
  expect(ranges()).toHaveLength(0)
})

it('holds partial JSX headers and never fades controls, code, or final messages', async () => {
  const { props, message, motion, callbacks, leaf, ranges } = fixture('正文\n```j')
  expect(message.value).toBe('正文\n')
  motion.matches = true
  props.content += 'sx liv'
  await nextTick()
  expect(message.value).toBe('正文\n')
  motion.matches = false
  leaf.closest.mockReturnValue(true)
  props.content += 'e\n<Slider label="长度" />'
  await nextTick()
  expect(message.value).toBe(props.content)
  expect(callbacks.size).toBe(0)
  leaf.closest.mockReturnValue(null)
  props.content += '\n```\n解释一段文字'
  await nextTick()
  expect(callbacks.size).toBe(1)
  props.streaming = false
  await nextTick()
  expect(message.value).toBe(props.content)
  expect(callbacks.size).toBe(0)
  expect(ranges()).toHaveLength(0)
})

it('does not replay history, replacements, background updates or reduced motion', async () => {
  const { props, message, motion, callbacks, ranges } = fixture('上一次尝试')
  for (const chunk of ['替换', '甲'.repeat(190), '后台追加', '停用动态效果']) {
    vi.stubGlobal('document', { hidden: chunk === '后台追加' })
    motion.matches = chunk === '停用动态效果'
    props.content = chunk === '替换' ? chunk : props.content + chunk
    await nextTick()
    expect(message.value).toBe(props.content)
    expect(callbacks.size).toBe(0)
  }
  motion.matches = false
  props.content += '销毁时停止更新'
  await nextTick()
  scope.stop()
  expect(callbacks.size).toBe(0)
  expect(ranges()).toHaveLength(0)
  const history = fixture('已完成', false)
  history.props.content += '的消息'
  expect(history.message.value).toBe(history.props.content)
})
