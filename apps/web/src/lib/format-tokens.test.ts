import { expect, it } from 'vitest'
import { exactTokens, formatTokens, tokenAxis } from './format-tokens'

it('uses Chinese ten-thousands or English thousands, rounds across boundaries and preserves exact counts', () => {
  expect(formatTokens(3092, 'zh')).toBe('3,092')
  expect(formatTokens(12580, 'zh-CN')).toBe('1.26 万')
  expect(formatTokens(688725553, 'zh')).toBe('6.89 亿')
  expect(formatTokens(1e12, 'zh')).toBe('1 万亿')
  expect(formatTokens(688725553, 'en')).toBe('688.73M')
  expect(formatTokens(3650000000, 'en')).toBe('3.65B')
  expect(formatTokens(999999, 'en')).toBe('1M')
  expect(formatTokens(1e12, 'en')).toBe('1T')
  expect(exactTokens(688725553, 'zh')).toBe('688,725,553')
})
it('uses one unit across axis labels', () => {
  const label = tokenAxis(2e8, 'zh')
  expect([0, 5e7, 2e8].map(label)).toEqual(['0', '0.5 亿', '2 亿'])
  expect(tokenAxis(2e6, 'en')(5e5)).toBe('0.5M')
})
