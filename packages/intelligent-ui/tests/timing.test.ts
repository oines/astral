import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { Compiler } from '../src/compiler'
import type { LiveChild, LiveEvent, LiveNode } from '../src/ir'
import { Program } from '../src/program'
import { renderTree } from '../src/renderer'
import pomodoro from './examples/pomodoro.jsx.txt?raw'
import stopwatch from './examples/stopwatch.jsx.txt?raw'

const active = new Set<Program>()
beforeEach(() => {
  vi.useFakeTimers({
    now: Date.UTC(2026, 11, 22),
    toFake: ['Date', 'performance', 'setTimeout', 'clearTimeout', 'setInterval', 'clearInterval'],
  })
})
afterEach(() => {
  try {
    for (const app of active) app.dispose()
    expect(vi.getTimerCount()).toBe(0)
  } finally {
    active.clear()
    vi.useRealTimers()
  }
})

function nodes(tree: readonly LiveChild[], type: string): LiveNode[] {
  return tree.flatMap(node => typeof node === 'string' ? [] : [
    ...(node.type === type ? [node] : []), ...nodes(node.children, type),
  ])
}

function example(source: string, streaming = false) {
  const compiler = new Compiler()
  let current = compiler.update(source, streaming)!
  let tree: readonly LiveChild[] = []
  let failures = 0
  const app = new Program(failed => {
    if (failed) failures++
    else draw()
  })
  function draw() {
    const next = app.render(current)
    renderTree(next, { id: 'timer' })
    app.commit()
    tree = next
  }
  active.add(app)
  app.show(true)
  draw()
  return {
    get failures() { return failures },
    text: (type: string) => nodes(tree, type).map(node => node.children.join('')),
    value: () => nodes(tree, 'Stat')[0]?.props.value,
    event(type = 'Button', index = 0, ...input: Parameters<LiveEvent>) {
      const { props } = nodes(tree, type)[index]!
      return ((props.onChange ?? props.onClick) as LiveEvent)(...input)
    },
    finish(suffix: string) {
      current = compiler.update(source + suffix, false)!
      draw()
    },
    show(visible: boolean) { app.show(visible) },
    dispose() {
      app.dispose()
      active.delete(app)
    },
  }
}

// With no browser RAF, the scheduler wakes for an effect on the next millisecond.
const advance = (ms: number) => vi.advanceTimersByTime(ms)

