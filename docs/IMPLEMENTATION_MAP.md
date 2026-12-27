# lwclangd 项目实现地图

- 日期：2026-12-23
- 状态：调研与方向对齐完成，准备开始实现（实现交接基线）
- 目标平台：Windows、Linux
- 实现语言：Go
- 产品定位：面向嵌入式 C/C++ 的轻量代码导航服务器，通过标准 LSP 为编辑器提供定义、实现、声明、悬停、符号和局部变量类型信息

> 本文件保留为技术地图与第一/二期历史决策基线（D01～D76+）。2026-12-27 起，新的架构/范围/技术取舍统一记录在 `docs/adr/`，阶段范围与验收见 `docs/PHASE*_PLAN.md`；决策冲突时以最新已接受 ADR 为准。修改旧 D 决策时，新建 ADR 并在旧条目中标注替代关系。
>
> **实现交接入口（给实现子代理）**：先读 `2.5 上游调研新增决策`、`4 架构与模块边界`、`5 语义层设计`、`7.1 一期范围`、`11 实施路线与验收`。上游调研证据在 `research/notes/`，汇总结论在 `research/SYNTHESIS.md`，测试策略与具体测试内容见 `docs/TEST_STRATEGY.md`。当前不做 clangd 子进程精度后端（见 7.4）。

---

## 0. 决策状态说明

| 状态 | 含义 |
|---|---|
| **已定** | 已经对齐，除非出现硬性阻塞，否则按此执行 |
| **暂定** | 方向已定，具体数值/版本需要在 spike 或真实代码上校准 |
| **待验证** | 有明确候选方案，但需要用实测数据决定 |
| **不做** | 明确不做，或者不属于当前阶段目标 |

---

## 1. 项目目标与硬约束

### 1.1 要解决的问题

- 嵌入式开发，已有非常庞大的 C/C++ 代码库。
- clangd 配置成本高：每个源文件依赖一套编译参数，`compile_commands.json` 难以生成和维护。
- clangd 内存占用高，经常到 1GB，不可接受。
- 不需要完整 C++ 语义、复杂新标准、编译期计算等能力；需要的是日常导航：
  - 局部变量、参数、类型、结构体成员的索引和类型推导；
  - 函数定义/实现查询，包括同文件内实现；
  - 库函数的声明/实现查询（库源码在本地时）；
  - 定义、声明、实现、悬停、文档/工作区符号。

### 1.2 硬约束

| 约束 | 决策 |
|---|---|
| 实现语言 | Go；**排除 Rust** 作为实现语言 |
| 操作系统 | **Windows + Linux**，两个平台都要可用 |
| 交互方式 | 标准 LSP，优先 stdio；不要求自研编辑器插件 |
| 配置方式 | 一个项目级 `.lwclangd.toml`；可选导入 `compile_commands.json`；**不要求** `compile_commands.json` |
| 内存 | 远低于 clangd 的 1GB；磁盘索引 + 有界缓存；不把全量符号表载入内存 |
| 语言范围 | C99/C11 + 常见 GNU/厂商扩展；基础 C++ 子集 |
| 库实现查询 | 支持配置本地库源码 roots；没有源码时回退到声明，不凭空造实现 |
| 源码编码 | 支持 UTF-8；Windows 嵌入式常见 GBK/GB2312/GB18030 需要转码处理 |
| 构建分发 | Windows/Linux 各自原生构建 + 发布预编译二进制；纯 Go 路径可交叉编译 |

### 1.3 核心思路：做导航器，不复刻 clangd

clangd 以“翻译单元（TU，一个 `.c/.cpp` 连同它 include 的全部头文件，按该文件的编译参数预处理后做完整语义分析）”为单位。lwclangd 以“文件”为单位做语法级索引，查询时只对光标附近做按需语义解析。

| | clangd | lwclangd |
|---|---|---|
| 解析单位 | 翻译单元 | 单文件 |
| 配置 | 每文件 `compile_commands.json` | 一个项目级配置，可选导入编译数据库 |
| 内存 | 语义模型、预编译头缓存、后台索引 | 打开文件的语法树 + 有界缓存 + 磁盘索引 |
| 准确度 | 编译级 | 常见导航够用；复杂 C++ 返回候选或 `unknown` |
| 启动 | 依赖编译参数和后台索引 | 打开文件先可用，后台建全量索引 |

两条关键设计：

1. **局部变量不进全局索引。** 局部变量随打开文件解析得到，关闭即丢；全局索引只存文件级符号。全局索引体积不随局部变量增长。
2. **索引在磁盘上，内存只跟“打开的文件 + 缓存”有关。** 不把全量符号表载入内存，查询按名字走磁盘索引。

代价：模板实例化、重载解析、依赖名字查找等不追求编译级准确；推导不出来就返回候选或 `unknown`，不猜测。

---

## 2. 决策总表

### 2.1 产品与范围

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D01 | 是否重写 clangd | 不重写；做轻量导航器 | clangd 的复杂度、配置和内存主要来自完整 C++ 前端和 TU 级语义分析 | 已定 |
| D02 | 一期语言范围 | C99/C11 + 常见 GNU/厂商扩展；C++ 基础子集（类/结构体、命名空间、引用、`auto`、方法、out-of-line 定义、`using` 别名、简单单继承成员查找） | 覆盖嵌入式主流代码；模板/重载/模块等成本高、收益低 | 已定 |
| D03 | 一期功能档位 | 导航基线：definition/implementation/declaration、hover、documentSymbol、workspaceSymbol、局部变量类型；局部 highlight；可选 typeDefinition | 先跑通导航闭环；补全/重命名/全局引用依赖更完整语义或更大索引 | 已定 |
| D04 | 全局引用查询 | 二期；一期只做打开文件内的局部引用高亮 | 全局 occurrences 会增大索引和实现量，不是当前最痛需求 | 已定 |
| D05 | 补全/签名/重命名/语义高亮/调用层级 | 二期 | 依赖更完整的类型/成员/重载信息 | 已定 |
| D06 | 诊断/格式化/重构 | 不做（一期、二期都不作为核心） | 诊断需要编译级语义，容易误报；不是导航需求 | 不做 |
| D07 | 库函数实现查询 | 配置 `[[root]]`（path/includes/defines/kind/priority）；库 root 默认 `headers_only=true` 只索引头文件，源码索引显式开启；workspace root 始终索引源码 | SDK 源码树可能很大；先保头文件声明，按需开源码 | 已定 |
| D08 | 库没有源码时 | 只返回头文件声明；预编译库不显示实现 | 没有源码不可能给出实现；可以以后接源码包/调试信息 | 已定 |
| D09 | 项目配置 | 接受项目级 `.lwclangd.toml`（include、defines、exclude、source roots、优先级、编码等） | 用户明确接受一个项目级配置；比逐文件编译参数简单得多 | 已定 |
| D10 | `compile_commands.json` | 可选导入，只提取 include dirs、defines、std、必要的 per-file 覆盖；不逐文件绑定完整命令行；defines 经 D70 通道进 Extract，参与 `#if` 求值与宏分类 | 保留与现有构建系统的兼容，但不回到 clangd 的配置老路 | 已定 |
| D11 | 函数定义查询语义 | `definition` 优先返回实现（body），找不到回退声明；`implementation` 只返回 body 定义；`declaration` 返回声明；多候选按分数返回列表 | 用户要的是“函数实现查询”，同文件/库源码实现优先 | 已定 |
| D12 | 类型推导策略 | 声明类型优先；只做最小表达式推导；推导不出显式 `unknown`，不猜 | 信任比覆盖率重要；避免错误跳转 | 已定 |
| D13 | 局部变量索引 | 只对打开文件按需解析；不进全局数据库 | 局部变量跨文件无意义；节省索引体积和内存 | 已定 |
| D14 | C++ 复杂特性 | 模板、重载解析、ADL、虚函数分派、多继承、概念、模块、`constexpr`/`consteval` 求值、lambda 捕获等后置 | 用户可接受放弃；这是 clangd 复杂度的大头 | 已定 |

### 2.2 技术选型与版本

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D15 | Go 版本 | Go 1.26 最低；CI 使用 Go 1.27.x | `go.lsp.dev/protocol` v1.0.1、`modernc.org/sqlite` v1.64.0、`x/text` v0.45.0 的要求 | 已定 |
| D16 | 解析运行时默认 | `github.com/odvcencio/gotreesitter`，纯 Go，`CGO_ENABLED=0`；锁定 `v1.0.0-rc.4`（若实施时 `v1.0.0` final 已发布则切 final） | 实测树与 C 运行时逐字节一致，解析比 cgo 绑定快约 3.7–4.6 倍，可跨编译 Windows/Linux | 已定（版本待 final） |
| D17 | 解析运行时回退 | 官方 `tree-sitter/go-tree-sitter`（cgo）+ C/C++ grammar，封装在同一 `internal/parse` 接口后 | 防 gotreesitter RC/API 变动/parity 回归/大 TU 内存压力 | 已定（回退路径） |
| D18 | 语法版本 | 纯 Go：C `tree-sitter-c v0.24.2`、C++ commit `c009222`（`gotreesitter` 认证版本）；回退 cgo 另行锁定兼容组合 | 以实际验证过的 grammar 版本为准，所有版本写入 go.sum/测试指纹 | 已定 |
| D19 | 索引存储 | `modernc.org/sqlite v1.64.0`（纯 Go），WAL，单写连接 + 1–2 个只读连接，`cache_size=-8192`，`mmap_size=0` | 保持 `CGO_ENABLED=0`；性能足够；比 mattn 慢约 1.2–1.3x，但省掉第二个 C 依赖 | 已定 |
| D20 | 索引数据库位置 | 用户缓存目录，按 workspace 路径哈希分目录（Linux `$XDG_CACHE_HOME`/`~/.cache`，Windows `%LOCALAPPDATA%`），配置可覆盖 | 不污染代码仓库；多工作区隔离；便于清理/重建 | 已定 |
| D21 | LSP 库 | `go.lsp.dev/protocol v1.0.1` + `go.lsp.dev/jsonrpc2 v1.0.1` + `go.lsp.dev/uri v1.0.1` | LSP 3.18 类型、Content-Length 帧、取消/分发已内置；Windows URI 处理 | 已定 |
| D22 | LSP 备选 | `sourcegraph/jsonrpc2 v0.2.5` + 手写少量 LSP 类型 | 只在 Go 1.26 或 v1 API 出现阻塞时使用；隔离在 `internal/lsp` | 已定（备选） |
| D23 | 其他依赖 | `fsnotify v1.10.1`、`x/text v0.45.0`、`BurntSushi/toml v1.6.0`、`doublestar/v4 v4.10.7`、`go-cmp v0.7.0`（测试）、标准库 `log/slog` | 版本/许可证已核对（BSD-3/MIT） | 已定 |
| D24 | 语法裁剪 | 使用 `grammar_subset grammar_subset_c grammar_subset_cpp` build tags；只 import 独立 `grammars/c`、`grammars/cpp` | 避免默认聚合 grammar 带入 copyleft 语法并减小二进制 | 已定 |
| D25 | 构建模式 | 默认 `CGO_ENABLED=0`；Windows/Linux 各自原生构建 + 发布预编译二进制；纯 Go 可交叉编译 | 用户要求双平台；纯 Go 消除 MinGW/交叉 C 工具链 | 已定 |
| D26 | 编码与位置 | 源码先解码为 UTF-8 再解析；GBK/GB18030 用 `x/text`；内部字节偏移，LSP 边界转 UTF-16（默认）并可协商 UTF-8；保留 CRLF | 嵌入式 Windows 常见 GBK/CRLF；LSP 默认 UTF-16 | 已定 |
| D27 | 路径处理 | Windows 路径键大小写不敏感、支持盘符/长路径；Linux 大小写敏感；展示保留原路径 | 双平台实际约束 | 已定 |

### 2.3 语义、索引与查询

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D28 | 索引单位 | 每文件只存 facts（符号、作用域、宏、include、guard、类型）；跨文件结论在查询时计算，不写入文件摘要 | 文件修改只需重算本文件；避免 TU 级失效传播 | 已定 |
| D29 | 条件编译 | 按字节偏移扫描 preproc 节点维护 guard 栈；状态 `Active / Unknown / Inactive`；只对确定的 `#ifdef`/`#ifndef` 和简单常量 `#if` 下结论；不丢分支 | tree-sitter 的 `#if` AST 嵌套不可靠；猜错会静默删代码 | 已定 |
| D30 | 宏策略 | 分类处理，不做完整预处理：qualifier/attribute 宏 blank + reparse；类型名宏按别名；值表达式宏推导类型；函数宏只索引不展开；未知显式标记 | 嵌入式宏密集（`__IO`、`GPIOA`、`SET_BIT`）；完整预处理成本高且不可能完全正确 | 已定 |
| D31 | 解析修复 | 同长度 blank + reparse，保持字节偏移；只在解析损伤下降时保留修复结果 | 处理 `__IO`/`__STATIC_INLINE`/`__WEAK`/`__PACKED` 等厂商前缀 | 已定 |
| D32 | 类型模型 | `TUnknown / TBuiltin / TNamed / TPointer / TArray / TFunction / TReference`，逐层 qualifiers，`Target SymbolID`，`UnknownWhy` | 足够导航；值语义易于序列化/测试；未知是一等公民 | 已定 |
| D33 | 作用域 | File/Function/Block/For/Record/Enum/Namespace/Class/Prototype/Linkage；C 的 ordinary/tag/member/label/macro 命名空间分开；局部变量按源码顺序可见；`static` 在定义文件及包含它的传递 include 闭包内可见（C 文本包含语义，覆盖头文件 `static inline`） | C/C++ 名字查找规则的最小正确子集 | 已定 |
| D34 | 候选排序 | 可见性层级（局部 > 同文件 > include 闭包及距离 > 工作区 > 库 root 优先级 > 系统）→ guard 状态 → 声明/定义偏好 → 签名匹配 → 路径接近度；并列返回多候选和置信度 | 没有编译级类型系统时，排序和“返回并列”比强行单选更可靠 | 已定 |
| D35 | include 解析 | 引号相对当前文件 → 配置 include roots → 组件级 tail match（拒绝裸名字）→ Windows 大小写不敏感重试；歧义保持 unresolved | 不依赖编译参数也能尽量找到头文件；避免错误匹配 `<vector>` 这类裸名 | 已定 |
| D36 | 头文件语言 | `.h` 默认跟随包含它的 TU 语言；独立打开时用启发式（`class`/`namespace`/`template`/`::`）；缓存按 `(hash, lang)` | C 与 C++ grammar 对 `typeof` 等语法接受度不同 | 已定 |
| D37 | 内存策略 | 磁盘索引 + 只读快照（索引 generation + overlay）+ 有界缓存；不把全量符号表载入内存；关闭文件释放语法树 | 内存不随代码库线性增长 | 已定 |
| D38 | 未知处理 | `Known::Yes / No / Unknown(reason)` 或 `TUnknown` 显式返回；hover 说明原因 | 防止错误跳转和“假准确” | 已定 |

### 2.4 工程与测试

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D39 | 架构 | `cmd/lwclangd` + `internal/{app,config,workspace,indexer,parse,extract,analysis,index,index/sqlite,lsp,text,model,testkit}`；依赖单向 | 模块职责清晰、可独立测试 | 已定 |
| D40 | 核心纯化 | `text/extract/analysis/config/parse` 不碰 fs、DB、JSON-RPC、goroutine；并发只在边界 | 纯逻辑可用表驱动测试，不需要启动服务 | 已定 |
| D41 | 接口接缝 | 只定义四个窄接口：parser runtime、index store、workspace watcher/pipeline、LSP service；接口由消费方定义 | 避免过度抽象；方便替换 gotreesitter/cgo、SQLite/自定义索引、假 Watcher/Service | 已定 |
| D42 | 全局状态 | 禁止包级可变状态和 `init()`；依赖通过构造函数传入；日志只在边界 | 独立测试和并发安全的前提 | 已定 |
| D43 | 测试层级 | 纯单元 + 组件（临时目录/真实 SQLite）+ 契约测试 + golden + fuzz + `-race` + 端到端 LSP 转录 | 每个模块有独立测试入口；契约测试保证多实现一致 | 已定 |
| D44 | 代码规模/工期 | 一期约 8.1–11.4k 生产代码 + 2–3k 测试，合计 10–15k 行；一人约 4–6 人月；walking skeleton 4–5k 行 / 1.5–2 人月 | 基于 cpp_ls/gopls 校准；比早期 2–4 月估算更保守 | 暂定 |
| D45 | 现有项目策略 | 不自基于任何现有完整语言服务器；只复用 tree-sitter（MIT）和可选 SCIP schema（Apache-2.0） | 调研范围内没有非 Rust 项目同时满足全部硬约束 | 已定 |
| D46 | 借鉴对象 | Norn（嵌入式构建探测/宏屏蔽/每文件 facts/CSR 调用图）、cpp_ls（架构/事实模型/guard/include/library 设计）、si-lite（有界类型推导/externalPaths）、cinsight（列式快照/delta/懒引用索引）、CodeAtlas（includePaths scan:false/按需 include 闭包）、gortex/techne（证据分层/保真度/fail-closed）、grepnavi/poly-lsp（回退链/并发约束/运行时切换）、ctags（解析技巧，仅思想）、stack-graphs（名字解析模型，仅思想）、clice（header context/worker 隔离）、SCIP（schema 词汇）、navc（USR/decl/def/use/include 思路） | 只借设计，不复制 GPL/EULA/Rust/无许可证代码 | 已定 |

