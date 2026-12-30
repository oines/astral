<script lang="ts">
import { computed, defineComponent, h, provide, type VNodeChild } from 'vue'
import { getMarkdown, parseMarkdownToStructure, type MarkdownIt, type CustomComponentNode, type ParsedNode } from 'markstream-vue'
import { configureMarkdown, markdownSource } from '../../lib/markdown'
import MarkdownLink from '../MarkdownLink.vue'

// Use the chat parser and link handling, but only mount passive elements in
// a hover card. No raw HTML, image fetches, editors, diagrams or live JSX.
let parser: MarkdownIt | undefined
function render(part: ParsedNode, i: number): VNodeChild {
  // The parser's union includes an open extension type. Unknown tags fall
  // through to escaped text instead of becoming DOM elements.
  const n = part as Exclude<ParsedNode, CustomComponentNode | Record<string, unknown>>
  switch (n.type) {
    case 'paragraph': return h('p', n.children.map(render))
    case 'heading': return h('h4', n.children.map(render))
    case 'strong': return h('strong', n.children.map(render))
    case 'emphasis': return h('em', n.children.map(render))
    case 'strikethrough': return h('del', n.children.map(render))
    case 'blockquote': return h('blockquote', n.children.map(render))
    case 'thematic_break': return h('hr')
    case 'hardbreak': return h('br')
    case 'list': return h(n.ordered ? 'ol' : 'ul', { start: n.start }, n.items.map(render))
    case 'list_item': return h('li', n.children.map(render))
    case 'table': return h('table', [h('thead', [render(n.header, 0)]), h('tbody', n.rows.map(render))])
    case 'table_row': return h('tr', n.cells.map(render))
    case 'table_cell': return h(n.header ? 'th' : 'td', { style: { textAlign: n.align } }, n.children.map(render))
    case 'inline_code': return h('code', n.code)
    case 'code_block': return h('pre', [h('code', n.code)])
    case 'image': return n.alt
    case 'link': {
      const label = n.text || n.href
      if (!/^(https?:\/\/|mailto:|astral-file:)/i.test(n.href)) return label
      const children = [{ type: 'text', content: label, raw: label }]
      return h(MarkdownLink, { indexKey: i, node: { type: 'link', text: label, href: n.href, title: n.title, raw: n.raw, children } })
    }
    case 'text': return n.content
    default: return n.raw
  }
}

export default defineComponent({
  props: { content: { type: String, required: true }, sessionID: { type: String, required: true } },
  setup(props) {
    provide(markdownSource, computed(() => ({ sessionID: props.sessionID, assistantReply: false })))
    return () => {
      parser ??= configureMarkdown(getMarkdown('astral-work-note'))
      const nodes = parseMarkdownToStructure(props.content, parser, { final: true })
      return h('div', { class: 'work-markdown' }, nodes.map(render))
    }
  },
})
</script>

<style>
.work-markdown { font-size: 13px; line-height: var(--tip-line); overflow-wrap: anywhere; }
.work-markdown :where(p, h4, ul, ol, li, blockquote, hr, pre, table) { margin: 0; padding: 0; }
.work-markdown > * + *, .work-markdown blockquote > * + * { margin-top: 8px; }
.work-markdown p { white-space: pre-line; }
.work-markdown h4 { font-size: 14px; font-weight: 600; }
.work-markdown strong { font-weight: 600; }
.work-markdown ul, .work-markdown ol { padding-inline-start: 1.45em; list-style: disc outside; }
.work-markdown ol { list-style-type: decimal; }
.work-markdown li + li, .work-markdown li > * + * { margin-top: 3px; }
.work-markdown li::marker { color: var(--muted); }
.work-markdown blockquote { border-left: 2px solid var(--field-line); padding-left: 10px; color: var(--muted); }
.work-markdown hr { border: 0; border-top: 1px solid var(--panel-line); }
.work-markdown code { background: var(--hover); border-radius: 4px; padding: 1px 4px; font-size: 12px; }
.work-markdown pre code { padding: 0; background: none; }
.work-markdown pre { padding: 8px; border-radius: var(--radius-control); background: var(--hover); }
.work-markdown a[href], .work-markdown a[href] * { color: var(--accent) !important; text-decoration: underline !important; text-underline-offset: 2px; }
.work-markdown table, .work-markdown pre { display: block; max-width: 100%; overflow-x: auto; overscroll-behavior-x: contain; }
.work-markdown table { width: max-content; border-collapse: collapse; font-size: 12px; }
.work-markdown :is(td, th) { padding: 4px 8px; min-width: 6em; max-width: 22em; border: 1px solid var(--panel-line); overflow-wrap: break-word; }
.work-markdown th { background: var(--hover); font-weight: 600; white-space: nowrap; }
</style>
