// Run after building apps/web. All browser requests are intercepted, including
// documents and Worker scripts. This never opens a user workspace or calls a Bot.
/* global EventTarget, MessageEvent, window, document, Event, performance, DOMMatrix, getComputedStyle */
import assert from 'node:assert/strict'
import { readFileSync, mkdirSync } from 'node:fs'
import { resolve, sep } from 'node:path'
import { tmpdir } from 'node:os'
import { getHeapStatistics } from 'node:v8'
import { chromium } from 'playwright-core'
import { layoutWork, intersects } from '../apps/web/src/lib/work-layout.ts'

const output = process.env.WORK_GRAPH_QA || resolve(tmpdir(), 'astral-work-graph-web')
const dist = resolve(process.env.ASTRAL_WEB_DIST || 'apps/web/dist')
mkdirSync(output, { recursive: true })
const instant = n => new Date(Date.parse('2026-12-12T10:00:00Z') + n * 1000).toISOString()

function sample(count, kind, start = 0) {
  return Array.from({ length: count }, (_, i) => {
    const id = offset => 'w_' + (start + offset)
    const parents = i === 0 ? [] : kind === 'chain' ? [i - 1] : kind === 'fanout' ? [0]
      : i % 4 === 0 ? [i - 1, i - 2, i - 3] : [i - i % 4]
    return { id: id(i), time: i * 1000, refs: parents.map(id) }
  })
}

function benchmark() {
  assert.ok(globalThis.gc, 'Pass --expose-gc for retained heap measurements.')
  for (const kind of ['chain', 'fanout', 'merges']) {
    const batch = 150
    const layout = i => {
      const rows = sample(batch, kind, i * batch)
      const result = layoutWork(rows, i % 2 === 0)
      assert.equal(result.points.length, batch)
      return result.points.filter(p => intersects({ x: 0, y: 0, w: 1200, h: 800 }, p)).length
    }
    for (let i = 0; i < 30; i++) layout(i)
    globalThis.gc()
    for (let round = 0; round < 3; round++) {
      const before = getHeapStatistics()
      const cpu0 = process.cpuUsage()
      const times = []
      let visible = 0
      const start = performance.now()
      for (let i = 0; i < 100; i++) {
        const a = performance.now()
        visible += layout(i)
        times.push(performance.now() - a)
      }
      const wall = performance.now() - start
      const cpu = process.cpuUsage(cpu0)
      const after = getHeapStatistics()
      globalThis.gc()
      times.sort((a, b) => a - b)
      console.log(JSON.stringify({
        kind, batch, round, visible, wall_ms: +wall.toFixed(2), cpu_ms: +((cpu.user + cpu.system) / 1000).toFixed(2),
        p50_ms: +times[49].toFixed(3), p95_ms: +times[94].toFixed(3),
        alloc_kib: Math.round((after.total_allocated_bytes - before.total_allocated_bytes) / 1024),
        live_kib: Math.round(getHeapStatistics().used_heap_size / 1024),
        peak_rss_kib: process.resourceUsage().maxRSS,
      }))
    }
  }
}

