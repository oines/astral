# 共享 PostgreSQL 与本地 SQLite 的完整请求对照

固定 Astral `7968414` 和 Core `c64d47b` 为本次改动前的 PR 基线，候选为 Astral `55aedd2` 和 Core `6cdaaa7`。两侧都按 go.mod 编译。Apple M2，macOS 27.3 arm64，Go 1.26.4，GOMAXPROCS=8，GOGC=100。PostgreSQL 17.12 在本机临时集群上经 Unix socket 连接。两版分库，pgx stdlib，4 条连接。每批独立进程和命名空间。这个对照用初始化账号运行，受限角色、RLS、同 ID 并发和 10,000 个工作区的实测另见[密度报告](2026-12-28-density.md)。

## 900k 综合含图重复请求

[测试](../../internal/harness/success_scaled_host_unix_test.go)用同一份合成数据，约 90 万输入 token，包含 227 张 PNG。Host 接受输入，经 Core、模型 SDK、回环 HTTP 独立接收进程，等到 RunEnd。逐轮核对每次请求和已持久化内容。每格为基线 → 候选。每个条件各运行两批、每批 20 轮，次序和分批读数见[原始汇总](2026-12-28-shared-host.tsv)。p50、p95 为合并 40 轮后的最近秩。其余指标取两批的算术均值。MB、KB 为十进制。

“本地”扣除模型接收进程占用的时间，仍包括数据库等待。CPU 和累计分配为 20 轮的应用进程总量。活跃堆为验证后强制 GC 读数，峰值 RSS 是进程高水位。PG + 1 ms 只在测试连接每次读响应后的首次写入前增加一次 1 ms sleep，受系统定时器精度影响。这是串行等待敏感性试验，不能推断真实云网络的 p95。

| 条件 | 墙钟 p50 ms | p95 | 本地 p50 ms | p95 | CPU ms | 分配 MB | GC 后堆 MB | 峰值 RSS MB |
|---|---|---|---|---|---|---|---|---|
| SQLite | 165.14 → 165.82 | 170.72 → 168.26 | 31.20 → 31.25 | 32.31 → 32.57 | 1,108.63 → 1,112.28 | 617.82 → 618.96 | 57.78 → 53.59 | 227.47 → 215.62 |
| PG | 165.60 → 164.87 | 170.69 → 168.76 | 31.45 → 30.48 | 38.12 → 33.96 | 1,071.47 → 1,032.98 | 620.30 → 617.66 | 50.81 → 58.19 | 261.76 → 250.15 |
| PG + 1 ms | 283.33 → 197.89 | 292.43 → 208.75 | 147.44 → 63.52 | 156.63 → 74.53 | 1,390.79 → 1,083.40 | 619.75 → 618.02 | 58.16 → 58.19 | 203.59 → 287.05 |

单次冷加载在计时轮次前完成。两批的墙钟均值为 SQLite 429.94 → 430.43 ms、本地 PG 448.02 → 447.40 ms、额外延迟 PG 481.06 → 468.11 ms。样本数少，不能估算冷开尾延迟。

**峰值与持续占用。** 额外延迟样本的应用 RSS 峰值均值高出 83.46 MB。检查逐轮记录，候选两批第一轮结束时已经达到 279.46 和 293.06 MB，后续 19 轮各增不到 1 MB。该高水位包括测试种子生成、请求校准和载入。单独用 `ASTRAL_PERFORMANCE_PROFILE=1 GODEBUG=gctrace=1` 各跑一批，在 `go tool pprof -alloc_space` 中两版包含准备及末尾逐条重建校验的全进程累计分配约 9.08 → 9.04 GB，主要落在 bytes.growSlice、JSON 编码与解码。复测峰值 282.30 → 233.88 MB，验证后 GC 活跃堆 59.48 → 44.83 MB，方向与上表不同。不能把峰值波动直接归因于新缓存，也不能从两批结果承诺没有内存回归。本地 PG 活跃堆均值的增长包含基线其中一批较低的 43.47 MB。按各批原始值保留，不扣除准备阶段估计值。

### 数据库成本

交换按每条连接收到响应后发起的新一组写入计数，含运行中相关后台工作。一次交换可以包含多条 SQL。除交换按轮平均外，表中均为每批 20 轮的总量。关系文件含索引和 TOAST，数据库文件的复用、整页分配与检查点会改变增长值。PG CPU 与 IO 汇总四个连接后端及 WAL、检查点、后台写入进程的增量。IO 取 macOS 进程归属计数，异步刷盘可落在测量窗口之外，不能作为设备实际写放大。WAL 是临时集群的插入位置增量。

