# A：clangd / libclangd / libclang 可行性边界（workstream A）

- 日期：2026-12-23
- 基线：`docs/IMPLEMENTATION_MAP.md`（D01–D46）、`research/PLAN.md` 工作流 A
- 输入仓库（浅克隆，未修改）：
  - `llvm-project-clangd` `785696b`（sparse：`clang-tools-extra/clangd`、`clang-tools-extra/docs/clangd`）
  - `clangd-clangd` `d50e969`、`pekim-clang` `98e1d29`、`ccls` `626805a`、`clice` `9f4bb39`
  - `clangd-mcp` `360b8fb`、`poly-lsp-mcp` `ebc933f`、`omni_lsp` `6283713`、`ccq` `3bb97cb`
- 一句话结论：**不存在官方/稳定/可安装的 libclangd；默认路径不依赖任何 Clang。若做可选精度后端，只采用“clangd 子进程 + 最小 LSP client”，默认关闭、惰性启动、超时回退、结果带证据标签；不嵌入 ClangdServer，不引入 libclang（cgo 或 goffi）。**
- **项目决策更新（2026-12-23）**：clangd 子进程精度后端当前**暂不做、未来再考虑**（见 `docs/IMPLEMENTATION_MAP.md` D47/D59 与 7.4）；本报告作为未来设计记录保留，不进入当前实现计划。

---

## 0. 结论速览

| 问题 | 结论 |
|---|---|
| 有官方 libclangd 吗？ | **没有**。没有任何 `libclangd.so/.dll` 目标、C API、头文件安装规则或稳定 ABI；`clangDaemon`/`clangdSupport` 是 LLVM 构建树内部的 `STATIC` 库；`ClangdServer` 的“可嵌入”仅是 C++ 源码级说法，头文件明确写 API 不稳定。 |
| Go 项目最现实的 Clang 集成 | **（a）clangd 子进程 + LSP client**，研究上可作为可选精度后端，但**项目决策（2026-12-23）为暂不做、未来再考虑**；**（e）不依赖 Clang** 是当前唯一基线。 |
| 值得委托给 Clang 的 | 精确 hover/类型（`auto`、宏展开、脱糖类型）、重载/模板选择、非自包含头文件的 header context、虚函数 override/继承实现、跨文件精确索引；诊断仅可选、不作为核心。 |
| 绝不能依赖 Clang 的 | 默认配置、启动时间/内存、`CGO_ENABLED=0` 跨平台构建、GBK/GB18030 编码、无 `compile_commands.json` 的基线导航、厂商宏密集代码、函数指针 dispatch、索引与局部符号基线。 |
| 是否做 opt-in 精度后端？ | 研究建议为二期可选；**项目决策（2026-12-23）为暂不做、未来再考虑**。设计保留：纯 Go LSP client、子进程隔离、有界超时/缓存、结果标注 `evidence=clangd`、永不写入索引 facts，失败一律回退纯 Go。 |
| 许可 | LLVM/clangd 为 Apache-2.0 WITH LLVM-exception；ccls/clice 为 Apache-2.0；clangd-mcp/poly-lsp-mcp/omni_lsp/ccq/pekim-clang 均为 MIT。全部可安全借鉴；不复制代码。 |

---

## 1. 是否存在官方/稳定/可安装的 libclangd

### 1.1 CMake 目标与核心类

| 名称 | 实际是什么 | 位置 / 依据 |
|---|---|---|
| `clangDaemon` | `STATIC` 库，把 clangd 的 server、LSP 适配、index、refactor 核心（`Rename`/`Tweak`/`InsertionPoint`）等源码打进一个静态库（具体 tweaks 另在 `clangDaemonTweaks` OBJECT 库，链接进 clangd 工具）。依赖全部 `PRIVATE` 链接 Clang 组件、`clangTidy`、`clangIncludeCleaner`、`clangdSupport`；`CLANGD_TIDY_CHECKS` 可关掉 clang-tidy 以减少依赖 | `clang-tools-extra/clangd/CMakeLists.txt` 的 `add_clang_library(clangDaemon STATIC ...)` 与 `clang_target_link_libraries` / `target_link_libraries`；`refactor/tweaks/CMakeLists.txt` |
| `clangdSupport` | `STATIC` 库，低层基础设施：`Cancellation`、`Context`、`Threading`、`ThreadsafeFS`、`Trace`、`Path`、`Lex`、`Markup`、`FileCache`、`MemoryTree`、`Shutdown` 等；依赖 LLVM Support 与 `clangBasic`/`clangLex` | `clang-tools-extra/clangd/support/CMakeLists.txt` 的 `add_clang_library(clangdSupport STATIC ...)` |
| `clangdIndex` | **本 checkout 中不存在这个 CMake 目标**。clangd 的索引是 `clang-tools-extra/clangd/index/` 下的源码，直接编进 `clangDaemon`：`SymbolIndex` 接口、`MemIndex`、`FileIndex`、`BackgroundIndex`、`BackgroundIndexStorage`、`SymbolCollector`、`Serialization`、`dex/*`。若指 `clangIndex`，那是 Clang 自己的静态库（`clang::index`，libclang C API 依赖它） | `clang-tools-extra/clangd/index/Index.h` 的 `class SymbolIndex`；`index/Serialization.h` 的 `readIndexFile` / `loadIndex`；全仓 grep 无 `clangdIndex` 目标 |
| `clangd-indexer` | 独立可执行文件，读 `compile_commands.json` 生成序列化索引（默认 binary RIFF，`--format=yaml` 可读），供 `clangd` 的 external index 使用 | `clang-tools-extra/clangd/indexer/CMakeLists.txt`；`indexer/IndexerMain.cpp` 的 `Format` 选项与用法示例 `clangd-indexer --executor=all-TUs compile_commands.json > clangd.dex` |
| `ClangdServer` | C++ 类，clangd 的功能核心：文档管理、AST/preambles、hover/definition/implementation/references/completion/rename 等；构造参数是 `const GlobalCompilationDatabase&`、`const ThreadsafeFS&`、`Options`、`Callbacks*` | `clang-tools-extra/clangd/ClangdServer.h` |
| `ClangdLSPServer` | C++ 类，把 `ClangdServer` 暴露成 LSP：`Transport` + JSON-RPC 分发、能力协商、配置、诊断推送；`run()` 跑消息循环。clangd 可执行文件就是 `newJSONTransport(stdin, stdout)` + `ClangdLSPServer` | `ClangdLSPServer.h`；`tool/ClangdMain.cpp` 的 `ClangdLSPServer LSPServer(*TransportLayer, TFS, std::move(Opts))` |

补充：

- `tool/CMakeLists.txt` 里还有 `clangdMain`（`STATIC`）和 `add_clang_tool(clangd ...)`；后者是唯一被官方发布/安装的入口。
- `clangd` 的官方做法就是“进程 + LSP over stdio”；`clangd-clangd/releases.md` 说明发布物只有 `clangd` 可执行文件 + 内建头文件，分别构建于 mac/Windows/Linux，**没有库**。
- `index/remote/` 的 gRPC remote index 默认关闭（`CLANGD_ENABLE_REMOTE OFF`），XPC 传输默认只在 Darwin 开启（`CLANGD_BUILD_XPC`）；都不能当作跨平台库。

### 1.2 “ClangdServer may also be embedded directly” 的真实含义

`ClangdServer.h` 头部注释：

> The primary client is ClangdLSPServer ... ClangdServer may also be embedded directly, though its API is not stable over time.
> ClangdServer should be used from a single thread. Many potentially-slow operations have asynchronous APIs and deliver their results on another thread. Such operations support cancellation...

含义是：**你可以在一个 C++ 程序里静态链接 `clangDaemon`，自己实现/提供 `GlobalCompilationDatabase`、`ThreadsafeFS`、`ClangdServer::Callbacks`，在主线程调用 `ClangdServer` 的异步方法并在回调里拿 `clangd::` 的 C++ 类型结果**。它是“源码级可嵌入”，不是“二进制库”。

