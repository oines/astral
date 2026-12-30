// Run after building apps/web. All browser requests are intercepted, including
// documents and Worker scripts. This never opens a user workspace or calls a Bot.
/* global EventTarget, MessageEvent, window, document, Event, WheelEvent, performance, DOMMatrix, getComputedStyle */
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
const conflictNote = `两台设备都离线时，只用最后保存的时间判断新旧，会把其中一端的改动覆盖掉。

保留两份内容
如果手机改了标题，电脑改了正文，可以直接合并。两端改到同一句时，同时保留两个版本，让用户选取需要的内容。

验证时还要考虑设备时钟不同步，以及网络中断后同一条编辑被重复提交的情况。`
const shortcutNote = `**键盘导航**应在所有设备上保留。

- 用 \`Tab\` 在操作之间移动
- 用 \`Esc\` 退出编辑

[完整快捷键表](https://example.org/shortcuts)

| 操作 | macOS | Windows | Linux | iPadOS | ChromeOS | 浏览器 |
| --- | --- | --- | --- | --- | --- | --- |
| 查找内容 | ⌘ F | Ctrl F | Ctrl F | ⌘ F | Ctrl F | Ctrl F |
| 编辑备注 | ⌘ E | Ctrl E | Ctrl E | ⌘ E | Ctrl E | Ctrl E |

> 进入输入框后，优先使用文本编辑快捷键。

\`\`\`json
{"action": "find", "shortcut": "Ctrl+F"}
\`\`\`

## 验证顺序

1. 测试键盘操作。
2. 切到触屏设备，检查焦点恢复。

![外部图片](https://image.invalid/graph.png)

[失效地址](javascript:void(0))

<iframe src="https://image.invalid/embed"></iframe>`

function sample(count, kind, start = 0) {
  return Array.from({ length: count }, (_, i) => {
    const id = offset => 'w_' + (start + offset)
    const parents = i === 0 || kind === 'independent' ? [] : kind === 'chain' ? [i - 1] : kind === 'fanout' ? [0]
      : i % 4 === 0 ? [i - 1, i - 2, i - 3] : [i - i % 4]
    return { id: id(i), time: i * 1000, refs: parents.map(id) }
  })
}

