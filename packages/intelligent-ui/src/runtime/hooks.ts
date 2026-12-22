import { checkState, invoke, isCallable, native, reject, type Context, type Value } from './values'

type State = { kind: 'state' | 'reducer'; value: Value; setter: Value; reducer?: Value }
type Memo = { kind: 'memo' | 'callback'; value: Value; deps?: Value[] }
type Slot = State | Memo
type Frame = { id: string; next: number; list?: Map<string, number> }

// The hook order belongs to a single mounted component. An append reuses
// completed sibling trees. A full render visits the live instances again
// and releases slots of children that have actually disappeared.
export class Hooks {
  private slots = new Map<string, Slot>()
  private previous?: Map<string, Slot>
  private readonly tags = new WeakMap<object, number>()
  private tagID = 0
  private components = 0
  private current: Frame = { id: '', next: 0 }
  private rendering?: Context
  private event?: { ctx: Context; before: Map<State, Value> }

  readonly bindings = new Map<string, Value>()

  constructor(private readonly isOutput: (value: Value) => boolean) {
    const react = {
      useState: native((args, ctx) => this.state('state', args, ctx)),
      useReducer: native((args, ctx) => this.state('reducer', args, ctx)),
      useMemo: native((args, ctx) => this.memo('memo', args, ctx)),
      useCallback: native((args, ctx) => this.memo('callback', args, ctx)),
    }
    for (const [name, value] of Object.entries(react)) this.bindings.set(name, value)
    this.bindings.set('React', react)
  }

  render<T>(ctx: Context, fresh: boolean, fn: () => T): T {
    if (fresh) {
      this.current = { id: '', next: 0 }
      this.previous = this.slots
      this.slots = new Map()
    }
    this.rendering = ctx
    try {
      return fn()
    } catch (error) {
      if (this.previous) this.slots = this.previous
      throw error
    } finally {
      this.previous = undefined
      this.rendering = undefined
    }
  }

  eventUpdate(ctx: Context, callback: () => void, commit: () => void) {
    const committed = this.slots
    const before = new Map<State, Value>()
    this.event = { ctx, before }
    try {
      callback()
      if (before.size) commit()
    } catch (error) {
      this.slots = committed
      for (const [slot, value] of before) slot.value = value
      throw error
    } finally {
      this.event = undefined
    }
  }

  component<T>(tag: object, key: string | undefined, fn: () => T) {
    this.components++
    const parent = this.current
    let type = this.tags.get(tag)
    if (!type) this.tags.set(tag, type = ++this.tagID)
    const list = parent.list ??= new Map()
    const site = key === undefined ? String(type) : type + '$' + key.length + ':' + key
    const index = list.get(site) ?? 0
    list.set(site, index + 1)
    const id = parent.id + '/' + site + ':' + index
    if (id.length > 2048) reject()
    this.current = { id, next: 0 }
    try { return fn() }
    finally { this.current = parent }
  }

  private next(ctx: Context) {
    if (ctx !== this.rendering || this.current.next >= 128 || this.slots.size >= 2048) reject()
    return this.current.id + '#' + this.current.next++
  }

  private state(kind: State['kind'], args: Value[], ctx: Context) {
    const id = this.next(ctx)
    const old = this.previous?.get(id)
    if (old && old.kind !== kind) reject()
    const reducer = kind === 'reducer' ? args[0] : undefined
    if (kind === 'reducer' && !isCallable(reducer)) reject()
    let slot = old && 'setter' in old ? old : undefined
    if (!slot) {
      const value = kind === 'reducer'
        ? args[2] === undefined ? args[1] : invoke(args[2], [args[1]], ctx)
        : isCallable(args[0]) ? invoke(args[0], [], ctx) : args[0]
      checkState(value, ctx)
      const setter = native(([arg], event) => {
        if (this.event?.ctx !== event) reject()
        const target = this.slots.get(id)
        if (!target || (target.kind !== 'state' && target.kind !== 'reducer') || target.setter !== setter) reject()
        const next = target.kind === 'reducer' ? invoke(target.reducer, [target.value, arg], event)
          : isCallable(arg) ? invoke(arg, [target.value], event) : arg
        checkState(next, event)
        if (!Object.is(target.value, next)) {
          if (!this.event.before.has(target)) this.event.before.set(target, target.value)
          target.value = next
        }
      })
      slot = { kind, value, setter, reducer }
    } else if (reducer !== undefined) slot = { ...slot, reducer }
    this.slots.set(id, slot)
    return [slot.value, slot.setter]
  }

  private memo(kind: Memo['kind'], [fn, deps]: Value[], ctx: Context) {
    if (!isCallable(fn) || (deps !== undefined && !Array.isArray(deps))) reject()
    const id = this.next(ctx)
    const old = this.previous?.get(id)
    if (old && old.kind !== kind) reject()
    if (deps) ctx.items(deps.length)
    if (old && 'deps' in old && deps && deps.length === old.deps?.length && deps.every((d, i) => Object.is(d, old.deps![i]))) {
      this.slots.set(id, old)
      return old.value
    }
    // Component output carries state and event handlers. Its descendants
    // must participate in every state render even when memo inputs match.
    const components = this.components
    const value = kind === 'memo' ? invoke(fn, [], ctx) : fn
    if (this.components === components && !this.isOutput(value)) this.slots.set(id, { kind, value, deps })
    return value
  }
}
