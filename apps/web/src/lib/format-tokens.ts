// Keep the formatters out of the streaming path. Astral has two UI locales.
function formats(locale: string) {
  return {
    compact: new Intl.NumberFormat(locale, { notation: 'compact', maximumFractionDigits: 2, useGrouping: true }),
    exact: new Intl.NumberFormat(locale, { maximumFractionDigits: 0 }),
    decimal: new Intl.NumberFormat(locale, { maximumFractionDigits: 2 }),
  }
}
const zh = formats('zh-CN')
const en = formats('en-US')
const forLocale = (locale: string) => locale.startsWith('zh') ? zh : en

export function formatTokens(value: number, locale: string): string {
  const fmt = forLocale(locale)
  const compact = fmt.compact.format(value)
  return fmt === zh ? compact.replace(/(万亿|亿|万)$/, ' $1') : compact
}

export function exactTokens(value: number, locale: string): string {
  return forLocale(locale).exact.format(value)
}

// Pick a single unit for the entire vertical scale, including its smallest ticks.
export function tokenAxis(max: number, locale: string) {
  const fmt = forLocale(locale)
  const step = fmt === zh ? 1e4 : 1e3
  const suffix = fmt === zh ? ['', ' 万', ' 亿', ' 万亿'] : ['', 'K', 'M', 'B', 'T']
  let unit = 0
  while (unit < suffix.length - 1 && max >= step ** (unit + 1)) unit++
  const factor = step ** unit
  return (value: number) => value ? fmt.decimal.format(value / factor) + suffix[unit]! : '0'
}
