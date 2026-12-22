import type { JSXElement, JSXFragment } from 'estree-jsx'
import type { Effects } from './effects'

export type Value = unknown
export type Scope = Pick<ReadonlyMap<string, Value>, 'has' | 'get'>
type JSX = (node: JSXElement | JSXFragment, scope: Scope, ctx: Context) => Value

// Only a known presentation operation can fail locally. Access violations
// and exhausted budgets must escape every presentation boundary.
export class UnsupportedOperation extends Error {
  constructor(readonly operation: string) { super('Unsupported operation: ' + operation) }
}
export function unsupported(name: string): never {
  throw new UnsupportedOperation(name)
}

export function reject(): never {
  throw new Error('Unsupported interactive expression')
}

function exhausted(): never {
  throw new Error('Interactive expression limit exceeded')
}

// One budget for a complete render or event, including all callbacks, array
// iterations and embedded JSX. No closure keeps the budget of its creation.
export const maxItems = 4096
export const maxString = 65536
const maxNodes = 16384
const maxText = 262144
const maxDepth = 32
export class Context {
  action?: ReturnType<Effects['action']>
  private journal?: (() => void)[]
  private steps = 100000
  private characters = 524288
  private depth = 0

  constructor(readonly jsx: JSX) {}

  undo(fn: () => void) {
    (this.journal ??= []).push(fn)
  }
  finish(committed: boolean) {
    if (!committed && this.journal) {
      for (let i = this.journal.length - 1; i >= 0; i--) this.journal[i]!()
    }
    this.journal = this.action = undefined
  }

  step(n = 1) {
    if ((this.steps -= n) < 0) exhausted()
  }
  enter() {
    this.step()
    if (++this.depth > 96) exhausted()
  }
  leave() {
    this.depth--
  }
  items(n: number) {
    if (!Number.isSafeInteger(n) || n < 0 || n > maxItems) exhausted()
    this.step(n)
    return n
  }
  text(value: string) {
    if (value.length > maxString || (this.characters -= value.length) < 0) exhausted()
    return value
  }
}

export function createContext(jsx: JSX) {
  return new Context(jsx)
}

// Only these handles are callable. An actual JS function in data or in a
// property is never invoked, and the handle exposes no members to the model.
type Body = (args: Value[], ctx: Context) => Value
class Callable {
  constructor(readonly run: Body) {}
}

export function native(body: Body): Value {
  return new Callable(body)
}

export function isCallable(value: Value): boolean {
  return value instanceof Callable
}

export function invoke(fn: Value, args: Value[], ctx: Context): Value {
  if (!(fn instanceof Callable)) reject()
  ctx.enter()
  try {
    return fn.run(args, ctx)
  } finally {
    ctx.leave()
  }
}

export function scalar(value: Value) {
  if (value == null || typeof value === 'boolean' || typeof value === 'number' || typeof value === 'string') return value
  return reject()
}

export function number(value: Value, ctx: Context) {
  if (typeof value === 'string') ctx.text(value)
  return Number(scalar(value))
}

export function key(value: Value): string {
  if (typeof value !== 'string' && typeof value !== 'number') reject()
  const name = String(value)
  if (name.length > 256 || name.startsWith('__') || name === 'constructor' || name === 'prototype') reject()
  return name
}

export function record(value: Value): value is Record<string, Value> {
  if (!value || typeof value !== 'object') return false
  const prototype = Object.getPrototypeOf(value)
  return prototype === null || prototype === Object.prototype
}

export class Ref {
  readonly kind = 'ref'
  constructor(public current: Value, ctx: Context) {
    checkState(current, ctx)
  }

  set(value: Value, ctx: Context) {
    if (!ctx.action) reject()
    checkState(value, ctx)
    const old = this.current
    ctx.undo(() => { this.current = old })
    this.current = value
  }
}

export function read(value: Value, name: string): Value {
  if (value instanceof Ref && name === 'current') return value.current
  if (Array.isArray(value) || typeof value === 'string') {
    if (name === 'length') return value.length
    if (!/^(0|[1-9]\d*)$/.test(name)) reject()
    if (typeof value === 'string') return value[Number(name)]
  } else if (!record(value)) reject()
  const descriptor = Object.getOwnPropertyDescriptor(value, name)
  if (!descriptor) return undefined
  if (!('value' in descriptor)) reject()
  return descriptor.value
}

// Bound the expanded size, not just the number of allocations. For example
// repeatedly embedding the same array twice must not produce a huge tree
// for a renderer to flatten or for a later event to retain.
interface Size { nodes: number; chars: number; depth: number }
const sizes = new WeakMap<object, Size>()
export function isCollection(value: object) { return sizes.has(value) }
export function collection<T extends Value[] | Record<string, Value>>(value: T): T {
  const size = { nodes: 1, chars: 0, depth: 1 }
  for (const item of Array.isArray(value) ? value : Object.values(value)) {
    const nested = item && typeof item === 'object' ? sizes.get(item) : undefined
    size.nodes += nested?.nodes ?? 1
    size.chars += typeof item === 'string' ? item.length : nested?.chars ?? 0
    if (nested) size.depth = Math.max(size.depth, nested.depth + 1)
    if (size.nodes > maxNodes || size.chars > maxText || size.depth > maxDepth) exhausted()
  }
  sizes.set(value, size)
  return value
}

// Revalidate independently of the render's transient allocation limits.
// Persisted state may contain only bounded data, never closures or UI nodes.
export function checkState(value: Value, ctx?: Context) {
  let remaining = maxNodes
  let chars = maxText
  function visit(v: Value, depth: number) {
    ctx?.step()
    if (--remaining < 0 || depth > maxDepth) exhausted()
    if (typeof v === 'string') {
      ctx?.text(v)
      if (v.length > maxString || (chars -= v.length) < 0) exhausted()
    } else if (Array.isArray(v)) {
      if (v.length > maxItems) exhausted()
      for (let i = 0; i < v.length; i++) visit(read(v, String(i)), depth + 1)
    } else if (record(v)) {
      const names = Object.keys(v)
      if (names.length > maxItems) exhausted()
      for (const name of names) {
        if ((chars -= name.length) < 0) exhausted()
        visit(read(v, key(name)), depth + 1)
      }
    } else if (v != null && typeof v !== 'boolean' && !Number.isFinite(v)) reject()
  }
  visit(value, 0)
}
