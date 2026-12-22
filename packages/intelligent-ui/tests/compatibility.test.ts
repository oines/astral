import { describe, expect, it } from 'vitest'
import { Compiler } from '../src/compiler'
import { typedCompiler } from '../src/compiler/typed'
import type { LiveChild, LiveEvent, LiveNode } from '../src/ir'
import { Program } from '../src/program'
import { renderTree } from '../src/renderer'
import compound from './examples/compound.jsx.txt?raw'

function nodes(tree: readonly LiveChild[], type: string): LiveNode[] {
  return tree.flatMap(node => typeof node === 'string' ? [] : [
    ...(node.type === type ? [node] : []), ...nodes(node.children, type),
  ])
}

function example(source: string, streaming = false, compiler = new Compiler()) {
  let current = compiler.update(source, streaming)!
  let tree: readonly LiveChild[] = []
  const app = new Program(failed => {
    if (!failed) draw()
  })
  function draw() {
    const next = app.render(current)
    renderTree(next, { id: 'test' })
    tree = next
  }
  draw()
  return {
    get: (type: string) => nodes(tree, type),
    append(suffix: string) {
      current = compiler.update(source + suffix, false)!
      draw()
    },
    event(type: string, index: number, value?: unknown) {
      const { props } = nodes(tree, type)[index]!
      return ((props.onChange ?? props.onClick) as LiveEvent)(value)
    },
  }
}

