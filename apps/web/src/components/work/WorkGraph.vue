<script setup lang="ts">
import { computed, inject, nextTick, onScopeDispose, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, Menu, MenuItem, MenuSeparator, useDelayedPending } from '@astral/ui'
import { ArrowLeft, Bot, ChevronDown, ChevronRight, Download, Ellipsis, FileText, GitBranch, Maximize2, MessageCircle, Square, Search, Trash2, X } from '@astral/icons'
import { useAppStore } from '../../stores/app'
import { useSurfaceStore } from '../../stores/surface'
import { useWorkGraph } from '../../composables/useWorkGraph'
import { errorText } from '../../lib/api'
import { useWorkAPI, type WorkNode } from '../../lib/work-graph'
import type { WorkPoint } from '../../lib/work-layout'
import { workChat, type WorkLookup } from '../../lib/work-refs'
import WorkCanvas from './WorkCanvas.vue'
import WorkManager from './WorkManager.vue'
import WorkSearch from './WorkSearch.vue'
import WorkTrash from './WorkTrash.vue'

const props = defineProps<{ bot: string; session: string; viewing: boolean; lookup?: string[]; origin?: WorkLookup }>()
const { t } = useI18n()
const app = useAppStore()
const surface = useSurfaceStore()
const chat = inject(workChat)!
const { read } = useWorkAPI(props.bot)
const originScope = { bot: props.bot, session: props.session }
const botName = computed(() => app.agents.find(bot => bot.id === props.bot)?.name || t('work.name'))
const manager = useTemplateRef('manager')
const panel = useTemplateRef('panel')
const canvas = useTemplateRef<InstanceType<typeof WorkCanvas>>('canvas')
const bin = useTemplateRef('bin')
const search = useTemplateRef('search')
const actions = useTemplateRef('actions')
const trash = ref(false)
const searchOpen = ref(false)
const focus = shallowRef<string[]>([])
const selected = shallowRef<string[]>([])
const menu = ref(false)
const position = ref({ left: '0px', top: '0px', height: '0px' })
const graph = useWorkGraph(props.bot, () => props.viewing && app.activeAgentID === props.bot && app.workGraphEnabled, () => trash.value)
const { page, error, loading, displayed } = graph
const pending = useDelayedPending(loading)
const byID = shallowRef(new Map<string, WorkNode>())
const points = shallowRef<WorkPoint[]>([])
watch(page, value => {
  const nodes = trash.value ? [] : value?.nodes || []
  const index = new Map(nodes.map(node => [node.id, node]))
  const prior = byID.value
  byID.value = index
  // Status updates preserve references. Only structural changes wake the worker.
  if (index.size !== prior.size || nodes.some(node => {
    const old = prior.get(node.id)
    return !old || old.refs !== node.refs || old.includes !== node.includes || old.created_at !== node.created_at
  })) {
    points.value = nodes.map(node => ({ id: node.id, refs: node.refs?.filter(id => id.startsWith('w_')) || [], includes: node.includes, time: Date.parse(node.created_at) }))
  }
  if (value && selected.value.some(id => !index.has(id))) selected.value = selected.value.filter(id => index.has(id))
  if (value && focus.value.length && !focus.value.some(id => index.has(id))) focus.value = []
}, { immediate: true, flush: 'sync' })
const selection = computed(() => selected.value.flatMap(id => byID.value.get(id) ?? []))
const current = computed(() => selection.value.length === 1 ? selection.value[0] : undefined)
const branch = computed(() => current.value && canvas.value?.branch(current.value.id))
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
}
function pick(ids: string[], additive: boolean) {
  if (!ids.length && !selected.value.length && focus.value.length) browse()
  else select(ids, additive)
}
function browse(showTrash = false) {
  select([])
  focus.value = []
  searchOpen.value = false
  trash.value = showTrash
  void nextTick(() => panel.value?.focus({ preventScroll: true }))
}
function locate(ids: string[]) {
  searchOpen.value = false
  select([])
  focus.value = ids
  void nextTick(() => panel.value?.focus({ preventScroll: true }))
}
function openSearch() {
  if (trash.value) return bin.value?.focusSearch()
  select([])
  searchOpen.value = true
  void nextTick(() => search.value?.focus())
}
function manage(action: string, ids = selected.value, target = actions.value) {
  if (action === 'delete' || action === 'restore') {
    manager.value?.start(action, ids)
    return
  }
  requestAnimationFrame(() => {
    if (target?.isConnected && displayed.value) manager.value?.start(action, ids, target)
  })
}
function changed(affected: string[], op: string) {
  if (op === 'delete' || op === 'clear') canvas.value?.fade(affected)
  select([])
  if (op === 'clear' || focus.value.some(id => affected.includes(id))) focus.value = []
  void graph.reload(false, (op === 'delete' || op === 'clear') && !matchMedia('(prefers-reduced-motion: reduce)').matches ? 145 : 0)
  if (!trash.value) panel.value?.focus({ preventScroll: true })
}
const lookupError = ref('')
let lookupRequest: AbortController | undefined
function cancelLookup() {
  lookupRequest?.abort()
  lookupError.value = ''
}
onScopeDispose(cancelLookup)
async function original(node: WorkNode, child = false) {
  cancelLookup()
  lookupRequest = new AbortController()
  const { signal } = lookupRequest
  try {
    const details = await read({ ids: node.id, filter: 'active', limit: 1 }, signal)
    const item = details.nodes.find(n => n.id === node.id)
    if (signal.aborted || !displayed.value || !byID.value.has(node.id)) return
    if (!item) throw new Error(t('work.unavailable'))
    if (!child) { chat.original(originScope, item); return }

    if (current.value?.id !== node.id || surface.rootID !== props.session || surface.current?.kind !== 'graph' || surface.current.id !== props.bot) return
    const id = item.child_session_id
    if (!id || id !== node.child_session_id || app.deletedSessions.has(id) || app.deletedSessions.has(item.session_id)) throw new Error(t('work.unavailable'))
    const source = details.sources.find(s => s.kind === 'delegation' && s.work_id === item.id && s.session_id === id)
    const sessionTitle = (sid: string) => app.sessionViews[sid]?.title || app.sessions.find(s => s.id === sid)?.title
    // The same child can accept another task. Only the exact active assignment
    // follows the live tail. A parent tool execution ID never identifies a child entry.
    surface.openSubagent(
      { sessionID: id, parentSessionID: item.session_id, title: sessionTitle(id) || item.title, status: item.status || '' },
      { id: item.session_id, title: sessionTitle(item.session_id) || t('conversation') },
      item.status === 'running' ? 'latest' : { session_id: id, entry_id: source?.entry_id, input_id: item.input_id || source?.input_id },
    )
  } catch (e) { if (!signal.aborted) lookupError.value = errorText(e) }
}
let lastLookup: WorkLookup | string[] | undefined
watch([() => props.lookup, () => props.origin, displayed], async ([ids, origin, visible]) => {
  cancelLookup()
  const target = origin || ids
  if (!visible || target === lastLookup || (!ids?.length && !origin)) return
  browse()
  if (ids?.length && !origin) { lastLookup = ids; locate(ids); return }
  lookupRequest = new AbortController()
  const { signal } = lookupRequest
  try {
    const matches = await read({ filter: 'active', ...origin, limit: 150 }, signal)
    if (signal.aborted) return
    lastLookup = target
    const targets = new Set([...(ids || []), ...matches.nodes.map(n => n.id)])
    if (!targets.size) throw new Error(t('work.missing'))
    locate([...targets])
  } catch (e) { if (!signal.aborted) lookupError.value = errorText(e) }
}, { immediate: true })
function context(id: string, event: MouseEvent | KeyboardEvent) {
  if (!selected.value.includes(id)) select([id])
  const bounds = panel.value!.getBoundingClientRect()
  const node = (event.target as Element).closest<HTMLElement>('.work-node,.work-region')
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
  if (event.defaultPrevented || event.isComposing) return
  const input = (event.target as Element).closest('input,textarea,select,[contenteditable=true],[role=dialog],[role=menu]')
  const mod = event.metaKey || event.ctrlKey
  if (event.key === 'Escape') {
    if (searchOpen.value) searchOpen.value = false
    else if (selected.value.length) select([])
    else if (focus.value.length || trash.value) browse()
    else if (surface.graphFull) surface.graphFull = false
    else return
  } else if (mod && event.key.toLowerCase() === 'f') openSearch()
  else if (input) return
  else if (mod && event.key.toLowerCase() === 'z' && !event.shiftKey && !event.repeat) {
    if (!manager.value?.undo()) return
  } else if (trash.value) return
  else if (mod && event.key === '0') canvas.value?.fit()
  else if (!event.repeat && (event.key === 'Delete' || event.key === 'Backspace') && selection.value.length) manage('delete')
  else return
  event.preventDefault()
  event.stopPropagation()
}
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
    <WorkTrash
      v-if="trash"
      ref="bin"
      :nodes="page?.nodes || []"
      :loading="loading || !!error"
      :full="surface.graphFull"
      :busy="manager?.busy || false"
      @back="browse()"
      @full="surface.graphFull = !surface.graphFull"
      @manage="manage"
    />
    <header
      v-else
      ref="actions"
      class="work-bar"
    >
      <Button
        v-if="focus.length"
        size="small"
        variant="ghost"
        @click="browse()"
      >
        <ArrowLeft />{{ t('work.return') }}
      </Button>
      <span
        class="work-spacer muted work-count"
        role="status"
      >
        {{ selected.length > 1 ? t('work.selectedCount', selected.length) : '' }}
      </span>
      <Button
        class="work-search-toggle"
        size="icon"
        variant="ghost"
        :aria-label="t('work.search')"
        :title="t('work.search')"
        :aria-pressed="searchOpen"
        @click="searchOpen ? searchOpen = false : openSearch()"
      >
        <Search />
      </Button>
      <Menu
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
          :disabled="!byID.size"
          @select="canvas?.fit()"
        >
          <Square />{{ t('work.fit') }}
        </MenuItem>
        <MenuItem
          v-if="canvas?.hasFolds"
          class="menu-item"
          @select="canvas?.expandAll()"
        >
          <ChevronDown />{{ t('work.expandAll') }}
        </MenuItem>
        <MenuSeparator class="separator" />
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
          :disabled="!byID.size"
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
    <WorkSearch
      v-if="displayed && searchOpen && !trash"
      ref="search"
      :bot="bot"
      :nodes="byID"
      :region="id => canvas?.regionTitle(id)"
      @locate="locate([$event])"
      @close="searchOpen = false; panel?.focus({ preventScroll: true })"
    />
    <WorkManager
      v-if="displayed"
      ref="manager"
      :bot="bot"
      :bot-name="botName"
      :total="page?.nodes.length || 0"
      :revision="page?.revision || 0"
      @change="changed"
    />
    <div
      v-if="error || lookupError"
      class="work-error popover row"
      role="alert"
    >
      <p class="text-danger">
        {{ error || lookupError }}
      </p>
      <Button
        size="small"
        @click="error ? graph.reload() : cancelLookup()"
      >
        {{ t(error ? 'retry' : 'cancel') }}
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
    <div
      v-if="!trash"
      class="work-body"
    >
      <WorkCanvas
        v-if="page"
        ref="canvas"
        :bot="bot"
        :session="session"
        :points="points"
        :nodes="byID"
        :selected="selected"
        :focus="focus"
        @select="pick"
        @menu="context"
        @original="original"
        @watch-agents="graph.visibleAgents.value = $event"
      />
      <div
        v-if="page && !byID.size"
        class="work-empty"
      >
        <GitBranch />
        <strong>{{ t('work.start') }}</strong>
        <span>{{ t('work.startHint') }}</span>
      </div>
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
          @select="original(current)"
        >
          <FileText />{{ t('work.original') }}
        </MenuItem>
        <MenuItem
          v-if="current?.child_session_id"
          class="menu-item"
          @select="original(current, true)"
        >
          <Bot />{{ t('work.execution') }}
        </MenuItem>
        <MenuItem
          v-if="current"
          class="menu-item"
          @select="locate([current.id])"
        >
          <GitBranch />{{ t('work.related') }}
        </MenuItem>
        <MenuItem
          v-if="current && branch?.hasChildren"
          class="menu-item"
          @select="canvas?.toggleFold(current.id)"
        >
          <ChevronDown v-if="branch.folded" /><ChevronRight v-else />
          {{ t(branch.folded ? 'work.unfold' : 'work.fold') }}
        </MenuItem>
        <MenuSeparator class="separator" />
        <MenuItem
          class="menu-item text-danger"
          @select="manage('delete')"
        >
          <Trash2 />{{ t('work.delete') }}
        </MenuItem>
      </template>
    </Menu>
  </section>