function fixture() {
  const session = {
    id: 'chat', agent_id: 'bot', title: '多端同步方案', status: 'idle', revision: 1, created_at: instant(0),
    updated_at: instant(0), model_available: true, profile_id: 'model', selection: { id: 'model' },
    pending: [], approvals: [], source: 'web', computer_id: 'mac',
  }
  const remote = { ...session, id: 'prior', title: '第一轮同步验收', archived: true }
  const user = (id, sequence, text, metadata, session_id = 'chat') => ({
    id, input_id: 'input-' + id, kind: 'message', session_id, time: instant(sequence), sequence,
    message: { role: 'user', content: [{ type: 'text', text }], metadata },
  })
  const entries = [user('entry', 100, '两边写的东西都得保留。', { work_refs: ['w_2', 'w_3'] })]
  const older = user('older', 1, '先从没有网络时的本地写入开始。')
  // Reuse the same entry key in another conversation. Looking up just the
  // entry ID would land on the wrong message in the current transcript.
  const prior = user('entry', 1, '验收时确认手机和电脑的修改都还在。', undefined, 'prior')
  const tail = Array.from({ length: 24 }, (_, i) => user('sample-' + i, i + 101, '第 ' + (i + 1) + ' 组同步样本，保留修改前的版本。'))
  tail[0].message = { role: 'assistant', content: [{ type: 'text', text: '验证结果：按时间戳合并会丢失离线修改。' }] }
  const bootstrap = {
    work_graph: true, sessions: [session, remote], agents: [{ id: 'bot', name: 'Astral', allowed_computers: ['mac'], default_model_id: 'model' }],
    models: [{ id: 'model', name: 'Demo', model_id: 'demo', available: true }], computers: [{ id: 'mac', name: 'Mac', online: true }],
    preferences: { language: 'zh', theme: 'light', running_input: 'follow_up' },
    timezone: { name: 'UTC', browser_compatible: true }, schedules: [], auth: {}, host: {}, network: {}, onboarding: { completed: true },
  }
  const snapshot = { view: session, history: { entries }, trace: { entries: [] }, epoch: 'e', subagent_activity: [], subagent_activity_cursor: '0' }
  const refs = [[], ['w_0'], ['w_0'], ['w_0'], ['w_2', 'w_3', 'u_1'], ['w_4', 'u_1'], ['w_1', 'w_5']]
  let nodes = ['多端同步', '本地离线写入', '按时间戳合并', '断网重连测试', '复现双端编辑丢字', '保留冲突副本', '双端回归测试'].map((title, i) => ({
    id: 'w_' + i, title, session_id: 'chat', entry_id: 'entry', revision: i + 1, version: 1, created_at: instant(i),
    updated_at: instant(i), observed_at: instant(i), refs: refs[i], status: i === 6 ? 'running' : '',
  }))
  nodes[1].entry_id = older.id
  nodes[2].note = '两台设备分别修改同一段文字后，最后一次同步会覆盖先前的改动。'
  nodes[6].session_id = prior.session_id
  const sources = [
    { kind: 'user', id: 'u_1', refs: ['w_2', 'w_3'], session_id: 'chat', created_at: instant(3.5), observed_at: instant(3.5), entry_id: 'entry' },
    { kind: 'user', id: 'u_2', refs: ['w_2'], session_id: 'prior', created_at: instant(3.5), observed_at: instant(3.5), entry_id: 'entry' },
  ]
  let revision = 7
  const calls = { lateReport: false, username: 'test', reads: 0, posts: [], edits: [], queries: [], timelines: [], large: false }
  async function handle(route) {
    const request = route.request()
    const url = new URL(request.url())
    const q = url.searchParams
    const path = url.pathname
    if (url.origin !== 'https://fixture.test') return route.abort()
    let json = {}
    if (path === '/auth/status') json = { authenticated: true, desktop: true, username: calls.username }
    else if (path.endsWith('/bootstrap')) json = bootstrap
    else if (path.endsWith('/schedules') || path.endsWith('/wake-endpoints')) json = []
    else if (path.endsWith('/computers')) json = bootstrap.computers
    else if (path.endsWith('/sessions')) json = bootstrap.sessions
    else if (path === '/api/v1/sessions/chat') json = session
    else if (path === '/api/v1/sessions/prior') json = remote
    else if (path.endsWith('/timeline')) {
      calls.timelines.push(url)
      const anchor = path.endsWith('/prior/timeline') ? prior : q.get('around_entry') === older.id ? older : entries[0]
      json = { entries: [anchor], head_id: anchor.id }
    } else if (path.endsWith('/work-graph')) {
      if (request.method() === 'POST') {
        const b = request.postDataJSON()
        calls.edits.push(b)
        assert.ok(['delete', 'restore', 'purge', 'clear'].includes(b.op), b.op)
        if (b.op === 'clear') assert.equal(b.if_revision, revision)
        else assert.ok(b.ids.length)
        revision++
        if (b.op === 'purge') nodes = nodes.filter(n => !b.ids.includes(n.id))
        else nodes = nodes.map(n => b.op === 'clear' || b.ids.includes(n.id) ? {
          ...n, revision, version: n.version + 1, updated_at: instant(revision), deleted_at: b.op === 'restore' ? undefined : instant(revision),
        } : n)
      }
      calls.reads++
      calls.queries.push(q)
      if (calls.large) {
        const offset = q.has('cursor') ? 150 : 0
        const rows = q.has('since') ? [] : sample(150, 'merges', offset).map((p, i) => ({
          ...p, title: '工作 ' + (offset + i), session_id: 'chat', revision: 1000 - offset - i, version: 1,
          created_at: instant(i), observed_at: instant(i), updated_at: instant(i),
        }))
        return route.fulfill({ json: { nodes: rows, revision: 1000, sources: [], next_cursor: offset ? undefined : 'second' } })
      }
      const filter = q.get('filter')
      assert.ok([null, 'active', 'all', 'trash'].includes(filter))
      const rows = nodes.filter(n => (q.has('since') || (filter === 'trash' ? n.deleted_at : !n.deleted_at))
        && (!q.has('session_id') || n.session_id === q.get('session_id'))
        && (!q.has('since') || n.revision > Number(q.get('since')))
        && (!q.has('ids') || q.get('ids').split(',').includes(n.id))
        && (!q.has('q') || n.title.includes(q.get('q'))))
      const late = { kind: 'report', id: 'r_1', work_id: 'w_2', session_id: 'chat', entry_id: tail[0].id, created_at: instant(3), observed_at: instant(8) }
      json = { nodes: rows, sources: calls.lateReport ? [...sources, late] : sources,
        source_version: calls.lateReport ? '2' : '1', revision }
    } else if (path.endsWith('/inputs')) {
      calls.posts.push(request.postDataJSON())
      json = { session_id: 'chat', input_id: calls.posts.at(-1).id }
    } else if (!path.startsWith('/api/')) {
      const file = resolve(dist, path.startsWith('/sessions/') ? 'index.html' : '.' + path)
      if (!file.startsWith(dist + sep)) return route.abort()
      try { return await route.fulfill({ path: file }) } catch { return route.abort() }
    }
    return route.fulfill({ json })
  }
  return { snapshot, tail, bootstrap, calls, handle }
}

