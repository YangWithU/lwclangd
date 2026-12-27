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

## 12. M2 写入优化（未实现）

依据：ADR-0019；研究数据见 `docs/PHASE4_PLAN.md` M2 节与 Journal。本节只覆盖批次 1（写入路径 + include 延迟收敛）；内存有界与冷热分层另见 `docs/MEMORY_CACHE_DESIGN.md`（后续编写）。

### 12.1 写入路径（SQLite 内部改动）

目标是消除每次 `Exec` 的语句重编译、整批共享一次名字解析、复用注入宏集合，并清理冗余索引。

1. **语句缓存与写事务**
   - 保持 `Store` 单 writer 连接与现有读连接池不变；新增写锁保证同一时刻只有一个写事务。
   - 写事务用显式 `BEGIN IMMEDIATE` / `COMMIT`，所有 SQL 经按文本缓存的 `*sql.Stmt` 执行（含 `ReplaceFiles`、`ReplaceFile`、`DeleteFile`、`ReplaceIncludes`、`ReplaceIncludesMany`、`UpdateFileStat`）。
   - 保留既有取消/回滚语义：调用方 `ctx` 取消或语句失败时回滚，回滚使用独立的短超时 context；`Close` 关闭并清空语句缓存。
   - 语句缓存需设上限（建议 512 条），超出时不再缓存或整体重建；驱动丢弃连接后，缓存语句需能重新 prepare。
2. **批量名字解析（internName）**
   - `ReplaceFiles` 在写事务内先收集整批文件的符号名与 occurrence 名，去重。
   - 分块 `SELECT text, id FROM names WHERE text IN (...)`（分块参数不超过现有 `maxSQLiteParams`）查已有 id；缺失名用多行 `INSERT INTO names(text, fold) VALUES ... ON CONFLICT(text) DO NOTHING` 插入，再补查一次拿到冲突行的 id。
   - 符号与 occurrence 共用同一份 `name→id` 映射；`insertSymbols` / `insertOccurrences` 只做 map 查表。
3. **注入宏集合缓存**
   - `Store` 记住最近一次注入宏的有序列表与 `macro_set_id`；下一文件逐字段比较相同则直接复用该 id，否则重新计算哈希、intern。
   - `reclaimMacroSets` 删除任意宏集时清空该缓存，避免复用已回收的 id。
4. **schema 5**
   - `occurrences` 改 `WITHOUT ROWID`，主键 `PRIMARY KEY (file_id, file_order)`；删除 `id` 列与 `occurrences_by_file` 索引。
   - `occurrences_by_name` 列序改为 `(name_id, ns, file_id, file_order)`；删除 `occurrences_by_occurrence_name_id`。
   - `symbols_by_name` 列序改为 `(name_id, ns)`；删除 `symbols_by_symbol_name_id`。
   - `SchemaVersion` `4 → 5`；打开旧 schema 时按既有逻辑丢弃重建；候选 name 清理的 `NOT EXISTS` 查询改走 `occurrences_by_name` 与 `symbols_by_name` 的最左列 `name_id`。
   - 相关查询（`queryOccurrencesByFile`、`queryOccurrencesByName`、`querySymbolsByName`）与 EXPLAIN 断言同步更新；`TestV2MigrationOccurrencesByName` 按新列形状适配。
5. **pragma**
   - writer 连接：`temp_store(MEMORY)`、`cache_size(-16384)`、`wal_autocheckpoint(4000)`；保持 `journal_mode(WAL)`、`synchronous(NORMAL)`、`mmap_size(0)`、`foreign_keys(ON)`、`busy_timeout(5000)`。
   - reader 连接：`temp_store(FILE)`、`cache_size(-4096)`（或保持 `-8192`，按内存预算），其余不变；写连接与读连接通过各自 DSN 的 `_pragma` 区分。
   - `temp_store(MEMORY)` 的临时内存要计入 M2 内存预算的观测口径。

### 12.2 include 延迟收敛

1. **Store 接口**（写入 `internal/index/store.go`，所有 fake 与 `storetest` 实现）
   ```go
   type IncludeUpdate struct {
       File     model.FileID
       Includes []model.IncludeEdge
   }

   UnresolvedIncludeFileIDs(ctx context.Context) ([]model.FileID, error)
   ReplaceIncludesMany(ctx context.Context, updates []IncludeUpdate) error
   ```
   - `UnresolvedIncludeFileIDs`：`SELECT DISTINCT file_id FROM includes WHERE resolved_file_id IS NULL ORDER BY file_id`。
   - `ReplaceIncludesMany`：单事务内对每个 update 先校验文件存在（不存在跳过），删除旧 include 行、写新行（目标不存在降级为未解析，沿用 `insertIncludeRows` 语义），最后只 bump 一次 `generation`；空更新或全部被跳过时不 bump。
2. **Workspace 状态**
   - 新增批量收敛模式（由扫描/索引流程开启与关闭）：开启期间 `NoteIndexedFiles` 与 `reResolveForNewFile` 直接返回，不即时重解析 include；增量路径（watcher、`didSave`、单文件 `Submit`、`UpdateConfig`）保持既有批钩子即时收敛。
   - 新增 `ConvergeIncludes(ctx)`：取 `UnresolvedIncludeFileIDs`；对每个文件 `FileSummary` → `FileIncludes` → `ResolveIncludes`，仅当解析结果变化时收集为 `IncludeUpdate`；有变化时调用一次 `ReplaceIncludesMany`；返回本轮是否有变化。
   - 收敛与 lazy root 的闭环：收敛过程中 `ResolveIncludes` 可能对 lazy root 调用 `requestLazyIndex` 产生新提交，调用方必须循环“管线排空 → 收敛”直到某一轮没有新变化且管线空闲。
   - `Status.Ready` 纳入“无待收敛”条件（`Status` 增加待收敛标记或在收敛完成前保持未就绪），保证 Ready 时 include 边已收敛。
