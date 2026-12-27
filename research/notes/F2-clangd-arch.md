# F2：clangd 架构概念提取（commit `785696b`）

- 仓库：`/home/yang/lw_clangd/repos/reference/llvm-project-clangd`（sparse：`clang-tools-extra/clangd` + `clang-tools-extra/docs/clangd`）
- 定位：只提取架构/协议/数据流概念，不运行、不嵌入、不链接 Clang；Go 实现全部自写，不复制代码。
- 基线：`docs/IMPLEMENTATION_MAP.md`（D01–D46）、`research/PLAN.md`。
- 许可证：llvm-project 整体 **Apache-2.0 WITH LLVM-exception**（`LICENSE.TXT`，源文件头 SPDX 一致）。概念与接口形状不受版权保护；若未来要摘抄代码片段，必须保留原许可头并附 NOTICE。本报告不摘抄代码。
- 说明：本 sparse clone 里 `clang-tools-extra/docs/clangd/*.rst` 只有 3–4 行重定向占位（正文在 clangd-www 仓库），因此所有结论均来自 `clang-tools-extra/clangd/` 源码符号。

---

## 0. 结论速览

| 概念 | 结论 | 落到 lwclangd 的位置 | 说明 |
|---|---|---|---|
| Server / TUScheduler / LSP 三层职责拆分 | **Adopt（简化）** | `app` / `workspace` / `lsp` | 协议层不碰索引，调度层不碰 JSON-RPC，功能层纯查询 |
| 单线程调度契约 + 后台 worker 池 + 每文件串行队列 | **Adopt** | `lsp` / `workspace` / `indexer` | 每文件更新串行、查询并发受限；不照搬“每文件一个线程” |
| `Context` 取消 + `$/cancelRequest` + 请求隐式失效 | **Adopt**（Go `context.Context` 版） | `lsp` / `indexer` / `workspace` | 取消靠协作检查点，不靠强杀 |
| 去抖 `DebouncePolicy`（中位数自适应） | **Borrow（可简化）** | `workspace` | 只去抖“写/抽取”，不阻塞读；一期可先固定上限 |
| `WantDiagnostics` 三态 + 跳过死更新 | **Borrow** | `workspace` / `indexer` | 映射为“是否需要立即产出 overlay facts / 后台重算” |
| AST 空闲 LRU（默认 3 个） | **Borrow** | `workspace` / `parse` | 我们保留的是打开文件的语法树，不是 Clang AST；上限更小 |
| Preamble / PCH 前缀复用 | **Reject（机制）**，**Reference（边界）** | `extract` / `analysis` | 不预编译；只借“指令前缀 vs 主体”的失效边界思想 |
| `HeaderIncluderCache` 借用包含者编译命令 | **Borrow（改造）** | `workspace` / `analysis` | 我们借的是头文件语言与 include 上下文，不是编译命令 |
| Config：Fragment → CompiledFragment → Provider → Config | **Borrow（简化 2–3 层）** | `config` | 路径条件 + 后写覆盖 + 加载期校验；不要线程局部全局 `Config::current()` |
| `If.PathMatch / PathExclude`（相对 fragment 目录） | **Adopt** | `config` | 替代散落的 glob 特判，纯函数可测 |
| `FileCache`（mtime+size、FreshTime、解析失败保留旧值） | **Adopt** | `config` | 对 `compile_commands.json` 半写/截断尤其重要 |
| `compile_commands.json` 发现/目录缓存/重校验/Overlay | **Borrow** | `config` | 只导入 include/defines/std；不做逐文件命令行绑定 |
| `CommandMangler` / `ArgStripper` / `--query-driver` 探测 | **Reject** | `config` | 编译器专属且依赖 Clang OptTable / 执行外部驱动 |
| `SymbolIndex` 查询接口 + `MergedIndex` + `SwapIndex` | **Borrow** | `index` / `analysis` | 借快照切换与“新覆盖旧”合并语义；接口按我们需要收窄 |
| `FileSymbols` / `FileIndex` 每文件写时复制快照 | **Borrow** | `workspace` / `index` | 与 D37 一致：不可变快照 + 旧读者持有旧版本 |
| `IndexContents` 位图 + `indexedFiles()` | **Adopt** | `index` / `analysis` | 区分“没索引”与“没符号”；`headers_only`/失败/排除都靠它解释 |
| `BackgroundQueue`（优先级、去重、Tag boost、Stats） | **Adopt** | `indexer` | 打开文件 > 工作区 > 库头文件；进度直接喂 LSP |
| 每文件 shard（digest + HadErrors + 只写变化） | **Borrow** | `indexer` / `index` | SQLite 每文件行集就是 shard；借 digest/错误重试语义 |
| `BackgroundIndexRebuilder` 节流重建 | **Reference** | `indexer` | SQLite 事务即时可见，不需要整库重建 |
| RIFF 容器 + 字符串表 + zlib | **Reject（格式）**，**Borrow（版本策略）** | `index` | 用 SQLite `meta`/`user_version`；不匹配就重建 |
| Dex trigram 内存索引 | **Reject** | `index` | 违反 D37（不把全量符号表载入内存） |
| `refs` / `relations` / `containedRefs` | **Reference（二期）** | `index` | 对应二期全局 references / 调用层级 |
| `SymbolID` = 截断 SHA1(USR) | **Borrow** | `model` | 借“固定宽度稳定 ID + hex”形状；身份来源改成我们自己的键 |
| Remote index（gRPC/protobuf） | **Reject** | — | 需要网络服务与额外依赖；共享索引留待 SCIP/离线导出 |
| `DraftStore`（打开文档 + 版本） | **Adopt** | `workspace` | 与我们的 overlay 对应；版本用于丢弃过期结果 |
| `SymbolOrigin` 位图（Open/Background/Static/Preamble/Remote） | **Borrow** | `model` / `analysis` | 结果来源/证据标签，hover 可展示 |
| 可选精度后端（进程隔离、可降级） | **Borrow** | `app` / `analysis` | 不默认启用；复用 `config` 抽取的 flags 与 `model` 结果类型 |

