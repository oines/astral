/* eslint-disable vue/one-component-per-file -- UI primitives are isolated test stubs. */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { setImmediate } from 'node:timers/promises'
import { createSSRApp as createVueSSRApp, defineComponent, getCurrentInstance, h, reactive, type VNode } from 'vue'
import { renderToString } from 'vue/server-renderer'
import { createMemoryHistory, createRouter, type Router } from 'vue-router'
import { createPinia, setActivePinia } from 'pinia'
import type { ModelSelection } from '../lib/model-reasoning'
import type { FileRef, SessionView } from '../lib/types'
import type { QuoteTarget } from '../lib/file-quote'
import { hostKey, resolveHost } from '../host'
import { useSurfaceStore } from '../stores/surface'
import Composer from './Composer.vue'

const fixture = vi.hoisted(() => ({
  app: {
    activeAgentID: 'agent', workGraphEnabled: true,
    drafts: {} as Record<string, unknown>, models: [] as { id: string; available: boolean }[],
    selectingModelIDs: new Set<string>(),
    agents: [] as { id: string; name: string; allowed_computers: string[] }[],
    computers: [] as { id: string; name: string; online: boolean; revoked: boolean; temporary?: boolean; owner_session_id?: string; owner_agent_id?: string; initial_cwd?: string; expires_at?: string }[],
    data: { preferences: {} as { running_input?: 'steer' | 'follow_up' } }, preferences: vi.fn(async () => undefined),
    refresh: vi.fn(async () => undefined), displayTimezone: 'UTC',
  },
  continueSession: vi.fn(async () => ({ data: { ok: true } })),
  submitInput: vi.fn(async (options: { body: { id: string; text: string; mode: string } }) => ({ data: { ok: true }, options })),
  updatePending: vi.fn(async () => ({ data: { ok: true } })),
  referenceAttachment: vi.fn(),
  uploadAttachment: vi.fn(),
  inputReceipt: vi.fn<({ path }: { path: { id: string; input: string } }) => Promise<{ data?: unknown; response: { status: number } }>>(async () => ({ response: { status: 404 } })),
  createSession: vi.fn(async () => ({ data: undefined as unknown as SessionView })),
  selectComputer: vi.fn(async () => ({ data: { ok: true } })),
  selectModel: vi.fn(async () => ({ data: { ok: true } })),
  disconnectTemporaryComputer: vi.fn(async () => ({ data: { ok: true } })),
  closeComputerMenu: vi.fn(),
  computerMenu: [] as VNode[],
  send: undefined as undefined | (() => Promise<void>),
  handlers: undefined as undefined | QuoteTarget & {
    uploadFiles: (files: File[]) => Promise<void>; paste: (event: ClipboardEvent) => void; dropFiles: (event: DragEvent) => void
    chooseFiles: () => void; upload: (event: Event) => Promise<void>; previewAttachment: (file: FileRef) => void
    keyboard: (event: KeyboardEvent) => void; composerText: string; sendLabel: string; error: string; toggleQueue: () => Promise<void>
    editPending: (item: SessionView['pending'][number]) => Promise<void>; ensureSessionForTemporary: () => Promise<string>
    modelBusy: boolean; changeModel: (selection: ModelSelection) => Promise<void>
  },
}))
vi.mock('../stores/app', () => ({ useAppStore: () => reactive(fixture.app) }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({
  t: (key: string, params?: { computer: string; path: string }) => key === 'workspacePathReference' ? `${params?.computer} · ${params?.path}` : key,
  locale: { value: 'en' },
}) }))
vi.mock('../lib/api', async importOriginal => ({
  ...await importOriginal<object>(),
  errorText: (error: unknown) => String(error), fileURL: () => '',
  request: async (promise: Promise<{ data: unknown }>) => (await promise).data,
}))
vi.mock('@astral/sdk', async (importOriginal) => ({
  ...await importOriginal<object>(),
  continueSession: fixture.continueSession,
  submitInput: fixture.submitInput,
  referenceAttachment: fixture.referenceAttachment,
  uploadAttachment: fixture.uploadAttachment,
  updatePending: fixture.updatePending,
  inputReceipt: fixture.inputReceipt,
  createSession: fixture.createSession,
  selectComputer: fixture.selectComputer,
  selectModel: fixture.selectModel,
  disconnectTemporaryComputer: fixture.disconnectTemporaryComputer,
}))
vi.mock('./ModelSelection.vue', () => ({ default: { render: () => null } }))
vi.mock('@astral/ui', async () => ({
  ...await import('../../../../packages/ui/src/useDelayedPending'),
  Button: defineComponent({ props: { disabled: Boolean }, setup(props, { attrs, slots }) {
    if (attrs.class === 'composer-send') {
      const parent = getCurrentInstance()!.parent! as unknown as { setupState: NonNullable<typeof fixture.handlers> & { send: () => Promise<void> } }
      fixture.send = parent.setupState.send
      fixture.handlers = parent.setupState
    }
    return () => h('button', { ...attrs, disabled: props.disabled }, slots.default?.())
  } }),
  Popover: defineComponent({ props: { label: { type: String, default: '' } }, setup(props, { slots }) {
    return () => {
      const items = slots.default?.({ close: props.label === 'computer' ? fixture.closeComputerMenu : () => {} })
      if (props.label === 'computer') fixture.computerMenu = items || []
      return h('div', { 'data-popover-label': props.label }, [...slots.trigger?.() || [], ...items || []])
    }
  } }),
}))
let router: Router
function createSSRApp(...args: Parameters<typeof createVueSSRApp>) { return createVueSSRApp(...args).use(router) }
function view(canContinue: boolean): SessionView {
  return { id: 'session', agent_id: 'agent', revision: 1, created_at: '', updated_at: '', title: 'Task', source: 'web', pinned: false, archived: false,
    selection: { id: 'deleted-model' }, profile_id: 'deleted-model', rollout_id: 'rollout', head_id: 'head', status: 'needs_attention', event_sequence: 0,
    can_continue: canContinue, model_available: false, model_fallback_active: false, model_unavailable_reason: 'model_missing', pending: [], approvals: [], unresolved: [] }
}
beforeEach(async () => {
  setActivePinia(createPinia())
  fixture.app.workGraphEnabled = true
  fixture.app.drafts = {}; fixture.app.models = []; fixture.app.agents = []; fixture.app.computers = []; fixture.app.data.preferences = {}
  fixture.app.selectingModelIDs = new Set()
  fixture.computerMenu = []
  fixture.send = undefined; fixture.handlers = undefined; vi.clearAllMocks()
  router = createRouter({ history: createMemoryHistory(), routes: [{ path: '/:pathMatch(.*)*', component: { render: () => null } }] })
  await router.push('/')
})

