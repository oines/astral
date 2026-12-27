# 嵌入 Astral Web

发行包采用 ESM，按同一发行版本配套安装。只需要 HTTP API 时，单独安装 `astral-sdk-X.Y.Z.tgz` 即可。它提供 `@astral/sdk` 的类型与请求函数、`@astral/sdk/transport` 的 `createClient` 以及 `@astral/sdk/openapi.json`。可选的 `@astral/sdk/colada` 供 Pinia Colada 使用。

使用完整 Web 时，同时安装 `astral-web-X.Y.Z.tgz` 和同版本 SDK。项目应提供满足包内 peerDependencies 的 Vue、Vue Router、Pinia、Pinia Colada 和 Vue I18n。浏览器入口示例与官方 Web 采用相同的应用工厂。

```ts
import { createAstralApp } from '@astral/web'
import '@astral/web/style.css'

createAstralApp().mount('#app')
```

默认启动自托管认证、引导和路由。`style.css` 包含全局样式，默认按 `#app` 全页布局，主题由文档根元素的 `data-theme` 控制。宿主使用其他容器时应为它指定高度。

## 自定义宿主

[独立 Vue 示例](consumer/main.ts) 展示了自有路由、工作区切换和 Bot 创建、删除接口。[示例根组件](consumer/Shell.vue) 在首次进入时显示自己的引导，随后复用会话页面和设置。公开组件、Stores 和 Composables 见 [src/index.ts](src/index.ts)。

- 用 `createAstralApp({ root, router, paths })` 组装应用，或者在自己的 Vue 实例挂载前调用一次 `installAstral(app, options)`。安装函数创建独立的 Pinia、查询缓存和 i18n，安装指定的路由器。宿主传入的路由器由宿主管理。
- `paths` 指定首页、会话、定时任务与设置路径。自定义路由可直接挂载 `ChatPage`，默认读取 `:id`，也可传入 `session-id`。`SettingsPage` 读取 `:section`。页面分别提供 `sidebar` 和 `navigation` 插槽。电脑管理面板可由 `computers` 组件替换。
- 通过 `features` 选择内置视图和自动请求。各项默认开启。比如 `features: { wakeEndpoints: false }` 保留定时任务，关闭事件唤醒的入口和订阅。再关闭 `schedules` 会隐藏整个计划页。Bot 设置可分别关闭 `channels`、`search`、`botTokens` 和 `acpTokens`。
- `selectComputer` 与 `files` 默认跟随 `computers`，可单独设置。关闭 `selectComputer` 后，聊天使用服务端选定的电脑，仍能上传附件。关闭 `computers` 会隐藏电脑管理并跳过默认引导，自定义 `onboarding` 仍有效。仅保留聊天中的电脑选择时，使用 `features: { computers: false, selectComputer: true }`，服务端要开放 `Routes.Computers` 和 `Routes.SelectComputer`。两个选项都关闭时停止刷新电脑列表。
- `attachments` 默认跟随 `files`。只允许上传和查看已引用的附件时，使用 `features: { files: false, attachments: true }`，服务端开启电脑服务与 `Routes.Attachments`，不挂载 `Routes.Files`。后者控制目录浏览和按路径读取。两项都关掉仍能查看聊天历史中的冻结图片。使用 `inlineFileImages: false` 可以等用户点击预览后再读取原图。
- `settings` 指定保留的设置分区，同时限制直接访问设置页地址。例如 `settings: ['general', 'agents', 'usage']` 只保留通用、Bot 与用量。用量查询由服务端的 `Routes.ModelUsage` 单独控制。传入 `identity` 时内置界面会跳过本机和部署专属设置。
- 如果多人共用一个工作区，可提供 `personalPreferences.read()` 和 `personalPreferences.update(patch)`，由宿主按当前身份读取和保存主题、语言及运行时输入方式。两者均返回这三项的完整值。定时任务使用的时区仍属于工作区。
- 服务端未开启 `Routes.Diagnostics` 时，传入 `features: { diagnostics: false }` 隐藏会话菜单和归档页面中的导出入口。这些选项只控制前端，宿主仍需在服务端选择开放的接口并校验权限。
- 已完成外部认证时传入 `identity: { user, workspace }`，并用 `onUnauthorized` 或 `AstralRoot` 的 `signed-out` 插槽处理会话失效。身份标识只用于区分前端状态。服务端应独立识别请求身份、授权工作区和开放的操作。
- `onboarding(bootstrap)` 返回 true 时展示 `AstralRoot` 的 `onboarding` 插槽。`BotForm` 仅提交表单数据，宿主处理 `submit` 和 `cancel`。复用设置页时可提供 `createBot(input)` 与 `deleteBot(bot)`，由宿主决定怎样提交，未替换的操作沿用官方接口。
- `connection.baseURL` 可填可信的同源路径前缀或绝对地址，省略末尾的 `/api/v1`。SDK 与认证使用 `connection.fetch`，订阅使用 `connection.eventSource`。默认同源凭据，`credentials: 'include'` 同时启用跨源 EventSource 凭据。原生图片、媒体、下载及 SSE 无法自动复用自定义 fetch 请求头，需要时分别提供 `resourceURL` 和 `eventSource`。避免将长期凭据放进 URL。
- 将一次挂载的功能选择、连接与身份视为固定值。用 `const view = mountAstral(target, options)` 挂载，换用户或工作区时调用 `view.replace(nextOptions)`。此操作卸载旧应用、取消内置请求和订阅、清空内存草稿并使用新的查询缓存。离开时调用 `view.unmount()`。宿主自行发起的异步工作由宿主取消。

## 构建和验收

在仓库根目录安装依赖并完成 OpenAPI 与 SDK 生成后运行以下命令。

```sh
GOWORK=off pnpm pack:web
GOWORK=off pnpm test:web-package
```

第一条命令在 `dist/packages/` 生成两份可安装的包。版本来自仓库发行版本，可通过 `ASTRAL_RELEASE_VERSION` 指定。第二条命令重新打包，在仓库外独立安装 SDK 与 Vue 示例，执行类型检查、Vite 构建和浏览器验收。验收使用本地 HTTP 和 SSE 测试服务，检查功能开关对订阅与轮询的影响、自定义引导与 Bot 操作、相同会话 ID 的工作区隔离、断线重连和官方认证失效。需要已安装的 Google Chrome，也可通过 `CHROME_BIN` 指定 Chromium 可执行文件。
