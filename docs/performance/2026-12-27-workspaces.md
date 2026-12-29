# Workspace 与请求生命周期对照

在同一台 Apple M2、24 GiB、macOS 27.3、Go 1.26.4 上运行，固定 `GOWORK=off GOMAXPROCS=8 GOGC=100`。全部输入为合成数据，模型接收器在本机单独进程中读取并校验真实 HTTP 请求。MB 按 1,000,000 字节计，分位数用最近秩。

- 基线为 Astral `f8cebd4` / Core `31be9f7`，Harness 测试程序 SHA-256 为 `3288333b19318b76d5ec3073b2090b7bd7f5ad527b5a7a90e5b955c0a10728f9`。
- 初测使用工作区中后来提交于 `feb44d5` 的 Harness 运行路径和 Core `afb9f5f`，当时尚未加入模型列表 API。程序 SHA-256 为 `d72a6af2dbc05ad0ff4fd607f61939e440038e55e183339cf84a72ba3b494712`。
- 复测固定 Astral `a1ae229` / Core `c64d47b`，程序 SHA-256 为 `417784a54867a9a56907eff53f17c6755394d8bc41e87121dd05204b89fc8e7d`。Core 从初测至复测仅变更测试、测量工具和文档。

## 900k 混合上下文

每批新进程、227 张 PNG、20 次独立输入，逐轮核对请求摘要和重建字节。首批每侧三组，顺序为旧、新、旧、新、新、旧。复测为新、旧、旧、新。墙钟和扣除接收器后的时间按轮统计，冷开、CPU、累计分配及运行中强制 GC 后活跃堆列每批中位数。RSS 为加载及校准开始后、事后校验前记录的进程峰值，各批逐一列出。

| SQLite | 墙钟 p50 ms | p95 | 扣接收器 p50 ms | p95 | 冷开 ms | 20 轮 CPU ms | 分配 MB | 活跃堆 MB | 峰值 RSS MB |
|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| 初测旧版 | 167.34 | 175.06 | 33.47 | 35.38 | 432.66 | 1167.18 | 618.54 | 57.76 | 192.2 / 215.2 / 191.8 |
| 初测新版 | 166.62 | 175.37 | 32.26 | 35.54 | 457.91 | 1151.34 | 618.67 | 57.78 | 238.8 / 239.0 / 213.3 |
| 复测旧版 | 167.23 | 172.04 | 33.30 | 35.42 | 444.51 | 1141.68 | 619.06 | 50.40 | 215.3 / 237.8 |
| 复测新版 | 167.74 | 174.43 | 33.06 | 35.69 | 444.33 | 1159.90 | 618.70 | 57.79 | 192.8 / 227.9 |

初测两版全部首轮为 899,584 tokens。每批 20 轮 SQLite 数据库文件增长均为 315,392 B，WAL 增长均为 247,200 B。Host 各轮 OS 归属写入之和为旧版 13.30–13.33 MB、新版 13.30–13.38 MB。写入量包含重复写同一页，文件增长量单独统计。

初测每批的 RSS 高水位在第一轮结束时就已达到，之后 19 轮没有再增加。单独开启 CPU 和分配采样后，两个版本整进程累计分配的头两项都是 `bytes.growSlice`（30.6% / 29.8%）和 `encoding/json.Marshal`（26.8% / 26.6%）。统计包含生成数据和事后重建。未发现持续持有整段新上下文的证据。采样运行不纳入计时。

另外用 `GODEBUG=gctrace=1` 将每进程负载缩短为 1 轮，各跑四次。旧版 RSS 峰值 212.5–237.8 MB，新版 209.1–238.9 MB。各自最高一次 GC 前堆均为 244 MB。最终程序交替两轮的 RSS 高水位也没有复现初测相同方向的差距。五批合计的批次峰值中位数仍有差异（215.2 → 227.9 MB），配置容量时应预留冷开和校准的瞬时内存。

在同一个最终程序上另跑一次 PostgreSQL 17，20 轮重建和 HTTP 校验通过。正文在首尾均为 227 份、14,941,594 B，数据库交换 1,995 次，发送 776,650 B、接收 678,171 B。此复验与其他本地测试并行，未并入计时结果。

