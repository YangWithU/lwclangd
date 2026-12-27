# M1 索引写入路径与启动热路径设计

状态：设计稿（未实现）。
决策依据：ADR-0008、ADR-0014、ADR-0018；阶段计划：`docs/PHASE4_PLAN.md`（M1）。

## 1. 目标

- 3 万文件冷索引压到 2～3 分钟（4 核约束）；暖启动 ≤ 5～10 秒；
- `index.db` 体积较基线（synth-1000 155 MB、synth-200 94 MB）下降一半以上；
- 后续文件不出现逐渐变慢；
- 语义与查询结果不变（store 契约测试、语料回归全部通过）。

## 2. 基线（2026-12-27，4 核，单次）

| 语料 | 模式 | 耗时 | 峰值 RSS | index.db |
|---|---|---|---|---|
| synth-1000 | 冷 | 199.6 s | 869 MB | 155 MB |
| synth-1000 | 暖 | 167.2 s | 872 MB | 156 MB |
| synth-200 | 冷 | 46.8 s | 713 MB | 94 MB |

根因：每文件全表 `cleanupNames`、每文件重复写约 465 条注入宏、逐文件事务、启动后所有文件 `Force` 重解析且先读正文再判断、storedHook 在 worker 内串行重解析并整文件重写、worker 固定 2。

## 3. 写入路径

### 3.1 批次与单写者（indexer）

- worker 完成解析、提取、include 解析后，把 facts 放进写队列（有界 channel），不等待落库，继续取下一个任务。
- 独立写 goroutine 从队列取项，累积到 `batchMaxFiles = 64` 或首项等待达到 `batchMaxWait = 100ms`（先到为准）时提交一个事务：
  - 成功：给每个成功文件路径记入批钩子列表，调用一次批钩子，再回报各项完成；
  - 失败：整批回滚后逐个文件用单文件 `ReplaceFile` 重试，成功者仍进批钩子，失败者经 `ErrorHandler` 报告并计入失败分类（不拖垮同批其他文件）。
- 同步 `IndexContent`（overlay、打开文件、懒加载头）保留单文件事务语义，不进入批；写入后同步调用批钩子（单元素）。
- `PipelineStatus` 新增 `PendingWrites int`；`workspace.Status` 的 `Ready` 判定要求 `Queued == 0 && InFlight == 0 && PendingWrites == 0`。
- `Shutdown`/`Close`：先关闭入队（不再接收新任务），worker 退出后写 goroutine 冲刷剩余项再退出；`Shutdown` 必须等写完才算完成。取消的 ctx 不丢已解析完成的结果：批次写入使用独立 context（2 分钟），逐文件回退每次使用独立的 30 秒 context。
- 批参数作为 indexer 常量（`batchMaxFiles`、`batchMaxWait`），不新增配置键；后续基准若需要再提升为配置。

### 3.2 事务内步骤

`ReplaceFiles(ctx, files []model.FileFacts)`：

1. 校验全部 facts（`validateFacts`）；
2. 开启写事务（沿用 `withWriteTx`，immediate）；
3. 对每个文件执行与 `ReplaceFile` 相同的单文件步骤（替换 path 冲突文件、删除旧 facts、写 `files` 行、写 symbols/scopes/macros/guards/includes/occurrences），但不做 name 清理、不 bump generation；同时收集候选：旧 facts 行引用过的 name id、旧的 `macro_set_id`；
4. 事务末尾统一：候选 name 清理（3.3）、无引用宏集回收（4.3）、`bumpGeneration` 一次（+1）；
5. 提交。

`ReplaceFile(ctx, facts)` 内部复用同一单文件步骤，只是候选清理和 generation 在自身事务内完成，保证既有调用方语义不变。

### 3.3 候选 name 清理

- 替换文件 F 时（删除旧 facts 前）：`SELECT DISTINCT name_id FROM symbols WHERE file_id = ?` 与 `SELECT DISTINCT name_id FROM occurrences WHERE file_id = ?`，并集加入本事务候选集。
- 删除文件（`DeleteFile` / path 冲突删除旧 id）：同样先收集候选再加入候选集。
- 事务末尾：对候选按每块 ≤ 900 个参数执行
  `DELETE FROM names WHERE id IN (?, ...) AND NOT EXISTS (SELECT 1 FROM symbols WHERE name_id = names.id) AND NOT EXISTS (SELECT 1 FROM occurrences WHERE name_id = names.id)`。
