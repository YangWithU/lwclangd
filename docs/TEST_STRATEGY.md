# lwclangd 测试策略与测试用例方案

> 状态：实现基线（2026-12-23）。已写入当前方案中的测试约束、已有测试经验、上游开源项目测试调研（T1–T5）与 2026-12-23 决策（`IMPLEMENTATION_MAP.md` D61–D65）。
>
> 上位文档：`docs/IMPLEMENTATION_MAP.md`（重点看 D39–D43、D60、§4.4、§4.8、§4.10、§5、§7.1、§11）。
>
> 证据来源：`research/SYNTHESIS.md`、`research/notes/`、`repos/reference/`。
>
> 维护规则：实现变更涉及 `FileFacts`、索引 schema、LSP 能力或配置结构时，必须同步更新本文件、golden 文件、契约测试和 `docs/IMPLEMENTATION_MAP.md`。

---

## 0. 目的、范围与状态标记

### 0.1 目的

本文件回答三个问题：

1. lwclangd 需要哪些测试类型，各自证明什么；
2. 在当前“纯核心 + 边界适配器 + 窄接口”的解耦结构下，每类测试应该放在哪里、用什么替身、如何组织用例；
3. 上游开源项目的测试做法哪些可以采纳、哪些只可借鉴、哪些不适用于本项目。

本文件不重复 `docs/IMPLEMENTATION_MAP.md` 的产品范围和语义规则，只把“怎么验证这些规则”展开到可执行程度。

### 0.2 范围

覆盖一期（C99/C11 + GNU/厂商扩展、基础 C++ 子集、逐文件解析/抽取、SQLite 索引、include/库 root、LSP 导航基线、Windows/Linux、纯 Go 默认）以及二期需要预留的测试接口。

不覆盖：

- 完整 C++ 前端、模板实例化、完整重载解析、ADL、概念、模块、`constexpr` 求值；
- 诊断、补全、重命名、格式化、重构；
- clangd 子进程精度后端（D59：暂不做、未来再考虑）；
- 库无源码时的实现查看；
- 把 clangd 作为默认测试依赖。

### 0.3 状态标记

为避免把“调研想法”和“已确认决策”混在一起，本文件使用以下标记：

- 【已确认】来自 `docs/IMPLEMENTATION_MAP.md` 的既定决策或约束；
- 【采纳】上游项目已验证有效、适合本项目直接采用的做法；
- 【借鉴】思路可借用，但需要按本项目结构调整；
- 【待验证】需要实验/基准/真实语料确认；
- 【待补充】留给后续子代理调研或实现阶段补充。

---

## 1. 测试方向与核心原则

### 1.1 测试方向

1. **按依赖边界分层，而不是按功能堆端到端。** 纯核心用值输入/输出测试；边界适配器用真实依赖测适配器；可替换实现用同一套契约测试；跨层只保留少量 golden 和真实二进制 LSP 转录。
2. **语义正确性优先于覆盖率数字。** 优先覆盖容易导致错跳、误判、假阳性的规则：作用域顺序、guard 状态、宏分类、类型 unknown、候选排序、证据模型。
3. **契约测试和 golden 测试防回归。** 解析器、索引、LSP 协议、`FileFacts` 都需要稳定的回归锚点；升级 grammar、schema 或协议实现时，先看到明确差异，而不是隐式漂移。
4. **真实语料评估最终效果。** 小型确定性 fixture 证明规则；真实嵌入式 C/C++ 语料证明命中率、unknown 率、解析失败率和负声明行为。
5. **资源与跨平台单独门禁。** 性能、内存、Windows 原生路径/编码、真实文件监听不混入日常单元测试，避免测试不稳定和误报。
6. **失败必须可诊断。** 测试输出要能指出是哪条语义规则、哪个 grammar 版本、哪个 schema 版本、哪个 LSP 状态机环节出错。

### 1.2 硬性原则

- 【已确认】纯核心包（`model`、`text`、`extract` 的纯逻辑、`analysis`、`config`、`parse` 的抽象层）不碰 fs、DB、JSON-RPC、goroutine；依赖通过构造函数传入。
- 【已确认】`analysis` 只依赖 `Facts` 和 `model`；测试中不启动 parser、SQLite 或 LSP。
- 【已确认】`lsp` 只依赖 `Service` 窄接口和协议类型；测试用 fake `Service`，不测语义正确性。
- 【已确认】`workspace` 用 `Watcher`、`Clock`、`Pipeline` 小接口隔离；日常测试用 fake，真实 `fsnotify` 放独立 smoke。
- 【已确认】契约测试只对确有多个实现/回退路径的接口做：`index.Store`、`parse.Runtime`；不要为每个模块造接口或契约套件。
- 【已确认】错误（I/O、DB、解析失败）与“未知”（`TUnknown`、`Result` 的 `Unknown/Partial`）分开断言；一期纯 Go 只有 `Fidelity==Resolved && Completeness==ScopeTotal` 才支持负声明。
- 【已确认】`FileFacts` 构造后只读；测试要验证 `extract`/`index`/`analysis` 不修改传入的 facts。
- 【已确认】禁止包级可变状态和 `init()`；测试不能依赖包级缓存或测试执行顺序。
- 【已确认】测试替身手写，不引入 mock 生成框架；不使用真实时间、网络、随机；需要时间注入 `Clock`。
- 【已确认】每个测试用 `t.TempDir()` 和独立 SQLite 文件；`t.Cleanup` 关闭 Store、Parser、Tree、监听器；并行测试不共享 DB。
- 【已确认】golden 更新使用显式 `-update` 标志，正常测试运行不允许自动覆盖。
- 【已确认】真实 `fsnotify`、Windows 路径/编码、真实 LSP stdio 放独立 smoke/e2e，带超时；日常测试保持确定性。
- 【已确认】一期不要求 clangd；未来若启用 clangd 后端，也只能作为隔离的 precision 包和可选 smoke，不进入默认 CI。

### 1.3 测试分层与证明力

| 层级 | 典型对象 | 数量/成本 | 主要证明 | 失败定位 |
|---|---|---|---|---|
| 架构约束测试 | import 图、源码扫描 | 很少、极快 | 依赖方向、禁止全局状态、testkit 隔离 | 直接指出违规文件/包 |
| 纯单元测试 | `model`、`text`、`analysis` 规则、`config` 解析 | 多、快 | 单条语义规则/不变量 | 精确到规则/输入 |
| 契约测试 | `index.Store`、`parse.Runtime` | 中等、可复用 | 多实现语义一致 | 指出契约方法/实现 |
| Golden 测试 | `FileFacts`、tree digest、LSP transcript | 中等 | 逻辑输出回归 | diff 可读 |
| 组件/集成测试 | SQLite、indexer、workspace、parse adapter | 中等、较慢 | 模块组合与真实依赖行为 | 指出模块边界 |
| 端到端测试 | 真实二进制 stdio/CLI | 少、慢 | 装配、协议、退出码 | 指出协议阶段 |
| 非功能测试 | fuzz、race、benchmark、RSS、语料评估、跨平台 | 独立门禁 | 健壮性、并发安全、性能、真实效果 | 专门报告 |

---

## 2. 测试类型总览

| 类型 | 回答什么问题 | 主要落点 | 运行时机 |
|---|---|---|---|
| 架构约束测试 | 是否破坏依赖方向/纯核心/无全局状态 | `internal/archtest` | 每次 PR |
| 纯单元测试 | 单条规则是否正确 | `model`、`text`、`analysis`、`config`、`extract` 纯逻辑 | 每次 PR |
| 契约测试 | 换实现后语义是否一致 | `index.Store`、`parse.Runtime` | 每次 PR |
| Golden 测试 | 逻辑输出/树摘要/协议转录是否回归 | `extract`、`parse/gotree`、`lsp` | 每次 PR |
| 组件测试 | 真实依赖下模块组合是否正确 | `parse/gotree`、`index/sqlite`、`indexer`、`workspace`、`lsp` | 每次 PR |
| 端到端测试 | 真实二进制装配和协议是否通 | `app`、`cmd/lwclangd` | PR 少量 + nightly |
| Fuzz 测试 | 任意字节是否 panic/越界/违反不变量 | `text`、`parse`、`extract`、`config`、LSP 帧解析 | PR 短跑 + nightly 长跑 |
| 并发/竞态测试 | 取消、快照、worker、SQLite 读写是否安全 | `lsp`、`workspace`、`indexer`、`sqlite`、`parse` 池 | PR Linux `-race` |
| 性能/内存测试 | 解析/抽取/查询/索引速度和 RSS | 独立 benchmark 包 | nightly/release |
| 真实语料评估 | 真实嵌入式代码上的命中率、unknown 率、负声明 | 语料任务集 + 评估脚本 | nightly/release |
| 跨平台/编码测试 | Windows/Linux 路径、GBK、CRLF、UTF-16 | CI 矩阵 | PR + nightly |
| 生命周期/故障测试 | 解析超限、DB 损坏、watcher 溢出、LSP 关闭/取消 | 各边界包 | PR |

### 2.1 架构约束测试

【已确认】用 `internal/archtest`（`go list -deps` / `go/packages` 或等价 import 图扫描）在 CI 中检查：

- `model` 不 import 任何内部包；
- `text` 除 `model` 外不 import 内部包；
- `parse` 不 import `index`、`extract`、`analysis`、`lsp`、`workspace`；
- `extract` 不 import `index/sqlite`、`lsp`、`workspace`；
- `analysis` 不 import `parse`、`index/sqlite`、`lsp`、`workspace`；
- `index` 不 import `analysis`、`parse`、`lsp`、`workspace`；
- `lsp` 不 import `analysis`、`workspace`、`index/sqlite`、`parse`；
- `testkit` 不被非 `_test.go` 文件 import；
- 内部包不使用 `init()`；包级可变状态通过源码扫描/审查检查；
- `CGO_ENABLED=0` 下 Linux/Windows 构建通过（构建检查，不等于原生运行测试）。

【借鉴】`cpp_ls` 的 `global_allocator.rs` 用源码扫描断言“生产 crate 不得包装全局分配器”，说明架构约束可以写成测试而不是只靠 review。本项目同理，可扫描 `init()`、禁止 import 边、`testkit` 泄漏。

### 2.2 纯单元测试

- `model`：构造器不变量、`Type` 结构、`Span` 合法性、`Fidelity/Completeness/Caveats` 证据真值表、`SupportsNegativeClaim`、`UnknownWhy` 枚举封闭性。
- `text`：编码探测/解码、行索引、字节偏移 ↔ `(line, UTF-16 column)`、CRLF、BOM、非 BMP 字符、EOF、非法字节；表驱动 + fuzz。
- `config`：TOML 默认值/覆盖/非法值、`[[root]]`、glob、相对路径、`compile_commands.json` 导入规则；表驱动 + fuzz。
- `analysis`：用手工构造的内存 `Facts` 测作用域、类型、候选排序、证据、hover/definition/documentSymbol 等；不经过 parser、SQLite、LSP。
- `extract` 中的纯逻辑：guard 偏移扫描、宏分类、类型 resolver、声明符递归，可先用值级单元测试固定规则，再用真实 parser 做 golden。

### 2.3 契约测试

【已确认】当前只有两处需要契约测试：

- **`index.Store`**：同一套用例跑 SQLite 和未来自定义索引。覆盖 `ReplaceFile`、`DeleteFile`、`FileFacts`、`SymbolsByName`、`Includes`、`Includers`、generation、事务失败回滚、级联删除、raw include 反查。
- **`parse.Runtime`**：同一套树摘要/增量/limits/UTF-16/生命周期测试跑 gotreesitter 和 cgo 回退，保证 `internal/parse` 的接口语义一致。

契约套件可放 `internal/testkit/storetest` 或 `internal/index/storetest`（`parse.Runtime` 契约放 `internal/parse/parsetest`），只被 `_test.go` import，由 `archtest` 防止生产代码引用。不要为每个包都抽接口；`lsp.Service` 只需要 fake，不需要再造一套契约套件。

### 2.4 Golden 测试

- **语法树摘要**：golden 文件头写 `lang`、grammar version、`GrammarBlobSHA256`、fixture 名和 digest。测试先断言 blob SHA，再比 digest——grammar 升级时先明确报“grammar 变了”，而不是给出难懂的 diff。
- **`FileFacts`**：符号、作用域、宏、include、guard、类型、`clean`/`split_by_directive` 等逻辑字段；不要锁内部指针、数据库 ID、绝对路径。
- **LSP 转录**：请求/响应 JSON 序列；normalize 掉时间戳、易变 ID，保留方法、错误码、结果范围、能力声明。
- 更新必须显式 `-update`，正常测试运行不允许自动覆盖。