### 2.5 上游调研新增决策（2026-12-23）

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D47 | Clang 依赖策略 | 默认纯 Go，不使用 libclangd/libclang；**不做 C++ 嵌入 `ClangdServer`**；clangd 子进程精度后端**暂不做、未来再考虑** | 无官方稳定 libclangd；ClangdServer 是源码级可嵌入、API 不稳定、依赖完整 LLVM/Clang；libclang 破坏 `CGO_ENABLED=0` 且仍需编译参数；详见 `research/notes/A-clangd-libclang.md` | 已定（clangd 后端暂不做） |
| D48 | 条件编译 facts | `FactGuard` 只存文件内 guard 表索引（`Region(u32)`）；单遍按偏移 sweep；条件在**自身偏移**求值；文件自身 include guard 不算条件；`Lookup` 四态（Defined/DefinedWithoutAValue/Undefined/Unanswered）+ 环境完整性；`Unknown` 短路规则；只对 `#ifdef/#ifndef` 下结论，`#if` 不猜 | cpp_ls 的 guard 表/扫描细节避免 AST 嵌套不可靠与“错判 dead 丢 #define”；与 D29 一致但更精确 | 已定 |
| D49 | 宏/构建 | 同长度 blank + 记录 define 再抹除；Tri 三态 + 递归下降 `#if`（深度 32、记忆化）；文件内 `Local` 顺序状态；一期 Adopt compile_commands 交集 + 编译器内置宏表；Keil/IAR/DS-5/PlatformIO/CMake/Makefile/Kconfig 探测放二期 | Norn 的 mask/cond 逻辑可落地；构建探测收益大但范围大，先不压一期 | 已定 |
| D50 | include/header | `include_roots_above`（6 层，quoted only）排在显式 `-I` 之后；fuzzy tail match（深度 8/20 万文件、跳 build/out/.git、最浅优先、裸名拒绝、quoted 唯一裸名例外）；header context 顺序 override → `[header_context]` → sibling → includer BFS；`.h` 不按扩展名猜 C；库扫描 headers_only 深度 12/2 万文件；存储 raw include + resolution 质量 | cpp_ls 的精确/可执行规则；解决“只存 resolved 目标导致新增头文件发现不了” | 已定 |
| D51 | 类型规则补充 | `auto` 保留 `const auto&`、`auto*` 校验、`auto&&` Unknown；`new T`→`T*`；临时对象；overload 集只有所有可行候选返回类型一致才给类型（不排名）；`make_shared/make_unique` 小表；smart pointer `element_type`/`operator->`；成员基类链查询时走；跨文件 definition 选择（去 Other 同义、唯一 definition、主模板）；`TNamed` 未解析 vs `TUnknown`；`TBuiltin` 保留 signed/unsigned；结构化 `TFunction.Ret` | cpp_ls/si-lite/D1 的规则；成本低、覆盖高频；完整重载/模板二期 | 已定 |
| D52 | 标识符大小写 | C/C++ 标识符在 Windows 也区分大小写；`nameIndex` 用 `(NameSpace, name)` 精确匹配；`name_fold` 只用于模糊搜索；Windows 折叠只用于 `path_key` | 修正 D27/原 schema 的潜在错误（D1 报告关键修正） | 已定 |
| D53 | SQLite schema 修正 | names intern；`type_blob` 取代/补充 `types` 表；`includes` 存 `raw_norm/tail_key/angled/resolution`；`files` 加 `content_hash/flags_hash/extract_version`；`scopes` 只持久化文件级；每文件事务同时写 files 行/facts/hash/flags/generation；一期不切列式索引、不引入 cinsight delta 第二套持久化 | D1/D2a/cpp_ls 的落地经验；SQLite WAL + overlay + generation 已足够 | 已定 |
| D54 | 证据/置信度 | 两轴 `Fidelity(None<Syntactic<Indexed<Resolved)` × `Completeness(ScopeUnknown/ScopePartial/ScopeTotal)`；`SupportsNegativeClaim = Resolved && ScopeTotal`；绑定置信度与类型置信度分轴；`Status OK/Degraded/Partial/Unsupported/Refused`；`Answered()` 区分“没跑”和“跑了但空”；空结果只有索引权威/完整时才能当 `Known::No`；fail-closed rename（二期） | techne/grepnavi 的证据模型；防止弱结果冒充精确结果 | 已定 |
| D55 | gotreesitter 运行时/查询 | 只有 `Tree.Release()`；Parser 非并发安全；`ParserPool` 无 byte ParseIncremental；非 strict `Parse` 在 stop 时 `err==nil`，必须查 `ParseStoppedEarly/ParseStopReason`；增量不要设 WorkLimits；增量后安全释放旧树；无 locals 引擎；内置 tags.scm 稀疏且 `struct_specifier` 不要求 body；使用自定义 structure/relations/scopes/macros/curated tags query；断言 grammar blob SHA；懒加载 C++ grammar 表（约 10.5MB） | `research/notes/E-gotreesitter.md` 的源码/实测结论；避免静默失败、增量退化和错误符号 | 已定 |
| D56 | LSP 契约 | 读循环拥有 initialize/shutdown；通知在读循环同步应用；`$/cancelRequest` 的 cancel 必须在启动请求 goroutine **之前**注册；重查询 `maxInFlight=4`（快查询独立槽，见 D58）+ 15s 超时；shutdown 另起 goroutine 等待 in-flight；错误码 -32800/-32802/-32603；实现 Full→Incremental 降级路径；查询前做注释/关键字守卫；`internal/parse` 用 build tag 支持纯 Go/cgo 双运行时 | grepnavi/poly-lsp/clangd-mcp 的工程经验；三家均无增量 didChange 可复用实现，需自研 | 已定 |
| D57 | header 双 grammar / scope | `.h` 用损伤比较（未恢复 ERROR/MISSING + 缺失声明）选 C/C++ 双 grammar；主结果优先、平手用 hint；不无条件合并两份 AST；scope 按行收集可见绑定、最小 span 包含函数；未解析调用保留原因码 + 候选数，不合并同名函数 | Loom/techne/canopy 的容错与作用域算法；纯 Go、成本低 | 已定 |
| D58 | clangd 架构概念 | 简化三层（LSP 协议/调度/查询）；单线程 LSP 读循环 + 后台 worker 池 + 每文件串行更新槽；读快照（generation+overlay version）；快/慢查询双信号量；`IndexContents` 位图 + `indexedFiles()` 区分“没索引”和“没符号”；BackgroundQueue 优先级（打开文件 > 工作区 > 库头文件）；配置分层 2–3 层 + 路径条件 + 加载期校验；`FileCache`（mtime+size、解析失败保留旧值）；SymbolID 固定宽度 + hex、SymbolOrigin；每文件 shard digest/HadErrors；MergedIndex“新覆盖旧” | F2 的架构提取；拒绝 PCH/preamble、AST retention、RIFF/Dex、remote index、线程局部 Context/Config、ArgStripper/query-driver | 已定 |
| D59 | clangd 精度后端（暂不做） | **当前暂不做、未来再考虑**。保留设计记录：`internal/precision.Resolver`（Resolve/Available/Close）；app 查询适配器先试（带超时）失败回退 analysis；惰性启动、epoch fencing、退避 100ms→10s、连续 5 次崩溃 quarantine、请求超时 1.5s/3s、cancel、挂死 kill+重启、空闲 10min 回收；`-j=1`、nice+10、`--background-index=false`、`--pch-storage=disk`、`--enable-config=0`、不设 `--query-driver`；结果带 `clangd-resolved` 证据、不写 FileFacts/SQLite；有界 LRU | 作为未来可选方案的边界记录；当前不实施，不影响默认纯 Go 路径 | 暂不做（未来再考虑） |
| D60 | 测试/性能口径 | 增加 LSP 生命周期/取消/并发契约测试、parser golden blob SHA/tree digest、增量 vs fresh 对比、UTF-16/limits/生命周期/race/fuzz/benchmark、MemoryReport；**暂不做纯 Go vs cgo 的性能/内存对比**（2026-12-23 调整）；纯 Go 默认路线的性能/RSS 用合成语料先测、真实语料后续校准；cgo 回退仅保留解析接口与正确性契约，不作为一期验收或性能对比项 | E/C1/D1/A 的测试建议；性能结论不能先入为主；纯 Go 路线已定，避免被未统一口径的对比阻塞 | 已定 |

### 2.6 测试方案确认的补充决策（2026-12-23）