- 新增索引 `symbols_by_symbol_name_id ON symbols(name_id)`、`occurrences_by_occurrence_name_id ON occurrences(name_id)`，让 `NOT EXISTS` 走索引（schema 4 一并创建）。
- `DeleteFile` 单独调用时同样走候选清理，不再调用全表 `cleanupNames`；删除 `cleanupNames` 全表实现。

## 4. 注入宏共享（`macro_sets`）

### 4.1 标记

- `model.Macro` 增加 `Injected bool`。
- `internal/extract` 生成注入宏（`def.spanStart < 0`，即从 `<em>` `WithDefines` / `-D` / 平台宏 / macro table 合并来的合成宏）时设置：`Injected: true`、`Span: {0, 0}`、`BodySpan: {0, 0}`、`Guard: model.NoGuard`（这些宏是预定义，不随文件内条件编译区生效）。仍不生成文件内符号。
- 文件内定义的宏 `Injected: false`，字段不变。

### 4.2 表结构（schema 4）

```
CREATE TABLE macro_sets (
  id INTEGER PRIMARY KEY,
  hash BLOB NOT NULL UNIQUE
);
CREATE TABLE macro_set_macros (
  set_id INTEGER NOT NULL REFERENCES macro_sets(id) ON DELETE CASCADE,
  ord INTEGER NOT NULL,
  name TEXT NOT NULL,
  body TEXT NOT NULL,
  body_start INTEGER NOT NULL,
  body_end INTEGER NOT NULL,
  params TEXT NOT NULL,
  variadic INTEGER NOT NULL,
  class INTEGER NOT NULL,
  mods TEXT NOT NULL,
  value INTEGER,
  alias TEXT NOT NULL,
  PRIMARY KEY (set_id, ord)
);
```

- `files` 表新增列 `macro_set_id INTEGER REFERENCES macro_sets(id)`（可空）。
- 集合哈希：把注入宏按 `(name, body, body_start, body_end, params, variadic, class, mods, value, alias)` 排序后做带长度前缀的规范编码并做一次 SHA-256；不含 `File`/`Span`/`Guard`。
- 写入：把 `facts.Macros` 分成注入与非注入两组。非注入组照旧写 `macros`（`file_order` 为组内序号）；注入组非空时 `internMacroSet`（按 hash 查，无则插入集合并批量写 `macro_set_macros`），把集合 id 写入 `files.macro_set_id`，否则写 NULL。
- 读取（`loadMacros`）：先读文件自身宏（`ORDER BY span_start, id`），若 `macro_set_id` 非空再读集合宏（`ORDER BY ord`），构造 `model.Macro{File: 该文件, Span: {0,0}, ..., Guard: NoGuard, Injected: true}` 追加，再按 `Span.Start` 做一次稳定排序（同起点文件内宏在前），与旧行为（旧实现按 `span_start, id` 排序，注入宏 id 更大）一致。

### 4.3 回收

- 替换/删除文件时把旧的 `macro_set_id` 加入本事务候选集；事务末尾：
  `DELETE FROM macro_sets WHERE id IN (?, ...) AND NOT EXISTS (SELECT 1 FROM files WHERE macro_set_id = macro_sets.id)`（外键 `ON DELETE CASCADE` 已开启，子表随之删除）。

### 4.4 兼容与测试

- `SchemaVersion` 由 `3` 改为 `4`；旧库按现有版本不匹配逻辑丢弃重建。
- `storetest` 增加：注入宏存一次、两文件共享同一集合、改集合后旧集合回收、读取合并顺序与 Guard、`File` 字段正确；`extract` 单测确认注入宏字段；`analysis` 现有宏相关测试需全部保持通过（Guard 归零的影响要在语料回归里确认）。

## 5. 文件元数据、启动跳过与单次哈希

### 5.1 数据与接口

