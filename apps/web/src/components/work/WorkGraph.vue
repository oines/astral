<script setup lang="ts">
import { computed, inject, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { refDebounced } from '@vueuse/core'
import { Button, Menu, MenuItem, MenuSeparator, useDelayedPending } from '@astral/ui'
import { ArrowLeft, Bot, Download, Ellipsis, FileText, Maximize2, MessageCircle, RefreshCw, Search, Trash2, X } from '@astral/icons'
import { useAppStore } from '../../stores/app'
import { useSurfaceStore } from '../../stores/surface'
import { useWorkGraph } from '../../composables/useWorkGraph'
import type { WorkNode, WorkQuery } from '../../lib/work-graph'
import type { WorkPoint } from '../../lib/work-layout'
import { workChat, type WorkLookup } from '../../lib/work-refs'
import WorkCanvas from './WorkCanvas.vue'
import WorkManager from './WorkManager.vue'

const props = defineProps<{ bot: string; session: string; viewing: boolean; lookup?: string[]; origin?: WorkLookup }>()
const { t } = useI18n()
const app = useAppStore()
const surface = useSurfaceStore()
const chat = inject(workChat)!
const originScope = { bot: props.bot, session: props.session }
const botName = computed(() => app.agents.find(bot => bot.id === props.bot)?.name || t('work.name'))
const manager = useTemplateRef('manager')
const panel = useTemplateRef('panel')
const search = useTemplateRef('search')
const actions = useTemplateRef('actions')
const anchor = useTemplateRef('anchor')
const trash = ref(false)
const searchOpen = ref(false)
const query = ref('')
const keyword = refDebounced(query, 180)
const searchTerm = computed(() => query.value && keyword.value.trim() || undefined)
const focus = ref<string[]>([])
const source = ref<WorkLookup>()
const focused = computed(() => !!(source.value || focus.value.length))
const selected = ref<string[]>([])
const menu = ref(false)
const position = ref({ left: '0px', top: '0px', height: '0px' })
const criteria = computed<WorkQuery>(() => {
  if (source.value) return { filter: 'all', ...source.value }
  if (focus.value.length > 1) return { filter: 'all', ids: focus.value.join(',') }
  if (focus.value.length) return { filter: 'all', anchor: focus.value[0] }
  return { filter: trash.value ? 'trash' : 'active', q: searchTerm.value }
})
const graph = useWorkGraph(props.bot, () => props.viewing && app.activeAgentID === props.bot && !!app.data?.work_graph, () => criteria.value)
const { page, error, loading, displayed, previous } = graph
const pending = useDelayedPending(loading)
// The panel is cached across tabs. Eagerly release the prior page's titles
// and lookup tables even while its DOM is hidden.
const byID = shallowRef(new Map<string, WorkNode>())
const points = shallowRef<WorkPoint[]>([])
watch(page, value => {
  const nodes = value?.nodes || []
  const index = new Map(nodes.map(node => [node.id, node]))
  byID.value = index
  points.value = nodes.map(node => ({ id: node.id, refs: node.refs?.filter(id => index.has(id)) || [], time: Date.parse(node.created_at) }))
  selected.value = selected.value.filter(id => index.has(id))
}, { immediate: true, flush: 'sync' })
const selection = computed(() => selected.value.flatMap(id => byID.value.get(id) ?? []))
const current = computed(() => selection.value.length === 1 ? selection.value[0] : undefined)
const execution = computed(() => {
  const node = current.value
  if (!node?.child_session_id) return
  return page.value?.sources.find(s => s.work_id === node.id && s.kind === 'delegation')
    || { session_id: node.child_session_id, input_id: node.input_id }
})
const canQuote = computed(() => chat.writable.value && !trash.value)
function quote() {
  if (canQuote.value) chat.quote(originScope, selection.value.map(({ id, title, session_id }) => ({ id, title, sessionID: session_id })))
}
function select(ids: string[], additive = false) {
  const next = new Set(additive ? selected.value : [])
  for (const id of ids) {
    if (additive && next.has(id)) next.delete(id)
    else if (byID.value.has(id)) next.add(id)
  }
  selected.value = [...next]
  if (!next.size && searchOpen.value) void nextTick(() => search.value?.focus())
}
function browse(showTrash = false) {
  focus.value = []
  source.value = undefined
  trash.value = showTrash
  query.value = ''
  searchOpen.value = false
}
function focusWork(ids: string[], origin?: WorkLookup) {
  browse()
  source.value = origin
  focus.value = ids
}
function openSearch() {
  select([])
  if (focused.value) browse()
  searchOpen.value = true
  void nextTick(() => search.value?.focus())
}
function manage(action: string, target = actions.value) {
  const ids = selection.value.map(node => node.id)
  // Let the menu finish dismissing before revealing a confirmation. Opening
  // both in the same click would pass the outside click to the new popover.
  requestAnimationFrame(() => {
    if (target && displayed.value) manager.value?.start(action, ids, target)
  })
}
function context(id: string, event: MouseEvent | KeyboardEvent) {
  if (!selected.value.includes(id)) select([id])
  const bounds = panel.value!.getBoundingClientRect()
  const node = (event.target as Element).closest<HTMLElement>('.work-node')
  if (!node?.isConnected) return
  node.focus({ preventScroll: true })
  const rect = node.getBoundingClientRect()
  position.value = { left: (rect.left + rect.width / 2 - bounds.left) + 'px', top: (rect.top - bounds.top) + 'px', height: rect.height + 'px' }
  void nextTick(() => { menu.value = true })
}
function guardRelease(event: PointerEvent) {
  // Releasing the right button or a long press must not select the item under it.
  if (event.button !== 0 || event.ctrlKey || event.pointerType === 'touch') event.preventDefault()
}
function key(event: KeyboardEvent) {
  if (event.defaultPrevented) return
  const input = (event.target as Element).closest('input,textarea,select,[contenteditable=true],[role=dialog],[role=menu]')
  if (event.key === 'Escape') {
    if (selected.value.length) select([])
    else if (searchOpen.value) { searchOpen.value = false; query.value = '' }
    else if (focused.value || trash.value) browse()
    else if (surface.graphFull) surface.graphFull = false
    else return
  } else if (!input && (event.metaKey || event.ctrlKey) && event.key.toLowerCase() === 'f') openSearch()
  else if (!input && event.key === 'Delete' && selected.value.length) manage(trash.value ? 'purge' : 'delete')
  else return
  event.preventDefault()
  event.stopPropagation()
}
watch([() => props.lookup, () => props.origin], ([ids, origin]) => {
  if (ids?.length || origin) focusWork(ids || [], origin)
}, { immediate: true })
watch(selection, nodes => { if (!nodes.length) menu.value = false })
watch(() => app.deletedSessions, ids => {
  if (displayed.value && page.value?.nodes.some(node => ids.has(node.session_id))) { page.value = undefined; void graph.reload() }
}, { deep: true })
</script>
<template>
  <section
    ref="panel"
    class="work-graph"
    :aria-label="t('work.name')"
    tabindex="-1"
    @keydown="key"
  >
    <header
      ref="actions"
      class="work-bar"
    >
      <Button
        v-if="focused || trash"
        size="small"
        variant="ghost"
        :aria-label="t('work.return')"
        @click="browse()"
      >
        <ArrowLeft />{{ t(trash ? 'work.trash' : 'work.return') }}
      </Button>
      <input
        v-if="searchOpen"
        ref="search"
        v-model="query"
        type="text"
        inputmode="search"
        :aria-label="t('work.search')"
        :placeholder="t('work.search')"
      >
      <span
        v-else
        class="work-spacer"
      />
      <Button
        size="icon"
        variant="ghost"
        :aria-label="t('work.search')"
        :title="t('work.search')"
        :aria-pressed="searchOpen"
        @click="searchOpen ? (searchOpen = false, query = '') : openSearch()"
      >
        <X v-if="searchOpen" /><Search v-else />
      </Button>
      <Menu
        v-if="!trash"
        class="work-menu"
        :label="t('work.actions')"
        align="end"
        @close-auto-focus.prevent
      >
        <template #trigger>
          <Button
            size="icon"
            variant="ghost"
            :title="t('work.actions')"
            :aria-label="t('work.actions')"
          >
            <Ellipsis />
          </Button>
        </template>
        <MenuItem
          class="menu-item"
          @select="browse(true)"
        >
          <Trash2 />{{ t('work.trash') }}
        </MenuItem>
        <MenuItem
          class="menu-item"
          @select="manage('export')"
        >
          <Download />{{ t('work.export') }}
        </MenuItem>
        <MenuSeparator class="separator" />
        <MenuItem
          class="menu-item text-danger"
          :disabled="!page?.revision"
          @select="manage('clear')"
        >
          <Trash2 />{{ t('work.clear') }}
        </MenuItem>
      </Menu>
      <Button
        size="icon"
        variant="ghost"
        :title="t(surface.graphFull ? 'work.exit' : 'work.full')"
        :aria-label="t(surface.graphFull ? 'work.exit' : 'work.full')"
        @click="surface.graphFull = !surface.graphFull"
      >
        <X v-if="surface.graphFull" /><Maximize2 v-else />
      </Button>
    </header>
    <WorkManager
      v-if="displayed"
      ref="manager"
      :bot="bot"
      :bot-name="botName"
      :revision="page?.revision || 0"
      @change="select([]); graph.reload()"
    />
    <div
      v-if="error"
      class="work-error"
      role="alert"
    >
      <p class="text-danger">
        {{ error }}
      </p><Button
        size="small"
        @click="graph.reload()"
      >
        {{ t('retry') }}
      </Button>
    </div>
    <div
      v-if="pending"
      class="work-loading"
      role="status"
      :aria-label="t('loading')"
    >
      <span class="spinner" />
    </div>
    <div class="work-body">
      <WorkCanvas
        v-if="page"
        :points="points"
        :nodes="byID"
        :selected="selected"
        :focus="focus"
        @select="select"
        @focus="!trash && focusWork([$event])"
        @menu="context"
      />
      <p
        v-if="page && !byID.size"
        class="work-empty"
      >
        {{ t(query || focused ? 'work.none' : trash ? 'work.emptyTrash' : 'work.empty') }}
      </p>
    </div>
    <Menu
      v-if="selection.length"
      v-model:open="menu"
      class="work-menu"
      :label="t('common.more')"
      align="center"
      :side-offset="8"
      @pointerup.capture="guardRelease"
      @close-auto-focus.prevent
    >
      <template #trigger>
        <button
          ref="anchor"
          type="button"
          tabindex="-1"
          aria-hidden="true"
          class="work-context"
          :style="position"
          :aria-label="t('common.more')"
        />
      </template>
      <template v-if="!trash">
        <MenuItem
          v-if="canQuote"
          class="menu-item"
          @select="quote"
        >
          <MessageCircle />{{ t('work.quote') }}
        </MenuItem>
        <MenuItem
          v-if="current"
          class="menu-item"
          @select="chat.original(originScope, current)"
        >
          <FileText />{{ t('work.original') }}
        </MenuItem>
        <MenuItem
          v-if="execution"
          class="menu-item"
          @select="chat.original(originScope, execution)"
        >
          <Bot />{{ t('work.execution') }}
        </MenuItem>
        <MenuSeparator class="separator" />
        <MenuItem
          class="menu-item text-danger"
          @select="manage('delete', anchor)"
        >
          <Trash2 />{{ t('work.delete') }}
        </MenuItem>
      </template>
      <template v-else>
        <MenuItem
          class="menu-item"
          @select="manage('restore')"
        >
          <RefreshCw />{{ t('work.restore') }}
        </MenuItem>
        <MenuItem
          class="menu-item text-danger"
          @select="manage('purge', anchor)"
        >
          <Trash2 />{{ t('work.purge') }}
        </MenuItem>
      </template>
    </Menu>
    <div
      v-if="previous || page?.next_cursor"
      class="work-actions"
    >
      <span class="muted work-spacer">{{ t('work.partial') }}</span>
      <Button
        size="small"
        variant="ghost"
        :disabled="loading || !previous"
        @click="select([]); graph.newer()"
      >
        {{ t('work.prev') }}
      </Button>
      <Button
        size="small"
        variant="ghost"
        :disabled="loading || !page?.next_cursor"
        @click="select([]); graph.older()"
      >
        {{ t('work.next') }}
      </Button>
    </div>
  </section>
</template>
<style scoped>
.work-graph { min-height: 0; min-width: 0; flex: 1; display: flex; flex-direction: column; position: relative; background: var(--bg); container: work / inline-size; }
.work-bar, .work-actions, .work-error { display: flex; flex-wrap: wrap; align-items: center; gap: 4px; padding: 6px 10px; font-size: 13px; }
.work-bar { height: 46px; flex: none; flex-wrap: nowrap; }
.work-bar :deep(.button-icon) { color: var(--muted); }
.work-bar :deep(.button-icon:hover), .work-bar :deep(.button-icon[aria-expanded=true]) { color: var(--ink); }
@media (max-width: 480px) {
  .work-bar { padding-inline: 6px; }
}
.work-bar input { min-width: 0; flex: 1; font-size: 13px; }
.work-spacer { flex: 1; }
.work-body { display: flex; position: relative; min-height: 0; flex: 1; overflow: hidden; }
.work-actions { border-top: 1px solid var(--line); }
.work-context { position: absolute; width: 0; opacity: 0; padding: 0; pointer-events: none; border: 0; }
.work-empty { position: absolute; inset: 0; display: grid; place-items: center; pointer-events: none; user-select: none; color: var(--muted); font-size: 13px; }
.work-loading { position: absolute; z-index: 1; top: 58px; left: 16px; }
</style>