describe('changing the session model', () => {
  it.each([false, true])('keeps other sessions independent when a pending choice fails: %s', async fails => {
    const current = reactive(view(false))
    const draft = { text: '', files: [], session: view(false) }
    fixture.app.drafts.session = draft
    await renderToString(createSSRApp(Composer, { view: current, live: true }))
    const handlers = fixture.handlers!

    let finishA!: () => void
    let finishB!: () => void
    const pendingA = new Promise<void>(resolve => { finishA = resolve })
    const pendingB = new Promise<void>(resolve => { finishB = resolve })
    fixture.selectModel.mockImplementationOnce(async () => {
      await pendingA
      if (fails) throw new Error('A failed')
      return { data: { ok: true } }
    }).mockImplementationOnce(async () => { await pendingB; return { data: { ok: true } } })

    const requestA = handlers.changeModel({ profile_id: 'model-a' })
    expect(handlers.modelBusy).toBe(true)
    await renderToString(createSSRApp(Composer, { view: current, live: true }))
    expect(fixture.handlers!.modelBusy).toBe(true)
    await fixture.handlers!.changeModel({ profile_id: 'duplicate-a' })
    expect(fixture.selectModel).toHaveBeenCalledOnce()

    current.id = 'second-session'
    expect(handlers.modelBusy).toBe(false)
    const requestB = handlers.changeModel({ profile_id: 'model-b' })
    expect(fixture.selectModel).toHaveBeenNthCalledWith(1, { path: { id: 'session' }, body: { profile_id: 'model-a' } })
    expect(fixture.selectModel).toHaveBeenNthCalledWith(2, { path: { id: 'second-session' }, body: { profile_id: 'model-b' } })

    finishA()
    await requestA
    expect(handlers.modelBusy).toBe(true)
    expect(handlers.error).toBe('')
    expect(draft.session.profile_id).toBe('deleted-model')

    finishB()
    await requestB
    expect(handlers.modelBusy).toBe(false)
  })
})
describe('continuing a frozen request with an unavailable live model', () => {
  it('hides execution controls for an archived session while keeping the unsent draft', async () => {
    fixture.app.drafts.session = { text: 'Keep this draft', files: [] }
    const html = await renderToString(createSSRApp(Composer, { view: { ...view(true), archived: true }, live: true }))
    expect(html).not.toContain('composer-send')
    expect(html).not.toContain('textarea')
    expect(fixture.app.drafts.session).toMatchObject({ text: 'Keep this draft' })
    expect(fixture.continueSession).not.toHaveBeenCalled()
  })
  it('rejects a stale send callback when the session becomes archived', async () => {
    const current = reactive(view(true))
    await renderToString(createSSRApp(Composer, { view: current, live: true }))
    current.archived = true
    await fixture.send!()
    expect(fixture.continueSession).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
  it('keeps Continue enabled and submits it without starting a new input', async () => {
    const html = await renderToString(createSSRApp(Composer, { view: view(true), live: true }))
    const button = html.match(/<button[^>]*class="composer-send"[^>]*>/)?.[0]
    expect(button).toBeDefined()
    expect(button).not.toContain('disabled')
    expect(fixture.send).toBeTypeOf('function')
    await fixture.send!()
    expect(fixture.continueSession).toHaveBeenCalledWith({ path: { id: 'session' } })
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
  it('keeps a terminal run blocked when there is no frozen continuation', async () => {
    const html = await renderToString(createSSRApp(Composer, { view: view(false), live: true }))
    expect(html.match(/<button[^>]*class="composer-send"[^>]*>/)?.[0]).toContain('disabled')
    await fixture.send!()
    expect(fixture.continueSession).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
  it('does not use frozen continuation permission to send new text', async () => {
    fixture.app.drafts.session = { text: 'new work', files: [] }
    const html = await renderToString(createSSRApp(Composer, { view: view(true), live: true }))
    expect(html.match(/<button[^>]*class="composer-send"[^>]*>/)?.[0]).toContain('disabled')
    await fixture.send!()
    expect(fixture.continueSession).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
})

type InputPreference = 'steer' | 'follow_up'
async function renderInput(binding = '', preference?: InputPreference, pending: SessionView['pending'] = []) {
  fixture.app.models = [{ id: 'model', available: true }]
  fixture.app.data.preferences = preference ? { running_input: preference } : {}
  fixture.app.drafts.session = { text: 'hello', files: [] }
  return renderToString(createSSRApp(Composer, { live: true, view: {
    ...view(false), binding_id: binding, status: 'running', profile_id: 'model', selection: { id: 'model' }, model_available: true, pending,
  } }))
}
async function keydown(properties: Partial<KeyboardEvent> = {}) {
  const event = { key: 'Enter', keyCode: 13, isComposing: false, shiftKey: false, altKey: false, ctrlKey: false, metaKey: false,
    preventDefault: vi.fn(), ...properties }
  // Invoke Composer's actual Vue handler captured from its rendered child;
  // allow its mocked asynchronous submission to settle before assertions.
  fixture.handlers!.keyboard(event as unknown as KeyboardEvent)
  await setImmediate()
  return event
}
describe('work references in the composer', () => {
  it('keeps text but never shows or submits stale work references with the graph disabled', async () => {
    fixture.app.workGraphEnabled = false
    fixture.app.drafts.session = { text: 'Continue here', files: [], quoted: [{ id: 'w_1', title: 'Private work' }] }
    fixture.app.models = [{ id: 'model', available: true }]
    const html = await renderToString(createSSRApp(Composer, { live: true, view: {
      ...view(false), status: 'idle', profile_id: 'model', selection: { id: 'model' }, model_available: true,
    } }))
    expect(html).not.toContain('Private work')
    await fixture.send!()
    const { body } = fixture.submitInput.mock.calls[0]![0]
    expect(body.text).toBe('Continue here')
    expect(body).not.toHaveProperty('work_refs')
  })
  it.each([1, 12, 13, 10000])('shows a bounded number of chips and sends all %i references in their original order', async count => {
    const quoted = Array.from({ length: count }, (_, i) => ({ id: 'w_' + (count - i), title: 'Reference ' + i }))
    fixture.app.drafts.session = { text: 'before', files: [], quoted }
    fixture.app.models = [{ id: 'model', available: true }]
    const html = await renderToString(createSSRApp(Composer, { live: true, view: {
      ...view(false), status: 'idle', profile_id: 'model', selection: { id: 'model' }, model_available: true,
    } }))
    expect(html.match(/class="attachment-chip work-chip"/g)).toHaveLength(count > 12 ? 1 : count)
    expect(html.includes('work.removeAllRefs')).toBe(count > 12)
    fixture.handlers!.composerText = 'after'
    await fixture.send!()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text: 'after', work_refs: quoted.map(item => item.id) })
  })
})
describe('Composer keyboard input', () => {
  it('keeps Safari confirmation Enter after compositionend local, then sends the next independent Enter', async () => {
    await renderInput()
    // Safari has already ended composition and committed the English text to
    // v-model before emitting Enter with isComposing=false and keyCode=229.
    fixture.handlers!.composerText = 'example'
    const confirmation = await keydown({ keyCode: 229 })
    expect(confirmation.preventDefault).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
    expect(fixture.app.drafts.session).toMatchObject({ text: 'example' })

    const send = await keydown()
    expect(send.preventDefault).toHaveBeenCalledOnce()
    expect(fixture.submitInput).toHaveBeenCalledOnce()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text: 'example', mode: 'follow_up' })
    expect(fixture.app.drafts.session).toMatchObject({ text: '' })
  })
  it.each([13, 229])('does not submit composing Enter with keyCode=%s', async keyCode => {
    await renderInput()
    const event = await keydown({ isComposing: true, keyCode })
    expect(event.preventDefault).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
    expect(fixture.app.drafts.session).toMatchObject({ text: 'hello' })
  })
  it.each([
    { name: 'ordinary Enter', keys: {}, mode: 'follow_up' },
    { name: 'Shift+Enter', keys: { shiftKey: true }, mode: undefined },
    { name: 'Alt+Enter', keys: { altKey: true }, mode: undefined },
    { name: 'Ctrl+Enter', keys: { ctrlKey: true }, mode: 'steer' },
    { name: 'Meta+Enter', keys: { metaKey: true }, mode: 'steer' },
  ])('$name retains its intended behavior in a bound chat', async ({ keys, mode }) => {
    await renderInput('binding')
    const event = await keydown(keys)
    if (mode) {
      expect(event.preventDefault).toHaveBeenCalledOnce()
      expect(fixture.submitInput).toHaveBeenCalledOnce()
      expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text: 'hello', mode })
    } else {
      expect(event.preventDefault).not.toHaveBeenCalled()
      expect(fixture.submitInput).not.toHaveBeenCalled()
      expect(fixture.app.drafts.session).toMatchObject({ text: 'hello' })
    }
  })
  it.each([{ ctrlKey: true }, { metaKey: true }])('does not let a modifier override Safari composition confirmation: %j', async keys => {
    await renderInput('binding')
    const event = await keydown({ ...keys, keyCode: 229 })
    expect(event.preventDefault).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
})
describe('Composer slow and failed submissions', () => {
  it.each(['same', 'other session', 'other input'])('reconciles a lost response only with a matching receipt (%s)', async kind => {
    fixture.submitInput.mockRejectedValueOnce(new TypeError('response lost'))
    fixture.inputReceipt.mockImplementationOnce(async ({ path }) => ({
      response: { status: 200 },
      data: { session_id: kind === 'other session' ? 'wrong' : path.id, input_id: kind === 'other input' ? 'wrong' : path.input, state: 'applied' },
    }))
    await renderInput()
    await fixture.send!()
    const attempt = fixture.submitInput.mock.calls[0]![0].body
    expect(fixture.inputReceipt).toHaveBeenCalledWith({ path: { id: 'session', input: attempt.id } })
    expect(fixture.app.drafts.session).toMatchObject(kind === 'same' ? { text: '', attempt: undefined } : { text: 'hello', attempt })
    expect(fixture.submitInput).toHaveBeenCalledOnce()
  })
  it('ignores repeated Enter while awaiting acceptance and does not label the active request as a retry', async () => {
    let release!: () => void
    const pending = new Promise<void>(resolve => { release = resolve })
    fixture.submitInput.mockImplementationOnce(async options => {
      await pending
      return { data: { ok: true }, options }
    })
    await renderInput()
    await keydown()
    await keydown()
    expect(fixture.submitInput).toHaveBeenCalledOnce()
    expect(fixture.handlers!.canQuote('session')).toBe(false)
    expect(fixture.handlers!.sendLabel).toBe('queueMessage')
    expect(fixture.app.drafts.session).toMatchObject({ text: 'hello' })

    release()
    await setImmediate()
    expect(fixture.app.drafts.session).toMatchObject({ text: '', attempt: undefined })
  })
  it('keeps a failed draft and retries it with the same input identity', async () => {
    fixture.submitInput.mockRejectedValueOnce(new TypeError('Failed to fetch'))
    await renderInput()
    await fixture.send!()
    const original = fixture.submitInput.mock.calls[0]![0].body
    expect(fixture.inputReceipt).toHaveBeenCalledOnce()
    expect(fixture.app.drafts.session).toMatchObject({ text: 'hello', attempt: original })
    expect(fixture.handlers!.sendLabel).toBe('retry')
    expect(fixture.handlers!.error).toContain('Failed to fetch')

    await fixture.send!()
    expect(fixture.submitInput).toHaveBeenCalledTimes(2)
    expect(fixture.submitInput.mock.calls[1]![0].body.id).toBe(original.id)
    expect(fixture.app.drafts.session).toMatchObject({ text: '', attempt: undefined })
    expect(fixture.handlers!.error).toBe('')
  })
})
describe.each(['', 'binding'])('Composer running-input preference (binding=%s)', binding => {
  it.each([undefined, 'follow_up', 'steer'] as const)('uses preference %s for normal submission', async preference => {
    await renderInput(binding, preference)
    await fixture.send!()
    expect(fixture.submitInput).toHaveBeenCalledOnce()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text: 'hello', mode: preference || 'follow_up' })
  })
})
describe('Desktop originals', () => {
  const path = '/实验/散热 数据 #1 + 50%\n.txt'
  const selected = new File(['abc'], '数据.txt')
  const originalPath = vi.fn<() => Promise<string | undefined>>()
  const original = { file: { id: 'ref', agent_id: 'agent', computer_id: 'pc', source_boot_id: 'boot',
    path, size: 3, display_name: selected.name, version: 'v1', media_type: 'text/plain', revision: 1, created_at: '', updated_at: '' },
    uri: 'astral-file://pc/ref' }
  const local = { id: 'pc', name: 'Local', kind: 'local', local: true, online: true, revoked: false, boot_id: 'boot' }
  const remote = { id: 'remote', name: 'Other', kind: 'remote', local: false, online: true, revoked: false }
  const selectedSession = () => reactive({ ...view(false), computer_id: 'pc', model_available: true })
  const render = (current = selectedSession()) => renderToString(createSSRApp(Composer, { live: true, view: current }))
  beforeEach(() => {
    originalPath.mockReset().mockResolvedValue(path)
    vi.stubGlobal('window', { astralDesktop: { files: { originalPath } } })
    fixture.referenceAttachment.mockReset().mockResolvedValue({ data: original })
    fixture.uploadAttachment.mockReset().mockResolvedValue({ data: { file: { ...original.file, source_boot_id: undefined }, uri: 'astral-file://pc/upload' } })
    fixture.app.models = [{ id: 'deleted-model', available: true }]
    fixture.app.computers = [{ ...local }, remote]
    fixture.app.agents = [{ id: 'agent', name: 'Bot', allowed_computers: ['pc', 'remote'] }]
  })
  afterEach(() => { vi.unstubAllGlobals() })
  it.each(['paste', 'drop', 'picker'])('uses the native path for %s, previews the source, and retries by URI without uploading', async method => {
    await render()
    const handler = fixture.handlers!
    if (method === 'picker') {
      handler.chooseFiles()
      await handler.upload({ target: { files: [selected] } } as unknown as Event)
    } else {
      const event = { preventDefault: vi.fn(), clipboardData: { files: [selected] }, dataTransfer: { files: [selected] } }
      if (method === 'paste') handler.paste(event as unknown as ClipboardEvent)
      else handler.dropFiles(event as unknown as DragEvent)
      await setImmediate()
      expect(event.preventDefault).toHaveBeenCalled()
    }
    expect(originalPath).toHaveBeenCalledExactlyOnceWith(selected, 'pc', 'boot')
    expect(fixture.referenceAttachment).toHaveBeenCalledExactlyOnceWith({ path: { id: 'session' }, body: { computer_id: 'pc', boot_id: 'boot', path } })
    const html = await render()
    expect(html).toContain('originalFile')
    expect(html).toContain('attachment-remove')
    handler.previewAttachment(original.file)
    expect(useSurfaceStore().current).toMatchObject({ kind: 'file', id: 'ref', ref: { path } })
    fixture.submitInput.mockRejectedValueOnce(new Error('transport lost'))
    await fixture.send!()
    await fixture.send!()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ files: [original.uri] })
    expect(fixture.submitInput.mock.calls[1]![0].body).toEqual(fixture.submitInput.mock.calls[0]![0].body)
    expect(fixture.referenceAttachment).toHaveBeenCalledOnce()
    expect(fixture.uploadAttachment).not.toHaveBeenCalled()
  })
  it.each(['browser', 'remote', 'container', 'screenshot'])('preserves normal upload for %s', async source => {
    const current = selectedSession()
    if (source === 'browser') vi.unstubAllGlobals()
    if (source === 'remote') current.computer_id = 'remote'
    if (source === 'container') Object.assign(fixture.app.computers[0]!, { kind: 'container', container: {} })
    if (source === 'screenshot') originalPath.mockResolvedValueOnce(undefined)
    await render(current)
    await fixture.handlers!.uploadFiles([selected])
    expect(originalPath).toHaveBeenCalledTimes(source === 'screenshot' ? 1 : 0)
    expect(fixture.referenceAttachment).not.toHaveBeenCalled()
    expect(fixture.uploadAttachment).toHaveBeenCalledExactlyOnceWith({ path: { id: 'session' }, query: { name: selected.name, computer_id: current.computer_id }, body: selected })
  })
  it.each(['missing', 'picker', 'register', 'boot', 'send'])('never uploads or submits stale originals after a %s change', async stage => {
    const current = selectedSession()
    await render(current)
    const handler = fixture.handlers!
    if (stage === 'missing') originalPath.mockRejectedValueOnce(new Error('gone'))
    if (stage === 'register') fixture.referenceAttachment.mockImplementationOnce(async () => { current.computer_id = 'remote'; return { data: original } })
    if (stage === 'picker') {
      handler.chooseFiles()
      current.computer_id = 'remote'
      await handler.upload({ target: { files: [selected] } } as unknown as Event)
    } else await handler.uploadFiles([selected])
    if (stage === 'boot' || stage === 'send') {
      if (stage === 'boot') reactive(fixture.app).computers[0] = { ...local, boot_id: 'changed' } as typeof local
      else current.computer_id = 'remote'
      await fixture.send!()
      expect(fixture.app.drafts.session).toMatchObject({ files: [original] })
    } else expect(fixture.app.drafts.session).toMatchObject({ files: [] })
    expect(handler.error).toBeTruthy()
    expect(fixture.uploadAttachment).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
  it('does not automatically fetch a large original image just to draw a chip', async () => {
    fixture.app.drafts.session = { text: '', files: [{ ...original, file: { ...original.file, media_type: 'image/png', size: 21 * 1024 * 1024 } }] }
    const html = await render()
    expect(html).not.toContain('attachment-preview-image')
    expect(html).toContain('attachment-preview-file')
    expect(html).toContain('originalFile')
  })
})

describe('quoting a file in the current draft', () => {
  const file = { id: 'im_v1', agent_id: 'agent', computer_id: 'pc-1', revision: 1, created_at: '', updated_at: '',
    display_name: '封面.png', path: '/项目/封面.png', size: 40, media_type: 'image/png', version: 'v1' }

  it('uses the original Computer and raw paths while preserving the draft and running input preference', async () => {
    fixture.app.computers = [{ id: 'pc-1', name: '办公室', online: true, revoked: false }, { id: 'pc-2', name: 'pc-2', online: true, revoked: false }]
    await renderInput('', 'steer')
    const target = fixture.handlers!
    const live = { computer_id: 'pc-1', path: 'C:\\工作\\封面 #1 + A.png' }
    expect(target.canQuote('session')).toBe(true)
    expect(target.quoteFile('session', live)).toBeTypeOf('function')
    target.quoteFile('session', live)
    target.quoteFile('session', { ...live, computer_id: 'pc-2' })
    expect(target.composerText).toBe(`hello\n办公室 (pc-1) · ${live.path}\npc-2 · ${live.path}\n`)
    expect(fixture.selectComputer).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
    const text = target.composerText
    await fixture.send!()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text, files: [], mode: 'steer' })
  })

  it('reuses a file once while preserving distinct snapshots of the same path', async () => {
    await renderInput()
    const target = fixture.handlers!
    target.quoteFile('session', file)
    target.quoteFile('session', file)
    target.quoteFile('session', { ...file, id: 'im_v2', version: 'v2' })
    expect(fixture.submitInput).not.toHaveBeenCalled()
    await fixture.send!()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({
      text: 'hello', files: ['astral-file://pc-1/im_v1', 'astral-file://pc-1/im_v2'],
    })
  })

  it('rejects a stale source, a different Bot and read-only targets', async () => {
    const current = reactive(view(false))
    fixture.app.drafts.session = { text: 'Keep me', files: [] }
    await renderToString(createSSRApp(Composer, { view: current, live: true }))
    const target = fixture.handlers!
    expect(target.quoteFile('other', file)).toBeUndefined()
    expect(target.quoteFile('session', { ...file, agent_id: 'other' })).toBeUndefined()
    current.archived = true
    expect(target.quoteFile('session', file)).toBeUndefined()
    current.archived = false
    current.subagent_parent_id = 'parent'
    expect(target.quoteFile('session', file)).toBeUndefined()
    expect(fixture.app.drafts.session).toEqual({ text: 'Keep me', files: [] })
  })
})
describe('queue controls in IM-bound sessions', () => {
  const pending: SessionView['pending'] = [{ id: 'queued', kind: 'follow_up', metadata: {
    source: 'web', display_text: 'queued work', delivery_id: 'queued', sender: { id: 'owner', name: 'Owner' },
  } }]
  it('labels attachment-only messages and edits text without replacing frozen files or the draft', async () => {
    const file = { id: 'abc', agent_id: 'agent', computer_id: 'local', revision: 1, created_at: '', updated_at: '',
      display_name: 'brief.txt', path: '/work/brief.txt', size: 40, media_type: 'text/plain' }
    const item = { ...pending[0]!, metadata: { ...pending[0]!.metadata, display_text: '  ', files: [file, { ...file, id: 'def', display_name: '', path: '/work/outline.txt' }] } }
    const html = await renderInput('binding', 'follow_up', [item])
    expect(html).toContain('title="brief.txt, outline.txt">brief.txt, outline.txt</span>')
    expect(html).not.toContain('/work/')
    await fixture.handlers!.editPending(item)
    expect(fixture.handlers!.canQuote('session')).toBe(false)
    fixture.handlers!.composerText = 'Check both files'
    await fixture.send!()
    expect(fixture.updatePending).toHaveBeenCalledWith({ path: { id: 'session', input: 'queued' }, body: { text: 'Check both files' } })
    expect(fixture.handlers!.composerText).toBe('hello')
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })
  it.each(['follow_up', 'steer'] as const)('exposes the queue option in both existing menus with preference=%s', async preference => {
    const html = await renderInput('binding', preference, pending)
    const label = preference === 'follow_up' ? 'disableQueue' : 'enableQueue'
    expect(html.match(new RegExp(label, 'g'))).toHaveLength(2)
  })
  it('persists a queue preference change and applies it to the next bound Web input', async () => {
    await renderInput('binding')
    await fixture.handlers!.toggleQueue()
    expect(fixture.app.preferences).toHaveBeenCalledWith({ running_input: 'steer' })
    await keydown()
    expect(fixture.submitInput.mock.calls[0]![0].body).toMatchObject({ text: 'hello', mode: 'steer' })
  })
})