---

## 1. ClangdServer / TUScheduler / ClangdLSPServer：职责、线程与取消

### 1.1 三层职责

| 层 | 关键符号（文件） | 负责 | 编译器专属部分 |
|---|---|---|---|
| `ClangdLSPServer` | `ClangdLSPServer.h/.cpp`：`MessageHandler`、`onInitialize`、`cancelableRequestContext`、`onCancel`、`onDocumentDidOpen/DidChange/DidClose/DidSave`、`onFileEvent`、`onChangeConfiguration`、`onBackgroundIndexProgress` | JSON-RPC 收发、方法绑定（`LSPBinder`）、capabilities、位置编码协商、增量 `didChange` 归一成全文、请求取消表、把 `ConfigProvider` 包成 `ContextProvider`、CDB 装配（`DirectoryBasedGlobalCompilationDatabase` + `OverlayCDB` + `CommandMangler`）、进度通知、诊断回推 | 仅装配：把编译命令/配置/诊断接到 `ClangdServer`；协议层本身与 Clang 无关 |
| `ClangdServer` | `ClangdServer.h/.cpp`：`addDocument`、`removeDocument`、`reparseOpenFilesIfNeeded`、`locateSymbolAt`、`findHover`、`documentSymbols`、`workspaceSymbols`、`Callbacks`、`Options`、`UpdateIndexCallbacks` | 持有 `DraftStore`（打开文档）、`TUScheduler`、索引栈（`StaticIndex` / `BackgroundIndex` / `DynamicIdx(FileIndex)` 用 `MergedIndex` 叠起来）、feature modules；对外是“单线程调用”的异步 API（注释明确 “should be used from a single thread”），所有慢操作走调度器并支持取消 | `ParseInputs` 含 `CompilerInvocation`、PCH preamble、`ParsedAST`；AST 派生索引/诊断/tweak 都依赖 Clang |
| `TUScheduler` | `TUScheduler.h/.cpp`：`ASTWorker`、`ASTCache`、`PreambleThread`、`HeaderIncluderCache`、`runWithAST`、`runWithPreamble`、`DebouncePolicy`、`WantDiagnostics`、`ASTActionInvalidation`、`PreambleThrottler` | 每打开文件一个串行请求队列（`ASTWorker`）；更新去抖与死更新跳过；AST 空闲 LRU；`run`/`runQuick` 共享并发信号量；读快照语义（`runWithAST` 绑定调用时的版本）；取消/隐式失效；`TUStatus` 与内存统计；头文件→包含者关联 | 队列里跑的“任务内容”是 preamble 构建、AST 解析、诊断；这些机制本身可抽象 |

**概念 vs 编译器专属**：

- 概念：三层职责边界；单线程调度器 + 后台池；每文件串行、跨文件并行；读快照 + 写替换；取消传播；去抖与合并；LRU 资源上限；并发信号量；进度/内存统计；配置与索引作为可替换依赖注入。
- 编译器专属：`CompilerInvocation`/PCH/AST/诊断；`GlobalCompilationDatabase` 的编译命令语义；`IncludeStructure` 由预处理器回调采集；索引由 AST 生成；`ArgStripper` 依赖 Clang OptTable；`tweak`/`refactor` 依赖完整 AST。

### 1.2 线程模型

- LSP 传输循环在单线程上按序处理通知与请求分发（`ClangdLSPServer::run` → `Transp.loop(*MsgHandler)`）；`ClangdServer` 的调用都从这条线程发起，符合“单线程使用”契约。
- 打开文件：`TUScheduler::update` 为每个文件创建 `ASTWorker`（一个独立处理线程 + 请求队列），并由 `PreambleThread` 异步建 preamble；`ASTWorker::startTask` 把任务入队，`run()` 循环按 `scheduleLocked()` 决定下一条；真正并发执行受共享 `Barrier` 信号量限制（`AsyncThreadsCount`，默认 `getDefaultAsyncThreadsCount()` = 硬件并发数）。
- 快速任务：`runQuick` 走独立的 `QuickRunBarrier`，不占普通并发额度，避免轻查询被重任务饿死。
- 后台索引：`BackgroundIndex` 有自己的 `BackgroundQueue`（优先级堆）+ 线程池（大小 = `max(AsyncThreadsCount,1)`），低线程优先级；与前台请求共享 CPU 但不同队列。
- 回调在 worker 线程执行，回复经 `ReplyOnce`（原子 `Replied` 保证只回一次）并用 `TranspWriter` 互斥锁串行写回传输层。

### 1.3 取消与失效

- 每次 LSP 请求在 `cancelableRequestContext(ID)` 里派生可取消上下文，并在 `RequestCancelers` 中以 JSON 序列化后的 ID + `Cookie` 登记 `Canceler`；`$/cancelRequest` 调用 `onCancel` 触发；请求结束时用 `scope_exit` 清理（cookie 防 ID 复用误删）。
- 取消是**协作式**：`isCancelled()` 在任务边界检查（`ASTWorker::scheduleLocked` 先处理已取消读请求；已取消更新降级为 `WantDiagnostics::Auto` 可被跳过）。`support/Cancellation.h` 明确说明外部库（Sema）不会检查，取消是“尽快失败”而非强停。
- 隐式失效：`ASTActionInvalidation::InvalidateOnUpdate` 让“瞬时请求”（如自动触发的 tweak 枚举）在后续 `update` 到达时自动取消；客户端声明 `cancelsStaleRequests` 时由 `ClangdServer` 关闭该行为。
- 更新合并：同一文件连续更新时，`shouldSkipHeadLocked` 跳过“后面还有更新且不需要诊断”的旧更新；去抖只作用于“可能没人读的写”，读请求（`runWithAST`）与 `WantDiagnostics::Yes` 立即执行。`DebouncePolicy::compute` 取最近 ≤15 次重建耗时的中位数 × `RebuildRatio`，夹在 `[Min, Max]`（`ClangdServer::Options` 默认 50ms/500ms/1）。

