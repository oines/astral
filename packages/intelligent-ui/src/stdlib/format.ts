import { collection, key, number, read, record, reject, scalar, unsupported, type Context, type Value } from '../runtime/values'

export const intlKinds = ['NumberFormat', 'DateTimeFormat', 'Collator', 'RelativeTimeFormat'] as const
type IntlKind = typeof intlKinds[number]
export type Formatter = InstanceType<(typeof Intl)[IntlKind]>
type DateMethod = 'toLocaleString' | 'toLocaleDateString' | 'toLocaleTimeString'
interface Factory {
  new (locales: string | string[] | undefined, opts: Record<string, Value>): Formatter
  supportedLocalesOf(locales: string | string[], opts: Record<string, Value>): string[]
}
const constructors: Record<IntlKind, Factory> = Intl

// Never pass model objects to Intl. Read own data properties into a fresh
// record so native locale handling cannot invoke getters or coercion hooks.
function shortString(value: Value, ctx: Context) {
  if (typeof value !== 'string' || value.length > 128) reject()
  return ctx.text(value)
}

function locales(input: Value, ctx: Context) {
  if (input === undefined) return undefined
  if (!Array.isArray(input)) return shortString(input, ctx)
  if (input.length > 8) reject()
  return Array.from({ length: input.length }, (_, i) => shortString(read(input, String(i)), ctx))
}

function options(input: Value, ctx: Context) {
  const out: Record<string, Value> = Object.create(null)
  if (input === undefined) return out
  if (!record(input)) reject()
  const names = Object.keys(input)
  if (names.length > 32) reject()
  ctx.step(names.length)
  for (const name of names) {
    const value = scalar(read(input, ctx.text(key(name))))
    if (typeof value === 'number' && !Number.isFinite(value)) reject()
    if (value !== undefined) out[name] = typeof value === 'string' ? shortString(value, ctx) : value
  }
  return out
}

// A Date's three locale methods have different defaults from DateTimeFormat.
// Set them explicitly so we can reuse the formatter across rows of one chart.
function dateDefaults(kind: DateMethod, opts: Record<string, Value>) {
  const date = kind !== 'toLocaleTimeString'
  const time = kind !== 'toLocaleDateString'
  if ((!time && 'timeStyle' in opts) || (!date && 'dateStyle' in opts)) reject()
  if ('dateStyle' in opts || 'timeStyle' in opts) return
  if (date && ['weekday', 'year', 'month', 'day'].some(k => k in opts)) return
  if (time && ['dayPeriod', 'hour', 'minute', 'second', 'fractionalSecondDigits'].some(k => k in opts)) return
  if (date) opts.year = opts.month = opts.day = 'numeric'
  if (time) opts.hour = opts.minute = opts.second = 'numeric'
}

// One small cache per render/event. No rendered values or locale preferences
// survive through a global LRU, and distinct ICU constructors are bounded.
const cache = new WeakMap<Context, Map<string, Formatter>>()
export function formatter(kind: IntlKind | DateMethod, args: Value[], ctx: Context): Formatter {
  ctx.step(32)
  const lang = locales(args[0], ctx)
  const opts = options(args[1], ctx)
  let existing = cache.get(ctx)
  if (!existing) cache.set(ctx, existing = new Map())
  const id = JSON.stringify([kind, lang, opts])
  const known = existing.get(id)
  if (known) return known
  if (existing.size >= 16) reject()
  if (kind === 'toLocaleString' || kind === 'toLocaleDateString' || kind === 'toLocaleTimeString') {
    dateDefaults(kind, opts)
    kind = 'DateTimeFormat'
  }
  try {
    const instance = new constructors[kind](lang, opts)
    existing.set(id, instance)
    return instance
  } catch (error) {
    if (error instanceof RangeError || error instanceof TypeError) return unsupported('Intl.' + kind)
    throw error
  }
}

export function supported(kind: IntlKind | 'canonical', args: Value[], ctx: Context) {
  ctx.step(512)
  const lang = locales(args[0], ctx)
  const values = kind === 'canonical' ? Intl.getCanonicalLocales(lang)
    : constructors[kind].supportedLocalesOf(lang ?? [], options(args[1], ctx))
  return collection(values.map(s => ctx.text(s)))
}

function numericInput(value: Value, ctx: Context): number | Intl.StringNumericLiteral {
  // Let Intl handle long decimal strings without losing integer precision.
  if (typeof value === 'string') {
    if (value.length > 512) reject()
    const decimal = value.trim()
    if (/^[+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:e[+-]?\d+)?$/i.test(decimal)) {
      ctx.text(value)
      return decimal as Intl.StringNumericLiteral
    }
  }
  return number(value, ctx)
}

function parts(values: { type: string; value: string; source?: string; unit?: string }[], ctx: Context) {
  ctx.items(values.length)
  return collection(values.map(part => {
    const type = ctx.text(part.type), value = ctx.text(part.value)
    if (part.unit) return collection({ type, value, unit: ctx.text(part.unit) })
    return collection(part.source ? { type, value, source: ctx.text(part.source) } : { type, value })
  }))
}

export function format(f: Formatter, name: string, args: Value[], ctx: Context): Value {
  // A sort performs many comparisons. Charge both strings on each call,
  // including when the bound comparator is reused by a later event.
  if (f instanceof Intl.Collator && name === 'compare') {
    ctx.step(4)
    return f.compare(ctx.text(String(scalar(args[0]))), ctx.text(String(scalar(args[1]))))
  }
  ctx.step(48)
  if (name === 'resolvedOptions') {
    const result = { ...f.resolvedOptions() }
    for (const field of Object.values(result)) if (typeof field === 'string') ctx.text(field)
    return collection(result)
  }
  if (f instanceof Intl.Collator) return unsupported('Intl.Collator.' + name)
  if (f instanceof Intl.RelativeTimeFormat) {
    if (name !== 'format' && name !== 'formatToParts') return unsupported('Intl.RelativeTimeFormat.' + name)
    const n = number(args[0], ctx)
    const unit = shortString(args[1], ctx) as Intl.RelativeTimeFormatUnit
    try {
      return name === 'format' ? ctx.text(f.format(n, unit)) : parts(f.formatToParts(n, unit), ctx)
    } catch (error) {
      if (error instanceof RangeError) return unsupported('Intl.RelativeTimeFormat.' + name)
      throw error
    }
  }
  if (f instanceof Intl.NumberFormat) {
    const n = numericInput(args[0], ctx)
    if (name === 'format') return ctx.text(f.format(n))
    if (name === 'formatToParts') return parts(f.formatToParts(n), ctx)
    if (name === 'formatRange' && f.formatRange) return ctx.text(f.formatRange(n, numericInput(args[1], ctx)))
    if (name === 'formatRangeToParts' && f.formatRangeToParts) return parts(f.formatRangeToParts(n, numericInput(args[1], ctx)), ctx)
    return unsupported('Intl.NumberFormat.' + name)
  }
  const time = args[0] === undefined ? undefined : number(args[0], ctx)
  if (name === 'format') return ctx.text(f.format(time))
  if (name === 'formatToParts') return parts(f.formatToParts(time), ctx)
  if (name === 'formatRange' && f.formatRange && time !== undefined) return ctx.text(f.formatRange(time, number(args[1], ctx)))
  if (name === 'formatRangeToParts' && f.formatRangeToParts && time !== undefined) return parts(f.formatRangeToParts(time, number(args[1], ctx)), ctx)
  return unsupported('Intl.DateTimeFormat.' + name)
}
