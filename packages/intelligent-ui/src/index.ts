import { cloneVNode, defineComponent, h, isVNode, onActivated, onBeforeUnmount, onDeactivated, onMounted, shallowRef, useId, watch, type PropType, type VNodeChild } from 'vue'
import { Compiler, type UIProgram } from './compiler'
import { Program } from './program'
import { renderTree, type RenderOptions } from './renderer'
import { UnsupportedOperation } from './runtime/values'
import type { RenderImage } from './ir'
import { observeVisibility } from './visibility'

export type { RenderImage } from './ir'

// The host supplies the only resource capability. Local state belongs to
// this message instance and cannot outlive it or leak to another reply.
export const InteractiveSurface = defineComponent({
  name: 'InteractiveSurface',
  props: {
    source: { type: String, required: true },
    streaming: Boolean,
    typed: Boolean,
    image: { type: Function as PropType<RenderImage>, default: undefined },
    fallback: { type: Function as PropType<RenderOptions['fallback']>, default: undefined },
  },
  setup(props, { slots }) {
    const id = 'iui-' + useId()
    const view = shallowRef<VNodeChild>()
    const sourceError = shallowRef<string>()
    const eventError = shallowRef(false)
    let previous = ''
    let compiler = new Compiler()
    let active: UIProgram | undefined
    const root = shallowRef<Element>()
    let watching = false
    let mounted = false
    let disconnect: (() => void) | undefined
    let runtime = new Program(refresh, observe)
    let typed = false

    function syncVisibility() {
      if (watching && mounted && root.value && sourceError.value === undefined) {
        disconnect ??= observeVisibility(root.value, visible => runtime.show(visible))
      } else {
        disconnect?.()
        disconnect = undefined
      }
    }
    function observe() {
      watching = true
      syncVisibility()
    }
    function mount() {
      mounted = true
      syncVisibility()
    }
    function dispose() {
      watching = false
      syncVisibility()
      runtime.dispose()
    }
    onMounted(mount)
    onActivated(mount)
    onDeactivated(() => { mounted = false; syncVisibility() })
    onBeforeUnmount(dispose)

    function draw(candidate: UIProgram) {
      const nodes = runtime.render(candidate)
      const result = renderTree(nodes, { id, image: props.image, fallback: props.fallback })
      runtime.commit()
      view.value = result
      active = candidate
    }
    function refresh(error: boolean) {
      // Let render failures propagate to the event transaction for rollback.
      if (active && !error) draw(active)
      eventError.value = error
    }

    watch([() => props.source, () => props.streaming, () => props.typed], async ([raw, streaming, tsx], _, onCleanup) => {
      // Markdown may temporarily trim a newline just before the closing fence.
      const source = raw.trimEnd()
      if (!source.startsWith(previous)) {
        typed = false
        compiler = new Compiler()
        dispose()
        runtime = new Program(refresh, observe)
        active = undefined
        view.value = undefined
        eventError.value = false
        sourceError.value = undefined
      }
      previous = source
      try {
        let candidate: UIProgram | undefined
        // Type annotations can be ambiguous JS, e.g. a generic hook parsed
        // as two comparisons. Choose TSX before evaluating such a header.
        let needsTypes = !typed && (tsx || /\buse(?:State|Memo|Callback|Reducer|Ref)\s*</.test(source))
        if (!needsTypes) {
          try { candidate = compiler.update(source, streaming) }
          catch (error) {
            if (typed || !(error instanceof SyntaxError) || !/\b(?:interface|type|as|satisfies)\b|:\s*[A-Za-z]/.test(source)) throw error
            needsTypes = true
          }
        }
        if (needsTypes) {
          let cancelled = false
          onCleanup(() => { cancelled = true })
          const { typedCompiler } = await import('./compiler/typed')
          if (cancelled) return
          compiler = typedCompiler()
          typed = true
          candidate = compiler.update(source, streaming)
        }
        if (candidate && candidate !== active) draw(candidate)
        sourceError.value = undefined
      } catch (error) {
        // Only a completed fence can show a terminal error. The last usable
        // partial drawing stays visible but can no longer accept changes.
        if (!streaming) sourceError.value = error instanceof UnsupportedOperation ? error.operation : ''
      }
      if (watching) syncVisibility()
    }, { immediate: true })
    return () => h('div', { ref: root, class: ['interactive-reply', { 'is-streaming': props.streaming }] }, [
      sourceError.value !== undefined && isVNode(view.value) ? cloneVNode(view.value, { inert: true }) : view.value,
      sourceError.value !== undefined ? slots.fallback?.({ reason: sourceError.value }) : eventError.value ? slots.eventError?.() : null,
    ])
  },
})