### 2.5 组件/集成测试

- `parse/gotree`：真实 gotreesitter；内联 C/C++ 片段、错误恢复、增量重解析、`ParseStoppedEarly`、生命周期、query 校验。
- `extract`：真实 parser → `FileFacts` golden。默认用真实 parser；只有 parser 无法产生的 AST 形状才用最小 fake `parse.Node`。
- `index/sqlite`：`t.TempDir()` 独立 DB；CRUD、迁移、事务、并发读写、WAL、删除级联。
- `indexer`：假 `Store`/`Pipeline` 测去重、worker 池、取消、进度、错误传播。
- `workspace`：临时目录 + 假 `Watcher`/`Clock`/`Pipeline`；发现、排除、overlay、快照 generation、watcher 事件和溢出重扫。
- `lsp`：`net.Pipe` + 内存 JSON-RPC 帧 + fake `Service`；生命周期、取消、并发上限、超时、URI/UTF-16 映射、capabilities。
- `app`：临时工作区 + 真实组件 + stdio；验证组合根和 CLI。

### 2.6 端到端测试

只保留少量真实二进制测试：

- `lwclangd serve --stdio`：`initialize → initialized → didOpen → definition/hover/documentSymbol → didChange → cancel → shutdown/exit`。
- 索引尚未完成时查询不能崩；完成后能答。
- `$/progress` 的 begin/report/end 要在 wire 上闭合。
- stdout 只能出现 JSON-RPC，日志必须走 stderr。
- CLI `index`、`version`、可选 query：增量重索引、损坏 DB 重建、退出码。

### 2.7 Fuzz、race、性能、语料、跨平台

- **Fuzz**：`text` 的字节/位置转换、`parse` 任意字节、`extract` 任意字节后“不 panic 且 span 不越界”、`config`、LSP 帧解析。PR 短跑，nightly 长跑。
- **Race**：`go test -race ./...`；覆盖 LSP 取消竞态、shutdown 与 in-flight、workspace 快照、indexer 取消/去重、SQLite 单写多读、parser pool/query 并发。
- **性能/内存**：`BenchmarkParse/Extract/Query/IndexBuild`、增量 vs fresh、allocs/op、`MemoryReport`、RSS/峰值；独立跑，不在普通单元测试里断言紧时间。D60（2026-12-23 调整）：**暂不做纯 Go vs cgo 性能/内存对比**；纯 Go 默认路线用合成语料先测、真实语料后续校准；cgo 回退仅保留接口与正确性契约。
- **真实语料评估**：脱敏嵌入式 SDK/驱动/RTOS 样本 + 预期查询集；指标包括 top-1/top-k、hover 类型准确率、unknown 率、解析失败率、错误负声明率。小型确定性 fixture 进仓库；大型语料按许可证/体积放外部或用户提供路径。
- **跨平台**：Windows 原生 runner 跑 `CGO_ENABLED=0` 测试，覆盖盘符/UNC/大小写、GBK/GB18030、CRLF、UTF-16、真实 watcher smoke；Linux 跑 race/fuzz/语料。交叉编译不能替代原生运行。

---

## 3. 按模块的测试边界与具体内容

### 3.1 `internal/model`

**职责边界**：领域类型、ID、`Span`、`FileFacts`、`Symbol`、`Type`、`QueryResult`、错误哨兵；纯值，不做 I/O、不碰 SQL/LSP 类型、不做业务规则。

**测试方式**：纯单元测试 + 编译期断言。

**具体用例**：

- 构造器不变量：零值/非法 `Span`、`Type` 递归结构、`FileFacts` 不可变约定。
- 证据模型真值表：`Fidelity × Completeness × Caveats → SupportsNegativeClaim`；只有 `Resolved && ScopeTotal` 才为真；`Lowered` 只能降级不能自报更强；`Answered` 区分“没跑”和“跑了但空”。
- `Type`：`TUnknown/TBuiltin/TNamed/TPointer/TArray/TFunction/TReference` 的结构与 qualifiers 层级；`TNamed` 未解析与 `TUnknown` 分开；signed/unsigned 保留。
- `UnknownWhy` 枚举封闭性：macro、typeof-expr、parse-error、initializer、template、unresolved-typedef、depth 等。
- 错误哨兵：I/O/DB 失败与领域“找不到/未知”分开。

**不做**：不在这里测试 parser、SQLite、LSP 映射。

### 3.2 `internal/text`

**职责边界**：编码探测/解码（UTF-8/GBK/GB18030）、行索引、`byte ↔ (line, UTF-16 column)` 转换、CRLF 处理；不解析 C/C++、不读文件。

**测试方式**：表驱动 + fuzz。

**具体用例**：

- 编码：UTF-8、UTF-8 BOM、UTF-16 LE/BE、GBK、GB18030、混合换行、无末尾换行、非法字节序列。
- 位置：ASCII、BMP、非 BMP（UTF-16 代理对）、tab、行首/行尾、EOF、CRLF 两字符换行、越界位置。
- 往返/单调性：`byteToPos` 再 `posToByte` 对合法偏移往返；位置随字节偏移单调；行索引与原始字节一致。
- fuzz：任意字节输入不 panic；合法偏移往返；不溢出；错误可报告。
- 大文件/边界：空文件、单字节、超长行、连续换行。

**不做**：不在这里测 C/C++ 语法或符号。

### 3.3 `internal/parse` 与 `internal/parse/gotree`

**职责边界**：`Runtime`/`Tree`/`Node` 抽象、gotreesitter 适配器、query/tags、增量重解析；不做语义、不读文件、不碰数据库、不把 gotreesitter 具体类型泄漏给 `extract`。

**测试方式**：组件测试 + `parse.Runtime` 契约测试 + tree digest golden + fuzz。

**具体用例**（详细矩阵见 `research/notes/T2-parse-runtime-tests.md` §4，C/D/I/L/Y/Q/U/R/Z/B 系列）：

- 版本/指纹：`Language.Version()`、`GrammarBlobSHA256()` 断言 C/C++ 常量；grammar 升级时 golden 先报 hash 变化；fixture 固定源 SHA/压缩 SHA。
- tree digest golden：节点类型、字段名、匿名节点、flags、span、错误节点、childCount；摘要流自定界/fail-closed（不完整、多余节点、非法 UTF-8、反向 span 都失败）；不写数字 symbol ID；按 fixture 存 golden；摘要格式采用 `lwd-tree-v1`（字段对齐 `gts-deep-tree-v1`，便于未来 cgo 共用 golden）；小 fixture 存 canonical dump、大 fixture 只存 digest，`-update` 显式。
- 错误恢复：不完整声明、括号不平衡、预处理分支、厂商属性、`#if 0` 内花括号不平衡、C51 `interrupt/__irq` 等；断言错误计数和关键节点，不只断言“不 panic”。
- 增量 vs fresh：默认对 **fresh clean** 树（full-span 且递归零 `IsError`/`IsMissing`，不用 `HasError` 当清洁信号）硬断言 `incremental == fresh`；已知差异用精确签名 allowlist（未列出失败、过期失败）；确定性 72 步编辑会话（LCG seed）+ 随机序列 + clamp-start/后缀复用/回退 fresh 定向回归；覆盖 `ReuseUnsupported`/fallback 行为。
- limits：timeout、memory budget、node limit、strict 逐项断言 `ParseStoppedEarly()` 和正确 reason；明确非 strict 可能返回 `err == nil` + 空 ERROR 根；默认 Timeout 2s、MemoryBudget `max(128MiB, 64*len)`；显式 `SetParseWorkLimits` 会让增量 fail-closed 成 fresh，`WorkLimits` 仅全量解析使用、增量路径禁用/拒绝；有 partial tree 时返回 `partial tree + ErrStopped`，extract 产出 partial facts + caveat；无 partial tree 才返回 nil。
- 生命周期：`Close` 幂等；树关闭后 `Node` 返回无效/零值且 `Valid()==false` 而不 panic；`Reparse` 消耗旧树后旧 Node 不可用；无 edit `Reparse` 返回独立句柄且不重复 Release；双释放不伤后续树；`Tree.Source()` 为不可变引用，调用方在树存活期间不得修改。
- 并发：共享 Adapter/Query，各 goroutine 使用自己的 pool parser/cursor，`-race` 下并发 Parse/Query/Tags；延迟 parent-link 并发首访；`Tagger` 不放入并发测试或加锁；同树并发只读、Query/Tags 并发安全，`Runtime.Close`/同树并发 `Reparse` 禁止并测试不崩溃/报错。
- Query：`ValidateQueryPatterns` 返回空；match limit 生效并用显式 `Truncated` 表达；query 编译缓存每语言一次，不每文件重编译；query 终止性/捕获分配有基准或边界测试；每个 curated query 至少在一个 fixture 上命中。
- UTF-16：仅测试/特殊输入走 `ParseUTF16`/`ReparseUTF16`；默认路径保持 UTF-8 bytes + `internal/text` 映射。
- fuzz：PR 只重放 seed，nightly 才变异；`FuzzParse` 任意字节 + 两种语言，带 `MaxSourceBytes`/timeout/内存预算；任何 panic 失败；adapter recover 后返回 `ErrInternal` 也应视为失败（不把 recover 当“没崩”）。
- 失败诊断：比较器输出“第一处分歧路径 + 类型/字段/span/flags/childCount + runtime 摘要”，不是只打印整树 diff。
- benchmark：计时前先做完整性与结构 parity 预检；`ReportAllocs`/`SetBytes`；确定性计数器优于墙钟；`-race` 下跳过分配/性能断言。

**不做**：不在 parser 层做类型/作用域/候选排序。

### 3.4 `internal/extract`

**职责边界**：遍历 AST 生成 `FileFacts`：符号、作用域、宏分类、include、guard、解析错误计数；同长度 blank 修复；不做跨文件解析/排序、不读数据库、不读 LSP。

**测试方式**：真实 parser → `FileFacts` golden + 纯逻辑单元测试 + fuzz。

**具体用例**：

- 符号/声明：函数定义/声明、`static`/`extern`、全局变量、typedef、struct/union/enum、字段、枚举常量、对象宏、函数宏、namespace、class、out-of-line 定义、`using` 别名。
- 声明符形状：`int *a[10]`、`int (*p)[10]`、`int (*fp)(int)`、`int *f(int)`、嵌套括号、多 declarator、init declarator、匿名 struct/union、bitfield、attribute；断言符号名和 `Type` 结构，不依赖内部 AST 形状。
- 宏分类与修复：
  - qualifier/attribute 宏（`__IO`、`__STATIC_INLINE`、`__WEAK`、`__PACKED`）blank 后 reparse，恢复声明；
  - 类型名宏、值/类型表达式宏、函数宏（只索引不展开）、常量宏、不透明宏（`##`、语句表达式、冲突定义）；
  - 同长度 blank 保持字节偏移；只有解析损伤减少/干净声明增多才采用修复树；
  - 宏定义/使用顺序、冲突定义、`#if __has_include` 的 Unknown。
- guard/条件编译：
  - guard 在条件自身偏移求值；`#ifndef X` 后紧跟 `#define X` 不得反向判；
  - include guard 不算条件；`#if 0` 内 `#pragma once` 不生效；
  - 畸形 `#endif` 用 rposition/truncate 处理；
  - `Unknown || 1`、`Unknown && 0` 短路规则；更早分支未知导致后续 true 仍 Unknown；
  - `#ifdef`/`#ifndef` 才由环境决定，`#if` 不猜。
- 作用域：function/block/for/if/while/prototype/record；源码顺序；shadowing；参数；最小 span 包含函数；out-of-line 类作用域；`static` 在定义文件及其传递 include 闭包内（覆盖头文件 `static inline`）。
- include：quoted/angled/宏 include/`#include_next`；raw include 边（`raw_norm`、`tail_key`、`angled`、resolution 质量）必须保留；不把 resolved 目标当作唯一事实。
- 头文件语言：`.h` 不按扩展名猜 C；双 grammar 损伤比较、主结果优先、平手用 hint；`(contentHash, lang)` 缓存键。
- 解析错误/停止：partial facts 仍提取；`clean`/`split_by_directive` 标志；缺失节点不越界。
- 确定性/不可变：同输入同输出；输出 span 指向原始字节；extract 后 facts 不被修改。
- fuzz：任意字节经 parse+extract 不 panic；span 在原始长度内；错误计数有限。

**不做**：不在 extract 里做 include 搜索、跨文件排序、候选选择。

