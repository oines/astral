import { describe, expect, it, vi } from 'vitest'
import { checkState, createContext, invoke, read, UnsupportedOperation, type Value } from '../runtime/values'
import { construct, dateValue, globals, method, owns, property } from './international'
import { stringMethod } from './strings'

const budget = () => createContext(() => { throw new Error('unexpected JSX') })
const call = (obj: Value, name: string, ...args: Value[]) => method(obj, name, args, budget())
const makeDate = (...args: Value[]) => construct(globals.Date, args, budget())

describe('live numeric labels', () => {
  it('keeps JS numeric syntax and ignores extra callback arguments', () => {
    expect(call(globals.Math, 'abs', -2, 0, [-2])).toBe(2)
    expect(call(globals.Math, 'hypot', 3, 4)).toBe(5)
    expect(call(globals.Math, 'clz32', 1)).toBe(31)
    expect(call(globals.Math, 'imul', 0xffffffff, 5)).toBe(-5)
    expect(call(globals.Math, 'fround', 0.1)).toBe(Math.fround(0.1))
    expect(property(globals.Math, 'SQRT1_2', budget())).toBe(Math.SQRT1_2)
    expect(property(globals.Number, 'EPSILON', budget())).toBe(Number.EPSILON)
    expect(call(globals.Number, 'isSafeInteger', Number.MAX_SAFE_INTEGER + 1)).toBe(false)
    expect(call(globals.Number, 'parseInt', 'ff', 16)).toBe(255)
    expect(call(globals.Number, 'parseFloat', '3.25°C')).toBe(3.25)
    expect(call(255, 'toString', 16)).toBe('ff')
    expect(call(12.5, 'toExponential', 2)).toBe('1.25e+1')
    expect(call(12.5, 'toPrecision', 4)).toBe('12.50')
    expect(call(12.5, 'toFixed', 2)).toBe('12.50')
    expect(call(12.5, 'valueOf')).toBe(12.5)
  })

  it('formats currency, percentages and parts in the requested locales', () => {
    const opts = { style: 'currency', currency: 'CNY' } as const
    const langs = ['zh-CN', 'en-US']
    const expected = new Intl.NumberFormat(langs, opts)
    const ctor = property(globals.Intl, 'NumberFormat', budget())
    const direct = call(globals.Intl, 'NumberFormat', langs, opts)
    const constructed = construct(ctor, [langs, opts], budget())
    expect(call(123456.78, 'toLocaleString', langs, opts)).toBe(expected.format(123456.78))
    expect(call(0.125, 'toLocaleString', 'en-US', { style: 'percent' })).toBe('13%')
    expect(call(direct, 'format', 123456.78)).toBe(expected.format(123456.78))
    expect(call(constructed, 'formatToParts', 123456.78)).toEqual(expected.formatToParts(123456.78))
    expect(call(constructed, 'resolvedOptions')).toEqual(expected.resolvedOptions())
    expect(call(ctor, 'supportedLocalesOf', langs)).toEqual(Intl.NumberFormat.supportedLocalesOf(langs))
    expect(call(globals.Intl, 'getCanonicalLocales', 'zh-cn')).toEqual(['zh-CN'])
    const fmt = property(direct, 'format', budget())
    expect([100, 200].map((n, i, arr) => invoke(fmt, [n, i, arr], budget()))).toEqual([100, 200].map(expected.format))
    for (const decimal of ['9007199254740993.12', ' 9007199254740993.12 ', '900719925474099312e-2'] as const) {
      expect(call(direct, 'format', decimal)).toBe(expected.format(decimal))
    }
    expect(call(direct, 'formatRange', 1, 2)).toEqual(expected.formatRange(1, 2))
    expect(call(direct, 'formatRangeToParts', 1, 2)).toEqual(expected.formatRangeToParts(1, 2))
  })

  it('formats measured values with their units', () => {
    const opts = { style: 'unit', unit: 'kilometer-per-hour', unitDisplay: 'long' } as const
    expect(call(12.5, 'toLocaleString', 'zh-CN', opts)).toBe((12.5).toLocaleString('zh-CN', opts))
  })
})

