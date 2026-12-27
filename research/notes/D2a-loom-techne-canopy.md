# D2a：Loom / techne / canopy 设计提取（`163d935` / `c1d734d` / `666be2a`）

> 修正（2026-12-23，T5 调研发现）：本文“`static` 只在定义文件可见”的表述过窄。C 的 `#include` 是文本包含，`static` 内部链接符号在定义文件及其传递 include 闭包内可见（尤其头文件 `static inline`）。正式规则以 `docs/IMPLEMENTATION_MAP.md` §5.4/§5.5 为准。

- 仓库：
  - Loom：`repos/reference/Loom`，commit `163d935`，Apache-2.0；Go 1.26，**cgo** `go-tree-sitter` + clang 子进程 + cgo simplecpp + clangd。
  - techne：`repos/reference/techne`，commit `c1d734d`，MIT；Go 1.27，**cgo** `go-tree-sitter`，C 的绑定/重命名依赖 clangd。
  - odvcencio-canopy：`repos/reference/odvcencio-canopy`，commit `666be2a`，MIT；**纯 Go** `gotreesitter`（RC 伪版本）。
- 基线（`docs/IMPLEMENTATION_MAP.md`）：Go、默认 `CGO_ENABLED=0`、Windows+Linux、低内存（磁盘索引 + 有界缓存）、默认不要求 `compile_commands.json`、一期不做全局引用/重命名。
- 方法：只提取设计与数据结构，不复制上游代码；引用用 `路径:符号`，不写行号（会漂移）。

---

## 0. 结论速览

| 领域 | 结论 | 取什么 |
|---|---|---|
| 多层提取 | **Borrow 一期仅 tree-sitter 层；Reject 其余为默认** | `.h` 双 grammar 选择、主层优先/回填合并、按逻辑键去重；clang AST/simplecpp/clangd 只作二期 opt-in |
| 证据模型 | **Adopt（一期）** | techne 的 `Fidelity × Completeness` 两轴、`SupportsNegativeClaim`、caveat 代码、引擎只能降级 |
| fail-closed rename | **Adopt 设计（二期写路径）** | 证据不足/覆盖不全/文件漂移就拒绝，绝不部分改写 |
| 作用域/调用图 | **Adopt 作用域算法（一期）；Borrow 调用图（二期）** | canopy 的“按行收集可见绑定”算法、最小 span 包含函数、未解析原因码 + 候选数；不合并同名函数 |
| 增量 | **Adopt 内容哈希权威 + 派生缓存按内容哈希校验** | 三家都只有文件级跳过，没有 include 图 blast radius；需我们自己补 |
| 索引 schema | **Reject 把跨文件结论写进文件 facts** | Loom 的 resolution 列/全量重算只作二期派生表参考；局部变量仍不进全局索引 |
| 性能 | **Reject Loom 的 SQLite 重配置；Adopt 查询/解析复用** | 每连接 pragma、批量插入、query 编译缓存、Outliner 工作预算、大文件串行/跳过 |
| gotreesitter | **Adopt** | `ParsePolicy` 语义、`Outliner` 限额/receipt、`ParseStoppedEarly/ParseStopReason`、按 grammar 实例缓存 query |
| C 符号提取 | **Adopt 模式** | techne `extends.scm` 的 struct/union/enum、函数声明符嵌套、宏、参数、label、调用捕获；自己维护 query |
| 许可证 | 全部宽松（Apache-2.0 / MIT / MIT） | 仍按 D45/PLAN 只借设计，不复制代码 |

---

## 1. Loom：多层提取、容错解析、SQLite schema

### 1.1 实际分层（与 README 的“Tier A/B”对应）

| 层 | 触发方式 | 关键实现 | 产出 | 一期判断 |
|---|---|---|---|---|
| tree-sitter（Tier A） | 总是 | `src/internal/extract/cfamily.go:Extract`、`cWalker.walk`；cgo `go-tree-sitter` | defs/refs/imports/calls/constructs/callargs | **Adopt 思想**，运行时换 gotreesitter |
| clang AST | 总是尝试；`clang` 不存在则失败回退 | `clangExtract`：`clang -Xclang -ast-dump=json -fsyntax-only -w -x c -`，源码走 stdin，90s 超时，非零退出仍尝试解析 stdout；带 `-I/-D` | 精确字段/签名/类型/定义边界、函数指针赋值 | **Reject 一期**；二期 opt-in |
| simplecpp | `CFamilyConfig.Preprocess` | `src/internal/preprocess/bridge.go:Preprocess`（cgo + vendored simplecpp，BSD-0）；展开源保留行号 | 只把展开源里的 `Calls/CallArgs` 合并回来 | **Reject 一期**（cgo、完整预处理超范围）；二期只借“只取调用边” |
| clangd（Tier B） | 可选 | `src/internal/resolve/cfamily.go:Resolve`，生成临时 `compile_commands.json`，`resolveWithLSP` spawn 最多 `min(NumCPU,4)` 个 clangd，逐文件 LSP definition | `calls.target/caller_id`、refs/defs 类型与签名 | **Reject 默认**；二期 opt-in 精确后端 |

注意点：

- Loom 的 tree-sitter 层**不处理 guard**：`cWalker.walk` 递归进入所有 `preproc_if*` 分支；refs 靠 `identifier/type_identifier/field_identifier` 遍历 + `isDeclName` 父节点过滤得到。我们的 D29 偏移 guard 栈更严格，不要退回这种“全分支”模型。
- clang 层是**每个文件都尝试 spawn**，不是探测一次；`clang` 缺失时每个文件都失败一次再回退。若做 opt-in 后端，应启动时 `exec.LookPath` 探测并缓存，避免 N 次无效进程。
- `clangExtract` 的 JSON AST 对超大文件内存不可控；必须配合文件大小上限、超时、仅启用时运行。

### 1.2 可借机制 A：`.h` 双 grammar + 主层优先回填

`NewCppWith` 同时保留 C++ 主 grammar 和 C 回退 grammar（`.h` 归 C++ 提取器）；`Extract` 对配置了 fallback 的文件**两个都解析**，再用 `mergeTreeFacts`/`mergeFacts` 合并：

- 主结果有 facts：主结果优先，fallback 只补主结果没有的逻辑键；
- 主结果为空：直接采用 fallback（例如 tree-sitter-cpp 把内核风格头文件解析成 0 个字段，C grammar 能恢复）。
- 合并键（Loom 原样）：defs `(kind, name)`、imports `path`、calls `(callee, line)`、refs `(name, line)`、constructs `(kind, enclosing, line)`、args `(callee, index, line)`。

映射到我们（D36）：

```go
// 只在 .h/.hpp 等语言不确定的头文件上做；缓存键 (contentHash, langHint)。
func extractHeader(src []byte, hint model.Lang) model.FileFacts {
    primary := extractWith(grammarFor(hint), src)      // hint=C++ 或 C
    other   := extractWith(grammarFor(flip(hint)), src)
    if damage(primary) > damage(other) {               // damage = 未恢复 ERROR/MISSING 数 + 缺失声明
        return other                                    // 取损伤更低者
    }
    return primary                                      // 平手用 hint
}

func damage(f FileFacts) int { return f.ParseHealth.Errors + f.ParseHealth.Missing }
```