### 3.5 `internal/analysis`

**职责边界**：名字解析、作用域查找、类型推导、成员解析、候选排序、definition/hover/documentSymbol 查询；只依赖 `Facts` + `model`，不直接执行 SQL、不解析文件、不碰 AST、不生成 LSP 类型、不读文件系统。

**测试方式**：纯单元（手工 `Facts`）+ 内存工程组件（extract 后直接喂 analysis，不建 DB）+ golden/表驱动。

**具体用例**：

- 作用域/名字：
  - C 命名空间 ordinary/tag/member/label/macro；C++ class/namespace 合并规则；
  - 局部遮蔽全局、参数优先、`for` 初始化变量离开循环不可见、源码顺序（声明结束位置 ≤ 引用位置）；
  - 文件/记录作用域顺序不敏感；`static` 在定义文件及其传递 include 闭包内可见（不是仅定义文件，覆盖头文件 `static inline`）；`extern` 声明匹配其他文件定义；
  - 成员接收者类型解析；`->` 自动解引用；接收者未知时弱匹配并标注低置信度；
  - C++ 重载按 qualified name + arity（已知时加参数类型）分组；歧义返回多候选；不合并同名函数。
- 类型推导：
  - 声明符矩阵：`int *a[10]` → `Array(Pointer(int))`、`int (*p)[10]` → `Pointer(Array(int))`、`int (*fp)(int)` → `Pointer(Function(...))`、`int *f(int)` → `Function(Ret=Pointer(int))`；
  - typedef/using 惰性解析、链式解析、环检测；保留别名拼写；
  - qualifiers 逐层：`const int *` vs `int * const`；
  - `auto`/`__auto_type`：`const auto&`、`auto*` 校验、`auto&&` Unknown；`new T` → `T*`；临时对象；`make_shared/make_unique` 小表；smart pointer 的 `element_type`/`operator->`；匿名 union/struct 保留命名字段+类型，低成本展开匿名成员，否则 Unknown + phase 2；
  - 表达式子集：identifier、`.`/`->`、subscript、一元 `*`/`&`、cast、parenthesized、call（函数/函数指针返回）、字面量（可选）；
  - 函数重载集只有所有可行候选返回类型一致才给类型，否则 Unknown；
  - resolver 深度 8 + step/visited 预算 + 环检测；超限 `TUnknown(depth)`，不首匹配；
  - `UnknownWhy` 精确原因：macro、typeof-expr、parse-error、initializer、template、unresolved-typedef、depth 等。
- 宏/条件（D62）：
  - `#if` 未定义名默认 Unknown；`assume_undefined` 默认 false，显式开启时结果标 assumed/非 exact；
  - `#if` 一期求值整数字面量（十/八/十六/二进制/后缀）、一元/二元算术位运算、比较、`&&`/`||`/`?:`、`defined`、宏值递归（深度 32 + 记忆化）；字符常量/无符号转换二期，非法/未知→Unknown；
  - include guard 接受规范 `#ifndef X`+`#define X`、`#if !defined(X)` 三种写法、depth 0 `#pragma once`，非规范不认；
  - 跨 include 宏时间线放二期；文件内宏事件 + guard 一期必做。
- 候选排序：
  - 可见性层级：词法作用域 → 同文件 → include 闭包（按距离）→ 同工作区未 include → 库 root 优先级 → 系统/未解析；
  - guard：Active < Unknown < Inactive；
  - 查询偏好：definition 优先有 body，implementation 只取 body，declaration 取声明/原型；
  - 签名匹配：参数类型/数量完全匹配 > 仅 arity > 仅名字；
  - 路径接近度：共享目录前缀更长、相对路径更短、字典序；
  - 并列返回所有候选，带 `Exact/Strong/Weak/Heuristic` 置信度和证据来源；模板一期不参与查找；不同 guard/root 保持独立候选。
- 证据模型：
  - `Fidelity`、`Completeness`、`Caveats`（guard Unknown/Inactive、headers_only、parse error/stopped、索引未完成、排除路径）；
  - 空结果：只有索引权威且完整时才是 `Known::No`；一期纯 Go 最高 `Indexed`，不能把空结果说成“不存在”；
  - `Lowered` 只能降级；`Status` 区分 OK/Degraded/Partial/Unsupported/Refused；`Answered()` 区分“没跑”和“跑了但空”。
- 查询：
  - definition：优先实现（body），回退声明；声明跳实现；多候选排序；
  - implementation：只返回有 body 的实现；方法按 `Class::method` + arity 匹配；
  - declaration：声明/原型；
  - hover：签名、类型、声明位置、宏体/类别、guard、origin、unknown 原因；
  - documentSymbol：当前文件文件级/嵌套符号；保留 written dead-branch 符号并附 guard/caveat；
  - workspaceSymbol：前缀 + 模糊排序，限制返回数量；
  - documentHighlight：打开文件内局部变量/参数引用高亮，仅当前文件；
  - typeDefinition：跟随 typedef/`Named.Target`（可选）。
- 组件用例：内存多文件工程 → extract → facts map → analysis；覆盖 include 闭包排序、header context、库 root、同名候选、guard 状态。
- 属性/回归：相同 facts 不同文件输入顺序结果稳定；facts 不被修改；未解析调用保留 `UnresolvedCall{Reason, CandidateCount}`；未知接收者不伪装成精确成员。

**不做**：不在这里测试 SQL、文件系统、LSP JSON-RPC。

### 3.6 `internal/index` 与 `internal/index/sqlite`

**职责边界**：`Store` 接口、逻辑索引模型、查询契约；SQLite 实现负责 schema/迁移/批量 upsert/查询/事务/连接管理；不做语义、不解析、不读 LSP。

**测试方式**：`index.Store` 契约测试（同一套跑 SQLite 和未来自定义索引）+ SQLite 组件测试。

**具体用例**：

- 契约语义（先固定语义再写用例；详细建议见 `research/notes/T4-index-eval-ci-tests.md` §3.1）：
  - `ReplaceFile` 单事务写入 files 行 + facts（符号/宏/include/guard/scope）+ hash/flags/generation；每次成功替换 generation 严格递增（即使内容相同；内容未变由 indexer 的 hash 快路径跳过）；失败（含 ctx 取消）不留半文件状态、generation 不变；同一文件重复替换查询结果幂等；
  - `DeleteFile` 级联删除符号/宏/include/guard/scope 及该文件自己的 include 行；删除不存在的文件幂等、不递增 generation；删除目标文件后，其他文件指向它的 include 行保留 raw 字段，`resolved_file_id` 置空、resolution 回到 unresolved，`Includers(oldID)` 不再返回该目标；
  - 事务失败回滚，不留下半文件状态；generation 只在提交后变化；
  - raw include 反查（`tail_key`/`raw_norm`）支持新增头文件发现；`Includes`/`Includers` 在 unresolved 时仍保留 raw 行；
  - `nameIndex` 精确匹配 `(NameSpace, name)`，C/C++ 标识符大小写敏感；`name_fold` 只用于模糊搜索；Windows 只折叠 `path_key`；
  - `type_blob`/names intern 往返；scopes 只持久化文件级；includes resolution 质量字段；
  - `SymbolsByName` 排序稳定（建议 path、start offset、id）；`FileFacts` 返回不共享可变切片；空数据库查询返回空切片而非错误；
  - `Close` 幂等；关闭后操作返回 `ErrClosed` 而不是 panic；`Generation` 只增不减、重开保持；提供廉价 `Status()`/readiness（loading/symbols/generation）供测试轮询与 LSP 状态使用。
- 随机序列模型对照（高价值、低成本）：`testkit` 写极简内存参考模型（`map[FileID]FileFacts` + 名字/include 派生查询），固定 seed 生成 Replace/Delete/FileFacts/SymbolsByName/Includes/Includers/Generation/Close+reopen 序列，每步对比逻辑结果（不比较内部 ID 分配细节）；默认 3 个 seed，deep 12 个（缩放工作量、不缩放断言）。
- SQLite 特有（详见 T4 §3.2）：
  - schema 版本/meta 不匹配时重建派生索引（一期不做复杂迁移）；旧 schema/`extract_version`/`grammar_hash`/`query_hash` 不匹配按策略重建或拒绝；未来版本明确报错；
  - **per-connection pragma**：读池开多个连接逐个断言 `foreign_keys=ON`、`query_only=ON`（读）、`cache_size=-8192`、`mmap_size=0`、`journal_mode=WAL`、`busy_timeout=5000`，不是只设第一个连接；
  - 批量写入参数超过 SQLite 上限时自动降级/分块；跨 chunk 失败回滚前面已写 chunk；ctx 取消回滚；
  - `EXPLAIN QUERY PLAN` 对 `SymbolsByName`、`MembersOf`、`IncludesByTail`、`Includers`、`FileFacts` 检查走预期索引（小规模数据放 PR，大规模放 nightly）；
  - WAL/checkpoint：读事务 pin WAL 时写者提交、读释放后可 checkpoint、等待可取消；WAL 大小有界；
  - 损坏 DB（截断/垃圾头/缺 WAL/坏页）、busy/locked、并发读写、快照一致性、`PRAGMA integrity_check`/`foreign_key_check`；
  - 迁移/重建、名字/路径大小写、深嵌套 `type_blob` 往返、统计/DB+WAL 体积、Close 后连接数归零；
  - 失败注入用 `export_test.go` 仅测试可见钩子，不在生产接口加故障参数；每个测试独立 `t.TempDir()` DB，`t.Cleanup` 关闭。
- 未来自定义索引：同一契约套件直接跑，不改测试语义。
- fuzz/边界：任意路径/名字/查询字符串不 panic；空数据库查询返回正确空结果。

**不做**：不在 SQLite 包测试作用域/类型推导；不把 SQL 细节写进契约套件。

### 3.7 `internal/indexer`

**职责边界**：`parse → extract → store` 流水线、worker 池、去重、取消、进度事件；不做文件发现/监听、不做 LSP、不做候选排序。

**测试方式**：单元/组件，fake `Store`/`Pipeline`；真实组件集成测试。

**具体用例**：

- 同步 `IndexContent`：内容解码/哈希/解析/抽取/存储顺序；解析失败/抽取错误/存储错误分别传播；取消后不派发新任务。
- worker 池：同文件去重；并发 worker；取消时 in-flight 任务完成/退出；进度事件；错误不吞；无死锁。
- 集成：临时工作区 + 真实 parse/extract/sqlite，索引多文件后查询；重复索引不产生重复行。
- `-race`：并发 `IndexContent`/取消/进度。
- benchmark：`BenchmarkIndexBuild`，单独跑。

**不做**：不在 indexer 里测 LSP 或候选排序。

### 3.8 `internal/config`

**职责边界**：解析/校验 `.lwclangd.toml`、可选 `compile_commands.json` 导入、路径/glob 规则、默认值；不做文件监听、索引、语义。

**测试方式**：表驱动 + 夹具 + fuzz。

**具体用例**：

- TOML：默认值、覆盖、未知键、非法值、缺失文件、`[[root]]` 的 `path`/`includes`/`defines`/`headers_only`/`priority`/`extensions`/`encoding`、`exclude` glob、缓存路径。
- 路径：相对路径相对配置文件目录；Windows 分隔符/UNC/盘符/大小写；`headers_only` 默认 true；`includes` 为空表示 root。
- `compile_commands.json`：`arguments` vs `command`、`directory` 基准、相对路径、byFile/byDir、mtime+size 重载、缺失/非法 JSON/重复条目、Windows 大小写对齐；CDB 可选，不要求存在。
- 错误：错误消息确定、不泄露无关路径；无效 glob 报错。
- fuzz：任意 TOML/JSON 输入不 panic、不产生无限循环。

**不做**：不在 config 里做文件发现/索引。

### 3.9 `internal/workspace`

**职责边界**：根目录、文件发现、监听、overlay、快照 generation、把事件交给 pipeline；不解析、不抽取、不做语义、不碰 SQLite 具体类型。

**测试方式**：临时目录 + fake `Watcher`/`Clock`/`Pipeline`；真实 fsnotify 独立 smoke。

**具体用例**：

