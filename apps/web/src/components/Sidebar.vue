<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralNavigation } from '../navigation'
import { computed, inject, nextTick, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { Plus, Search, Settings2, Pin, Clock3, Lock, Check, ChevronDown } from '@astral/icons'
import { Button, Modal, Menu, MenuItem, MenuItemIndicator, MenuRadioGroup, MenuRadioItem } from '@astral/ui'
import { useAppStore } from '../stores/app'
import { errorText } from '../lib/api'
import type { Session } from '../lib/types'
import ChannelIcon from './ChannelIcon.vue'
import SidebarUpdateButton from './SidebarUpdateButton.vue'
import { softwareUpdatesKey } from '../composables/useSoftwareUpdates'
import SessionMenu from './SessionMenu.vue'
import SessionAutomations from './SessionAutomations.vue'
import { useSessionTitles } from '../composables/useSessionTitles'
import { indexSessionAutomations, sidebarGroups, visibleSidebarSessions } from '../lib/sidebar-groups'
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
const filtered = computed(() => visibleSidebarSessions(app.sessions).filter(s => s.agent_id === app.activeAgentID && s.title.toLocaleLowerCase().includes(search.value.toLocaleLowerCase())).sort((a, b) => b.updated_at.localeCompare(a.updated_at)))
const rename = ref(false)
const renameTarget = ref<Session>()
const title = ref('')
const renameError = ref('')
const pendingID = ref('')
const actionError = ref('')
const activeTrees = computed(() => activeSessionTreeIDs(app.sessions, app.statuses))
function isActive(session: Session) { return activeTrees.value.has(session.id) }
const automations = computed(() => indexSessionAutomations(app.schedules, app.wakeEndpoints))
const groups = computed(() => sidebarGroups(filtered.value, automations.value, isActive))
function agentName(id: string) { return app.agents.find(a => a.id === id)?.name || t('missing') }
function navigate() { if (window.innerWidth < 760) app.sidebar = false }
function manageBot() { agentMenuOpen.value = false; navigate() }
function selectAgent(id: string) {
  agentMenuOpen.value = false
  if (id === app.activeAgentID) return
  app.activeAgentID = id
  search.value = ''
  void router.push(route.path === nav.schedules ? nav.schedules : nav.home)
}
function beginRename(session: Session) {
  renameTarget.value = session
  title.value = session.title
  renameError.value = ''
  rename.value = true
}
async function focusMenu(id: string) {
  await nextTick()
  document.querySelector<HTMLButtonElement>(`[data-session-menu="${CSS.escape(id)}"]`)?.focus({ preventScroll: true })
}
function renameClosed(event: Event) {
  event.preventDefault()
  if (renameTarget.value) void focusMenu(renameTarget.value.id)
}
async function presentation(session: Session, patch: { title?: string; pinned?: boolean; archived?: boolean; private?: boolean }) {
  if (pendingID.value || (patch.title !== undefined && !patch.title.trim())) return
  const renaming = patch.title !== undefined
  pendingID.value = session.id
  actionError.value = ''
  renameError.value = ''
  try {
    await app.presentation(session.id, patch)
    if (renaming && renameTarget.value?.id === session.id) rename.value = false
    else if (document.activeElement === document.body) await focusMenu(session.id)
  } catch (error) {
    if (renaming) renameError.value = errorText(error)
    else actionError.value = `${session.title}：${errorText(error)}`
  } finally { pendingID.value = '' }
}
</script>
<template>
  <aside
    id="chat-sidebar"
    class="sidebar"
    :aria-label="t('recent')"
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
          >
            <span>{{ agentName(app.activeAgentID) }}</span><ChevronDown aria-hidden="true" />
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
    </div>
    <RouterLink
      :to="nav.home"
      class="button button-ghost new-session"
      @click="navigate"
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
    <div class="search-input">
      <Search /><input
        v-model="search"
        :placeholder="t('search')"
        :aria-label="t('search')"
      >
    </div>
    <nav class="session-list">
      <section
        v-for="group in groups"
        :key="group.title"
      >
        <h2 class="sidebar-section">
          {{ t(group.title) }}
        </h2>
        <div
          v-for="s in group.items"
          :key="s.id"
          class="session-row"
          :class="{ selected: route.params.id === s.id, 'has-automations': automations.has(s.id) }"
          :style="automations.has(s.id) ? { '--session-automation-width': automations.get(s.id)!.timed.length && automations.get(s.id)!.events.length ? '44px' : '24px' } : undefined"
        >
          <RouterLink
            :to="nav.session(s.id)"
            class="session-link"
            :class="{ selected: route.params.id === s.id }"
            :title="`${s.title} · ${agentName(s.agent_id)}`"
            :aria-current="route.params.id === s.id ? 'page' : undefined"
            @click="navigate"
          >
            <ChannelIcon
              v-if="s.channel_platform"
              :platform="s.channel_platform"
            />
            <span class="session-title-accessible">{{ s.title }}</span>
            <span
              class="session-label"
              :class="{ 'is-typing': typing[s.id] }"
              aria-hidden="true"
            >{{ titles[s.id] ?? s.title }}</span>
            <Lock
              v-if="s.private"
              :aria-label="t('privateSession')"
            >
              <title>{{ t('privateSession') }}</title>
            </Lock>
            <span
              v-if="isActive(s)"
              class="running-dot"
              :aria-label="t('running')"
            /><Pin v-else-if="s.pinned && !automations.has(s.id)" />
          </RouterLink>
          <SessionAutomations
            v-if="automations.has(s.id)"
            :items="automations.get(s.id)!"
          />
          <SessionMenu
            :session="s"
            :busy="!!pendingID"
            :running="isActive(s)"
            :automations="automations.get(s.id)"
            @rename="beginRename(s)"
            @navigate="navigate"
            @presentation="presentation(s, $event)"
          />
        </div>
      </section>
      <p
        v-if="!filtered.length"
        class="muted sidebar-empty"
      >
        {{ t(search ? 'noResults' : 'noSessions') }}
      </p>
    </nav>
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
<style>
.sidebar-footer { position: relative; display: grid; grid-template-columns: minmax(0, 1fr) auto; align-items: center; flex-shrink: 0; padding-bottom: max(0px, env(safe-area-inset-bottom) - 10px); }
.sidebar-footer .sidebar-settings { grid-area: 2 / 1; }
.sidebar-agent-menu.popover { width: var(--reka-dropdown-menu-trigger-width); }
.sidebar-agent-menu .menu-item[data-highlighted] { outline: none; background: var(--hover); }
.sidebar-agent-menu .menu-item > svg { flex-shrink: 0; width: 16px; height: 16px; }
.sidebar-agent-name { min-width: 0; overflow: hidden; text-overflow: ellipsis; white-space: nowrap; }
.sidebar-agent-menu .sidebar-agent-separator { width: auto; margin: 4px 9px; border-color: var(--panel-line); }
</style>