- 不建议像 Loom 那样**无条件合并两份 AST**：同一实体可能出现两份不同 span，且 C/C++ 对同一宏展开的解析不同。只在“主结果 0 个符号且 fallback 有符号”时采用 fallback，或按 `(kind, qualifiedName, span)` 去重后再合并。
- Loom 的 defs 合并键只有 `(kind, name)`，同文件重载/同名 static 会误并；我们的键至少要 `(kind, qualifiedName, signature 或 span)`。
- 该方案纯 Go、成本是多一次头文件解析（毫秒级），一期可落地。

### 1.3 可借机制 B：容错 resolution 的数据形状

Loom 把“解析结果”和“resolution 结果”分开存：

- `fact.CallSite{CalleeName, Enclosing, Resolved, Target, Span}`；`fact.Ref{Name, Target, Enclosing, Span}`。
- `calls` 表列：`resolved, target, target_name, caller_id`；`refs.target`；`defs.type/target/params/returns`。
- `Index.ApplyResolutions` / `ResetResolutions`：全量 reset 后按 `(file,line,col)` 回写；`ApplyRefTargets` 等同理。
- 查询端容错：`GetXrefs` = 已解析 target 的 refs ∪ `target='' AND name=?` 的 refs，按 span 去重；`GetCallers` = `target_name` 命中 ∪ 原始 `callee` 命中。未解析边保留，不丢。
- 调用图遍历：`effKey = CASE WHEN resolved=1 THEN target ELSE callee END`；未解析时退化为裸名匹配。README 明确承认：同名函数会被合并成一个节点，**优先覆盖率而不是精度**。

我们的取舍：

- **Adopt 原则**：未解析/歧义结果必须保留并标注，不能静默丢弃。
- **Reject 合并方式**：不把同名未解析函数合并成一个图节点；按 canopy 的 `UnresolvedCall{Reason, CandidateCount}` 表示，或按我们的多候选 + confidence 返回。
- **Reject 一期写回索引**：D28 要求每文件只存 facts、跨文件结论查询时算。Loom 的 resolution 列只适合二期 `occurrences/calls` 派生表（按 generation 重建，不混入 facts）。
- `ResetResolutions` 是全局 UPDATE，随后全量重算；`Indexer.Resolve` 先把 `AllDefs/AllCalls/AllArgs/AllConstructs/AllRefs` 全载入内存，再按语言 `runtime.GC()`。这直接违反 D37，**Reject**。

### 1.4 SQLite schema、索引与局部变量

Loom 的 schema（`src/index/index.go:schema`）是扁平事实表：`defs/refs/imports/calls/constructs/callargs/files`，没有独立 id，行按 `(file, start_line, start_col)` 定位；span 只存 `start_line/start_col/end_line/end_col`（1-based line、0-based byte col），没有字节偏移、没有 scope 表、没有类型表。

可借/不可借：

| 项 | 结论 | 说明 |
|---|---|---|
| 每文件 `DELETE ... WHERE file=?` + 插入，单事务 | **Adopt** | 与我们的 `ReplaceFile` 一致；但 Loom 先 `AddFile` 再单独 `SetFileHash`，两个事务之间崩溃会留下不一致；我们应把 files 行、facts、hash、flags、generation 放同一事务 |
| 复合索引 `(name, lang, target)`、`target_name` 单独列 | **Borrow（二期）** | 二期 calls/refs 查询可参考；一期只保留 nameIndex/scopeDefs/memberIndex |
| 20+ 个索引（含 calls 的 `enclosing/caller_id/target/target_name`） | **Reference** | 写放大明显；我们按真实查询用 `EXPLAIN QUERY PLAN` 只建必要索引 |
| `files(path, hash, lang)`，path 为主键、无 path_key 大小写折叠、C/C++ 都归一成 `cpp` | **Reject** | Windows 路径键与 C/C++ 区分按 D27/D18 |
| 只有行/列，无字节偏移 | **Reject** | 我们需要 UTF-8 字节偏移做 GBK/UTF-16/编辑映射 |
| `GetFields` 用 `recv` 字符串匹配结构体名 | **Reject** | 跨文件同名结构体会混；用 record SymbolID |
| 局部变量 = `Construct{Kind:"local", Text:name, Enclosing}`，无 scope/类型/参数 | **Reject** | Loom 的 tree-sitter 层连函数参数都不发 local；我们的 Scope/Type 模型更完整 |
| `emitFields` 覆盖 `pointer_declarator/array_declarator/function_declarator` 字段形状、`isBuiltinType` 过滤泄漏的内建类型名 | **Adopt 作为 extract 测试用例** | 复杂声明符会把 `int/char/void` 当符号名；我们已有 declarator 叶子名算法，补这些用例 |
| `preprocScan` 按行扫 `#include/#define` | **Reference** | 与我们“不用 AST 祖先、按偏移扫”一致；但它不处理续行/注释，我们应做字节级扫描 |
| `fp_write`/`field_write` construct（结构体初始化器按字段序配对函数指针、`s->fp = f`） | **Borrow（二期）** | 二期函数指针调用/调用图的具体建模 |

### 1.5 一期怎么用 Loom

- **Phase 0/1**：只用 tree-sitter 层；落地 `.h` 双 grammar 选择、主层优先回填规则、declarator/字段形状测试；不做 clang AST/simplecpp/clangd。
- **Phase 2**：可选精度层（外部 `clang -ast-dump=json`，启动探测、显式配置开启、大小/超时限制、只补 defs/签名/类型）；宏展开只合并 Calls/CallArgs；calls/refs 派生表；函数指针 construct。
- **Reject**：全量内存 resolution、`All*` 查询、1 GiB mmap/64 MiB cache/NumCPU 连接、行号 span、path 主键、C/C++ 合并、拆事务、库内 `runtime.GC()`。

---

## 2. techne：两轴证据、覆盖范围、fail-closed

### 2.1 两轴证据模型（`techne-core/trust`）

- `Fidelity`：`None < Syntactic < Indexed < Resolved`。`Syntactic` = 解析器文本匹配；`Indexed` = 索引绑定但无类型检查；`Resolved` = 类型检查器绑定。
- `Completeness`：`ScopeUnknown / ScopePartial / ScopeTotal`，与 Fidelity 独立。
- `SupportsNegativeClaim(f, c) = f==Resolved && c==ScopeTotal`。空结果只有在“绑定够强 + 范围全覆盖”时才能证明“不存在”。
- 结构上防止夸大：
  - `engine.Result` 没有 Engine/Fidelity 字段，只有 `Lowered`（只能降级）；
  - `engine.Publish` 由 service 调用，Engine 名、声明 tier、语言来自 `Engine`，不来自 Result；
  - `Catalog.For` 按 Fidelity 降序、Cost 升序选引擎；`Ask` 遇到 `ErrDecline` 才换下一个，**其它错误直接返回**（避免弱引擎掩盖坏掉的强引擎）。
- `trust.Status`：`OK / Degraded / Partial / Unsupported / Refused`；`Answered()` 区分“没跑”和“跑了但空”。注意 `Publish` 只把 `ScopePartial` 映射为 `Partial`，`ScopeUnknown` 会落到 `OK`——我们应保守处理，`Unknown` 一律按 partial/unknown 处理。

### 2.2 coverage 怎么算（可直接照搬的规则）