| 维度 | 事实 |
|---|---|
| 构建依赖 | 必须构建 LLVM + Clang + clang-tools-extra 源码。`clangDaemon` 的依赖见 `clang-tools-extra/clangd/CMakeLists.txt`：LLVM `Support`、`AllTargetsInfos`、`FrontendOpenMP`、`Option`、`TargetParser`；Clang `AST`、`ASTMatchers`、`Basic`、`DependencyScanning`、`Driver`、`Edit`、`Options`、`Format`、`Frontend`、`Index`、`Lex`、`Sema`、`Serialization`、`Tooling`、`ToolingCore`、`ToolingInclusions`、`ToolingInclusionsStdlib`、`ToolingSyntax`、`UnifiedSymbolResolution`；`clangIncludeCleaner`、`clangTidy`、`clangTidyUtils`、`clangdSupport`；以及生成的 `CompletionModel.cpp`（decision forest）、`Features.inc`、TableGen 产物。可用 `CLANGD_TIDY_CHECKS=OFF`、`CLANGD_DECISION_FOREST=OFF` 减依赖，但仍是完整 Clang 前端 |
| ABI | 纯 C++ ABI，无任何稳定性保证。必须与 LLVM/Clang 的精确版本、编译器、C++ 标准库、RTTI/异常设置、`LLVM_ENABLE_ABI_BREAKING_CHECKS` 等一致。`ccls` 的 `CMakeLists.txt` 记录过真实坑：releases.llvm.org 的库用 `-fno-rtti` 编译，RTTI 不匹配会让 libstdc++ 的 `std::make_shared` 返回 `nullptr`。跨 LLVM 版本升级需要重新编译整个调用方 |
| 安装/导出 | 没有共享库目标，没有 `pkg-config`，没有 C API。`clangd/CMakeLists.txt` 没有任何头文件安装规则；`add_clang_library` 只是 `llvm_add_library` 的包装。实测本机 LLVM 23.1.7：`/usr/lib/cmake/clang/ClangTargets.cmake` 只导入 `clangd` 可执行文件和 `libclang`，没有 `clangDaemon`/`clangdSupport`；`/usr/lib` 下不存在 `libclangd*`/`libclangDaemon*`；`/usr/include` 下没有 clangd 头文件。即使完整源码构建时静态库被 install，消费者仍需自己凑齐并正确排序所有传递依赖 |
| 许可证 | LLVM `LICENSE.TXT`：Apache-2.0 WITH LLVM-exception（另有 legacy NCSA 文本）。链接/再分发允许；例外条款对目标码嵌入放宽了 Apache §4(a)(b)(d)，但源码分发仍保留版权/许可声明义务；第三方组件另有许可 |
| 体积 | 本机 clangd 23.1.7（Linux x86_64）：`/usr/bin/clangd` 15 MB（动态链接 `libclang-cpp.so.23.1` 65 MB、`libLLVM.so.23.1` 151 MB）；`libclang.so.23.1.7` 39 MB。静态嵌入后是几十 MB 起、构建时间以小时计；发布物还要携带资源头文件 |
| 线程/内存 | `ClangdServer` 自己起 worker 线程（`Options::AsyncThreadsCount` 默认 `getDefaultAsyncThreadsCount()` = 硬件并发）；`ASTRetentionPolicy` 默认保留 3 个 AST；嵌入时 `Options::StorePreamblesInMemory` 默认 `true`（而 clangd 可执行文件默认 `--pch-storage=disk`）；`BackgroundIndex` 默认关、但开启后是常驻后台线程 + 磁盘索引。崩溃/泄漏与宿主同生命周期，不能隔离 |
| 对 Go 的意义 | 需要写 C++ shim 暴露 C ABI，再用 cgo 链接；破坏 `CGO_ENABLED=0` 与交叉编译。Windows 上 cgo 用 MinGW GCC，而官方 LLVM/Clang 是 MSVC 构建，C++ ABI（名字修饰、STL 布局、异常）不兼容，无法直接链接；要用 MSVC 编译 DLL 再经 cgo/FFI 装载，复杂度和分发体积都不可接受 |

结论：**“embeddable” 只对“愿意把 LLVM/Clang 当构建依赖的 C++ 项目”成立；对 lwclangd 的 Go + 纯 Go 默认 + Windows/Linux 分发约束不成立。Reject。**

### 1.3 ClangdLSPServer

- 继承 `ClangdServer::Callbacks`，自己的 `Options` 扩展 `ClangdServer::Options`：`ConfigProvider`、`UseDirBasedCDB`、`Encoding`、`MemoryCleanup`、`CodeComplete`、`Rename`、`TweakFilter` 等。
- 构造函数接收 `Transport&`、`ThreadsafeFS&`、`Options&&`；`run()` 只能调用一次，返回是否收到 `shutdown` → `exit`。
- `Transport` 是抽象接口（`Transport.h`）；`ClangdMain.cpp` 用 `newJSONTransport(stdin, stdout, ...)`；这正说明官方集成方式是 **stdio LSP 进程**，不是链接库。

### 1.4 本机实测（用于量化“为什么不能默认用”）

环境：Linux x86_64，系统 `clangd 23.1.7`（`--version` 输出 `Features: linux`）。

- 临时 2 文件 C 工程（含 1 个头文件、`compile_commands.json`），通过 stdio 做 `initialize` / `initialized` / `didOpen`，读 `/proc/<pid>/status`：
  - `initialize` 后空闲：`VmRSS ≈ 50 MB`（`VmHWM 50,004 kB`）
  - `didOpen` + `--background-index` 后：`VmRSS ≈ 93 MB`（`VmHWM 93,908 kB`）
  - 这只是玩具工程的下界；真实工程还会叠加索引、preamble、AST 保留（默认 3 个）和并发 worker。
- 无 `compile_commands.json` 的可用性：clangd 有 `getFallbackCommand`（`GlobalCompilationDatabase.cpp`，实际命令约 `clang <file>`，`.h` 会加 `-xobjective-c++-header`），也会读 `compile_flags.txt`，并用 `inferMissingCompileCommands` 为 CDB 未覆盖的文件推断命令。所以 clangd **能**在没有编译数据库时工作，但准确度取决于是否有正确 `-I/-D`。
- 验证了“不写工程目录也能喂 flags”：`initialize` 的 `initializationOptions` 支持 `compilationDatabasePath` 与 `fallbackFlags`（`Protocol.h` 的 `InitializationOptions`）。把 `compilationDatabasePath` 指向一个只含 `compile_commands.json: []` 的缓存目录并传 `fallbackFlags: ["-DMYFLAG=1"]`，`#ifdef MYFLAG` 里的符号在 `documentSymbol` 中可见（实测通过）。这对 lwclangd 的可选模式很关键。

---

## 2. Go 项目的五种集成方式

### 2.1 对比表

