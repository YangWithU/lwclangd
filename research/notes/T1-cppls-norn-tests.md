# T1：cpp_ls 与 Norn 测试组织与测试思路调研

> 调研对象：
> - `repos/reference/cpp_ls`，commit `7b95635ae8c07dec6eae73b1e7baf476242ddc1a`，Rust，MIT。
> - `repos/reference/norn`，commit `d10faa920fcdbaf5ae71035bf9979b039b0e40d8`，Rust，Apache-2.0。
>
> 范围：只读查看测试代码、测试夹具与测试辅助，不修改上游仓库；只提取测试思路、组织方式与用例设计，不复制上游代码。
> 证据约定：`仓库@commit:路径::符号/测试名`；路径均为仓库内相对路径。

---

## 0. 结论速览

| 维度 | cpp_ls | Norn | 对 lwclangd 的结论 |
|---|---|---|---|
| 测试分层 | 分析层大量集成式语义测试（`MemoryFiles`/`Session`）+ 独立的真实二进制 `handshake` 套件 | `si-core` 内联单元测试（纯函数/内存 `Extractor`/临时目录 `Session`）+ `si-cli` 真实二进制 stdio 测试 | 按 lwclangd 的包边界分层：纯规则表驱动、内存工程组件、边界组件、少量真实二进制 e2e |
| 语义夹具 | `MemoryFiles` 为主；配置/磁盘相关用 `DiskFiles` + 临时目录项目 | `Extractor`/`link`/`MacroSets` 直接内存构造；缓存/增量用 `Dir` 临时目录 | 优先内存工程；只有需要磁盘/缓存/配置时用临时目录 |
| 断言风格 | 行为命名 + 精确结果 + 失败消息带实际值；`Known` 三态；bug 来源写在模块注释 | 行为命名 + 精确集合/顺序；增量结果与 fresh 结果全等；`Update` 计数精确 | 采纳行为命名、精确断言、负例对照、增量 vs fresh 等价 |
| 协议/进程测试 | 真实二进制 stdio；`ask_until` 轮询；应答 server→client 请求；`$/progress` begin/report/end 闭合 | 真实二进制 stdio；轮询 `si/status` 到 ready；`si/relation`、`live` JSON-lines、`mcp` | 采纳真实二进制 + deadline 轮询 + 状态查询；日常测试不依赖真实时间 |
| 增量测试 | 部分会话/缓存测试；大量针对“渲染/摘要”缓存失效 | 非常系统：保存/读回、只重解析变化文件、relink 范围、`Tree::again` vs fresh | 借鉴 Norn 的增量 vs fresh 等价与“精确重处理集合”断言 |
| 架构约束 | 源码扫描测试：全局分配器、`thread_local!`/进程级缓存、sema 字符串解析，带 allowlist 与理由 | 主要靠小单元测试与 `names` 并发测试，架构扫描不如 cpp_ls 突出 | 采纳 cpp_ls 的“规则写成测试 + allowlist 必须写理由” |
| golden | 未发现 golden/`testdata` 文件或 snapshot 测试依赖；断言内联 | 未发现 golden/`testdata` 文件；断言内联 | 不照搬“无 golden”；lwclangd 仍按 `TEST_STRATEGY` 对 `FileFacts`/树摘要/LSP 转录用 golden |
| 明显不照搬 | Rust 单测试目标技巧、固定名临时目录、真实 sleep、完整 C++/标准库夹具、`Session` 常驻图 | Rust 内联 `#[test]` 组织、完整 Kbuild/Kconfig/C++ 规模、无 golden | 只取测试设计与用例，不取实现与组织细节 |

---

## 1. cpp_ls 测试架构

### 1.1 测试目标与目录组织

**证据**：`cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite.rs`、`crates/cpp_ls/tests/suite/common.rs`、`crates/cpp_code_analysis/tests/suite.rs`、`crates/cpp_code_analysis/tests/params.rs`。

- `crates/cpp_ls/tests/suite.rs` 把 `tests/suite/` 下的文件全部声明为模块，使整个 crate 的集成测试只有**一个测试目标**。模块注释给出的实测理由：`cpp_code_analysis` 曾链接 142 个测试二进制，每个约 2 秒（约 294 秒），而测试本身只跑 4.85 秒；因此把测试文件放进 `tests/suite/`（cargo 不把子目录当目标），用 `#[path]` 模块合并链接。
- `crates/cpp_ls/tests/suite/` 顶层有 14 个 `.rs` 文件（`common.rs` 为共享辅助），另有 `handshake/` 子目录（10 个测试文件 + `mod.rs`/`support.rs`/`fixtures.rs` 辅助）。实测顶层 `#[test]` 49 个，`handshake` 102 个，共 151 个。
- `crates/cpp_code_analysis/tests/suite.rs` 同样采用“单目标 + 主题文件”组织，`tests/suite/` 实测 86 个 `.rs` 文件、1311 个 `#[test]`；另有独立目标 `tests/params.rs`（3 个测试，验证参数事实的结构化 lowering，而不是解析参数字符串）。
- `crates/cpp_ls/tests/suite/common.rs::a_temp_directory` 是唯一共享辅助：目录名包含 `std::process::id()` 和进程内 `AtomicUsize` 计数。模块注释记录了一个真实 flake：同一测试二进制并行跑测试，多个测试共用固定目录名，一个测试 `remove_dir_all` 时另一个正在写入；2026-11-22 有四个 suite 各失败一次，单独跑都通过。该 helper 用来消除这个问题。
- 但固定名临时目录在 cpp_ls 中仍然存在：例如 `progress.rs` 使用 `temp_dir/cppls-progress-cuda`，`reported_hover.rs` 使用 `cppls-hover-template`/`cppls-hover-instance` 等固定目录，`diagnostics_stable.rs` 使用 `cpp_ls-diagnostics/<name>`，`checks.rs` 使用 `cppls-include-layout`。这些目录在单测试进程内通常不冲突，但并行或重复运行时仍有风险。

**可借鉴的组织经验**：

1. 测试按“主题”分文件，文件名直接表达主题（`conditional_environment.rs`、`header_context.rs`、`library_config.rs`、`implementation_declaration.rs`、`watch_rescan.rs`）。
2. 共享夹具集中在 `common.rs`/`support.rs`/`fixtures.rs`，避免每个测试重复造 `Project`/`Server`/`Session`。
3. 失败消息写清“期望什么、实际是什么”，并尽量把实际值格式化进 `assert!`/`assert_eq!` 消息。
4. 测试文件头部的模块注释写清：问题来源（真实项目/真实报告）、为什么普通单测不够、这个测试断言什么、如何单独运行。

**对 Go 的映射**：Go 不需要 Rust 的“单测试目标”技巧；`go test ./...` 按包编译测试二进制，但“主题文件 + 包内共享辅助”仍然适用。不要为每个主题新建一个 Go 包，避免包数量膨胀和循环依赖。

---

### 1.2 分析层测试（`cpp_code_analysis`）

#### 1.2.1 夹具分层

**证据**：`cpp_code_analysis@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/alias_qualified_members.rs::session_of`、`inactive_regions.rs::session_of`、`discovery.rs::session_over`、`library_config.rs::session_over`、`completion_config.rs::Project`、`publication_revision.rs::Project`。

cpp_ls 的分析层测试大致分三层夹具：

1. **内存工程（最常用）**：`MemoryFiles::new().with_file(path, text)` 构造文件表；`SessionFiles::new(OpenDocuments::new(), memory)`；`Session::with_config(root, providers, WatchFilter::new(root), CompilerConfig::default())`；然后 `add_project_files(...)`、`load(...)`、`want_cooked_reading(...)`、`index_everything()`。查询时通过 `session.view(path)` 拿 `FileView`，用 `FileOffset`/`ReadingOffset` 换算位置，再调用 `definition`/`type_at`/`completions`/`diagnostics` 等；结果用 `Known::Yes/No/Unknown(reason)` 表达。
2. **磁盘临时项目**：`DiskFiles` + `SessionFiles::new(OpenDocuments::new(), DiskFiles)`，配合 `std::env::temp_dir()` 下的 `Project`/`Dir` 结构，`Drop` 时删除。用于配置、编译数据库发现、库 root、header context、持久化 refinement、发布版本等确实依赖磁盘/缓存的行为。
3. **处理器/协议边界**：`cpp_ls::handlers` 的函数直接接收 `Session` 和 `FileView`，用于测试“查询处理器如何回答”，例如 `implementation_declaration.rs` 调用 `definitions_of`，`reported_hover.rs`/`hover_attributes.rs` 调用 hover 处理器。这一层不启动 LSP 进程。

#### 1.2.2 主题分类

**证据**：`crates/cpp_code_analysis/tests/suite/` 下的文件与测试名。

| 主题 | 代表文件 | 测试关注点 |
|---|---|---|
| 声明/类型/作用域 | `c_declarators.rs`、`types.rs`、`scopes.rs`、`symbol.rs`、`definition.rs`、`reported_defects.rs` | 声明符包裹、typedef/using、参数/局部绑定、作用域树、missing definition、类型拼写/推导 |
| 宏/条件编译 | `macros.rs`、`macro_expansion.rs`、`macro_arguments.rs`、`conditional_environment.rs`、`conditional_definitions.rs`、`nested_conditional.rs`、`inactive_regions.rs`、`undef_of_an_included_macro.rs`、`keyword_macro.rs` | 宏定义/使用/hover、`#`/`##`/重扫描、条件分支中的宏是否生效、`#undef` 传播、inactive 区间、条件求值 |
| include/header/库/配置 | `header_context.rs`、`library_config.rs`、`discovery.rs`、`config.rs`、`translation_unit.rs`、`unit_scope_boundary.rs` | header context 选择与切换、`[[library]]` 与 `headers_only`、编译数据库发现、配置项拼写、TU 边界 |
| 查询与编辑功能 | `completion.rs`、`completion_config.rs`、`completion_doc.rs`、`signature.rs`、`inlay.rs`、`ranges.rs`、`selection.rs`、`outline.rs`、`folding.rs`、`graph.rs`、`semantic.rs`、`format.rs` | 补全/签名/内联提示/范围/选择/大纲/折叠/调用图/语义分类/格式化 |
| 诊断/检查/生命周期 | `diagnostics.rs`、`checks.rs`、`lifetime.rs`、`reported_defects.rs` | 诊断、风格检查、`dangling-return`/`use-after-free`、缺陷回归 |
| 增量/持久化/并发 | `refinement.rs`、`stored_refinement.rs`、`publication_revision.rs`、`response_files.rs`、`program_stream_separators.rs`、`read_ahead_probe.rs` | refinement 缓存、磁盘保存、发布版本、响应文件、流分隔、预读 |
| 架构/源码扫描 | `no_global_state.rs`、`api_style.rs`、`style_checks.rs`、`allocator_probe.rs`、`semantic_real_probe.rs`、`lua_source_reports.rs` | 禁止 `thread_local!`/新增进程级缓存；sema 禁止字符串猜结构；未实现规则脚手架；探针/真实语料报告 |
| 协议与真实进程 | `crates/cpp_ls/tests/suite/*.rs` 与 `handshake/` | 见 1.3 |

#### 1.2.3 命名、断言与回归用例

**证据**：`code_analysis_regressions.rs` 模块注释、`reported_defects.rs`、`implementation_declaration.rs`、`reported_hover.rs`、`conditional_environment.rs`。