- `techne-lang/treesitter/outline.go:result`：默认 `ScopeTotal`；有 `Unread`（超过 `lang.Largest` 或被 `.gitignore` 排除）→ `ScopePartial` + `CaveatUnread{Paths}`；有 `unparsed`（树含 parse error）→ `ScopePartial` + `CaveatUnread{Paths}`；scope 内没有该语言文件 → `Skipped=true`；每个答案都带 `CaveatDynamic`。
- `techne-lang/read.go:Largest = 4<<20`，理由有实测：每 MiB 约 6.5 万声明的 JS 文件，3 MiB 约 3.2s、4 MiB 约 4.7s，刚好卡 5s 读超时。**文件大小上限要按查询延迟预算定，不是拍脑袋。**
- `techne-lang/lsp/evidence.go`：
  - `settled(ready)`：服务器索引未就绪 → `ScopePartial` + `CaveatIndexWarming`；
  - `unread(paths)` → `CaveatUnread`；
  - `bound`：项目有编译错误且错误可能隐藏该名字的引用时，降级到 `Indexed` + `CaveatBuildBroken`（`techne-lang/lowered.go:Lowered` + `Hides` 规则：只对“错误行且包含该名字”的位置降级）；
  - 对写操作计划（`reached`）：服务器没有真正分析该文件（没诊断/没视图）时，空计划 → `ScopePartial` + `index-warming`，不当作“不存在”；
- `techne-lang/treesitter/relate.go:Relate`：Syntactic 引擎只回答 imports；calls/references/implementations 一律 `ErrDecline`（“needs name binding”）。**没有绑定能力就不回答**，由更强引擎接替。
- `techne-lang/treesitter/index.go:Granularity/Affected`：语法引擎声明 `InvalidateFile`，`Affected(changed) = {changed}`；端口还允许 `InvalidateUnit/Workspace`。这是“引擎自报失效粒度”的窄接口，值得我们给派生缓存用。

### 2.3 fail-closed rename 流程（`techne-core/edit` + `techne-service/change`）

1. `edit.Spec` 声明操作要求：`RenameSymbol` 的 `MinFidelity = Resolved`、`RewritesReferences = true`。
2. `edit.Policy.Admit(spec, plan)` 按固定顺序拒绝：
   - 操作不匹配 → `ErrWrongOperation`；
   - `plan.Provenance.Fidelity < spec.MinFidelity` → `ErrWeakEvidence`；
   - `RewritesReferences && !SupportsNegativeClaim()` → `ErrNoNegativeClaim`；
   - 变更不完整/编辑重叠/顺序错 → `ErrMalformed/ErrDisordered`；
   - 同一路径多次变更/移动冲突 → `ErrConflict`；
   - 读取路径没有 precondition → `ErrUnsealed`。
3. `Service.seal` 对 `plan.Reads()` 的每个文件读内容并存 `sha256` 作为 precondition；`Commit` 时 `unchanged` 重新读文件比对 digest，漂移就拒绝（“preview again”）。
4. `Service.run`：占用检查 → `Admit` → `project`（应用编辑到内存内容）→ `gate`（用验证器检查改写后是否更差）→ 写盘。任何一步拒绝都**不写**；gate 较弱（无检查器）时结果标 `Degraded` + caveat，而不是假装 OK。
5. 预览/提交同一套 `run`，避免“预览时通过、提交时条件已变”。

映射到我们：

- 一期没有写操作，但**“空结果不等于不存在”**的规则立刻适用：后台索引未完成、文件超限/排除、解析损坏、guard Unknown、库 root `headers_only` 时，`definition/implementation` 的空结果必须带 `Coverage=Partial` + caveat，不能显示成确定“没有定义”。
- 二期 rename/move：要求 `Confidence=Exact` + `Evidence=resolved` + `Coverage=Total`（所有可能引用该符号的 root，包括 `headers_only=false` 的库源码）；否则拒绝。不要做“能改多少改多少”。
- `precondition sha256` + 提交前 drift 检查可直接借用到二期写路径，也适用于“预览编辑计划”。

### 2.4 映射到我们的 `Result` / confidence / unknown

| techne | 我们的对应 | 说明 |
|---|---|---|
| `Fidelity.None` | 无结果 + `Coverage`/caveat | 没回答 ≠ 不存在 |
| `Fidelity.Syntactic` | `Binding=Syntactic`，`Weak` / `Heuristic`，`Evidence=text_matched` | 仅名字/优先级匹配 |
| `Fidelity.Indexed` | `Binding=Indexed`，`Exact`（词法作用域唯一绑定）/ `Strong`（类型推导后成员/返回类型） | **我们的 Exact 是 Indexed，不是编译器 Resolved**；hover 应标注“未经编译器验证” |
| `Fidelity.Resolved` | `Binding=Compiler`，二期可选 clang/clangd 后端结果 | 一期不宣称 |
| `Completeness` | 新增 `Result.Coverage`（Unknown/Partial/Total） | 一期加在 Result；FileFacts 只加 `ParseHealth` |
| `Caveat` | 新增 `model.Caveat{Code, Note, Paths}` | 调用方按 code 分支，不解析 note |
| `UnknownWhy` | `UnknownCode + note`（枚举/常量 + 文本） | 现有 `TUnknown.UnknownWhy string` 建议升级为 code+note |
| `SupportsNegativeClaim` | `Binding==Compiler && Confidence==Exact && Coverage==Total` | 一期 `Binding` 最多 `Indexed`，永不成立；对应 D04/D05 不做全局引用/重命名 |

建议的 `Result` 形状（`internal/model`，纯值）：

```go
type Confidence uint8 // None, Heuristic, Weak, Strong, Exact
type Coverage uint8   // Unknown, Partial, Total

// Binding 是绑定强度，对应 techne 的 Fidelity；与 D34 的 Evidence（词法/结构/文本来源）正交。
type Binding uint8 // BindingSyntactic, BindingIndexed, BindingCompiler

type CaveatCode string

const (
    CaveatIndexWarming  CaveatCode = "index-warming"
    CaveatUnread        CaveatCode = "unread"          // 超限/被排除/未索引
    CaveatParseDamaged  CaveatCode = "parse-damaged"   // 含 parse error 或提前停止
    CaveatInactiveGuard CaveatCode = "inactive-guard"  // guard Unknown/Inactive
    CaveatHeadersOnly   CaveatCode = "headers-only"    // 库 root 只索引头
    CaveatTruncated     CaveatCode = "truncated"
    CaveatDynamic       CaveatCode = "dynamic"         // 函数指针/宏/间接调用
    CaveatPartialCheck  CaveatCode = "partial-check"   // 只有语法检查
    CaveatStale         CaveatCode = "stale"           // 快照/overlay 落后
)

type Caveat struct {
    Code  CaveatCode
    Note  string
    Paths []FileID
}

type Result[T any] struct {
    Items        []T
    Confidence   Confidence // 顶层汇总，逐项置信度放 Item 或并行切片
    Evidence     Evidence   // resolved | inferred | text_matched（D34）
    Binding      Binding    // Syntactic | Indexed | Compiler；一期最多 Indexed
    Coverage     Coverage
    Caveats      []Caveat
    Generation   uint64
}

func (r Result[T]) SupportsNegativeClaim() bool {
    return r.Binding == BindingCompiler &&
        r.Confidence == ConfidenceExact &&
        r.Coverage == CoverageTotal
}
```