- `model.IndexRequest` 增加 `Size int64`、`MtimeNS int64`、`ContentHash [32]byte`；`model.FileFacts` 增加 `Size int64`、`MtimeNS int64`。
- 工作区在构造请求时填 `Size = stat.Size()`、`MtimeNS = stat.ModTime().UnixNano()`、`ContentHash = 解码后内容的 SHA-256`；overlay 请求 `MtimeNS = 0`、`Size = len(content)`。indexer 在 `buildFacts` 时把 `Size`/`MtimeNS` 拷进 facts；`ContentHash` 非零时直接用，避免二次哈希。
- `upsertFileRow` 写入真实的 `size`、`mtime_ns`。
- `internal/index` 新增：

```go
type FileSummary struct {
    File           model.FileID
    Path           string
    Lang           model.Lang
    Size           int64
    MtimeNS        int64
    ContentHash    [32]byte
    FlagsHash      [32]byte
    ExtractVersion string
    GrammarHash    string
    QueryHash      string
}
```

`Store` 接口新增：

```go
ReplaceFiles(ctx context.Context, files []model.FileFacts) error
FileSummaries(ctx context.Context) ([]FileSummary, error)
FileSummary(ctx context.Context, id model.FileID) (FileSummary, error)
FileIncludes(ctx context.Context, id model.FileID) ([]model.IncludeEdge, error)
ReplaceIncludes(ctx context.Context, id model.FileID, includes []model.IncludeEdge) error
UpdateFileStat(ctx context.Context, id model.FileID, size, mtimeNS int64) error
```

所有测试 fake（indexer、workspace）同步实现。

### 5.2 工作区加载与跳过

- 新增可选接口（workspace 侧定义）：

```go
type versionHashesProvider interface {
    VersionHashes() (extractVersion, grammarHash, queryHash string, ok bool)
}
```

`Indexer` 实现之（`ok` 为版本哈希已知）；fake pipeline 未实现或 `ok=false` 时不做快速跳过（退回旧行为，保证测试稳定）。
- 首次 `scanAll` 开始时（`!w.initialDone` 且 `store != nil`）：调用 `store.FileSummaries`，按 `PathKey(canonicalPath(Path))` 预填 `w.files`/`w.byID`：`ID/Path/Lang/LastContentHash/LastFlagsHash/ExtractVersion/GrammarHash/QueryHash/HasSubmitted=true/Size/MtimeNS`。`fileEntry` 增加 `LastExtractVersion/GrammarHash/QueryHash`、`Size/MtimeNS` 字段。
- 扫描循环顺序调整：先 `os.Stat` 取 `size`/`mtime`；计算 `flags`；再决定读不读正文：
  1. 命中快速跳过条件 → 不读文件、不哈希、不提交：`existed && prev.HasSubmitted && versionsOK && stat.Size() == prev.Size && stat.ModTime().UnixNano() == prev.MtimeNS && prev.ContentHash != zero && flags.FlagsHash == prev.LastFlagsHash && flags.ExtractHash == prev.LastExtractHash && (d.Lang == model.LangUnknown || d.Lang == prev.Lang) && prev 版本哈希与当前一致`；entry 沿用元数据写入 `updated`；
  2. 否则读正文、解码、算一次 SHA-256；若内容哈希与 `prev.LastContentHash` 相同且 flags/extract/版本/语言均未变且 `prev.HasSubmitted`：不提交，调用 `store.UpdateFileStat(ctx, id, size, mtimeNS)`（失败记录错误不阻塞）并更新 entry 的 `Size/MtimeNS`；
  3. 其余照旧构造 `submitAction`（`force` 规则不变）。
- 移除“未变化前先读取全量 facts”的路径：未变化判断不再调用 `store.FileFacts`；indexer 的 `IndexContent` 在 `Force=false` 且非 hook 场景可保留 `unchanged` 校验（overlay 等同步路径用），但批路径下的文件由工作区跳过，不再进入 indexer。
- 注意：`w.files` 从 DB 预填后，`.files` 中已不存在的路径仍按既有的删除逻辑处理（磁盘上没有 → 进入 removeList 删除）。

## 6. 并发配置：`jobs` 与 `library_max_files`

