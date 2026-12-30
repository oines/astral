import { afterEach, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, shallowReactive, shallowRef } from 'vue'
import { mountComponent } from '../test/mount-component'
import { layoutWork, nodeHeight, nodeWidth, type WorkLayout, type WorkPoint, type WorkViewport } from '../lib/work-layout'
import { useWorkViewport, type MapProps } from './useWorkViewport'

vi.mock('@vueuse/core', async () => {
  const { ref } = await import('vue')
  return { useElementSize: () => ({ width: ref(800), height: ref(440) }) }
})
vi.mock('../stores/auth', () => ({ useAuthStore: () => ({}) }))
vi.mock('../connection', () => ({ useAstralConnection: () => ({ url: () => '' }) }))

function graph(parents: number[], running: number[] = []): Pick<MapProps, 'points' | 'nodes'> {
  const points = parents.map((parent, i) => ({ id: 'w_' + (i + 1), refs: parent ? ['w_' + parent] : [], time: i + 1 }))
  return {
    points,
    nodes: new Map(points.map(({ id, refs, time }) => [id, {
      id, refs, title: id, version: 1, revision: time, session_id: time <= 2 ? 'current' : 'other',
      created_at: '', updated_at: '', observed_at: '', status: running.includes(time) ? 'running' : 'failed',
    }])),
  }
}

function mount(parents: number[], running: number[] = [], selected: string[] = [], storage = new Map<string, string>()) {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  vi.stubGlobal('sessionStorage', {
    getItem: (key: string) => storage.get(key) ?? null,
    setItem: (key: string, value: string) => storage.set(key, value),
    removeItem: (key: string) => storage.delete(key),
  })
  vi.stubGlobal('localStorage', { getItem: () => null, setItem() {} })
  const props = shallowReactive<MapProps>({
    bot: 'bot', session: 'current', selected, focus: [], ...graph(parents, running),
  })
  let view!: ReturnType<typeof useWorkViewport>
  const { unmount } = mountComponent(defineComponent({
    setup() {
      view = useWorkViewport(props, shallowRef(null))
      return () => h('div')
    },
  }))
  return { props, view, unmount }
}