置信度只能由 `analysis` 依据“绑定方法 × 事实来源 × guard × 解析损伤”计算并**封顶**，`lsp` 层不得上调：

| 绑定方式 | 上限 | 备注 |
|---|---|---|
| 词法作用域链唯一命中（同文件局部/参数/文件作用域） | Exact | 来自 extract 的普通语法事实 |
| 声明类型唯一 + 成员/返回类型推导唯一 | Strong | 推导失败 → unknown |
| include 闭包内按名字 + arity/签名唯一 | Weak | 无 include 关系的工作区匹配再降 |
| 仅 root 优先级/路径接近度/模糊排序 | Heuristic | 多候选并列返回 |
| guard `Unknown` | 再降一级（最低 Weak） | 保留分支，不丢 |
| guard `Inactive` | Heuristic | 仍返回，排最后 |
| 来自宏 blank 修复的 reparse | 类型/签名最多 Strong，span 仍可用 | 记录 repaired 标志 |
| 解析 gap 与该名字所在行相交 | 再降一级 + `CaveatParseDamaged` | 借 techne `Hides` 的“只降可能被错误隐藏的名字” |
| 二期可选 clang/clangd 绑定 | `Binding=Compiler`，可到 Exact | 失败/超时不能静默降级为普通 Exact |

coverage 组合规则（`analysis` 纯函数，输入快照元数据 + 查询目标）：

```go
func coverage(snap Snapshot, root Root, q Query, file FileFacts) (Coverage, []Caveat) {
    if !snap.IndexingDone() {
        return Partial, []Caveat{{Code: CaveatIndexWarming, Note: snap.ProgressText()}}
    }
    cov, cs := Total, []Caveat{{Code: CaveatDynamic, Note: "宏/函数指针/间接调用可能不可见"}}
    if paths := snap.Unread(root); len(paths) > 0 {
        cov = Partial
        cs = append(cs, Caveat{Code: CaveatUnread, Paths: paths})
    }
    if root.HeadersOnly && q.WantsBody() {
        cov = Partial
        cs = append(cs, Caveat{Code: CaveatHeadersOnly, Note: root.Name})
    }
    if file.HasUnknownGuard() {
        cov = Partial
        cs = append(cs, Caveat{Code: CaveatInactiveGuard, Paths: []FileID{file.ID}})
    }
    if file.ParseHealth.Damaged() {
        cov = Partial
        cs = append(cs, Caveat{Code: CaveatParseDamaged, Paths: []FileID{file.ID}})
    }
    return cov, cs
}
```

### 2.5 可借的 C tags query 模式（`techne-lang-c/queries/extends.scm`）

上游 `tags.scm` 的缺口（techne 注释）：只有 function/type/class，没有 struct/union/enum/enumerator/field/variable/parameter/macro。它的扩展 query 可直接作为我们自定义 query 的测试清单：

- 结构体/联合/枚举**必须带 body** 才算声明：`(struct_specifier name: (type_identifier) @name body: (field_declaration_list)) @definition.struct`；否则 `struct Store *p` 这种类型引用会被误报成第二次声明。
- 函数定义要覆盖指针返回值：`function_definition` 的 declarator 每多一层 `pointer_declarator` 就多一条模式（它写到两层 `*`）；声明同理。**我们应改为 walker/递归处理任意层**，query 只负责粗筛。
- 区分 `function_definition` 与 `declaration`（原型）；`type_definition` → typedef；`declaration declarator: (identifier)` → 全局变量；`parameter_declaration` → 参数（含 pointer_declarator）；`preproc_def` → 常量宏；`preproc_function_def` → 函数宏；`preproc_include` → import；`labeled_statement` → label；调用捕获 `call_expression` 的 `identifier` 与 `field_expression.field_identifier`。
- techne 把 `.h` 归 C（“A header is C”），与我们的 D36 不同；我们保留“头文件跟随包含它的 TU 语言”，并用 1.2 的双 grammar 处理歧义。

其他可借：

- `techne-lang/treesitter/metadata.go:Parents`：用“包含它的最小 span”给符号建父子关系，O(n log n)，并防止同名同 kind 自包含；可用于 documentSymbol 嵌套与局部可见性，不必依赖 grammar 特定父节点。
- `techne-core/sema/id.go:NewID`：位置无关 ID `lang:unit#qualified:kind`；span 只在同 ID 多声明（重载/同名）时消歧。我们的 SymbolID 若做增量/引用，优先位置无关，避免编辑后 ID 漂移。
- `techne-lang/treesitter/outline.go:scans`：进程内按 `(size, mtime)` 复用扫描结果。只可作“会话内快速路径”；跨进程持久化不能只信 mtime（见 4.2）。

### 2.6 techne 结论表

| 项 | 证据 | 结论 | 阶段 |
|---|---|---|---|
| Fidelity × Completeness 两轴 | `trust/evidence.go`、`engine/result.go:Publish` | **Adopt** | 1 |
| SupportsNegativeClaim 门禁 | `trust/evidence.go`、`edit/policy.go:Admit`、`edit/spec.go` | **Adopt 设计** | 2（写路径） |
| 引擎只能降级、service 生成 provenance | `engine/result.go`、`engine/answer.go` | **Adopt** | 1 |
| `Ask` 的 decline/error 区分 | `engine/ask.go` | **Borrow**（二期可选后端） | 2 |
| caveat 代码 + paths | `trust/provenance.go`、`lsp/evidence.go` | **Adopt 子集** | 1 |
| 4 MiB 文件上限 + Unread → Partial | `lang/read.go:Largest`、`treesitter/outline.go:result` | **Adopt**（值按我们基准校准） | 1 |
| 编译错误只降可能隐藏名字的行 | `lang/lowered.go:Lowered`、`Hides` | **Borrow**（换成 parse gap） | 1 |
| 无绑定能力就 Decline | `treesitter/relate.go:Relate` | **Adopt 原则** | 1 |
| 失效粒度/Affected 端口 | `engine/port.go:Indexer`、`treesitter/index.go` | **Borrow**（给派生缓存） | 1 |
| seal/unchanged 的 sha256 漂移检查 | `service/change/service.go` | **Borrow** | 2 |
| C extends.scm 模式 | `techne-lang-c/queries/extends.scm` | **Adopt 模式** | 0/1 |
| 最小 span 建父子 | `treesitter/metadata.go:Parents` | **Adopt** | 1 |
| 位置无关 ID | `sema/id.go:NewID` | **Reference/Borrow** | 1 |
| cgo tree-sitter、clangd 必需、MCP 工具面 | `lang/treesitter`、`techne-lang-c/language.go:Server` | **Reject** | 不做 |

---

## 3. canopy：gotreesitter 上的作用域、调用图与纯 Go 索引

### 3.1 作用域（按行收集可见绑定）

`internal/scope/scope.go:Build`：读文件 → `grammars.DetectLanguage` → `grammars.ParseFile` → `findFocusSymbol`（包含该行的最小 span 符号）→ `addImportsFromIndex` + `addIndexedPackageSymbols`（从索引取包级符号）→ `addLocalScope`。

`addLocalScope` 的算法值得直接借（换成我们的字节偏移 + 类型模型）：