| ID | 决策 | 结论 | 理由 | 状态 |
|---|---|---|---|---|
| D61 | LSP 行为细化 | 重查询 4 槽 + 快查询 2 槽；满槽排队；15s 从收包起算（含排队）；取消 `-32800`、超时/服务端取消 `-32802`、内部 `-32603`，取消优先；非法 JSON `-32700`、非法 URI/参数 `-32602`、未知方法 `-32601`；shutdown 停止接受新请求、取消排队（`-32800`）、等待 in-flight；handler 必须尊重 ctx，忽略 ctx 时在 ctx.Done 回复并丢弃迟到结果、绝不写第二帧；exit 未 shutdown 退出码 1、shutdown 后 exit 0、EOF 按未 shutdown 处理；一期只声明/支持 UTF-16，不启用 utf-8 协商；默认常量内部固定、不做用户配置；initialize 前请求 `-32002`、shutdown 后 `-32600`；空结果单值 `null`、列表 `[]`，hover 用 MarkupContent markdown | 测试方案 A1/错误码默认项；避免慢查询阻塞快查询、避免 shutdown 挂死与重复回复 | 已定 |
| D62 | 语义边界细化 | `#if` 未定义名默认 Unknown；提供顶层 `assume_undefined` 配置（默认 false，显式开启时结果标 assumed/非 exact）；`#if` 一期求值整数字面量（十/八/十六/二进制/后缀）、一元/二元算术位运算、比较、`&&`/`\|\|`/`?:`、`defined`、宏值递归（深度 32 + 记忆化），字符常量/无符号转换二期，非法/未知→Unknown；include guard 接受规范 `#ifndef X`+`#define X`、`#if !defined(X)` 三种写法、depth 0 `#pragma once`，非规范不认；匿名 union/struct 保留命名字段+类型，低成本展开匿名成员，否则 Unknown + phase 2；documentSymbol 保留 written dead-branch 符号并附 guard/caveat；跨 include 宏时间线二期；`Settles` 可先由条件结构推导，不强制字段 | 测试方案 A2–A4；兼容嵌入式 SDK 条件编译与 `static inline` 头文件习惯，同时不把未知猜成确定 | 已定 |
| D63 | 解析停止与运行时细化 | Parse/Reparse 有 partial tree 时返回 `partial tree + ErrStopped`（调用方检查 `ParseStoppedEarly`/reason），extract 产出 partial facts + caveat；无 partial tree 才返回 nil；默认 Timeout 2s、MemoryBudget `max(128MiB, 64*len)`；`WorkLimits` 仅全量解析使用，增量路径禁用/拒绝；ctx 取消进入 `parse.Runtime`；Query 截断用显式 `Truncated`；digest 采用 `lwd-tree-v1`（字段对齐 `gts-deep-tree-v1`，便于未来 cgo 共用 golden）；小 fixture 存 canonical dump、大 fixture 只存 digest；`-update` 显式；`Tree.Source()` 为不可变引用（调用方在树存活期间不得修改）；Node 关闭后 `Valid()==false`；同树并发只读、Query/Tags 并发安全，Close/Reparse 禁止；fuzz 中 `ErrInternal` 视为失败；`ValidateQueryPatterns` 全零 issue 且每个 curated query 至少一个 fixture 命中；cgo 回退跑同一契约；Windows parse golden 使用同一 digest；`-race` 下跳过分配/性能断言 | 测试方案 A5 + B 类默认；让损坏/超大文件仍可提供 partial facts，同时避免静默失败 | 已定 |
| D64 | 索引/存储细化 | 每次成功 `ReplaceFile` generation 严格递增（同内容由 indexer hash 跳过）；`DeleteFile` 不存在不递增；删除目标后其他文件的 raw include 行保留，`resolved_file_id` 置空、resolution 回 unresolved；schema/tool/extract/grammar/query 版本不匹配重建派生索引（一期不做复杂迁移）；提供廉价 `Status()`/readiness 接口；SQLite per-connection pragma 逐连接断言；契约套件位置：Store 放 `internal/testkit/storetest` 或 `internal/index/storetest`，parse 放 `internal/parse/parsetest`；随机序列模型对照默认 3 seed、deep 12 seed；`-race` 先全量跑，必要时仅对 modernc 生成包关闭 race 插桩并记录 | 测试方案 B 类默认 + T4 建议；保证 generation/raw include 语义可测、替换实现契约一致 | 已定 |
| D65 | 测试/CI/语料细化 | Windows 原生 CI 用 GitHub Actions `windows-latest`；真实语料先用合成 fixture，后续接脱敏样本；性能目标暂定 100 万行稳态 ≤200MB、查询 50–100ms、冷索引秒到分钟级；LSP 客户端 smoke 覆盖 VSCode/Neovim 的 Windows/Linux；gotreesitter `v1.0.0` final 继续跟踪；golden：小 fixture canonical dump、大 fixture digest，LSP transcript 用归一化语义 JSON；fake `Service` 放 `internal/lsp` 包外测试或独立 `lspfake`；archtest allowlist 每条写理由；e2e 用 deadline 轮询、no-reload 用 fake pipeline 计数；外部依赖/语料缺失 `t.Skip` 并说明；一期测试预算 2–3k 行；`query/inspect` CLI 为可选调试入口；`assume_undefined` 一期提供配置项 | 测试方案 C 类默认 + B 类默认；先保证跨平台/测试可维护，真实语料与性能目标后续校准 | 已定 |
| D66 | use-site occurrence facts | extract 在独立一遍树遍历中收集符号使用点（identifier/call/type/member/macro，含 Span、Name、Kind、NS、参数个数、Write、Guard），写入 `FileFacts.Occurrences` 并持久化到 `occurrences` 表（schema v2，重建式升级）；`workspace.Snapshot` 实现 `analysis.SyntaxProvider`（`ExprAt`/`Occurrences`），分析层 use-site 导航（调用点 definition、局部 highlight、arity 过滤）在生产链路生效；`ExtractVersion` 升 v2 触发重索引（后续 v3 再 bump，D68）；调用点不写 symbol_id，解析仍在查询时计算（与 D28 一致） | e2e 揭示调用点查询落入 `symbolAtSpanOffset` 兜底并把包裹整条语句的声明符号当目标——缺 use-site facts 是架构缺口；只读头文件声明无法支撑 D03 导航基线的核心场景 | 已定 |
| D67 | workspace Run 唤醒 | Workspace 增加非阻塞 `wakeRun` 信号：overlay debounce 入队（DidChange）、watcher 事件入队、reconcile 置位时通知 Run 循环重算 deadline 并立即 Tick 一次；修复"Run 循环阻塞在空 select 上，debounce 到期也不被处理"的缺陷 | 实测真时钟下 debounced extraction 永不触发（手动 Tick 掩盖）；事件驱动唤醒比轮询正确 | 已定 |
| D68 | occurrence 按名反查地基 | schema v3：`occurrences.name` TEXT 列替换为 `name_id`（复用 names intern 表），新增 `occurrences_by_name(ns, name_id, file_id, file_order)` 索引，names GC 同时排除 symbols 与 occurrences 引用；schema v2 旧库走既有 rebuild-on-mismatch 迁移（重建式，不原地 ALTER），`ExtractVersion` 同步 bump 到 v3；`index.Store` 新增 `OccurrencesByName(ctx, ns, name, pageSize, cursor)` 游标分页流式反查（排序键 `(file_id, file_order)` range scan，opaque cursor struct 单进程内传递，`pageSize<=0` 默认 1000）；storetest 契约新增 8 类用例（round trip、分页等价、Reopen 续扫、大小写与 ns 隔离、DeleteFile 级联、names GC 交互、迁移 reopen、随机序列模型扩展）；`analysis.Facts`/`workspace.Snapshot` 的消费方接线与 references 管线（C3/C4）后续落地 | D37 内存约束要求流式分页；`(ns, name_id)` 索引前缀本身就是最高选择性过滤器，阶段 A 不需要 per-file Bloom（C2 阶段 A 裁定） | 已定 |
| D69 | Makefile 构建配置解析 | 新包 `internal/config/makefile`：纯函数 `Parse(text, anchorDir, read ReadFunc, opts)`（D40/D41/D42，零 fs、无包级状态、无 init），见 docs/MAKEFILE_DESIGN.md；变量急切展开 + 深度 32 环检测，条件三态求值（Unknown 两边全收 + `ConfidenceCondition`），token 分类 `-D/-I/-isystem/-std=`，include 经 `ReadFunc` 递归（depth 3 + 环检测，调用方把读取限制在 workspace root 内），lossy 展开丢弃 include token 并记 `CaveatShellExpr`、define/std 保留 `ConfidenceLow`；`ErrTooLarge` 是唯一 error；app 层发现 `GNUmakefile > makefile > Makefile`（root 命中一个即止，不进子目录），`config.WithMakefile` 把 includes/defines append 进第一个 workspace root（TOML 之后，去重），compile_commands 仍在查询时优先（`CompileFlagsFor`）；caveat 只在 app 边界打日志，超限/不可读仅警告降级 | 零配置工程（无 compile_commands、无 TOML）需要 include/define 可用；宁多勿丢 + 保守超集哲学与 D62 一致 | 已定 |
| D70 | 用户 defines 打通 Extract | 修复一期缺口：`.lwclangd.toml defines` 与 compile_commands `-D` 此前只到 workspace decode 层、从未进 Extract（`#if` 求值只用文件内 fileCondEnv，编译配置对条件编译完全无效）。通道：`model.IndexRequest.Defines` → indexer 逐请求写 `extract.Meta.Defines` → `Extract` 内 `ParseCmdDefines` 解析（裸名 =1，C 语义）；双效果注入——(a) 求值：注入值预置 fileCondEnv（文件内 `#define/#undef` 覆盖注入值，形态 B），(b) 分类：合成 macroDef 合入 defs（qualifier/attribute 体参与 classifyMacros/blank，文件内同名定义显式去重优先，形态 A）；复杂值走现有 `#if` 求值器，超能力降级 unknown 不崩；另提供 `extract.WithDefines` 构造期注入（不可变，D42）；`buildGuards` 增注入参数（包内私有，冻结约束不适用）；condition 求值器机械拆入 evaluator.go（无行为变化）；overlay 路径（FactsFor）同步接线。无 defines 注入时行为与之前完全一致 | 验收项 compile_commands 导入只生效一半的 bug；也是二期内置宏表的同一通道（MACRO_TABLE_DESIGN 附录前置 1） | 已定 |
| D71 | 内置厂商宏屏蔽表（二期） | 新包 `internal/extract/macrotable`：Go 源码表（Entry{Name,Class,Body,Params,FunctionLike}，按 namespace compiler/cmsis/linux/zephyr/freertos/ti/iar/keil 分组，≤500 条/≤40KB，每条强制 source 注释，未确认条目带 pending-verification）；`Select(namespaces)` 按 AllNamespaces 顺序（compiler > 平台 > RTOS）去重合并；`[macro_table] enable/disable` 配置（config.MacroTableConfig，未知 namespace 校验失败，默认全开，disable 优先）；接入 D70 通道：`extract.WithMacroTable` 把表条目转 CondDefine 走 WithDefines 同一路径（qualifier/attribute 体经 classifyMacros/buildBlankedCopy 生效，文件内 `#define` 与用户 defines 同名显式丢弃内置条目——优先级 用户 > 文件内 > 内置表）；表版本 `macrotable.TableVersion`（mt1）拼入 `ExtractVersion`（lwclangd-extract-v3-mt1）失效缓存；表内容一致性测试（表条目与 isQualifierKeyword/isAttributeKeyword 分类器双向校验）+ E1-E10 端到端（qualifier/attribute/type-name/function-like/declaration-shape/用户覆盖/文件内冲突/条件预置/损伤守卫/namespace 冲突与开关）见 docs/MACRO_TABLE_DESIGN.md | 嵌入式厂商头文件（CMSIS `__IO`/`__WEAK`、内核 `__init`/`__iomem`）常缺 defining header，纯自推导分类器无法修复；D31 损伤守卫兜底误伤 | 已定 |
| D72 | references 查询管线（二期 C3/C4） | `analysis.Engine.References`：光标符号识别复用 `targetAt`/`targetFromExprOcc` 共享入口（与 hover/definition 同一绑定，不引入第二套解析）；局部符号短路——只扫当前文档 syntax-provider occurrences（D13），不进全局反查；`(ns, name)` 经 `Facts.OccurrencesByName`（D68 接口）分页流式拉取；逐处校验 `globalOccurrenceBindsTarget`（lexicalLookup → globalCandidates → sameEntity，rename A.3 同形，候选收集独立成 `collectReferenceCandidates`/`verifyBatch` 供 rename 复用）；D33 static 可见性过滤（internal-linkage 目标的命中限制在定义文件传递 include 闭包内，`fileInClosureOf`）+ guard 分支过滤（inactive 丢弃、unknown 保留降级，D38）；D34 排序（同文件 > include 闭包距离 > 路径接近度 > 字节序）；includeDeclaration 单独追加 sameEntity 去重后的声明 span；overlay 合并——打开文件的内存 occurrences 独立验证后按 (file, span) 与流式行去重，未保存内容优先；代际校验——收集循环结束后重读 `Facts.Generation()`，变化即拒绝返回（单请求单 Snapshot）；`Facts` 接口新增 `OccurrencesByName`，`workspace.Snapshot` 委托 store 实现；LSP 侧注册 textDocument/references（heavy 槽位）、`ReferencesProvider` capability、`$/cancelRequest` 逐页逐文件生效（-32800）；archtest `TestReferencesPipelineIsolation` 钉住接口缝（analysis/lsp/workspace 禁 import sqlite/indexer，app 查询适配器禁 import store）；基准：合成 1000 文件工程，罕见名全量 ~0.6ms、高频名（11000 命中）全量含逐处校验 ~2.2s、pageSize=1 最坏分页 ~21s——逐处 re-resolution 是大头，rename 复用缝上的批量 sameEntity memo 是后续优化点 | D37 流式分页 + D28 查询时解析（occurrence 不带 symbol_id，按名反查必须逐处校验绑定）+ rename 共用收集/校验管线；宏假引用由逐处解析过滤（展开体同名若解析不到目标实体即被丢弃），guard 保留诚实降级 | 已定 |
| D73 | rename fail-closed（二期） | `analysis.Engine.PrepareRename`/`Rename` 与 LSP `textDocument/prepareRename`/`textDocument/rename`：目标识别复用 `referenceTargetAt`（与 definition/references 同一绑定入口），`renameTargetAt` 统一拒绝不可改名目标——宏体含 `##` 的目标宏（`macro-paste`）、名称以宏体 `##` 的字面操作数匹配（相等/前缀/后缀；宏参数不参与）的普通符号；局部符号只扫当前文档并用 `fileView.localOutOfScope` 判定声明块归属，跨块同名报 `local-out-of-scope`；全局按 `(ns, name)` 分页流式 `OccurrencesByName` 并合并 overlay，逐处 `renameVerifyBatch` 校验（`guard-unknown`、`inside-macro-body`、宏名变体 `macro-body-candidate-ambiguous`、static include 闭包、实体绑定），同实体声明与 include 闭包声明并入站点；任一处失败整体拒绝，`RenameRefusal` 携带首失败位置、原因码与有界失败摘要（`AsRenameRefusal`），headers_only library root 报 `coverage-partial`；代际前进报 `file-drift`，**v1 不做磁盘 content_hash 再校验**（服务器只返回 WorkspaceEdit、不写盘，由 analysis generation 与 overlay version 承担，依赖客户端原子应用；后续若服务端写盘再补 hash seal）；WorkspaceEdit 按文件分组、组内 span 倒序、UTF-16 映射；LSP 注册 prepare/rename（heavy 槽）、`renameProvider.prepareProvider`、缺失 newName/非法参数 `-32602`、`model.ErrInvalid` 拒绝透传为 `-32803 RequestFailed`（message 保留首失败位置与原因码）、取消 `-32800`；测试：analysis fail-closed 单测（宏粘贴、局部越界、guard、static、coverage、cancel）与夹具 `Guard:NoGuard` 修正，LSP prepare/rename 往返/非法参数/取消/capability/拒绝单测及 `rename_transcript.golden` 转录；references bench 复测（管线未改，entityMemo 已存在；GOMAXPROCS=1，benchtime=3x）：罕见名 0.571ms/op、高频全量 2.67s/op、pageSize=1 最坏 25.27s/op | 设计 `docs/RENAME_CALLHIERARCHY_DESIGN.md` A；D13/D26/D33/D38/D66；rename 复用 references 的收集/校验缝与同一绑定入口，不引入第二套名字解析；未实现项显式记录而非静默 | 已定 |
| D74 | call hierarchy 查询管线（二期） | `analysis.Engine` 新增 `PrepareCallHierarchy`/`IncomingCalls`/`OutgoingCalls`/`CallHierarchyTree`：不建持久化调用图，单层惰性查询；调用边由 `OccurrenceCall` 定位、其 callee 名字 occurrence 经 `targetAt`/`targetFromExprOcc` 解析，caller 用 `enclosingFunction`；`OccurrenceCall` 自身不带名字（extract 落库的调用点 occurrence `Name` 为空），incoming 反查消费 callee 名字 occurrence 的 `OccurrencesByName` 流式结果再与同文件 call-site 索引对齐（与设计 B.1 字面“过滤 Kind==Call”有偏差，记录于此）；边 detail 诚实标注 recursive / mutually recursive / ambiguous / indirect / via macro / guard（inactive 丢弃、unknown 保留）；item detail 含 `file::qualifiedName` 与 guard 前缀；每请求只算一层、服务端无跨请求状态；`callEdgeCache`（LRU 256，key 含 file、callee span、name、ns、kind、args、generation）与 `callPairCache`（LRU 128，key 含 from/to symbol、generation），由 app adapter 跨请求共享、overlay 文件不缓存；互递归只做两函数回边检测；`CallHierarchyTree` 深度上限 64、路径 visited 剪枝、根 detail 标 `truncated at depth 64`；LSP 侧注册三个 heavy 方法、`CallHierarchyProvider` capability，incoming/outgoing 以 item.URI + selectionRange start 重新解析（不依赖 item.data 跨请求状态），`$/cancelRequest` 生效（-32800）；app adapter 单 Snapshot；测试含 analysis 单测、LSP round trip/invalid/cancel/capability 与 `callhierarchy_transcript.golden` | D37/D38 + D66/D68 查询时解析；occurrence 无 symbol_id 故 edges 逐处解析；不建持久化图避免内存随工程线性增长 | 已定 |
| D75 | 语义高亮与 C++ 增强（二期） | 新增 `textDocument/semanticTokens/full`：只做 full（无 range/delta）；legend 12 类（macro/function/method/variable/parameter/type/struct/enum/enumMember/namespace/property/keyword），不声明 tokenModifiers；输入为当前 overlay 最新 `FileFacts.Occurrences`，跳过 OccurrenceCall 的整段 span、按 span 去重、按位置排序；extract 将 `namespace_identifier`（namespace 定义、`ns::` 限定与 out-of-line 类作用域）记为普通 identifier occurrence，使 scope 名能按 namespace/record 分类；token 类型复用 `targetAt/targetFromExprOcc` 与候选排序的主 kind，解析失败按 occurrence 语义降级（type→type，ident/member→variable，macro 恒为 macro，宏伪装关键字→keyword）；Guard Active/Unknown 下发、Inactive 不下发，occurrence 的 Guard 改为按子节点偏移解析（修复 preproc 节点整棵子树丢 guard）；LSP 侧 legend 常量与编码索引共用，delta 编码 u32、UTF-16 列、tokenModifiers=0。C++ 增强：extract 标记 `FlagVirtual`（virtual 或显式 override）与 `FlagPureVirtual`（`= 0`）、`FlagTemplate`（template_prefix）；单继承直接基类以 record `Target` 保存并由 `workspace.Snapshot.Bases` 暴露（多继承、虚继承、跨文件基类不解析）；hover 追加 record 的 `inherits:` 与方法的 `virtual:` 段（单继承链向上取静态绑定基类虚函数，向下按同名+arity 扫描 workspace 中派生 override，候选只带 path，analysis 层无行号；纯虚标 `(pure)`）；模板-lite 不改类型模型：`template_type` occurrence 保存全拼写，使用点用 `splitTemplateName` 取 base 名查主模板并在显式全名特化存在时精确优先，hover 追加 `template: 声明于 <path>，实参 [...]`，不建 per-instance 符号、不做实例化或依赖名/重载决议 | 语义层只负责标识符类 token，宏/关键字由 legend 与宏分类区分，避免与语法高亮重复；复用既有候选排序与 guard 三态语义；模板「认出不展开」满足 D14 的最小放宽且不引入 per-instance 索引；基类事实复用 Symbol.Target 避免扩模型与存储 schema | 已定 |
| D76 | completion + signatureHelp（二期） | 分析层新增 `Engine.Completion` 与 `Engine.SignatureHelp`：上下文按 C6→C3→C4→C1→C5→C2 顺序由**字节文本**判定（不完整 token 的 MISSING 节点 span 为空，因此文本回扫优先；字符串/注释/宏体先排除，`->`/`.`/`::` 再于标识符前缀前判定）；C1 复用 hover 类型推导新增 `enumerateMembers`（直接成员 + 匿名成员展开 + 单继承基类链，重载只列一次）；C2 只收集作用域链/文件/include 闭包/上下文头，**不扫 workspace**（D37 低内存），文件级以上无前缀不全列；候选复用 D34 `candidateLess` 排序，上限 100 条并据截断置 `IsIncomplete`；C3 通过 `IncludeCompletionProvider` 接口委托 workspace，按 D35 顺序（当前目录（引号）/显式 include roots/include 上方目录/缓存 fuzzy tail）枚举并过滤头文件扩展，目录项与 fuzzy 索引均为会话级缓存（D42，generation 失效），歧义路径按 label+path 都保留；signatureHelp 活跃参数优先复核 syntax provider 的 tree-sitter call occurrence，缺失时用字节括号深度计数定位，候选取 callee 目标（`targetFromExprOcc`/函数指针类型推导），全部列出不做类型匹配排名（D51 弱化版），允许按 activeParameter 做 arity 预过滤，活跃参数按活动签名参数数钳制，宏调用按 D49 不展开；LSP 侧 `textDocument/completion`、`textDocument/signatureHelp` 注册为 fast 槽位（复用 `fastSem`），capability 含 triggerCharacters，params/mapping 补齐，app adapter 单 Snapshot 接线（archtest 钉住每个请求只取一次 engine、不直接访问 workspace），取消检查贯穿收集循环；测试覆盖上下文表驱动、成员枚举/可见性/上限、签名候选 arity 与取消、LSP round trip/cancel/capability、golden transcript、include 搜索顺序与缓存 | D37/D38 低内存与不猜测；D34 排序；D42 会话缓存；D49 宏不展开；D51 重载排名后置；D12 不造注释/不猜 receiver | 已定 |

---

## 3. 技术选型详情

### 3.1 Go + 纯 Go tree-sitter

选择 `odvcencio/gotreesitter` 的理由（2026-12-23 实测）：

- 纯 Go，`CGO_ENABLED=0`，Windows/Linux 交叉编译可行（Windows 实际运行仍需在 CI 验证）。
- C 与 C++ grammar 已认证；外部 scanner（C++ raw string）有 Go 端口。
- 在 5 个真实 C/C++ 文件（最大 3.7MB、111 万节点、含错误恢复）上，树摘要与 C 运行时 0.27.1 逐字节一致。
- 支持增量重解析、query/tags、UTF-16 坐标。
- 本地 benchmark（单机、`GOMAXPROCS=1`）：

| 输入 | 大小 | 节点数 | 纯 Go | cgo 绑定 | 倍数 |
|---|---:|---:|---:|---:|---:|
| `tree-sitter-c/parser.c` | 3.87MB | 1,110,871 | 83.7ms | 386.9ms | 4.6x |
| curl `url.c` | 123KB | 25,670 | 3.1ms | 14.1ms | 4.5x |
| nlohmann `json.hpp` | 920KB | 174,608 | 31.8ms | 147.4ms | 4.6x |
| fmt `format.h` | 165KB | 47,521 | 10.3ms | 38.4ms | 3.7x |
| LLVM `APInt.cpp` | 99KB | 26,063 | 3.6ms | 16.5ms | 4.6x |

注意：

- cgo 绑定慢包含 allocator 回调等因素；纯 Go 在该测试里甚至快过未调优的 plain C baseline，不能推广为“Go 比 C 快”。
- **cgo 性能对比暂不做（2026-12-23 调整，D60）**：上表仅作为历史实测参考，不作为选型验收；`poly-lsp-mcp` 的“慢 10x/6x”与上表口径不同，不再要求实施前统一复测。纯 Go 作为默认路线，性能/RSS 以自身 benchmark 和真实语料校准；cgo 回退保留在 `internal/parse` 接口后，但暂不比较性能，也不作为一期验收前置。
- 纯 Go 峰值 RSS 约为 cgo 的 2 倍（3.7MB 文件：229MB vs 116MB；`json.hpp`：70MB vs 30MB）。因此必须懒解析、立即释放树、限制同时打开/解析的文件数，不能把大文件树常驻。
- 运行时细节（见 `research/notes/E-gotreesitter.md`）：只有 `Tree.Release()`；Parser 非并发安全；`ParserPool` 无 byte 版 `ParseIncremental`；非 strict `Parse` 在 timeout/budget/work-limit 时 `err==nil` + 空 ERROR 根，必须查 `ParseStoppedEarly()/ParseStopReason()`；**显式 `SetParseWorkLimits` 会让增量 fallback 成 fresh parse**；增量后立即释放旧树是安全的；无 locals 引擎；内置 tags.scm 稀疏且 `struct_specifier` 不要求 body，需要自定义 query；C++ grammar 表约 10.5MB（C 约 1.39MB），懒加载并全程持有同一 `*Language`；断言 grammar blob SHA（C=`c331c6dd...`，C++=`4144887f...`）。
- 项目较新（约 10 个月）、基本单一维护者、v1.0 仍是 RC，API 变动较大。对策：
  - 锁定精确版本（实施时优先 `v1.0.0-rc.4`，`v1.0.0` final 发布后切换）；
  - 封装在 `internal/parse` 后，适配器实现 `Parse/Reparse/Query/Tags/UTF-16`；
  - golden 树摘要测试 + 真实语料 parity 测试；
  - 回退路径：官方 cgo 绑定。
- C++ `tags.scm` 较稀疏，缺少 namespace/method/field/enum 等；需要自定义 query。没有 locals API，局部变量绑定/类型推导由我们自己实现。

回退路径（cgo）注意事项：

- Windows 需要 MinGW-w64 GCC（UCRT，binutils >= 2.37，DWARF5）；cgo 不支持 MSVC `cl.exe`，clang 需作为 GCC 兼容驱动使用。构建机需要 C 工具链，最终用户不需要。
- 官方 `go-tree-sitter` 的 `v0.25.0` GitHub tag/archive 已不可用（proxy 仍有），不要把发布依赖建立在它上面；回退时重新验证并锁定可用的 pseudo-version/tag。
- `tree-sitter-c v0.24.2` 的 go.mod 声明了不存在的 `go-tree-sitter v0.24.1`，与某些版本组合 `go mod tidy` 会失败；回退组合必须单独测试并锁定（例如 tag v0.24.0 + `go-tree-sitter` 可用 pseudo-version）。
- 必须手动 `Close` Parser/Tree/Query/QueryCursor；避免 `Node.Kind()`（C.GoString）和 `Language.IdForNodeKind`/`FieldIdForName` 的 C.CString 泄漏；热点遍历用 query 或 C shim。
- 构建 Linux 可执行文件时可选 `-trimpath -ldflags='-s -w'`；需要便携静态二进制时用 `-linkmode external -extldflags "-static"`。

### 3.2 SQLite：modernc 纯 Go

| | `modernc.org/sqlite` v1.64.0 | `mattn/go-sqlite3` v1.14.55 |
|---|---|---|
| cgo | 否 | 是 |
| 许可 | BSD-3-Clause（SQLite public domain） | MIT |
| 构建 | 纯 Go，`CGO_ENABLED=0` | 需要 C 工具链 |
| 相对性能 | 约慢 1.2–1.3x | 更快 |
| 二进制 | 更大 | 更小 |
| Windows 交叉编译 | 直接 | 需要 MinGW/zig |

决策：一期用 modernc，保持 `CGO_ENABLED=0`。若以后切换到 cgo 解析回退，可以在 `database/sql` 后评估换 mattn，但默认不改。索引层用 `internal/index.Store` 接口隔离，换实现不触碰分析层。

SQLite 配置：

```sql
PRAGMA journal_mode=WAL;
PRAGMA synchronous=NORMAL;
PRAGMA foreign_keys=ON;
PRAGMA cache_size=-8192;      -- 8 MiB 页缓存
PRAGMA mmap_size=0;           -- 避免 Windows mmap 行为/RSS 不可控
PRAGMA temp_store=FILE;
PRAGMA busy_timeout=5000;
PRAGMA wal_autocheckpoint=1000;
```

- 单写连接，1–2 个 `query_only=ON` 只读连接。
- 连接级 pragma 通过 DSN/连接钩子设置到每个连接，不只设一次 `*sql.DB`。
- 每个文件索引在一个 `BEGIN IMMEDIATE` 事务中批量提交；删除文件通过外键级联。
- 索引默认放用户缓存目录（按 workspace 路径哈希），可用配置覆盖。
- 路径键：Windows 大小写折叠，Linux 保持原样。

### 3.3 LSP

