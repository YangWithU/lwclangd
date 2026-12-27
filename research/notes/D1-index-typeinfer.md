# D1：cinsight / si-lite 索引与类型推导提取报告

> 修正（2026-12-23，T5 调研发现）：本文中“`static` 仅定义文件可见”的表述过窄。C 的 `#include` 是文本包含，`static` 内部链接符号在**定义文件及其传递 include 闭包**内可见（尤其头文件 `static inline` 必须对包含者可见）。正式规则以 `docs/IMPLEMENTATION_MAP.md` §5.4/§5.5 为准；本文相关条目已同步改写。

- 仓库与 commit：
  - `repos/reference/cinsight` @ `72c40c9`（TypeScript，MIT；VS Code 扩展；**自写单遍状态机解析器，不是 tree-sitter**；无类型推导）
  - `repos/reference/si-lite` @ `9d38d59`（TypeScript，MIT；tree-sitter WASM + sql.js SQLite；VS Code 扩展、无 LSP）
- 基线：`docs/IMPLEMENTATION_MAP.md` 的 D1–D46（尤其 D12/D13/D19/D28/D32/D34/D37/D38）与 `research/PLAN.md` 工作流 D。
- 约束：Go、默认 `CGO_ENABLED=0`、Windows+Linux、低内存（磁盘索引 + 有界缓存，**不把全量符号表常驻内存**）、默认不要求 `compile_commands.json`。
- 方法：只提取数据结构、算法与失效规则；两家均 MIT，但语言/运行时不同，全部用 Go 重写，不复制代码。
- 与 `B1-norn.md` 的分工：本报告专注 cinsight 的存储/增量/懒引用格式与 si-lite 的有界类型推导；Norn 的构建探测、活动 `#if`、CSR 调用图不重复。

---

## 0. 结论速览

| 领域 | 结论 | 取什么 | 落点 |
|---|---|---|---|
| cinsight 列式快照 v5 | **Reference**（格式）；**Reject**（作为一期主存储常驻内存） | 列式布局、排序名表 + 偏移、per-file 切片、CSR include、内容哈希列；版本/边界校验 | 未来 `index.Store` 备选；一期 SQLite |
| cinsight delta + overlay + compaction | **Borrow**（overlay 思路）；**Reject**（delta 持久化重复层） | base 不可变 + overlay 变更层 + 懒查询合并；脏标记/代际使缓存失效；压缩阈值与安全上限 | `workspace`/`analysis` 的快照 generation + 打开文件 overlay；SQLite WAL 替代 delta |
| cinsight 每文件 identifier hash + 懒引用索引 | **Borrow**（二期 references） | 去重升序 32 位哈希切片、候选文件收窄、读取后词边界精确校验、懒加载、结果缓存 | 二期 `references`；SQLite 中按文件存 BLOB/表 + 有界缓存，不整库常驻 |
| cinsight 增量构建/内容哈希 | **Adopt（改造）** | mtime+size 快路径、内容哈希、include 目标消失时重扫 includer、roots 变化失效 include 边 | `indexer`/`workspace`；补上“新增目标”反向重解析与强哈希 |
| si-lite 类型来源优先级与 resolver | **Borrow（骨架）** | 语法节点驱动的来源链：局部/参数 > 全局，成员/调用先解析 receiver/callee，cast/this 直接给类型；`findLocalDecl` 作用域回溯 | `internal/analysis` 表达式推导 |
| si-lite 深度上限 4 | **Adopt 原则，调参** | 深度预算 + 终止（未知显式）；Go 增加 step/visited 预算 | 8 层 + step cap + typedef/member 环检测，超限 `TUnknown(depth)` |
| si-lite 以 base type 字符串为核心类型 | **Reject** | 仅保留声明文本用于 hover 展示；类型用结构化 `model.Type` | `extract` 产出结构化类型，`analysis` 不再解析 signature 文本 |
| si-lite 首匹配歧义处理 | **Reject** | 多候选类型一致才取类型，不一致显式 unknown + 候选 | D12/D38 的“不猜” |
| si-lite `externalPaths` | **Borrow（映射为 root）** | 外部目录索引 + `ignoreMacros`；但不混入单一命名空间 | 我们已有 `[[root]]` + priority + `headers_only`（D7） |
| si-lite SQLite 查询/schema | **Borrow** | name 表 intern；qualname 前缀范围扫描；per-file `WITHOUT ROWID` refs；`replaceFile` 单事务 | `internal/index/sqlite`；一期只取 schema 结构，不启用全局 refs |
| 证据/置信度 | **Adopt 新规则** | 绑定置信度与类型置信度分开；Exact/Strong/Weak/Heuristic/Unknown 具体触发条件 | `model` + `analysis` 结果类型，D34 排序之外的独立轴 |
| 全量内存快照/全量引用索引 | **Reject** | 与 D37 冲突；68k 文件引用索引已 69MB | 有界 LRU + 按需读取 |

---

## 1. cinsight（`72c40c9`）：列式快照 + delta + 懒引用索引

### 1.1 列式快照 v5：数据布局与查询

关键文件/符号：

- `repos/reference/cinsight/src/shared/types.ts`：`SymbolEntry`、`FileRecord`、`SymbolTable`、`NameIndexData`、`SNAPSHOT_VERSION`
- `repos/reference/cinsight/src/core/symbol-table.ts`：`SymbolTableColumns`、`SymbolTableImpl`、`createSymbolTable`、`symbolTableFromColumns`
- `repos/reference/cinsight/src/core/store.ts`：`encodeSnapshot`、`decodeSnapshot`、`loadSnapshot`、`saveSnapshot`

`SymbolTable` 不是 `[]SymbolEntry`，而是**不可变列式表**：

| 列/表 | 类型 | 说明 |
|---|---|---|
| `files` | `FileRecord[]` | 按 path 排序；`{path, mtimeMs, size, contentHashLo?, contentHashHi?}` |
| `fileIndexByPath` | `Map<string,int>` | 构造时 O(F) 建表 |
| `names` | `string[]` | 符号名去重、升序 |
| `nameOffsets` | `Uint32Array(nameCount+1)` | 名 → 条目区间；`findByName` 对 `names` 二分后切片 |
| `nameIds` | `Uint32Array(entryCount)` | 每条目指向 `names` |
| `fileIndexes` | `Uint32Array(entryCount)` | 每条目指向 `files` |
| `lines` / `endLines` | `Uint32Array(entryCount)` | 行号（0-based） |
| `columns` | `Uint16Array(entryCount)` | 列号截断到 65535 |
| `kinds` | `Uint8Array(entryCount)` | 10 种 kind 编码（`KIND_CODES`/`KIND_NAMES`） |
| `conditions` / `conditionIds` | `string[]` / `Uint32Array` | 条件栈文本去重；0 号固定 `''` |
| `parents` / `parentIds` | `string[]` / `Uint32Array` | 父类型**名字**去重；0 号固定 `''`；不是符号 ID |
| `fileEntryOffsets` / `fileEntryIndexes` | `Uint32Array(fileCount+1)` / `Uint32Array(entryCount)` | 按文件分组；文件内按 `(line,column,nameId)` 排序 |
| `contentHashLo` / `contentHashHi` | `Uint32Array(fileCount)` | 每文件 64 位内容哈希（0/0 = 未记录） |
| `includeOffsets` / `includeTargets` | `Uint32Array(fileCount+1)` / `Uint32Array(edgeCount)` | include 图 CSR；目标为 fileIndex；仅存解析到索引内文件的边 |

条目在表内按 `(nameId, fileIndex, line, column, endLine)` 排序；`fileEntryIndexes` 保存反向索引，`entriesInFile` 取切片后物化并排序。`entryAt` 仅在需要时 materialize 单个 `SymbolEntry`。

快照二进制（SIDX v5，小端）顺序：

```text
magic "SIDX" | version u32 | builtAt f64 | fileCount u32 | entryCount u32
| nameCount u32 | rootsLen u32 | rootsJson
| files: [pathLen u32, path utf8, mtimeMs f64, size u32, hashLo u32, hashHi u32] × F
| names: [len u32, utf8] × N
| conditions: count u32 | [len u32, utf8] × C
| parents: count u32 | [len u32, utf8] × P
| nameIds u32[E] | fileIndexes u32[E] | lines u32[E] | endLines u32[E]
| columns u16[E] | kinds u8[E] | conditionIds u32[E] | parentIds u32[E]
| nameOffsets u32[N+1] | fileEntryOffsets u32[F+1] | fileEntryIndexes u32[E]
| includeOffsets u32[F+1] | includeTargets u32[edges]
```

- `decodeSnapshot` 做 magic/版本/长度/越界检查，并校验 `parentIds`、`conditionIds`、`includeTargets` 范围、`includeOffsets` 单调、最终 `offset === buffer.length`；任何异常返回 `undefined`，由上层触发重建（`loadSnapshot` 吞错）。
- `saveSnapshot` 写 `.tmp` 后 `rename`，原子替换。
- 每条目定长 **27 B**（4×4 + 2 + 1 + 4 + 4）加字符串表；实测 6,838 文件 / 206,430 符号：快照 10.16 MB、加载约 40 ms、加载后常驻约 84 MB。`v4` 为 23 B/条，`v5` 增加 `parentId`。
- 读入后仍是 JS 对象/字符串/TypedArray；**不是 mmap 零拷贝**。`findByName` 只物化命中项；全表遍历/`flatten` 会物化 O(n) 对象。
- `isReachable(from,to)` 使用 `reachableCache: Map<path, Set<path>>` 做 BFS（深度上限 `MAX_INCLUDE_DEPTH = 64`，环安全）；缓存**无上界**，表实例不可变故随表替换失效。

Go 对照（仅作未来可选实现的数据形状）：

```go
type ColumnarSnapshot struct {
    Files        []FileRecord
    Names        []string
    NameOffsets  []uint32
    NameIDs      []uint32
    FileIndexes  []uint32
    Lines        []uint32
    EndLines     []uint32
    Columns      []uint16
    Kinds        []uint8
    Conditions   []string
    ConditionIDs []uint32
    Parents      []string
    ParentIDs    []uint32
    FileEntryOffsets, FileEntryIndexes []uint32
    ContentHashLo, ContentHashHi       []uint32
    IncludeOffsets, IncludeTargets     []uint32
}
```

**裁定：Reference。** 这种格式把“单文件条目 + 名字二分 + 文件切片 + include CSR”压得很紧，适合未来自定义索引；但它要求把全部符号常驻内存（84 MB/20 万符号），与 D37 直接冲突，且 cinsight 的条目只有 name/kind/位置/condition/parent 名，**没有**我们要的类型、作用域、签名、参数、flags，不能直接套用 27 B/符号的假设。

### 1.2 delta、overlay 与 compaction：更新流程

关键文件/符号：

- `src/core/snapshot-delta.ts`：`encodeSnapshotDeltaBody`、`scanSnapshotDeltaEnd`、`parseSnapshotDeltaBody`、`appendSnapshotDeltaLocked`、`readSnapshotDeltasDetailed`、`compactSnapshot`
- `src/core/overlay-index.ts`：`MutableIndex`、`applyFile`、`applyIncludes`、`removeFile`、`forEachName`、`flatten`、`createMutableIndexFromDeltas`
- `src/vscode/service.ts`：`SymbolService.commitSnapshot`、`appendDelta`、`scheduleCompaction`、`runCompaction`、`ensureNameIndex`、`refreshNameIndexForFile`

快照之外有两层增量：

