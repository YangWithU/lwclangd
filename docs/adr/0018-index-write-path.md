# ADR-0018: 索引写入路径与启动热路径（M1 实现决策）

- 状态：已接受
- 日期：2026-12-27
- 阶段：第四期 M1
- 关联：ADR-0008、ADR-0014、`docs/INDEX_WRITE_DESIGN.md`、`docs/PHASE4_PLAN.md`

## 背景

M0 基线（synth-1000，4 核）：冷索引 199.6 s、暖启动 167.2 s、峰值 RSS 869 MB、index.db 155 MB；synth-200 的库已有 94 MB。暖启动与冷索引同量级。ADR-0014 已确定方向，本 ADR 记录实现层的具体取舍，供 `docs/INDEX_WRITE_DESIGN.md` 落地。

## 决策

做什么：

- 写入批处理：解析 worker 只产出 facts；新增独立单写 goroutine，收满 64 个文件或等待 100 ms（先到为准）提交一个事务；`generation` 每批 `+1`。同步 `IndexContent`（overlay/打开文件）仍走单文件事务、立即写并 `+1`。
- `cleanupNames` 改为候选清理：替换/删除文件时只收集被删行引用过的 name id，事务末尾对候选做 `NOT EXISTS` 判断后删除，不再全表 `NOT IN`；补 `symbols(name_id)`、`occurrences(name_id)` 索引。
- 注入宏共享：可注入宏（来自配置 `-D`、平台宏、sysroot 预定义、厂商 macro table 生成的合成宏）不再按文件写进 `macros` 表，按内容哈希存入共享的 `macro_sets` / `macro_set_macros`，`files.macro_set_id` 引用；读取文件 facts 时合并回 `Macros`，`File` 改写为该文件、`Span` 为零、`Guard` 为 `NoGuard`（注入宏本来就是预定义、不随文件条件编译生效）。无引用的宏集在事务末尾回收。
- schema 版本 `3 → 4`；旧库在打开时按现有逻辑丢弃重建，不写迁移（早期阶段原则）。
- 启动元数据：`files.size` / `files.mtime_ns` 写入真实值（现在恒为 0）；启动时通过新增 `FileSummaries` 加载全部文件元数据到工作区文件表（`HasSubmitted=true`）；扫描时先 `stat`，`mtime_ns`、`size`、`flags_hash`、`extract_hash`、当前提取器版本哈希、语言全部一致就直接跳过，不读正文、不哈希、不提交；不一致才读正文并只算一次 SHA-256。`IndexRequest` 增加 `Size`、`MtimeNS`、`ContentHash` 由工作区传入，避免重复计算。
- 并发：新增 `[index] jobs`（默认 `0` 自动 = `max(1, NumCPU-1)`）与 `--jobs`（`index`、`serve`）；合法范围 `0..NumCPU`，越界报错；worker 数等于 jobs，SQLite 保持单写连接。
- include 重解析批处理：worker 不再调用同步 storedHook；写批次提交后由写 goroutine 串行调用一次批钩子，使用新增的 `Store.FileSummary` / `FileIncludes` / `ReplaceIncludes` 只读写 include 行，不再加载整份 facts、不再整文件 `ReplaceFile`；工作区仍用一把互斥锁与扫描期重解析串行化，但解析 worker 不再被它阻塞。
- 扫描阶段：需要读正文的文件用有界并发（最多 4 个 goroutine）读/解码/哈希；`sortEntries`、`sortFileIDs` 等插入排序换 `sort.Slice`；库扫描上限默认提高到 50000，并新增 `[index] library_max_files`（`0` = 不限制），触发时仍由 `ScanLimitHits` 报告。
- `publishLocked` 的全表复制：先在基准中确认是否热点，确认后才改；不做猜测性重构。

不做什么：

- 不写旧库或旧 schema 的迁移代码；
- 不让多个 worker 直接写 SQLite；
- 不回退到逐文件全量重索引；
- 不在本轮做内存上限、流式扫描、热缓存（属于 M2）；
- 不改查询能力（跨文件成员引用、workspace/symbol 等属于 M4）。

## 备选方案与取舍

- names 引用计数列：每次插入/删除都要维护计数，易漂移、改动面大；候选集合 + `NOT EXISTS` 改动小且正确性容易测。不选引用计数。
- 用合成 file 行承载注入宏：复用现有 files/macros 查询，但会污染 `Status.IndexedFiles`、文件枚举和删除逻辑；独立 `macro_sets` 表边界清楚。
- 跳过判定只用 mtime+size：便宜但不可靠（`touch`、还原时间戳会误判）；只用内容哈希：必须读正文，暖启动仍然慢。组合为“mtime+size 快路径 + 不符时读正文算哈希的慢路径”。
- 批次只按数量：大文件批次可能等很久；只按时间：小文件时批太小。两者取先到为准。
- 写入异步化后若 worker 同步等写入完成，3 个 worker 会被写阻塞退化；因此 worker 不等待，由流水线统计“待写入数”参与 `Ready` 判定，关闭时先冲刷写队列。

## 影响与验收

- 影响包：`internal/model`（`Macro.Injected`、`FileFacts.Size/MtimeNS`、`IndexRequest.Size/MtimeNS/ContentHash`）、`internal/extract`（标记注入宏、Guard 归零）、`internal/index` 与 `internal/index/sqlite`（新 Store 方法、候选清理、宏集、schema 4）、`internal/indexer`（写队列、批钩子、jobs）、`internal/workspace`（元数据加载、跳过、include 重解析）、`internal/config`、`internal/app`、`cmd/lwclangd`（jobs、library_max_files）。
- 验收：`docs/INDEX_WRITE_DESIGN.md` 第 10 节；随后重跑 synth-1000 冷/暖对比基线，并补测 synth-30000 与 Linux 内核子集的冷/暖/查询基线。
