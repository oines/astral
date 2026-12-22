import { Parser } from 'acorn'
import jsx from 'acorn-jsx'
import type { Expression, JSXElement, JSXFragment, Program } from 'estree-jsx'

const parser = Parser.extend(jsx({ allowNamespaces: false }))
const options = { ecmaVersion: 2022 } as const
type Tag = JSXElement | JSXFragment
type Child = Tag['children'][number]
type Binding = { name: string; value: Expression; setter?: string }

export interface UIProgram {
  bindings: readonly Binding[]
  root: Tag
  urls: ReadonlySet<string>
}

// Only literal URLs in this block may become image requests. Selection from
// a list of such literals is fine; interpolation of user input is not.
function literalURLs(node: object, urls: Set<string>) {
  const queue: unknown[] = [node]
  while (queue.length) {
    const part = queue.pop()
    if (!part || typeof part !== 'object') continue
    if ('type' in part && part.type === 'Literal' && 'value' in part &&
      typeof part.value === 'string' && /^(?:https?|astral-file):\/\//i.test(part.value)) urls.add(part.value)
    for (const child of Object.values(part)) if (child && typeof child === 'object') queue.push(child)
  }
}

function declarations(header: string, urls: Set<string>): Binding[] {
  // The line before JSX ends the declaration section even without a
  // semicolon. In ordinary JS a leading '<' could instead mean comparison.
  const tree = parser.parse(header, options) as unknown as Program
  const bindings: Binding[] = []
  for (const statement of tree.body) {
    if (statement.type !== 'VariableDeclaration' || statement.kind !== 'const') throw new SyntaxError('Expected const')
    for (const { id, init } of statement.declarations) {
      if (!init || bindings.length >= 128) throw new SyntaxError('Invalid binding')
      if (id.type === 'Identifier') {
        bindings.push({ name: id.name, value: init })
      } else if (id.type === 'ArrayPattern' && id.elements.length === 2 &&
        init.type === 'CallExpression' && init.callee.type === 'Identifier' && init.callee.name === 'useState') {
        const [state, setter] = id.elements
        const [value] = init.arguments
        if (state?.type !== 'Identifier' || setter?.type !== 'Identifier' ||
          init.arguments.length !== 1 || !value || value.type === 'SpreadElement') throw new SyntaxError('Invalid useState')
        bindings.push({ name: state.name, setter: setter.name, value })
      } else throw new SyntaxError('Invalid declaration')
    }
  }
  literalURLs(tree, urls)
  return bindings
}

// Acorn tokenizes strings, JSX, comments and nested template substitutions.
// Stop at the end of ONE opening tag or expression, ignoring '>' in JS.
function unitEnd(text: string, tag: boolean) {
  let depth = 0
  for (const token of parser.tokenizer(text, options)) {
    switch (token.type.label) {
      case 'jsxTagEnd':
        if (tag && depth === 0) return token.end
        break
      case '${':
      case '{':
        depth++
        break
      case '}':
        if (--depth === 0 && !tag) return token.end
        break
    }
  }
  return 0
}

function element(text: string): Tag {
  const node = parser.parseExpressionAt(text, 0, options) as unknown as Expression
  if (node.type !== 'JSXElement' && node.type !== 'JSXFragment') throw new SyntaxError('Expected JSX')
  return node
}

function name(tag: Tag) {
  if (tag.type === 'JSXFragment') return ''
  if (tag.openingElement.name.type !== 'JSXIdentifier') throw new SyntaxError('Invalid tag')
  return tag.openingElement.name.name
}

// Keep completed siblings by identity. Only the open path gets a new
// snapshot. A cut inside a token leaves the last usable tree untouched.
export class Compiler {
  private readonly urls = new Set<string>()
  private bindings?: Binding[]
  private readonly stack: Tag[] = []
  private finished?: Tag
  private cursor = 0
  private units = 0
  private wrapped = false
  private headerOffset = 0
  private attempts = 0
  private snapshot?: UIProgram

  private start(source: string) {
    const root = /(?:^|[\n;])[ \t]*(\(\s*)?<(?=[A-Za-z>])/g
    // A multiline arrow can itself return JSX. An unfinished const before
    // such a tag rules it out as the root for all later appends.
    root.lastIndex = this.headerOffset
    let match
    while ((match = root.exec(source))) {
      if (++this.attempts > 16) throw new RangeError('Too many JSX header candidates')
      const offset = root.lastIndex - 1
      try {
        this.bindings = declarations(source.slice(0, offset - (match[1]?.length ?? 0)), this.urls)
      } catch (error) {
        if (!(error instanceof SyntaxError)) throw error
        this.headerOffset = root.lastIndex
        continue
      }
      this.cursor = offset
      this.wrapped = !!match[1]
      return true
    }
    return false
  }

  private add(child: Child) {
    const parent = this.stack.at(-1)
    if (parent) parent.children.push(child)
    else if (child.type === 'JSXElement' || child.type === 'JSXFragment') this.finished = child
    else throw new SyntaxError('Expected one JSX root')
  }

  private read(text: string) {
    if (text.startsWith('</')) {
      const end = text.indexOf('>')
      if (end < 0) return 0
      const tag = this.stack.at(-1)
      if (!tag || name(tag) !== text.slice(2, end).trim()) throw new SyntaxError('Mismatched JSX tag')
      this.stack.pop()
      this.add(tag)
      return end + 1
    }
    const tag = text.startsWith('<')
    const expression = text.startsWith('{')
    const end = tag || expression ? unitEnd(text, tag) : text.search(/[<{]/)
    if (end <= 0) return 0
    const raw = text.slice(0, end)
    if (tag) {
      const closed = raw.endsWith('/>')
      const node = element(closed ? raw : raw === '<>' ? '<></>' : raw.slice(0, -1) + '/>')
      literalURLs(node, this.urls)
      if (closed) this.add(node)
      else this.stack.push(node)
    } else if (raw.trim()) {
      const node = element('<>' + raw + '</>')
      if (expression) literalURLs(node, this.urls)
      for (const child of node.children) this.add(child)
    }
    return end
  }

  // Callers own one compiler per append-only source. Replacements start
  // with a fresh instance, as do retries and different transcript blocks.
  update(source: string, streaming: boolean): UIProgram | undefined {
    if (source.length > 96 * 1024) throw new RangeError('Live JSX source limit')
    if (!this.bindings && !this.start(source)) {
      if (!streaming) throw new SyntaxError('Missing JSX')
      return
    }
    const from = this.cursor
    while (this.cursor < source.length && !this.finished) {
      if (this.stack.length > 48 || this.units >= 4096) throw new RangeError('Live JSX tree limit')
      let length: number
      try {
        length = this.read(source.slice(this.cursor))
      } catch (error) {
        if (streaming && error instanceof SyntaxError) break
        throw error
      }
      if (length === 0) break
      this.cursor += length
      this.units++
    }
    if (!streaming) {
      const tail = source.slice(this.cursor).trim()
      if (!this.finished || !(this.wrapped ? /^\)\s*;?$/ : /^;?$/).test(tail)) throw new SyntaxError('Incomplete JSX')
    }
    if (from === this.cursor) return this.snapshot
    let root = this.finished
    for (let i = this.stack.length - 1; i >= 0; i--) {
      const tag = this.stack[i]!
      root = { ...tag, children: root ? [...tag.children, root] : tag.children.slice() }
    }
    if (root) this.snapshot = { bindings: this.bindings!, root, urls: this.urls }
    return this.snapshot
  }
}