- **命名**：测试名是完整行为句，不写 `test_` 前缀，例如 `a_missing_definition_is_written_with_its_qualifiers`、`a_c_enumerator_from_an_included_header_is_visible`、`a_declaration_two_includes_away_is_visible`、`an_out_of_line_definition_declares_its_member_and_not_its_class`、`a_definition_inside_an_if_reaches_the_rendering`、`a_macro_defined_at_the_top_and_undone_at_the_bottom_is_in_force_in_between`。
- **精确断言**：大量使用 `assert_eq!` 对结构化结果断言（类型字符串、`MissingDefinition` 字段、`Known` 变体、符号集合/顺序），并在消息里写“为什么”或“实际值”。例如 `definition.rs` 断言生成的定义文本、返回类型、参数列表、限定符；`alias_qualified_members.rs::where_at` 把 `Known::Yes/No/Unknown(reason)` 统一转成字符串断言。
- **负例对照**：同一测试里常有“应该找到”与“不应该找到”的成对断言，例如 `a_declaration_two_includes_away_is_visible` 先断言直接 include 的符号可见（control），再断言两跳后的符号可见；`a_static_function_is_visible_to_a_file_that_includes_it` 同时断言另一个文件不可见。
- **缺陷来源写在测试里**：`code_analysis_regressions.rs` 模块注释明确说这些是“silent wrong-answer regressions”，每个测试都写出修复前的错误答案；`reported_defects.rs` 的每个测试都描述真实报告/真实项目形状（例如 nlohmann、MSVC、CodeFormatServer）；`reported_hover.rs` 是 20 个 hover 卡片回归用例。
- **回归用例识别**：
  - `implementation_declaration.rs::a_c_header_declaration_answers_its_source`：bug 是“definition 用文本是否以 `}` 结尾来判断”，但 C 函数定义的 range 只覆盖 declarator；修复后按 fact 的 `definition` 标记判断。
  - `conditional_environment.rs::a_definition_inside_an_if_reaches_the_rendering`：bug 是组合环境只取无条件 `#define`，导致 `#if` 里的宏不生效、后续成员丢失类作用域；测试断言 `Widget::first/second/after` 及类型。
  - `conditional_environment.rs::a_macro_defined_at_the_top_and_undone_at_the_bottom_is_in_force_in_between`：bug 是扁平宏表被文件末尾 `#undef` 覆盖，导致整个文件按“未定义”渲染；修复为时间线/按位置生效。
  - `header_context.rs`：bug 是独立读 header 时找不到 TU 的 include/宏，声明被解析成表达式；测试断言 header 在包含它的 TU 上下文中的可见性，以及“不包含它的文件不可见”。
  - `macro_expansion.rs`：bug 是 hover 展示文本替换而非编译器的 `#`/`##`/递归展开；测试断言 paste、递归展开、stringize、格式化后的结果。
  - `stored_refinement.rs`：bug 是 refinement 每次新会话重算，未从磁盘读回；测试断言新会话复用磁盘 refinement。
  - `library_config.rs`：bug 是 `headers_only=false` 时库实现文件未被读取；测试断言实现文件可被查询。
  - `discovery.rs`：bug 是编译数据库里的文件不在项目扫描结果中，导致 `sweep` 认为文件未被测量；测试断言数据库文件被 session 配置接受。
  - `definition.rs`：覆盖 missing definition 生成、类内/类外定义、纯虚函数不生成、free function 不生成、模板类标记等边界。
- **临时目录与忽略测试**：
  - `inactive_regions.rs` 使用 `static NEXT: AtomicUsize` + 进程 ID 为每个测试生成独立 root，因为 session 缓存位于 `<root>/.cppls`，共享 root 会把上一次渲染带给下一次测试。
  - `style_checks.rs` 把尚未实现的风格规则测试标为 `#[ignore]`，模块注释说“规则已注册但 walk 未写时，不假装通过”；实现落地后再去掉 `#[ignore]`。
  - `nested_conditional.rs` 有已知失败的 `#[ignore]` 测试；`header_context.rs` 有 `#[ignore = "ci can not test this"]`；`macros.rs` 有解释为什么 `#[ignore]` 的测试。
  - `params.rs` 展示“断言结构而非拼写”：参数类型从 `CppParam` 结构化读取，不解析参数字符串。

---

### 1.3 协议/进程级测试（`cpp_ls` crate）

**证据**：`crates/cpp_ls/tests/suite/handshake/mod.rs`、`handshake/support.rs`、`handshake/fixtures.rs`、`progress.rs`、`watch_rescan.rs`、`latency.rs`、`idle.rs`、`diagnostics_stable.rs`、`a_header_language.rs`、`formatter_choice.rs`、`global_allocator.rs`。

#### 1.3.1 `handshake`：唯一以客户端身份说协议的套件

- `handshake/mod.rs` 明确：分析引擎有上千个测试，但都不能证明“外壳”工作——客户端能 `initialize`、拿到 capabilities、打开文件、在 wire 上收到 diagnostic/definition/hover。`handshake` 是 crate 中唯一以**客户端**身份走 stdio 的地方。
- **懒索引轮询**：模块注释说明 `didOpen` 只是排队，后台读取文件并跟随 include；在两者之间到达的查询合法地回答“还没声明”，测试如果只问一次，就是在断言调度而不是语义。因此用带 deadline 的轮询，直到拿到可接受的答案。
- `support.rs::Server::ask_until`：每个重试使用**新的 request id**，避免把上一次的答案当成本次；遇到 `-32801`（内容已变）或 `result == null` 时等待 50ms 重试，直到 `TIMEOUT`。`ask_until_it` 接受一个 `accept` 谓词，用于“答案非空但不完整”的场景（例如补全返回空列表且 `isIncomplete: true`，需要继续问）。
- `fixtures.rs` 定义 `TIMEOUT = 120s`、`STD_LIBRARY_TIMEOUT = 180s`；注释说明 deadline 是上限而不是等待时间，并记录过“全 workspace 并行跑时 30 秒不够”的 flake。
- `Server` 会**应答 server→client 请求**（`workspace/configuration`、`window/workDoneProgress/create`、`client/registerCapability` 等），否则测试测到的是“停在等客户端回复的 server”；`refuse_registrations` 可模拟客户端拒绝注册；`configuration_requests`/`configuration_answers`/`server_requests` 记录交互。
- `pull_diagnostics` 走 `textDocument/diagnostic`，要求结果必须是带 `items` 的 report，而不是 `null`；模块注释解释“以前 push 和 pull 两条通道会给同一答案，屏幕会拿着过期文本的答案”。
- 测试按协议区域分文件：`diagnostics`、`completion`、`header_context`、`hover`、`navigation`、`features`、`projects`、`inactive`、`inlay`、`file_context`。每个文件使用 `fixtures.rs` 的共享源码常量，避免各自造 `Project`/`Server`。

#### 1.3.2 其他真实进程测试

| 文件 | 测试/断言方式 | 值得借鉴的点 |
|---|---|---|
| `progress.rs` | 启动真实 `cpp_ls`，发送 `initialize`（声明 `workDoneProgress`）+ `didOpen`；从 stdout 读帧，统计 `$/progress` 的 `begin`/`report`/`end`；应答 `workspace/configuration`；排空 stderr；最后 `kill` + `wait` 回收子进程 | 断言 wire 上的 progress **闭合**，而不是问状态栏；注释记录 bug：删掉 pass 时把 `end` 也删了，进度条永远不结束 |
| `watch_rescan.rs` | 不声明 `workspace.didChangeWatchedFiles.dynamicRegistration`，让 server 启动 native watcher；写 120 个文件，6 轮重写 + 新建目录/文件 + 删除，等 4 秒后发 `textDocument/diagnostic`；断言日志中没有 `reloading the workspace`，有 `reconciled with the disk`/`asking the disk what moved`，且请求得到 report | watcher storm/目录新增不触发整库 reload，而是 reconcile；断言“服务继续应答” |
| `latency.rs` | 仅在 release 下运行（`not_the_product()` 在 `cfg!(debug_assertions)` 时直接返回）；预算 `UPDATE_BUDGET=1s`、`COMPLETION_BUDGET=2.5s`、`STEADY_BUDGET=50ms`、`STEADY_FROM=9`；同时断言 server 自报的 `AnalysisState::worst_write_hold` 和请求延迟 | 区分“锁等太久”和“请求自身慢”；预算来自 release 测量并留足余量；debug 不测性能 |
| `idle.rs` | 真实 server 打开文件、等 workspace 稳定，然后观察 wire：idle 时不发 `workspace/*/refresh`/`publishDiagnostics`；一次编辑只产生有界 refresh，不形成 pull/refresh 循环 | “空闲不打扰客户端”是 flow 性质，单测看不到，必须看 wire |
| `diagnostics_stable.rs` | 编辑后立即 pull 与再次 pull，断言诊断不闪空；注释记录 bug：编辑丢弃 cooked reading → pull 返回空 report（被客户端当成 clean）→ cook 完成后 refresh 又出现 | 空结果与“文件干净”必须区分；pull 后不能把未完成读成 clean |
| `a_header_language.rs` | 同一个 `.h`，仅改变客户端 `didOpen` 的 `languageId`（C vs C++），断言 C++-only 诊断出现/消失；注释记录 redis 8.x 上 73 条 `cstyle-cast` 误报 | 客户端 languageId 是 `.h` 语言判定的证据；header 不能只按扩展名猜 |
| `formatter_choice.rs` | 三种配置：内置 formatter、PATH 上的程序、不存在的程序；断言内置结果、外部 stdout 结果、回退时只警告一次 | 配置选择/回退/警告是 wire 可见行为，用真实进程测 |
| `global_allocator.rs` | 读 `crates/*/src` 下所有 `.rs`，断言 binary 直接安装 `MiMalloc`，且没有 `impl GlobalAlloc`；测试内允许 counting allocator | 架构约束写成测试；源码扫描 + 明确允许范围 |
| `no_global_state.rs` | 扫描 `thread_local!`（禁止）和 `static ... OnceLock<Mutex/RwLock>`（只允许 `ALLOWED` 中三个文件，每个写理由）；新增必须加理由 | allowlist 让“例外”变成 review 决策，而不是悄悄放过 |
| `api_style.rs` | 扫描 `src/sema/**/*.rs`，禁止 `CppSyntaxKind::from(...) == ...` 和 `.rfind`/`split_whitespace`（除非在 `NO_TYPED_NODE`/`SPELLING_FILES` 白名单） | 防止已经消灭的“字符串猜结构”回归 |
| `style_checks.rs` | 诊断码名/枚举/`ALL` 往返；未实现规则测试 `#[ignore]` | 代码清单和名称往返；未实现规则不假装通过 |

---

### 1.4 cpp_ls 测试思路小结

1. **按证明力分层**：内存工程测语义规则，`DiskFiles` 测配置/发现/持久化，真实进程测装配与协议。
2. **行为命名 + 真实来源**：测试名是行为句；注释写真实项目/报告、测量数字和 bug 机理。
3. **精确、可诊断**：结构化断言、失败消息带实际值；负例与正例成对；`Known` 三态明确区分。
4. **增量/缓存测试**：持久化、refinement、header context 切换都验证“复用”和“失效”两侧。
5. **协议测试的工程细节**：deadline 轮询、新 id、`-32801`/null 重试、应答 server→client 请求、排空 stderr、kill+wait。
6. **架构约束测试**：源码扫描 + allowlist + 理由；全局状态、分配器、字符串解析都可被 CI 拦住。
7. **性能单独门禁**：release-only、预算宽松、锁持有与请求延迟分开断言。

