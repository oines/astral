<script setup lang="ts">
import { computed, nextTick, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useNow } from '@vueuse/core'
import { useVirtualizer } from '@tanstack/vue-virtual'
import { ArrowLeft, ChevronRight, Circle, Ellipsis, GitBranch, Maximize2, RefreshCw, Search, Square, Trash2, X } from '@astral/icons'
import { Button, Menu, MenuItem, MenuSeparator } from '@astral/ui'
import { useAppStore } from '../../stores/app'
import { workAge, type WorkNode } from '../../lib/work-graph'
import { messageCalendarDay } from '../../lib/message-time'
import { trashGroups, trashRows, trashSelection, type TrashRow } from '../../lib/work-trash'

const props = defineProps<{ nodes: WorkNode[]; loading: boolean; full: boolean; busy: boolean }>()
const emit = defineEmits<{
  back: []
  full: []
  manage: [op: 'restore' | 'purge' | 'empty_trash', ids: string[], anchor: HTMLElement]
}>()
const { t, locale } = useI18n()
const app = useAppStore()
const list = useTemplateRef('list')
const search = useTemplateRef('search')
const bar = useTemplateRef('bar')
const searching = ref(false)
const query = ref('')
const expanded = ref(new Set<string>())
const selected = shallowRef(new Set<string>())
let anchor: string | undefined
const menu = shallowRef<{ row: TrashRow; button: HTMLElement; context: boolean }>()
const clock = useNow({ interval: 60000 })
const today = computed(() => messageCalendarDay(clock.value, app.displayTimezone).day)
const groups = computed(() => trashGroups(props.nodes))
const rows = computed(() => trashRows(groups.value, expanded.value, query.value, today.value, app.displayTimezone))
const blocked = computed(() => props.busy || props.loading)

// Keep full titles readable, even on a narrow side panel. The virtualizer
// measures wrapped lines and only mounts the rows near the viewport.
const virtual = useVirtualizer<HTMLDivElement, HTMLElement>(computed(() => {
  const data = rows.value
  return {
    count: data.length,
    getScrollElement: () => list.value,
    getItemKey: (i: number) => data[i]!.key,
    estimateSize: (i: number) => (data[i]!.member ? 40 : 60) + (data[i]!.heading ? 48 : 0),
    overscan: 5,
  }
}))
function measure(el: unknown) {
  virtual.value.measureElement(el instanceof HTMLElement ? el : null)
}
const visible = computed(() => virtual.value.getVirtualItems().map(({ index, start }) => {
  const row = rows.value[index]!
  const count = selected.value.size ? row.nodes.reduce((n, item) => n + Number(selected.value.has(item.id)), 0) : 0
  const age = row.member ? '' : workAge(row.date, locale.value, app.displayTimezone, clock.value)
  const batch = row.nodes.length > 1
  return {
    row, index, start, batch,
    title: row.label ? t('work.' + row.label, { title: row.title }) : row.title,
    size: batch ? t('work.trashNodes', row.nodes.length) : '', age,
    checked: count === row.nodes.length, partial: count > 0 && count < row.nodes.length,
  }
}))