1. **内存 overlay（`MutableIndex`）**
   - `changed: Map<path, {file, entries} | 'removed'>`；`includesByFile: Map<path, []target>`；`hiddenBaseNameCounts: Map<name,count>`；`reachableCache`（任何变更清空）。
   - `applyFile` / `removeFile` 只改被改文件（O(Δ)）：记录被隐藏的 base 条目数用于 `entryCount` 与 `forEachName` 合并；`findByName` = base 命中中过滤掉 changed 文件 + 扫描 overlay 条目再排序；`forEachName` 对 base 的有序名与 overlay 名做归并，并用 `hiddenBaseNameCounts` 判断某名字是否被全部隐藏；`files` 合并 base + overlay 后按 path 排序并缓存。
   - `flatten()` 重新调用 `createSymbolTable` 构造完整列式表（O(n) 时间与临时对象，且符号索引全部重排、不保留稳定 ID）。
   - 旧的 `upsertFileInTable` / `removeFileFromTable` 是 O(n) 整表重建，**生产路径已不用**，只留兼容。
2. **磁盘 delta（`symbols.sidx.delta`，SIDD v3）**
   - 记录：`kind u8`（0=set，1=remove）+ `pathLen u32 + path`；set 记录继续：`mtime f64 | size u32 | hashLo u32 | hashHi u32 | entryCount u32 | entry*`（每个 entry 内联 `name`、`line/endLine/column/kind`、`parent`、`condition` 字符串），最后 `includeCount u32 | include*`。remove 只有 path。
   - **字符串内联、不做字符串表**；v1/v2 布局保留兼容读取（v1 无 hash/condition/include；v2 无 parent）。
   - `scanSnapshotDeltaEnd` 只按长度游标跳过记录，**不解码任何字符串/对象**；用于 append 前校验尾部并把撕裂尾 `truncate` 到最后一个完整记录；append 前置 `stat` + 进程内缓存（size/ctime 未变则只 append，不读盘）；进程内按路径串行化 append。
   - 记录头版本不符或尾部坏 magic：整文件重写（`reset: true`）；**版本升级不追加到旧 delta 后**。
   - 多窗口共享 storage 时：service 记录 `expectedDeltaBytes` / `expectedDeltaRecords`，追加后发现记录数比预期多，说明别的窗口也写了，设置 `deltaConflict` 并**禁用自动 compaction**；`compactSnapshot` 删除 delta 前重新 stat 大小，不匹配则保留 delta（`deltaKeptConflict`）。
3. **compaction**
   - 触发：`SNAPSHOT_COMPACT_BYTES = 4 MiB`、`SNAPSHOT_COMPACT_CHANGES = 500`、空闲 60 s、关闭时；`autoCompact=false` 时仍保留硬安全上限 `5000` 文件变更 / `32 MiB`。
   - `runCompaction` 顺序（防止丢记录）：等待 appendChain 与 flush → 进入 `compacting`（新变更进 `deferredDuringCompaction`，不写 delta）→ 校验 epoch/mutable 身份 → `flatten()` → 原子写新 base → 按预期大小删除 delta → 切换成基于新 base 的 mutable index → 回放 deferred（内存 + delta）→ 退出。每个 `await` 后都做 `stale()` 校验（build/clear/load 换表则放弃）。
   - 所有查询缓存（引用/调用图）在 overlay 原地修改时不会因对象身份变化自动失效，service 在 `commitSnapshot` 中显式 `clearReferenceCache()` / `clearCallGraphCache()`；压缩中变更与在途查询靠“代际/epoch + 延迟队列”处理。

更新流（单文件保存）：

```text
readFile -> scan(file) 得到 symbols/includes/contentHash
  -> overlay.applyFile(file, entries); overlay.applyIncludes(path, includes)
  -> clear query caches; bump UI event
  -> append SIDD set record（串行化）
  -> schedule compaction（4MB / 500 files / 60s idle / 硬上限）
```

**取舍与问题：**

- overlay 查询的 `findByName` 是 O(base 命中 + 所有 pending 文件条目)，`forEachName` 需要扫描全部 changed；靠 compaction 把 pending 压到 ≤500 文件保底。大 delta/大量未压缩变更时查询变慢（README 明确提示 `autoCompact=false` 时查询可能变慢）。
- `reachableCache`、`filesCache` 等无界；`flatten()` 与 in-memory `upsertFileIndex` 都是 O(total) 拷贝。
- 进程内 `appendChains` / `lastKnownDeltaEnd` 是**模块级全局状态**；若我们实现类似机制，按 D42 必须放进 `Store`/`Service` 实例。
- delta 是第二套持久化（与 base 重复）；SQLite 的 WAL + 单文件事务已经提供崩溃恢复与 O(Δ) 写入，不需要再实现 delta/compaction。
- 它只处理“文件内容变化”，没有类型/跨文件结论失效问题（因为不做类型推导）；我们的跨文件结论按 D28 在查询时计算，见第 3 节。
- 注意：`nameindex.ts` 的引用索引 delta 与 `snapshot-delta.ts` 的符号 delta 是两套格式；前者追加时没有尾部扫描/截断（只读时遇撕裂记录 `break`），跨进程冲突也不检测；这是 append-only 日志缺少 tail 校验的反例。SQLite 方案自然避免。

**裁定：Borrow（overlay + 代际失效 + 阈值上限思想）；Reject（delta 文件、全局 append 状态、O(n) flatten 作为主路径）。**

### 1.3 每文件 identifier hash + 懒引用索引

关键文件/符号：

- `src/core/nameindex.ts`：`hashIdentifier`、`collectIdentifierHashes`、`candidatesForName`、`buildNameIndex`、`loadNameIndexWithDelta`、`appendNameIndexDelta`、`readNameIndexDeltas`、`compactNameIndex`
- `src/core/references.ts`：`findReferences`、`snapshotIdentity`、`clearReferenceCache`
- `src/shared/types.ts`：`NameIndexData`

数据结构（SINM v1，二进制）：

```text
magic "SINM" | version u32 | fileCount u32 | totalHashes u32
| fileCount × [pathLen u32, path utf8]
| (fileCount+1) × offset u32
| totalHashes × hash u32          // 每文件段内去重、升序
```

- `hashIdentifier(name)`：对 UTF-16 码元做 32 位 FNV-1a（`0x811c9dc5` / `0x01000193`），跨进程稳定。
- `collectIdentifierHashes(text, stripped?)`：先用 `stripSources`（注释/字符串/字符字面量替换为空格，长度与换行不变）或复用 worker 已剥离的文本，再 `/[A-Za-z_][A-Za-z0-9_]*/g` 收集、`Set` 去重、升序 `Uint32Array`。**关键字也计入**（如 `int`/`if`），会增加索引体积但不影响正确性。
- 查询候选：`candidatesForName(data, name)` 对每个文件的升序切片做二分查找；32 位碰撞只会多出候选文件，不会漏；然后对候选文件读盘：`text.indexOf(name)` 预筛 → `stripSources` → 词边界正则 `(?<![\w$])name(?![\w$])` → 排除定义/声明行（可选）→ 排序返回。
- 结果缓存：`Map<key, ReferenceHit[]>`，上限 64；key = `generation|snapshotIdentity|includeDeclaration|name`；查询开始捕获 generation，写回前再校验，避免慢查询把旧结果写回清空后的缓存；overlay 原地修改不会改变 `snapshotIdentity`，由 service 显式清缓存。
- **懒加载**：`ensureNameIndex` 只在第一次 references / call hierarchy 请求时加载 base + delta；README 实测 68k 文件语料激活时省约 194 ms / 69 MB；6.8k 文件时索引 3.57 MB、加载 19 ms；引用查询从全扫 144 ms 降到 1–2 ms（1/6,838 候选文件）。
- 增量维护：保存文件时即使引用索引尚未加载，也直接往 `symbols.names.delta`（SIND）追加一条 `set`（path + 全部哈希）；删除追加 `remove`；delta ≥ 4 MiB 时 `compactNameIndex` 写回 base 并截断 delta；在内存索引已加载时同时 `upsertFileIndex`（注意：`assemble` 会新分配整个 `hashes` 数组，是 O(total hash)，不是 O(Δ)）。

**裁定：Borrow 到二期 references。** 具体做法见 §3 与 §5.1.2/§7 Phase 2：

- 候选哈希只用于“排除不可能包含该标识符的文件”，最终仍以精确词边界校验为准（与 cinsight 一致）。
- 不要像 cinsight 那样整库常驻 69 MB；SQLite 存储用按文件 BLOB（排序 u32，可选 Bloom）或有界 LRU，按需流式扫描。
- 关键字过滤 `int/if/return/...` 可在我们实现时去掉，减少无意义哈希（cinsight 未做）。
- 引用查询结果缓存按 snapshot generation 失效即可，不需要单独 `snapshotIdentity`。

### 1.4 映射到 `index.Store` / SQLite，及何时换自定义索引

| cinsight 机制 | 作用 | 我们的对应物 | 裁定 |
|---|---|---|---|
| SIDX 列式快照（全量常驻） | 进程内符号表 | SQLite 表 + 按名查询（不常驻） | **Reject** 作为主实现；格式留作未来自定义索引参考 |
| SIDD delta + compaction | 崩溃后重放、避免重写 base | SQLite WAL + 单文件事务（`ReplaceFile`） | **Reject** 不需要；等价保证由 SQLite 提供 |
| MutableIndex overlay | 单文件保存 O(Δ) 可见 | `workspace.Snapshot` 的 overlay（打开文件 facts）+ generation；DB 存放已保存文件 | **Borrow**（overlay 查询优先、按代际失效缓存） |
| 懒引用索引 SINM + SIND | 引用候选收窄 | 二期 `files.ident_hashes` 或 `file_ident` 表 + 有界缓存 | **Borrow**（二期实现） |
| 内容哈希列 + 重复折叠 | 等价文件合并展示 | `files.content_hash` + `analysis`/query 层按 `(hash,name,kind)` 分组（可选） | **Borrow**（分组只影响展示，不丢候选） |
| include CSR + `isReachable`（深度 64） | 软排序“被包含优先” | `includes` 表 + 查询期 BFS（distance/firstHop），缓存 keyed generation | **Adopt 并扩展**（我们还需要 distance/firstHop） |
| `rankDefinitions` | 定义候选排序 | 合并进 D34 排序键 | **Borrow**（见 §1.4.1） |
| `groupDefinitions` | 内容相同副本折叠 | 二期展示层分组 | **Reference** |
| `conditionId` / `parentId` | 条件/父类型去重 | `guards` + 条件文本 intern；父类型用 `record_id`（符号 ID）而非名字 | **Adopt（改进）** |
| 版本不匹配即重建 | 派生缓存失效 | `meta.schema_version`/`extract_version`，不匹配就重建而不是写迁移 | **Adopt** |

#### 1.4.1 cinsight 排序键与我们的 D34 对照

`rankDefinitions` 的排序键（从高到低）：

1. `notIncluded`：源文件自身或被源文件直接/传递 include 的定义优先（`isReachable` 软排序，**不删除**未包含候选）；
2. `sameRoot`：与源文件属于同一个最长匹配 `indexRoot` 优先；
3. `sharedSegments`：共享目录前缀段数（不含文件名）；
4. `kindOrder`：`function > struct > union > enum > typedef > declaration > macro > member > enumConstant > variable`；
5. `extensionPreference`：类型符号优先头文件，函数优先源文件；
6. `depth` / `length`：路径更浅、更短；
7. `conditional`：同层时无条件定义优先于 `#if` 内定义；
8. `file` / `line` 稳定排序。

与 D34 合并建议：

