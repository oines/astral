import { invoke, key, native, number, reject, scalar, unsupported, type Context, type Value } from '../runtime/values'
import { format, formatter, intlKinds, supported, type Formatter } from './format'

// Only opaque handles enter the expression scope. Real Date and Intl objects
// and all of their prototype methods stay behind this module boundary.
class Handle {}
const instances = new WeakMap<Handle, Date | Formatter>()
function wrap(value: Date | Formatter) {
  const handle = new Handle()
  instances.set(handle, value)
  return handle
}

export function dateValue(value: Value): number | undefined {
  const date = value instanceof Handle && instances.get(value)
  return date instanceof Date ? date.getTime() : undefined
}

function numeric(value: Value, ctx: Context) {
  return number(dateValue(value) ?? value, ctx)
}

const math: Record<string, Value> = {
  // Sampling in a user action or a timer can update state deliberately.
  // Replaying a render must not reshuffle an illustration.
  random: native((_, ctx) => ctx.action ? Math.random() : reject()),
  E: Math.E, LN2: Math.LN2, LN10: Math.LN10, LOG2E: Math.LOG2E,
  LOG10E: Math.LOG10E, PI: Math.PI, SQRT1_2: Math.SQRT1_2, SQRT2: Math.SQRT2,
}
for (const name of [
  'abs', 'acos', 'acosh', 'asin', 'asinh', 'atan', 'atanh', 'atan2', 'cbrt', 'ceil',
  'clz32', 'cos', 'cosh', 'exp', 'expm1', 'floor', 'fround', 'hypot', 'imul', 'log', 'log1p',
  'log2', 'log10', 'max', 'min', 'pow', 'round', 'sign', 'sin', 'sinh', 'sqrt', 'tan', 'tanh', 'trunc',
] as const) {
  const fn: (...args: number[]) => number = Math[name]
  if (name === 'max' || name === 'min' || name === 'hypot') {
    math[name] = native((args, ctx) => {
      ctx.items(args.length)
      return fn(...args.map(v => numeric(v, ctx)))
    })
  } else if (fn.length === 2) {
    math[name] = native(([x, y], ctx) => fn(numeric(x, ctx), numeric(y, ctx)))
  } else {
    math[name] = native(([x], ctx) => fn(numeric(x, ctx)))
  }
}

const numbers = {
  EPSILON: Number.EPSILON, MAX_VALUE: Number.MAX_VALUE, MIN_VALUE: Number.MIN_VALUE,
  MAX_SAFE_INTEGER: Number.MAX_SAFE_INTEGER, MIN_SAFE_INTEGER: Number.MIN_SAFE_INTEGER,
  NaN, POSITIVE_INFINITY: Infinity, NEGATIVE_INFINITY: -Infinity,
  isFinite: native(([v]) => Number.isFinite(v)),
  isNaN: native(([v]) => Number.isNaN(v)),
  isInteger: native(([v]) => Number.isInteger(v)),
  isSafeInteger: native(([v]) => Number.isSafeInteger(v)),
  parseFloat: native(([v], ctx) => Number.parseFloat(ctx.text(String(scalar(v))))),
  parseInt: native(([v, radix], ctx) => Number.parseInt(ctx.text(String(scalar(v))), number(radix, ctx))),
}

function numberMethod(n: number, name: string, args: Value[], ctx: Context) {
  if (name === 'valueOf') return n
  if (name === 'toLocaleString') return format(formatter('NumberFormat', args, ctx), 'format', [n], ctx)
  switch (name) {
    case 'toFixed': case 'toPrecision': case 'toExponential': case 'toString': {
      const digits = args[0] === undefined ? undefined : numeric(args[0], ctx)
      try { return ctx.text(n[name](digits)) }
      catch (error) {
        if (error instanceof RangeError) return unsupported('Number.' + name)
        throw error
      }
    }
    default: return unsupported('Number.' + name)
  }
}

function dateString(input: Value, ctx: Context) {
  const source = String(scalar(input))
  if (source.length > 512) reject()
  return ctx.text(source)
}

function components(args: Value[], ctx: Context): [number, number, number, number, number, number, number] {
  const [y = NaN, month = 0, day = 1, h = 0, m = 0, s = 0, ms = 0] = args.slice(0, 7).map(v => numeric(v, ctx))
  return [y, month, day, h, m, s, ms]
}

const dates = {
  now: native(() => Date.now()),
  parse: native(([v], ctx) => Date.parse(dateString(v, ctx))),
  UTC: native((args, ctx) => Date.UTC(...components(args, ctx))),
}

