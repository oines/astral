import { h, vModelText, withDirectives, type FunctionalComponent, type VNodeChild } from 'vue'
import { Button, Switch } from '@astral/ui'
import { finite, handler, record, text, type Props, type Reserve } from '../renderer/values'

function choices(input: unknown, reserve: Reserve) {
  if (!Array.isArray(input)) return []
  if (input.length > 128) throw new RangeError('Too many options')
  reserve(input.length)
  return input.map((option: unknown) => {
    const parts = record(option)
    const value: unknown = parts.value ?? option
    const label = text(parts.label ?? value)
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

// Keep Vue's IME and numeric editing semantics. Updating an input's raw
// value prop from the stream would overwrite composition and trailing zeros.
const Entry: FunctionalComponent<Props> = ({ modelValue, ...input }) =>
  withDirectives(h('input', input), [[vModelText, modelValue]])

export function control(tag: string, p: Props, children: VNodeChild[], reserve: Reserve): VNodeChild {
  const label = text(p.label)
  const accessible = text(p['aria-label']) || label || undefined
  const change = handler(p.onChange) ?? handler(p.onInput)
  const disabled = !!p.disabled || !change
  if (tag === 'Button' || tag === 'button') {
    const click = handler(p.onClick)
    const variant = p.variant === 'primary' || p.variant === 'ghost' ? p.variant : 'secondary'
    return h(Button, { variant, size: 'small', disabled: !!p.disabled || !click, 'aria-label': accessible, onClick: () => click?.() },
      () => children.length ? children : label)
  }
  if (tag === 'Tabs' || tag === 'Select') {
    const options = choices(p.options, reserve)
    if (tag === 'Tabs') {
      const useIndex = typeof p.value !== 'string'
      const selected = useIndex ? p.value ?? 0 : p.value
      return h('div', { class: 'live-tabs', role: 'group', 'aria-label': accessible }, options.map((item, i) => {
        const value = useIndex ? i : item.value
        return h(Button, {
          key: i, size: 'small', variant: 'ghost', 'aria-pressed': selected === value,
          disabled, onClick: () => change?.(value),
        }, () => item.label)
      }))
    }
    const index = options.findIndex(o => o.value === p.value)
    return field(label, h('select', {
      disabled, 'aria-label': accessible, value: index < 0 ? 0 : index,
      onChange: (ev: Event) => change?.(options[(ev.currentTarget as HTMLSelectElement).selectedIndex]?.value),
    }, options.map((item, i) => h('option', { value: i }, item.label))))
  }
  if (tag === 'Switch') {
    const toggle = h(Switch, { modelValue: Boolean(p.checked), label: accessible, disabled, 'onUpdate:modelValue': value => change?.(value) })
    return label ? h('label', { class: 'live-between' }, [label, toggle]) : toggle
  }
  const checkbox = tag === 'Checkbox' || p.type === 'checkbox'
  const slider = tag === 'Slider' || p.type === 'range'
  const numeric = slider || p.type === 'number'
  function update(value: string | number | boolean) {
    // JSX input tags get React-style fields, built-in controls pass the value.
    // Neither exposes the native event, the target node or the document.
    if (tag === 'input') {
      const target = { value: checkbox ? 'on' : text(value), checked: checkbox && !!value, valueAsNumber: numeric ? finite(value) ?? null : null }
      change?.({ target, currentTarget: target })
    } else {
      change?.(value)
    }
  }
  if (checkbox) {
    const input = h('input', {
      type: 'checkbox', checked: !!p.checked, 'aria-label': accessible, disabled,
      onChange: (ev: Event) => update((ev.currentTarget as HTMLInputElement).checked),
    })
    return h('label', { class: 'live-check' }, [input, label || children])
  }
  const constraints = {
    min: finite(p.min), max: finite(p.max), step: p.step === 'any' ? 'any' : finite(p.step),
    disabled, 'aria-label': accessible ?? (text(p.placeholder) || undefined),
  }
  const value = text(p.value)
  if (slider) {
    const summary = value + text(p.unit)
    return field(label, h('input', {
      ...constraints, type: 'range', value, 'aria-valuetext': summary || undefined,
      onInput: (ev: Event) => update((ev.currentTarget as HTMLInputElement).valueAsNumber),
    }), summary)
  }
  return field(label, h(Entry, {
    ...constraints, type: numeric ? 'number' : 'text', key: numeric ? 'number' : 'text',
    modelValue: numeric ? finite(p.value) ?? '' : value, 'onUpdate:modelValue': update,
    placeholder: text(p.placeholder), spellcheck: false, autocomplete: 'off', maxlength: 4096,
  }))
}