- 保留 D34 的“可见性层级 → guard 状态 → 定义/声明偏好 → 签名匹配 → 路径接近度”；
- **吸收**：同 root 优先（D34 的 library root 优先级已覆盖，补 workspace 内 `root_id` 同根加分）、共享路径前缀段数、类型优先头文件/函数优先源文件、同层“无条件 > 条件”、include 可达性放在可见性层级内；
- 不吸收 `kindOrder` 的全局硬顺序（D34 已有查询偏好与 kind 语义，避免把 `member` 排到 `variable` 后等副作用）；
- 路径比较一律使用 `path_key`（平台规则），不要沿用 cinsight 的纯字典序或 si-lite 的 `toLowerCase()`。

#### 1.4.2 何时切自定义列式索引（决策门）

一期**不切**；满足以下任一条件且 SQLite 调优后仍不达标时再考虑：

- 代表性语料（如 10 万文件 / 100 万行）上 `SymbolsByName` + 取候选的 p95 超过 §9.1 目标（局部/同文件 <50 ms、跨文件 <100 ms），且已排除 N+1 查询/索引缺失；
- 冷启动加载或首查明显超目标（例如 >1–2 s），且 read-only 连接 + page cache 已调优；
- 索引体积/写入放大不可接受（每文件事务写入抖动、DB 超过预算 2 倍以上）；
- modernc SQLite 查询 CPU 成为瓶颈，或 Windows 文件锁/WAL 出现无法规避的问题；
- 需要 mmap/零拷贝或跨机器共享索引。

若切换，借用 cinsight 的设计并补齐我们的复杂度：排序名表 + 每名字/每文件切片 + include CSR + 内容哈希列；每条目增加**变长 blob**（类型/作用域/签名/参数）而不是 27 B 定长；append-only delta 需要尾部校验/截断 + 单写者 + 冲突检测（吸取 nameindex delta 的教训）；压缩/`flatten` 必须保留稳定 ID；版本不匹配直接重建。`index.Store` 契约测试须对 SQLite 与自定义实现跑同一套用例。

---

## 2. si-lite（`9d38d59`）：depth-4 表达式类型推导

### 2.1 resolver 全貌与数据前提

关键文件/符号：

- `src/core/resolver.ts`：`Resolver.resolve`、`expressionType`、`baseTypeName`、`typeFromDeclaration`、`typeTextOf`、`findLocalDecl`、`declInScope`、`enclosingAggregateName`、`enclosingFunctionName`、`identifierUses`、`membersOfType`、`memberOf`、`byName`
- `src/core/store.ts`：`SCHEMA`、`findSymbols`、`findDefinitions`、`membersOf`、`resolveInclude`、`includedBy`、`replaceFile`
- `src/core/extractor.ts`：`extract`、`unwrapDeclarator`、`scopeOf`、`aggregateName`、`normalizeInclude`
- `src/core/languages.ts`：`QUERY_SOURCE`（capture 名：`fn/decl/field/struct/.../call/ident`）
- `src/core/languages.ts` 的 `SymbolKind`：function/prototype/method/variable/field/struct/class/union/enum/enumerator/typedef/macro/namespace
- `src/indexer.ts`：`Indexer.buildProject`、`externalFiles`、`EXTERNAL_MAX_FILES`、`indexFile`、`indexUri`
- `src/providers.ts`：`SymbolService.resolveAt`、`references`、`filterOccurrences`

数据前提：

- 符号在 SQLite 中存 `name`、`qualname`、`kind`、`line/col/end_line`、**`signature`（整段声明的折叠文本，≤240 字符）**；没有结构化类型列。
- 本地变量/参数**不进入 SQLite**，只在打开文件的语法树里由 `findLocalDecl` 现场查。
- `Resolver` 把“表达式类型”表示为**去修饰的 base type 名字符串**（`baseTypeName`）：去掉 `const/volatile/static/extern/register/restrict/struct/union/enum/class/unsigned/signed`、`* & [ ]`、模板 `<...>`，取最后一个限定标识符（保留 `A::B` 整体）。指针/引用/数组/限定符/模板参数在类型字符串中**全部丢失**。
- `findDefinitions(name)` 排序 = `KIND_RANK`（function/method 0，macro/struct/class/typedef/enum/union 1，variable/enumerator 2，field 3，prototype 4）→ `(end_line - line) DESC`（长跨度优先）→ `path` → `line`；有非 prototype 时过滤掉所有 prototype，否则回退到 prototype。无同文件、无 include、无 root 优先级。
- 持久化：sql.js 把整个 SQLite 加载进 WASM 内存，保存时 `db.export()` 全量写文件（`Store.save`，**非原子写**）；FFmpeg 语料 135k 符号/2.9M 引用 → DB 约 195 MB（关引用索引 55 MB）、常驻约 450 MB / 峰值 1.1 GB。这与我们的磁盘索引 + 有界缓存目标冲突，只借 schema/查询形状。

### 2.2 `expressionType` 逐节点规则、来源优先级、深度

`expressionType(expr, filePath, depth = 0)` 返回 `string | undefined`（base 类型名）：

| AST 节点 | 行为 | 递归与深度 | 备注 / 缺陷 |
|---|---|---|---|
| `parenthesized_expression` | 取内层 | `depth + 1` | 透明 |
| `pointer_expression` / `unary_expression` | 取 `argument` 的类型 | `depth + 1` | **不区分运算符**：`*p`、`&x`、`!p`、`-x` 全部返回操作数类型；`!p` 应为 `int` 却返回 `p` 的类型 |
| `subscript_expression` | 取 `argument` 的类型 | `depth + 1` | 靠 `baseTypeName` 去掉 `[]`；指针/数组都退化为元素 base 名（成员查找够用，但丢失层级） |
| `cast_expression` | `baseTypeName(type 节点文本)` | **终止** | 显式 cast 覆盖操作数；只得到名字，后续靠 `memberOf` 的一层 typedef 回退 |
| `this` | 向上找 `class_specifier`/`struct_specifier` 的 `name` | **终止** | 返回类名（对象），而不是 `Class*`；只能配合 `->` 路径“碰巧”工作 |
| `identifier` | 先 `findLocalDecl`（局部/参数）→ `baseTypeName(local.typeText)`；否则 `store.findDefinitions(name).find(kind === variable || field)` → `typeFromDeclaration(signature, name)` | 不递归 | 全局回退按 `KIND_RANK/跨度/路径/行` 取**第一个**，不看同文件/include/static；`find` 找不到返回 `undefined` |
| `field_expression` | 先递归 `argument` 得 owner；`memberOf(owner, field)`；再 `typeFromDeclaration(member.signature, field)` | `depth + 1` | 只跟一层 typedef（见 §2.3）；无基类、无匿名成员、无命名空间 |
| `call_expression` | 仅当 `function` 是 `identifier`：`findDefinitions(fname).find(kind === function || prototype)`，取 `def.signature.slice(0, def.signature.indexOf(fname))` 再 `baseTypeName` | 终止（不递归实参） | 不支持 `obj.m()`、`p->m()`、`fp()`、`(*fp)()`、限定名；不按 arity 选；不按同文件选；如果返回类型文本里也含函数名（如 `struct pkt *pkt(...)`），`indexOf(fname)` 会截错 |
| 其他（字面量、`sizeof`、条件表达式等） | `undefined` |  |  |

**来源优先级（按语法位置而非全局线性顺序）：**

1. `cast_expression`：cast 类型立即覆盖其操作数（仅当表达式节点本身是 cast 时；显式转换优先于操作数自身类型）；
2. `parenthesized_expression`：透明；
3. `this`：最近的外层类/结构体名；
4. `identifier`：**局部/参数（`findLocalDecl`，innermost 作用域优先，按声明起点 < 引用起点）** → 全局 `variable`/`field`（`findDefinitions` 第一个）→ 未解析；
5. `field_expression`：先递归 receiver 类型 → `memberOf(owner, field)` 的声明类型 → 未解析；
6. `call_expression`：仅直接函数标识符 → 该函数的返回类型；
7. `pointer_expression`/`unary_expression`/`subscript_expression`：递归操作数（等价于“不改变 base 名”）。

**深度上限：** `if (!expr || depth > 4) return undefined`，初始 `depth = 0`，每次递归 `+1`；因此最多 5 层（0..4），即最多 4 次递归展开。`cast`/`this`/`identifier`/`call_expression` 不递归（终止）。没有 visited 集合或 step 预算（AST 递归天然有界，但每次 `identifier`/`field`/`call` 都会查 SQLite）。注意：README 的 `relationDepth` 1–4 是关系图展开深度（`src/core/graph.ts`），与这里的类型推导深度是两回事。

**局部声明查找（`findLocalDecl` / `declInScope`）：**

- 从 `node.parent` 向上走，只认 `compound_statement`、`for_statement`、`function_definition`、`lambda_expression`、`catch_clause` 作为作用域。
- `compound_statement`：只遍历**直接子节点**中的 `declaration`，且 `c.startIndex < beforeIndex`；不处理局部 `typedef`（`type_definition` 不是 `declaration`）、不处理声明嵌套在 `if` 单语句里（需要它自己的 compound 作为作用域）。
- `for_statement`：查 `initializer` 字段，若是 `declaration` 则查其 declarator。
- `function_definition` / `lambda_expression`：找 `function_declarator` 的 parameters，只认 `parameter_declaration` / `optional_parameter_declaration`。
- `catch_clause`：参数。
- 每个声明节点遍历 `childrenForFieldName('declarator')`，用 `declaratorName` 剥 `init_declarator/array_declarator/attributed_declarator/function_declarator/pointer_declarator/reference_declarator/parenthesized_declarator` 找到名字节点并统计 `stars`；`typeTextOf` 取 declarator 之前的所有命名子节点文本（含 storage class/qualifiers）再拼 `*`。
- **关键缺陷**：可见性用“声明节点起点 < 引用起点”，不是“声明符结束 ≤ 引用位置”；因此 `int a = a + 1;` 中初始化表达式的 `a` 会被判为局部变量（实际 C 作用域从声明符之后开始）；`int x, y = x;` 的 `x` 也被视为可见。
- `typeTextOf` 对 `array_declarator`/`function_declarator` 直接 break，所以局部数组/函数指针只得到“基础类型 + 显式 pointer_declarator 的星号”；`int (*fp)(void)` 得到 `int *`，函数类型完全丢失；`int *a[10]` 得到 `int *`（数组维度丢失）；`int a[10]` 得到 `int`。

**歧义处理：**

- 全局/成员/调用返回一律 `.find(...)` 取排序后的第一个，**不比较候选类型是否一致**，不返回候选列表／不说明原因；找不到返回 `undefined`。
- `byName`（名称解析，不是类型推导）才返回全部 `findDefinitions(name)`，同文件优先（`filePath.toLowerCase()` 比较），其余保持 store 顺序。
- `resolve` 的字段访问：`field_expression` 的 `field` 节点 → `expressionType(argument)` → `memberOf`；若 owner 类型未知或成员找不到，回退 `byName(name)`（返回所有同名符号，包含函数/变量，不做 member kind 过滤）。
- 成员声明自身（struct 体内的 `field_identifier`）：`enclosingAggregateName` 找外层 `struct/class/union`；匿名 typedef struct 借 `typedef` 后的第一个 declarator 名。
- `memberOf(typeName, field)`：先 `store.membersOf(typeName)`（`SELECT ... WHERE qualname >= type:: AND qualname < type::\uffff AND instr(substr(qualname, len+1), '::')=0 AND kind IN ('field','method','prototype')` 的直接成员）；找不到再找 `kind === 'typedef'` 的同名符号，并从 `signature` 用正则回退一层：
  - `typedef struct|union|class X Y` → 查 `membersOf(X)`；
  - `typedef [struct|union] X Y;` → 查 `membersOf(X)`。
  - 只跟**一层**；不跟链式 typedef、指针/数组 typedef、基类、匿名成员、using alias。

