# 上游项目调研计划（2026-12-23）

本计划用于从已克隆的开源项目中提取**可直接落到 lwclangd 设计/实现里的思路**，并专门评估能否借助 clangd、libclangd、libclang 减少手写工作。

约束基线（来自 `docs/IMPLEMENTATION_MAP.md`）：

- 实现语言 Go；Rust 只作参考，不直接采用。
- Windows + Linux；默认 `CGO_ENABLED=0`（纯 Go gotreesitter + modernc SQLite），cgo 仅作回退。
- C + 基础 C++ 子集；局部变量/作用域/类型推导、definition/implementation/declaration、hover、document/workspace symbols。
- 默认不要求 `compile_commands.json`；项目级 `.lwclangd.toml` + 可选导入编译数据库。
- 低内存：磁盘索引 + 有界缓存；不把全量符号表/语法树常驻内存。
- 明确非目标：完整 C++ 前端、完整预处理、诊断/格式化/重构、补全/全局引用一期不做。

## 1. 已克隆仓库

位置：`repos/reference/<name>`（浅克隆，保留当前 HEAD；不做上游修改）。

| 仓库 | 短 commit | 用途/为什么值得研究 |
|---|---|---|
| `llvm-project-clangd` | `785696b` | clangd 源码（sparse：`clang-tools-extra/clangd` + `docs/clangd`）；核实 `ClangdServer`、`ClangdLSPServer`、`clangDaemon`、index/config/compile_commands 的真实边界 |
| `clangd-clangd` | `d50e969` | clangd 发布/文档仓库；配置、release 信息 |
| `pekim-clang` | `98e1d29` | 纯 Go 动态加载 libclang（goffi，无 cgo）；核实平台/API/Windows 限制 |
| `ccls` | `626805a` | libclang/Clang 系 C++ LS 的 compile_commands、index、内存/架构参考 |
| `clice` | `9f4bb39` | 现代 C++/Clang LS；header context、worker 隔离、编译数据库、内存调度参考 |
| `norn` | `d10faa9` | Rust/tree-sitter C/C++ LS；嵌入式构建探测、活动 `#if`、宏屏蔽、每文件 facts、CSR 调用图、类型跟踪 |
| `cpp_ls` | `7b95635` | Rust 从零 C/C++ LS；facts/guard/include fuzzy/library roots/header context/Known 三态/内存报告 |
| `grepnavi` | `dd72be6` | Go 手写 C/C++ LSP；GNU Global→ctags→ripgrep 回退、并发/超时、Windows 分发 |
| `poly-lsp-mcp` | `ebc933f` | Go 多语言 LSP+MCP；clangd→tree-sitter 降级、索引级 refs/rename、实时构建标签切换 |
| `omni_lsp` | `6283713` | Go LSP 平台；clangd 嵌套桥、持久索引、SCIP 导入/导出、证据标签 |
| `clangd-mcp` | `360b8fb` | Go 驱动 clangd；合成 `-include` preamble、虚函数/类层级、共享 daemon |
| `ccq` | `3bb97cb` | Go clangd CLI；持久索引 DB、函数指针 dispatch、跨平台 |
| `gortex` | `6f77216` | Go 图索引器；tree-sitter + C/C++ 作用域解析 + 可选 clangd；证据分级（lsp_resolved/ast_resolved/ast_inferred/text_matched） |
| `Loom` | `163d935` | Go 多层提取；tree-sitter + clang AST + simplecpp + clangd、容错解析 |
| `techne` | `c1d734d` | Go tree-sitter+LSP（仅 C）；证据/保真度、fail-closed rename |
| `si-lite` | `9d38d59` | TypeScript/VS Code；depth-4 类型推导、externalPaths、SQLite/worker |
| `cinsight` | `72c40c9` | TypeScript；列式快照 + delta + 懒引用索引、增量设计 |
| `gotreesitter` | `84b2699` | 纯 Go tree-sitter 运行时；API、query/tags、增量/UTF-16、生命周期与性能 |
| `odvcencio-canopy` | `666be2a` | 基于 gotreesitter 的 Go 结构分析/作用域/调用图参考 |
| `lspbridge` | `248dd0a` | gtslsp：纯 Go gotreesitter LSP 骨架；LSP 文档状态/capability 参考 |
| `navc` | `ed953dd` | 旧 Go/libclang C-only 索引器；仅作 USR/decl/def/use/include 设计参考 |

## 2. 并行调研工作流

所有子代理把结果写入 `research/notes/<工作流>.md`，不要改生产代码、`docs/IMPLEMENTATION_MAP.md` 或上游仓库。每条结论必须带：

- 上游文件路径/符号/commit（可读的绝对路径或相对 `repos/reference/...` 的路径）；
- 可落地的设计/伪代码/数据结构（不是泛泛评价）；
- 与 lwclangd 模块的对应关系（`internal/parse`、`extract`、`analysis`、`index`、`workspace`、`lsp`、`config` 等）；
- 成本、风险、许可证/平台限制；
- 结论：Adopt / Borrow / Reference / Reject。