- `go.lsp.dev/protocol v1.0.1` + `go.lsp.dev/jsonrpc2 v1.0.1`；内嵌 `protocol.UnimplementedServer`，只实现所需方法。
- `protocol.NewServer(ctx, srv, jsonrpc2.NewStream(stdio))` 自带 `Content-Length` 帧和分发。
- `go.lsp.dev/uri` 处理 Windows 盘符/UNC；`filepath` 处理 OS 路径，URI 只用 `filepath.ToSlash` 转换。
- 位置编码：LSP 规范默认 UTF-16；内部使用 UTF-8 字节偏移，`internal/text` 提供 `byte ↔ (line, utf16Column)` 转换；如客户端支持可协商 UTF-8。
- 日志只写 stderr，stdout 只用于协议帧。
- 备选：`sourcegraph/jsonrpc2` + 手写阶段一的 LSP 类型；隔离在 `internal/lsp`。

### 3.4 依赖清单

| 模块 | 版本 | 许可 | 用途 |
|---|---|---|---|
| `github.com/odvcencio/gotreesitter` | `v1.0.0-rc.4`（待 final） | MIT | 纯 Go 解析运行时 + C/C++ grammar |
| `go.lsp.dev/protocol` | `v1.0.1` | BSD-3-Clause | LSP 3.18 类型/分发 |
| `go.lsp.dev/jsonrpc2` | `v1.0.1` | BSD-3-Clause | JSON-RPC + 帧 |
| `go.lsp.dev/uri` | `v1.0.1` | BSD-3-Clause | URI ↔ 路径 |
| `modernc.org/sqlite` | `v1.64.0` | BSD-3-Clause | 索引数据库 |
| `github.com/fsnotify/fsnotify` | `v1.10.1` | BSD-3-Clause | 文件监听 |
| `golang.org/x/text` | `v0.45.0` | BSD-3-Clause | GBK/GB18030 转码 |
| `github.com/BurntSushi/toml` | `v1.6.0` | MIT | `.lwclangd.toml` |
| `github.com/bmatcuk/doublestar/v4` | `v4.10.7` | MIT | glob |
| `github.com/google/go-cmp` | `v0.7.0` | BSD-3-Clause | 测试 diff |
| `log/slog` | 标准库 | BSD-3 | 日志 |

注意：`go.lsp.dev/protocol` 依赖实验性 `github.com/go-json-experiment/json`；锁定版本并隔离在 `internal/lsp`。

---

## 4. 架构与模块边界

### 4.1 包结构

```text
cmd/lwclangd/                  main：flag、信号、调用 app.Run
internal/app/                  组合根：装配、生命周期、取消
internal/lsp/                  LSP 适配：protocol 类型 ↔ 领域类型
internal/workspace/            根目录、文件发现、监听、overlay、快照
internal/indexer/              parse → extract → index 流水线、worker 池
internal/analysis/             名字解析、类型推导、definition/hover 查询（纯）
internal/extract/              AST → FileFacts（纯）
internal/index/                Store 接口 + 索引模型
internal/index/sqlite/         Store 的 SQLite 实现
internal/parse/                Parser/Tree/Node 接口
internal/parse/gotree/         gotreesitter 适配器
internal/config/               .lwclangd.toml、compile_commands 导入（纯）
internal/text/                 编码、行索引、UTF-8/UTF-16 位置映射（纯）
internal/model/                领域类型、ID、FileFacts；零内部依赖
internal/testkit/              测试夹具、golden、fake；只被 _test.go 引用
```

依赖方向：

```text
cmd -> app -> lsp, workspace, indexer, analysis, index/sqlite,
              parse/gotree, config, text
lsp        -> model, text, protocol
workspace  -> model, text, config, index（接口）, watcher/pipeline 端口
indexer    -> parse（接口）, extract, index（接口）, model, text
analysis   -> model（以及自己定义的 Facts 接口）
extract    -> parse（接口）, model
index      -> model
parse      -> model
text       -> 标准库
model      -> 无
```

规则：

- `workspace` 不 import `index/sqlite`，只持有 `index.Store` 接口；`app` 注入具体实现。
- `analysis` 不 import `parse`、`index/sqlite`、`lsp`；只通过 `Facts` 接口读数据。
- `lsp` 不 import `analysis` 或 `workspace` 具体实现；它定义 `Service` 接口，`app` 用薄适配器连接。
- `parse/gotree` 是唯一 import `gotreesitter` 的包；换 cgo 回退只改这个包。
- `model`、`text`、`config` 不依赖其他内部包（`config` 可依赖 `model` 的 Root 类型）。
- `testkit` 不被生产代码 import。

### 4.2 核心数据契约

契约代码已冻结在以下包（Wave 0，2026-12-23）：

- `internal/model`：`FileFacts`、`Symbol`、`Scope`、`Macro`、`IncludeEdge`、`Guard`、`Type`、`Root`、`Evidence`/`Fidelity`/`Completeness`/`Caveats`/`Status`、`Result`、错误哨兵。
- `internal/parse`：`Runtime`、`Tree`、`Node`、`TreeOps`、`Edit`、`QueryKind`、`Tag`、`Config`、`WorkLimits`、停止原因与错误哨兵。
- `internal/index`：`Store`（含 generation、`Status()`、raw include 反查）。
- `internal/analysis`：`Facts` 接口与查询结果类型；`Engine` 方法签名冻结。
- `internal/lsp`：`Service`、`Resolver` 与领域请求/结果类型。
- `internal/workspace`：`Pipeline`、`Watcher`、`Clock` 端口。
- `internal/extract`：`Meta`、`Extractor.Extract` 签名；`internal/indexer`：`New`/`IndexContent`/`DeleteFile` 签名。

`FileFacts` 现包含 `Path`、`FlagsHash`、`ExtractVersion`、`GrammarHash`、`QueryHash`、`ParseStopped`、`Caveats` 等字段；`IncludeEdge` 保留 `RawNorm`/`TailKey`/`Angled`/`Resolution`；`Symbol` 保留 `QualifiedName`/`ScopePath`/`Flags`/`Linkage`/`Guard` 等字段。完整字段以 `internal/model/types.go` 为准。

ID 语义（Wave 0 补充）：`FileID`/`SymbolID`/`ScopeID` 由 `model.ComputeFileID`/`ComputeSymbolID`/`ComputeScopeID` 按内容派生（非零、跨 run 稳定），`extract` 计算、`index` 原样持久化，不做重新编号。`index.Store` 增加 `SymbolByID`；`analysis.Facts` 同步增加；`lsp.Resolver` 增加 `EnsureFile`；`workspace.Pipeline` 增加 `Submit`/`Status`。

`extract` 产出 `FileFacts`，`indexer` 写入存储，`analysis` 读取，`lsp` 转协议类型。`analysis` 不需要 AST，`lsp` 不需要解析细节。

`parse.Node` 采用值类型 + `TreeOps` 适配器接口（避免每节点堆分配）；`parse.Runtime` 带 `context.Context`，支持 `Parse`/`Reparse`/`Query`/`Tags`/UTF-16/`ValidateQueryPatterns`/`Close`。

编译期断言放在 `app`：

```go
var _ analysis.Facts = (*workspace.Snapshot)(nil)
var _ lsp.Service = (*app.queryAdapter)(nil)
var _ index.Store = (*sqlite.Store)(nil)
```

### 4.3 并发、快照与错误

- 纯包（`text/extract/analysis/config/parse`）不启动 goroutine，不做 I/O。
- `workspace` 用单事件循环处理发现、监听、overlay；对外发布快照：只读索引 generation + 当前打开文件的 overlay map，不把全量符号表载入内存。
- `indexer` 用 worker 池，同文件去重，`context.Context` 贯穿；取消时不再派发新任务。
- SQLite 单写连接 + 只读连接池；写事务批量提交。
- 查询拿到快照后，索引更新不影响正在进行的查询。
- LSP 请求级并发/超时（D61）：重查询 4 槽 + 快查询 2 槽；满槽排队；15s 从收包起算（含排队）；取消 `-32800`、超时/服务端取消 `-32802`、内部 `-32603`，取消优先；慢查询/回退不阻塞 hover/补全；`context` 取消贯穿请求与索引任务。读循环拥有 initialize/shutdown；通知在读循环内同步应用；`$/cancelRequest` 的 cancel 必须在启动请求 goroutine **之前**注册；shutdown 停止接受新请求、取消排队、等待 in-flight；handler 必须尊重 ctx，忽略 ctx 时在 ctx.Done 回复并丢弃迟到结果、不写第二帧；exit 未 shutdown 退出码 1、shutdown 后 exit 0；错误码按 `-32700/-32602/-32601/-32002/-32600/-32800/-32802/-32603` 区分。先支持 Full 同步，并保留 `Service.DidChange(edits)` 接口作为 Full→Incremental 降级路径；查询前做注释/关键字守卫；一期只声明/支持 UTF-16。
- 错误和“未知”分开：I/O/DB 失败是 `error`；类型推导不出是 `TUnknown{UnknownWhy: ...}`，是正常结果。
- 核心包不打印日志；只在 `app`/`workspace`/`lsp` 边界用 `slog`。
- 禁止包级可变状态和 `init()`；依赖通过构造函数显式传入。

### 4.4 每模块独立测试

更完整的测试方向、模块边界、具体用例矩阵与上游测试经验见 `docs/TEST_STRATEGY.md`；本节保留摘要作为实现约束。

| 包 | 测试方式 | 替身 |
|---|---|---|
| `internal/model` | 构造器不变量、编译期测试 | 无 |
| `internal/text` | 表驱动 + fuzz：UTF-8/UTF-16/GBK/CRLF、字节↔位置 | 无 |
| `internal/parse/gotree` | 内联 C/C++ 片段、树摘要 golden、增量、错误恢复、UTF-16 | 无（真实 gotreesitter） |
| `internal/extract` | 片段 → 解析 → `FileFacts` golden | 真实 parser 或假 `parse.Node` |
| `internal/analysis` | 手工构造内存 `Facts`，测试作用域/类型/排序/未知 | 内存 `Facts` |
| `internal/index/sqlite` | `t.TempDir()` 临时库；CRUD、查询、级联、迁移、并发 | 无 |
| `internal/indexer` | 同步 `IndexContent`；worker 池用假 Store | 假 `Store` |
| `internal/config` | TOML/`compile_commands.json` 夹具、默认值、错误 | 无 |
| `internal/workspace` | 临时目录 + 假 Watcher/Clock/Pipeline | 三个小接口替身 |
| `internal/lsp` | `net.Pipe` + 内存 JSON-RPC 帧；fake Service | 假 `Service` |
| `internal/app` | 临时工作区 + 真实组件 + stdio 端到端 | 无 |

补充：

- **契约测试**：`index.Store` 同一套测试跑 SQLite 和未来自定义索引；`parse.Runtime` 同一套树摘要测试跑 gotreesitter 和 cgo 回退。
- **golden**：`extract` 的 `FileFacts`、`lsp` 的请求/响应转录存 `testdata/*.golden`。
- **fuzz**：`text` 位置转换、`extract` 任意字节、`config`、LSP 帧解析。
- **race**：`go test -race ./...`（纯 Go 运行时下可覆盖解析路径）。
- **benchmark**：`BenchmarkParse/Extract/Query/IndexBuild`，单独跑，不进单元测试。
- **CI**：Ubuntu + Windows；真实 `fsnotify` 作为独立 smoke test（超时/重试），日常测试用假 Watcher。

### 4.5 模块职责边界（owns / 明确不做）

| 模块 | 拥有/负责 | 明确不做 | 输入 → 输出 |
|---|---|---|---|
| `internal/model` | 领域类型、ID、`Span`、`FileFacts`、`Symbol`、`Type`、`QueryResult`、错误哨兵 | 不做 I/O、不读文件、不碰 SQL/LSP 类型、不做业务规则 | 纯值 |
| `internal/text` | 编码探测/解码（UTF-8/GBK/GB18030）、行索引、`byte ↔ (line, UTF-16)` 转换、CRLF 处理 | 不解析 C/C++、不做符号/类型、不读文件 | 原始字节/行号 ↔ UTF-8 字节偏移/位置 |
| `internal/parse` | `Runtime`/`Tree`/`Node` 抽象；gotreesitter 适配器；query/tags；增量重解析 | 不做语义、不读文件、不碰数据库、不暴露 gotreesitter 具体类型给 extract | `(Lang, []byte)` → `Tree` |
| `internal/extract` | 遍历 AST 生成 `FileFacts`：符号、作用域、宏分类、include、guard、解析错误计数；同长度 blank 修复 | 不做跨文件解析/排序、不读数据库、不读 LSP、不做 IoC | `parse.Tree` + 文件元数据 → `FileFacts` |
| `internal/analysis` | 名字解析、作用域查找、类型推导、成员解析、候选排序、definition/hover/documentSymbol 查询 | 不直接执行 SQL、不解析文件、不碰 AST、不生成 LSP 类型、不读文件系统 | `Facts` + `Query` → `Result`/`Hover` |
| `internal/index` | `Store` 接口、逻辑索引模型、查询契约、契约测试套件 | 不做语义、不解析、不读 LSP | `FileFacts` → 持久化/查询 |
| `internal/index/sqlite` | SQLite schema/迁移、批量 upsert、查询、事务、连接管理 | 不做语义、不解析、不读 LSP | `Store` 的 SQLite 实现 |
| `internal/indexer` | `parse → extract → store` 流水线、worker 池、去重、取消、进度事件 | 不做文件发现/监听、不做 LSP、不做候选排序 | 文件内容/文件 ID → 索引更新 |
| `internal/config` | 解析/校验 `.lwclangd.toml`、可选 `compile_commands.json` 导入、路径/glob 规则、默认值 | 不做文件监听、不做索引、不做语义 | 配置文本/文件路径 → `Config` |
| `internal/workspace` | 根目录、文件发现、监听、overlay、快照 generation、把事件交给 pipeline | 不解析、不抽取、不做语义、不碰 SQLite 具体类型 | 配置 + Store + Pipeline + Watcher → 快照/事件 |
| `internal/lsp` | JSON-RPC 帧、LSP 生命周期、capabilities、protocol 类型 ↔ 领域类型、位置/URI 映射、错误映射 | 不做语义、不读数据库、不解析文件 | LSP 消息 ↔ `Service` 调用 |
| `internal/app` | 组合根：构造具体实现、生命周期、取消、信号、日志注入 | 不放业务规则、不做解析/语义/协议细节 | `config` → 运行中的服务 |
| `cmd/lwclangd` | flag、版本、调用 `app.Run` | 不放业务逻辑 | 命令行 → 进程退出码 |
| `internal/testkit` | 夹具、golden、fake、测试辅助 | 不被生产代码引用、不进入发布二进制 | `_test.go` 使用 |

### 4.6 接口与依赖规则

- **接口由消费方定义**：`analysis` 定义 `Facts`，`lsp` 定义 `Service`，`workspace` 定义 `Watcher`/`Pipeline`；实现方只实现方法，不 import 消费方。
- **接口窄**：1–4 个方法；只在“需要替换实现/需要测试替身/跨边界”时定义。纯数据结构、`text`、`extract`、`config` 不强行抽接口。
- **接受接口、返回具体类型**：构造函数接受窄接口，返回值用具体结构体，方便调用方和测试。
- **依赖注入**：`app` 手工构造并传入；不用 service locator、不用全局单例、不用 `init()`。
- **类型不泄漏**：`model`/`analysis` 不出现 `protocol.*`；`analysis` 不出现 `sql.Rows`/`gotreesitter.Node`；`extract` 只使用 `parse.Node` 抽象。
- **数据不可变**：`FileFacts` 构造后视为只读；`extract` 拥有切片，`index`/`analysis` 不修改。
- **ID 与路径**：`FileID`/`path_key` 的规范化由 `workspace`/`index` 负责；`analysis` 只使用 `FileID` 和 `Root` 优先级，不直接拼接 OS 路径。
- **错误**：I/O/DB 失败用 `error` + `%w`；领域“找不到/未知”用结果类型（`Result`/`TUnknown`），不是错误。错误哨兵放在 `model` 或所属包。
- **日志**：只在 `app`/`workspace`/`lsp` 边界；核心包返回错误/结果，不打印。
- **上下文**：I/O/长任务接口带 `context.Context`；纯计算不强行带。
- **并发**：纯包不启动 goroutine；并发只在 `app`/`workspace`/`indexer`/`lsp` 传输层。

### 4.7 组合根示例

```go
func run(ctx context.Context, cfg config.Config) error {
    rt := gotree.New()

    store, err := sqlite.Open(cfg.IndexPath)
    if err != nil {
        return err
    }
    defer store.Close()

    pipeline := indexer.New(rt, extract.New(rt), store, indexer.WithWorkers(cfg.Workers))
    ws := workspace.New(cfg, store, pipeline, fsnotify.NewWatcher(), clock.System())
    engine := analysis.New(ws, cfg.Roots)

    return lsp.Serve(ctx, newQueryAdapter(ws, engine), stdioTransport())
}
```

`app` 是唯一知道 `gotree`、`sqlite`、`fsnotify`、`lsp` 具体实现的地方；其他包只依赖抽象/值类型。

### 4.8 架构约束自动化

用 `internal/archtest`（基于 `go list -deps`/`go/packages`）或 `golangci-lint` 的 `depguard` 在 CI 中检查禁止依赖边：

- `model` 不 import 任何内部包。
- `text` 不 import 除 `model` 外的内部包。
- `parse` 不 import `index`、`extract`、`analysis`、`lsp`、`workspace`。
- `extract` 不 import `index/sqlite`、`lsp`、`workspace`。
- `analysis` 不 import `parse`、`index/sqlite`、`lsp`、`workspace`。
- `index` 不 import `analysis`、`parse`、`lsp`、`workspace`。
- `lsp` 不 import `analysis`、`workspace`、`index/sqlite`、`parse`。
- `testkit` 不被非 `_test.go` 文件 import。
- 内部包不使用 `init()`；包级可变状态通过代码审查/`grep` 检查（如发现 `var (` 中的可变全局需说明理由）。

### 4.9 新增模块或修改依赖的检查清单

