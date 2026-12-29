import { describe, expect, it } from 'vitest'
import { effect, reactive, stop } from 'vue'
import { createAstralI18n } from '../i18n'
import { applyEvent, emptyState } from './session-state'
import { toolActivity } from './tool-activity'
import type { SessionEvent } from './types'

const i18n = createAstralI18n()
const targets = { computer: () => 'MacBook', agent: () => '审查员' }
const edit = (filename?: string) => ({ name: 'edit', filename })
function action(calls: Parameters<typeof toolActivity>[0], preparing = false) {
  return toolActivity(calls, preparing, i18n.global.t, targets)
}
describe('live tool activity', () => {
  it('fills in filenames and counts without rolling every update', () => {
    const cases = [
      [edit()],
      [edit('a.go')],
      [edit('a.go'), edit('b.go')],
      [edit('a.go'), edit('b.go'), edit('c.go')],
    ]
    const labels = cases.map(calls => action(calls, true))
    expect(new Set(labels.map(a => a.key)).size).toBe(1)
    expect(labels.map(a => a.target)).toEqual(['文件', 'a.go', 'a.go、b.go', 'a.go 等 3 个文件'])
    expect(labels[0]?.label).toBe('正在编辑')
    expect(action([edit('a.go'), edit('a.go')], true).label).toBe('正在处理 2 项文件操作')
    expect(action([edit('a.go')])).toMatchObject({ label: '正在应用修改', target: 'a.go' })
    expect(action([{ name: 'write' }, edit()], true)).toMatchObject({ label: '正在修改', target: '2 个文件' })
  })

  it.each([
    ['read', '正在准备读取', '正在读取'],
    ['write', '正在编写', '正在写入'],
    ['edit', '正在编辑', '正在应用修改'],
    ['exec_command', '正在编写命令', '等待命令返回'],
    ['write_stdin', '正在准备进程交互', '等待命令返回'],
    ['web_search', '正在准备搜索', '正在搜索'],
    ['send_message', '正在编写消息', '正在发送消息'],
    ['switch_computer', '正在准备切换电脑', '正在切换电脑'],
    ['spawn_agent', '正在安排子代理任务', '正在启动子代理'],
    ['agent_control', '正在管理子代理', '正在查看子代理状态'],
    ['handoff', '正在撰写交接摘要', '正在整理上下文'],
    ['mcp__docs__lookup', '正在准备调用', '正在调用'],
    ['unknown', '正在准备工具参数', '处理中'],
  ])('separates generation and execution for %s', (name, preparing, running) => {
    expect(action([{ name }], true).label).toBe(preparing)
    expect(action([{ name }]).label).toBe(running)
  })

  it('distinguishes input, polling, actual subagent actions, and parallel batches', () => {
    expect(action([{ name: 'write_stdin', args: { chars: 'secret input' } }])).toMatchObject({ label: '正在输入内容', target: '' })
    expect(action([{ name: 'switch_computer', args: { computer_id: 'computer' } }]).target).toBe('MacBook')
    for (const [args, label] of [
      [{ input: 'task' }, '正在发送指令'], [{ signal: 'stop' }, '正在停止子代理'],
      [{ signal: 'delete' }, '正在删除子代理'], [{ model: 'model' }, '正在切换子代理模型'],
    ] as const) {
      expect(action([{ name: 'agent_control', args: { agent_id: 'agent', ...args } }])).toMatchObject({ label, target: '审查员' })
    }
    expect(action([{ name: 'web_search' }, { name: 'web_search' }]).label).toBe('正在进行 2 项搜索')
    expect(action([{ name: 'read' }, { name: 'web_search' }]).label).toBe('正在并行处理 2 项操作')
    expect(action([{ name: 'exec_command' }, { name: 'exec_command' }]).label).toBe('正在执行 2 条命令')
  })

  it('does not retain file content or invalidate the preview on each delta', () => {
    const state = reactive(emptyState())
    function emit(index: number, text: string, hint?: SessionEvent['tool_preview']) {
      applyEvent(state, { epoch: '', core: { session_id: 's', run_id: 'r', sequence: state.sequence + 1, type: 'message_update',
        attempt_id: 'a', model: { type: 'tool_call_delta', content_index: index, text } }, tool_preview: hint })
    }
    emit(1, '{"path":"', edit())
    const parts = state.previews.a!.parts
    let updates = 0
    const watcher = effect(() => { Object.values(parts).map(part => part.tool?.filename); updates++ })
    emit(1, 'src/a.go",', edit('a.go'))
    emit(0, '{"path":"b.go",', edit('b.go'))
    const before = updates
    for (let i = 0; i < 2048; i++) emit(i % 2, 'x'.repeat(1024))
    expect(updates).toBe(before)
    expect(parts[0]?.tool?.filename).toBe('b.go')
    expect(parts[1]?.tool?.filename).toBe('a.go')
    expect(JSON.stringify(state.previews).length).toBeLessThan(512)
    stop(watcher)
  })
})