```go
func visibleBindingsAt(f *OpenFile, off uint32) []Binding {
    fn := smallestFunctionContaining(f, off) // 取最小 span 的 function_definition；canopy 用遍历覆盖，最内层最后命中
    if fn == nil { return fileScope(f, off) }

    out := paramsOf(fn) // 覆盖 parameter_declaration 的 identifier/pointer_declarator/array_declarator
    walkStatements(fn.Body, func(stmt *Node) bool {
        if stmt.StartByte > off { return false }     // 源码顺序：后面的声明不可见
        out = append(out, declsIn(stmt)...)          // 已完整位于光标前的语句，其声明可见
        if stmt.StartByte <= off && off <= stmt.EndByte {
            out = append(out, headerDecls(stmt)...)  // for/if/while 条件里的声明只在语句内可见
            return true                              // 下钻到包含光标的子块
        }
        return true
    })
    return dedupeByInnermostScope(out)
}
```

细节：

- `collectBlockScope` 先按语句顺序遍历，`start > line` 立即 break；`line > end` 只收声明继续；命中语句时收声明 + 收 `for/if/while` 头绑定 + 递归进入包含它的子块。
- `bindings.go:bindingNames` 递归收集 declarator 里的 `identifier/field_identifier`，跳过 `isTypeOnlyNode`（含 `type` 的节点），按名字去重；覆盖 `int a, *b;`、指针/数组/函数指针 declarator。
- `findFocusSymbol` 用“包含该行且 span 最小”的符号；`findEnclosingCallableIdx`（xref）同理。我们已有 Scope 树，直接取最内层 Scope，不必重扫。
- 局限：canopy 每次查询都 `os.ReadFile` + 重新 parse，且 `detail` 只是 `declaration.type` 的原文，没有类型模型；`model.Index` 把所有文件常驻内存。**只借算法，不借内存/重解析架构**。

### 3.2 引用与调用图（`pkg/xref`）

`xref.Build` 从索引里的 `Symbols` 生成 `Definition`（`ID = file\0kind\0name\0startLine`，**位置相关**），再遍历每个文件的 call reference：

- 找 `callerIdx`：包含该引用行的最小 callable span；找不到 → `unresolved{reason:"outside_callable"}`。
- 解析顺序（非限定调用）：**file → package → import → global**；限定调用（`pkg.Func`、`s.Method`、`this.helper`、`Foo::bar`）先按 receiver 类型/导入别名/文件 stem 收窄，再退回通用顺序。
- 候选集：1 个 → 精确边；多个且全是方法 → `poly_<tier>` 多目标边（多态分派）；多个但不是全方法 → `unresolved{reason:"ambiguous_<tier>", candidateCount:N}`；0 个 → `not_found`。
- 每条边合并同 `(caller, callee)` 并保留最多 3 个 sample；未解析调用单独列表，带原因与候选数。

对我们的意义：

- **Adopt 原因码 + 候选数**：`not_found / ambiguous_<tier> / outside_callable / dynamic` 比自由文本有用，能直接映射到我们的 `UnknownCode` 和 hover。
- **Adopt 多候选并列**：多态/重载返回多目标，不强行单选；但二期 C 调用图要加 `static`/linkage 过滤与 include 闭包排序。
- **Adopt 最小 span 包含**：调用者 = 包含调用位置的最小函数定义 span（用我们的 Function scope 字节范围）。
- **Reject 位置相关 ID**：`keyDefinition` 含 `startLine`，文件上方插一行就全变；我们优先 techne 的位置无关 ID + span 消歧。
- **Reject 把 package 当目录**：C 没有 package；我们的层级是 file → include 闭包 → workspace → root 优先级 → 系统，且 `static` 在定义文件及包含它的传递 include 闭包内可见。
- 一期不做全局调用图；但 `UnresolvedCall` 的字段设计可先放进二期 schema。

### 3.3 gotreesitter 用法（纯 Go 可复制的部分）

1. **query 编译缓存按 grammar 实例**：`pkg/scope/build.go:LoadRules` 用 `(langName, *gotreesitter.Language)` 作 key；`cachedFactProgram` 以 `*Language` 为 key（`FactProgram.Extract` 拒绝其他实例的树）。我们 `internal/parse/gotree` 也应缓存 `*Query` 于 grammar 实例上，query 只读、每次 `Exec` 新建 cursor；**不要按语言名缓存**（同名不同实例会错配）。
2. **自己拥有 tags query**：`pkg/lang/treesitter/tags.go:curatedTagsQueries` 明确因为 gotreesitter 推断的 query 会变窄/丢类型，核心语言用自维护 query。我们应把 C/C++ query 放在仓库里（版本化、golden 测试），不依赖上游推断。
3. **有界 outline**：`internal/outline/outline.go` 用 `gts.NewOutliner(lang, tagsQuery, WithOutlineMatchLimit(4096), WithOutlineMatchWorkBudget(2_000_000))`；文件上限 1 MiB、默认 40 / 最多 100 符号、输出上限 6 KiB、cursor 绑定 `sha256(path+lang+query+sourceHash)`；receipt 报 `TreeHasError/Truncated/DeclineReason/Omitted*`。适合我们的 `documentSymbol`（有界工作 + 截断/损坏可见），但它是 tags 级、不含作用域/类型，extract 仍需自己的 walker。
4. **parse 健康**：`pkg/lang/treesitter/coverage.go`：
   - 遍历 ERROR/MISSING 节点，最多 64 个 gap；`IsMissing` 在文件末尾的 EOF 终止符缺失可忽略；
   - `subtractRecoveredGaps`：若符号行 span 能连续覆盖 gap 的整段行，视为已恢复（只计 recovered 数，不算 actionable gap）；
   - 补 `source_prefix/source_tail` 未解析 gap；`applyTreeStopReceipt` 读 `tree.ParseStoppedEarly()/ParseStopReason()`，提前停止 → `stopped` 状态。
   - 映射到我们：`FileFacts.ParseHealth{Errors, Missing, Recovered, Stopped, StopReason}`；只有“未恢复 gap > 0 或 stopped”才让 coverage 变 Partial / 置信度降级。本仓库 gotreesitter 源码已确认存在 `ParseStoppedEarly/ParseStopReason`。
5. **`grammars.ParsePolicy` 的语义**（我们仓库的 gotreesitter 也有 `grammars/gateway.go:ParsePolicy/WalkAndParse`）：
   - `LargeFileThreshold`：超过阈值的文件独占所有 worker 槽位（串行），避免大文件树同时占内存；
   - `MaxConcurrent`、`ChannelBuffer`；
   - `SkipDirs/ShouldSkipDir/ShouldParse/SkipTreeParse`（跳过 parse 但仍读源，可做行级宏/include 扫描）；
   - `OnProgress` 阶段：`walking/parsing/large_file/walk_complete/done`，直接可用于 `Coverage` 的“索引中”进度；
   - `ParsedFile.Close()` 释放 arena，消费者必须显式关闭。
   - 架构上不要让 `workspace/indexer` 依赖 `grammars` 包；在 `internal/indexer` 定义同形策略，由 `parse/gotree` 适配。
