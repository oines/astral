import { describe, expect, it } from 'vitest'
import { mergeWorkMap, selectDownstream, workAge, type WorkNode, type WorkPage } from './work-graph'
import { workReferences, removeWorkRef, workEntry, entryWorkIDs, ownsWorkDraft } from './work-refs'
import type { Entry } from './types'
import { sameInputContent } from './input-attempt'

const timestamp = (n: number) => new Date(n * 1000).toISOString()
function node(id: string, revision: number, refs: string[] = []): WorkNode {
  return { id, title: id, session_id: 'chat', version: 1, revision, created_at: timestamp(0), observed_at: timestamp(revision), updated_at: timestamp(revision), refs }
}
const page: WorkPage = {
  revision: 2,
  nodes: [node('w_2', 2, ['w_1', 'r_1']), node('w_1', 1)],
  sources: [
    { id: 'r_1', kind: 'report', created_at: timestamp(1), observed_at: timestamp(1), session_id: 'chat' },
    { id: 'r_2', kind: 'report', created_at: timestamp(1), observed_at: timestamp(1), session_id: 'chat' },
    { id: 'u_1', kind: 'user', created_at: timestamp(1), observed_at: timestamp(1), session_id: 'chat', refs: ['w_2'] },
  ],
}

describe('downstream selection', () => {
  const graph = (...nodes: WorkNode[]) => new Map(nodes.map(n => [n.id, n]))

  it('selects a whole fork and both joins from its origin, regardless of page order', () => {
    const branches = Array.from({ length: 6 }, (_, i) => node('w_' + (46 + i), i + 2, ['w_45', 'u_1']))
    const refs = branches.map(n => n.id)
    const nodes = graph(
      node('w_54', 10, ['w_52', 'w_53', ...refs]), node('w_53', 9, ['w_45', 'w_52']),
      node('w_52', 8, refs), ...branches, node('w_45', 1),
    )
    expect(selectDownstream(nodes, 'w_45')).toEqual(['w_45', ...refs, 'w_52', 'w_53', 'w_54'])
    expect(selectDownstream(nodes, 'w_46')).toEqual(['w_46'])
    expect(selectDownstream(nodes, 'w_54')).toEqual(['w_54'])
  })

  it('stops at shared work, even when another input is outside the current page', () => {
    const nodes = graph(
      { ...node('w_1', 1), includes: ['w_2'] }, node('w_2', 2),
      node('w_3', 3, ['w_1', 'r_3', 'e_4']), node('w_4', 4, ['w_3', 'w_other']),
      node('w_5', 5, ['w_4']), node('w_6', 6, ['w_1', 'w_2']),
    )
    expect(selectDownstream(nodes, 'w_1')).toEqual(['w_1', 'w_3'])
    expect(selectDownstream(nodes, 'w_4')).toEqual(['w_4', 'w_5'])
    expect(selectDownstream(nodes, 'w_other')).toEqual([])
  })
})

describe('relative time in work previews', () => {
  const now = new Date('2026-12-30T16:03:00Z')
  const age = (date: string, zone = 'Asia/Shanghai') => workAge(date, 'zh', zone, now)
  it('keeps recent work relative across midnight and respects the workspace day', () => {
    expect(age('2026-12-30T16:02:48Z')).toBe('刚刚')
    expect(age('2026-12-30T15:57:00Z')).toBe('6 分钟前')
    expect(age('2026-12-30T14:00:00Z')).toBe('昨天')
    expect(age('2026-12-30T14:00:00Z', 'UTC')).toBe('2 小时前')
    expect(workAge('2026-12-30T15:03:00Z', 'en', 'UTC', now)).toBe('1 hour ago')
  })
  it('does not invent ages for missing or unassigned instants', () => {
    expect(age('')).toBe('')
    expect(age('0001-01-01T00:00:00Z')).toBe('')
    expect(age('2027-01-01T00:00:00Z')).toBe('')
  })
})

