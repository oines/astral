import type { BinaryOperator, Expression, Pattern, SpreadElement, Statement } from 'estree-jsx'
import { builtin, method, property } from './builtins'
import { collection, invoke, isCallable, key, native, number, read, record, reject, scalar } from './values'
import type { Context, Scope, Value } from './values'

export { checkState, createContext, invoke, isCallable, native } from './values'
export type { Context, Scope, Value } from './values'

function binary(op: BinaryOperator, a: Value, b: Value, ctx: Context): Value {
  if (op === '===' || op === '!==') return op === '===' ? a === b : a !== b
  const l = scalar(a), r = scalar(b)
  if (typeof l === 'string') ctx.text(l)
  if (typeof r === 'string') ctx.text(r)
  if (op === '==' || op === '!=') return op === '==' ? l == r : l != r
  if (op === '+' && (typeof l === 'string' || typeof r === 'string')) return ctx.text(String(l) + String(r))
  const x = Number(l), y = Number(r)
  const strings = typeof l === 'string' && typeof r === 'string'
  switch (op) {
    case '+': return x + y
    case '-': return x - y
    case '*': return x * y
    case '/': return x / y
    case '%': return x % y
    case '**': return x ** y
    case '>': return strings ? l > r : x > y
    case '<': return strings ? l < r : x < y
    case '>=': return strings ? l >= r : x >= y
    case '<=': return strings ? l <= r : x <= y
    case '&': return x & y
    case '|': return x | y
    case '^': return x ^ y
    case '<<': return x << y
    case '>>': return x >> y
    case '>>>': return x >>> y
    default: return reject()
  }
}

// An overlay avoids eagerly reading reactive bindings (or copying all parent
// variables per array element). Every call gets fresh parameters and locals.
class Locals implements Scope {
  readonly values = new Map<string, Value>()
  constructor(readonly parent: Scope) {}
  has(name: string): boolean { return this.values.has(name) || this.parent.has(name) }
  get(name: string): Value { return this.values.has(name) ? this.values.get(name) : this.parent.get(name) }
}

function bind(p: Pattern, value: Value, env: Locals, ctx: Context) {
  ctx.enter()
  switch (p.type) {
    case 'Identifier': env.values.set(p.name, value); break
    case 'AssignmentPattern':
      bind(p.left, value === undefined ? evaluate(p.right, env, ctx) : value, env, ctx)
      break
    case 'ArrayPattern':
      p.elements.forEach((item, i) => { if (item) bind(item, read(value, String(i)), env, ctx) })
      break
    case 'ObjectPattern':
      for (const item of p.properties) {
        if (item.type !== 'Property' || item.computed || item.key.type !== 'Identifier') reject()
        bind(item.value, read(value, key(item.key.name)), env, ctx)
      }
      break
    default: reject()
  }
  ctx.leave()
}

function statement(node: Statement, env: Locals, ctx: Context): { result: Value } | undefined {
  ctx.enter()
  try {
    switch (node.type) {
      case 'BlockStatement': {
        const scope = new Locals(env)
        for (const child of node.body) {
          const returned = statement(child, scope, ctx)
          if (returned) return returned
        }
        return
      }
      case 'VariableDeclaration':
        if (node.kind !== 'const') reject()
        for (const decl of node.declarations) {
          if (!decl.init) reject()
          bind(decl.id, evaluate(decl.init, env, ctx), env, ctx)
        }
        return
      case 'ReturnStatement': return { result: node.argument ? evaluate(node.argument, env, ctx) : undefined }
      case 'IfStatement': {
        const branch = evaluate(node.test, env, ctx) ? node.consequent : node.alternate
        return branch ? statement(branch, env, ctx) : undefined
      }
      case 'ExpressionStatement': evaluate(node.expression, env, ctx); return
      case 'EmptyStatement': return
      default: return reject()
    }
  } finally {
    ctx.leave()
  }
}

function elements(nodes: (Expression | SpreadElement | null)[], scope: Scope, ctx: Context) {
  const out: Value[] = []
  ctx.items(nodes.length)
  for (const node of nodes) {
    if (node?.type === 'SpreadElement') {
      const values = evaluate(node.argument, scope, ctx)
      if (!Array.isArray(values)) reject()
      ctx.items(out.length + values.length)
      out.push(...values)
    } else out.push(node ? evaluate(node, scope, ctx) : undefined)
  }
  ctx.items(out.length)
  return out
}