### 1.4 映射到 lwclangd

- **Adopt**：`lsp` 单线程读循环 + 有序处理通知；请求派发到有界 worker 池；`context.Context` 贯穿；`$/cancelRequest` 维护 `map[ID]cancelFunc`（带 cookie/版本，防 ID 复用）；每文件一个串行更新槽（同一 `FileID` 同时只跑一个 parse→extract→store），跨文件并行；重查询单独信号量（D37/D41 已定 4 in-flight + 15s 超时）。
- **Adopt**：读快照语义——请求开始时捕获 `generation + overlay version`，后续索引更新不影响该请求；结果若基于过期 overlay 版本，按版本号丢弃/重算，而不是返回错位位置。
- **Borrow**：`runQuick` 的双信号量思路（hover/documentSymbol 走快路径，跨文件 workspaceSymbol/重解析走慢路径）；`WantDiagnostics` 三态映射为 `FactsNeed{Now, Auto, None}`：打开文件立即解析，后台索引可延迟/合并，关闭文件不产出。
- **Borrow（可简化）**：去抖策略先固定 `Min`（如 30–50ms）+ 上限（如 200ms），仅当真实语料实测 `extract` 变慢再引入中位数自适应；去抖只针对 overlay 重算，查询用最近一次已提交 overlay，或按需同步重算（打开文件 parse 是毫秒级）。
- **Reject**：每文件独立线程（`ASTWorker` 的线程模型在 Go 里用 goroutine + 每文件串行槽替代即可）；`Context` 线程局部传播（Go 显式传 `ctx` 与 `Config` 值）；`PreambleThread`、`ParsedAST`、`DraftStoreFS`（用 overlay 内存内容解析头文件，不需要虚拟 FS）。

---

## 2. Config / CompileCommands / GlobalCompilationDatabase

### 2.1 配置分层（clangd）

1. **Fragment（语法层）**：`ConfigFragment.h` 的 `Fragment`，来自 YAML 文档（`Fragment::parseYAML`）；含 `If` 条件块与各功能块（`CompileFlagsBlock`、`IndexBlock`、`DiagnosticsBlock`…）。来源信息在 `Fragment::SourceInfo`（`Directory` 用于解析相对路径，`Trusted` 控制安全敏感项）。
2. **CompiledFragment（编译层）**：`Fragment::compile` 把语法块编译成 `std::function<bool(const Params&, Config&)>`（`ConfigProvider.h`）；`ConfigCompile.cpp` 里 `compile(Fragment::IfBlock)` 把 `PathMatch/PathExclude` 编成正则谓词，路径是**相对 fragment 目录**的（`configRelative`），不在 fragment 目录下的文件不匹配；`HasUnrecognizedCondition` 使条件恒 false（fail-closed）。编译一次、缓存复用、错误在加载期报告一次。
3. **Provider（来源与顺序）**：`Provider::combine` 顺序保留，**后列覆盖前列**；`createDefaultProviders` 先祖先 `.clangd`（`fromAncestorRelativeYAMLFiles`，由远到近），再用户全局 `clangd/config.yaml`（最后应用、优先级最高、`Trusted=true`）。`Provider::getConfig` 按顺序执行每个 `CompiledFragment` 修改同一个 `Config`。
4. **Config（解析后视图）**：`Config.h` 是“针对当前文件已解析”的值对象；通过 `Config::Key` 放进线程 `Context`，功能代码读 `Config::current()`。`ClangdServer::createConfiguredContextProvider` 为每个文件路径调用 `Provider->getConfig`，`Params.FreshTime = now - 5s` 允许 5 秒陈旧以省 I/O。
5. **缓存**：`FileConfigCache` 继承 `support/FileCache.h`：`FreshTime` 内不查盘；否则 `stat` 比较 mtime+size，相同则不读；变了才重读重编译；解析错误可保留旧值（用于半写文件）。

### 2.2 compile_commands 发现与 per-file flags

- `DirectoryBasedGlobalCompilationDatabase`：从文件父目录向上逐级找；每个目录的 `DirectoryCache` 依次看 `compile_commands.json`、`build/compile_commands.json`、`compile_flags.txt`（`DirectoryCache::load`）。`RevalidateAfter=5s`、`RevalidateMissingAfter=30s` 控制重校验频率；`CachedFile::load` 用 mtime+size 预判，再比对内容哈希（mtime 变但内容同则不重建），读取期间大小变化视为 `TransientError` 并保留旧缓存。
- 结果按目录缓存；`lookupCDB` 找到最近祖先的数据库并解析 `getCompileCommands(File)`；`BroadcastThread` 在 CDB 首次发现/变化时通过 `GlobalCompilationDatabase::watch` 广播受影响文件（`BackgroundIndex` 订阅它重新入队）。
- `OverlayCDB`：内存中按文件覆盖编译命令（LSP 扩展 `compilationDatabaseChanges` 写入，`ClangdLSPServer::applyConfiguration` 会 `reparseOpenFilesIfNeeded`），并持有 `FallbackFlags`（来自 LSP `initializationOptions.fallbackFlags`）追加到 fallback 命令；所有命令都过 `CommandMangler`。
- 每个文件的实际 flags 在 `ASTWorker::update` 任务里解析（不是 `addDocument` 时；`ClangdServer.h` 的注释仍写“每个新文件只取一次”，与当前实现不一致）：`CDB.getCompileCommand(File)` → 若为空或 `!isReliable(Cmd)`（即 `Cmd.Heuristic` 非空）且该文件是头文件，则用 `HeaderIncluderCache::get(File)` 找包含它的主文件，借其可靠命令并 `transferCompileCommand(ProxyCmd, FileName)`；仍无则 `getFallbackCommand(File)`。命令或内容变化会使空闲 AST 失效。
- `getFallbackCommand`：无 CDB 时的兜底就是 `clang` + 对 `.h`/无扩展名用 `-xobjective-c++-header`，并标记 `Heuristic="clangd fallback"`。
- `CompileCommands.h/.cpp` 的 `CommandMangler` 是 Clang 专属：解析 driver 真实路径（`detectClangPath`/`resolveDriver`）、resource dir、macOS sysroot（`xcrun`）、注入系统 include（`getSystemIncludeExtractor`，按 `--query-driver` 允许列表执行外部编译器）；`ArgStripper` 用 Clang 选项表语义化删除参数（注释称首次构建约 0.5MB 选项表）。
- 头文件上下文（clangd 版）：`TUScheduler::HeaderIncluderCache` 由每个 preamble 的 `Includes.allHeaders()` 更新，维护 header→mainfile 关联；`UseDirtyHeaders` 打开时用 `DraftStoreFS` 让 preamble 读取未保存的打开头文件。没有 clice 那种“为每个头文件构建独立编译上下文”的机制。

