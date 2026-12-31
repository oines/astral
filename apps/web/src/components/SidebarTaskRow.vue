<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMenuDialog } from '../composables/useMenuDialog'
import { useI18n } from 'vue-i18n'
import { Menu, MenuItem, Button } from '@astral/ui'
import { Clock3, Ellipsis, History, Pencil, PinOff } from '@astral/icons'
import type { Schedule } from '../lib/schedules'
import { automationLocation } from '../lib/automation-links'
import { useAstralNavigation } from '../navigation'

const props = defineProps<{ task: Schedule; target?: string; selected: boolean; running: boolean }>()
defineEmits<{ unpin: []; navigate: []; history: [] }>()
const { t } = useI18n()
const dialog = useMenuDialog()
const nav = useAstralNavigation()
const open = ref(false)
const edit = computed(() => automationLocation(props.task.agent_id, { id: props.task.id, kind: 'schedule' }, nav.schedules))
</script>

<template>
  <div
    class="session-row"
    :class="{ selected }"
    @contextmenu.prevent.stop="open = true"
    @keydown.shift.f10.prevent="open = true"
  >
    <RouterLink
      class="session-link"
      :class="{ selected }"
      :title="task.title"
      :aria-current="selected ? 'page' : undefined"
      :to="target ? nav.session(target) : edit"
      draggable="false"
      @click="$emit('navigate')"
    >
      <span
        class="sidebar-touch-drag"
        aria-hidden="true"
      />
      <Clock3 class="sidebar-task-icon" />
      <span class="session-label">{{ task.title }}</span>
      <span
        v-if="running"
        class="running-dot"
        role="img"
        :aria-label="t('running')"
      />
    </RouterLink>
    <Menu
      v-model:open="open"
      class="session-menu"
      :label="task.title"
      :side-offset="4"
      @close-auto-focus="dialog.closed"
    >
      <template #trigger>
        <Button
          class="session-menu-trigger"
          variant="ghost"
          size="icon"
          :aria-label="t('sessionOptionsFor', { name: task.title })"
        >
          <Ellipsis />
        </Button>
      </template>
      <MenuItem
        v-if="task.session_mode === 'new'"
        class="menu-item"
        @select="dialog.defer(() => $emit('history'))"
      >
        <History />{{ t('sidebarPastIssues') }}
      </MenuItem>
      <MenuItem as-child>
        <RouterLink
          class="menu-item"
          :to="edit"
          @click="$emit('navigate')"
        >
          <Pencil />{{ t('scheduleEdit') }}
        </RouterLink>
      </MenuItem>
      <MenuItem
        class="menu-item"
        @select="$emit('unpin')"
      >
        <PinOff />{{ t('sidebarTaskUnpin') }}
      </MenuItem>
    </Menu>
  </div>
</template>