const dateReads = [
  'getDate', 'getDay', 'getFullYear', 'getHours', 'getMilliseconds', 'getMinutes', 'getMonth',
  'getSeconds', 'getTime', 'getTimezoneOffset', 'getUTCDate', 'getUTCDay', 'getUTCFullYear',
  'getUTCHours', 'getUTCMilliseconds', 'getUTCMinutes', 'getUTCMonth', 'getUTCSeconds',
  'toDateString', 'toISOString', 'toJSON', 'toString', 'toTimeString', 'toUTCString', 'valueOf',
] as const

function dateMethod(date: Date, name: string, args: Value[], ctx: Context) {
  if (name.startsWith('set')) reject()
  if (name === 'toLocaleString' || name === 'toLocaleDateString' || name === 'toLocaleTimeString') {
    if (Number.isNaN(date.getTime())) return ctx.text('Invalid Date')
    return format(formatter(name, args, ctx), 'format', [date.getTime()], ctx)
  }
  const method = dateReads.find(k => k === name)
  if (!method) return unsupported('Date.' + name)
  const value = date[method]()
  return typeof value === 'string' ? ctx.text(value) : value
}

const intl = {
  NumberFormat: native((args, ctx) => wrap(formatter('NumberFormat', args, ctx))),
  DateTimeFormat: native((args, ctx) => wrap(formatter('DateTimeFormat', args, ctx))),
  Collator: native((args, ctx) => wrap(formatter('Collator', args, ctx))),
  RelativeTimeFormat: native(() => unsupported('Intl.RelativeTimeFormat requires new')),
  getCanonicalLocales: native((args, ctx) => supported('canonical', args, ctx)),
}
export const globals: Record<string, Value> = {
  Math: new Handle(), Intl: new Handle(),
  Number: native((args, ctx) => args.length ? numeric(args[0], ctx) : 0),
  Date: native((_, ctx) => ctx.text(Date())),
}

const statics = new Map<Value, [string, Record<string, Value>]>([
  [globals.Math, ['Math', math]],
  [globals.Number, ['Number', numbers]],
  [globals.Date, ['Date', dates]],
  [globals.Intl, ['Intl', intl]],
])
for (const kind of intlKinds) {
  statics.set(intl[kind], ['Intl.' + kind, {
    supportedLocalesOf: native((args, ctx) => supported(kind, args, ctx)),
  }])
}

export function owns(obj: Value): boolean {
  return obj instanceof Handle || statics.has(obj)
}

export function property(obj: Value, name: string, ctx: Context): Value {
  key(name)
  const item = statics.get(obj)
  if (item) {
    const [prefix, table] = item
    if (Object.hasOwn(table, name)) return table[name]
    return unsupported(prefix + '.' + name)
  }
  if (!(obj instanceof Handle)) reject()
  const instance = instances.get(obj)
  if (!instance) reject()
  if (instance instanceof Date) return unsupported('Date.' + name)
  // Only these getters return bound callbacks, e.g. xs.sort(collator.compare).
  if ((name === 'format' && (instance instanceof Intl.NumberFormat || instance instanceof Intl.DateTimeFormat))
    || (name === 'compare' && instance instanceof Intl.Collator)) {
    ctx.step()
    return native((args, budget) => method(obj, name, args, budget))
  }
  return unsupported('Intl.' + instance.constructor.name + '.' + name)
}

export function method(obj: Value, name: string, args: Value[], ctx: Context): Value {
  key(name)
  if (typeof obj === 'number') return numberMethod(obj, name, args, ctx)
  const instance = obj instanceof Handle && instances.get(obj)
  if (!instance) return invoke(property(obj, name, ctx), args, ctx)
  if (instance instanceof Date) return dateMethod(instance, name, args, ctx)
  if (instance instanceof Intl.Collator) return format(instance, name, args, ctx)
  return format(instance, name, [dateValue(args[0]) ?? args[0], dateValue(args[1]) ?? args[1]], ctx)
}

export function construct(obj: Value, args: Value[], ctx: Context): Value {
  const kind = intlKinds.find(kind => obj === intl[kind])
  if (kind) return wrap(formatter(kind, args, ctx))
  if (obj !== globals.Date) reject()
  ctx.step(16)
  if (!args.length) return wrap(new Date())
  if (args.length > 1) return wrap(new Date(...components(args, ctx)))
  const value = args[0]
  return wrap(new Date(typeof value === 'string' ? dateString(value, ctx) : numeric(value, ctx)))
}
