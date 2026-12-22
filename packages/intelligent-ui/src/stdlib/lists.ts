import {
  collection, invoke, isCallable, isCollection, maxItems, maxString, number, read, reject, scalar, unsupported,
  type Context, type Value,
} from '../runtime/values'

// Runtime arrays have no overridden methods or accessors.
// For external data, never call its iterator, species constructor, getters or methods.
export function listItems(list: Value[], ctx: Context): Value[] {
  ctx.items(list.length)
  if (isCollection(list)) return list
  const copy = new Array<Value>(list.length)
  for (let i = 0; i < list.length; i++) if (Object.hasOwn(list, i)) copy[i] = read(list, String(i))
  return copy
}

function optionalNumber(value: Value, ctx: Context) {
  return value === undefined ? undefined : number(value, ctx)
}

function append(out: Value[], value: Value, depth: number, ctx: Context) {
  if (depth > 0 && Array.isArray(value)) {
    ctx.enter()
    try {
      listItems(value, ctx).forEach(child => append(out, child, depth - 1, ctx))
    } finally {
      ctx.leave()
    }
  } else {
    if (out.length >= maxItems) reject()
    out.push(value)
  }
}

function join(list: Value[], sep: string, ctx: Context): string {
  let size = sep.length * (list.length - 1)
  if (size > maxString) reject()
  const pieces = list.map(value => {
    if (value == null) return ''
    const text = Array.isArray(value) ? joinNested(value, ctx) : String(scalar(value))
    if ((size += text.length) > maxString) reject()
    return text
  })
  return ctx.text(pieces.join(sep))
}

function joinNested(value: Value[], ctx: Context) {
  ctx.enter()
  try {
    return join(listItems(value, ctx), ',', ctx)
  } finally {
    ctx.leave()
  }
}

function sorted(copy: Value[], compare: Value, ctx: Context) {
  if (compare !== undefined && !isCallable(compare)) reject()
  return collection(copy.sort((a, b) => {
    if (compare !== undefined) return number(invoke(compare, [a, b], ctx), ctx)
    ctx.step()
    const left = ctx.text(String(scalar(a))), right = ctx.text(String(scalar(b)))
    return left < right ? -1 : left > right ? 1 : 0
  }))
}

export function listMethod(source: Value[], name: string, args: Value[], ctx: Context): Value {
  const [arg, second, third] = args
  if (name === 'at') {
    const index = Math.trunc(number(arg, ctx)) || 0
    const i = index < 0 ? source.length + index : index
    return i < 0 || i >= source.length ? undefined : read(source, String(i))
  }
  const list = listItems(source, ctx)
  function callback() {
    if (!isCallable(arg)) reject()
    return (item: Value, i: number) => invoke(arg, [item, i, source], ctx)
  }
  switch (name) {
    case 'slice': return collection(list.slice(number(arg, ctx), optionalNumber(second, ctx)))
    case 'keys': return collection(Array.from(list.keys()))
    case 'values': return collection(Array.from(list))
    case 'entries': return collection(Array.from(list, (item, i) => collection([i, item])))
    // These methods always work on a copy. A render must never mutate state
    // or a value captured by an earlier callback.
    case 'fill': return collection(list.slice().fill(arg, optionalNumber(second, ctx), optionalNumber(third, ctx)))
    case 'copyWithin': return collection(list.slice().copyWithin(number(arg, ctx), number(second, ctx), optionalNumber(third, ctx)))
    case 'sort': return sorted(list.slice(), arg, ctx)
    case 'toSorted': return sorted(Array.from(list), arg, ctx)
    case 'reverse': return collection(list.slice().reverse())
    case 'toReversed': return collection(list.toReversed())
    case 'with': return collection(list.with(number(arg, ctx), second))
    case 'toSpliced': {
      if (!args.length) return collection(Array.from(list))
      const count = args.length === 1 ? list.length : number(second, ctx)
      const out = list.toSpliced(number(arg, ctx), count, ...args.slice(2))
      ctx.items(out.length)
      return collection(out)
    }
    case 'concat': {
      const out = list.slice()
      for (const value of args) {
        // Concatenation preserves holes, whereas flat skips them.
        const items = Array.isArray(value) ? listItems(value, ctx) : [value]
        const start = out.length
        if (start + items.length > maxItems) reject()
        out.length += items.length
        items.forEach((item, i) => { out[start + i] = item })
      }
      return collection(out)
    }
    case 'flat': case 'flatMap': {
      const map = name === 'flatMap' ? callback() : undefined
      const depth = map || arg === undefined ? 1 : Math.trunc(number(arg, ctx))
      const out: Value[] = []
      list.forEach((item, i) => append(out, map ? map(item, i) : item, depth, ctx))
      return collection(out)
    }
    case 'includes': return list.includes(arg, optionalNumber(second, ctx))
    case 'indexOf': return list.indexOf(arg, optionalNumber(second, ctx))
    case 'lastIndexOf': return args.length < 2 ? list.lastIndexOf(arg) : list.lastIndexOf(arg, number(second, ctx))
    case 'join': return join(list, arg === undefined ? ',' : String(scalar(arg)), ctx)
    case 'toString': return join(list, ',', ctx)
    case 'push': case 'pop': case 'shift': case 'unshift': case 'splice': return reject()
    case 'map': return collection(list.map(callback()))
    case 'filter': return collection(list.filter(callback()))
    case 'forEach': return list.forEach(callback())
    case 'some': return list.some(callback())
    case 'every': return list.every(callback())
    case 'find': return list.find(callback())
    case 'findLast': return list.findLast(callback())
    case 'findIndex': return list.findIndex(callback())
    case 'findLastIndex': return list.findLastIndex(callback())
    case 'reduce': case 'reduceRight': {
      if (!isCallable(arg) || (!list.length && args.length < 2)) reject()
      const combine = (acc: Value, item: Value, i: number) => invoke(arg, [acc, item, i, source], ctx)
      return args.length < 2 ? list[name](combine) : list[name](combine, second)
    }
    default: return unsupported('Array.' + name)
  }
}
