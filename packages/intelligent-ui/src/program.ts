import type { Expression, JSXElement, JSXFragment } from 'estree-jsx'
import { tagName, type UIProgram } from './compiler'
import type { LiveChild, LiveEvent } from './ir'
import { checkState, createContext, evaluate, invoke, isCallable, native, type Context, type Scope, type Value } from './runtime'
import { Effects, type Owner } from './runtime/effects'
import { Hooks } from './runtime/hooks'
import { Locals, statements } from './runtime/statements'
import { key, read, record, reject, UnsupportedOperation } from './runtime/values'

// A plain object returned by a model expression must never impersonate UI.
class Output {
  constructor(readonly children: LiveChild[], readonly group?: string | true) {}
}

function flatten(children: LiveChild[], value: Value, ctx: Context, slot: number | string, position = 0) {
  ctx.enter()
  if (value instanceof Output) {
    if (children.length + value.children.length > 4096) throw new RangeError('Too many JSX children')
    ctx.items(value.children.length)
    // JSX maps are separate sibling lists. Keep their explicit keys local
    // to that list and preserve the positions of controls after conditionals.
    const parent = value.group === undefined ? slot : slot + '/' +
      (value.group === true ? position : '$' + value.group.length + ':' + value.group)
    for (const item of value.children) {
      if (typeof item === 'string') children.push(item)
      else {
        const key = item.key == null ? parent + ':' + position : parent + ':$' + item.key
        ctx.text(key)
        children.push({ ...item, key })
      }
    }
  } else if (Array.isArray(value)) {
    for (const [index, item] of value.entries()) flatten(children, item, ctx, Array.isArray(item) ? slot + '/' + index : slot, index)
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
const independent = new Set(['Stat', 'Text', 'Heading', 'Chart', 'Table', 'svg', 'Image'])

type Attributes = { props: Record<string, Value>; identity?: string }
function attributes(node: JSXElement, scope: Scope, ctx: Context, attrs: Attributes) {
  const { props } = attrs
  let count = 0
  function set(name: string, value: Value) {
    if (++count > 64) throw new RangeError('Too many JSX attributes')
    if (name === 'key') {
      if (typeof value === 'string' || typeof value === 'number') attrs.identity = ctx.text(String(value))
    } else props[key(name)] = value
  }
  for (const attr of node.openingElement.attributes) {
    if (attr.type === 'JSXSpreadAttribute') {
      const source = evaluate(attr.argument, scope, ctx)
      if (source == null || typeof source === 'boolean') continue
      if (!record(source)) reject()
      for (const name of Object.keys(source)) set(name, read(source, name))
      continue
    }
    if (attr.name.type !== 'JSXIdentifier') reject()
    const expr = attr.value?.type === 'JSXExpressionContainer' ? attr.value.expression : attr.value
    if (expr?.type !== 'JSXEmptyExpression') set(attr.name.name, expr ? evaluate(expr, scope, ctx) : true)
  }
}

// A fence owns its closure environment, state and cache. Appending JSX only
// rebuilds the open path. An event redraws against one snapshot of the state.
export class Program {
  private readonly hooks = new Hooks(value => value instanceof Output)
  private env?: Locals
  private output = new WeakMap<Tag, Output>()
  private expressions = new WeakMap<Expression, Value>()
  private document!: UIProgram
  private count = 0

  private effects?: Effects
  private visible = false
  private disposed = false

  constructor(private readonly invalidate: (failed: boolean) => void, private readonly observe?: () => void) {}

  private timeline() {
    if (!this.effects) {
      this.effects = new Effects((fn, owner) => this.perform(fn, owner), this.observe)
      this.effects.show(this.visible)
    }
    return this.effects
  }

  commit() {
    const effects = this.hooks.effects
    if (effects) this.timeline().update(effects)
  }

  show(visible: boolean) {
    this.visible = visible
    this.effects?.show(visible)
  }

  dispose() {
    if (this.disposed) return
    this.disposed = true
    this.effects?.dispose()
  }

  private dispatch(fn: Value, component: string, [input, actions, bounds]: Parameters<LiveEvent>) {
    if (this.disposed) return false
    try {
      return this.perform(ctx => {
        if (input !== undefined) checkState(input, ctx)
        if (actions && record(input)) {
          const currentTarget = record(input.currentTarget) ? { ...input.currentTarget } : {}
          if (bounds) currentTarget.getBoundingClientRect = native(() => bounds ? bounds() : reject())
          input = {
            ...input, currentTarget,
            preventDefault: native(() => actions ? actions.preventDefault() : reject()),
            stopPropagation: native(() => actions ? actions.stopPropagation() : reject()),
          }
        }
        invoke(fn, [input], ctx)
      }, { kind: 'event', component })
    } finally {
      // A scheduled closure can retain ordinary input data but never an
      // event, element or capability to read geometry after dispatch.
      actions = bounds = undefined
    }
  }

  private perform(fn: (ctx: Context) => void, owner: Owner) {
    const ctx = createContext(reject)
    const effects = this.timeline()
    ctx.action = effects.action(ctx, owner)
    try {
      this.hooks.eventUpdate(ctx, () => fn(ctx), () => {
        if (this.disposed) return
        this.env = undefined
        this.invalidate(false)
      })
      ctx.finish(true)
      effects.committed(this.hooks.mounted)
      return true
    } catch {
      ctx.finish(false)
      this.env = undefined
      if (!this.disposed) this.invalidate(true)
      return false
    }
  }

  render(program: UIProgram): readonly LiveChild[] {
    this.document = program
    this.count = 0
    const ctx = createContext((node, scope, budget) => this.element(node, scope, budget))
    return this.hooks.render(ctx, !this.env, () => {
      if (!this.env) {
        const env = new Locals(this.hooks.bindings, ctx)
        this.output = new WeakMap()
        this.expressions = new WeakMap()
        if (statements(program.setup, env, ctx)) reject()
        this.env = env
      }
      const result = this.element(program.root, this.env, ctx).children
      checkOutput(result, ctx)
      return result
    })
  }

  private element(node: Tag, scope: Scope, ctx: Context): Output {
    if (scope === this.env) {
      const cached = this.output.get(node)
      if (cached) return cached
    }
    if (++this.count > 4096) throw new RangeError('Too many JSX nodes')
    const type = tagName(node)
    const custom = /^[A-Z]/.test(type) && scope.has(type)
    if (custom && this.document.pending?.has(node)) return new Output([])
    const attrs: Attributes = { props: Object.create(null) }
    let result
    try {
      if (node.type === 'JSXElement') attributes(node, scope, ctx, attrs)
      // Keyed containers separate hooks of their descendants even when two
      // groups reuse the same child key. Closed siblings are cached above.
      if (node.type === 'JSXElement' && (custom || (scope !== this.env && attrs.identity !== undefined && node.children.length > 0))) {
        result = this.hooks.component(node.openingElement, attrs.identity, () => this.build(node, type, scope, ctx, attrs, custom))
      } else result = this.build(node, type, scope, ctx, attrs, false)
    } catch (error) {
      if (!(error instanceof UnsupportedOperation) || !independent.has(type)) throw error
      result = new Output([{ type: '#unavailable', key: attrs.identity, props: { reason: error.operation }, children: [] }])
    }
    if (scope === this.env) this.output.set(node, result)
    return result
  }

  // Mapped children inside an open parent are already complete once their
  // expression closes. Appending a sibling must not call their hooks again.
  private childValue(expr: Expression, scope: Scope, ctx: Context): Value {
    if (scope !== this.env) return evaluate(expr, scope, ctx)
    if (this.expressions.has(expr)) return this.expressions.get(expr)
    const value = evaluate(expr, scope, ctx)
    this.expressions.set(expr, value)
    return value
  }

  private build(node: Tag, type: string, scope: Scope, ctx: Context, attrs: Attributes, custom: boolean): Output {
    const { props, identity } = attrs
    const children: LiveChild[] = []
    for (const [slot, child] of node.children.entries()) {
      if (child.type === 'JSXText') children.push(jsxText(ctx.text(child.value)))
      else if (child.type === 'JSXExpressionContainer') {
        if (child.expression.type !== 'JSXEmptyExpression') flatten(children, this.childValue(child.expression, scope, ctx), ctx, slot)
      } else if (child.type === 'JSXElement' || child.type === 'JSXFragment') {
        flatten(children, evaluate(child, scope, ctx), ctx, slot)
      } else throw new SyntaxError('Invalid JSX')
    }
    if (node.type === 'JSXFragment' || type === 'Fragment' || type === 'React.Fragment') return new Output(children, identity ?? true)
    if (custom) {
      if (children.length) props.children = children.length === 1 && typeof children[0] === 'string' ? children[0] : new Output(children)
      const value = invoke(scope.get(type), [props], ctx)
      const rendered: LiveChild[] = []
      flatten(rendered, value, ctx, 0)
      return new Output(rendered, identity ?? true)
    }

    for (const name of Object.keys(props)) {
      const value = props[name]
      if (/^on[A-Z]/.test(name)) {
        const component = this.hooks.componentID
        if (isCallable(value)) props[name] = (...args: Parameters<LiveEvent>) => this.dispatch(value, component, args)
        else delete props[name]
      } else if (name === 'src' || name === 'href' || name === 'xlinkHref') {
        if (typeof value !== 'string' || !this.document.urls.has(value)) delete props[name]
      }
    }
    return new Output([{ type, key: identity, props, children }])
  }
}