---

## 2. Norn 测试架构

### 2.1 规模与组织

**证据**：`norn@d10faa920fcd:crates/si-core/src/*.rs`、`crates/si-cli/src/setup.rs`、`crates/si-cli/tests/*.rs`。

- `si-core/src` 内联 `#[test]` 实测 180 个，`si-cli/src/setup.rs` 1 个，共 181 个；全部是源文件底部的 `#[cfg(test)] mod tests`，使用文件内私有 helper（如 `link.rs` 的 `graph`/`expanded`/`targets`/`callees`，`units.rs` 的 `told`/`told_under`/`again`，`mask.rs` 的 `transparent`/`masked`，`session.rs` 的 `Dir`/`shape`/`opened`）。
- `si-cli/tests/` 有 5 个集成测试文件、12 个 `#[test]`：`lsp_ready.rs`（2）、`lsp_relation.rs`（2）、`live_callers.rs`（1）、`mcp.rs`（6）、`setup.rs`（1）。它们都启动真实 `norn` 二进制，走 stdio/JSON-RPC/JSON-lines。
- `si-core` 没有 `tests/` 目录；未发现独立的 dev-dependencies 段，测试复用普通依赖（`serde_json` 等）。
- 测试模块按源文件主题分布：`link.rs` 53、`session.rs` 43、`mask.rs` 21、`units.rs` 19、`cond.rs` 11、`expand.rs` 9、`extract.rs` 7、`builds.rs`/`scope.rs`/`search.rs` 各 3、`value.rs`/`model.rs`/`names.rs`/`kbuild.rs` 各 2。

### 2.2 内联单元测试主题与典型用例

| 文件 | 主题 | 典型测试/断言 |
|---|---|---|
| `cond.rs` | `#if` 条件求值、配置/构建文件、编译器宏、Kconfig | `a_condition_is_worked_out_as_c99_has_it` 用大表覆盖整数常量（十进制/八进制/十六进制/二进制/后缀）、无符号运算、字符常量、运算符优先级、短路、除零/移位越界、函数宏参数、`defined`；期望值是 `Tri::{True,False,Unknown}`。`conditions_hold_fail_or_are_not_known` 覆盖 `defined(HAVE_Z)` 未知、`defined(HAVE_Z) || defined(CONFIG_SMP)` 为 True、`&& defined(CONFIG_DEBUG)` 为 False、`SOME_MACRO(1,2) && 0` 为 False、`SOME_MACRO(1,2) || 0` 为 Unknown、括号不平衡为 Unknown。`what_the_build_does_not_define_can_be_assumed_undefined` 覆盖 `assumeUndefined` 前缀与 `*`。 |
| `mask.rs` | 宏屏蔽、条件区间、透明宏、`blank` 等长 | `blanking_keeps_offsets_and_reports_references` 断言 `masked.len() == src.len()`、去掉空格后的文本等于预期、`Event::Ref` 列表精确；`branches_the_build_does_not_compile_are_passed_over` 断言 masked 长度与换行数不变，逐个名字检查是否保留（`wide/narrow/none/win/nested/unix_/maybe/dead/always`），并断言只记录编译分支的 `#define`；`what_a_file_defines_settles_its_own_conditions_below` 断言文件内 `#define/#undef` 顺序对后续 `#if` 生效；`directives_are_hidden_only_where_the_grammar_rejects_them` 断言只有语法拒绝的指令行被隐藏；`attribute_macros_are_transparent_through_chains`、`constexpr_and_standard_attribute_macros_are_transparent` 覆盖透明宏链。 |
| `units.rs` | 跨编译单元的条件结论、include guard、include 查找、增量重算 | `ifs_around_code_alone_are_worked_out_again_from_who_reads_the_file` 构造多文件编辑，比较 `Tree::again`（增量）与 `read_tree`（fresh）结果相等；`a_header_read_two_ways_is_left_open_where_they_differ` 断言同一 header 被不同编译方式读取时，分歧条件保持开放（`[]`）；`a_default_is_no_include_guard` 断言“`#ifndef X` + `#define X` 作为默认值”不是 include guard；`an_include_guard_after_an_include_is_one_all_the_same`；`of_two_headers_an_include_may_mean_the_one_beside_those_read_is_read`/`...where_the_sources_include_from...` 覆盖同名 header 的查找顺序。 |
| `extract.rs` | 文件语言判定（C/C++/header/inl）、注释不计 | `a_source_is_cpp_by_its_name` 断言 `.cc/.cpp/.hpp` 为 C++、`.c` 即使含 `namespace` 也不是；`a_header_is_cpp_by_what_it_says` 断言 `.h` 按内容（`namespace`/`template`/`class : public`/`std::string`/`extern "C++"`）判定；`what_a_c_header_says_only_for_cpp_does_not_make_it_cpp` 断言 `#ifdef __cplusplus` 里的 `namespace` 不算；`c_words_that_are_cpp_keywords_are_not_cpp` 断言 `struct class`/位域 `public`/`asm ... :::` 不误判；`code_in_a_comment_does_not_count` 断言注释里的 C++ 关键字不算；`a_file_for_including_is_judged_by_what_it_says` 覆盖 `.inl`。 |
| `link.rs` | 名字解析、静态可见性、同名成员、宏展开后的调用、函数指针/成员/局部变量赋值、include 查找、C++ 类型 | `a_static_function_is_visible_to_a_file_that_includes_it`：`gas/a.c` include `gas/impl.c` 后能解析 `static helper`，`ld/other.c` 不能；`members_of_the_same_name_in_different_structs_are_told_apart`：`reader.run`/`writer.run` 通过参数/全局/强制转换/成员链/函数返回/局部函数指针六种方式访问，断言每个 caller 的 callee 精确集合，并断言 `do_read`/`do_write` 只绑定到各自成员；`a_macro_defined_further_down_is_not_there_yet`：kernel 风格 `#define` 顺序，断言 `class_mutex_constructor` 只有定义、调用确定；`every_branch_of_an_if_in_an_initializer_is_stored`：`#if/#elif/#else` 的 designated initializer，断言 `run` 能到达所有分支的函数指针；`calls_through_a_variable_reach_what_is_assigned_to_it`：全局函数指针被赋 `impl`/`&other`，断言 `go` 的 callee 集合；`calls_through_a_local_go_where_its_values_come_from`：局部 `f = k ? a : b`、`h = o->run`，断言候选集合；`an_include_is_looked_up_first_from_a_folder_the_includer_is_in`：`Includes::new(paths).resolve(includer, operand)`，断言 `src/rpc/mempool.cpp` 解析 `rpc/util.h` 到 `src/rpc/util.h` 而非 `src/wallet/rpc/util.h`，`drivers/a.c` 解析 `linux/kernel.h` 到 `include/linux/kernel.h`；`a_pasted_name_is_a_definition_in_each_unit_that_makes_it`：同一 header 在不同宏下生成 `entry_32`/`entry_64`，断言各自只调用自己的 helper。 |
| `expand.rs` | 宏展开器：`#`/`##`、重扫描、函数宏、每次编译的展开结果 | `pasting_stringifying_and_rescanning` 构造宏表（`CAT`/`XCAT`/`SIZE`/`NAME`/`STR`/`LOG`/`SELF`/`IF_0`/`IF_1`/`PICK_one`/`CHOOSE`/`UNIQ`/`TC` 等），对多个输入断言展开文本（如 `NAME(elf)` → `elf32`、`XCAT(elf, SIZE)` → `elfSIZE`）；`where_every_compilation_was_read_every_definition_is_read_once`；`a_qualified_name_after_else_or_an_operator_is_called_not_defined`；`pasting_stringifying_and_rescanning` 覆盖 gmock/Catch2 风格宏。 |
| `session.rs` | 保存/读回、增量更新、条件切换、宏变化重抽取、relink 范围、局部变量事实 | `a_saved_index_is_read_back_and_only_changes_are_parsed`：首次 `(loaded, extracted)=(0,3)`，读回 `(3,0)`，改一个文件 `(3,1,1)`，改宏后 `(3,2)` 只重抽 `a.h`/`b.c`，删除/新增 `(removed, added, files)`；`a_file_said_to_change_that_did_not_is_not_parsed_again`：mtime 变了但内容没变 → `(changed, extracted)=(0,0)`；`a_relink_resolves_again_only_what_an_edit_can_change_and_makes_the_same_graph`：每次编辑断言 `stats.resolved_files` 精确值，并断言 `layout(graph)` 与全量重建相同；`compile_conditions_decide_which_branches_are_indexed`：未配置时两分支都在，配置后只保留编译分支，断言 `facts.undecided`/`inactive` 区间；`parameters_and_local_variables_are_kept_with_their_uses`：断言参数/局部变量的行号、`param` 标志、使用行列表，且同名局部在不同函数是两个 local；`a_changed_macro_is_expanded_again_where_it_was_asked_for`：改宏后只重展开受影响的 `a.c`/`c.c`，不重展开 `b.c`；`a_loop_macro_does_not_lose_the_functions_after_it`：循环宏后面的函数不丢；`a_body_after_a_macro_with_no_type_before_it_is_the_function_it_makes`：`SYSCALL_DEFINE1` 风格宏。 |
| `value.rs`/`model.rs`/`builds.rs`/`scope.rs`/`search.rs`/`kbuild.rs`/`names.rs` | 值解析、模型序列化、构建文件探测、scope 规则、模糊搜索、Kbuild、名字表 | `a_define_is_read_with_its_lines_joined`、`a_cast_to_a_type_is_passed_over`；`refs_read_back_as_written_and_save_as_a_vec`、`a_copy_shares_until_written_and_adds_names_of_its_own`；`a_makefile_says_what_it_defines_outright`、`a_cmake_file_says_what_it_defines_outright`、`an_ide_project_gives_its_configurations`；`the_longest_enclosing_rule_decides`、`it_is_kept_in_the_tree`；`fragments_match_in_any_order_and_whole_parts_first`、`initials_and_letters_in_order_match_too`；`what_the_makefiles_build_and_what_not`；`a_name_has_one_number_and_reads_back`、`threads_agree`。 |

### 2.3 条件求值、宏、include、static 可见性、同名成员、赋值追踪：用例细节

