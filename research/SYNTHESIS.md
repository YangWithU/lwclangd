# 上游调研汇总（2026-12-23）

输入：`research/notes/` 下的 8 份报告：

- `A-clangd-libclang.md`：clangd / libclangd / libclang 可行性
- `B1-norn.md`：Norn 设计提取
- `B2-cppls.md`：cpp_ls 设计提取
- `C1-go-lsp.md`：grepnavi / poly-lsp-mcp / clangd-mcp 的 Go LSP 工程
- `D1-index-typeinfer.md`：cinsight / si-lite 索引与类型推导
- `D2a-loom-techne-canopy.md`：Loom / techne / odvcencio-canopy
- `E-gotreesitter.md`：gotreesitter API / queries / 生命周期
- `F2-clangd-arch.md`：clangd 架构概念

未单独产出：C2（omni_lsp/ccq/techne/lspbridge）与 F1（clice/ccls）子代理多次失败；其关键内容已被 A、C1、D2a、F2 以及早期项目盘点覆盖。后续如需要可单独补读本地仓库。

## 1. 最高优先级结论

### 1.1 Clang 依赖：不做 libclangd/libclang，clangd 子进程暂不做

- **不存在官方/稳定/可安装的 `libclangd`**：没有共享库、C API、头文件安装规则；`clangDaemon`/`clangdSupport` 是 LLVM 构建树内部的 `STATIC` 库；`ClangdServer` 的“可嵌入”仅是 C++ 源码级，API 明确不稳定，依赖完整 LLVM+Clang，ABI/编译器/RTTI 绑定。
- **不通过 cgo 嵌入 ClangdServer**：构建/分发/ABI/Windows 不兼容，崩溃不可隔离。
- **不引入 libclang**：cgo 破坏 `CGO_ENABLED=0`；`pekim/clang` 纯 Go 但仅 Linux/macOS amd64，Windows 不支持；二者仍需要编译参数/头文件路径，且每 TU AST，无持久索引。
- **clangd 子进程精度后端：当前暂不做，未来再考虑**（项目决策，2026-12-23 更新）。以下仅保留设计记录，不进入当前实现计划：
  - 窄接口：`internal/precision.Resolver`：`Resolve(ctx, Request) (Answer, bool, error)`、`Available`、`Close`；`app.queryAdapter` 先尝试（带超时），失败回退 `analysis.Engine`。
  - 生命周期：惰性启动、epoch fencing、退避 100ms→10s、连续 5 次崩溃 quarantine、请求超时 1.5s/3s、`$/cancelRequest`、挂死 kill+重启、空闲 10min 回收。
  - 启动参数：`-j=1`、nice+10、默认 `--background-index=false`、`--pch-storage=disk`、`--enable-config=0`；不设 `--query-driver`。
  - 结果带证据 `clangd-resolved`，永不写入 `FileFacts`/SQLite；缓存按 `(epoch, contentHash, flagsHash, kind, pos)` 有界 LRU。
  - 可委托：精确 hover/类型（`auto`、宏展开、脱糖类型）、重载/模板、header context、虚函数 override/实现、typeDefinition、可选跨文件索引。诊断仅可选，不作为核心。
  - 绝不依赖：默认配置、启动/内存、`CGO_ENABLED=0` 双平台构建、GBK/GB18030、无 CDB 基线、厂商宏密集代码、函数指针 dispatch、索引/局部符号基线。
  - 实测（玩具工程）：clangd 23.1.7 `initialize` 后 RSS≈50MB，`didOpen`+background index≈93MB；真实工程更高。可喂 `initializationOptions.compilationDatabasePath` + `fallbackFlags`，不污染项目目录。

### 1.2 默认路线不变

Go + 纯 Go `gotreesitter` + `modernc.org/sqlite`，`CGO_ENABLED=0`；可选 cgo 回退；Windows/Linux；无 `compile_commands` 默认；LSP 导航基线。上游调研只改细节，不改方向。

### 1.3 纯 Go 性能口径（cgo 对比暂不做）