**`externalPaths` 的真实语义：**

- `siLite.externalPaths` 是 workspace 外的目录列表；`Indexer.buildProject` 调 `externalFiles(dir, headerLang)` 递归遍历（跳过 `.git`/`node_modules`/Source Insight 备份目录，最多 `EXTERNAL_MAX_FILES = 50000` 个文件），把这些文件与 workspace 文件**一起**交给同一个 SQLite 表；没有 watcher（外部树变化需重建/手动同步）。
- 它们与 workspace 文件处在同一个命名/排序空间：`findDefinitions` 不区分 root、不按 priority；`resolveInclude` 用路径后缀大小写不敏感匹配，`ORDER BY length(path) LIMIT 1` 取最短路径；`<...>` 与 `"..."` 不做区分。
- 对我们的映射：不要照搬“扁平合并”。我们已有 `[[root]]`（path/includes/defines/kind/priority/headers_only）与 D34 的 root 优先级；外部 SDK/HAL 头文件应作为 `kind=library`、默认 `headers_only=true` 的 root 索引，不进入 workspace 符号的同等优先级，也不改变 `static` 的 include 闭包可见性规则。

### 2.3 哪些规则进 Go、怎么改写

| si-lite 规则 | 裁定 | Go 中的实现 |
|---|---|---|
| 语法节点驱动的表达式类型链（paren/unary/subscript/cast/this/identifier/field/call） | **Borrow 骨架** | `analysis.InferExpr`；每个节点返回结构化 `model.Type` + 置信度 + unknown 原因 |
| 局部/参数先于全局（`findLocalDecl`） | **Adopt** | 作用域链查找：innermost 包含 offset 的 scope → 父链；局部/块作用域按**声明结束 ≤ 引用位置**过滤；参数在函数体起点可见；文件/记录作用域顺序不敏感 |
| 声明符剥壳 + `typeTextOf` | **Borrow 思路，替换** | `extract` 已在做 declarator 包装（见 `IMPLEMENTATION_MAP.md` 附录 A）；直接产出 `Type`，不要“先拼回文本再 regex” |
| `baseTypeName` 作为规范类型 | **Reject** | 只存 `Spelling` 用于 hover；`Type` 保留 Pointer/Array/Reference/Function/Quals/Params；`unsigned int` 与 `int` 不合并 |
| `typeFromDeclaration(signature, name)` 从签名文本反推类型 | **Reject** | 声明处抽取 `Type`；签名文本仅展示。`signature` 有宏/注释/多 declarator/同名返回类型时不可靠 |
| 一层 typedef 正则回退（`memberOf`/`membersOfType`） | **Borrow 思路** | 结构化 `TNamed.Target` + `ResolveNamed`：沿 typedef/using 链迭代，visited 集合防环，上限 16 跳；同时支持 `typedef struct {...} T` / `typedef T *P` 等 |
| 同文件优先（`byName` 的 `toLowerCase` 路径比较） | **Adopt 规则，修正实现** | 按 `path_key`（平台规则）比较，不用小写化（Linux 区分大小写）；`static` 符号在定义文件及其传递 include 闭包之外**过滤**而非仅降权 |
| 全局查找按 `KIND_RANK/跨度/路径` 取第一个 | **Reject** | 候选全部返回，按 D34 排序；类型推导仅在“唯一候选或所有候选规范类型一致”时下结论 |
| `cast_expression` 直接取 base 名 | **Adopt 语义** | 解析 cast 类型节点为完整 `Type`（含指针/数组/qualifiers）；目标未解析时 `TNamed`（Target=0），使用时 `Unknown(unresolved_named)` |
| `this` 返回类名 | **Reject/修正** | `this` 类型是 `Pointer(TNamed(Class))`；成员访问走 `->`；`const` 方法的 `this` 带 const 限定 |
| `unary`/`subscript` 一律递归操作数 | **Reject** | 操作符分派：`*` 解一层指针/数组得 Elem；`&` 包 `Pointer`；`!`/比较/逻辑得 `int`/`bool`；`+/-/~` 数值提升（简单返回操作数或 `int`）；`[]` 要求 Pointer/Array 否则 unknown |
| `call_expression` 只支持直接 identifier，返回类型从 signature 截取 | **Reject** | 用结构化 `TFunction.Ret`；支持直接函数、成员调用、函数指针/成员函数指针、限定名；按 arity 过滤；不解析 signature 文本 |
| 深度 4 固定 | **Adopt 原则，调参** | `maxExprDepth = 8`、`maxSteps = 32`、`maxTypedefHops = 16`、`maxMemberDepth = 8`；超限 `Unknown(depth_exceeded/step_budget)`；建议做成包内常量，基准后校准 |
| 歧义取第一个 | **Reject** | 多候选：规范类型一致 → 取类型但 `Weak` + 候选列表；不一致 → `TUnknown(ambiguous_...)` + 候选列表 |
| `undefined` 表示未知 | **Reject** | 显式 `UnknownWhy`；`Known::No`（如已解析完整 record 中不存在该成员）与 `Unknown(reason)` 分开 |
| `externalPaths` 平铺合并 | **Borrow 映射** | `[[root]]` + priority + `headers_only`；workspace root 始终索引源码（D7） |
| 枚举/结构体/成员/局部声明的抽取 | **Borrow 查询形状** | 我们的 `extract` 用自定义 query + 结构化 facts；`aggregateName` 的匿名 typedef 借名、`unwrapDeclarator` 的剥壳顺序可参考 |
| 整个 SQLite 内存导出保存 | **Reject** | modernc SQLite + WAL + 单写连接 + 每文件事务 |
| SQLite `refs` 表 `WITHOUT ROWID`、name intern、`membersOf` qualname 范围扫描 | **Borrow** | 见 §5；一期只建 schema 准备工作，不写全局 refs |

建议的 Go 推导入口（形状，不是最终代码）：

```go
type InferResult struct {
    Type       model.Type
    Conf       model.Confidence // 类型结论的置信度
    Evidence   model.Evidence
    Why        model.UnknownWhy // Type.Kind == TUnknown 时必填
    Candidates []model.SymbolID // 并列/歧义候选（可附带各自置信度）
}

type inferCtx struct {
    facts       analysis.Facts
    file        model.FileID
    at          model.Pos
    depth       int
    steps       int
    typedefSeen map[model.SymbolID]struct{}
    recordSeen  map[model.SymbolID]struct{}
}

const (
    maxExprDepth    = 8
    maxInferSteps   = 32
    maxTypedefHops  = 16
    maxMemberDepth  = 8
)

func (e *Engine) InferExpr(ctx *inferCtx, expr Expr) InferResult
```

`inferCtx.at` 用于局部声明可见性判断（声明结束 ≤ `at`）；`steps` 每跨符号一次加一，防“类型驱动递归”查询爆炸。

---

## 3. 内容哈希、增量更新与 blast-radius

### 3.1 两个上游的实际做法

| 维度 | cinsight（`indexer.ts`/`service.ts`） | si-lite（`indexer.ts`/`store.ts`） |
|---|---|---|
| 变更检测 | `mtimeMs + size`；`previous` 版本/hash 元数据可用才复用；roots 变化则全量重建 | `mtime + size`；保存当次全量重写 SQLite 文件 |
| 内容哈希 | 64 位（两个 32 位 FNV-1a）存于 `files` 列；**不重新计算**，只要求“旧快照有哈希”才允许复用；用于重复折叠与元数据完备性 | 无内容哈希 |
| 相同内容不同 mtime | 重扫并重写（哈希只用于事后折叠） | 重新解析 |
| per-file facts | 符号 + 位置 + condition + parent 名 + include 目标（已解析）+ 内容哈希 + 标识符哈希（引用索引） | 符号 + 签名 + 引用 + include 原始 path + bases |
| include 图 | 扫描时解析；未变化文件复用旧边；**目标消失**时重扫 includer（“I2”逻辑）；**目标新增不重解析**（raw include 不存储，README 明确列为限制） | 原始 include 存表；`includedBy` 用 SQL 后缀匹配；无增量失效联动 |
| 配置变化 | `indexRoots` 顺序/归一化变化 → 丢弃 previous 全量重扫 | `externalPaths`/include 变化后重新构建 |
| 持久化增量 | 符号表 delta + 引用索引 delta（各自 compaction） | 无：每次保存导出整库覆盖写 |
| 跨文件失效 | 无类型结论；只有 include 软排序 | 无（refs 只按名字） |

### 3.2 与 per-file facts + include 图结合的建议模型

我们的 D28：**每文件只存 facts；跨文件结论查询时计算**。因此“blast radius”只包括 facts 与 include 边/查询期缓存，不需要 clangd 式 TU 级失效。

#### 3.2.1 facts 身份键

```text
FactKey(file) = (content_hash, lang, extract_version, flags_hash)
  flags_hash = hash(root_id/root flags, defines, std, macro/blank 配置, header_language 影响)
  include_roots_hash 单独存 meta/roots，只影响 include 边解析，不影响 facts（除 macros/defines 改变时）
```

- 快路径：`size + mtime_ns` 与 `files` 行相同 → 跳过读盘/解析（两家都这样做）。
- 慢路径：`size` 或 `mtime_ns` 不同 → **读文件并算 content_hash**；与 `files.content_hash` 相同 → 只更新 `size/mtime_ns`（以及必要时 `flags_hash`），不重解析；不同 → 解析 + 抽取 + 事务替换。
- 哈希建议 128 位（截断 SHA-256/BLAKE2 等）而非 cinsight 的 64 位 FNV：64 位在百万文件规模碰撞概率虽低（约 n²/2⁶⁵），但 FNV 非密码学哈希且我们还要用它做变更判定与“内容相同”判断；128 位约 16 B/文件，成本可忽略。
- `extract_version` 递增时全量重建（派生缓存，不写迁移）。
- 打开文件 overlay：编辑期间在内存 facts，debounce 后重新抽取；保存/关闭时写回；查询优先 overlay（D37）。

#### 3.2.2 事件 → 动作

| 事件 | 重抽取文件 | 重解析 include 边 | 缓存/代际 |
|---|---|---|---|
| 文件内容变化（hash 变） | 该文件 | 该文件的 raw include 列表可能变 → 重解析该文件所有 include 行 | 清 include closure/member/macro 环境缓存；bump generation |
| mtime 变但 hash 不变 | 无 | 无 | 不 bump |
| 文件新增 | 新文件（若属于 root 且未被 exclude） | 用 raw include 的路径键/尾部键找可能 includer（含当前 unresolved 边）→ 只重解析这些文件的对应 include 行 | bump |
| 文件删除/重命名 | 删除旧 facts（级联） | 所有 `resolved_file_id = 旧ID` 的 includer 重解析；被删文件若是 tail-match 目标，也重解析那些 raw 行（因为可能改匹配到别的候选） | bump |
| root/`includes` 配置变化 | 仅当 `flags_hash`（defines/std/macro/lang）变化时重抽取受影响文件 | 受影响 root 的全部文件重解析 include 边（路径规则变了）；workspace 配置影响所有 | bump；include closure 缓存清空 |
| `header_language` 变化 | 所有 `.h` 文件按新 lang 重抽取（D36） | 不必须 | bump |
| `content_hash` 改变但源码语义相同（注释） | 按 hash 变化正常重抽取（简单正确；可选用“剥离后哈希”优化，但会把内容哈希和语义哈希分离，暂不做） | 该文件 include 行（若变了） | bump |

