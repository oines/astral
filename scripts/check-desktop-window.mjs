// Imported only by the disposable packaged-App smoke. This inspects the actual
// renderer and native WCO metrics; it does not synthesize a copy of the UI.
import assert from 'node:assert/strict'
import { mkdir, writeFile } from 'node:fs/promises'
import path from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { evaluateRenderer, managedRendererEndpoint, rendererCommand, RendererNavigationError } from './desktop-renderer-auth.mjs'

function windowGeometry(page, origin) {
  const { document, location, getComputedStyle, innerHeight, innerWidth, navigator, window } = globalThis
  const layout = document.querySelector({ onboarding: '.onboarding-layout', settings: '.settings-layout', chat: '.chat-layout' }[page])
  if (location.origin !== origin || document.readyState !== 'complete' || !layout) return { ready: false }
  const rect = element => {
    const bounds = element?.getBoundingClientRect()
    return bounds && { x: bounds.x, y: bounds.y, width: bounds.width, height: bounds.height, top: bounds.top, right: bounds.right, bottom: bounds.bottom, left: bounds.left }
  }
  const visible = element => {
    const bounds = element.getBoundingClientRect()
    const style = getComputedStyle(element)
    return bounds.width > 0 && bounds.height > 0 && bounds.bottom > 0 && bounds.top < innerHeight && bounds.right > 0 && bounds.left < innerWidth && style.display !== 'none' && style.visibility === 'visible'
  }
  const native = navigator.windowControlsOverlay
  const toggle = layout.querySelector('button.sidebar-toggle')
  const toggleStyle = toggle && getComputedStyle(toggle)
  const graph = page === 'chat' && layout.querySelector(':scope > .workspace-launch-tools > button.workspace-graph-launch')
  const graphRect = graph && visible(graph) && rect(graph)
  const sidebar = layout.querySelector('#chat-sidebar')
  // The empty chat has two titlebar buttons. Verify each against the native
  // safe area separately from the controls in the page below it.
  const controls = [...layout.querySelectorAll('button, a, input, textarea, select, [role="combobox"]')].filter(element => element !== toggle && element !== graph && visible(element))
  const content = layout.querySelector({ onboarding: '.onboarding-brand', settings: '.settings-back', chat: '.chat-main' }[page])
  return {
    ready: Boolean(content && visible(content) && (page !== 'chat' || toggle && visible(toggle))),
    page,
    platform: window.astralDesktop?.platform,
    desktop: document.documentElement.dataset.desktop,
    theme: document.documentElement.dataset.theme,
    fonts: { status: document.fonts?.status },
    titlebarHeight: Number.parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--desktop-titlebar-height')),
    viewport: { width: innerWidth, height: innerHeight },
    overlay: native && { visible: native.visible, ...rect({ getBoundingClientRect: () => native.getTitlebarAreaRect() }) },
    content: rect(content),
    graph: graphRect ? {
      ...graphRect, drag: getComputedStyle(graph).getPropertyValue('-webkit-app-region'),
      reachable: !graph.disabled && graph.contains(document.elementFromPoint(graphRect.x + graphRect.width / 2, graphRect.y + graphRect.height / 2)),
    } : null,
    controls: controls.map(element => ({ ...rect(element), drag: getComputedStyle(element).getPropertyValue('-webkit-app-region') })),
    drag: getComputedStyle(layout, '::before').getPropertyValue('-webkit-app-region'),
    toggle: toggle && visible(toggle) ? {
      ...rect(toggle), drag: toggleStyle.getPropertyValue('-webkit-app-region'), expanded: toggle.getAttribute('aria-expanded'), class: toggle.className,
      computed: {
        top: toggleStyle.top, height: toggleStyle.height, minHeight: toggleStyle.minHeight,
        transform: toggleStyle.transform, margin: toggleStyle.margin, position: toggleStyle.position,
        paddingTop: toggleStyle.paddingTop, paddingBottom: toggleStyle.paddingBottom, boxSizing: toggleStyle.boxSizing,
      },
    } : null,
    sidebarVisible: Boolean(sidebar && visible(sidebar)),
    sidebarAnimating: Boolean(sidebar?.getAnimations().some(animation => animation.playState === 'running')),
  }
}