- **条件求值（`cond.rs`）**：核心不是只测 `#if 0/1`，而是把 C99 6.10.1 的常量表达式规则做成大表：整数后缀合法性、无符号转换（`-1 > 0u` 为 True、`-1 > 0` 为 False）、字符常量（含转义、八进制、宽字符）、优先级、除零/移位越界/有符号溢出为 `Unknown`、短路（`0 && UNKNOWN` 为 False、`1 || 1/0` 为 True、`UNKNOWN ? 1 : 1` 为 True）、函数宏参数个数不匹配为 `Unknown`、`defined` 形式。`Tri` 的 `Unknown` 是显式结果，不是异常。
- **宏屏蔽（`mask.rs`）**：每个测试都检查“等长”和“行号不变”，再检查哪些名字被保留/抹掉、哪些 `Event` 被记录；透明宏通过依赖链的最小不动点判定（`attribute_macros_are_transparent_through_chains`）；`#if` 确定不编译的分支整段抹掉，未知分支保留并标记。
- **include 查找（`link.rs::an_include_is_looked_up_first_from_a_folder_the_includer_is_in`、`units.rs` 的同名 header 测试）**：用路径集合 + `resolve(includer, operand, out)` 直接断言候选列表顺序；覆盖“includer 所在目录优先于 `-I` 根”“同名 header 在多个 `include/` 下时按读取上下文选择”。
- **static 可见性（`link.rs::a_static_function_is_visible_to_a_file_that_includes_it`）**：`static` 函数只在 include 它的文件可见；另一目录的调用者不能解析到它。用 `targets(&g, caller, name)` 返回目标文件列表，断言精确集合。
- **同名成员（`link.rs::members_of_the_same_name_in_different_structs_are_told_apart`）**：不是只测 `p->run` 能找到，而是覆盖参数、全局、强转、成员链、函数返回、局部函数指针六种接收者来源；同时断言函数绑定到哪个成员（`BIND` 边的行号），防止“按名字全局弱匹配”把两个 `run` 混在一起。
- **变量赋值追踪（`link.rs::calls_through_a_variable_reach_what_is_assigned_to_it`、`calls_through_a_local_go_where_its_values_come_from`、`every_branch_of_an_if_in_an_initializer_is_stored`）**：全局/局部函数指针的候选来自所有赋值/初始化分支；条件分支的每个分支都保留；局部变量赋值 `h = o->run` 把成员里的候选带进来。断言 `callees` 的 `(callee, slot)` 对，精确到“通过哪个成员/变量”。

### 2.4 `si-cli` 真实二进制测试

| 文件 | 测试 | 启动/协议 | 轮询与断言 |
|---|---|---|---|
| `lsp_ready.rs` | `a_request_before_the_index_is_ready_does_not_break_one_after` | `norn lsp <root> --no-cache`，`NORN_RUN_DIR` 指向测试目录；`initialize`/`initialized`；stdin/stdout 手写 `Content-Length` 帧 | `didOpen` 后**立刻**发 `hover`，断言 server 在索引中也能应答；然后每 50ms 轮询 `si/status`，直到 `loading == false && symbols > 0`（60s deadline）；再发 `hover`，断言包含 `add_one` |
| `lsp_ready.rs` | `an_agents_tool_asked_through_the_editor_waits_for_the_index` | 同上；`si/mcp` 调 `tools/call` `find_callers` | 索引未完成时立刻发工具调用，断言答案最终包含 `a.c:4 in main — through member run`；通知返回 `null` |
| `lsp_relation.rs` | `a_static_function_s_callees_are_its_own_and_not_another_file_s` | 同上；`si/relation`，`direction=callees` | 两个文件各有 `static helper`，断言 `s1.c` 的 callee 是 `target`、`s2.c` 是 `leaf`；`ready()` 轮询 `si/status` |
| `lsp_relation.rs` | `callers_the_configuration_leaves_out_are_listed_when_asked_for` | `si/relation`，`direction=callers`，先不带 `excluded` 再带 `excluded:true` | 默认只列配置编译的 caller（`top`/`other`）；带 `excluded` 时额外列 `only_x`，并给出 `excludedBy` 的 `#ifdef FEATURE_X` 行号/文本 |
| `live_callers.rs` | `callers_past_the_limit_are_counted_but_not_listed` | `norn live <root> --no-cache`，stdin/stdout JSON-lines；第一行 `{"ready":true}` | `op=callers` 查 `emit`：`count > 2`、`rows.len() == count`、无 `truncated`、结果去重（`b` 通过两个 `log` 宏只出现一次）；`limit:2` 时 `count` 不变、`truncated:true`、`results` 是前缀 |
| `mcp.rs` | `an_agent_finds_calls_through_macros_and_members` 等 6 个 | `norn mcp <root> --no-cache`，JSON-RPC over stdio；`tools/list`/`tools/call` | 工具列表包含 `search_symbols`/`find_definition`/`read_symbol`/`find_callers`/`find_callees`/`find_references`/`call_tree`/`compiled_lines`；`find_callers` 找到宏调用 `via macro SEND` 和成员调用 `through member send`，`#if 0` 里的调用不算；`compiled_lines` 报“Line 6 is not compiled”；未知工具返回 `-32602`；新增文件后 sleep 300ms 再查，能看到新 caller |
| `setup.rs` | `setup_gives_each_agent_the_server_and_takes_it_out_again` | `norn setup ...`，`HOME`/`USERPROFILE` 指向临时 home，移除 `XDG_CONFIG_HOME`/`CODEX_HOME` | 安装后二进制可运行；保留用户已有配置内容；重复安装幂等（`already set up`）；`--status` 返回 JSON；`--remove` 恢复原文件；Windows CRLF 的 skill 仍识别为 Norn 的；用户自己同名的 skill 不被删除 |

**轮询与进程管理**：

- `lsp_ready`/`lsp_relation` 的 `ready()` 每 50ms 查 `si/status`，60 秒 deadline；`ask` 读到匹配 `id` 的响应为止（忽略通知/服务器请求）。
- `Server` 实现 `Drop` 时 `child.kill()`；`live_callers` 关闭 stdin 后 `wait()` 回收。
- 这些测试使用真实 `std::thread::sleep`，属于“真实二进制 smoke/e2e”范畴，不是日常纯单测。

### 2.5 Norn 测试命名、夹具与增量断言总结

- **命名**：全部是行为句，不写 `test_` 前缀；常用 `a_..._is_...`、`..._are_...`、`what_..._does_...`、`every_...`。测试名直接描述规则，例如 `a_macro_defined_further_down_is_not_there_yet`、`members_of_the_same_name_in_different_structs_are_told_apart`、`every_branch_of_an_if_in_an_initializer_is_stored`。
- **来源注释**：很多测试在注释里写真实项目形状与原因（kernel 的 `SYSCALL_DEFINE`/`for_each_cpu`、nlohmann 的条件宏、binutils 的默认值、Catch2/gmock 的宏、MSVC 的 include 链等），让后来的人知道“为什么保留这个用例”。
- **夹具**：
  - 纯函数测试用 `graph(files: &[(&str, &str)])`：`Extractor::new()` + `MacroSets::default()` + `link(&facts)`；需要宏展开时用 `expanded(files)`（先 `MacroSets::from_defines` 预扫描）。
  - 会话/缓存测试用 `Dir`：`std::env::temp_dir().join(format!("si-session-{name}-{pid}"))`，`create_dir_all`，`Drop` 删除；测试名作为 `name`，保证同进程内不同测试不撞目录。
  - 结果比较用 `shape(&Session)`（符号+边的排序文本）和 `layout(&Graph)`（按布局序列化）与 fresh session/graph 比较，断言“增量结果与全量结果逐字节一致”。
- **增量断言**：
  - `Update` 计数：`loaded`/`extracted`/`changed`/`removed`/`added`/`reused` 精确断言（`session.rs`）。
  - `stats.resolved_files` 精确断言每次编辑后重新解析的文件数（`a_relink...`）。
  - `Tree::again` vs `read_tree` 相等（`units.rs`）。
  - 宏变化后“哪些文件被重新展开”用 `take_changed()` 集合断言（`a_changed_macro_is_expanded_again_where_it_was_asked_for`）。
- **忽略测试**：`#[ignore]` 用于真实树性能/复用测试（`on_a_tree_an_index_taken_from_another_folder_s_is_the_index_made_anew`，依赖 `NORN_REUSE_TREE`/`NORN_REUSE_INNER` 环境变量）和调试探针（`print_namespace_spans`，依赖 `SI_FILE`）。这类测试不进入默认运行，只在有环境/需要时跑。

---

## 3. 测试架构总结

### 3.1 两个上游的共同模式

1. **按证明力分层，而不是堆端到端**：规则用纯逻辑/内存工程测试；装配、缓存、磁盘、协议用组件或真实进程测试。cpp_ls 的分析引擎有上千测试，但 `handshake` 仍然只保留“外壳”需要证明的部分；Norn 的 `si-core` 内联测试覆盖语义，`si-cli` 只测真实二进制协议。
2. **行为命名 + 失败可诊断**：测试名描述行为，不描述函数名；断言消息写“为什么/实际值”；模块注释写真实来源和测量数字。
3. **精确结果优先**：断言集合/顺序/结构化字段，而不是“非空”或“不 panic”；负例与正例成对出现。
4. **三态/未知是一等公民**：cpp_ls 用 `Known::Yes/No/Unknown(reason)`，Norn 用 `Tri::Unknown`；测试明确断言“未知”而不是把它当失败或猜测。
5. **增量与全量等价**：Norn 用 `shape`/`layout`/`Tree::again` vs fresh；cpp_ls 用缓存/refinement/发布版本测试验证复用与失效。
6. **协议测试要像客户端**：真实二进制、正确帧、应答 server→client 请求、轮询到可接受答案、处理 `null`/错误码/进度通知、排空 stderr、回收子进程。
7. **架构规则写成测试**：cpp_ls 的源码扫描 + allowlist 让“禁止全局状态/包装分配器/字符串猜结构”可被 CI 拦截。
8. **性能单独门禁**：release-only、宽松预算、区分锁持有与请求自身耗时；不混入日常单元测试。

### 3.2 两个上游的差异

| 维度 | cpp_ls | Norn |
|---|---|---|
| 单元测试组织 | 集成测试目标（`tests/suite/*.rs`），通过 `Session` 驱动分析 | 源文件底部内联 `#[cfg(test)] mod tests`，直接调用私有函数/结构 |
| 语义测试夹具 | `MemoryFiles`/`DiskFiles` + `Session`；有大量真实 C++ 标准库/项目夹具 | `Extractor`/`link`/`MacroSets` 直接内存；`Dir` + `Session` 测缓存/增量 |
| 条件/宏 | 走完整 cook/rendering；测试 `#if` 中宏是否进入渲染、`#undef` 时间线 | 自研 `Tri`/`mask`/`units`，条件求值表非常细；逐编译读法 |
| 增量 | 缓存/refinement/发布版本；较少“全量等价”断言 | 非常系统：`Update` 计数、`Tree::again` vs fresh、`layout` 等价、宏变化重展开集合 |
| 协议测试 | `handshake` 102 个测试，覆盖协议各区域；真实二进制 + 轮询 | `si-cli/tests` 12 个测试，聚焦 `si/status`、`si/relation`、`live`、`mcp`、`setup` |
| 架构测试 | `global_allocator`/`no_global_state`/`api_style` 源码扫描 | 主要是 `names.rs::threads_agree` 等小单元；未见同等规模的源码扫描 |
| golden | 无 | 无 |

### 3.3 对 lwclangd 的总体判断

- lwclangd 的 `TEST_STRATEGY` 已经确定“纯核心 + 边界适配器 + 窄接口”的分层，与 cpp_ls/Norn 的分层思路一致；不需要照搬 Rust 的测试组织，但应把它们的**断言纪律**和**增量等价**搬过来。
- cpp_ls 的 `handshake` 是 lwclangd `app` 端到端测试的直接参照：真实二进制、stdio、轮询、应答 server 请求、progress 闭合、子进程回收。
- Norn 的 `units.rs`/`session.rs` 是 lwclangd `workspace`/`indexer` 增量测试的直接参照：事件序列 → 增量结果 == 全量结果；精确断言重处理集合。
- 两者都没有 golden；lwclangd 仍需按 `TEST_STRATEGY` 对 `FileFacts`、树摘要、LSP 转录使用 golden，但**规则测试**可以保持内联断言，避免 golden 变成“看不懂的大 diff”。

---

## 4. 采纳/借鉴/拒绝表

