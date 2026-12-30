import { describe, expect, it } from 'vitest'
import { messageCalendarDay } from './message-time'
import { trashGroups, trashRows, trashSelection } from './work-trash'
import type { WorkNode } from './work-graph'

const zone = 'Asia/Shanghai'
const now = '2026-12-30T16:01:00Z'
const today = messageCalendarDay(new Date(now), zone).day
function node(id: number, batch?: number, date = now): WorkNode {
  return { id: 'w_' + id, title: 'Work ' + id, revision: id, version: 1, session_id: 'example', delete_batch: batch, deleted_at: date, created_at: date, observed_at: date, updated_at: date }
}
const sample = [
  node(5), { ...node(4, 3), refs: ['w_3'] }, node(3, 3), node(2), node(1),
]

describe('trash groups', () => {
  it('keeps separate actions and legacy deletions apart even if their times coincide', () => {
    const groups = trashGroups(sample)
    expect(groups.map(g => g.nodes.map(n => n.id))).toEqual([['w_5'], ['w_3', 'w_4'], ['w_2'], ['w_1']])
    expect(groups[1]?.title).toBe('Work 3')
    expect(groups[1]?.label).toBeUndefined()
    expect(trashGroups(sample.filter(n => n.id !== 'w_3'))[1]?.key).toBe('w_4')
  })
  it('accepts a later topic as a group heading and recognizes multiple roots and a cleared graph', () => {
    const groups = trashGroups([
      { ...node(8, 7), action: 'clear' }, { ...node(7, 7), action: 'clear' },
      node(6, 5), node(5, 5),
      { ...node(4, 3), includes: ['w_3'] }, node(3, 3),
    ])
    expect(groups.map(g => g.label)).toEqual(['trashCleared', 'trashMultiple', undefined])
    expect(groups[2]?.title).toBe('Work 4')
  })
  it('groups by the configured calendar with no duplicate heading for an expanded group', () => {
    const groups = trashGroups([...sample, node(7, 7, '2026-12-30T15:59:00Z'), node(10, 10, '2026-12-29T15:59:00Z')])
    const rows = trashRows(groups, new Set(['batch:3']), '', today, zone)
    expect(rows.map(r => r.heading).filter(Boolean)).toEqual(['trashToday', 'trashYesterday', 'trashEarlier'])
    expect(rows.filter(r => r.member).map(r => r.title)).toEqual(['Work 3', 'Work 4'])
    expect(trashRows(groups, new Set(), 'Work 7', today, zone)[0]?.heading).toBe('trashYesterday')
    expect(trashRows(groups, new Set(), 'Work 10', today, zone)[0]?.heading).toBe('trashEarlier')
  })
  it('selects only exact matches in search, even when they belong to an expanded batch', () => {
    const rows = trashRows(trashGroups(sample), new Set(['batch:3']), ' woRK 4 ', today, zone)
    expect(rows).toHaveLength(1)
    expect([...trashSelection(new Set(), rows, 0)]).toEqual(['w_4'])
  })
  it('deduplicates ranges across expanded groups, can deselect a single member and toggle the group', () => {
    const rows = trashRows(trashGroups(sample), new Set(['batch:3']), '', today, zone)
    const range = trashSelection(new Set(), rows, 4, 'w_5')
    expect([...range]).toEqual(['w_5', 'w_3', 'w_4', 'w_2'])
    const exceptOne = trashSelection(range, rows, 3)
    expect([...exceptOne]).toEqual(['w_5', 'w_3', 'w_2'])
    expect([...trashSelection(range, rows, 1)]).toEqual(['w_5', 'w_2'])
  })
})