### 2.3 映射到 lwclangd 的 `.lwclangd.toml` + 可选导入

**建议的层与优先级（后写覆盖/追加，语义按字段定义）**：

1. 内置默认值；
2. 项目 `.lwclangd.toml`（D09；workspace/roots/include/defines/exclude/headers_only/priority/encoding）；
3. 可选 `compile_commands.json` 导入（D10）：只对**精确匹配的文件**抽取 `-I/-isystem/-D/-U/-std`（及 `-include` 是否要留待定），产出 `PerFileFlags{Source:"compile_commands", Includes, Defines, Std}`；不解析/不绑定完整命令行；
4. 显式 CLI 覆盖（`--config` 等，可选）。

- **Adopt**：路径条件（`If.PathMatch/PathExclude` 相对配置目录、AND/OR 语义、未识别条件 fail-closed）用于 `.lwclangd.toml` 里的按目录覆盖（如 `[root]`/`[exclude]` 规则）；加载期一次性校验并缓存，不在查询热路径解析 TOML。
- **Adopt**：`FileCache` 策略用于 `compile_commands.json`（mtime+size → 内容哈希；读到半写/截断保留旧值并记日志；变更时 bump `config generation`）。`DirectoryCache` 的“每目录缓存 + 祖先查找”可简化为“启动时找最近一个数据库 + watcher 触发重载”。
- **Borrow**：每文件 effective flags 缓存：键 = `(configGeneration, path_key, perFileFlagsHash)`，值 = `EffectiveFlags{Includes, Defines, Std, SourceBits}`；存内存有界 LRU，可选写 `file_flags` 表（schema 已有）。`HeaderIncluderCache` 思路用于头文件：若 `compile_commands.json` 有头文件条目则用之；否则继承包含它的工作区 TU 的 flags（由 include 图反向查），再否则用所属 root 的 includes/defines；**默认不执行任何编译器探测**（编译器 include 探测见 `IMPLEMENTATION_MAP` §12 第 7 项，尚未决定）。
- **Borrow**：`SymbolOrigin` 式来源标注——每个 flag 记录来源（toml root / compile_commands / default），hover/debug 可解释“这个 include 从哪来”。
- **Reject**：`CommandMangler`、`ArgStripper`、`--query-driver`/`getSystemIncludeExtractor`、`Compiler`/`BuiltinHeaders`/`CompilationDatabase` 逐文件配置项、`CompileFlags.Add/Remove` 任意参数改写、LSP `compilationDatabaseChanges`（一期的配置入口只有项目文件 + 可选导入；避免多入口叠加难排查）。
- **Reject**：线程局部 `Config::current()` 全局读取——我们的 `config` 是纯函数包（D40），`EffectiveConfig` 作为值显式传给 `workspace`/`analysis`；不要隐式上下文。

**数据结构草案（纯、可测）**：

```go
// internal/config
type Fragment struct {
    Dir      string            // 配置所在目录（相对路径基准）
    Match    []string          // 相对 Dir 的 glob/regex
    Exclude  []string
    Roots    []RootSpec
    Include  []string
    Defines  []string
    ExcludePaths []string
    // ...
}
type Effective struct {
    Roots    []Root
    Flags    Flags              // includes/defines/std
    Source   FlagSources        // 每个值的来源位图
    ConfigGen uint64
}
func Resolve(frags []Fragment, cc *CompileDB, path string) (Effective, error) // 纯函数
```

---

## 3. 索引：Background / shards / SymbolIndex / 序列化 / 动态索引 / 远程

### 3.1 `SymbolIndex` 家族

- `index/Index.h`：`SymbolIndex` 纯查询接口——`fuzzyFind(FuzzyFindRequest)`、`lookup(LookupRequest)`、`refs(RefsRequest)`、`containedRefs`、`relations`/`reverseRelations`、`indexedFiles()`、`estimateMemoryUsage()`；结果经回调返回，带 `Limit` 与“可能还有更多”的 bool；注释要求回调外使用需深拷贝。
- `IndexContents` 位图（`Symbols | References | Relations`）描述索引覆盖了什么；`indexedFiles()` 返回“某文件被这个索引覆盖了哪些内容”，用于合并时判断“新索引没有某引用”是“确实没有”还是“这个索引根本不收引用”。
- `SwapIndex`：`shared_ptr<SymbolIndex>` + mutex，`reset` 换新索引，旧索引在正在进行的查询返回前保持存活——**原子快照切换**。
- `MergedIndex` + `mergeSymbol`：动态索引（新、覆盖打开文件）优先于静态/后台索引（旧、覆盖全项目）；同 ID 冲突时保留左侧数据；按 ID 去重。
- `FileIndex`/`FileSymbols`：`FileSymbols` 以文件路径为 key 持有 `SymbolSlab/RefSlab/RelationSlab`，`update(Key, ...)` 生成该 key 的新快照（`shared_ptr`），旧快照由最后一个持有者释放——**每文件写时复制**；`buildIndex(IndexType::Light|Heavy, DuplicateHandling::PickOne|Merge)` 生成服务索引（`MemIndex` 或 `Dex`）。
- `Dex`（`index/dex/Dex.h`）：内存 trigram 倒排 + 查询迭代器，为低延迟 fuzzy find 服务，构建慢、内存大。

