import { useAstralHost } from '../host'
import { useAstralConnection } from '../connection'
import { computed, ref, shallowRef, watch } from 'vue'
import { useTimestamp } from '@vueuse/core'
import { createEnrollmentShortCommand, type AstralInternalComputersEnrollmentResult, type AstralInternalHttpapiEnrollmentStatus, type AstralInternalHttpapiShortCommand } from '@astral/sdk'
import { errorText, request } from '../lib/api'
import { useDownloadSource } from '../lib/download-source'

export interface EnrollmentCommandInput {
  result: AstralInternalComputersEnrollmentResult
  enrollment: AstralInternalHttpapiEnrollmentStatus
  serverAddress: string
  active: boolean
  direct?: boolean
  full: string
  platform: 'shell' | 'powershell'
}

// One instance per enrollment. Both operating systems use the same single-use code.
export function useEnrollmentShortCommand(input: EnrollmentCommandInput) {
  const { sdk } = useAstralConnection()
  const { identity } = useAstralHost()
  const source = useDownloadSource()
  const now = useTimestamp({ interval: 1000 })
  const wantShort = ref(true)
  const supported = computed(() => !identity && !input.direct && /^https:\/\//i.test(input.serverAddress.trim()))
  const showShort = computed(() => supported.value && wantShort.value)
  const claimed = computed(() => input.enrollment.short_command_state === 'claimed')
  const enabled = computed(() => input.active && supported.value && source.valid.value
    && input.enrollment.state === 'waiting' && !claimed.value)
  const command = shallowRef<AstralInternalHttpapiShortCommand>()
  const loading = ref(false)
  const error = ref('')
  const expired = ref(false)
  const attempt = ref(0)
  let issuedProxy: string | undefined
  let queue = Promise.resolve()

  watch(() => input.active, active => {
    if (!active) command.value = undefined
  })

  // Ignore the previous code's expiry while its replacement is being issued.
  watch(() => input.enrollment.short_command_state, state => {
    if (!loading.value) expired.value = state === 'expired'
  })

  function regenerate() {
    command.value = undefined
    attempt.value++
  }

  watch([enabled, source.proxy, attempt], ([ready, proxy], [wasReady, previousProxy], onCleanup) => {
    error.value = ''
    loading.value = false
    if (!ready || (command.value && issuedProxy === proxy)) return
    const { token, enrollment } = input.result
    const serverURL = input.serverAddress.trim()
    let current = true
    loading.value = true
    command.value = undefined
    expired.value = false

    // Reissuing a code invalidates the previous one on the Server. Serialize
    // writes and skip superseded edits before they reach the network.
    function issue() {
      queue = queue.then(async () => {
        if (!current) return
        try {
          const value = await request(createEnrollmentShortCommand({ ...sdk,
            path: { id: enrollment.id },
            body: { token, server_url: serverURL, github_proxy: proxy },
          }))
          if (!current) return
          issuedProxy = proxy
          now.value = Date.now()
          command.value = value
        } catch (e) {
          if (current) error.value = errorText(e)
        } finally {
          if (current) loading.value = false
        }
      })
    }

    const debounce = source.preset.value === 'custom' && wasReady !== undefined && previousProxy !== proxy
    const timeout = debounce ? setTimeout(issue, 350) : undefined
    onCleanup(() => { current = false; clearTimeout(timeout) })
    if (!debounce) issue()
  }, { immediate: true })

  const seconds = computed(() => command.value ? Math.ceil((Date.parse(command.value.expires_at) - now.value) / 1000) : 0)
  const shortExpired = computed(() => enabled.value && (expired.value || (!!command.value && seconds.value <= 0)))
  const timeLeft = computed(() => [Math.floor(seconds.value / 60), seconds.value % 60].map(n => String(n).padStart(2, '0')).join(':'))
  const displayed = computed(() => {
    if (!input.active || input.enrollment.state !== 'waiting') return ''
    if (!showShort.value) return input.full
    if (!enabled.value || !command.value || shortExpired.value) return ''
    return input.platform === 'powershell' ? command.value.powershell_command : command.value.command
  })
  return { wantShort, supported, showShort, displayed, claimed, loading, command, shortExpired, timeLeft, error, regenerate }
}
