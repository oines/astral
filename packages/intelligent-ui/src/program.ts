import type { Expression, JSXElement, JSXFragment } from 'estree-jsx'
import type { UIProgram } from './compiler'
import type { LiveChild } from './ir'
import { checkState, createContext, evaluate, invoke, isCallable, native, type Context, type Scope, type Value } from './runtime'

// A plain object returned by a model expression must never impersonate UI.
class Output {
  constructor(readonly children: LiveChild[]) {}
}

function flatten(children: LiveChild[], value: Value, ctx: Context, slot: number, position = 0) {
  ctx.enter()
  if (value instanceof Output) {
    if (children.length + value.children.length > 4096) throw new RangeError('Too many JSX children')
    ctx.items(value.children.length)
    // JSX maps are separate sibling lists. Keep their explicit keys local
    // to that list and preserve the positions of controls after conditionals.
    for (const item of value.children) {
      if (typeof item === 'string') children.push(item)
      else {
        const key = item.key == null ? slot + ':' + position : slot + ':$' + item.key
        ctx.text(key)
        children.push({ ...item, key })
      }
    }
  } else if (Array.isArray(value)) {
    for (const [index, item] of value.entries()) flatten(children, item, ctx, slot, index)
  } else if (typeof value === 'string' || typeof value === 'number') {
    children.push(ctx.text(String(value)))
  } else if (value != null && typeof value !== 'boolean') throw new TypeError('Invalid JSX child')
  ctx.leave()
}

// Charge reused subtrees each time they are expanded, even if the model
// constructs a DAG through repeated references to a single JSX value.
function checkOutput(children: readonly LiveChild[], ctx: Context, depth = 0, size = { nodes: 0 }) {
  if ((size.nodes += children.length) > 4096) throw new RangeError('JSX size')
  if (depth > 48) throw new RangeError('JSX nesting')
  ctx.items(children.length)
  for (const child of children) {
    if (typeof child === 'string') ctx.text(child)
    else {
      for (const value of Object.values(child.props)) {
        if (typeof value === 'string') ctx.text(value)
      }
      checkOutput(child.children, ctx, depth + 1, size)
    }
  }
}

function jsxText(text: string) {
  const lines = text.split(/\r\n?|\n/)
  return lines.map((line, i) => {
    if (i) line = line.trimStart()
    if (i !== lines.length - 1) line = line.trimEnd()
    return line
  }).filter(Boolean).join(' ')
}

type Tag = JSXElement | JSXFragment
type Slot = { value: Value; setter: Value }

// One instance per fence. No reactive global store. On an append the
// declarations and closed sibling trees retain their identity.
export class Program {
  private readonly slots = new Map<string, Slot>()
  private readonly memo = new WeakMap<Expression, { deps: Value[]; value: Value }>()
  private env?: Map<string, Value>
  private output = new WeakMap<Tag, Output>()
  private event?: { ctx: Context; before: Map<Slot, Value> }
  private urls: ReadonlySet<string> = new Set()
  private count = 0

  constructor(private readonly invalidate: (failed: boolean) => void) {}

  private dispatch(fn: Value, input: Value) {
    const ctx = createContext(() => { throw new TypeError('Unexpected event output') })
    const before = new Map<Slot, Value>()
    this.event = { ctx, before }
    try {
      if (input !== undefined) checkState(input, ctx)
      invoke(fn, [input], ctx)
      if (before.size) this.invalidate(false)
    } catch {
      for (const [slot, value] of before) slot.value = value
      this.env = undefined
      this.invalidate(true)
    } finally {
      this.event = undefined
    }
  }

  private state(name: string, init: Expression, env: Scope, ctx: Context) {
    let slot = this.slots.get(name)
    if (!slot) {
      const value = evaluate(init, env, ctx)
      checkState(value, ctx)
      const setter = native(([arg], event) => {
        if (this.event?.ctx !== event) throw new Error('State updates require user interaction')
        const current = this.slots.get(name)!
        const next = isCallable(arg) ? invoke(arg, [current.value], event) : arg
        checkState(next, event)
        if (!Object.is(current.value, next)) {
          if (!this.event.before.has(current)) this.event.before.set(current, current.value)
          current.value = next
          this.env = undefined
        }
      })
      slot = { value, setter }
      this.slots.set(name, slot)
    }
    return slot
  }