### 3.2 `BackgroundIndex` / 队列 / shard 存储

- **任务队列**（`index/Background.h` 的 `BackgroundQueue`，实现在 `index/BackgroundQueue.cpp`）：
  - `Task{Run, ThreadPri, QueuePri, Tag, Key}`；`QueuePri` 越大越先跑，`BackgroundIndex::QueuePriority`：`IndexFile < IndexBoostedFile < LoadShards`；
  - `Key` 去重：`SeenKeys` 集合，同 key 只入队一次（注释明确：不支持良好的重索引，CDB 变化导致的 flags 变化也不重排；我们的场景应改为 key=`fileID+contentHash` 允许新版本再入队）；
  - `Tag` 提升优先级：`boost(Tag, NewPriority)` 同时提升队列中已有同 Tag 任务；`BackgroundIndex::boostRelated(Path)` 在打开头文件时按 `filenameWithoutExtension` boost 同名的 TU（`ClangdServer::addDocument` 新文件时调用）；
  - `Stats{Enqueued, Active, Completed, LastIdle}` 通过 `OnProgress` 回调 → `ClangdServer::Callbacks::onBackgroundIndexProgress` → LSP `window/workDoneProgress`（`ClangdLSPServer::onBackgroundIndexProgress`）。
- **存储**（`BackgroundIndexStorage` / `DiskBackedIndexStorage`）：shard 标识 = 源文件路径；文件名 = `<basename>.<hex(digest(路径))>.idx`；目录 = CDB 所在项目根的 `.cache/clangd/index/`（找不到项目时退回用户 cache 目录），自动写 `.gitignore`；`NullStorage` 在无项目时不落盘。
- **索引一个 TU 的更新流程**（`BackgroundIndex::index` → `update`）：
  - 索引动作产出 `IndexFileIn{Symbols, Refs, Relations, Sources(IncludeGraph), Cmd}`，其中 `Sources` 的每个节点带 `URI/Digest/DirectIncludes/Flags(HadErrors)`；
  - `FileShardedIndex` 把结果按源文件切分；只对 `ShardVersion`（`{Digest, HadErrors}`）不同、或上次有错这次无错的文件生成并写 shard；主文件的 shard 保留 `Cmd`，头文件 shard 不保留；
  - 同时更新内存中的 `FileSymbols`（`IndexedSymbols.update`），并在 `ShardVersions` 记录 digest/错误状态；只在主文件（`CountReferences`）统计引用数。
  - 同文件多线程并发写 shard 可能覆盖更新版本（源码注释承认 rare race）。
- **启动加载**（`loadProject` / `loadIndexShards`）：对 TU 及其依赖（头文件）加载已有 shard，恢复 digest 状态，再对比当前文件内容判断哪些 TU 需要重索引；`Index.Background=Skip` 的 TU 跳过。
- **服务索引重建**（`BackgroundIndexRebuilder`）：`SwapIndex` 背后是 `FileSymbols`；首次加载完 shard 后重建一次；索引了 `TUsBeforeFirstBuild`（=线程数）个 TU 后建一次；之后每 `TUsBeforeRebuild=100` 个 TU 重建；队列 idle 时若脏再重建；`startLoading/loadedShard/doneLoading` 批量合并。目的是“数据较新”与“别频繁重建大索引”之间折中。

### 3.3 序列化与 SymbolID

- `RIFF.h`：`FourCC + uint32 长度 + 数据 + 偶数对齐` 的 chunk 容器；文件是一个 `RIFF` chunk，带 4 字节类型。
- `index/Serialization.h/.cpp`：索引文件类型 `CdIx`，chunk：`meta`（版本号）、`srcs`（include 图节点）、`stri`（字符串表）、`symb`、`refs`、`rela`、`cmdl`（编译命令）。`Version = 21`，读入时**版本不等直接拒绝**（注释：破坏性变更就 bump，失效旧缓存）。字符串表去重排序后 zlib 压缩（未压缩时首 4 字节 0），字段用 varint 索引引用字符串；另支持 YAML 仅用于调试。
- `SymbolID`：`RawSize = 8` 字节，值 = `SHA1(USR)` 前 8 字节，`str()` 为 16 位 hex；用于索引 key/比较/序列化；USR 语义来自 Clang。
- `Symbol` 字段（`index/Symbol.h`）：`ID, SymInfo, Origin, Name, Scope, Definition, CanonicalDeclaration, References, Tags, Signature, Documentation, ReturnType, Type, IncludeHeaders…`；`SymbolOrigin` 位图标记来源（Open/Static/Background/Preamble/Remote/StdLib…）。

### 3.4 动态索引、远程索引

- 动态索引 = 打开文件的 AST 符号（`UpdateIndexCallbacks::onPreambleAST/onMainAST` 更新 `FileIndex`，preamble 符号与主体符号分开更新），与静态/后台索引用 `MergedIndex` 合并。
- 远程索引（`index/remote/README.md`、`Index.proto`、`Service.proto`）：gRPC + protobuf 的 `clangd-index-server`，索引文件由 `clangd-indexer` 离线产出；配置 `Config::ExternalIndexSpec{Kind: File|Server, Location, MountPoint}`，且 Server 只允许 `Trusted` 配置（`ConfigCompile.cpp` 明确拒绝不可信配置指定远程索引）。

### 3.5 映射到 `index` / `indexer`

