# Work Graph 存储开销

测试对象是 Host 的真实读写事务。读操作包含来源权限筛选、SQL 查询、结果解码和依赖投影。这里没有启动模型、浏览器或真实用户会话。调用方计算可见会话集合、组装模型目录、按原文定位以及前端布局的时间需要另测。

[各场景测量结果（TSV）](2026-12-30-work-graph-storage.tsv) 包含样本数、耗时分布、进程 CPU、累计分配、GC 后堆、峰值 RSS、持久增长和 OS 归属 IO。表中 MB 按十进制计算。

## 已有写入路径的对照

基线为 `492278c1a618bb8f49318f8bafb8dfa7637c8df7`。候选在同一提交上加入 Host SQLite 8 和 PostgreSQL 2 的工作图谱。机器为 Apple M2，24 GB，macOS 27.3，Go 1.26.4，`GOMAXPROCS=8 GOGC=100`。对比两版都已有的 SQLite Outbox 当前记录写入，使用同一个测试、相同的持久化设置和 128 条 51,200 字节的记录，每条写三个阶段。每组独立进程，按基线、候选顺序交替执行五次。表内为五组结果的中位数。

| 每组 384 次提交 | 基线 | 候选 |
|---|---:|---:|
| 墙钟 / CPU（ms） | 303.97 / 351.98 | 293.45 / 326.27 |
| 单笔 P50 / P95（ms） | 0.755 / 0.992 | 0.723 / 0.985 |
| 累计分配（MB） | 71.26 | 71.22 |
| GC 后活跃堆 / 峰值 RSS（MB） | 2.770 / 32.801 | 2.775 / 32.555 |
| 主库增长 / 检查点前 WAL 文件（MB） | 6.865 / 24.259 | 6.865 / 24.259 |
| OS 归属写入（MB，含检查点） | 35.078 | 35.082 |

两版此路径均未写图谱，文件增长一致，累计分配接近。五组候选 GC 后活跃堆为 2.779、2.833、2.775、2.774、2.758 MB，没有随运行次数连续增长。该结果只覆盖已有的普通写入。基线没有图谱功能，下面单列新增成本。

## 图谱实际读写

每个规模都从空库开始，前半张图含一个宽分支，其直接后续中每隔一条就有一项额外的私有来源。后半张图是一条长链。每项新工作写入节点版本、引用、来源依赖和幂等回执。每 256 项提交一次，随后另做 32 笔独立提交。除历史视图外，读取方只有一个来源的权限。PostgreSQL 17.12 使用单个本地连接，每个规模在独立空数据库中运行。SQLite 使用默认 WAL 检查点和 FULL 持久化。

下表为各操作 P95，单位 ms。授权概览 150 项、精确反向查找 20 条直接后续、最近 32 条变化、较早根节点采样各重复 20 次。折叠计数一次查两个锚点，共 10 次。触及 1,000 项时返回下界，由界面或目录标出。

| 数据库 / 节点 | 单笔写入 | 概览 | 查根 | 查直接后续 | 查变化 | 折叠计数 |
|---|---:|---:|---:|---:|---:|---:|
| SQLite / 1,000 | 0.42 | 1.53 | 0.16 | 0.33 | 0.31 | 1.18 |
| SQLite / 10,000 | 0.42 | 1.40 | 0.11 | 0.39 | 0.34 | 4.99 |
| SQLite / 100,000 | 0.57 | 1.44 | 0.09 | 0.36 | 0.34 | 9.37 |
| SQLite / 1,000,000 | 1.11 | 1.61 | 0.09 | 0.36 | 0.36 | 6.05 |
| PostgreSQL / 1,000 | 0.97 | 1.26 | 0.28 | 1.88 | 0.60 | 18.04 |
| PostgreSQL / 10,000 | 0.59 | 1.31 | 0.38 | 0.79 | 1.05 | 10.91 |
| PostgreSQL / 100,000 | 0.89 | 1.30 | 0.31 | 0.73 | 0.60 | 34.03 |

