import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createSSRApp } from 'vue'
import { renderToString } from 'vue/server-renderer'
import type { GetProviderQuotaResponse as Quota } from '@astral/sdk'
import { createAstralI18n } from '../i18n'
import ProviderQuota from './ProviderQuota.vue'

vi.mock('../stores/app', () => ({ useAppStore: () => ({ displayTimezone: 'Asia/Singapore' }) }))
const now = '2026-01-01T00:00:00Z'
const plan: Quota = {
  status: 'ready', checked_at: now,
  windows: [
    { label: '5h', remaining_percent: 68, resets_at: '2026-01-01T02:00:00Z', reset_kind: 'recovery' },
    { label: '1w', remaining_percent: 21, resets_at: '2026-01-05T00:00:00Z' },
    { label: '1mo', remaining_percent: 53, resets_at: '2026-01-12T00:00:00Z', reset_kind: 'expiry' },
  ],
}
function render(data?: Quota, details = false, locale = 'zh') {
  return renderToString(createSSRApp(ProviderQuota, {
    providerName: 'Codex', state: { data, loading: false }, part: details ? 'details' : 'summary',
  }).use(createAstralI18n(locale)))
}
beforeEach(() => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date(now))
})
afterEach(() => { vi.useRealTimers() })

describe('provider quota disclosure', () => {
  it('leaves unsupported providers alone and shows only the most restrictive window in the preview', async () => {
    expect(await render()).not.toContain('button')
    const preview = await render(plan)
    expect(preview).toContain('剩余 21%')
    expect(preview).not.toContain('<button')
    expect(preview).toContain('data-level="low"')
    expect(preview).not.toContain('68%')
    expect(preview).not.toContain('重置')
  })

  it('gives each window its actual timing in the workspace timezone', async () => {
    const details = await render(plan, true)
    expect(details).toContain('2 小时后开始恢复')
    expect(details).toContain('周一 08:00 重置')
    expect(details).toContain('1/12 08:00 到期')
    expect(await render(plan, true, 'en')).toContain('Refill starts in 2h')
  })

  it('shows full unused credit, exhausted credit and fractional availability distinctly', async () => {
    const full = await render({ ...plan, windows: [{ label: 'period', remaining_percent: 100, remaining: 10000, total: 10000, unit: 'credits' }] }, true)
    expect(full).toContain('data-level="healthy"')
    expect(full).toContain('100%')
    expect(full).toContain('剩余 10,000 / 10,000 积分')
    const empty = await render({ ...plan, windows: [{ label: '5h', remaining_percent: 0 }] })
    expect(empty).toContain('剩余 0%')
    expect(empty).toContain('data-level="critical"')
    expect(await render({ ...plan, windows: [{ label: '5h', remaining_percent: 0.2 }] })).toContain('剩余 &lt;1%')
  })

  it('keeps monetary amounts numeric, including small positive balances', async () => {
    const money: Quota = { status: 'ready', checked_at: now, balances: [
      { label: 'available', amount: 126.8, currency: 'CNY' }, { label: 'cash', amount: 100, currency: 'CNY' }, { label: 'bonus', amount: 26.8, currency: 'CNY' },
    ] }
    const preview = await render(money)
    expect(preview).toContain('¥126.80')
    expect(preview).not.toContain('quota-bar')
    expect(preview).not.toContain('¥100.00')
    const details = await render(money, true)
    for (const text of ['可用余额', '充值余额', '赠送余额', '¥100.00', '¥26.80']) expect(details).toContain(text)
    expect(await render({ ...money, balances: [{ label: 'available', amount: 0.005, currency: 'USD' }] })).toContain('&lt;$0.01')
  })

  it('distinguishes budgets with the same period and supports prepaid or monthly credits', async () => {
    const details = await render({ ...plan, windows: [
      { label: 'account:1y', remaining_percent: 83 },
      { label: 'key:1y', remaining_percent: 55 },
      { label: 'key:1y', remaining_percent: 70, total: 1000, remaining: 700, unit: 'tokens' },
    ], balances: [{ label: 'prepaid', amount: 15, currency: 'USD' }, { label: 'monthly', amount: 200, currency: 'credits' }] }, true)
    for (const text of ['账号 · 年', '密钥 · 年', '剩余 700 / 1,000 Token', '预付余额', '本月剩余', '200 积分']) expect(details).toContain(text)
  })

  it('separates member limits and booster balances from recurring windows', async () => {
    const member: Quota = { ...plan, windows: [
      { label: '5h', remaining_percent: 87 },
      { label: 'individual', remaining_percent: 8 },
    ] }
    expect(await render(member)).toContain('剩余 8%')
    expect(await render(member, true)).toContain('个人额度')
    expect(await render(member, true, 'en')).toContain('Member limit')
    const booster: Quota = { ...plan, balances: [{ label: 'booster', currency: 'CNY', amount: 25 }] }
    expect(await render(booster)).toContain('剩余 21%')
    expect(await render(booster, true)).toContain('加油包余额')
    expect(await render(booster, true, 'en')).toContain('Booster balance')
  })

  it('only shows retry timing in expanded details alongside the last confirmed values', async () => {
    const state = { data: plan, loading: false, error: 'unavailable', retryAt: Date.now() + 75_000 }
    const body = async (details: boolean) => renderToString(createSSRApp(ProviderQuota, {
      providerName: 'Codex', state, part: details ? 'details' : 'summary',
    }).use(createAstralI18n()))
    expect(await body(false)).not.toContain('重试')
    const details = await body(true)
    expect(details).toContain('21%')
    expect(details).toContain('上次更新于 1/1 08:00，将在 08:01:15 重试')
  })
})