| 方案 | 精确入口/API | 构建要求 | Windows / Linux | 内存 / 延迟 | `compile_commands.json` | 分发 / 体积 | 维护风险 | 结论 |
|---|---|---|---|---|---|---|---|---|
| (a) clangd 子进程 + LSP client | `exec.Command("clangd", ...)`；stdio JSON-RPC；LSP 方法见 2.2 | 无（运行时外部二进制） | 官方发布覆盖 Windows/Linux/macOS；本机 Linux 23.1.7 可用 | 进程隔离；实测最小 50→93 MB；冷启动 + preamble/index 延迟；可 kill 回收 | 不强制；fallback/`compile_flags.txt`/我们喂 `fallbackFlags` + per-file 覆盖 | lwclangd 不膨胀；用户自备 clangd | 中：版本/扩展/进程监督 | **Adopt（研究建议；项目暂不做）** |
| (b) cgo 嵌入 `ClangdServer` | `ClangdServer`、`ClangdLSPServer`、`GlobalCompilationDatabase`、`ThreadsafeFS`、`Callbacks` | 完整 LLVM+Clang+clang-tools-extra 源码构建 + C++ shim + cgo；Windows 还有 MSVC/MinGW ABI 问题 | Linux 可行但重；Windows 基本不可行 | 与宿主同进程；线程/内存不可隔离；崩溃拖垮 lwclangd | 自己实现 CDB 或 `DirectoryBasedGlobalCompilationDatabase` | 几十~几百 MB；构建数小时 | 高：无稳定 API/ABI，升级即重编 | **Reject** |
| (c) libclang via cgo | `clang_parseTranslationUnit2`、`clang_getCursor*`、`clang_getCursorType`、`clang_getTypeSpelling`、`clang_getCursorDefinition`、`clang_getCursorReferenced`、`clang_getCursorUSR`、`clang_visitChildren`、`clang_getDiagnostic*` 等 | cgo + C 工具链 + libclang 头/库（Windows 需 libclang.dll/lib） | C API 跨平台稳定（`CINDEX_VERSION_MAJOR 0`）；但破坏 `CGO_ENABLED=0` 与交叉编译 | 每个 TU 一个 AST，常驻直到 dispose；无持久索引；大 TU 内存高 | 需要自己给 args（可用 `CXCompilationDatabase` 读 CDB） | 运行时需 39 MB libclang 库（头文件仅构建时需要） | 中高：版本/分发/内存 | **Reject（默认与一期）** |
| (d) libclang via `pekim/clang`（goffi，无 cgo） | `clang.Init`、`CreateIndex`、`ParseTranslationUnit2`、`TranslationUnitCursor().VisitChildren(MakeChildVisitor(...))`、`Cursor.Type().Spelling()`、`Cursor.Definition()`、`Cursor.Referenced()`、`Cursor.USR()`、`Cursor.SemanticParent()`、`Type.Declaration()`、`Type.PointeeType()`、`Type.ResultType()`、`Cursor.IsDynamicCall()` 等 | 纯 Go（Go 1.26）+ 运行时动态加载 libclang；依赖 `goffi v0.6.8` | **仅 Linux/macOS amd64**：README 明确“只支持 amd64”，`internal/lib/goffi.go` 对非 darwin/linux 返回错误（Windows 直接不支持） | FFI 调用与回调有额外开销；同样每 TU 一个 AST；无索引 | 同 (c)，需要 args | 需用户安装 `libclang.so`/`.dylib`（本机 Linux `.so` 39 MB） | 高：平台受限、README 示例已过期、FFI 错误直接 panic | **Reference / Reject** |
| (e) 不依赖 Clang（默认） | 纯 Go gotreesitter + SQLite 索引 + `analysis` | 无 C 依赖，`CGO_ENABLED=0` | 全平台，可交叉编译 | 有界缓存；启动即用；内存与打开文件相关 | 不要求；可选导入 | 单个 Go 二进制 | 自身实现风险，但可控 | **Adopt（一期基线）** |

### 2.2 (a) clangd 子进程 + LSP client（细化）

**入口/协议**

- 启动：`exec.Command(clangd, ...)`，stdin/stdout 走 LSP Content-Length 帧；stderr 收日志。
- 常用参数（`tool/ClangdMain.cpp`）：`--compile-commands-dir=<dir>`、`--background-index`（可用 `--background-index=false`，已实测 23.1.7 接受）、`--pch-storage=disk|memory`、`-j <n>`、`--query-driver=<glob>`、`--enable-config`（默认 true，可 `--enable-config=0` 屏蔽项目 `.clangd`）、`--log=error`。
- `initialize` 的 `initializationOptions`（`Protocol.h`）：`compilationDatabasePath`、`fallbackFlags`、`ConfigSettings`、`FileStatus`。
- 常用请求：`textDocument/hover`、`definition`、`declaration`、`typeDefinition`、`implementation`、`documentSymbol`、`workspace/symbol`、`prepareCallHierarchy` / `incomingCalls`；clangd 扩展 `textDocument/symbolInfo`（返回 `SymbolDetails{name, containerName, USR, ID, declarationRange, definitionRange}`）。
- 通知/控制：`textDocument/didOpen|didChange|didClose`；`workspace/didChangeConfiguration` 的 `compilationDatabaseChanges`（clangd 扩展，`ConfigurationSettings` / `ClangdCompileCommand`）；`$/cancelRequest`；`$/progress` 中 token `backgroundIndexProgress` 表示后台索引进度。
- 诊断：`textDocument/publishDiagnostics`（带版本；ClangdServer 内部另有 `diagnostics()` C++ 拉取接口，但 LSP 侧以推送为主）。

**平台/分发**

- `clangd-clangd/releases.md`：官方发布在 mac/Windows/Linux 构建，zip 内只有 `clangd` + 内建头文件；Linux 版静态链接 libstdc++，要求 glibc ≥ 2.18。我们只依赖用户 PATH / 配置路径上的 clangd；找不到就保持纯 Go，不报错。

**优缺点**

- 优点：语义最完整（AST + 索引 + preamble + 重载/模板/虚函数）；进程崩溃/内存可隔离；纯 Go 客户端（`go.lsp.dev/jsonrpc2` 复用现有依赖）。
- 缺点：常驻内存高；冷启动慢；版本差异（clangd-mcp 测试 17–23）；`compilationDatabaseChanges`、`symbolInfo` 等是 clangd 扩展（非 LSP 标准），`--compile_args_from` 是隐藏参数，都需要按版本测试；需要自己实现进程监督、超时/取消、编码转换、证据标注。

### 2.3 (b) 通过 C++/cgo 嵌入 `ClangdServer`（细化）

- 需要自己实现：`GlobalCompilationDatabase`（可继承/组合 `DirectoryBasedGlobalCompilationDatabase`，或从 `.lwclangd.toml` 构造）、`ThreadsafeFS`、`ClangdServer::Callbacks`（`onDiagnosticsReady`、`onFileUpdated`、`onBackgroundIndexProgress`、`onSemanticsMaybeChanged`、`onInactiveRegionsReady`）。
- 结果类型是 C++：`clangd::LocatedSymbol`（`XRefs.h`：`Name`、`PreferredDeclaration`、`Definition`、`SymbolID`）、`HoverInfo`（`Hover.h`：`Name`、`Provider`、`Type`/`AKA`、`ReturnType`、`Definition`、`Documentation`、`Parameters`、`MacroDefinition` 等）、`Diag`、`DocumentSymbol`、`Range`/`Position`。需要全部转换成自己的 `model` 类型。
- 还可使用 `customAction(PathRef, StringRef, Callback<InputsAndAST>)` 在 clangd 线程里拿 AST 做自定义查询，但回调只在该线程/有效期内可用，仍是 C++ 生态。
- 构建/ABI/体积/许可证见 1.2。**Reject**：对 lwclangd 而言，收益（省一次进程通信）远小于成本（LLVM 构建、ABI 锁定、cgo、Windows 不可行、内存/崩溃不隔离）。

### 2.4 (c) libclang via cgo（细化）

libclang 是 Clang 的稳定 C API（`clang-c/Index.h`，本仓 `pekim-clang` 内附头文件版本 `CINDEX_VERSION_MAJOR 0 / MINOR 64`），ABI 长期保持兼容，但能力明显弱于 clangd：

| 需求 | libclang API | 说明/限制 |
|---|---|---|
| 解析单文件 | `clang_parseTranslationUnit2`、`clang_reparseTranslationUnit`、`UnsavedFile` | 需要完整编译参数；一次一个 TU；可 `SkipFunctionBodies` 省时但丢函数体内局部变量类型 |
| 光标/局部变量 | `clang_getCursor`、`clang_visitChildren`、`clang_getCursorKind`、`clang_getCursorLocation`、`clang_getCursorExtent`、`clang_getCursorSpelling`、`clang_getCursorSemanticParent` | `VarDecl`/`ParmDecl` 光标给出名字、位置、类型；需要遍历 AST，自己维护作用域 |
| 类型 | `clang_getCursorType`、`clang_getTypeSpelling`、`clang_getCanonicalType`、`clang_getTypeDeclaration`、`clang_getPointeeType`、`clang_getResultType`、`clang_getArgType`、`clang_getTypedefDeclUnderlyingType`、`clang_Cursor_getVarDeclInitializer`、`clang_getCursorPrettyPrinted` | 能给出声明类型与表达式光标类型；模板参数支持有限；重载函数引用在部分上下文会得到空/不确定结果 |
| 定义/跳转 | `clang_getCursorDefinition`、`clang_isCursorDefinition`、`clang_getCursorReferenced`、`clang_getCursorUSR` | 跨文件要求该 TU 包含定义；没有全局索引；同名/重载需要自己消歧 |
| override/继承 | `clang_getOverriddenCursors`（pekim 未导出）、`clang_CXXMethod_isVirtual` 等 | 只能在已解析 TU 内找；跨文件 override 要自己扫/建索引 |
| 诊断 | `clang_getNumDiagnostics`、`clang_getDiagnostic`、`clang_getDiagnosticSeverity`、`clang_getDiagnosticSpelling`、`clang_formatDiagnostic` | 可用，但不是我们的核心目标 |
| 编译数据库 | `CXCompilationDatabase`（`clang_CompilationDatabase_fromDirectory`、`clang_CompileCommands_*`） | 只能读/取参数，不能像 clangd 那样推理头文件上下文 |

