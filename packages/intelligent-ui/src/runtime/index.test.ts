import { Parser } from 'acorn'
import jsx from 'acorn-jsx'
import type { Expression } from 'estree-jsx'
import { describe, expect, it, vi } from 'vitest'
import { checkState, createContext, evaluate, invoke, isCallable, native } from './index'

const parser = Parser.extend(jsx())
const parse = (source: string) => parser.parseExpressionAt(source, 0, { ecmaVersion: 2022 }) as unknown as Expression
const budget = () => createContext(() => { throw new Error('unexpected JSX') })
function value(source: string, scope: Record<string, unknown> = {}) {
  return evaluate(parse(source), new Map(Object.entries(scope)), budget())
}

describe('Live JSX expressions', () => {
  it('evaluates model-authored labels, lists and calculations', () => {
    expect(value('Math.ceil(24 / n) * 5', { n: 5 })).toBe(25)
    expect(value('`${(((n - 1) / n) * 100).toFixed(1)}%`', { n: 8 })).toBe('87.5%')
    expect(value('Math.max(...[1, -6, 3].map(Math.abs))')).toBe(6)
    expect(value('Number("2") + Number.isInteger(1)')).toBe(3)
    expect(value('Array.from({length: 4}, (_, i) => ({x: i+1})).filter(p => p.x > 1).reduce((total, {x}) => total + x, 0)')).toBe(9)
    expect(value('Array(3).fill(2).map((v,i) => v*i).join(" ")')).toBe('0 2 4')
    expect(value('Object.entries({a: 1, ...{b: 2}}).map(([key, n]) => key + n)')).toEqual(['a1', 'b2'])
    expect(value('((a, b = 5) => { const x = a * b; if (x > 10) return x; return 0 })(3)')).toBe(15)
    expect(value('false && missing() || (null?.a.b ?? "yes")')).toBe('yes')
    expect(value('"  hello ".trim().toUpperCase().slice(1)')).toBe('ELLO')
  })

  it('honors fill bounds without modifying the input and respects search positions', () => {
    const data = [1, 2, 3, 1]
    expect(value('data.fill(7, 1, -1)', { data })).toEqual([1, 7, 7, 1])
    expect(data).toEqual([1, 2, 3, 1])
    expect(value('data.indexOf(1, 1)', { data })).toBe(3)
    expect(value('data.includes(2, -2)', { data })).toBe(false)
    expect(value('"abba".indexOf("a", 1)')).toBe(3)
    expect(value('"abba".includes("b", 3)')).toBe(false)
    expect(value('"abba".startsWith("b", 2)')).toBe(true)
    expect(value('"abba".endsWith("b", 3)')).toBe(true)
    expect(value('"abba".endsWith("a")')).toBe(true)
  })

  it('applies JS split limits before charging the bounded result', () => {
    expect(value('"x".repeat(5000).split("", 3)')).toEqual(['x', 'x', 'x'])
    expect(value('"a,b,c".split(",", -1)')).toEqual(['a', 'b', 'c'])
    expect(value('"a,b,c".split(undefined, 0)')).toEqual([])
    expect(value('"a,b,c".split(",", 2 ** 32 + 1)')).toEqual(['a'])
    expect(() => value('"x".repeat(5000).split("", -1)')).toThrow()
    expect(() => value('"x".split("", {})')).toThrow()
    expect(() => value('[1,2].fill(3, {})')).toThrow()
  })

  it('evaluates JSX in the current iteration and retains that scope for handlers', () => {
    const update = vi.fn()
    const scope = new Map([['set', native(([n]) => update(n))]])
    const callbacks: unknown[] = []
    const ctx = createContext((node, locals, context) => {
      expect(context).toBe(ctx)
      if (node.type !== 'JSXElement') throw new Error()
      const attr = node.openingElement.attributes[0]
      if (attr?.type !== 'JSXAttribute' || attr.value?.type !== 'JSXExpressionContainer' || attr.value.expression.type === 'JSXEmptyExpression') throw new Error()
      callbacks.push(evaluate(attr.value.expression, locals, context))
      return locals.get('i')
    })
    const source = 'Array.from({ length: 3 }, (_, i) => <Button onClick={() => set(i)} />)'
    expect(evaluate(parse(source), scope, ctx)).toEqual([0, 1, 2])
    expect(update).not.toHaveBeenCalled()
    expect(isCallable(callbacks[1])).toBe(true)
    invoke(callbacks[1], [], budget())
    expect(update).toHaveBeenCalledWith(1)
  })

  it('uses the event budget for closures instead of a retained render budget', () => {
    const render = budget(), event = budget()
    const setter = vi.fn()
    const scope = new Map([['set', native((args, context) => setter(args, context))]])
    const handler = evaluate(parse('e => { const n = Number(e.target.value); set(n); }'), scope, render)
    invoke(handler, [{target:{value:'6'}}], event)
    expect(setter).toHaveBeenCalledWith([6], event)
  })
})

