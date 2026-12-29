// Serve only the installed consumer build. The fixture deliberately reuses IDs
// and exposes standalone authentication only to the separate official shell.
import assert from 'node:assert/strict'
import console from 'node:console'
import process from 'node:process'
import { URL } from 'node:url'
import { setTimeout } from 'node:timers/promises'
import { chromium } from 'playwright-core'
import { preview } from 'vite'

function fixture() {
  const bots = new Map()
  const writes = []
  const reads = []
  const unchanged = []
  const streams = new Map()
  const official = { enabled: false, authenticated: true }
  const unexpected = []
  const model = { id: 'model', name: 'Test', available: true }
  const agent = { id: 'bot', revision: 1, default_model_id: model.id, allowed_computers: [] }
  bots.set('blue', { ...agent, name: 'Blue Bot' })
  bots.set('green', { ...agent, name: 'Green Bot' })
  bots.set('official', { ...agent, name: 'Official Bot' })
  function middleware(req, res, next) {
    const { pathname, searchParams } = new URL(req.url, 'http://localhost')
    const match = official.enabled && /^\/(api|auth)\//.test(pathname) ? [pathname, 'official', pathname]
      : /^\/workspace\/(red|blue|green)(\/.*)/.exec(pathname)
    if (!match) {
      if (/^\/(api|auth)\//.test(pathname)) unexpected.push(pathname)
      return next()
    }
    const [, workspace, path] = match
    const json = value => {
      res.setHeader('Content-Type', 'application/json')
      res.end(JSON.stringify(value))
    }
    const stream = (name, value) => {
      streams.set(pathname, res)
      res.on('close', () => { if (streams.get(pathname) === res) streams.delete(pathname) })
      res.writeHead(200, { 'Content-Type': 'text/event-stream' })
      res.write(`event: ${name}\ndata: ${JSON.stringify(value)}\n\n`)
    }
    if (req.method !== 'GET') {
      writes.push([req.method, pathname])
      if (path === '/product/bots' && req.method === 'POST') {
        let raw = ''
        req.on('data', chunk => { raw += chunk })
        req.on('end', () => {
          const bot = { ...JSON.parse(raw), ...agent }
          bots.set(workspace, bot)
          json(bot)
        })
        return
      }
      if (path === '/product/bots/bot' && req.method === 'DELETE') {
        bots.delete(workspace)
        return json({ ok: true })
      }
      if (path === '/api/v1/computers/enrollments' && workspace === 'green') {
        let raw = ''
        req.on('data', chunk => { raw += chunk })
        req.on('end', () => {
          const { server_url: address } = JSON.parse(raw)
          if (address !== 'https://desktop.example/workspace/green') unexpected.push(address)
          json({ token: 'test', command: 'connect green', enrollment: { id: 'one', state: 'waiting', expires_at: '2030-12-01T00:00:00Z' } })
        })
        return
      }
      unexpected.push(pathname)
      res.writeHead(405).end()
      return
    }
    reads.push(pathname)
    if (path.endsWith('/files/directory') || path === '/api/v1/computers/host' || path.startsWith('/api/v1/storage')) unexpected.push(pathname)
    if (path === '/api/v1/bootstrap' && searchParams.get('compact') !== 'true') unexpected.push(req.url)
    if (path.startsWith('/api/v1/files/')) {
      if (workspace !== 'red') unexpected.push(pathname)
      res.writeHead(200, { 'Content-Type': 'image/svg+xml' }).end('<svg xmlns="http://www.w3.org/2000/svg" width="1" height="1"/>')
      return
    }
    if (workspace === 'blue' && /^\/api\/v1\/(schedules|wake-endpoints|computers|files|connections|search-providers|agents\/bot\/.*-tokens)(\/|$)/.test(path)) unexpected.push(pathname)
    if (workspace === 'red' && (path.startsWith('/api/v1/wake-endpoints') || path.endsWith('/acp-tokens'))) unexpected.push(pathname)
    if (workspace === 'green' && path.startsWith('/api/v1/schedules')) unexpected.push(pathname)
    if (workspace === 'official') {
      if (path === '/auth/status') return json({ configured: true, authenticated: official.authenticated, username: 'owner', methods: [] })
      if (path === '/api/v1/auth/events') return stream('connected', {})
    }
    const view = {
      id: 'shared', agent_id: agent.id, title: workspace + ' session',
      profile_id: model.id, model_available: true, selection: model, status: 'idle',
      event_sequence: 0, approvals: [], pending: [], unresolved: [], source: 'web',
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    }
    const agents = bots.has(workspace) ? [bots.get(workspace)] : []
    const sessions = agents.length ? [view] : []
    if (path === '/api/v1/bootstrap') return json({
      agents, sessions: [], models: [model], computers: [], preferences: { language: 'en', theme: 'light', running_input: 'follow_up' },
      public_url: 'https://desktop.example/workspace/' + workspace,
      timezone: { name: 'UTC', browser_compatible: true }, onboarding: { completed: workspace !== 'green' },
    })
    if (path === '/api/v1/agents') return json(agents)
    if (path === '/api/v1/sessions' || path === '/api/v1/computers') {
      const tag = '"' + workspace + ':' + path + ':' + sessions.length + '"'
      res.setHeader('ETag', tag)
      const previous = req.headers['if-none-match']
      if (previous && !previous.startsWith('"' + workspace + ':')) unexpected.push(previous)
      if (previous === tag) {
        unchanged.push(pathname)
        return res.writeHead(304).end()
      }
      return json(path === '/api/v1/sessions' ? sessions : [])
    }
    if (path === '/api/v1/schedules/events') return stream('schedules', [])
    if (path === '/api/v1/wake-endpoints/events') return stream('wake-endpoints', [])
    if (path === '/api/v1/sessions/shared/events') {
      const examples = workspace === 'official' ? '' : [
        '', '', '![Report](astral-file://pc/report)', '',
        '```jsx live', '<Image src="astral-file://pc/chart" alt="Chart" />', '```',
      ].join('\n')
      const entry = {
        id: 'entry', session_id: view.id, kind: 'message', sequence: 1, time: view.created_at,
        message: { role: 'assistant', content: [{ type: 'text', text: workspace + ' transcript' + examples }] },
      }
      return stream('snapshot', {
        epoch: 'test', view, history: { entries: [entry] }, trace: { entries: [] },
        subagent_activity: [], subagent_activity_cursor: '0',
      })
    }
    if (path.endsWith('/tokens')) return json({ tokens: [] })
    if (path.startsWith('/api/v1/auth') || path.startsWith('/auth')) unexpected.push(pathname)
    return json([])
  }
  return { middleware, unexpected, writes, reads, streams, official, unchanged }
}

async function waitFor(check) {
  for (let i = 0; i < 100 && !check(); i++) await setTimeout(50)
  assert.ok(check())
}

export async function verifyBrowser(cwd) {
  const host = fixture()
  const server = await preview({
    root: cwd, configFile: false, preview: { host: '127.0.0.1', port: 0 },
    plugins: [{ name: 'consumer-fixture', configurePreviewServer(server) { server.middlewares.use(host.middleware) } }],
  })
  let browser
  try {
    browser = await chromium.launch(process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel: 'chrome' })
    const page = await browser.newPage()
    page.setDefaultTimeout(8000)
    await page.clock.install()
    page.on('pageerror', error => { console.error(error); host.unexpected.push(error.message) })
    const base = `http://127.0.0.1:${server.httpServer.address().port}`
    await page.goto(base + '/talk/shared')
    await page.getByRole('heading', { name: 'Your first Bot' }).waitFor()
    await page.locator('form input[required]').fill('My Bot')
    await page.getByRole('button', { name: 'Create Bot' }).click()
    await page.getByText('red transcript', { exact: true }).first().waitFor()
    await waitFor(() => host.streams.has('/workspace/red/api/v1/schedules/events'))
    const red = '/workspace/red/api/v1/sessions/shared/events'
    const stale = host.streams.get(red)
    stale.write('event: resync\ndata: {"reason":"overflow"}\n\n')
    await waitFor(() => host.streams.has(red) && host.streams.get(red) !== stale)
    const composer = page.locator('.composer textarea').first()
    assert.equal(await page.locator('.computer-picker').count(), 0)
    await page.locator('.composer input[type=file]').waitFor({ state: 'attached' })
    await page.getByRole('button', { name: 'Chart' }).first().waitFor()
    const report = page.getByRole('button', { name: 'Report', exact: true }).first()
    await report.waitFor()
    assert.equal(host.reads.some(path => path.includes('/files/')), false)
    await report.click()
    await waitFor(() => host.reads.includes('/workspace/red/api/v1/files/report/content'))
    await page.keyboard.press('Escape')
    await composer.fill('private draft')
    await page.clock.fastForward(5100)
    await waitFor(() => host.unchanged.includes('/workspace/red/api/v1/computers') && host.unchanged.includes('/workspace/red/api/v1/sessions'))
    assert.equal(await composer.inputValue(), 'private draft')
    assert.equal(await page.locator('html').getAttribute('data-theme'), 'dark')
    await page.selectOption('#workspace', 'blue')
    await page.getByText('blue transcript', { exact: true }).first().waitFor()
    const chart = page.getByRole('button', { name: 'Chart', exact: true }).first()
    await chart.waitFor()
    assert.ok(await chart.isDisabled())
    assert.equal(await page.getByText('red transcript', { exact: true }).count(), 0)
    assert.equal(await composer.inputValue(), '')
    assert.ok(host.streams.has('/workspace/blue/api/v1/sessions/shared/events'))
    await waitFor(() => ![...host.streams.keys()].some(path => path.startsWith('/workspace/red/')))
    assert.equal(await page.locator('.computer-picker, .composer input[type=file], a[href="/schedules"]').count(), 0)
    const blueReads = () => host.reads.filter(path => path === '/workspace/blue/api/v1/sessions').length
    await waitFor(() => blueReads() > 0)
    const before = blueReads()
    await page.clock.fastForward(5100)
    await waitFor(() => blueReads() > before && host.unchanged.includes('/workspace/blue/api/v1/sessions'))
    assert.equal(await page.locator('html').getAttribute('data-theme'), 'light')
    await page.locator('.session-link').first().waitFor()
    await page.selectOption('#workspace', 'green')
    await page.getByText('green transcript', { exact: true }).first().waitFor()
    await waitFor(() => host.streams.has('/workspace/green/api/v1/wake-endpoints/events'))
    await page.locator('.computer-picker').first().waitFor()
    assert.equal(await page.locator('.composer input[type=file]').count(), 0)
    await page.locator('a[href="/schedules"]').first().click()
    await page.getByText('Event wake-ups', { exact: true }).waitFor()
    assert.equal(await page.getByRole('button', { name: 'Add task' }).count(), 0)
    await page.selectOption('#workspace', 'red')
    await page.getByRole('button', { name: 'Add task' }).first().waitFor()
    assert.equal(await page.getByText('Event wake-ups', { exact: true }).count(), 0)
    await page.goto(base + '/manage/agents?agent=bot')
    await waitFor(() => host.reads.includes('/workspace/red/api/v1/agents/bot/bot-api-tokens'))
    await page.selectOption('#workspace', 'blue')
    await page.locator('.bot-nav-identity').getByText('Blue Bot', { exact: true }).waitFor()
    assert.equal(await page.locator('.external-access, .settings-nav-action').count(), 0)
    await page.selectOption('#workspace', 'red')
    await page.locator('.bot-nav-identity').getByText('My Bot', { exact: true }).waitFor()
    await page.getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByRole('dialog').getByRole('button', { name: 'Delete', exact: true }).click()
    await page.getByRole('button', { name: 'Create Bot' }).first().click()
    const dialog = page.getByRole('dialog')
    await dialog.locator('input[required]').fill('Another Bot')
    await dialog.getByRole('button', { name: 'Create Bot' }).click()
    await page.waitForURL(base + '/manage/agents?agent=bot')
    await page.goto(base + '/manage/models')
    const modes = page.locator('input[name="running-input"]')
    await modes.first().waitFor()
    assert.equal(await modes.last().isChecked(), true)
    await modes.first().check()
    assert.equal(await page.locator('a[href="/manage/models"], a[href="/manage/usage"], a[href="/manage/storage"], a[href="/manage/security"]').count(), 0)
    await page.goto(base + '/manage/computers')
    await page.getByRole('heading', { name: 'Managed computers' }).waitFor()
    await page.selectOption('#workspace', 'green')
    await page.getByRole('button', { name: 'Add Computer' }).first().click()
    const address = page.locator('[role=dialog] input[type=url]').first()
    assert.equal(await address.inputValue(), 'https://desktop.example/workspace/green')
    assert.equal(await page.locator('.computer-option').count(), 0)
    await page.getByRole('button', { name: 'Generate connection command' }).click()
    await page.locator('pre.connection-command').filter({ hasText: 'connect green' }).waitFor()
    host.official.enabled = true
    await page.goto(base + '/sessions/shared?standalone')
    await page.getByText('official transcript', { exact: true }).first().waitFor()
    await waitFor(() => host.streams.has('/api/v1/schedules/events') && host.streams.has('/api/v1/wake-endpoints/events'))
    await waitFor(() => host.reads.includes('/api/v1/computers'))
    host.official.authenticated = false
    host.streams.get('/api/v1/auth/events').write('event: revoked\ndata: {}\n\n')
    await page.locator('.login-screen input[type="password"]').waitFor()
    await waitFor(() => !host.streams.has('/api/v1/sessions/shared/events'))
    assert.equal(await page.getByText('official transcript', { exact: true }).count(), 0)
    assert.deepEqual(host.writes, [
      ['POST', '/workspace/red/product/bots'],
      ['DELETE', '/workspace/red/product/bots/bot'],
      ['POST', '/workspace/red/product/bots'],
      ['POST', '/workspace/green/api/v1/computers/enrollments'],
    ])
    assert.deepEqual(host.unexpected, [])
    console.log('Verified optional features, session, host onboarding, Bot operations, computer panel, SSE recovery, workspace replacement and standalone auth.')
  } finally {
    await browser?.close()
    server.httpServer.closeAllConnections()
    await server.close()
  }
}