cgo 成本：`CGO_ENABLED=1`、每个平台准备 C 工具链与 libclang 头/库；Windows 需要 `libclang.dll` + 导入库（或运行时 `LoadLibrary`）；破坏“纯 Go 可交叉编译”；额外携带约 39 MB `libclang.so`；每个 TU 一个 AST 常驻到 `clang_disposeTranslationUnit`；没有持久索引。结论：**不做。**

### 2.5 (d) libclang via pure-Go goffi（`pekim/clang`）

- 仓库：`pekim-clang` `98e1d29`，MIT，`go.mod` 要求 Go 1.26，依赖 `github.com/go-webgpu/goffi v0.6.8`；代码由 libclang 头生成（`function.go` 约 394 个导出函数）。
- 实测（Linux amd64，Go 1.27.4，系统 `/usr/lib/libclang.so` 23.1.7）：`clang.Init(&clang.LibraryPaths{Linux: ...})` → `CreateIndex` → `ParseTranslationUnit2` → `TranslationUnitCursor().VisitChildren(clang.MakeChildVisitor(...))` → `Cursor.Type().Spelling()` 成功，输出 `FunctionDecl some_function int (int, char *)`。
- 注意：README 示例已过期：当前 API 是 `DisposeIndex()` / `DisposeTranslationUnit()`，`VisitChildren` 参数是 `uintptr`，必须用 `MakeChildVisitor(func(Cursor, Cursor) ChildVisitResult) uintptr`。
- 平台限制（硬伤）：
  - README 明确“The only architecture supported is `amd64`”，原因是 goffi 回调的 struct 参数只支持 amd64；CI 只跑 `linux/amd64` 与 `macos/amd64`。
  - `loadlibrary.go` 的 `LibraryPaths` 只有 `Darwin`/`Linux`；`internal/lib/goffi.go` 的 `LoadLibrary` 对 `runtime.GOOS` 只接受 darwin/linux，其他直接返回 `GOOS=%s is not supported`——**Windows 不可用**，而 Windows 是我们的硬约束。
  - 仍需用户安装 `libclang.so`/`.dylib`（本机 Linux 版约 39 MB）；不同版本 libclang 导出符号差异会让运行时 FFI 查找失败；FFI 调用错误直接 `panic`；`clang_getOverriddenCursors` 等 API 标注不支持。
- 结论：**Reference / Reject**。除非未来 goffi 与 pekim/clang 支持 Windows amd64/arm64 且能稳定绑定 libclang，否则不作为产品依赖；其“按需解析单文件”的思路可参考。

### 2.6 (e) 不依赖 Clang（默认）

- 这是我们的一期唯一基线：纯 Go gotreesitter 解析、逐文件 facts、SQLite 索引、BOM/GBK 解码、宏分类 + 同长度 blank 修复、guard 扫描、include 图、局部变量按需解析。
- 它不满足编译级精确语义（模板、重载、非自包含头、虚函数分派等），但这些在 D14/D02 已明确后置；换来的是零 Clang 依赖、Windows/Linux 同源构建、低内存、无 `compile_commands.json` 可用。

---

## 3. 哪些功能可以委托给 Clang，哪些绝不能依赖

### 3.1 功能矩阵

| 能力 | 纯 Go 默认 | 委托给可选 clangd？ | 说明 |
|---|---|---|---|
| 精确 hover/类型（`auto`、decltype、宏展开、`AKA` 脱糖类型、返回类型/值） | 声明类型优先 + 有限推导；未知显式 `TUnknown` | **是** | clangd `HoverInfo`（`Hover.h`）：`Type`、`AKA`、`ReturnType`、`Value`、`Definition`、`Documentation`、`Provider`；libclang 可用 `Type().Spelling()` / `PrettyPrinted()` 但信息少 |
| 重载选择 / 模板实例化 / dependent name | 候选 + `unknown` | **是** | clangd AST + index 能选具体 overload/instantiation；libclang 较弱 |
| 非自包含头文件的 header context | include 图 + guard + `#ifdef __cplusplus` 处理 | **是（带 preamble）** | clangd 需要合成 `-include` preamble 或 host context；clice 的 self-containment → host 选择可借鉴 |
| 虚函数 override / 实现 / 继承层级 | 类层级/名字/arity 匹配 | **是** | clangd `findImplementations` + index 的 `OverriddenBy` 关系；libclang 仅 TU 内 |
| 类型定义（`typeDefinition`） | `Named.Target` 跟随 typedef | **是** | clangd `findType`；libclang `Type.Declaration()` |
| 跨文件精确索引 / workspace symbols | 磁盘索引（文件级） | **可选增强** | clangd 后台索引需要 CDB/耗时/占内存；可用 `clangd-indexer` 离线生成 `.dex`，但 `--index-file` 被标记 experimental |
| 诊断/编译错误 | 不做（D06） | **可选、仅调试** | 不作为 LSP 诊断核心能力；clangd 诊断在没有正确 `-D` 时会大量误报 |
| references / call hierarchy / rename / completion / semantic tokens | 一期不做或二期 | **可选（二期）** | 不是一期导航基线；不要为了它引入默认 clangd |
| 函数指针/回调 dispatch | **纯 Go 启发式**（ccq 思路） | **否** | clangd 自身也不解析运行时 `obj->fn()` 分派；ccq 用文本启发式补齐 |
| GBK/GB18030/CRLF 源码 | **必须纯 Go** | **否** | clangd 只按 UTF-8 处理；必须先解码、转位置，且非 UTF-8 映射需要额外验证 |
| 厂商宏密集代码（`__IO`、`__STATIC_INLINE`、`__irq`、C51） | **必须纯 Go**（blank + reparse） | **否** | clangd 缺少正确 `-D`/头文件时会走错 `#if` 分支或报错，不能作为基线 |
| 无 `compile_commands.json` 的日常导航 | **必须纯 Go** | **否** | clangd 有 fallback，但准确度依赖推断/合成 flags；我们的 TOML 才是默认配置 |
| 默认启动/内存/跨平台构建 | **必须纯 Go** | **否** | 默认 `CGO_ENABLED=0`、双平台原生构建、启动即用、低内存 |

### 3.2 绝不能依赖 clangd 的清单（红线）

1. 默认配置与无 `compile_commands.json` 的运行。
2. 进程启动时间与默认内存：默认路径不得启动 clangd、不得在 `initialize` 里探测/拉起它。
3. Windows/Linux 构建与分发：不得要求 MinGW/LLVM/Clang 头或库；默认二进制保持 `CGO_ENABLED=0`。
4. 低内存目标：clangd 只允许作为可 kill 的独立进程，不得把它的内存算进 lwclangd 基线预算。
5. 编码与位置：GBK/GB18030、CRLF、UTF-16 位置由 `internal/text` 负责；clangd 结果必须映射回来。
6. 基线导航：definition/declaration/hover/documentSymbol/workspaceSymbol/局部变量类型在 clangd 缺失/崩溃/超时时仍必须完整可用。
7. 厂商宏、条件编译三态、include 解析、库 roots：以我们自己的 facts/索引为准，clangd 结果只做增强。
8. 函数指针 dispatch、宏生成声明、未知类型：保持 `TUnknown`/候选/证据标注，不交给 clangd 猜。