const shortCircuit = Symbol('optional chain')

export function evaluate(node: Expression, scope: Scope, ctx: Context): Value {
  ctx.enter()
  try {
    switch (node.type) {
      case 'Literal':
        if ('regex' in node || 'bigint' in node) reject()
        return typeof node.value === 'string' ? ctx.text(node.value) : scalar(node.value)
      case 'Identifier': return scope.has(node.name) ? scope.get(node.name) : builtin(node.name)
      case 'TemplateLiteral': {
        let text = ctx.text(node.quasis[0]?.value.cooked ?? '')
        for (const [i, part] of node.expressions.entries()) {
          text += ctx.text(String(scalar(evaluate(part, scope, ctx)))) + ctx.text(node.quasis[i + 1]?.value.cooked ?? '')
        }
        return ctx.text(text)
      }
      case 'ArrayExpression': return collection(elements(node.elements, scope, ctx))
      case 'ObjectExpression': {
        const object: Record<string, Value> = Object.create(null)
        for (const prop of node.properties) {
          if (prop.type === 'SpreadElement') {
            const source = evaluate(prop.argument, scope, ctx)
            if (!record(source)) reject()
            const names = Object.keys(source)
            ctx.items(names.length)
            for (const name of names) object[key(name)] = read(source, name)
          } else {
            if (prop.kind !== 'init' || prop.method || prop.value.type.endsWith('Pattern') || prop.value.type === 'RestElement') reject()
            const name = !prop.computed && prop.key.type === 'Identifier' ? prop.key.name : evaluate(prop.key, scope, ctx)
            object[key(name)] = evaluate(prop.value as Expression, scope, ctx)
          }
        }
        ctx.items(Object.keys(object).length)
        return collection(object)
      }
      case 'ConditionalExpression':
        return evaluate(evaluate(node.test, scope, ctx) ? node.consequent : node.alternate, scope, ctx)
      case 'LogicalExpression': {
        const lhs = evaluate(node.left, scope, ctx)
        const useRight = node.operator === '&&' ? lhs : node.operator === '||' ? !lhs : lhs == null
        return useRight ? evaluate(node.right, scope, ctx) : lhs
      }
      case 'BinaryExpression':
        if (node.left.type === 'PrivateIdentifier') reject()
        return binary(node.operator, evaluate(node.left, scope, ctx), evaluate(node.right, scope, ctx), ctx)
      case 'UnaryExpression': {
        const v = evaluate(node.argument, scope, ctx)
        switch (node.operator) {
          case '!': return !v
          case '+': return number(v, ctx)
          case '-': return -number(v, ctx)
          case '~': return ~number(v, ctx)
          case 'typeof': return isCallable(v) ? 'function' : typeof v
          default: return reject()
        }
      }
      case 'ArrowFunctionExpression':
      case 'FunctionExpression':
        if (node.async || node.generator) reject()
        return native((args, budget) => {
          const local = new Locals(scope)
          node.params.forEach((param, i) => bind(param, args[i], local, budget))
          return node.body.type === 'BlockStatement'
            ? statement(node.body, local, budget)?.result
            : evaluate(node.body, local, budget)
        })
      case 'ChainExpression':
        try {
          return evaluate(node.expression, scope, ctx)
        } catch (e) {
          if (e === shortCircuit) return undefined
          throw e
        }
      case 'MemberExpression':
      case 'CallExpression': {
        const target = node.type === 'CallExpression' ? node.callee : node
        if (target.type === 'Super') reject()
        if (target.type === 'MemberExpression') {
          if (target.object.type === 'Super' || target.property.type === 'PrivateIdentifier') reject()
          const obj = evaluate(target.object, scope, ctx)
          if (obj == null && target.optional) throw shortCircuit
          const name = key(!target.computed && target.property.type === 'Identifier' ? target.property.name : evaluate(target.property, scope, ctx))
          if (node.type === 'MemberExpression') return property(obj, name)
          return method(obj, name, elements(node.arguments, scope, ctx), ctx)
        }
        if (node.type !== 'CallExpression') reject()
        const fn = evaluate(target, scope, ctx)
        if (fn == null && node.optional) throw shortCircuit
        return invoke(fn, elements(node.arguments, scope, ctx), ctx)
      }
      case 'JSXElement': case 'JSXFragment': return ctx.jsx(node, scope, ctx)
      default: return reject()
    }
  } finally {
    ctx.leave()
  }
}