- `[index]` 新增：
  - `jobs`（int，默认 `0`，合法 `0..NumCPU`；`0` 自动 = `max(1, NumCPU-1)`；越界报错 `index.jobs`）；
  - `library_max_files`（int，默认 `50000`，`0` = 不限制，负数报错 `index.library_max_files`）。
- CLI：`--jobs N` 同时支持 `index` 与 `serve`，覆盖配置；越界报错（退出码 2）。
- `app`：去掉固定 `WithWorkers(2)`，改为解析后的有效并发数；`init` 模板注释补充 `jobs`、`library_max_files`、`[cache]` 已有项不重复。
- `workspace`：新增选项 `WithLibraryMaxFiles(n int)`（默认 50000，`0` 不限）；内部测试字段 `libMaxFiles` 由它替代；`discoverLibrary` 的截断报告继续用 `ScanLimitHits`（`Limit` 为生效上限）。

## 7. include 重解析批处理

- indexer 选项调整：`WithFileStoredHook` 改为 `WithStoredBatchHook(fn func(ctx context.Context, paths []string))`（工作区实现）；批提交后调用一次，参数为本批成功写入的所有路径（去重、保序无关）；同步 `IndexContent` 写入后调用一次单元素。
- 工作区实现 `NoteIndexedFiles(ctx, paths []string)`：
  - 沿用 `lazyReResolveMu` 与扫描期 `reResolveIncluders` 串行化（但解析 worker 不再拿这把锁）；
  - 对每个路径用 `IncludesByTail`/`rawNormsForNewFile` 找受影响源文件 id，排序去重后逐个重解析；
  - 单个源文件重解析改为：`store.FileSummary(ctx, id)` 取 `Path`（不存在则跳过）→ `store.FileIncludes(ctx, id)` 取 include 行 → 构造最小 `model.FileFacts{File: id, Path: path, Includes: incs}` → `w.ResolveIncludes(ctx, &facts)` → 若 resolution/resolved/raw 有变化则 `store.ReplaceIncludes(ctx, id, facts.Includes)`，无变化不写库；
  - `reResolveFileIncludes`（`reResolveIncluders`/`reResolveAllIncludes` 使用）走同一最小路径，不再加载整份 facts、不再整文件 `ReplaceFile`。
- `ReplaceIncludes` 事务内：删除该文件旧 `includes` 行，按 `insertIncludes` 同样的 `existingFileIDs` 规则插入（目标不存在则记未解析），`bumpGeneration`（仅当调用时，调用方已判变化），不动其他表。

## 8. 扫描并行、排序与复制

- 需要读正文的文件（跳过快路径之后剩下的）用有界并发处理：固定上限 4 个 goroutine（`scanReadWorkers = 4`），每个负责 `ReadFile → decode → SHA-256`，结果按发现顺序收集后继续原有单线程状态更新。读失败/解码失败的原有行为保持一致（记录错误、从 `desired` 删除）。
- `sortEntries`、`sortFileIDs` 以及其它循环插入排序改为 `sort.Slice`（按原比较规则）。
- `publishLocked` 的全表 map 复制：先用基准确认是否热点；若在基线中占比不可忽略，再把 `fileView` 改为增量/共享结构。本轮不在无数据时重写。

## 9. 兼容

- 布局不变（ADR-0016 的 `workspaces/<key>/`、`shared/sysroot/`）。
- schema 3 → 4：旧 `index.db` 按现有版本不匹配流程丢弃重建，不做迁移；缓存可再生。

## 10. 验收

单测与契约：

