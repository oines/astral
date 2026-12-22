import type { LiveEvent, LiveNode } from '../ir'

export type Props = LiveNode['props']
export type Reserve = (count: number, characters?: number) => void

// Only a known, local presentation failure may replace a single visual.
// Capability violations and shared resource limits must escape the unit.
export class DisplayError extends Error {}

// Never coerce an evaluated object or function into a DOM property.
export function text(value: unknown): string {
  if (typeof value === 'string') return value
  if (typeof value === 'boolean' || (typeof value === 'number' && Number.isFinite(value))) return String(value)
  return ''
}

export function finite(value: unknown): number | undefined {
  const n = typeof value === 'string' && value.trim() ? Number(value) : value
  return typeof n === 'number' && Number.isFinite(n) ? n : undefined
}

export function clamp(value: unknown, min: number, max: number, fallback: number) {
  return Math.min(max, Math.max(min, finite(value) ?? fallback))
}

export function handler(value: unknown): LiveEvent | undefined {
  return typeof value === 'function' ? value as LiveEvent : undefined
}

export function record(value: unknown): Props {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Props : {}
}

const token = /^(?:ink|accent|accent-soft|muted|subtle|surface|canvas|bg|raised|line|panel-line|success|success-soft|danger|danger-soft)$/
const simpleColor = /^(?:[a-z]{1,24}|#[\da-f]{3,8}|(?:rgba?|hsla?)\([\d.,%+\- /]{1,72}\))$/i

export function color(value: unknown): string | undefined {
  if (typeof value !== 'string' || value.length > 100) return
  if (token.test(value)) return 'var(--' + value + ')'
  if (simpleColor.test(value) || (value.startsWith('var(--') && value.endsWith(')') && token.test(value.slice(6, -1)))) return value
}
