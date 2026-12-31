import { computed, inject, onBeforeUnmount, onMounted, ref, type InjectionKey } from 'vue'
import { useI18n } from 'vue-i18n'
import { applyServerUpdate, checkServerUpdate, getServerUpdate, type GetServerUpdateResponse } from '@astral/sdk'
import { useAstralConnection } from '../connection'
import { SoftwareUpdates, updateResponse, type SoftwareUpdateState } from '../lib/software-updates'

type UpdateAction = 'check' | 'update' | 'downloads'
export type SoftwareUpdateControls = ReturnType<typeof createSoftwareUpdates>
export const softwareUpdatesKey: InjectionKey<SoftwareUpdateControls> = Symbol('Software updates')

function map(value: GetServerUpdateResponse): SoftwareUpdateState {
  return {
    phase: value.phase, currentVersion: value.current_version, version: value.version, percent: value.percent,
    error: value.error, retry: value.retry, unavailable: value.unavailable, manager: value.manager,
    operationId: value.operation_id, operationVersion: value.operation_version, operationState: value.operation_state,
  }
}

// The authenticated workspace owns one monitor across cached routes. Standalone
// pages can also own their monitor when mounted outside AstralRoot.
export function useSoftwareUpdates() {
  return inject(softwareUpdatesKey, createSoftwareUpdates, true)
}

export function createSoftwareUpdates() {
  const { sdk } = useAstralConnection()
  const { t } = useI18n()
  const bridge = window.astralDesktop
  const state = ref<SoftwareUpdateState>()
  const error = ref('')
  const pending = ref<UpdateAction>()
  const waiting = ref(false)
  const controlled = ref(false)
  let storage: Storage | undefined
  try { storage = window.sessionStorage } catch { /* Storage is optional. */ }
  const monitor = new SoftwareUpdates({
    subscribe: bridge?.updates?.onState,
    state: async () => map(await updateResponse(getServerUpdate({ ...sdk, signal: AbortSignal.timeout(10_000), throwOnError: false }))),
    check: async () => map(await updateResponse(checkServerUpdate({ ...sdk, signal: AbortSignal.timeout(60_000), throwOnError: false }))),
    apply: async () => map(await updateResponse(applyServerUpdate({ ...sdk, signal: AbortSignal.timeout(10_000), throwOnError: false }))),
  }, storage)
  monitor.onChange = () => {
    state.value = monitor.state
    error.value = monitor.error
    waiting.value = monitor.waiting
    controlled.value = monitor.busy
  }
  monitor.onUpdated = () => { window.location.reload() }
  function refreshWhenVisible() {
    if (!document.hidden && !monitor.busy && monitor.state?.phase !== 'unavailable') void monitor.refresh()
  }
  onMounted(() => {
    void monitor.start()
    document.addEventListener('visibilitychange', refreshWhenVisible)
  })
  onBeforeUnmount(() => {
    document.removeEventListener('visibilitychange', refreshWhenVisible)
    monitor.stop()
  })
  const phase = computed(() => state.value?.phase || 'idle')
  const busy = computed(() => controlled.value || Boolean(pending.value) || ['checking', 'downloading', 'installing'].includes(phase.value))
  const progress = computed(() => {
    const value = state.value?.percent
    if (phase.value !== 'downloading' || waiting.value || value === undefined || !Number.isFinite(value)) return
    return Math.max(0, Math.min(100, Math.floor(value)))
  })
  const action = computed<UpdateAction>(() => {
    if (phase.value === 'unavailable') return 'downloads'
    if (pending.value === 'update' || phase.value === 'available' || phase.value === 'error' && state.value?.retry === 'update') return 'update'
    return 'check'
  })
  const actionLabel = computed(() => {
    if (waiting.value) return 'desktopUpdateWaiting'
    if (phase.value === 'downloading') return 'desktopUpdateDownloadingLabel'
    if (phase.value === 'installing') return 'desktopUpdateInstalling'
    if (phase.value === 'checking' || pending.value === 'check' || pending.value === 'update') return 'desktopUpdate_checking'
    if (action.value === 'downloads') return 'desktopUpdateDownloads'
    if (phase.value === 'error') return action.value === 'update' ? 'desktopUpdateRetryUpdate' : 'desktopUpdateRetryCheck'
    return action.value === 'update' ? 'desktopUpdateUpdate' : 'desktopUpdateCheck'
  })
  const description = computed(() => {
    if (waiting.value || pending.value || ['idle', 'checking', 'installing', 'error'].includes(phase.value)) return undefined
    if (phase.value === 'unavailable') {
      const reason = state.value?.unavailable
      return t(`desktopUpdateUnavailable_${['development', 'package', 'windows-zip', 'signature'].includes(reason || '') ? reason : 'unmanaged'}`)
    }
    if (phase.value === 'downloading') return progress.value !== undefined ? t('desktopUpdateDownloading', { version: state.value?.version, percent: progress.value }) : undefined
    if (phase.value === 'available') return t('desktopUpdateAvailable', { version: state.value?.version })
    return t(`desktopUpdate_${phase.value}`)
  })
  const failure = computed(() => {
    if (busy.value) return ''
    return error.value || state.value?.error || (phase.value === 'error' ? t(action.value === 'update' ? 'desktopUpdateFailedUpdate' : 'desktopUpdateFailedCheck') : '')
  })
  async function act(intent: UpdateAction = action.value) {
    if (busy.value) return
    error.value = ''
    pending.value = intent
    try {
      if (intent === 'downloads') {
        if (bridge) await bridge.openExternal('https://github.com/oines/astral/releases/latest')
        else window.open('https://github.com/oines/astral/releases/latest', '_blank', 'noopener,noreferrer')
      } else await monitor.act(intent)
    } catch (value) { error.value = value instanceof Error ? value.message : String(value) }
    finally { pending.value = undefined }
  }
  return { state, error, waiting, busy, phase, action, actionLabel, description, progress, failure, act }
}
