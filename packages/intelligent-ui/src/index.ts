import { defineComponent, h, shallowRef, useId, watch, type PropType, type VNodeChild } from 'vue'
import { Compiler, type UIProgram } from './compiler'
import { Program } from './program'
import { renderTree } from './renderer'
import type { RenderImage } from './ir'

export type { RenderImage } from './ir'

// The host supplies the only resource capability. Local state belongs to
// this message instance and cannot outlive it or leak to another reply.
export const InteractiveSurface = defineComponent({
  name: 'InteractiveSurface',
  props: {
    source: { type: String, required: true },
    streaming: Boolean,
    image: { type: Function as PropType<RenderImage>, default: undefined },
  },
  setup(props, { slots }) {
    const id = 'iui-' + useId()
    const view = shallowRef<VNodeChild>()
    const sourceError = shallowRef(false)
    const eventError = shallowRef(false)
    let previous = ''
    let compiler = new Compiler()
    let active: UIProgram | undefined
    let runtime = new Program(refresh)

    function draw(candidate: UIProgram) {
      const nodes = runtime.render(candidate)
      const result = renderTree(nodes, { id, image: props.image })
      view.value = result
      active = candidate
    }
    function refresh(error: boolean) {
      // Let render failures propagate to the event transaction for rollback.
      if (active && !error) draw(active)
      eventError.value = error
    }

    watch([() => props.source, () => props.streaming], ([raw, streaming]) => {
      // Markdown may temporarily trim a newline just before the closing fence.
      const source = raw.trimEnd()
      if (!source.startsWith(previous)) {
        compiler = new Compiler()
        runtime = new Program(refresh)
        active = undefined
        view.value = undefined
        eventError.value = false
      }
      previous = source
      try {
        const candidate = compiler.update(source, streaming)
        if (candidate && candidate !== active) draw(candidate)
        sourceError.value = false
      } catch {
        // A half-written property must not flash an error or replace a control.
        if (!streaming) sourceError.value = true
      }
    }, { immediate: true })
    return () => h('div', { class: ['interactive-reply', { 'is-streaming': props.streaming }] }, [
      view.value, sourceError.value || eventError.value ? slots.fallback?.() : null,
    ])
  },
})