---

## 4. 是否做 opt-in “precision backend” 及边界设计

### 4.1 建议

**做，但放二期，默认关闭。** 一期只保留三个“接缝”，不新增运行时依赖：

1. `Result`/`Hover` 预留 `Evidence`（如 `clangd-resolved`、`heuristic`）与 `UnknownWhy`（D38 已有思路）。
2. `file_flags`（D10 已计划）保存 include/defines/std，可选模式直接复用。
3. include 图/`Includers`（D28/D35 已计划）可用于 header 上下文选择，不需要 clangd-mcp 那样扫描磁盘。

一期不实现 `internal/precision` 的具体 clangd 客户端；只把接口和数据契约想清楚，避免以后改 `analysis`/`index`。

### 4.2 架构边界

```text
LSP 客户端
   │  (stdio LSP；我们的协议/编码/capabilities 不变)
   ▼
internal/lsp ──> app.queryAdapter (Service)
                    ├─ precision.Resolver (可选；仅当 config.Precision.Enabled)
                    │     └─ internal/precision/clangd  ──stdio LSP──> clangd 子进程
                    └─ analysis.Engine (纯 Go；始终可用)
```

- 我们是 **clangd 的 LSP client**，不是 LSP proxy：不转发客户端请求、不把 clangd 的能力/诊断直接透传。这样能保持我们的 UTF-16/GBK 处理、证据标注、回退和 single-writer 语义。
- `internal/analysis` 保持纯函数、不 import `precision`；`internal/lsp` 不知道 clangd；只有 `app` 组合两者。
- `internal/precision` 只依赖标准库 + 现有 `go.lsp.dev/jsonrpc2`/`uri`（不新增第三方依赖，不引入 cgo）。

### 4.3 接口草案（消费方定义窄接口）

```go
// internal/precision/precision.go
package precision

type Kind uint8

const (
    KindHover Kind = iota
    KindDefinition
    KindDeclaration
    KindImplementation
    KindTypeDefinition
)

type Request struct {
    Kind    Kind
    File    model.FileID
    Path    string        // 绝对路径，仅用于与 clangd 交互
    Lang    model.Lang
    Content []byte        // 当前 overlay 的 UTF-8 解码内容
    Pos     model.Position
    Flags   model.FileFlags // include dirs / defines / std（来自配置或 CDB 导入；model 尚无则新增）
}

type Answer struct {
    Hover     *HoverInfo
    Locations []model.Location
    Backend   string // "clangd"
    Version   string // clangd 版本
    Evidence  string // "clangd-resolved"
}

type Resolver interface {
    Resolve(ctx context.Context, req Request) (Answer, bool, error) // bool=false: 无精确答案，调用方回退
    Available() bool
    Close() error
}
```

```go
// internal/app（组合根）中的调用形态
func (a *queryAdapter) Hover(ctx context.Context, req lsp.HoverRequest) (*lsp.Hover, error) {
    if a.precision != nil && a.cfg.Precision.Delegates(precision.KindHover) {
        pctx, cancel := context.WithTimeout(ctx, a.cfg.Precision.RequestTimeout)
        defer cancel()
        if ans, ok, err := a.precision.Resolve(pctx, toPrecisionRequest(req)); err == nil && ok {
            return toLSPHover(ans), nil // 带 Evidence
        }
        a.log.Debug("precision fallback", "err", err)
    }
    return a.engine.Hover(ctx, req)
}
```

### 4.4 进程隔离、超时与取消

| 项 | 设计 |
|---|---|
| 启动 | 仅在配置 `enabled=true` 且首次命中可委托的请求时启动；默认 `initialize` 不探测、不 `exec`。`exec.LookPath` 也延迟到首次使用 |
| 握手 | `initialize`（带 `initializationOptions.compilationDatabasePath`/`fallbackFlags`）超时默认 5 s；失败 → 退避后重试，最终 quarantined，主流程继续纯 Go |
| 监督 | 借鉴 omni_lsp：epoch 计数；每次重启递增；旧 epoch 的响应/缓存全部丢弃；崩溃/退出时立即失败所有 pending 请求；连续崩溃 ≥ 5 次进入 quarantined（直到用户重启/改配置） |
| 退避 | 初始 100 ms → 最大 10 s（omni_lsp `supervisor.DefaultConfig`）；避免反复拉起 |
| 单请求超时 | hover/definition 默认 1.5 s，implementation/跨文件 3 s（可配）；超时即回退纯 Go，不排队等待 |
| 取消 | `ctx` 取消时发送 `$/cancelRequest`（clangd 由 `MessageHandler` 支持）；若 clangd 不响应，等待超时后进入 watchdog |
| 并发 | 默认最多 1–2 个 in-flight；超过直接拒绝并回退，避免抢占 CPU/阻塞编辑 |
| 挂死检测 | 无 stdout 活动超过 `request_timeout + grace` → kill + 重启（epoch 递增） |
| 空闲回收 | 默认 10 min 无请求 → `shutdown`/`exit`，5 s 后 kill（clangd-mcp 的 `Close` 做法）；下次请求再惰性启动 |
| 资源上限 | `-j` 默认 1（低频查询足够）；Linux `nice +10`；可选 RSS 上限（Linux 读 `/proc/<pid>/status`，Windows 用进程内存 API；无实现时 0=关闭）；`--background-index=false` 默认，避免后台索引常驻 |
| 安全 | `--enable-config=0` 默认（防项目 `.clangd` 注入）；不设置 `--query-driver`（它会执行白名单里的编译器，属于任意二进制执行面），仅显式配置才开启；不把未知路径传给 clangd |

### 4.5 `compile_commands.json` 检测与无 CDB 运行

检测顺序（与 ccq/omni_lsp 一致，但以 `.lwclangd.toml` 为先）：

1. `precision.clangd.compile_commands` 显式指定目录/文件；
2. 工作区根 `compile_commands.json`；
3. 工作区 `build/compile_commands.json`（或 `compile_flags.txt`，clangd 原生支持）；
4. 都没有：不往仓库写文件，采用 **LSP 注入**：
   - 在缓存目录（`<cache>/clangd/`）放一个 `compile_commands.json: []`；
   - `initializationOptions.compilationDatabasePath` 指向它（当前源码支持；旧版本可用启动参数 `--compile-commands-dir=<cache>/clangd` 达到同样效果）；
   - `initializationOptions.fallbackFlags` = `.lwclangd.toml` 的全局 includes/defines/std（如 `-I... -D... -std=gnu11`）；
   - 对 `file_flags` 中有 per-file 覆盖的文件，在 `didOpen` 前发 `workspace/didChangeConfiguration` 的 `compilationDatabaseChanges[path] = {workingDirectory, compilationCommand}`（clangd-mcp 做法）；
5. 有 CDB 时直接把目录交给 clangd；我们的索引只按 D10 提取 include/defines/std，不保存完整命令行。

说明：第 4 步已实测有效（空 CDB + `fallbackFlags` 可激活 `#ifdef` 分支）。注意 clangd 的 fallback command 默认以**文件父目录**为 working directory（`GlobalCompilationDatabase::getFallbackCommand`；只有 `StrongWorkspaceMode` 才用 `WorkspaceRoot`，而该模式默认关），因此 `fallbackFlags` 里的 `-I` 应使用绝对路径，或对每个文件用 `compilationDatabaseChanges` 显式给 `workingDirectory`。合成 CDB 只放缓存目录并带标记/哈希，不污染仓库；若将来需要给 clangd 一个真实数据库，可参考 ccq `writeSynthesizedCompDB`（每个 `.c` 一条，`-I` 覆盖所有含头文件的目录），但**必须标注这是 inferred flags**。

### 4.6 Header context / preamble

非自包含头文件（常见于嵌入式 SDK）：

