import type { Expression, Pattern, Statement, FunctionDeclaration, FunctionExpression, ArrowFunctionExpression } from 'estree-jsx'
import { iterate } from '../stdlib/collections'
import { evaluate } from './index'
import { collection, key, native, read, record, reject, type Context, type Scope, type Value } from './values'

// A closure can read its captured locals. Only variables created in this
// evaluation may be assigned, never a previous render or a host scope.
export class Locals implements Scope {
  private readonly values = new Map<string, Value>()
  private mutable?: Set<string>
  private builders?: Set<string>
  constructor(readonly parent: Scope, readonly owner: Context) {}
  has(name: string): boolean { return this.values.has(name) || this.parent.has(name) }
  get(name: string): Value { return this.values.has(name) ? this.values.get(name) : this.parent.get(name) }
  declare(name: string, v: Value, mutable = false) {
    this.values.set(name, v)
    if (mutable) (this.mutable ??= new Set()).add(name)
  }
  // Only a locally created list can be used as a scratch buffer. Publish
  // a bounded copy after each edit, leaving captured state arrays untouched.
  scratch(name: string) { (this.builders ??= new Set()).add(name) }
  builder(name: string, ctx: Context): Locals | undefined {
    if (this.owner !== ctx) return
    if (this.values.has(name)) return this.builders?.has(name) ? this : undefined
    if (this.parent instanceof Locals) return this.parent.builder(name, ctx)
  }
  assign(name: string, v: Value, ctx: Context): void {
    if (this.owner !== ctx) reject()
    if (!this.values.has(name) && this.parent instanceof Locals) return this.parent.assign(name, v, ctx)
    if (!this.mutable?.has(name)) reject()
    this.builders?.delete(name)
    this.values.set(name, v)
  }
  iteration() {
    this.owner.items(this.values.size)
    const next = new Locals(this.parent, this.owner)
    for (const [name, v] of this.values) next.declare(name, v, this.mutable?.has(name))
    return next
  }
}

function bind(p: Pattern, value: Value, env: Locals, ctx: Context, mutable = false) {
  ctx.enter()
  try {
    switch (p.type) {
      case 'Identifier': env.declare(p.name, value, mutable); break
      case 'AssignmentPattern':
        bind(p.left, value === undefined ? evaluate(p.right, env, ctx) : value, env, ctx, mutable)
        break
      case 'ArrayPattern': {
        ctx.items(p.elements.length)
        const items = iterate(value, ctx)
        for (const [i, part] of p.elements.entries()) {
          if (!part) continue
          if (part.type === 'RestElement') bind(part.argument, collection(items.slice(i)), env, ctx, mutable)
          else bind(part, items[i], env, ctx, mutable)
        }
        break
      }
      case 'ObjectPattern': {
        const names = new Set<string>()
        for (const item of p.properties) {
          if (item.type === 'RestElement') {
            if (!record(value)) reject()
            const rest: Record<string, Value> = Object.create(null)
            const own = Object.keys(value)
            ctx.items(own.length)
            for (const k of own) if (!names.has(k)) rest[key(k)] = read(value, k)
            bind(item.argument, collection(rest), env, ctx, mutable)
          } else {
            const name = key(!item.computed && item.key.type === 'Identifier' ? item.key.name : evaluate(item.key, env, ctx))
            names.add(name)
            bind(item.value, read(value, name), env, ctx, mutable)
          }
        }
        break
      }
      default: reject()
    }
  } finally { ctx.leave() }
}

type Fn = FunctionDeclaration | FunctionExpression | ArrowFunctionExpression
export function callable(node: Fn, scope: Scope) {
  if (node.async || node.generator) reject()
  const fn = native((args, ctx) => {
    const env = new Locals(scope, ctx)
    if (node.type === 'FunctionExpression' && node.id) env.declare(node.id.name, fn)
    for (const [i, param] of node.params.entries()) {
      if (param.type === 'RestElement') bind(param.argument, collection(args.slice(i)), env, ctx)
      else bind(param, args[i], env, ctx)
    }
    if (node.body.type !== 'BlockStatement') return evaluate(node.body, env, ctx)
    const result = statements(node.body.body, env, ctx)
    if (result && result.type !== 'return') reject()
    return result?.value
  })
  return fn
}