describe('generated interactive answers', () => {
  it('replays the compound-interest example and checks the entire series after changing each input', () => {
    const app = example(compound)
    expect(app.get('Stat').map(s => s.props.value)).toEqual(['46,610', '36,610', '26,000'])
    for (const [name, n] of [['每年', 1], ['每季度', 4], ['每月', 12], ['每日', 365]] as const) {
      expect(app.event('Select', 0, name)).toBe(true)
      for (const [principal, rate, years] of [[1000, 1, 1], [17000, 6.5, 19], [100000, 20, 40]] as const) {
        for (const [i, value] of [principal, rate, years].entries()) expect(app.event('Slider', i, value)).toBe(true)
        const balance = (y: number) => principal * Math.pow(1 + rate / 100 / n, n * y)
        const values = [balance(years), balance(years) - principal, principal * (1 + rate / 100 * years)]
        expect(app.get('Stat').map(s => s.props.value)).toEqual(values.map(v => Math.round(v).toLocaleString('zh-CN')))
        expect(app.get('Chart')[0]!.props.data).toEqual(Array.from({ length: years + 1 }, (_, x) => ({ x, y: Math.round(balance(x)) })))
      }
    }
  })

  it('keeps keyed components independent across appends and reorderings', () => {
    const app = example(`
function Counter({id, ...rest}) {
  const [n,setN] = React.useState(() => id)
  const up = useCallback(() => setN(prev => prev + 1), [])
  return <Button {...rest} onClick={up}>{n}</Button>
}
const [reverse,toggle] = useState(false)
const ids = reverse ? [3,1] : [1,3]
<Stack><Switch checked={reverse} onChange={toggle} />{ids.map(id => <Counter key={id} id={id} variant="ghost"/>)}`, true)
    const values = () => app.get('Button').map(n => n.children[0])
    expect(app.event('Button', 0)).toBe(true)
    expect(values()).toEqual(['2', '3'])
    app.append('<Text>ready</Text></Stack>')
    expect(values()).toEqual(['2', '3'])
    expect(app.event('Switch', 0, true)).toBe(true)
    expect(values()).toEqual(['3', '2'])
    expect(app.event('Button', 1)).toBe(true)
    expect(values()).toEqual(['3', '3'])
  })

  it('allows nested children, reducers and memoized component expressions', () => {
    const app = example(`
function Boxed({children}) { return <Box>{children}</Box> }
function ButtonCount() {
  const [n,dispatch] = useReducer((s,a) => s + a.step, 3, n => n*2)
  return <Button onClick={() => dispatch({step:2})}>{n}</Button>
}
const item=useMemo(() => <ButtonCount/>,[])
<Boxed>{item}</Boxed>`)
    for (let i = 0; i < 5; i++) {
      expect(app.get('Button')[0]?.children).toEqual([String(6 + i * 2)])
      expect(app.event('Button', 0)).toBe(true)
    }
  })

  it('supports bounded loops, block-scoped closures, local lists and derived state', () => {
    const app = example(`
const [active,setActive] = useState(0)
const buttons = []
let total = 0
for (let i = 1; i <= 4; i++) {
  if (i === 2) continue
  buttons.push(<Button key={i} onClick={() => setActive(i)}>{i}</Button>)
}
for (const n of new Set([1,2,3,3])) total += n
const [head, ...tail] = [1,2,3]
<Stack>{buttons}<Stat value={active + total + head + tail.length}/></Stack>`)
    expect(app.event('Button', 1)).toBe(true)
    expect(app.get('Stat')[0]!.props.value).toBe(12)
  })

  it('handles complete React-style wrappers and TS annotations without evaluating modules', () => {
    const app = example(`
import React, {useState} from 'react'
export default function Example() {
  const [n, setN] = useState(1)
  return <React.Fragment><Button onClick={() => setN(x => x+1)}>{n}</Button></React.Fragment>
}`)
    expect(app.event('Button', 0)).toBe(true)
    expect(app.get('Button')[0]!.children).toEqual(['2'])
    const typed = example(`
type Sample = {value:number}
const Info = ({value}:Sample) => <Stat value={value}/>
const [n,setN]=useState<number>(5)
const data: number[] = [n, 12]
<Stack><Slider value={n} onChange={(v:number)=>setN(v)} /><Info value={data[0]! as number} /></Stack>`, false, typedCompiler())
    expect(typed.event('Slider', 0, 8)).toBe(true)
    expect(typed.get('Stat')[0]!.props.value).toBe(8)
  })

  it('keeps repeated child keys local to their parent across reorderings and late appends', () => {
    const counter = 'function Counter(){ const [n,set]=useState(0); return <Button onClick={()=>set(v=>v+1)}>{n}</Button> }\n'
    const app = example(counter + '<Stack key="a"><Counter/>', true)
    app.append('<Counter/></Stack>')
    expect(app.event('Button', 1)).toBe(true)
    expect(app.get('Button').map(node => node.children[0])).toEqual(['0', '1'])
    const groups = example(counter + '<Stack>{[0,1].map(i => <div key={i}><Counter key="x" /></div>)}</Stack>')
    expect(groups.event('Button', 0)).toBe(true)
    expect(groups.get('Button').map(node => node.children[0])).toEqual(['1', '0'])
    const nested = example(counter + '<Stack>{[0,1].map(i => [0,1].map(j => <Counter key={j} />))}</Stack>')
    expect(new Set(nested.get('Button').map(button => button.key)).size).toBe(4)
  })

  it('retains inline spaces, trailing comments, semicolons and helper declarations', () => {
    const line = example('<Text>{1} {2}</Text> // end')
    expect(line.get('Text')[0]!.children.join('')).toBe('1 2')
    const app = example('export default function App(){return <Value/>};\nfunction Value(){return <Text>ok</Text>};')
    expect(app.get('Text')[0]!.children).toEqual(['ok'])
    const sorted = example('const xs=Array.from({length:3},(_,i)=>3-i); xs.sort((a,b)=>a-b)\n<Text>{xs[0]}</Text>')
    expect(sorted.get('Text')[0]!.children).toEqual(['1'])
  })

  it('contains unsupported formatters without displaying a false numeric result', () => {
    const app = example(`
const [n,setN]=useState(2)
<Stack><Slider value={n} onChange={setN}/><Stat value={n.wrongFormat()}/><Stat value={n.toLocaleString("en", {style:"currency"})}/><Stat value={n*3}/></Stack>`)
    expect(app.get('#unavailable')).toHaveLength(2)
    expect(app.event('Slider', 0, 5)).toBe(true)
    expect(app.get('Stat')[0]!.props.value).toBe(15)
  })

  it('rolls back controls on a failed redraw without losing the next interaction', () => {
    const app = example(`
const [v,send] = useReducer((prev, v) => prev + v, 1)
const value = v === 2 ? missing(v) : v
<Button onClick={send}>{value}</Button>`)
    expect(app.event('Button', 0, 1)).toBe(false)
    expect(app.get('Button')[0]!.children).toEqual(['1'])
    expect(app.event('Button', 0, 2)).toBe(true)
    expect(app.get('Button')[0]!.children).toEqual(['3'])
  })

  it.each(['<Stat value={window.location} />', '<Text>{1..constructor}</Text>',
    '<Stat value={Array(99999).length}/>', 'for(;;){}\n<Text/>', 'while(true){}\n<Text/>',
    'function A() {return <A/>}\n<A/>', 'import { read } from "node:fs"\n<Text/>',
    '<Stat value={new Function("return 1")()}/>', '<Stack><Stat value={eval("1")}/></Stack>',
  ])('keeps unsafe and over-budget inputs outside recoverable boundaries %#', source => {
    expect(() => example(source)).toThrow()
  })
})