function clearSelection() {
  selected.value = new Set()
  anchor = undefined
}
function focusSearch() {
  clearSelection()
  searching.value = true
  void nextTick(() => { search.value?.focus(); search.value?.select() })
}
defineExpose({ focusSearch })
function closeSearch() {
  query.value = ''
  searching.value = false
  void nextTick(() => bar.value?.querySelector<HTMLButtonElement>('.trash-search')?.focus())
}
watch(query, () => {
  clearSelection()
  if (list.value) list.value.scrollTop = 0
})
watch(groups, items => {
  menu.value = undefined
  // Restoring the focused row (or the entire selection) removes its button.
  const current = document.activeElement
  if (current && (list.value?.contains(current) || bar.value?.contains(current))) {
    void nextTick(() => {
      if (!current.isConnected && document.activeElement === document.body) list.value?.focus({ preventScroll: true })
    })
  }
  if (!items.length && !props.loading && searching.value) closeSearch()
  if (selected.value.size) {
    const remaining = new Set(props.nodes.map(n => n.id))
    selected.value = new Set([...selected.value].filter(id => remaining.has(id)))
  }
  if (expanded.value.size) {
    const present = new Set(items.map(g => g.key))
    for (const key of expanded.value) if (!present.has(key)) expanded.value.delete(key)
  }
})
function choose(index: number, range = false) {
  const row = rows.value[index]!
  selected.value = trashSelection(selected.value, rows.value, index, range ? anchor : undefined)
  if (!range || !anchor) anchor = row.key
  if (!selected.value.size) anchor = undefined
}
function activate(index: number, row: TrashRow, event: MouseEvent) {
  if (event.ctrlKey || event.metaKey || event.shiftKey || row.nodes.length === 1) {
    choose(index, event.shiftKey)
  } else if (expanded.value.has(row.key)) expanded.value.delete(row.key)
  else expanded.value.add(row.key)
}
function element(index: number, selector: string) {
  return list.value?.querySelector<HTMLElement>(`[data-index="${index}"] ${selector}`)
}
function openMenu(index: number, row: TrashRow, context = false) {
  if (selected.value.size) return
  const button = element(index, '.trash-more')
  if (button) menu.value = { row, button, context }
}
function closeMenu() {
  const button = menu.value?.button
  menu.value = undefined
  void nextTick(() => {
    if (button?.isConnected) button.focus({ preventScroll: true })
    else list.value?.focus({ preventScroll: true })
  })
}
function menuAction(op: 'restore' | 'purge' | 'choose') {
  const active = menu.value
  if (!active) return
  const ids = active.row.nodes.map(node => node.id)
  if (op === 'choose') {
    anchor = active.row.key
    selected.value = new Set(ids)
  }
  else if (!blocked.value) emit('manage', op, ids, active.button)
}
function keyboard(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing) return
  if (event.key === 'Escape') {
    if (selected.value.size) clearSelection()
    else if (searching.value) closeSearch()
    else return
  } else if (event.target === search.value) return
  else if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'a') {
    selected.value = new Set(rows.value.flatMap(row => row.member ? [] : row.nodes.map(n => n.id)))
  } else if (!event.repeat && selected.value.size && !blocked.value && ['Delete', 'Backspace'].includes(event.key)) {
    const target = bar.value?.querySelector<HTMLElement>('.trash-purge')
    if (target) emit('manage', 'purge', [...selected.value], target)
  } else if (event.key === 'ArrowUp' || event.key === 'ArrowDown') {
    const current = (event.target as HTMLElement).closest<HTMLElement>('[data-index]')
    if (!current) return
    const next = Number(current.dataset.index) + (event.key === 'ArrowUp' ? -1 : 1)
    if (!rows.value[next]) return
    virtual.value.scrollToIndex(next, { align: 'auto' })
    requestAnimationFrame(() => element(next, '.trash-name')?.focus({ preventScroll: true }))
  } else return
  event.preventDefault()
}
</script>