- 早期实测：纯 Go gotreesitter 解析比 cgo 绑定快 3.7–4.6x（`parser.c` 1.1M 节点 83.7ms vs 386.9ms）；`poly-lsp-mcp` 注释称 gotreesitter v0.57.0 比 smacker/go-tree-sitter 解析慢约 10x、索引慢约 6x。
- 两者版本、绑定（官方 binding vs smacker）、语料、统计口径不同。**2026-12-23 项目决定：暂不做纯 Go vs cgo 的性能/内存对比**（D60 调整）；纯 Go 作为默认路线，用自身 benchmark/MemoryReport 在合成语料上先测、真实语料后续校准；cgo 回退仅保留接口与正确性契约，不作为一期验收或性能对比项。

## 2. 按工作流的关键采纳项

### A. clangd/libclangd（`A-clangd-libclang.md`）

- 记录为未来设计（当前暂不做）：clangd 子进程精度后端；`internal/precision.Resolver` 接口；`app.queryAdapter` 先精度后回退；lazy/epoch/quarantine/timeout/cancel/idle 回收；结果证据标签、不落库；`-j=1`/nice/禁 background-index；`compilationDatabasePath`+`fallbackFlags`；配置草案在报告 §4.9。
- 拒绝：libclangd 共享库假设；cgo 嵌入 ClangdServer；libclang（cgo/goffi）；把 clangd 作为默认或要求 `compile_commands`。

### B1. Norn（`B1-norn.md`）

- 采纳：条件编译 Tri 三态 + 递归下降 `#if` 求值（深度 32、记忆化）；同长度 blank + 条件区间；`#define` 先记录再抹掉；`mask` 的 script/Skeleton/Lexer 条件栈；`Local` 顺序状态；`MemberHint`/typed 表；局部/声明/`auto` 根/返回类型；`stamp=(size,mtime)` 快路径 + 内容哈希裁决；每文件落盘 + FORMAT 版本；`update_listed` 判定链；`lex_key`。
- 借鉴：嵌入式构建系统探测（`.cproject`/Keil/IAR/vcxproj/`c_cpp_properties`/`compile_commands`/`compile_flags`/PlatformIO/CMake/Makefile，深度 3、最多 64 文件；编译宏表）、kconfig/autoconf 约定、`Source/Readings` 跨文件条件、CSR 调用图、函数指针模型（Bind/ParamCall/ArgPass/PCALL/ICALL）、`Last` 摘要重链接；二期。
- 拒绝：Norn 把全部 FileFacts + Graph 常驻内存（`session::Session`）；`unsafe` 全局驻留、写 `.norn/` 到仓库；链接期宏展开一期不做。

### B2. cpp_ls（`B2-cppls.md`）

- 采纳：`FactGuard::Region(u32)` 作为文件内 guard 表索引；`assign_guards` 单遍按偏移合并 fact/directive（`observed_by`=指令结束、畸形 `#endif` 用 rposition+truncate）；`conditions_of` 跳 `own_guard`；条件在**自身偏移**求值；`DeclFact.scope` 存 qualified scope（out-of-line 定义用完全限定类名）、`local`、`definition`、`clean`、`split_by_a_directive`；`MacroFact` 的 define/undef、body_range、单整数 value、单标识符 alias、`settles_the_name`；`IncludeFact` form/spelling/resolved/is_next/guard；`Lookup` 四态（Defined/DefinedWithoutAValue/Undefined/Unanswered）+ `is_complete`；`#ifdef/#ifndef` 才由环境决定，`#if` 不猜；`Unknown || 1 = true`、`Unknown && 0 = false`；include fuzzy（tail match、深度 8/20 万文件、跳过 build/out/.git、最浅优先、裸名拒绝、quoted 唯一裸名例外）；header context 顺序（override → `[header_context]` → sibling → includer BFS）；library 扫描上限（headers_only 深度 12/20k，扩展名 h/hpp/hxx/h++/inl/ipp/cppm）；`auto` 保留 `const auto&`、`auto*` 校验、`auto&&` unknown；`new T`→`T*`；overload 集所有可行候选返回类型一致才给类型；`make_shared/make_unique` 小表；smart pointer `element_type`/`operator->`；成员基类链查询时走；跨文件 definition 选择（去 Other 同义、唯一 definition、主模板）；`Known` 封闭 reason 枚举；`cpp_inspect` envelope `{schema,ok,command,answer|error}` + `caps` + `batch`（type/hover/define/members/macro/facts/summary/inactive/tree/grep/stats）；`MemoryReport` 分表估算 + overlap 减法 + 进程 RSS + 字节预算/LRU。
- 借鉴：`include_roots_above`（6 层，quoted only；我们应排在显式 `-I` 之后）；target `depends`/`[compile.include]`；编译器发现（`-E -v`/`-dM`/MSVC INCLUDE，缓存 key 含程序身份）；`decltype`/模板替换/lambda/结构化绑定/完整 overload ranking（二期）；smart pointer 高级路径。
- 拒绝：完整 cooked rendering、完整 C++ 前端、一期重载排名、照搬 64/256MB 预算、进程级静态缓存、inspect 的诊断/渲染类命令。