#### 3.2.3 include 边的 raw + resolved 存储（修正 cinsight 的缺口）

cinsight 只存“解析后命中索引内文件”的边，导致：

- 新增头文件不会让旧的 includer 重新解析（README 明确承认）；
- roots 变化只能全量重扫，因为它不知道原始 include 文本；
- 解析歧义/未命中不可诊断。

我们的 `includes` 表**每行**保存：

```text
file_id, line, raw_path, raw_norm (posix 归一, 去 ./), tail_key (末 1-2 段, 小写),
angled (<> vs ""), guard_id, resolved_file_id NULL, resolution (relative/as_is/root/tail/casefold/unresolved), resolved_at
```

- `resolveIncludePath`（我们 D35）候选顺序：引号相对当前文件 → 配置 include roots → 组件级 tail match（拒绝裸名）→ Windows 大小写不敏感重试；**记录匹配方式与歧义**（多个同样好的 tail 候选 → 保持 unresolved，不擅选）。cinsight 的顺序是“当前目录 → include 原样 → 各 root 前缀”，不做 tail match、不做大小写重试；它的更窄匹配减少误边，但漏掉 SDK 布局；我们的 tail match 需要 resolution 字段来标明“弱边”。
- 反向失效查询：新增/删除文件时按 `raw_norm` 的 basename/尾部与 `resolution` 查候选；只重解析候选行的若干 includer，而不是全工作区。
- 未解析边保留在表里（`resolved_file_id IS NULL`），供后续新增文件命中；这与 cinsight 丢弃未解析边不同。
- include 闭包（`fileID -> {distance, firstHop}`）**不写库**，查询期 BFS（深度上限可取 32/64），结果放有界 LRU，key 含 generation；任何 include 边变化/文件增删/root 变化都 bump generation（或显式失效）。cinsight 的 `reachableCache` 无上界且只存 bool；我们存 distance/firstHop 并限制条目数（如 256）。
- macro 环境/守卫叠加如果进入查询期计算，同样按 generation 失效；不要把跨文件宏环境写进文件 facts。

#### 3.2.4 Merkle 是否需要

单工作区、按文件哈希对比已经足够；Merkle 树只在“增量分享/远程索引/目录级聚合签名”时有价值（Norn/B1 的做法）。我们一期不做 Merkle，不以目录哈希代替逐文件内容哈希；否则会扩大失效范围、增加实现量。

#### 3.2.5 伪代码：单文件提交与 include 反查

```text
OnFileSaved(path):
  st := stat(path)
  old := store.File(path)
  if old != nil && old.size == st.Size && old.mtimeNs == st.MtimeNs: return
  data := read(path)
  h := contentHash(data)
  if old != nil && old.contentHash == h:
      store.TouchFile(path, st.Size, st.MtimeNs)   // 不解析
      return
  facts := extract(parse(lang(path), decode(data)), path)
  tx:
      store.ReplaceFile(facts)                     // 符号/作用域/include/宏/guard 全替换
      store.UpdateIdentHashes(path, hashes)        // 二期
      store.SetFileMeta(path, size, mtime, h, flagsHash, extractVersion)
  bumpGeneration()
  invalidateCaches()
  reResolveIncludesFor(path)                       // 只处理该文件的 raw include 行

OnFileAdded(path):
  if !inRoots(path) || excluded(path): return
  indexFile(path)                                  // 解析 + facts
  // 反向：找可能被它满足的未解析/旧解析边
  candidates := store.IncludesMatching(rawNorm/tailKey of path) // 记录 file_id, line
  for each include row: reResolveIncludeRow(row)   // 可能从 unresolved→resolved
  bumpGeneration(); invalidateCaches()

OnFileDeleted(path):
  includers := store.IncludersOf(path)             // resolved_file_id = path
  store.DeleteFile(path)                           // 级联删 facts；include 行 ON DELETE SET NULL
  for each includer: reResolveIncludesFor(includer)
  // 另外：路径可能被 tail-match 的未解析行
  for each row matching tailKey(path): reResolveIncludeRow(row)
  bumpGeneration(); invalidateCaches()
```

#### 3.2.6 与 cinsight 的差异总结

- cinsight 的“I2 重扫消失目标的 includer”只解决删除/跳过目标，**不解决新增目标**；我们存 raw include 后两者都解决。
- cinsight 因 raw include 不存储，include 目标只在新文件保存时解析；我们允许“新增头文件后只重解析候选 includer”。
- cinsight 的 `indexRoots` 变化丢弃整个 previous 重新解析全部文件；我们只需重解析 include 边，facts 仅在 flags（defines/macros/lang）变化时重抽取。
- cinsight 的 roots 改变还影响宏定义（它们没有 root defines）；我们的 `flags_hash` 明确分开“facts 相关”和“include 路径相关”的配置。

---

## 4. 对 lwclangd 语义层的具体补充

### 4.1 Type 模型（在 D32 基础上）

保留 D32 的 `TUnknown/TBuiltin/TNamed/TPointer/TArray/TFunction/TReference` + 逐层 `Quals` + `Target SymbolID` + `UnknownWhy`，补充/明确：

1. **`TNamed.Target` 指向“按拼写命名的实体”**（tag/typedef/enum/class 符号），不要求预先展开 typedef。`analysis` 提供 `ResolveNamed(type, visited) (Type, bool)`：沿 typedef/using 链迭代，visited 防环，上限 16；`typeDefinition` 可直接跳到 `Target`（typedef 或 record）。匿名 `typedef struct {...} T;` 在抽取时建立匿名 record 符号，typedef 的 `Target` 指向它。
2. **区分“有名字但目标未解析”和 `TUnknown`**：`TNamed{Name:"foo_t", Target:0}` 是已知名字、未知目标；只有尝试 `ResolveNamed` 失败并用于成员/调用时，结果才是 `TUnknown{Why: unresolved_named}`。这样 hover 可以显示 `foo_t` 拼写而不是丢掉类型。
3. **`TBuiltin.Name` 保留完整规范拼写**（`unsigned int`、`signed char`、`long long`、`_Bool`、`void`），不要像 si-lite 的 `baseTypeName` 去掉 `unsigned/signed`；`Type.EqualCanonical` 基于规范拼写/目标/结构比较，忽略顶层 quals（歧义判定用）。
4. **`TFunction`**：`Ret *Type`、`Params []Type`、`Variadic bool`；成员函数额外用符号行的 `record_id`/flags 标记，不把 `this` 塞进 `Params`。函数指针/成员函数指针都是 `TPointer(TFunction)`（按 declarator 构造）。
5. **`TArray`**：元素 `Elem`；可选 `Len`（`-1`=未知，解析简单整数常量）；`subscript` 只关心 `Elem`。
6. **`TReference`**：C++ 引用；typedef 解析时保留 `Reference` 层供 hover，成员访问前做一次“解引用/退数组”归一化。
7. **`Quals` 每层保存**（`const int *` vs `int * const`），不要全局一个 quals 集合。
8. **来源/证据不放进 `Type`**：`Type` 只描述静态类型；`Source`（declared/alias/auto/call/field/cast/this）与置信度放在 `InferResult`，避免同一个类型因推导路径不同而无法比较。
9. **序列化**：`extract` 产出 `Type`，`index` 以自描述版本化 blob 存 `symbols.type_blob`（标签字节 + kind + flags + 变长整数 + 内嵌字符串/符号 ID）；`DecodeType` 做边界与深度限制（防损坏 blob 导致递归爆炸）。一期不需要单独的 `types` 表；若后续需要类型级查询再建 `types`/`type_refs`（见 §5.1）。
10. **`UnknownWhy` 枚举**（建议集中定义，便于 hover 文案/测试）：

| 值 | 触发点 |
|---|---|
| `parse_error` | 声明/表达式处在解析错误区域或宏生成声明 |
| `macro_expansion` | 函数宏调用结果、未分类宏生成声明 |
| `unresolved_named` | `TNamed.Target` 找不到（typedef/struct/enum 未索引或在未解析 include） |
| `typedef_cycle` | `ResolveNamed` 遇到环 |
| `ambiguous_name` | 名称有多个候选，规范类型不一致或无法定序 |
| `ambiguous_type` | 多个成员/重载候选的返回/字段类型不一致 |
| `receiver_unknown` | `p->m`/`a.b` 的 receiver 表达式类型未知 |
| `not_pointer` | `->` 作用在已知非指针/数组类型 |
| `not_record` | `.`/`->` 归一化后不是 record/class/union |
| `member_not_found` | 已解析、完整的 record 中没有该成员（`Known::No` 的类型侧） |
| `record_incomplete` | record 有 parse_errors / 条件成员 / 未知宏，成员缺失不能判 No |
| `depth_exceeded` | 表达式/成员链/typedef 深度超限 |
| `step_budget_exceeded` | 跨符号查询预算耗尽 |
| `unsupported_expr` | 未实现的表达式节点（条件、赋值、`sizeof` 以外的复杂表达式等） |
| `no_return_type` | 函数声明损坏/缺返回类型（C89 隐式 int、宏生成） |
| `ambiguous_overload` | C++ 重载按 arity 过滤后仍多个且返回类型不一致 |
| `inactive_guard` | 仅命中 Inactive guard 分支（导航可返回低置信候选，类型判 unknown） |

### 4.2 作用域规则：在 D33 上补的细节

- **局部可见性用声明结束位置**，不是声明起点：`declEnd ≤ ref.Start`；`int a = a;` 右侧 `a` 不应命中本声明（si-lite 的 `declInScope` 会误判）。
- **作用域链**：`Block/For/Function/Prototype/Record/Enum/Namespace/Class`（D33 已列）+ 参数作用域属于函数，函数体 block 是子作用域；`for` 的 init 声明在条件、更新、body 可见，作用域结束于 `for` 末尾；`switch`/`while`/`if` 的 compound 各自成 block。文件/记录/命名空间作用域顺序不敏感。
- **C 命名空间**：ordinary（变量/函数/typedef/枚举常量）共享——局部变量可以遮蔽同名 typedef；**不要**先查 typedef 再查变量（si-lite 没有做类型查找分层，我们做时要把 ordinary 一起查）。tag（struct/union/enum）独立；member 独立；label 独立；macro 独立。`struct foo` 与 typedef `foo` 可能是两个不同实体，`member` 查找必须按 `TNamed` 的目标（tag 还是 typedef）走，不能只按名字。
- **`static` 可见性**：定义文件及其传递 include 闭包之外直接过滤（不是降权）；头文件 `static inline` 必须对包含者可见；`extern` 声明可以在其他文件匹配定义；D34 的可见性排序只对非 static 候选。
- **C++ 基础子集**：
  - namespace 作用域链：当前 namespace → 外层 namespace；`using` 别名在 scope 内可见（一期可只支持 `using A = B` 类型别名，`using namespace` 若工期紧张后置）；
  - 类成员函数体内：局部/参数 → 类成员（含基类，见 §4.3）→ 文件/namespace（C++ 的成员名遮蔽规则的最小近似）；out-of-line `void Cls::f(){}` 的 `Cls` 归属同一 `record_id`；
  - `this` 类型 `Pointer(TNamed(Cls))`（const 方法加 const）；
  - 重载：`qualified_name + arity` 分组，类型推导仅在返回类型一致时取（D5.4/D14）。
- **函数 prototype 作用域**：参数只在 prototype 的 declarator 内可见；K&R 参数声明/隐式 int 不追求，标记 unknown。

#### 4.2.1 作用域查找伪代码