describe('timed illustrations', () => {
  it('preserves the running interval through appends and cleans up before changing dependencies', () => {
    const app = example(`
const [n,setN] = useState(0)
const [step,setStep] = useState(1)
const log = React.useRef("")
React.useEffect(() => {
  log.current = log.current + "+" + step
  const id = window.setInterval(() => setN(x => x + step), 100)
  return () => { window.clearInterval(id); log.current = log.current + "-" + step }
}, [step])
<Stack><Slider value={step} onChange={setStep}/><Stat value={n}/><Text>{log.current}</Text>`, true)
    advance(51)
    app.finish('<Text>done</Text></Stack>')
    advance(50)
    expect(app.value()).toBe(1)
    expect(app.text('Text')).toEqual(['+1', 'done'])
    advance(100)
    expect(app.event('Slider', 0, 2)).toBe(true)
    advance(201)
    expect(app.value()).toBe(6)
    expect(app.text('Text')).toEqual(['+1-1+2', 'done'])
    expect(app.failures).toBe(0)
  })

  it('shares one wakeup across panels, clamps tight intervals and skips hidden ticks', () => {
    const source = `
const [n,setN] = useState(0)
useEffect(() => { setInterval(() => setN(v => v + 1), 0) }, [])
<Stat value={n}/>`
    const a = example(source), b = example(source)
    expect(vi.getTimerCount()).toBe(1)
    advance(16)
    expect(a.value()).toBe(0)
    advance(1)
    expect([a.value(), b.value()]).toEqual([1, 1])
    a.dispose()
    b.show(false)
    expect(vi.getTimerCount()).toBe(0)
    advance(60_000)
    b.show(true)
    advance(1)
    expect([a.value(), b.value()]).toEqual([1, 2])
    expect(vi.getTimerCount()).toBe(1)
  })

  it('cancels timeouts, passes callback arguments and schedules animation frames from events', () => {
    const app = example(`
const [n,setN] = useState(0)
useLayoutEffect(() => {
  clearTimeout(setTimeout(() => setN(-1), 30))
  setTimeout((a,b) => setN(a + b), 20, 2, 3)
}, [])
const animate = () => {
  requestAnimationFrame(t => setN(t === performance.now() ? t : -1))
  cancelAnimationFrame(requestAnimationFrame(() => setN(-2)))
}
<Stack><Button onClick={animate}/><Stat value={n}/></Stack>`)
    advance(31)
    expect(app.value()).toBe(5)
    expect(app.event()).toBe(true)
    advance(1)
    expect(app.value()).toBe(performance.now())
    expect(vi.getTimerCount()).toBe(0)
  })

  it('runs a frame loop one frame at a time and stops it when disposed', () => {
    const app = example(`
const [n,setN] = useState(0)
useEffect(() => {
  let frame
  const draw = () => {
    setN(v => v + 1)
    frame = requestAnimationFrame(draw)
  }
  frame = requestAnimationFrame(draw)
  return () => cancelAnimationFrame(frame)
}, [])
<Stat value={n}/>`)
    advance(1)
    expect(app.value()).toBe(0)
    advance(3)
    expect(app.value()).toBe(3)
    app.dispose()
    advance(100)
    expect(app.value()).toBe(3)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('removes jobs owned by an unmounted component even when its cleanup omits clearInterval', () => {
    const app = example(`
function Pulse({report}) {
  useEffect(() => {
    setInterval(() => report(x => x + 1), 20)
    return () => report(x => x + 100)
  }, [])
  return <Text>active</Text>
}
const [visible,show] = useState(true)
const [n,setN] = useState(0)
<Stack><Switch checked={visible} onChange={show}/>{visible && <Pulse report={setN}/>}<Stat value={n}/></Stack>`)
    advance(41)
    expect(app.value()).toBe(2)
    expect(app.event('Switch', 0, false)).toBe(true)
    advance(100)
    expect(app.value()).toBe(102)
    expect(vi.getTimerCount()).toBe(0)
    expect(app.event('Switch', 0, true)).toBe(true)
    advance(21)
    expect(app.value()).toBe(103)
    expect(app.failures).toBe(0)
  })
})

describe('clock examples', () => {
  it('pauses, resumes and resets the stopwatch, including elapsed time while out of view', () => {
    const watch = example(stopwatch)
    const time = () => watch.text('Text')[1]
    expect(time()).toBe('00:00')
    expect(watch.event()).toBe(true)
    advance(2250)
    expect(time()).toBe('00:02')
    expect(watch.event()).toBe(true)
    advance(30_000)
    expect(time()).toBe('00:02')
    expect(watch.text('Button')).toEqual(['继续', '重置'])
    expect(vi.getTimerCount()).toBe(0)
    expect(watch.event()).toBe(true)
    advance(1)
    watch.show(false)
    advance(60_000)
    watch.show(true)
    advance(1)
    expect(time()).toBe('01:02')
    expect(watch.event('Button', 1)).toBe(true)
    advance(2000)
    expect(time()).toBe('00:00')
    expect(vi.getTimerCount()).toBe(0)
    expect(watch.failures).toBe(0)
  })

  it('counts each finished focus or rest once, clamps at zero and switches modes without a stale tick', () => {
    const timer = example(pomodoro)
    const check = (time: string, status: string) => expect(timer.text('text')).toEqual([time, status])
    const toggle = () => expect(timer.event()).toBe(true)
    const mode = (index: number) => expect(timer.event('Tabs', 0, index)).toBe(true)
    function skip(ms: number) {
      timer.show(false)
      advance(ms)
      timer.show(true)
      advance(2)
    }
    check('25:00', '专注时间')
    toggle()
    advance(2250)
    check('24:58', '专注中')
    toggle()
    advance(5000)
    check('24:58', '已暂停')
    toggle()
    advance(1001)
    check('24:57', '专注中')
    skip(25 * 60_000)
    check('00:00', '已完成')
    expect(timer.text('Text')).toEqual(['专注 1 次', '休息 0 次'])
    expect(vi.getTimerCount()).toBe(0)
    toggle()
    advance(1001)
    check('24:59', '专注中')
    mode(2)
    advance(2000)
    check('15:00', '长休息时间')
    mode(1)
    toggle()
    advance(1001)
    check('04:59', '休息中')
    skip(298_000)
    check('00:01', '休息中')
    advance(1000)
    check('00:00', '已完成')
    expect(timer.event('Button', 1)).toBe(true)
    advance(2000)
    check('05:00', '短休息时间')
    expect(timer.text('Text')).toEqual(['专注 1 次', '休息 1 次'])
    expect(timer.failures).toBe(0)
    expect(vi.getTimerCount()).toBe(0)
  })
})

describe('timing isolation', () => {
  it('restores refs, canceled jobs and state when an event fails to render', () => {
    const app = example(`
const [n,setN] = useState(0)
const id = useRef(null)
useEffect(() => { id.current = setInterval(() => setN(x => x + 1), 30) }, [])
const fail = () => {
  clearInterval(id.current)
  id.current = setTimeout(() => setN(999), 16)
  setN(-1)
}
const value = n < 0 ? missing() : n
<Stack><Button onClick={fail}/><Button onClick={() => clearInterval(id.current)}/><Stat value={value}/></Stack>`)
    advance(1)
    expect(app.event()).toBe(false)
    expect(app.failures).toBe(1)
    advance(30)
    expect(app.value()).toBe(1)
    expect(app.event('Button', 1)).toBe(true)
    advance(100)
    expect(app.value()).toBe(1)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('stops a failing callback and rolls back its work without canceling unrelated jobs', () => {
    const app = example(`
const [n,setN] = useState(0)
useEffect(() => {
  setInterval(() => { setN(10); setTimeout(() => setN(99), 16); missing() }, 20)
  setTimeout(() => setN(x => x + 1), 35)
}, [])
<Stat value={n}/>`)
    advance(21)
    expect(app.value()).toBe(0)
    advance(100)
    expect(app.value()).toBe(1)
    expect(app.failures).toBe(1)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('bounds an effect that repeatedly updates its own dependency', () => {
    const app = example(`
const [n,setN] = useState(0)
useEffect(() => setN(n+1), [n])
<Stat value={n}/>`)
    advance(100)
    expect(app.failures).toBe(1)
    expect(vi.getTimerCount()).toBe(0)
  })

  it('keeps host performance data out of the illustration', () => {
    const app = example('<Text>{typeof performance.memory} {typeof window.performance.getEntries}</Text>')
    expect(app.text('Text')).toEqual(['undefined undefined'])
  })

  it.each(['setTimeout(() => 0, 1)', 'useEffect(1, [])', 'useEffect(() => {}, 1)',
    'window.location', 'window.fetch("https://example.com")', 'useRef(1).current = 2',
  ])('rejects render-time misuse %#', code => {
    expect(() => example(code + '\n<Text/>')).toThrow()
  })

  it.each(['setInterval("code", 10)', 'setTimeout(() => {}, Infinity)',
    'for (let i=0; i<17; i++) setTimeout(() => {}, 100)',
  ])('rolls back invalid or excessive scheduling %#', code => {
    const app = example('useEffect(() => { ' + code + ' }, [])\n<Text/>')
    advance(1)
    expect(app.failures).toBe(1)
    expect(vi.getTimerCount()).toBe(0)
  })
})

it('expires event capabilities but retains ordinary data in a deferred closure', () => {
  const app = example(`
const [v,set] = useState(0)
<Stack><Button onClick={e => {
  setTimeout(() => set(e.clientX), 20)
  setTimeout(() => e.preventDefault(), 30)
  setTimeout(() => e.currentTarget.getBoundingClientRect(), 40)
}}/><Stat value={v}/></Stack>`)
  const run = vi.fn()
  const bounds = vi.fn()
  expect(app.event('Button', 0, { clientX: 12 }, { preventDefault: run, stopPropagation: run }, bounds)).toBe(true)
  advance(45)
  expect(app.value()).toBe(12)
  expect(app.failures).toBe(2)
  expect(run).not.toHaveBeenCalled()
  expect(bounds).not.toHaveBeenCalled()
})

it('reclaims timers started directly from a removed component’s controls', () => {
  const app = example(`
function Pulse({inc}) {
  return <Button onClick={() => setInterval(() => inc(v=>v+1),20)}>start</Button>
}
const [show,change] = useState(true)
const [n,setN] = useState(0)
<Stack><Switch checked={show} onChange={change}/>{show && <Pulse inc={setN}/>}<Stat value={n}/></Stack>`)
  expect(app.event()).toBe(true)
  advance(40)
  expect(app.value()).toBe(2)
  expect(app.event('Switch', 0, false)).toBe(true)
  advance(100)
  expect(app.value()).toBe(2)
  expect(app.failures).toBe(0)
  expect(vi.getTimerCount()).toBe(0)
})

it('does not run cleanup from an effect whose setup failed to commit', () => {
  const app = example(`
const [n,setN] = useState(0)
const [run,setRun] = useState(true)
useEffect(() => { if (!run) return; setN(-1); return () => setN(v => v + 1) }, [run])
const value = n < 0 ? missing() : n
<Stack><Switch checked={run} onChange={setRun}/><Stat value={value}/></Stack>`)
  advance(1)
  expect(app.failures).toBe(1)
  expect(app.event('Switch', 0, false)).toBe(true)
  advance(10)
  expect(app.value()).toBe(0)
})

it('catches up on first display even if hidden before the effect could start', () => {
  const timer = example(pomodoro)
  expect(timer.event()).toBe(true)
  timer.show(false)
  advance(26 * 60_000)
  timer.show(true)
  advance(2)
  expect(timer.text('text')).toEqual(['00:00', '已完成'])
  expect(vi.getTimerCount()).toBe(0)
})

it('accounts for a sleeping device whose monotonic clock was suspended', () => {
  const timer = example(pomodoro)
  timer.event()
  advance(20)
  timer.show(false)
  vi.setSystemTime(Date.now() + 26 * 60_000)
  timer.show(true)
  advance(2)
  expect(timer.text('text')).toEqual(['00:00', '已完成'])
  expect(timer.text('Text')).toEqual(['专注 1 次', '休息 0 次'])
  expect(vi.getTimerCount()).toBe(0)
})