### 工作流 A：clangd、libclangd、libclang 可行性与边界

输入：`llvm-project-clangd`、`clangd-clangd`、`pekim-clang`、`ccls`、`clice`、`clangd-mcp`、`poly-lsp-mcp`、`omni_lsp`、`ccq`。

必须回答：

1. 是否存在官方/稳定/可安装的 `libclangd` 库？`clangDaemon`、`clangdSupport`、`clangdIndex`、`ClangdServer` 分别是什么；`ClangdServer` 的“embeddable”具体意味着什么（构建依赖、ABI、安装/导出、许可证）？
2. 在 Go 项目里用 clangd 的可选方式：
   - 作为子进程 + LSP proxy（配置、启动、compile_commands、内存、延迟、缓存、shutdown/restart）；
   - 通过 C++/cgo 嵌入 `ClangdServer`（构建 LLVM/Clang 的体积/时间/ABI/跨平台可行性）；
   - 通过 libclang（cgo 或 `pekim/clang` 纯 Go goffi）按需解析单文件/头文件；
   - 是否存在可用的 `libclangd` C API/稳定导出。
3. 哪些功能值得委托给 Clang 系后端（精确 hover/类型、模板/重载、header context、函数指针调用、虚函数 override、诊断等），哪些绝不能依赖（默认配置、启动内存、跨平台构建、低内存目标）？
4. 设计建议：是否做“可选精度后端”/“opt-in clangd 模式”？如何隔离（接口/进程/超时/降级/缓存）？对默认纯 Go 路径的影响是什么？
5. 许可证（Apache-2.0 with LLVM exceptions 等）、Windows 支持、二进制分发/库体积、维护风险。
6. 从 `clangd-mcp`/`poly-lsp-mcp`/`ccq`/`omni_lsp`/`ccls` 提取可复用的集成技巧。

输出：`research/notes/A-clangd-libclang.md`，含架构选项对比表、推荐方案（默认/可选）、伪代码/接口草案、风险。

### 工作流 B：Norn + cpp_ls（tree-sitter C/C++ LS 架构）

输入：`norn`、`cpp_ls`。

必须回答：

1. Norn 如何做嵌入式构建系统探测（Keil/IAR/Arm DS-5/PlatformIO/CMake/Makefile/Kconfig）、活动 `#if` 评估、宏屏蔽（`__init`/`__iomem` 等）？给出关键文件/函数/配置格式。
2. Norn 的每文件 facts、内容哈希、CSR 调用图、函数指针/宏调用解析、local/auto/container 类型跟踪、增量失效（Merkle/blast-radius）如何组织？哪些可移植到 Go？
3. cpp_ls 的 facts/guard/include fuzzy/header context/library roots/Known 三态/内存报告/`cpp_inspect` 接口中，哪些是当前实现地图已覆盖、哪些是新增可落地细节？
4. 两者在 C++ 类型推导、宏处理、include 解析、条件编译上的差异；哪些应进一期、哪些二期、哪些拒绝。
5. 给出可直接写入 `extract`/`analysis`/`workspace`/`index` 的算法/数据结构建议。

输出：`research/notes/B-norn-cppls.md`。

### 工作流 C：Go LSP 工程与 clangd 包装项目

输入：`grepnavi`、`poly-lsp-mcp`、`omni_lsp`、`clangd-mcp`、`ccq`、`techne`、`lspbridge`。

必须回答：

1. LSP 传输/生命周期/能力声明/增量 didChange/取消/超时/并发限流：哪些实现最干净？哪些可直接借鉴到 `internal/lsp`？
2. fallback 链（GNU Global→ctags→ripgrep、clangd→tree-sitter）如何设计；如何避免慢回退阻塞请求；如何标注结果来源/置信度。
3. 合成 `-include` preamble、header context、virtual override/class hierarchy、函数指针 dispatch、address-taken/间接调用索引：具体实现思路与代价。
4. 持久 daemon/索引 DB/原子替换/多会话共享：是否适合一期？成本如何？
5. 证据分层/保真度、fail-closed rename、validate edits：如何映射到我们的 `Result`/confidence/unknown 设计？
6. Windows/Linux 支持差异、构建/分发经验、测试方式。
7. 明确列出“可直接复用/只能借思路/应拒绝”的代码与原因（许可证/依赖/复杂度）。

输出：`research/notes/C-go-lsp.md`。

### 工作流 D：索引与类型推导（cinsight、si-lite、gortex、Loom、canopy、techne）

输入：`cinsight`、`si-lite`、`gortex`、`Loom`、`odvcencio-canopy`、`techne`。

必须回答：

