import { expect, it } from 'vitest'
import { Parser } from 'acorn'
import type { Expression } from 'estree-jsx'
import { createContext, evaluate } from '../runtime'

function run(source: string) {
  const expr = Parser.parseExpressionAt(source, 0, { ecmaVersion: 2022 }) as unknown as Expression
  return evaluate(expr, new Map(), createContext(() => { throw new Error() }))
}

it.each([
  ['"中文  abc".replace(/\\s+/g, "-")', '中文-abc'],
  ['"A-2-8".replace(/(\\d+)/g, (_,n)=>String(Number(n)*2))', 'A-4-16'],
  ['"id-123".replace(/(\\d+)/,"($1)")', 'id-(123)'],
  ['"café".normalize("NFD").length', 5],
  ['"21/6/2".split(/[/]/)', ['21','6','2']],
  ['/^a+$/i.test("aAa")', true],
  ['new RegExp("^cat","i").test("Cats")', true],
  ['"abcabc".replaceAll("ab","d")', 'dcdc'],
  ['"a1b2".match(/\\d/g)', ['1','2']],
  ['String.fromCodePoint(128578)', '🙂'],
] as const)('supports %s', (source, expected) => { expect(run(source)).toEqual(expected) })

it.each(['"a".repeat(4000).match(/a+b/)', '"x".repeat(3000).replaceAll("", "y".repeat(3000))',
  '/(a+)+$/.test("aaa")', 'new RegExp("(?=x)")', '/(a)\\1/.test("aa")', 'new RegExp("a|b")',
])('rejects unsafe or unbounded matching %#', source => { expect(() => run(source)).toThrow() })
