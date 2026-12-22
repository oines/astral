import { checkState, collection, maxString, native, read, record, reject, scalar, type Context, type Value } from '../runtime/values'

// Parsed nodes must carry the same expansion costs as array and object
// literals when reused in a larger value.
function register(value: Value) {
  if (Array.isArray(value) || record(value)) {
    for (const child of Object.values(value)) register(child)
    collection(value)
  }
}

function parse([text, reviver]: Value[], ctx: Context) {
  if (reviver != null) reject()
  const value: Value = JSON.parse(ctx.text(String(scalar(text))))
  checkState(value, ctx)
  register(value)
  return value
}

// Only stringify scalars with the host JSON API. A host object can have a
// hidden toJSON getter, and indentation can exceed the string budget even
// for a bounded input tree.
function stringify([value, replacer, space]: Value[], ctx: Context) {
  if (replacer != null) reject()
  if (value === undefined) return undefined
  checkState(value, ctx)
  const gap = typeof space === 'number' ? ' '.repeat(Math.max(0, Math.min(10, space)))
    : typeof space === 'string' ? space.slice(0, 10) : ''
  let result = ''
  function append(text: string) {
    if (result.length + text.length > maxString) reject()
    result += text
  }
  function write(item: Value, indent: string) {
    const array = Array.isArray(item)
    if (!array && !record(item)) return append(JSON.stringify(scalar(item) ?? null))
    append(array ? '[' : '{')
    const next = indent + gap
    let first = true
    function entry(name: string) {
      const child = read(item, name)
      if (!array && child === undefined) return
      if (!first) append(',')
      first = false
      if (gap) append('\n' + next)
      if (!array) append(JSON.stringify(name) + (gap ? ': ' : ':'))
      write(child, next)
    }
    if (array) {
      for (let i = 0; i < item.length; i++) entry(String(i))
    } else {
      for (const name of Object.keys(item)) entry(name)
    }
    if (gap && !first) append('\n' + indent)
    append(array ? ']' : '}')
  }
  write(value, '')
  return ctx.text(result)
}

export const json = { parse: native(parse), stringify: native(stringify) }