1. 用我们自己的 include 图找 includer（优先距离 1、同目录同 stem、guard 为 Active 的 TU），比 clangd-mcp 的文件系统 BFS 更省。
2. 取 includer 在 `#include` 行之前的文本作为 preamble（关闭未闭合的 `#if/#ifdef/#ifndef` 和块注释、跳过 `#pragma once`），写入缓存目录 `preambles/<hash>.h`。
3. 给该头文件发 per-file `compilationDatabaseChanges`：继承 TU 的 flags（去掉 `-c`/`-o`/源文件路径），加 `-iquote <includer dirs>`、`-include <preamble>`、`-x c-header`/`-x c++-header`。
4. 可选借鉴 clice：先单独编译头文件；若诊断有错，再在 host context 下编译；取错误更少者；探针诊断绝不发布给编辑器。实现时可先只做“直接 host context”，避免双重编译开销。
5. 头文件语言（C/C++）沿用 D36 的启发式；preamble 与命令按 `(contentHash, lang, flagsHash)` 失效。

### 4.7 降级与证据

- 每个精确结果都带 `Evidence{Backend:"clangd", Version, BuildContext, Source:"clangd-resolved"}`；纯 Go 结果保持原证据（`resolved`/`inferred`/`text_matched`）。
- 永不把 clangd 结果写回 `FileFacts`/SQLite/`analysis` 缓存；只作为单次查询的回答。
- 以下情况全部回退纯 Go 且不向用户报错（仅 debug 日志）：未启用、二进制缺失、握手失败、超时、取消、进程崩溃、返回空、路径越界/不在工作区、非 UTF-8 且未开启 `non_utf8`。
- `lwclangd` 的 LSP capabilities 不因启用 precision 而改变；hover 可在文本末尾附加来源标签（可配），避免把启发式伪装成精确结果（D38）。

### 4.8 缓存

- 键：`(resolverEpoch, sha256(content), sha256(flags), kind, position)`；值：`Answer`。
- 有界 LRU（默认 256–512 条，按字节再设上限）；只缓存成功回答；epoch 变化/重启/compile DB 变化/文档内容变化即失效（内容哈希天然解决）。
- 不做磁盘持久化（clangd 自身的索引缓存由 clangd 管理；默认 `background-index=false` 时不产生 `.cache/clangd`）。
- 不缓存“找不到”或只做极短 TTL，避免陈旧的否定结果。

### 4.9 配置草案

```toml
[precision]
enabled = false                 # 默认关闭；开启后仍只影响列出的能力
backend = "clangd"              # 二期仅 clangd
delegate = ["hover", "definition", "implementation", "type_definition"]

[precision.clangd]
path = ""                       # 空 = PATH 中的 clangd
args = []                       # 额外参数（追加在托管参数之后）
compile_commands = "auto"       # "auto" | "off" | "<dir>"
fallback_flags = []             # 追加到 initializationOptions.fallbackFlags
background_index = false
workers = 1                     # -j
pch_storage = "disk"            # "disk" | "memory"
enable_project_config = false   # --enable-config=0
request_timeout_ms = 1500
implementation_timeout_ms = 3000
start_timeout_ms = 5000
idle_timeout_min = 10
max_restarts = 5
max_rss_mb = 0                  # 0 = 不启用
non_utf8 = false                # 2.1 先只支持 UTF-8
```

### 4.10 与纯 Go 默认路径的关系

- **构建**：`internal/precision/clangd` 也是纯 Go（stdlib + 现有 jsonrpc2/uri），不改变 `CGO_ENABLED=0`、不改变交叉编译；不引入 LLVM/Clang 头或库。
- **启动**：`enabled=false` 时 `app` 不创建 resolver，不启动 goroutine、不 `LookPath`、不读 clangd 文件。
- **内存**：默认 RSS 不变；开启后 clangd 是独立进程，可被 kill/空闲回收，不进入 lwclangd 的内存预算。
- **行为**：默认查询路径完全不变；只有显式配置的 `delegate` 请求先尝试 precision，失败回退；`analysis`/`index`/`extract` 不感知。
- **测试**：默认单测不需要 clangd；precision 包用 `net.Pipe` 假 LSP server + fake resolver 做契约测试；真实 clangd 测试用 `exec.LookPath` 跳过，不进入默认 CI 必需项（可做可选 smoke）。
- **Windows**：只用 stdio 管道（不用 Unix socket/daemon），`clangd.exe` 由 PATH 或配置提供；没有 UNIX 依赖。

---

## 5. 可复用的集成技巧

### 5.1 clangd-mcp（MIT）

位置：`repos/reference/clangd-mcp/internal/{lsp,tools,daemon}`。

| 技巧 | 实现 | 可复用点 |
|---|---|---|
| 头文件 preamble 合成 | `internal/lsp/cdb.go`：`HeaderOverrideFor` → `findIncludeChain`（同 stem TU → 同目录 TU → 全 CDB；同目录 umbrella 头 BFS，`maxDepth = 3`）→ `extractPrefix`（截取 include 行前缀、补 `#endif`、闭合块注释、跳过 `#pragma once`）→ `buildHeaderArgs`（去 `-c/-o/源文件`，`-x` 归一为 `c-header`/`c++-header`，加 `-iquote`） | 可选模式的 header context；用我们的 include 图替代它的磁盘扫描 |
| 不写 CDB 的 per-file flags | `internal/lsp/client.go` 的 `configureHeaderLocked`：把 preamble 写到临时目录，`workspace/didChangeConfiguration` → `compilationDatabaseChanges[path]` | 直接采用；preamble 改放缓存目录并按 hash 命名/清理 |
| CDB 磁盘变化重载 | `reloadCDBLocked`：`ChangedOnDisk()` → `workspace/didChangeWatchedFiles`，清空 header 配置缓存 | 采用 |
| 文档 LRU | `maxOpenDocs = 32`，`closeLeastRecentlyUsed` 发 `didClose` | 采用；按我们打开文件数/内存预算设上限 |
| 诊断等待 | `Diagnostics` 按 `version`/`seq` 等待 `publishDiagnostics` 新鲜度（含 `reopened` 场景） | 若二期做诊断再借 |
| 位置修正 | `internal/tools/resolve.go` 的 `findIdentifier` 忽略注释/字符串、按 UTF-16 列；`matchSymbols` 精确 qualified → 后缀 → 裸名 | 用于把 clangd 返回的 `workspace/symbol` 范围修正到标识符；也适用于我们的符号定位 |
| 共享 daemon | `internal/daemon/daemon.go`：socket 路径 hash(cdbDir, workspace)，`/health`、`/call`，清理 stale socket，5 s shutdown/kill | Background：我们不需要 daemon，保持进程内单 client；若未来多编辑器共享再看 |
| 关闭 | `Close`：`shutdown`→`exit`→5 s 超时 kill→清理 preamble 临时目录 | 采用相同关闭顺序 |

注意：clangd-mcp 的 README 明确要求 `compile_commands.json`；我们需结合 4.5 的空 CDB/`fallbackFlags`/per-file 覆盖才能满足“默认不要求 CDB”。

### 5.2 poly-lsp-mcp（MIT）

位置：`repos/reference/poly-lsp-mcp/{config,multiplex,server}`。

| 技巧 | 实现 | 可复用点 |
|---|---|---|
| 语言服务器可选降级 | `config/config.go`：C/C++ 默认尝试 clangd，二进制缺失/启动失败就由 tree-sitter 路径服务；`.h` 归 C++ 语法 | 与我们的默认/可选关系一致：clangd 缺失绝不致命 |
| 请求级回退 | `server/lsp.go` 的 `handleDocumentSymbol`：给 child 设 `forwardTimeout`，成功即用，失败/超时回退自己的索引 | 可选后端调用必须带超时并回退 |
| 资源上限 | `multiplex/limits.go`：clangd 加 `-j=min(max(ceil(ncpu/2),1),8)`，子进程 `nice +10`；`multiplex/lifecycle.go` / `fleet.go`：`IdleStop`（10m）、`MaxRSS`（min(3GiB,15% RAM)）、`RSSBudgetPct`（25%）、`MaxChildren`（4）、Linux PSI 压力阈值，停止原因枚举（idle/memory/pressure/lru/cap） | 进程监督策略的成熟参考；我们可先实现 idle + `-j` + nice，RSS 监测可选 |
| daemon 寿命 | 无客户端后 root 的 child 停止（`--root-lsp-grace`）、root LRU 淘汰、daemon `--idle-exit` | 参考；lwclangd 一期不做共享 daemon |