| clangd 机制 | lwclangd 对应 | 结论 |
|---|---|---|
| `SymbolIndex` 查询回调 + `Limit` | `index.Store` 已有 `SymbolsByName/FileFacts/Includes/Includers`；查询层可加 `limit` 与“更多”标志 | Borrow |
| `IndexContents` + `indexedFiles()` | `files` 表加 `indexed_bits`（symbols/macros/includes）与 `parse_ok`；`headers_only`/exclude/解析失败都可通过它解释“为什么没找到” | **Adopt** |
| `SwapIndex` 原子快照 | SQLite 读事务 + `workspace.Snapshot{generation, overlay, configGen}`；若未来做内存索引，用 `atomic.Pointer[immutableSnapshot]` | Adopt |
| `MergedIndex` / `mergeSymbol` | 查询时 overlay 优先于磁盘 facts（D37 已定）；合并规则只做“同 key 新覆盖旧”，不引入跨 root 合并（D34 明确不跨 root/guard 合并） | Borrow |
| `FileSymbols` 每文件 COW | 每文件 `FileFacts` 不可变；更新替换指针，旧快照由进行中查询持有（Go GC 自动保活） | Borrow |
| `BackgroundQueue` 优先级/去重/boost/Stats | `indexer` 任务队列：打开文件/查询按需 > 工作区源码 > 库头文件；key=`(FileID, contentHash)`；tag=basename 用于打开头文件时 boost 同名源文件；Stats → LSP 进度 | **Adopt** |
| shard 每文件 + digest/HadErrors | 每文件 `files` 行即 shard；记录 `content_hash`、`parse_errors`、`repair_state`；digest 不变跳过；上次有解析错误这次变干净则重写 | Borrow |
| shard 文件名含路径 digest | 不需要（SQLite 主键即 `path_key`） | Reject |
| `BackgroundIndexRebuilder` 节流 | SQLite 每文件事务提交即对读者可见；只需 generation 递增保证多表查询一致，无需整库重建 | Reference |
| RIFF 容器 / 字符串表 / zlib | SQLite 已有 schema；用 `meta` 表存 `schema_version`/`tool_version`，不匹配则重建；调试导出用 JSON（测试 golden） | Reject（格式）/ Borrow（版本策略） |
| `SymbolID = SHA1(USR)[:8]` | 自算稳定 ID：`SHA-256(path_key, kind, qualified_name, signature, guard/root)` 截 128 位（或 64 位 + 身份列唯一约束），hex 存储；跨 run 稳定，便于未来导出/共享 | Borrow |
| `SymbolOrigin` | 结果/事实带 origin（overlay / workspace index / library root / precision backend） | Borrow |
| Dex / `refs` / `relations` / `containedRefs` | 一期不做；`relations` 对应我们的 `relations(base_of/out_of_line_def)`，`refs` 留给二期 `occurrences` | Reference / Reject |
| Remote index | 不引入 gRPC/proto；共享索引留待离线 SCIP 导出（D45 已允许 SCIP schema） | Reject |

---

## 4. Preamble / header context / AST 保留 / debounce / 取消 → 我们的映射

| clangd 机制 | 实际做法（符号） | lwclangd 对应 | 结论 |
|---|---|---|---|
| Preamble（PCH） | `Preamble.h`：`PreambleData` 保存 `PrecompiledPreamble`、`IncludeStructure`、宏、`PragmaIncludes`、`MainIsIncludeGuarded`、`StatCache`；`computePreambleBounds` 截出文件开头指令区；`buildPreamble`/`isPreambleCompatible` 在编辑不触及 preamble 区、编译命令不变、头文件未变时复用；`PreamblePatch` 用合成 `__preamble_patch__.h` 注入新增指令；`StorePreamblesInMemory` 决定内存/临时文件；`PreambleThrottler` 限并发/排优先级；`PreambleConsistency::Stale/StaleOrAbsent` 允许读旧 preamble | 不预编译前缀。我们的 `FileFacts` 已把 `Includes/Macros/Guards` 与 `Symbols` 分开（D28）；查询时的 include 闭包按 `(file content hash, include-graph generation, config generation)` 缓存，主体编辑只要 includes 未变就复用闭包；头文件变化只更新自身 facts，不重解析 includer（D28/D37） | Reject（PCH/Patch）/ Reference（失效边界） |
| Header context | 没有独立 header 编译上下文；`HeaderIncluderCache`（由 preamble 的 `Includes.allHeaders()` 更新）为头文件借包含者命令（`transferCompileCommand`）；`UseDirtyHeaders` 让 preamble 读打开头文件草稿 | 头文件 facts 独立解析（D28）；语言跟随包含者（D36）；`compile_commands` 有头文件条目则用之，否则继承包含者 flags；查询排序靠 include 闭包距离 + root 优先级 + guard（D34/D35）。明确不做“头文件在 TU 上下文中重分析” | Borrow（语言/上下文继承），Reject（TU 级 header 重解析） |
| AST 保留 | `ASTRetentionPolicy{MaxRetainedASTs=3}`；`ASTCache` 是空闲 AST 的 LRU，有请求时从缓存取出、无请求放回；`IdleASTs.take/put`；`fileStats`/`profile` 报告每个打开文件的 AST/preamble 字节数 | 纯 Go 语法树内存约为 cgo 2 倍（`IMPLEMENTATION_MAP` 3.1 实测），因此只保留**打开文件**的树，关闭即释放；可设很小的 LRU（如 2–4）并采用“请求期间 pin、空闲可逐出、需要时重解析”的语义；增量重解析需要旧树时再保留 | Borrow（LRU + pin 语义），上限更小 |
| 去抖 | `DebouncePolicy{Min,Max,RebuildRatio}`；`DebouncePolicy::compute` 取最近 ≤15 次耗时中位数；`ASTWorker::scheduleLocked` 只延迟 `WantDiagnostics::Auto` 的更新；`shouldSkipHeadLocked` 跳过被后续更新覆盖的死更新 | 每文件 overlay 重算的去抖；查询不等待去抖；didChange 合并到最新版本；若解析+抽取耗时实测很低（毫秒级），固定小去抖即可 | Borrow（简化） |
| 取消 | `cancelableTask`/`isCancelled`/`Canceler`；LSP 请求取消表；`InvalidateOnUpdate` 隐式取消；`WantDiagnostics` 降级 | `context.Context` 贯穿 parse→extract→store 与查询；didChange 取消同文件旧版本的解析/抽取任务（或校验版本丢弃）；`$/cancelRequest` 取消对应 ctx；任务边界检查 `ctx.Err()` | Adopt |
| 打开文档 | `DraftStore`：`Draft{Contents shared_ptr, Version}`，`addDraft/removeDraft/getActiveFiles`；`DraftStoreFS` 让其他组件看到草稿 | `workspace` overlay map：`FileID → {Content, Version, Facts}`；查询优先 overlay；保存时写回索引 | Adopt |