| 项 | 证据（repo@commit:路径::符号） | 裁定 | lwclangd 落地/理由 |
|---|---|---|---|
| 内存工程 `MemoryFiles`/`Session` 语义测试 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/alias_qualified_members.rs::session_of` | 【采纳】 | `testkit.MemoryProject` + `analysis` 表驱动/组件测试；不写磁盘、不建 DB、不启动 LSP |
| 磁盘临时项目 `DiskFiles` + `Project`/`Dir` | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/discovery.rs::session_over`；`norn@d10faa920fcd:crates/si-core/src/session.rs::Dir` | 【采纳】 | `workspace`/`config`/`index`/`indexer` 集成测试用 `t.TempDir()`；`t.Cleanup` 清理 |
| 行为命名 + bug 来源注释 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/code_analysis_regressions.rs`；`norn@d10faa920fcd:crates/si-core/src/link.rs` | 【采纳】 | Go 测试名用 `TestXxx_Behavior`；注释写真实来源、bug 机理、测量数字；上游 bug 固化为回归用例 |
| 表驱动语义矩阵 | `norn@d10faa920fcd:crates/si-core/src/cond.rs::a_condition_is_worked_out_as_c99_has_it`；`cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/scopes.rs` | 【采纳】 | `extract`/`analysis` 用 `[]struct{name, files/source, query, want, wantCaveats, wantUnknownWhy}` |
| `Known`/`Tri` 三态与未知原因 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/alias_qualified_members.rs::where_at`；`norn@d10faa920fcd:crates/si-core/src/cond.rs::conditions_hold_fail_or_are_not_known` | 【采纳】 | `model` 的 `TUnknown{UnknownWhy}`、`Fidelity/Completeness/Caveats`；测试分别断言 Yes/No/Unknown(reason) |
| 增量结果 == 全量结果 | `norn@d10faa920fcd:crates/si-core/src/units.rs::ifs_around_code_alone_are_worked_out_again_from_who_reads_the_file`；`session.rs::a_relink_resolves_again_only_what_an_edit_can_change_and_makes_the_same_graph` | 【采纳】 | `workspace`/`indexer` 的 metamorphic 测试：同一事件序列后快照/摘要 == fresh；增量解析 == fresh 解析 |
| `Update` 计数/`resolved_files` 精确断言 | `norn@d10faa920fcd:crates/si-core/src/session.rs::a_saved_index_is_read_back_and_only_changes_are_parsed` | 【借鉴】 | 为 `workspace`/`indexer` 暴露可观测计数（loaded/extracted/changed/removed/added/reprocessed）；测试断言精确值，不靠日志字符串 |
| 真实二进制 stdio + 状态轮询 | `norn@d10faa920fcd:crates/si-cli/tests/lsp_ready.rs::a_request_before_the_index_is_ready_does_not_break_one_after`；`cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/handshake/support.rs::Server::ask_until` | 【采纳】 | `app` e2e：启动真实 `lwclangd`；查询在索引未完成时不崩；轮询 `$/progress`/状态直到 ready；再断言答案 |
| 每次重试使用新 request id | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/handshake/support.rs::Server::ask_until` | 【借鉴】 | `testkit.LSPClient.AskUntil`：新 id、deadline、50ms 间隔、`null`/错误码重试；避免把旧响应当新答案 |
| 应答 server→client 请求 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/progress.rs`；`handshake/support.rs::Server::request` | 【采纳】 | e2e harness 必须应答 `workspace/configuration`、`window/workDoneProgress/create`、`client/registerCapability`；记录并断言 server 请求 |
| `$/progress` begin/report/end 闭合 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/progress.rs::a_workspace_load_ends_its_progress_bar` | 【采纳】 | `app` e2e 断言 wire 上 begin/report/end 闭合；不只看状态栏 |
| watcher storm 不 reload，而是 reconcile | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/watch_rescan.rs::a_watcher_storm_reconciles_instead_of_reloading` | 【采纳】 | `workspace` 用 fake watcher 做确定性版本；`app` 真实 fsnotify 只做 smoke（带超时/重试） |
| 源码扫描架构约束 + allowlist | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/global_allocator.rs`；`crates/cpp_code_analysis/tests/suite/no_global_state.rs::ALLOWED`；`api_style.rs::SPELLING_FILES` | 【采纳】 | `internal/archtest`：import 边、`init()`、包级可变状态、`testkit` 泄漏；源码扫描的例外必须写理由 |
| 唯一临时目录（pid + 原子计数） | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/common.rs::a_temp_directory` | 【采纳】 | Go 直接 `t.TempDir()`；共享辅助若需自建目录，用 `t.Name()`/原子计数，禁止固定名 |
| release-only 延迟预算，锁持有与请求分离 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/latency.rs` | 【借鉴】 | 独立 benchmark/性能门禁；`-race`/日常测试不断言紧时间；区分锁等待与查询自身耗时 |
| `.h` 语言由客户端/内容决定 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/a_header_language.rs`；`norn@d10faa920fcd:crates/si-core/src/extract.rs::what_a_c_header_says_only_for_cpp_does_not_make_it_cpp` | 【采纳】 | `extract` 双 grammar 损伤比较 + `lsp`/`app` 的 `languageId` 测试；`.h` 不按扩展名猜 C |
| C99 `#if` 三态表 | `norn@d10faa920fcd:crates/si-core/src/cond.rs::a_condition_is_worked_out_as_c99_has_it` | 【借鉴】 | 一期先实现 `TEST_STRATEGY` 规定的简单常量/`#ifdef`；表驱动覆盖 `Unknown || 1`、`Unknown && 0`、除零/溢出 Unknown；完整 C99 放二期 |
| `mask` 等长/行号保持 | `norn@d10faa920fcd:crates/si-core/src/mask.rs::blanking_keeps_offsets_and_reports_references` | 【采纳】 | `extract` 的 blank 副本断言 `len` 与换行数不变、span 指向原字节；宏事件回填 |
| static 可见性、同名成员、变量赋值追踪 | `norn@d10faa920fcd:crates/si-core/src/link.rs::a_static_function_is_visible_to_a_file_that_includes_it`、`members_of_the_same_name_in_different_structs_are_told_apart`、`calls_through_a_local_go_where_its_values_come_from` | 【采纳】 | `analysis` 的候选/成员/函数指针测试；不按名字全局弱匹配 |
| 增量 guard 重算（`Tree::again`） | `norn@d10faa920fcd:crates/si-core/src/units.rs::ifs_around_code_alone_are_worked_out_again_from_who_reads_the_file` | 【借鉴】 | `workspace` 快照重算或纯 `GuardEval` 函数；测试比较增量与 fresh 的 verdicts |
| `shape`/`layout` 规范化摘要 | `norn@d10faa920fcd:crates/si-core/src/session.rs::shape`、`layout` | 【借鉴】 | `testkit` 提供规范化 facts/snapshot digest；测试比较 digest，避免暴露内部图结构 |
| `#[ignore]` 脚手架/真实树测试 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/style_checks.rs`；`norn@d10faa920fcd:crates/si-core/src/session.rs::on_a_tree_an_index_taken_from_another_folder_s_is_the_index_made_anew` | 【借鉴】 | 仅用于环境门控/未实现规则的 `t.Skip`；长期 skipped 测试需有 issue/移除条件 |
| `live` JSON-lines 调试入口 | `norn@d10faa920fcd:crates/si-cli/tests/live_callers.rs` | 【借鉴】 | 若一期做 `lwclangd query`/`inspect` 子命令，可提供 JSON-lines 批量模式；不替代 LSP e2e |
| `setup` 幂等安装测试 | `norn@d10faa920fcd:crates/si-cli/tests/setup.rs` | 【拒绝】 | 一期没有 agent 安装/配置写入功能；若未来有 CLI 配置安装再借鉴 |
| Rust 内联 `#[test]` 组织 | `norn@d10faa920fcd:crates/si-core/src/*.rs` | 【拒绝】 | Go 按包 `_test.go` 组织；测试辅助放 `internal/testkit` |
| 无 golden/snapshot | cpp_ls 与 Norn 的测试目录 | 【拒绝】 | lwclangd 按 `TEST_STRATEGY` 对 `FileFacts`/树摘要/LSP 转录用 golden，显式 `-update`；规则用例保持内联断言 |
| 完整 C++/标准库夹具 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/handshake/fixtures.rs::STD_STRING_CPP` 等 | 【拒绝】 | 一期纯 Go、不依赖编译器/标准库头；只用合成小 fixture；真实语料放 nightly/外部 |
| 固定名临时目录 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/progress.rs`、`reported_hover.rs` | 【拒绝】 | 统一 `t.TempDir()`；避免并行测试互相删目录 |
| e2e 中的真实 `sleep` | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/watch_rescan.rs`；`norn@d10faa920fcd:crates/si-cli/tests/mcp.rs` | 【借鉴】 | 日常测试用 fake clock/轮询；真实 sleep 仅限带重试/超时的 smoke |
| 用日志字符串断言“没有 reload” | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/watch_rescan.rs` | 【拒绝】 | 优先暴露计数器/事件（`reloadCount`/`reconcileCount`）；日志断言只做辅助诊断 |
| `Session`/Graph 全量常驻内存 | `norn@d10faa920fcd:crates/si-core/src/session.rs` | 【拒绝】 | 与 D37 冲突；测试只构造内存 `Facts` 或快照，不照搬常驻架构 |
| 进程级缓存/`thread_local!` | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/no_global_state.rs::ALLOWED` | 【拒绝】 | D42 禁止包级可变状态；`archtest` 拦截 |
| Rust 单测试目标（`#[path]` 合并） | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite.rs` | 【借鉴】 | Go 天然按包编译测试；避免为每个主题建包，控制编译/链接成本 |
| 分配器包装检查（MiMalloc） | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/global_allocator.rs` | 【拒绝】 | Go 无对应机制；只借“源码扫描 + 允许范围”的方法 |
| 诊断码名称/枚举往返 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/style_checks.rs::the_style_codes_are_named_and_round_trip` | 【借鉴】 | 若二期加诊断码，用同样的 `ALL`/名称往返测试；一期无诊断 |

---

## 5. 按 lwclangd 模块的具体测试用例清单

> 说明：以下用例名是建议名，不是上游代码；输入只描述形状，不复制上游 fixture。夹具优先级遵循 `TEST_STRATEGY`：内联片段 < 内存工程 < 临时目录工程。

### 5.1 `internal/extract`

**夹具设计**：

- 单文件内联字符串（宏/guard/声明符/类型）→ 真实 parser → `FileFacts`；需要比较 AST 时用真实 gotreesitter。
- 跨文件 include/header 用 `testkit.MemoryProject`（`map[path]content`）→ parse → extract；不写磁盘。
- `FileFacts` 大输出用 golden：文件头写 grammar/version/blob SHA/fixture 名；normalize 掉绝对路径/内部指针；`-update` 显式更新。
- 断言 span 时同时断言“原始字节范围”和“blank 副本等长/换行数不变”。

