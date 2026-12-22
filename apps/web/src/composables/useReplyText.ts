import { computed, onScopeDispose, toRef, watch } from 'vue'

interface ReplySource {
  content: string
  streaming?: boolean
  assistantReply?: boolean
}

// Hold an ambiguous opening line so it can't flash as a syntax-highlighted
// source block before Markstream knows which renderer to mount.
function revealTarget(source: string) {
  const start = source.lastIndexOf('\n') + 1
  if (source.length - start <= 14) {
    const line = source.slice(start)
    if (/^ {0,3}`/.test(line) && ['```jsx live', '```tsx live'].some(fence => fence.startsWith(line.trimStart()))) return source.slice(0, start)
  }
  return source
}

// Only fade ordinary trailing text. Never touch math, highlighted code,
// links or interactive controls. Layout and text selection stay native.
function lastText(root?: Element) {
  let node = root?.lastElementChild
  while (node?.lastElementChild) node = node.lastElementChild
  if (!node?.classList.contains('text-node') || node.closest('a, pre, code, .interactive-reply')) return
  if (node.lastChild instanceof Text) return node.lastChild
}

let segmenter: Intl.Segmenter | undefined
const tones = ['astral-start', 'astral-light', 'astral-medium', 'astral-near']
const maxTail = 160

export function useReplyText(props: ReplySource, root: () => Element | undefined) {
  if (!props.assistantReply || !props.streaming || typeof window === 'undefined') return toRef(props, 'content')
  const message = computed(() => props.streaming ? revealTarget(props.content) : props.content)
  if (!globalThis.CSS?.highlights || typeof StaticRange === 'undefined' || typeof Highlight === 'undefined') return message

  const motion = window.matchMedia('(prefers-reduced-motion: reduce)')
  const ranges = new Map<string, StaticRange>()
  let frame = 0
  let tail: Text | undefined
  let times: number[] = []

  function clear() {
    for (const [tone, range] of ranges) CSS.highlights.get(tone)?.delete(range)
    ranges.clear()
  }
  function stop() {
    if (frame) cancelAnimationFrame(frame)
    frame = 0
    tail = undefined
    times = []
    clear()
  }
  // Paint the received text without asking Markdown or Vue to update on
  // animation frames. Each grapheme keeps its original clock across bursts.
  function paint() {
    frame = 0
    if (!tail?.isConnected || document.hidden || motion.matches) return stop()
    clear()
    const now = performance.now()
    const offset = tail.length - times.length
    let start = 0
    while (start < times.length) {
      const tone = Math.max(0, Math.floor((now - times[start]!) / 18))
      const name = tones[tone]
      let end = tone === 0 ? times.length : start + 1
      while (end < times.length && (now - times[end]!) >= tone * 18) end++
      if (name) {
        const range = new StaticRange({ startContainer: tail, startOffset: offset + start, endContainer: tail, endOffset: offset + end })
        if (!CSS.highlights.has(name)) CSS.highlights.set(name, new Highlight())
        CSS.highlights.get(name)!.add(range)
        ranges.set(name, range)
      }
      start = end
    }
    if (ranges.size) frame = requestAnimationFrame(paint)
    else stop()
  }

  watch([message, () => props.streaming], ([text, streaming], [before]) => {
    const size = text.length - before.length
    if (!streaming || size < 1 || size > maxTail || document.hidden || motion.matches ||
      text.endsWith('\n') || !text.startsWith(before)) return stop()
    const node = lastText(root())
    if (!node || !node.data.endsWith(text.slice(before.length))) return stop()
    if (frame) cancelAnimationFrame(frame)
    if (tail !== node || node.length < times.length + size || times.length + size > maxTail) times = []
    tail = node
    const now = performance.now()
    const from = Math.max(now, times.at(-1) ?? now)
    segmenter ??= new Intl.Segmenter(undefined, { granularity: 'grapheme' })
    for (const part of segmenter.segment(text.slice(before.length))) {
      const time = from + (now + 36 - from) * part.index / size
      for (let i = 0; i < part.segment.length; i++) times.push(time)
    }
    paint()
  }, { flush: 'post' })
  onScopeDispose(stop)
  return message
}