```go
func LookupName(f *FileFacts, ns NameSpace, name string, at Pos) []SymbolID {
    // 1) 词法作用域链（只对打开文件有局部作用域）
    for s := f.InnermostScopeContaining(at); s != nil; s = s.Parent {
        hits := f.SymbolsInScope(s, ns, name)
        if len(hits) == 0 { continue }
        if isLocalScope(s.Kind) {                 // Block/For/Function/Prototype
            // 只取 declEnd <= at 的最后声明（源码顺序）
            hits = filterDeclaredBefore(hits, at)
            if len(hits) == 0 { continue }
        }
        return hits                                // 遇到即停（影子遮蔽）
    }
    // 2) 文件级 / include 闭包 / workspace / library roots：DB 候选 + D34 排序
    return rankCandidates(f, store.SymbolsByName(ns, name))
}
```

### 4.3 成员解析

输入：receiver 表达式类型 `Tr`、访问符（`.`/`->`）、成员名 `m`。

```text
ResolveMember(Tr, op, m):
  T := Normalize(Tr)                  // 按需解 typedef/using 链（visited、上限 16）
  if op == "->":
      if T.Kind == Reference: T = T.Elem
      if T.Kind == Pointer: T = T.Elem
      else if T.Kind == Array: T = T.Elem        // 数组退化
      else return Unknown(not_pointer)
  else: // "."
      if T.Kind == Reference: T = T.Elem
      if T.Kind != Named(record/class/union): return Unknown(not_record)
  rec := T.Target (record symbol)
  if rec == 0: return Unknown(unresolved_named)
  // 1) 直接成员
  hits := store.MembersOf(rec, m)      // record_id = rec AND name_id = m
  // 2) C11 匿名 struct/union 成员：展开匿名成员（记录在 record facts 中）
  // 3) C++ 单继承：基类按声明顺序 DFS/BFS，深度上限 8；收集所有命中
  if len(hits) == 1: return Member(hits[0])
  if len(hits) > 1: return Ambiguous(hits)           // 同层多继承/多基类
  if !rec.FactsComplete: return Unknown(record_incomplete)  // parse error/宏/条件成员
  return NotFound(m)                                  // Known::No
```

- 成员索引键用 `record_id`（符号 ID），不用 cinsight 的 parent 名字字符串；`record_id` 能区分同名 struct 的两个副本。
- 成员访问的“链式来源”`a.b.c`：每层 `ResolveMember` 后把类型传入下一层；任何一层 unknown 就把原因向上带（例如 `delta: auto p = get(); p->x` 的 `receiver_unknown`/`depth` 可解释）。
- 类型未知时的**导航**回退（不是类型推导）：在 include 闭包内按名字找 member 候选，全部标 `Heuristic`/`text_matched`，并保留候选列表（cinsight 的 field jump 与 si-lite `byName` 的做法）；**类型推导不因此回退**，直接 `Unknown(receiver_unknown)`。
- `->` 只解一层指针；`int **p; p->x` 在 C 中非法，应 `Unknown(not_pointer)` 或按 receiver 类型 `Pointer(Pointer(int))` 缺 record 报 `not_record`，不要无限解引用。
- C++ 基类/虚函数：一期只做静态类型 + 单继承成员；虚分派/多继承/模板成员后置（D14），命中基类成员时置信度 `Strong`（非 `Exact`）。

### 4.4 调用/返回类型推导

调用表达式 `callee(args...)` 的类型 = **callee 表达式类型的 `TFunction.Ret`**；一期不做实参类型推导影响结果（无重载解析/隐式转换），只在 C++ 重载时用 arity 过滤。

```text
InferCall(expr):
  // 1) 直接函数名
  if callee is identifier:
      locals := LookupName(ordinary, name, at)
      // 局部变量优先（可能遮蔽全局函数；C 允许局部函数指针/函数声明）
      if locals non-empty:
          fn := pick function/pointer-to-function locals
          if fn exists: return UnwrapFunction(fn.Type).Ret  // 不落到全局
          return Unknown(not_callable)                       // 局部遮蔽，不回退
      cands := global symbols kind Function (static 仅在定义文件及传递 include 闭包内可见；按 D34 排序)
      cands = FilterByArity(cands, len(args))  // 未知 arity 不过滤
      if len(cands)==0: return Unknown(no_declaration)
      if len(cands)==1: return cands[0].Type.Ret
      if all SameCanonical(Ret): return Ret with Weak/ambiguous candidates
      else: return Unknown(ambiguous_overload) + candidates
  // 2) 成员调用 obj.m() / p->m()
  if callee is field_expression:
      m := ResolveMember(type(obj), op, field)
      if m ambiguous/unknown: 带原因返回
      return UnwrapFunction(m.Type).Ret  // m 可能是函数或函数指针成员
  // 3) 函数指针表达式 (*fp)(), fp(), 数组下标函数指针
  t := InferExpr(callee)
  t = DerefAndUnwrap(t)
  if t.Kind == Function: return t.Ret
  return Unknown(not_callable / unsupported_expr)
```

- **禁止**像 si-lite 那样从 `signature` 文本截取返回类型（`struct pkt *pkt(...)` 会截错）；返回类型必须来自抽取的 `TFunction.Ret`。若只恢复了签名字符串（宏损伤/恢复解析），可生成 `TUnknown(parse_error/no_return_type)`，不要猜。
- 函数声明 `void f()`：`Ret = TBuiltin("void")`；在表达式中使用 `void` 作为值 → `Unknown`。
- 尾置返回 `auto f() -> T`、函数指针声明符 `int (*f(int))(void)`：抽取器按附录 A 的 declarator 包装规则构造 `TFunction`，与 si-lite 的文本方法无关。
- 函数指针字段 `struct ops { int (*open)(void); }`：`ops->open()` → member type `Pointer(Function(int,void))` → `Ret=int`。
- 构造/`new`/`operator()`/lambda 调用：一期 `Unknown(unsupported_expr)`；C++ 方法调用只做静态分派/arity，不做虚函数。
- **返回值推导的置信度**：直接唯一函数声明 → `Strong`（若函数是同文件/直接 include 且唯一）；经函数指针/成员函数 → 继承 receiver 链的最低置信度（声明类型明确则 `Strong`，`auto`/调用链则 `Weak`）；重载同返回类型 → `Weak`；不一致 → `Unknown(ambiguous_overload)`。

### 4.5 Unknown 处理

- **两态分离**：`Known::No`（“确定没有”：已解析且事实完整的 record 中找不到成员；作用域链/全局都没有该名字且不存在未解析 include/宏） vs `Unknown(reason)`（“现在不知道”：解析损坏、宏、条件 compile、深度/预算、未解析 typedef、receiver 未知、歧义）。
- 结果类型同时携带 `Candidates`，hover 可显示“为什么是 unknown + 有哪些候选”；导航类请求可把候选按 D34 排序返回并逐个标置信度。
- **不把 unknown 折叠成名字匹配**：类型推导里 receiver 未知/成员不存在时直接返回 `TUnknown`，不调用“按名找同名成员”；只有定义跳转/悬停的“候选展示”路径才允许名字匹配，并标 `Heuristic`/`text_matched`。
- guard：`Active` 不降级；`Unknown` 的候选只在没有 Active 候选时使用并 cap `Weak`（绑定/类型都最多 Weak，证据标 guard 原因；类型候选不一致则 Unknown）；`Inactive` 仅作低置信候选（`Heuristic`），类型不作为依据（`Unknown(inactive_guard)`）。
- 解析/宏：`extract` 标注 `ParseErrors` 与宏分类；record 只要含 parse error/条件成员/未知宏，缺成员就报 `record_incomplete`，不报 `Known::No`。

---

## 5. 索引 schema / 查询 / 格式改进

### 5.1 对当前 SQLite 逻辑模型的改进

一期仍用 `modernc.org/sqlite`（D19），不换存储；以下改进按“收益/成本”排序，均为 DDL 草案，不要求一次全落。

#### 5.1.1 修正两处概念问题

1. **符号名大小写**：C/C++ 标识符在 Windows 上也区分大小写（MSVC 同样区分）；D27 的大小写不敏感只适用于**文件路径**。因此 `nameIndex` 应是 `(NameSpace, name)` **精确匹配**，不要把 Windows 的 `name_fold` 折叠用于符号等值判断；若要工作区符号模糊搜索，单列 `names.fold` 仅用于搜索排序（可选）。
2. **父类型用 `record_id` 符号 ID**，不用 cinsight 的 parent 名字；同名 struct 两份副本不能混。

#### 5.1.2 DDL 草案（与现有计划对照）

```sql
-- 派生缓存：schema/extract 版本不匹配时直接重建，不写迁移（借 cinsight 版本失效策略）
CREATE TABLE meta (
  key   TEXT PRIMARY KEY,
  value BLOB NOT NULL
) WITHOUT ROWID;
-- keys: schema_version, tool_version, workspace_key, config_hash, extract_version, generation

CREATE TABLE roots (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL,
  kind INTEGER NOT NULL,          -- workspace | library | system
  priority INTEGER NOT NULL,
  headers_only INTEGER NOT NULL DEFAULT 1,
  includes_json TEXT,
  defines_json TEXT,
  flags_hash BLOB
);

CREATE TABLE names (
  id INTEGER PRIMARY KEY,
  text TEXT NOT NULL UNIQUE,      -- 精确；标识符大小写敏感
  fold TEXT                       -- 仅搜索/前缀用（可选）
);

CREATE TABLE files (
  id INTEGER PRIMARY KEY,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL UNIQUE,  -- Windows 折叠 / Linux 原样（D27）
  lang INTEGER NOT NULL,
  root_id INTEGER NOT NULL REFERENCES roots(id),
  size INTEGER NOT NULL,
  mtime_ns INTEGER NOT NULL,
  content_hash BLOB NOT NULL,     -- 建议 16B（128-bit）或 32B
  flags_hash BLOB NOT NULL,       -- defines/std/macro/lang 等 facts 相关配置
  extract_version INTEGER NOT NULL,
  parse_errors INTEGER NOT NULL DEFAULT 0,
  indexed_at INTEGER NOT NULL
);

CREATE TABLE scopes (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  parent_id INTEGER REFERENCES scopes(id),
  kind INTEGER NOT NULL,          -- File/Record/Enum/Namespace/Class（持久化）
  start_byte INTEGER NOT NULL,
  end_byte INTEGER NOT NULL,
  name_id INTEGER REFERENCES names(id),
  qualified TEXT
);
CREATE INDEX scopes_by_file ON scopes(file_id, start_byte);

CREATE TABLE symbols (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ns INTEGER NOT NULL,            -- ordinary/tag/member/label/macro
  name_id INTEGER NOT NULL REFERENCES names(id),
  kind INTEGER NOT NULL,
  flags INTEGER NOT NULL,         -- is_definition/declaration/static/extern/inline/method/...
  scope_id INTEGER REFERENCES scopes(id),
  record_id INTEGER REFERENCES symbols(id), -- 成员所属 record
  line INTEGER NOT NULL, col INTEGER NOT NULL,
  end_line INTEGER NOT NULL, end_col INTEGER NOT NULL,
  start_byte INTEGER NOT NULL, end_byte INTEGER NOT NULL,
  type_blob BLOB,                 -- 结构化 model.Type（版本化编码）
  signature TEXT,                 -- 仅展示
  guard_id INTEGER,
  detail_blob BLOB                -- 参数名/属性/doc/UnknownWhy 等冷数据（可选）
);
CREATE INDEX symbols_by_name   ON symbols(ns, name_id);
CREATE INDEX symbols_by_file   ON symbols(file_id, start_byte);
CREATE INDEX symbols_by_record ON symbols(record_id, name_id);
CREATE INDEX symbols_by_scope  ON symbols(scope_id, name_id);

-- 原始 include 行（未解析也保留）+ 解析结果
CREATE TABLE includes (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  line INTEGER NOT NULL,
  raw TEXT NOT NULL,
  raw_norm TEXT NOT NULL,         -- posix 归一、去掉 ./、去引号/尖括号
  tail_key TEXT NOT NULL,         -- 末 1–2 段（小写），反向查找用
  angled INTEGER NOT NULL,
  guard_id INTEGER,
  resolved_file_id INTEGER REFERENCES files(id) ON DELETE SET NULL,
  resolution INTEGER NOT NULL,    -- 0 unresolved / 1 relative / 2 as_is / 3 root / 4 tail / 5 casefold
  resolved_at INTEGER NOT NULL
);
CREATE INDEX includes_by_file   ON includes(file_id);
CREATE INDEX includes_by_target ON includes(resolved_file_id);
CREATE INDEX includes_by_raw    ON includes(raw_norm);
CREATE INDEX includes_by_tail   ON includes(tail_key);
```

