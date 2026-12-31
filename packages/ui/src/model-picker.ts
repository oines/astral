import { computed, ref, watch } from 'vue'

export type PickerModel = {
  value: string
  label: string
  group: string
  groupLabel: string
  keywords: string
  disabled?: boolean
  shortcut?: boolean
}
export type PickerGroup = { id: string; label: string; hasDetails?: boolean }
type Group = PickerGroup & { models: PickerModel[] }

// A connection can be inspected without changing the saved model. Only
// the active connection can disclose details, and only on another press.
export function useModelPicker(props: { models: PickerModel[]; modelValue: string; groups?: PickerGroup[] }) {
  const search = ref('')
  const browsing = ref('')
  const expanded = ref('')
  const current = computed(() => props.models.find(model => model.value === props.modelValue)?.group)
  const all = computed(() => {
    const result = new Map<string, Group>()
    for (const model of props.models) {
      if (!model.group) continue
      const id = model.group
      if (!result.has(id)) result.set(id, { id, label: model.groupLabel, models: [] })
      result.get(id)!.models.push(model)
    }
    // Connections without selectable models can still expose their balance.
    for (const group of props.groups || []) {
      const item = result.get(group.id)
      if (item) Object.assign(item, group)
      else result.set(group.id, { ...group, models: [] })
    }
    return [...result.values()]
  })
  const shortcuts = computed(() => props.models.filter(model => !model.group))
  const groups = computed(() => {
    const query = search.value.toLocaleLowerCase().trim()
    if (!query) return all.value
    return all.value.flatMap(group => {
      if (group.label.toLocaleLowerCase().includes(query)) return [group]
      const models = group.models.filter(model => (model.label + ' ' + model.keywords).toLocaleLowerCase().includes(query))
      return models.length ? [{ ...group, models }] : []
    })
  })
  const active = computed(() => groups.value.find(group => group.id === browsing.value)
    ?? groups.value.find(group => group.id === current.value)
    ?? groups.value.find(group => group.models.length) ?? groups.value[0])
  const expandedGroup = computed(() => active.value?.id === expanded.value ? active.value : undefined)
  const rows = computed(() => {
    const sizes = all.value.map(group => group.models.length)
    return Math.min(9, Math.max(4, sizes.length, 1 + Math.max(0, ...sizes)))
  })

  function reset() {
    search.value = ''
    browsing.value = ''
    expanded.value = ''
  }
  function browse(id: string) {
    browsing.value = id
    expanded.value = ''
  }
  function activate(group: PickerGroup) {
    if (group.id !== active.value?.id) browse(group.id)
    else if (group.hasDetails) expanded.value = expanded.value ? '' : group.id
  }
  watch(current, () => { browsing.value = '' })
  watch(() => active.value?.hasDetails ? active.value.id : undefined, id => {
    if (expanded.value !== id) expanded.value = ''
  }, { flush: 'sync' })
  return { search, groups, active, current, expanded, expandedGroup, shortcuts, rows, reset, browse, activate }
}

// Page boundaries use the actual button widths. Keep a short last page from
// leaving one level by itself when its neighbour fits beside it.
export function reasoningPages(widths: number[], available: number) {
  const starts = [0]
  let used = 0
  for (const [index, width] of widths.entries()) {
    if (used && used + width > available) {
      starts.push(index)
      used = 0
    }
    used += width
  }
  const last = widths.length - 1
  const previous = starts.at(-2)
  if (previous !== undefined && starts.at(-1) === last && last - previous >= 3 && widths[last - 1]! + widths[last]! <= available) {
    starts[starts.length - 1] = last - 1
  }
  return starts
}
