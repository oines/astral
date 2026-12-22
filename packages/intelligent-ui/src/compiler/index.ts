import { Parser } from 'acorn'
import jsx from 'acorn-jsx'
import type { Expression, JSXElement, JSXFragment, Program, Statement } from 'estree-jsx'

const parser = Parser.extend(jsx({ allowNamespaces: false }))
const options = { ecmaVersion: 2022 } as const
type Tag = JSXElement | JSXFragment
type Child = Tag['children'][number]
type Parse = (source: string) => Program
const parse: Parse = source => parser.parse(source, { ...options, sourceType: 'module' }) as unknown as Program

export interface UIProgram {
  setup: readonly Statement[]
  root: Tag
  urls: ReadonlySet<string>
  pending?: ReadonlySet<Tag>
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

function declarations(body: Program['body']): Statement[] {
  const result: Statement[] = []
  for (const node of body) {
    if (node.type === 'ImportDeclaration') {
      // The React spelling is an alias for our own bindings, never a loader.
      if (node.source.value !== 'react' || node.specifiers.some(part =>
        part.type === 'ImportSpecifier' ? part.imported.type !== 'Identifier' || part.imported.name !== part.local.name
          : part.local.name !== 'React')) throw new SyntaxError('Unsupported import')
      continue
    }
    if (node.type === 'ExportDefaultDeclaration' || node.type === 'ExportAllDeclaration' ||
      node.type === 'ExportNamedDeclaration' || (node.type === 'ExpressionStatement' &&
        (node.expression.type === 'JSXElement' || node.expression.type === 'JSXFragment'))) throw new SyntaxError('Expected one JSX root')
    result.push(node)
  }
  if (result.length > 128) throw new RangeError('Too many statements')
  return result
}

// A model may return an entire function instead of the usual incremental
// root. Parse completed wrappers once, and run them through the same VM.
function complete(source: string, parseSource: Parse): UIProgram {
  const tree = parseSource(source)
  const urls = new Set<string>()
  literalURLs(tree, urls)
  const body = tree.body.filter(node => node.type !== 'EmptyStatement')
  const last = body.at(-1)
  if (last?.type === 'ExpressionStatement' && (last.expression.type === 'JSXElement' || last.expression.type === 'JSXFragment')) {
    return { setup: declarations(body.slice(0, -1)), root: last.expression, urls }
  }
  const exported = body.find(node => node.type === 'ExportDefaultDeclaration' || node.type === 'ExportNamedDeclaration')
  const index = exported ? body.indexOf(exported) : body.length - 1
  const node = exported?.declaration ?? last
  let id
  if (node?.type === 'FunctionDeclaration') {
    id = node.id ?? { type: 'Identifier' as const, name: 'DefaultComponent' }
    body.splice(index, 1, { ...node, id })
  } else if (node?.type === 'VariableDeclaration') {
    if (exported) body[index] = node
    const d = node.declarations.at(-1)
    if (d?.id.type === 'Identifier' && (d.init?.type === 'ArrowFunctionExpression' || d.init?.type === 'FunctionExpression')) id = d.id
  } else if (exported?.type === 'ExportDefaultDeclaration') {
    body.splice(index, 1)
    if (node?.type === 'JSXElement' || node?.type === 'JSXFragment') return { setup: declarations(body), root: node, urls }
    if (node?.type === 'Identifier') id = node
    else if (node?.type === 'ArrowFunctionExpression') {
      id = { type: 'Identifier' as const, name: 'DefaultComponent' }
      body.splice(index, 0, { type: 'VariableDeclaration', kind: 'const', declarations: [{ type: 'VariableDeclarator', id, init: node }] })
    }
  }
  if (!id || !/^[A-Z][$\w]*$/.test(id.name)) throw new SyntaxError('Missing JSX root')
  return { setup: declarations(body), root: element('<' + id.name + ' />'), urls }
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

export function tagName(tag: Tag) {
  if (tag.type === 'JSXFragment') return ''
  const id = tag.openingElement.name
  if (id.type === 'JSXIdentifier') return id.name
  if (id.type === 'JSXMemberExpression' && id.object.type === 'JSXIdentifier' && id.object.name === 'React' &&
    id.property.name === 'Fragment') return 'React.Fragment'
  throw new SyntaxError('Invalid tag')
}

// Keep completed siblings by identity. Only the open path gets a new
// snapshot. A cut inside a token leaves the last usable tree untouched.
export class Compiler {
  private readonly urls = new Set<string>()
  private setup?: Statement[]
  private readonly stack: Tag[] = []
  private finished?: Tag
  private cursor = 0
  private units = 0
  private wrapped = false
  private headerOffset = 0
  private attempts = 0
  private snapshot?: UIProgram

  constructor(private readonly parseSource: Parse = parse, private readonly parseElement = element) {}

  private start(source: string) {
    const root = /(?:^|[\n;])[ \t]*(\(\s*)?<(?=[A-Za-z>])/g
    // A multiline arrow can itself return JSX. An unfinished const before
    // such a tag rules it out as the root for all later appends.
    root.lastIndex = this.headerOffset
    let match
    while ((match = root.exec(source))) {
      if (++this.attempts > 16) return false
      const offset = root.lastIndex - 1
      try {
        const tree = this.parseSource(source.slice(0, offset - (match[1]?.length ?? 0)))
        this.setup = declarations(tree.body)
        literalURLs(tree, this.urls)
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
      if (!tag || tagName(tag) !== text.slice(2, end).trim()) throw new SyntaxError('Mismatched JSX tag')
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
      const node = this.parseElement(closed ? raw : raw === '<>' ? '<></>' : raw.slice(0, -1) + '/>')
      literalURLs(node, this.urls)
      if (closed) this.add(node)
      else this.stack.push(node)
    } else if (raw.trim() || !raw.includes('\n')) {
      const node = this.parseElement('<>' + raw + '</>')
      if (expression) literalURLs(node, this.urls)
      for (const child of node.children) this.add(child)
    }
    return end
  }

  // Callers own one compiler per append-only source. Replacements start
  // with a fresh instance, as do retries and different transcript blocks.
  update(source: string, streaming: boolean): UIProgram | undefined {
    if (source.length > 96 * 1024) throw new RangeError('Live JSX source limit')
    if (!this.setup && !this.start(source)) {
      if (!streaming) return complete(source, this.parseSource)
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
      if (!this.finished) throw new SyntaxError('Incomplete JSX')
      if (tail || this.wrapped) {
        const tokens = parser.tokenizer(tail, options)
        if (this.wrapped && tokens.getToken().type.label !== ')') throw new SyntaxError('Incomplete JSX')
        let token = tokens.getToken()
        while (token.type.label === ';') token = tokens.getToken()
        if (token.type.label !== 'eof') throw new SyntaxError('Unexpected trailing code')
      }
    }
    if (from === this.cursor) return this.snapshot
    let root = this.finished
    const pending = this.stack.length ? new Set<Tag>() : undefined
    for (let i = this.stack.length - 1; i >= 0; i--) {
      const tag = this.stack[i]!
      root = { ...tag, children: root ? [...tag.children, root] : tag.children.slice() }
      pending?.add(root)
    }
    if (root) this.snapshot = { pending, setup: this.setup!, root, urls: this.urls }
    return this.snapshot
  }
}