### 5.3 omni_lsp（MIT）

位置：`repos/reference/omni_lsp/internal/{languages,runtime,identity,index}`。

| 技巧 | 实现 | 可复用点 |
|---|---|---|
| 子进程监督 | `internal/runtime/supervisor/supervisor.go`：`DefaultConfig` 连续崩溃 5 次、初始退避 100 ms、最大 10 s、挂起宽限 5 s；状态机含 quarantined；`nested.Conn` 用 epoch  fencing，崩溃时 fail pending、丢弃旧 epoch 回复 | **Adopt** 到可选后端监督器 |
| 挂死检测 | `nested.go` 的 hung watchdog、`writeFrameBounded`、`retireProcessEpoch`：请求超时或写/读停顿时 kill 并重启 | **Adopt** |
| 构建上下文标识 | `internal/languages/nested/nested.go` 的 `BuildContextID` + `versionProbeTimeout = 10s`；`ExecutableIdentityContext` 计算可执行文件绝对路径+SHA-256 | **Borrow**：缓存键/证据中带 clangd 版本与路径 hashed |
| 证据分层 | `internal/identity/identity.go`：`EvidenceKind`（lexical/syntax/index/semantic/compiler）与 `Evidence`（Snapshot、BuildContext、Backend、BackendEpoch、IndexGen、SourceHash、DetailCode） | **Adopt** 简化版：我们的 `Evidence` 至少含 backend、version、content hash、flags hash、epoch |
| 内容键缓存 | `internal/languages/ccls/memo.go`：completion/documentSymbol 按内容 sha256 + epoch + generation 做有界 LRU；要求第二次结果稳定并过 quiet period 才入缓存；memo 命中受内存预算管理 | **Borrow**：防“第一次 preamble 未完成”的冷结果被缓存 |
| 编译数据库门禁 | `internal/languages/ccls/backend.go`：`resolveCompileCommandsDir` 查 root 与 `build/`；`compileDbPresent`；X3 策略下无 CDB 时 rename 直接 fail-closed；头文件歧义只给 advisory 诊断 | **Borrow**：无 flags 时明确降级/标注，不静默猜 |
| 宏嫌疑提示 | `macroSuspectDiag`、`headerAmbiguityDiag`：结果附 advisory 而不是猜 | **Borrow** 到 hover/unknown 原因 |
| 后端内存预算 | `internal/languages/budget.go`：环境变量定义全局/每 owner 预算，拒绝必须可见、计数 | 参考（我们可选后端是独立进程，可不计宿主预算） |
| out-of-process libclang | `internal/index/extractors/clang`：把 `helper.cpp` 编译成独立 helper 链接到调用方固定的 libclang，物化不可变 WorkspaceView，JSONL 流式输出、上限 250k 符号、头文件依赖 manifest 固定版本 | **Reference**：证明 libclang 也能做进程隔离/可验证索引，但需要 C++ 工具链，成本远高于 clangd 子进程，一期不采用 |

### 5.4 ccq（MIT）

位置：`repos/reference/ccq/internal/{lsp,compdb,daemon,fnptr,cmd,indexdb}`。

| 技巧 | 实现 | 可复用点 |
|---|---|---|
| clangd 启动参数 | `internal/lsp/client.go` 的 `clangdArgs`：`--background-index`、`--log=error`、`-j=N`、`--compile-commands-dir` | 我们的默认更保守：`--background-index=false`、`-j=1`、`--pch-storage=disk`、`--enable-config=0` |
| 预热/等待索引 | `Start` → `OpenAll(root, cap)` 逐文件 `didOpen` 预热；`WaitIndex` 轮询 `$/progress`（含 `backgroundIndexProgress`/index 标题），无进度时等 baseline；`resolveSymbol` 最多 6 次 × 1.5 s 重试 | 可选模式若开启后台索引，参考等待策略；默认关闭则不需要 |
| 名称列修正 | `internal/cmd/run.go` 的 `nameColumn`：`workspace/symbol` 的 range 可能从返回类型开始，需在行内找标识符列 | **Adopt**（clangd-mcp 也有 `findIdentifier`） |
| 合成无构建 CDB | `internal/compdb/compdb.go`：`Ensure` 优先级 existing > CMake > Meson > bear+make > synthesized；`writeSynthesizedCompDB` 为每个 `.c` 生成 `cc -xc -std=gnu11 -I<每个含头文件的目录>`，写 `.ccq/compile_commands.json` + `synthesized` 标记；`Stage` 合并多个 CDB（clangd 只接受一个 `compile_commands.json`） | **Borrow**：作为 4.5 的第 4 步的备选；我们优先用 LSP `fallbackFlags` 避免写文件；若需要大项目 flags 可生成到缓存目录并标注 `inferred` |
| 多 CDB | `--compdb a.json,b.json` → `Stage` 到独立目录 → 每个集合独立 daemon（地址盐） | 二期多配置可选 |
| 常驻 daemon | `internal/daemon/daemon.go`：按 `(root, compdb salt)` hash 状态目录（用户缓存目录），Unix socket / Windows `127.0.0.1` TCP；空闲 30 min；写 meta（mode/files） | 参考；lwclangd 一期保持 stdio 单进程 |
| fnptr 启发式 | `internal/fnptr/fnptr.go`：扫描函数指针 typedef / 结构体字段、designated/positional 表初始化、字段←字段传播、`recv->field()` 分派；按 `(struct, field)` 键；`fanoutCap = 300`；真实函数门禁；`ccq.fnptr.json` 手工覆盖 | **Adopt 到纯 Go `analysis`（二期调用图）**；不依赖 clangd |
| 启发式与精确结果分离 | `internal/cmd/run.go`：`callerNames` 返回 `real`/`heuristic` 两列；`textDefFallback` 仅当 clangd 无结果时使用并标注 `#ifdef-blind`；`backendLabel` 区分 `static-scan`/`text-index`/clangd | **Adopt**：证据/来源标签区分精确与启发式 |
| 持久图产物 | `internal/indexdb/indexdb.go`：modernc SQLite `.ccq/index.db`，`Meta{Engine, CompileDB, GitHead, ...}`，边 `Origin = scan\|clangd\|manual` | 参考：我们的索引已按计划用 modernc SQLite；可借 `Origin` 词汇 |

### 5.5 ccls / clice / clangd 内部

| 来源 | 技巧 | 取用 |
|---|---|---|
| ccls（Apache-2.0） | 不是 libclang C API，而是完整 Clang C++ API：`clang_tu.hh`、`indexer.cc` 使用 `clang/AST/RecursiveASTVisitor.h`、`clang/Frontend/CompilerInstance.h`、`clang/Index/IndexingAction.h`；自建索引 cache（`IndexFile` 的 JSON/MessagePack、`import_file` 记录“头文件由哪个 TU 索引”以在头文件修改时重索引）；`Project::loadDirectory` 读 `compile_commands.json`、支持 `.ccls` 追加 flags、`getFallback`（`clang + -xobjective-c++-header`）、`computeGuessScore` 从相似路径的 CDB 条目推断 flags（`is_inferred`） | **Reference**：证明编译级服务器必须自带完整 Clang 前端；我们只借“相似路径推断 flags”“header 记录 host TU”的思想 |
| ccls 内存 | README 自述索引自身约 180 MiB 空闲 RSS，索引 LLVM 约 1800 MiB；CMake 有 MSVC 分支和 RTTI 兼容处理 | Reference：量化“为什么不能默认用” |
| clice（Apache-2.0） | `src/server/served_project/compile.cpp` 的 `CompileAttempt`：头文件先做 self-containment 编译；若报错再在 host context（由 include 链合成）编译；取错误更少者，平局用单独编译；探针诊断不发布；上下文选择持久化（`ContextChoices`）；多进程 worker 隔离崩溃；50+ 工具链探测 | **Borrow** header context 选择策略；不采用其 Bazel/C++20 架构 |
| clangd 内部 | `GlobalCompilationDatabase::getFallbackCommand`（`clang <file>`，`.h` → `-xobjective-c++-header`，标记 `Heuristic="clangd fallback"`）、`DirectoryCache` 支持 `compile_commands.json`/`build/compile_commands.json`/`compile_flags.txt`、`inferMissingCompileCommands`；`TUScheduler::HeaderIncluderCache` 由 preamble 的 includes 维护 header→mainfile，CDB 命令不可靠（`isReliable`）时借用主文件命令（`transferCompileCommand`）；`ConfigFragment.h` 的 `CompileFlags.Add/Remove/CompilationDatabase`、`Index.Background/External`；`clangd-indexer` + `index/Serialization.h` 的 `readIndexFile`/`loadIndex`；`--index-file` 被 `ClangdMain.cpp` 标为 experimental/将移除 | **Reference/Borrow**：flags 推断规则、无 CDB 时的行为、header host 借用、external index 的限制 |