- 发现：workspace root、include/exclude、跳过 build/out/.git（fuzzy 扫描）、库 root `headers_only` 默认只扫头文件、深度 12/总文件 2 万上限、root priority、`path_key` 规范化/Windows 大小写折叠；Windows `\\?\` verbatim 路径/正斜杠 CDB 路径单测。
- overlay：didOpen/didChange/didClose/didSave；overlay 优先于磁盘；关闭后恢复磁盘内容；debounce 用 fake clock；大文件/编码；fuzzy/库扫描只看磁盘、不读 overlay（明确文档化并测试）。
- 快照：generation 递增；发布只读快照；查询拿旧快照时更新不干扰；不持有全量符号表；取消/并发 `-race`。
- watcher：create/modify/delete/rename、重复事件、create+delete 抵消、debounce 内多次修改合并、目录创建/删除；100+ 文件事件风暴合并为 reconcile（运行中事件 arm 下一次、不丢失、不触发全量 reload）；overflow/rescan、非递归目录、Errors 通道；fake watcher 确定性；真实 fsnotify smoke 带超时/重试。
- include/fuzzy：tail match、深度 8/20 万文件、跳过 build/out/.git、最浅优先、裸名拒绝、quoted 唯一裸名例外、Windows 大小写重试；新增头文件后按 `tail_key/raw_norm` 反查只重解析候选行；删除头文件/root 变化只重解析 include 边；歧义保持 unresolved。
- header context：override → `[header_context]` → sibling → includer BFS；sites 顺序（resolved 优先、最浅根）、选择/清除/重复设置、stale 回退；切换 context 丢弃 summary/renderings/config memo；持久化状态在测试间隔离。
- 文件删除/重命名：级联删除、重新扫描相关 include。
- 空闲/进度：空闲时不产生 refresh/progress 空转；一次编辑有界；`$/progress` begin/report/end 闭合（e2e/wire 断言）；提供廉价、非阻塞 status/readiness 查询供测试轮询（不依赖 sleep）。
- 增量判定：mtime 相同但内容变化（强哈希）、内容未变但 mtime 变（不重解析）、宏/flags 变化导致重抽取、文件新增/删除、按名字 include 反查（参考 Norn session 测试）；用 `Update` 计数（loaded/extracted/changed/removed/added）精确断言重处理集合，不能只看最终索引结果。
- 不 reload 断言：watcher 风暴/目录新增/溢出走 reconcile 而非整库 reload；用 fake pipeline 计数/状态接口断言，不只检查最终结果。
- 属性：同一事件序列重复应用结果确定；overlay 保存后与磁盘索引一致。

**不做**：不在 workspace 里测试 SQL 查询细节或语义候选排序。

### 3.10 `internal/lsp`

**职责边界**：JSON-RPC 帧、LSP 生命周期、capabilities、protocol 类型 ↔ 领域类型、位置/URI 映射、错误映射；不做语义、不读数据库、不解析文件。

**测试方式**：`net.Pipe`/内存传输 + 真实 `jsonrpc2`/`protocol` 栈 + fake `Service`；golden transcript；少量真实 stdio e2e 在 `app`。主 fake 放 `package lsp_test` 或独立 `internal/testkit/lspfake`（避免 `testkit` import `lsp` 后与包内测试形成循环导入）；`testkit` 仍只被 `_test.go` 引用。

**具体用例**：

- framing：`Content-Length` 读写、分片读、多帧连续、非法 header/非法 JSON、UTF-8 字节长度、超长帧；fuzz 帧解析。
- 生命周期：`initialize` 只允许一次；初始化前请求 `-32002`；shutdown 后请求 `-32600`；重复 initialize；参数错误 `-32602`；未知方法 `-32601`；非法 JSON `-32700`；`exit` 未 shutdown 退出码 1、shutdown 后 exit 0、EOF 按未 shutdown 处理；`initialized` 前后请求/通知边界；通知顺序；capabilities 只声明已实现能力；一期只声明/支持 UTF-16，不启用 utf-8 协商。
- 并发/取消（D61）：
  - cancel 在启动请求 goroutine **之前**注册；请求后立刻取消、排队取消、in-flight context 取消；
  - 重查询 4 槽 + 快查询 2 槽；满槽排队；15s 从收包起算（含排队）；取消 `-32800`、超时/服务端取消 `-32802`、内部 `-32603`，取消优先；
  - shutdown 停止接受新请求、取消排队请求（`-32800`）、等待 in-flight；handler 必须尊重 ctx；忽略 ctx 时在 ctx.Done 回复并丢弃迟到结果、绝不写第二帧；
  - 通知在 read loop 内同步应用；无数据竞争；用 fake `Service` 的 channel gate 确定性控制，不用 sleep。
- 映射：URI Windows 盘符/UNC/空格/`#`/`%`/`?`/`+`/`&`/非 ASCII 往返；UTF-16 位置转换覆盖 BMP、非 BMP 代理对、CRLF、EOF/越界；Full→Incremental 降级路径；查询前注释/关键字守卫（规则在 `analysis`，lsp 只透传）。
- 结果映射：definition/implementation/declaration/hover/documentSymbol/workspaceSymbol/documentHighlight/typeDefinition 的 LSP 结构；空结果单值 `null`、列表 `[]`；hover 用 MarkupContent markdown；不把 unknown 伪装成精确。
- capabilities：`initialize` 返回能力快照 golden；每个声明的 provider 都有对应 handler；未声明能力请求返回 `-32601` 且 fake 未被调用。
- golden：能力快照 + 请求/响应转录（成功、错误、取消、shutdown、通知顺序），normalize ID/时间戳/绝对路径；分平台 URI golden 或统一 `<ROOT>` 归一化。
- 真实 e2e 轮询：用 `ask_until`/deadline 轮询懒索引结果，不 sleep 假定调度；若实现 server→client 请求（如 workspace/configuration 等），测试要能应答而不是只收 response。
- 并发 `-race`。

**不做**：不在 lsp 包测试 `analysis` 语义；不 import `analysis`/`workspace`/`index/sqlite`/`parse`。

### 3.11 `internal/app` 与 `cmd/lwclangd`

**职责边界**：组合根、生命周期、取消、信号、日志注入；CLI flag/版本/退出码；不放业务规则。

**测试方式**：临时工作区 + 真实组件 + stdio e2e；CLI 子进程测试。

**具体用例**：

- `serve --stdio`：完整 initialize/didOpen/definition/hover/documentSymbol/didChange/cancel/shutdown/exit；索引中查询不崩；progress begin/report/end；stdout 仅 JSON-RPC；日志 stderr；exit 无 shutdown 退出码 1、shutdown 后 exit 0、EOF 按无 shutdown 处理。
- 配置加载：显式 config、默认配置、错误配置退出码；缓存目录/索引路径；重复运行增量索引。
- `index` CLI：全量/增量、状态输出、损坏 DB 重建、schema 不匹配重建；`version`。
- 信号/取消：SIGINT/取消时关闭 Store/Parser/Tree/Watcher；退出码正确。
- e2e 只保留关键路径，不重复语义用例。

### 3.12 `internal/testkit`

**职责边界**：夹具、golden、fake、测试辅助；不被生产代码引用、不进入发布二进制。

**内容**：

- `fakeWatcher`、`fakeClock`、`fakeStore`、`fakeService`、`fakePipeline`；
- `MemoryFiles`/内存工程构造器；
- `FileFacts` builder/loader；
- golden 读写与 normalize 工具；
- LSP 帧客户端/转录辅助；
- 契约套件（如 `storetest`）；
- 测试数据加载器（支持 `-update`）。

**规则**：手写、确定性、无全局可变状态；只被 `_test.go` 引用；`archtest` 检查。

---

## 4. 测试用例组织与夹具规范

### 4.1 目录布局示例

```text
internal/
  archtest/arch_test.go
  model/model_test.go
  text/text_test.go
  parse/parse_test.go
  parse/gotree/gotree_test.go
  extract/extract_test.go
  extract/testdata/
    macros/
    guards/
    declarators/
    scopes/
    includes/
  analysis/analysis_test.go
  analysis/testdata/
  index/store_contract_test.go
  index/sqlite/sqlite_test.go
  indexer/indexer_test.go
  config/config_test.go
  workspace/workspace_test.go
  lsp/lsp_test.go
  lsp/testdata/transcripts/
  app/app_test.go
  testkit/
    fixtures.go
    golden.go
    fake_watcher.go
    fake_clock.go
    fake_store.go
    fake_service.go
    storetest/
```

说明：具体文件名以实现时为准；原则是每个包有独立测试入口，golden 放各包 `testdata/`，契约套件只被 `_test.go` 引用。

### 4.2 三层 fixture

按“能证明规则的最低层”选择：

1. **内联片段**：单文件字符串，适合 `text`、`parse`、`extract`、`analysis` 的表驱动用例。最快、最容易读。
2. **内存工程**：`map[path]content` → `parse` → `extract` → `Facts` map → `analysis`；不写磁盘、不建 DB。适合跨文件 include、header context、候选排序、同名函数不合并等。
3. **临时目录工程**：真实文件 + SQLite + fake/真实 watcher；适合 `workspace`、`indexer`、`index/sqlite`、`app`。

原则：能用第 1 层证明的，不要用第 3 层。例如类型推导不应该为了测一个 `int (*fp)(int)` 去启动 SQLite。

### 4.3 表驱动与命名

- 每个 case 独立、可单独 `-run`，不依赖前一个 case 状态。
- 测试名表达行为，不表达实现细节：
  - `TestGuard_ConditionEvaluatedAtOwnOffset`
  - `TestInclude_FuzzyBareNameRejected`
  - `TestType_AutoRValueReferenceUnknown`
  - `TestEvidence_PartialScopeNoNegativeClaim`
- 上游 bug 固化为回归用例；参考 `cpp_ls` 的 `implementation_declaration.rs`（definition 是事实标记，不是文本猜 `}`）。
- 表驱动结构建议包含：`name`、`files`/`source`、查询位置、`want`（结构化结果）、`wantCaveats`、`wantUnknownWhy`。

### 4.4 断言与 normalize

- 查询结果断言 `(file, line, kind, confidence, evidence, caveats)`，不要断言内部 `SymbolID` 指针或数据库行号。
- 路径 normalize 成 `<ROOT>/...`；golden 里不出现绝对路径、时间戳、generation。
- 类型断言用结构化字符串或语义比较，例如 `Array(Pointer(int))`，不要比较内部内存布局。
- LSP 转录 normalize 掉易变 ID/时间戳/绝对路径，保留方法、错误码、范围、能力声明。
- 树摘要 golden 文件头保留语言、grammar version、grammar blob SHA、fixture 名、digest。
- 对多候选结果断言顺序和集合；排序必须确定性。

### 4.5 错误、未知与证据的断言

- I/O/DB 失败是 `error`；推导不出是 `TUnknown{UnknownWhy}`；空结果看 `Answered`、`Fidelity`、`Completeness`、`Caveats`。
- 证据真值表：`SupportsNegativeClaim = Fidelity==Resolved && Completeness==ScopeTotal`；一期纯 Go 最高 `Indexed`，不能把空结果说成“不存在”。
- `Lowered` 只能降级；`Status` 区分 OK/Degraded/Partial/Unsupported/Refused。
- 候选置信度：`Exact/Strong/Weak/Heuristic` 有明确触发规则；启发式结果不能标 Exact。

### 4.6 替身与 golden 约定

- 手写 fake，不引入 mock 生成框架；不使用真实时间/网络/随机。
- 每个测试用 `t.TempDir()` 和独立 SQLite 文件；`t.Cleanup` 关闭资源；不共享 DB。
- 并发同步用 channel/barrier，不用 `time.Sleep`；超时只作为防挂死保护。
- `t.Parallel()` 只用于真正独立的测试，不用于共享 DB 或全局状态。
- 真实 `fsnotify`、Windows 路径/编码、真实 LSP stdio 放独立 smoke/e2e，带超时。
- golden 更新用显式 `-update`，不允许测试运行时自动覆盖。
- 测试数据许可证：不把第三方厂商 SDK 直接提交进仓库；使用合成 fixture 或脱敏小样本；大型语料按许可证/体积放外部或用户提供路径。

### 4.7 测试代码质量

- 测试代码按生产代码标准审查：早返回、清晰的 helper、无隐藏全局状态。
- `testkit` 不泄漏到生产代码；`archtest` 检查。
- 不写“只断言不 panic”的语义测试；必须有明确结果/原因断言。
- 不复制上游代码；只提取测试思路、数据结构和用例设计。

---

## 5. 具体测试用例矩阵（节选）

### 5.1 C/C++ 语义用例

