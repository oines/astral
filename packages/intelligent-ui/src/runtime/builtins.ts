import * as collections from '../stdlib/collections'
import { timers } from './effects'
import * as international from '../stdlib/international'
import { Pattern, regexp, statics, string, stringMethod } from '../stdlib/strings'
import { invoke, native, number, read, reject, scalar, unsupported, type Context, type Value } from './values'

const builtins: Record<string, Value> = {
  ...collections.globals, ...international.globals, ...timers,
  undefined, NaN, Infinity, String: string, RegExp: regexp,
  Boolean: native(([v]) => Boolean(v)),
  isFinite: native(([v], ctx) => Number.isFinite(number(v, ctx))),
  isNaN: native(([v], ctx) => Number.isNaN(number(v, ctx))),
  parseFloat: native(([v], ctx) => parseFloat(ctx.text(String(scalar(v))))),
  parseInt: native(([v, radix], ctx) => parseInt(ctx.text(String(scalar(v))), number(radix, ctx))),
  encodeURIComponent: native(([v], ctx) => ctx.text(encodeURIComponent(ctx.text(String(scalar(v)))))),
  decodeURIComponent: native(([v], ctx) => ctx.text(decodeURIComponent(ctx.text(String(scalar(v)))))),
}

export function builtin(name: string) {
  if (!Object.hasOwn(builtins, name)) reject()
  return builtins[name]
}

export function construct(obj: Value, args: Value[], ctx: Context): Value {
  if (obj === regexp) return invoke(regexp, args, ctx)
  if (international.owns(obj)) return international.construct(obj, args, ctx)
  if (collections.owns(obj)) return collections.construct(obj, args, ctx)
  return reject()
}

export function property(obj: Value, name: string, ctx: Context): Value {
  if (obj === string) return read(statics, name)
  if (obj instanceof Pattern && (name === 'source' || name === 'flags')) return obj[name]
  if (Array.isArray(obj) || collections.owns(obj)) return collections.property(obj, name, ctx)
  if (international.owns(obj)) return international.property(obj, name, ctx)
  return read(obj, name)
}

export function method(obj: Value, name: string, args: Value[], ctx: Context): Value {
  if (typeof obj === 'string') return stringMethod(obj, name, args, ctx)
  if (typeof obj === 'number' || international.owns(obj)) return international.method(obj, name, args, ctx)
  if (Array.isArray(obj) || collections.owns(obj)) return collections.method(obj, name, args, ctx)
  if (obj instanceof Pattern) {
    if (name !== 'test' || obj.flags.includes('g')) return unsupported('RegExp.' + name)
    const input = ctx.text(String(scalar(args[0])))
    return obj.match(input, ctx).test(input)
  }
  if (typeof obj === 'boolean' && name === 'toString') return String(obj)
  return invoke(property(obj, name, ctx), args, ctx)
}