describe('live sorting', () => {
  it('exposes a bound, budgeted comparator with the requested collation', () => {
    const langs = ['zh-CN', 'en']
    const opts = { sensitivity: 'base', numeric: true } as const
    const expected = new Intl.Collator(langs, opts)
    const ctor = property(globals.Intl, 'Collator', budget())
    const cmp = construct(ctor, [langs, opts], budget())
    expect(call(ctor, 'supportedLocalesOf', langs)).toEqual(Intl.Collator.supportedLocalesOf(langs))
    expect(call(cmp, 'resolvedOptions')).toEqual(expected.resolvedOptions())
    const compare = property(cmp, 'compare', budget())
    const names = ['张10', '李', '张2', '王']
    expect(names.toSorted((a, b) => Number(invoke(compare, [a, b], budget())))).toEqual(names.toSorted(expected.compare))
    expect(call(cmp, 'compare', 'É', 'e')).toBe(0)
    expect(call(cmp, 'compare', 10, 2)).toBeGreaterThan(0)
    expect(() => property(cmp, 'format', budget())).toThrow('Intl.Collator.format')
    const event = budget()
    event.step(99999)
    expect(() => invoke(compare, ['a', 'b'], event)).toThrow(/limit exceeded/)
  })
})

describe('live date labels', () => {
  const stamp = '2024-02-29T13:03:04.005Z'
  const reference = new Date(stamp)

  it('constructs from milliseconds, dates, text and local-time components', () => {
    const parsed = makeDate(stamp)
    expect(dateValue(parsed)).toBe(reference.getTime())
    expect(dateValue(makeDate(parsed))).toBe(reference.getTime())
    expect(dateValue(makeDate(2024, 1, 29))).toBe(new Date(2024, 1, 29).getTime())
    expect(invoke(globals.Number, [parsed], budget())).toBe(reference.getTime())
    expect(call(globals.Date, 'parse', stamp)).toBe(reference.getTime())
    expect(call(globals.Date, 'UTC', 2024, 1, 29, 13, 3, 4, 5)).toBe(reference.getTime())
    expect(call(globals.Date, 'UTC', 25)).toBe(Date.UTC(25))
    expect(call(globals.Date, 'UTC')).toBeNaN()
    expect(call(globals.Date, 'now')).toBeTypeOf('number')
    expect(dateValue(makeDate())).toBeTypeOf('number')
    for (const k of ['getUTCFullYear', 'getUTCDate', 'getMonth', 'getDay', 'getMilliseconds',
      'getTimezoneOffset', 'getTime', 'toISOString', 'toUTCString', 'toJSON', 'valueOf'] as const) {
      expect(call(parsed, k)).toEqual(reference[k]())
    }
    expect(call(makeDate('bad'), 'toJSON')).toBeNull()
    expect(call(makeDate(NaN), 'toLocaleString')).toBe('Invalid Date')
  })

  it('uses native DateTimeFormat defaults and time zones, including the three Date locale methods', () => {
    const date = makeDate(reference.getTime())
    const opts = { timeZone: 'UTC', day: '2-digit', month: 'long' } as const
    const expected = new Intl.DateTimeFormat('fr-FR', opts)
    const ctor = property(globals.Intl, 'DateTimeFormat', budget())
    const fmt = construct(ctor, ['fr-FR', opts], budget())
    expect(call(fmt, 'format', date)).toBe(expected.format(reference))
    expect(call(fmt, 'formatToParts', date)).toEqual(expected.formatToParts(reference))
    expect(call(fmt, 'formatRange', makeDate(0), date)).toBe(expected.formatRange(0, reference))
    expect(call(fmt, 'formatRangeToParts', makeDate(0), date)).toEqual(expected.formatRangeToParts(0, reference))
    expect(call(ctor, 'supportedLocalesOf', 'fr-FR')).toEqual(Intl.DateTimeFormat.supportedLocalesOf('fr-FR'))
    const clock = { timeZone: 'Asia/Shanghai', hour: '2-digit', minute: '2-digit', second: '2-digit', hour12: false } as const
    for (const k of ['toLocaleDateString', 'toLocaleTimeString', 'toLocaleString'] as const) {
      for (const config of [{ timeZone: 'UTC' }, { timeZone: 'Asia/Shanghai', hour12: false }, clock, opts]) {
        expect(call(date, k, 'zh-CN', config)).toBe(reference[k]('zh-CN', config))
      }
    }
  })

  it('keeps localized relative labels and the units on numeric parts', () => {
    const opts = { numeric: 'auto' } as const
    const expected = new Intl.RelativeTimeFormat('zh-CN', opts)
    const ctor = property(globals.Intl, 'RelativeTimeFormat', budget())
    const fmt = construct(ctor, ['zh-CN', opts], budget())
    expect(call(ctor, 'supportedLocalesOf', ['zh-CN'])).toEqual(Intl.RelativeTimeFormat.supportedLocalesOf(['zh-CN']))
    expect(call(fmt, 'resolvedOptions')).toEqual(expected.resolvedOptions())
    expect(call(fmt, 'format', 1, 'day')).toBe(expected.format(1, 'day'))
    expect(call(fmt, 'formatToParts', -2.5, 'minutes')).toEqual(expected.formatToParts(-2.5, 'minutes'))
    expect(() => call(fmt, 'format', 3, 'invalid')).toThrow(UnsupportedOperation)
  })
})