| 主题 | 代表用例 | 期望/断言 |
|---|---|---|
| 声明符/类型 | `int *a[10]`、`int (*p)[10]`、`int (*fp)(int)`、`int *f(int)` | 分别得到 `Array(Pointer(int))`、`Pointer(Array(int))`、`Pointer(Function(...))`、`Function(Ret=Pointer(int))` |
| 类型 unknown | `auto&&`、`typeof(expr)`、未解析 typedef、typedef 环、递归深度超 8 | 明确 `TUnknown{UnknownWhy}`，不首匹配、不死循环 |
| 作用域 | 局部遮蔽全局、`for` 初始化变量离开循环不可见、参数优先、`static` 在定义文件及其传递 include 闭包内、同名函数不合并 | 按源码顺序和可见性层级返回；多候选保留并带置信度 |
| static 可见性 | `impl.c` 的 `static helper` 被 `a.c` 通过 `#include` 文本包含：`a.c` 可见，未包含它的 `other.c` 不可见；头文件 `static inline` 被多个源文件包含：每个包含者都能导航到该头文件定义；不同头文件同名 static 不合并 | 可见范围 = 定义文件 + 包含它的传递 include 闭包；不在闭包内过滤；头文件查询按 header context 选上下文 TU；多候选按 include 距离/guard 排序并保留 |
| 成员/重载 | `p->c` 按接收者类型区分局部/全局成员；重载返回类型不一致 | 接收者未知时弱匹配并标注；重载不唯一时返回候选/Unknown，不猜第一个 |
| 宏/guard | `__IO uint32_t` 同长度 blank 后恢复；`#if 0` 内花括号不平衡不吞后续声明；`#ifndef X` 后紧跟 `#define X`；`#if __has_include`；`Unknown \|\| 1`；`#if` 未定义名默认 Unknown / `assume_undefined` 开启后 assumed | guard 在条件自身偏移求值；未知分支保留；修复不改变字节偏移；结果带 caveat |
| 语义边界 | 匿名 union/struct 保留命名字段+类型；`#if 0` 内 written 符号保留在 documentSymbol；include guard 接受规范/`#if !defined`/`#pragma once` | 匿名成员低成本展开否则 Unknown+phase 2；outline 附 guard/caveat；非规范 guard 不认 |
| include/header | 引号相对路径 → `-I` → `include_roots_above` → fuzzy tail；裸名拒绝、quoted 唯一裸名例外；`.h` 双 grammar 损伤比较；header context 顺序；`headers_only` | 解析质量/候选来源正确；raw include 边保留；默认不扫描库实现文件，显式关闭 `headers_only` 后才索引 |
| 证据/负声明 | 索引未完成、parse error、guard Unknown、库 `headers_only` | 结果带 `Caveats`；phase 1 空结果不能当作 `Known::No` |
| 索引/工作区 | 单文件事务失败回滚；每次成功 ReplaceFile generation 递增；删除级联；raw include 反查；并发读写；overlay 覆盖磁盘、关闭恢复；watcher 溢出重扫；fuzzy 不读 overlay | 语义与快照隔离符合 §6.2/§5.6；删除目标后 raw include 保留且 resolved 置空 |
| LSP | 初始化前 `-32002`；shutdown 后 `-32600`；参数错误 `-32602`；取消在请求 goroutine 启动前注册；重查询 4 槽 + 快查询 2 槽；满槽排队；15s 从收包起算；shutdown 取消排队/等 in-flight；exit 无 shutdown 退出码 1；一期只支持 UTF-16 | 协议状态机和错误码正确；通知同步应用；不依赖真实 analysis |
| 端到端/CLI | stdio 全流程；索引中查询不崩；progress 闭合；stdout 无日志；CLI index 增量/损坏 DB 重建 | 装配正确、退出码正确、日志走 stderr |

### 5.2 `index.Store` 契约测试矩阵

| 契约点 | 用例 | 断言 |
|---|---|---|
| 文件替换 | 同文件重复 `ReplaceFile` | 旧符号/宏/include 不残留；generation 更新 |
| 事务原子性 | 注入写入失败 | 旧 facts 保留；不留半文件状态；generation 不变 |
| 删除级联 | `DeleteFile` | 文件行、符号、宏、include、guard 全部清理 |
| raw include | quoted/angled/宏/未解析 include | `raw_norm`/`tail_key`/`angled`/resolution 保存；按 tail 反查 |
| 名字索引 | 大小写不同名字、Windows path | 名字精确大小写敏感；`name_fold` 仅模糊；`path_key` Windows 折叠 |
| 类型/作用域 | `type_blob`、文件级 scopes | 往返一致；不持久化局部作用域 |
| 并发 | 单写 + 多读 | `-race` 无竞态；查询拿到一致快照 |
| 迁移 | schema/tool 版本不匹配 | 重建/迁移符合预期，不静默读坏数据 |

### 5.3 `parse.Runtime` 契约测试矩阵

| 契约点 | 用例 | 断言 |
|---|---|---|
| 指纹 | C/C++ grammar、fixture 源 | `GrammarBlobSHA256` 匹配锁定值；源 SHA 固定 |
| 摘要 | 固定 fixture、畸形摘要 | `lwd-tree-v1` tree digest golden 一致；小 fixture canonical dump、大 fixture digest；不完整/多余节点/非法 UTF-8/反向 span fail-closed |
| 增量 | 插入/删除/替换/多编辑/无 edit、72 步编辑会话、随机序列 | clean 树 `incremental == fresh`；已知差异 allowlist 未列出/过期即失败；回退 fresh 可观察 |
| limits | timeout/memory/node limit、strict | 默认 Timeout 2s、MemoryBudget `max(128MiB, 64*len)`；`ParseStoppedEarly` + reason 逐项正确；有 partial tree 返回 `partial tree + ErrStopped`；不泄漏树 |
| 生命周期 | Close/Reparse/旧 Node、双释放、无 edit | 幂等、无效访问不 panic、独立句柄、不重复释放；`Tree.Source()` 不可变；Node 关闭后 `Valid()==false` |
| 并发 | 多 goroutine Parse/Query、parent-link 首访 | `-race` 通过；Query/Tags 并发安全；同树只读；Close/Reparse 禁止边界明确 |
| Query/Tags | ValidateQueryPatterns、match limit、终止性 | pattern 无结构错误且 curated query 至少一个 fixture 命中；截断用显式 `Truncated`；不无限匹配 |
| UTF-16 | 特殊输入 | `ParseUTF16` 映射正确；默认路径仍 UTF-8 |
| 错误 | 非法/不完整输入、adapter recover | 返回错误/错误节点符合契约；`ErrInternal` 不被当作正常 |
| fuzz | seed 重放/变异 | PR 只重放 seed；nightly 变异；不 panic/不超预算 |
| benchmark | 计时前 parity 预检 | 完整 parse 才计时；计数器/分配可报告 |

### 5.4 LSP 契约测试矩阵

| 契约点 | 用例 | 断言 |
|---|---|---|
| framing | 分片读、多消息、非法 header/JSON | 正确解析/错误响应；fuzz 不崩 |
| 生命周期 | initialize 前/后、shutdown、exit、EOF | `-32002`/`-32600`/`-32602` 等错误码正确 |
| 取消 | 请求后立即取消、排队取消、in-flight 取消 | 取消注册先于 goroutine；返回取消错误；不泄漏条目 |
| 并发 | 重查询 4 槽 + 快查询 2 槽、满槽排队、15s 从收包起算 | 快查询不被重查询占满阻塞；超时 `-32802`、取消 `-32800`、内部 `-32603`；取消优先 |
| shutdown | 排队/in-flight 未完成时 shutdown、handler 忽略 ctx | 停止接受新请求；排队取消 `-32800`；等待 in-flight；忽略 ctx 时 ctx.Done 回复并丢弃迟到结果、不写第二帧 |
| 退出 | exit 无 shutdown、shutdown 后 exit、EOF | 无 shutdown 退出码 1；shutdown 后 0；EOF 按无 shutdown |
| 映射 | URI 特殊字符/Windows 盘符/UNC、UTF-16、位置编码 | 往返正确；位置不偏移；一期只支持/声明 UTF-16，不启用 utf-8 协商 |
| 能力 | initialize 返回 capabilities | 只声明已实现能力；未声明方法 `-32601`；非法 JSON `-32700`、非法 URI/参数 `-32602` |
| 通知顺序 | didOpen/didChange/didClose 后紧接请求 | 通知在 read loop 同步应用；请求看到最新文档；用 gate 确定性控制 |
| 结果 | 空/多候选/unknown/caveat | 单值 `null`、列表 `[]`；hover MarkupContent markdown；不把 unknown 伪装精确 |

### 5.5 性能、内存与语料评估

- **Benchmark 分层**（详见 `research/notes/T4-index-eval-ci-tests.md` §3.5）：
  - 单元 benchmark：`BenchmarkParseC/Cpp`、`BenchmarkExtract`、`BenchmarkQuery`、`BenchmarkIndexBuild`、增量单字节/无 edit；单独跑，release 构建，记录 ns/op、allocs/op。
  - 冷索引门：固定 fixture、min-of-N（最小值比均值稳定）、baseline 记录 Go/OS/arch、超过基线 15% 才失败、环境变量显式开启/更新 baseline、`-race` 下只打印不判定、防“空基准”（files/nodes 为 0 失败）。
  - 真实语料 perf：冷索引、search p50/p95、增量重索引、DB+WAL 体积；延迟断言与后台更新持锁时间分开（参考 cpp_ls `latency.rs`）。
  - 墙钟/延迟断言只在 release、非 race、独立 job 运行；先 report-only 再 blocking；先 3 次重复取中位数，硬上限每次重复都检查；不把 debug/race 的慢当回归。
- **内存**：
  - **HeapAlloc 与 OS RSS 必须分开报告**；`runtime.MemStats.HeapAlloc` 不能冒充 RSS（gortex `residentBytes` 是反例）。Linux 读 `/proc`，Windows 用 `GetProcessMemoryInfo`。
  - 稳态与峰值分开；`MemoryReport` 字段/估算；打开文件树 LRU/字节限额；解析并发 1–2；大文件串行；目标暂定 100 万行稳态 ≤200MB（待真实语料校准）。
  - 测量测试用独立 build tag/环境变量门控，只记录或宽松阈值；真实 RSS 测量不进 PR 必过门禁。
- **增量 vs fresh**：同一编辑脚本，比较 digest、facts、查询结果；性能对比单独记录；索引层可用随机操作序列对照内存模型（见 §3.6）。
- **语料任务集**（参考 gortex 的“任务集 + 标准答案”思路）：
  - tier 化任务：exact / include / library / type / guard / unknown / symbol-index / highlight；
  - 固定任务 schema 与版本 key：tool commit、grammar blob SHA、extract/schema 版本、config hash、corpus commit；任一变化不可直接比较；
  - 指标：top-1/top-k、hover 类型准确率、unknown 率、错误命中率、错误负声明率（一期应为 0）、解析失败率、include resolution 分布；负结果必须报告；评分器本身要有 smoke/数学/配置解析自测；
  - 小型确定性 fixture 进仓库；大型语料按许可证/体积放外部或用户提供路径。
- **纯 Go 性能/RSS**：D60 已调整为暂不做纯 Go vs cgo 性能对比；以纯 Go 自身 benchmark、MemoryReport、合成语料先测、真实语料后续校准为准；不把早期“4x 快”或“10x 慢”当结论。
- **可选 oracle**：可用 clangd/编译器做离线标准答案来源，但不进入默认 CI，不作为运行时依赖。

### 5.6 T5 语义用例清单摘要

完整清单见 `research/notes/T5-semantic-test-cases.md`（396 行，118 条主用例 + 24 条边界/unknown 用例）。本文件不重复全部条目，只记录已合并的高优先级主题：

| 主题 | 用例范围 | 代表用例/断言 |
|---|---|---|
| 声明符与事实抽取 | T5-D01–D18 | `void (foo)(int a, char *b);` 与 `void (*bar)(int a);` 区分；`struct sk_buff` 多声明符/位域/函数指针字段；匿名聚合借 typedef 命名；`__IO uint32_t`、`typeof(*p)`、C51 `__irq` 恢复 |
| 作用域与名字解析 | T5-S01–S16 | 类名声明在类外；参数/局部只在函数/块内；`for`/range-for/结构化绑定/switch/label；`struct foo { int x; }; int foo;` ordinary/tag 分离；类外定义无限定名归属；源码顺序（`int a = a + 1` 的初始化器） |
| 类型推导与成员 | T5-T01–T17 | `auto` 子集/链式/环/无初始化器；`auto&&` 一期 Unknown；`auto*` 非指针校验；重声明一致类型；匿名 union 成员；函数指针返回函数；`record_id` 区分同名 struct |
| 宏/条件/guard | T5-C01–C32 | C99 `#if` 表（true/false/unknown、短路、宏值递归）；`#ifndef X` 后紧跟 `#define X`；guard 自身偏移；`Unknown \|\| 1`、`Unknown && 0`；等长 blank；inactive 分支保留；`#if __has_include` Unknown |
| include/header/库 | T5-I01–I11 | include 优先级；header context 顺序；`headers_only` 默认；`.h` 双 grammar 损伤比较；平手用 hint；库实现文件默认不索引 |
| 定义/跨文件 | T5-Q01–Q10（含 Q05a–e） | 声明↔定义；static 可见范围（定义文件 + 传递 include 闭包）；不同头文件同名 static 不合并；guard 状态排序；header context 选上下文 TU；`extern` 匹配定义 |
| LSP/查询层 | T5-L01–L10 | 宏 hover 显示宏体/类别/guard；inactive caveat；outline 保留 dead 分支符号；局部 highlight 只标当前文件/当前函数；空结果不声称“不存在” |
| 边界/unknown | T5-E01–E24 | 解析损坏、宏生成声明、未解析 typedef、模板、深度超限、guard Unknown/Inactive、headers_only、索引未完成等返回显式 unknown/caveat |

