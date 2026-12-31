import { displayToolName } from './tool-presentation'
import type { toolActivityEn } from '../i18n/activity'
import { object } from './api'
import type { Entry, SessionEvent } from './types'

export type ToolHint = NonNullable<SessionEvent['tool_preview']>
type ToolAction = keyof typeof toolActivityEn
type Translate = (key: string, values?: Record<string, string | number>) => string
type Call = ToolHint & { args?: Record<string, unknown> }
type Targets = {
  computer: (id: string) => string | undefined
  agent: (id: string) => string | undefined
}

function text(value: unknown) { return typeof value === 'string' ? value : '' }

// Read the invocation only. Results and diffs can be large and belong to details.
export function runningCall(entry: Entry): Call {
  const call = entry.tool!.invocation.call
  const args = object(call.arguments)
  const path = text(args.path)
  return { name: call.name, args, filename: path.slice(Math.max(path.lastIndexOf('/'), path.lastIndexOf('\\')) + 1) }
}

export function toolActivity(calls: Call[], preparing: boolean, t: Translate, targets: Targets) {
  const first = calls[0]!
  const name = displayToolName(first.name)
  const count = calls.length
  const same = calls.every(call => call.name === name)
  // Keep a stable transition key while names and counts fill in.
  function action(key: ToolAction, target = '') {
    return { key, label: t(`toolActivity.${key}`, { count }), target }
  }
  if (calls.every(call => call.name === 'edit' || call.name === 'write') || (same && name === 'read')) {
    const kind = !same ? 'modify'
      : name === 'read' ? preparing ? 'prepareRead' : 'read'
        : name === 'edit' ? preparing ? 'prepareEdit' : 'edit'
          : preparing ? 'prepareWrite' : 'write'
    if (count === 1) return action(kind, first.filename || t('toolActivity.file'))
    // A repeated basename can be one file read in chunks or two distinct paths.
    const filenames = new Set<string>()
    for (const call of calls) {
      if (!call.filename) continue
      if (filenames.has(call.filename)) return { ...action('fileOperations'), key: kind }
      filenames.add(call.filename)
    }
    if (!same || name === 'read' || !first.filename) return action(kind, t('toolActivity.files', { count }))
    const second = calls[1]?.filename
    if (count === 2 && second) return action(kind, t('toolActivity.pair', { first: first.filename, second }))
    return action(kind, t('toolActivity.more', { first: first.filename, count, others: count - 1 }))
  }
  if (count > 1) {
    if (same && name === 'exec_command') return action(preparing ? 'prepareCommands' : 'commands')
    if (same && name === 'web_search') return action(preparing ? 'prepareSearches' : 'searches')
    if (same && name === 'spawn_agent') return action(preparing ? 'prepareSpawns' : 'spawns')
    return action(preparing ? 'prepareBatch' : 'batch')
  }
  const args = first.args
  switch (name) {
    case 'exec_command':
      if (preparing) return action('command')
      return { key: 'waitingCommand', label: t('waitingCommand'), target: '' }
    case 'write_stdin':
      if (preparing) return action('prepareInput')
      return text(args?.chars) ? action('input') : { key: 'waitingCommand', label: t('waitingCommand'), target: '' }
    case 'web_search': return preparing ? action('prepareSearch') : action('search', text(args?.query))
    case 'switch_computer': return preparing ? action('prepareSwitch') : action('switch', targets.computer(text(args?.computer_id)))
    case 'spawn_agent': return preparing ? action('prepareSpawn') : action('spawn', text(args?.name))
    case 'agent_control': {
      if (preparing) return action('control')
      const id = text(args?.agent_id)
      const target = id ? targets.agent(id) : ''
      if (args?.signal === 'stop' || args?.signal === 'delete') return action(args.signal, target)
      if (args?.input && args?.model) return action('control', target)
      return action(args?.input ? 'instruct' : args?.model ? 'model' : 'check', target)
    }
    case 'send_message': return action(preparing ? 'prepareMessage' : 'send')
    case 'handoff': return action(preparing ? 'prepareHandoff' : 'handoff')
    default:
      if (name.startsWith('mcp__')) return action(preparing ? 'prepareMcp' : 'mcp', name.slice(5).replace('__', ' · '))
      return { key: 'tool', label: t(preparing ? 'preparing' : 'working'), target: '' }
  }
}