**初始批量写入成本**。下表的 CPU、堆、RSS 和累计分配属于 Go 进程。SQLite 文件增长在检查点之后测量，OS 写入包含该检查点。PostgreSQL 表占用含索引，CPU 和写入另采样同一后端连接、WAL writer、后台写入与检查点进程。PG 写入不含窗口之后的延迟刷盘。PG WAL 位置差和 OS 写入量分别记录，采样进程的 RSS 可能重复计算共享页。

| 数据库 / 节点 | 墙钟 / CPU（秒） | 累计分配（MB） | GC 后堆 / 峰值 RSS（MB） | 主库或表增长（MB） | OS 写入（MB） |
|---|---:|---:|---:|---:|---:|
| SQLite / 10,000 | 0.98 / 1.38 | 67.3 | 2.76 / 34.44 | 9.93 | 31.98 |
| SQLite / 100,000 | 11.18 / 15.81 | 670.9 | 2.87 / 36.01 | 100.52 | 346.13 |
| SQLite / 1,000,000 | 113.95 / 158.38 | 6,705.9 | 3.33 / 37.65 | 1,011.32 | 3,598.25 |
| PostgreSQL / 10,000 | 3.28 / 1.49 | 92.4 | 2.78 / 28.02 | 23.78 | 65.55 |
| PostgreSQL / 100,000 | 37.35 / 16.59 | 922.7 | 2.85 / 29.67 | 235.58 | 671.18 |

100,000 节点 PostgreSQL 另测得服务端 CPU 26.79 秒，集群 WAL 位置前进 315.50 MB。百万节点 SQLite 完成种图后的 32 笔独立写入、概览重复读取和最后的增量计数后，GC 后堆依次约 3.30、3.29、3.30 MB。进程生命周期峰值 RSS 为 40.91 MB。

## 大图中发现的问题

- SQLite 初版在 100,000 节点上，查旧根和查单个大分支的 20 项后续分别耗时 27.1 和 109.6 ms（P95）。`EXPLAIN QUERY PLAN` 显示查询沿修订号反向扫描无关工作来满足排序。现在对稀疏读显式选用相应的部分索引，反向读取从目标引用的有序索引开始。折叠计数由精确遍历改为最多取 1,000 项可读后续，避免在很宽的分支上支付精确计数成本。
- 新 PostgreSQL 工作区缺少统计信息时，`EXPLAIN ANALYZE` 显示 10,000 节点的 150 项概览对每项重复扫描来源依赖，约 188 万次 heap fetch。改用以工作 ID 定位的相关子查询，保留数据库层的授权过滤。通过反向索引按修订号做单行查询，避免先展开整张表。
- 以上测试覆盖同一 Bot 下的宽分支和长链。另有 `TestWorkGraphConcurrentBots` 在共享连接池上并发操作 12 个 Bot，各重复使用相同的 16 个节点 ID、来源会话与请求键，逐次验证归属、版本、折叠计数。该测试验证正确性。大量互异会话之间的长链、极低可见率、巨大文本和高频历史编辑仍可能提高权限筛选、IO 或版本占用。这里未测 PostgreSQL 百万节点，也未用单次测量推断生产容量。

## 自增编号读写对比

在同一机器、相同 Go 参数下用 `TestWorkGraphStorageFootprint` 复测 SQLite。每版独立进程，交替三轮取中位数。旧版用 26 字符工作 ID，新版在同一 Host 事务里分配 Bot 短编号。两版都保存等长的幂等键。先写入 10,000 项，每 256 项提交一次，再做 32 次单条提交。前文大规模数据采自长 ID 版本。

