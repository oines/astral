import { collection, invoke, key, maxItems, maxString, native, number, read, record, reject, scalar } from './values'
import type { Context, Value } from './values'

// Never dispatch by looking up a model-supplied name on a JS prototype.
const math: Record<string, Value> = {
  PI: Math.PI, E: Math.E, LN2: Math.LN2, LN10: Math.LN10, SQRT2: Math.SQRT2,
}
for (const name of [
  'abs', 'acos', 'acosh', 'asin', 'asinh', 'atan', 'atanh', 'atan2', 'cbrt',
  'ceil', 'cos', 'cosh', 'exp', 'expm1', 'floor', 'hypot', 'log', 'log1p', 'log2',
  'log10', 'max', 'min', 'pow', 'round', 'sign', 'sin', 'sinh', 'sqrt', 'tan', 'tanh', 'trunc',
] as const) {
  const fn: (...args: number[]) => number = Math[name]
  if (name === 'max' || name === 'min' || name === 'hypot') {
    math[name] = native((args, ctx) => fn(...args.map(v => number(v, ctx))))
  } else if (fn.length === 2) {
    math[name] = native(([x, y], ctx) => fn(number(x, ctx), number(y, ctx)))
  } else {
    math[name] = native(([x], ctx) => fn(number(x, ctx)))
  }
}

function arrayFrom([source, fn]: Value[], ctx: Context) {
  const length = ctx.items(number(read(source, 'length'), ctx))
  const result = Array.from({ length }, (_, i) => {
    const item = read(source, String(i))
    return fn === undefined ? item : invoke(fn, [item, i], ctx)
  })
  return collection(result)
}

function objectItems(value: Value, mode: 'keys' | 'entries' | 'values', ctx: Context) {
  if (!record(value) && !Array.isArray(value)) reject()
  const keys = Object.keys(value)
  ctx.items(keys.length)
  return collection(keys.map(k => {
    const name = key(k)
    if (mode === 'keys') return name
    const item = read(value, name)
    return mode === 'entries' ? collection([name, item]) : item
  }))
}

const builtins: Record<string, Value> = {
  undefined: undefined, NaN, Infinity, Math: math,
  Number: native((args, ctx) => args.length ? number(args[0], ctx) : 0),
  String: native(args => args.length ? String(scalar(args[0])) : ''),
  Boolean: native(([v]) => Boolean(v)),
  parseFloat: native(([v], ctx) => parseFloat(ctx.text(String(scalar(v))))),
  parseInt: native(([v, radix], ctx) => parseInt(ctx.text(String(scalar(v))), number(radix, ctx))),
  Array: native((args, ctx) => collection(args.length === 1 && typeof args[0] === 'number'
    ? Array.from({ length: ctx.items(args[0]) }) : args)),
  Object: {
    keys: native(([value], ctx) => objectItems(value, 'keys', ctx)),
    entries: native(([value], ctx) => objectItems(value, 'entries', ctx)),
    values: native(([value], ctx) => objectItems(value, 'values', ctx)),
  },
}
const arrayStatics = { from: native(arrayFrom), isArray: native(([v]) => Array.isArray(v)) }
const numberStatics = {
  isFinite: native(([v]) => Number.isFinite(v)),
  isNaN: native(([v]) => Number.isNaN(v)),
  isInteger: native(([v]) => Number.isInteger(v)),
}

export function builtin(name: string) {
  if (!Object.hasOwn(builtins, name)) reject()
  return builtins[name]
}

export function property(obj: Value, name: string) {
  if (obj === builtins.Array) return read(arrayStatics, name)
  if (obj === builtins.Number) return read(numberStatics, name)
  return read(obj, name)
}

function optionalNumber(value: Value, ctx: Context) {
  return value === undefined ? undefined : number(value, ctx)
}

function listMethod(list: Value[], name: string, args: Value[], ctx: Context): Value {
  const [arg, second, third] = args
  ctx.items(list.length)
  const callback = (item: Value, i: number) => invoke(arg, [item, i, list], ctx)
  switch (name) {
    case 'at': return list.at(number(arg, ctx))
    case 'slice': return collection(list.slice(number(arg, ctx), optionalNumber(second, ctx)))
    // Allow range fills on a copy, without mutating a state array during render.
    case 'fill': return collection(list.slice().fill(arg, optionalNumber(second, ctx), optionalNumber(third, ctx)))
    case 'map': return collection(list.map(callback))
    case 'filter': return collection(list.filter(callback))
    case 'some': return list.some(callback)
    case 'every': return list.every(callback)
    case 'find': return list.find(callback)
    case 'findIndex': return list.findIndex(callback)
    case 'includes': return list.includes(arg, optionalNumber(second, ctx))
    case 'indexOf': return list.indexOf(arg, optionalNumber(second, ctx))
    case 'reduce': {
      if (!list.length && args.length < 2) reject()
      let acc = args.length < 2 ? list[0] : second
      for (let i = args.length < 2 ? 1 : 0; i < list.length; i++)
        acc = invoke(arg, [acc, list[i], i, list], ctx)
      return acc
    }
    case 'join': {
      const sep = arg === undefined ? ',' : String(scalar(arg))
      const pieces = list.map(v => v == null ? '' : ctx.text(String(scalar(v))))
      if (sep.length * (list.length - 1) > maxString) reject()
      return ctx.text(pieces.join(sep))
    }
    default: return reject()
  }
}

function stringMethod(s: string, name: string, args: Value[], ctx: Context): Value {
  ctx.text(s)
  const [arg, end] = args
  switch (name) {
    case 'trim': return s.trim()
    case 'toLowerCase': return ctx.text(s.toLowerCase())
    case 'toUpperCase': return ctx.text(s.toUpperCase())
    case 'at': return s.at(number(arg, ctx))
    case 'charAt': return s.charAt(number(arg, ctx))
    case 'slice': case 'substring': return s[name](number(arg, ctx), optionalNumber(end, ctx))
    case 'startsWith': case 'endsWith': case 'includes': case 'indexOf':
      return s[name](ctx.text(String(scalar(arg))), optionalNumber(end, ctx))
    case 'repeat': {
      const n = number(arg, ctx)
      if (!Number.isSafeInteger(n) || n < 0 || n > maxString || n * s.length > maxString) reject()
      return ctx.text(s.repeat(n))
    }
    case 'padStart': case 'padEnd': {
      const n = number(arg, ctx)
      if (!Number.isSafeInteger(n) || n > maxString) reject()
      return ctx.text(s[name](n, end === undefined ? undefined : String(scalar(end))))
    }
    case 'split': {
      // JS converts limit to uint32. Request one extra item to detect overflow
      // without allocating the entire result or silently truncating it.
      const limit = end === undefined ? maxItems + 1 : Math.min(number(end, ctx) >>> 0, maxItems + 1)
      if (!limit) return collection([])
      const pieces = arg === undefined ? [s] : s.split(ctx.text(String(scalar(arg))), limit)
      ctx.items(pieces.length)
      return collection(pieces)
    }
    default: return reject()
  }
}

export function method(obj: Value, name: string, args: Value[], ctx: Context): Value {
  if (Array.isArray(obj)) return listMethod(obj, name, args, ctx)
  if (typeof obj === 'string') return stringMethod(obj, name, args, ctx)
  if (typeof obj === 'number') {
    switch (name) {
      case 'toFixed': case 'toExponential': case 'toPrecision': case 'toString':
        return ctx.text(obj[name](args[0] === undefined ? undefined : number(args[0], ctx)))
    }
  }
  return invoke(property(obj, name), args, ctx)
}
