import { Parser } from 'acorn'
import type { Expression } from 'estree-jsx'
import { describe, expect, it, vi } from 'vitest'
import { evaluate } from '../runtime'
import { checkState, collection, createContext, invoke, maxItems, maxString, native, type Value } from '../runtime/values'
import { construct, globals, iterate, method, owns, property } from './collections'

const context = () => createContext(() => { throw new Error('Unexpected JSX') })
const call = (obj: Value, name: string, ...args: Value[]) => method(obj, name, args, context())

it('evaluates an ordinary model-authored collection pipeline end to end', () => {
  const node = Parser.parseExpressionAt(`(() => {
    const counts = new Map(Object.entries(JSON.parse('{"apples":4,"pears":2}')))
    const names = [...new Set(["pears", "apples", "pears"])]
    const ranked = names.toSorted((a,b) => counts.get(b) - counts.get(a))
    const top = Array.from(counts).filter(([k]) => k === ranked[0])
    return [ranked, names, JSON.stringify(Object.fromEntries(top))]
  })()`, 0, { ecmaVersion: 2022 }) as unknown as Expression
  expect(evaluate(node, new Map(), context())).toEqual([['apples', 'pears'], ['pears', 'apples'], '{"apples":4}'])
})

describe('array operations', () => {
  it('reads array-like records, Unicode iterables and indexed callbacks', () => {
    const arrayLike = { length: 3, 0: 'A', 2: 'B' }
    expect(call(globals.Array, 'from', arrayLike, native(([item, i]) => [item, i])))
      .toEqual([['A', 0], [undefined, 1], ['B', 2]])
    expect(call(globals.Array, 'from', 'a🌍b')).toEqual(['a', '🌍', 'b'])
    expect(construct(globals.Array, [2], context())).toEqual([undefined, undefined])
    expect(call(globals.Array, 'of', 2)).toEqual([2])
    expect(invoke(property(globals.Array, 'isArray', context()), [[]], context())).toBe(true)
  })

  it('flattens only the requested levels and passes callback arguments in order', () => {
    const nested = collection([collection([1, collection([2])]), 3])
    expect(call(nested, 'flat')).toEqual([1, [2], 3])
    expect(call(nested, 'flat', Infinity)).toEqual([1, 2, 3])
    expect(call(nested, 'flat', -1)).toEqual(nested)
    expect(call(['a', 'b'], 'flatMap', native(([v, i]) => [i, [v]]))).toEqual([0, ['a'], 1, ['b']])
    expect(call([1, 2, 3], 'reduceRight', native(([a, b]) => String(a) + String(b)))).toBe('321')
    expect(call([null, 2, [3, 4], undefined], 'join', '-')).toBe('-2-3,4-')
    expect(call([2, 0, 2], 'lastIndexOf', 2)).toBe(2)
    expect(call([2, 0, 2], 'lastIndexOf', 2, undefined)).toBe(0)
    expect(call([2, 0, 2], 'findLastIndex', native(([v]) => v === 2))).toBe(2)
    expect(call([1, 2, 3], 'at', -2)).toBe(2)
  })

  it('returns modified copies for chainable methods, even on trusted state arrays', () => {
    const list = Object.freeze(collection([2, 10, 1]))
    expect(call(list, 'sort')).toEqual([1, 10, 2])
    expect(call(list, 'toSorted', native(([x, y]) => Number(x) - Number(y)))).toEqual([1, 2, 10])
    expect(call(list, 'reverse')).toEqual([1, 10, 2])
    expect(call(list, 'with', -1, 9)).toEqual([2, 10, 9])
    expect(call(list, 'toSpliced', 1, 1, 7, 8)).toEqual([2, 7, 8, 1])
    expect(call(list, 'copyWithin', 0, 1, 2)).toEqual([10, 10, 1])
    expect(call(list, 'concat', [4, 5], 6)).toEqual([2, 10, 1, 4, 5, 6])
    expect(list).toEqual([2, 10, 1])
  })
})