async function verify() {
  readFileSync(resolve(dist, 'index.html'))
  const browser = await chromium.launch({ channel: 'chrome', headless: true })
  const page = await browser.newPage({ viewport: { width: 1540, height: 960 }, reducedMotion: 'reduce', serviceWorkers: 'block' })
  const { snapshot, tail, bootstrap, calls, handle } = fixture()
  const failures = []
  page.setDefaultTimeout(5000)
  page.on('pageerror', e => failures.push(e.message))
  page.on('console', m => { if (m.type() === 'warning' && m.text().includes('intlify')) failures.push(m.text()) })
  await page.addInitScript(data => {
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super()
        if (!url.includes('/sessions/')) return
        const id = url.split('/sessions/')[1].split('/')[0]
        const current = data.snapshot
        if (id !== current.view.id) return
        // Keep the small, fixed transcript for the independent layout benchmark.
        if (window.location.search === '?navigation' && current.history.entries.length === 1) current.history.entries.push(...data.tail)
        setTimeout(() => this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(current) })), 20)
      }
      close() {}
    }
  }, { snapshot, tail })
  await page.route('**/*', handle)
  const screenshot = async name => {
    await page.screenshot({ path: resolve(output, name + '.png') })
    if (['split', 'selected', 'hover', 'context'].includes(name)) {
      const clip = await page.locator('.context-surface').boundingBox()
      await page.screenshot({ clip, path: resolve(output, name + '-panel.png') })
    }
  }
  const button = name => page.getByRole('button', { name, exact: true }).first()
  const node = name => page.locator('.work-node').filter({ hasText: name })
  const composer = page.locator('.chat-main .composer-form textarea')
  const reading = page.locator('.chat-main .work-reading')
  const scroll = page.locator('.chat-main .transcript-scroll:visible')
  async function highlighted(text) {
    const row = page.locator('.chat-main .work-highlight').filter({ hasText: text })
    await row.waitFor()
    await page.waitForFunction(expected => {
      const target = [...document.querySelectorAll('.chat-main .work-highlight')].find(node => node.textContent.includes(expected))
      if (!target) return false
      const bounds = target.closest('.transcript-scroll')?.getBoundingClientRect()
      const rect = target.getBoundingClientRect()
      return bounds && rect.height > 0 && rect.top >= bounds.top && rect.bottom <= bounds.bottom
    }, text)
    assert.equal(await page.getByRole('dialog').count(), 0)
    assert.equal(new URL(page.url()).pathname, '/sessions/chat')
  }
  async function latest() {
    await page.locator('.chat-main .scroll-bottom').click()
    await atBottom()
  }
  async function atBottom() {
    await page.waitForFunction(() => {
      const el = [...document.querySelectorAll('.chat-main .transcript-scroll')].find(node => node.clientHeight)
      return el && el.scrollHeight > el.clientHeight + 500 && Math.abs(el.scrollHeight - el.scrollTop - el.clientHeight) < 2
    })
  }
  async function verifyWindow(sessionID, entryID, text, draft, name) {
    await reading.waitFor()
    await highlighted(text)
    assert.equal(await composer.isVisible(), false)
    const { pathname, searchParams } = calls.timelines.at(-1)
    assert.equal(pathname, '/api/v1/sessions/' + sessionID + '/timeline')
    assert.equal(searchParams.get('around_entry'), entryID)
    assert.equal(searchParams.get('trace'), 'true')
    assert.equal(searchParams.has('cursor'), false)
    await screenshot(name)
    await reading.getByRole('button').click()
    await reading.waitFor({ state: 'detached' })
    await atBottom()
    assert.equal(await composer.inputValue(), draft)
    assert.equal(calls.posts.length, 1)
  }
  const canvas = page.locator('.work-canvas')
  const selected = page.locator('.work-bar .work-selected')
  const pressed = page.locator('.work-node[aria-pressed=true]')
  async function verifyCanvasGestures() {
    const view = await canvas.boundingBox()
    const plane = canvas.locator('.work-plane')
    const camera = () => plane.evaluate(async el => {
      // Even reduced motion has a short transition in the shared theme.
      await Promise.all(el.getAnimations().map(animation => animation.finished))
      const transform = new DOMMatrix(getComputedStyle(el).transform)
      return [transform.e, transform.f, transform.a]
    })
    const before = await camera()
    const drag = async (x, y, dx, dy) => {
      await page.mouse.move(x, y)
      await page.mouse.down()
      await page.mouse.move(x + dx, y + dy, { steps: 5 })
      await page.mouse.up()
      assert.equal(await selected.count(), 0)
      assert.equal(await canvas.locator('.work-box').count(), 0)
    }
    await drag(view.x + 40, view.y + 65, 62, 43)
    const moved = await camera()
    assert.ok(Math.abs(moved[0] - before[0] - 62) < 1 && Math.abs(moved[1] - before[1] - 43) < 1,
      JSON.stringify({ before, moved, view }))
    const card = await node('按时间戳合并').boundingBox()
    await drag(card.x + card.width / 2, card.y + card.height / 2, -62, -43)
    assert.deepEqual(await camera(), before, 'Dragging from a node should pan without selecting')
    await page.mouse.move(view.x + 40, view.y + 65)
    await page.mouse.wheel(34, 47)
    await page.waitForFunction(start => {
      const matrix = new DOMMatrix(getComputedStyle(document.querySelector('.work-plane')).transform)
      return Math.abs(matrix.e - start[0]) > 1 && Math.abs(matrix.f - start[1]) > 1
    }, before)
    const scrolled = await camera()
    assert.ok(Math.abs(scrolled[0] - before[0] + 34) < 1 && Math.abs(scrolled[1] - before[1] + 47) < 1 && scrolled[2] === before[2])
    await canvas.dispatchEvent('wheel', { deltaY: -60, ctrlKey: true, clientX: view.x + 40, clientY: view.y + 65 })
    assert.ok((await camera())[2] > before[2], 'Pinch zoom should leave the graph interactive')
    await canvas.press('0')
    assert.deepEqual(await camera(), before)
  }
  async function checkSelection(count, bounds) {
    await pressed.first().waitFor()
    assert.equal(await pressed.count(), count)
    assert.deepEqual(await canvas.boundingBox(), bounds, 'A selection must not resize or move the canvas')
    assert.equal(await page.locator('.work-bar').getByRole('button', { name: /^(搜索工作|图谱操作)$/ }).count(), 2)
    assert.ok(await canvas.locator('.work-node').evaluateAll(nodes => nodes.length === 7 && nodes.every(node => {
      const { x, y, width, height } = node.getBoundingClientRect()
      return node.contains(document.elementFromPoint(x + width / 2, y + height / 2))
    })), 'Every node should remain directly clickable')
    assert.equal(await page.locator('.work-detail,.work-single,.work-chip').count(), 0)
    assert.equal(await selected.count(), 0)
    assert.equal(await page.locator('.work-bar').getByRole('button', { name: /查看原文|引用到聊天|删除|关联原文/ }).count(), 0)
  }
  async function contextAction(target, name) {
    await target.click({ button: 'right' })
    await page.getByRole('menuitem', { name, exact: true }).click()
  }
  async function clearSelection() {
    await canvas.press('Escape')
    await pressed.first().waitFor({ state: 'hidden' })
    assert.equal(await pressed.count(), 0)
  }
  async function sparseCanvas(title) {
    if (title) await page.waitForFunction(expected => {
      const nodes = document.querySelectorAll('.work-canvas .work-node')
      return nodes.length === 1 && nodes[0].textContent.includes(expected)
    }, title)
    else await page.locator('.work-empty').waitFor()
    await canvas.waitFor()
    assert.equal(await canvas.locator('.work-node').count(), title ? 1 : 0)
    assert.equal(await page.locator('.work-selected,.work-detail,.work-single,.work-chip').count(), 0)
    assert.equal(await pressed.count(), 0)
    const bounds = await canvas.boundingBox()
    const plane = canvas.locator('.work-plane')
    const transform = await plane.getAttribute('style')
    const start = title ? await node(title).boundingBox() : bounds
    const x = start.x + start.width / 2
    const y = start.y + start.height / 2
    await page.mouse.move(x, y)
    await page.mouse.down()
    await page.mouse.move(x + 28, y + 32, { steps: 5 })
    await page.mouse.up()
    assert.notEqual(await plane.getAttribute('style'), transform, 'Even an empty or one-item graph should pan')
    assert.equal(await selected.count(), 0)
    return bounds
  }
  async function openTrash() {
    await button('图谱操作').click()
    await page.getByRole('menuitem', { name: '回收站' }).click()
    await button('返回图谱').waitFor()
    assert.equal(await button('图谱操作').count(), 0)
  }
  try {
    await page.goto('https://fixture.test/sessions/chat?navigation', { waitUntil: 'networkidle' })
    await atBottom()
    assert.ok(await scroll.evaluate(el => el.scrollTop > 500))
    assert.equal(calls.reads, 0)
    await button('工作图谱').click()
    await node('按时间戳合并').waitFor()
    await canvas.click({ trial: true })
    await node('复现双端编辑丢字').hover()
    await page.waitForTimeout(300)
    assert.equal(await page.locator('.work-tip,.work-period').count(), 0, 'No hover card for a complete title without a note')
    await page.mouse.move(20, 120)
    await screenshot('split')
    await node('按时间戳合并').hover()
    const tip = canvas.getByRole('tooltip')
    await tip.waitFor()
    await tip.locator('span').waitFor()
    assert.match(await tip.innerText(), /两台设备/)
    assert.doesNotMatch(await tip.innerText(), /2026|10:00|多端同步方案/)
    await screenshot('hover')
    await page.mouse.move(20, 120)
    await tip.waitFor({ state: 'hidden' })
    await verifyCanvasGestures()
    assert.equal(calls.queries[0].get('filter'), 'active')
    assert.equal(calls.queries[0].has('session_id'), false)
    assert.equal(await page.locator('.work-bar [role=combobox],.work-controls,.work-playback').count(), 0)
    assert.equal(await page.locator('.work-node').count(), 7)
    assert.equal(await node('用户消息').count(), 0)
    await button('图谱操作').click()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['回收站', '导出图谱', '清空图谱'])
    await page.keyboard.press('Escape')
    await page.getByRole('menu').waitFor({ state: 'hidden' })
    const splitBounds = await canvas.boundingBox()
    const left = await node('按时间戳合并').boundingBox()
    const right = await node('断网重连测试').boundingBox()
    await page.mouse.move(left.x - 4, left.y - 4)
    await page.keyboard.down('Shift')
    await page.mouse.down()
    await page.mouse.move(right.x + right.width + 4, right.y + right.height + 4, { steps: 6 })
    await page.locator('.work-box').waitFor()
    await page.mouse.up()
    await page.keyboard.up('Shift')
    await checkSelection(2, splitBounds)
    await page.keyboard.press('Escape')
    await pressed.first().waitFor({ state: 'hidden' })
    assert.equal(await pressed.count(), 0)
    await node('按时间戳合并').click()
    await checkSelection(1, splitBounds)
    assert.equal(await node('按时间戳合并').getAttribute('aria-pressed'), 'true')
    await screenshot('selected')
    await node('按时间戳合并').press('Shift+F10')
    await page.getByRole('menuitem', { name: '查看原文' }).waitFor()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['引用到聊天', '查看原文', '删除'])
    await screenshot('context')
    await page.keyboard.press('Escape')
    await page.getByRole('menu').waitFor({ state: 'hidden' })
    calls.lateReport = true
    await page.waitForFunction(() => document.querySelector('.work-node[aria-pressed=true]'))
    assert.equal(calls.timelines.length, 0, 'Selection and menus should not read any raw messages')
    await button('全屏').click()
    await page.locator('.work-graph-full').waitFor()
    await node('断网重连测试').click({ trial: true })
    const fullBounds = await canvas.boundingBox()
    await node('断网重连测试').click({ modifiers: ['Shift'] })
    await checkSelection(2, fullBounds)
    await contextAction(node('断网重连测试'), '引用到聊天')
    await screenshot('full')
    assert.equal(await page.locator('.work-chip').count(), 2)
    await page.locator('.work-chip').first().locator('button').last().click()
    await page.locator('.composer-form textarea').fill('先测试，不要改代码')
    await page.locator('.composer-form textarea').press('Enter')
    await page.waitForFunction(() => !document.querySelector('.work-chip'))
    assert.deepEqual(calls.posts.at(-1).work_refs, ['w_3'])
    assert.equal(calls.posts.at(-1).mode, 'follow_up')
    await clearSelection()
    await node('按时间戳合并').click({ button: 'right' })
    await page.getByRole('menuitem', { name: '查看原文' }).waitFor()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['引用到聊天', '查看原文', '删除'])
    await page.getByRole('menuitem', { name: '查看原文' }).click()
    await highlighted('两边写的东西都得保留。')
    assert.equal(await page.locator('.work-graph-full').count(), 0)
    assert.equal(await reading.count(), 0)
    assert.equal(calls.timelines.length, 0, 'An already loaded message should scroll in place')
    await screenshot('source')
    await latest()
    await clearSelection()

    const draft = '重跑旧用例前先核对原始笔记'
    await composer.fill(draft)
    await node('本地离线写入').click()
    await checkSelection(1, splitBounds)
    await contextAction(node('本地离线写入'), '查看原文')
    await verifyWindow('chat', 'older', '先从没有网络时的本地写入开始。', draft, 'source-older')
    await clearSelection()

    await node('双端回归测试').click()
    await contextAction(node('双端回归测试'), '查看原文')
    await verifyWindow('prior', 'entry', '验收时确认手机和电脑的修改都还在。', draft, 'source-cross-session')
    await clearSelection()
    await node('按时间戳合并').click()
    await contextAction(node('双端回归测试'), '查看原文')
    await highlighted('验收时确认手机和电脑的修改都还在。')
    await contextAction(node('按时间戳合并'), '引用到聊天')
    await reading.waitFor({ state: 'detached' })
    assert.equal(await composer.inputValue(), draft)
    assert.equal(await page.locator('.work-chip').count(), 1)
    await page.locator('.work-chip button').last().click()
    await clearSelection()
    await composer.fill('')
    await node('按时间戳合并').click()
    await node('断网重连测试').click({ modifiers: ['Shift'] })
    await contextAction(node('按时间戳合并'), '删除')
    await button('移入回收站').click()
    await node('按时间戳合并').waitFor({ state: 'detached' })
    assert.equal(calls.edits.at(-1).op, 'delete')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2', 'w_3'])
    await node('复现双端编辑丢字').waitFor()
    await button('搜索工作').click()
    await page.locator('.work-bar input').fill('按时间戳合并')
    await sparseCanvas()
    assert.ok(calls.queries.some(q => q.get('q') === '按时间戳合并' && q.get('filter') === 'active'))
    await screenshot('empty')
    await page.keyboard.press('Escape')
    await page.locator('.work-bar input').waitFor({ state: 'hidden' })
    await openTrash()
    await node('按时间戳合并').click()
    await node('断网重连测试').click({ modifiers: ['Shift'] })
    assert.equal(await pressed.count(), 2)
    await node('按时间戳合并').click({ button: 'right' })
    assert.equal(await page.getByRole('menuitem', { name: /查看原文|引用到聊天/ }).count(), 0)
    await page.getByRole('menuitem', { name: '恢复' }).click()
    await page.locator('.work-empty').waitFor()
    assert.equal(calls.edits.at(-1).op, 'restore')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2', 'w_3'])
    await button('返回图谱').click()
    await node('断网重连测试').waitFor()
    await button('搜索工作').click()
    await page.locator('.work-bar input').fill('按时间戳合并')
    const singleBounds = await sparseCanvas('按时间戳合并')
    await screenshot('single')
    await node('按时间戳合并').click()
    await pressed.waitFor()
    assert.deepEqual(await canvas.boundingBox(), singleBounds)
    assert.equal(await page.locator('.work-bar input').inputValue(), '按时间戳合并')
    await page.keyboard.press('Escape')
    assert.equal(await page.locator('.work-bar input').inputValue(), '按时间戳合并')
    await node('按时间戳合并').click()
    await canvas.click({ position: { x: 34, y: 55 } })
    await pressed.first().waitFor({ state: 'hidden' })
    assert.equal(await page.locator('.work-bar input').inputValue(), '按时间戳合并')
    await page.keyboard.press('Escape')
    await node('断网重连测试').waitFor()
    await button('图谱操作').click()
    const download = page.waitForEvent('download')
    await page.getByRole('menuitem', { name: '导出图谱' }).click()
    const exported = JSON.parse(readFileSync(await (await download).path(), 'utf8'))
    assert.equal(exported.agent_id, 'bot')
    assert.equal(exported.pages[0].nodes.length, 7)
    await button('图谱操作').click()
    await page.getByRole('menuitem', { name: '清空图谱' }).click()
    await page.locator('.confirm-popover').waitFor()
    await screenshot('clear-confirm')
    await button('取消').click()
    assert.equal(calls.edits.at(-1).op, 'restore')
    await node('多端同步').click({ button: 'right' })
    await page.getByRole('menuitem', { name: '删除' }).click()
    await button('移入回收站').click()
    await node('多端同步').waitFor({ state: 'detached' })
    await node('按时间戳合并').waitFor()
    await openTrash()
    await sparseCanvas('多端同步')
    await node('多端同步').click({ button: 'right' })
    await page.getByRole('menuitem', { name: '永久删除' }).waitFor()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['恢复', '永久删除'])
    await page.getByRole('menuitem', { name: '永久删除' }).click()
    await page.locator('.confirm-popover').waitFor()
    await screenshot('purge-confirm')
    await button('取消').click()
    assert.equal(calls.edits.at(-1).op, 'delete')
    await contextAction(node('多端同步'), '永久删除')
    await page.locator('.confirm-popover').getByRole('button', { name: '永久删除' }).click()
    await page.locator('.work-empty').waitFor()
    assert.equal(calls.edits.at(-1).op, 'purge')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_0'])
    await button('返回图谱').click()
    await node('断网重连测试').waitFor()
    assert.equal(await node('多端同步').count(), 0)
    await page.locator('.sidebar-toggle').click()
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.context-surface.surface-overlay').waitFor()
    await button('搜索工作').click()
    await page.locator('.work-bar input').fill('按时间戳合并')
    await sparseCanvas('按时间戳合并')
    await node('按时间戳合并').click()
    await pressed.waitFor()
    const touch = await page.context().newCDPSession(page)
    const target = await pressed.boundingBox()
    await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: target.x + 12, y: target.y + 12 }] })
    await page.getByRole('menuitem', { name: '查看原文' }).waitFor()
    await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await screenshot('mobile')
    const mobileMenu = await page.getByRole('menu').boundingBox()
    assert.ok(mobileMenu.y >= target.y + target.height || mobileMenu.y + mobileMenu.height <= target.y)
    const original = await page.getByRole('menuitem', { name: '查看原文' }).boundingBox()
    await touch.send('Input.dispatchTouchEvent', { type: 'touchStart', touchPoints: [{ x: original.x + original.width / 2, y: original.y + original.height / 2 }] })
    await touch.send('Input.dispatchTouchEvent', { type: 'touchEnd', touchPoints: [] })
    await touch.detach()
    await highlighted('两边写的东西都得保留。')
    await page.locator('.work-graph').waitFor({ state: 'hidden' })
    await screenshot('source-mobile')
    await page.setViewportSize({ width: 1540, height: 960 })
    await page.locator('.sidebar-toggle').click()
    const firstTurn = page.locator('.turn-user').filter({ hasText: '两边写的东西都得保留。' })
    await firstTurn.locator('.message-actions').hover()
    await firstTurn.getByRole('button', { name: '在图中查看' }).click()
    await button('返回图谱').waitFor()
    await page.locator('.work-node').first().waitFor()
    assert.equal(calls.queries.at(-1).get('entry_id'), 'entry')
    await button('返回图谱').click()
    await node('双端回归测试').waitFor()
    await button('图谱操作').click()
    await page.getByRole('menuitem', { name: '清空图谱' }).click()
    await page.locator('.confirm-popover').getByRole('button', { name: '清空图谱' }).click()
    await sparseCanvas()
    assert.equal(calls.edits.at(-1).op, 'clear')
    await openTrash()
    await button('搜索工作').click()
    await page.locator('.work-bar input').fill('按时间戳合并')
    await sparseCanvas('按时间戳合并')
    await node('按时间戳合并').click()
    await contextAction(node('按时间戳合并'), '恢复')
    await page.locator('.work-empty').waitFor()
    await button('返回图谱').click()
    await sparseCanvas('按时间戳合并')
    await screenshot('one-work')
    const readsBeforeSearch = calls.queries.filter(q => !q.has('since')).length
    const position = await canvas.locator('.work-plane').getAttribute('style')
    await button('搜索工作').click()
    await page.locator('.work-bar input').waitFor()
    assert.equal(await canvas.locator('.work-plane').getAttribute('style'), position)
    assert.equal(calls.queries.filter(q => !q.has('since')).length, readsBeforeSearch)
    await button('关闭右侧栏').click()
    calls.large = true
    bootstrap.preferences.language = 'en'
    await page.goto('https://fixture.test/sessions/chat', { waitUntil: 'networkidle' })
    const client = await page.context().newCDPSession(page)
    await client.send('Performance.enable')
    async function measure() {
      await client.send('HeapProfiler.collectGarbage')
      const { metrics } = await client.send('Performance.getMetrics')
      const value = name => metrics.find(m => m.name === name)?.value
      return { live_kib: Math.round(value('JSHeapUsedSize') / 1024), nodes: value('Nodes'), task_ms: Math.round(value('TaskDuration') * 1000) }
    }
    const baseline = await measure()
    const cycles = []
    for (let i = 0; i < Number(process.env.WORK_GRAPH_CYCLES || 20); i++) {
      const start = performance.now()
      await button('Work graph').click()
      await node('工作 149').waitFor()
      const first = performance.now() - start
      const count = await page.locator('.work-node').count()
      assert.ok(count > 0 && count < 150)
      assert.equal(page.workers().length, 1)
      if (i === 0) await screenshot('large')
      await button('Next').click()
      await node('工作 299').waitFor()
      await button('Close side panel').click()
      await page.locator('.work-node').first().waitFor({ state: 'detached' })
      await page.waitForTimeout(60)
      assert.equal(page.workers().length, 0)
      cycles.push({ first_ms: Math.round(first), count, ...await measure() })
    }
    const reads = calls.reads
    await page.waitForTimeout(2200)
    assert.equal(calls.reads, reads)
    assert.equal(calls.posts.length, 1)
    if (process.argv.includes('--heap-check')) {
      // This browser contains only synthetic data. Inspect strings in memory,
      // discarding the snapshot immediately without saving a heap dump.
      const chunks = []
      const collect = ({ chunk }) => chunks.push(chunk)
      client.on('HeapProfiler.addHeapSnapshotChunk', collect)
      await client.send('HeapProfiler.takeHeapSnapshot')
      client.off('HeapProfiler.addHeapSnapshotChunk', collect)
      const { snapshot, nodes, strings } = JSON.parse(chunks.join(''))
      let retained = 0
      for (let i = 0; i < nodes.length; i += snapshot.meta.node_fields.length) {
        if (snapshot.meta.node_types[0][nodes[i]] === 'string' && /^工作 [0-9]+$/.test(strings[nodes[i + 1]])) retained++
      }
      assert.equal(retained, 0, 'Closed graph retained a page of titles')
    }
    await button('Work graph').click()
    await node('工作 149').click()
    await contextAction(node('工作 149'), 'Reference in chat')
    await page.locator('.work-chip').waitFor()
    await button('Subagents').click()
    await page.locator('.work-node').first().waitFor({ state: 'detached' })
    await page.waitForTimeout(100)
    assert.equal(page.workers().length, 0)
    assert.equal(await button('Work graph').count(), 0, 'An open graph tab replaces the duplicate shortcut')
    await page.getByRole('tab', { name: 'Work graph' }).click()
    await node('工作 149').waitFor()
    calls.username = 'second-owner'
    bootstrap.work_graph = false
    await page.evaluate(() => window.dispatchEvent(new Event('focus')))
    await page.locator('.work-graph').waitFor({ state: 'detached' })
    await page.waitForTimeout(300)
    assert.equal(await page.locator('.work-chip').count(), 0)
    assert.equal(await button('Work graph').count(), 0)
    assert.equal(page.workers().length, 0)
    assert.deepEqual(failures, [])
    console.log(JSON.stringify({ chrome: browser.version(), baseline, cycles, output }))
  } catch (e) {
    await screenshot('error')
    console.error(failures)
    throw e
  } finally { await browser.close() }
}

if (process.argv.includes('--bench')) benchmark()
await verify()