function computerMenuButtons(items: VNode[] = fixture.computerMenu): VNode[] {
  return items.flatMap(item => [
    ...(item.type === 'button' && typeof item.props?.class === 'string' && item.props.class.includes('computer-menu-choice') ? [item] : []),
    ...(Array.isArray(item.children) ? computerMenuButtons(item.children.filter((child): child is VNode => typeof child === 'object' && child !== null && 'type' in child)) : []),
  ])
}
function disconnectButtons(items: VNode[] = fixture.computerMenu): VNode[] {
  return items.flatMap(item => [
    ...(item.type === 'button' && item.props?.class === 'computer-menu-disconnect' ? [item] : []),
    ...(Array.isArray(item.children) ? disconnectButtons(item.children.filter((child): child is VNode => typeof child === 'object' && child !== null && 'type' in child)) : []),
  ])
}
function manageComputersLink() {
  const link = fixture.computerMenu.find(item => item.props?.to)
  expect(link).toBeDefined()
  return link!.props as { to: { path: string; query: { agent: string; tab: string } }; onClick: () => void }
}
describe('Composer Computer management entry', () => {
  function computersFor(agentID: string, allowed: string[] = ['computer-1']) {
    // Another Bot appears first in the store; navigation must use the current
    // conversation's owner rather than a global/default Bot selection.
    fixture.app.agents = [{ id: 'other-bot', name: 'Other Bot', allowed_computers: [] }, { id: agentID, name: 'Current Bot', allowed_computers: allowed }]
    fixture.app.computers = [{ id: 'computer-1', name: 'Current Computer', online: true, revoked: false }]
  }

  it('keeps an embedded session on the server-selected Computer when switching is disabled', async () => {
    computersFor('agent')
    fixture.app.models = [{ id: 'model', available: true }]
    const home = { ...view(false), id: '', status: 'idle', profile_id: 'model', model_available: true, computer_id: 'computer-1' }
    fixture.createSession.mockResolvedValueOnce({ data: { ...home, id: 'created', computer_id: 'assigned' } })
    const app = createSSRApp(Composer, { live: true, view: home })
    app.provide(hostKey, resolveHost({ features: { selectComputer: false } }))
    const html = await renderToString(app)
    expect(html).not.toContain('computer-picker')
    expect(html).toContain('type="file"')
    fixture.handlers!.composerText = 'Use the assigned computer'
    await fixture.send!()
    expect(fixture.selectComputer).not.toHaveBeenCalled()
    expect(fixture.submitInput).toHaveBeenCalledWith({ path: { id: 'created' }, body: expect.anything() })
  })

  it('allows Computer selection without enrollment or management', async () => {
    computersFor('agent')
    const app = createSSRApp(Composer, { live: true, view: view(false) })
    app.provide(hostKey, resolveHost({ features: { computers: false, selectComputer: true } }))
    const html = await renderToString(app)
    expect(computerMenuButtons()).toHaveLength(1)
    expect(html).not.toContain('temporaryComputer.action')
    expect(html).not.toContain('manageComputers')
    expect(html).not.toContain('type="file"')
  })

  it.each(['running', 'stopping', 'compacting'])('keeps management reachable during %s while only Computer switching is disabled', async status => {
    computersFor('current-bot')
    const draft = { text: 'Keep my unfinished message', files: [] }
    fixture.app.drafts.session = draft
    const html = await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), agent_id: 'current-bot', computer_id: 'computer-1', status } }))
    const trigger = html.match(/<button[^>]*class="composer-picker computer-picker"[^>]*>/)?.[0]
    expect(trigger).toBeDefined()
    expect(trigger).not.toContain('disabled')
    expect(computerMenuButtons()).toHaveLength(1)
    expect(computerMenuButtons()[0]!.props?.disabled).toBe(true)
    expect(html).toContain('temporaryComputer.action')
    expect(html).toContain('href="/settings/agents?agent=current-bot&amp;tab=computers"')
    expect(html).toMatch(/<hr class="separator">[\s\S]*<a[^>]*class="menu-item"/)
    const link = manageComputersLink()
    expect(link.to).toEqual({ path: '/settings/agents', query: { agent: 'current-bot', tab: 'computers' } })
    link.onClick()
    expect(fixture.closeComputerMenu).toHaveBeenCalledOnce()
    expect(fixture.app.drafts.session).toBe(draft)
    expect(fixture.app.drafts.session).toMatchObject({ text: 'Keep my unfinished message' })
    expect(fixture.createSession).not.toHaveBeenCalled()
    expect(fixture.selectComputer).not.toHaveBeenCalled()
    expect(fixture.submitInput).not.toHaveBeenCalled()
  })

  it('scopes temporary Computers to the owning root Session and supports inline disconnect', async () => {
    computersFor('current-bot')
    fixture.app.computers.push(
      { id: 'temp-mine', name: 'Lab PC', online: true, revoked: false, temporary: true, owner_session_id: 'session', owner_agent_id: 'current-bot', initial_cwd: 'D:\\lab3', expires_at: '2026-11-21T15:30:00Z' },
      { id: 'temp-other', name: 'Other Lab PC', online: true, revoked: false, temporary: true, owner_session_id: 'other-session', owner_agent_id: 'current-bot' },
    )
    const html = await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), id: 'session', agent_id: 'current-bot', status: 'idle' } }))
    expect(html).toContain('Lab PC')
    expect(html).toContain('D:\\lab3')
    expect(html).not.toContain('Other Lab PC')
    expect(computerMenuButtons()).toHaveLength(2)
    expect(disconnectButtons()).toHaveLength(1)
    const disconnectClick = disconnectButtons()[0]!.props!.onClick as (event: { stopPropagation: () => void }) => void
    disconnectClick({ stopPropagation: () => {} })
    await setImmediate()
    expect(fixture.disconnectTemporaryComputer).toHaveBeenCalledExactlyOnceWith({ path: { id: 'temp-mine' } })
  })

  it('hides temporary connect action in subagent views while still showing root Session temporary Computers', async () => {
    computersFor('current-bot')
    fixture.app.computers.push(
      { id: 'temp-root', name: 'Lab PC', online: true, revoked: false, temporary: true, owner_session_id: 'root-session', owner_agent_id: 'current-bot' },
    )
    const html = await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), id: 'sub-session', subagent_parent_id: 'root-session', agent_id: 'current-bot', status: 'idle' } }))
    expect(html).toContain('Lab PC')
    expect(html).not.toContain('temporaryComputer.action')
  })

  it('selects the paired Computer for the first message and restores the Bot default for the next new chat', async () => {
    computersFor('current-bot')
    fixture.app.models = [{ id: 'model', available: true }]
    const home = { ...view(false), id: '', agent_id: 'current-bot', status: 'idle', profile_id: 'model', model_available: true, computer_id: 'computer-1' }
    const renderHome = () => renderToString(createSSRApp(Composer, { live: true, view: home }))
    fixture.createSession.mockResolvedValueOnce({ data: { ...home, id: 'first' } })
    await renderHome()
    expect(await fixture.handlers!.ensureSessionForTemporary()).toBe('first')

    fixture.app.computers.push({ id: 'lab', name: 'Lab PC', temporary: true, online: true, revoked: false, owner_session_id: 'first', owner_agent_id: 'current-bot' })
    await renderHome()
    computerMenuButtons()[1]!.props!.onClick()
    fixture.handlers!.composerText = 'Use the lab PC'
    await fixture.send!()
    expect(fixture.selectComputer).toHaveBeenCalledExactlyOnceWith({ path: { id: 'first' }, body: { computer_id: 'lab' } })

    fixture.createSession.mockResolvedValueOnce({ data: { ...home, id: 'second' } })
    const html = await renderHome()
    expect(html).not.toContain('Lab PC')
    expect(html).toMatch(/class="composer-picker computer-picker"[^>]*>[\s\S]*?<span>Current Computer<\/span>/)
    fixture.handlers!.composerText = 'Start another task'
    await fixture.send!()
    expect(fixture.selectComputer).toHaveBeenCalledOnce()
    expect(fixture.submitInput).toHaveBeenLastCalledWith({ path: { id: 'second' }, body: expect.objectContaining({ text: 'Start another task' }) })
  })

  it('offers Bot Computer permissions when no Computers are currently authorized', async () => {
    computersFor('no-computers', [])
    const html = await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), agent_id: 'no-computers', status: 'running' } }))
    expect(computerMenuButtons()).toHaveLength(0)
    expect(html.match(/<button[^>]*class="composer-picker computer-picker"[^>]*>/)?.[0]).not.toContain('disabled')
    expect(html).toContain('href="/settings/agents?agent=no-computers&amp;tab=computers"')
    manageComputersLink().onClick()
    expect(fixture.closeComputerMenu).toHaveBeenCalledOnce()
    expect(fixture.createSession).not.toHaveBeenCalled()
    expect(fixture.selectComputer).not.toHaveBeenCalled()
  })

  it('uses the new-conversation Bot and preserves its draft without creating a Session', async () => {
    computersFor('new-bot', [])
    const draft = { text: 'Continue writing after permissions', files: [], selection: { profile_id: 'chosen-model' } }
    fixture.app.drafts['new:new-bot'] = draft
    const html = await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), id: '', agent_id: 'new-bot', status: 'idle' } }))
    expect(html).toContain('href="/settings/agents?agent=new-bot&amp;tab=computers"')
    const link = manageComputersLink()
    expect(link.to.query).toEqual({ agent: 'new-bot', tab: 'computers' })
    link.onClick()
    expect(fixture.closeComputerMenu).toHaveBeenCalledOnce()
    expect(fixture.app.drafts['new:new-bot']).toBe(draft)
    expect(fixture.app.drafts['new:new-bot']).toEqual({ text: 'Continue writing after permissions', files: [], selection: { profile_id: 'chosen-model' } })
    expect(fixture.createSession).not.toHaveBeenCalled()
    expect(fixture.selectComputer).not.toHaveBeenCalled()
  })

  it('retains ordinary Computer switching when the conversation is idle', async () => {
    computersFor('current-bot')
    await renderToString(createSSRApp(Composer, { live: true, view: { ...view(false), agent_id: 'current-bot', status: 'idle' } }))
    const option = computerMenuButtons()[0]!
    expect(option.props?.disabled).toBe(false)
    const click = option.props!.onClick as () => void
    click()
    await setImmediate()
    expect(fixture.selectComputer).toHaveBeenCalledExactlyOnceWith({ path: { id: 'session' }, body: { computer_id: 'computer-1' } })
    expect(fixture.closeComputerMenu).toHaveBeenCalledOnce()
    expect(fixture.createSession).not.toHaveBeenCalled()
  })
})