| 条件 | 每轮交换 | 发送 KB | 接收 KB | PG CPU ms | Core 关系增长 KB | WAL KB | PG 读 KB | PG 写 KB |
|---|---|---|---|---|---|---|---|---|
| PG | 99.60 → 27.90 | 775.9 → 751.1 | 677.4 → 306.7 | 65.88 → 51.83 | 598.0 → 380.9 | 633.9 → 694.0 | 331.8 → 284.7 | 3,260.4 → 3,334.1 |
| PG + 1 ms | 99.65 → 27.85 | 776.1 → 748.7 | 678.0 → 305.7 | 115.02 → 69.82 | 589.8 → 364.5 | 633.5 → 824.1 | 526.3 → 344.1 | 3,285.0 → 3,366.9 |

本地 PG 每轮交换减少约 72%，每批 WAL 增长约 9.5%。额外延迟的两个候选批次 WAL 分别为 694,176 B 和 954,088 B，波动较大。两组共享表已预装，批间清理命名空间后保留关系文件。基线每批建立新 schema。关系文件增长量包含空间复用差异，不用于推算单份正文占用。

两版 PostgreSQL 的每批首尾均有 227 份大字段正文、227 个引用，共 14,941,594 B。Host 关系文件在热请求窗口没有增长。SQLite 每批主文件增长 315,392 B，WAL 文件增长 247,200 B，SHM 增长 0 B。进程归属写入均值为 13.300 → 13.316 MB。未把文件增长与实际写入字节混为一项。

### 定位与改动

