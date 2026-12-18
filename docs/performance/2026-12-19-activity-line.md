# 聊天活动行与工具参数预览

基线为 Astral `91f9378`，候选为本次活动行改动。两者固定 Core `d770bb7`，在同一台 Apple M2 上测试。下列观测分别覆盖 Host、SSE 预览和 Web，不能相加推算端到端延迟。

## 运行状态

用本地模型传输和真实 SSE 订阅验证了无观察者、两个观察者、旧版指定模型、跟随当前模型、关闭和 ACP 场景。每个场景只收到 1 次主生成请求。收到第一个可读推理片段后才出现思考状态，原生标题、工具准备和正文输出分别更新或清除它。

在 Go 1.26.4、GOMAXPROCS=8、GOGC=100 下，各版使用 5 个进程，每个进程测 15 轮。每轮向活动订阅交付 100 次 Run、6,400 个推理片段、51,200 个工具参数片段和 3,200 对工具开始与结束事件。两版均屏蔽辅助模型的网络调度，单独测量活动观察器。

| 指标 | 基线 | 候选 |
| --- | ---: | ---: |
| 墙钟 P50 / P95，ms | 6.07 / 8.61 | 1.75 / 2.06 |
| 进程 CPU 时间 P50，ms | 6.05 | 1.76 |
| 每轮累计分配中位数，字节 | 39,784 | 18,984 |
| GC 后活跃堆中位数，MB | 3.268 | 3.264 |
| 峰值 RSS 中位数，MB | 31.88 | 32.00 |

候选的末 5 轮与前 5 轮 GC 后堆相差 48 字节。进程峰值包含夹具启动。表格没有计入参数预览、网络传输和浏览器开销。

## SSE 与浏览器

预览按请求和内容索引区分并行调用。每个文件调用最多检查 1,024 字节的参数前缀，完整文件名出现后立即释放前缀。后续片段沿用原有事件，不重复附加提示。单独测量服务端预览提取，每批 32 次调用后交错追加 8,192 个各 256 字节的参数片段。3 次运行的每批耗时中位数为 90.4 微秒，累计分配 6,920 字节。该微基准不包含 SSE 序列化。

Chrome 加载实际 Transcript 组件，以内存事件模拟 32 个并行文件调用。发送 32 个初始分片后追加 2 MiB 参数，每 16 片让出一次微任务。两版各预热 3 轮、测量 15 轮，计时包括 Web 接收事件、累计用量和 Vue 更新。每轮前后通过 DevTools 触发 GC。

| 指标 | 基线 | 候选 |
| --- | ---: | ---: |
| 墙钟 P50 / P95，ms | 16.6 / 17.5 | 16.5 / 17.0 |
| 主线程任务 CPU 时间 P50，ms | 17.76 | 17.94 |
| GC 后页面 JS 堆中位数，MB | 8.97 | 9.02 |
| 当前请求预览的 JSON 长度，字符 | 1,386 | 2,848 |
| 文件名确定后的 Transcript / ActivityLine 更新次数 | 0 / 0 | 0 / 0 |

新增预览保存 32 个工具名和文件名。两版均累计 2,105,344 字节用于实时输出估算。预览的 JSON 长度仅用于检查是否保留正文，不能代替堆占用。计时不包含远端模型延迟，也不覆盖所有并发规模。

## 仓库内可复验的检查

以下命令覆盖预览微基准、HTTP 订阅、正文不引起活动刷新、旧配置与开关、时序和交接分隔线。表中的 Host 与 Chrome 对照使用本地测量夹具。

```sh
GOWORK=off go test ./internal/harness -run '^$' -bench BenchmarkToolPreviewStream -benchmem -benchtime 500ms -count 3
GOWORK=off go test -race ./internal/harness ./internal/httpapi -run 'Test(ToolPreview|Activity|LiveActivity|RunProgress|Timeline|RetiredActivity)' -count 2
pnpm exec vitest run apps/web/src/lib/tool-activity.test.ts apps/web/src/lib/session-state.test.ts apps/web/src/components/ActivityLine.test.ts apps/web/src/components/CompactionDivider.test.ts apps/web/src/components/RunProgress.test.ts
```