1. 是否属于现有包的职责？能放进现有包就不要新建包。
2. 是否做 I/O？做 I/O 就放在边界包；不做 I/O 就保持纯函数/纯结构。
3. 需要新接口吗？先问有没有现有接口可消费；没有第二个实现/测试替身就不要抽接口。
4. 能单独测试吗？给出该包的单元测试入口；若必须启动 SQLite/LSP/编辑器，说明原因。
5. 是否引入禁止的依赖边？如确实需要，先更新本节和 `archtest`，再改代码。
6. 是否修改 `FileFacts`/索引 schema？同时更新迁移、golden、契约测试和 `IMPLEMENTATION_MAP.md`。
7. 是否新增依赖？核对版本、许可证（优先 MIT/BSD/Apache，避免 GPL 代码）、Go 版本要求、Windows/Linux 构建。
8. 是否超出阶段一范围？先更新第 2 节决策总表和第 7 节范围表，再实施。

### 4.10 测试替身与夹具约定

- 手写 fake（`fakeWatcher`、`fakeClock`、`fakeStore`、`fakeService`），不引入 mock 生成框架。
- fake 不使用真实时间/网络/随机；需要时间时注入 `Clock`。
- 每个测试使用 `t.TempDir()` 和独立 SQLite 文件；不要在并行测试间共享 DB。
- 资源用 `t.Cleanup` 关闭（Store、Parser、Tree、文件监听）。
- golden 文件放各包 `testdata/`；更新用显式 `-update` 标志，不在测试运行时自动覆盖。
- 真实 `fsnotify`、真实 Windows 路径/编码、真实 LSP stdio 放在独立的 smoke/e2e 测试，带超时；日常测试保持确定性。

---

## 5. 语义层设计

### 5.1 tree-sitter 语法事实与已测缺口

tree-sitter 只提供语法，不做预处理、不展开宏：

- `preproc_if`/`preproc_ifdef`/`preproc_elif`/`preproc_else` 所有分支都保留在树里。
- `#define` 的宏体是 `preproc_arg` 不透明 token，需要单独解析/分类。
- `#if` 条件可以是 AST，但 `__has_include` 不支持；条件嵌套可能被错误归组。
- 上游 `tags.scm` 只有很少的模式；`locals.scm` 没有上游文件，且 locals 约定只做最近作用域同名匹配，没有类型、源码顺序、命名空间和跨文件。

实测嵌入式相关缺口（tree-sitter-c 0.24.2 / tree-sitter-cpp 0.23.4）：

| 输入 | 结果 | 处理 |
|---|---|---|
| `__IO uint32_t CCR;`、`__STATIC_INLINE`、`__WEAK`、`__PACKED` | ERROR 或类型错误 | 同长度 blank 宏 token + reparse |
| `typeof(*p)`、`typeof(p+1)` | ERROR | `typeof(identifier)` 可解析；其他表达式标 `TUnknown` |
| `#if __has_include(<foo.h>)` | ERROR | guard 标 `Unknown`，不丢分支 |
| `#if 0` 内花括号不平衡 | 后续声明被吞进 `preproc_if` | guard 用偏移扫描，不用 AST 祖先 |
| `#ifdef __cplusplus` + `extern "C" {` | `#endif` 被消费 | 同上；声明仍可解析 |
| `typedef enum __attribute__((packed)) {...}` | enum body 被破坏 | blank  misplaced attribute 再解析 |
| C51 `interrupt`/`__irq` | ERROR，但函数名/参数可恢复 | 保留函数，返回类型 unknown |
| C23 `auto x = 1;` | C grammar ERROR | 标记 unknown/按 C++ grammar 尝试 |

结论：不要基于 `tags.scm`/`locals.scm` 直接做语义；用 query 提取事实，用 Go 实现作用域/类型/名字解析。上游/内置 tags.scm 稀疏且 `struct_specifier` 不要求 body（会把 `struct T x;` 当定义）；需要自维护 `structure.scm` / `relations.scm` / `scopes.scm` / `macros.scm` / curated tags（C 约 12 条、C++ 追加约 13 条），且结构/declarator 的深层形状交给 Go 递归解析，不堆 query pattern（`research/notes/E-gotreesitter.md`）。

### 5.2 宏分类与解析修复

| 宏类别 | 示例 | 一期动作 |
|---|---|---|
| qualifier/storage/attribute 对象宏 | `__IO volatile`、`__STATIC_INLINE`、`__WEAK`、`__PACKED` | 分类后 blank 使用点 token，记录 modifiers/quals |
| 类型名宏 | `#define DWORD uint32_t` | 作为类型别名解析，不 blank |
| 值/类型表达式宏 | `#define GPIOA ((GPIO_TypeDef *) GPIOA_BASE)` | 解析宏体表达式，推导 `Pointer(Named(GPIO_TypeDef))`；使用点按值类型解析 |
| 函数宏（寄存器/语句） | `SET_BIT`、`READ_REG`、`do {...} while(0)` | 只索引宏名/参数/宏体；不展开；结果类型 `Unknown`；参数内的 `GPIOA->ODR` 仍可解析 |
| 属性型函数宏 | `ALIGN(n)` 仅展开为 attribute | 在声明位置 blank 并记录；否则只索引 |
| 常量宏 | `GPIOA_BASE`、`BIT(n)` | 索引，可选推导整数类型；不展开使用点 |
| 不透明宏 | `##`、语句表达式、宏生成声明、冲突定义 | 索引；类型 `Unknown` |

解析修复流程：解析原文件 → 找到已知 qualifier/attribute 宏占用声明前缀或 ERROR 附近的宏 token → 在等长副本中替换为空格 → 重新解析 → 仅当解析损伤减少或干净声明增多时采用修复树。名称/范围仍取原文件字节。

条件编译：按字节偏移扫描所有 preproc 节点维护 guard 栈，状态 `Active / Unknown / Inactive`；只对确定的 `#ifdef`/`#ifndef` 和简单常量 `#if` 下结论；未知分支不删除。重复 SDK 变体按 include 闭包距离、root 优先级排序，不跨 root/guard 合并同名符号。按 D62：`#if` 未定义名默认 Unknown；`assume_undefined` 默认 false，显式开启时结果标 assumed/非 exact；`#if` 一期求值整数字面量（十/八/十六/二进制/后缀）、一元/二元算术位运算、比较、`&&`/`||`/`?:`、`defined`、宏值递归（深度 32 + 记忆化），字符常量/无符号转换二期，非法/未知→Unknown。

上游调研补充（`B1-norn.md` / `B2-cppls.md`）：

- facts 只存 `FactGuard::Region(u32)` 作为文件内 guard 表的索引，不把环境结论写进 facts；单遍按偏移合并 fact/directive（`observed_by` 取指令结束；畸形 `#endif` 用 rposition+truncate）。
- 条件必须在**条件自身偏移**求值（否则 `#ifndef X` 后紧跟 `#define X` 会被反向判）；`conditions_of` 沿 parent 链时跳过 `own_guard`；文件自身的 include guard 不算条件。
- `Lookup` 四态：Defined / DefinedWithoutAValue / Undefined / Unanswered，加 `is_complete`；环境不完整或没见到不能当 0；`Unknown || 1 = true`、`Unknown && 0 = false`；更早分支未知导致后续 true 仍 Unknown；`#ifdef/#ifndef` 才由环境决定，`#if` 由 `Branch::holds` 求值，表不完整返回 None。原则：错判 dead 会丢 `#define`，错判 live 只是遮蔽。
- `mask`：先记录 `#define` 再按条件区间抹除；`script/Skeleton/Lexer` 条件栈产出 skipped/undecided 区间；`blank()` 用等长空格保偏移；`Local` 维护文件内顺序状态；Tri 递归下降 `#if` 求值（深度 32、记忆化）。
- 构建探测（Keil/IAR/DS-5/PlatformIO/CMake/Makefile/Kconfig、`.cproject`、`c_cpp_properties` 等）放二期；一期只做 `compile_commands` 交集 + 编译器内置宏表（Norn 的 6 类编译器宏 + 反选标记可参考）。

### 5.3 类型模型与推导

```go
type TypeKind uint8

const (
    TUnknown TypeKind = iota
    TBuiltin
    TNamed
    TPointer
    TArray
    TFunction
    TReference
)

type Type struct {
    Kind       TypeKind
    Name       string
    Target     SymbolID
    Elem       *Type
    Ret        *Type
    Params     []Type
    Variadic   bool
    Quals      QualSet
    UnknownWhy string
}
```

规则：

- 声明类型优先于推导；`typedef`/`using` 惰性解析，防环；保留别名拼写用于展示。
- 限定符逐层存放（`const int *` vs `int * const`）。
- 声明符从最外层 declarator 向 identifier 依次包裹：`pointer`→Pointer、`array`→Array、`function`→Function、`reference`→Reference，括号/`init_declarator` 解包。已验证：
  - `int *a[10]` → Array(Pointer(int))
  - `int (*p)[10]` → Pointer(Array(int))
  - `int (*fp)(int)` → Pointer(Function(Ret=int, Params=[int]))
  - `int *f(int)` → Function(Ret=Pointer(int))
- 表达式推导只覆盖：identifier、`field_expression`（`.`/`->`）、`subscript_expression`、一元 `*`/`&`、`cast_expression`、`parenthesized_expression`、`call_expression`（函数或函数指针返回类型）、字面量（可选）。其余 → `TUnknown`。
- `auto`/`__auto_type` 从初始化表达式推导；`typeof(type)` 作为别名，`typeof(identifier)` 解析变量/类型，其他 `typeof(expr)` → `TUnknown`。
- 函数宏调用结果、宏生成声明、未解析 typedef、冲突条件定义、解析错误声明 → 显式 unknown。
- 上游补充（`B2-cppls.md` / `D1-index-typeinfer.md`）：`auto` 保留 `const auto&`、校验 `auto*`、`auto&&` 标 Unknown；`new T`→`T*`；临时对象；overload 集只有所有可行候选返回类型一致才给类型（不排名）；`make_shared/make_unique` 小表；smart pointer `element_type`/`operator->`；成员基类链查询时走（不落盘）；跨文件 definition 选择去 Other 同义、唯一 definition、主模板。
- 匿名 union/struct（D62）：保留命名字段 + 类型；低成本时展开匿名成员，否则 `TUnknown` + phase 2，避免把类型信息整体丢弃。
- 类型表示：`TNamed` 未解析（有名字但 Target 为空）与 `TUnknown` 分开；`TBuiltin` 保留 signed/unsigned；`TFunction.Ret` 结构化，不靠重新解析 signature 文本；`UnknownWhy` 用封闭枚举（macro/typeof-expr/parse-error/initializer/template/unresolved-typedef/depth 等）。
- 表达式 resolver 深度上限：si-lite 原为 4；我们在 Go 实现中改为 8 层 + step/visited 预算 + typedef/member 环检测，超限返回 `TUnknown(depth)`，不首匹配；类型来源优先级：局部/参数 → 全局 → 成员 → 调用返回 → cast → `this`（语法驱动，歧义取候选一致类型，否则 Unknown）。

### 5.4 作用域与名字解析

- 作用域：File、Function、Block、For、Record、Enum、Namespace、Class、Prototype、Linkage。
- C 命名空间：ordinary（变量/函数/typedef/enumerator）、tag（struct/union/enum）、member（字段）、label、macro。C++ 类/标签并入 ordinary，并增加 namespace/class 作用域。
- 局部变量：innermost 包含位置的作用域 → 父链；只取声明结束位置 ≤ 引用位置的声明（源码顺序）；文件/记录作用域顺序不敏感。
- 成员：由接收者类型解析（`->` 自动解引用）；接收者未知时按名字在 include 闭包内弱匹配，标注低置信度。
- `static`/内部链接符号在定义文件及其传递 include 闭包内可见（即包含该定义文件的 TU；覆盖头文件 `static inline`），不在闭包内的 static 候选过滤、不降权；`extern` 声明可匹配其他文件定义。头文件查询可先按 header context 选定上下文 TU，再用该 TU 的 include 闭包判断 static 可见性。
- C++ 重载：按 qualified name + arity（已知时加参数类型）分组；歧义返回多候选。
- 不做控制流敏感分析、SSA、隐式转换检查、完整重载解析。
- 上游补充（`D2a-loom-techne-canopy.md`）：作用域按“语句源码顺序收集可见绑定”实现（for/if/while 头绑定、下钻包含光标的子块、参数 + declarator 形状）；查找焦点符号用最小 span 包含函数；未解析调用保留 `UnresolvedCall{Reason, CandidateCount}`，不合并同名函数；`static`/内部链接符号在定义文件及其传递 include 闭包内可见（不是仅本文件）。C++ 单继承成员查找可做，多继承/虚函数分派后置。

### 5.5 候选排序与查询语义

排序元组（越靠前越优先）：

1. 可见性层级：0 词法作用域链；1 同文件文件/记录作用域；2 include 闭包（再按 include 距离）；3 同工作区但未 include；4 配置的库 root（按 root 优先级）；5 系统/未解析。
2. Guard 状态：`Active` < `Unknown` < `Inactive`。
3. 查询偏好：`definition` 优先有 body 的实现，否则声明；`implementation` 只取 body 定义；`declaration` 取声明/原型。
4. 签名匹配：参数类型/数量完全匹配 > 仅 arity > 仅名字。
5. 路径接近度：共享目录前缀更长、相对路径更短、再按字典序（保证确定性）。

过滤：`static` 限制在定义文件及其传递 include 闭包内（包含该定义文件的文件）；不在闭包内的 static 候选过滤、不降权，头文件查询按 header context 选择上下文 TU；模板声明一期不参与查找；同一实体按 `(qualified name, kind, signature, linkage)` 分组，不按名字合并；不同 guard/root 保持独立候选。include 闭包只做软排序，不因“当前文件没有直接 include”就删除候选（确定的 `static` 可见性除外）。并列返回所有候选，带置信度（Exact/Strong/Weak/Heuristic）和原因；结果同时标注证据来源（`resolved` 词法/结构精确、`inferred` 类型/签名推导、`text_matched` 名称/标签匹配），hover/日志可展示，避免把启发式结果伪装成精确结果。

证据模型补充（`D1-index-typeinfer.md` / `D2a-loom-techne-canopy.md`）：

- 结果带两轴：`Fidelity`（None < Syntactic < Indexed < Resolved）与 `Completeness`（ScopeUnknown / ScopePartial / ScopeTotal），以及 `Caveats`（guard Unknown/Inactive、库 headers_only、parse error/stopped、索引未完成、排除路径等）。
- `SupportsNegativeClaim = Fidelity==Resolved && Completeness==ScopeTotal`；一期纯 Go 最高只是 `Indexed`，**不能把空结果说成“不存在”**；空结果只有索引权威且完整时才能当 `Known::No`，否则是 Unknown/Partial（grepnavi 的 `authoritativeGtagsMiss` 原则）。
- 绑定置信度（符号解析）与类型置信度分轴；`Exact/Strong/Weak/Heuristic/Unknown` 要有明确触发规则，不把启发式结果标成 Exact。
- `Status` 可区分 OK / Degraded / Partial / Unsupported / Refused；`Answered()` 区分“没跑”和“跑了但空”。引擎只能降级（`Result.Lowered`），不能自报更强；遇到 `ErrDecline` 才换下一个引擎，其它错误直接返回（techne 原则）。

查询语义表：

| LSP 请求 | 行为 |
|---|---|
| `textDocument/definition` | 优先实现（body），回退声明；从声明跳到实现；多候选排序返回 |
| `textDocument/implementation` | 只返回有 body 的实现；方法按 `Class::method` + arity 匹配 |
| `textDocument/declaration` | 返回声明/原型 |
| `textDocument/hover` | 符号签名、类型、声明位置、宏体/类别、guard、origin、unknown 原因 |
| `textDocument/documentSymbol` | 当前文件文件级/嵌套符号（函数、类型、字段、宏等）；按 D62 保留 written dead-branch 符号并附 guard/caveat |
| `workspace/symbol` | 工作区符号前缀查询 + 模糊排序，限制返回数量 |
| `textDocument/documentHighlight` | 打开文件内局部变量/参数的引用高亮（仅当前文件） |
| `textDocument/typeDefinition` | 跟随 typedef/`Named.Target` 到记录/typedef（可选，成本低） |
| `textDocument/references` | 二期；全局 occurrences 索引 |

### 5.6 include、库 root 与头文件上下文

- include 解析：引号相对当前文件 → 显式 include roots → `include_roots_above`（向上找 `include/`，6 层，quoted only；排在显式 `-I` 之后）→ 组件级 tail match（深度 8/20 万文件，跳过 build/out/.git，最浅优先，拒绝裸名字 `<vector>` 这类；quoted 唯一裸名例外）→ Windows 大小写不敏感重试；歧义保持 unresolved。`#include MACRO` 直接 unresolved；`#include_next` 记录 origin（二期）。include guard 按 D62 接受规范 `#ifndef X`+`#define X`、`#if !defined(X)` 三种写法、depth 0 `#pragma once`，非规范不认。
- include 边必须存 raw include（`raw_norm`、`tail_key`、`angled`、line、guard）+ resolution 质量，不能只存 resolved 目标；新增头文件发现要按 `tail_key/raw_norm` 反查重解析；root 变化只重解析 include 边；facts 只在 defines/macros/lang/flags_hash 变化时重抽。
- 头文件语言：`.h` 跟随包含它的 TU 语言；独立时按启发式；缓存按 `(contentHash, lang)`；`.h` 双 grammar 用损伤比较（未恢复 ERROR/MISSING + 缺失声明），主结果优先、平手用 hint；不无条件合并两份 AST（Loom 经验）。
- header context 顺序：显式 override → `[header_context]` → sibling `.cpp/.cc/.cxx/.c++/.c` → includer BFS 到根；切换 context 要丢弃 summary/renderings/config memo。
- 库 root 扫描上限（cpp_ls 参考）：`headers_only=true` 只扫 include/module 目录的 `h/hpp/hxx/h++/inl/ipp/cppm`，深度 12、总文件 2 万；`headers_only=false` 才扫源码；库 include/defines 只对依赖它的 target 可见（我们的 `[[root]].priority` 是自有扩展）。
- 库配置示意：

```toml
[[root]]
name = "cmsis-f4"
path = "C:/STM32Cube/Repository/STM32Cube_FW_F4_V1.28.0/Drivers/CMSIS"
includes = ["Device/ST/STM32F4xx/Include", "Include"]
defines = ["STM32F407xx"]
headers_only = true        # 默认只索引头文件
priority = 10
```

- `headers_only=false` 才索引库 root 的 `.c/.cpp` 实现文件，用于库实现查询；默认关闭，避免全量扫描 SDK。workspace root 不受此限制，始终索引源码。
- include 闭包缓存 `fileID -> {fileID -> distance, firstHop}`（BFS，环安全，深度限制）。
- 头文件在包含它的 TU 上下文中取宏环境；`extern "C"`/`#ifdef __cplusplus` 分支按 guard 处理。
- 二期可参考 CodeAtlas：库 root 支持 `scan:false`（不预先索引，仅按 include 按需解析）和受限深度的 include 闭包；一期先保持显式 root 配置。