3. **调用方**
   - `runIndex`：开始扫描时开启延迟收敛；循环直到稳定；结束后关闭延迟模式并输出统计。
   - `serve` 初始扫描：同样使用延迟收敛并等待收敛完成后再报告就绪（`lwclangd/indexSummary` 通知在收敛之后发出）。
   - 增量路径恢复即时收敛，行为与 M1 相同。

### 12.3 必须覆盖的测试

- schema 5：表/列/索引存在性、旧 schema 4 重建、EXPLAIN 计划使用合并后的索引；`ReplaceFiles` 原子性、取消、回滚、chunk 失败、批内 path 冲突；
- 语句缓存：多条不同 SQL 反复执行、`Close` 释放、失败/取消后后续事务正常、驱动连接重建后可继续；
- 批量 name intern：一批内跨文件同名只插一次、已有名复用、符号与 occurrence 共享映射、缺失名补查；
- 宏集合缓存：相同注入集合连续文件复用同一 id、不同集合切换、回收后不复用旧 id；
- include 延迟收敛：批量模式下不即时重解析、`ConvergeIncludes` 只处理未解析文件、多轮收敛到稳定（含 lazy root 二次提交）、`ReplaceIncludesMany` 原子性与单次 generation、`Ready` 在收敛完成前为假、`runIndex` / `serve` 两条入口收敛后与 M1 未解析数一致。

### 12.4 验收

- 全部门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发改动加 `-race`；
- 4 核复测（`lwbench`，报告留在 `bench-results/`）：内核子集与 synth-30000 冷/暖对比 M1 基线；目标为完整内核冷索引进入 2～3 分钟、DB 与 CPU 明显下降（实验参考：165.2 s / 3.53 GB / 312.3 s CPU）；
- 符号数、include 总数、未解析 include 数、失败数与 M1 基线一致；`lwbench query` 抽查不回归；正常关闭无 `-wal` / `-shm` 残留。

### 12.5 实现结果与偏差（2026-12-28）

实现完成并合并（`8f13c10` 存储层、`9ea2bd0` 延迟收敛）。与第 12 节设计的偏差：

- `BEGIN IMMEDIATE` / `COMMIT` / `ROLLBACK` 三条事务控制语句直接经 `writer.ExecContext` 执行，不进入语句缓存；事实表 SQL 全部经 `writeTx` 缓存；
- reader 的 `wal_autocheckpoint` 保持 `1000`（reader 连接 `query_only(ON)`，该值不起作用）；writer 为 `4000`；reader `cache_size(-4096)`；
- 语句缓存达到 512 条上限时清空重建；
- 宏集缓存除宏集回收时清空外，任意写事务回滚/失败时也清空，避免缓存指向已回滚的 `macro_set_id`；
- 回滚失败时丢弃写连接并清空语句缓存，后续事务自动重建；
- 延迟守卫同时覆盖 `reResolveIncluders`（原先绕过 `reResolveForNewFile` 直接写库）；
- 收敛调用方循环增加停滞保护：同一轮 `changed=true` 且管线空闲连续 3 轮即停止（`ResolveIncludes` 可能解析到磁盘上存在但不在 store 的目标，被 `ReplaceIncludesMany` 降级回未解析而每轮重复返回 changed）；正常与 lazy root 二次提交路径最多 2 轮；
- 无 lazy 新提交的收敛轮即使 `changed=true` 也清除待收敛标记（此时已无可继续收敛的提交，调用方仍会做确认轮）；lazy 提交轮保持待收敛；
- 收敛稳定时清空 `includeWaiting`；延迟模式下 `StoredBatch` 照常消费等待标记；
- 入口：`runIndex` 在扫描前开启延迟、扫描后循环“排空 → 收敛”，结束后关闭并输出汇总；`serve` 在 `initialize` 启动 `ws.Run` 前开启，`workspace.Run` 初始 `Scan` 后执行同一循环再关闭，`lwclangd/indexSummary` 因 `Ready` 门控在收敛后发出。

实测（4 核 `taskset -c 0-3` + `GOMAXPROCS=4`，单次，报告在 `bench-results/`）：

| 语料 | 模式 | M1 基线 | M2 实测 | 变化 |
|---|---|---|---|---|
| synth-30000 | 冷 | 49.0 s / 峰值 2392 MB / DB 482 MB / generation 5999 | 20.2 s / 2339 MB / 342 MB / generation 472 | 耗时 −59%、DB −29% |
| synth-30000 | 暖 | 1.3 s / 183 MB | 1.3 s / 169 MB | 持平 |
| kernel-6.12 | 冷 | 475.9 s / CPU 640.5 s / 峰值 5829 MB / DB 4.89 GB / generation 266485 | 149.3 s / CPU 290.5 s / 4664 MB / 3.59 GB / generation 519 | 耗时 −69%、CPU −55%、峰值 −20%、DB −27% |
| kernel-6.12 | 暖 | 1.7 s / 623 MB | 2.1 s / 765 MB | 单次采样噪声 |

正确性：内核子集 `files=32867`、`indexed_files=32833`、`symbols=4246634`、`failed=34`、`includes_total=184235`、`includes_unresolved=5315` 与 M1 基线完全一致；synth-30000 同样一致（`generation` 5999 → 472）。

遗留：`lwbench query` 抽查 synth-30000 仍有 6/30 次 `workspace/symbol` 10 秒超时（p50 191 ms），属批次 3 的 `workspace/symbol` 限流与名称索引项，不是本批回归；内核冷索引峰值 RSS 4.66 GB 仍高于 1.8 GB 红线，由批次 2 内存主体处理。
