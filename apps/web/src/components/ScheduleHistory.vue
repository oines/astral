<script setup lang="ts">
import { computed, ref, watch } from 'vue'
import { useI18n } from 'vue-i18n'
import { useRouter } from 'vue-router'
import { ArrowUp, ChevronRight, Clock3, History, Lock, Search } from '@astral/icons'
import { Button, Modal } from '@astral/ui'
import { useAppStore } from '../stores/app'
import { useAstralNavigation } from '../navigation'
import { errorText } from '../lib/api'
import { formatDateTime } from '../lib/timezone'
import { sessionMatches } from '../lib/sidebar-groups'
import type { Schedule } from '../lib/schedules'
import type { Session } from '../lib/types'
import ChannelIcon from './ChannelIcon.vue'

const props = defineProps<{ task: Schedule }>()
const emit = defineEmits<{ close: []; navigate: [] }>()
const { t, locale } = useI18n()
const app = useAppStore()
const nav = useAstralNavigation()
const router = useRouter()
const visible = ref(true)
const search = ref('')
const limit = ref(40)
const pending = ref('')
const error = ref('')
const agent = app.activeAgentID
watch(() => app.activeAgentID, () => emit('close'))
watch(search, () => { limit.value = 40 })
function kind(session: Session) {
  if (session.archived) return 'sidebarArchived'
  if (session.binding_id || session.chat_thread_id || session.source === 'im') return 'sidebarIM'
  if (session.schedule_id || session.source === 'schedule') return 'sidebarSchedule'
  return 'sidebarRegular'
}
function date(session: Session) {
  return formatDateTime(session.created_at, locale.value, app.displayTimezone, {
    year: 'numeric', month: 'short', day: 'numeric', hour: '2-digit', minute: '2-digit',
  })
}
const sessions = computed(() => {
  const query = search.value.toLocaleLowerCase().trim()
  const task = props.task
  return app.sessions.filter(row =>
    row.agent_id === agent && !row.subagent_parent_id && !row.deletion &&
    (row.schedule_id === task.id || row.id === task.last_session_id) &&
    sessionMatches(row, query, app.chatTitles),
  ).sort((a, b) => b.created_at.localeCompare(a.created_at))
})
async function restore(id: string) {
  if (pending.value) return
  pending.value = id
  error.value = ''
  try {
    await app.presentation(id, { group_id: '' })
    visible.value = false
  } catch (reason) { error.value = errorText(reason) }
  finally { pending.value = '' }
}
function open(id: string) {
  visible.value = false
  emit('navigate')
  void router.push(nav.session(id))
}
</script>
<template>
  <Modal
    v-model:open="visible"
    class="schedule-history"
    :title="task.title"
    @close-auto-focus="emit('close')"
  >
    <label class="search-input">
      <Search />
      <input
        v-model="search"
        type="search"
        :placeholder="t('sidebarSearch')"
        :aria-label="t('sidebarSearch')"
      >
    </label>
    <p
      v-if="error"
      role="alert"
      class="small text-danger"
    >
      {{ error }}
    </p>
    <div
      v-if="sessions.length"
      class="resource-list"
    >
      <div
        v-for="item in sessions.slice(0, limit)"
        :key="item.id"
        class="resource-row"
      >
        <button
          class="schedule-history-link"
          @click="open(item.id)"
        >
          <ChannelIcon
            v-if="item.channel_platform"
            :platform="item.channel_platform"
          />
          <Clock3 v-else-if="item.source === 'schedule'" />
          <History v-else />
          <span>
            <strong>{{ item.title }}</strong>
            <small>{{ date(item) }} · {{ t(kind(item)) }}</small>
          </span>
          <Lock
            v-if="item.private"
            :aria-label="t('privateSession')"
          />
          <ChevronRight />
        </button>
        <Button
          v-if="!item.archived && !item.group_id && !item.pinned && !item.binding_id && (item.history_only || item.source === 'schedule' && !item.owner_activity_at)"
          size="icon"
          variant="ghost"
          :disabled="!!pending"
          :busy="pending === item.id"
          :title="t('sidebarRestore')"
          :aria-label="t('sidebarRestore') + ' · ' + item.title"
          @click="restore(item.id)"
        >
          <ArrowUp />
        </Button>
      </div>
      <Button
        v-if="sessions.length > limit"
        variant="ghost"
        @click="limit += 40"
      >
        {{ t('sidebarMore') }}
      </Button>
    </div>
    <p
      v-else
      class="muted small"
    >
      {{ search ? t('noResults') : t('sidebarTaskMissing') }}
    </p>
  </Modal>
</template>

<style>
.schedule-history.modal-content { gap: 12px; height: min(620px, 82dvh); }
.schedule-history .search-input { background: var(--surface); flex-shrink: 0; }
.schedule-history-link { min-width: 0; flex: 1; display: flex; align-items: center; gap: 12px; text-align: left; border-radius: var(--radius-control); cursor: pointer; }
.schedule-history-link > span { flex: 1; min-width: 0; }
.schedule-history-link strong { display: block; overflow: hidden; white-space: nowrap; text-overflow: ellipsis; }
.schedule-history-link small { display: block; line-height: 1.4; color: var(--muted); font-size: 12px; }
.schedule-history-link > svg { width: 16px; height: 16px; color: var(--muted); }
.schedule-history .resource-row:has(.schedule-history-link:hover) { background: var(--hover); }
.schedule-history .resource-list > .button { width: 100%; }
@media (max-width: 480px) {
  .schedule-history.modal-content { padding: var(--settings-group-padding); }
  .schedule-history .resource-row { padding-inline: 12px; gap: 4px; }
  .schedule-history-link { gap: 8px; }
}
</style>