| 建议用例 | 夹具/输入 | 断言/要点 |
|---|---|---|
| `TestExtract_BlankMacroPreservesOffsetsAndLines` | `#define __IO volatile` + `__IO uint32_t CCR;`；或 `__STATIC_INLINE`/`__WEAK`/`__PACKED` | blank 副本 `len` 与 `\n` 数不变；恢复出 `CCR` 符号；符号 span 指向原始字节；宏使用点记录为 `Ref` 或 blank 事件 |
| `TestExtract_MacroClassificationFixedPoint` | 透明宏链（`A`→`B`→attribute）、`##`/`#` 宏、生成声明的宏、函数宏、冲突定义 | 透明宏最小不动点分类；展开宏记录 `Site`；函数宏只索引不展开；冲突定义标 `Unknown`/不透明；使用点 blank 决策可解释 |
| `TestExtract_GuardEvaluatedAtOwnOffset` | `#ifndef X` 后紧跟 `#define X`；文件自身 include guard；`#ifndef A`/`#define B` | 条件在**条件自身偏移**求值，不因后面的 `#define X` 把区域判成 `Inactive`；自身 include guard 不计入条件 |
| `TestExtract_GuardThreeStateAndShortCircuit` | `#if UNKNOWN`、`#if 0`、`Unknown || 1`、`Unknown && 0`、更早分支未知后 `#elif 1` | 分别得到 `Unknown`/`Inactive`/`Active`/`Inactive`/`Unknown`；未知分支内容保留并标 `Undecided`；不丢分支 |
| `TestExtract_InactiveBranchKeepsFactsMarked` | `#if 0` 内含不平衡花括号/声明；`#endif` 后还有声明；`#pragma once` 在 `#if 0` 内 | 后续声明仍能解析；死分支 facts 保留并标 `Inactive`；死分支不产生跨文件引用；`#pragma once` 不生效 |
| `TestExtract_IncludeRawEdges` | quoted/angled/宏 include/`#include_next`/未解析 include | 保留 `raw_norm`/`tail_key`/`angled`/line/guard；未解析不是错误；`#include MACRO` 直接 unresolved；resolved 目标只作附加事实 |
| `TestExtract_HeaderLanguageByContentAndHint` | `.h` 含 `namespace` 仅在 `#ifdef __cplusplus` 内；注释含 `class`/`template`；C 代码用 `class` 作标识符/位域 | `#ifdef __cplusplus` 内的 C++ 词不算；注释不算；C 关键字误用不判 C++；双 grammar 损伤比较，平手用 hint；`(contentHash, lang)` 缓存键 |
| `TestExtract_DeclaratorMatrix` | `int *a[10]`、`int (*p)[10]`、`int (*fp)(int)`、`int *f(int)`、嵌套括号、多 declarator、bitfield | 结构化 `Type` 分别为 `Array(Pointer(int))`、`Pointer(Array(int))`、`Pointer(Function(...))`、`Function(Ret=Pointer(int))`；不依赖内部 AST 形状 |
| `TestExtract_SplitByDirective` | 字段/返回类型在 `#if`/`#else` 两个分支不同 | 标 `SplitByDirective`，不任意取一支；hover/analysis 知道类型不可靠 |
| `TestExtract_CleanFlagPerSymbol` | 一个声明有 parse error，兄弟声明干净；错误落在类型部分/template 头 | `Clean` 按“包含 name 的最内层声明节点”判定；只标受影响符号，不整文件标脏；记录 `ParseErrors`/范围 |
| `TestExtract_ScopeAndStaticLinkage` | 文件/函数/块/for/if/while/prototype/record 作用域；`static`/`extern`；shadowing | 作用域层级/源码顺序正确；参数只绑定一次；`static` 标内部链接；`for` 初始化变量离开循环不可见 |
| `TestExtract_DeterminismAndImmutability` | 同一输入跑两次；extract 后喂 analysis | 两次 facts 深度相等；facts 不被 analysis 修改；输出顺序稳定；span 在原文件长度内 |
| `TestExtract_FuzzSpansInBounds` | 任意字节 + C/C++ 两种语言 | 不 panic；所有 span 在 `[0,len]`；`ParseErrors` 有限；错误恢复后仍返回 partial facts |

### 5.2 `internal/analysis`

**夹具设计**：

- 纯 `Facts` 接口：手工构造 `model.FileFacts`（符号/作用域/宏/include/guard）或 `testkit.MemoryProject` 经 `extract` 得到 facts map；不启动 parser/SQLite/LSP。
- 表驱动结构：`name`、`files`/`facts`、查询 `(file, offset, kind)`、`want`（候选集合/顺序/类型）、`wantCaveats`、`wantUnknownWhy`、`wantConfidence`。
- 对多候选断言**集合 + 顺序**；对 `Known` 断言三态和原因；对空结果断言 `Answered/Fidelity/Completeness`。

| 建议用例 | 夹具/输入 | 断言/要点 |
|---|---|---|
| `TestAnalysis_StaticVisibility` | `a.c` include `impl.c`（`static helper`）；`other.c` 也调用 `helper` | `a.c` 的 caller 解析到 `impl.c` 的 `helper`；`other.c` 不解析到；`static` 符号不跨文件 |
| `TestAnalysis_SameNamedMembersDifferentStructs` | `reader.run`/`writer.run`；通过参数、全局、强转、成员链、函数返回、局部函数指针访问 | 每个 caller 的 callee 精确集合；函数只绑定到对应成员；不出现“按名字全局匹配” |
| `TestAnalysis_MacroDefinedLaterNotVisible` | 使用点在前，`#define` 在后；宏生成函数名 | 使用点不解析到后面的定义；定义只在定义处/包含处可见；宏展开结果按编译上下文 |
| `TestAnalysis_AllIfBranchesInInitializer` | `#if/#elif/#else` 的 designated initializer 初始化函数指针表 | 所有分支的函数指针都进入候选；带 guard 状态/caveat；不因一个分支被选中而丢其他分支 |
| `TestAnalysis_VariableAssignmentTracking` | 全局/局部函数指针赋 `a`/`b`；`h = o->run` 之后调用；条件赋值 | 候选来自所有赋值/初始化分支；断言候选集合与“通过哪个成员/变量”；不首匹配 |
| `TestAnalysis_ConditionEvalTable` | C99 `#if` 表达式表：整数/字符/无符号/优先级/短路/除零/移位/`defined`/函数宏 | 期望 `Tri`；`Unknown || 1` 为 True、`Unknown && 0` 为 False、更早分支未知后仍 Unknown；不把 Unknown 当 False |
| `TestAnalysis_IncludeLookupOrder` | `src/rpc/mempool.cpp` include `rpc/util.h`，存在 `src/rpc/util.h` 与 `src/wallet/rpc/util.h`；`drivers/a.c` include `linux/kernel.h` | 先 includer 目录 → 显式 `-I` → `include_roots_above` → fuzzy；断言选中的路径；裸名（`<vector>`）拒绝；quoted 唯一裸名例外 |
| `TestAnalysis_HeaderContext` | header + 两个 includer；sibling `.c`；`[header_context]`；读者 override | `sites` 按 includer 路径排序且 resolved 优先；最浅 root 生效；override 可切换；失效/陈旧 override 回退；切换 context 丢弃 summary/config memo |
| `TestAnalysis_CandidateRanking` | 同名符号在词法作用域/同文件/include 闭包/同工作区/库 root；guard Active/Unknown/Inactive；definition/declaration | 排序元组符合 §5.5：可见性层级 → guard → 查询偏好 → 签名匹配 → 路径接近度；并列按字典序；带 `Exact/Strong/Weak/Heuristic` 与证据来源 |
| `TestAnalysis_EvidenceAndEmptyResult` | 索引未完成、parse error、guard Unknown、`headers_only` 库、排除路径 | 空结果不直接 `Known::No`；`SupportsNegativeClaim` 仅 `Resolved && ScopeTotal`；`Answered()` 区分“没跑”和“跑了但空”；`Caveats` 精确 |
| `TestAnalysis_TypeMatrix` | 声明符矩阵、typedef 链/环、qualifiers、`auto`/`__auto_type`、`new T`、重载集返回一致、`make_shared`/`make_unique`、smart pointer | `TUnknown{UnknownWhy}` 精确；`auto&&` Unknown；`auto*` 校验；重载返回不一致则 Unknown；别名拼写保留 |
| `TestAnalysis_UnknownWhyClosed` | 每种 `UnknownWhy` 触发输入（macro/typeof-expr/parse-error/initializer/template/unresolved-typedef/depth） | 枚举封闭；hover 显示原因；不把启发式结果标 Exact |
| `TestAnalysis_DefinitionVsDeclaration` | C header 声明 → `.c` 定义；无 body；纯虚；out-of-line `Class::method`；声明跳实现/实现跳声明 | definition 优先有 body；implementation 只取 body；无 body 返回空；纯虚不算实现；`Class::method` 按 qualified+arity 匹配 |
| `TestAnalysis_Regression_DefinitionIsFactNotText` | C 函数定义 range 只覆盖 declarator，不以 `}` 结尾 | 实现仍能找到（按 fact `definition` 标记，不按文本猜）；回归 cpp_ls `implementation_declaration.rs` 的 bug |
| `TestAnalysis_Regression_TwoIncludesAway` | `c.cpp -> b.h -> a.h`；先断言直接 include 的符号，再断言两跳后的符号 | 两跳后的声明可见；直接 include 作为 control；回归 cpp_ls `reported_defects.rs` 的 bug |
| `TestAnalysis_Regression_OutOfLineDefinitionNamesMember` | `Pair::Mine` 的 out-of-line 定义 | 只声明 `Pair::Mine` 成员，不产生名为 `Pair` 的幽灵函数；无重复 code lens/摘要 |
| `TestAnalysis_DocumentSymbolAndLocalHighlight` | 当前文件嵌套符号；局部变量/参数引用；workspace 前缀查询 | documentSymbol 嵌套正确；documentHighlight 仅当前文件局部变量/参数；workspaceSymbol 前缀+模糊+limit；结果确定性 |
| `TestAnalysis_FactsImmutableAndOrderIndependent` | 同一 facts 以不同文件顺序输入；查询前后比较 facts | 结果稳定；facts 不被修改；未解析调用保留 `UnresolvedCall{Reason, CandidateCount}` |

### 5.3 `internal/workspace`

**夹具设计**：

- `t.TempDir()` 临时目录 + 真实文件；fake `Watcher`/`Clock`/`Pipeline`；需要真实 fsnotify 的测试单独 smoke。
- 事件序列脚本：`create/modify/delete/rename/overflow/config-change`；测试断言快照 generation、重处理集合、最终 facts 与 fresh 构建一致。
- 测试辅助 `SnapshotDigest`/`FactsDigest`（规范化路径、排序），避免暴露内部结构。

