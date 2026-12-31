import { useAstralConnection } from '../connection'
import { useAstralNavigation } from '../navigation'
import { useAstralHost, useStorageKey, type PersonalPreferences } from '../host'
import { computed, onScopeDispose, ref, watch } from 'vue'
import { acceptHMRUpdate, defineStore } from 'pinia'
import { useQuery, useQueryCache } from '@pinia/colada'
import { useComputerDirectory, useSessionDirectory } from '../composables/useDirectory'
import { bootstrapQuery, bootstrapQueryKey, listSessionsQueryKey } from '@astral/sdk/colada'
import { useChatLinks } from './chat-links'
import { saveSessionGroup as saveGroup, deleteSessionGroup as removeGroup, getNetworkSettings, getPreferences, saveNetworkSettings, savePreferences, updateSession } from '@astral/sdk'
import { useIntervalFn, usePreferredDark } from '@vueuse/core'
import { forgetSettings } from '../composables/useSettingsSave'
import { useManualCopyText } from '../composables/useClipboard'
import { errorText, request } from '../lib/api'
import type { AstralInternalHarnessInputRequest, AstralInternalHttpapiSessionPresentation } from '@astral/sdk'
import { useAuthStore } from './auth'
import { useImagePreviewStore } from './image-preview'
import { useSurfaceStore } from './surface'
import { useWakeEndpointStore } from './wake-endpoints'
import type { WorkSelection } from '../lib/work-refs'
import type { FileRef, SessionView } from '../lib/types'
import { useScheduleAPI, type Schedule, type ScheduleInput } from '../lib/schedules'
import { sessionWithMetadata } from '../lib/session-presentation'
import { timezoneSupported } from '../lib/timezone'
import { createSessionCatalog } from '../lib/session-removal'

function personalFields({ theme, language, running_input }: PersonalPreferences): PersonalPreferences {
  return { theme, language, running_input }
}