---

## 6. 索引与存储

### 6.1 逻辑表

| 表 | 作用 | 关键字段 |
|---|---|---|
| `meta` | schema/tool/workspace/generation | key, value |
| `files` | 文件元数据 | id, path, path_key, lang, size, mtime_ns, content_hash, flags_hash, indexed_at |
| `file_flags` | 有效 include/defines/std | file_id, source, std, args_json |
| `roots` | 配置的根（工作区/库） | id, path, kind, priority, includes, defines, headers_only |
| `scopes` | 作用域树 | id, file_id, parent_id, kind, start, end, qualified |
| `symbols` | 符号 | id, file_id, name, name_fold, qualified_name, kind, flags, scope_id, usr, type_id, ranges, def refs, signature, doc |
| `types` | 类型去重表 | id, spelling, kind, canonical, target_id, record_symbol_id |
| `macros` | 宏定义 | id, file_id, name, body, params, variadic, class, mods, guard, range |
| `guards` | 条件编译 guard 树 | id, parent_id, kind, cond_text, branch |
| `includes` | include 边 | file_id, line, raw, resolved_file_id, guard |
| `relations` | 实体关系 | src, dst, kind（base_of/out_of_line_def 等） |
| `occurrences` | 一期 use-site 导航（调用点 definition、局部 highlight）+ 二期全局 references 扩展 | file_id, file_order, span, name_id（intern 至 names，schema v3，D68）, kind, ns, args, write, guard；一期不写 symbol_id（查询时解析，D28/D66） |
| `fileSymbols`/`memberIndex`/`nameIndex` | 查询用派生索引/索引表 | 见下 |

查询索引：

- `nameIndex: (NameSpace, name_fold) -> []SymbolID`（Windows 大小写折叠）。
- `scopeDefs: ScopeID -> name -> []SymbolID`（保留声明顺序）。
- `memberIndex: record SymbolID -> []SymbolID`（字段/方法）。
- `includeClosureCache: FileID -> {FileID -> distance, firstHop}`。
- `macroEnv: FileID -> []Macro`（include 顺序/定义偏移/guard）。

详细 DDL 在实施时落到 `internal/index/sqlite/schema.sql`；本表是逻辑模型。`occurrences` 表一期写入 use-site facts（D66），全局 resolved 引用留二期扩展。

上游调研后的 schema 修正（D52/D53，`research/notes/D1-index-typeinfer.md`）：

- `names` 做字符串 intern；`nameIndex` 按 `(NameSpace, name)` 精确匹配，C/C++ 标识符大小写敏感；`name_fold` 只用于模糊搜索；Windows 折叠只用于 `path_key`。
- `files` 增加 `content_hash`、`flags_hash`、`extract_version` / `grammar_hash` / `query_hash`；启动扫描直接算内容哈希，会话内才用 mtime+size 快路径（FAT 2s 粒度/保留 mtime 会漏检）。
- `symbols` 增加 `scope_path`、`local`、`definition`、`clean`、`split_by_directive`、`type_blob`（取代/补充一期 `types` 表）；`scopes` 只持久化文件级，局部作用域随打开文件内存计算。
- `includes` 增加 `raw_norm`、`tail_key`、`angled`、`resolution`（exact/tail/unresolved/...），支持反向查找新增头文件；root 变化只重解析 include 边。
- 每文件 `ReplaceFile` 单事务同时写 files 行/facts/hash/flags/hash/generation；不拆成 `AddFile` + `SetFileHash` 两个事务。
- 一期保持 SQLite WAL + overlay + generation，不切 cinsight 列式快照、不引入 delta 第二套持久化；列式索引仅作为未来 `index.Store` 备选（切换门：实测 SQLite 查询/内存成为主要瓶颈）。
- 索引/派生缓存（include 闭包、macroEnv、reachable）必须有界并 keyed generation/内容哈希；C++ grammar 表约 10.5MB 懒加载；不把全量符号表/树常驻内存。

### 6.2 文件更新流程

1. 发现/保存文件 → 解码为 UTF-8、计算 content hash、生成 `fileID`。
2. `parse`（可配合宏 blank 修复）→ `extract` 生成 `FileFacts`。
3. 在一个 SQLite 事务中删除该文件旧符号/宏/include，写入新 facts。
4. 更新 generation，发布新快照；旧快照上的查询继续完成。
5. 头文件变化只更新头文件 facts；include 闭包/排序在查询时重新计算，不强制重解析所有 includer。
6. 打开文件编辑：overlay 中解析/抽取（防抖），查询优先 overlay；保存时写回索引。
7. 删除/重命名：级联删除文件及符号；重新扫描相关 include。

### 6.3 内存控制

- 打开文件语法树按需解析，关闭/超限时释放；不缓存关闭文件树。
- 大文件解析串行或限制并发；解析后立即提取 facts 并释放树。
- SQLite page cache 8MiB 上限，`mmap_size=0`；查询按名字走索引。
- 分析层不持有全量符号表；快照只是只读 DB 连接 + overlay + generation。
- 目标：稳态 RSS 远低于 clangd 的 1GB；暂定 100 万行代码稳态 ≤200MB，大文件瞬时峰值另测（待真实代码校准）。

---

## 7. 一期 / 二期 / 非目标

### 7.1 一期范围

| 模块 | 一期内容 |
|---|---|
| 语言 | C99/C11 + 常见 GNU/厂商扩展；C++ 基础子集（类/结构体、命名空间、引用、`auto`、方法、out-of-line 定义、`using` 别名、简单单继承成员查找；若工期紧张，单继承可优先降级到二期） |
| 解析 | 纯 Go gotreesitter（或回退 cgo）；逐文件解析；增量重解析；宏分类 + 同长度 blank 修复；guard 偏移扫描；不完整预处理 |
| 局部变量 | 作用域、声明位置、参数、类型、`auto`/`__auto_type`、初始化推导、成员访问、函数返回、cast、数组/指针、未知显式 |
| 符号 | 函数（声明/定义/static/extern/签名）、类型/成员/枚举/枚举常量/typedef/using、全局变量、对象宏、函数宏（仅索引） |
| 索引 | 每文件 facts；SQLite 持久化；增量更新；include 图；库 roots；`headers_only` 默认；后台索引；打开文件 overlay |
| 查询 | definition/implementation/declaration、hover、documentSymbol、workspaceSymbol、局部 documentHighlight、可选 typeDefinition |
| LSP | initialize/capabilities、didOpen/didChange/didClose/didSave、definition/implementation/declaration/hover/documentSymbol/workspaceSymbol/documentHighlight、取消、后台索引进度 |
| 配置 | `.lwclangd.toml`（roots/include/defines/exclude/headers_only/优先级/编码/缓存路径/`assume_undefined`）；可选 `compile_commands.json` 导入 include/defines/std |
| 平台 | Windows + Linux；`CGO_ENABLED=0` 默认；Native CI + 预编译二进制；GBK/GB18030、CRLF、UTF-16 位置、路径大小写 |
| 测试 | 单元、组件、契约、golden、fuzz、race、端到端 LSP 转录；benchmark/内存基准 |
| CLI | `lwclangd serve --stdio`（LSP）；`lwclangd index`（批量建索引/状态）；`lwclangd version`；可选 query 调试 |

### 7.2 二期及以后

- 补全、签名帮助、重命名、调用/类型层级、语义高亮、全局 references（`occurrences` 索引）、code lens、折叠/选择范围。
- 函数宏展开、`#`/`##`/`__VA_OPT__`、完整 `#if` 常量求值、include 展开预处理。
- C++：模板声明/实例化-lite、重载解析、ADL、虚函数分派、多继承、lambda 捕获、概念、模块、`constexpr`/`consteval` 求值、C++20/23 新标准特性。
- 跨仓库/远程索引、SCIP 导出、索引合并/共享、多根工作区。
- 嵌入式构建系统探测（Keil/IAR/Arm DS-5/PlatformIO/CMake/Makefile/Kconfig）和更多厂商/内核宏屏蔽表（如 `__init`、`__iomem`、`__initdata`）；一期先用 TOML + 可选 `compile_commands`，探测作为增强。**Makefile 部分已落地（D69）**：`internal/config/makefile` 纯解析包 + app 层发现与 `config.WithMakefile` 集成；Keil/IAR/CMake 等其余探测仍为二期后续。
- 非自包含头文件的合成 `-include` preamble / 按需 header scan；可选 `compile_commands.json` 自动补全/生成（clangd-mcp/Loom 思路）。
- 基于 CSR 的调用图/函数指针调用解析（Norn 思路，依赖更完整的引用索引，放在 references/调用层级阶段）。
- 列式快照 + delta + 懒引用索引（cinsight 思路）；如果 SQLite 成为性能瓶颈，作为 `index.Store` 的另一实现。
- 诊断（可选接外部编译器，避免自己误报）、格式化（可选接 clang-format）、重构、代码动作。
- 更多语言/编译器扩展、编译器 include 探测自动化、Windows 长路径/UNC 深度支持（如果一期实测有缺口）。

### 7.3 非目标（及原因）

| 非目标 | 原因 |
|---|---|
| 完整 C++ 前端（模板实例化、重载解析、ADL、概念、模块、编译期求值） | 这是 clangd/Clang 复杂度和内存的大头；用户明确可放弃；导航不需要编译级准确 |
| 完整预处理/宏展开 | 成本高、边界多；嵌入式宏密集，正确率无法保证；用分类/blank/guard 覆盖高频场景 |
| 逐文件编译数据库 | 配置痛苦的根源；只做可选 include/defines 导入 |
| 诊断 | 一期不做；二期可选择接外部编译器，避免自己误报；不是导航需求 |
| 补全/签名/重命名/语义高亮/调用层级 | 依赖更完整语义/索引，一期先保导航闭环 |
| 全局 references | 需要 occurrences 索引，增大索引和实现量；一期只做局部高亮 |
| 预编译库实现查询 | 没有源码不可能给实现；只显示声明，后续可接源码包/调试信息 |
| 格式化/重构/代码动作 | 一期不做；以后可作为外部工具集成（如 clang-format），不作为核心语义功能 |
| 基于 clangd/ccls/clice/microsoft 等完整服务器 | 重、依赖编译数据库、内存/许可证/平台不匹配；调研范围内无满足全部硬约束的非 Rust 项目 |
| 基于 Rust 项目（cpp_ls/stack-graphs/nestor 等） | 用户明确排除 Rust；只借设计 |
| 基于 GPL 的 ctags/GNU Global 代码 | 许可证不适合复制；只借解析思想/交互 |
| 基于 navc | 2019 年停止、libclang 3.6、仅 C、Unix socket、无类型推导、无 LSP；只借 USR/decl/def/use/include 思路 |
| 通用 DI 框架/事件总线/插件系统 | 增加复杂度，不解决核心问题；手工组合根足够 |
| 包级全局状态/隐式单例 | 破坏独立测试和并发确定性 |
| 把全量符号表载入内存 | 直接违反低内存目标 |
| 把局部变量写入全局索引 | 无跨文件意义，增加索引体积 |
| 让解析层/分析层做 I/O 或日志 | 破坏纯函数测试边界 |

### 7.4 暂不做、未来再考虑

以下方案**不进入当前实现计划**，仅保留设计记录，未来按需重新评估：

- **clangd 子进程精度后端（D59）**：当前暂不做。未来若需要模板/重载等编译器级精确结果，再考虑以默认关闭、进程隔离、超时/取消、崩溃隔离、结果带证据、不写索引的方式接入。设计草案见 `research/notes/A-clangd-libclang.md`。
- **与 clangd 相关的 clang AST/simplecpp 多层提取**：同样不进入当前计划；不把 Clang/LLVM 作为构建或运行依赖。
- **libclangd / libclang / 嵌入 ClangdServer**：明确不做（无稳定 libclangd、C++ ABI/LLVM 构建/平台不匹配），未来也不改变默认纯 Go 路线。

---

## 8. 现有项目调研结论

### 8.1 总体结论

- 在已核实的开源项目中，**没有非 Rust 项目能同时满足**：Windows + Linux、无 `compile_commands`、C + 基础 C++、局部变量类型推导、函数实现/库源码查询、低内存、宽松许可、活跃维护。
- **最接近的整体参考是 Norn**（Rust，Apache-2.0，11 stars，2026-12-14）：tree-sitter、C/C++、嵌入式构建系统自动探测（Keil/IAR/Arm DS-5/PlatformIO/CMake/Makefile/Kconfig）、活动 `#if`、宏屏蔽、每文件 facts + 内容哈希、CSR 调用图、宏/函数指针调用解析；公开 benchmark 为 Redis 151MB/0.33s、STM32F4 HAL 467MB。它不是 Go，也不是编译级 C++，但架构最值得读。
- **最接近 tree-sitter 局部类型推导的是 si-lite**（TypeScript，MIT，1 star，2026-10-25）：web-tree-sitter C/C++、SQLite、depth-4 表达式类型推导、`externalPaths`；但它是 VS Code 扩展、无 LSP，规模大时内存约 450MB 常驻 / 1.1GB 峰值。
- **最接近低内存产品形态的是 CIndex**（VS Code 扩展，引擎闭源，约 0.45KB/符号、820k 符号约 315MB、跳转约 7ms；无类型推导声明）和 **CodeAtlas C++**（闭源，tree-sitter + SQLite FTS5、启发式类型收窄、`includePaths` 的 `scan:false` + 按需 include 闭包）。
- **最接近的 Go 项目仍未满足完整目标**：`ctags-lsp`（名称级 LSP，无类型推导/引用/实现）、`gtslsp`（纯 Go gotreesitter LSP 骨架，仅打开文档、启发式）、`cscope_lsp`（仅定义/引用）、以及各种 clangd 包装；没有发现维护中的独立语义 Go C/C++ LSP。
- **决策：自研轻量服务器（D45）**，采用 tree-sitter 作为解析基础；`cpp_ls`/Norn 作为架构参考（Rust，不能直接用）；`clice`/`ccls`/`clangd` 作为行为/设计参考，不作为底座。
- 可选复用：`odvcencio/gotreesitter` 或 `tree-sitter/go-tree-sitter`（MIT）；`scip-code/scip`（Apache-2.0，索引 schema/未来导出）；其他全部只借思想。

### 8.2 候选项目核实

| 项目 | 语言/许可 | 状态/规模 | 结论 |
|---|---|---|---|
| `chouzz/tscpp-lsp` | 未知 | GitHub 404；owner 公开仓库中不存在；仅残留搜索摘要 | **不可用**；从候选中删除 |
| `humphrey0925/norn` | Rust / Apache-2.0 | 活跃；11 stars；2026-12-14；tree-sitter；自动探测 Keil/IAR/Arm DS-5/PlatformIO/CMake/Makefile/Kconfig；活动 `#if`、宏屏蔽、每文件 facts、CSR 调用图；LSP/CLI/MCP；公开 benchmark Redis 151MB/0.33s、STM32F4 HAL 467MB | 最接近整体参考；Rust/非编译级，只借设计 |
| `AveryNNN/si-lite` | TypeScript / MIT | 1 star；2026-10-25；web-tree-sitter C/C++ + SQLite；depth-4 表达式类型推导、`externalPaths`；VS Code only、无 LSP；135k 符号约 450MB 常驻/1.1GB 峰值 | 局部类型推导参考；不采用 |
| `tuya-dengcong.vscode-cindex` | VS Code 扩展 / MIT（引擎闭源） | 活跃；Windows/Linux；无编译；0.45KB/符号、820k 符号约 315MB、跳转约 7ms；调用图/include 跳转；无类型推导声明 | 低内存产品参考；引擎不可复用 |
| `yunzib.codeatlas-cpp` | VS Code 扩展 / 无公开源码许可 | 活跃；tree-sitter + SQLite FTS5；启发式类型收窄；`includePaths` 支持 `scan:false` + 按需 include 闭包；C++20 模块/C++26 | 产品/索引策略参考；不采用代码 |
| `izhongbei/cinsight` | TypeScript / MIT | 1 star；2026-11-25；自定义单遍解析器（非 tree-sitter）；列式快照 + delta + 懒引用索引；无类型推导；6.8k 文件约 84MB 常驻/544MB 峰值 | **索引格式参考**（列式/增量/懒引用）；不采用解析器 |
| `davidwalter0/lspbridge`（gtslsp） | Go / MIT | 0 star；2026-10-29；纯 Go `gotreesitter` LSP 骨架；仅打开文档、名称匹配；无工作区索引/类型推导 | Go LSP 工程参考；可看文档状态/能力声明，不能作为语义底座 |
| `dhananjaylatkar/cscope_lsp` / `yowu/ctags_ls` | Go MIT / Rust MIT | cscope_lsp 9 stars；ctags_ls 4 stars；分别基于 cscope/readtags；定义/引用或声明/实现，无类型推导 | 传统标签工具包装；不采用为核心 |
| `tree-sitter-perl/perl-lsp`（C++ beta） | Rust / MIT | 35 stars；2026-12-21；tree-sitter；模板实例化、部分特化、out-of-line 定义、跨 TU 引用；fmt 80 文件 4.2s/0.5GB，Godot 7k 文件 4 分钟未完成/约 2GB | 树-sitter C++ 类型推导实验参考；规模/内存警示 |
| `Benjamin-Davies/nestor` / `shpeckman/treesitter-lsp` | Rust GPL-2.0 / Crystal MIT | nestor C-only、无类型分析；treesitter-lsp 已归档并迁移到 `asekii-org/treesitter`，通用 query 驱动、无类型推导 | 仅作 scope/query 设计参考；不采用代码 |
| `DeusData/codebase-memory-mcp` | C / MIT（旧版有 Go） | 活跃；165 个 tree-sitter 语法、图索引、C/C++ 宏/typedef/头文件关联/auto/方法解析；MCP/CLI 非 LSP；Redis 约 1GB 峰值；旧 Go v0.3.4 有 `internal/pipeline/typeinfer_dynamic.go` | 类型解析/Go 旧实现参考；偏重，不采用 |
| `CppCXY/cpp_ls` | Rust / MIT | 活跃；8 stars；约 37 万行 Rust；完整 parser/preprocessor/semantic/LSP | 功能最接近，但 Rust 排除；**架构参考**（每文件 facts、guard、include fuzzy、`[[library]]`、`Known::Yes/No/Unknown`、`cpp_inspect`） |
| `clice-io/clice` | C++ / Apache-2.0 | 活跃；约 2165 stars；基于 Clang/LLVM；依赖 `compile_commands.json`；工作进程隔离/header context | 不是轻量/少配置；**设计参考**（header 上下文、worker 隔离、内存感知调度） |
| `MaskRay/ccls` | C++ / Apache-2.0 | 成熟；约 4103 stars；2018 README 自述空闲约 180MiB、LLVM 侧约 1.8GiB | 重、依赖编译数据库；不采用 |
| `clangd` | C++ / Apache-2.0 | 成熟；重；依赖编译参数/后台索引 | 不采用（用户痛点） |
| `microsoft/cpp-language-server` | 二进制/EULA；仓库 MIT | 预览；依赖 Copilot + `compile_commands.json`；无 implementation provider | 不采用（EULA/配置/预览） |
| `sourcegraph/scip-clang` | C++ / Apache-2.0 | 活跃；Linux/macOS；`compile_commands.json`；约 2GB RAM/core；索引器非 LSP | 不采用；SCIP schema 可参考 |
| Universal Ctags | C / GPL-2.0 | 活跃；tags 索引；无类型推导；有限引用 | 不采用代码；**解析技巧参考**（单遍 tokenizer/scope stack、for/while 内局部变量、尾置返回类型） |
| GNU Global | C / GPL-3.0+ | 活跃；C++ parser 已弃用；`GTAGSLIBPATH`；POSIX 官方，Windows 第三方 | 不采用代码；可作为基线对比 |
| `cscope` | C / BSD-3 风格 | 基本 C；维护停滞 | 不采用 |
| `scip-code/scip` | Go / Apache-2.0 | 活跃；protobuf schema + Go bindings | **可选采用**：索引 schema/未来 SCIP 导出 |
| `github/stack-graphs` | Rust / 双许可 | 已归档；名字解析图模型；无 C/C++ 规则 | 只借概念模型 |
| `google/navc` | Go / Apache-2.0 | 2019 停止；libclang 3.6；仅 C；Unix socket；JSON-RPC；约 1.8k 行 | **不可用/不基于**；借 USR/decl/def/use/include 思路 |
| `zchee/clang-server` | Go / BSD-3 | 2017 停止；libclang AST index server；msgpack-rpc | 不采用 |
| `netmute/ctags-lsp` | Go / MIT | 活跃；约 150 stars；universal-ctags 后端；无类型推导；提供 completion/definition/symbols | 不满足语义需求；可参考 Go LSP 工程/安装分发 |
| `Taka-S-dev/grepnavi` | Go / MIT | 活跃；GNU Global/ctags/ripgrep；实验性 LSP；支持 Windows 打包/编码处理 | 无类型推导；参考大 C 代码阅读/索引/编码/win 分发 |
| `LukasParke/gossip` | Go / README 声明 MIT（仓库许可证元数据未确认） | 0 stars；Go LSP 框架，带 tree-sitter 集成、LSP 3.18 类型、TOML/fsnotify | 许可证需核实，不要直接复制代码；可看 LSP 工程思路 |
| `mcppls` | 包装 clangd | C++20/23 modules，固定 clangd payload | 不是轻量独立实现；不采用 |
| `gopls` | Go / BSD-3 | 官方 Go LSP | 内部包不可 import；架构/LSP 工程参考 |
| `rust-analyzer` | Rust / MIT/Apache | 成熟 | 只借按需查询/取消/增量思想 |

