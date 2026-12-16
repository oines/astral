import { readFileSync } from 'node:fs'
import { expect, it, vi } from 'vitest'
import * as Vue from 'vue'
import { compileScript, compileTemplate, parse } from 'vue/compiler-sfc'
import { usageTotal } from '../../../lib/model-usage'
import UsageChart from './UsageChart.vue'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh' } }) }))

it('inspects days without re-running the bar transition and preserves shared dates on a period change', async () => {
  const filename = 'UsageChart.vue'
  const { descriptor } = parse(readFileSync(new URL('./UsageChart.vue', import.meta.url), 'utf8'))
  const script = compileScript(descriptor, { id: filename })
  const { code } = compileTemplate({ filename, id: filename, source: descriptor.template!.content,
    compilerOptions: { mode: 'function', bindingMetadata: script.bindings } })
  // Record the keyed groups handed to Vue before it measures the moving bars.
  const groups: unknown[][] = []
  const TransitionGroup = Vue.defineComponent({
    inheritAttrs: false,
    setup: (_, { slots }) => () => {
      const items = Vue.getTransitionRawChildren(slots.default!())
      groups.push(items.map(item => item.key))
      return items
    },
  })
  const render = new Function('Vue', code)({ ...Vue, TransitionGroup }) as Vue.RenderFunction
  const events: Record<string, (e: object) => void> = {}
  const inspections: string[] = []
  const renderer = Vue.createRenderer<object, object>({
    createElement: () => ({}), createText: () => ({}), createComment: () => ({}),
    insert() {}, remove() {}, setText() {},
    setElementText(_, text) { if (text.endsWith(' Tokens')) inspections.push(text) },
    parentNode: () => null, nextSibling: () => null,
    patchProp(_, key, _old, value) { if (key.startsWith('on')) events[key] = value },
  })
  const days = Array.from({ length: 30 }, (_, i) => ({
    ...usageTotal('2026-12-' + String(i + 1).padStart(2, '0')), tokens: i + 1,
  }))
  const rows = Vue.shallowRef(days)
  const chart = Object.assign({}, UsageChart, { render })
  const app = renderer.createApp({ render: () => Vue.h(chart, { rows: rows.value, hourly: false }) })
  app.provide(Vue.ssrContextKey, {})
  app.mount({})
  try {
    const currentTarget = { getBoundingClientRect: () => ({ left: 0, width: 300 }) }
    for (let x = 5; x < 300; x += 10) {
      events.onPointermove!({ clientX: x, currentTarget })
      await Vue.nextTick()
    }
    events.onKeydown!({ key: 'Home', preventDefault() {} })
    await Vue.nextTick()
    expect(inspections).toEqual([...days.map(d => d.tokens + ' Tokens'), '1 Tokens'])
    expect(groups).toEqual([days.map(d => d.id)])
    rows.value = days.slice(-7)
    await Vue.nextTick()
    expect(groups).toHaveLength(2)
    expect(groups[1]).toEqual(groups[0]!.slice(-7))
  } finally { app.unmount() }
})
