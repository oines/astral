import { collection, key, number, read, record, reject, scalar, unsupported, type Context, type Value } from '../runtime/values'

export type Formatter = Intl.DateTimeFormat | Intl.NumberFormat
type Kind = 'NumberFormat' | 'DateTimeFormat' | 'toLocaleString' | 'toLocaleDateString' | 'toLocaleTimeString'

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
function dateDefaults(kind: Kind, opts: Record<string, Value>) {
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
export function formatter(kind: Kind, args: Value[], ctx: Context): Formatter {
  ctx.step(32)
  const lang = locales(args[0], ctx)
  const opts = options(args[1], ctx)
  let existing = cache.get(ctx)
  if (!existing) cache.set(ctx, existing = new Map())
  const id = JSON.stringify([kind, lang, opts])
  const known = existing.get(id)
  if (known) return known
  if (existing.size >= 16) reject()
  if (kind !== 'DateTimeFormat' && kind !== 'NumberFormat') dateDefaults(kind, opts)
  try {
    const instance = kind === 'NumberFormat'
      ? new Intl.NumberFormat(lang, opts)
      : new Intl.DateTimeFormat(lang, opts)
    existing.set(id, instance)
    return instance
  } catch (error) {
    if (error instanceof RangeError || error instanceof TypeError) return unsupported('Intl.' + kind)
    throw error
  }
}

export function supported(kind: 'NumberFormat' | 'DateTimeFormat' | 'canonical', args: Value[], ctx: Context) {
  ctx.step(512)
  const lang = locales(args[0], ctx)
  let values: string[]
  if (kind === 'canonical') values = Intl.getCanonicalLocales(lang)
  else if (kind === 'NumberFormat') values = Intl.NumberFormat.supportedLocalesOf(lang ?? [], options(args[1], ctx))
  else values = Intl.DateTimeFormat.supportedLocalesOf(lang ?? [], options(args[1], ctx))
  return collection(values.map(s => ctx.text(s)))
}

function numericInput(value: Value, ctx: Context): number | Intl.StringNumericLiteral {
  // Let Intl handle long decimal strings without losing integer precision.
  if (typeof value === 'string') {
    if (value.length > 512) reject()
    if (/^[+-]?\d+(?:\.\d+)?$/.test(value)) return ctx.text(value) as Intl.StringNumericLiteral
  }
  return number(value, ctx)
}

function parts(values: { type: string; value: string; source?: string }[], ctx: Context) {
  ctx.items(values.length)
  return collection(values.map(part => {
    const type = ctx.text(part.type), value = ctx.text(part.value)
    return collection(part.source ? { type, value, source: ctx.text(part.source) } : { type, value })
  }))
}

export function format(f: Formatter, name: string, args: Value[], ctx: Context): Value {
  ctx.step(48)
  if (name === 'resolvedOptions') {
    const result = { ...f.resolvedOptions() }
    for (const field of Object.values(result)) if (typeof field === 'string') ctx.text(field)
    return collection(result)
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