### C1. Go LSP 工程（`C1-go-lsp.md`）

- 采纳：grepnavi 的 LSP 生命周期（读循环拥有 initialize/shutdown；通知在读循环内同步应用；`$/cancelRequest` 的 cancel 必须在启动请求 goroutine **之前**注册；`maxInFlight=4` + 15s 超时；shutdown 另起 goroutine 等待 in-flight；错误码 -32800/-32802/-32603 区分）；“空结果只有索引权威（已应答+未过期+完整/直接）时才是 Known::No”；来源标注 `Engine/Healed`；content_hash 优先拒绝陈旧候选，`anchorheal` 仅兜底；Windows `CREATE_NO_WINDOW`、URI/UTF-16。
- 采纳：clangd-mcp 的 `compile_commands.json` 管理（arguments/command、directory 基准、byFile/byDir、mtime+size 重载 + didChangeWatchedFiles、`canonicalizeWorkspace` 大小写对齐、首 TU 触发后台索引）；打开文档 LRU（32）与版本化诊断思路；`ctx` 超时发 `$/cancelRequest`。
- 采纳：poly-lsp-mcp 的 build-tag 双运行时结构（纯 Go 默认 + cgo 可选）与 `RuntimeID`/`FastPathHint`；clangd→tree-sitter 降级纪律（只在 >1 候选时询问、只收窄不发明、每条边标 lexical/lsp/unsettled、预算 64+4×歧义名上限 1500、单次 2s、降级可见）。
- 借鉴：clangd-mcp 合成 `-include` preamble（clangd 专用，当前暂不做、未来再考虑）；include 链发现 + 头文件继承包含者 TU flags；虚函数 override/类层级/调用树（二期）；grepnavi 的 Windows 分发/编码处理。
- 拒绝：grepnavi 包级可变状态（违反 D42）；poly 的 Unix-only daemon；clangd-mcp 的 Unix socket/flock daemon 作一期；Full sync 不是目标，但需 Full→Incremental 降级路径。
- 重要：三家都没有可复用的增量 didChange 实现（grepnavi 用 Full sync:1，poly 不维护文档，clangd-mcp 作为 client 发全量）。lwclangd 需自研增量，或先 Full 并保持 `Service.DidChange(edits)` 接口（全量转单 Edit）。

### D1. cinsight + si-lite（`D1-index-typeinfer.md`）

- 采纳/修正：
  - `nameIndex` 用 `(NameSpace, name)` **精确匹配**；C/C++ 标识符在 Windows 也区分大小写；`name_fold` 只用于模糊搜索；Windows 折叠只用于 `path_key`。
  - include 边必须存 raw include（含 angled/line/guard）+ resolution 质量，不能只存 resolved 目标；新增头文件发现要按 `tail_key/raw_norm` 反查重解析；root 变化只重解析 include 边；facts 只在 defines/macros/lang/flags_hash 变化时重抽。
  - 一期不切自定义列式索引（cinsight 列式快照 Reference）；不引入 cinsight delta 第二套持久化；SQLite WAL + 单文件事务 + overlay + generation 已覆盖。overlay/closure/reachable cache 必须有界并 keyed generation。
  - 内容哈希/mtime+size 快路径；raw include + resolved 边；blast-radius 事件矩阵；include 目标消失/新增都要触发重扫（补 cinsight“新增目标不触发”缺口）。
  - Type 模型：`TNamed` 未解析 vs `TUnknown`；`TBuiltin` 保留 unsigned/signed；结构化 `TFunction.Ret`；匿名成员；单继承；不完整 record；函数指针/成员调用/arity；unknown 两态（unresolved vs unknown）。
  - SQLite 改进：names intern；`type_blob` 取代一期 `types` 表（或保留 types 但存 canonical blob）；`includes` 加 `raw_norm/tail_key/angled/resolution`；`scopes` 只持久化文件级；`files` 加 `content_hash/flags_hash/extract_version`；每文件事务；查询不让 SQL 固化排序。
  - 置信度：绑定置信度与类型置信度分轴；Exact/Strong/Weak/Heuristic/Unknown 具体触发条件。
