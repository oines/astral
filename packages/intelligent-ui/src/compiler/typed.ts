import { parse, parseExpression } from '@babel/parser'
import type { Program, JSXElement, JSXFragment } from 'estree-jsx'
import { Compiler } from './index'

// Optional, loaded only on a typed block. Erase type-only syntax, never
// transpile or evaluate code. The ordinary compiler still owns the JSX tree.
function erase(value: unknown, depth = 0): unknown {
  if (!value || typeof value !== 'object') return value
  if (depth > 96) throw new RangeError('TypeScript nesting')
  if (Array.isArray(value)) return value.map(child => erase(child, depth + 1))
  if ('type' in value && typeof value.type === 'string' && value.type.startsWith('TS')) {
    if (['TSAsExpression', 'TSNonNullExpression', 'TSSatisfiesExpression', 'TSInstantiationExpression'].includes(value.type) && 'expression' in value) {
      return erase(value.expression, depth + 1)
    }
    if (value.type === 'TSInterfaceDeclaration' || value.type === 'TSTypeAliasDeclaration') return { type: 'EmptyStatement' }
    throw new SyntaxError('Unsupported TypeScript declaration')
  }
  const clean: Record<string, unknown> = {}
  for (const [key, child] of Object.entries(value)) {
    if (['loc', 'start', 'end', 'typeAnnotation', 'typeArguments', 'typeParameters', 'returnType', 'extra', 'comments'].includes(key)) continue
    clean[key] = erase(child, depth + 1)
  }
  return clean
}

export function typedCompiler() {
  return new Compiler(source => {
    const tree = parse(source, { sourceType: 'module', plugins: ['estree', 'typescript', 'jsx'], attachComment: false })
    return erase(tree.program) as Program
  }, expression => {
    const tree = parseExpression(expression, { plugins: ['estree', 'typescript', 'jsx'], attachComment: false })
    if (tree.type !== 'JSXFragment' && tree.type !== 'JSXElement') throw new SyntaxError('Expected JSX')
    return erase(tree) as JSXElement | JSXFragment
  })
}