6. **增量复用**：`pkg/index/builder.go`：
   - `canReuseSummary` 比较 `language + size + modTimeNano`；`previousFilesByPath` 要求 `schemaVersion` 相同且 root 相同；
   - `cloneReusedFileSummary` 深拷贝 Symbols/References，避免改写旧快照的底层数组（我们的 FileFacts 不可变，天然规避）；
   - `BuildStats{CandidateFiles, ParsedFiles, ReusedFiles}` 可借给 `lwclangd index` 输出；
   - `buildWalkPolicy` 把 `ShouldParse` 用作“未变文件跳过解析”，默认并发上限 8；`indexGCEvery` 环境变量驱动 `runtime.GC()`——**Reject**（库内强制 GC 不可取，靠限并发 + 立即释放树）。
7. **缓存刷新分级**（`pkg/index/cache_refresh.go:EnsureFreshCache` + `freshness.go:CheckFreshness`）：
   - `schemaVersion` 变 / `ConfigHashes` 变 / root 不匹配 → 全量重建；
   - 否则只做**元数据 freshness 检查**（walk + stat，不读不改文件）：`StaleFiles/MissingFiles/NewFiles` 全空 → `CacheUnchanged`；否则只重解析变化文件；
   - `indexedFileMetadataChanged` 对 `ModTimeUnixNano == 0` 的旧索引改用 `modTime.After(GeneratedAt)` 判断，规避粗粒度/缺失 mtime 的误判——比无条件信 mtime 稳。
8. **打开文件的 sub-file 增量**（`pkg/index/watch_incremental.go`）：
   - `WatchState` 是 `(Source, Tree, Language)` 的 LRU，默认上限 64 个文件；`Release()` 逐个 `Tree.Release()`；
   - `parseWatchFile` 在 `SubfileIncremental` 时调用 `ParseIncrementalWithTree(path, source, prevSource, prevTree)`；注意 `oldTree.Edit` 会原地改缓存树，所以失败/回退时必须先 `state.drop(path)` 再全量重解析，避免“新 source 配旧树”；
   - `ApplyWatchChanges` 只处理变化路径：删除/被 ignore 的移除，其余保留；空变化集走全量 incremental 扫描。
   - 这正是我们 D37“有界缓存 + 打开文件增量重解析”的现成形状；缓存上限按我们的内存预算定（64 棵树对 3.7MB 大文件仍可能 200MB+，必须再加单文件大小/总字节预算，不能只限条数）。
9. **lazy grammar 加载**：canopy 避免启动时解压 200+ grammar 造成 2–4 GB 峰值；我们用 `grammar_subset` build tags 已只带 C/C++，但仍应把 query/grammar 初始化推迟到首次使用。

### 3.4 canopy 结论表

| 项 | 证据 | 结论 | 阶段 |
|---|---|---|---|
| 按行可见绑定算法 | `internal/scope/scope.go:collectBlockScope/addLocalScope` | **Adopt**（换字节偏移 + 类型） | 1 |
| declarator 绑定名 | `internal/scope/bindings.go:bindingNames/addDeclaratorBindings` | **Adopt 测试用例** | 1 |
| 最小 span 包含函数/焦点符号 | `scope.go:findFocusSymbol`、`xref.go:findEnclosingCallableIdx` | **Adopt** | 1 |
| 调用解析顺序 + 原因码 + 候选数 + 多态多目标 | `pkg/xref/xref.go:resolveCalleeIdx/resolveCandidateSet/UnresolvedCall` | **Borrow** | 2 |
| 位置相关 ID | `xref.go:keyDefinition` | **Reject** | — |
| query 按 grammar 实例缓存 + 自维护 query | `pkg/scope/build.go:LoadRules`、`tags.go:curatedTagsQueries` | **Adopt** | 0/1 |
| Outliner 限额 + receipt + 输出上限 | `internal/outline/outline.go` | **Adopt** | 1 |
| parse gap/recovered/stop receipt | `pkg/lang/treesitter/coverage.go` | **Adopt（简化）** | 1 |
| ParsePolicy 语义 | `pkg/index/builder.go:buildWalkPolicy` + `grammars/gateway.go:ParsePolicy` | **Adopt 语义** | 1 |
| 增量 size+mtime 复用 + schema/root 校验 | `pkg/index/builder.go:collectReusableFiles/canReuseSummary`、`cache_refresh.go:EnsureFreshCache`、`freshness.go:CheckFreshness` | **Borrow**（加内容哈希权威） | 1 |
| 打开文件增量重解析 + LRU 树缓存 | `pkg/index/watch_incremental.go:WatchState/parseWatchFile` | **Adopt**（加字节预算） | 1 |
| 全量内存 Index、每次查询重解析、GC 步进 | `pkg/model`、`internal/scope.Build`、`indexGCEvery` | **Reject** | — |
| vector index / 语义搜索 / 策略门 | `pkg/vectorindex`、`pkg/policy` | **Reference** | 不做 |

---

## 4. 增量、内容哈希、blast radius 与索引性能

### 4.1 三家对比

| 维度 | Loom | techne | canopy |
|---|---|---|---|
| 跳过依据 | 全文件 `sha256` | 进程内 `(size, mtime)` scan cache | `(language, size, mtimeNano)`，可跨进程 |
| 持久化哈希 | `files(path, hash, lang)` | 无（内存） | 无（Index 里存 size/mtime） |
| 版本/配置失效 | 无 schema 版本；`CREATE IF NOT EXISTS` | 无 | `schemaVersion` + `ConfigHashes` + root 校验 → 全量重建；否则 metadata freshness 增量 |
| 失效粒度 | 文件 + **全量 resolution 重算** | `InvalidateFile/Unit/Workspace` + `Affected` 端口 | 文件；打开文件支持 sub-file 增量重解析（LRU 树缓存） |
| 依赖/blast radius | 无（resolution 全量） | 无（只定义端口） | 无 |
| 并发/大文件 | `NumCPU` 解析 worker，单写者；clang/clangd 也并发 | 信号量 `max(NumCPU,1)`；4 MiB 上限 | `WalkAndParse`：`MaxConcurrent≤8`、`LargeFileThreshold` 串行、`SkipTreeParse` |
| 崩溃一致性 | `AddFile` 与 `SetFileHash` 分开两个事务 | 无索引 | 无 |

结论：**三家都没有 include 图上的 blast radius**；Loom 的 roadmap 也承认 resolution 仍是全量重算。我们的 D28（每文件 facts、跨文件查询时算）方向正确，需要补的是**派生缓存的内容哈希校验**，而不是“头文件变了重解析所有 includer”。

### 4.2 文件更新流水线（建议）

```go
// 启动扫描：文件数可能很大，流式遍历 files 表，不把全部 hash 载入内存。
func (ix *Indexer) SyncStartup(ctx context.Context, path FileID, st Stat) error {
    row, ok := ix.store.FileMeta(path) // size, mtime_ns, content_hash, flags_hash, grammar_hash, query_hash
    if !ok || row.FlagsHash != ix.cfg.FlagsHash || row.GrammarHash != ix.grammarHash || row.QueryHash != ix.queryHash {
        return ix.reparse(path) // 配置/语法/query 变了：必须重抽取
    }
    // 启动时一律读文件算 sha256：不能只信 mtime（FAT/exFAT 2s 粒度；拷贝可保留 mtime）
    src, err := readFile(path)
    if err != nil { return err }
    h := sha256.Sum256(src)
    if h == row.ContentHash {
        return ix.store.TouchStat(path, st) // 仅更新 stat，不重抽取
    }
    return ix.replace(path, src, h, st) // 单事务：facts + files 行 + hash + flags + generation
}

// 运行期 watcher 事件：已经知道文件变了，直接读 + 哈希 + 重抽取；stat 只用于去抖/合并。
func (ix *Indexer) SyncEvent(ctx context.Context, path FileID) error {
    src, err := readFile(path)
    if err != nil { return err }
    h := sha256.Sum256(src)
    if row, ok := ix.store.FileMeta(path); ok && row.ContentHash == h {
        return nil // 仅 touch/保存事件，内容未变
    }
    return ix.replace(path, src, h, statOf(path))
}
```

