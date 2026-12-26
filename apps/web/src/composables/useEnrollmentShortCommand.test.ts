import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { effectScope, nextTick, reactive, type EffectScope } from 'vue'
import { resetDownloadSourceState, useDownloadSource } from '../lib/download-source'
import { useEnrollmentShortCommand, type EnrollmentCommandInput } from './useEnrollmentShortCommand'

const issue = vi.hoisted(() => vi.fn())
vi.mock('@astral/sdk', () => ({ createEnrollmentShortCommand: issue }))

let scope: EffectScope
function response(code: string, time = 600_000) {
  return { data: {
    code, command: 'shell ' + code, powershell_command: 'ps ' + code,
    expires_at: new Date(Date.now() + time).toISOString(),
  } }
}
function setup(options: Partial<EnrollmentCommandInput> = {}) {
  const enrollment = {
    id: 'pair-1', container: false, state: 'waiting', created_at: '', expires_at: '', local: false,
    revision: 1, token_hash: '', updated_at: '',
  }
  const input = reactive<EnrollmentCommandInput>({
    result: { enrollment, command: 'shell', powershell_command: 'ps', server_pin: '', token: 'secret' },
    serverAddress: ' https://server.example ', active: true, enrollment, platform: 'shell', full: 'full', ...options,
  })
  return { input, source: useDownloadSource(), ...scope.run(() => useEnrollmentShortCommand(input))! }
}

beforeEach(() => {
  scope = effectScope()
  resetDownloadSourceState()
  vi.useFakeTimers()
  issue.mockReset().mockResolvedValue(response('abc123'))
})
afterEach(() => { scope.stop(); vi.useRealTimers() })

describe('Computer short commands', () => {
  it('uses one code across platforms and full command toggles, then hides it once claimed', async () => {
    const s = setup()
    await vi.advanceTimersByTimeAsync(0)
    expect(issue).toHaveBeenCalledWith({ path: { id: 'pair-1' }, body: { server_url: 'https://server.example', token: 'secret', github_proxy: '' } })
    expect(s.displayed.value).toBe('shell abc123')
    expect(s.timeLeft.value).toBe('10:00')
    s.input.platform = 'powershell'
    expect(s.displayed.value).toBe('ps abc123')
    s.wantShort.value = false
    expect(s.displayed.value).toBe('full')
    s.wantShort.value = true
    s.input.direct = true
    await nextTick()
    expect(s.supported.value).toBe(false)
    s.input.direct = false
    await nextTick()
    expect(s.displayed.value).toBe('ps abc123')
    s.input.enrollment.short_command_state = 'claimed'
    s.source.preset.value = 'edgeone'
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('')
    s.wantShort.value = false
    expect(s.displayed.value).toBe('full')
    expect(issue).toHaveBeenCalledOnce()
  })

  it.each([{ serverAddress: 'http://server.example' }, { direct: true }])('offers only the full command for %o', async options => {
    const s = setup(options)
    await vi.advanceTimersByTimeAsync(0)
    expect(s.supported.value).toBe(false)
    expect(s.displayed.value).toBe('full')
    expect(issue).not.toHaveBeenCalled()
  })

  it('never presents a command that arrived already expired', async () => {
    issue.mockResolvedValueOnce(response('late', -1000))
    const s = setup()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.shortExpired.value).toBe(true)
    expect(s.displayed.value).toBe('')
    s.wantShort.value = false
    expect(s.displayed.value).toBe('full')
  })

  it('reissues after short expiry but never for an expired enrollment', async () => {
    const s = setup()
    await vi.advanceTimersByTimeAsync(0)
    s.input.enrollment.short_command_state = 'expired'
    await nextTick()
    expect(s.displayed.value).toBe('')
    issue.mockResolvedValue(response('new123'))
    s.regenerate()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('shell new123')
    s.input.enrollment.state = 'expired'
    s.regenerate()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('')
    expect(issue).toHaveBeenCalledTimes(2)
  })

  it('serializes mirror changes, debounces custom URLs, and ignores stale results', async () => {
    let deliver!: (value: ReturnType<typeof response>) => void
    issue.mockReturnValueOnce(new Promise(resolve => { deliver = resolve }))
    const s = setup()
    await nextTick()
    s.source.preset.value = 'custom'
    await nextTick()
    s.source.customURL.value = 'https://mirror.example'
    await vi.advanceTimersByTimeAsync(250)
    s.source.customURL.value += '/gh'
    deliver(response('stale'))
    await vi.advanceTimersByTimeAsync(250)
    expect(issue).toHaveBeenCalledOnce()
    expect(s.displayed.value).toBe('')
    await vi.advanceTimersByTimeAsync(150)
    expect(issue).toHaveBeenCalledTimes(2)
    expect(issue.mock.lastCall?.[0].body.github_proxy).toBe('https://mirror.example/gh/')
    expect(s.displayed.value).toBe('shell abc123')
    s.source.customURL.value = 'http://invalid'
    await nextTick()
    expect(s.displayed.value).toBe('')
  })

  it('does not restore the old code after a failed replacement or reopening', async () => {
    const s = setup()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('shell abc123')
    issue.mockRejectedValueOnce(new Error('offline'))
    s.source.preset.value = 'edgeone'
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('')
    expect(s.error.value).toBe('offline')
    issue.mockResolvedValueOnce(response('new123'))
    s.regenerate()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('shell new123')
    s.input.active = false
    await nextTick()
    s.input.active = true
    expect(s.displayed.value).toBe('')
    issue.mockRejectedValueOnce(new Error('offline'))
    await vi.advanceTimersByTimeAsync(0)
    expect(s.displayed.value).toBe('')
    expect(s.error.value).toBe('offline')
  })

  it('keeps full commands usable on failure and discards late responses on close', async () => {
    issue.mockRejectedValueOnce(new Error('offline'))
    const s = setup()
    await vi.advanceTimersByTimeAsync(0)
    expect(s.error.value).toBe('offline')
    s.wantShort.value = false
    expect(s.displayed.value).toBe('full')
    s.regenerate()
    await nextTick()
    s.input.active = false
    await vi.advanceTimersByTimeAsync(0)
    expect(s.command.value).toBeUndefined()
    expect(s.loading.value).toBe(false)
  })
})