<template>
  <div
    class="work-trash"
    :class="{ choosing: !!selected.size }"
    @keydown="keyboard"
  >
    <header
      ref="bar"
      class="trash-bar"
    >
      <template v-if="selected.size">
        <Button
          size="icon"
          variant="ghost"
          :aria-label="t('work.trashCancel')"
          @click="clearSelection"
        >
          <X />
        </Button>
        <span
          class="muted trash-count"
          role="status"
        >{{ t('work.trashSelected', selected.size) }}</span>
        <Button
          size="small"
          variant="ghost"
          :disabled="blocked"
          @click="emit('manage', 'restore', [...selected], $event.currentTarget as HTMLElement)"
        >
          {{ t('work.restore') }}
        </Button>
        <Button
          size="small"
          variant="ghost"
          class="trash-purge text-danger"
          :aria-label="t('work.purge')"
          :title="t('work.purge')"
          :disabled="blocked"
          @click="emit('manage', 'purge', [...selected], $event.currentTarget as HTMLElement)"
        >
          <Trash2 /><span>{{ t('work.purge') }}</span>
        </Button>
      </template>
      <template v-else>
        <Button
          size="small"
          variant="ghost"
          class="trash-back"
          :aria-label="t('work.return')"
          :title="t('work.return')"
          @click="emit('back')"
        >
          <ArrowLeft /><span>{{ t('work.trash') }}</span>
        </Button>
        <input
          v-if="searching"
          ref="search"
          v-model="query"
          type="text"
          inputmode="search"
          :aria-label="t('work.search')"
          :placeholder="t('work.trashSearch')"
        >
        <span
          v-else
          class="trash-count"
        />
        <Button
          v-if="searching || nodes.length"
          size="icon"
          variant="ghost"
          class="trash-search"
          :aria-label="t('work.search')"
          :title="t('work.trashSearch')"
          :aria-pressed="searching"
          @click="searching ? closeSearch() : focusSearch()"
        >
          <X v-if="searching" /><Search v-else />
        </Button>
        <Button
          v-if="nodes.length"
          size="small"
          variant="ghost"
          class="trash-empty-action"
          :aria-label="t('work.emptyTrashAction')"
          :title="t('work.emptyTrashAction')"
          :disabled="blocked"
          @click="emit('manage', 'empty_trash', [], $event.currentTarget as HTMLElement)"
        >
          {{ t('work.trashEmptyAction') }}
        </Button>
        <Button
          variant="ghost"
          size="icon"
          :aria-label="t(full ? 'work.exit' : 'work.full')"
          :title="t(full ? 'work.exit' : 'work.full')"
          @click="emit('full')"
        >
          <X v-if="full" /><Maximize2 v-else />
        </Button>
      </template>
    </header>
    <div
      ref="list"
      class="trash-scroll"
      role="region"
      :aria-label="t('work.trash')"
      tabindex="0"
    >
      <div
        v-if="rows.length"
        class="trash-content"
        :style="{ height: virtual.getTotalSize() + 'px' }"
      >
        <div
          v-for="{ row, index, start, batch, title, size, age, checked, partial } in visible"
          :key="row.key"
          :ref="measure"
          :data-index="index"
          class="trash-item"
          :style="{ transform: 'translateY(' + start + 'px)' }"
        >
          <h2 v-if="row.heading">
            {{ t('work.' + row.heading) }}
          </h2>
          <div
            class="trash-row"
            :class="{ member: row.member, divided: !row.heading && !row.member }"
            @contextmenu.prevent="openMenu(index, row, true)"
            @keydown.shift.f10.prevent="openMenu(index, row, true)"
            @keydown.context-menu.prevent="openMenu(index, row, true)"
          >
            <label class="trash-select">
              <input
                type="checkbox"
                :aria-label="t('work.trashSelect', { title })"
                :checked="checked"
                :indeterminate="partial"
                @click="choose(index, $event.shiftKey)"
              >
              <GitBranch v-if="batch" />
              <Circle v-else />
            </label>
            <button
              class="trash-name"
              :aria-label="title"
              :aria-expanded="batch ? expanded.has(row.key) : undefined"
              @click="activate(index, row, $event)"
            >
              <span>{{ title }}<ChevronRight v-if="batch" /></span>
              <small v-if="size || age">
                <span v-if="size">{{ size }}</span>
                <time
                  v-if="age"
                  :datetime="row.date"
                >{{ age }}</time>
              </small>
            </button>
            <template v-if="!selected.size">
              <Button
                size="small"
                variant="ghost"
                class="trash-restore"
                :disabled="blocked"
                @click="emit('manage', 'restore', row.nodes.map(n => n.id), $event.currentTarget as HTMLElement)"
              >
                {{ t('work.restore') }}
              </Button>
              <Button
                size="icon"
                variant="ghost"
                class="trash-more"
                aria-haspopup="menu"
                :aria-expanded="menu?.row.key === row.key"
                :aria-label="t('common.more')"
                :title="t('common.more')"
                @click="openMenu(index, row)"
                @keydown.down.stop.prevent="openMenu(index, row)"
              >
                <Ellipsis />
              </Button>
            </template>
          </div>
        </div>
      </div>
      <div
        v-else-if="!loading"
        class="trash-empty muted"
      >
        <Search v-if="nodes.length" />
        <Trash2 v-else />
        {{ t(nodes.length ? 'work.none' : 'work.emptyTrash') }}
      </div>
    </div>
    <!-- Anchor one shared menu to the active button. Scrolling should not
         create a dropdown and portal per virtual row. -->
    <Menu
      v-if="menu"
      class="work-menu"
      :label="t('common.more')"
      :reference="menu.button"
      open
      align="end"
      @update:open="!$event && closeMenu()"
    >
      <template #trigger>
        <button
          type="button"
          hidden
          :aria-label="t('common.more')"
        />
      </template>
      <MenuItem
        v-if="menu.context"
        class="menu-item"
        :disabled="blocked"
        @select="menuAction('restore')"
      >
        <RefreshCw />{{ t('work.restore') }}
      </MenuItem>
      <MenuItem
        class="menu-item"
        @select="menuAction('choose')"
      >
        <Square />{{ t('work.trashChoose') }}
      </MenuItem>
      <MenuSeparator class="separator" />
      <MenuItem
        class="menu-item text-danger"
        :disabled="blocked"
        @select="menuAction('purge')"
      >
        <Trash2 />{{ t('work.purge') }}
      </MenuItem>
    </Menu>
  </div>
</template>

