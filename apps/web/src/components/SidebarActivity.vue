<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { Button, Menu, MenuItem } from '@astral/ui'
import { Activity } from '@astral/icons'
import type { Session } from '../lib/types'
import { useAstralNavigation } from '../navigation'

const props = defineProps<{ currentAgent: string; active: Set<string>; sessions: Session[]; agents: { id: string; name: string }[] }>()
defineEmits<{ open: [id: string] }>()
const { t } = useI18n()
const nav = useAstralNavigation()
const activity = computed(() => {
  const byAgent = new Map(props.agents.map(agent => [agent.id, { agent, sessions: [] as Session[] }]))
  let count = 0
  for (const s of props.sessions) {
    if (s.agent_id === props.currentAgent || s.subagent_parent_id || !props.active.has(s.id)) continue
    const group = byAgent.get(s.agent_id)
    if (!group) continue
    group.sessions.push(s)
    count++
  }
  return { groups: Array.from(byAgent.values()).filter(group => group.sessions.length), count }
})
</script>
<template>
  <Menu
    v-if="activity.count"
    class="session-menu sidebar-activity"
    :label="t('sidebarActivity')"
    align="end"
    :side-offset="4"
  >
    <template #trigger>
      <Button
        class="sidebar-activity-toggle"
        variant="ghost"
        :aria-label="t('sidebarActivity') + ' ' + activity.count"
        :title="t('sidebarActivity')"
      >
        <Activity aria-hidden="true" />
        <span class="sidebar-count">{{ activity.count }}</span>
      </Button>
    </template>
    <template
      v-for="{ agent, sessions: rows } in activity.groups"
      :key="agent.id"
    >
      <div class="popover-label">
        {{ agent.name }}
      </div>
      <MenuItem
        v-for="session in rows"
        :key="session.id"
        as-child
      >
        <RouterLink
          class="menu-item"
          :to="nav.session(session.id)"
          :title="session.title"
          @click.exact="$emit('open', agent.id)"
        >
          <span class="session-label">{{ session.title }}</span>
          <span class="running-dot" />
        </RouterLink>
      </MenuItem>
    </template>
  </Menu>
</template>
