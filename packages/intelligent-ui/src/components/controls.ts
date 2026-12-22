import { defineComponent, h, isVNode, shallowRef, vModelText, withDirectives, type VNodeChild } from 'vue'
import { Button, Switch } from '@astral/ui'
import { events, send } from '../renderer/events'
import { appearance } from '../renderer/style'
import { clamp, DisplayError, finite, handler, record, text, type Props, type Reserve } from '../renderer/values'

function choices(input: unknown, reserve: Reserve) {
  if (input != null && !Array.isArray(input)) throw new DisplayError('options')
  if (!Array.isArray(input)) return []
  if (input.length > 128) throw new RangeError('Too many options')
  reserve(input.length)
  // Visit holes as well. Skipping them would shift tab indices, and a
  // missing item is not a valid selection or an empty-label placeholder.
  return Array.from(input, (option: unknown) => {
    const parts = record(option)
    const value: unknown = parts.value ?? option
    const label = text(parts.label ?? value)
    if (!label.trim() || (typeof value !== 'string' && typeof value !== 'boolean' && !Number.isFinite(value))) {
      throw new DisplayError('options')
    }
    reserve(0, label.length)
    return {
      value: typeof value === 'number' || typeof value === 'boolean' ? value : text(value),
      label,
    }
  })
}

function field(label: string, input: VNodeChild, summary?: string) {
  if (!label && !summary) return input
  return h('label', { class: 'label live-field' }, [
    h('span', { class: 'live-between' }, [label, summary ? h('span', { class: 'live-number' }, summary) : null]),
    input,
  ])
}

// Keep Vue's IME and numeric editing semantics. The DOM has already changed
// when the callback runs. A failed transaction won't patch an unchanged VNode,
// so restore the actual field in place, including the previous text selection.
const Entry = defineComponent({
  inheritAttrs: false,
  setup(_, { attrs }) {
    const field = shallowRef<HTMLInputElement | HTMLTextAreaElement>()
    let selection: [number, number] | undefined
    function remember() {
      const el = field.value
      selection = el?.selectionStart != null ? [el.selectionStart, el.selectionEnd ?? el.selectionStart] : undefined
    }
    return () => {
      const { multiline, modelValue, update, ...input } = attrs
      const submit = handler(update)
      const change = (value: unknown) => {
        if (submit?.(value) === false && field.value) {
          field.value.value = text(modelValue)
          if (selection) field.value.setSelectionRange(...selection)
        }
        selection = undefined
      }
      return withDirectives(h(multiline ? 'textarea' : 'input', {
        ...input, ref: field, onBeforeinput: remember, 'onUpdate:modelValue': change,
      }), [[vModelText, modelValue]])
    }
  },
})