| 建议用例 | 夹具/输入 | 断言/要点 |
|---|---|---|
| `TestWorkspace_DiscoveryBounds` | root + include/exclude + 库 root；`headers_only` 扩展名；深度 12/2 万文件；priority | 只扫允许的文件；默认库只扫头文件；`headers_only=false` 才扫实现；`path_key` 规范化/Windows 折叠；root 优先级 |
| `TestWorkspace_OverlayPrecedence` | didOpen/didChange/didClose/didSave；大文件/编码；fuzzy 扫描 | overlay 优先磁盘；关闭恢复磁盘；debounce 用 fake clock；fuzzy/库扫描不读 overlay；保存后与磁盘索引一致 |
| `TestWorkspace_SnapshotIsolation` | 查询持有旧快照时更新文件；索引未完成时查询 | generation 递增；旧快照查询不受新更新影响；不完整快照空结果只能是 Unknown；快照只读 |
| `TestWorkspace_WatcherStormReconciles` | fake watcher 连续事件 + 新建目录 + 删除；多轮折叠 | 不触发整库 reload；走 reconcile/rescan；服务继续应答；事件不丢（reconcile 期间到达的事件要 arm 下一次） |
| `TestWorkspace_WatcherEvents` | create/modify/delete/rename、重复事件、overflow、非递归目录 | 每种事件语义正确；重复事件幂等；overflow 触发重扫/reconcile；fake watcher 确定性 |
| `TestWorkspace_IncludeRevalidation` | 未解析 include 后新增头文件；删除/重建头文件；root 变化 | 新头文件按 `tail_key/raw_norm` 反查并重解析；删除/创建触发相关文件重解析；root 变化只重解析 include 边 |
| `TestWorkspace_IncrementalEqualsFresh` | 一段编辑脚本（改宏、加函数、删文件、移 include、条件变化） | 每步后 `SnapshotDigest`/`FactsDigest` == fresh 构建；精确断言重处理文件集合/计数；参考 Norn `units.rs`/`session.rs` |
| `TestWorkspace_UnchangedFileNotReparsed` | mtime 变化但内容 hash 相同；内容变化 | hash 相同 → 不重解析；hash 不同 → 重解析；`Update{changed,extracted}` 精确 |
| `TestWorkspace_HeaderContextSwitch` | header + sibling `.c` + includer；切换 override；header 语言跟随 TU | 选择顺序 override → 配置 → sibling → includer BFS；切换后丢弃 summary/renderings/config memo；`.h` 不按扩展名猜 C |
| `TestWorkspace_ConfigReload` | 配置文件保存/外部修改；非法配置；新增 root | 新文件被索引；配置变更后查询看到新设置；非法通知记录日志但不杀服务；外部配置被监听 |
| `TestWorkspace_FileDeleteCascade` | 删除文件后查询符号/include；includer 重新解析 | 文件行/符号/宏/include/guard 级联删除；includer 的 include 边更新；无悬空候选 |
| `TestWorkspace_ConcurrencyRace` | 并发事件 + 查询 + 快照发布；`-race` | 无数据竞争；查询拿到一致快照；关闭/取消无 goroutine 泄漏 |
| `TestWorkspace_RealFSNotifySmoke` | 真实临时目录 + fsnotify；写文件/建目录/删除；超时/重试 | 仅 smoke；最终事件被观察到；不把真实 watcher 放日常单测 |

### 5.4 `internal/lsp`

**夹具设计**：

- `net.Pipe`/内存传输 + 手写 JSON-RPC 帧 + fake `Service`；不 import `analysis`/`workspace`/`index/sqlite`/`parse`。
- 生命周期/取消/并发用 channel/barrier 控制时序；超时只作防挂死；`-race`。
- 转录 golden：请求/响应 JSON 序列，normalize 时间戳/ID/绝对路径；保留方法、错误码、结果范围、capabilities。

| 建议用例 | 夹具/输入 | 断言/要点 |
|---|---|---|
| `TestLSP_LifecycleStateMachine` | initialize 前请求、重复 initialize、shutdown 后请求、exit/EOF、参数错误、未知方法 | 初始化前 `-32002`；shutdown 后 `-32600`；参数错误 `-32602`；未知方法 `-32601`；`initialize` 只允许一次；capabilities 只声明已实现能力 |
| `TestLSP_CancelRegisteredBeforeGoroutine` | 请求后立刻 cancel、排队 cancel、in-flight cancel | cancel 在启动请求 goroutine **之前**注册；返回 `-32800`；不泄漏 cancel 条目；请求后立刻 cancel 不丢 |
| `TestLSP_ShutdownStillReadsCancel` | in-flight 请求未完成时 shutdown，同时发 `$/cancelRequest` | shutdown 另起 goroutine 等 in-flight；读循环仍处理 cancel；回复后再退出 |
| `TestLSP_MaxInFlightAndTimeout` | 4 个并发槽 + 第 5 个请求；15s 超时；慢 handler | 上限生效；排队/超时行为确定；错误码 `-32800/-32802/-32603` 映射正确；不阻塞 hover/definition |
| `TestLSP_Framing` | 分片读 `Content-Length`、多消息、UTF-8 多字节长度、非法 header/JSON | 正确解析/错误响应；fuzz 帧解析不 panic；UTF-8 按字节长度 |
| `TestLSP_URIMapping` | Windows 盘符/UNC/空格/`#`/非 ASCII；UTF-16 位置；CRLF；越界位置 | URI 往返正确；`byte ↔ (line, UTF-16 col)` 正确；CRLF 两字符换行；越界位置有明确错误 |
| `TestLSP_NotificationOrder` | `didOpen`/`didChange` 后立刻发 hover/definition/completion | 通知在读循环内同步应用；后续请求看到更新后的文档（参考 cpp_ls `a_completion_sees_the_keystroke_that_asked_for_it`、grepnavi） |
| `TestLSP_ResultMapping` | 空/多候选/unknown/caveat；宏 hover；implementation 仅 body；documentSymbol 嵌套；documentHighlight 局部 | LSP 结构正确；不把 unknown 伪装精确；空结果带 `Answered/Fidelity/Completeness` 语义；多候选顺序确定 |
| `TestLSP_QueryGuard` | 光标在注释/字符串/关键字上 | 返回空/无结果，不启动语义查询；与 grepnavi 的 `wordAt` 守卫一致 |
| `TestLSP_GoldenTranscript` | initialize/didOpen/definition/hover/documentSymbol/didChange/cancel/shutdown/exit 的 JSON 序列 | normalize 后与 golden 一致；显式 `-update`；golden 不出现绝对路径/时间戳/易变 ID |
| `TestLSP_NoSemanticDependency` | fake `Service`；`archtest` 检查 import | `lsp` 不 import `analysis`/`workspace`/`index/sqlite`/`parse`；语义正确性不在本包测 |
| `TestLSP_CapabilitiesOnlyImplemented` | initialize 返回 capabilities；对未实现方法发请求 | 只声明已实现能力；未实现方法正确拒绝；能力声明与 handler 表一致 |

### 5.5 `internal/app` 与 `cmd/lwclangd`

**夹具设计**：

- 临时工作区 + 真实组件 + 真实二进制 stdio；每个测试独立临时目录；`t.Cleanup` 关闭/杀死并等待子进程。
- 测试客户端：读帧、发请求/通知、`AskUntil`（deadline + 新 id）、应答 server→client 请求、排空 stderr、记录日志。
- e2e 只保留关键路径；重活（watcher storm、延迟、真实语料）放独立 smoke/nightly。

| 建议用例 | 夹具/输入 | 断言/要点 |
|---|---|---|
| `TestApp_StdioHappyPath` | 真实 `lwclangd serve --stdio`；initialize → initialized → didOpen → definition/hover/documentSymbol → didChange → cancel → shutdown/exit | 每个请求得到正确结果；stdout 只有 JSON-RPC；日志走 stderr；退出码正确 |
| `TestApp_QueryBeforeIndexReady` | 大一点的项目；didOpen 后**立刻**发 hover/definition；再轮询 `$/progress`/状态到 ready | 索引未完成时请求不崩、返回可解释结果；ready 后再查得到正确符号；参考 Norn `lsp_ready.rs` 和 cpp_ls `ask_until` |
| `TestApp_ProgressClosure` | 真实 server；统计 wire 上的 `$/progress` | 每个 begin 都有 report/end；begin 数 == end 数；应答 `workspace/configuration`/`window/workDoneProgress/create`/`client/registerCapability`；排空 stderr；kill+wait 子进程 |
| `TestApp_IndexCLI` | `lwclangd index` 全量/增量；损坏 DB；schema 不匹配；`version` | 索引文件数/状态正确；增量只处理变化；损坏/schema 不匹配重建；退出码正确 |
| `TestApp_ConfigCLI` | 显式 `--config`、默认配置、错误配置；缓存目录；重复运行 | 配置生效/错误退出码；缓存路径正确；重复运行增量索引；不把配置错误当成功 |
| `TestApp_SignalShutdown` | 发 SIGINT/取消；有 in-flight 请求 | 关闭 Store/Parser/Tree/Watcher；退出码正确；不泄漏子进程/文件锁 |
| `TestApp_WatcherSmoke` | 真实 fsnotify；写风暴 + 新建目录 + 删除；发 diagnostic/definition | 不整库 reload（看计数器/事件）；服务继续应答；超时/重试；仅 smoke |
| `TestApp_LatencyBudget` | release 构建；索引填充中发 completion/hover；steady 后再发 | 区分锁持有与请求自身耗时；预算宽松；仅 nightly/性能门禁；debug 跳过 |
| `TestApp_IdleNoChatter` | 打开文件、等稳定、观察 wire；一次编辑 | idle 不发 refresh/publish；一次编辑有界 refresh、不形成循环 |
| `TestApp_ConfigReloadFromEditor` | 编辑器保存 `.lwclangd.toml`；外部配置文件修改 | 配置重载；新增文件被索引；请求看到新设置；外部配置被监听 |
| `TestApp_HeaderLanguageFromClient` | 同一 `.h`，`didOpen` 的 `languageId` 分别为 C/C++ | C++-only 结果/诊断出现/消失；参考 cpp_ls `a_header_language.rs` |
| `TestApp_ShutdownExitsProcess` | shutdown 后客户端保持 stdin 管道打开 | 进程结束；不等待客户端关管道；参考 cpp_ls `projects.rs` 的 `a_shutdown_ends_the_process_while_the_client_keeps_the_pipe` |

### 5.6 `internal/testkit`

**夹具设计**：手写、确定性、无全局可变状态；只被 `_test.go` import；`archtest` 检查泄漏。

| 建议内容 | 说明/断言 |
|---|---|
| `MemoryProject` | `map[path]content` → parse/extract → `Facts` map；支持多文件 include/header context；不写磁盘；测试可断言 facts 不被修改 |
| `TempProject` | 基于 `t.TempDir()`；写文件/目录/配置；`t.Cleanup` 删除；可选 `pid+counter` 唯一命名（不共享固定目录） |
| `fakeWatcher`/`fakeClock`/`fakeStore`/`fakeService`/`fakePipeline` | 手写、确定性；不依赖真实时间/网络/随机；可注入事件序列/延迟/错误；`fakeClock` 控制 debounce |
| `FactsBuilder`/`FactsLoader` | 手工构造最小 `FileFacts`（符号/作用域/宏/include/guard/type）供 `analysis` 表驱动；或从 `extract` 结果加载 |
| `Golden` | 读写 `testdata/*.golden`；`-update` 显式；normalize 路径/ID/时间戳/generation；diff 可读 |
| `SnapshotDigest`/`FactsDigest` | 规范化排序后的摘要（类似 Norn `shape`/`layout`）；用于增量 vs fresh 等价断言，不暴露内部结构 |
| `LSPClient` | 手写 `Content-Length` 帧；`Request`/`Notify`；`AskUntil`（新 id、deadline、50ms、可接受谓词、`null`/错误码重试）；应答 server→client 请求；排空 stderr；`KillAndWait` |
| `StoreContract` | 同一套 `index.Store` 用例跑 SQLite 和未来实现；`ReplaceFile`/`DeleteFile`/查询/事务/级联/generation |
| `ParseRuntimeContract` | 同一套树摘要/增量/limits/UTF-16/生命周期测试跑 gotreesitter 和 cgo 回退 |
| `ArchTest` | import 图（`go list -deps`/`go/packages`）；`init()`/包级可变状态源码扫描；`testkit` 不被生产代码 import；源码扫描 allowlist（例外必须写理由） |
| `Corpus` | 小型确定性 fixture 进仓库；大型/第三方语料放外部路径；许可证/脱敏检查；任务集+标准答案（T4 方向） |