export function assertGeometry(state, platform) {
  assert.equal(state.platform, platform, 'Window smoke reached the wrong native platform bridge')
  assert.equal(state.desktop, { darwin: 'mac', win32: 'win', linux: 'linux' }[platform], 'The actual renderer did not enable its native titlebar layout')
  assert.equal(state.titlebarHeight, 44, 'The actual renderer did not use the shared 44px titlebar')
  assert.equal(state.drag, 'drag', 'The visible page has no native draggable titlebar')
  assert.ok(state.content.top >= 43, 'Page content overlaps the native titlebar')
  assert.ok(state.controls.length > 0, 'The visible page has no real controls to inspect')
  for (const control of state.controls) {
    assert.ok(control.top >= 43, 'A visible page control overlaps the native titlebar')
    assert.equal(control.drag, 'no-drag', 'A visible interactive control became a native drag target')
  }
  if (platform !== 'darwin') {
    const area = state.overlay
    assert.equal(area?.visible, true, 'Native Window Controls Overlay is not visible')
    assert.ok(area.x >= 0 && area.y >= 0 && area.width > 0, 'Native titlebar safe area is invalid')
    assert.ok(Math.abs(area.height - 44) <= 2, 'Native overlay height does not match the compact titlebar')
    assert.ok(area.right <= state.viewport.width + 2 && area.width < state.viewport.width - 10, 'Native buttons have no reserved titlebar space')
  }
  if (state.page === 'chat') {
    assert.ok(state.toggle, 'The real ChatPage has no visible sidebar toggle')
    assert.equal(state.toggle.drag, 'no-drag', 'The actual chat sidebar toggle became a drag target')
    assert.ok(Math.abs(state.toggle.top + state.toggle.height / 2 - 22) <= 2, 'The chat sidebar toggle is not centered in the titlebar')
    const expectedLeft = platform === 'darwin' ? 92 : state.overlay.x + 20
    assert.ok(Math.abs(state.toggle.left - expectedLeft) <= 2, 'The chat sidebar toggle is not in its platform position')
    const graph = state.graph
    assert.ok(graph, 'The empty chat has no visible work graph button')
    assert.equal(graph.drag, 'no-drag', 'The work graph button became a drag target')
    assert.ok(graph.reachable, 'The work graph button does not receive pointer input')
    const safeRight = platform === 'darwin' ? state.viewport.width : state.overlay.right
    assert.ok(graph.left >= state.toggle.right && Math.abs(safeRight - graph.right - 20) <= 2, 'The work graph button is outside its titlebar position')
    assert.ok(graph.top >= 0 && graph.bottom <= state.titlebarHeight && Math.abs(graph.top + graph.height / 2 - 22) <= 2, 'The work graph button is not centered in the titlebar')
  }
}

function assertGeometryWithDiagnostics(state, platform) {
  try { assertGeometry(state, platform) }
  catch (error) {
    // This snapshot contains layout/style metadata only, never DOM text,
    // credentials, request bodies, or a user profile's contents.
    console.error('Actual Desktop window geometry at assertion failure:', JSON.stringify(state, null, 2))
    throw error
  }
}

async function geometry(endpoint, page, origin, theme, sidebarExpanded) {
  const deadline = Date.now() + 30_000
  let lastState
  while (Date.now() < deadline) {
    try {
      const state = await evaluateRenderer(endpoint, `(${windowGeometry})(${JSON.stringify(page)}, ${JSON.stringify(origin)})`)
      lastState = state
      const sidebarReady = sidebarExpanded === undefined || state.toggle?.expanded === String(sidebarExpanded) && state.sidebarVisible === sidebarExpanded && !state.sidebarAnimating
      if (state.ready && state.theme === theme && sidebarReady) return state
    } catch (error) {
      if (!(error instanceof RendererNavigationError)) throw error
    }
    await delay(150)
  }
  throw new Error(`The actual ${page} page did not become visible with the ${theme} theme.\nLast geometry state: ${JSON.stringify(lastState ?? { ready: false })}`)
}

async function screenshot(endpoint, state, name) {
  if (!process.env.RUNNER_TEMP) return
  // The caller has already authenticated a fresh profile. Only fixture onboarding,
  // Appearance and the empty chat homepage are captured, above connection fields.
  // CDP captures renderer pixels, not OS caption-button pixels or the desktop.
  const capture = await rendererCommand(endpoint, 'Page.captureScreenshot', {
    format: 'jpeg', quality: 65, fromSurface: true, captureBeyondViewport: false,
    clip: { x: 0, y: 0, width: Math.min(state.viewport.width, 1400), height: Math.min(state.viewport.height, 150), scale: 1 },
  })
  assert.equal(typeof capture.data, 'string', 'The managed renderer did not return its screenshot')
  const bytes = Buffer.from(capture.data, 'base64')
  assert.ok(bytes.length > 0 && bytes.length < (1 << 20), 'Titlebar screenshot exceeded its small artifact budget')
  const directory = path.join(process.env.RUNNER_TEMP, 'astral-titlebar')
  await mkdir(directory, { recursive: true, mode: 0o700 })
  await writeFile(path.join(directory, `${process.platform}-${process.arch}-${name}.jpg`), bytes, { mode: 0o600 })
}