export function control(tag: string, p: Props, children: VNodeChild[], reserve: Reserve, inForm = false): VNodeChild {
  const label = text(p.label)
  const accessible = text(p['aria-label']) || label || undefined
  const change = handler(p.onChange) ?? handler(p.onInput)
  const disabled = !!p.disabled || !change
  const style = p.style ? appearance(p) : undefined
  const listeners = events(p, 'control')
  if (tag === 'Button' || tag === 'button' || (tag === 'input' && p.type === 'submit')) {
    // A submit button can belong only to a form in this illustration.
    const submit = inForm && (p.type == null || p.type === 'submit')
    const variant = p.variant === 'primary' || p.variant === 'ghost' ? p.variant : 'secondary'
    return h(Button, {
      ...listeners, style, variant, size: 'small', type: submit ? 'submit' : 'button',
      disabled: !!p.disabled || (!submit && !Object.keys(listeners).length),
      'aria-label': accessible, 'aria-pressed': typeof p['aria-pressed'] === 'boolean' ? p['aria-pressed'] : undefined,
    }, () => children.length ? children : label || text(p.value))
  }
  if (tag === 'Tabs' || tag === 'Select' || tag === 'select') {
    const raw = tag === 'select'
    const options = choices(raw ? children.filter(isVNode).map(child => {
      if (child.type !== 'option') throw new TypeError('Unsupported select child')
      return { value: child.props?.value, label: child.children }
    }) : p.options, reserve)
    if (tag === 'Tabs') {
      const useIndex = typeof p.value !== 'string'
      const selected = useIndex ? p.value ?? 0 : p.value
      return h('div', { ...listeners, class: 'live-tabs', style, role: 'group', 'aria-label': accessible }, options.map((item, i) => {
        const value = useIndex ? i : item.value
        return h(Button, {
          key: i, size: 'small', variant: 'ghost', 'aria-pressed': selected === value,
          disabled, onClick: () => change?.(value),
          onKeydown: (ev: KeyboardEvent) => {
            if (ev.isComposing || ev.altKey || ev.ctrlKey || ev.metaKey) return
            const delta = ev.key === 'ArrowRight' || ev.key === 'ArrowDown' ? 1
              : ev.key === 'ArrowLeft' || ev.key === 'ArrowUp' ? -1 : 0
            if (!delta) return
            ev.preventDefault()
            const index = (i + delta + options.length) % options.length
            const next = useIndex ? index : options[index]?.value
            if (change?.(next) !== false) {
              const sibling = (ev.currentTarget as HTMLElement).parentElement?.children[index]
              if (sibling instanceof HTMLButtonElement) sibling.focus({ preventScroll: true })
            }
          },
        }, () => item.label)
      }))
    }
    const index = Math.max(0, options.findIndex(o => o.value === (raw ? text(p.value) : p.value)))
    return field(label, h('select', {
      ...listeners, disabled, style, 'aria-label': accessible, value: raw ? options[index]?.value : index,
      onChange: (ev: Event) => {
        const el = ev.currentTarget as HTMLSelectElement
        const target = { value: el.value, selectedIndex: el.selectedIndex }
        if (!change) return
        const success = raw ? send(change, ev, { target, currentTarget: target }) : change(options[el.selectedIndex]?.value)
        if (success === false) el.selectedIndex = index
      },
    }, raw ? children : options.map((item, i) => h('option', { value: i }, item.label))))
  }
  if (tag === 'Switch') {
    const toggle = h(Switch, { ...listeners, modelValue: Boolean(p.checked), label: accessible, disabled, 'onUpdate:modelValue': value => change?.(value) })
    return label ? h('label', { class: 'live-between', style }, [label, toggle]) : toggle
  }
  const multiline = tag === 'textarea'
  const radio = tag === 'input' && p.type === 'radio'
  const checkbox = tag === 'Checkbox' || (!multiline && p.type === 'checkbox') || radio
  const slider = tag === 'Slider' || (!multiline && p.type === 'range')
  const numeric = slider || (!multiline && p.type === 'number')
  function update(value: unknown, ev?: Event) {
    // Native tags receive reduced React-style fields. No event, DOM node
    // or owner document can be obtained through a generated event handler.
    if (tag === 'input' || multiline) {
      const target = {
        value: checkbox ? text(p.value ?? 'on') : text((ev?.currentTarget as HTMLInputElement | null)?.value ?? value),
        checked: checkbox && !!value,
        valueAsNumber: numeric ? finite(value) ?? null : null,
      }
      if (change && ev) return send(change, ev, { target, currentTarget: target })
      return change?.({ target, currentTarget: target })
    }
    return change?.(value)
  }
  if (checkbox) {
    const input = h('input', {
      ...listeners, type: radio ? 'radio' : 'checkbox', style, checked: !!p.checked, 'aria-label': accessible, disabled,
      onChange: (ev: Event) => {
        const el = ev.currentTarget as HTMLInputElement
        if (update(el.checked, ev) === false) el.checked = !!p.checked
      },
    })
    return tag === 'input' && !label ? input : h('label', { class: 'live-check' }, [input, label || children])
  }
  const constraints = {
    ...listeners,
    min: finite(p.min), max: finite(p.max), step: p.step === 'any' ? 'any' : finite(p.step),
    disabled, style, 'aria-label': accessible ?? (text(p.placeholder) || undefined),
  }
  const value = text(p.value)
  if (slider) {
    if (Object.hasOwn(p, 'value') && finite(p.value) === undefined) throw new DisplayError('slider')
    const summary = value + text(p.unit)
    return field(label, h('input', {
      ...constraints, type: 'range', value, 'aria-valuetext': summary || undefined,
      onInput: (ev: Event) => {
        const el = ev.currentTarget as HTMLInputElement
        if (!Number.isFinite(el.valueAsNumber) || update(el.valueAsNumber, ev) === false) el.value = value
      },
    }), tag === 'input' ? undefined : summary)
  }
  const entry = {
    ...constraints, rows: multiline ? Math.floor(clamp(p.rows, 1, 12, 3)) : undefined,
    type: multiline ? undefined : numeric ? 'number' : 'text',
    placeholder: text(p.placeholder), spellcheck: false, autocomplete: 'off', maxlength: 4096,
  }
  // A keyboard-only field can commit on Enter or blur. With no bound
  // value, leave its text in the browser across unrelated state updates.
  if (!change && (listeners.onKeydown || listeners.onKeyup || listeners.onBlur || listeners.onFocus)) {
    return field(label, h(multiline ? 'textarea' : 'input', {
      ...entry, disabled: !!p.disabled, ...p.value != null && { value, readonly: true },
    }))
  }
  // Vue's text directive calls its assigner between capture and bubble. Keep
  // the native event local to that dispatch, including compositionend input.
  let editing: Event | undefined
  return field(label, h(Entry, {
    ...entry, multiline,
    modelValue: numeric ? finite(p.value) ?? '' : value,
    onInputCapture: (ev: Event) => { editing = ev },
    onInput: () => { editing = undefined },
    update: (next: unknown) => update(next, editing),
  }))
}