<style scoped>
.work-trash { flex: 1; display: flex; flex-direction: column; min-width: 0; min-height: 0; background: var(--bg); container: trash / inline-size; }
.trash-bar { display: flex; gap: 4px; align-items: center; min-height: 46px; padding: 6px 10px; }
.trash-bar input, .trash-count { flex: 1; min-width: 0; }
.trash-count { line-height: 16px; text-wrap: balance; }
.trash-bar .button-icon, .trash-more, .trash-select { color: var(--muted); }
.trash-bar .button-icon:hover, .trash-more:hover { color: var(--ink); }
.trash-purge svg { display: none; }
.trash-scroll { flex: 1; min-height: 0; overflow: auto; overscroll-behavior: contain; overflow-anchor: none; outline-offset: -2px; padding: 0 var(--settings-page-padding) var(--settings-page-padding); }
.trash-content { position: relative; max-width: calc(var(--settings-content-width) - 2 * var(--settings-page-padding)); margin: auto; }
.trash-item { position: absolute; width: 100%; top: 0; left: 0; }
.trash-item h2 { padding-top: var(--settings-group-gap); margin-bottom: 4px; font-size: 13px; line-height: 20px; font-weight: 500; color: var(--muted); }
.trash-item:first-child[data-index="0"] h2 { padding-top: var(--settings-row-padding); }
.trash-row { display: flex; position: relative; align-items: center; gap: 4px; padding-block: var(--settings-list-row-padding); min-height: var(--settings-list-row-min-height); }
.trash-row.divided { border-top: 1px solid var(--panel-line); }
.trash-select, .trash-name { border-radius: var(--radius-control); }
.trash-select { width: var(--control-icon-size); height: var(--control-icon-size); flex-shrink: 0; display: grid; place-items: center; margin-left: -8px; cursor: pointer; }
.trash-select :is(input,svg) { grid-area: 1/1; }
.trash-select svg { pointer-events: none; }
.trash-select input { opacity: 0; }
.trash-select input:indeterminate { background: var(--control-active); border-color: var(--control-active); }
.trash-select input:indeterminate::after { content: ''; width: 8px; height: 1.5px; background: var(--control-on-active); }
.trash-select input:focus-visible, .trash-select:hover input, .choosing .trash-select input { opacity: 1; }
.trash-select input:focus-visible + svg, .trash-select:hover svg, .choosing .trash-select svg { visibility: hidden; }
.trash-select svg.lucide-circle { width: 13px; height: 13px; }
.trash-name { flex: 1; min-width: 0; text-align: start; min-height: var(--control-icon-size); }
.trash-name > span { display: flex; width: fit-content; max-width: 100%; align-items: center; gap: 4px; font-size: 14px; font-weight: 500; line-height: 20px; overflow-wrap: anywhere; text-wrap: balance; }
.trash-name svg { width: 14px; height: 14px; color: var(--muted); transition: transform var(--motion-fast) var(--ease-out); }
.trash-name[aria-expanded=true] svg { transform: rotate(90deg); }
.trash-name small { display: flex; flex-wrap: wrap; column-gap: 12px; overflow: hidden; color: var(--muted); margin-top: 2px; font-size: 12px; line-height: 16px; white-space: nowrap; }
.trash-name small span + time::before { content: '·'; display: inline-block; width: 12px; margin-left: -12px; text-align: center; }
.trash-row.member { min-height: 40px; padding-block: 3px; padding-left: 24px; }
.trash-row.member .trash-name > span { font-size: 13px; font-weight: 400; }
.trash-row.member .trash-select svg { width: 8px; height: 8px; }
@media (hover: hover) and (pointer: fine) {
  .trash-row.member:not(:hover,:focus-within,:has(.trash-more[aria-expanded=true])) :is(.trash-more,.trash-restore) { opacity: 0; }
}
.trash-row:has(.trash-name:hover) .trash-name { color: var(--accent); }
.trash-empty { display: flex; flex-direction: column; align-items: center; justify-content: center; gap: 10px; height: 100%; }
.trash-empty svg { width: 24px; height: 24px; color: var(--subtle); }
@container trash (max-width: 480px) {
  .trash-scroll { padding-inline: var(--settings-group-padding); }
  .trash-bar { padding-inline: 6px; }
  .trash-bar:has(input) .trash-back span { display: none; }
}
@container trash (max-width: 390px) {
  .trash-purge svg { display: block; }
  .trash-purge span { display: none; }
}
@container trash (max-width: 340px) {
  .trash-row, .trash-bar { gap: 0; }
  .trash-row .button-small, .trash-bar .button-small { padding-inline: 7px; }
}
</style>
