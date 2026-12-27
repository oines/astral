import { useAstralConnection } from '../connection'
import { computed, onScopeDispose, ref } from 'vue'
import { useAstralHost } from '../host'
import { defineStore } from 'pinia'
import { useAuthAPI, type AuthStatus } from '../lib/auth'
import { errorText } from '../lib/api'

export const useAuthStore = defineStore('auth', () => {
  const authAPI = useAuthAPI()
  const connectionConfig = useAstralConnection()
  const { identity, onUnauthorized } = useAstralHost()
  const status = ref<AuthStatus | undefined>(identity ? {
    authenticated: true, configured: true, username: identity.user,
    desktop: false, methods: [], passkey_available: false, passwordless: false,
  } : undefined)
  const ready = ref(Boolean(identity))
  let disposed = false
  const error = ref('')
  const authenticated = computed(() => status.value?.authenticated === true)
  let checking: Promise<void> | undefined
  let events: EventSource | undefined
  let eventTimer: ReturnType<typeof setTimeout> | undefined
  function closeEvents() { events?.close(); events = undefined; clearTimeout(eventTimer) }
  function listen() {
    closeEvents()
    if (!authenticated.value || status.value?.desktop) return
    const stream = connectionConfig.events('/api/v1/auth/events')
    events = stream
    stream.addEventListener('revoked', () => {
      if (events !== stream) return
      void refresh()
    })
    stream.onerror = () => {
      if (events !== stream) return
      closeEvents()
      void refresh().then(() => { if (!disposed && authenticated.value) eventTimer = setTimeout(listen, 3000) })
    }
  }
  async function refresh() {
    if (disposed || identity) return
    if (checking) return checking
    checking = (async () => {
      try {
        const next = await authAPI.status()
        if (disposed) return
        const startEvents = next.authenticated && !next.desktop && (!status.value?.authenticated || status.value?.desktop)
        status.value = next
        error.value = ''
        ready.value = true
        if (!next.authenticated) closeEvents()
        else if (startEvents) listen()
      } catch (e) { error.value = errorText(e) }
      finally { checking = undefined }
    })()
    return checking
  }
  function invalidate() {
    if (disposed || status.value?.authenticated === false) return
    if (status.value) status.value = { ...status.value, authenticated: false }
    closeEvents()
    onUnauthorized?.()
    if (!identity) void refresh()
  }
  function focus() { if (ready.value) void refresh() }
  if (!identity) window.addEventListener('focus', focus)
  onScopeDispose(() => {
    disposed = true
    closeEvents()
    window.removeEventListener('focus', focus)
  })
  return { status, ready, error, authenticated, refresh, invalidate }
})
