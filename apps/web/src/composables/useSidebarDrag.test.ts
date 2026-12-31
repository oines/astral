import { afterEach, describe, expect, it, vi } from 'vitest'
import { computed, effectScope, shallowRef } from 'vue'
import { sidebarGroups, type SidebarLayout } from '../lib/sidebar-groups'
import type { Session } from '../lib/types'
import { useSidebarDrag } from './useSidebarDrag'

vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue', async original => ({ ...await original<typeof import('vue')>(), onBeforeUnmount: vi.fn() }))

let scope: ReturnType<typeof effectScope>
afterEach(() => scope.stop())

function setup() {
  const groups = ['a', 'b'].map(id => ({ id, name: id, revision: 1, agent_id: 'bot' }))
  const chat: Session = {
    id: 's', agent_id: 'bot', title: 'Test', source: 'web', pinned: false, archived: false,
    revision: 1, created_at: '', updated_at: '',
  }
  const layout = shallowRef<SidebarLayout>({ sections: ['group:b', 'recent', 'group:a'] })
  const preferences = { layout, collapse: vi.fn(), order: vi.fn(), pinTask: vi.fn(), pinnedTasks: computed(() => new Set<string>()) }
  const sections = computed(() => sidebarGroups([chat], { groups, layout: layout.value }))
  scope = effectScope()
  const drag = scope.run(() => useSidebarDrag(sections, preferences, vi.fn(), vi.fn(), vi.fn()))!
  return { drag, layout, sections }
}

describe('sidebar section and folder sorting', () => {
  it('retains a legacy folder order when the parent moves, then moves folders only among their siblings', () => {
    const { drag, sections, layout } = setup()
    drag.shift(sections.value[0]!, 1)
    expect(layout.value.sections).toEqual(['recent', 'sidebarGroups'])
    const parent = sections.value[1]!
    expect(parent.folders?.map(folder => folder.id)).toEqual(['group:b', 'group:a'])
    drag.shift(parent.folders![0]!, -1)
    expect(layout.value.folders).toEqual(['group:b', 'group:a'])
    drag.shift(parent.folders![1]!, -1)
    expect(layout.value.folders).toEqual(['group:a', 'group:b'])
    expect(layout.value.sections).toEqual(['recent', 'sidebarGroups'])
  })

  it('offers a new group shortcut only for sessions and leaves the parent available for hovering', () => {
    const { drag, sections } = setup()
    const section = sections.value[1]!
    drag.dragging.value = { section, width: 100, title: 'Recent' }
    expect(drag.shortcuts.value).toEqual([])
    drag.dragging.value = { section, item: section.items[0], width: 100, title: 'Test' }
    expect(drag.shortcuts.value.map(entry => entry.id)).toEqual(['pinned', 'new-group'])
    expect(drag.unavailable.value.has('sidebarGroups')).toBe(false)
  })
})