## 其他 SQLite 工作负载

采用初测程序，每项取三个独立进程，100 轮复测为五个进程，长期回放每版一个进程。表中取整进程窗口中位数和最大墙钟、CPU 和分配中位数、测试退出时 GC 后堆中位数、进程 RSS 最大值、Darwin 进程计数归属读写中位数。0.00 表示低于显示精度或操作系统没有计入，受缓存和写回影响。

| 场景 | 版本 | 墙钟 ms | 最大 ms | CPU ms | 分配 MB | GC 后堆 MB | RSS MB | 读 MB | 写 MB |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|
| 100 轮 | 旧 | 2801.56 | 2849.41 | 4542.16 | 1182.89 | 3.81 | 52.07 | 0.00 | 145.64 |
| 100 轮 | 新 | 3004.13 | 3970.77 | 4593.85 | 1181.48 | 4.03 | 54.38 | 0.00 | 145.72 |
| 100 轮复测 | 旧 | 2797.13 | 3148.78 | 4484.52 | 1183.07 | 3.95 | 52.95 | 0.00 | 145.43 |
| 100 轮复测 | 新 | 2750.66 | 2811.37 | 4456.27 | 1182.55 | 3.84 | 53.69 | 0.00 | 145.77 |
| 独立 Fork | 旧 | 103.25 | 106.83 | 131.48 | 21.16 | 3.21 | 38.27 | 0.02 | 4.58 |
| 独立 Fork | 新 | 104.69 | 123.59 | 133.33 | 21.40 | 3.25 | 39.50 | 0.02 | 4.58 |
| 删除恢复 | 旧 | 66.27 | 66.58 | 69.20 | 7.93 | 3.10 | 34.26 | 0.03 | 3.40 |
| 删除恢复 | 新 | 63.07 | 79.53 | 67.96 | 7.98 | 3.13 | 35.49 | 0.03 | 3.40 |
| 环境重启去重 | 旧 | 116.26 | 116.56 | 145.55 | 24.80 | 3.34 | 39.93 | 0.05 | 3.96 |
| 环境重启去重 | 新 | 117.28 | 147.08 | 143.56 | 25.04 | 3.38 | 41.04 | 0.05 | 3.95 |
| 中断继续 | 旧 | 51.18 | 51.33 | 57.54 | 9.07 | 3.19 | 35.86 | 0.02 | 2.02 |
| 中断继续 | 新 | 51.75 | 53.64 | 55.82 | 8.96 | 3.20 | 36.60 | 0.02 | 2.02 |
| 冻结请求重试 | 旧 | 1065.14 | 1065.45 | 309.63 | 15.91 | 3.20 | 36.54 | 0.00 | 2.24 |
| 冻结请求重试 | 新 | 1061.01 | 1062.84 | 284.21 | 15.87 | 3.26 | 38.27 | 0.00 | 2.24 |
| 长期回放 | 旧 | 63176.82 | 63176.82 | 76725.39 | 34031.99 | 3.75 | 112.30 | 0.01 | 2209.96 |
| 长期回放 | 新 | 59293.04 | 59293.04 | 73119.86 | 34019.96 | 3.76 | 114.72 | 5.40 | 2210.56 |

100 轮初测新版有一次 3.97 s 慢样本。独立采样中两版 CPU 最大项均为 `runtime.pthread_cond_signal`（35.8% / 35.5%），累计分配最大项均为 JSON 编码。反向交替复测未重现初测差距，不能据此断言单次慢样本的原因。

长期回放每版执行 2,000 次普通请求、1,000 次图文工具返回、20 次压缩。去重正文均为 131,394,004 B，900 份旧文本及图片在诊断 GC 后活跃引用均为零。保持会话打开时，GC 后堆 3.92 → 3.93 MB，数据库 155.20 → 155.62 MB，WAL 4.42 → 4.41 MB。第 250 / 500 / 750 / 1,000 步 RSS 为 100.1 / 109.3 / 111.0 / 111.2 MB 与 99.4 / 112.3 / 114.1 / 114.4 MB。关闭并在热连接池上重开读取 12.21 → 12.09 ms。