- 借鉴：cinsight 列式布局/排序名表/偏移/per-file 切片/CSR include/内容哈希列（未来 `index.Store` 备选）；overlay/代际失效；每文件 identifier hash + 懒引用索引（二期 references，SQLite 按文件 BLOB/Bloom + 有界缓存，不整库常驻）；si-lite 类型来源优先级（局部/参数→全局→成员→调用返回→cast→`this`），depth-4 原则改 8 层 + step/visited + typedef/member 环检测；SQLite schema 结构；`externalPaths` 映射为 `[[root]]` + priority + headers_only。
- 拒绝：si-lite 以 base type 文本为核心类型；首匹配歧义；`this` 当对象而非 `Class*`；`externalPaths` 平铺合并；全量内存快照/全量引用索引；cinsight 全库常驻。

### D2a. Loom / techne / canopy（`D2a-loom-techne-canopy.md`）

- 采纳：tree-sitter 单一层为当前默认（clang AST/simplecpp/clangd 多层提取列为暂不做/未来，见 7.4）；`.h` 双 grammar 选择用损伤比较（未恢复 ERROR/MISSING + 缺失声明），主结果优先，平手用 hint；只在主结果 0 且 fallback 有符号或按 `(kind, qualifiedName, span)` 去重后合并，不无条件合并两份 AST；解析事实与 resolution 分离、未解析边保留并标注；每文件事务把 files 行/facts/hash/flags/generation 放同一事务；scope 算法按行收集可见绑定、最小 span 包含函数、未解析原因码 + 候选数、不合并同名函数；gotreesitter `ParsePolicy`/`Outliner` 限额与 receipt、`ParseStoppedEarly`/`ParseStopReason`、按 grammar 实例缓存 query；C 符号 query 模式（struct/union/enum、函数声明符嵌套、宏、参数、label、call）。
- 证据模型：techne 两轴 `Fidelity(None<Syntactic<Indexed<Resolved)` × `Completeness(ScopeUnknown/ScopePartial/ScopeTotal)`；`SupportsNegativeClaim = Resolved && ScopeTotal`；`Status OK/Degraded/Partial/Unsupported/Refused`；`Answered()` 区分“没跑”和“跑了但空”；Engine 只能降级、不能自报更强；`ErrDecline` 才换引擎，其它错误直接返回；fail-closed rename（二期写路径）。
- 借鉴：Loom 多层提取（clang `-ast-dump=json` 只补 defs/签名/类型，启动探测/显式开启/大小/超时限制；simplecpp 只合并 Calls/CallArgs；clangd 精确解析）；函数指针 construct（`fp_write`/`field_write`）；calls/refs 派生表；SQLite 查询/解析复用、query 编译缓存、大文件串行/跳过。
- 拒绝：Loom tree-sitter 层不处理 guard（递归所有分支）——我们坚持 D29 偏移 guard 栈；无条件每文件 spawn clang；全量内存 resolution/`All*` 查询；把跨文件 resolution 写进 facts；同名未解析函数合并成一个图节点；`runtime.GC()`；行号 span/path 主键/C++ 合为 `cpp`。

### E. gotreesitter（`E-gotreesitter.md`）

