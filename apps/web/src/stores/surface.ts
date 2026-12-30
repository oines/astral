import { computed, ref } from 'vue'
import { defineStore } from 'pinia'
import { computerFileURI, type ComputerFile, type PreviewFile } from '../lib/computer-file'
import type { WorkOrigin } from '../lib/work-graph'
import type { WorkLookup } from '../lib/work-refs'
import type { FileRef } from '../lib/types'
import type { SubagentReference } from '../lib/subagents'

export interface SurfaceSession { id: string; title: string }
export type Surface =
  | { kind: 'file'; id: string; sessionID: string; ref?: PreviewFile }
  | { kind: 'subagent'; id: string; title: string; path: SurfaceSession[]; assignment?: WorkOrigin | 'latest' }
  | { kind: 'subagents'; id: string }
  | { kind: 'directory'; id: string; title: string; source: ComputerFile }
  | { kind: 'graph'; id: string; focus?: string[]; origin?: WorkLookup }
  | { kind: 'computers'; id: string }
  | { kind: 'host'; id: string; title: string }
export type SurfaceTab = Surface & { key: string }
interface Workspace { tabs: SurfaceTab[]; activeKey: string; visible: boolean; directoryOpen: boolean; accessed: number }

export const useSurfaceStore = defineStore('surface', () => {
  const workspaces = ref<Record<string, Workspace>>({})
  const contextID = ref('')
  const inferredID = ref('')
  const rootID = computed(() => contextID.value || inferredID.value)
  const graphFull = ref(false)
  const width = ref(620)
  const directoryWidth = ref(200)
  const epoch = ref(0)
  let clock = 0
  const workspace = computed(() => workspaces.value[rootID.value])
  const tabs = computed(() => workspace.value?.tabs || [])
  const selected = computed(() => tabs.value.find(tab => tab.key === workspace.value?.activeKey))
  const current = computed(() => workspace.value?.visible ? selected.value : undefined)
  const directoryOpen = computed({ get: () => workspace.value?.directoryOpen ?? true, set: value => { if (workspace.value) workspace.value.directoryOpen = value } })
  function ensure(id: string) {
    if (!workspaces.value[id]) workspaces.value[id] = { tabs: [], activeKey: '', visible: false, directoryOpen: true, accessed: 0 }
    // Read back through the reactive container. The RHS of an assignment is
    // still raw, so returning it would bypass synchronous workspace observers.
    const value = workspaces.value[id]!
    value.accessed = ++clock
    const stale = Object.entries(workspaces.value).filter(([key]) => key !== id).sort((a, b) => a[1].accessed - b[1].accessed)
    while (Object.keys(workspaces.value).length > 8 && stale.length) delete workspaces.value[stale.shift()![0]]
    return value
  }
  function setSession(id: string) {
    contextID.value = id
    inferredID.value = ''
    if (id && workspaces.value[id]) ensure(id)
  }
  function clearDraftWork() {
    const draft = workspaces.value['']
    if (!draft?.tabs.some(tab => tab.kind === 'graph' || tab.kind === 'subagent')) return
    draft.tabs = draft.tabs.filter(tab => tab.kind === 'host' || tab.kind === 'computers')
    if (!draft.tabs.some(tab => tab.key === draft.activeKey)) draft.activeKey = draft.tabs.at(-1)?.key || ''
    if (!draft.tabs.length) delete workspaces.value['']
  }
  // A host tab can be opened before the first message. Only the conversation
  // created by that composer inherits it, never an existing one we navigate to.
  function startSession(id: string) {
    const draft = workspaces.value['']
    if (!draft || rootID.value || !id || workspaces.value[id]) return
    workspaces.value[id] = draft
    setSession(id)
    delete workspaces.value['']
  }
  function tabKey(value: Surface) { return `${value.kind}:${value.kind === 'file' ? `${value.sessionID}:` : ''}${value.id}` }
  // Async file operations attach to their originating workspace without
  // changing the current conversation or reopening a dismissed panel.
  function open(value: Surface, ownerID?: string) {
    // A graph opened before the first message already owns a workspace.
    // Following a link into an older conversation must not switch that owner.
    const inGraph = selected.value?.kind === 'graph' || selected.value?.kind === 'subagent'
    const owner = ownerID || contextID.value || (inGraph ? rootID.value : value.kind === 'file' ? value.sessionID
      : value.kind === 'subagent' ? value.path[0]!.id : value.kind === 'subagents' ? value.id : rootID.value)
    if (!ownerID) inferredID.value = owner
    const target = ownerID ? workspaces.value[owner] : ensure(owner)
    if (!target) return
    const key = tabKey(value)
    const index = target.tabs.findIndex(tab => {
      if (tab.key === key) return true
      if (tab.kind !== 'file' || value.kind !== 'file') return false
      // A path reads through its own Session. Legacy reference IDs already
      // identify a single persisted source across entries in this workspace.
      if (tab.sessionID !== value.sessionID && ((tab.ref && !tab.ref.id) || (value.ref && !value.ref.id))) return false
      return tab.id === value.id || Boolean(tab.ref && value.ref && tab.ref.computer_id === value.ref.computer_id && tab.ref.path === value.ref.path && (tab.ref.version || '') === (value.ref.version || ''))
    })
    const activeKey = index >= 0 ? target.tabs[index]!.key : key
    if (index >= 0) {
      const previous = target.tabs[index]!
      // Keep a loaded preview within its Session. A shared attachment opened
      // from a different transcript must use that transcript's permissions.
      const keepPreview = previous.kind === 'file' && value.kind === 'file' && previous.sessionID === value.sessionID
        && previous.ref && (previous.id === value.id || value.ref)
      if (!keepPreview) target.tabs[index] = { ...value, key: activeKey }
    }
    else target.tabs.push({ ...value, key })
    target.activeKey = activeKey
    if (!ownerID) target.visible = true
  }
  function graph(agentID: string, focus?: string[], origin?: WorkLookup) { open({ kind: 'graph', id: agentID, focus, origin }) }
  function openPath(file: ComputerFile, sessionID: string, ownerID?: string) {
    open({ kind: 'file', id: computerFileURI(file), sessionID, ref: file }, ownerID)
  }
  function select(key: string) {
    if (!workspace.value || !tabs.value.some(tab => tab.key === key)) return
    workspace.value.activeKey = key
    workspace.value.visible = true
  }
  function updateFile(key: string, file: FileRef, owner: string, sessionID: string) {
    const value = workspaces.value[owner]
    const tab = value?.tabs.find(tab => tab.key === key)
    if (!value || tab?.kind !== 'file' || tab.id !== file.id || tab.sessionID !== sessionID) return
    tab.ref = file
    const duplicate = value.tabs.find(other => other.key !== key && other.kind === 'file' && (other.sessionID === tab.sessionID || other.ref?.id) && other.ref?.computer_id === file.computer_id && other.ref.path === file.path && (other.ref.version || '') === (file.version || ''))
    if (duplicate?.kind !== 'file') return
    // Metadata may arrive out of order. Never switch an active preview to a
    // different Session just because it already had a tab for the same file.
    if (value.activeKey === key && duplicate.sessionID !== tab.sessionID) {
      value.tabs = value.tabs.filter(other => other.key !== duplicate.key)
      return
    }
    value.tabs = value.tabs.filter(other => other.key !== key)
    if (value.activeKey === key) value.activeKey = duplicate.key
  }
  function openSubagent(child: SubagentReference, parent: SurfaceSession, assignment?: WorkOrigin | 'latest') {
    const previous = selected.value
    const known = tabs.value.find(tab => tab.kind === 'subagent' && tab.id === parent.id)
    const source = previous?.kind === 'subagent' && previous.path.some(item => item.id === parent.id) ? previous : known?.kind === 'subagent' ? known : undefined
    const parentIndex = source?.path.findIndex(item => item.id === parent.id) ?? -1
    const path = source && parentIndex >= 0 ? source.path.slice(0, parentIndex + 1) : [parent]
    const existing = path.findIndex(item => item.id === child.sessionID)
    const next = existing >= 0 ? path.slice(0, existing + 1) : [...path, { id: child.sessionID, title: child.title }]
    open({ kind: 'subagent', id: child.sessionID, title: child.title, path: next, assignment })
  }
  function backToSession(index: number) {
    if (selected.value?.kind !== 'subagent') return
    if (index === 0) { close(); return }
    const path = selected.value.path.slice(0, index + 1)
    const session = path.at(-1)
    if (session) open({ kind: 'subagent', id: session.id, title: session.title, path })
  }
  function closeTab(key: string) {
    if (workspace.value) removeTab(workspace.value, key)
  }
  function forgetGraph(bot: string) {
    if (selected.value?.kind === 'graph' && selected.value.id === bot) graphFull.value = false
    const key = tabKey({ kind: 'graph', id: bot })
    for (const value of Object.values(workspaces.value)) removeTab(value, key)
  }
  function removeTab(value: Workspace, key: string) {
    const index = value.tabs.findIndex(tab => tab.key === key)
    if (index < 0) return
    value.tabs.splice(index, 1)
    if (value.activeKey === key) value.activeKey = value.tabs[Math.min(index, value.tabs.length - 1)]?.key || ''
    if (!value.tabs.length) value.visible = false
  }
  function close() { if (workspace.value) workspace.value.visible = false }
  function reopen() { if (workspace.value?.tabs.length) workspace.value.visible = true; else if (rootID.value) open({ kind: 'subagents', id: rootID.value }) }
  function forgetSessions(ids: Set<string>) {
    for (const [id, value] of Object.entries(workspaces.value)) {
      if (ids.has(id)) { delete workspaces.value[id]; continue }
      value.tabs = value.tabs.filter(tab => {
        if (tab.kind === 'file') return !ids.has(tab.sessionID)
        if (tab.kind === 'subagent') return !tab.path.some(item => ids.has(item.id))
        return tab.kind !== 'subagents' || !ids.has(tab.id)
      })
      if (!value.tabs.some(tab => tab.key === value.activeKey)) value.activeKey = value.tabs.at(-1)?.key || ''
      if (!value.activeKey) value.visible = false
    }
  }
  function clear() { graphFull.value = false; workspaces.value = {}; contextID.value = ''; inferredID.value = ''; epoch.value++ }
  function workspaceFor(id: string) { return workspaces.value[id] }
  return { graph, graphFull, rootID, tabs, selected, current, width, directoryWidth, directoryOpen, epoch, workspaceFor, setSession, startSession, clearDraftWork, open, openPath, select, updateFile, openSubagent, backToSession, closeTab, close, reopen, forgetGraph, forgetSessions, clear }
})