要点：

- **哈希权威，stat 只是快速路径**。canopy 跨进程只信 mtime、techne 进程内只信 mtime，都有“同尺寸同 mtime 改动漏检”的风险；我们启动扫描直接哈希（1M 行约几十 MB，读+sha256 远快于解析）。
- `flags_hash/grammar_hash/query_hash/schema_version` 任一变化都要触发相应范围重抽取：配置 include/defines 变 → 受影响 root；语法/query 变 → 全部；schema 变 → 迁移/重建。Loom 没有版本化；canopy 有 `schemaVersion + ConfigHashes + root` 校验，但没有 grammar/query 版本；我们应显式建列。
- **单事务**写 `files` 行 + facts + hash + stat + generation；Loom 拆成 `AddFile` + `SetFileHash` 是反例。
- 删除/重命名：级联删 facts；从 `includes` 删除指向它的边；把曾以它为候选的 unresolved include 标回待解析（下次查询惰性重算即可）。
- 批量写：`ReplaceFile` 内按表 `tx.Prepare` 或 400 行一组 multi-row INSERT（Loom `ApplyResolutions` 的 batch 400 可参考）；不要像 Loom `AddFile` 那样每行 `tx.Exec` 重新 prepare。

### 4.3 派生缓存的 blast radius（内容寻址）

不要维护复杂的反向依赖图；让每个派生缓存项记录“计算时依赖的文件哈希”，读取时校验：

```go
type ClosureEntry struct {
    Deps    map[FileID][32]byte // root + BFS 经过的所有文件
    Closure map[FileID]uint16   // file → distance
    FirstHop map[FileID]FileID
}

func (c *ClosureCache) Get(root FileID, snap Snapshot) (*ClosureEntry, bool) {
    e, ok := c.m[root]
    if !ok || !snap.SameHashes(e.Deps) { // overlay 也算：用 overlay 内容的 hash
        return nil, false
    }
    return e, true
}
```

- 头文件 H 变化：`H` 的 facts 重抽取；`ClosureCache` 中依赖 H 的条目在下一次查询时自然失效并重算 BFS；**不重解析 includer**。
- `macroEnv(file)` 同理：依赖 include 闭包内所有头文件的哈希；宏 hover 时才计算。
- overlay：`didChange` 防抖后解析/抽取 overlay facts，用 overlay 内容哈希参与 `Deps`；`didSave` 写回 DB 并 bump generation。
- 快照级缓存（如整个 workspace 的统计）用 `Generation` + epoch；借 Loom `getCallGraphCached` 的“**先取 epoch 再计算**”模式，防止计算期间发生写入却把旧结果标成新 epoch：

```go
epoch := snap.Generation()
if e, ok := cache[key]; ok && e.epoch == epoch { return e.value }
v := compute()
cache[key] = entry{epoch: epoch, value: v} // 计算期间 generation 前进 → 下次必然失效
```

- 只有“头文件删除/改名”需要主动扫 `includes` 里 `resolved_file_id = H` 的行，把相关 edge 标 unresolved；其余都可惰性。

### 4.4 SQLite 与查询性能

Loom 的配置（`src/index/index.go:applyPersistentPragmas/applySessionPragmasToPool`）与我们的 D19 对比：

| pragma/设置 | Loom | 我们（D19） | 结论 |
|---|---|---|---|
| `page_size` | 32768（建表前） | 默认 4096 | **Reference**：大表可减少 B 树深度，但改变页缓存粒度；用基准决定，不先改 |
| `cache_size` | -65536（64 MiB） | -8192（8 MiB） | **Reject Loom**，保持 8 MiB |
| `mmap_size` | 1 GiB | 0 | **Reject Loom**；Windows RSS 不可控 |
| `temp_store` | MEMORY | FILE | **Reject Loom**；大排序/临时表会涨内存 |
| 连接数 | `max(NumCPU,4)` 读写同池 | 单写 + 1–2 只读（`query_only=ON`） | **Reject Loom**；保持 D19 |
| 每连接 pragma | 预热池：逐个 `Conn()` 应用后归还 | DSN/连接钩子 | **Borrow 预热思路**（modernc 的 pragma 是连接级，必须保证每个池连接都设到） |
| 只读库打开 | `isReadOnlyDBErr` 容忍只读 DSN | 可参考 | **Reference**（多会话共享只读索引时有用） |

其他性能结论：

- **不建 Loom 式 20+ 索引**：按查询建复合索引（如 `(ns, name_fold, kind, file_id)`、`(scope_id, name_fold)`、`(record_id, name_fold)`、`includes(resolved_file_id)`），用 `EXPLAIN QUERY PLAN` 验证；写放大对全量索引很敏感。
- **不把全量表载入内存**：Loom `Resolve` 的 `AllDefs/AllCalls/AllArgs/AllConstructs/AllRefs`、`loadCallGraph` 的整表内存图、`FileHashes` 的全 map 都是反例。`FileHashes` 在 10 万文件时约十几 MB，可接受但不必要；启动扫描用游标流式读。
- **查询复用**：`parse/gotree` 按 grammar 实例缓存编译后的 query（canopy `rulesCache`）；worker 各自持有 parser（gotreesitter Parser 不保证并发安全）；树 extract 完立即 `Release`；大文件按 `LargeFileThreshold` 串行。
- **结果有界**：`documentSymbol`/`workspaceSymbol` 设上限，超出记 `CaveatTruncated`；outline 用 `WithOutlineMatchLimit/WithOutlineMatchWorkBudget`（canopy 值 4096 / 2,000,000 可作起点，实测校准）；1 MiB 的“实时 outline”上限与 4 MiB 的“索引文件”上限分开配置。
- **进度可观测**：`BuildStats`（indexed/unchanged/skipped/removed/errors）用于 `lwclangd index` 与日志；`WalkAndParse` 的 `ProgressEvent` 阶段映射到 `window/workDoneProgress` 和 `Coverage` 的 `index-warming`。

### 4.5 明确拒绝

- Loom：1 GiB mmap、64 MiB page cache、`temp_store=MEMORY`、NumCPU 读写混合连接池；全量 resolution 内存重算；`runtime.GC()` 步进；`AddFile` 与 `SetFileHash` 拆事务；每行 `tx.Exec`。
- canopy：`model.Index` 全量常驻；每次 scope 查询重读重解析；`CANOPY_INDEX_GC_EVERY` 的库内强制 GC；跨进程复用只比 size/mtime（无内容哈希）。
- techne：cgo tree-sitter；C 的 resolve/rename 必须 clangd + 编译数据库；MCP 工具面（非 LSP）作为核心。

---

## 5. 映射到 lwclangd 模块

