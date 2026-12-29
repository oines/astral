<script setup lang="ts">
import { computed } from 'vue'
import { useI18n } from 'vue-i18n'
import { FolderOpen, Monitor } from '@astral/icons'
import { useAppStore } from '../../stores/app'
import { useSurfaceStore } from '../../stores/surface'
import type { Computer } from '../../lib/types'

const props = defineProps<{ session: string }>()
const app = useAppStore()
const surface = useSurfaceStore()
const { t } = useI18n()
const available = computed(() => {
  const bot = app.agents.find(bot => bot.id === app.activeAgentID)
  return app.computers.filter(c => !c.revoked && (c.temporary
    ? c.owner_agent_id === bot?.id && c.owner_session_id === props.session
    : bot?.allowed_computers.includes(c.id)))
})
function open(computer: Computer) {
  const session = app.sessionViews[props.session]
  const path = session?.computer_id === computer.id ? session.cwd : computer.initial_cwd || computer.home || computer.root
  surface.open({ kind: 'directory', id: computer.id, source: { computer_id: computer.id, path: path || '' }, title: computer.name })
}
</script>
<template>
  <div class="work-computers">
    <p
      v-if="!available.length"
      class="muted"
    >
      {{ t('work.noComputer') }}
    </p>
    <button
      v-for="computer in available"
      :key="computer.id"
      class="menu-item"
      :disabled="!computer.online"
      @click="open(computer)"
    >
      <Monitor /><span>{{ computer.name }}</span>
      <small v-if="!computer.online">{{ t('offline') }}</small>
      <FolderOpen v-else />
    </button>
  </div>
</template>
<style scoped>
.work-computers { overflow: auto; padding: 12px; }
.work-computers button { min-height: 48px; }
.work-computers button + button { border-top: 1px solid var(--line); }
</style>