> 截至本文档更新时，两项补充调研（Go 项目穷举、更广的轻量 C/C++ 导航工具盘点）均已完成并写入本节。如果后续发现满足硬约束的新项目，更新本节；在未出现满足全部约束的非 Rust 方案前，D45 不变。

### 8.2.1 Go 项目穷举结果

**结论：没有成熟、纯 Go、类型感知的 C/C++ 语言服务器。** 具备较完整 C/C++ LSP 功能的 Go 项目要么包装 clangd（`poly-lsp-mcp`、`omni_lsp`、`arduino-language-server`、`clangd-mcp`、`ccq`），要么用 ctags/gtags/cscope/ripgrep（`grepnavi`、`ctags-lsp`、`cscope_lsp`）。纯 Go 解析已可用于语法/索引（`gotreesitter` + `canopy`），但没有编译器级类型推导、重载解析或补全。

| 项目 | 语言/许可/状态 | 做法 | 结论 |
|---|---|---|---|
| `Taka-S-dev/grepnavi` | Go / MIT / 0 stars / 2026-11-28 | 手写 LSP；GNU Global → ctags → ripgrep 回退；有 definition/typeDefinition/implementation/references/highlight/hover/signatureHelp/callHierarchy/completion/symbols/folding/semanticTokens/codeLens；无 rename/诊断；无 `compile_commands`；Win/macOS/Linux | 最完整的无 clangd Go LSP 表面；语义仍基于标签/搜索，**无类型推导**；新项目，参考 LSP 工程/回退链 |
| `IodeSystems/poly-lsp-mcp` | Go / MIT / 1 star / 2026-12-17 | 多语言 LSP+MCP；C/C++ 子进程 clangd + tree-sitter 节点模型/索引；纯 Go `gotreesitter` 回退或 cgo `smacker`；索引级 refs/rename；Linux/macOS 预编译 | 新项目（2026-07）、Windows 未文档化；**完整 LSP 架构参考**（clangd→tree-sitter 降级、索引级引用） |
| `loopgad/omni_lsp` | Go / MIT / 0 stars / 2026-11-05 | Go LSP 3.17 平台；clangd 嵌套 LSP 桥；持久索引；SCIP 导入/导出；MCP/HTTP；证据标签；RC v0.2.0；rename 需 `compile_commands` | 嵌套 LSP + SCIP + 证据跟踪的设计参考；不直接采用 |
| `FLo481/clangd-mcp` | Go / MIT / 0 stars / 2026-12-07 | Go 驱动 clangd daemon；内存 `-include` preamble；virtual override/类层级/调用树/hover；Linux/WSL；clangd 17+ + `compile_commands`；MCP/CLI 非 LSP | 最丰富的 clangd 集成技巧；参考 header preamble/虚函数分派，不采用（依赖 clangd） |
| `swchen44/ccq` | Go / MIT / 1 star / 2026-07-04 | 纯 Go clangd CLI + 持久索引 DB + 函数指针 dispatch 启发式；def/refs/callers/callees/impact/rename；Win/macOS/Linux；clangd + 编译数据库；CLI/MCP | 函数指针/持久索引参考；依赖 clangd，不采用为语义核心 |
| `zzet/gortex` | Go / Apache-2.0 / 3027 stars / 2026-12-22 | tree-sitter 提取 + C/C++ 作用域解析（static/extern、namespace/ADL）+ 可选 clangd 增强；MCP/CLI；SQLite；CGO；无 LSP | 大型活跃 Go 图索引器；**证据分层**（lsp_resolved/ast_resolved/ast_inferred/text_matched）参考；不采用为 LSP |
| `ByteRay-AI/Loom` | Go / Apache-2.0 / 0 stars / 2026-07-28 | tree-sitter + 可选 clang `-ast-dump=json` + simplecpp + clangd；SQLite；defs/refs/call graph/locals | 多层提取/容错解析蓝图；新项目，参考 |
| `dokimasia/techne` | Go / MIT / 3 stars / 2026-12-21 | tree-sitter + LSP；**仅 C（非 C++）**；证据/置信度标签、fail-closed rename；MCP | 证据/保真度和安全重构设计参考；C-only，不采用 |
| `arduino/arduino-language-server` | Go / AGPL-3.0 / 206 stars / 2026-11-16 | Go LSP 包装 clangd + Arduino CLI；生产验证 | clangd 包装工程参考；AGPL/Arduino 专用，不采用 |

其他 Go 发现：

- `odvcencio/canopy`（MIT，20 stars）构建在纯 Go `gotreesitter` 上，做结构选择/引用/调用图/作用域；可参考纯 Go 索引实现。
- `mvp-joe/canopy`（Apache-2.0，0 stars）tree-sitter + Risor 脚本 + SQLite，incremental reindex；与 `odvcencio/canopy` 同名，注意区分。
- `SimplyLiz/ckb`（116 stars，NOASSERTION）SCIP/LSP 后端，C++ 为 Tier 3；许可证需审查。
- `danilrwx/scip-tags`（Apache-2.0）把 SCIP（含 `scip-clang`）转 ctags tags；`sourcegraph/scip-clang` + `scip-code/scip` + `uber/scip-lsp` 可作为离线精确索引路径（需要 `compile_commands`）。
- 纯 Go C 解析器：`modernc.org/cc`（C99，C only）、`EngineeringSoftware/gocgo`（ANTLR C only）、`dxkite/go-c`（无类型检查/无许可）等，**都不是 C++ 解决方案**；`mdaashir/GOmpiler` 只是玩具 C++ 子集编译器。
- 纯 Go tree-sitter 运行时：`odvcencio/gotreesitter` 仍是首选；`xo/transit`、`dcosson/treesitter-go` 太新/生态小；`malivvan` WASM 预发布；`alexaandru` 已归档。
- LSP 库：`go.lsp.dev/protocol` + `jsonrpc2` 仍是首选；`tliron/glsp`（289 stars）、`owenrumney/go-lsp`（201 stars）可作为备选，但当前无换选理由。
- `sourcegraph/go-lsp`、`sourcegraph/lsp-adapter`、`sourcegraph/lsif-*`、`sourcegraph/doctree` 已归档；`google/navc` 已归档；`zchee/clang-server` 2017 年后休眠。

### 8.3 navc 专项结论

`google/navc`（Go，Apache-2.0，约 1.8k 行，最后提交 2019-03-30）是 libclang 3.6 的 C 语言守护进程，不是 LSP，也不是可 import 的库：

- 接口：Unix domain socket `.navc.sock` + JSON-RPC 1.0；`SymbolLocReq{File, Line, Col}`；`RequestHandler.GetSymbolDecls`、`GetSymbolUses`、`GetSymbolDef`。
- 实现：`package main`，依赖 `github.com/go-clang/v3.6/clang`、`gopkg.in/fsnotify.v1`、gob 序列化、`compile_commands.json`；仅 C；没有 hover/类型推导；Linux/macOS 的 Unix socket；内部位置用 `int16`。
- 结论：不能作为库或 fork 底座；其 `libclang` + 编译数据库 + TU 级索引正是我们要避开的路线。可借：USR 稳定符号 ID、声明/定义/使用分离、include 反向依赖、每文件持久化+懒加载缓存、位置查询 API 形状。

### 8.4 可借鉴的具体设计

- **cpp_ls**：
  - 每文件只存 facts，不存跨文件结论；文件修改只失效本文件。
  - guard/条件编译按偏移一次性扫描；`#if` 不猜。
  - include 先精确路径，再做组件级 tail fallback，拒绝裸名字。
  - `[[library]]` 默认 `headers_only=true`，源码索引 opt-in。
  - header 在包含它的 TU 上下文分析。
  - `Known::Yes/No/Unknown(reason)` 三态；`cpp_inspect` 独立 JSON 查询；内存报告。
- **Norn**：
  - 嵌入式构建系统自动探测（Keil/IAR/Arm DS-5/PlatformIO/CMake/Makefile/Kconfig），减少手工配置；
  - 活动 `#if` 评估 + 宏屏蔽（如内核 `__init`/`__iomem`）；
  - 每文件 facts + 内容哈希 + 懒链接，CSR 调用图；
  - 通过宏/函数指针解析调用关系（二期调用图/引用阶段的参考）；
  - 公开 benchmark 证明 tree-sitter 路线可以做到百 MB 级；但它是 Rust，只借架构。
- **si-lite**：
  - depth-4 表达式类型推导：local/param → global → field → call return → cast → `this`，有界深度，歧义返回候选；
  - `externalPaths` 显式配置 SDK/HAL 头文件；
  - 类型推导结果作为候选而非编译器结论。
- **cinsight**：
  - 列式快照 + delta + 懒引用索引；每文件 identifier hash 用于引用候选过滤；
  - 如果 SQLite/内存成为瓶颈，可作为 `index.Store` 的另一实现或优化方向。
- **CodeAtlas C++**：
  - `includePaths` 支持 `scan:false` 条目 + 按需 include 闭包（默认 2 层），适合 SDK/HAL/系统头文件：不预索引海量系统代码，但能按需回答；
  - 软 include 图排序，不硬删除候选；
  - 启发式类型收窄（`container_of`/`offsetof`），不是完整类型系统。
- **gtslsp/lspbridge**：
  - 纯 Go `gotreesitter` + LSP 的工程骨架，可参考文档状态、capabilities、node/query 提取；
  - 仅打开文档、名称匹配，无工作区索引/类型推导，不能直接作为语义底座。
- **codebase-memory-mcp v0.3.4（旧 Go 实现）**：
  - `internal/pipeline/typeinfer_dynamic.go` 展示了 Go 下 C/C++ `auto`/构造函数/声明类型/返回类型传播的写法，可作为类型推导实现的参考（当前项目已转为 C，不要依赖其代码）。
- **perl-lsp（C++ beta）**：
  - 树-sitter C++ 模板实例化/部分特化/out-of-line 定义的实验；规模大时内存/时间很高，只作为二期模板语义的风险参考。
- **gortex / techne（证据分层）**：
  - 每条结果标注证据等级：`lsp_resolved` > `ast_resolved` > `ast_inferred` > `text_matched`，并给出保真度/覆盖范围；
  - 写操作（rename）在覆盖不完整时拒绝，而不是冒险改错。
- **grepnavi / poly-lsp-mcp（回退链与并发约束）**：
  - GNU Global → ctags → ripgrep，或 clangd → tree-sitter 索引；降级而不是失败；
  - 限制重查询并发（如 4 个 in-flight）和请求超时（如 15s），避免慢回退阻塞 hover/补全。
- **ccq / grepnavi / clang-index-mcp（函数指针）**：
  - 函数指针 dispatch 启发式、注册行、address-taken/间接调用索引；二期调用图/引用阶段参考。
- **clangd-mcp / Loom（头文件上下文）**：
  - 非自包含头文件通过包含它的 TU 合成 `-include` preamble；可引入 `simplecpp` 级别的轻量预处理作为二期升级路径；
  - 一期仍以 include 图 + guard 为主，不引入 clangd。
- **ccq / clangd-mcp / clang-index-mcp（持久守护进程）**：
  - 暖守护进程 + 静态 DB 回退 + 原子 DB 替换；多编辑器/agent 会话共享一个进程，减少冷启动。
- **gortex / mvp-joe/canopy（增量失效）**：
  - 文件哈希/Merkle + blast-radius 重新解析；只重算受影响文件，不重解析全工作区。
- **poly-lsp-mcp（构建标签切换运行时）**：
  - 同一份代码支持纯 Go `gotreesitter` 与 cgo `smacker`/官方绑定两种构建；和我们已经决定的 `internal/parse` 回退路径一致。
- **scip-clang / scip-tags / uber/scip-lsp（离线精确索引）**：
  - 需要编译器级精确结果时，用 `scip-clang`（需要 `compile_commands`）产出 SCIP，再由 Go 工具消费；作为二期可选路径，不替代交互式导航。
- **Universal Ctags**：单遍 tokenizer + scope stack、局部变量提取、尾置返回类型等（只借思想，不复制 GPL 代码）。
- **stack-graphs**：名字解析 = 作用域/符号栈上的路径；解析与索引分离（只借模型）。
- **clice**：header 编译上下文、隔离 worker、按内存/优先级调度；说明 Clang 路线为何难轻量。
- **SCIP**：符号 moniker、occurrence roles、`is_implementation`/`is_definition`/`is_type_definition` 关系；内部索引先自研，SCIP 作为未来导出格式。
- **navc**：USR 稳定符号 ID、声明/定义/使用分离、include 反向依赖、每文件持久化+懒加载缓存、位置查询 API；不采用其 libclang/编译数据库/Unix-only 实现。

### 8.5 不采用的原因汇总

- **clangd/ccls/clice/microsoft**：依赖 Clang/LLVM 或编译数据库，内存/配置不满足；EULA/预览限制。
- **ctags/GNU Global/cscope**：无类型推导、C++ 弱、GPL 代码不能直接复制。
- **ctags_lsp/cscope_lsp/ctags_ls**：传统标签工具包装，无类型推导/有限引用；不采用为核心。
- **navc/clang-server**：停止维护、旧 libclang、平台/语言/接口不满足。
- **Norn/cpp_ls/perl-lsp/nestor/treesitter-lsp**：Rust（或 Crystal）实现，语言排除；只借设计（Norn 的嵌入式构建探测/宏屏蔽/CSR 图最值得读）。
- **si-lite**：TypeScript、VS Code only、无 LSP，规模大时内存高；只借有界类型推导设计。
- **CIndex/CodeAtlas**：引擎闭源/无公开许可证，不能复用代码；只作产品/索引策略参考。
- **gtslsp/lspbridge**：纯 Go 骨架，但仅打开文档、名称匹配，无工作区索引/类型推导，不足为核心。
- **grepnavi**：功能面最广的无 clangd Go LSP，但语义层是 GNU Global/ctags/ripgrep，无类型推导；只借 LSP 工程/回退链/并发约束。
- **poly-lsp-mcp/omni_lsp/clangd-mcp/ccq/arduino-language-server**：依赖 clangd/编译数据库；只借架构/技巧（clangd→tree-sitter 降级、header preamble、函数指针启发式），不采用为语义核心。
- **gortex/Loom/techne**：Go 但更偏索引器/MCP/CLI（techne 仅 C），不是完整 C/C++ LSP；只借证据分层、多层提取和 fail-closed 设计。
- **纯 Go C 解析器**：`modernc.org/cc`、`gocgo`、`go-c` 等 C-only 或无许可证/无类型检查，不能作为 C++ 基底。
- **codebase-memory-mcp**：MCP/CLI 非 LSP、偏重；旧 Go 类型推导代码只作参考。
- **Go 包装项目（ctags-lsp/grepnavi/clangd 包装）**：无局部类型推导/独立语义层；不满足核心需求。
- **gossip**：README 声明 MIT 但许可证元数据未确认；代码不要直接复制，可看工程思路。

---

## 9. 性能、内存、代码量与工期

### 9.1 目标（暂定，待真实代码校准）

