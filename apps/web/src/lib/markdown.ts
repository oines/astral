import type { ComputedRef, InjectionKey } from 'vue'
import type { MarkdownIt } from 'markstream-vue'

export const markdownSource: InjectionKey<ComputedRef<{ sessionID: string; assistantReply: boolean }>> = Symbol('markdown-source')

function closingDelimiter(source: string, delimiter: string, start: number) {
  for (let index = source.indexOf(delimiter, start); index >= 0; index = source.indexOf(delimiter, index + delimiter.length)) {
    let backslashes = 0
    for (let previous = index - 1; source[previous] === '\\'; previous--) backslashes++
    if (backslashes % 2 === 0) return index
  }
  return -1
}

function numericFormula(value: string) {
  if (/\\[a-z]+/i.test(value)) return true
  const text = value.trim()
  if (!text || /[+\-*/=^_,]$/.test(text) || !/^[\d\s.,+\-*/=^_(){}[\]|<>!:a-z%]+$/i.test(text)) return false
  return (text.match(/[a-z]+/gi) || []).every(word => word.length === 1 || ['sin', 'cos', 'tan', 'log', 'ln', 'exp', 'pi', 'lim', 'max', 'min', 'sqrt'].includes(word))
}

// Protect unambiguous dollar amounts before the renderer’s eager math rule can
// pair a price with the next price. Work on inline source only; stored messages
// and copy/export text remain unchanged.
export function mightContainCurrency(source: string) {
  return /\$[+-]?[0-9]/.test(source)
}

export function protectCurrency(source: string) {
  if (!mightContainCurrency(source)) return source
  const parts: string[] = []
  const url = /https?:\/\/[^\s<>]+/y
  const amount = /\$[+-]?[0-9]/y
  let start = 0
  for (let index = 0; index < source.length;) {
    if (source.startsWith('http', index)) {
      url.lastIndex = index
      if (url.test(source)) { index = url.lastIndex; continue }
    }
    if (source[index] === '`') {
      let afterMarker = index + 1
      while (source[afterMarker] === '`') afterMarker++
      const marker = source.slice(index, afterMarker)
      let end = source.indexOf(marker, index + marker.length)
      while (end >= 0 && (source[end - 1] === '`' || source[end + marker.length] === '`')) end = source.indexOf(marker, end + marker.length)
      index = end < 0 ? source.length : end + marker.length
      continue
    }
    if (source[index] === '\\') {
      const marker = source[index + 1] === '(' ? '\\)' : source[index + 1] === '[' ? '\\]' : ''
      const end = marker ? closingDelimiter(source, marker, index + 2) : -1
      index = end >= 0 ? end + 2 : Math.min(source.length, index + 2)
      continue
    }
    if (source.startsWith('](', index)) {
      let next = index + 2
      let depth = 1
      for (; next < source.length && depth; next++) {
        if (source[next] === '\\') next++
        else if (source[next] === '(') depth++
        else if (source[next] === ')') depth--
      }
      index = next
      continue
    }
    if (source[index] !== '$') { index++; continue }
    const marker = source[index + 1] === '$' ? '$$' : '$'
    const end = closingDelimiter(source, marker, index + marker.length)
    amount.lastIndex = index
    if (marker === '$' && amount.test(source) && !(end >= 0 && !/\d/.test(source[end + 1] || '') && numericFormula(source.slice(index + 1, end)))) {
      parts.push(source.slice(start, index), '\\$')
      start = ++index
      continue
    }
    index = end < 0 ? source.length : end + marker.length
  }
  if (!parts.length) return source
  parts.push(source.slice(start))
  return parts.join('')
}

const configured = new WeakSet<MarkdownIt>()

export function configureMarkdown(md: MarkdownIt) {
  if (configured.has(md)) return md
  configured.add(md)
  md.core.ruler.before('inline', 'astral_currency', (state: { tokens: Array<{ type: string; content: string }> }) => {
    for (const token of state.tokens) if (token.type === 'inline') token.content = protectCurrency(token.content)
  })
  return md
}