| 模块 | 采纳/借用 | 阶段 | 来源 |
|---|---|---|---|
| `internal/model` | 新增 `Confidence/Coverage/Caveat/CaveatCode`、`UnknownCode`、`Result.SupportsNegativeClaim`；`FileFacts` 增 `ParseHealth{Errors,Missing,Recovered,Stopped,StopReason}`（或复用 `ParseErrors` + 新字段）；fact `Origin`（syntactic/repaired） | 1 | techne `trust`、canopy `ParseCoverage` |
| `internal/parse` + `parse/gotree` | 暴露 `Tree.ParseStoppedEarly/StopReason`；query 按 grammar 实例缓存；Outliner 限额/receipt；`Node.Field(name)`；parser 池；树生命周期 | 0/1 | canopy `outline`、`scope/build.go`；gotreesitter `ParsePolicy` |
| `internal/extract` | 自维护 C/C++ query（techne `extends.scm` 模式）；任意层 pointer declarator；struct/union/enum body-only；宏/include/参数/label；`.h` 双 grammar 按损伤选择；declarator 泄漏过滤；解析健康/恢复区 | 0/1 | techne `extends.scm`；Loom `NewCppWith/mergeFacts`；canopy `coverage.go` |
| `internal/analysis` | 置信度封顶表；coverage 组合 + caveats；`UnknownCode`；最小 span 包含函数；按行可见绑定算法（用 facts/overlay，不重解析）；多候选并列 | 1 | techne `Publish/Lowered`；canopy `scope/xref` |
| `internal/index` | 接口保持窄；可加 `FileMeta`/`IndexStatus`（indexed/total）供 coverage；不把 resolution 写进 facts | 1 | techne `Granularity` 思想 |
| `internal/index/sqlite` | 单事务 ReplaceFile（facts+hash+stat+flags+generation）；复合索引按查询建；批量插入；每连接 pragma 预热；不建 Loom 式全索引 | 1 | Loom schema 反例/正例 |
| `internal/indexer` | 启动哈希、事件哈希；`MaxConcurrent/LargeFileThreshold/SkipTreeParse` 策略；进度事件；单写者；取消后不派发新任务 | 1 | canopy `buildWalkPolicy`；gotreesitter `ParsePolicy` |
| `internal/workspace` | 快照暴露 generation + indexed/total；overlay facts；派生缓存（include 闭包、macroEnv）内容哈希校验；删除/重命中级联与 unresolved 回退；打开文件 `(source, tree)` LRU + 字节预算，增量重解析失败先逐出再全量 | 1 | 自研 + canopy `WatchState`/`EnsureFreshCache` |
| `internal/lsp` | 只渲染 `Result` 的 confidence/coverage/caveats；不计算置信度；`documentSymbol` 截断提示 | 1 | techne “service 生成 provenance” |
| `internal/config` | 文件大小上限（索引/实时 outline 分开）、workers、`LargeFileThreshold`、roots 覆盖范围 | 1 | techne `Largest`、canopy 1 MiB |
| 二期调用图/引用 | `UnresolvedCall{Reason,CandidateCount}`；多态多目标；调用者最小 span；`fp_write`；派生 calls/refs 表按 generation 重建 | 2 | canopy `xref`、Loom `calls/refs`、Norn |
| 二期写路径 | `Admit` 顺序、`MinFidelity+RewritesReferences`、sha256 precondition、drift 检查、gate | 2 | techne `edit.Policy`、`service/change` |
| 二期可选精度后端 | 启动探测一次；显式 opt-in；超时/大小限制；失败 → unresolved + partial caveat，不静默降级 | 2 | Loom `clangExtract`/`resolveWithLSP`（改掉静默失败） |

---

## 6. 许可证与可移植性

| 项目 | 许可 | 依赖/平台 | 可移植性结论 |
|---|---|---|---|
| Loom | Apache-2.0；vendored simplecpp 为 BSD-0-Clause（`deps/simplecpp/LICENSE`） | cgo `go-tree-sitter`（C/C++ grammar）、`modernc.org/sqlite`、clang/clangd 子进程；README 面向 apt/Docker，未以 Windows 为主 | 许可证允许参考/复用，但 cgo + 外部 clang 不符合默认 `CGO_ENABLED=0`；只借设计 |
| techne | MIT | cgo `go-tree-sitter`；C 的 resolve/rename 依赖 clangd；有 Windows 发布（`techne-service/workspace/files/lock_windows.go`） | 许可证宽松；cgo 与 clangd 依赖不符合硬约束；只借证据模型/query |
| canopy | MIT | 纯 Go `gotreesitter`（伪版本 `v1.0.0-rc.2.0.20261216030010-688b8b00754d`） | 与我们的纯 Go 路线一致；无 Windows 专用文件，用 `filepath.ToSlash` 处理索引路径；可移植性最好 |

- 按 PLAN 第 3 节：不复制上游代码进生产代码；即使许可证允许，也只提取数据结构/算法/测试思路。
- 三家的 `go.mod` 版本为 Go 1.26（Loom）/ 1.27.3（techne）/ 1.26（canopy），与我们 Go 1.26 最低要求、1.27 CI 同代；引用 API 时以我们锁定的 `gotreesitter v1.0.0-rc.4`（或 final）为准。本仓库 gotreesitter `84b2699` 源码已确认 `Outliner/ParsePolicy/ParseStoppedEarly` 都存在；仍需用锁定版本跑契约测试确认签名/行为一致。

---

## 7. 对 `docs/IMPLEMENTATION_MAP.md` 的最小改动建议

1. **§4.2/§5.5**：给 `Result` 增加 `Binding + Coverage + Caveats`；`UnknownWhy` 升级为 `UnknownCode + note`；写明“空结果只有在 `Binding=Compiler + Exact + Total` 时才表示不存在；一期 `Binding` 最多 `Indexed`，没有任何结果满足 negative claim”。
2. **§5.5 置信度表**：补“guard Unknown/Inactive、宏修复 reparse、parse gap 命中名字行”的封顶/降级规则（借 techne `Hides`/canopy recovered gap）。
3. **§6.1/§6.2**：`files` 增 `size/mtime_ns/flags_hash/grammar_hash/query_hash`；`ReplaceFile` 单事务；启动哈希、事件哈希、stat 仅快速路径；派生缓存按依赖哈希校验（不重解析 includer）。
4. **§5.1/§5.2**：补 `.h` 双 grammar 按解析损伤选择；C/C++ 自维护 query 清单（techne `extends.scm` 模式 + 任意层 declarator）；`ParseHealth` 与 `ParseStoppedEarly`。
5. **§7.1 索引**：补 `LargeFileThreshold`（大文件串行）、并发上限、`SkipTreeParse`（生成/超大文件只做行级扫描）、实时 outline 1 MiB 与索引 4 MiB 两个上限（值待基准）。
6. **§7.2 二期**：写路径的 `Admit` 门禁（MinFidelity + RewritesReferences + sha256 precondition + gate）；可选精度后端的“探测一次/显式开启/失败标 partial，不静默降级”；调用图的 `UnresolvedCall{Reason,CandidateCount}` 与多态多目标。
7. **§8.4 可借鉴清单**：把 Loom 的“主层优先/回填合并、未解析保留”和 canopy 的“按行作用域、Outliner 限额、ParsePolicy、parse gap 恢复”补进去；把 Loom 的 mmap/cache/全量 resolution 标为反例。