1. cinsight 的列式快照 + delta + 懒引用索引 + 每文件 identifier hash：数据结构、更新流程、内存/查询权衡；能否映射到我们的 `index.Store`/SQLite 或未来自定义索引。
2. si-lite 的 depth-4 类型推导：具体 resolver 步骤、类型来源优先级、深度限制、歧义处理、`externalPaths`；哪些适合 Go 实现。
3. gortex/Loom/techne 的 tiered extraction（tree-sitter / clang AST / simplecpp / clangd）与证据分层；多层提取的成本/收益。
4. 内容哈希/Merkle/blast-radius 增量：如何和我们的每文件 facts + include 图结合。
5. 类型模型/作用域/成员解析/函数返回类型/auto/构造/容器跟踪：补充到我们 `internal/analysis` 的具体规则。
6. 索引格式/查询/内存控制对当前 SQLite schema 的改进建议（不一定要换存储）。
7. 证据分层/置信度如何映射到我们的 `Exact/Strong/Weak/Heuristic` 和 `unknown`。

输出：`research/notes/D-index-typeinfer.md`。

### 工作流 E：gotreesitter 运行时与 grammar/query 实操

输入：`gotreesitter`、`odvcencio-canopy`、`lspbridge`（以及本地已有 `/tmp/lwclangd_research_purego` 的 benchmark 可参考，但不要依赖 `/tmp` 作为交付物）。

必须回答：

1. gotreesitter 的准确 Go API：Parser/Tree/Node/TreeCursor/Query/QueryCursor、增量 `Edit`/reparse、UTF-16 坐标、tags/highlights/locals 查询、生命周期/Release、并发/线程安全、错误处理。
2. C/C++ grammar 的 query 文件（tags.scm 等）有哪些能力/缺口；如何在 Go 里使用 query 提取符号/作用域/引用；需要补哪些自定义 query。
3. 性能/内存注意点：哪些调用会分配/跨对象；如何复用 parser/cursor；如何限制大文件内存；与官方 cgo 绑定的 API/行为差异。
4. 给出 `internal/parse` 接口/适配器的具体建议（方法签名、错误、生命周期、build tags、测试/树摘要）。
5. 有没有可直接借鉴的遍历/查询/符号提取代码片段（引用路径）。

输出：`research/notes/E-gotreesitter.md`。

### 工作流 F：Clang 系 LS 架构（clice、ccls、clangd 文档）

输入：`clice`、`ccls`、`llvm-project-clangd` 的 docs/设计文档与关键头文件。

必须回答：

1. clice 的 header compilation context、多进程 worker、崩溃隔离、内存/优先级调度、编译数据库处理：哪些设计可借鉴到我们的 `workspace`/`indexer`（即使不用 Clang）？
2. ccls 的 compile_commands/`.ccls`、index、缓存、增量、跨平台构建经验；libclang 使用边界。
3. clangd 的 Config/CompileCommands/GlobalCompilationDatabase/ClangdServer/TUScheduler/Index 设计：哪些是“编译器级精确”的必要成本，哪些是我们可跳过的；哪些概念（header context、preamble、index shards、background index、remote index）可借用。
4. 从 clangd/ccls/clice 的配置/索引/内存行为，总结“为什么不能默认采用 Clang 后端”的量化/架构理由，以及“可选后端”应该复用哪些边界。
5. 输出可落地到我们 `config`/`workspace`/`indexer`/`lsp` 的建议。

输出：`research/notes/F-clang-ls-arch.md`。

## 3. 汇总与验收

- 每个工作流交付一份 `research/notes/*.md`，主代理审阅后把“Adopt/Borrow”条目合并进 `docs/IMPLEMENTATION_MAP.md`（必要时新增决策/调整一期范围）。
- 对每个候选设计做三项判断：
  1. 是否违反硬约束（Windows+Linux、Go、默认 `CGO_ENABLED=0`、低内存、无 compile_commands 默认、范围）；
  2. 是否能显著降低实现风险/工作量；
  3. 是否有清晰的测试/验收方式。
- 不直接把上游代码复制进生产代码；许可证/GPL/EULA/无许可证项目只提取设计。
- 最终产出：
  - `research/notes/` 六份笔记；
  - `research/SYNTHESIS.md`（主代理汇总：可采纳清单、拒绝清单、对实现地图的修改）；
  - 必要时更新 `docs/IMPLEMENTATION_MAP.md` 决策表/范围/架构章节。

## 4. 实际执行结果（2026-12-23）

由于子代理并发上限与部分大仓库任务失败，工作流实际拆分为更小的任务，最终产出：

- `A-clangd-libclang.md`（A）
- `B1-norn.md`、`B2-cppls.md`（B 拆分）
- `C1-go-lsp.md`（C 拆分；C2 的 omni_lsp/ccq/lspbridge 未单独产出，内容部分由 A/C1/D2a/E 覆盖）
- `D1-index-typeinfer.md`、`D2a-loom-techne-canopy.md`（D 拆分；gortex 未单独产出，内容部分由早期调研覆盖）
- `E-gotreesitter.md`（E）
- `F2-clangd-arch.md`（F 拆分；F1 clice/ccls 未单独产出，内容部分由 A/F2/早期调研覆盖）

汇总：`research/SYNTHESIS.md`。所有可采纳条目已同步到 `docs/IMPLEMENTATION_MAP.md` 的 2.5 / 3.1 / 4.3 / 5.x / 6.1 / 7.2 / 10 / 11 / 12 / 13 / 14 节。
