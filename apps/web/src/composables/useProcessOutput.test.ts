import { effectScope, nextTick, ref } from 'vue'
import { afterEach, expect, it, vi } from 'vitest'
import { useProcessOutput } from './useProcessOutput'

class Stream extends EventTarget {
  static all: Stream[] = []
  onerror?: () => void
  close = vi.fn()
  constructor(public url: string) { super(); Stream.all.push(this) }
  send(name: string, value: unknown) { this.dispatchEvent(new MessageEvent(name, { data: JSON.stringify(value) })) }
}
afterEach(() => { vi.unstubAllGlobals(); vi.useRealTimers(); Stream.all = [] })

it('recovers process output from a new snapshot and drops stale frames, pending chunks and retries', async () => {
  vi.useFakeTimers()
  vi.stubGlobal('EventSource', Stream)
  const scope = effectScope()
  const executionID = ref('first')
  const process = scope.run(() => useProcessOutput({ sessionID: ref('a/b'), executionID, enabled: ref(true) }))!
  const first = Stream.all[0]!
  expect(first.url).toBe('/api/v1/sessions/a%2Fb/processes/first/output')
  first.send('snapshot', { output: 'one', running: true })
  first.send('update', { chunk: ' two' })
  first.onerror!()
  expect(process.output.value).toBe('one two')
  await vi.advanceTimersByTimeAsync(3000)
  const next = Stream.all[1]!
  next.send('snapshot', { output: 'restored', running: true })
  first.send('snapshot', { output: 'stale' })
  expect(process.output.value).toBe('restored')
  next.send('update', { chunk: ' three' })
  executionID.value = 'second'
  await nextTick()
  expect(next.close).toHaveBeenCalledOnce()
  expect(process.output.value).toBeUndefined()
  const current = Stream.all[2]!
  current.send('snapshot', { output: 'new', running: true })
  current.send('update', { chunk: ' output' })
  current.send('done', { exit_code: 0 })
  expect(process.output.value).toBe('new output')
  expect(process.exitCode.value).toBe(0)
  expect(process.running.value).toBe(false)
  executionID.value = 'third'
  await nextTick()
  Stream.all[3]!.onerror!()
  scope.stop()
  await vi.advanceTimersByTimeAsync(5000)
  expect(Stream.all).toHaveLength(4)
})