- 采纳：只 `internal/parse/gotree` import gotreesitter，`internal/parse` 定义自己的 `Tree/Node/Edit/QueryKind/Tag`；纯 Go 侧只有 `Tree.Release()`（handle 计数、幂等），无 Parser/Query/Cursor Close；Parser 非并发安全，用 per-language `sync.Pool` 或每 goroutine 一个；`ParserPool` **没有 byte 版 ParseIncremental**（只有 UTF-16）；byte 增量用自管 pool 或 `ParseWithStrict(src, WithOldTree(old))`；增量后立即 `old.Release()` 安全；无 edit 增量返回同一树并增 handle。
- 严格/限制：非 strict `Parse` 在 timeout/budget/work-limit 时 `err==nil` + 空 ERROR 根，必须查 `ParseStoppedEarly()/ParseStopReason()`；`ParseStrict` 返回 `ErrParseStoppedEarly`；UTF-16 路径无 strict 需手动检查；**显式 `SetParseWorkLimits` 会让增量 fallback fresh**（`ReuseUnsupported=true`）；增量只用 timeout + memory budget；`SetTimeoutMicros` 非硬实时；`SetCancellationFlag`/`SetProgressCallback` 每约 100 操作调用；syntax error 不是 Go error（`RootNode().HasError()/IsError()/IsMissing()`）。
- UTF-16：`UTF16RangeForNode` 只对 `ParseUTF16` 树有效；lwclangd 内部用 UTF-8 bytes + `internal/text` 做 LSP 坐标。
- Query/Tags：无 locals 引擎/上游 locals.scm；内置 tags.scm 稀疏且 `struct_specifier` 不要求 body（会误把 `struct T x;` 当定义）；需自定义 `structure.scm`/`relations.scm`/`scopes.scm`/`macros.scm`/curated tags（C 12 条、C++ +13 条）；`Exec+NextMatch` 流式，`NextCapture` 仅单 capture 扫描；`SetByteRange` end=0 无界哨兵；多 capture 同 pattern 会重复 match。
- 性能/内存：865KB 源树约 33–35MB（~40x），Release 后 Go heap 不降（arena 池化）；`Language.Size()` C 1.39MB、C++ 10.53MB，按语言懒加载、全程持同一 `*Language` 指针；285KB/14000 match 查询 `Exec+NextMatch` 1.19MB/130 allocs，`Exec+NextCapture` 674B/1；默认 `Exec+NextMatch`。`grammar_subset grammar_subset_c grammar_subset_cpp`；断言 grammar blob SHA（C=`c331c6dd...`，C++=`4144887f...`）；pin rc.4/final；Node 不可按值复制；避免 `TextOverride`。
- 适配器建议：`parse.Runtime`（Parse/Reparse/Query/Tags/ParseUTF16/ReparseUTF16/UTF16Range/ByteRange/Close）、`*parse.Tree` + 值类型 `parse.Node` + `TreeOps`；`internal/parse/gotree` 唯一 import；cgo 包 `//go:build treesitter_cgo && cgo`；`app` 用 `parse_pure.go`/`parse_cgo.go` 选择；Reparse 消耗旧树，增量失败/ERROR 时 fresh fallback；open-doc 树按字节限额 LRU；测试 golden tree digest（含 blob SHA、匿名节点/字段/flags）、增量/fresh 对比、UTF-16、limits、生命周期、race、fuzz、bench。

### F2. clangd 架构（`F2-clangd-arch.md`）