---

## 5. 编译器级固有成本与可选精度后端边界

### 5.1 为什么不能默认采用 Clang 后端（架构理由）

1. **每 TU 编译参数**：正确解析需要 `-I/-isystem/-D/-U/-std/-include`、resource dir、sysroot、系统头文件；clangd 为此做 CDB 查找（`DirectoryBasedGlobalCompilationDatabase`）、驱动解析（`CommandMangler`）、执行外部编译器抽系统 include（`getSystemIncludeExtractor`）。没有这些，语义结果不可靠；有这些，配置/环境成本就是用户痛点（D01/D09/D10）。
2. **真实预处理**：宏展开、条件求值、`__has_include`、`#pragma once`、预编译头都依赖 Clang 预处理器与序列化（`PrecompiledPreamble`）。tree-sitter 只给语法事实，宏/guard 需我们自己的分类与 blank 修复（D29–D31）。
3. **完整 C++ 语义**：模板实例化、重载解析、ADL、隐式转换、虚函数分派、`constexpr` 求值需要 Clang Sema 与 AST；AST 内存大，才有 `ASTRetentionPolicy` 这种“只留 3 个空闲 AST”的妥协。我们明确放弃这些（D14）。
4. **后台索引**：clangd 要按 CDB 的每个 TU 完整解析并切 shard、维护内存服务索引（Dex/MemIndex）、refs/relations；共享索引还要 gRPC 远程服务。其成本与代码量远超导航需求。
5. **诊断/clang-tidy**：只有完整语义才能不误报；我们明确不做诊断（D06）。
6. **第三方参考数据**（未由我们独立复现，来自 `IMPLEMENTATION_MAP` 9.2 引用的 Norn 公开 benchmark）：clangd 无编译数据库约 2.4GB/15s，有数据库约 573MB/2.71s。方向性结论与用户痛点一致，但引用时需标注来源。

### 5.2 可选精度后端应复用的边界

- **位置**：`internal/app` 里作为 `analysis` 查询的装饰器/备选实现，或实现 `lsp.Service` 的代理层；**不得**进入默认构建路径，不引入 cgo，不默认启动子进程。
- **进程隔离**：子进程（clangd/clang/scip-clang 之一，用户显式配置命令与参数）；超时、取消、重启、stderr 日志、优雅退出由 `app` 管理；后端崩溃/超时自动降级到纯 Go 引擎。
- **复用边界**（这是重点）：
  1. `internal/config` 的 compile_commands 抽取结果（include dirs/defines/std）直接可生成后端需要的编译数据库/命令行；
  2. `internal/workspace` 快照提供文件路径 + overlay 内容 + 版本（保证后端看到的文本与编辑器一致）；
  3. `internal/model` 的 `Result/Location/Symbol/Type/UnknownWhy` 作为统一返回类型，附 `Origin=precision` 与证据级别；
  4. `internal/lsp.Service` 接口不变：装饰器决定何时问后端（例如仅当纯 Go 结果为 `TUnknown`/多候选/用户显式请求精确模式），以及结果缓存键 `(contentHash, flagsHash, backendVersion, position)`；
  5. 后端自己的符号 ID 不外泄，位置按路径+范围映射回我们的 `Location`。
- **不变量**：默认配置下零外部依赖；关闭后端后行为完全由纯 Go 引擎决定；后端不可用时返回明确 `unknown`/降级结果，不返回错误猜测；项目配置不能静默启用会执行任意编译器的功能（需用户显式 opt-in，参考 clangd 对 `ExternalIndexSpec.Server` 的 `Trusted` 检查思路）。
- **不重用**：clangd 的 CDB/`CommandMangler`、Preamble、RIFF、Dex、Remote index、`ArgStripper`。

---

## 6. 分模块落地清单

### `internal/config`
- `Effective` 值对象 + 纯函数 `Resolve(fragments, cc, path)`；路径条件相对配置目录；显式优先级：defaults < `.lwclangd.toml` < `compile_commands.json` 抽取 < CLI。
- `compile_commands` 解析器：支持 `arguments` 与 shell `command`，只取 `-I/-isystem/-D/-U/-std`；按 `directory` 解析相对路径；缓存 `(mtime, size, contentHash)`，截断/无效保留旧值。
- 每文件 flags 缓存键 `(configGen, pathKey, ccHash)`；头文件 flags 继承包含者/root；默认不探测编译器（可选二期 `query_driver`，缓存一次）。
- 配置错误在加载期返回（fail-closed），未知键警告不致命；`FlagSources` 记录来源。

### `internal/workspace`
- 单事件循环处理发现/监听/overlay（与 `ClangdServer` 单线程契约一致）；对外发布不可变 `Snapshot{generation, overlay, configGen}`。
- overlay：`DidOpen/DidChange/DidClose/DidSave` 版本化；去抖只延迟 overlay 重算，不阻塞查询；版本校验丢弃过期结果。
- include 闭包缓存按 `(contentHash, includeGen, configGen)`；头文件变化不触发 includer 重解析（D28）。
- 头文件语言：由包含者 TU 决定，独立打开走启发式（D36），缓存 `(hash, lang)`。
- watcher 溢出/丢失 → 重扫；每文件状态含 `parse_errors`、`repair_state`、`indexed_bits`。

