import type { SessionState } from './session-state'

// Match the Host's rough four UTF-8 bytes/token fallback. Count only the
// arriving fragment, without allocating a byte buffer or tokenizing history.
export function deltaBytes(text: string): number {
  let bytes = 0
  for (let i = 0; i < text.length; i++) {
    const code = text.charCodeAt(i)
    if (code < 128) bytes++
    else if (code < 2048) bytes += 2
    else if (code >= 0xd800 && code <= 0xdbff && (text.codePointAt(i) ?? 0) > 0xffff) { bytes += 4; i++ }
    else bytes += 3
  }
  return bytes
}

export function liveOutput(state: SessionState) {
  const view = state.view
  if (!view?.run_progress || !view.run_id) return
  const progress = view.run_progress
  const attempt = view.attempt
  const preview = attempt?.state === 'running' && attempt.purpose === 'generation'
    ? state.previews[attempt.attempt_id] : undefined
  const bytes = preview?.runID === view.run_id ? preview.outputBytes ?? 0 : 0
  return {
    tokens: progress.output_tokens + Math.ceil(bytes / 4),
    estimated: !!progress.estimated || bytes > 0,
  }
}