| 指标 | 目标 |
|---|---|
| 代码规模 | 约 100 万行 C/C++ 工作区（具体规模待用户提供） |
| 稳态 RSS | 明显低于 clangd 1GB；暂定 ≤200MB（大文件解析瞬时峰值另测） |
| 查询延迟 | 局部/同文件 <50ms；跨文件 <100ms（常见请求） |
| 冷启动 | 打开文件先可用；全量后台索引秒级到分钟级（取决于规模） |
| 索引体积 | 与符号数同阶；几十万符号约几十到一两百 MB（需实测） |
| 构建 | `CGO_ENABLED=0`；Windows/Linux 单文件二进制 |

### 9.2 实测参考

- 纯 Go gotreesitter：3.7MB 文件 83.7ms 解析；cgo 绑定 386.9ms；纯 Go 峰值 RSS 约 229MB（大文件），必须控制并发/释放。
- SQLite：20 万行符号、2 万次按名查询，modernc 插入 193ms、查询 49ms、峰值 RSS 51MB；mattn 插入 181ms、查询 38ms、峰值 RSS 31MB（Linux 单机单次测量）。modernc 慢约 1.2–1.3x，但保持纯 Go。
- 代码量校准：`cpp_ls` 约 37 万行 Rust（完整 C++ 前端/模块/诊断）；`gopls` 约 12.6 万行非测试 Go；`efm-langserver` 约 3.4k 行 Go（纯包装）。我们的范围明显小于 cpp_ls。
- 第三方项目公开数据（未由我们独立复现，仅作可行性参考）：
  - Norn（Rust/tree-sitter）：Redis 约 151MB/0.33s，clangd 无编译数据库约 2.4GB/15s、有数据库约 573MB/2.71s；STM32F4 HAL 约 467MB vs clangd+build DB 约 543MB。
  - CIndex：约 0.45KB/符号，820k 符号约 315MB，跳转约 7ms（无类型推导声明）。
  - si-lite：135k 符号/2.9M 引用约 450MB 常驻 / 1.1GB 峰值（VS Code 扩展，非 LSP）。
  - cinsight：6.8k 文件/206k 符号约 84MB 常驻 / 544MB 峰值（无类型推导）。
  这些数据说明：tree-sitter 路线可以把内存压到百 MB 级，但“是否保留全局 AST/引用/类型缓存”会显著影响峰值；我们的磁盘索引 + 打开文件按需解析设计需要靠 benchmark 验证。

### 9.3 一期估算

| 阶段 | 生产代码 | 测试 | 工期（1 人） |
|---|---:|---:|---:|
| Walking skeleton（解析+抽取+SQLite+同文件定义/documentSymbol，stdio） | 4–5k 行 | — | 1.5–2 人月 |
| 一期完整（跨文件/库/增量/双平台/测试） | 8.1–11.4k 行 | 2–3k 行 | 约 4–6 人月 |
| 合计 | 10–15k 行 |  | 78–119 人日 + 集成/CI/发布 |

二期（模板/重载/宏展开/补全等）另计，且语义风险显著上升。

---

## 10. 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| gotreesitter 成熟度/API 变动 | 升级破坏、维护风险 | 锁精确版本；`internal/parse` 隔离；golden/parity 测试；保留 cgo 回退；关注 v1.0 final |
| 纯 Go 性能/RSS 不达标 | 大 TU/大仓库体验差 | 以纯 Go benchmark/MemoryReport 校准；懒解析、立即释放树、限制并发/打开文件数；必要时再评估 cgo 回退或并发限制；暂不做 cgo 性能对比（D60） |
| 纯 Go 解析内存约为 cgo 2 倍 | 大 TU 峰值高 | 懒解析、立即释放树、限制并发/打开文件数、监控 RSS；必要时对大文件走回退或降低并发 |
| clangd 精度后端（暂不做，未来再考虑） | 未来若启用，可能带来内存/配置/进程管理风险 | 当前不实施；设计记录保留：进程隔离、lazy/epoch/quarantine/timeout/cancel/idle 回收、结果不写索引、失败回退纯 Go |
| 误以为存在 libclangd/libclang 捷径 | 引入 LLVM/Clang 构建/ABI/平台风险 | D47：无稳定 libclangd；不嵌入 ClangdServer；libclang（cgo/goffi）不做默认/一期 |
| 嵌入式宏/厂商扩展 | 声明解析失败、类型错误 | 宏分类 + 同长度 blank + reparse；guard 扫描；未知显式；真实 SDK 语料测试 |
| 条件编译/重复 SDK 变体 | 同名符号多、错跳 | guard 状态排序；include 距离/root 优先级；不跨 root/guard 合并；返回候选 |
| C++ 子集边界 | 模板/重载/继承歧义 | 限制一期子集；返回多候选/unknown；不假装编译级准确 |
| 库无源码 | 无法显示实现 | 提前说明边界；只返回声明；后续源码包/调试信息 |
| modernc SQLite 较慢/二进制更大 | 性能/体积 | 基准测试；`Store` 接口可换 mattn/自定义索引；缓存参数可调 |
| Windows 路径/编码/监听 | 跨平台 bug | 纯 Go 默认；path_key 大小写折叠；GBK/GB18030 转码；CRLF/UTF-16 测试；fsnotify 非递归/溢出重扫；CI 双平台 |
| fsnotify 事件丢失/非递归 | 索引过期 | 显式 watch 每个目录；debounce；Errors 通道；溢出/启动时重扫 |
| Go 1.26 / LSP v1 依赖实验性 JSON | 版本升级风险 | 锁版本；隔离 `internal/lsp`；备选 sourcegraph/jsonrpc2 |
| 范围膨胀成“小 clangd” | 工期失控 | 本文件非目标表；PR 检查；新功能先更新决策表 |
| 估计偏差 | 工期/代码量 | 先做 walking skeleton；用真实语料和性能基准校准 |

---

## 11. 实施路线与验收

### 11.1 路线

1. **Phase 0 — walking skeleton（1.5–2 人月）**
   - `model`、`text`、`parse/gotree`、`extract`；
   - `index` 接口 + SQLite 实现；
   - 单文件：局部变量/参数、类型、同文件函数定义、hover、documentSymbol；
   - stdio LSP；`go test ./...` + golden/fuzz/race。
2. **Phase 1 — 完整导航基线**
   - `workspace` 扫描/监听/overlay/快照；
   - `indexer` 并发流水线；跨文件/库 root 索引；
   - definition/implementation/declaration、workspaceSymbol、局部 highlight；
   - `.lwclangd.toml` + 可选 `compile_commands.json` 导入；
   - Windows/Linux CI、预编译二进制、内存/性能基准；
   - 真实嵌入式语料验证。
3. **Phase 2 — 语义增强**
   - 补全/签名/重命名/全局 references/语义高亮/调用层级；
   - 函数宏展开、更完整条件编译；
   - C++ 模板/重载等按需扩展；
   - 构建系统探测、合成 `-include` preamble、函数指针调用图、列式索引备选；
   - SCIP 导出/远程索引等。
   - 注：clangd 子进程精度后端（D59）**暂不做、未来再考虑**，不属于当前二期承诺。

### 11.2 验收标准（建议）

- `CGO_ENABLED=0` 在 Linux 和 Windows 构建通过；CI 双平台测试通过。
- 代表性嵌入式仓库上：
  - 解析错误率可量化；常见厂商宏（`__IO` 等）修复有效；
  - 局部变量类型推导在测试集上达到目标命中率（目标值待真实语料确定）；
  - 同文件/跨文件/库源码函数实现定位 top-1 命中率达标；
  - hover 对 unknown 明确说明，不输出错误类型；
  - 稳态 RSS、查询延迟、冷索引时间达到目标；
  - 无全局状态/竞态：`go test -race ./...` 通过。
- 每个模块有独立测试入口；`internal/analysis` 不依赖数据库/parser，`internal/lsp` 不依赖分析引擎（用 fake 测试）。
- 无虚假声明：不支持的 C++ 特性/宏/库实现明确返回 unknown/候选/仅声明。

---

## 12. 待确认与待验证

> 2026-12-23 测试方案决策（D61–D65）已定案 LSP 行为、语义边界、解析停止/运行时、索引存储与测试/CI/语料默认项；本节只保留仍需真实语料、实机或用户材料验证的事项。

1. 用户真实代码库规模（文件数/行数）、C/C++ 比例、编译器/扩展、宏风格、SDK 头文件/源码布局、是否有 `compile_commands.json`，以及可提供的脱敏样本；真实语料接入前先用合成 fixture。
2. `gotreesitter` 在真实嵌入式语料上的解析正确性/性能/内存；`v1.0.0` final 发布时间和 API 变化。
3. Windows 原生 CI 已定使用 GitHub Actions `windows-latest`；仍需实际跑通验证（目前仅交叉编译）。
4. 两项补充调研（Go 项目穷举、轻量 C/C++ 导航工具盘点）均已完成并写入第 8 节；上游代码调研笔记在 `research/notes/`，汇总在 `research/SYNTHESIS.md`；在出现满足全部硬约束的非 Rust 方案前，D45 不变。
5. 纯 Go gotreesitter 的性能/RSS 需在合成语料上先测、真实语料后续校准；**纯 Go vs cgo 性能/内存对比暂不做**（D60），cgo 回退仅保留接口与正确性契约，不作为一期验收前置。
6. LSP 客户端实测：已定覆盖 VSCode + Neovim 在 Windows/Linux 的 initialize/definition/hover/符号/取消/大文件行为；实际客户端 smoke 仍需运行。
7. `compile_commands.json` 导入的边界：是否只取 include/defines/std，如何处理 per-file 覆盖和错误路径。
8. 是否需要一期提供编译器 include 路径探测（配置编译器命令，探测一次并缓存）——可作为可选功能，不作为必需。
9. `internal/text` 编码自动检测策略（UTF-8 BOM/有效性、GBK/GB18030 回退、配置显式指定）和 GBK 文件保存回写策略。
10. 内存/性能目标已接受暂定值（100 万行稳态 ≤200MB、查询 50–100ms、冷索引秒到分钟级）；仍需纯 Go 在合成语料和真实语料上实测校准，若更严格再评估并发限制或 cgo 回退（暂不做 cgo 性能对比）。
11. 是否一期就实现 `typeDefinition`/`documentHighlight`（成本低但非核心）；`references` 明确二期。
12. clangd 子进程精度后端（D59）**当前暂不做、未来再考虑**；相关设计草案在 `research/notes/A-clangd-libclang.md`，不进入当前实现计划。

---

## 13. 参考来源

- 上游代码调研：`research/PLAN.md`、`research/SYNTHESIS.md`、`research/notes/A..F2-*.md`、`repos/reference/<name>`（浅克隆，commit 见 PLAN/各笔记）
- tree-sitter / grammars：<https://tree-sitter.github.io/>、<https://github.com/tree-sitter/tree-sitter-c>、<https://github.com/tree-sitter/tree-sitter-cpp>
- 纯 Go 运行时：<https://github.com/odvcencio/gotreesitter>（v1.0.0-rc.4，MIT）
- 官方 Go 绑定：<https://github.com/tree-sitter/go-tree-sitter>（MIT，cgo 回退）
- SQLite：<https://pkg.go.dev/modernc.org/sqlite>（v1.64.0）、<https://github.com/mattn/go-sqlite3>（回退）
- LSP：<https://github.com/go-language-server/protocol>、<https://github.com/go-language-server/jsonrpc2>、<https://microsoft.github.io/language-server-protocol/>
- cpp_ls（Rust 参考）：<https://github.com/CppCXY/cpp_ls>、docs/cpp-support.md、docs/configuration.md、crates/cpp_code_analysis、crates/cpp_toolchain
- Norn（Rust/tree-sitter 参考）：<https://github.com/humphrey0925/norn>
- si-lite：<https://github.com/AveryNNN/si-lite>
- cinsight：<https://github.com/izhongbei/cinsight>
- CIndex：<https://marketplace.visualstudio.com/items?itemName=tuya-dengcong.vscode-cindex>
- CodeAtlas C++：<https://marketplace.visualstudio.com/items?itemName=yunzib.codeatlas-cpp>
- gtslsp/lspbridge：<https://github.com/davidwalter0/lspbridge/tree/main/gtslsp>
- perl-lsp（C++ beta 参考）：<https://github.com/tree-sitter-perl/perl-lsp>
- codebase-memory-mcp：<https://github.com/DeusData/codebase-memory-mcp>
- cscope_lsp/ctags_ls：<https://github.com/dhananjaylatkar/cscope_lsp>、<https://github.com/yowu/ctags_ls>
- clice：<https://github.com/clice-io/clice>、<https://docs.clice.io/clice/guide/what-is-clice>
- ccls：<https://github.com/MaskRay/ccls>
- Microsoft C++ LS：<https://github.com/microsoft/cpp-language-server>
- Universal Ctags C++ parser：<https://docs.ctags.io/en/stable/parser-cxx.html>
- GNU Global：<https://www.gnu.org/software/global/>
- navc：<https://github.com/google/navc>
- SCIP：<https://scip.dev/>、<https://github.com/sourcegraph/scip>
- stack-graphs：<https://github.com/github/stack-graphs>
- Go LSP 框架/包装参考：<https://github.com/LukasParke/gossip>、<https://github.com/netmute/ctags-lsp>、<https://github.com/Taka-S-dev/grepnavi>
- Go 项目穷举新增参考：<https://github.com/IodeSystems/poly-lsp-mcp>、<https://github.com/loopgad/omni_lsp>、<https://github.com/FLo481/clangd-mcp>、<https://github.com/swchen44/ccq>、<https://github.com/zzet/gortex>、<https://github.com/ByteRay-AI/Loom>、<https://github.com/dokimasia/techne>、<https://github.com/arduino/arduino-language-server>、<https://github.com/danilrwx/scip-tags>、<https://github.com/uber/scip-lsp>
- 条件编译/树差异调研脚本与证据：本次调研的临时目录（不作为交付物）；关键结论已写入第 5 节。

---

---

## 14. 上游调研落地摘要（2026-12-23）

已克隆 21 个上游仓库到 `repos/reference/`，形成 8 份调研笔记（`research/notes/`）：

| 笔记 | 主题 | 关键采纳 |
|---|---|---|
| `A-clangd-libclang.md` | clangd/libclangd/libclang | 无稳定 libclangd；默认纯 Go；不嵌入 ClangdServer/libclang；clangd 子进程精度后端**暂不做、未来再考虑**（D47/D59） |
| `B1-norn.md` | Norn | Tri/条件求值、同长度 mask、Local、MemberHint/typed、stamp+hash；构建探测二期 |
| `B2-cppls.md` | cpp_ls | FactGuard 表/单遍 sweep/条件自身偏移、Lookup 四态、include fuzzy、header context、库扫描上限、auto/new/overload 一致、Known 枚举、inspect 子集、MemoryReport |
| `C1-go-lsp.md` | grepnavi/poly-lsp/clangd-mcp | LSP 生命周期/取消/并发、Full→Incremental 降级、权威空结果、CDB 导入细节、双运行时 build tag、clangd 降级纪律 |
| `D1-index-typeinfer.md` | cinsight/si-lite | 大小写修正、raw include 边、SQLite/类型模型修正、证据两轴、有界缓存、列式索引备选 |
| `D2a-loom-techne-canopy.md` | Loom/techne/canopy | 双 grammar 损伤比较、两轴证据/fail-closed、按行作用域、未解析原因码、gotreesitter 限额/policy、单事务 |
| `E-gotreesitter.md` | gotreesitter | API/生命周期/strict/WorkLimits/grammar 表/query/tags/SHA/适配器/测试 |
| `F2-clangd-arch.md` | clangd 架构 | 三层/单线程调度/每文件串行/快照/IndexContents 位图/BackgroundQueue/配置 FileCache；拒绝 PCH/RIFF/Dex/remote/thread-local |

汇总与未决项见 `research/SYNTHESIS.md`，测试策略与具体测试内容见 `docs/TEST_STRATEGY.md`。测试专项调研笔记 T1–T5 位于 `research/notes/T*.md`，已合并到 `docs/TEST_STRATEGY.md`。C2（omni_lsp/ccq/lspbridge）与 F1（clice/ccls）子代理多次失败未单独产出；其关键内容已被 A/C1/D2a/E/F2 与早期项目盘点覆盖，本地仓库仍保留，可后续补读。

---

## 附录 A：类型声明符示例

```text
int *a[10]      => Array(Pointer(int))      // 数组，元素是指针
int (*p)[10]    => Pointer(Array(int))      // 指针，指向数组
int (*fp)(int)  => Pointer(Function(Ret=int, Params=[int]))
int *f(int)     => Function(Ret=Pointer(int))
```

算法：`t := baseType`；从最外层 declarator 节点向 identifier 走：`pointer_declarator` → `Pointer{Elem:t}`；`array_declarator` → `Array{Elem:t}`；`function_declarator` → `Function{Ret:t, Params: parseParams(node)}`；`reference_declarator` → `Reference{Elem:t}`；`parenthesized_declarator`/`init_declarator` 解包。参数声明符使用同一函数。

## 附录 B：LSP 能力清单（一期）

- `initialize`、`initialized`、`shutdown`、`exit`
- `textDocument/didOpen`、`didChange`、`didClose`、`didSave`
- `workspace/didChangeWatchedFiles`、`workspace/symbol`
- `textDocument/definition`、`declaration`、`implementation`、`hover`
- `textDocument/documentSymbol`、`documentHighlight`
- `textDocument/typeDefinition`（可选）
- `$/cancelRequest`、`window/workDoneProgress`（建索引进度）

## 附录 C：默认配置示例

```toml
assume_undefined = false       # 显式开启时 #if 未定义名按 0 处理并标 assumed

[index]
cache_dir = ""                 # 空 = 用户缓存根；见 docs/CACHE_LAYOUT_DESIGN.md
exclude = ["build", "**/generated/**", "**/.git/**"]

[[root]]
name = "workspace"
path = "."
includes = ["Core/Inc", "Drivers/**/Inc", "Middlewares/**/Inc"]
defines = ["USE_HAL_DRIVER"]
headers_only = false           # workspace 始终索引源码
priority = 1

[[root]]
name = "cmsis-f4"
path = "C:/STM32Cube/Repository/STM32Cube_FW_F4_V1.28.0/Drivers/CMSIS"
includes = ["Device/ST/STM32F4xx/Include", "Include"]
defines = ["STM32F407xx"]
headers_only = true
priority = 10

[workspace]
header_language = "auto"      # auto | c | cpp
encoding = "auto"             # auto | utf-8 | gbk | gb18030
memory_limit_mb = 200         # 暂定，待确认
```

---

*本文件是动态文档：每次功能取舍、技术选型或验证结果变化，先更新第 2 节决策总表和第 7 节范围表，再实施。*