- 对照同一批 20 轮的网络写入和独立调用栈采样。共享表的首版仍在反复读取同一 Bot、会话、模型和连接版本。将热缓存限定在单个活动 Workspace 内，最多 32 份、每份至多 4 KiB 的原始配置字节，另有键和 map 开销。每次解码返回独立对象。事务读绕过缓存，发布变更前使对应记录失效，提交结果不确定时也失效。代际校验阻止旧查询在提交后回填。凭据不进入这个缓存。
- 在目录与配置读取优化后，中间版两批共 1,355 次交换，仍有每轮约 34 次。在连接的每次首次写入处记录调用栈，已命名会话仍反复进入标题写事务。现在先读一遍可复用的记录，只有候选会话才在写事务内重新判断并认领。模型优先级变更不存在的结果按 Bot 失效。单条维护记录删除与其他独立写入复用同一批事务绑定。未省略输入回执查询、执行授权、最终提交或请求重建。
- 详细的祖先查询计划、删枝、批写、引用计数、部分尾延迟与存储开销见 [Core 侧对照](https://github.com/oines/astral-core/blob/6cdaaa7/docs/benchmarks/2026-12-28-store-shared-postgres.md)。固定表减少大量命名空间的建表与维护开销，复合键、索引和目录投影仍增加单条记录的空间和 WAL。

## 失败与恢复

针对 SQLite 单独运行以下实际路径。每格是一整个测试进程的测量窗口，包含准备、验证和清理，运行时还有其他包做竞态测试。每版每项一次，不能据此推断耗时分布。回退用例两边都是 1 次主模型请求、200 次备用模型请求、100 次成功工具调用，结束时进程均只剩一个 goroutine。

| 场景 | 墙钟 ms | CPU ms | 分配 MB | GC 后堆 MB | 峰值 RSS MB | 归属读 MB | 归属写 MB |
|---|---|---|---|---|---|---|---|
| 100 次模型回退工具调用 | 2,742.26 → 2,665.99 | 4,594.49 → 4,263.90 | 1,185.12 → 1,179.87 | 4.04 → 4.03 | 52.54 → 53.59 | 0.10 → 0.12 | 146.85 → 145.38 |
| 独立 Fork | 94.45 → 91.67 | 119.28 → 119.72 | 21.05 → 21.06 | 3.25 → 3.25 | 38.72 → 39.31 | 0.02 → 0.02 | 4.58 → 4.58 |
| 删除中断恢复 | 59.05 → 56.92 | 57.98 → 59.37 | 7.87 → 7.91 | 3.11 → 3.13 | 34.77 → 35.26 | 0.03 → 0.03 | 2.74 → 2.74 |
| 环境去重与重开 | 115.08 → 114.70 | 139.84 → 138.36 | 25.04 → 24.89 | 3.44 → 3.36 | 39.90 → 40.08 | 0.05 → 0.05 | 3.96 → 3.96 |
| 中断后继续 | 48.59 → 42.04 | 52.05 → 51.16 | 8.97 → 9.07 | 3.26 → 3.22 | 35.88 → 36.16 | 0.02 → 0.02 | 2.02 → 2.02 |
| 冻结请求网络重试 | 1,062.88 → 1,051.85 | 227.17 → 270.88 | 16.04 → 15.66 | 3.30 → 3.23 | 38.13 → 38.11 | 0.00 → 0.00 | 2.24 → 2.24 |

首批网络重试样本的进程 CPU 增了约 44 ms。单独交替重跑各 5 个新进程，墙钟中位数 1,066.53 → 1,068.00 ms，CPU 中位数 357.48 → 362.30 ms，累计分配中位数 15.88 → 15.92 MB。另各用 `ASTRAL_PERFORMANCE_PROFILE=1`、`-test.count=3` 跑一次，CPU profile 的大头均为 pthread 唤醒和等待、系统调用和 runtime.usleep。首批差距没有稳定复现，没有调整重试时间或放宽回执校验。

## 自部署与 Desktop

用 [SQLite 升级验收](2026-12-27-upgrade.md) 的同一脚本，从 `f8cebd4` 新建数据和两份副本，使用 `55aedd2` 对应的程序分别启动。两边逻辑格式均为 `7 11`。登录与托管身份、Bot、模型、电脑、本机 Daemon、IM 游标和归档、历史、回执、附件、冻结图片、继续对话、SQLite 完整性和 DDL 对比均通过。旧版二进制 SHA-256 为 `2d9f70d55604343b6c70e23d397febc6544e9722958e70af6a0f4138e808e1ef`，候选为 `0165dfa82c09b77136294b9ac5393dadc4bcc25c8011664a45a8512c41551c7e`。模型和 Telegram 使用回环服务。Desktop 验证到进程托管和私有身份协议，未启动 Electron 窗口。

## 复现

每版在各自源码目录编译，用同一个 seed。SQLite 清除 ASTRAL_SCALED_POSTGRES，PostgreSQL 分别指向两个独立的本机临时库。仅在本地测量时启用 ASTRAL_SCALED_LOCAL_POSTGRES，避免把远端 PID 当作本机进程。生成结果目录必须是新目录。以下命令按每个版本、条件和批次分别运行。

```sh
export GOWORK=off GOMAXPROCS=8 GOGC=100
d=$(mktemp -d)
python3 scripts/generate-performance-seed.py --output "$d/seed"
go test -mod=readonly -tags astral_prepared_execution -c -o "$d/harness.test" ./internal/harness
cd internal/harness
# PostgreSQL 测量时增加下行
# export ASTRAL_SCALED_POSTGRES="$DSN" ASTRAL_SCALED_LOCAL_POSTGRES=1
ASTRAL_SUCCESS_SCALED_HOST=900k ASTRAL_SUCCESS_SCALED_HOST_MODE=prompt \
ASTRAL_SUCCESS_SCALED_HOST_TEXT_STYLE=mixed ASTRAL_SUCCESS_SCALED_HOST_ROUNDS=20 \
ASTRAL_SUCCESS_SCALED_RECEIVER=process ASTRAL_SUCCESS_SCALED_SEED="$d/seed" \
ASTRAL_SUCCESS_SCALED_HOST_OUTPUT="$d/scaled" ASTRAL_PERFORMANCE_OUTPUT="$d/resources" \
"$d/harness.test" -test.run='^TestHostSuccessScaledContext$' -test.timeout=300s
unset ASTRAL_SCALED_POSTGRES ASTRAL_SCALED_LOCAL_POSTGRES
export ASTRAL_FALLBACK_PERF=1 ASTRAL_FALLBACK_PERF_STEPS=100
for test in ModelFallbackRepeatedPerformance ForkClonesSelectedHistoryIntoIndependentRollout DeleteAgentResumesBeforeAndAfterCoreCleanup EnvironmentInitializationDedupAndReadsAcrossRestart InterruptedWorkWithoutQueueCanContinueAfterRestart ModelUpdatesPreserveFrozenNetworkRetryAndApplyAtNextActivation
do
  ASTRAL_PERFORMANCE_OUTPUT="$d/$test" "$d/harness.test" -test.run="^Test${test}$"
done
```

种子 SHA-256 为 `cd2d68fe8d9832672797085a7f9f974ef6c39ad0922b4aac4e9ddd28b5beef7a`。两侧 PG 计时程序均用 Go 的 `-overlay` 仅修改测试文件 [success_scaled_postgres_unix_test.go](../../internal/harness/success_scaled_postgres_unix_test.go)。导入 time 并在 `c.metrics.exchanges.Add(1)` 后插入下行，按条件传入 `EXTRA_PG_DELAY=0` 或 `1`。SQLite 和失败恢复测试不加 overlay。

```go
if os.Getenv("EXTRA_PG_DELAY") == "1" { time.Sleep(time.Millisecond) }
```