Phase 0 优先落地：T5-C01–C10、T5-T01–T07、T5-D01–D18、T5-S01–S06、T5-Q05a–e；其余按实现阶段补齐。

### 5.7 T2 解析运行时测试矩阵摘要

完整清单见 `research/notes/T2-parse-runtime-tests.md`（536 行），按系列组织：

| 系列 | 范围 | 重点 |
|---|---|---|
| C | Runtime 契约 C-01–C-30 | 指纹、摘要、增量、limits、生命周期、并发、Query、UTF-16、错误；同一套跑 `gotree` 与未来 cgo 回退 |
| D | digest golden D-01–D13 | `gts-deep-tree-v1` 风格自定界摘要、fail-closed、第一处分歧诊断 |
| I | 增量 I-01–I-18 | clean-only 硬相等、allowlist/ledger、72 步会话、clamp-start/后缀复用/回退 fresh |
| L | limits L-01–L-10 | timeout/memory/node limit、strict、stop reason、非 strict 空 ERROR 根 |
| Y | 生命周期 Y-01–Y-10 | 双释放、无 edit 独立句柄、关闭后安全访问、并发句柄计数 |
| Q | Query/Tags Q-01–Q-11 | `ValidateQueryPatterns`、match limit、终止性、捕获分配 |
| U | UTF-16 | 特殊输入映射；默认路径仍 UTF-8 |
| R | 并发/race | 共享 Adapter/Query、延迟 parent-link 首访、禁止边界 |
| Z | fuzz Z-01–Z-08 | PR seed 重放、nightly 变异、预算、`ErrInternal` 失败 |
| B | benchmark B-01–B-10 | 计时前 parity 预检、确定性计数器、真实语料 |

建议契约套件放 `internal/parse/parsetest`，由 `gotree` 与未来 cgo 回退共用。T2 还建议把“测试接线元门”纳入 CI：检查被 `-run`/workflow 点名的测试确实存在且产生 pass 事件，避免测试文件写了但从未运行（gotreesitter 曾积压 122 个从不运行的测试文件）。

---

## 6. 上游开源项目测试经验总结

以下项目均为本地浅克隆，commit 见附录 A；只提取测试思路，不复制代码。

### 6.1 `cpp_ls`（Rust，MIT，commit `7b95635ae8c0`）

**测试组织**：

- `crates/cpp_code_analysis/tests/suite/` 有 86 个主题测试文件、实测 1311 个 `#[test]`，覆盖 definition、header_context、library_config、conditional_environment、macro_expansion、inactive_regions、completion、diagnostics、hover、layout、lifetime 等；另有 `tests/params.rs` 验证参数事实的结构化 lowering。
- 语义测试大量使用内存 `MemoryFiles`/`Session`，不写磁盘、不启动 LSP；只有配置、编译数据库发现、库 root、header context、持久化等才用 `DiskFiles` + 临时目录。
- `crates/cpp_ls/tests/suite.rs` 把测试合并为一个测试目标（减少链接成本）；`crates/cpp_ls/tests/suite/handshake/` 是唯一真正以客户端身份走 stdio 的端到端测试，用 `ask_until`/deadline 轮询懒索引，并会应答 server→client 请求。
- `crates/cpp_ls/tests/suite/progress.rs`：断言 wire 上的 `$/progress` begin/report/end 闭合。
- `crates/cpp_ls/tests/suite/watch_rescan.rs`：watcher 风暴/目录新增不触发整库 reload，而是 reconcile，服务继续应答。
- `crates/cpp_ls/tests/suite/latency.rs`：仅 release 运行，分开断言请求总延迟和后台更新锁持有预算，区分“锁等太久”和“请求自身慢”。
- `crates/cpp_ls/tests/suite/global_allocator.rs`、`no_global_state.rs`、`api_style.rs`：源码扫描 + allowlist（每条必须写理由）做架构约束。
- `crates/cpp_ls/tests/suite/common.rs`：`a_temp_directory` 用进程 ID + 原子计数避免并行测试共享临时目录；但上游仍有固定名临时目录残留，不能照搬。
- 缺陷回归以行为/问题命名：`implementation_declaration.rs`（definition 是事实标记，不是根据文本猜 `}`）、`conditional_environment.rs`（宏时间线/条件分支）、`reported_hover.rs` 等；模块注释写清修复前的错误答案。

**可采纳/借鉴**：

- 【采纳】内存工程 + 独立 stdio 端到端的分层。
- 【采纳】懒索引查询用带 deadline 的轮询，不用 sleep 假定调度；应答 server→client 请求。
- 【采纳】progress/watcher/latency 的 wire/边界断言；latency 只 release 跑、拆开锁持有与请求耗时。
- 【采纳】源码级架构约束测试 + allowlist 必须写理由。
- 【采纳】唯一临时目录与并行测试隔离。
- 【借鉴】bug 命名回归测试、模块注释记录问题来源与断言意图。
- 【不照搬】Rust 测试框架/单测试目标技巧/完整 C++ 前端测试规模；不照搬“无 golden”做法（本项目保留 `FileFacts`/树摘要/LSP 转录 golden）；不复制其测试代码。
- 【补充】T5 已从 `cpp_code_analysis/tests/suite` 提取 118 条可转一期的语义用例，摘要见 §5.6，完整清单见 `research/notes/T5-semantic-test-cases.md`；T1 详细证据见 `research/notes/T1-cppls-norn-tests.md`。

### 6.2 Norn（Rust，Apache-2.0，commit `d10faa920fcd`）

**测试组织**：

- 核心 crate 有大量内联 `#[test]`（`crates/si-core/src` 与 `si-cli/src` 实测 181 个），覆盖条件求值、宏展开、include 查找、static 可见性、同名成员区分、变量赋值追踪等。
- `cond.rs` 有 C99 `#if` 三态大表（`Unknown || 1`、`Unknown && 0`、除零/溢出 Unknown、字符常量/无符号算术等）；`mask.rs` 覆盖等长/换行保持、guard 栈、include 收集；`units.rs` 用 `Tree::again` vs fresh 做增量等价；`link.rs` 覆盖 static include 可见性、同名成员区分（参数/全局/强转/成员链/返回值/局部函数指针）、宏定义顺序、条件分支初始化、函数指针赋值追踪。
- `session.rs` 用 `Update` 计数（loaded/extracted/changed/removed/added）和 layout 与 fresh 全等断言增量正确性；覆盖 stamp 相同但内容变化、内容未变但 mtime 变、宏变化导致重抽取、文件增删、按名字 include 反查、header reader 配置变化重读。
- `crates/si-cli/tests/lsp_ready.rs`：真实二进制 stdio，索引未完成时 hover 也要应答；先立刻 hover，再每 50ms 轮询 `si/status` 到 ready 后再查，验证“索引中不崩、完成后能答”。
- `crates/si-cli/tests/lsp_relation.rs`：真实二进制 stdio，验证 static 函数的 callees 不跨文件串、被配置排除的 callers 显式返回 excluded/excludedBy。
- `crates/si-cli/tests/live_callers.rs`：真实二进制，验证同名函数/宏调用者去重、limit/truncated 计数、稳定前缀；`mcp.rs`/`setup.rs` 覆盖宏/成员调用、`#if 0`、新增文件、setup 幂等与保留用户内容。

**可采纳/借鉴**：

- 【采纳】行为命名的语义回归用例；宏定义顺序、static 可见性、include 顺序、同名成员区分、条件分支存储等用例可直接转成我们的 `analysis`/`extract` 表驱动 case。
- 【采纳】C99 `#if` 三态表、`Unknown || 1`/`Unknown && 0` 短路、除零/溢出 Unknown。
- 【采纳】增量 == fresh 全等断言 + `Update` 计数（loaded/extracted/changed/removed/added）精确断言重处理集合。
- 【采纳】真实二进制 stdio 测试 + 状态轮询 + deadline；应答 server→client 请求。
- 【采纳】limit/truncated 等边界计数测试。
- 【借鉴】内联单元测试与 CLI 集成测试分开；我们按 Go 包边界组织，不照搬 Rust 内联方式；不照搬真实 sleep/进程级缓存。
- 【补充】T5 已将 Norn `cond.rs`/`mask.rs`/`link.rs` 等场景转为 T5-C01–C32、T5-S01–S16、T5-Q05a–e；static include 可见性修正见 §8.2；T1 详细证据见 `research/notes/T1-cppls-norn-tests.md`。

### 6.3 `gotreesitter`（Go，MIT，commit `84b26994dfb2`）

**测试组织**：

- 根模块纯 Go 测试（`roottest/parse`、`roottest/query`、`internal/engine`、`grammars` 等）覆盖公开 API、内部引擎、limits/生命周期/并发/query/fuzz；`cgo_harness` 是独立 Go module + build tag，放 C oracle 差分、规范增量、错误恢复 board、真实语料 benchmark，普通 `go test ./...` 不编译 cgo。
- 摘要/golden：`gts-deep-tree-v1` 前序节点流 SHA-256（type/field 长度前缀、span/point、named/extra/missing/error/hasError flags、childCount；自定界 fail-closed；不含数字 symbol ID；NUL token 名归一为空串）；fixture 固定源 SHA/压缩 SHA/深度摘要/必需 node kind；负向测试验证 fail-closed；`dump.v1` 提供第一处分歧 path/category/Go/C 值。
- 增量模型：默认开启的纯 Go 自比较门只对 fresh clean 树硬断言 `incremental == fresh`（full-span 且递归零 `IsError`/`IsMissing`，不用 `HasError`）；已知差异用精确签名 allowlist（未列出失败、过期失败）；另有 72 步 LCG seed 会话、随机序列、clamp-start、后缀复用、回退 fresh 等定向回归；cgo 四向 D8 parity 区分 clean/error 分支。
- limits/生命周期/fuzz/benchmark：`ParseWorkLimits`/Timeout/MemoryBudget/strict 停止原因逐项断言（非 strict 可能 `err==nil` + 空 ERROR 根）；双释放/无 edit 独立句柄/延迟 parent-link 并发首访；fuzz 分层（PR 只重放 seed，nightly 变异，4KiB/250ms/64MiB 等预算，例外表必须有提交复现）；benchmark 计时前先预检 parity，确定性 counters 优于墙钟。
- 测试接线元门：`cmd/citestplan`、`require_test_passes.py`、ratchet 检查被点名的测试确实存在并运行（README 记录曾积压 122 个从不运行的测试文件）；`-run` 过滤是常见漏测来源。

**可采纳/借鉴**：

- 【采纳】grammar blob SHA + tree digest golden；先报 grammar 变化再报 diff；摘要 fail-closed + 第一处分歧诊断。
- 【采纳】clean-only 增量硬相等 + allowlist/ledger（未列出/过期失败）；72 步编辑会话、随机序列、回退 fresh 定向回归。
- 【采纳】limits/stopped/生命周期/并发契约；fuzz 分层（PR seed 重放 + nightly 变异）；benchmark 前预检。
- 【采纳】测试接线元门：防止测试被 `-run`/workflow 静默跳过。
- 【借鉴】cgo 回退与纯 Go 跑同一套 `parse.Runtime` 契约测试；轻量 parity/第一处分歧工具；计数器 ratchet。
- 【不照搬】206 语言 fleet、Docker-only/C oracle 默认依赖、119 scanner fuzz wrapper、GLR/forest 审计、120 分钟 exhaustive parity、全树大 golden、Node 布局硬断言、`SetParseWorkLimits` 配增量路径。
- 【补充】T2 详细矩阵与证据见 `research/notes/T2-parse-runtime-tests.md`；摘要见 §5.7。