---

## 6. 许可证、风险与成本

### 6.1 许可证

| 组件 | 许可 | 使用方式 |
|---|---|---|
| LLVM / Clang / clangd | Apache-2.0 WITH LLVM-exception（`llvm-project-clangd/LICENSE.TXT`；另有 legacy NCSA 文本） | 作为外部子进程调用：不随 lwclangd 分发 clangd 本体。若嵌入/捆绑：需遵守 Apache 2.0 声明/许可文本义务；LLVM 例外对目标码嵌入放宽 §4(a)(b)(d)，但不得删除版权/许可声明，第三方组件另有许可 |
| ccls、clice | Apache-2.0 | 只借设计，不复制代码；若复制需保留版权/NOTICE |
| clangd-mcp、poly-lsp-mcp、omni_lsp、ccq、pekim/clang | MIT | 可借鉴/复制但需保留版权与许可声明；按 D45 仍只取设计 |
| goffi（pekim/clang 依赖） | 本次未克隆/未核对 | 若将来采用 pekim 路径，先核对许可证、Go 版本与平台支持并锁定版本 |

### 6.2 风险与缓解

| 风险 | 影响 | 缓解 |
|---|---|---|
| 无稳定 libclangd/API | 嵌入后每次 LLVM 升级需重编、ABI 可能崩 | 不嵌入；用进程边界（LSP 是相对稳定的协议） |
| clangd 版本/扩展漂移（17–23） | 参数/扩展（`compilationDatabaseChanges`、`symbolInfo`）行为差异 | 启动时解析 `clangd --version`，最低版本门槛；只用已测试的公开 LSP/参数；把扩展调用隔离在 `internal/precision/clangd`；CI 可选矩阵 |
| 合成/推断 flags 不准确 | clangd 走错 `#if` 分支、漏符号、误跳转 | 结果标 `inferred_flags`/`clangd-resolved`；优先真实 `compile_commands.json`；不写入索引；失败/空结果回退纯 Go |
| 子进程内存/CPU 失控 | 系统变慢、违背低内存目标 | 默认关闭；`--background-index=false`、`-j=1`、`--pch-storage=disk`、nice +10、空闲回收、请求超时、可选 RSS cap |
| 进程挂死/崩溃 | 请求卡住或服务不可用 | 监督器：超时 kill + 退避重启 + 崩溃隔离 + epoch fencing；连续崩溃 quarantine；主进程永远可用 |
| Windows 进程管理差异 | 无法结束/回收子进程 | 只用 stdio 管道；`exec.Command` + `Process.Kill`；必要时加 Job Object；不依赖 Unix socket/信号 |
| 安全：`.clangd`/`--query-driver`/编译 flags | 读取任意路径、执行编译器、注入 flags | 默认 `--enable-config=0`；不设 `--query-driver`（显式配置才开且限制 glob）；不把未经验证的路径/flag 传给 clangd；工作区信任门 |
| 编码/位置错误 | GBK 源文件位置错位、UTF-16 偏移错误 | precision v1 仅开启 UTF-8（`non_utf8=false`）；文本先解码为 UTF-8，位置用 `internal/text` 双向映射；补跨编码测试后再放开 |
| 头文件 preamble 临时文件/缓存膨胀 | 污染磁盘/缓存目录 | 放用户缓存目录，按 `(path, contentHash, flagsHash)` 命名；进程关闭/空闲回收时清理；有界条数 |
| 结果“假精确” | 用户误信启发式 | hover/结果带 Evidence 标签；纯 Go 未知用 `TUnknown`；可选模式默认不改变 LSP capabilities |
| 维护成本 | 二期工期 | 一期不做；只留接口/evidence/file_flags/include 图接缝；实现约 1–1.5k 生产代码 + 0.8k 测试，可独立测试/禁用 |

### 6.3 成本评估

| 方案 | 一次性成本 | 持续成本 | 结论 |
|---|---|---|---|
| clangd 子进程可选后端 | 约 1–1.5k 行 Go（LSP client、监督器、配置、header preamble、缓存）+ 0.8k 行测试；2–3 周（含 Windows smoke） | clangd 版本兼容测试；可选 CI smoke | **研究建议二期；项目暂不做（未来再考虑）** |
| 嵌入 ClangdServer | 每平台构建 LLVM/Clang（小时级）+ C++ shim + cgo + ABI 适配；Windows 基本需 MSVC DLL 方案；分发数十~数百 MB | 每次 LLVM 升级重来；崩溃/内存不可控 | **不值得，Reject** |
| libclang cgo | 引入 cgo、libclang 头/库、Windows DLL；每 TU 解析封装；无索引 | 版本/平台/内存维护 | **不值得** |
| pekim/clang goffi | 低代码量但需 fork 补 Windows/arm64、维护 goffi 回调；仍要用户装 libclang | 上游绑定变动、FFI panic、平台矩阵 | **暂不采用** |

### 6.4 Adopt / Borrow / Reference / Reject 总表

| 项 | 结论 |
|---|---|
| 默认不依赖 Clang（纯 Go gotreesitter + SQLite 索引） | **Adopt（一期基线）** |
| clangd 子进程 + 最小 LSP client（可选精度后端） | **Adopt（研究建议；项目决策：暂不做、未来再考虑）** |
| 进程监督（epoch/退避/quarantine/超时/取消/挂死检测/空闲回收） | **Adopt**（借 omni_lsp 状态机与 poly-lsp 资源策略） |
| `initializationOptions.fallbackFlags` + 空 CDB + `compilationDatabaseChanges` 喂 flags | **Adopt**（已实测空 CDB + fallbackFlags 有效） |
| 头文件 preamble 合成（clangd-mcp）与 host context 选择（clice） | **Borrow**（用我们自己的 include 图） |
| 内容键有界缓存 + 稳定期准入 + epoch 失效 | **Borrow**（omni_lsp memo） |
| 结果证据分层/来源标签（`clangd-resolved` / `inferred` / `heuristic`） | **Adopt** |
| ccq 的 fnptr 启发式（`(struct, field)` 键、注册表初始化、传播、fanout cap、手工覆盖） | **Borrow 到纯 Go 分析层（二期调用图）** |
| ccq 的合成 CDB / 多 CDB / 预热等待 / `nameColumn` 修正 | **Borrow**（按需） |
| poly-lsp 的 clangd 默认回退 tree-sitter、资源上限 | **Borrow** |
| `ClangdServer`/`ClangdLSPServer` 嵌入（C++/cgo） | **Reject** |
| libclang via cgo | **Reject**（默认与一期） |
| `pekim/clang`（goffi） | **Reference**（观察；Windows/arm64 不支持，当前 Reject） |
| ccls/clice 作为依赖或代码来源 | **Reject**（仅参考设计；Apache-2.0 但架构/语言不匹配） |
| 以 clangd 作为默认后端 / 代理全部 LSP 请求 / 默认 background-index | **Reject** |
| 诊断作为核心能力 | **Reject**（符合 D06；仅可选调试） |
