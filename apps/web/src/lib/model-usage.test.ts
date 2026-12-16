import { describe, expect, it } from 'vitest'
import { hasTokens, hitLabel, summarizeUsage, type UsageBucket, type UsageOverview } from './model-usage'

const day = '2026-12-10'
const next = '2026-12-11'
const bucket: UsageBucket = {
  day, session_id: 'main', profile_id: 'p', provider_id: 'api', model_id: 'm',
  requests: 1, reported_requests: 1, input_tokens: 100, output_tokens: 9,
  cached_input_tokens: 90, cache_known_input_tokens: 100,
}
const child = { ...bucket, day: next, session_id: 'child', input_tokens: 900, cached_input_tokens: 0, cache_known_input_tokens: 900 }
const overview: UsageOverview = {
  timezone: 'UTC', days: [day, next], next_day_at: '2026-12-12T00:00:00Z', partial: false,
  today_hours: Array.from({length: 24}, (_, i) => i === 9 ? child : {
    requests: 0, reported_requests: 0, input_tokens: 0, output_tokens: 0, cached_input_tokens: 0, cache_known_input_tokens: 0,
  }),
  sessions: [
    { id: 'main', root_id: 'main', agent_id: 'one', title: 'Chat' },
    { id: 'child', root_id: 'main', agent_id: 'one', title: 'Review' },
    { id: 'fork', root_id: 'fork', agent_id: 'two', title: 'Fork' },
  ],
  buckets: [
    bucket, child,
    { ...bucket, session_id: 'fork', model_id: 'new', cached_input_tokens: 0, cache_known_input_tokens: 0 },
  ],
}

describe('model usage', () => {
  it('reports the same consumption by Bot and by actual model without counting cached tokens twice', () => {
    const { total, bots, models, profiles, points } = summarizeUsage(overview, 30)
    expect(total).toMatchObject({ tokens: 1127, hit: 90, known: 1000, input: 1100, output: 27 })
    expect(hitLabel(total)).toBe('9.00%')
    expect(bots.map(r => [r.id, r.tokens, hitLabel(r)])).toEqual([['one', 1018, '9.00%'], ['two', 109, '—']])
    expect(models.map(r => [profiles.get(r.id)?.model_id, r.tokens])).toEqual([['m',1018],['new',109]])
    expect(points.map(hitLabel)).toEqual(['90.00%', '0.00%'])
    for (const group of [bots, models, points]) expect(group.reduce((n,row) => n+row.tokens,0)).toBe(total.tokens)
  })
  it('uses hourly bars today, with the same total and same Bot attribution as the last server day', () => {
    const { points, bots, total } = summarizeUsage(overview, 1)
    expect(points).toHaveLength(24)
    expect(points[9]).toMatchObject({ id: '09:00', tokens: 909 })
    expect(points.filter(p => p.requests)).toHaveLength(1)
    expect(total.tokens).toBe(909)
    expect(bots).toMatchObject([{id:'one',tokens:909}])
    expect(hitLabel(total)).toBe('0.00%')
  })
  it('combines auxiliary and chat usage without attributing system requests to a Bot', () => {
    const data: UsageOverview = {
      ...overview,
      buckets: [
        bucket,
        { ...bucket, purpose: 'generation' },
        { ...bucket, purpose: 'title', profile_id: 'helper', model_id: 'small' },
        { ...bucket, purpose: 'model_verification', session_id: '' },
        { ...child, purpose: 'group_probe' },
      ],
    }
    const { total, bots, models, profiles } = summarizeUsage(data, 7)
    expect(bots.map(row => [row.id, row.tokens])).toEqual([['one', 1236], ['', 109]])
    expect(models.map(row => [profiles.get(row.id)?.model_id, row.tokens])).toEqual([['m', 1236], ['small', 109]])
    expect(total.tokens).toBe(1345)
    expect(hitLabel(total)).toBe('27.69%')
    const today = summarizeUsage(data, 1)
    expect(today.bots.map(row => row.id)).toEqual(['one'])
    expect(today.total.tokens).toBe(909)
  })
  it('keeps the selected date window and excludes older Bots even if later days are empty', () => {
    const days = Array.from({length: 30}, (_,i) => '2026-12-' + String(i+1).padStart(2,'0'))
    const { points, bots, total } = summarizeUsage({ ...overview, days }, 7)
    expect(points.map(p=>p.id)).toEqual(days.slice(-7))
    expect(bots).toEqual([])
    expect(total.requests).toBe(0)
    expect(hitLabel(total)).toBe('—')
  })
  it('does not present missing reports as a confirmed zero', () => {
    const {total} = summarizeUsage({...overview, buckets:[{ ...bucket, reported_requests:0, input_tokens:0, output_tokens:0, cached_input_tokens:0, cache_known_input_tokens:0 }]}, 30)
    expect(hasTokens(total)).toBe(false)
    expect(hitLabel(total)).toBe('—')
  })
})