### `internal/indexer`
- 任务队列：优先级（打开文件按需 > 工作区源码 > 库 root 头文件）、key=`(FileID, contentHash)` 允许新版本再入队（修正 clangd 的 seen-forever 去重）、tag=basename 支持“打开头文件时 boost 同名 TU”、Stats 回调 → LSP `workDoneProgress`。
- 每文件 `parse → extract → store` 一个 `BEGIN IMMEDIATE` 事务；同事务递增 generation；提交后发布快照。
- 写前比较 `content_hash`；上次 `parse_errors>0` 这次干净则重写；写 `indexed_bits`。
- 取消检查点：取任务后、解析后、抽取后、写库前；`ctx` 来自请求或 workspace 生命周期。
- 不做整库重建节流（SQLite 即时可见）；不做 shard 文件/RIFF。

### `internal/lsp`
- 单线程读循环 + 有序通知；请求投递到有界 worker 池；`$/cancelRequest` → `map[ID]cancelFunc`（cookie 防复用）；请求 ctx 贯穿到 indexer/analysis。
- 快路径（hover/documentSymbol/局部 highlight）与慢路径（workspaceSymbol/跨文件）分开信号量，避免慢查询阻塞快查询（对应 `runQuick` 的 `QuickRunBarrier`）。
- didChange：合并 + 去抖；didSave 可强制重索引该文件（对应 `onDocumentDidSave` 的按需重解析，但我们只针对该文件，不 `reparseOpenFilesIfNeeded` 全部）。
- 进度：`window/workDoneProgress/create` + `$/progress`（对应 `onBackgroundIndexProgress`）；stderr 日志；stdout 只出协议帧。
- 索引快照/版本不匹配时的错误码（如 `ContentModified`）与重试语义参考 `ErrorCode::ContentModified`/`RequestCancelled`。

---

## 7. 明确不借 / 拒绝

- `ASTWorker` 每文件专用线程 + `PreambleThread`（Go 用 goroutine + 每文件串行槽 + 共享信号量）。
- 线程局部 `Context`/`Config::current()`（改为显式值传递）。
- PCH preamble、`PreamblePatch`、`DraftStoreFS`、`CompilerInvocation`、`ParsedAST`、诊断与 tweak/refactor。
- `CommandMangler`、`ArgStripper`、`--query-driver` 默认探测、`Compiler/BuiltinHeaders` 配置。
- RIFF、zlib 字符串表、Dex trigram 索引、内存 `MemIndex`、远程 gRPC 索引、`IndexFileIn.Cmd`。
- 把全量符号表/全量 FileFacts 常驻内存（`FileIndex`/`FileSymbols` 的常驻方式不照搬，只借快照语义）。
- `BackgroundIndexRebuilder` 的整库重建节流（SQLite 不需要）。
- 全局符号 ID 采用 `SHA1(USR)[:8]`（我们没有 Clang USR；用自描述身份哈希，128 位降低碰撞）。

---

## 8. 关键参考索引（文件 / 符号）

- 服务与调度：`clang-tools-extra/clangd/ClangdServer.h`（`ClangdServer`、`Options`、`Callbacks`、`createConfiguredContextProvider`）；`ClangdServer.cpp`（`ClangdServer` 构造、`UpdateIndexCallbacks`、`addDocument`、`reparseOpenFilesIfNeeded`）；`TUScheduler.h`（`ASTRetentionPolicy`、`DebouncePolicy`、`PreambleThrottler`、`ASTActionInvalidation`、`PreambleConsistency`、`WantDiagnostics`、`HeaderIncluderCache`）；`TUScheduler.cpp`（`ASTWorker::scheduleLocked`、`shouldSkipHeadLocked`、`startTask`、`DebouncePolicy::compute`、`HeaderIncluderCache`、`ASTCache`）。
- LSP：`ClangdLSPServer.h/.cpp`（`MessageHandler`、`cancelableRequestContext`、`onCancel`、`onInitialize`、`onDocumentDidSave`、`onFileEvent`、`onChangeConfiguration`、`onBackgroundIndexProgress`）；`support/Cancellation.h`（`cancelableTask`、`isCancelled`、`Canceler`）；`support/Threading.h`（`Semaphore`、`AsyncTaskRunner`）。
- 配置：`Config.h`（`Config`、`CompileFlags`、`Index`）；`ConfigFragment.h`（`Fragment`、`IfBlock`、`CompileFlagsBlock`、`IndexBlock`）；`ConfigProvider.h/.cpp`（`CompiledFragment`、`Provider::combine`、`createDefaultProviders`、`getConfig`）；`ConfigCompile.cpp`（`Fragment::compile`、`IfBlock`、`CompileFlagsBlock`）；`support/FileCache.h`。
- 编译数据库：`GlobalCompilationDatabase.h/.cpp`（`GlobalCompilationDatabase::getFallbackCommand`、`DirectoryBasedGlobalCompilationDatabase`、`DirectoryCache::CachedFile::load`、`OverlayCDB`、`getSystemIncludeExtractor`）；`CompileCommands.h/.cpp`（`CommandMangler`、`ArgStripper`）。
- 索引：`index/Index.h`（`SymbolIndex`、`SwapIndex`、`IndexContents`、各 Request）；`index/FileIndex.h`（`FileSymbols`、`FileIndex`）；`index/Merge.h`（`MergedIndex`、`mergeSymbol`）；`index/Background.h`（`BackgroundQueue`、`BackgroundIndex`、`ShardVersion`）；`index/BackgroundQueue.cpp`；`index/BackgroundIndexStorage.cpp`；`index/BackgroundIndexLoader.h`；`index/BackgroundRebuild.h`；`index/Serialization.h/.cpp`；`index/SymbolID.h/.cpp`；`index/Symbol.h`；`index/SymbolOrigin.h`；`index/dex/Dex.h`；`RIFF.h`；`index/remote/README.md`。
- 其他：`Preamble.h/.cpp`（`PreambleData`、`PreamblePatch`、`computePreambleBounds`）；`Headers.h`（`IncludeStructure`、`IncludeGraphNode`、`IncludeGraph`）；`DraftStore.h`。
- 许可证：仓库根 `LICENSE.TXT`（Apache-2.0 WITH LLVM-exception）。
