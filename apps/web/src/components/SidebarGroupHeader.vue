<script setup lang="ts">
import { ref } from 'vue'
import { useMenuDialog } from '../composables/useMenuDialog'
import { useI18n } from 'vue-i18n'
import { Button, Menu, MenuItem } from '@astral/ui'
import { ArrowUp, ArrowDown, ChevronRight, Ellipsis, Folder, FolderOpen, Pencil, Plus, SquarePen, Trash2 } from '@astral/icons'
import type { SidebarSection } from '../lib/sidebar-groups'
import SidebarChatIcon from './SidebarChatIcon.vue'

const props = defineProps<{ section: SidebarSection; expanded: boolean; active: boolean; first: boolean; last: boolean; searching: boolean }>()
const emit = defineEmits<{ toggle: []; create: []; start: []; edit: []; remove: []; shift: [delta: number] }>()
const { t } = useI18n()
const dialog = useMenuDialog()
const menu = ref(false)
function contextMenu() {
  if (props.section.folders) emit('create')
  else menu.value = true
}
</script>

<template>
  <div
    class="sidebar-heading-row"
    :class="{ 'sidebar-folder': section.group }"
    @contextmenu.prevent.stop="contextMenu"
    @keydown.shift.f10.prevent="contextMenu"
  >
    <component
      :is="section.group ? 'h3' : 'h2'"
      class="sidebar-section"
    >
      <button
        class="sidebar-group-toggle"
        :aria-expanded="section.folders?.length === 0 ? undefined : expanded"
        :title="section.folders?.length === 0 ? t('sidebarNewGroup') : section.group?.name"
        :data-section-toggle="section.id"
        @click="section.folders?.length === 0 ? emit('create') : emit('toggle')"
        @keydown.alt.up.prevent="$emit('shift', -1)"
        @keydown.alt.down.prevent="$emit('shift', 1)"
      >
        <span
          v-if="section.group"
          class="sidebar-folder-icon"
          aria-hidden="true"
        >
          <Folder />
          <FolderOpen />
        </span>
        <span class="session-label">{{ section.group?.name ?? t(section.id) }}</span>
        <ChevronRight
          v-if="!section.group && section.folders?.length !== 0"
          class="sidebar-chevron"
          aria-hidden="true"
        />
        <SidebarChatIcon
          v-if="!expanded && (section.id === 'sidebarLinked' || section.id.startsWith('platform_'))"
          :section="section"
        />
        <span
          v-if="!expanded && active"
          class="running-dot"
          role="img"
          :aria-label="t('running')"
        />
      </button>
    </component>
    <Button
      v-if="section.folders"
      class="sidebar-heading-action sidebar-add-group"
      variant="ghost"
      size="icon"
      :title="t('sidebarNewGroup')"
      :aria-label="t('sidebarNewGroup')"
      @click="$emit('create')"
    >
      <Plus />
    </Button>
    <Menu
      v-else-if="section.group || !searching && !(first && last)"
      v-model:open="menu"
      class="session-menu"
      :label="t('sidebarGroupOptions', { name: section.group?.name ?? t(section.id) })"
      :side-offset="4"
      @close-auto-focus="dialog.closed"
    >
      <template #trigger>
        <Button
          class="sidebar-heading-action"
          :data-group-menu="section.id"
          variant="ghost"
          size="icon"
          :aria-label="t('sidebarGroupOptions', { name: section.group?.name ?? t(section.id) })"
        >
          <Ellipsis />
        </Button>
      </template>
      <MenuItem
        v-if="section.group"
        class="menu-item"
        @select="dialog.defer(() => $emit('edit'))"
      >
        <Pencil />{{ t('sidebarEditGroup') }}
      </MenuItem>
      <MenuItem
        v-if="!first && !searching"
        class="menu-item"
        @select="$emit('shift', -1)"
      >
        <ArrowUp />{{ t('sidebarUp') }}
      </MenuItem>
      <MenuItem
        v-if="!last && !searching"
        class="menu-item"
        @select="$emit('shift', 1)"
      >
        <ArrowDown />{{ t('sidebarDown') }}
      </MenuItem>
      <MenuItem
        v-if="section.group"
        class="menu-item text-danger"
        @select="dialog.defer(() => $emit('remove'))"
      >
        <Trash2 />{{ t('sidebarDeleteGroup') }}
      </MenuItem>
    </Menu>
    <Button
      v-if="section.group"
      class="sidebar-heading-action sidebar-new-in"
      variant="ghost"
      size="icon"
      :title="t('sidebarNewIn', { name: section.group.name })"
      :aria-label="t('sidebarNewIn', { name: section.group.name })"
      @click="$emit('start')"
    >
      <SquarePen />
    </Button>
  </div>
</template>