async function prepareChatFixture(origin) {
  const { location, localStorage } = globalThis
  if (location.origin !== origin) throw new Error('Window acceptance left the managed origin.')
  const json = async (url, body) => {
    const response = await fetch(url, body === undefined ? { cache: 'no-store' } : { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(body) })
    if (!response.ok) throw new Error(`Window chat fixture failed at ${url} (HTTP ${response.status}).`)
    return response.json()
  }
  const bootstrap = await json('/api/v1/bootstrap')
  if (bootstrap.onboarding.completed || bootstrap.sessions.length || bootstrap.models.length) throw new Error('Window chat acceptance requires the initially empty CI installation.')
  const computer = bootstrap.computers.find(item => item.local && item.online && !item.revoked)
  if (!computer) throw new Error('Window chat fixture has no online Local Computer.')
  // Saving these records validates their serializers locally. No model discovery,
  // verification, Session creation, message submission or Agent run is requested.
  const provider = await json('/api/v1/providers', { name: 'CI window fixture', protocol: 'openai-completions', dialect: 'openai', base_url: 'http://127.0.0.1:9' })
  const model = await json('/api/v1/models', { name: 'CI window model', provider_id: provider.id, model_id: 'ci-window', recommendations: { context_window: 128000, max_output_tokens: 1024 }, overrides: {} })
  const bot = await json('/api/v1/onboarding/complete', { model_id: model.id, computer_id: computer.id })
  if (bot.default_model_id !== model.id || bot.default_computer_id !== computer.id) throw new Error('The window chat fixture did not finish the real onboarding flow.')
  localStorage.setItem('astral:sidebar', 'open')
  return true
}

async function clickSidebar(endpoint, state) {
  assert.ok(state.toggle, 'The actual chat sidebar toggle is unavailable for clicking')
  const { left, top, width, height } = state.toggle
  const position = { x: left + width / 2, y: top + height / 2, button: 'left', clickCount: 1 }
  // CDP input goes through Chromium's renderer hit testing, unlike DOM .click().
  // It does not establish physical OS caption-button or native drag interaction.
  await rendererCommand(endpoint, 'Input.dispatchMouseEvent', { type: 'mousePressed', buttons: 1, ...position })
  await rendererCommand(endpoint, 'Input.dispatchMouseEvent', { type: 'mouseReleased', buttons: 0, ...position })
}

export async function checkDesktopWindow(profile, serverURL) {
  assert.ok(process.env.CI, 'Window acceptance requires the disposable CI profile')
  const endpoint = await managedRendererEndpoint(profile, serverURL)
  assert.ok(endpoint, 'The managed Desktop page is unavailable for window acceptance')
  const origin = new URL(serverURL).origin
  // All configuration writes stay inside this smoke's new data directory. They
  // exercise real bootstrap/theme behavior, rather than changing DOM styles.
  const setTheme = async theme => evaluateRenderer(endpoint, `(async () => {
    if (location.origin !== ${JSON.stringify(origin)}) throw new Error('Window acceptance left the managed origin.');
    const current = await fetch('/api/v1/preferences', { cache: 'no-store' });
    if (!current.ok) throw new Error('Window acceptance could not read fixture preferences.');
    const preferences = await current.json();
    const saved = await fetch('/api/v1/preferences', { method: 'PUT', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ ...preferences, theme: ${JSON.stringify(theme)} }) });
    if (!saved.ok) throw new Error('Window acceptance could not save the fixture theme.');
    return true;
  })()`)
  for (const [page, theme] of [['onboarding', 'light'], ['settings', 'light'], ['settings', 'dark']]) {
    await setTheme(theme)
    const url = new URL(page === 'onboarding' ? '/' : '/settings/appearance', origin)
    const navigation = await rendererCommand(endpoint, 'Page.navigate', { url: url.href })
    assert.ok(!navigation.errorText, 'The managed window could not open its fixture page')
    const state = await geometry(endpoint, page, origin, theme)
    await screenshot(endpoint, state, `${page}-${theme}`)
    assertGeometryWithDiagnostics(state, process.platform)
    // A fulfilled IPC round trip proves both supported appearance values can be
    // applied by the real main process, including under a packaged sandbox.
    await evaluateRenderer(endpoint, `(async () => {
      if (location.origin !== ${JSON.stringify(origin)}) throw new Error('Window acceptance left the managed origin.');
      await window.astralDesktop.appearance(${theme === 'dark'});
      return true;
    })()`)
  }
  await evaluateRenderer(endpoint, `(${prepareChatFixture})(${JSON.stringify(origin)})`)
  const navigation = await rendererCommand(endpoint, 'Page.navigate', { url: new URL('/', origin).href })
  assert.ok(!navigation.errorText, 'The managed window could not open its real chat homepage')
  let state = await geometry(endpoint, 'chat', origin, 'dark', true)
  await screenshot(endpoint, state, 'chat-dark-expanded')
  assertGeometryWithDiagnostics(state, process.platform)
  for (const expanded of [false, true]) {
    await clickSidebar(endpoint, state)
    state = await geometry(endpoint, 'chat', origin, 'dark', expanded)
    await screenshot(endpoint, state, `chat-dark-${expanded ? 'reopened' : 'collapsed'}`)
    assertGeometryWithDiagnostics(state, process.platform)
  }
  console.log('Actual packaged renderer titlebar safe area, onboarding/Settings/chat clearance, required sidebar toggle position and renderer clicks to collapse/reopen, non-draggable controls, and light/dark native appearance passed. The chat fixture created only local configuration; no Session or Agent run was requested. Cropped screenshots show renderer layout; physical drag/double-click and OS caption pixels require native interaction review.')
}