describe('local updates', () => {
  it('applies common object and list edits without mutating prior state', () => {
    const app = example(`
const [data,set] = useState({ scores: [1,2,3], turn: 0 })
const edit = () => set(prev => {
  const next = [...prev.scores]
  next[0]++
  const cut = next.splice(1, 1, 10)
  const row = {...prev, ...(false && {turn:100})}
  row.turn += cut[0]
  Object.assign(row, {scores:next})
  return row
})
const ok = 'scores' in data && data != null
<Stack><Button {...false} onClick={edit}/><Text>{ok && data.scores.join(",")} / {data.turn}</Text></Stack>`)
    expect(app.event('Button', 0)).toBe(true)
    expect(app.get('Text')[0]!.children.join('')).toBe('2,10,3 / 2')
    expect(app.event('Button', 0)).toBe(true)
    expect(app.get('Text')[0]!.children.join('')).toBe('3,10,3 / 12')
  })

  it('accepts event-local sampling and blocks writes to captured render data', () => {
    const app = example(`
const [v,set] = useState(0)
const list = [1]
<Stack><Button onClick={() => set(1 + Math.floor(Math.random() * 6))}/><Button onClick={() => {list[0]++;set(-1)}}/><Stat value={v}/></Stack>`)
    expect(app.event('Button', 0)).toBe(true)
    const n = app.get('Stat')[0]!.props.value
    expect(n).toBeGreaterThanOrEqual(1)
    expect(n).toBeLessThanOrEqual(6)
    expect(app.event('Button', 1)).toBe(false)
    expect(app.get('Stat')[0]!.props.value).toBe(n)
  })

  it('provides scoped event actions and local geometry', () => {
    const app = example(`
const [v,set] = useState(0)
<Stack><Button onClick={e => {
 e.preventDefault()
 e.stopPropagation()
 set(e.currentTarget.getBoundingClientRect().width)
}}/><Stat value={v}/></Stack>`)
    let calls = 0
    const count = () => { calls++ }
    const send = app.get('Button')[0]!.props.onClick as LiveEvent
    expect(send({}, { preventDefault: count, stopPropagation: count }, () => ({
      width: 240, height: 10, left: 50, top: 60, bottom: 70, right: 290, x: 50, y: 60,
    }))).toBe(true)
    expect(app.get('Stat')[0]!.props.value).toBe(240)
    expect(calls).toBe(2)
  })
})

it('keeps nested edits to a data ref or state draft local to the transaction', () => {
  const app = example(`
const pos = useRef({ x: 0 })
const [rows, setRows] = useState([{ x: 1 }])
const update = fail => {
  pos.current.x++
  setRows(prev => {
    const draft = [...prev]
    draft[0].x += pos.current.x
    return draft
  })
  if (fail) missing()
}
<Button onClick={update}>{rows[0].x}</Button>`)
  expect(app.event('Button', 0, true)).toBe(false)
  expect(app.event('Button', 0, false)).toBe(true)
  expect(app.get('Button')[0]?.children).toEqual(['2'])
})