## 同进程双 Workspace

使用公开 Open、UpdateBot 和 Close。预热后，两个 Workspace 并行开库、更新同 ID 的不同 Bot 并关闭，重复 25 组。PostgreSQL 共享连接池，主机端指标不包含数据库进程。两个后端使用同一测试进程，峰值 RSS 是进程启动以来的高水位。旧版没有对应的生产组装入口。

| 后端 | 双 Workspace p50 / p95 ms | 25 组 CPU ms | 分配 MB | GC 后堆 MB | 峰值 RSS MB | 归属读 / 写 MB | 协程前后 |
|---|---:|---:|---:|---:|---:|---:|---:|
| SQLite | 5.87 / 7.04 | 294.12 | 7.59 | 3.36 | 35.82 | 0.84 / 8.87 | 3 → 3 |
| PostgreSQL 17 | 4.84 / 8.44 | 89.11 | 8.83 | 3.66 | 37.75 | 0.01 / 0.20 | 4 → 4 |

[PostgreSQL 900k 细项](2026-12-27-host-postgres.md)包含服务端资源、WAL、传输字节与数据库交换次数。[Core 对照](https://github.com/oines/astral-core/blob/c64d47bb0367a2d11423256f518b785d844124e3/docs/benchmarks/2026-12-27-store-postgres.md)覆盖原生存储、共享与独立分支及回收。模型服务和数据库均位于本机，延迟不能直接外推到跨机部署。

## 复现

分别在旧版与新版的检出目录执行。每次测试使用新的输出目录。对 100 轮或 900k 独立设置 `ASTRAL_PERFORMANCE_PROFILE=1` 获取 CPU 与分配采样。

```sh
export GOWORK=off GOMAXPROCS=8 GOGC=100
d=$(mktemp -d)
go test -mod=readonly -tags=astral_prepared_execution -c -o "$d/harness.test" ./internal/harness
python3 scripts/generate-performance-seed.py --output "$d/seed"
cd internal/harness
ASTRAL_SUCCESS_SCALED_HOST=900k ASTRAL_SUCCESS_SCALED_HOST_MODE=prompt \
ASTRAL_SUCCESS_SCALED_HOST_TEXT_STYLE=mixed ASTRAL_SUCCESS_SCALED_HOST_ROUNDS=20 \
ASTRAL_SUCCESS_SCALED_RECEIVER=process ASTRAL_SUCCESS_SCALED_SEED="$d/seed" \
ASTRAL_SUCCESS_SCALED_HOST_OUTPUT="$d/scaled" ASTRAL_PERFORMANCE_OUTPUT="$d/resources" \
"$d/harness.test" -test.run='^TestHostSuccessScaledContext$' -test.timeout=200s
ASTRAL_MEMORY_REPLAY=1 ASTRAL_MEMORY_OUTPUT="$d/replay" ASTRAL_PERFORMANCE_OUTPUT="$d/longrun" \
"$d/harness.test" -test.run='^TestSQLiteLongRunMemoryReplay$' -test.timeout=10m
export ASTRAL_FALLBACK_PERF=1 ASTRAL_FALLBACK_PERF_STEPS=100
for test in ModelFallbackRepeatedPerformance ForkClonesSelectedHistoryIntoIndependentRollout DeleteAgentResumesBeforeAndAfterCoreCleanup EnvironmentInitializationDedupAndReadsAcrossRestart InterruptedWorkWithoutQueueCanContinueAfterRestart ModelUpdatesPreserveFrozenNetworkRetryAndApplyAtNextActivation
do
  ASTRAL_PERFORMANCE_OUTPUT="$d/$test" "$d/harness.test" -test.run="^Test${test}$"
done
```

新版另在仓库根目录设置指向测试库的 `ASTRAL_TEST_POSTGRES` 并运行 `ASTRAL_WORKSPACE_CYCLES=1 GOWORK=off GOMAXPROCS=8 GOGC=100 go test -count=1 -v ./host -run '^TestWorkspaceCycles$'`。