### 5.7 跨模块/非功能（简要）

- `internal/text`：编码/位置转换表驱动 + fuzz；CRLF/UTF-16/非 BMP/非法字节；与 `lsp`/`extract` 共用 fixture。
- `internal/parse`：grammar blob SHA + tree digest golden；增量 vs fresh；limits/stopped early；生命周期；query 并发；fuzz。
- `internal/config`：TOML/`compile_commands.json` 夹具；默认值/覆盖/非法值；Windows 路径/大小写；CDB 交集与 mtime+size 重载。
- `internal/index`/`index/sqlite`：`Store` 契约 + 事务回滚/级联/raw include 反查/generation/并发；`t.TempDir()` 独立 DB。
- `internal/indexer`：fake `Store`/`Pipeline` 测去重/worker/取消/进度/错误传播；真实组件集成；`-race`；benchmark 单独。
- 非功能：fuzz 分层（PR 短跑 + nightly 长跑）、`-race`、benchmark/RSS/MemoryReport、真实语料评估、Windows 原生 CI；性能预算不混日常单测。

---

## 6. 未决问题

1. **golden 边界**：cpp_ls/Norn 都没有 golden；lwclangd 需要为 `FileFacts`/树摘要/LSP 转录建 golden，但哪些字段进 golden、如何 normalize（路径/ID/generation/时间戳）、是否对 `FileFacts` 全量还是只对关键字段，仍需在 Phase 0 定稿。
2. **增量等价的断言接口**：Norn 直接比较 `shape`/`layout`/`Tree::again`；lwclangd 的 `workspace` 快照/`indexer` 结果如何暴露“规范化摘要”给测试，而不把内部结构变成公共 API？需要设计 `testkit` 的 digest/快照比较器。
3. **条件求值范围**：一期 `TEST_STRATEGY` 只要求简单常量/`#ifdef`；是否要引入 Norn 风格的完整 C99 表（无符号/字符/短路/宏函数）作为表驱动测试，还是只测一期子集并把完整表留到二期？需要与 `extract`/`analysis` 的实现边界对齐。
4. **`.h` 双 grammar 与客户端 `languageId` 的优先级**：cpp_ls 用客户端 `languageId` 覆盖；Norn 按内容判定。lwclangd 需要明确“客户端声明 > 配置 > 内容/损伤比较 > hint”的顺序，并写成 `extract`/`workspace`/`lsp` 三层一致测试。
5. **源码扫描 archtest 的误报控制**：cpp_ls 用 allowlist + 理由；Go 侧如何扫描 `init()`/包级 `var`/禁止 import 而不误伤生成代码/测试辅助？`go/packages` 还是 `go list` + AST？allowlist 放代码还是配置文件？
6. **e2e 进程与超时**：真实二进制由 `go test` 现场构建还是 `TestMain` 预构建？每个测试启动一个进程的成本、超时/重试、Windows 上 `kill`/`wait` 的语义（cpp_ls/Norn 都是 Rust `Child::kill`）；需要确定 `testkit` 的进程管理接口。
7. **轮询 vs fake clock**：cpp_ls/Norn 的 e2e 用真实 50ms 轮询/sleep；`TEST_STRATEGY` 要求日常测试不用真实时间。哪些 e2e 允许真实 deadline，哪些用 fake clock/状态注入？需要给出明确分层（PR 少量 e2e vs nightly smoke）。
8. **“没有 reload/没有多余工作”的断言方式**：cpp_ls 看日志字符串（`reloading the workspace`）；lwclangd 是否在 `workspace`/`app` 暴露计数器/事件（`reloadCount`/`reconcileCount`/`reprocessedFiles`）供测试断言？这会影响生产 API 的最小暴露面。
9. **`#[ignore]` 脚手架的取舍**：cpp_ls 用 `#[ignore]` 保留未实现规则/已知失败；lwclangd 是否允许长期 `t.Skip`？若允许，需要 issue 编号和移除条件；否则应删除未实现测试，避免“永远不跑的测试”。
10. **真实语料 fixture 的许可证/脱敏**：cpp_ls/Norn 的测试注释引用 nlohmann、kernel、curl、Redis、binutils 等真实项目；lwclangd 的小 fixture 是否允许引用这些形状？需要明确“只写合成形状，不复制源文件”的规则，以及大型语料的外部路径/许可证检查。
11. **性能预算的数值**：cpp_ls 的 `UPDATE_BUDGET=1s`/`COMPLETION_BUDGET=2.5s`/`STEADY_BUDGET=50ms` 来自其 release 测量；lwclangd 的 200MB/查询延迟目标尚未在真实语料上校准（`TEST_STRATEGY` 待验证），预算测试应在校准后再设，避免拍脑袋。
12. **测试代码预算**：`IMPLEMENTATION_MAP` D44 给一期测试 2–3k 行；上述用例清单远超该预算时，需要按 `TEST_STRATEGY` §7.5 的优先级裁剪（extract/analysis 表驱动与 golden > index 契约 > parse digest > lsp 生命周期 > workspace/config > e2e）。
13. **`testkit` 契约套件位置**：`index.Store` 契约放 `internal/testkit/storetest` 还是 `internal/index/storetest`，`parse.Runtime` 契约放哪里；需与 `archtest` 的“testkit 只被 `_test.go` import”规则一起定。
14. **是否提供 `query`/`inspect` 调试 CLI**：Norn 的 `live` JSON-lines 与 cpp_ls 的 `cpp_inspect` 都便于测试/agent；lwclangd 一期是否实现 `lwclangd query`（`B2-cppls.md` 建议子集），会影响 `app` 测试入口和 `testkit` 的复用方式。

---

## 7. 证据索引

| 结论 | 证据 |
|---|---|
| cpp_ls 单测试目标与链接成本理由 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite.rs`、`crates/cpp_code_analysis/tests/suite.rs` |
| 唯一临时目录 helper 与 flake 记录 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/common.rs::a_temp_directory` |
| 分析层 86 文件/1311 测试、`params.rs` 3 测试 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/`、`crates/cpp_code_analysis/tests/params.rs` |
| 内存工程/磁盘工程夹具 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/alias_qualified_members.rs::session_of`、`discovery.rs::session_over`、`inactive_regions.rs::session_of` |
| 缺陷回归文件 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/code_analysis_regressions.rs`、`reported_defects.rs`、`reported_hover.rs`、`crates/cpp_ls/tests/suite/implementation_declaration.rs` |
| 条件宏渲染回归 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/conditional_environment.rs::a_definition_inside_an_if_reaches_the_rendering`、`a_macro_defined_at_the_top_and_undone_at_the_bottom_is_in_force_in_between` |
| header context/库/发现回归 | `cpp_ls@7b95635ae8c0:crates/cpp_code_analysis/tests/suite/header_context.rs`、`library_config.rs`、`discovery.rs` |
| 协议轮询与 server 请求应答 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/handshake/support.rs::Server::ask_until`、`ask_until_it`、`pull_diagnostics`；`handshake/mod.rs` |
| 协议超时常量 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/handshake/fixtures.rs::TIMEOUT`、`STD_LIBRARY_TIMEOUT` |
| progress 闭合 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/progress.rs::a_workspace_load_ends_its_progress_bar` |
| watcher storm reconcile | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/watch_rescan.rs::a_watcher_storm_reconciles_instead_of_reloading` |
| release-only 延迟预算 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/latency.rs` |
| idle 不打扰 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/idle.rs::an_idle_session_sends_the_client_nothing` |
| 诊断不闪空 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/diagnostics_stable.rs::a_finding_does_not_vanish_between_first_and_second_pull` |
| `.h` 语言由客户端决定 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/a_header_language.rs::a_header_the_client_calls_c_is_not_judged_by_cpp_rules` |
| formatter 选择/回退 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/formatter_choice.rs` |
| 源码扫描架构约束 | `cpp_ls@7b95635ae8c0:crates/cpp_ls/tests/suite/global_allocator.rs`、`crates/cpp_code_analysis/tests/suite/no_global_state.rs`、`api_style.rs` |
| Norn 181 内联测试/12 集成测试 | `norn@d10faa920fcd:crates/si-core/src/*.rs`、`crates/si-cli/src/setup.rs`、`crates/si-cli/tests/*.rs` |
| C99 条件求值表 | `norn@d10faa920fcd:crates/si-core/src/cond.rs::a_condition_is_worked_out_as_c99_has_it`、`conditions_hold_fail_or_are_not_known` |
| mask 等长/区间/宏分类 | `norn@d10faa920fcd:crates/si-core/src/mask.rs::blanking_keeps_offsets_and_reports_references`、`branches_the_build_does_not_compile_are_passed_over`、`what_a_file_defines_settles_its_own_conditions_below` |
| 增量 vs fresh | `norn@d10faa920fcd:crates/si-core/src/units.rs::ifs_around_code_alone_are_worked_out_again_from_who_reads_the_file`、`a_header_read_two_ways_is_left_open_where_they_differ` |
| static 可见性/同名成员/赋值追踪 | `norn@d10faa920fcd:crates/si-core/src/link.rs::a_static_function_is_visible_to_a_file_that_includes_it`、`members_of_the_same_name_in_different_structs_are_told_apart`、`calls_through_a_variable_reach_what_is_assigned_to_it`、`calls_through_a_local_go_where_its_values_come_from` |
| 宏定义顺序/include 查找/分支初始化 | `norn@d10faa920fcd:crates/si-core/src/link.rs::a_macro_defined_further_down_is_not_there_yet`、`an_include_is_looked_up_first_from_a_folder_the_includer_is_in`、`every_branch_of_an_if_in_an_initializer_is_stored` |
| 宏展开表 | `norn@d10faa920fcd:crates/si-core/src/expand.rs::pasting_stringifying_and_rescanning` |
| 保存/读回与精确增量 | `norn@d10faa920fcd:crates/si-core/src/session.rs::a_saved_index_is_read_back_and_only_changes_are_parsed`、`a_file_said_to_change_that_did_not_is_not_parsed_again`、`a_relink_resolves_again_only_what_an_edit_can_change_and_makes_the_same_graph` |
| 条件切换/局部变量事实 | `norn@d10faa920fcd:crates/si-core/src/session.rs::compile_conditions_decide_which_branches_are_indexed`、`parameters_and_local_variables_are_kept_with_their_uses` |
| C/C++ header 语言判定 | `norn@d10faa920fcd:crates/si-core/src/extract.rs::a_source_is_cpp_by_its_name`、`a_header_is_cpp_by_what_it_says`、`what_a_c_header_says_only_for_cpp_does_not_make_it_cpp`、`code_in_a_comment_does_not_count` |
| 真实二进制 LSP 轮询 | `norn@d10faa920fcd:crates/si-cli/tests/lsp_ready.rs::a_request_before_the_index_is_ready_does_not_break_one_after`、`lsp_relation.rs::a_static_function_s_callees_are_its_own_and_not_another_file_s` |
| live JSON-lines 计数/limit | `norn@d10faa920fcd:crates/si-cli/tests/live_callers.rs::callers_past_the_limit_are_counted_but_not_listed` |
| MCP 真实二进制 | `norn@d10faa920fcd:crates/si-cli/tests/mcp.rs::an_agent_finds_calls_through_macros_and_members` |
| setup 幂等 | `norn@d10faa920fcd:crates/si-cli/tests/setup.rs::setup_gives_each_agent_the_server_and_takes_it_out_again` |

---

> 实际行数：505