afterEach(() => {
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

it('counts only offscreen runs and fits them together across regions without following or selecting', ({ onTestFinished }) => {
  const { props, view, unmount } = mount([0, 1, 0, 3, 0, 5], [2, 4, 6], ['w_1'])
  onTestFinished(unmount)
  const p = view.branch('w_2')!
  view.scale.value = 1
  view.panX.value = 300 - p.x
  view.panY.value = 220 - p.y
  expect(view.runningAway.value).toBe(2)
  const scans = vi.spyOn(props.nodes, 'values')
  view.panX.value -= 10
  expect(view.runningAway.value).toBe(2)
  expect(scans).not.toHaveBeenCalled()
  view.locateRunning()
  expect(view.runningAway.value).toBe(0)
  expect(view.follow.value).toBe(false)
  expect(props.selected).toEqual(['w_1'])
  const { x, y, w, h } = view.bounds.value
  for (const id of ['w_2', 'w_4', 'w_6']) {
    const point = view.branch(id)!
    expect(point.x).toBeGreaterThanOrEqual(x)
    expect(point.x + nodeWidth).toBeLessThanOrEqual(x + w)
    expect(point.y).toBeGreaterThanOrEqual(y)
    expect(point.y + nodeHeight).toBeLessThanOrEqual(y + h)
  }
  view.panX.value = 2000
  expect(view.runningAway.value).toBe(3)
  props.nodes = new Map([...props.nodes].map(([id, n]) => [id, { ...n, status: '' }]))
  expect(view.runningAway.value).toBe(0)
  expect(view.panX.value).toBe(2000)
})

it('opens an old map at a readable scale, then restores the user’s own adaptive view', ({ onTestFinished }) => {
  const storage = new Map([['astral.work.view.["",null,"bot","current"]', JSON.stringify({ id: 'w_1', x: 0, y: 0, scale: 0.12 })]])
  const parents = [0, 1, 1, 1, 1]
  const first = mount(parents, [], [], storage)
  expect(first.view.scale.value).toBeGreaterThanOrEqual(.9)
  first.view.zoom(.35, 120, 150)
  first.unmount()
  const second = mount(parents, [], [], storage)
  onTestFinished(second.unmount)
  expect(second.view.scale.value).toBe(first.view.scale.value)
  expect(second.view.panX.value).toBeCloseTo(first.view.panX.value)
  expect(second.view.panY.value).toBeCloseTo(first.view.panY.value)
})

it('keeps the selected branch at its screen position when new siblings arrive', async ({ onTestFinished }) => {
  vi.useFakeTimers()
  const { props, view, unmount } = mount([0, 1, 1, 1, 1])
  onTestFinished(unmount)
  props.selected = ['w_1']
  await nextTick()
  expect(view.follow.value).toBe(false)
  const original = view.layout.value
  const placement = original.regions[0]!.placement!
  const point = () => view.branch('w_1')!
  view.zoom(1.1)
  const k = view.scale.value
  view.panX.value = 32 - point().x * k
  view.panY.value = 170 - point().y * k
  for (let count = 5; count <= 10; count++) {
    Object.assign(props, graph([0, ...Array(count).fill(1)]))
    await nextTick()
    vi.advanceTimersByTime(4)
  }
  expect(view.layout.value).toBe(original)
  vi.advanceTimersByTime(150)
  expect(view.layout.value.points).toHaveLength(11)
  expect(view.layout.value.regions[0]!.placement).toEqual(placement)
  expect(view.scale.value).toBe(k)
  expect(view.panX.value + point().x * k).toBeCloseTo(32)
  expect(view.panY.value + point().y * k).toBeCloseTo(170)
})

it('reconsiders direction when the canvas shape changes while keeping the reading anchor', async ({ onTestFinished }) => {
  vi.useFakeTimers()
  const { view, unmount } = mount([0, 1, 2, 3, 4, 5], [], ['w_3'])
  onTestFinished(unmount)
  const shape = () => view.layout.value.regions[0]!.placement!.flow
  expect(shape()).toBe('down')
  view.zoom(1.6)
  const dx = view.panX.value + view.branch('w_3')!.x * view.scale.value - view.width.value / 2
  const dy = view.panY.value + view.branch('w_3')!.y * view.scale.value - view.height.value / 2
  view.width.value = 1720
  view.height.value = 300
  await nextTick()
  expect(shape()).toBe('right')
  expect(view.panX.value + view.branch('w_3')!.x * view.scale.value - view.width.value / 2).toBeCloseTo(dx)
  expect(view.panY.value + view.branch('w_3')!.y * view.scale.value - view.height.value / 2).toBeCloseTo(dy)
  view.width.value = 2400
  await nextTick()
  vi.advanceTimersByTime(200)
  expect(view.panX.value).toBe(Math.round((view.width.value - view.layout.value.width * view.scale.value) / 2))
  expect(view.panY.value).toBe(Math.round((view.height.value - view.layout.value.height * view.scale.value) / 2))
})

it('discards stale Worker layouts and respects a gesture during an automatic update', async ({ onTestFinished }) => {
  vi.useFakeTimers()
  type Job = { serial: number; points: WorkPoint[]; view: WorkViewport }
  const jobs: Job[] = []
  const terminate = vi.fn()
  let answer!: (job: Job) => void
  vi.stubGlobal('Worker', class {
    terminate = terminate
    onmessage!: (event: { data: { serial: number; layout: WorkLayout } }) => void
    postMessage(job: Job) {
      jobs.push(job)
      answer = ({ serial, points, view }) => this.onmessage({ data: { serial, layout: layoutWork(points, view) } })
    }
  })
  const fan = (count: number) => [0, ...Array(count).fill(1)]
  const { props, view, unmount } = mount(fan(32))
  onTestFinished(unmount)
  answer(jobs[0]!)
  const initial = view.layout.value
  Object.assign(props, graph(fan(33)))
  await nextTick()
  vi.advanceTimersByTime(100)
  expect(jobs[1]!.view.previous?.get('w_1')).toEqual(initial.regions[0]!.placement)
  Object.assign(props, graph(fan(34)))
  await nextTick()
  answer(jobs[1]!)
  expect(view.layout.value).toBe(initial)
  vi.advanceTimersByTime(100)
  view.zoom(1.2)
  expect(jobs).toHaveLength(3)
  answer(jobs[2]!)
  expect(jobs[3]!.view.locked).toBe(true)
  answer(jobs[3]!)
  expect(view.layout.value.points).toHaveLength(35)
  view.fit()
  expect(jobs[4]!.view.previous).toBeUndefined()
  answer(jobs[4]!)
  expect(view.bounds.value.h).toBeGreaterThanOrEqual(view.layout.value.height)
  Object.assign(props, graph([]))
  await nextTick()
  expect(terminate).toHaveBeenCalledOnce()
})

it('counts folded runs individually and only expands their ancestor branches', async ({ onTestFinished }) => {
  const { view, unmount } = mount([0, 1, 2, 2, 0, 5], [3, 4])
  onTestFinished(unmount)
  for (const id of ['w_2', 'w_1', 'w_5']) {
    view.toggleFold(id)
    await nextTick()
  }
  expect(view.runningAway.value).toBe(2)
  view.locateRunning()
  await nextTick()
  expect(view.folded.value).toEqual(['w_5'])
  expect(view.runningAway.value).toBe(0)
  expect(view.branch('w_3')).toBeDefined()
  expect(view.branch('w_4')).toBeDefined()
})

it('lets a new gesture interrupt a reveal while a fold is being laid out', async ({ onTestFinished }) => {
  const { view, unmount } = mount([0, 1], [2])
  onTestFinished(unmount)
  view.toggleFold('w_1')
  await nextTick()
  view.locateRunning()
  view.interrupt()
  view.panX.value = 1000
  await nextTick()
  expect(view.panX.value).toBe(1000)
  expect(view.runningAway.value).toBe(1)
})
