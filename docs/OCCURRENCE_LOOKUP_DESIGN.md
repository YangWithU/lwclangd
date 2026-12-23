# Occurrence 反查接口设计（二期 references 地基）

状态：设计稿（未实现）。对应 D28 / D37 / D41 / D66，及 `research/notes/D1-index-typeinfer.md` §1.3 的 cinsight 懒引用索引裁定（Borrow 到二期）。

## 0. 背景与量级预估

一期已在 `occurrences` 表落库 use-site facts（schema v2，列：`file_id, file_order, span_start, span_end, name, kind, ns, args, write, guard`），仅支持按文件正查（`occurrences_by_file`）。二期的 `textDocument/references` 需要**按 (ns, name) 反查全工作区**。

量级预估（决定接口形态）：

- 中型 C 工程（10 万行）每文件 occurrence 约 50–300 条，总计约 100–300 万行。
- 常见名（`init`、`buf`、`i` 等）：数千到数万条命中；局部名（局部变量、static 函数）通常 < 100 条。
- D37 约束：不把全量符号表/occurrence 载入内存。因此接口必须支持**流式/分页**，且调用方（LSP 层）本身也需要分批返回。

结论：接口采用**游标分页迭代**而非一次性返回 `[]model.SymbolOccurrence`。常见名的命中集可能超出内存预算，且 references 在 LSP 协议层天然是分页消费。

## 1. Store 接口扩展（D41 接缝）

D41 规定接口由消费方定义。检查结果：

- `internal/analysis` 是 references 查询管线的真正消费方，但 `analysis.Facts`（`internal/analysis/facts.go`）已经是消费方侧的窄接口（含 `Includers`）。references 所需的反查应**加到 `analysis.Facts`**，`index.Store` 作为实现方满足它。
- `internal/lsp` 通过 `analysis.Engine` 间接消费，不直接触碰 index——不新增 LSP 侧接口。
- `workspace.Snapshot`（overlay）也需实现同一方法：overlay 文件的 occurrences 来自内存 facts，DB 文件走 Store。

### 1.1 `analysis.Facts` 扩展（消费方接口草案）

```go
// OccurrencePage is one batch of a streamed by-name occurrence lookup.
// Cursors are opaque; a zero Cursor starts from the beginning, and
// Cursor.Valid == false means no more results.
type OccurrencePage struct {
    Items []model.SymbolOccurrence
    Next  OccurrenceCursor
}

// OccurrenceCursor is an opaque continuation token for OccurrencesByName.
// The zero value starts iteration; Valid==false marks exhaustion.
type OccurrenceCursor struct {
    // internal ordering key: (name_id, file_id, file_order) of last row.
    LastFileID  model.FileID
    LastOrder   int64
    Valid       bool
}

// OccurrencesByName streams every persisted use-site occurrence of
// (ns, name) in worktree-indexed files, ordered by (file_id, file_order).
// ns is matched exactly; name is case-sensitive (same rule as SymbolsByName).
// Implementations must stop and return ctx.Err() if ctx is canceled.
// Overlay files (open, unsaved) are NOT included — the caller merges them
// from in-memory facts (see §4).
OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
    pageSize int, after OccurrenceCursor) (OccurrencePage, error)
```

### 1.2 `index.Store` 实现签名

```go
// OccurrencesByName streams occurrences matching (ns, name) exactly, ordered
// by (file_id, file_order), in pages of at most pageSize items (pageSize <= 0
// means a default of 1000). The returned cursor resumes after the last item.
OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
    pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error)
```

取舍说明：

- **一次性切片 vs 流式**：一次性 `[]model.SymbolOccurrence`（每条约 40B 有效载荷 + 3 个 int）在 5 万命中时约 5–10 MB，单次可接受但不稳定（没有上限）。分页让调用方可设预算，且天然适配 LSP 增量返回。单文件工程 / 小查询仍可在第一页拿完，成本只是多一次 `Next` 检查。
- **cursor 放 opaque struct 而非 string token**：单进程嵌入式场景，无需跨进程序列化；struct 避免 base64 编解码开销。若未来需要 wire 传输再包一层。
- **排序键选 `(file_id, file_order)`**：与 `occurrences_by_file` 索引方向一致，游标续扫为纯 index range scan；且 references 结果最终要按文件分组/排序展示。

## 2. SQLite 实现方案

### 2.1 schema 变更：names intern + name_id 列

现状：`names` intern 表已存在（`id, text, fold`，UNIQUE(text)），`symbols` 已用 `name_id`。`occurrences` 表却存 `name TEXT` 原文（D28 时代的决策，见 store.go:217 附近注释——当时 occurrences 只服务 per-file 正查）。

