import type { BinaryOperator, Expression, SpreadElement } from 'estree-jsx'
import { iterate } from '../stdlib/collections'
import { listItems } from '../stdlib/lists'
import { dateValue } from '../stdlib/international'
import { Pattern } from '../stdlib/strings'
import { callable, Locals } from './statements'
import { builtin, construct, method, property } from './builtins'
import { collection, invoke, isCallable, key, number, read, record, Ref, reject, scalar } from './values'
import { timers } from './effects'
import type { Context, Scope, Value } from './values'

export { checkState, createContext, invoke, isCallable, native } from './values'
export type { Context, Scope, Value } from './values'

function binary(op: BinaryOperator, a: Value, b: Value, ctx: Context): Value {
  if (op === '===' || op === '!==') return op === '===' ? a === b : a !== b
  if (op === 'in') {
    if (!record(b) && !Array.isArray(b)) reject()
    return Object.hasOwn(b, key(a))
  }
  if ((op === '==' || op === '!=') && (a == null || b == null)) return op === '==' ? a == b : a != b
  // Dates use a string hint for addition and a numeric hint for subtraction.
  const leftDate = dateValue(a), rightDate = dateValue(b)
  const defaultHint = op === '+' || op === '==' || op === '!='
  const l = scalar(defaultHint && leftDate !== undefined ? new Date(leftDate).toString() : leftDate ?? a)
  const r = scalar(defaultHint && rightDate !== undefined ? new Date(rightDate).toString() : rightDate ?? b)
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

function elements(nodes: (Expression | SpreadElement | null)[], scope: Scope, ctx: Context) {
  const out: Value[] = []
  ctx.items(nodes.length)
  for (const node of nodes) {
    if (node?.type === 'SpreadElement') {
      const values = iterate(evaluate(node.argument, scope, ctx), ctx)
      ctx.items(out.length + values.length)
      out.push(...values)
    } else if (node) out.push(evaluate(node, scope, ctx))
    else out.length++
  }
  ctx.items(out.length)
  return out
}

interface Binding {
  get: () => Value
  set: (v: Value, edit?: boolean) => void
}

// Resolve computed keys once. Rebuild only the edited path, so a state
// updater can change draft[i].field without touching the previous snapshot.
function assignment(target: Expression, scope: Scope, ctx: Context): Binding {
  if (!(scope instanceof Locals)) reject()
  if (target.type === 'Identifier') {
    return {
      get: () => scope.get(target.name),
      set: (v, edit) => scope.assign(target.name, v, ctx, edit),
    }
  }
  if (target.type !== 'MemberExpression' || target.object.type === 'Super' || target.property.type === 'PrivateIdentifier') reject()
  ctx.enter()
  const parent = assignment(target.object, scope, ctx)
  ctx.leave()
  const obj = parent.get()
  const name = key(!target.computed && target.property.type === 'Identifier' ? target.property.name : evaluate(target.property, scope, ctx))
  if (obj instanceof Ref && name === 'current') return { get: () => obj.current, set: v => obj.set(v, ctx) }
  if (!Array.isArray(obj) && !record(obj)) reject()
  return {
    get: () => read(parent.get(), name),
    set(v) {
      const current = parent.get()
      if (Array.isArray(current)) {
        const next = listItems(current, ctx).slice()
        if (name === 'length') next.length = ctx.items(number(v, ctx))
        else {
          const index = Number(name)
          if (!/^(0|[1-9]\d*)$/.test(name)) reject()
          ctx.items(Math.max(next.length, index + 1))
          next[index] = v
        }
        parent.set(collection(next), true)
      } else if (record(current)) {
        parent.set(method(builtin('Object'), 'assign', [{}, current, { [name]: v }], ctx), true)
      } else reject()
    },
  }
}

const shortCircuit = Symbol('optional chain')

export function evaluate(node: Expression, scope: Scope, ctx: Context): Value {
  ctx.enter()
  try {
    switch (node.type) {
      case 'Literal':
        if ('regex' in node) return new Pattern(node.regex.pattern, node.regex.flags)
        if ('bigint' in node) reject()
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
            if (source == null || typeof source === 'boolean' || typeof source === 'number') continue
            if (!record(source) && !Array.isArray(source) && typeof source !== 'string') reject()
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
          case 'void': return undefined
          case '!': return !v
          case '+': return number(dateValue(v) ?? v, ctx)
          case '-': return -number(dateValue(v) ?? v, ctx)
          case '~': return ~number(dateValue(v) ?? v, ctx)
          case 'typeof': return isCallable(v) ? 'function' : typeof v
          default: return reject()
        }
      }
      case 'ArrowFunctionExpression': case 'FunctionExpression': return callable(node, scope)
      case 'NewExpression':
        if (node.callee.type === 'Super') reject()
        return construct(evaluate(node.callee, scope, ctx), elements(node.arguments, scope, ctx), ctx)
      case 'SequenceExpression': {
        let result: Value
        for (const item of node.expressions) result = evaluate(item, scope, ctx)
        return result
      }
      case 'UpdateExpression': {
        const target = assignment(node.argument, scope, ctx)
        const before = number(target.get(), ctx)
        const after = node.operator === '++' ? before + 1 : before - 1
        target.set(after)
        return node.prefix ? after : before
      }
      case 'AssignmentExpression': {
        if (node.left.type !== 'Identifier' && node.left.type !== 'MemberExpression') reject()
        const { get, set } = assignment(node.left, scope, ctx)
        const before = get()
        const op = node.operator
        if ((op === '&&=' && !before) || (op === '||=' && before) || (op === '??=' && before != null)) return before
        const right = evaluate(node.right, scope, ctx)
        const value = ['=', '&&=', '||=', '??='].includes(op) ? right : binary(op.slice(0, -1) as BinaryOperator, before, right, ctx)
        set(value)
        return value
      }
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
          const alias = target.object.type === 'Identifier' && target.object.name === 'window' && !scope.has('window')
          const obj = alias ? timers : evaluate(target.object, scope, ctx)
          if (obj == null && target.optional) throw shortCircuit
          const name = key(!target.computed && target.property.type === 'Identifier' ? target.property.name : evaluate(target.property, scope, ctx))
          if (alias && !Object.hasOwn(timers, name)) reject()
          if (node.type === 'MemberExpression') return property(obj, name, ctx)
          if (node.optional && record(obj) && read(obj, name) == null) throw shortCircuit
          const args = elements(node.arguments, scope, ctx)
          if (name === 'assign' && obj === builtin('Object') && scope instanceof Locals) {
            const result = method(obj, name, args, ctx)
            const first = node.arguments[0]
            if (first?.type === 'Identifier') scope.assign(first.name, result, ctx, true)
            return result
          }
          if (Array.isArray(obj) && target.object.type === 'Identifier' && scope instanceof Locals) {
            const id = target.object.name
            const local = scope.builder(id, ctx)
            if (local && ['push', 'pop', 'unshift', 'shift', 'splice'].includes(name)) {
              const copy = listItems(obj, ctx).slice()
              let value: Value
              if (name === 'splice') {
                const start = number(args[0], ctx)
                const count = args.length === 1 ? copy.length : number(args[1], ctx)
                value = collection(copy.splice(start, count, ...args.slice(2)))
              } else if (name === 'push' || name === 'unshift') value = copy[name](...args)
              else value = name === 'shift' ? copy.shift() : copy.pop()
              ctx.items(copy.length)
              local.assign(id, collection(copy), ctx, true)
              return value
            }
            if (local && ['sort', 'reverse', 'fill', 'copyWithin'].includes(name)) {
              const result = method(obj, name, args, ctx)
              local.assign(id, result, ctx, true)
              return result
            }
          }
          return method(obj, name, args, ctx)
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
