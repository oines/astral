<script setup lang="ts">
import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { useAstralNavigation } from '../navigation'
import { computed, ref } from 'vue'
import { useMenuDialog } from '../composables/useMenuDialog'
import { useI18n } from 'vue-i18n'
import { RouterLink } from 'vue-router'
import { Button, Menu, MenuItem, MenuSeparator, MenuPortal, MenuSub, MenuSubContent, MenuSubTrigger } from '@astral/ui'
import { ChevronRight, Clock3, Download, FolderInput, FolderPlus, ListEnd, Ellipsis, FolderOpen, GitBranch, Lock, Pencil, Pin, Zap } from '@astral/icons'
import SessionChatMenu from './SessionChatMenu.vue'
import type { Session } from '../lib/types'
import { previewSessionAutomations, type SessionAutomations, type SessionGroup, type SessionPatch } from '../lib/sidebar-groups'
import { automationLocation } from '../lib/automation-links'
const { features } = useAstralHost()
const connectionConfig = useAstralConnection()
const nav = useAstralNavigation()

const open = defineModel<boolean>('open', { default: false })
const props = defineProps<{ groups?: SessionGroup[]; section?: string; session: Session; busy: boolean; running?: boolean; automations?: SessionAutomations }>()
const emit = defineEmits<{ rename: []; navigate: []; createGroup: []; move: [group?: SessionGroup]; presentation: [patch: SessionPatch] }>()
const { t } = useI18n()
const dialog = useMenuDialog()
const automated = computed(() => props.automations ? previewSessionAutomations(props.automations) : [])
const remaining = computed(() => props.automations ? props.automations.timed.length + props.automations.events.length - automated.value.length : 0)
const navigating = ref(false)
function navigateResource(event: MouseEvent) {
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return
  navigating.value = true
  emit('navigate')
}
function closeAutoFocus(event: Event) {
  dialog.closed(event)
  if (!navigating.value) return
  event.preventDefault()
  navigating.value = false
}
</script>
<template>
  <Menu
    v-model:open="open"
    class="session-menu"
    side="bottom"
    align="start"
    :side-offset="4"
    :label="t('sessionOptionsFor', { name: session.title })"
    @close-auto-focus="closeAutoFocus"
  >
    <template #trigger>
      <Button
        class="session-menu-trigger"
        variant="ghost"
        size="icon"
        :data-session-menu="session.id"
        :aria-label="t('sessionOptionsFor', { name: session.title })"
        :title="t('sessionOptions')"
      >
        <Ellipsis />
      </Button>
    </template>
    <MenuItem
      v-for="entry in automated"
      :key="`${entry.kind}:${entry.id}`"
      as-child
    >
      <RouterLink
        class="menu-item"
        :to="automationLocation(session.agent_id, entry, nav.schedules)"
        @click="navigateResource"
      >
        <Clock3
          v-if="entry.kind === 'schedule'"
          :aria-label="t('scheduleTimedTasks')"
        />
        <Zap
          v-else
          :aria-label="t('wakeEndpoints')"
        />
        <span class="session-automation-title">{{ entry.title }}</span>
      </RouterLink>
    </MenuItem>
    <MenuItem
      v-if="remaining"
      as-child
    >
      <RouterLink
        class="menu-item muted"
        :to="{ path: nav.schedules, query: { agent: session.agent_id } }"
        @click="emit('navigate')"
      >
        {{ t('sessionAutomationsMore', { count: remaining }) }}
      </RouterLink>
    </MenuItem>
    <MenuSeparator
      v-if="automated.length"
      class="separator session-automation-separator"
    />
    <MenuItem
      class="menu-item"
      :disabled="busy"
      @select="dialog.defer(() => emit('rename'))"
    >
      <Pencil />{{ t('rename') }}
    </MenuItem>
    <MenuItem
      class="menu-item"
      :disabled="busy"
      @select="emit('presentation', { private: !session.private })"
    >
      <Lock />{{ t(session.private ? 'makeSessionNonPrivate' : 'makeSessionPrivate') }}
    </MenuItem>
    <MenuItem
      class="menu-item"
      :disabled="busy"
      @select="emit('presentation', { pinned: !session.pinned })"
    >
      <Pin />{{ t(session.pinned ? 'unpin' : 'pin') }}
    </MenuItem>
    <MenuSub>
      <MenuSubTrigger
        class="menu-item sidebar-sub-trigger"
        :disabled="busy"
      >
        <FolderInput /><span>{{ t('sidebarMove') }}</span><ChevronRight />
      </MenuSubTrigger>
      <MenuPortal>
        <MenuSubContent
          class="popover session-menu sidebar-submenu"
          :collision-padding="8"
          :side-offset="4"
        >
          <MenuItem
            v-for="group in groups"
            :key="group.id"
            class="menu-item"
            :disabled="session.group_id === group.id"
            :title="group.name"
            @select="dialog.defer(() => emit('move', group))"
          >
            <FolderOpen /><span>{{ group.name }}</span>
          </MenuItem>
          <MenuItem
            v-if="session.group_id"
            class="menu-item"
            @select="dialog.defer(() => emit('move'))"
          >
            <ListEnd />{{ t('sidebarNoGroup') }}
          </MenuItem>
          <MenuSeparator
            v-if="groups?.length"
            class="separator session-automation-separator"
          />
          <MenuItem
            class="menu-item"
            @select="dialog.defer(() => emit('createGroup'))"
          >
            <FolderPlus />{{ t('sidebarNewGroup') }}
          </MenuItem>
        </MenuSubContent>
      </MenuPortal>
    </MenuSub>
    <SessionChatMenu
      v-if="features.channels"
      :session="session"
    />
    <MenuItem
      v-if="section === 'sidebarHistory'"
      class="menu-item"
      :disabled="busy"
      @select="emit('presentation', { group_id: '' })"
    >
      <ListEnd />{{ t('sidebarRestore') }}
    </MenuItem>
    <MenuItem
      v-if="features.diagnostics"
      as-child
    >
      <a
        class="menu-item"
        :href="connectionConfig.resource(`/api/v1/sessions/${encodeURIComponent(session.id)}/rollout`)"
      ><Download />{{ t('export') }}</a>
    </MenuItem>
    <MenuItem
      v-if="session.parent_session_id"
      as-child
    >
      <RouterLink
        class="menu-item"
        :to="nav.session(session.parent_session_id)"
      >
        <GitBranch />{{ t('source') }}
      </RouterLink>
    </MenuItem>
    <MenuItem
      v-if="!session.binding_id"
      class="menu-item"
      :disabled="busy"
      @select="emit('presentation', { archived: !session.archived })"
    >
      <FolderOpen />{{ t(session.archived ? 'unarchive' : running ? 'stopAndArchive' : 'archive') }}
    </MenuItem>
  </Menu>
</template>
