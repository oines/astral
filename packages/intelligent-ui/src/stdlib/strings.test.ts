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
  ['"项2".localeCompare("项10", "zh-CN", {numeric: true}) < 0', true],
  ['"résumé".localeCompare("RESUME", ["fr", "en"], {sensitivity: "base"})', 0],
  ['"a-b".localeCompare("ab", undefined, {ignorePunctuation: true})', 0],
  ['["第10步","第2步","第1步"].sort(new Intl.Collator("zh-CN", {numeric: true}).compare)', ['第1步','第2步','第10步']],
  ['Intl.Collator("en", {numeric: true}).compare("v10", "v2") > 0', true],
  ['new Intl.RelativeTimeFormat("zh-CN", {numeric: "auto"}).format(-1, "day")', new Intl.RelativeTimeFormat('zh-CN', {numeric: 'auto'}).format(-1, 'day')],
] as const)('supports %s', (source, expected) => { expect(run(source)).toEqual(expected) })

it('rejects invalid collation options instead of silently falling back', () => {
  expect(() => run('"a".localeCompare("b", "en", {sensitivity: "unknown"})')).toThrow('Intl.Collator')
})

it.each(['"a".repeat(4000).match(/a+b/)', '"x".repeat(3000).replaceAll("", "y".repeat(3000))',
  '/(a+)+$/.test("aaa")', 'new RegExp("(?=x)")', '/(a)\\1/.test("aa")', 'new RegExp("a|b")',
])('rejects unsafe or unbounded matching %#', source => { expect(() => run(source)).toThrow() })