describe('Intl isolation and budgets', () => {
  it('never exports host objects or invokes model getters, iterators or conversion hooks', () => {
    const spy = vi.fn()
    const vendor = Object.defineProperty({}, 'currency', { get: spy, enumerable: true })
    const languages = Object.defineProperty([], '0', { get: spy })
    const hostile = { valueOf: spy, toString: spy }
    const fmt = call(globals.Intl, 'NumberFormat')
    const collator = call(globals.Intl, 'Collator')
    for (const opaque of [makeDate(0), fmt, collator, globals.Date, globals.Math, globals.Intl]) {
      expect(owns(opaque)).toBe(true)
      expect(() => checkState(opaque)).toThrow()
      expect(() => read(opaque, 'value')).toThrow()
      expect(() => property(opaque, 'constructor', budget())).toThrow()
    }
    expect(owns(new Date())).toBe(false)
    expect(() => construct(globals.Number, [], budget())).toThrow()
    expect(() => call(globals.Math, 'random')).toThrow()
    expect(() => call(globals.Intl, 'NumberFormat', 'en', vendor)).toThrow()
    expect(() => stringMethod('a', 'localeCompare', ['b', 'en', vendor], budget())).toThrow()
    expect(() => call(collator, 'compare', 'a', hostile)).toThrow()
    expect(() => call(5, 'toLocaleString', languages)).toThrow()
    expect(() => call(fmt, 'format', hostile)).toThrow()
    expect(() => call(globals.Math, 'max', hostile)).toThrow()
    expect(() => makeDate(hostile)).toThrow()
    expect(spy).not.toHaveBeenCalled()
  })

  it('shares the bounded formatter cache between localeCompare and Collator', () => {
    const ctx = budget()
    for (let i = 0; i < 15; i++) method(1, 'toLocaleString', ['en', { minimumFractionDigits: i }], ctx)
    const args = ['zh-CN', { numeric: true }]
    method(globals.Intl, 'Collator', args, ctx)
    expect(stringMethod('项2', 'localeCompare', ['项10', ...args], ctx)).toBeLessThan(0)
    expect(() => stringMethod('项2', 'localeCompare', ['项10', 'zh-CN', { numeric: false }], ctx)).toThrow()
    expect(stringMethod('项2', 'localeCompare', ['项10', 'zh-CN', { numeric: false }], budget())).toBeGreaterThan(0)
  })

  it('distinguishes missing operations from access violations', () => {
    expect(() => call(globals.Number, 'missing')).toThrow('Number.missing')
    expect(() => call(10, 'missing')).toThrow(UnsupportedOperation)
    const date = makeDate(123)
    expect(() => call(date, 'setTime', 0)).toThrow('Unsupported interactive expression')
    expect(dateValue(date)).toBe(123)
    expect(() => call(10, '__proto__')).toThrow('Unsupported interactive expression')
    expect(() => call(10, 'constructor')).toThrow('Unsupported interactive expression')
  })

  it('reuses ICU instances per budget and bounds locale, option, input and output work', () => {
    const ctx = budget()
    for (let i = 0; i < 100; i++) {
      method(i, 'toLocaleString', ['de-DE', { minimumFractionDigits: i % 16 }], ctx)
    }
    expect(() => method(1, 'toLocaleString', ['en-US'], ctx)).toThrow()
    expect(call(1, 'toLocaleString', 'en-US')).toBe('1')
    expect(() => call(1, 'toLocaleString', Array(9).fill('en'))).toThrow()
    expect(() => call(1, 'toLocaleString', 'en', { unit: 'a'.repeat(129) })).toThrow()
    expect(() => call(1, 'toLocaleString', 'en', Object.fromEntries(Array.from({ length: 33 }, (_, i) => [i, i])))).toThrow()
    expect(() => makeDate('1'.repeat(513))).toThrow()
    const fmt = call(globals.Intl, 'NumberFormat', 'en-US')
    const event = budget()
    event.step(99990)
    expect(() => invoke(property(fmt, 'format', ctx), [42], event)).toThrow(/limit exceeded/)
    const tiny = budget()
    for (let i = 0; i < 8; i++) tiny.text('a'.repeat(65536))
    expect(() => method(fmt, 'formatToParts', [123], tiny)).toThrow(/limit exceeded/)
  })
})