方案（采纳 D1 笔记 §7 的 si-lite 形状）：occurrences 加 `name_id` 列，去掉逐行重复的 `name TEXT`。

```sql
-- schema v3（重建式升级，与 v1→v2 一致，见 inspectMeta 的 rebuild 语义）
CREATE TABLE occurrences (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  file_order INTEGER NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL,
  name_id INTEGER NOT NULL REFERENCES names(id),
  kind INTEGER NOT NULL,
  ns INTEGER NOT NULL,
  args INTEGER NOT NULL,
  write INTEGER NOT NULL,
  guard INTEGER NOT NULL
);
CREATE INDEX occurrences_by_file ON occurrences(file_id, file_order);
CREATE INDEX occurrences_by_name ON occurrences(ns, name_id, file_id, file_order);
```

`ReplaceFile` 的写入路径：intern 每个 occurrence name 到 `names`（复用 symbols 的 intern 逻辑/语句，`store.go` 的 `intern symbol name` 处）；GC 清理（`DELETE FROM names WHERE id NOT IN (SELECT name_id FROM symbols)`）需改为同时排除 occurrences 引用：

```sql
DELETE FROM names WHERE id NOT IN
  (SELECT name_id FROM symbols
   UNION SELECT name_id FROM occurrences)
```

### 2.2 向前兼容 / 迁移策略

- 现成机制可用：`SchemaVersion`（当前 2）提升为 3 后，`inspectMeta` 的 `schemaVer != SchemaVersion` 分支自动触发 `rebuildSchema`——**重建式升级**，不做原地 ALTER。理由：已有 `schema_version` bump→rebuild 的测试与实现路径（sqlite_test.go 显式验证 rebuild-on-mismatch），且 occurrences 可从 `extract_version` 升版触发重索引重新提取。
- 同步 bump `extract.ExtractVersion`（`lwclangd-extract-v2` → `v3`）：虽然提取器逻辑不变，但 bump 保证旧 DB（v2 schema）与新版工具 version 组合必然 rebuild，避免"schema v3 代码 + 意外保留的 v2 meta"半态。这是防御性的，成本只是旧用户首次打开时全量重索引（一期既有行为）。
- `model.FileFacts.ExtractVersion` 字段已有；`FileFacts.Occurrences []SymbolOccurrence` 结构不变（`Name string` 保持，intern 发生在 Store 层写入时）。

### 2.3 查询 SQL 草案

```sql
-- name intern lookup（复用 queryNameID）
SELECT id FROM names WHERE text = ?1;

-- 第一页 / 续扫：游标即 last (file_id, file_order)
SELECT o.file_id, o.file_order, o.span_start, o.span_end,
       o.kind, o.ns, o.args, o.write, o.guard
FROM occurrences o
WHERE o.ns = ?1 AND o.name_id = ?2
  AND (o.file_id, o.file_order) > (?3, ?4)   -- after.Valid 时
ORDER BY o.file_id, o.file_order
LIMIT ?5;
```

命中路径：`(ns, name_id, file_id, file_order)` 索引精确前缀 → range scan，无需回 name 表做过滤。`SymbolOccurrence.Name` 由调用方已知（就是查询入参），或按需 JOIN `names` 回填（overlay 合并时无需）。

### 2.4 索引体积估算

每行 occurrences 新增：`name_id`（varint ~1–2B）替换 `name TEXT`（平均标识符 ~8B + 行内开销）。net 变化近似中性甚至略降。

`occurrences_by_name` 索引：每行约 (ns 1B + name_id ~2B + file_id ~2B + file_order varint ~2B + rowid ~4B) ≈ **11–15B/行**。10 万行工程 ~200 万 occurrences → 索引 **~25–30 MB**；SQLite 页开销后估 **~40 MB**。10 万行工程 DB 总体积预期从 ~150 MB 增至 ~190 MB，可接受。若实测偏大，二期后段可对 `ns` 做隐式编码（同一 name_id 几乎只属一个 ns）压到三列。

## 3. per-file identifier 过滤器（分阶段）

### 阶段 A（本次）：纯 SQLite 索引，无 per-file 过滤器

`(ns, name_id, file_id)` 索引本身就是最高选择性过滤器——按名反查直接命中候选行，**不存在"全文件扫描"问题**。cinsight 的 per-file hash 存在动机是它把引用文本存在文件外部/懒加载格式里，需要先收窄候选文件；我们的 occurrences 已逐行落库，per-file Bloom 只省"打开候选文件"的成本，而 SQLite 不需要打开文件。

**裁定：阶段 A 不做 Bloom。** `occurrences_by_name` 直接给出精确结果。

### 阶段 B（二期后段，可选优化）：per-file hash 列