与现计划的差异与理由：

- `symbols` 用 `name_id` 指向 `names`，减少重复长标识符；`name` 精确唯一即可，`fold` 只服务搜索。
- `type_blob` 替代一期独立 `types` 表：`types` 表（id/spelling/kind/canonical/target/record）在“每个声明一个类型”时并不能复用多少，反而增加 per-file 替换的 FK/清理成本；若要类型级查询（例如“哪些符号使用 type T”，二期 references/typeDefinition 增强）再增加 `type_refs(type_symbol_id, symbol_id, kind)` 或 `types` 表。若实测 blob 重复率高，可加 `type_pool(hash, blob)` 去重（Option B），但不在一期。
- `scopes` 只持久化文件级/记录/枚举/命名空间/类作用域（支撑文件级符号的父链）；**函数/block/for 等局部作用域和局部变量不写 DB**（D13），只存在于打开文件的 `FileFacts`/overlay。这样全局索引体积不随局部变量增长。
- `includes` 增加 `raw_norm`/`tail_key`/`angled`/`resolution`，这是修正 cinsight “不存 raw include 导致新增目标不可发现”的关键；未解析行保留；`ON DELETE SET NULL` 保证删文件后 raw 行还能被重新解析。
- `files.content_hash` 用 128/256 位强哈希；`flags_hash` 与 `include` 路径配置分离（见 §3.2）。
- `guards`/`macros`/`relations` 仍在计划中；条件文本和签名可入 `strings` 表 intern（cinsight 的 `conditions` 字符串表做法），避免每行重复长条件文本。`occurrences` 一期只预留；二期的 `refs` 表按 si-lite 形状：`WITHOUT ROWID`、`PRIMARY KEY(file_id, seq)`、`name_id` intern、`from_symbol`、索引 `(name_id, kind)` 与 `(from_symbol, kind)`。
- 不写跨文件结论进 DB（D28）；include 闭包、候选排序、置信度都在 `analysis` 查询期计算。

#### 5.1.3 查询模式

```sql
-- 按名取候选（ns + 精确 name）：一次取回，Go 侧按 D34 排序
SELECT s.id, s.file_id, s.kind, s.flags, s.scope_id, s.record_id,
       s.line, s.col, s.end_line, s.end_col, s.type_blob, s.signature, s.guard_id
FROM symbols s
WHERE s.ns = ? AND s.name_id = ?;

-- 成员（record_id 优先）
SELECT ... FROM symbols s WHERE s.record_id = ? AND s.name_id = ?;

-- 工作区前缀（大小写敏感，利用 names.text 索引范围扫描；参考 si-lite symbolsWithPrefix）
SELECT s.*, n.text FROM symbols s JOIN names n ON n.id = s.name_id
WHERE n.text >= ? AND n.text < ?          -- upper = prefix[:-1] + (last+1)
ORDER BY n.text, s.kind, s.file_id, s.start_byte;

-- 最内层 scope（打开文件 facts 在内存时不必查；DB 仅用于文件级 scopes）
SELECT id, kind, start_byte, end_byte FROM scopes
WHERE file_id = ? AND start_byte <= ? AND end_byte >= ?
ORDER BY start_byte DESC LIMIT 1;

-- include 反向失效（新增/删除目标）
SELECT id, file_id, line, raw FROM includes WHERE tail_key = ?;
```

- 不在 SQL 里写 `ORDER BY KIND_RANK, (end_line-line) DESC` 之类的策略（si-lite 做法）；SQL 只取候选，排序/置信度/可见性在 Go 用 `analysis` 的同一套排序键（D34）计算，避免两处规则漂移。
- 每个连接准备常用 prepared statement；候选查询一次 `IN`/join 取回所需列，避免逐候选 N+1。
- 只读连接 `query_only=ON`，写连接单写；每文件一个 `BEGIN IMMEDIATE` 事务，先删该 file_id 的 symbols/scopes/includes/macros/guards/relations 再插入；提交后 bump generation。
- include 闭包：按需 BFS（用 `includes WHERE file_id=? AND resolved_file_id IS NOT NULL`），结果 `{target -> {distance, firstHop}}` 放有界 LRU，key `(generation, fromFile)`；或 SQLite 递归 CTE + 深度限制，但重复查询缓存更划算。

### 5.2 与 cinsight 格式的对照（如果未来做自定义索引）

| cinsight 列 | 我们的对应 | 备注 |
|---|---|---|
| `names[]` + `nameOffsets` | 名字字典 + 每名字切片 | 需要额外按文件切片与类型 blob |
| `nameIds/fileIndexes/lines/endLines/columns/kinds` | 同名字段（加 endCol/startByte/endByte/ns/flags/recordId） | 我们每符号定长部分会 >27 B |
| `conditionIds/parentIds` | `guard_id`/`record_id` | parent 用符号 ID |
| `fileEntryOffsets/fileEntryIndexes` | per-file facts 切片 | |
| `contentHashLo/Hi` | `files.content_hash`（128/256 位） | 强哈希 |
| `includeOffsets/includeTargets` | `includes` + include CSR/闭包缓存 | 需要 distance/firstHop、raw 行 |
| 无 | `type_blob`/`scope` | 变长 blob，不能直接套定长列 |
| 无 | 本地变量/参数（overlay only） | D13 |

### 5.3 何时切换自定义索引（与 §1.4.2 同一门）

- 先做 SQLite 调优：覆盖索引、prepared statement、避免 SELECT 全列（先取热列，`type_blob`/`signature` 按需）、批量候选查询、`PRAGMA optimize`/`ANALYZE`、page cache 8 MiB（D19）。
- 只有实测仍不达标才考虑自定义列式索引；切之前用 `index.Store` 契约测试固定语义（`ReplaceFile`/`DeleteFile`/`SymbolsByName`/`FileFacts`/`Includes`/`Includers`）；实现时照 cinsight 做排序名表、per-file 切片、include CSR、版本化头和边界校验，但必须保留稳定 ID、变长类型/作用域数据、raw include 行和增量反查能力。

---

## 6. 证据 / 置信度映射（Exact / Strong / Weak / Heuristic / Unknown）

### 6.1 两个独立结论

- **绑定置信度**：这个名字/访问指向哪个符号（definition/declaration/implementation 候选）。
- **类型置信度**：推导出的表达式/成员/调用返回类型有多可靠（hover/成员补全用）。
- 另设 **`Evidence` 来源**：`resolved_lexical`（词法作用域精确）、`resolved_type`（类型驱动结构精确）、`inferred_type`（auto/返回/成员链推导）、`text_matched`（仅名字/标签）、`macro_alias`（宏别名）。对应 D34 的 `resolved`/`inferred`/`text_matched`，可放在结果 detail 里供 hover/日志展示。

```go
type Confidence uint8
const (
    Exact Confidence = iota
    Strong
    Weak
    Heuristic
    Unknown // 仅与 UnknownWhy 搭配；不是可比较的等级
)
```

### 6.2 规格定义

| 等级 | 含义 | 绑定场景 | 类型场景 |
|---|---|---|---|
| **Exact** | 直接从词法作用域内声明/唯一直接结构得出，无跨文件搜索、无推导 | 局部/参数/局部 typedef 在作用域链内且 `declEnd ≤ ref`；`static` 在定义文件或直接/传递 include 闭包内；直接唯一 record 字段且 receiver 类型为显式声明、无 typedef 跳转 | 声明类型明确且目标唯一（本地/同文件 record）；`cast` 的目标类型解析唯一；`this` 的类已解析 |
| **Strong** | 单跳/跨文件唯一解析，或经完整解析的别名链；无歧义 | 唯一全局符号（同文件或 include 闭包内）；成员经 1+ 层 typedef/using 全部唯一；单继承唯一基类成员；函数返回类型来自唯一函数声明；include 闭包内唯一函数定义 | 成员/调用返回经唯一声明；别名链全部解析；函数指针类型来自声明；auto 初始化表达式为 Exact/Strong 时继承（取 min） |
| **Weak** | 存在竞争/非唯一/推导链含推断，但仍可给出有意义候选 | 多个候选规范类型一致；仅 workspace 内未 include 的唯一符号；传递 include 较深的候选；宏别名解析到明确类型；receiver 未知时按名字在 include 闭包内找到唯一成员候选 | 推导链含任意非声明步骤（call return 嵌套/auto/字段链中的推断）；重载按 arity 收窄后同返回类型；guard Unknown 的唯一候选 |
| **Heuristic** | 名称/文本匹配、无类型或结构证据，或依赖不完整/条件信息 | cinsight 风格 field jump（不看 receiver 类型）；si-lite `byName` 回退；跨 root/重复内容副本；guard Inactive；解析损伤/宏生成声明；未在 include 闭包内的同名候选 | 不用于类型置信度：类型只用 Exact/Strong/Weak/Unknown，推不出时返回 `TUnknown` |
| **Unknown** | 无法确定，必须说明原因 | 无候选；候选规范类型不一致/歧义；receiver 未知/非 record；成员缺失但 record 不完整；typedef 环/未解析；深度/预算；解析错误/宏 | 同左，返回 `TUnknown{UnknownWhy}`，并保留候选列表 |

### 6.3 影响置信度的公共规则

1. **链式传播取最小**：`a.b.c()` 的类型置信度 = min(各层)；`Exact < Strong < Weak < Heuristic`。任何一步 `Unknown` 直接向上传播 `UnknownWhy`（不降级成名字匹配）。
2. **guard**：`Active` 不降级；`Unknown` 只在无 Active 候选时使用，绑定与类型都 cap 到 `Weak`（类型候选不一致则 `Unknown`，证据标 guard 原因）；`Inactive` 候选只作 `Heuristic` 展示，类型 `Unknown(inactive_guard)`。
3. **include/root 可见性**：同文件/词法 = 基础等级；直接/传递 include 闭包内唯一 = `Strong`（不再因传递距离降到 Weak，距离只影响排序；若要更保守可把 >2 跳 cap 到 Weak，基准后定）；未被 include 的 workspace 唯一 = `Weak`；library root 唯一 = `Weak`；多个同内容副本/跨 root 重复 = `Heuristic`。
4. **重复/折叠**：内容哈希相同的副本只折叠**展示**（cinsight `groupDefinitions`），不改变候选存在性；代表选中时仍按 D34 排序；`copies > 1` 不单独作为降级依据，但跨 root 同名不同内容副本竞争 → `Heuristic` 或候选并列。
5. **宏**：类型名宏/别名解析成功 → 类型 `Strong`（`Evidence=macro_alias`）或 `Weak`（若宏分类不确定）；函数宏调用结果 → `TUnknown(macro_expansion)`；宏生成声明 → `Unknown(parse_error)`/`Heuristic` 候选（不强类型）。
6. **解析损伤**：`ParseErrors > 0` 或声明落在 damage 内 → 绑定 `Heuristic`、类型 `Unknown(parse_error)`；record 不完整时缺失成员 → `Unknown(record_incomplete)` 而非 `Known::No`。
7. **C++ 重载**：arity 过滤后多个且 `Ret` 规范类型一致 → 类型 `Weak` + 候选；不一致 → `Unknown(ambiguous_overload)` + 候选；虚函数静态类型推导 `Strong`（不声称精确分派），证据 `resolved_type`。
8. **cast**：cast 明确 `Exact`（类型来自语法显式指定且解析成功）；cast 目标 `TNamed` 未解析 → 类型保持 `TNamed(Target=0)`，用于成员/调用时 `Unknown(unresolved_named)`，绑定仍可按名字候选 `Weak`。
9. **`Known::No` vs `Unknown`**：仅当目标 record 事实完整、无宏/条件成员、且作用域/record 都查完才返回 `Known::No`；否则 `Unknown(reason)`。导航无候选时区分“确定不存在”和“可能被宏/条件/未索引 include 隐藏”。