export const useAppStore = defineStore('app', () => {
  const connectionConfig = useAstralConnection()
  const { sdk } = connectionConfig
  const nav = useAstralNavigation()
  const storageKeyFor = useStorageKey()
  const { features, personalPreferences } = useAstralHost()
  const scheduleAPI = useScheduleAPI()
  const auth = useAuthStore()
  const manualCopyText = useManualCopyText()
  const surface = useSurfaceStore()
  const images = useImagePreviewStore()
  const authorized = computed(() => auth.authenticated)
  const identity = computed(() => authorized.value ? `${auth.status?.desktop ? 'desktop' : 'web'}:${auth.status?.username || ''}` : '')
  const wakeDirectory = useWakeEndpointStore()
  const wakeEndpoints = computed(() => wakeDirectory.items)
  const lastChatPath = ref(nav.home)
  const drafts = ref<Record<string, WorkSelection & { text: string; files: Array<{ uri: string; file: FileRef }>; attempt?: AstralInternalHarnessInputRequest; session?: SessionView; selection?: Partial<SessionView> }>>({})
  const selectingModelIDs = ref(new Set<string>())
  const overview = bootstrapQuery({ ...sdk, query: { compact: true } })
  const query = useQuery({
    ...overview, key: bootstrapQueryKey(sdk), enabled: () => authorized.value, staleTime: 15_000,
    async query(context) {
      if (!personalPreferences) return overview.query(context)
      const [value, personal] = await Promise.all([overview.query(context), personalPreferences.read()])
      return { ...value, preferences: { ...value.preferences, ...personalFields(personal) } }
    },
  })
  const sessionQuery = useSessionDirectory(() => authorized.value)
  const computerQuery = features.computers || features.selectComputer ? useComputerDirectory(() => authorized.value) : undefined
  const cache = useQueryCache()
  const data = computed(() => query.data.value)
  // A compact bootstrap has no directory fallback. Do not flash an empty
  // workspace before its first complete lists arrive.
  const initialPending = computed(() => (!sessionQuery.data.value && !data.value?.sessions.length) ||
    (!!computerQuery && !computerQuery.data.value && !data.value?.computers.length))
  const initialError = computed(() => query.error.value || (!sessionQuery.data.value && sessionQuery.error.value) ||
    (computerQuery && !computerQuery.data.value && computerQuery.error.value))
  const timezone = computed(() => data.value?.timezone.name || 'UTC')
  const timezoneCompatible = computed(() => !!data.value?.timezone.browser_compatible && timezoneSupported(timezone.value))
  const displayTimezone = computed(() => data.value?.timezone.browser_compatible === false ? '__astral_unknown_server_timezone__' : timezone.value)
  // The directory query returns summaries. Complete pending/approval/context
  // state belongs to the selected Session's view and must survive list refresh.
  const sessionViews = ref<Record<string, SessionView>>({})
  const deletedSessions = ref(new Set<string>())
  const sessionCatalog = createSessionCatalog()
  const sidebar = ref(window.matchMedia('(min-width: 760px)').matches && localStorage.getItem(storageKeyFor('astral:sidebar')) !== 'closed')
  const prefersDark = usePreferredDark()
  const theme = ref(localStorage.getItem(storageKeyFor('astral:theme')) || 'system')
  const dark = computed(() => theme.value === 'dark' || (theme.value === 'system' && prefersDark.value))
  const agents = computed(() => data.value?.agents ?? [])
  const newSessionGroupID = ref('')
  const sessionGroups = computed(() => data.value?.session_groups ?? [])
  const chatLinks = useChatLinks()
  const chatTitles = computed(() => chatLinks.titles)
  const activeAgentID = ref(localStorage.getItem(storageKeyFor('astral:agent')) || '')
  const graphBots = computed(() => new Set(data.value?.work_graph
    ? agents.value.filter(bot => !bot.work_graph_disabled).map(bot => bot.id) : []))
  const workGraphEnabled = computed(() => graphBots.value.has(activeAgentID.value))
  watch(activeAgentID, () => { newSessionGroupID.value = ''; chatLinks.action = undefined }, { flush: 'sync' })
  watch(graphBots, (enabled, previous) => {
    for (const bot of previous) {
      if (enabled.has(bot)) continue
      surface.forgetGraph(bot)
      // A failed send keeps its original receipt for reconciliation. Only
      // remove the graph references from the editable draft.
      for (const key of [...Object.keys(drafts.value).filter(k => k === `new:${bot}` || k.startsWith(`new:${bot}:`)), ...sessionCatalog.agent(bot)]) {
        const draft = drafts.value[key]
        if (draft?.quoted) draft.quoted = undefined
      }
    }
  }, { flush: 'sync' })
  watch(agents, value => {
    if (data.value && !value.some(agent => agent.id === activeAgentID.value)) activeAgentID.value = value[0]?.id || ''
  }, { immediate: true })
  watch(activeAgentID, value => localStorage.setItem(storageKeyFor('astral:agent'), value))
  const computers = computed(() => computerQuery ? computerQuery.data.value ?? data.value?.computers ?? [] : [])
  const models = computed(() => data.value?.models ?? [])
  const availableModels = computed(() => models.value.filter(model => model.available))
  const sessions = computed(() => (sessionQuery.data.value ?? data.value?.sessions ?? []).filter(session => !deletedSessions.value.has(session.id)).map(s => sessionWithMetadata(s, sessionViews.value[s.id])))
  if (features.channels) watch(() => {
    if (!authorized.value) return ''
    const ids: string[] = []
    for (const s of sessionQuery.data.value ?? data.value?.sessions ?? []) {
      if (!s.binding_id) continue
      if (s.chat_bindings?.length) for (const b of s.chat_bindings) ids.push(b.binding_id)
      else ids.push(s.binding_id)
    }
    return ids.join(',')
  }, ids => { if (ids) void chatLinks.load(true) }, { immediate: true })
  watch(identity, (current, previous) => {
    if (previous) { chatLinks.reset(); newSessionGroupID.value = '' }
    sessionCatalog.clear()
    surface.clear()
    images.close()
    drafts.value = {}
    sessionViews.value = {}
    lastChatPath.value = nav.home
    manualCopyText.value = undefined
    forgetSettings(cache)
    cache.cancelQueries()
    for (const entry of cache.getEntries()) {
      cache.setEntryState(entry, { status: 'pending', data: undefined, error: null })
      cache.invalidate(entry)
    }
    deletedSessions.value = new Set()
    selectingModelIDs.value = new Set()
    // A username change can keep the session authenticated. The queries stay
    // enabled, so clearing their data above won't trigger another initial load.
    if (current && previous) {
      void Promise.allSettled([query.refetch(), sessionQuery.refetch(), computerQuery?.refetch()])
    }
  }, { flush: 'sync' })
  watch(() => Object.values(sessionViews.value), views => {
    if (authorized.value) sessionCatalog.remember(views.filter(view => !deletedSessions.value.has(view.id)))
  }, { flush: 'sync' })
  watch(() => sessionQuery.data.value ?? data.value?.sessions, rows => {
    if (!authorized.value || !rows) return
    const removed = sessionCatalog.observe(rows.filter(session => !deletedSessions.value.has(session.id)))
    for (const id of removed) if (!deletedSessions.value.has(id)) forgetSession(id)
  }, { immediate: true })
  const schedules = ref<Schedule[]>([])
  const schedulesReady = ref(false)
  const schedulesError = ref('')
  let scheduleRequest = 0
  async function refreshSchedules() {
    if (!features.schedules) return
    const generation = ++scheduleRequest
    try {
      const items = await scheduleAPI.list()
      if (generation === scheduleRequest && authorized.value) { schedules.value = items; schedulesReady.value = true; schedulesError.value = '' }
    } catch (error) {
      if (generation === scheduleRequest) schedulesError.value = errorText(error)
      throw error
    }
  }
  async function saveSchedule(input: ScheduleInput, current?: Schedule, agentID = activeAgentID.value) {
    const saved = current ? await scheduleAPI.update(current, input) : await scheduleAPI.create(agentID, input)
    schedules.value = [...schedules.value.filter(item => item.id !== saved.id), saved]
    await refreshSchedules().catch(() => undefined)
    return saved
  }
  async function deleteSchedule(current: Schedule) {
    await scheduleAPI.remove(current)
    schedules.value = schedules.value.filter(item => item.id !== current.id)
  }
  let scheduleEvents: EventSource | undefined
  let scheduleEventsReady = false
  let scheduleReconnect: ReturnType<typeof setTimeout> | undefined
  function closeScheduleEvents() {
    scheduleEvents?.close()
    scheduleEvents = undefined
    scheduleEventsReady = false
    clearTimeout(scheduleReconnect)
  }
  function connectScheduleEvents() {
    closeScheduleEvents()
    if (!authorized.value) return
    const stream = connectionConfig.events('/api/v1/schedules/events')
    scheduleEvents = stream
    stream.addEventListener('schedules', event => {
      if (scheduleEvents !== stream) return
      try {
        const items = JSON.parse((event as MessageEvent<string>).data) as Schedule[]
        scheduleRequest++
        schedules.value = items
        schedulesReady.value = true
        schedulesError.value = ''
        scheduleEventsReady = true
      }
      catch { void refreshSchedules().catch(() => undefined) }
    })
    stream.onerror = () => {
      if (scheduleEvents !== stream) return
      closeScheduleEvents()
      void auth.refresh()
      void refreshSchedules().catch(() => undefined)
      scheduleReconnect = setTimeout(connectScheduleEvents, 3000)
    }
  }
  watch(identity, value => {
    closeScheduleEvents()
    scheduleRequest++
    schedules.value = []
    schedulesReady.value = false
    schedulesError.value = ''
    if (!value || !features.schedules) return
    void refreshSchedules().catch(() => undefined)
    connectScheduleEvents()
  }, { immediate: true, flush: 'sync' })
  onScopeDispose(closeScheduleEvents)
  let refreshing = false
  useIntervalFn(async () => {
    if (!authorized.value || refreshing || document.visibilityState === 'hidden') return
    refreshing = true
    try {
      const pending: Promise<unknown>[] = [sessionQuery.refetch()]
      if (computerQuery) pending.push(computerQuery.refetch())
      if (features.schedules && !scheduleEventsReady) pending.push(refreshSchedules())
      await Promise.allSettled(pending)
    }
    finally { refreshing = false }
  }, 5000)
  watch(sidebar, value => localStorage.setItem(storageKeyFor('astral:sidebar'), value ? 'open' : 'closed'))
  watch(dark, value => {
    document.documentElement.dataset.theme = value ? 'dark' : 'light'
    const desktop = window.astralDesktop
    if (desktop?.platform === 'win32' || desktop?.platform === 'linux') {
      void desktop.appearance(value).catch(error => console.error('The native window appearance could not follow the app theme.', error))
    }
  }, { immediate: true })
  watch(() => data.value?.preferences, p => {
    if (!p) return
    theme.value = p.theme || 'system'
    localStorage.setItem(storageKeyFor('astral:theme'), theme.value)
    if (p.language === 'zh' || p.language === 'en') {
      localStorage.setItem(storageKeyFor('astral:language'), p.language)
    }
  }, { immediate: true })
  async function refresh() {
    try { await cache.invalidateQueries() }
    catch (error) {
      // Navigation can cancel a transient query while the resource lists refresh.
      if (!(error instanceof Error && error.name === 'AbortError')) throw error
    }
    await query.refetch()
    await refreshSchedules().catch(() => undefined)
  }
  async function readPreferences() {
    const value = await query.refetch(true)
    if (!value.data) throw value.error
    return value.data.preferences
  }
  async function preferences(patch: Partial<NonNullable<typeof data.value>['preferences']>) {
    if (!data.value) return
    if (personalPreferences && ('theme' in patch || 'language' in patch || 'running_input' in patch)) {
      if (Object.keys(patch).some(key => !['theme', 'language', 'running_input'].includes(key))) {
        throw new Error('Save personal and workspace preferences separately.')
      }
      const saved = await personalPreferences.update(patch)
      if (data.value) cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, preferences: { ...data.value.preferences, ...personalFields(saved) } })
      return
    }
    const current = await request(getPreferences(sdk))
    const saved = await request(savePreferences({ ...sdk, body: { ...current, ...patch } }))
    if (data.value) {
      const preferences = personalPreferences ? { ...saved, ...personalFields(data.value.preferences) } : saved
      cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, preferences })
    }
    if (window.astralDesktop) {
      try { await window.astralDesktop.preferences({ keepRunning: saved.keep_running, loginStart: saved.login_start }) }
      catch (error) {
        await refresh().catch(() => undefined)
        throw { code: 'desktop_preferences', message: error instanceof Error ? error.message : 'The desktop preference could not be applied.' }
      }
    }
    await refresh().catch(() => undefined)
  }
  function confirmNetwork(network: NonNullable<typeof data.value>['network']) {
    if (data.value) cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, network, public_url: network.public_urls.value[0] || '' })
    return network
  }
  async function refreshNetwork() { return confirmNetwork(await request(getNetworkSettings(sdk))) }
  async function networkSettings(patch: { public_urls?: string[]; allow_remote_management?: boolean; restrict_hostnames?: boolean; allowed_hostnames?: string[] }) {
    return confirmNetwork(await request(saveNetworkSettings({ ...sdk, body: patch })))
  }
  async function saveSessionGroup(input: { id?: string; name: string; instructions?: string; agent_id: string; revision?: number }) {
    const saved = await request(saveGroup({ ...sdk, body: input }))
    if (data.value) {
      const groups = sessionGroups.value
      const next = groups.some(g => g.id === saved.id) ? groups.map(g => g.id === saved.id ? saved : g) : [...groups, saved]
      cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, session_groups: next })
    }
    return saved
  }
  async function deleteSessionGroup(id: string, revision: number) {
    await request(removeGroup({ ...sdk, path: { id }, query: { revision } }))
    if (newSessionGroupID.value === id) newSessionGroupID.value = ''
    if (data.value) cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, session_groups: sessionGroups.value.filter(g => g.id !== id) })
    await refreshSessions()
  }
  async function presentation(id: string, patch: AstralInternalHttpapiSessionPresentation) {
    await request(updateSession({ ...sdk, path: { id }, body: patch }))
    if (sessionViews.value[id]) Object.assign(sessionViews.value[id], patch)
    cache.setQueryData(listSessionsQueryKey(sdk), (sessionQuery.data.value ?? data.value?.sessions ?? []).map(session => session.id === id ? { ...session, ...patch } : session))
    await refreshSessions().catch(() => undefined)
  }
  function forgetSession(id: string) {
    if (deletedSessions.value.has(id)) return
    sessionCatalog.remember([...(data.value?.sessions || []), ...(sessionQuery.data.value || []), ...Object.values(sessionViews.value), ...Object.values(drafts.value).flatMap(draft => draft.session ? [draft.session] : [])].filter(session => !deletedSessions.value.has(session.id)))
    const ids = sessionCatalog.tree(id)
    surface.forgetSessions(ids)
    sessionCatalog.forget(ids)
    deletedSessions.value = new Set([...deletedSessions.value, ...ids])
    for (const sessionID of ids) {
      delete sessionViews.value[sessionID]
      delete drafts.value[sessionID]
      if (lastChatPath.value === nav.session(sessionID)) lastChatPath.value = nav.home
    }
    // Keep the unresolved reference visible so the user can remove it.
    // Never silently send a draft without the references they selected.
    for (const draft of Object.values(drafts.value)) {
      for (const item of draft.quoted || []) {
        if (item.sessionID && ids.has(item.sessionID)) item.title = ''
      }
    }
    schedules.value = schedules.value.filter(schedule => !schedule.session_id || !ids.has(schedule.session_id))
    wakeDirectory.forgetSessions(ids)
    const listed = sessionQuery.data.value
    if (listed?.some(session => ids.has(session.id))) cache.setQueryData(listSessionsQueryKey(sdk), listed.filter(session => !ids.has(session.id)))
    if (data.value?.sessions.some(session => ids.has(session.id))) cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, sessions: data.value.sessions.filter(session => !ids.has(session.id)) })
  }
  function forgetAgent(id: string) {
    schedules.value = schedules.value.filter(schedule => schedule.agent_id !== id)
    wakeDirectory.forgetAgent(id)
    const owned = [...sessions.value, ...Object.values(sessionViews.value), ...Object.values(drafts.value).flatMap(draft => draft.session ? [draft.session] : [])]
    const ids = new Set([...owned.filter(session => session.agent_id === id).map(session => session.id), ...sessionCatalog.agent(id)])
    for (const sessionID of ids) if (!deletedSessions.value.has(sessionID)) forgetSession(sessionID)
    for (const key of Object.keys(drafts.value)) if (key === `new:${id}` || key.startsWith(`new:${id}:`)) delete drafts.value[key]
    if (data.value) cache.setQueryData(bootstrapQueryKey(sdk), { ...data.value, agents: data.value.agents.filter(agent => agent.id !== id) })
  }
  async function refreshSessions() { await sessionQuery.refetch() }
  const statuses = computed(() => Object.fromEntries((sessionQuery.data.value ?? []).filter(session => !deletedSessions.value.has(session.id)).map(s => [s.id, sessionWithMetadata(s, sessionViews.value[s.id])])))
  return { sessionGroups, saveSessionGroup, deleteSessionGroup, newSessionGroupID, chatTitles, authorized, initialPending, initialError, readPreferences, lastChatPath, drafts, selectingModelIDs, data, timezone, timezoneCompatible, displayTimezone, agents, activeAgentID, workGraphEnabled, computers, models, availableModels, sessions, sessionViews, deletedSessions, statuses, sidebar, dark, query, refresh, refreshSessions, preferences, refreshNetwork, networkSettings, presentation, forgetSession, forgetAgent, schedules, schedulesReady, schedulesError, refreshSchedules, saveSchedule, deleteSchedule, wakeEndpoints }
})

if (import.meta.hot) import.meta.hot.accept(acceptHMRUpdate(useAppStore, import.meta.hot))