- 采纳（简化）：三层职责拆分（LSP 协议/调度/查询）；单线程 LSP 读循环 + 后台 worker 池 + 每文件串行更新槽；`context.Context` 取消、`$/cancelRequest`（带 cookie/版本防 ID 复用）；读快照（generation + overlay version）；`runQuick` 双信号量（快查询与重查询分开）；去抖只作用于 overlay 重算/写路径（一期固定 30–50ms + 上限 200ms）；`IndexContents` 位图 + `indexedFiles()` 区分“没索引”与“没符号”；BackgroundQueue 优先级（打开文件 > 工作区 > 库头文件）+ 去重 + Stats→LSP 进度；配置分层简化 2–3 层 + 路径条件相对 fragment 目录 + 后写覆盖 + 加载期校验；`FileCache`（mtime+size、FreshTime、解析失败保留旧值）；`compile_commands.json` 发现/目录缓存/重校验/Overlay（只导入 include/defines/std，不做逐文件命令行绑定）；header context 继承 language/上下文；DraftStore/overlay；SymbolID 固定宽度 + hex（身份用我们的键）；SymbolOrigin/来源标签；per-file shard digest + HadErrors 语义；MergedIndex“新覆盖旧”语义。
- 拒绝：每文件独立线程（Go 用 goroutine + 每文件串行槽）；线程局部 Context/Config；PCH/preamble；AST retention（我们只保留打开文件语法树，上限更小）；`ArgStripper`/`query-driver` 编译器探测；RIFF/Dex/字符串表/remote index；`SymbolIndex` 的 Dex 内存索引；每 TU 后台索引。
- 可选精度后端边界：进程隔离、opt-in、可降级；复用 config 的 flags 抽取、workspace 快照内容、model 结果类型、lsp.Service 接口；不重用 clangd CDB/Preamble/RIFF/Dex/remote。

## 3. 需要更新到 `docs/IMPLEMENTATION_MAP.md` 的条目

已在主文档新增 `2.5 上游调研新增决策` 与 `14. 上游调研落地摘要`，并同步：

- 第 3.1 节：纯 Go 性能以自身 benchmark 校准，**暂不做纯 Go vs cgo 性能对比**（D60 调整）；gotreesitter 生命周期/严格解析/WorkLimits/grammar 内存/SHA 断言。
- 第 4.3：LSP 请求取消注册顺序、并发/超时、Full→Incremental 降级；单线程读循环 + 每文件串行。
- 第 4.5/4.6：模块职责补充 parser/索引/配置细节；`MemoryReport`。
- 第 5.1：tags.scm 缺口、自定义 query 清单。
- 第 5.2：FactGuard Region/单遍 sweep/条件自身偏移/own_guard、Lookup 四态、Tri/Unknown 短路、宏 mask 细节。
- 第 5.3：类型规则补充（auto/new/临时对象/overload 一致/make_shared/smart pointer；TNamed unresolved vs TUnknown；TBuiltin 保留符号性）。
- 第 5.4：scope 算法（按行可见绑定、最小 span、未解析原因/候选数）。
- 第 5.5：证据两轴（Fidelity×Completeness、SupportsNegativeClaim）、绑定置信度 vs 类型置信度、空结果权威性。
- 第 5.6：include 解析顺序/`include_roots_above`/fuzzy 细节/裸名例外/header context 顺序/库扫描上限/raw include 边。
- 第 6.1/6.2：schema 修正（names intern、type_blob、includes raw_norm/tail_key/resolution、files flags_hash/extract_version、scopes 文件级、每文件事务含 files 行、无列式/delta）。
- 第 7.1/7.2：一期加入 Norn/cpp_ls 的 adopt 项；二期加入构建探测、合成 preamble、函数指针调用图、列式索引备选；clangd 精度后端与 clang AST/simplecpp 多层提取列为“暂不做、未来再考虑”（7.4）。
- 第 10：风险补充性能口径冲突、clangd 可选后端内存/配置、libclangd 不存在。
- 第 11：路线补充 Phase 1 的 guard/facts/include/type 细化；Phase 2 不再承诺 clangd 精度后端。
- 第 13：参考来源补充 `research/notes/*` 与本地仓库路径。

## 4. 未决/后续

1. 重新 benchmark 纯 Go gotreesitter vs cgo（官方 binding/smacker），固定版本、语料、统计口径（含 RSS/分配）。
2. clangd 子进程精度后端（D59）**当前暂不做、未来再考虑**；设计草案在 A 报告 §4.9，不进入当前实现计划。
3. C2/F1 未单独产出：omni_lsp/ccq/lspbridge 细节已被 A/C1/E 覆盖，clice/ccls 细节可后续补读本地仓库；不阻塞当前实现。
4. `gotreesitter` rc.4 → v1.0 final 的 API 变化；锁定精确版本，避免 `TextOverride` 等已移除 API。
5. 用户真实代码库规模/宏风格/内存上限/样本仍待提供，用于最终校准性能目标与扫描上限。
