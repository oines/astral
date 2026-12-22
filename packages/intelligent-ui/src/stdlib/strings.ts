import { collection, invoke, isCallable, maxItems, maxString, native, number, reject, scalar, unsupported, type Context, type Value } from '../runtime/values'
import { format, formatter } from './format'

// One quantified atom at most. No lookaround, quantified groups, alternation,
// backreferences or dynamic flags that change parsing. Bound search work even
// for patterns that must backtrack over every possible start position.
export class Pattern {
  private readonly costly: boolean
  constructor(readonly source: string, readonly flags: string) {
    if (source.length > 128 || !/^[gimsu]{0,5}$/.test(flags)) reject()
    let group = 0, variable = -1, inClass = false
    for (let i = 0; i < source.length; i++) {
      const c = source[i]
      if (c === '\\') {
        if (/[0-9kpuPcx]/.test(source[++i] ?? '')) reject()
      } else if (inClass) {
        if (c === ']') inClass = false
      } else if (c === '[') inClass = true
      else if (c === '(') {
        if (++group > 8 || source[i + 1] === '?') reject()
      } else if (c === '|' || c === '{' || c === '}') reject()
      else if (c === '*' || c === '+' || c === '?') {
        if (variable !== -1 || source[i - 1] === ')') reject()
        variable = i
      }
    }
    this.costly = variable >= 0 && variable < source.length - 1
  }

  match(input: string, ctx: Context) {
    ctx.step((input.length + 1) * (this.source.length + (this.costly ? input.length : 1)))
    return new RegExp(this.source, this.flags)
  }
}

function asString(value: Value, ctx: Context) {
  return ctx.text(String(scalar(value)))
}

export const regexp = native(([source, flags], ctx) =>
  new Pattern(source === undefined ? '' : asString(source, ctx), flags === undefined ? '' : asString(flags, ctx)))
export const string = native((args, ctx) => args.length ? asString(args[0], ctx) : '')
export const statics = {
  fromCharCode: native((args, ctx) => ctx.text(String.fromCharCode(...args.map(v => number(v, ctx))))),
  fromCodePoint: native((args, ctx) => ctx.text(String.fromCodePoint(...args.map(v => number(v, ctx))))),
}

function replace(s: string, pattern: string | RegExp, replacement: Value, all: boolean, ctx: Context) {
  const template = isCallable(replacement) ? undefined : asString(replacement, ctx)
  let size = 0
  // Charge before concatenation, including capture substitutions and callbacks.
  function substitute(...args: (string | number | undefined)[]) {
    ctx.step(4)
    const offset = Number(args.at(-2))
    let value: string
    if (template === undefined) value = asString(invoke(replacement, args, ctx), ctx)
    else {
      ctx.text(template)
      value = template.replace(/\$(\$|&|`|'|\d\d?)/g, (match, id: string) => {
        if (id === '$') return '$'
        if (id === '&') return ctx.text(String(args[0]))
        if (id === '`') return ctx.text(s.slice(0, offset))
        if (id === "'") return ctx.text(s.slice(offset + String(args[0]).length))
        const n = Number(id)
        if (n > 0 && n < args.length - 2) return ctx.text(String(args[n] ?? ''))
        const i = Number(id[0])
        if (id.length === 2 && i > 0 && i < args.length - 2) return ctx.text(String(args[i] ?? '') + id[1])
        return match
      })
    }
    if ((size += value.length) > maxString) reject()
    return value
  }
  return ctx.text(all ? s.replaceAll(pattern, substitute) : s.replace(pattern, substitute))
}

export function stringMethod(s: string, name: string, args: Value[], ctx: Context): Value {
  if (name === 'localeCompare') return format(formatter('Collator', [args[1], args[2]], ctx), 'compare', [s, args[0]], ctx)
  ctx.text(s)
  const [arg, end] = args
  const pos = (v: Value) => v === undefined ? undefined : number(v, ctx)
  const search = () => arg instanceof Pattern ? arg.match(s, ctx) : asString(arg, ctx)
  switch (name) {
    case 'toString': case 'valueOf': return s
    case 'trim': case 'trimStart': case 'trimEnd': case 'toLowerCase': case 'toUpperCase': return ctx.text(s[name]())
    case 'at': case 'charAt': case 'charCodeAt': case 'codePointAt': return s[name](number(arg, ctx))
    case 'slice': case 'substring': case 'substr': return s[name](number(arg, ctx), pos(end))
    case 'startsWith': case 'endsWith': case 'includes': case 'indexOf': case 'lastIndexOf':
      return s[name](asString(arg, ctx), pos(end))
    case 'concat': return ctx.text(s.concat(...args.map(v => asString(v, ctx))))
    case 'normalize': return ctx.text(s.normalize(arg === undefined ? undefined : asString(arg, ctx)))
    case 'repeat': {
      const n = Math.trunc(number(arg, ctx)) || 0
      if (n < 0 || n > maxString || n * s.length > maxString) reject()
      return ctx.text(s.repeat(n))
    }
    case 'padStart': case 'padEnd': {
      const n = Math.trunc(number(arg, ctx)) || 0
      if (n > maxString) reject()
      return ctx.text(s[name](n, end === undefined ? undefined : asString(end, ctx)))
    }
    case 'replace': case 'replaceAll': return replace(s, search(), end, name === 'replaceAll', ctx)
    case 'split': {
      const limit = end === undefined ? maxItems + 1 : Math.min(number(end, ctx) >>> 0, maxItems + 1)
      if (!limit) return collection([])
      const pieces = arg === undefined ? [s] : s.split(search(), limit)
      ctx.items(pieces.length)
      return collection(pieces)
    }
    case 'search': case 'match': case 'matchAll': {
      const re = (arg instanceof Pattern ? arg : new Pattern(arg === undefined ? '' : asString(arg, ctx), '')).match(s, ctx)
      if (name === 'search') return s.search(re)
      if (name === 'matchAll') {
        const matches = []
        for (const m of s.matchAll(re)) {
          ctx.items(matches.length + 1)
          matches.push(collection([...m]))
        }
        return collection(matches)
      }
      const result = s.match(re)
      if (!result) return null
      ctx.items(result.length)
      return collection([...result])
    }
    default: return unsupported('String.' + name)
  }
}