### 6.4 `grepnavi`（Go，MIT，commit `dd72be6f27c9`）

**测试组织**：

- `lsp/` 下 10 个 `_test.go`、约 2036 行、55 个 `Test*`；进程内 `io.Pipe` + 手写 `Content-Length` 帧驱动真实 server，辅以直接调用 handler/dispatch 的白盒测试。
- `lsp/lifecycle_test.go`：shutdown 期间仍读取消、请求后立刻取消、乱序生命周期拒绝（`-32002`/`-32600`）、非法参数（`-32602`）、URI 特殊字符/Windows 盘符/UNC 往返、documentSymbol 跟随打开 buffer。
- `lsp/concurrency_test.go`：并发请求、排队取消（`-32800`）、请求 context 继承取消；用占满槽位制造排队，不依赖真实耗时。
- `lsp/corpus_test.go` / `precision_corpus_test.go`：环境变量门控语料测试 + 基线 JSON + 容差（命中率降/错误率升超阈值才失败），更新走显式写开关。
- `lsp/decl_test.go`、`features_test.go`：声明范围、注释/字符串过滤、局部高亮作用域、成员调用解析等；多数属于 `analysis` 规则，不应照搬进 `internal/lsp`。

**可采纳/借鉴**：

- 【采纳】LSP 生命周期/取消/并发测试用例设计；用内存 pipe 驱动，不启动真实编辑器。
- 【采纳】URI/UTF-16/注释关键字守卫/局部 highlight 等边界用例；但语义规则放 `analysis`，lsp 只测协议映射。
- 【采纳】语料测试的“环境变量门控 + 基线 + 容差 + 显式写开关”思路。
- 【拒绝/修正】不照搬其 5ms 轮询和 200ms 耗时断言；不照搬“超时只查 deadline 存在”的弱测试；framing 只测单帧的缺口由本项目补齐（分片、多帧、非法头/JSON、UTF-8 字节长度）。详见 `research/notes/T3-lsp-runtime-tests.md`。

### 6.5 `poly-lsp-mcp`（Go，MIT，commit `ebc933fd48d6`）

**测试组织**：

- `daemon/daemon_test.go`、`identity_test.go`、`lifetime_test.go`、`idle_autostart_e2e_test.go`、`memlimit_test.go`、`options_test.go` 等：daemon 端到端、锁/身份、空闲退出、自动启动、内存限制、选项重建。
- `memlimit_test.go` 用 `debug.SetMemoryLimit` 断言 GOMEMLIMIT 行为；`identity_test.go` 测锁互斥、socket 路径、state 归属。

**可采纳/借鉴**：

- 【借鉴】若未来引入进程/daemon/clangd 后端，资源限制、身份/锁、空闲回收、重连、端到端生命周期测试可参考。
- 【不采纳】一期不引入 daemon 架构；不复制其测试代码。

### 6.6 `gortex`（Go，Apache-2.0，commit `6f772161534d`）

**测试/评估组织**：

- `docs/04-evaluation/methodology.md`：三轴评估（检索质量 / agent 行为 / 系统性能）；任务集（5 类任务 × 3 个 × 5 类）、标准答案、WITH/WITHOUT 对比、负结果要求（(c) 类必须报告）、预算/成本报告；任务集先写 canonical answer 再看输出。
- `docs/ci-testing.md` + `internal/testenv/deep.go`：PR 受影响包测试选择、deep/nightly 测试、`GORTEX_TEST_DEEP` 严格布尔解析、只缩放工作量不缩放断言、分片/时长表、失败重跑规则、CI result 门禁；选择器/分区器自身有隔离 Git/Go 模块测试。
- `bench/index-perf`：冷索引固定 fixture、min-of-N、baseline 记录 Go/OS/arch、15% 容差、env gate、`-race` 跳过、防空基准；`bench/perf`：真实 SQLite 冷索引 + search p50/p95 + 增量 + DB/WAL 体积；反例：`residentBytes` 实际返回 HeapAlloc 却叫 RSS。
- `bench/check-budgets/`：重复 3 次取中位数、每次重复检查硬上限、缺失/错单位显式失败、指标/场景闭表、host class；harness 自身有数学/配置/解析测试。
- `internal/indexer` 的 property 测试：默认 3 个 seed、deep 12 个，稀疏增量 builder 与 flat index 结果差分；SQLite store 测试覆盖跨 chunk 回滚、参数上限、`EXPLAIN QUERY PLAN`、WAL 取消、读者不拿写锁、迁移/损坏/重开；`TestSchemaParityAudit` 做枚举/schema 孤儿审计。
- `eval/tests`、`bench/fixtures`、`internal/fixtures` 等测试数据；`eval` harness 自身有 smoke/Hypothesis 属性测试。

**可采纳/借鉴**：

- 【采纳】语料任务集 + 标准答案 + 负结果/unknown 统计；指标不只看命中率，还看错误负声明和 unknown 率；评分器/harness 自身要测。
- 【采纳】PR 快测与 nightly/deep 测试分层；`deep` 严格布尔、只缩放工作量不缩放断言；benchmark/RSS 独立门禁。
- 【采纳】property/随机序列差分测试（默认小 seed、deep 大 seed）；冷索引 min-of-N + baseline + 容差；HeapAlloc 与 OS RSS 分开报告。
- 【借鉴】budget 测试（本项目的查询延迟/内存预算可参考，但用宽松阈值、release 构建、先 report-only 再 blocking）；10–20 行小表，不照搬 885 行策略。
- 【不照搬】其受影响包选择器/测试分片/agent 评测矩阵/MCP-daemon 测试规模；本项目包数少，PR 直接全量 + race 更简单可靠。

### 6.7 `clangd`（LLVM，Apache-2.0 with LLVM exceptions，commit `d50e969811b0`）

**当前决策**：D59 明确 clangd 子进程精度后端暂不做、未来再考虑。本文件不把 clangd 作为测试依赖。

**未来若启用时的测试隔离原则**（来自 `research/notes/A-clangd-libclang.md`）：

- 默认单测不需要 clangd；
- precision 包用 `net.Pipe` 假 LSP server + fake resolver 做契约测试；
- 真实 clangd 测试用 `exec.LookPath` 跳过，不进入默认 CI 必需项，只做可选 smoke；
- 版本兼容矩阵（clangd 17–23）单独跑；编码/位置转换单独测。

**结论**：【不采纳】当前阶段引入 clangd 测试依赖；仅保留未来接口接缝的测试设计记录。

### 6.8 上游经验采纳清单

| 来源 | 直接采纳 | 借鉴/改造 | 不照搬 |
|---|---|---|---|
| cpp_ls | 内存工程语义测试、独立 stdio e2e、懒索引轮询、progress/watcher/latency 断言、源码架构约束+allowlist、唯一临时目录、latency 拆锁持有/请求 | bug 命名回归、release 延迟预算、源码审计扫描器自测 | Rust 测试框架、单测试目标技巧、完整 C++ 测试规模、无 golden |
| Norn | 行为命名语义用例、C99 `#if` 三态表、增量==fresh、Update 计数、真实二进制 stdio 状态轮询、limit/truncated 测试 | 内联单元测试按 Go 包边界改写、session 增量判定用例 | Rust 内联组织方式、真实 sleep、进程级缓存 |
| gotreesitter | grammar SHA/tree digest fail-closed、clean-only 增量+allowlist/ledger、72 步编辑会话、limits/生命周期/并发契约、fuzz 分层、benchmark 前预检、测试接线元门 | 轻量 parity/第一处分歧诊断、计数器 ratchet、真实语料 benchmark | 大型 cgo oracle 默认依赖、206 语言 fleet、Docker-only、全树大 golden |
| grepnavi | LSP 生命周期/取消/并发用例、URI/UTF-16、局部高亮/注释过滤 | 语料问答评估、基线+容差+显式写开关 | 与一期无关的功能测试、5ms 轮询/200ms 耗时断言 |
| poly-lsp-mcp | 资源限制/daemon 生命周期测试思路 | 未来进程后端参考 | 一期引入 daemon |
| gortex | 任务集 + 标准答案 + 负结果统计、deep/nightly 分层、property/随机序列差分、冷索引 min-of-N+baseline、HeapAlloc/RSS 分离 | 语料评估脚本、CI 选择、10–20 行 budget 小表 | agent 评测矩阵、MCP/daemon 规模、885 行预算表、受影响包选择器/分片 |
| clangd | 无（当前不做） | 未来 precision 隔离测试设计 | 默认依赖 clangd |

---

## 7. 落地阶段与 CI 门禁

### 7.1 Phase 0（walking skeleton）

必须落地：

- `archtest`：依赖边、`init()`/全局状态、`testkit` 隔离、`CGO_ENABLED=0` 构建；
- `model`、`text` 表驱动 + fuzz；
- `parse/gotree` tree digest、增量 vs fresh、limits/生命周期；
- `extract` 核心 C 声明符/宏/guard/作用域 golden；
- `analysis` 局部变量/类型推导/作用域表驱动；
- `index.Store` 契约 + SQLite 组件测试；
- `lsp` framing/lifecycle/cancel/并发；
- `app` stdio happy path；
- `go test -race ./...`、Linux/Windows `CGO_ENABLED=0` 构建。

### 7.2 Phase 1（完整导航基线）

增加：

- `workspace` overlay/快照/假 watcher；真实 fsnotify smoke；
- `config` TOML/CDB；跨文件/库 root/header context；
- Windows 编码/路径/CRLF/UTF-16 原生测试；
- 完整 LSP 转录和取消/超时/进度；
- 语料评估、benchmark/RSS/MemoryReport；
- Windows 原生 CI（交叉编译不算）；
- 纯 Go 性能/RSS 实测校准（暂不做 cgo 性能对比）。

### 7.3 Phase 2

- 新语义功能先补表驱动/回归用例，再实现；
- 补全/签名/重命名/全局 references/语义高亮等各自补协议与语义测试；
- 若未来启用 clangd 后端，新增 `internal/precision/clangd` 隔离测试和可选 smoke，不改变默认测试依赖。

### 7.4 CI 门禁

| 门禁 | 内容 | 频率 |
|---|---|---|
| PR Linux | `go test ./...`、`go test -race ./...`、archtest、短 fuzz、组件/契约/golden、少量 e2e | 每次 PR |
| PR Windows | `CGO_ENABLED=0 go test ./...`，重点路径/编码/CRLF/UTF-16 和 LSP e2e | 每次 PR |
| Nightly / deep | 长 fuzz、真实语料评估、benchmark/RSS、真实 fsnotify smoke、Windows 完整 e2e、cgo 回退构建/契约测试、property seeds 扩大 | 每日 |
| Release | Linux/Windows 预编译二进制、二进制 smoke、性能目标验收 | 发布前 |

补充规则（参考 T4 §3.6，按本项目规模裁剪）：

- 不照搬 gortex 的受影响包选择器/测试分片/885 行预算表；本项目包数少，PR 直接跑全量 + race 更简单可靠。
- Windows 原生 CI 使用 GitHub Actions `windows-latest`；真实语料接入前先用合成 fixture；性能目标暂定 100 万行稳态 ≤200MB、查询 50–100ms、冷索引秒到分钟级，待真实语料校准。
- LSP 客户端 smoke 覆盖 VSCode + Neovim 的 Windows/Linux 组合；gotreesitter `v1.0.0` final 继续跟踪。
- 采纳 **deep 缩放**：`LWCLANGD_TEST_DEEP=1`（严格布尔解析，拼写错误直接失败）只扩大随机 seed/文件数/fuzz 时长/语料规模，**不缩放断言**；普通运行保留同一不变量的小规模版本。
- 墙钟/延迟断言只在 release、非 race、独立 job 运行；先 report-only，稳定后再 blocking；失败重跑仅限无 race/panic/timeout 的批次，race/panic/timeout 永不重跑。
- `-race` 下 modernc SQLite 可能较慢；如参考 gortex 对生成库关闭 race 插桩，必须实测并在 CI 注释/TEST_STRATEGY 写明“只对生成库关闭，业务代码仍覆盖”。
- 失败日志保留子进程 stderr/索引状态；e2e 构建一次、`testing.Short()` 可跳过，隔离 cache/env，`t.Cleanup` 回收进程。
- fuzz 分层：PR 只重放 seed corpus，nightly 才做变异 fuzz；fuzz 发现的 bug 进跟踪 issue，不阻塞无关 PR。
- 测试接线元门：检查 `-run`/workflow 点名的测试确实存在并产生 pass 事件，防止测试文件写了但从未运行；`-run` 过滤/未接入 CI 是常见漏测来源。
- archtest/源码审计扫描器自身也要有测试（避免扫描规则写错导致“永远通过”）。