  private derive(expr: Expression, env: Scope, ctx: Context) {
    if (expr.type !== 'CallExpression' || expr.callee.type !== 'Identifier' || expr.callee.name !== 'useMemo') {
      return evaluate(expr, env, ctx)
    }
    const [factory, list] = expr.arguments
    if (factory?.type !== 'ArrowFunctionExpression' || list?.type !== 'ArrayExpression') throw new SyntaxError('Invalid memo')
    const deps = list.elements.map(arg => {
      if (!arg || arg.type === 'SpreadElement') throw new SyntaxError('Invalid dependency')
      return evaluate(arg, env, ctx)
    })
    const previous = this.memo.get(expr)
    if (previous && deps.every((dep, i) => Object.is(dep, previous.deps[i]))) return previous.value
    const value = invoke(evaluate(factory, env, ctx), [], ctx)
    this.memo.set(expr, { deps, value })
    return value
  }

  render(program: UIProgram): readonly LiveChild[] {
    this.urls = program.urls
    this.count = 0
    const ctx = createContext((node, scope, budget) => this.element(node, scope, budget))
    if (!this.env) {
      const env = new Map<string, Value>()
      this.output = new WeakMap()
      for (const { name, setter, value } of program.bindings) {
        if (setter) {
          const slot = this.state(name, value, env, ctx)
          env.set(name, slot.value)
          env.set(setter, slot.setter)
        } else env.set(name, this.derive(value, env, ctx))
      }
      this.env = env
    }
    const result = this.element(program.root, this.env, ctx).children
    checkOutput(result, ctx)
    return result
  }

  private element(node: Tag, scope: Scope, ctx: Context): Output {
    if (scope === this.env) {
      const cached = this.output.get(node)
      if (cached) return cached
    }
    if (++this.count > 4096) throw new RangeError('Too many JSX nodes')
    const children: LiveChild[] = []
    for (const [slot, child] of node.children.entries()) {
      if (child.type === 'JSXText') children.push(jsxText(child.value))
      else if (child.type === 'JSXExpressionContainer') {
        if (child.expression.type !== 'JSXEmptyExpression') flatten(children, evaluate(child.expression, scope, ctx), ctx, slot)
      } else if (child.type === 'JSXElement' || child.type === 'JSXFragment') {
        flatten(children, evaluate(child, scope, ctx), ctx, slot)
      } else throw new SyntaxError('Invalid JSX')
    }
    const result = new Output(node.type === 'JSXFragment' ? children : [this.wrap(node, scope, ctx, children)])
    if (scope === this.env) this.output.set(node, result)
    return result
  }

  private wrap(node: JSXElement, scope: Scope, ctx: Context, children: LiveChild[]) {
    const tag = node.openingElement
    if (tag.name.type !== 'JSXIdentifier' || tag.attributes.length > 64) throw new SyntaxError('Invalid JSX tag')
    const type = tag.name.name
    const props: Record<string, unknown> = Object.create(null)
    let key: string | number | undefined
    for (const attr of tag.attributes) {
      if (attr.type !== 'JSXAttribute' || attr.name.type !== 'JSXIdentifier') throw new SyntaxError('Invalid prop')
      const name = attr.name.name
      const expr = attr.value?.type === 'JSXExpressionContainer' ? attr.value.expression : attr.value
      if (expr?.type === 'JSXEmptyExpression') continue
      const value = expr ? evaluate(expr, scope, ctx) : true
      if (name === 'key') {
        if (typeof value === 'string' || typeof value === 'number') key = ctx.text(String(value))
      } else if (/^on[A-Z]/.test(name)) {
        if (isCallable(value)) props[name] = (input?: unknown) => this.dispatch(value, input)
      } else if (name === 'src' || name === 'href' || name === 'xlinkHref') {
        if (typeof value === 'string' && this.urls.has(value)) props[name] = value
      } else {
        props[name] = value
      }
    }
    return { type, key, props, children }
  }
}