type Exit = { type: 'return'; value: Value } | { type: 'continue' | 'break' }

export function statements(body: readonly Statement[], env: Locals, ctx: Context): Exit | undefined {
  ctx.items(body.length)
  for (const node of body) {
    if (node.type === 'FunctionDeclaration') {
      if (!node.id) reject()
      env.declare(node.id.name, callable(node, env))
    }
  }
  for (const node of body) {
    const result = statement(node, env, ctx)
    if (result) return result
  }
}

function test(expr: Expression | null | undefined, env: Locals, ctx: Context) {
  return !expr || Boolean(evaluate(expr, env, ctx))
}

function statement(node: Statement, env: Locals, ctx: Context): Exit | undefined {
  ctx.enter()
  try {
    switch (node.type) {
      case 'BlockStatement': return statements(node.body, new Locals(env, ctx), ctx)
      case 'VariableDeclaration':
        if (node.kind !== 'let' && node.kind !== 'const') reject()
        for (const decl of node.declarations) {
          bind(decl.id, decl.init ? evaluate(decl.init, env, ctx) : undefined, env, ctx, node.kind === 'let')
          if (decl.id.type === 'Identifier' && decl.init && Array.isArray(env.get(decl.id.name))) env.scratch(decl.id.name)
        }
        return
      case 'ReturnStatement': return { type: 'return', value: node.argument ? evaluate(node.argument, env, ctx) : undefined }
      case 'IfStatement':
        if (test(node.test, env, ctx)) return statement(node.consequent, env, ctx)
        if (node.alternate) return statement(node.alternate, env, ctx)
        return
      case 'SwitchStatement': {
        const value = evaluate(node.discriminant, env, ctx)
        const scope = new Locals(env, ctx)
        let start = node.cases.findIndex(item => item.test && evaluate(item.test, scope, ctx) === value)
        if (start < 0) start = node.cases.findIndex(item => !item.test)
        if (start < 0) return
        for (let i = start; i < node.cases.length; i++) {
          const exit = statements(node.cases[i]!.consequent, scope, ctx)
          if (exit) return exit.type === 'break' ? undefined : exit
        }
        return
      }
      case 'ForOfStatement': case 'ForInStatement': {
        const { left } = node
        if (left.type !== 'VariableDeclaration' || left.kind === 'var' || left.declarations.length !== 1) reject()
        const data = evaluate(node.right, env, ctx)
        const values = node.type === 'ForOfStatement'
          ? iterate(data, ctx)
          : record(data) || Array.isArray(data) ? Object.keys(data) : reject()
        ctx.items(values.length)
        for (const v of values) {
          const local = new Locals(env, ctx)
          bind(left.declarations[0]!.id, v, local, ctx, left.kind === 'let')
          const exit = statement(node.body, local, ctx)
          if (exit?.type === 'break') break
          if (exit?.type === 'return') return exit
        }
        return
      }
      case 'ForStatement': case 'WhileStatement': case 'DoWhileStatement': {
        let local = new Locals(env, ctx)
        const head = node.type === 'ForStatement' ? node : undefined
        if (head?.init?.type === 'VariableDeclaration') statement(head.init, local, ctx)
        else if (head?.init) evaluate(head.init, local, ctx)
        // Every iteration costs budget, including empty blocks and continue.
        for (let i = 0; (i === 0 && node.type === 'DoWhileStatement') || test(node.test, local, ctx); i++) {
          if (i >= 4096) reject()
          const exit = statement(node.body, local, ctx)
          if (exit?.type === 'break') break
          if (exit?.type === 'return') return exit
          if (head?.init?.type === 'VariableDeclaration') local = local.iteration()
          if (head?.update) evaluate(head.update, local, ctx)
        }
        return
      }
      case 'BreakStatement': case 'ContinueStatement':
        if (node.label) reject()
        return { type: node.type === 'BreakStatement' ? 'break' : 'continue' }
      case 'ExpressionStatement': evaluate(node.expression, env, ctx); return
      case 'FunctionDeclaration': case 'EmptyStatement': return
      default: reject()
    }
  } finally { ctx.leave() }
}
