# Host 提示、时间和网页搜索的请求开销

在同一台 Apple M2 上对比 Astral `7052476` 和本 PR 的 Host 实现。两版固定使用 `astral-core d770bb731cd6`、Go 1.26.4、`GOWORK=off GOMAXPROCS=8 GOGC=100`。模型由本机接收器模拟，不计真实模型推理和公网等待。

## 从 Prompt 到 Run 结束

初版按旧、新、新、旧、旧、新的顺序各起独立进程。根据分配采样改进 Run ID 读取后，使用同一份基线和相同夹具，把新版的三批全部重跑。下表采用最终复测值。每个进程运行 20 轮，从已打开会话的 `Prompt` 计时到 `Run.Wait` 返回，包含请求准备、传输、模拟响应和提交。表中墙钟时间是每版 60 次的 P50 / P95。CPU 时间和累计分配按每进程 20 轮合计取中位数，堆为每进程最后一次测量 GC 后的活跃堆中位数。RSS 取各进程生命周期峰值的最大值，包含夹具初始化。内存使用十进制 MB。

| 场景 | 版本 | 墙钟 ms | CPU ms | 累计分配 MB | GC 后堆 MB | 峰值 RSS MB |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| 900k 含图 | 旧 | 166.12 / 167.96 | 1,114 | 618.5 | 57.75 | 237.7 |
| | 新 | 166.91 / 168.81 | 1,115 | 618.8 | 57.74 | 238.0 |
| 短对话 | 旧 | 5.83 / 6.50 | 157 | 37.2 | 3.65 | 39.9 |
| | 新 | 5.74 / 6.15 | 156 | 37.0 | 3.64 | 40.6 |
| 每轮变更工作区指导 | 旧 | 6.50 / 7.12 | 178 | 45.5 | 3.73 | 40.3 |
| | 新 | 6.54 / 7.10 | 177 | 45.6 | 3.89 | 40.9 |
| 8 条长搜索摘要 | 旧 | 61.34 / 65.14 | 1,462 | 503.9 | 10.30 | 63.0 |
| | 新 | 26.79 / 28.34 | 681 | 196.9 | 7.20 | 52.0 |

### 长上下文

沿用 `TestHostSuccessScaledContext` 和同一份混合文本、227 张图片的种子。每轮由独立接收进程读完整请求、校验 JSON 并计算摘要。扣除接收器区间，旧版和新版的本地耗时中位数分别为 31.69 和 31.63 ms。第一轮墙钟中位数 164.22 → 161.64 ms，末 5 轮 166.23 → 167.13 ms。20 轮内不人为触发 GC，活跃堆在最终校验后测量。

在各版本的干净目录下运行以下命令，`SEED` 指向用 `python3 scripts/generate-performance-seed.py --output "$SEED"` 生成的同一文件，每批使用独立的 `OUT` 目录。

```sh
export GOWORK=off GOMAXPROCS=8 GOGC=100
go test -tags=astral_prepared_execution -c -o "$OUT/host.test" ./internal/harness
cd internal/harness
ASTRAL_SUCCESS_SCALED_HOST=900k ASTRAL_SUCCESS_SCALED_HOST_MODE=prompt \
ASTRAL_SUCCESS_SCALED_HOST_TEXT_STYLE=mixed ASTRAL_SUCCESS_SCALED_HOST_ROUNDS=20 \
ASTRAL_SUCCESS_SCALED_RECEIVER=process ASTRAL_SUCCESS_SCALED_SEED="$SEED" \
ASTRAL_SUCCESS_SCALED_HOST_OUTPUT="$OUT/scaled" ASTRAL_PERFORMANCE_OUTPUT="$OUT/resources" \
"$OUT/host.test" -test.run='^TestHostSuccessScaledContext$' -test.timeout=200s
```

### 时间提示、环境更新和搜索

另用同一份临时 Go test overlay 调用 `internal/harness` 的 `newFixture(t, 1, ...)`。每轮输入 `check`，模拟模型最终回复 `done`。清空测试接收器保留的请求字节，每 5 轮在计时外执行 GC。CPU 与 RSS 取自 `getrusage`，累计分配与 GC 后堆取自 `runtime.ReadMemStats`。

- 短对话连续使用同一会话。新版第 5、10、15、20 轮 GC 后堆分别为 3.58、3.63、3.63、3.64 MB。
- 工作区场景在每次请求前重写同一目录下的 `AGENTS.md`，让 Host 执行真实发现和快照更新。新版各检查点堆为 3.60、3.70、3.72、3.89 MB。该场景每次都会增加一份持久快照，旧版同一时段从 3.59 增至 3.73 MB。
- 搜索每轮用新会话，首个模型请求发起 `web_search`，本地 Tavily 模拟服务返回 8 条结果，每条 content 为 `大abc` 重复 2,000 次。测量包含两次模型请求及其间的工具执行。保留的会话从 5 个增加到 20 个，旧版堆从 5.53 增至 10.30 MB，新版从 4.50 增至 7.20 MB。收益主要来自工具结果缩短，Computer API 直接读取原摘要时仍需传输完整内容。

短对话首轮接收器重编码的请求从 16,041 降到 14,080 字节。每次新 Run 的时间提示约占 128 字节，连续 20 次 Run 后请求从 17,884 变为 18,355 字节。时间按请求追加，旧前缀保持稳定，同一短 Run 的后续工具批次不会每步追加。这是给模型提供当前时间的持续成本。

### 工具结果后的额外复制

在相同的 20 轮搜索夹具中额外用 `-test.memprofilerate=1024` 采样，再用 `go tool pprof -alloc_space -focus=collectContext` 限定到 Host 的请求准备路径。初版 `1c0fa7e` 为读取 Run ID 调用 `Session.Snapshot()`，这条调用链估计累计分配约 586 KiB，其中约 544 KiB 来自复制工具记录。图片和工具参数越大，额外复制越多。

最终版本在正常请求中直接使用 Host 已记录的 Run ID。根会话和子代理共用这条路径，只有根会话统计并展示输出量。只有缺失运行记录时才再读取快照。复测中该路径已没有快照复制样本。分配采样与上表计时分开执行。

### IM 工具声明

单独使用 Telegram 模拟会话和本地 SQLite，比较 `Service.MessageTool`，固定 `GOMAXPROCS=2`，预热 100 次，每版两个进程，每进程三批，每批 3,000 次。工具描述与参数增加 350 字节。预生成六份内置声明后，每次读取的中位时间由 47.81 降至 24.92 µs，每批 CPU 时间从 237.9 降到 114.3 ms，累计分配从 59.8 降到 21.5 MB，GC 后堆从 3.56 降到 3.48 MB，峰值 RSS 从 41.6 降到 37.3 MB。每进程三批的 GC 后堆变化均在 12 KB 以内。测量仅覆盖本地声明读取，未向 IM 平台发送消息。