仅当实测出现以下场景才做：非持久化的轻量引用查询（如 rename 预览、来自未索引 overlay 的名字、宏展开产生的伪引用扫源确认），需要对**源文本**做词边界扫描而索引只给候选。

设计（对应 cinsight SINM / D1 §1.3 裁定）：

- 存储：`files` 表加一列 `ident_hashes BLOB`（排序去重 u32 FNV-1a 哈希切片），由 extract 侧产出、`ReplaceFile` 一并写入。选 `files` 新列而非独立表：数据与文件同生命周期、单事务原子替换、无额外 JOIN；独立表只在切片超大（> 数 KB/文件）拆行时才有意义。**不用 occurrences 表聚合派生**（会产生"文件先于 facts 写入"的顺序耦合，且聚合查询热路径不可接受）。
- Bloom 变体：cinsight 用的是排序哈希集（精确到 32 位碰撞），不是真 Bloom filter。若真用 Bloom（m bit，k=3，n=不同标识符数/文件）：
  - 单文件 n≈500 → fpr 1% 需 m≈4.8kbit ≈ 600B；fpr 0.1% 需 ~720B。10 万行工程 3000 文件 × ~700B ≈ **2 MB**。
  - 与排序 u32 集合（500×4B=2KB/文件，6MB 总量）相比 Bloom 省 3 倍，但支持 "containsAny(批量)" 而不支持列举；引用场景只需 contains，Bloom 够用。
  - **建议用排序 u32 集合而非 Bloom**：体积差可忽略（MB 级 vs 数 MB），可二分、可增量 diff、无假阳性调参负担。Bloom 仅在切片 > 数千哈希的大文件上再考虑。
- 阶段 B 前置条件：先把阶段 A 跑出真实 benchmark（§5.4），确认瓶颈在"引用确认扫描"而非索引查询。

## 4. 查询管线（LSP references）

数据流（伪代码，标注复用点）：

```text
textDocument/references(file, offset, ctx)
│
├─ 1. 文件/offset → queryEnv
│    复用 analysis.Engine 现有入口路径（definitionQuery 同款 env 构建）：
│    env.closure = e.includeClosure(file)          # analysis/scope.go includeClosure（D33 可见性闭包）
│    env.closureQuery = env.closure
│
├─ 2. 光标符号识别
│    occ = occurrenceAt(sp, file, offset)          # analysis/query.go occurrenceAt
│    ├─ 命中 occurrence → (ns, name) 直接来自 occ.NS / occ.Name
│    └─ 落在定义 span 内 → targetAt(env, q)        # analysis/query.go targetAt
│         → 得 symbol；其 (symbol.NS, symbol.Name) 作为查询键
│    局部符号（FlagLocal / 局部作用域绑定）：localBindingAt/bindingForOccurrence
│    命中时只做文档内 highlight 语义（局部变量不出文件），直接短路返回。
│
├─ 3. (ns, name) → Store 反查
│    facts.OccurrencesByName(ctx, ns, name, pageSize, cursor)   # §1 新接口
│    循环分页直到 cursor 耗尽：
│      对每条 occurrence：
│        - 跳过 symbol 自身定义 span（SymbolOccurrence 不含定义，D66 保证，
│          但 defensive: span 与 DefinitionSpan 重叠时归并为 declaration hit）
│        - includeDeclaration 时另外收集 symbols_by_name 的定义/声明位置
│          （复用 Store.SymbolsByName —— 已存在）
│
├─ 4. 作用域过滤（D33/D34 复用）
│    对 static/FlagLocal 符号（linkage=internal）：
│      只保留 file ∈ includeClosure(symbol.File) 的命中   # D33："static 在定义文件
│      及包含它的传递 include 闭包内可见"
│    对宏引用（ns=Macro）：额外按 guard 语义过滤
│      guards 状态判定复用一期 guard 评估（occurrence.Guard → guards 表行）
│    排序键复用 D34 层级：同文件优先 → include 闭包距离（env.closure.dist）
│      → 路径接近度；定义/声明偏好沿用 D34。
│
├─ 5. overlay 合并
│    workspace.Snapshot.Occurrences(file)           # internal/workspace/syntax.go 已实现
│    对 overlay（打开未保存）文件：内存 occurrences 按 (ns,name) 内存过滤，
│    去重（同 file+span 已在 Store 结果中则跳过——文件保存后 Store 已含）。
│    注意 generation 一致性：分页循环期间 snapshot generation 变化 → 丢弃
│    本次结果，返回部分结果或按 LSP 语义重试（与 cinsight 结果缓存代际校验同思想）。
│
└─ 6. LSP 输出
    []Location{uri, range}，按 §4 排序；uri 由 FileID→path（Store.FileByPath 反查，
    分页内做 per-page 缓存）。
```