describe('new-conversation model intent', () => {
  async function prepareNewConversation(explicit = false) {
    fixture.app.models = ['initial-model', 'server-model', 'manual-model'].map(id => ({ id, available: true }))
    fixture.app.drafts['new:agent'] = { text: 'Complete my original task', files: [], ...(explicit ? { selection: { profile_id: 'manual-model', reasoning: { effort: 'high' } } } : {}) }
    const initial: SessionView = { ...view(false), id: '', status: 'idle', profile_id: 'initial-model', selection: { id: 'initial-model' }, model_available: true }
    // Resource availability may change between displaying the composer and
    // creating the real Session. The server owns its current fallback choice.
    fixture.createSession.mockResolvedValue({ data: { ...initial, id: 'created', profile_id: 'server-model', selection: { id: 'server-model' } } })
    await renderToString(createSSRApp(Composer, { live: true, view: initial }))
    return initial
  }

  it('does not turn an automatic initial preview into a manual override of the server model', async () => {
    await prepareNewConversation()
    await fixture.send!()
    expect(fixture.createSession).toHaveBeenCalledExactlyOnceWith({ body: { agent_id: 'agent', title: '' } })
    expect(fixture.selectModel).not.toHaveBeenCalled()
    expect(fixture.submitInput).toHaveBeenCalledExactlyOnceWith({ path: { id: 'created' }, body: expect.objectContaining({ text: 'Complete my original task' }) })
  })

  it('preserves an explicit composer model and reasoning choice over the server initial model', async () => {
    await prepareNewConversation(true)
    await fixture.send!()
    expect(fixture.selectModel).toHaveBeenCalledExactlyOnceWith({ path: { id: 'created' }, body: { profile_id: 'manual-model', reasoning: { effort: 'high' } } })
    expect(fixture.submitInput).toHaveBeenCalledOnce()
  })

  it('confirms an explicit preference even when it matches the server active fallback model', async () => {
    const initial = await prepareNewConversation(true)
    fixture.createSession.mockResolvedValueOnce({ data: { ...initial, id: 'created', profile_id: 'manual-model', reasoning: { effort: 'high' }, selection: { id: 'manual-model', reasoning: { effort: 'high' } } } })
    await fixture.send!()
    // Matching the actual model does not prove that it is the Session's
    // preferred model. An explicit user choice still needs confirmation.
    expect(fixture.selectModel).toHaveBeenCalledExactlyOnceWith({ path: { id: 'created' }, body: { profile_id: 'manual-model', reasoning: { effort: 'high' } } })
    expect(fixture.submitInput).toHaveBeenCalledOnce()
  })

  it('reuses the created Session and confirmed explicit selection when retrying the original input', async () => {
    const initial = await prepareNewConversation(true)
    fixture.submitInput.mockRejectedValueOnce(new TypeError('The input response was lost.'))
    await fixture.send!()
    const original = fixture.submitInput.mock.calls[0]![0].body
    expect(fixture.app.drafts['new:agent']).toMatchObject({ text: 'Complete my original task', selection: undefined, session: { id: 'created', profile_id: 'manual-model', reasoning: { effort: 'high' } } })
    // The task may already have moved to a fallback model after the lost
    // response. Remounting or retrying must not reapply the old preference.
    const draft = fixture.app.drafts['new:agent'] as { session: SessionView }
    draft.session.profile_id = 'server-model'
    draft.session.reasoning = undefined
    await renderToString(createSSRApp(Composer, { live: true, view: initial }))
    await fixture.send!()
    expect(fixture.createSession).toHaveBeenCalledOnce()
    expect(fixture.selectModel).toHaveBeenCalledOnce()
    expect(fixture.submitInput).toHaveBeenCalledTimes(2)
    expect(fixture.submitInput.mock.calls[1]![0]).toMatchObject({ path: { id: 'created' }, body: { id: original.id, text: 'Complete my original task' } })
  })

  it('keeps the created Session while retrying a failed explicit model override', async () => {
    const initial = await prepareNewConversation(true)
    fixture.createSession.mockResolvedValueOnce({ data: { ...initial, id: 'created', profile_id: 'manual-model', reasoning: { effort: 'high' } } })
    fixture.selectModel.mockRejectedValueOnce(new Error('The model selection was rejected.'))
    await fixture.send!()
    expect(fixture.app.drafts['new:agent']).toMatchObject({ text: 'Complete my original task', session: { id: 'created', profile_id: 'manual-model' } })
    expect(fixture.app.drafts['new:agent']).toMatchObject({ selection: { profile_id: 'manual-model', reasoning: { effort: 'high' } } })
    expect(fixture.submitInput).not.toHaveBeenCalled()
    await fixture.send!()
    expect(fixture.createSession).toHaveBeenCalledOnce()
    expect(fixture.selectModel).toHaveBeenCalledTimes(2)
    expect(fixture.submitInput).toHaveBeenCalledOnce()
  })

  it('applies a later explicit reasoning change instead of reusing an earlier confirmation', async () => {
    const initial = await prepareNewConversation(true)
    fixture.submitInput.mockRejectedValueOnce(new TypeError('The input response was lost.'))
    await fixture.send!()
    await renderToString(createSSRApp(Composer, { live: true, view: initial }))
    await fixture.handlers!.changeModel({ profile_id: 'manual-model', reasoning: { effort: 'low' } })
    await fixture.send!()
    expect(fixture.createSession).toHaveBeenCalledOnce()
    expect(fixture.selectModel).toHaveBeenCalledTimes(2)
    expect(fixture.selectModel).toHaveBeenLastCalledWith({ path: { id: 'created' }, body: { profile_id: 'manual-model', reasoning: { effort: 'low' } } })
  })

  it('uses the current Bot default for a second new Session after sending with a manual model', async () => {
    const initial = await prepareNewConversation(true)
    await fixture.send!()
    fixture.createSession.mockResolvedValueOnce({ data: { ...initial, id: 'next' } })
    await renderToString(createSSRApp(Composer, { live: true, view: initial }))
    fixture.handlers!.composerText = 'Another task'
    await fixture.send!()
    expect(fixture.createSession).toHaveBeenCalledTimes(2)
    expect(fixture.selectModel).toHaveBeenCalledOnce()
    expect(fixture.submitInput).toHaveBeenLastCalledWith({ path: { id: 'next' }, body: expect.objectContaining({ text: 'Another task' }) })
  })
})
