import { calendarParts, createDateTimeFormatter } from './timezone'

export function messageCalendarDay(date: Date, timeZone: string) {
  const { year, month, day } = calendarParts(date, timeZone)
  return { year, day: Date.UTC(year, month - 1, day) / 86_400_000 }
}

const messageFormatters = new Map<string, ReturnType<typeof makeFormatter>>()

export function createMessageTimeFormatter(locale: string, timeZone: string) {
  const key = JSON.stringify([locale, timeZone])
  const cached = messageFormatters.get(key)
  if (cached) return cached
  const formatter = makeFormatter(locale, timeZone)
  if (messageFormatters.size >= 16) messageFormatters.delete(messageFormatters.keys().next().value!)
  messageFormatters.set(key, formatter)
  return formatter
}

function makeFormatter(locale: string, timeZone: string) {
  const time = createDateTimeFormatter(locale, timeZone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' })
  const date = createDateTimeFormatter(locale, timeZone, { month: 'short', day: 'numeric' }, false)
  const datedYear = createDateTimeFormatter(locale, timeZone, { year: 'numeric', month: 'short', day: 'numeric' }, false)
  const full = createDateTimeFormatter(locale, timeZone, { year: 'numeric', month: 'long', day: 'numeric', hour: '2-digit', minute: '2-digit', second: '2-digit', hourCycle: 'h23', timeZoneName: 'short' })
  const yesterdayLabel = new Intl.RelativeTimeFormat(locale, { numeric: 'auto' }).format(-1, 'day')
  return (value: string | undefined, now: Date | ReturnType<typeof messageCalendarDay>) => {
    if (!value) return undefined
    const timestamp = new Date(value)
    if (!Number.isFinite(timestamp.getTime()) || timestamp.getUTCFullYear() <= 1) return undefined
    // Calendar dates, rather than elapsed hours, also work across DST changes.
    const timestampDay = messageCalendarDay(timestamp, timeZone)
    const currentDay = now instanceof Date ? messageCalendarDay(now, timeZone) : now
    const difference = currentDay.day - timestampDay.day
    const prefix = difference === 0 ? '' : difference === 1 ? yesterdayLabel
      : timestampDay.year === currentDay.year ? date.format(timestamp) : datedYear.format(timestamp)
    return { label: [prefix, time.format(timestamp)].filter(Boolean).join(' '), full: full.format(timestamp), dateTime: timestamp.toISOString() }
  }
}
