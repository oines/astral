import { computed } from 'vue'
import { useStorage } from '@vueuse/core'
import { useStorageKey } from '../host'
import type { SidebarLayout } from '../lib/sidebar-groups'

export function useSidebarLayout(agentID: () => string) {
  const key = useStorageKey()
  const layout = useStorage<SidebarLayout>(
    computed(() => key('astral:sidebar-layout:' + agentID())), {},
    undefined, { writeDefaults: false, deep: false, flush: 'sync' },
  )
  const pinnedTasks = computed(() => new Set(layout.value.tasks))
  function pinTask(id: string) {
    const tasks = new Set(layout.value.tasks)
    if (!tasks.delete(id)) tasks.add(id)
    layout.value = { ...layout.value, tasks: [...tasks] }
  }
  function collapse(id: string, closed: boolean) {
    const collapsed = new Set(layout.value.collapsed)
    if (collapsed.has(id) === closed) return
    if (closed) collapsed.add(id)
    else collapsed.delete(id)
    layout.value = { ...layout.value, collapsed: [...collapsed] }
  }
  function order(id: string, rows: string[]) {
    layout.value = { ...layout.value, orders: { ...layout.value.orders, [id]: rows } }
  }
  return { layout, pinnedTasks, pinTask, collapse, order }
}