| 指标 | 旧 ID | 自增 ID |
| --- | ---: | ---: |
| 批量写入墙钟 / CPU（ms） | 993.14 / 1,444.84 | 1,007.03 / 1,459.36 |
| 每批 P50 / P95（ms） | 25.26 / 28.65 | 25.39 / 28.60 |
| 批量累计分配 / GC 后活跃堆（MB） | 67.32 / 2.76 | 65.99 / 2.75 |
| 批量主库增长 / 系统归属写入含检查点（MB） | 9.92 / 32.05 | 7.09 / 26.28 |
| 单条提交 P50 / P95（ms） | 0.245 / 0.364 | 0.286 / 0.426 |
| 32 次单条提交墙钟 / CPU（ms） | 8.08 / 8.85 | 9.54 / 10.52 |
| 32 次单条累计分配 / 系统归属写入含检查点（MB） | 0.250 / 3.26 | 0.317 / 3.71 |
| 授权概览 150 项 P95（ms） | 1.39 | 1.19 |
| 至折叠计数阶段的进程峰值 RSS（MB） | 37.99 | 37.37 |

第一版每条都读写计数器，批量写入约需 1,265 ms，`alloc_space` 采样中约 18 MB 来自编号分配。改成同一事务内每个 Bot 只读取、保存一次，事务回滚时计数器也回滚。单条提交仍有额外的状态读写，P95 增加约 0.06 ms。PostgreSQL 复测了并发、重试和回滚行为，未重复上述性能对比。

从仓库根目录执行。候选源码按下列顺序计算的 SHA-256 为 `023d72e026bb675bcd7ff5793062ecb6c8af98deefed37b6ab387b638f0a61c7`。

```sh
cat internal/persistence/{work_write,work_delete,work_performance_unix_test,store}.go internal/workgraph/{write,types,project}.go internal/harness/work_sources.go | shasum -a 256
GOMAXPROCS=8 GOGC=100 ASTRAL_WORK_GRAPH_PERF=10000 go test -count=1 -run '^TestWorkGraphStorageFootprint$' -v ./internal/persistence
```

## 复现

候选数据路径的源码按以下顺序连接计算 SHA-256。测量时工作树基于上述基线，摘要为 `52c92aeff96542f9a10171a35c8cd720709002373a9c0abbf13f0ae598eaf67d`。百万节点测量在增加 PG 采样器和来源的追溯索引前完成，该用例只写节点和显式引用，不写来源表。

```sh
cd internal/persistence
cat work_read.go work_write.go work_source.go work_delete.go migrations/00008_work_graph.sql postgres_schema.go | shasum -a 256
export GOMAXPROCS=8 GOGC=100
go test -c -o /tmp/astral-storage.test .
ASTRAL_CURRENT_WRITE_PERF=current /tmp/astral-storage.test -test.run '^TestOutboxCurrentWriteFootprint$' -test.v
for size in 1000 10000 100000 1000000
do
  ASTRAL_WORK_GRAPH_PERF=$size /tmp/astral-storage.test -test.run '^TestWorkGraphStorageFootprint$' -test.v -test.timeout=30m
done
```

Outbox 测量在两版 `save_current_performance_unix_test.go` 使用相同的 `go test -overlay` 临时补充 `internal/testkit/perf.Read()`，位置为开始采样 CPU 前和最终检查点后，取 `DiskReadBytes`、`DiskWriteBytes` 差值。图谱测量已在 [work_performance_unix_test.go](../../internal/persistence/work_performance_unix_test.go) 内置这些口径。Darwin 使用 `proc_pid_rusage` 归属字节计数。PG 需在独立本机测试集群为每组创建一个空数据库，指定相应的 `ASTRAL_TEST_POSTGRES`，同时设置 `ASTRAL_WORK_GRAPH_BACKEND=postgres ASTRAL_SCALED_LOCAL_POSTGRES=1`，分别以 1,000、10,000、100,000 运行同一用例。运行时保持当前目录为 `internal/persistence`，以便本机 PG 采样器定位脚本。