describe('work graph windows and evidence', () => {
  it('resolves exactly one tool within a parallel batch', () => {
    const entries = {
      one: { id: 'one', tool: { invocation: { execution_id: 'first' } } } as Entry,
      two: { id: 'two', tool: { invocation: { execution_id: 'second' } } } as Entry,
    }
    const target = { session_id: 'chat', entry_id: 'one', execution_id: 'second' }
    expect(workEntry(entries, target)).toBe(entries.two)
    expect(workEntry(entries, { ...target, execution_id: 'missing' })).toBeUndefined()
  })
  it('preserves the current window on a heartbeat, including a reused child changing status', () => {
    const delta = { nodes: [], sources: [], revision: 2 }
    expect(mergeWorkMap(page, delta, false)).toBe(page)
    const result = mergeWorkMap(page, { ...delta, statuses: { w_1: 'running' } }, false)
    expect(result?.nodes[1]?.status).toBe('running')
    expect(result?.nodes[0]).toBe(page.nodes[0])
    expect(result?.sources).toBe(page.sources)
  })
  it('moves deleted, restored and permanently deleted work across the two maps', () => {
    const deleted = { ...node('w_1', 3), deleted_at: timestamp(3) }
    const empty = { ...page, nodes: [] }
    const delta = { nodes: [deleted, node('w_3', 4)], sources: [], revision: 4 }
    expect(mergeWorkMap(page, delta, false).nodes).toEqual([delta.nodes[1], page.nodes[0]])
    const trash = mergeWorkMap(empty, delta, true)
    expect(trash.nodes).toEqual([deleted])
    expect(mergeWorkMap(trash, { ...delta, revision: 5, nodes: [node('w_1', 5)] }, true).nodes).toEqual([])
    expect(mergeWorkMap(trash, { ...delta, revision: 5, nodes: [{ ...deleted, action: 'purge' }] }, true).nodes).toEqual([])
  })
})

describe('work references and delivery identities', () => {
  it('scopes same-numbered references to the originating draft', () => {
    const scope = { bot: 'a', session: 'one' }
    expect(ownsWorkDraft(scope, { agent_id: 'a', id: 'one' })).toBe(true)
    expect(ownsWorkDraft(scope, { agent_id: 'b', id: 'one' })).toBe(false)
    expect(ownsWorkDraft(scope, { agent_id: 'a', id: 'two' })).toBe(false)
    expect(ownsWorkDraft({ bot: 'a', session: '' }, { agent_id: 'b', id: '' })).toBe(false)
  })
  it('appends explicit references across selections and removes each title once', () => {
    const first = node('w_1', 1), second = node('w_2', 2)
    const draft = { quoted: workReferences({ quoted: [first] }, [first, second]) }
    expect(draft.quoted.map(item => item.id)).toEqual(['w_1', 'w_2'])
    removeWorkRef(draft, 'w_1')
    expect(draft.quoted.map(item => item.id)).toEqual(['w_2'])
  })
  it('assigns a new identity when the set or order changes, preserving legacy requests', () => {
    const a = { text: 'compare', mode: 'steer', work_refs: ['w_1', 'w_2'] }
    expect(sameInputContent(a, { ...a, work_refs: ['w_1'] })).toBe(false)
    expect(sameInputContent(a, { ...a, work_refs: ['w_2', 'w_1'] })).toBe(false)
    expect(sameInputContent({ text: 'legacy' }, { text: 'legacy', work_refs: [] })).toBe(true)
  })
  it('uses host keys only for transcript navigation', () => {
    const input = { message: { metadata: { work_refs: ['w_1', 'w_1', 'other'] } } } as Entry
    expect(entryWorkIDs(input)).toEqual(['w_1'])
    const tool = (name: string) => ({ tool: { invocation: { call: { name } }, result: { details: { work_id: 'w_2' } } } } as Entry)
    expect(entryWorkIDs(tool('spawn_agent'))).toEqual(['w_2'])
    expect(entryWorkIDs(tool('other'))).toEqual([])
  })
})
