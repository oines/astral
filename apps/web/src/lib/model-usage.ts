import type { GetModelUsageResponse } from '@astral/sdk'

export type UsageOverview = GetModelUsageResponse
export type UsageBucket = UsageOverview['buckets'][number]
type Counts = UsageOverview['today_hours'][number]
type Profile = Pick<UsageBucket, 'profile_id' | 'model_id' | 'provider_id'>

export function usageTotal(id: string) {
  return { id, requests: 0, reported: 0, tokens: 0, input: 0, output: 0, hit: 0, known: 0 }
}
export type UsageTotal = ReturnType<typeof usageTotal>

function add(row: UsageTotal, b: Counts) {
  row.requests += b.requests
  row.reported += b.reported_requests
  row.tokens += b.input_tokens + b.output_tokens
  row.input += b.input_tokens
  row.output += b.output_tokens
  row.hit += b.cached_input_tokens
  row.known += b.cache_known_input_tokens
}

export function hitLabel(row: UsageTotal) {
  return row.known ? (100 * row.hit / row.known).toFixed(2) + '%' : '—'
}

export function hasTokens(row: UsageTotal) {
  return !row.requests || row.reported > 0 || row.tokens > 0
}

function group(rows: Map<string, UsageTotal>, id: string) {
  let row = rows.get(id)
  if (!row) rows.set(id, row = usageTotal(id))
  return row
}

function sorted(rows: Map<string, UsageTotal>) {
  return Array.from(rows.values()).sort((a, b) => b.tokens - a.tokens || a.id.localeCompare(b.id))
}

// A model verification has no session. Keep its empty owner separate from
// the Bot that owns a chat and all its subagent calls.
export function summarizeUsage(data: UsageOverview, days: number) {
  const owners = new Map<string, string>()
  for (const session of data.sessions) owners.set(session.id, session.agent_id)
  const bots = new Map<string, UsageTotal>()
  const models = new Map<string, UsageTotal>()
  const profiles = new Map<string, Profile>()
  const recent = new Map<string, { profile: Profile; row: UsageTotal }>()
  const dates = new Map(data.days.slice(-days).map(day => [day, usageTotal(day)]))
  const total = usageTotal('')
  for (const bucket of data.buckets) {
    const day = dates.get(bucket.day)
    if (!day) continue
    add(total, bucket)
    add(day, bucket)
    add(group(bots, owners.get(bucket.session_id) ?? ''), bucket)
    let ref = recent.get(bucket.profile_id)
    if (!ref || ref.profile.model_id !== bucket.model_id || ref.profile.provider_id !== bucket.provider_id) {
      const { profile_id, model_id, provider_id } = bucket
      const key = JSON.stringify([profile_id, model_id, provider_id])
      ref = { profile: { profile_id, model_id, provider_id }, row: group(models, key) }
      recent.set(profile_id, ref)
      profiles.set(key, ref.profile)
    }
    add(ref.row, bucket)
  }
  const points = days === 1 ? data.today_hours.map((counts, hour) => {
    const row = usageTotal(String(hour).padStart(2, '0') + ':00')
    add(row, counts)
    return row
  }) : Array.from(dates.values())
  return { total, points, bots: sorted(bots), models: sorted(models), profiles }
}