describe('Live JSX boundaries', () => {
  it.each([
    'this', 'window', 'globalThis', 'document', 'import("example")', 'eval("5")',
    'new Function("return 1")', 'Math.random()', 'Math.constructor', '({}).toString()', '({}).__proto__',
    '({[name]: 0})', 'obj[name]', '(() => 1).run', 'String.prototype', 'Symbol()',
    '({ get a() { return 1 } })', '({ set a(n) {} })', '({toString(){return 0}})',
    'x = 1', 'x++', '(()=> { while(true) {} })()', '1n', '/(a+)+$/',
    '[].push(1)', '[1].sort(window)', '[{}].join()',
  ])('rejects unsupported code %s', source => {
    expect(() => value(source, { name: 'constructor', obj: {} })).toThrow()
  })

  it('does not call host functions, accessors or implicit object conversions', () => {
    const host = vi.fn()
    const obj = Object.defineProperty({ host, valueOf: host, toString: host }, 'x', { get: host })
    class View { secret = 'not data' }
    for (const expression of ['host()', 'obj.host()', 'obj.x', 'obj + 1', 'obj == 1', 'String(obj)', 'Math.max(obj)', 'view.secret', 'view["secret"]', '`${view}`'])
      expect(() => value(expression, { host, obj, view: new View() })).toThrow()
    expect(host).not.toHaveBeenCalled()
  })

  it.each([
    'Array.from({ length: 1e9 })', 'Array.from({ length: -1 })', 'Array(10 ** 80)',
    '"abc".repeat(1e8)', '"".padEnd(1e9)', 'Array(4000).join("x".repeat(4000))',
    'Array(3000).fill(0).map(() => Array(3000).fill(0).map(x => x))',
    'Array(40).fill(0).reduce(a => [a, a], [])', '(f => f(f))(f => f(f))',
    'Array(200).fill(0).map(() => "text".repeat(10000))', 'Array(4096).fill("x".repeat(4096))',
  ])('stops excessive expansion in %s', source => {
    expect(() => value(source)).toThrow()
  })

  it('stores only bounded plain state', () => {
    const cyclic: unknown[] = []
    cyclic.push(cyclic)
    expect(() => checkState(value('[1, true, null, { list: ["item"] }]'))).not.toThrow()
    expect(() => checkState({ target: { value: 'a', checked: false, valueAsNumber: undefined } })).not.toThrow()
    const ctx = budget()
    ctx.step(99998)
    expect(() => checkState([1, 2], ctx)).toThrow()
    for (const invalid of [value('() => 1'), new Date(), Infinity, NaN, cyclic, ['x'.repeat(65537)]])
      expect(() => checkState(invalid)).toThrow()
  })
})

describe('edits to local copies', () => {
  it('keeps holes distinct from undefined, and allows assigning arguments', () => {
    expect(value('[,undefined,2].map(x => 1).filter(Boolean)')).toEqual([1, 1])
    expect(value('((n) => { n += 2; return n })(3)')).toBe(5)
    expect(value('((xs) => { xs.reverse(); return xs[0] })([1,2])')).toBe(2)
    expect(value('(() => { let xs = []; xs = [2]; xs.push(3); return xs })()')).toEqual([2, 3])
  })

  it.each(['a[50000]=1', 'a.constructor=2', 'a.__proto__=1', 'a[-1]=123', 'a[0] = window.location'])(
    'rejects invalid writes %s', cmd => expect(() => value('(() => { const a = []; ' + cmd + ' })()')).toThrow(),
  )
})
