import { describe, expect, it, vi } from 'vitest'
import { Compiler } from '../src/compiler'
import { Program } from '../src/program'
import type { LiveChild, LiveNode } from '../src/ir'
import { renderTree } from '../src/renderer'
import handoff from './examples/handoff.jsx.txt?raw'
import compound from './examples/compound.jsx.txt?raw'
import kv from './examples/kv-cache.jsx.txt?raw'
import orbi from './examples/orbipin.jsx.txt?raw'
import guide from '../../../internal/harness/prompts/intelligent-ui.md?raw'

function elements(children: readonly LiveChild[]) {
  return children.filter((item): item is LiveNode => typeof item !== 'string')
}

const compile = (source: string) => new Compiler().update(source, false)!
const render = (source: string) => new Program(vi.fn()).render(compile(source))

describe('assistant illustrations', () => {
  it.each(Object.entries({ handoff, kv, orbi, compound, guide: guide.split('```jsx live\n').at(-1)!.split('```')[0]! }))(
    'accepts every split of %s, including quoted delimiters, maps and arrow functions', (_, source) => {
      const compiler = new Compiler()
      const runtime = new Program(vi.fn())
      let last
      let frames = 0
      for (let i = 1; i <= source.length; i++) {
        const next = compiler.update(source.slice(0, i).trimEnd(), true)
        if (!next || next === last) continue
        last = next
        renderTree(runtime.render(next), { id: 'test' })
        frames++
      }
      expect(frames).toBeGreaterThan(3)
      const final = compiler.update(source.trimEnd(), false)!
      expect(JSON.stringify(runtime.render(final))).toBe(JSON.stringify(render(source)))
    },
  )

  it('keeps user edits and completed siblings while later expressions are still arriving', () => {
    const compiler = new Compiler()
    const runtime = new Program(vi.fn())
    const first = 'const [n, setN] = useState(4)\n<Stack><Slider value={n} onChange={setN}/>'
    const a = compiler.update(first, true)!
    const children = elements(runtime.render(a))[0]!.children
    const slider = elements(children)[0]!
    expect(slider.props.value).toBe(4)
    ;(slider.props.onChange as (n: number) => void)(9)
    expect(compiler.update(first + '<Stat value={"', true)).toBe(a)
    const b = compiler.update(first + '<Stat value={n * 2}/></Stack>', false)!
    expect(a.root.children[0]).toBe(b.root.children[0])
    expect(elements(elements(runtime.render(b))[0]!.children).map(node => node.props.value)).toEqual([9, 18])
  })

  it('keeps sibling keys unique across independently mapped lists and stable across conditions', () => {
    const drawing = elements(elements(render(handoff))[0]!.children)[0]!
    const keys = elements(drawing.children).map(node => node.key)
    expect(new Set(keys).size).toBe(keys.length)
    const key = (x: boolean) => elements(render('<>{' + x + ' && <Text>x</Text>}<Input /></>')).at(-1)?.key
    expect(key(false)).toBe(key(true))
  })

  it('rolls back an event when a callback or the resulting view fails', () => {
    const program = compile('const [n,setN] = useState(0)\n<Button onClick={x => { setN(v => v + 1); if (x) bad() }}>{n}</Button>')
    const invalidate = vi.fn()
    const runtime = new Program(invalidate)
    const click = elements(runtime.render(program))[0]!.props.onClick as (x: boolean) => void
    click(true)
    expect(invalidate).toHaveBeenLastCalledWith(true)
    invalidate.mockImplementationOnce(() => { throw Error('Invalid drawing') })
    click(false)
    expect(invalidate).toHaveBeenLastCalledWith(true)
    click(false)
    expect(elements(runtime.render(program))[0]!.children).toEqual(['1'])
  })

  it('accepts an arrow that returns JSX before the root, memo and parenthesized root', () => {
    const output = render('const row = x => (\n  <Text>{x}</Text>\n)\nconst n = useMemo(() => 2, [])\n(<Stack>{row(n)}</Stack>);')
    expect(elements(elements(output)[0]!.children)[0]!.children).toEqual(['2'])
  })

  it('permits only URLs written in full in this block', () => {
    const children = render('const urls = ["https://example.com/a"]\n<><Image src={urls[0]} /><Image src={urls[0] + "x"} /></>')
    expect(elements(children).map(c => c.props.src)).toEqual(['https://example.com/a', undefined])
  })

  it.each(['<Button></Stat>', '<Stack>', '<Button />; alert()', 'let a = 1\na = window\n<Text />',
    '<Text>{window.document}</Text>', '<Button onClick={alert(1)} />', '<Stack>{ {type:"Button"} }</Stack>',
    '<script />', '<svg><foreignObject /></svg>', ' '.repeat(97 * 1024), '<Stack>'.repeat(52),
  ])('isolates invalid or out-of-budget source %#', source => {
    expect(() => renderTree(render(source), { id: 'test' })).toThrow()
  })
})