## 5. 测试计划

### 5.1 storetest 契约用例（加到 `internal/index/storetest`）

1. `OccurrencesByNameRoundTrip`：ReplaceFile 两种 name/三种 ns/kind → 按名反查逐条断言 Span/Kind/NS/Write/Guard/File。
2. `OccurrencesByNamePagination`：写入 > pageSize 条 → 分页迭代无遗漏、无重复，cursor 耗尽语义正确；pageSize=1 与超大 pageSize 结果等价。
3. `OccurrencesByNameCursorResume`：Reopen（CloseAndReopen 模式）后用旧 cursor 续扫仍正确（cursor 只含排序键，不依赖内存态）。
4. `OccurrencesByNameCaseSensitivityAndNS`：`Foo` vs `foo`、Ordinary vs Tag vs Macro 不互串（对齐 `CaseSensitivityAndNamespaces`）。
5. `OccurrencesDeleteCascade`：DeleteFile 后该文件 occurrences 不再出现于反查。
6. `NamesGC`：删光引用某 name 的文件后，names intern 行被 GC；随后 intern 同名重新分配（id 可复用或新增，均不影响查询）。
7. `RebuildMigration`：以 v2 schema 手工造库（沿用 sqlite_test.go 的 setMetaRaw 手法）→ 打开触发 rebuild → v3 查询可用。
8. `RandomSequenceModel` 扩展：随机 Replace/Delete 序列后，OccurrencesByName 全集与各 FileFacts.Occurrences 聚合一致。

### 5.2 端到端 golden 用例（analysis/LSP 层）

- 多文件同名：`a.c`/`b.c` 各有 `static int counter` + 交叉 include → b.c 的 references 不含 a.c 的 static counter（D33 闭包），反之亦然。
- extern 符号跨文件：全部命中且按闭包距离排序。
- 宏假引用：`#define FOO(x) ...` 展开（extract 的 syntactic occurrence）中展开体的名字命中与否按既有 extract 语义断言（occurrences 是词法层事实，宏展开伪引用由 guard/宏过滤步骤处理——golden 固化当前行为）。
- guard 内引用：`#ifdef FEATURE_X` 分支内的命中带正确 Guard ID；`FEATURE_X` 未定义时 references 仍返回但标注（golden 记录 flag 位置）。
- includeDeclaration=true/false 两种输出。

### 5.3 契约/单元细节

- cursor 的 opaque struct 加 `export_test.go` 暴露以便构造续扫起点。

### 5.4 性能基准

基准工程：10 万行合成 C 工程（约 800 文件 × 125 行），注入高频名 `init`（目标 ≥ 2 万命中）与低频名。

| 场景 | 目标 |
|---|---|
| 低频名（<100 命中）全量返回 | p99 < 5 ms |
| 高频名 `init`（2 万命中）全量分页拉完 | p99 < 150 ms（含 intern 回填与对象构造） |
| 单页（1000 条）延迟 | p99 < 8 ms（LSP 可增量返回） |
| 索引体积 | occurrences_by_name 索引 ≤ 45 MB |
| 索引阶段 | ReplaceFile 含 intern 的写入吞吐下降 ≤ 15% |

基准放在 `internal/index/sqlite` bench（`go test -bench`），先建阶段 A 基线，阶段 B（ident_hashes）以同一基准对比"引用确认扫描"耗时，达标即证明阶段 B 无必要。

## 6. 分阶段提交拆分

1. **C1：schema v3 + names intern 迁移**
   `occurrences.name_id` 列 + `occurrences_by_name` 索引 + `SchemaVersion=3` + `ExtractVersion` bump + names GC 修正 + storetest 用例 6/7。独立验证：现有 sqlite 测试 + 新契约用例全绿；旧库打开触发 rebuild。
2. **C2：Store 反查实现**
   `index.Store.OccurrencesByName`（sqlite 实现）+ `analysis.Facts`/workspace Snapshot 的接口接线（DB 侧）+ storetest 用例 1–5、8。依赖 C1。
3. **C3：references 查询管线**
   `analysis.Engine.References`（§4 步骤 2–4：符号识别复用、闭包过滤、D34 排序）+ e2e golden（§5.2）。依赖 C2。
4. **C4：LSP 接入 + overlay 合并 + 分页代际校验**
   `textDocument/references` handler、overlay 内存合并、generation 校验、bench 基线记录。依赖 C3。（若要更细，C4 的 bench 可拆为独立 C5。）

阶段 B（`files.ident_hashes`）不在提交序列内，由 §5.4 benchmark 决定是否立项。
