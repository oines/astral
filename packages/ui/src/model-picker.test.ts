import { describe, expect, it } from 'vitest'
import { nextTick, reactive } from 'vue'
import { reasoningPages, useModelPicker } from './model-picker'

function picker() {
  const props = reactive({
    modelValue: 'work',
    models: [
      { value: '', label: 'Follow session', group: '', groupLabel: '', keywords: '', shortcut: true },
      { value: 'home', label: 'GPT', group: 'personal', groupLabel: 'Codex personal', keywords: 'gpt-latest' },
      { value: 'work', label: 'GPT', group: 'team', groupLabel: 'Codex work', keywords: 'gpt-standard' },
      { value: 'mini', label: 'Mini', group: 'team', groupLabel: 'Codex work', keywords: 'gpt-mini' },
    ],
    groups: [{ id: 'unused', label: 'DeepSeek', hasDetails: true }, { id: 'team', label: 'Codex office', hasDetails: true }, { id: 'personal', label: 'Codex personal', hasDetails: true }],
  })
  return { ...useModelPicker(props), props }
}

describe('shared model picker', () => {
  it('browses on the first press and toggles on repeat without committing a model', () => {
    const p = picker()
    const [personal, team, unused] = p.groups.value
    expect(p.groups.value.map(group => group.id)).toEqual(['personal', 'team', 'unused'])
    expect(p.active.value?.models.map(model => model.value)).toEqual(['work', 'mini'])
    p.activate(team!)
    expect(p.expanded.value).toBe('team')
    p.activate(unused!)
    expect(p.active.value?.id).toBe('unused')
    expect(p.expanded.value).toBe('')
    p.activate(unused!)
    expect(p.expandedGroup.value?.label).toBe('DeepSeek')
    p.activate(unused!)
    expect(p.expanded.value).toBe('')
    p.activate(personal!)
    expect(p.active.value?.id).toBe('personal')
    expect(p.expanded.value).toBe('')
    expect(p.props.modelValue).toBe('work')
    p.reset()
    expect(p.active.value?.id).toBe('team')
  })

  it('does not open an empty disclosure when unavailable, arriving or removed', () => {
    const p = picker()
    p.props.groups[1]!.hasDetails = false
    p.activate(p.active.value!)
    expect(p.expanded.value).toBe('')
    p.props.groups[1]!.hasDetails = true
    expect(p.expanded.value).toBe('')
    p.activate(p.active.value!)
    expect(p.expanded.value).toBe('team')
    p.props.groups[1]!.hasDetails = false
    expect(p.expanded.value).toBe('')
  })

  it('moves through accounts by keyboard without disclosing or changing the model', () => {
    const p = picker()
    p.activate(p.active.value!)
    p.browse('personal')
    expect(p.active.value?.id).toBe('personal')
    expect(p.expanded.value).toBe('')
    p.activate(p.active.value!)
    expect(p.expanded.value).toBe('personal')
    p.browse('team')
    expect(p.expanded.value).toBe('')
    expect(p.props.modelValue).toBe('work')
  })

  it('searches saved connection names, display names and raw model IDs without hiding shortcuts', async () => {
    const p = picker()
    const height = p.rows.value
    p.search.value = ' OFFICE '
    expect(p.active.value?.models).toHaveLength(2)
    p.search.value = 'MINI'
    expect(p.active.value?.models[0]?.value).toBe('mini')
    p.search.value = 'gpt-LATEST'
    expect(p.active.value?.id).toBe('personal')
    p.activate(p.active.value!)
    p.search.value = 'missing'
    await nextTick()
    expect(p.expanded.value).toBe('')
    expect(p.groups.value).toHaveLength(0)
    expect(p.shortcuts.value.map(item => item.value)).toEqual([''])
    expect(p.rows.value).toBe(height)
    p.reset()
    expect(p.active.value?.id).toBe('team')
  })

  it('preserves the inspected account across updates and drops it after deletion', async () => {
    const p = picker()
    p.browse('unused')
    p.activate(p.active.value!)
    p.props.groups[0]!.label = 'Renamed'
    await nextTick()
    expect(p.expandedGroup.value?.label).toBe('Renamed')
    p.props.groups.shift()
    await nextTick()
    expect(p.expanded.value).toBe('')
    p.browse('team')
    p.props.modelValue = 'home'
    await nextTick()
    expect(p.active.value?.id).toBe('personal')
  })
})

describe('one-line reasoning choices', () => {
  it('keeps whole choices together and avoids a final page of one when possible', () => {
    expect(reasoningPages([35, 62, 40, 44], 185)).toEqual([0])
    expect(reasoningPages([35, 62, 40, 44, 51], 185)).toEqual([0, 3])
    expect(reasoningPages([46, 120, 36, 57, 66], 157)).toEqual([0, 1, 3])
  })

  it('fits every page at each width without dropping, repeating or splitting levels', () => {
    const sizes = [45, 34, 62, 40, 44, 56, 88, 120, 80]
    for (let width = 120; width <= 440; width++) {
      const pages = reasoningPages(sizes, width)
      expect(pages[0]).toBe(0)
      for (const [index, start] of pages.entries()) {
        const row = sizes.slice(start, pages[index + 1])
        expect(row.length).toBeGreaterThan(0)
        expect(row.reduce((sum, n) => sum + n, 0)).toBeLessThanOrEqual(width)
      }
    }
  })
})
