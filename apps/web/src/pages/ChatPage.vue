<script setup lang="ts">
import { useAstralConnection } from '../connection'
import { useAstralNavigation } from '../navigation'
import { useAstralHost, useStorageKey } from '../host'
import { computed, nextTick, onBeforeUnmount, provide, ref, shallowRef, useTemplateRef, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useI18n } from 'vue-i18n'
import { compactSession, forkSession } from '@astral/sdk'
import { Button, Modal, useDelayedPending } from '@astral/ui'
import { ArrowRight, Download, PanelLeftClose, PanelLeftOpen, PanelRightOpen, AstralLogo, GitBranch } from '@astral/icons'
import { useAppStore } from '../stores/app'
import { useSurfaceStore } from '../stores/surface'
import { useSession } from '../composables/useSession'
import type { SessionView } from '../lib/types'
import type { SessionState } from '../lib/session-state'
import type { TranscriptPosition } from '../lib/transcript-position'
import { errorText, newMeta, request } from '../lib/api'
import { randomID } from '../lib/browser'
import { sessionWithMetadata } from '../lib/session-presentation'
import { workChat, type WorkScope } from '../lib/work-refs'
import { quoteTarget } from '../lib/file-quote'
import { useChatLinks } from '../stores/chat-links'
import SessionChatPanel from '../components/SessionChatPanel.vue'
import Sidebar from '../components/Sidebar.vue'
import Composer from '../components/Composer.vue'
import Transcript from '../components/Transcript.vue'
import WorkOriginal from '../components/work/WorkOriginal.vue'
import type { WorkOrigin } from '../lib/work-graph'
import ChatLoading from '../components/ChatLoading.vue'
import ContextSurface from '../components/ContextSurface.vue'
import SchedulesPage from './SchedulesPage.vue'
const connectionConfig = useAstralConnection()
const { sdk } = connectionConfig
const nav = useAstralNavigation()
const storageKeyFor = useStorageKey()
const route = useRoute()
const { features, settings } = useAstralHost()
const showSchedules = computed(() => (features.schedules || features.wakeEndpoints) && route.path === nav.schedules)
const router = useRouter()
const app = useAppStore()
const chatLinks = useChatLinks()
const selectedGroup = computed(() => app.sessionGroups?.find(g => g.id === app.newSessionGroupID && g.agent_id === app.activeAgentID))
const surface = useSurfaceStore()
const { t } = useI18n()
const props = defineProps<{ sessionId?: string }>()
const id = ref('')
watch([() => route.path, () => props.sessionId], ([path, session]) => {
  if (!nav.inSettings(path)) id.value = session ?? (typeof route.params.id === 'string' ? route.params.id : '')
}, { immediate: true })
const live = useSession(id)
function rememberPosition(state: SessionState, position: TranscriptPosition) { state.scrollPosition = position }
const view = computed(() => {
  const current = live.state.value.view
  const catalog = app.sessions.find(session => session.id === id.value)
  return current && catalog ? sessionWithMetadata(catalog as SessionView, current) : current
})
const readonly = computed(() => !!view.value?.subagent_parent_id)
const archived = computed(() => !!view.value?.archived)
const composer = useTemplateRef<InstanceType<typeof Composer>>('composer')
const panel = useTemplateRef<InstanceType<typeof ContextSurface>>('panel')
function currentGraph(scope: WorkScope) {
  return app.workGraphEnabled && scope.bot === app.activeAgentID && scope.session === id.value &&
    surface.current?.kind === 'graph' && surface.current.id === scope.bot
}
const transcript = useTemplateRef('transcript')
const reading = shallowRef<{ origin: WorkOrigin; key: number }>()
let navigation = 0
function returnToChat() {
  navigation++
  reading.value = undefined
}
watch([id, () => app.activeAgentID, () => app.workGraphEnabled, showSchedules], returnToChat, { flush: 'sync' })
watch(() => surface.graphFull, full => { if (full) returnToChat() })
watch(() => app.deletedSessions, removed => {
  if (reading.value && removed?.has(reading.value.origin.session_id)) returnToChat()
}, { deep: true })
provide(workChat, {
  writable: computed(() => !!composer.value?.canReferenceWork),
  quote(scope, refs) {
    if (!currentGraph(scope)) return
    returnToChat()
    if (composer.value?.quoteWork(scope, refs) && !surface.graphFull) panel.value?.closeOverlay()
  },
  async original(scope, origin) {
    if (!currentGraph(scope) || app.deletedSessions.has(origin.session_id)) return
    const key = ++navigation
    surface.graphFull = false
    panel.value?.closeOverlay()
    if (origin.session_id === id.value) {
      reading.value = undefined
      await nextTick()
      if (key !== navigation || await transcript.value?.reveal(origin)) return
    }
    if (key === navigation) reading.value = { origin, key }
  },
})
watch([() => surface.current?.kind, () => surface.rootID, () => app.activeAgentID], () => {
  surface.graphFull = false
}, { flush: 'sync' })
watch(() => app.activeAgentID, () => surface.clearDraftWork())
provide(quoteTarget, {
  canQuote: sessionID => sessionID === id.value && !!composer.value?.canQuote(sessionID),
  quoteFile(sessionID, file) {
    if (sessionID !== id.value) return
    const focus = composer.value?.quoteFile(sessionID, file)
    if (focus) panel.value?.closeOverlay()
    return focus
  },
})
const showChatLoading = useDelayedPending(() => id.value && !view.value && !live.error.value ? id.value : '')
const error = ref('')
const compactingIDs = ref(new Set<string>())
const compacting = computed(() => compactingIDs.value.has(id.value))
const restoring = ref(false)
const activeAgent = computed(() => app.agents.find(agent => agent.id === app.activeAgentID))
const initialModel = computed(() => {
  const agent = activeAgent.value
  const priority = agent?.model_priority?.length ? agent.model_priority : agent?.default_model_id ? [{ id: agent.default_model_id, reasoning: agent.default_reasoning }] : []
  return priority.find(selection => app.availableModels.some(model => model.id === selection.id))
})
const readyToStart = computed(() => !!initialModel.value)
watch(() => view.value?.id === id.value ? view.value?.agent_id : app.sessions.find(session => session.id === id.value)?.agent_id, agentID => {
  if (agentID) app.activeAgentID = agentID
}, { immediate: true })
const compact = ref(false)
const resizingSurface = ref(false)
const instructions = ref('')
const sidebarToggle = ref<InstanceType<typeof Button>>()
let restoreSidebarFocus = false
function sidebarLeaving(element: Element) { restoreSidebarFocus = element.contains(document.activeElement) }
function sidebarClosed() {
  if (restoreSidebarFocus && !app.sidebar) sidebarToggle.value?.$el.focus()
}
function sidebarOpened(element: Element) {
  if (document.activeElement === document.body) element.querySelector<HTMLButtonElement>('.sidebar-agent')?.focus()
}
const initialView = computed<SessionView>(() => {
  const selection = initialModel.value || { id: '' }
  return { ...newMeta(), group_id: selectedGroup.value?.id, agent_id: app.activeAgentID, title: t('newSession'), archived: false, pinned: false, source: 'web', selection, head_id: '', rollout_id: '', event_sequence: 0, status: 'idle', can_continue: false, model_available: readyToStart.value, model_fallback_active: false, approvals: [], pending: [], unresolved: [], profile_id: selection.id, reasoning: selection.reasoning, computer_id: activeAgent.value?.default_computer_id || '' }
})
async function started(sessionID: string) {
  surface.startSession(sessionID)
  await router.push(nav.session(sessionID))
  try { await app.refresh() } catch (e) { error.value = errorText(e) }
}
async function fork(entryID: string) {
  error.value = ''
  const retryKey = storageKeyFor(`astral:fork:${id.value}:${entryID}`)
  const targetID = sessionStorage.getItem(retryKey) || `session_${randomID()}`
  sessionStorage.setItem(retryKey, targetID)
  try {
    const session = await request(forkSession({ ...sdk, path: { id: id.value }, body: { id: targetID, entry_id: entryID, title: '' } }))
    await app.refresh()
    await router.push(nav.session(session.id))
    sessionStorage.removeItem(retryKey)
  } catch (e) { error.value = errorText(e) }
}
async function doCompact() {
  const targetID = id.value
  if (!targetID || archived.value || readonly.value || compacting.value) return
  compactingIDs.value.add(targetID)
  error.value = ''
  try {
    await request(compactSession({ ...sdk, path: { id: targetID }, body: { instructions: instructions.value } }))
    if (id.value === targetID) compact.value = false
  } catch (e) {
    if (id.value === targetID) error.value = errorText(e)
  } finally {
    compactingIDs.value.delete(targetID)
  }
}
async function restore() {
  if (!view.value || restoring.value) return
  restoring.value = true; error.value = ''
  try { await app.presentation(view.value.id, { archived: false }) }
  catch (e) { error.value = errorText(e) }
  finally { restoring.value = false }
}
watch(archived, value => { if (value) compact.value = false })
watch(showSchedules, visible => { if (visible) surface.close() })
function shortcut(e: KeyboardEvent) {
  if (nav.inSettings(route.path) || e.defaultPrevented) return
  // A portalled editor or menu owns Escape, even while its leave animation runs.
  if (e.key === 'Escape' && (e.target as Element | null)?.closest?.('[role="dialog"], [role="menu"], [role="listbox"]')) return
  if (e.key === 'Escape' && reading.value && !surface.current) { e.preventDefault(); returnToChat(); return }
  if (e.key === 'Escape' && app.sidebar && window.innerWidth < 760) { e.preventDefault(); app.sidebar = false }
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'n') { e.preventDefault(); app.newSessionGroupID = ''; void router.push(nav.home) }
}
window.addEventListener('keydown', shortcut)
onBeforeUnmount(() => { window.removeEventListener('keydown', shortcut); surface.setSession('') })
watch(id, value => {
  if (value) app.newSessionGroupID = ''
  surface.setSession(value)
  compact.value = false
  instructions.value = ''
  error.value = ''
}, { immediate: true, flush: 'sync' })
</script>
<template>
  <div
    class="chat-layout"
    :class="{ 'sidebar-hidden': !app.sidebar, 'work-graph-full': surface.graphFull }"
  >
    <SessionChatPanel
      v-if="features.channels && chatLinks.action"
      :action="chatLinks.action"
    />
    <Button
      ref="sidebarToggle"
      class="sidebar-toggle"
      variant="ghost"
      size="icon"
      :aria-label="t(app.sidebar ? 'closeSidebar' : 'openSidebar')"
      :title="t(app.sidebar ? 'closeSidebar' : 'openSidebar')"
      aria-controls="chat-sidebar"
      :aria-expanded="app.sidebar"
      @click="app.sidebar = !app.sidebar"
    >
      <PanelLeftClose v-if="app.sidebar" />
      <PanelLeftOpen v-else />
    </Button>
    <div
      v-if="($slots['workspace-actions'] || app.workGraphEnabled && activeAgent) && !surface.current && !showSchedules"
      class="workspace-launch-tools"
      :class="{ 'with-reopen': id }"
    >
      <Button
        v-if="app.workGraphEnabled && activeAgent"
        class="workspace-graph-launch"
        size="icon"
        variant="ghost"
        :title="t('work.name')"
        :aria-label="t('work.name')"
        @click="surface.graph(activeAgent.id)"
      >
        <GitBranch />
      </Button>
      <slot
        name="workspace-actions"
        :open="false"
      />
    </div>
    <Button
      v-if="id && !surface.current && !showSchedules"
      class="workspace-reopen"
      size="icon"
      variant="ghost"
      :aria-label="t('workspaceOpen')"
      aria-controls="context-surface"
      @click="surface.reopen"
    >
      <PanelRightOpen />
    </Button>
    <Transition name="fade">
      <div
        v-if="app.sidebar"
        class="sidebar-backdrop"
        @click="app.sidebar = false"
      />
    </Transition>
    <Transition
      name="sidebar"
      @before-leave="sidebarLeaving"
      @after-leave="sidebarClosed"
      @after-enter="sidebarOpened"
    >
      <slot
        v-if="app.sidebar"
        name="sidebar"
      >
        <Sidebar :inert="!app.sidebar" />
      </slot>
    </Transition>
    <div
      class="chat-workspace"
      :class="{ 'resizing-surface': resizingSurface }"
    >
      <main
        class="chat-main"
        :class="{ 'reading-original': reading }"
      >
        <WorkOriginal
          v-if="reading"
          :key="reading.key"
          :origin="reading.origin"
          @close="returnToChat"
        />
        <KeepAlive>
          <SchedulesPage v-if="showSchedules" />
        </KeepAlive>
        <template v-if="!showSchedules && !id">
          <div class="welcome">
            <AstralLogo class="welcome-logo" />
            <template v-if="readyToStart">
              <h1>{{ selectedGroup?.name || t('welcome') }}</h1>
              <Composer
                :key="app.activeAgentID + (selectedGroup?.id || '')"
                ref="composer"
                :view="initialView"
                :live="true"
                @started="started"
              />
            </template>
            <div
              v-else
              class="welcome-setup"
            >
              <h1>{{ t('setup') }}</h1><p class="muted">
                {{ activeAgent ? t('setupMissingModel', { name: activeAgent.name }) : t('setupNoBots') }}
              </p><div class="row wrap">
                <RouterLink
                  v-if="!app.availableModels.length && settings.includes('models')"
                  :to="nav.settings('models')"
                  class="button button-primary"
                >
                  {{ t('setupModels') }}<ArrowRight />
                </RouterLink><RouterLink
                  v-if="activeAgent && settings.includes('agents')"
                  :to="{ path: nav.settings('agents'), query: { agent: activeAgent.id } }"
                  class="button"
                  :class="app.availableModels.length ? 'button-primary' : 'button-secondary'"
                >
                  {{ t('setupBotSettings') }}
                </RouterLink><RouterLink
                  v-else-if="settings.includes('agents')"
                  :to="nav.settings('agents')"
                  class="button button-secondary"
                >
                  {{ t('setupAgent') }}
                </RouterLink>
              </div>
            </div>
          </div>
        </template>
        <template v-else-if="!showSchedules && view">
          <div
            v-if="error || live.error.value"
            class="chat-error error-box"
          >
            {{ error || live.error.value }}
          </div>
          <Transcript
            v-show="!reading"
            :key="id"
            ref="transcript"
            :state="live.state.value"
            :session-i-d="id"
            :load-older="live.older"
            :loading-history="live.loadingHistory.value"
            :readonly="readonly"
            @fork="fork"
            @position="rememberPosition"
          />
          <Composer
            v-if="!readonly && !archived"
            :key="id"
            ref="composer"
            :view="view"
            :live="live.connection.value === 'connected'"
            :allow-model-reselect="view.model_fallback_active"
            @compact="compact = true"
          />
          <div
            v-else-if="archived && !readonly"
            class="archived-session-notice"
          >
            <p class="muted">
              {{ t('archiveReadOnly') }}
            </p>
            <div class="row">
              <a
                v-if="features.diagnostics"
                :href="connectionConfig.resource(`/api/v1/sessions/${encodeURIComponent(id)}/rollout`)"
                class="button button-ghost button-small"
              ><Download />{{ t('export') }}</a>
              <Button
                size="small"
                :busy="restoring"
                @click="restore"
              >
                {{ t('restoreSession') }}
              </Button>
            </div>
          </div>
        </template>
        <div
          v-else-if="!showSchedules && app.deletedSessions.has(id)"
          class="chat-load-error"
          role="status"
        >
          <p class="muted">
            {{ t('conversationDeleted') }}
          </p>
        </div>
        <div
          v-else-if="!showSchedules && live.error.value"
          class="chat-load-error"
          role="alert"
        >
          <p
            class="error-box"
          >
            {{ live.error.value }}
          </p>
          <Button @click="live.reconnect">
            {{ t('retry') }}
          </Button>
        </div>
        <ChatLoading
          v-else-if="!showSchedules && showChatLoading"
          :reconnecting="live.connection.value === 'reconnecting'"
        />
      </main>
      <ContextSurface
        ref="panel"
        :activities="live.state.value.subagentActivity"
        @resizing="resizingSurface = $event"
      >
        <template #actions>
          <slot
            name="workspace-actions"
            :open="true"
          />
        </template>
        <template #tab="{ id: tabID }">
          <slot
            :id="tabID"
            name="workspace-tab"
          />
        </template>
      </ContextSurface>
    </div>
    <Modal
      v-model:open="compact"
      :title="t('compact')"
    >
      <div class="label">
        <label for="compact-instructions">{{ t('compactInstructions') }}</label>
        <textarea
          id="compact-instructions"
          v-model="instructions"
        />
      </div>
      <Button
        variant="primary"
        :busy="compacting"
        @click="doCompact"
      >
        {{ t('compactAction') }}
      </Button>
    </Modal>
  </div>
</template>