function benchmark() {
  assert.ok(globalThis.gc, 'Pass --expose-gc for retained heap measurements.')
  for (const kind of ['chain', 'fanout', 'merges', 'independent']) {
    const batch = 150
    const layout = i => {
      const rows = sample(batch, kind, i * batch)
      const result = layoutWork(rows, i % 2 === 0 ? { width: 540, height: 700 } : { width: 1200, height: 800 })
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
  const assignment = user('assignment', 4, '', { source: 'parent', work_id: 'w_4', display_text: '请在手机和电脑上分别编辑同一段文字，检查同步后有没有丢字。' }, 'child')
  assignment.message.context_kind = 'astral.subagent_instruction'
  const tail = Array.from({ length: 24 }, (_, i) => user('sample-' + i, i + 101, '第 ' + (i + 1) + ' 组同步样本，保留修改前的版本。'))
  tail[0].message = { role: 'assistant', content: [{ type: 'text', text: '验证结果：按时间戳合并会丢失离线修改。' }] }
  const bootstrap = {
    work_graph: true, sessions: [session, remote], agents: [{ id: 'bot', revision: 1, name: 'Astral', allowed_computers: ['mac'], default_model_id: 'model' }],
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
  nodes[4].child_session_id = assignment.session_id
  nodes[4].input_id = assignment.input_id
  nodes[6].session_id = prior.session_id
  const sources = [
    { kind: 'delegation', id: 'e_1', work_id: 'w_4', session_id: assignment.session_id, entry_id: assignment.id, input_id: assignment.input_id, created_at: instant(4), observed_at: instant(4) },
    { kind: 'user', id: 'u_1', refs: ['w_2', 'w_3'], session_id: 'chat', created_at: instant(3.5), observed_at: instant(3.5), entry_id: 'entry' },
    { kind: 'user', id: 'u_2', refs: ['w_2'], session_id: 'prior', created_at: instant(3.5), observed_at: instant(3.5), entry_id: 'entry' },
  ]
  let revision = 7
  const purged = []
  const calls = { lateReport: false, username: 'test', reads: 0, posts: [], edits: [], queries: [], timelines: [], large: false, topics: false }
  async function handle(route) {
    const request = route.request()
    const url = new URL(request.url())
    const q = url.searchParams
    const path = url.pathname
    if (url.origin !== 'https://fixture.test') return route.abort()
    let json = {}
    if (path === '/auth/status') json = { authenticated: true, desktop: true, username: calls.username }
    else if (path.endsWith('/bootstrap')) json = bootstrap
    else if (path === '/api/v1/agents' && request.method() === 'POST') {
      const value = request.postDataJSON()
      if (calls.failSetting) return route.fulfill({ status: 409, json: { code: 'conflict', message: 'Setting changed' } })
      json = { ...value, revision: value.revision + 1 }
      if (!json.work_graph_disabled) delete json.work_graph_disabled
      bootstrap.agents[0] = json
    } else if (path === '/api/v1/agents') json = bootstrap.agents
    else if (path.endsWith('/search-providers')) json = []
    else if (path.endsWith('-tokens')) json = { tokens: [] }
    else if (path.endsWith('/schedules') || path.endsWith('/wake-endpoints')) json = []
    else if (path.endsWith('/computers')) json = bootstrap.computers
    else if (path.endsWith('/sessions')) json = bootstrap.sessions
    else if (path === '/api/v1/sessions/chat') json = session
    else if (path === '/api/v1/sessions/prior') json = remote
    else if (path.endsWith('/timeline')) {
      calls.timelines.push(url)
      const anchor = path.endsWith('/child/timeline') ? assignment
        : path.endsWith('/prior/timeline') ? prior : q.get('around_entry') === older.id ? older : entries[0]
      json = { entries: [anchor], head_id: anchor.id }
    } else if (path.endsWith('/work-graph')) {
      if (request.method() === 'POST') {
        const b = request.postDataJSON()
        calls.edits.push(b)
        assert.ok(['delete', 'restore', 'purge', 'clear', 'empty_trash'].includes(b.op), b.op)
        if (b.op === 'clear' || b.op === 'empty_trash') {
          assert.equal(b.if_revision, revision)
          assert.equal(b.ids, undefined)
        } else {
          assert.ok(b.ids.length)
          assert.equal(b.if_revision, undefined)
        }
        const batch = revision + 1
        const ids = b.ids || nodes.filter(n => !!n.deleted_at === (b.op === 'empty_trash')).map(n => n.id)
        if (b.op === 'purge' || b.op === 'empty_trash') {
          for (const id of ids) purged.push({ id, action: 'purge', revision: ++revision })
          nodes = nodes.filter(n => !ids.includes(n.id))
        } else nodes = nodes.map(n => ids.includes(n.id) ? {
          ...n, action: b.op, revision: ++revision, version: n.version + 1, updated_at: instant(batch),
          deleted_at: b.op === 'restore' ? undefined : instant(batch), delete_batch: b.op === 'restore' ? undefined : batch,
        } : n)
        return route.fulfill({ json: { revision, affected_ids: ids, nodes: [], sources: [] } })
      }
      calls.reads++
      calls.queries.push(q)
      if (calls.adaptive) {
        const ids = q.get('ids')?.split(',')
        const rows = calls.adaptive.filter(n => n.revision > Number(q.get('since')) && (!ids || ids.includes(n.id)))
        return route.fulfill({ json: { nodes: rows, revision: calls.adaptive.length, sources: [] } })
      }
      if (calls.atlas) {
        const titles = ['移动端体验', '草稿恢复', '发布验证', '快捷操作', '数据同步', '文档改版', '导出功能', '交互评审', '应用性能']
        const refs = [[], [0], [0], [0], [0], [1, 2, 3, 4], [5, 1]]
        const rows = titles.flatMap((title, r) => refs.map((parents, i) => {
          const id = n => 'w_' + (100 + r * 10 + n)
          const n = r * 10 + i
          return { id: id(i), title: i ? title + ' ' + i : title, session_id: 'chat', revision: 100 + n, version: 1, created_at: instant(n),
            updated_at: instant(n), observed_at: instant(n), refs: parents.map(id), status: !r && i === 6 ? 'running' : '',
            note: q.has('view') ? undefined : i === 1 ? '验证离线编辑。\n检查同步结果。' : '移动端需要验证离线编辑和多端同步。' }
        }))
        const ids = q.get('ids')?.split(',')
        return route.fulfill({ json: { nodes: q.has('since') ? [] : rows.filter(n => !ids || ids.includes(n.id)), revision: 200, sources: [] } })
      }
      if (calls.topics) {
        const titles = ['离线写入', '冲突处理', '恢复草稿', '备份与还原', '同步日志', '导入笔记', '搜索体验', '快捷键', '阅读模式', '多设备同步', '编辑体验']
        titles[1] += '：手机和电脑同时离线修改笔记时，怎样保留双方的改动？'
        titles[8] += '：' + '窄屏下保留行距、书签位置和批注范围，跨设备打开时回到上次阅读的位置。'.repeat(4)
        const items = titles.map((title, i) => ({
          id: 'w_' + i, title, session_id: 'chat', entry_id: 'entry', revision: i + 1, version: 1,
          created_at: instant(i), observed_at: instant(i), updated_at: instant(i),
          note: i === 0 ? '本地编辑记录\n' + '重新联网时检查两端的修改。\n'.repeat(24) + '保留最后一份草稿。' : i === 1 ? conflictNote : i === 7 ? shortcutNote : undefined,
          includes: i === 9 ? ['w_0', 'w_1', 'w_2'] : i === 10 ? ['w_2', 'w_7'] : undefined,
        }))
        const rows = q.has('since') ? [] : q.get('anchor') === 'w_9' ? [items[9], ...items.slice(0, 3)] : items
        return route.fulfill({ json: { nodes: rows, revision: 11, sources: [] } })
      }
      if (calls.large) {
        const offset = q.has('cursor') ? 150 : 0
        const trash = q.get('filter') === 'trash'
        const rows = q.has('since') ? [] : sample(150, 'merges', offset).map((p, i) => ({
          ...p, title: '工作 ' + (offset + i), session_id: trash && i < 2 ? 'prior' : 'chat', revision: 1000 - offset - i, version: 1,
          deleted_at: trash ? instant(1000 - offset - i) : undefined,
          status: !trash && offset + i === 0 ? 'running' : '',
          created_at: instant(i), observed_at: instant(i), updated_at: instant(i),
        }))
        return route.fulfill({ json: { nodes: rows, revision: 1000, sources: [], next_cursor: offset || q.has('since') ? undefined : 'second' } })
      }
      const filter = q.get('filter')
      assert.ok([null, 'active', 'all', 'trash'].includes(filter))
      const rows = nodes.filter(n => (q.has('since') || (filter === 'trash' ? n.deleted_at : !n.deleted_at))
        && (!q.has('session_id') || n.session_id === q.get('session_id'))
        && (!q.has('since') || n.revision > Number(q.get('since')))
        && (!q.has('ids') || q.get('ids').split(',').includes(n.id))
        && (!q.has('q') || n.title.includes(q.get('q'))))
      if (q.has('since')) rows.push(...purged.filter(n => n.revision > Number(q.get('since'))))
      const late = { kind: 'report', id: 'r_1', work_id: 'w_2', session_id: 'chat', entry_id: tail[0].id, created_at: instant(3), observed_at: instant(8) }
      if (q.get('view') === 'map') return route.fulfill({ json: {
        nodes: rows.map(n => ({ ...n, entry_id: undefined, note: undefined, input_id: undefined })), revision, sources: [],
      } })
      if (calls.runningChild && q.get('ids') === 'w_4') rows[0] = { ...rows[0], status: 'running' }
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
  page.on('request', request => { if (request.url().startsWith('https://image.invalid/')) failures.push('Graph note loaded a remote resource') })
  page.on('console', m => { if (m.type() === 'warning' && m.text().includes('intlify')) failures.push(m.text()) })
  await page.addInitScript(data => {
    window.childSources = new Set()
    window.EventSource = class extends EventTarget {
      constructor(url) {
        super()
        if (!url.includes('/sessions/')) return
        const id = url.split('/sessions/')[1].split('/')[0]
        const current = data.snapshot
        if (id === 'child') {
          window.childSources.add(this)
          const view = { ...current.view, id, source: 'subagent', subagent_parent_id: 'chat', title: '同步测试', status: 'running', run_id: 'active' }
          const entry = { ...data.tail[0], id: 'live', session_id: id }
          setTimeout(() => this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify({ ...current, view, history: { entries: [entry] } }) })), 20)
          return
        }
        if (id !== current.view.id) return
        // Keep the small, fixed transcript for the independent layout benchmark.
        if (window.location.search === '?navigation' && current.history.entries.length === 1) current.history.entries.push(...data.tail)
        setTimeout(() => this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(current) })), 20)
      }
      close() { window.childSources.delete(this) }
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
  async function verifyAdaptive() {
    const branches = ['应用层市场调研', '市场规模与行业格局', '消费级 AI 与内容创作', '商业模式与单位经济', '认知框架、行业历史与核心问题清单',
      'AI 编程与办公', '垂直行业应用', 'Agent 协议与开发平台', '竞争壁垒与失败案例', '中国市场与海外对比', '上游模型与 Token 成本和价值分配']
    const stages = ['多端同步异常', '复现离线编辑冲突', '检查设备时钟偏差', '比较冲突处理方案', '保留双方修改', '验证弱网同步']
    function project(titles, kind, start = 0) {
      return sample(titles.length, kind, start).map((p, i) => ({
        ...p, title: titles[i], session_id: 'chat', revision: start + i + 1, version: 1, created_at: instant(start + i),
        observed_at: instant(start + i), updated_at: instant(start + i), status: kind === 'fanout' && i ? 'running' : '',
      }))
    }
    const fan = project(branches, 'fanout')
    const chain = project(stages, 'chain', fan.length)
    const join = { ...project(['汇总研究发现'], 'chain', fan.length)[0], refs: fan.slice(1).map(n => n.id) }
    const card = id => canvas.locator(`.work-node[data-work="${id}"]`)
    async function open(rows, width = 540) {
      await page.setViewportSize({ width, height: 804 })
      calls.adaptive = rows
      await page.goto('https://fixture.test/sessions/chat')
      await page.evaluate(() => window.sessionStorage.clear())
      await button('工作图谱').click()
      await card(rows[0].id).waitFor()
      await page.mouse.move(1, 1)
    }
    async function checkCards(name, list) {
      await canvas.screenshot({ path: resolve(output, name + '.png') })
      const view = await canvas.boundingBox()
      const boxes = await canvas.locator('.work-node').evaluateAll(nodes => nodes.map(el => {
        const label = el.querySelector('.work-title')
        const { x, y, width, height } = el.getBoundingClientRect()
        return { id: el.dataset.work, x, y, width, height, clipped: !label.clientWidth || label.scrollHeight > label.clientHeight + 1 || label.scrollWidth > label.clientWidth + 1 }
      }))
      const visible = list.map(n => boxes.find(b => b.id === n.id))
      for (const box of visible) {
        assert.ok(box && !box.clipped && box.width >= 165, `${name} must preserve readable titles: ${JSON.stringify(box)}`)
        assert.ok(box.x >= view.x && box.x + box.width <= view.x + view.width && box.y >= view.y && box.y + box.height <= view.y + view.height,
          `${name} card outside the canvas: ${JSON.stringify(box)}`)
      }
      return visible
    }
    await open([...fan, ...chain, ...project(Array.from({ length: 17 }, (_, i) => '发布验证 ' + i), 'merges', fan.length + chain.length)])
    assert.equal(page.workers().length, 1)
    const view = await canvas.boundingBox()
    assert.equal(view.width, 540)
    assert.equal(view.height, 700)
    const [root, ...children] = await checkCards('parallel', fan)
    assert.ok(children.every((p, i) => p.x > root.x + root.width && p.x === children[0].x && (!i || p.y >= children[i - 1].y + p.height + 8)))
    assert.ok(Math.abs(root.y - (children[0].y + children.at(-1).y) / 2) < 1)
    await canvas.dispatchEvent('wheel', { ctrlKey: true, deltaY: 120, clientX: view.x + 270, clientY: view.y + 350 })
    await canvas.locator('.work-plane.compact').waitFor()
    assert.equal(await canvas.locator('.work-node.running').count(), 10)
    assert.ok(await canvas.locator('.dot .work-node.running').count(), 'Dense labels should give way to activity dots')
    assert.ok(await card('w_0').locator('.work-title').isVisible(), 'The root remains recognizable')
    await canvas.screenshot({ path: resolve(output, 'parallel-compact.png') })
    await canvas.press('Control+0')
    await canvas.locator('.work-mini').waitFor()
    await canvas.screenshot({ path: resolve(output, 'mixed-regions.png') })
    await page.locator('.work-region[data-work="w_11"]').dblclick()
    await card('w_11').waitFor()
    const steps = await checkCards('sequence', chain)
    assert.ok(steps.every((p, i) => p.x === steps[0].x && (!i || p.y > steps[i - 1].y + p.height)))
    await button('关闭右侧栏').click()

    await open(fan, 320)
    const [heading, ...rows] = await checkCards('narrow-tree', fan)
    assert.ok(rows.every((p, i) => p.x > heading.x && p.x === rows[0].x && p.y > (rows[i - 1] || heading).y + p.height))
    assert.equal(await canvas.locator('.work-lines > path').count(), 10)
    await button('关闭右侧栏').click()

    await open(fan)
    const chosen = card('w_4')
    await chosen.click()
    await page.mouse.move(1, 1)
    const origin = await chosen.boundingBox()
    await canvas.dispatchEvent('wheel', { deltaY: 36, deltaX: 8 })
    await page.waitForFunction(origin => {
      const r = document.querySelector('.work-node.selected').getBoundingClientRect()
      return Math.abs(r.x - origin.x + 8) < 1 && Math.abs(r.y - origin.y + 36) < 1
    }, origin)
    const anchor = await chosen.boundingBox()
    calls.adaptive = [...fan, join]
    await card(join.id).waitFor({ state: 'attached' })
    assert.deepEqual(await chosen.boundingBox(), anchor, 'A new join must not move the selected branch')
    assert.equal(await chosen.getAttribute('aria-pressed'), 'true')
    await clearSelection()
    await page.setViewportSize({ width: 1440, height: 940 })
    await button('全屏').click()
    await button('退出全屏').waitFor()
    await canvas.press('Control+0')
    await page.waitForFunction(() => {
      const view = document.querySelector('.work-canvas').getBoundingClientRect()
      const left = document.querySelector('[data-work="w_0"]')?.getBoundingClientRect()
      const right = document.querySelector('[data-work="w_11"]')?.getBoundingClientRect()
      return view.width === window.innerWidth && left && right && Math.abs(left.left + right.right - view.left - view.right) < 2
    })
    const merged = await checkCards('merge', calls.adaptive)
    assert.ok(merged.at(-1).x > merged[1].x && Math.abs(merged.at(-1).y - merged[0].y) < 1)
    assert.equal(await canvas.locator('.work-lines > path').count(), 20)
    await button('退出全屏').click()
    await button('关闭右侧栏').click()
    calls.adaptive = undefined
    await page.setViewportSize({ width: 1540, height: 960 })
  }
  async function verifyHover(name, { above = false, narrow = false, mixed = false, markdown = false } = {}) {
    const target = node(name)
    // Returning from a focused graph can still be centering the canvas.
    await target.hover({ trial: true })
    const viewport = await canvas.boundingBox()
    const initial = await target.boundingBox()
    const y = initial.y + initial.height / 2 - viewport.y - viewport.height * (above ? .72 : .28)
    await canvas.dispatchEvent('wheel', { deltaY: y })
    await page.mouse.move(10, 40)
    await target.hover({ trial: true })
    const rect = await target.boundingBox()
    const plane = canvas.locator('.work-plane')
    const position = await plane.getAttribute('style')
    const tip = canvas.getByRole('tooltip')
    const side = above ? -1 : 1
    const edge = above ? rect.y : rect.y + rect.height
    await page.mouse.move(rect.x + (above ? rect.width - 10 : 10), edge - side * 5)
    await tip.waitFor()
    if (markdown) {
      const preview = await tip.locator('.work-tip-body > span').innerText()
      assert.match(preview, /^键盘导航应在所有设备上保留。/)
      assert.doesNotMatch(preview, /\*\*|`Tab`|https:\/\/example\.org|graph\.png/)
    }
    const before = await tip.boundingBox()
    const near = r => above ? r.y + r.height : r.y
    assert.ok((near(before) - edge) * side >= 7)
    // Four lines of content, a time row, the title gap and padding.
    assert.ok(before.height <= 4 * 22 + 22 + 8 + 32)
    // Pause in the gap longer than the leave delay, then approach the
    // opposite corner. A timer alone cannot keep this crossing open.
    await page.mouse.move(before.x + before.width / 2, edge + side * 4, { steps: 8 })
    await page.waitForTimeout(220)
    assert.ok(await tip.isVisible())
    await page.mouse.move(before.x + (above ? 12 : before.width - 12), near(before) + side * 10, { steps: 8 })
    const body = tip.locator('.work-tip-body')
    if (!above || mixed || markdown) await body.locator('.work-markdown').waitFor()
    await page.waitForFunction(h => document.querySelector('.work-tip')?.clientHeight > h, before.height)
    const after = await tip.boundingBox()
    assert.equal(near(after), near(before))
    const view = await canvas.boundingBox()
    assert.ok(after.x >= view.x && after.x + after.width <= view.x + view.width)
    assert.ok(after.y >= view.y && after.y + after.height <= view.y + view.height)
    assert.equal(await body.evaluate(el => el.clientWidth === el.scrollWidth), true)
    const text = tip.locator(above && !mixed && !markdown ? '.work-tip-body > strong' : '.work-markdown')
    assert.ok(await text.evaluate(el => el.clientHeight === el.scrollHeight))
    if (mixed) {
      assert.ok(Math.abs(after.width - Math.min(420, view.width - 24)) <= 1)
      assert.deepEqual(await text.locator('p').allInnerTexts(), conflictNote.split('\n\n'))
      const heading = await tip.locator('.work-tip-body > strong').boundingBox()
      const note = await text.boundingBox()
      assert.equal(heading.y - after.y, 16)
      assert.equal(heading.x - after.x, 16)
      assert.equal(heading.x, note.x)
      assert.equal(note.y - heading.y - heading.height, 8)
      assert.equal(heading.height % 22, 0)
      const paragraphs = await text.locator('p').evaluateAll(nodes => nodes.map(p => p.getBoundingClientRect().toJSON()))
      assert.ok(paragraphs.every((p, i) => p.height % 22 === 0 && (!i || p.y > paragraphs[i - 1].bottom)))
    }
    await screenshot('hover-' + (markdown ? 'markdown' : mixed ? 'paragraphs' : above ? 'title' : 'note') + (narrow ? '-narrow' : ''))
    if (markdown) {
      assert.equal(await text.locator('strong').innerText(), '键盘导航')
      assert.deepEqual(await text.locator('li code').allTextContents(), ['Tab', 'Esc'])
      assert.deepEqual(await text.locator('a').evaluateAll(links => links.map(link => link.href)), ['https://example.org/shortcuts'])
      assert.ok(await text.locator('a').evaluate(el => getComputedStyle(el).textDecorationLine.includes('underline') ||
        getComputedStyle(el).color !== getComputedStyle(el.closest('p')).color), 'Links must be distinguishable from prose')
      assert.match(await text.locator('blockquote').innerText(), /文本编辑快捷键/)
      assert.match(await text.locator('pre code').innerText(), /Ctrl\+F/)
      assert.equal(await text.locator('ol li').count(), 2)
      assert.equal(await text.locator('script, iframe, img, object, embed').count(), 0)
      assert.equal(await text.locator('table tbody tr').count(), 2)
      const table = text.locator('table')
      assert.ok(await table.locator('th').evaluateAll(cells => cells.length === 7 && cells.every(el => el.clientHeight < 40)),
        'Short platform names should fit on one line')
      await table.scrollIntoViewIfNeeded()
      const scrolled = await table.evaluate(el => {
        el.scrollLeft = el.scrollWidth
        return el.scrollLeft > 0 && ['auto', 'scroll'].includes(getComputedStyle(el).overflowX)
      })
      assert.ok(scrolled, 'Only the wide table should scroll sideways')
    }
    if (!above) {
      await page.mouse.move(after.x + 15, after.y + 21)
      await page.mouse.down()
      await page.mouse.move(after.x + 120, after.y + 21, { steps: 6 })
      await page.mouse.up()
      assert.ok(await body.evaluate(el => el.ownerDocument.getSelection().toString().includes('编辑记录')))
      await page.mouse.wheel(0, 1000)
      await page.waitForFunction(() => {
        const el = document.querySelector('.work-tip-body')
        return el && el.scrollTop > 0 && el.scrollTop + el.clientHeight >= el.scrollHeight - 1
      })
    }
    assert.equal(await plane.getAttribute('style'), position)
    await page.mouse.move(10, 40)
    await tip.waitFor({ state: 'hidden' })
  }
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
      assert.equal(await pressed.count(), 0, 'Dragging must not change the selection')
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
    const reads = calls.queries.filter(q => !q.has('since')).length
    await node('多端同步').dblclick()
    await checkSelection(7, view)
    await page.getByText('已选 7 项', { exact: true }).waitFor()
    assert.deepEqual(await camera(), before)
    assert.equal(calls.queries.filter(q => !q.has('since')).length, reads)
    await node('断网重连测试').click({ modifiers: ['Shift'] })
    await checkSelection(6, view)
    await node('按时间戳合并').dblclick()
    await checkSelection(1, view)
    await node('复现双端编辑丢字').dblclick()
    await checkSelection(2, view)
    assert.deepEqual(await pressed.evaluateAll(els => els.map(el => el.dataset.work).sort()), ['w_4', 'w_5'])
    await page.mouse.wheel(18, -28)
    await page.waitForFunction(start => {
      const matrix = new DOMMatrix(getComputedStyle(document.querySelector('.work-plane')).transform)
      return Math.abs(matrix.e - start[0] + 18) < 1 && Math.abs(matrix.f - start[1] - 28) < 1
    }, before)
    await canvas.dispatchEvent('wheel', { deltaY: -30, ctrlKey: true, clientX: view.x + 130, clientY: view.y + 180 })
    assert.ok((await camera())[2] > before[2])
    await canvas.press('0')
    assert.deepEqual(await camera(), before)
    assert.equal(await pressed.count(), 2)
    await clearSelection()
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
  const trash = page.locator('.work-trash')
  const trashRows = trash.locator('.trash-row')
  const trashName = title => trash.getByRole('button', { name: title, exact: true })
  async function checkGraphSetting() {
    const toggle = page.getByRole('switch', { name: 'Work graph', exact: true })
    async function settings() {
      await page.locator('.sidebar-agent').click()
      await page.getByRole('menuitem', { name: 'Manage Bot' }).click()
      await toggle.scrollIntoViewIfNeeded()
    }
    async function save(enabled) {
      const saved = page.waitForResponse(response => response.url().endsWith('/agents') && response.request().method() === 'POST')
      await toggle.press('Space')
      const response = await saved
      assert.equal(response.request().postDataJSON().work_graph_disabled, !enabled)
      assert.equal(response.ok(), true)
      const savedBot = await response.json()
      assert.equal(savedBot.work_graph_disabled, enabled ? undefined : true)
      assert.equal(savedBot.default_model_id, 'model')
      await page.getByRole('switch', { name: 'Work graph', checked: enabled }).waitFor()
      await page.goBack()
      await composer.waitFor()
    }
    const draft = 'Keep this draft while changing settings'
    await composer.fill(draft)
    await settings()
    assert.equal(await toggle.isChecked(), true)
    await screenshot('graph-setting')
    calls.failSetting = true
    await toggle.click()
    await page.locator('.settings-feedback-error').waitFor()
    assert.equal(await toggle.isChecked(), true)
    calls.failSetting = false
    await save(false)
    assert.equal(await composer.inputValue(), draft)
    await page.locator('.work-chip,.work-graph,.work-locate').first().waitFor({ state: 'detached' })
    assert.equal(await page.getByRole('tab', { name: 'Work graph' }).count(), 0)
    assert.equal(await button('Work graph').count(), 0)
    assert.equal(await button('Show on graph').count(), 0)
    await button('Computers').waitFor()
    await button('Subagents').waitFor()
    await button('Show file browser').waitFor()
    const reads = calls.reads
    await page.waitForTimeout(1950)
    assert.equal(page.workers().length, 0)
    assert.equal(calls.reads, reads)
    await screenshot('graph-disabled')
    await settings()
    assert.equal(await toggle.isChecked(), false)
    await save(true)
    await button('Work graph').click()
    await node('工作 0').waitFor()
    assert.equal(await composer.inputValue(), draft)
    assert.equal(await page.locator('.work-chip').count(), 0)
    await contextAction(node('工作 0'), 'Reference in chat')
    await page.locator('.work-chip').waitFor()
  }
  async function checkDesktopBar(selector, name) {
    await page.evaluate(() => { document.documentElement.dataset.desktop = 'mac' })
    const bar = page.locator(selector)
    await page.waitForFunction(selector => document.querySelector(selector).getBoundingClientRect().height === 44, selector)
    const rect = await bar.boundingBox()
    const control = await bar.getByRole('button').last().boundingBox()
    await screenshot(name)
    assert.equal(rect.y, 0)
    assert.equal(rect.height, 44)
    assert.ok(Math.abs(control.y + control.height / 2 - 22) <= 1)
    assert.equal(await bar.evaluate(el => getComputedStyle(el).webkitAppRegion), 'drag')
    assert.equal(await bar.getByRole('button').last().evaluate(el => getComputedStyle(el).webkitAppRegion), 'no-drag')
    if (selector === '.work-bar') assert.equal((await canvas.boundingBox()).y, 44)
    else assert.ok((await trashName('返回图谱').boundingBox()).x >= 80)
    await page.evaluate(() => { delete document.documentElement.dataset.desktop })
    await page.waitForFunction(selector => document.querySelector(selector).getBoundingClientRect().height >= 46, selector)
  }
  async function openTrash() {
    await button('图谱操作').click()
    await page.getByRole('menuitem', { name: '回收站' }).click()
    await trashName('返回图谱').waitFor()
    await trashRows.first().waitFor()
    assert.equal(await canvas.count(), 0)
    assert.equal(await button('图谱操作').count(), 0)
  }
  try {
    if (process.argv.includes('--adaptive')) {
      await verifyAdaptive()
      assert.deepEqual(failures, [])
      return
    }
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
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['适应画布', '回收站', '导出图谱', '清空图谱'])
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
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['引用到聊天', '查看原文', '查看关联工作', '删除'])
    await screenshot('context')
    await page.keyboard.press('Escape')
    await page.getByRole('menu').waitFor({ state: 'hidden' })
    calls.lateReport = true
    await page.waitForFunction(() => document.querySelector('.work-node[aria-pressed=true]'))
    assert.equal(calls.timelines.length, 0, 'Selection and menus should not read any raw messages')
    await button('全屏').click()
    await page.locator('.work-graph-full').waitFor()
    await node('断网重连测试').click({ trial: true })
    await checkDesktopBar('.work-bar', 'full-desktop')
    const running = canvas.locator('.work-locate-current')
    assert.equal(await running.count(), 0)
    await canvas.dispatchEvent('wheel', { deltaY: 1200 })
    await button('1 项正在进行').waitFor()
    await screenshot('running-offscreen')
    await running.click()
    await running.waitFor({ state: 'hidden' })
    await node('双端回归测试').waitFor()
    await canvas.press('Control+0')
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
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['引用到聊天', '查看原文', '查看关联工作', '删除'])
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
    const child = page.locator('.subagent-surface-body')
    const graphTab = page.getByRole('tab', { name: '工作图谱' })
    const timelineCount = calls.timelines.length
    calls.runningChild = true
    await button('全屏').click()
    await contextAction(node('复现双端编辑丢字'), '查看子代理')
    await child.getByText('验证结果：按时间戳合并会丢失离线修改。').waitFor()
    assert.equal(await page.locator('.work-graph-full').count(), 0)
    assert.equal(calls.timelines.length, timelineCount)
    assert.equal(await composer.inputValue(), draft)
    assert.equal(await page.evaluate(() => window.childSources.size), 1)
    await page.evaluate(entry => {
      const event = { epoch: 'e', entry: { ...entry, id: 'next', sequence: 102, session_id: 'child' } }
      for (const source of window.childSources) source.dispatchEvent(new MessageEvent('event', { data: JSON.stringify(event) }))
    }, tail[1])
    await child.getByText('第 2 组同步样本', { exact: false }).waitFor()
    await screenshot('subagent-live')
    await graphTab.click()
    await node('复现双端编辑丢字').waitFor()
    assert.equal(await node('复现双端编辑丢字').getAttribute('aria-pressed'), 'true')
    assert.equal(await page.evaluate(() => window.childSources.size), 0)
    calls.runningChild = false
    await contextAction(node('复现双端编辑丢字'), '查看子代理')
    await child.locator('.work-highlight').filter({ hasText: '请在手机和电脑上分别编辑同一段文字' }).waitFor()
    assert.equal(calls.timelines.at(-1).pathname, '/api/v1/sessions/child/timeline')
    assert.equal(calls.timelines.at(-1).searchParams.get('around_entry'), 'assignment')
    assert.equal(calls.timelines.at(-1).searchParams.get('trace'), 'true')
    assert.equal(await page.evaluate(() => window.childSources.size), 0)
    assert.equal(await composer.inputValue(), draft)
    assert.equal(await reading.count(), 0)
    assert.equal(await page.getByRole('tab').count(), 2)
    await screenshot('source-subagent')
    await child.getByRole('button', { name: '回到最新消息' }).click()
    await child.getByText('验证结果：按时间戳合并会丢失离线修改。').waitFor()
    await page.waitForFunction(() => window.childSources.size === 1)
    await graphTab.click()
    await node('复现双端编辑丢字').waitFor()
    assert.equal(await page.evaluate(() => window.childSources.size), 0)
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
    // A selected parent can have multiple surviving descendants.
    await node('按时间戳合并').click()
    assert.equal(await canvas.locator('.work-node.selected').count(), 1)
    assert.ok(await canvas.locator('path.highlighted').count() > 0)
    await page.keyboard.press('Backspace')
    await node('按时间戳合并').waitFor({ state: 'detached' })
    await page.getByText('已删除 1 项工作').waitFor()
    assert.equal(await page.locator('.confirm-popover').count(), 0)
    assert.equal(calls.edits.length, 1)
    assert.deepEqual(calls.edits[0].ids, ['w_2'])
    await node('复现双端编辑丢字').waitFor()
    await screenshot('delete-undo')
    await button('撤销').click()
    await node('按时间戳合并').waitFor()
    assert.equal(calls.edits.at(-1).op, 'restore')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2'])
    await node('复现双端编辑丢字').dblclick()
    await page.keyboard.press('Delete')
    await page.getByText('已删除 2 项工作').waitFor()
    assert.deepEqual(calls.edits.at(-1).ids, ['w_4', 'w_5'])
    await node('双端回归测试').waitFor()
    await canvas.press('Meta+z')
    await node('复现双端编辑丢字').waitFor()
    assert.deepEqual(calls.edits.at(-1).ids, ['w_4', 'w_5'])
    await node('按时间戳合并').click()
    await node('断网重连测试').click({ modifiers: ['Shift'] })
    await contextAction(node('按时间戳合并'), '删除')
    await node('按时间戳合并').waitFor({ state: 'detached' })
    assert.equal(calls.edits.at(-1).op, 'delete')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2', 'w_3'])
    await node('复现双端编辑丢字').waitFor()
    await button('搜索工作').click()
    await page.locator('.work-search input').fill('按时间戳合并')
    await page.locator('.work-results p').waitFor()
    await node('复现双端编辑丢字').waitFor() // Finding nothing leaves the map in place.
    assert.ok(calls.queries.some(q => q.get('q') === '按时间戳合并' && q.get('filter') === 'active'))
    await screenshot('empty')
    await page.keyboard.press('Escape')
    await page.locator('.work-search input').waitFor({ state: 'hidden' })
    await openTrash()
    assert.equal(await trashRows.count(), 1)
    await trashRows.locator('.trash-name[aria-expanded=false]').click()
    assert.equal(await trash.locator('.trash-row.member').count(), 2)
    await trashName('全屏').click()
    await trashName('退出全屏').waitFor()
    assert.equal(await page.locator('.composer-form:visible').count(), 0)
    await checkDesktopBar('.trash-bar', 'trash-desktop')
    await screenshot('trash-expanded')
    await trashName('退出全屏').click()
    await trash.locator('.trash-row.member').filter({ hasText: '按时间戳合并' }).locator('.trash-restore').click()
    await trash.locator('.trash-row.member').first().waitFor({ state: 'hidden' })
    await trashName('断网重连测试').waitFor()
    assert.equal(calls.edits.at(-1).op, 'restore')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2'])
    await contextAction(trashName('断网重连测试'), '恢复')
    await trash.getByText('回收站为空').waitFor()
    assert.deepEqual(calls.edits.at(-1).ids, ['w_3'])
    await button('返回图谱').click()
    await node('断网重连测试').waitFor()
    await button('搜索工作').click()
    const browsing = await canvas.locator('.work-plane').getAttribute('style')
    await page.locator('.work-search input').fill('按时间戳合并')
    await page.locator('.work-results button').first().waitFor()
    await screenshot('search')
    await page.keyboard.press('Enter')
    await button('返回图谱').waitFor()
    await page.locator('.work-node.focused').waitFor()
    assert.equal(await pressed.count(), 0, 'Locating a search result must not select it for deletion')
    await button('返回图谱').click()
    assert.equal(await canvas.locator('.work-plane').getAttribute('style'), browsing)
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
    await node('多端同步').waitFor({ state: 'detached' })
    await node('按时间戳合并').waitFor()
    await openTrash()
    await trashName('多端同步').click({ button: 'right' })
    await page.getByRole('menuitem', { name: '永久删除' }).waitFor()
    assert.deepEqual(await page.getByRole('menuitem').allTextContents(), ['恢复', '选择', '永久删除'])
    await page.getByRole('menuitem', { name: '永久删除' }).click()
    await page.locator('.confirm-popover').waitFor()
    await screenshot('purge-confirm')
    await button('取消').click()
    assert.equal(calls.edits.at(-1).op, 'delete')
    await trashRows.locator('.trash-more').click()
    await page.getByRole('menuitem', { name: '永久删除' }).click()
    await page.locator('.confirm-popover').getByRole('button', { name: '永久删除' }).click()
    await trash.getByText('回收站为空').waitFor()
    assert.equal(calls.edits.at(-1).op, 'purge')
    assert.deepEqual(calls.edits.at(-1).ids, ['w_0'])
    await button('返回图谱').click()
    await node('断网重连测试').waitFor()
    assert.equal(await node('多端同步').count(), 0)
    await page.locator('.sidebar-toggle').click()
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.context-surface.surface-overlay').waitFor()
    await button('搜索工作').click()
    await page.locator('.work-search input').fill('按时间戳合并')
    await page.locator('.work-results button').first().click()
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
    assert.ok(calls.queries.some(q => q.get('entry_id') === 'entry'))
    await button('返回图谱').click()
    await node('双端回归测试').waitFor()
    await button('图谱操作').click()
    await page.getByRole('menuitem', { name: '清空图谱' }).click()
    await page.locator('.confirm-popover').getByRole('button', { name: '清空图谱' }).click()
    await sparseCanvas()
    assert.equal(calls.edits.at(-1).op, 'clear')
    await openTrash()
    assert.equal(await trashRows.count(), 1)
    await trashName('清空图谱').waitFor()
    await trashName('搜索工作').click()
    await trash.locator('.trash-bar input').fill('按时间戳合并')
    await trashName('按时间戳合并').waitFor()
    await trashRows.locator('.trash-restore').click()
    await trash.getByText('没有符合条件的工作。').waitFor()
    assert.deepEqual(calls.edits.at(-1).ids, ['w_2'])
    // Clearing trash applies to the Bot, even while a filtered search
    // has no hits. The restored record stays in the active graph.
    const empty = trashName('清空回收站')
    const changes = calls.edits.length
    await empty.click()
    await page.getByText(/5 个节点将被永久删除/).waitFor()
    await screenshot('empty-trash-confirm')
    await button('取消').click()
    assert.equal(calls.edits.length, changes)
    await empty.click()
    await page.locator('.confirm-popover').getByRole('button', { name: '清空回收站' }).click()
    await page.getByText('回收站为空', { exact: true }).waitFor()
    assert.equal(calls.edits.at(-1).op, 'empty_trash')
    assert.equal(calls.edits.length, changes + 1)
    assert.equal(await empty.count(), 0)
    await button('返回图谱').click()
    await sparseCanvas('按时间戳合并')
    await screenshot('one-work')
    const readsBeforeSearch = calls.queries.filter(q => !q.has('since')).length
    const position = await canvas.locator('.work-plane').getAttribute('style')
    await button('搜索工作').click()
    await page.locator('.work-search input').waitFor()
    assert.equal(await canvas.locator('.work-plane').getAttribute('style'), position)
    assert.equal(calls.queries.filter(q => !q.has('since')).length, readsBeforeSearch)
    await button('关闭右侧栏').click()
    calls.topics = true
    await page.goto('https://fixture.test/sessions/chat', { waitUntil: 'networkidle' })
    await button('工作图谱').click()
    const locate = async term => {
      await button('搜索工作').click()
      await page.locator('.work-search input').fill(term)
      await page.locator('.work-results button').filter({ hasText: term }).first().click()
      await node(term).waitFor()
    }
    await locate('多设备同步')
    const links = page.locator('.work-lines > path')
    assert.equal(await links.count(), 0, 'Topic membership must not add a causal arrow')
    assert.ok(await page.locator('.work-topic').count() >= 1)
    await node('恢复草稿').click()
    assert.ok(await page.locator('.work-node.grouped').count() >= 1)
    await node('多设备同步').click()
    assert.equal(await page.locator('.work-node.grouped').count(), 3)
    await page.mouse.move(20, 120)
    await screenshot('topics')
    await node('多设备同步').dblclick()
    assert.equal(await pressed.count(), 1, 'Membership must not expand a downstream selection')
    await contextAction(node('多设备同步'), '查看关联工作')
    await button('返回图谱').waitFor()
    assert.equal(await node('多设备同步').getAttribute('aria-pressed'), 'false')
    assert.equal(await links.count(), 0)
    await screenshot('topic-focus')
    await button('返回图谱').click()
    await locate('离线写入')
    await verifyHover('离线写入')
    await locate('阅读模式')
    await verifyHover('阅读模式', { above: true })
    await locate('冲突处理')
    await verifyHover('冲突处理', { above: true, mixed: true })
    await locate('快捷键')
    await verifyHover('快捷键', { above: true, markdown: true })
    await locate('离线写入')
    await page.keyboard.press('Tab')
    await node('离线写入').focus()
    const body = canvas.locator('.work-tip-body')
    await body.waitFor()
    await page.keyboard.press('PageDown')
    assert.ok(await body.evaluate(el => el.scrollTop > 0))
    await page.keyboard.press('Escape')
    await body.waitFor({ state: 'hidden' })
    await page.locator('.sidebar-toggle').click()
    await page.setViewportSize({ width: 390, height: 844 })
    await page.locator('.context-surface.surface-overlay').waitFor()
    await locate('阅读模式')
    await page.waitForFunction(() => {
      const canvas = document.querySelector('.work-canvas').getBoundingClientRect()
      const rect = document.querySelector('.work-node.focused')?.getBoundingClientRect()
      return rect && rect.left >= canvas.left && rect.right <= canvas.right && rect.width >= 165
    })
    await screenshot('topics-mobile')
    await verifyHover('阅读模式', { above: true, narrow: true })
    await locate('冲突处理')
    await verifyHover('冲突处理', { above: true, narrow: true, mixed: true })
    await locate('快捷键')
    await verifyHover('快捷键', { above: true, narrow: true, markdown: true })
    await button('关闭右侧栏').click()
    calls.topics = false
    await page.setViewportSize({ width: 1540, height: 960 })
    await page.locator('.sidebar-toggle').click()
    calls.atlas = true
    await page.goto('https://fixture.test/sessions/chat', { waitUntil: 'networkidle' })
    await button('工作图谱').click()
    await button('全屏').click()
    const item = page.locator('.work-node[data-work="w_100"]')
    await item.waitFor()
    const adjust = async deltaY => {
      const view = await canvas.boundingBox()
      await canvas.dispatchEvent('wheel', { ctrlKey: true, deltaY, clientX: view.x + view.width / 2, clientY: view.y + view.height / 2 })
    }
    await adjust(-95)
    await canvas.locator('.detailed').first().waitFor()
    assert.ok(await canvas.locator('.work-open').count())
    const detail = canvas.locator('.work-node[data-work="w_101"] .work-note')
    assert.equal(await detail.innerText(), '验证离线编辑。\n检查同步结果。')
    assert.equal((await detail.boundingBox()).height, 44)
    await screenshot('detail')
    await adjust(120)
    await adjust(105)
    await canvas.locator('.work-plane.compact').waitFor()
    await screenshot('compact')
    await canvas.press('Control+0')
    await adjust(70)
    const area = page.locator('.work-region[data-work="w_100"]')
    await area.click()
    await page.getByText('已选 7 项').waitFor()
    await screenshot('overview')
    await area.dblclick()
    await item.waitFor()
    assert.equal(await pressed.count(), 0)
    await contextAction(item, '折叠后续分支')
    await item.locator('.work-folded').waitFor()
    await screenshot('folded')
    await item.click()
    await item.locator('.work-folded').waitFor({ state: 'hidden' })
    await button('退出全屏').click()
    await button('关闭右侧栏').click()
    calls.atlas = false
    await verifyAdaptive()
    // The next fixture deliberately reuses IDs for a different map.
    await page.evaluate(() => window.sessionStorage.clear())
    calls.large = true
    // The most recently deleted work was created first, in another chat.
    // It must be fully visible even on a page larger than the viewport.
    await page.goto('https://fixture.test/sessions/chat', { waitUntil: 'networkidle' })
    await button('工作图谱').click()
    await node('工作 0').waitFor()
    await openTrash()
    for (const title of ['工作 0', '工作 1']) {
      const rect = await trashName(title).boundingBox()
      const view = await trash.locator('.trash-scroll').boundingBox()
      assert.ok(rect.x >= view.x && rect.x + rect.width <= view.x + view.width)
      assert.ok(rect.y >= view.y && rect.y + rect.height <= view.y + view.height)
    }
    assert.ok(await trashRows.count() < 50, 'Trash should only mount the visible window')
    await screenshot('recently-deleted')
    await trashName('工作 0').click({ modifiers: ['Meta'] })
    await trashName('工作 2').click({ modifiers: ['Shift'] })
    await trash.getByText('已选 3 个节点').waitFor()
    await page.keyboard.press('Escape')
    await trashName('搜索工作').click()
    await trash.locator('.trash-bar input').fill('工作 299')
    await trashName('工作 299').waitFor()
    assert.equal(await trashRows.count(), 1)
    await button('关闭右侧栏').click()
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
      await node('工作 0').waitFor()
      const first = performance.now() - start
      const count = await page.locator('.work-node').count()
      assert.ok(count > 0 && count < 150)
      assert.equal(page.workers().length, 1)
      if (i === 0) await screenshot('large')
      assert.equal(await button('Next').count(), 0)
      assert.ok(calls.queries.some(q => q.get('cursor') === 'second' && q.get('filter') === 'active'))
      await canvas.press('Control+0')
      await canvas.locator('.work-mini').waitFor()
      assert.equal(await canvas.locator('.work-locate-current').count(), 0)
      // Locator.dispatchEvent holds its last target in the injected script.
      // Dispatch natively so the heap check only measures application references.
      await page.evaluate(() => document.querySelector('.work-canvas').dispatchEvent(new WheelEvent('wheel', { deltaX: 1600, cancelable: true, bubbles: true })))
      await button('1 running').click()
      await canvas.locator('.work-locate-current').waitFor({ state: 'hidden' })
      await node('工作 0').waitFor()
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
    await node('工作 0').click()
    await contextAction(node('工作 0'), 'Reference in chat')
    await page.locator('.work-chip').waitFor()
    await button('Subagents').click()
    await page.locator('.work-node').first().waitFor({ state: 'detached' })
    await page.waitForTimeout(100)
    assert.equal(page.workers().length, 0)
    assert.equal(await button('Work graph').count(), 0, 'An open graph tab replaces the duplicate shortcut')
    await page.getByRole('tab', { name: 'Work graph' }).click()
    await node('工作 0').waitFor()
    await checkGraphSetting()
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
