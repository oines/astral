<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralNavigation } from '../navigation'
import { computed, inject, nextTick, ref, shallowRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Plus, Search, Settings2, Clock3, Check, ChevronDown, FolderOpen, Pin } from '@astral/icons'
import { Button, ConfirmPopover, Modal, Menu, MenuItem, MenuItemIndicator, MenuRadioGroup, MenuRadioItem } from '@astral/ui'
import { useAppStore } from '../stores/app'
import { errorText } from '../lib/api'
import type { Session } from '../lib/types'
import SidebarChatIcon from './SidebarChatIcon.vue'
import SidebarActivity from './SidebarActivity.vue'
import SidebarGroupEditor from './SidebarGroupEditor.vue'
import SidebarSections from './SidebarSections.vue'
import SidebarGroupHeader from './SidebarGroupHeader.vue'
import ScheduleHistory from './ScheduleHistory.vue'
import SidebarTaskRow from './SidebarTaskRow.vue'
import SidebarSessionRow from './SidebarSessionRow.vue'
import type { Schedule } from '../lib/schedules'
import { useSidebarLayout } from '../composables/useSidebarLayout'
import { useSidebarDrag, type DropTransaction } from '../composables/useSidebarDrag'
import SidebarUpdateButton from './SidebarUpdateButton.vue'
import { softwareUpdatesKey } from '../composables/useSoftwareUpdates'
import { useSessionTitles } from '../composables/useSessionTitles'
import { groupKey, indexSessionAutomations, sidebarGroups, type SessionGroup, type SessionPatch, type SidebarItem, type SidebarSection } from '../lib/sidebar-groups'
import { activeSessionTreeIDs } from '../lib/session-tree-activity'
const { features, settings } = useAstralHost()
const nav = useAstralNavigation()
const app = useAppStore()
const updates = inject(softwareUpdatesKey, null)
const { titles, typing } = useSessionTitles(() => app.data ? app.sessions : undefined)
const route = useRoute()
const router = useRouter()
const { t } = useI18n()
const search = ref('')
const agentMenuOpen = ref(false)
const rename = ref(false)
const renameTarget = ref<Session>()
const title = ref('')
const renameError = ref('')
const pendingID = ref('')
const actionError = ref('')
const activeTrees = computed(() => activeSessionTreeIDs(app.sessions, app.statuses))
const automations = computed(() => indexSessionAutomations(app.schedules, app.wakeEndpoints))
const directory = computed(() => app.sessions.filter(s => s.agent_id === app.activeAgentID))
const taskTargets = computed(() => {
  const targets = new Map<string, string>()
  const ids = new Set(directory.value.filter(s => !s.subagent_parent_id && !s.deletion).map(s => s.id))
  for (const task of app.schedules) {
    const id = task.session_mode === 'new' ? task.last_session_id : task.session_id
    if (id && ids.has(id)) targets.set(task.id, id)
  }
  return targets
})
const groups = computed(() => app.sessionGroups.filter(group => group.agent_id === app.activeAgentID))
const groupsByID = computed(() => new Map(groups.value.map(group => [group.id, group])))
const query = computed(() => search.value.trim().toLocaleLowerCase())
const preferences = useSidebarLayout(() => app.activeAgentID)
const { layout, pinTask, collapse } = preferences
const rowLimits = ref(new Map<string, number>())
const resultLimits = ref(new Map<string, number>())
const limits = computed(() => query.value ? resultLimits.value : rowLimits.value)
const searchClosed = ref(new Set<string>())
const sections = computed(() => sidebarGroups(directory.value, {
  groups: app.activeAgentID ? groups.value : undefined, tasks: app.schedules.filter(task => task.agent_id === app.activeAgentID), layout: layout.value,
  query: query.value, chatTitles: app.chatTitles,
}))
const editor = shallowRef<{ group?: SessionGroup; session?: Session }>()
const history = shallowRef<Schedule>()
const confirmation = shallowRef<{ anchor: HTMLElement; title: string; hint: string; label: string; deleting?: boolean; cancel?: () => void; action: () => Promise<void> }>()
const confirmError = ref('')
const confirming = ref(false)
const drag = useSidebarDrag(sections, preferences, move, session => { editor.value = { session } }, (id, count) => {
  if (count > limit(id)) rowLimits.value.set(id, count)
})
const { dragging, shortcuts, hint, pending: placing } = drag
const canDrag = computed(() => !query.value && !pendingID.value && !confirmation.value)
const collapsed = computed(() => {
  if (query.value) return searchClosed.value
  const result = new Set(layout.value.collapsed)
  if (drag.temporary.value) result.delete(drag.temporary.value)
  if (drag.temporary.value.startsWith('group:')) result.delete('sidebarGroups')
  return result
})
watch([query, () => app.sidebar], () => drag.end())
watch(query, () => { searchClosed.value.clear(); resultLimits.value.clear() })
watch(() => app.activeAgentID, () => {
  editor.value = history.value = confirmation.value = undefined
  actionError.value = search.value = ''
  rename.value = false
  drag.end()
  rowLimits.value.clear()
})
function taskID(row: SidebarItem) { return row.task ? taskTargets.value.get(row.id) : row.id }
function active(row: SidebarItem) { return activeTrees.value.has(taskID(row) ?? '') }
function sectionActive(section: SidebarSection) {
  return section.folders ? section.folders.some(folder => folder.items.some(active)) : section.items.some(active)
}
// Keep the live directory searchable without mounting thousands of row menus.
function limit(id: string) {
  return limits.value.get(id) ?? (id === 'recent' && !query.value ? 10 : 40)
}
function toggle(id: string) {
  if (!query.value) collapse(id, !collapsed.value.has(id))
  else if (!searchClosed.value.delete(id)) searchClosed.value.add(id)
}
const agentName = computed(() => app.agents.find(a => a.id === app.activeAgentID)?.name || t('missing'))
function navigate() { if (typeof window !== 'undefined' && window.innerWidth < 760) app.sidebar = false }
function manageBot() { agentMenuOpen.value = false; navigate() }
function selectAgent(id: string) {
  agentMenuOpen.value = false
  if (id === app.activeAgentID) return
  app.activeAgentID = id
  void router.push(route.path === nav.schedules ? nav.schedules : nav.home)
}
function newSession(group?: SessionGroup) {
  app.newSessionGroupID = group?.id ?? ''
  if (group) {
    collapse('sidebarGroups', false)
    collapse(groupKey(group.id), false)
  }
  search.value = ''
  navigate()
  void router.push(nav.home)
}
function beginRename(session: Session) {
  renameTarget.value = session
  title.value = session.title
  renameError.value = ''
  rename.value = true
}
function sessionMenu(id: string) {
  return document.querySelector<HTMLButtonElement>(`[data-session-menu="${CSS.escape(id)}"]`)
}
async function focusMenu(id: string) {
  await nextTick()
  sessionMenu(id)?.focus({ preventScroll: true })
}
function renameClosed(event: Event) {
  event.preventDefault()
  if (renameTarget.value) void focusMenu(renameTarget.value.id)
}
async function presentation(session: Session, patch: SessionPatch, drop?: DropTransaction) {
  if (pendingID.value || (patch.title !== undefined && !patch.title.trim())) return
  const renaming = patch.title !== undefined
  pendingID.value = session.id
  actionError.value = ''
  renameError.value = ''
  try {
    await app.presentation(session.id, patch)
    if (app.activeAgentID !== session.agent_id) return
    drop?.done()
    if (renaming && renameTarget.value?.id === session.id) rename.value = false
    else if (!drop && document.activeElement === document.body) await focusMenu(session.id)
  } catch (error) {
    if (session.agent_id !== app.activeAgentID) return
    if (renaming) renameError.value = errorText(error)
    else if (confirming.value) throw error
    else {
      drop?.cancel()
      actionError.value = session.title + ' · ' + errorText(error)
    }
  } finally { pendingID.value = '' }
}
function created(id: string) {
  const session = editor.value?.session
  search.value = ''
  collapse('sidebarGroups', false)
  if (session) void presentation(session, { group_id: id, pinned: false })
  nextTick(() => {
    document.querySelector<HTMLElement>(`[data-section-toggle="${CSS.escape(groupKey(id))}"]`)?.scrollIntoView({ block: 'nearest' })
  })
}
function move(session: Session, patch: SessionPatch, drop?: DropTransaction) {
  const action = () => presentation(session, patch, drop)
  const target = patch.group_id && groupsByID.value.get(patch.group_id)
  const source = session.group_id && groupsByID.value.get(session.group_id)
  if (patch.group_id !== undefined && patch.group_id !== session.group_id &&
    (target && target.instructions || source && source.instructions)) {
    const anchor = drop?.anchor ?? sessionMenu(session.id)
    if (!anchor) return
    confirmError.value = ''
    confirmation.value = {
      anchor, action, cancel: drop?.cancel, label: t('sidebarMoveConfirm'),
      title: target ? t('sidebarMoveTitle', { name: session.title, group: target.name }) : t('sidebarRemoveTitle', { name: session.title }),
      hint: target && target.instructions ? t('sidebarMoveHint', { group: target.name }) : t('sidebarStopInstructions'),
    }
  } else void action()
}
function deleteGroup(group: SessionGroup) {
  const anchor = document.querySelector<HTMLElement>(`[data-group-menu="${CSS.escape(groupKey(group.id))}"]`)
  if (!anchor) return
  confirmError.value = ''
  confirmation.value = {
    anchor, deleting: true, title: t('sidebarDeleteTitle', { name: group.name }), hint: t('sidebarDeleteHint'),
    label: t('sidebarDeleteGroup'), action: () => app.deleteSessionGroup(group.id, group.revision),
  }
}
function cancelConfirmation() {
  confirmation.value?.cancel?.()
  confirmation.value = undefined
}
async function confirmAction() {
  if (confirming.value || !confirmation.value) return
  confirming.value = true
  confirmError.value = ''
  try {
    await confirmation.value.action()
    confirmation.value = undefined
  } catch (e) { confirmError.value = errorText(e) }
  finally { confirming.value = false }
}
function backgroundMenu(event: MouseEvent) {
  if (!app.activeAgentID || (event.target as HTMLElement).closest('button, a, input, [role="menu"], .popover, .modal-content')) return
  event.preventDefault()
  editor.value = {}
}
</script>
<template>
  <aside
    id="chat-sidebar"
    class="sidebar"
    :class="{ 'sidebar-dragging': dragging && !placing }"
    :aria-label="t('sidebarNav')"
    @contextmenu="backgroundMenu"
  >
    <div class="sidebar-heading">
      <Menu
        v-if="app.agents.length"
        v-model:open="agentMenuOpen"
        class="sidebar-agent-menu"
        :label="t('agent')"
        :side-offset="6"
      >
        <template #trigger>
          <button
            type="button"
            class="sidebar-agent select-trigger"
            :aria-label="t('agent')"
            :title="agentName"
          >
            <span>{{ agentName }}</span><ChevronDown aria-hidden="true" />
          </button>
        </template>
        <MenuRadioGroup
          :model-value="app.activeAgentID"
          @update:model-value="selectAgent(String($event))"
        >
          <MenuRadioItem
            v-for="agent in app.agents"
            :key="agent.id"
            :value="agent.id"
            :text-value="agent.name"
            class="menu-item"
          >
            <span class="sidebar-agent-name">{{ agent.name }}</span>
            <MenuItemIndicator as-child>
              <Check aria-hidden="true" />
            </MenuItemIndicator>
          </MenuRadioItem>
        </MenuRadioGroup>
        <hr
          v-if="settings.includes('agents')"
          class="separator sidebar-agent-separator"
        >
        <MenuItem
          v-if="settings.includes('agents')"
          as-child
        >
          <RouterLink
            class="menu-item"
            :to="{ path: nav.settings('agents'), query: { agent: app.activeAgentID } }"
            @click="manageBot"
          >
            <Settings2 aria-hidden="true" />{{ t('manageBot') }}
          </RouterLink>
        </MenuItem>
      </Menu>
      <SidebarActivity
        v-if="activeTrees.size && app.agents.length > 1"
        :current-agent="app.activeAgentID"
        :sessions="app.sessions"
        :agents="app.agents"
        :active="activeTrees"
        @open="app.activeAgentID = $event; navigate()"
      />
    </div>
    <RouterLink
      :to="nav.home"
      class="button button-ghost new-session"
      @click.exact="app.newSessionGroupID = ''; search = ''; navigate()"
    >
      <Plus />{{ t('newSession') }}<kbd>⌘ N</kbd>
    </RouterLink>
    <RouterLink
      v-if="features.schedules || features.wakeEndpoints"
      :to="nav.schedules"
      class="button button-ghost new-session"
      :class="{ selected: route.path === nav.schedules }"
      :aria-current="route.path === nav.schedules ? 'page' : undefined"
      @click="navigate"
    >
      <Clock3 />{{ t('schedules') }}
    </RouterLink>
    <div
      v-if="shortcuts.length"
      class="sidebar-drop-shortcuts"
      aria-hidden="true"
    >
      <div
        v-for="shortcut in shortcuts"
        :key="shortcut.id"
        :data-drop-action="shortcut.id"
      >
        <Pin v-if="shortcut.id === 'pinned' || shortcut.id === 'unpin-task'" />
        <span class="session-label">{{ shortcut.label }}</span>
      </div>
    </div>
    <label
      v-show="!shortcuts.length"
      class="search-input"
    >
      <Search /><input
        v-model="search"
        type="search"
        :placeholder="t('search')"
        :aria-label="t('search')"
        @keydown.esc.stop="search = ''"
      >
    </label>
    <nav
      class="session-list"
      :class="{ 'sidebar-sortable': canDrag }"
      @dragstart.prevent
      @contextmenu.capture="dragging && $event.stopPropagation()"
    >
      <SidebarSections
        :sections="sections"
        :collapsed="collapsed"
        :blocked="drag.unavailable.value"
      >
        <template #header="{ section, first, last }">
          <SidebarGroupHeader
            :section="section"
            :expanded="!collapsed.has(section.id)"
            :active="collapsed.has(section.id) && sectionActive(section)"
            :first="first"
            :last="last"
            :searching="!!query"
            @pointerdown="canDrag && drag.press($event, section)"
            @toggle="toggle(section.id)"
            @shift="!query && drag.shift(section, $event)"
            @create="editor = {}"
            @start="newSession(section.group)"
            @edit="editor = { group: section.group }"
            @remove="deleteGroup(section.group!)"
          />
        </template>
        <template #default="{ section }">
          <Button
            v-if="section.group && !section.items.length"
            class="sidebar-folder-start"
            variant="ghost"
            size="small"
            @click="newSession(section.group)"
          >
            {{ t('newSession') }}
          </Button>
          <template
            v-for="row in section.items.slice(0, limit(section.id))"
            :key="row.key"
          >
            <SidebarSessionRow
              v-if="row.session"
              :data-sidebar-item="row.key"
              :session="row.session"
              :title="titles[row.id] ?? row.session.title"
              :typing="typing[row.id]"
              :selected="route.params.id === row.id"
              :section="section.id"
              :agent="agentName"
              :groups="groups"
              :chat-titles="app.chatTitles"
              :busy="!!pendingID"
              :running="active(row)"
              :automations="automations.get(row.id)"
              @pointerdown="canDrag && drag.press($event, section, row)"
              @keydown.alt.up.prevent="!query && drag.shift(section, -1, row)"
              @keydown.alt.down.prevent="!query && drag.shift(section, 1, row)"
              @rename="beginRename(row.session)"
              @navigate="navigate"
              @create-group="editor = { session: row.session }"
              @move="move(row.session, { group_id: $event?.id ?? '', pinned: false })"
              @presentation="presentation(row.session, $event)"
            />
            <SidebarTaskRow
              v-else
              :data-sidebar-item="row.key"
              :task="row.task"
              :target="taskID(row)"
              :running="active(row)"
              :selected="!!taskID(row) && route.params.id === taskID(row)"
              @pointerdown="canDrag && drag.press($event, section, row)"
              @keydown.alt.up.prevent="!query && drag.shift(section, -1, row)"
              @keydown.alt.down.prevent="!query && drag.shift(section, 1, row)"
              @unpin="pinTask(row.id)"
              @navigate="navigate"
              @history="history = row.task"
            />
          </template>
          <Button
            v-if="section.items.length > limit(section.id)"
            class="sidebar-more"
            variant="ghost"
            size="small"
            :aria-label="t('sidebarMoreIn', { group: section.group?.name ?? t(section.id) })"
            @click="limits.set(section.id, limit(section.id) + 40)"
          >
            {{ t('sidebarMore') }}
          </Button>
        </template>
      </SidebarSections>
      <p
        v-if="!sections.length"
        class="muted sidebar-empty"
      >
        {{ t(query ? 'noResults' : 'noSessions') }}
      </p>
    </nav>
    <div
      v-if="dragging && !placing"
      :ref="drag.ghost"
      aria-hidden="true"
      class="sidebar-drag-ghost"
      :style="{ width: dragging.width + 'px' }"
    >
      <div class="sidebar-drag-card">
        <SidebarChatIcon
          v-if="dragging.item?.session?.binding_id"
          :session="dragging.item.session"
        />
        <Clock3 v-else-if="dragging.item?.task" />
        <SidebarChatIcon
          v-else-if="!dragging.item && (dragging.section.id === 'sidebarLinked' || dragging.section.id.startsWith('platform_'))"
          :section="dragging.section"
        />
        <FolderOpen v-else-if="!dragging.item" />
        <span class="session-label">{{ dragging.title }}</span>
        <span
          v-if="!dragging.item"
          class="sidebar-linked-count"
        >{{ dragging.section.folders?.length ?? dragging.section.items.length }}</span>
      </div>
      <div
        v-if="hint"
        class="sidebar-drag-hint"
      >
        {{ hint }}
      </div>
    </div>
    <ScheduleHistory
      v-if="history"
      :task="history"
      @close="history = undefined"
      @navigate="navigate"
    />
    <SidebarGroupEditor
      v-if="editor"
      :group="editor.group"
      :session="editor.session"
      @close="editor = undefined"
      @created="created"
    />
    <ConfirmPopover
      v-if="confirmation"
      open
      :anchor="confirmation.anchor"
      :title="confirmation.title"
      :description="confirmation.hint"
      :confirm-label="confirmation.label"
      :cancel-label="t('cancel')"
      :variant="confirmation.deleting ? 'danger' : 'primary'"
      :busy="confirming"
      :error="confirmError"
      @update:open="!$event && cancelConfirmation()"
      @confirm="confirmAction"
    />
    <p
      v-if="actionError"
      class="sidebar-action-error text-danger"
      role="alert"
    >
      {{ actionError }}
    </p>
    <div
      v-if="settings[0]"
      class="sidebar-footer"
    >
      <RouterLink
        :to="nav.settings(settings[0])"
        class="sidebar-settings"
      >
        <Settings2 />{{ t('settings') }}
      </RouterLink>
      <SidebarUpdateButton
        v-if="updates"
        :updates="updates"
      />
    </div>
    <Modal
      v-model:open="rename"
      :title="t('rename')"
      @close-auto-focus="renameClosed"
    >
      <label class="label">{{ t('name') }}<input
        v-model="title"
        :disabled="!!pendingID"
        @keydown.enter="renameTarget && presentation(renameTarget, { title: title.trim() })"
      ></label>
      <p
        v-if="renameError"
        class="text-danger small"
        role="alert"
      >
        {{ renameError }}
      </p>
      <Button
        variant="primary"
        :busy="!!pendingID"
        :disabled="!title.trim() || !!pendingID"
        @click="renameTarget && presentation(renameTarget, { title: title.trim() })"
      >
        {{ t('save') }}
      </Button>
    </Modal>
  </aside>
</template>
<style src="./sidebar.css"></style>