- `internal/index/storetest` 与 `internal/index/sqlite`：`ReplaceFiles` 原子性（一个文件非法 → 整批不落库）、候选 name 清理（共享名不误删、孤儿名删除）、宏集共享/回收/合并顺序/Guard/`File`、`FileSummaries`/`FileSummary`/`FileIncludes`/`ReplaceIncludes`/`UpdateFileStat`、generation 每批 +1、schema 4 重建路径；`DeleteFile` 仍清理 name。
- `internal/indexer`：批量触发（64 条与 100 ms 两种）、写失败逐文件回退与错误计数、`PendingWrites` 状态与 Ready、关闭冲刷、批钩子调用时机与去重、`jobs` 生效、`VersionHashes`。
- `internal/workspace`：启动元数据加载；mtime+size+flags+版本一致时不读文件、不提交（可通过不可读权限或计数钩子验证）；仅 flags 变化时提交；内容哈希不变但 stat 变化时只更新 stat 不提交；include 重解析走 `ReplaceIncludes` 且不读取整份 facts；库上限配置与 `ScanLimitHits`。
- `internal/config` / `cmd/lwclangd` / `internal/app`：`jobs` 与 `library_max_files` 默认值、边界、越界报错、`--jobs` 覆盖、init 模板。
- 门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发相关包加 `-race`。

基准（4 核 `taskset -c 0-3` + `GOMAXPROCS=4`）：

1. 重跑 synth-1000 cold/warm，与基线对比：冷索引时间、暖启动时间、峰值 RSS、`index.db` 大小；
2. 生成 synth-30000（`cmd/synthcorpus --out repos/benchmark/synth-30000 --files 30000 --seed 1`）跑 cold/warm（验收目标 2～3 分钟 / ≤ 5～10 秒，实测后校准）；
3. Linux 内核子集（`repos/benchmark/linux-6.12`，32014 C/H，commit `adc218676eef25575469234709c2d87185ca223a`）跑 cold/warm；
4. `lwbench compare` 输出前后差值；报告留在 `bench-results/`（不入库）。

## 11. 实现结果与偏差（2026-12-27）

实现中的补充与偏差：

- 批次/回退超时：`flushTimeout` 定为 2 分钟，逐文件回退每次使用独立 30 秒 context（原稿的 5 s 短超时在真实仓库的大文件批次上会把整批写成失败并丢失结果）。
- 符号 ID：`model.ComputeSymbolID` 加入 `NameSpan`，避免错误恢复产生的多个同名声明符共享同一外围 span 时主键冲突（内核语料中有 231 个文件因此写库失败）。
- lazy root（内置 sysroot）条目：启动预填只保留库中 lazy root 条目，扫描删除阶段跳过它们；`requestLazyIndex` 跳过已提交条目，避免每次启动重复索引 sysroot 头并级联重解析 include。
- `workspace.Status.Ready` 纳入 `Pipeline.PendingWrites == 0`。
- include 重解析在写 goroutine 的批钩子内同步完成，通过 `ReplaceIncludes` 最小更新；`NoteIndexedFiles` 跨批去重。
- 未持久化“解析失败”标记：解析/提取失败的文件不写库，每次启动会重试；内核语料中只剩 34 个超出源码大小上限（`parse.ErrTooLarge`）的文件，耗时 1.6 s 内可接受；若后续失败文件增多再考虑失败占位记录。

实测（4 核，单次，报告在本机 `bench-results/`）：

| 语料 | 模式 | 耗时 | 峰值 RSS | index.db | 备注 |
|---|---|---|---|---|---|
| synth-1000 | 冷 | 6.8 s（原 199.6 s） | 1226 MB | 124 MB（原 155 MB） | |
| synth-1000 | 暖 | 0.05 s（原 167.2 s） | 40 MB | 不变 | |
| synth-30000 | 冷 | 49.0 s | 2392 MB | 482 MB | 30021 文件、336759 符号 |
| synth-30000 | 暖 | 1.3 s | 183 MB | 不变 | |
| kernel-6.12 | 冷 | 475.9 s | 5829 MB | 4895 MB | 32833 文件、4246634 符号、27767246 occurrences；失败 34（超上限） |
| kernel-6.12 | 暖 | 1.7 s | 623 MB | 不变 | |

结论：合成语料达到 M1 目标；内核子集暖启动达标，但冷索引 476 s、峰值内存 5.8 GB 未达目标。冷索引 CPU 分布：SQLite 写入约 353 s（`insertOccurrences` 208 s、`insertSymbols` 101 s）、批钩子 include 重解析约 128 s、解析/提取约 108 s。内存上限属于 M2；内核冷索引写入路径优化作为 M2 同期或独立性能任务跟进。