</template>
<style scoped>
.work-graph { min-height: 0; min-width: 0; flex: 1; display: flex; flex-direction: column; position: relative; background: var(--bg); container: work / inline-size; outline: none; }
.work-bar { display: flex; align-items: center; gap: 4px; padding: 6px 10px; font-size: 13px; height: 46px; flex: none; }
.work-bar :deep(.button-icon) { color: var(--muted); }
.work-bar :deep(.button-icon:hover), .work-bar :deep(.button-icon[aria-expanded=true]) { color: var(--ink); }
.work-spacer { flex: 1; }
.work-count { padding-inline: 6px; white-space: nowrap; font-variant-numeric: tabular-nums; }
.work-body { display: flex; position: relative; min-height: 0; flex: 1; overflow: hidden; }
.work-context { position: absolute; width: 0; opacity: 0; padding: 0; pointer-events: none; border: 0; }
.work-empty { position: absolute; inset: 0; display: flex; justify-content: center; align-items: center; flex-direction: column; pointer-events: none; user-select: none; color: var(--muted); gap: 6px; text-align: center; font-size: 13px; }
.work-empty svg { width: 24px; height: 24px; margin-bottom: 6px; color: var(--subtle); }
.work-empty strong { font-weight: 500; color: var(--ink); font-size: 15px; }
.work-empty span { max-width: min(85%, 18em); text-wrap: balance; }
.work-loading { position: absolute; z-index: 1; top: 58px; left: 16px; }
.work-error { position: absolute; inset: 54px 12px auto; margin: auto; width: fit-content; max-width: calc(100% - 24px); padding: 8px 12px; font-size: 13px; z-index: 4; }
@container work (max-width: 400px) {
  .work-bar { padding-inline: 6px; }
}
</style>