建议命令：

```bash
go test ./...
go test -race ./...
go test ./internal/extract -run TestGolden -update
go test ./internal/text -run '^$' -fuzz=FuzzPositions -fuzztime=10s
go test -bench . ./internal/...
```

### 7.5 测试预算与优先级

- 一期测试代码预算按 `docs/IMPLEMENTATION_MAP.md` 为 2–3k 行。
- 优先级：`extract`/`analysis` 表驱动与 golden > `index` 契约 > `parse` digest/增量 > `lsp` 生命周期/取消 > `workspace`/`config` > e2e。
- 端到端只保留少量关键路径，避免维护成本反过来拖慢语义迭代。
- 每个新语义规则至少有一个表驱动 case；每个上游 bug 至少有一个回归 case。

---

## 8. 已定决策、子代理调研与剩余验证

本文件已合并 T1–T5 调研笔记与 2026-12-23 决策（`IMPLEMENTATION_MAP.md` D61–D65）；以下保留调研来源与仍需实测/材料的事项。

### 8.1 子代理任务

| 编号 | 调研范围 | 预期产出 | 状态 |
|---|---|---|---|
| T1 | `cpp_ls`、Norn 的测试架构、fixture、LSP e2e、回归用例 | `research/notes/T1-cppls-norn-tests.md` | 已完成（505 行）；要点已合并到 §3.9/§3.10/§6.1/§6.2 |
| T2 | `gotreesitter` 的 digest/parity/增量/limits/fuzz/benchmark 测试 | `research/notes/T2-parse-runtime-tests.md` | 已完成（536 行）；要点已合并到 §3.3/§5.3/§5.7/§6.3 |
| T3 | `grepnavi`、`poly-lsp-mcp`、clangd 相关 LSP/进程/资源测试 | `research/notes/T3-lsp-runtime-tests.md` | 已完成（497 行）；要点已合并到 §3.10/§5.4/§8.2 |
| T4 | `gortex`、`cpp_ls`、Norn 的 index/workspace/eval/CI/benchmark 测试 | `research/notes/T4-index-eval-ci-tests.md` | 已完成（747 行）；要点已合并到 §3.6/§3.9/§5.5/§7.4/§8.2 |
| T5 | `cpp_ls`、Norn、Loom/techne/canopy 中可转成 lwclangd 的语义测试用例 | `research/notes/T5-semantic-test-cases.md` | 已完成（396 行）；摘要见 §5.6，static 修正已合并 |

要求：

- 每条结论给出 repo commit + 文件路径/符号名；
- 明确标注【采纳】【借鉴】【拒绝】及理由；
- 不复制上游代码；不修改本文件；不把 clangd 作为默认依赖；
- 对每个建议给出可落地到本项目的测试用例/测试类型。

### 8.2 已定决策与默认（2026-12-23）

用户已确认“全部按建议”，正式决策写入 `docs/IMPLEMENTATION_MAP.md` §2.6 的 D61–D65；测试按以下锁定：

| 决策 | 内容 | 测试落点 |
|---|---|---|
| D61 | LSP：重查询 4 槽 + 快查询 2 槽；满槽排队；15s 从收包起算；取消 `-32800`/超时 `-32802`/内部 `-32603`，取消优先；非法 JSON `-32700`、非法 URI/参数 `-32602`、未知方法 `-32601`；shutdown 停止新请求、取消排队、等待 in-flight；忽略 ctx 时 ctx.Done 回复并丢弃迟到结果；exit 无 shutdown 退出码 1；一期只支持 UTF-16；空结果单值 `null`、列表 `[]` | §3.10、§5.4 |
| D62 | 语义：`#if` 未定义默认 Unknown；`assume_undefined` 默认 false、显式开启标 assumed；`#if` 一期整数/算术位运算/比较/逻辑/`?:`/`defined`/宏递归（深度 32）；include guard 接受规范/`#if !defined`/`#pragma once`；匿名 union/struct 保留字段+类型、低成本展开否则 Unknown+phase 2；documentSymbol 保留 dead-branch written 符号；跨 include 宏时间线二期 | §3.4、§3.5、§5.1、§5.6 |
| D63 | 解析：有 partial tree 返回 `partial tree + ErrStopped`，extract 产 partial facts + caveat；Timeout 2s、MemoryBudget `max(128MiB, 64*len)`；WorkLimits 仅全量解析；ctx 取消进 Runtime；Query 截断显式 `Truncated`；digest `lwd-tree-v1`；小 fixture canonical dump、大 fixture digest；`Tree.Source()` 不可变；Node 关闭后 `Valid()==false`；同树并发只读、Query/Tags 并发安全，Close/Reparse 禁止；fuzz `ErrInternal` 失败；`ValidateQueryPatterns` 全零 issue 且 curated query 至少一个 fixture 命中；cgo 回退同契约 | §3.3、§5.3、§5.7 |
| D64 | 索引：每次成功 `ReplaceFile` generation 递增（同内容由 indexer hash 跳过）；DeleteFile 不存在不递增；删除目标后 raw include 保留、resolved 置空、resolution unresolved；版本不匹配重建派生索引（不做复杂迁移）；提供 `Status()`/readiness；SQLite per-connection pragma 逐连接断言；契约套件位置 Store `internal/testkit/storetest` 或 `internal/index/storetest`、parse `internal/parse/parsetest`；随机序列模型 3 seed/deep 12；`-race` 先全量，必要时仅对 modernc 生成包关闭插桩并记录 | §3.6、§5.2、§7.4 |
| D65 | 测试/CI/语料：Windows 原生 CI 用 GitHub Actions `windows-latest`；真实语料先用合成 fixture、后续接脱敏样本；性能目标暂定 100 万行稳态 ≤200MB、查询 50–100ms、冷索引秒到分钟级；LSP 客户端 smoke 覆盖 VSCode/Neovim Windows/Linux；gotreesitter v1.0 final 继续跟踪；golden 小 fixture canonical dump/大 fixture digest，LSP transcript 归一化语义 JSON；fake Service 放 `internal/lsp` 包外测试或 `lspfake`；archtest allowlist 每条写理由；e2e deadline 轮询；no-reload 用 fake pipeline 计数；外部依赖/语料缺失 `t.Skip` 并说明；一期测试预算 2–3k 行；`query/inspect` CLI 可选；`assume_undefined` 一期提供配置项 | §4、§5、§7 |

B 类默认（已按建议定，不逐项再问）：

- 解析：`lwd-tree-v1` 字段对齐 `gts-deep-tree-v1`，便于未来 cgo 共用 golden；`parse.Runtime` 暴露只读增量 profile/`ReuseUnsupported`；Query 截断用显式 `Truncated`；golden `-update` 显式；`Tree.Source()` 不可变；Node 关闭后 `Valid()==false`；fuzz 中 `ErrInternal` 失败；`ValidateQueryPatterns` 全零 issue 且每个 curated query 至少一个 fixture 命中。
- 索引：`ReplaceFile` 同内容也递增 generation，由 indexer hash 快路径跳过；删除目标后 raw include 行保留并回到 unresolved；schema 不匹配直接重建派生索引；`Status()` 返回 loading/symbols/generation；SQLite 每连接 pragma 逐连接断言；随机序列模型默认 3 seed、deep 12 seed。
- 测试组织：Store 契约放 `internal/testkit/storetest` 或 `internal/index/storetest`；parse 契约放 `internal/parse/parsetest`；fake `Service` 放 `internal/lsp` 包外测试或独立 `lspfake`；archtest allowlist 每条写理由；e2e 用 deadline 轮询不用 sleep；无 reload 用 fake pipeline 计数断言；外部依赖/语料缺失 `t.Skip` 并说明；一期测试预算 2–3k 行，优先 `extract`/`analysis` 表驱动和 golden；`query/inspect` CLI 为可选调试入口。
- 测试默认：`assume_undefined` 一期提供顶层配置项（默认 false）；LSP 默认常量内部固定、不做用户配置；进度事件由 workspace/indexer 产生，app/lsp 映射为 `$/progress`，token 可注入、结束/错误/取消都必须发 end；stdout 只出 JSON-RPC、日志走 stderr 的约束由 app e2e 验证。

### 8.3 仍需验证/待补充（不阻塞实现）

- 【待验证】Windows 原生 CI 实际运行：已定 GitHub Actions `windows-latest`，仍需实际跑通。
- 【待验证】gotreesitter `v1.0.0` final/API 变化与锁定版本；锁定后跑 `parse.Runtime` 契约与 golden。
- 【待验证】纯 Go 性能/RSS 实测校准（D60 已调整）：先合成语料，真实语料后续校准；**暂不做纯 Go vs cgo 性能/内存对比**，cgo 回退仅保留接口与正确性契约。
- 【待验证】真实嵌入式语料规模、解析错误率、类型命中率、查询延迟目标；脱敏样本/许可证/外部路径后续提供。
- 【待验证】性能目标实测校准：暂定 100 万行稳态 ≤200MB、查询 50–100ms、冷索引秒到分钟级。
- 【待补充】VSCode/Neovim 在 Windows/Linux 上的 LSP 客户端 smoke 实际运行（覆盖组合已定）。
- 【待补充】`compile_commands.json` 导入边界、编译器 include 路径探测、`internal/text` 编码检测/回写策略、`typeDefinition`/`documentHighlight` 一期取舍（见 `IMPLEMENTATION_MAP.md` §12）。

---

## 附录 A：参考仓库与 commit

| 项目 | 本地路径 | commit |
|---|---|---|
| Norn | `repos/reference/norn` | `d10faa920fcd` |
| cpp_ls | `repos/reference/cpp_ls` | `7b95635ae8c0` |
| gotreesitter | `repos/reference/gotreesitter` | `84b26994dfb2` |
| grepnavi | `repos/reference/grepnavi` | `dd72be6f27c9` |
| poly-lsp-mcp | `repos/reference/poly-lsp-mcp` | `ebc933fd48d6` |
| gortex | `repos/reference/gortex` | `6f772161534d` |
| clangd | `repos/reference/clangd-clangd` | `d50e969811b0` |

相关笔记：`research/notes/B1-norn.md`、`B2-cppls.md`、`C1-go-lsp.md`、`D1-index-typeinfer.md`、`D2a-loom-techne-canopy.md`、`E-gotreesitter.md`、`A-clangd-libclang.md`、`F2-clangd-arch.md`。

子代理测试调研笔记：

- 已完成：`research/notes/T1-cppls-norn-tests.md`（505 行）、`research/notes/T2-parse-runtime-tests.md`（536 行）、`research/notes/T3-lsp-runtime-tests.md`（497 行）、`research/notes/T4-index-eval-ci-tests.md`（747 行）、`research/notes/T5-semantic-test-cases.md`（396 行）。

## 附录 B：术语

- **契约测试**：同一套用例跑多个实现，保证替换实现后行为一致。
- **Golden 测试**：把期望输出存成文件，改代码后逐项对比；更新需显式开关。
- **Fuzz 测试**：用随机/变异输入寻找崩溃、越界、死循环。
- **Oracle**：测试用的标准答案来源（编译器、clangd、人工标注等）。
- **RSS**：进程常驻内存。
- **Metamorphic 测试**：检查输入变换前后的结果关系，例如增量解析结果应等于 fresh 解析结果。
- **Fixture**：测试夹具/固定输入数据。
- **Fake**：手写的轻量测试替身，行为确定，不依赖真实实现。

## 附录 C：维护检查清单

新增/修改测试时检查：

1. 测试是否放在能证明规则的最低层？有没有不必要地启动 SQLite/LSP？
2. 是否用了真实时间/随机/共享 DB？能否用 fake clock/`t.TempDir()` 替代？
3. 断言的是逻辑结果还是实现细节？路径/ID/时间戳是否 normalize？
4. 是否覆盖错误、unknown、空结果、caveat 的区别？
5. 是否覆盖证据模型/负声明限制（一期纯 Go 不能声称“不存在”）？
6. 修改 `FileFacts`/schema/LSP 能力时，是否同步更新 golden、契约测试、迁移和 `IMPLEMENTATION_MAP.md`？
7. 是否新增依赖边？`archtest` 是否通过？
8. 是否把上游代码复制进了仓库？只应复制测试思路，不复制代码。
9. 是否把真实 fsnotify/Windows/stdio 测试放进了日常单测？应独立 smoke/e2e。
10. golden 更新是否走显式 `-update`，并审查过 diff？
