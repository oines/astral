import { sidebarEn, sidebarZh } from './sidebar'
import { chatLinksEn, chatLinksZh } from './chat-links'
import { workEn, workZh } from './work'
import { toolActivityEn, toolActivityZh } from './activity'
import { authEn, authZh } from './auth'
import { searchEn, searchZh } from './search'
import { onboardingEn, onboardingZh } from './onboarding'
import { channelsEn, channelsZh } from './channels'
import { providersEn, providersZh } from './providers'
import { createI18n } from 'vue-i18n'
import { detailEn, detailZh } from './details'
import { redesignEn, redesignZh } from './redesign'
import { settingsEn, settingsZh } from './settings'
import { settingsUxEn, settingsUxZh } from './settings-ux'
import { computersEn, computersZh } from './computers'
import { reasoningEn, reasoningZh } from './reasoning'
import { updatesEn, updatesZh } from './updates'
import { schedulesEn, schedulesZh } from './schedules'
import { storageEn, storageZh } from './storage'
import { imagesEn, imagesZh } from './images'
import { toolDetailsEn, toolDetailsZh } from './tool-details'
import { workspaceEn, workspaceZh } from './workspace'
import { filesEn, filesZh } from './files'
import { wakeEn, wakeZh } from './wake'
import { usageEn, usageZh } from './usage'
import { quotaEn, quotaZh } from './quota'
const en = {
  ...sidebarEn, chatLinks: chatLinksEn,
  work: workEn, toolActivity: toolActivityEn,
  ...usageEn,
  ...quotaEn,
  ...wakeEn,
  ...workspaceEn, ...filesEn,
  ...toolDetailsEn,
  ...imagesEn,
  ...storageEn,
  ...schedulesEn,
  ...updatesEn,
  ...authEn, ...channelsEn, ...detailEn, ...redesignEn, ...providersEn, ...settingsEn, ...settingsUxEn, ...searchEn, ...onboardingEn, ...computersEn, ...reasoningEn,
  common: { more: 'More' }, stopped: 'Stopped', bottom: 'Jump to latest', thinkingProcess: 'Thinking', noModelMatch: 'No matching models.',
  activityRule: { thinking: 'Thinking', searching: 'Searching', reading: 'Reading', running: 'Running', working: 'Working' },
  waitingCommand: 'Waiting for command', waitingModel: 'Waiting for the model', modelResponding: 'Generating a response',
  runElapsedSeconds: '{s}s', runElapsedMinutes: '{m}m {s}s', runElapsedHours: '{h}h {m}m {s}s',
  runOutput: '{count} output tokens this run', runOutputEstimate: 'About {count} output tokens this run',
  subagent: 'Subagent', spawnSubagent: 'Start a subagent', controlSubagent: 'Manage a subagent', openSubagent: 'View {name}', subagentNavigation: 'Subagent conversations', subagentBack: 'Back to parent conversation', subagentIdle: 'Idle', subagentFailed: 'Failed', subagentNeedsAttention: 'Needs attention', subagentQueued: 'Waiting to start', subagentDeleted: 'Deleted',
  subagentStartedWorking: '{name} started working', subagentCompletedWork: '{name} completed', subagentWorkFailed: '{name} failed', subagentWorkStopped: '{name} stopped',
  runCommand: 'Run command', readFile: 'Read file', writeFile: 'Write file', editFile: 'Edit file',
  application: 'Application', conversation: 'Conversation', interface: 'Interface',
  worked: 'Worked', steps: 'steps', rawData: 'Raw data', arguments: 'Arguments', sessionOptions: 'Conversation options', sessionOptionsFor: 'Options for {name}', earlierActivity: 'Load earlier activity',
  personal: 'Personal', workspace: 'Workspace', sessionInfo: 'Conversation info',

  newSession: 'New session', search: 'Search sessions', settings: 'Settings', manageBot: 'Manage Bot', back: 'Back to chats', now: 'Now', pinned: 'Pinned', recent: 'Recent', conversationDeleted: 'This conversation has been deleted.',
  save: 'Save changes', cancel: 'Cancel', add: 'Add', delete: 'Delete', edit: 'Edit', close: 'Close', openSidebar: 'Open sidebar', closeSidebar: 'Collapse sidebar', retry: 'Retry', refresh: 'Refresh', copy: 'Copy', download: 'Download',
  general: 'General', appearance: 'Appearance', models: 'Models', webSearch: 'Web search', computers: 'Computers', channels: 'Channels', agents: 'Bots', storage: 'Data & storage', security: 'Security & access', advanced: 'About & diagnostics',
  name: 'Name', online: 'Connected', offline: 'Offline', missing: 'Missing configuration', select: 'Select…', none: 'None', default: 'Default',
  working: 'Working', preparing: 'Preparing a tool call', running: 'Running', stopping: 'Stopping…', compacting: 'Compacting context…', idle: 'Ready',
  modelAttempt: 'Working · attempt {attempt}/{max}', compactionAttempt: 'Compacting context · attempt {attempt}/{max}',
  retryingModel: 'Retrying at {time} · attempt {attempt}/{max}', retryingCompaction: 'Retrying compaction at {time} · attempt {attempt}/{max}',
  connected: 'Live', reconnecting: 'Reconnecting…', connecting: 'Connecting…', send: 'Send', stop: 'Stop', continue: 'Continue', message: 'Ask Astral to do something…',
  queuedMessages: 'Queued messages', queueMessage: 'Queue message', steerNow: 'Steer', editMessage: 'Edit message', dragToReorder: 'Drag to reorder', moveUp: 'Move up', moveDown: 'Move down', disableQueue: 'Turn off queuing', enableQueue: 'Turn on queuing',
  followUp: 'After the current work', steer: 'Apply to the current work', waiting: 'Waiting', applying: 'Applying', applied: 'Applied', clearPending: 'Clear queued inputs',
  computer: 'Current Computer', model: 'Model', reasoning: 'Reasoning', context: 'Context usage', compact: 'Compact context', export: 'Export rollout', fork: 'Fork from here',
  contextNotReported: 'No model usage reported yet.',
  archive: 'Archive session', stopAndArchive: 'Stop and archive', unarchive: 'Restore session', archiveReadOnly: 'This session is archived. You can read its history.', restoreSession: 'Restore session', automationArchivedTarget: 'Restore the target conversation before enabling this.', automationNotFound: 'This task no longer exists.', bindArchivedTarget: 'Restore this session before connecting it to a chat.', sessionAutomations: 'Scheduled tasks and event wake-ups', sessionAutomationsMore: '{count} more', pin: 'Pin session', unpin: 'Unpin session', rename: 'Rename session', older: 'Load earlier messages', details: 'View details',
  privateSession: 'Private session', makeSessionPrivate: 'Make private', makeSessionNonPrivate: 'Turn off private mode',
  welcome: 'What would you like to work on?',
  setup: 'Set up a Bot', setupModels: 'Configure a model', setupAgent: 'Create a Bot',
  connect: 'Connect',
  loginStart: 'Open at login', keepRunning: 'Keep running when the window closes', desktopOnly: 'Available in the Astral desktop app.', inputDefault: 'New messages while working',
  theme: 'Theme', language: 'Language', system: 'System', light: 'Light', dark: 'Dark', allow: 'Allow', deny: 'Deny', approval: 'Your decision is needed',
  attach: 'Attach files', upload: 'Attaching files…', attachmentError: 'Could not attach file', historicalImage: 'Image preserved in this conversation',
  originalFile: 'Original', originalFileUnavailable: 'Check the original file and local Computer, then select the file again.',
  attachmentComputerChanged: 'The selected Computer changed. Select the file again.',
  originalComputerChanged: 'Switch back to the original Computer or remove the file and attach it again.',
  noSessions: 'No conversations yet.', noResults: 'No matching conversations.', agent: 'Bot', saved: 'Saved', create: 'Create', instructions: 'Instructions',
  newComputer: 'Add Computer', useLocal: 'Use this machine', localContainer: 'Use a local container', remote: 'Connect another machine', useContainer: 'Run in a container',
  waitingComputer: 'Waiting for Computer to connect', assign: 'Assign to a Bot', commandHint: 'Run this command on the target machine. It registers a separate Computer.',
  defaultModel: 'Default model', defaultComputer: 'Default Computer', allowedComputers: 'Allowed Computers', conversations: 'Conversations',
  providers: 'Providers', profiles: 'Model profiles', apiKey: 'API key', endpoint: 'Base URL', protocol: 'Protocol', dialect: 'Provider family', verify: 'Verify tool calling',
  contextWindow: 'Context window', maxOutput: 'Maximum output tokens', reset: 'Use recommendation', overrides: 'Overrides', recommendations: 'Recommendations',
  disconnect: 'Sign out', loading: 'Loading…', empty: 'Nothing here yet.', inspect: 'Inspect', result: 'Result', source: 'Source', terminal: 'Terminal output',
}
const zh: typeof en = {
  ...sidebarZh, chatLinks: chatLinksZh,
  work: workZh, toolActivity: toolActivityZh,
  ...usageZh,
  ...quotaZh,
  ...wakeZh,
  ...workspaceZh, ...filesZh,
  ...toolDetailsZh,
  ...imagesZh,
  ...storageZh,
  ...schedulesZh,
  ...updatesZh,
  ...authZh, ...channelsZh, ...detailZh, ...redesignZh, ...providersZh, ...settingsZh, ...settingsUxZh, ...searchZh, ...onboardingZh, ...computersZh, ...reasoningZh,
  common: { more: '更多' }, stopped: '已停止', bottom: '回到最新消息', thinkingProcess: '思考过程', noModelMatch: '没有匹配的模型。',
  activityRule: { thinking: '正在思考', searching: '正在搜索', reading: '正在读取', running: '正在执行', working: '处理中' },
  waitingCommand: '等待命令返回', waitingModel: '等待模型回复', modelResponding: '正在生成回复',
  runElapsedSeconds: '{s} 秒', runElapsedMinutes: '{m} 分 {s} 秒', runElapsedHours: '{h} 小时 {m} 分 {s} 秒',
  runOutput: '本轮已输出 {count} 个 Token', runOutputEstimate: '本轮已输出约 {count} 个 Token',
  subagent: '子代理', spawnSubagent: '启动子代理', controlSubagent: '管理子代理', openSubagent: '查看{name}', subagentNavigation: '子代理会话', subagentBack: '返回上级会话', subagentIdle: '空闲', subagentFailed: '执行失败', subagentNeedsAttention: '需要处理', subagentQueued: '等待开始', subagentDeleted: '已删除',
  subagentStartedWorking: '{name} 开始工作', subagentCompletedWork: '{name} 已完成', subagentWorkFailed: '{name} 运行失败', subagentWorkStopped: '{name} 已停止',
  runCommand: '运行命令', readFile: '读取文件', writeFile: '写入文件', editFile: '修改文件',
  application: '应用', conversation: '对话', interface: '界面',
  worked: '已完成', steps: '个步骤', rawData: '原始数据', arguments: '参数', sessionOptions: '会话选项', sessionOptionsFor: '{name}的会话选项', earlierActivity: '加载更早的过程',
  personal: '个人', workspace: '工作区', sessionInfo: '会话信息',

  newSession: '新建会话', search: '搜索会话', settings: '设置', manageBot: '管理 Bot', back: '返回聊天', now: '进行中', pinned: '已固定', recent: '最近', conversationDeleted: '此会话已删除。',
  save: '保存更改', cancel: '取消', add: '添加', delete: '删除', edit: '编辑', close: '关闭', openSidebar: '打开侧边栏', closeSidebar: '收起侧边栏', retry: '重试', refresh: '刷新', copy: '复制', download: '下载',
  general: '通用', appearance: '外观', models: '模型', webSearch: '网页搜索', computers: '电脑', channels: '消息渠道', agents: 'Bot', storage: '数据与存储', security: '安全与访问', advanced: '关于与诊断',
  name: '名称', online: '已连接', offline: '离线', missing: '缺少配置', select: '请选择…', none: '不设置', default: '默认',
  working: '处理中', preparing: '正在准备工具参数', running: '运行中', stopping: '正在停止…', compacting: '正在压缩上下文…', idle: '就绪',
  modelAttempt: '处理中 · 第 {attempt}/{max} 次尝试', compactionAttempt: '正在压缩上下文 · 第 {attempt}/{max} 次尝试',
  retryingModel: '将在 {time} 重试 · 第 {attempt}/{max} 次尝试', retryingCompaction: '将在 {time} 重试压缩 · 第 {attempt}/{max} 次尝试',
  connected: '实时连接', reconnecting: '正在重新连接…', connecting: '正在连接…', send: '发送', stop: '停止', continue: '继续', message: '让 Astral 帮你做点什么…',
  queuedMessages: '排队中的消息', queueMessage: '加入队列', steerNow: '立即补充', editMessage: '编辑消息', dragToReorder: '拖拽调整顺序', moveUp: '上移', moveDown: '下移', disableQueue: '关闭排队', enableQueue: '开启排队',
  followUp: '等当前工作完成', steer: '应用到当前工作', waiting: '等待应用', applying: '正在应用', applied: '已应用', clearPending: '清除待处理输入',
  computer: '当前电脑', model: '模型', reasoning: '推理', context: '上下文使用量', compact: '压缩上下文', export: '导出 Rollout', fork: '从这里创建分支',
  contextNotReported: '模型尚未返回用量。',
  archive: '归档会话', stopAndArchive: '停止并归档', unarchive: '恢复会话', archiveReadOnly: '会话已归档，可以查看历史记录。', restoreSession: '恢复会话', automationArchivedTarget: '请先恢复目标会话，再启用。', automationNotFound: '这个自动任务已不存在。', bindArchivedTarget: '请先恢复这个会话，再绑定聊天。', sessionAutomations: '定时任务与事件唤醒', sessionAutomationsMore: '另有 {count} 项', pin: '固定会话', unpin: '取消固定', rename: '重命名会话', older: '加载更早的消息', details: '查看详情',
  privateSession: '私密会话', makeSessionPrivate: '设为私密', makeSessionNonPrivate: '取消私密',
  welcome: '今天想一起做些什么？',
  setup: '配置 Bot', setupModels: '配置模型', setupAgent: '创建 Bot',
  connect: '连接',
  loginStart: '登录时启动', keepRunning: '关闭窗口后继续运行', desktopOnly: '可在 Astral 桌面应用中设置。', inputDefault: '工作期间收到新消息时',
  theme: '主题', language: '语言', system: '跟随系统', light: '浅色', dark: '深色', allow: '允许', deny: '拒绝', approval: '需要你做出决定',
  attach: '添加附件', upload: '正在添加附件…', attachmentError: '添加附件失败', historicalImage: '已保存在会话中的图片',
  originalFile: '原文件', originalFileUnavailable: '请检查原文件和本机连接，重新选择文件。',
  attachmentComputerChanged: '所选电脑已变更，请重新选择文件。',
  originalComputerChanged: '请切回原文件所在的电脑，或移除原文件后重新添加。',
  noSessions: '还没有会话。', noResults: '没有匹配的会话。', agent: 'Bot', saved: '已保存', create: '创建', instructions: '说明',
  newComputer: '添加电脑', useLocal: '使用本机', localContainer: '使用本机容器', remote: '连接其他机器', useContainer: '使用容器',
  waitingComputer: '等待电脑接入', assign: '分配给 Bot', commandHint: '在目标机器运行此命令，它会注册为一台独立的电脑。',
  defaultModel: '默认模型', defaultComputer: '默认电脑', allowedComputers: '允许使用的电脑', conversations: '关联会话',
  providers: '服务商', profiles: '模型配置', apiKey: 'API Key', endpoint: 'Base URL', protocol: '协议', dialect: '模型服务商', verify: '验证工具调用',
  contextWindow: '上下文窗口', maxOutput: '最大输出 Token', reset: '使用推荐值', overrides: '自定义值', recommendations: '推荐值',
  disconnect: '退出登录', loading: '加载中…', empty: '暂无内容。', inspect: '查看', result: '结果', source: '来源', terminal: '终端输出',
}
export function createAstralI18n(locale = 'zh') {
  return createI18n({ legacy: false, locale, fallbackLocale: 'en', messages: { en, zh } })
}
