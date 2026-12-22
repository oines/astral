import {
  collection, invoke, isCallable, key, maxItems, native, number, read, record, reject, scalar, unsupported,
  type Context, type Value,
} from '../runtime/values'
import { listItems, listMethod } from './lists'
import { json } from './json'

// Neither a plain record nor an actual JS Map/Set is exposed to model code.
// Only the read-only operations below can see a handle's contents.
class Keyed {
  constructor(readonly data: Map<Value, Value> | Set<Value>) {}
}

function keyedMethod(handle: Keyed, name: string, [arg]: Value[], ctx: Context): Value {
  const data = handle.data
  switch (name) {
    case 'has': return data.has(arg)
    case 'get': return data instanceof Map ? data.get(arg) : unsupported('Set.get')
    case 'set': case 'delete': case 'add': case 'clear': return reject()
  }
  ctx.items(data.size)
  switch (name) {
    case 'keys': return collection(Array.from(data.keys()))
    case 'values': return collection(Array.from(data.values()))
    case 'entries': return collection(Array.from(data.entries(), pair => collection(pair)))
    case 'forEach':
      if (!isCallable(arg)) reject()
      return data.forEach((v, k) => invoke(arg, [v, k, handle], ctx))
    default: return unsupported((data instanceof Map ? 'Map.' : 'Set.') + name)
  }
}

// Only known iterables. In particular no JS iterator protocol lookup on a
// model-provided value. String iteration is by code point, indexing by UTF-16.
export function iterate(value: Value, ctx: Context): Value[] {
  if (Array.isArray(value)) return listItems(value, ctx)
  if (typeof value === 'string') {
    ctx.text(value)
    if (value.length > 2 * maxItems) reject()
    const chars = Array.from(value)
    ctx.items(chars.length)
    return chars
  }
  if (value instanceof Keyed) {
    const data = value.data
    ctx.items(data.size)
    return data instanceof Map ? Array.from(data.entries(), pair => collection(pair)) : Array.from(data)
  }
  return reject()
}

function array(args: Value[], ctx: Context) {
  if (args.length === 1 && typeof args[0] === 'number') return collection(Array.from({ length: ctx.items(args[0]) }))
  ctx.items(args.length)
  return collection(args.slice())
}

function arrayFrom([source, fn]: Value[], ctx: Context) {
  if (fn !== undefined && !isCallable(fn)) reject()
  const map = (item: Value, i: number) => fn === undefined ? item : invoke(fn, [item, i], ctx)
  if (record(source)) {
    const length = ctx.items(number(read(source, 'length') ?? 0, ctx))
    return collection(Array.from({ length }, (_, i) => map(read(source, String(i)), i)))
  }
  const values = iterate(source, ctx)
  return collection(fn === undefined ? values.slice() : values.map(map))
}

function object([value]: Value[]): Value {
  if (value == null) return collection(Object.create(null))
  if (Array.isArray(value) || record(value) || value instanceof Keyed) return value
  return reject()
}

function objectItems(value: Value, mode: 'keys' | 'entries' | 'values', ctx: Context) {
  if (typeof value === 'string') ctx.items(value.length)
  else if (!record(value) && !Array.isArray(value)) reject()
  const keys = Object.keys(value)
  ctx.items(keys.length)
  return collection(keys.map(k => {
    const name = key(k)
    if (mode === 'keys') return name
    const item = read(value, name)
    return mode === 'entries' ? collection([name, item]) : item
  }))
}

function entries(value: Value, ctx: Context, put: (k: Value, v: Value) => void) {
  for (const pair of iterate(value, ctx)) {
    if (!Array.isArray(pair) && !record(pair)) reject()
    put(read(pair, '0'), read(pair, '1'))
  }
}

function fromEntries([value]: Value[], ctx: Context) {
  const out: Record<string, Value> = Object.create(null)
  entries(value, ctx, (k, v) => { out[key(String(scalar(k)))] = v })
  return collection(out)
}

function groupBy([source, fn]: Value[], ctx: Context, asMap: boolean) {
  if (!isCallable(fn)) reject()
  const groups = new Map<Value, Value[]>()
  iterate(source, ctx).forEach((value, i) => {
    const id = invoke(fn, [value, i], ctx)
    const name = asMap ? id : key(String(scalar(id)))
    const group = groups.get(name)
    if (group) group.push(value)
    else groups.set(name, [value])
  })
  for (const group of groups.values()) collection(group)
  if (asMap) return new Keyed(groups)
  const result: Record<string, Value> = Object.create(null)
  for (const [name, group] of groups) result[key(name)] = group
  return collection(result)
}

const arrayStatics = {
  from: native(arrayFrom),
  isArray: native(([v]) => Array.isArray(v)),
  of: native((args, ctx) => { ctx.items(args.length); return collection(args.slice()) }),
}
const objectStatics = {
  keys: native(([v], ctx) => objectItems(v, 'keys', ctx)),
  entries: native(([v], ctx) => objectItems(v, 'entries', ctx)),
  values: native(([v], ctx) => objectItems(v, 'values', ctx)),
  fromEntries: native(fromEntries),
  hasOwn: native(([v, name]) => {
    if (!record(v) && !Array.isArray(v) && typeof v !== 'string') reject()
    return Object.hasOwn(typeof v === 'string' ? Object(v) : v, key(String(scalar(name))))
  }),
  is: native(([a, b]) => Object.is(a, b)),
  groupBy: native((args, ctx) => groupBy(args, ctx, false)),
}
const mapStatics = { groupBy: native((args, ctx) => groupBy(args, ctx, true)) }

export const globals: Record<string, Value> = {
  Array: native(array), Object: native(object), Map: native(reject), Set: native(reject), JSON: json,
}
const statics = new Map<Value, [string, Record<string, Value>]>([
  [globals.Array, ['Array', arrayStatics]], [globals.Object, ['Object', objectStatics]],
  [globals.Map, ['Map', mapStatics]], [globals.Set, ['Set', {}]], [globals.JSON, ['JSON', json]],
])

export function owns(obj: Value) {
  return obj instanceof Keyed || statics.has(obj)
}

export function property(obj: Value, name: string, _ctx: Context): Value {
  key(name)
  if (Array.isArray(obj)) return read(obj, name)
  if (obj instanceof Keyed) return name === 'size' ? obj.data.size : reject()
  const entry = statics.get(obj)
  if (!entry) reject()
  const [prefix, fields] = entry
  if (!Object.hasOwn(fields, name)) return unsupported(prefix + '.' + name)
  return read(fields, name)
}

export function method(obj: Value, name: string, args: Value[], ctx: Context): Value {
  key(name)
  if (Array.isArray(obj)) return listMethod(obj, name, args, ctx)
  if (obj instanceof Keyed) return keyedMethod(obj, name, args, ctx)
  return invoke(property(obj, name, ctx), args, ctx)
}

export function construct(obj: Value, args: Value[], ctx: Context): Value {
  if (obj === globals.Array) return array(args, ctx)
  if (obj === globals.Object) return object(args)
  const source = args[0]
  if (obj === globals.Set) return new Keyed(new Set(source == null ? [] : iterate(source, ctx)))
  if (obj === globals.Map) {
    const map = new Map<Value, Value>()
    if (source != null) entries(source, ctx, (k, v) => map.set(k, v))
    return new Keyed(map)
  }
  return reject()
}