describe('opaque Map and Set handles', () => {
  it('deduplicates, preserves insertion order and supports grouped data', () => {
    const set = construct(globals.Set, ['a🌍a'], context())
    expect(owns(set)).toBe(true)
    expect(property(set, 'size', context())).toBe(2)
    expect(iterate(set, context())).toEqual(['a', '🌍'])
    expect(call(set, 'has', '🌍')).toBe(true)
    const map = construct(globals.Map, [[['a', 1], ['b', 2], ['a', 4]]], context())
    expect(call(map, 'get', 'a')).toBe(4)
    expect(call(map, 'values')).toEqual([4, 2])
    expect(call(globals.Array, 'from', map)).toEqual([['a', 4], ['b', 2]])
    expect(call(globals.Object, 'fromEntries', map)).toEqual({ a: 4, b: 2 })
    const seen: Value[] = []
    call(map, 'forEach', native(args => seen.push(args)))
    expect(seen).toEqual([[4, 'a', map], [2, 'b', map]])
    const even = native(([n]) => Number(n) % 2 === 0)
    const groups = call(globals.Map, 'groupBy', [1, 2, 3], even)
    expect(call(groups, 'get', false)).toEqual([1, 3])
    expect(call(globals.Object, 'groupBy', [1, 2, 3], even)).toEqual({ true: [2], false: [1, 3] })
  })

  it('never exposes handles as serializable objects or allows mutating methods', () => {
    const map = construct(globals.Map, [], context())
    const set = construct(globals.Set, [], context())
    for (const handle of [map, set]) {
      expect(() => checkState(handle)).toThrow()
      expect(() => property(handle, 'data', context())).toThrow()
      expect(() => call(globals.Object, 'entries', handle)).toThrow()
      expect(() => call(globals.JSON, 'stringify', handle)).toThrow()
    }
    expect(() => call(map, 'set', 'x', 1)).toThrow()
    expect(() => call(set, 'add', 1)).toThrow()
    expect(() => call(set, 'clear')).toThrow()
    expect(() => construct(globals.Map, [[1]], context())).toThrow()
  })
})

describe('collection and JSON bounds', () => {
  it('round-trips nested JSON, handling empty arrays, undefined and escaping', () => {
    const value = { title: 'one\n"two"', list: [undefined, 42, [], {}, { x: null }], omit: undefined }
    for (const space of [undefined, 2, '\t']) {
      const json = JSON.stringify(value, null, space)
      expect(call(globals.JSON, 'stringify', value, null, space)).toBe(json)
      expect(call(globals.JSON, 'parse', json)).toEqual(JSON.parse(json))
    }
    expect(call(globals.JSON, 'stringify', undefined)).toBeUndefined()
  })

  it('does not invoke getters, host iterators, comparators or coercion hooks', () => {
    const host = vi.fn()
    const obj = Object.defineProperty({ a: 42 }, 'toJSON', { get: host })
    const list = Object.defineProperty([3, 1], Symbol.iterator, { value: host })
    expect(call(globals.JSON, 'stringify', obj)).toBe('{"a":42}')
    expect(call(list, 'sort')).toEqual([1, 3])
    expect(() => call(list, 'sort', host)).toThrow()
    expect(() => call([{ toString: host }, 1], 'sort')).toThrow()
    Object.defineProperty(list, '0', { get: host })
    expect(() => call(list, 'reverse')).toThrow()
    expect(() => call(globals.JSON, 'stringify', list)).toThrow()
    expect(host).not.toHaveBeenCalled()
  })

  it('checks forbidden keys at every depth and before creating objects', () => {
    for (const name of ['__proto__', 'constructor', 'prototype']) {
      expect(() => call(globals.Object, 'fromEntries', [[name, 1]])).toThrow()
      expect(() => call(globals.Object, 'groupBy', [1], native(() => name))).toThrow()
      expect(() => call(globals.JSON, 'parse', JSON.stringify([{ [name]: {} }]))).toThrow()
      expect(() => property(globals.Array, name, context())).toThrow()
    }
    expect(() => call([], 'futureMethod')).toThrow('Unsupported operation')
  })

  it('charges callbacks and expanded output against the current budget', () => {
    const full = collection(Array.from({ length: maxItems }, () => 0))
    expect(() => call(globals.Array, 'from', { length: 1e12 })).toThrow()
    expect(() => call([full, full], 'flat')).toThrow()
    expect(() => call(full, 'flatMap', native(() => [1, 2]))).toThrow()
    expect(() => call(globals.JSON, 'stringify', ['"'.repeat(maxString)])).toThrow()
    expect(() => call(globals.JSON, 'parse', '['.repeat(40) + ']'.repeat(40))).toThrow()
    const nested = call(globals.JSON, 'parse', JSON.stringify([full]))
    expect(() => collection([nested, nested, nested, nested])).toThrow()
    const ctx = context()
    ctx.step(99998)
    expect(() => method([1, 2], 'map', [native(() => 1)], ctx)).toThrow('limit')
  })
})
