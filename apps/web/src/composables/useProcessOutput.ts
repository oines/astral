import { useAstralConnection } from '../connection'
import { onScopeDispose, ref, watch, type Ref } from 'vue'
import { useDelayedPending } from '@astral/ui'

import type { AstralInternalHarnessProcessOutputSnapshot as ProcessOutputSnapshot, AstralInternalHarnessProcessOutputUpdate as ProcessOutputUpdate } from '@astral/sdk'

const MAX_CLIENT_OUTPUT_CHARS = 128_000
export interface ProcessOutputPosition { generation: number; end: number }

export function useProcessOutput(options: {
  sessionID: Ref<string>
  executionID: Ref<string>
  enabled: Ref<boolean>
}) {
  const connectionConfig = useAstralConnection()
  const output = ref<string | undefined>(undefined)
  const position = ref<ProcessOutputPosition>()
  const running = ref<boolean | undefined>(undefined)
  const exitCode = ref<number | undefined>(undefined)
  const error = ref('')
  const truncated = ref(false)
  const loading = ref(false)
  const waiting = useDelayedPending(loading)
  let source: EventSource | undefined
  let generation = 0
  let end = 0
  let chunks: string[] = []
  let pendingLength = 0
  let frame: number | undefined
  let timer: ReturnType<typeof setTimeout> | undefined
  let retry: ReturnType<typeof setTimeout> | undefined

  function cancelPending() {
    if (frame !== undefined) cancelAnimationFrame(frame)
    clearTimeout(timer)
    frame = undefined
    timer = undefined
    chunks = []
    pendingLength = 0
  }

  function flush() {
    const chunk = chunks.join('')
    cancelPending()
    if (!chunk) return
    end += chunk.length
    output.value = ((output.value ?? '') + chunk).slice(-MAX_CLIENT_OUTPUT_CHARS)
    position.value = { generation, end }
  }

  function replace(content: string) {
    cancelPending()
    end = content.length
    output.value = content
    position.value = { generation: ++generation, end }
  }

  function close() {
    clearTimeout(retry)
    cancelPending()
    if (source) {
      source.close()
      source = undefined
    }
    loading.value = false
  }

  function connect() {
    close()
    if (!options.enabled.value || !options.sessionID.value || !options.executionID.value) return
    loading.value = true
    const url = `/api/v1/sessions/${encodeURIComponent(options.sessionID.value)}/processes/${encodeURIComponent(options.executionID.value)}/output`
    const stream = connectionConfig.events(url)
    source = stream

    stream.addEventListener('snapshot', event => {
      if (source !== stream) return
      try {
        const snap = JSON.parse((event as MessageEvent<string>).data) as ProcessOutputSnapshot
        replace(snap.output)
        running.value = snap.running
        exitCode.value = snap.exit_code
        error.value = snap.error || ''
        truncated.value = Boolean(snap.truncated)
      } finally {
        loading.value = false
      }
    })

    stream.addEventListener('update', event => {
      if (source !== stream) return
      const update = JSON.parse((event as MessageEvent<string>).data) as ProcessOutputUpdate
      if (update.reset) {
        replace(update.output ?? '')
      } else if (update.chunk) {
        chunks.push(update.chunk)
        pendingLength += update.chunk.length
        if (pendingLength >= MAX_CLIENT_OUTPUT_CHARS) flush()
        else if (timer === undefined) {
          if (typeof requestAnimationFrame === 'function') frame = requestAnimationFrame(flush)
          // Hidden tabs can suspend animation frames indefinitely.
          timer = setTimeout(flush, frame === undefined ? 16 : 100)
        }
      }
      if (update.truncated) truncated.value = true
    })

    stream.addEventListener('done', event => {
      if (source !== stream) return
      try {
        flush()
        const done = JSON.parse((event as MessageEvent<string>).data) as ProcessOutputUpdate
        running.value = false
        if (done.exit_code !== undefined) exitCode.value = done.exit_code
        if (done.error) error.value = done.error
        if (done.truncated) truncated.value = true
      } finally {
        close()
      }
    })

    stream.onerror = () => {
      if (source !== stream) return
      flush()
      close()
      if (running.value !== false) retry = setTimeout(connect, 3000)
    }
  }

  watch([options.enabled, options.sessionID, options.executionID], ([enabled, session, execution], [, oldSession, oldExecution]) => {
    if (session !== oldSession || execution !== oldExecution) {
      output.value = position.value = running.value = exitCode.value = undefined
      error.value = ''
      truncated.value = false
    }
    if (enabled) connect()
    else close()
  }, { immediate: true })

  onScopeDispose(close)

  return { output, position, running, exitCode, error, truncated, waiting }
}
