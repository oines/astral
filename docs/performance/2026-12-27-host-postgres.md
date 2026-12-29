# PostgreSQL 上的 900k 含图 Host 请求

在同一台 Apple M2（24 GiB，macOS 27.3 arm64）上，用 Go 1.26.4 和 PostgreSQL 17.12 的本机 Unix socket 串行运行三个独立进程。每批新建 Host 和 Core 的独立 schema，通过同一个四连接池完成 20 轮请求。数据库使用 128 MB shared buffers，开启 fsync、synchronous_commit 和 full_page_writes。

本次使用 Astral 持久化 `1bb515d`、测试夹具 `4b61809` 及同一工作区当时的 Harness 组装改动，Core 为 `34d06f9`。本地 go.work 构建的测试二进制 SHA-256 为 `6c9ed271d13942ce3af7d4611c8b1e77078535bfe959dcfb04a6fa0acfc57dd7`。旧版 `f8cebd4` 没有 PostgreSQL 后端，本表记录新路径的绝对成本。SQLite 的改前改后比较应单独进行。

## 验证结果

使用公开合成的 227 张 128 × 128 PNG、混合代码与文本、真实回环电脑和独立的 HTTP 模型接收进程。三批首轮 SDK 估算为 899,582、899,581、899,584 tokens。每次使用新输入 ID。60 次请求都在计时后验证了重建摘要和实际 HTTP 请求字节，见[逐轮记录](2026-12-27-host-postgres.tsv)。

从 Host 提交到观察到持久 RunEnd 为止，60 轮墙钟 P50 / P95 / 最大值为 167.70 / 193.46 / 196.54 ms，扣除完整模拟接收器往返后为 32.73 / 39.33 / 46.41 ms。各分位采用最近秩。Host 每轮 CPU 时间为 54.88 / 60.20 / 65.65 ms，累计分配为 31.00 / 31.22 / 31.41 MB。所有 MB 采用十进制。

| 批次 | 新建运行时并打开已有上下文，墙钟 / CPU ms | 20 轮 Host CPU ms | 累计分配 MB | 校验后 GC 活跃堆 MB | 校验前峰值 RSS MB | 首 5 / 末 5 轮自然堆均值 MB |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 447.36 / 452.53 | 1098.65 | 619.53 | 58.15 | 239.75 | 53.55 / 60.08 |
| 2 | 446.33 / 451.54 | 1103.72 | 620.49 | 58.15 | 242.40 | 55.95 / 55.25 |
| 3 | 453.84 / 461.66 | 1094.28 | 618.78 | 43.45 | 242.50 | 55.72 / 55.24 |

打开已有上下文时数据库和系统缓存可能仍然是热的。峰值 RSS 包含夹具构造，按进程高水位读取。只在全部校验后强制 GC，窗口内自然堆的变化受回收时点影响，20 轮不能代表长期运行趋势。

## 数据库占用、传输与 I/O

每批在提交首轮前和第 20 轮结束后采样，排除播种与事后重建。三批的可共享正文均为 227 个、14,941,594 B、227 次引用，前后无增长。占用按两个 schema 的普通表和序列计算，包含索引及 TOAST。WAL 按集群插入位点差计算，可能含并发后台活动。

| 批次 | Host / Core 占用增量 B | WAL 增量 B | 客户端发送 / 接收 B | 请求响应交换次数 |
| --- | ---: | ---: | ---: | ---: |
| 1 | 0 / 614400 | 633664 | 778756 / 678185 | 1998 |
| 2 | 0 / 589824 | 634016 | 776126 / 676241 | 1993 |
| 3 | 0 / 598016 | 633896 | 776142 / 677860 | 1993 |

按每条数据库连接上收到响应后的第一笔写入计一次交换，同一批次分多次写入只计一次。独立监测连接不参与计数。每轮平均约 100 次交换，部署到高延迟网络前需用目标网络重测。

| 批次 | PostgreSQL CPU ms | PostgreSQL 端点 RSS 合计 MB，前 / 后 | PostgreSQL 归属读 / 写 B |
| --- | ---: | ---: | ---: |
| 1 | 76.89 | 144.82 / 152.32 | 327680 / 3244032 |
| 2 | 76.57 | 119.05 / 126.83 | 360448 / 3244032 |
| 3 | 70.66 | 140.17 / 146.55 | 278528 / 3244032 |

通过 Darwin 的 proc_pid_rusage 分别读取四个应用连接对应的 PostgreSQL 进程，以及 checkpointer、background writer、walwriter 的端点计数。测量窗口前后核对同一组 PID。进程 RSS 求和会重复计算共享页。Host 在 60 个计时区间的 OS 归属读写均为零。磁盘计数包含进程在窗口内实际被归属的存储读写，受缓存和延迟写回影响，不能换算成设备写放大。

## 复现

准备独占测试用的 PostgreSQL 实例，连接角色必须能创建 schema。夹具只删除本次随机生成的两个 schema。在仓库根目录执行以下命令，使用已锁定的同版 Core。只有数据库和测试进程在同一台机器并可读取进程计数时，才设置 `ASTRAL_SCALED_LOCAL_POSTGRES=1`，否则省略该行。未设置 `ASTRAL_SCALED_POSTGRES` 时仍运行原 SQLite 路径。

```sh
export GOMAXPROCS=8 GOGC=100
export ASTRAL_SCALED_POSTGRES='host=/path/to/socket port=54743 dbname=perftest sslmode=disable'
export ASTRAL_SCALED_LOCAL_POSTGRES=1
export ASTRAL_SUCCESS_SCALED_HOST=900k ASTRAL_SUCCESS_SCALED_HOST_MODE=prompt
export ASTRAL_SUCCESS_SCALED_HOST_TEXT_STYLE=mixed ASTRAL_SUCCESS_SCALED_HOST_ROUNDS=20
export ASTRAL_SUCCESS_SCALED_RECEIVER=process
work=$(mktemp -d)
export ASTRAL_SUCCESS_SCALED_SEED="$work/seed"
python3 scripts/generate-performance-seed.py --output "$work/seed"
go test -mod=readonly -tags astral_prepared_execution -c -o "$work/host.test" ./internal/harness
cd internal/harness
for n in 1 2 3
do
  ASTRAL_SUCCESS_SCALED_HOST_OUTPUT="$work/scaled-$n" ASTRAL_PERFORMANCE_OUTPUT="$work/process-$n" \
    "$work/host.test" -test.run='^TestHostSuccessScaledContext$' -test.timeout=200s -test.v
done
```

本次 seed 的 SHA-256 为 `cd2d68fe8d9832672797085a7f9f974ef6c39ad0922b4aac4e9ddd28b5beef7a`。每批的 `scaled-*/result.json` 记录请求、进程和数据库端点数据，`metadata.json` 记录环境、校准和冷启动时间。