### 6.4 上游结果到本表的对应

| 上游情形 | 映射 |
|---|---|
| si-lite `resolve` 返回 `kind:'local'`（作用域链命中） | 绑定 `Exact`；类型按声明类型 `Exact`，`auto` 看初始化 `min` |
| si-lite `kind:'member'`（`expressionType` 解析 receiver 成功） | receiver 显式声明且无别名 → `Exact`；经 typedef/继承/返回 → `Strong`/`Weak`；`expressionType` 未知后回退 `byName` → `Heuristic` |
| si-lite `kind:'symbols'`（`byName`） | 同文件唯一/直接 include → `Strong`；多候选/未 include → `Weak`；同名 field 回退 → `Heuristic` |
| si-lite `findDefinitions` 仅 prototype 回退 | 声明查询 `Strong`；implementation 查询不返回（D11） |
| cinsight field jump（不看类型，所有同名 member） | `Heuristic` + `text_matched`；include 排序只改顺序不改等级 |
| cinsight include-visible 软排序 | 排序键（D34 可见性层级），同时作为 `Strong`/`Weak` 的可见性判定依据 |
| cinsight conditional 文本（不打分支） | 映射 guard `Unknown`（cap `Weak`）；If 分支明确 Inactive → `Heuristic`/`Unknown` |
| cinsight 重复内容折叠 | 展示分组；不作为类型证据 |
| cinsight 名字索引候选命中后精确校验 | 候选收窄只影响性能；结果仍按上述等级标注，不看哈希 |

---

## 7. 分期落地与验收

### Phase 0（walking skeleton）

- `internal/model`：`Type` 补充（`TNamed.Target` 语义、`TBuiltin` 规范拼写、`TFunction.Ret/Params`、`TArray.Elem`、`Type.UnknownWhy`、`UnknownWhy` 枚举、`Confidence`/`Evidence`/`Known`）。
- `internal/extract`：从声明 declarator 直接构造结构化 `Type`（不用 signature 文本反推）；产出文件级/record 作用域（局部作用域只在打开文件 facts）；收集 raw include（path/angled/line）。
- `internal/index/sqlite`：`meta/files/names/symbols/scopes/includes` 最小 schema；`content_hash`/`extract_version`/`flags_hash`；每文件事务；`SymbolsByName`/`MembersOf` 查询。
- `internal/analysis`：作用域链局部查找（declEnd 规则）；直接成员解析；直接函数调用返回；cast/this；`UnknownWhy` 显式返回。
- 测试：si-lite 例子移植为表驱动：`p->c` 本地 vs 全局、`int a = a;`、`int x, y = x;`、`for` init 作用域、数组/函数指针 declarator、typedef 一层/链式、匿名 struct、`get_pkt()->size`、`this`、函数指针成员/调用；golden `FileFacts` 的 `type_blob`。

### Phase 1（完整导航基线）

- include 边 raw/resolved + resolution 质量 + 新增/删除/root 变化反查失效（§3.2）。
- include 闭包缓存（distance/firstHop，generation keyed，有界 LRU）。
- 成员解析扩展：typedef 链（visited/上限 16）、C11 匿名 struct/union、C++ 单继承、record 不完整判定。
- 调用推导扩展：成员调用、函数指针/成员函数指针、限定名、arity 过滤；返回类型结构化。
- 排序：合并 cinsight 的同 root/共享前缀/头文件偏好/无条件 tie-break 到 D34；`static` 过滤。
- 置信度/证据接入 `Result`/`Hover`；guard 降级规则。
- root 映射：`externalPaths` → `[[root]]` library + priority + `headers_only`（D7）。
- `workspace/symbol` 前缀范围扫描；`files.content_hash` 快路径；`extract_version` 重建。
- 验收：真实嵌入式语料 + 两个上游语料片段；冲突/重复 struct、条件分支、未解析 include、宏别名、`GPIOA->IDR` 类表达式；p95 查询/内存/冷启动基准。

### Phase 2（语义增强 / 可选索引）

- 每文件 identifier hash（去关键字）+ references 候选收窄；SQLite 按文件 BLOB（排序 u32，可叠加 Bloom）+ 流式扫描或有界缓存；`WITHOUT ROWID` refs 表（借 si-lite schema）；结果缓存 keyed generation。
- 内容相同副本展示折叠；`type_refs`（若需要类型级查询）。
- C++ 深化：namespace/using、成员函数隐式类作用域、单继承多重路径、重载 arity/返回一致判据。
- 宏值表达式类型推导（D30 已规划）接入，证据 `macro_alias`/`Weak`。
- 若 §1.4.2 门触发，再做自定义列式索引；先做 `index.Store` 契约测试。

### 明确不做（Reject 清单）

- 把 cinsight 全量快照/69MB 级引用索引常驻内存（违 D37）。
- 把 cinsight 的符号 delta/compaction 作为 SQLite 之上的第二套持久化（WAL 已覆盖；增加一致性与跨进程复杂度）。
- si-lite 的 `signature` 文本反推类型/返回类型、`baseTypeName` 丢失指针与 unsigned/signed、`this` 返回类名、全局同名首匹配、`KIND_RANK` 写死在 SQL。
- si-lite 的 `externalPaths` 平铺合并（改为 root + priority + headers_only）。
- 全库导出的保存策略（非原子、全量写）；我们坚持 WAL + 事务。
- 把 `reachableCache`/overlay changed 扫描做成无界结构；所有缓存需有界 + generation 失效。

---

## 8. 逐项裁定汇总

| 条目 | 裁定 | 理由/落点 |
|---|---|---|
| cinsight 列式快照 v5 布局 | **Reference** | 未来自定义索引格式；一期 SQLite；内存目标冲突 |
| cinsight delta + compaction | **Borrow 思想 / Reject 实现** | 事务 + WAL 已提供 O(Δ) 与恢复；overlay + 代际失效可借 |
| cinsight overlay（base + changed） | **Adopt 思想** | `workspace` 的 overlay + snapshot generation；查询按代际失效缓存 |
| cinsight 每文件 identifier hash/懒引用 | **Borrow（二期）** | 候选收窄 + 词边界校验；SQLite BLOB/有界缓存，不整库常驻 |
| cinsight 内容哈希/重复折叠 | **Borrow** | 强哈希存 `files`；折叠只展示 |
| cinsight `rankDefinitions` | **Borrow** | 合并进 D34：同 root、共享前缀、头文件/源文件偏好、无条件 tie-break |
| cinsight include 反查（I2） | **Adopt + 扩展** | 增加 raw include 存储与“新增目标”反查 |
| cinsight 版本不匹配重建 | **Adopt** | `meta.schema_version`/`extract_version`；不写迁移 |
| si-lite `expressionType` 骨架 | **Borrow** | `analysis.InferExpr` 的语法驱动入口；替换为结构化 Type |
| si-lite 局部/参数优先 + 作用域回溯 | **Adopt（修正 declEnd）** | 作用域链 + 声明结束位置过滤 |
| si-lite base type 字符串 / signature 解析 | **Reject** | 仅展示；类型在 `extract` 结构化 |
| si-lite typedef 一层正则回退 | **Borrow 思路** | 结构化 `TNamed.Target` + 链式解析 + visited/上限 |
| si-lite `memberOf` 直接成员 | **Adopt + 扩展** | `record_id` 成员索引；匿名成员、单继承、不完整判定 |
| si-lite 深度 4 | **Adopt 原则** | 8 + step/visited；超限显式 unknown |
| si-lite 歧义首匹配 | **Reject** | 候选一致才取类型，否则 unknown + 候选 |
| si-lite call 返回（signature 截取） | **Reject** | 结构化 `TFunction.Ret` + 函数指针/成员调用 |
| si-lite `this` / unary / subscript | **Reject 修正** | `this` 为 `Class*`；操作符分派 |
| si-lite `externalPaths` | **Borrow 映射** | `[[root]]` + priority + headers_only |
| si-lite SQLite name intern/refs/membersOf 查询 | **Borrow** | 二期 refs schema；一期 names/symbols 查询 |
| si-lite 整库导出保存 | **Reject** | WAL + 单写事务 |
| si-lite `toLowerCase()` 同文件比较 | **Reject** | `path_key` 按平台规则 |
| 证据/置信度规则（§6） | **Adopt** | 绑定/类型分轴；Exact/Strong/Weak/Heuristic/Unknown + Evidence |

---

## 9. 风险与待验证

1. **SQLite 查询成本**：成员/链式推导可能每个 expression 触发 1–2 次查询；`a.b.c`/`f()->g()->h` 需要批量/缓存，否则延迟累积。需在真实语料上测 p95 与候选 N+1；必要时把打开文件对应的 include 闭包内符号按名缓存，但要有界并随 generation 失效。
2. **强哈希成本**：128/256 位哈希读文件计算；对比 cinsight 64 位 FNV 的 737 MB/s（JS）；Go 可用 SHA-256/BLAKE2，基准后确定截断长度与是否只在 stat 不匹配时算。
3. **si-lite 的 depth 4 只是经验值**：真实嵌入式表达式（宏/结构体链）可能需要更深；8 + step 预算需用样本校准，超限必须有明确 hover 原因。
4. **C++ 子集边界**：本报告只补到单继承、namespace/成员函数作用域、`this`、函数指针/成员函数调用；模板、重载解析、虚分派、多继承仍按 D14 后置。不要因为 resolver 能“名字匹配”就升级成编译级承诺。
5. **条件编译**：`record_incomplete` 的判定依赖 extract 的 guard 状态与 `ParseErrors`；需与 `internal/extract` 的宏分类/修复结果联合测试，避免“成员缺失”被误报 `Known::No`。
6. **引用索引（二期）内存**：cinsight 68k 文件 69MB 全量常驻不可接受；我们的 per-file BLOB/Bloom 方案需测 10 万文件时的候选查询延迟与 false positive；必要时只在 references 请求时按需加载并做 LRU。
7. **两处上游数据不可复核**：cinsight/si-lite 的 README 性能数字来自其作者机器（TS/V8/sql.js WASM）；本报告只证实算法与数据结构，不把这些数字当作 Go+SQLite 的性能承诺。
8. **许可证**：两者均 MIT；本报告不复制代码，仅提取设计；若未来复用任何代码片段需保留版权/许可并复核（当前裁定为无代码复用）。
