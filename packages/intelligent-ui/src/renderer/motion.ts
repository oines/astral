import { defineComponent, h, onBeforeUnmount, onMounted, shallowRef } from 'vue'
import type { LiveNode } from '../ir'
import { text } from './values'

const targets = new Set('g rect circle ellipse line path polyline polygon text'.split(' '))
const scalars = new Set('x y cx cy r rx ry x1 y1 x2 y2 width height opacity fill-opacity stroke-opacity stroke-dashoffset'.split(' '))
const reduced = '(prefers-reduced-motion: reduce)'

// Start once at insertion, even when the containing SVG has been streaming
// for several seconds. Updating a sibling or a control never restarts SMIL.
const Motion = defineComponent({
  inheritAttrs: false,
  setup(_, { attrs }) {
    const element = shallowRef<SVGAnimationElement>()
    const query = typeof window !== 'undefined' ? window.matchMedia?.(reduced) : undefined
    const stopped = shallowRef(!!query?.matches)
    const stop = () => { stopped.value = true }
    onMounted(() => {
      if (!element.value) return
      query?.addEventListener('change', stop, { once: true })
      element.value.beginElement?.()
    })
    onBeforeUnmount(() => query?.removeEventListener('change', stop))
    return () => stopped.value ? null : h(attrs.type ? 'animateTransform' : 'animate', {
      ...attrs, ref: element, begin: 'indefinite',
    })
  },
})

export function motion(node: LiveNode, parent: string, budget: { remaining: number }) {
  const p = node.props
  if (--budget.remaining < 0) throw new RangeError('Too many animations')
  if (!targets.has(parent) || node.children.length || p.href != null || p.xlinkHref != null) throw new TypeError('Invalid animation target')
  const transform = node.type === 'animateTransform'
  const attributeName = text(p.attributeName ?? (transform ? 'transform' : ''))
  const type = transform ? text(p.type) : undefined
  if (transform ? attributeName !== 'transform' || !type || !['translate', 'rotate', 'scale'].includes(type) : !scalars.has(attributeName)) {
    throw new TypeError('Invalid animation attribute')
  }

  // Invalid timing or geometry leaves the original, static drawing intact.
  const duration = /^(\d{0,5}\.?\d{1,4})(ms|s)?$/.exec(text(p.dur))
  if (!duration) return null
  const ms = Math.round(Number(duration[1]) * (duration[2] === 'ms' ? 1 : 1000))
  if (ms < 200 || ms > 10000) return null
  const repeats = p.repeatCount === 'indefinite' ? 3 : Number(text(p.repeatCount ?? 1))
  if (!Number.isInteger(repeats) || repeats < 1) return null
  const repeatCount = Math.min(3, repeats, Math.floor(10000 / ms))

  const raw = p.values == null ? text(p.from) + ';' + text(p.to) : text(p.values)
  if (raw.length > 512) return null
  const frames = raw.split(';')
  if (frames.length < 2 || frames.length > 16) return null
  const alpha = attributeName.endsWith('opacity')
  if (alpha && ms < 300 * (frames.length - 1)) return null
  const values: string[] = []
  let width = 0
  for (const frame of frames) {
    const parts = frame.trim().split(/[ ,]+/)
    if (width && width !== parts.length) return null
    width = parts.length
    if (width !== 1 && (!type || width !== (type === 'rotate' ? 3 : 2))) return null
    const numbers = parts.map(Number)
    if (parts.some(s => !/^[-+]?(?:\d+\.?\d*|\.\d+)$/.test(s)) ||
      numbers.some(n => !Number.isFinite(n) || Math.abs(n) > (type === 'scale' ? 8 : 10000))) return null
    if (alpha && (numbers[0]! < 0 || numbers[0]! > 1)) return null
    if (/^(?:r|rx|ry|width|height)$/.test(attributeName) && numbers[0]! < 0) return null
    values.push(numbers.join(' '))
  }
  return h(Motion, {
    key: node.key, type, attributeName, values: values.join(';'), dur: ms + 'ms',
    repeatCount, fill: p.fill === 'freeze' ? 'freeze' : 'remove',
  })
}
