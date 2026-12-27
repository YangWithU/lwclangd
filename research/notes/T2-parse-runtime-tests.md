# T2 调研：gotreesitter 测试组织与 lwclangd 解析运行时测试方案

> 基线：`repos/reference/gotreesitter` @ `84b26994dfb2`（HEAD `84b26994dfb2449403bcd30921a76285545eaa43`，Go，MIT）。
> 证据约定：下文用 `路径#符号` 指代上游文件/函数（路径相对上游仓库根），不写行号；`*_test.go` 均为只读核对结果，未运行上游测试、未修改上游仓库。
> 目标：为 lwclangd `internal/parse` + `internal/parse/gotree` 提炼可借鉴的测试方法、分层方式与具体用例矩阵；不复制上游代码或夹具。

---

## 0. 结论速览

| 主题 | 结论 |
|---|---|
| 上游测试的核心 | 不是覆盖率，而是三件事：**可复现输入**（源 SHA-256、grammar blob SHA、锁定 commit/语料 manifest）、**可比较输出**（`gts-deep-tree-v1` 深度摘要 + C oracle parity + golden）、**可收紧门禁**（ratchet / allowlist 过期即失败 / CI 固定 `--run` + `require_test_passes.py`）。 |
| 最值得直接采纳 | ① 先断言 grammar blob SHA，再断言 tree digest；② 增量 vs fresh 的“clean 树才硬相等 + 已知差异显式 allowlist/ledger”模型；③ 确定性 72 步编辑会话（LCG seed 4242）与摘要/计数器账本；④ limits / stopped / 生命周期 / 并发契约；⑤ 分层 fuzz（PR 只重放 seed，nightly 才变异）；⑥ 失败诊断优先给“第一处分歧路径 + runtime 摘要”。 |
| 需要按 lwclangd 改造 | digest 字段映射到本地值类型 `parse.Node`；`parse.Runtime` 契约套件同时服务 `gotree` 与未来 cgo 回退；golden 头与 `-update` 约定按本项目策略；fuzz 预算按 C/C++ 两种语言收窄。 |
| 明确不照搬 | 206 语言 fleet、C oracle 基础设施作为默认依赖、Docker-only 测试入口、120 分钟 exhaustive parity、119 个 scanner fuzz wrapper、GLR cap pressure/forest 审计、206+Lean grammar receipt、180 分钟编辑器延迟矩阵、`SetParseWorkLimits` 配增量路径。 |
| 最大坑（上游测试已固化） | 非 strict `Parse` 在 timeout/budget/work-limit 时返回 `err == nil` + 空 ERROR 根，只能靠 `ParseStoppedEarly()` / `ParseStopReason()` 发现；显式 `SetParseWorkLimits` 会让增量解析 fail-closed 成 fresh；`HasError()` 不能作为“树干净”的可靠信号；未在 CI 步骤里点名的测试等于不存在（上游曾积压 122 个从不运行的测试文件）。 |

---

## 1. 证据：仓库基线、测试分布与规模

### 1.1 测试驻留位置

| 位置 | 模块/构建约束 | 角色 | 代表证据 |
|---|---|---|---|
| 根目录 `*_test.go` | 根模块，纯 Go | facade/API 契约、外部 scanner 桥接、语言表 | `parser_test.go#TestExternalLexerMethodSetAndScannerBridge`、`parser_test.go#TestFacadeNodeIdentityNoEditZeroAllocAndErrors`、`parser_test.go#TestLanguageReflectDeepEqualAcrossHostBind` |
| `roottest/parse` | 根模块，`package parse_test` | 公开 API 的解析/增量/错误恢复/limits/生命周期/race/fuzz | `roottest/parse/parser_work_limits_test.go`、`roottest/parse/tree_handle_lifetime_test.go`、`roottest/parse/incremental_invariant_ledger_test.go`、`roottest/parse/fuzz_parser_test.go` |
| `roottest/query` | 根模块，`package query_test` | query 引擎/校验/outline golden/分配/终止/fuzz | `roottest/query/query_impossible_pattern_test.go`、`roottest/query/outline_golden_test.go`、`roottest/query/query_termination_test.go`、`roottest/query/query_capture_allocs_test.go` |
| `roottest/bench` | 根模块，`package bench_test` | 纯 Go benchmark（full/增量/no-edit/query） | `roottest/bench/benchmark_test.go#BenchmarkGoParseFull`、`#BenchmarkGoParseIncrementalSingleByteEdit`、`#BenchmarkGoParseIncrementalNoEdit` |
| `roottest/admission` | 根模块，`package admission_test` | 核心路由一致性 fuzz 与 witness | `roottest/admission/fuzz_admission_route_equality_test.go#FuzzAdmissionRouteEquality` |
| `internal/engine` | 根模块，内部测试 | 引擎不变量、stop reason、内存预算、句柄/树/游标、query 预算、内部增量门 | `internal/engine/parser_runtime_test.go`、`internal/engine/parser_stop_test.go`、`internal/engine/memory_budget_api_test.go`、`internal/engine/tree_test.go`、`internal/engine/query_matcher_budget_test.go`、`internal/engine/tree_handle_utf16_race_test.go` |
| `grammars` / `grammars/runtime` | 根模块 | 每 grammar 回归、blob SHA 锁、scanner | `grammars/javascript_dynamic_import_retirement_test.go`、`grammars/kotlin_interpolated_call_retirement_test.go`、`grammars/c_issue454_regression_test.go` |
| `cgo_harness` | **独立 Go module**，`//go:build cgo && treesitter_c_parity`（或 `treesitter_c_bench`） | C oracle 差分：fresh/incremental/edit session/错误恢复/高亮/query/真实语料/benchmark | `cgo_harness/parity_cgo_test.go`、`cgo_harness/parity_edit_session_test.go`、`cgo_harness/parity_recovery_board_test.go`、`cgo_harness/benchmark_go_canonical_incremental_test.go` |
| `internal/benchfixtures` | 根模块，生产可见的测试夹具库（不被运行时路径使用） | 不可变 fixture、深度摘要、编辑会话、counter ledger | `internal/benchfixtures/deep_digest.go`、`go_tree_digest.go`、`go_fixtures.go`、`edit_session.go`、`clean_edits.go`、`counter_ledger.json` |
| `testdata/`（根） | 数据文件 | 账本、allowlist、证书、outline golden、parser_result fixture、恢复内存 witness | `testdata/incremental_invariant_ledger.json`、`testdata/incremental_allowlist.json`、`testdata/ccore_certificates.json`、`testdata/outline/` |
| `cgo_harness/testdata/`、`cgo_harness/*.json` | 数据文件 | 规范增量 manifest、语料/查询/编辑 fixture 清单、oracle witness | `cgo_harness/testdata/canonical_go_incremental_edits.json`、`cgo_harness/corpus_manifest.json`、`cgo_harness/query_manifest.json`、`cgo_harness/edit_fixtures.json` |
| `.github/workflows/` + 脚本 + `cmd/` | CI/元测试 | 分层、测试接线校验、票据与预算门 | `.github/workflows/ci.yml`、`.github/workflows/fuzz-nightly.yml`、`cmd/citestplan/main.go`、`.github/scripts/require_test_passes.py`、`cmd/perfcounterledger/main.go` |

### 1.2 规模与边界事实（核对自文件系统/清单）

- `cgo_harness` 有约 220 个 `*_test.go`；`roottest/parse` 约 91 个、`internal/engine` 约 93 个。
- `roottest` 下共 128 个 `Fuzz` 目标；其中 `roottest/parse/fuzz_scanner_grammars_wrappers_test.go` 为 119 个 scanner-backed grammar 生成一行式 wrapper，共用 `fuzzScannerGrammar`。
- `cgo_harness/testmain_cgo_test.go#TestMain` 在非容器环境直接 `os.Exit(2)`，除非设置 `GTS_PARITY_ALLOW_HOST=1`；并设置 `GTS_ADMISSION_CENSUS=1`。这说明上游把“重/危险的差分测试”从默认入口物理隔离。
- `cgo_harness/README.md` 明确指出：每个 cgo parity CI 步骤用固定 `--run` 正则；**没被任何步骤点名的测试永远不会运行**，2026 年 12 月已积压 122 个从不运行的测试文件。
- `internal/benchfixtures/README.md`：生成 manifest 固定 59 个形状（32 KiB / 137 KiB / 1 MiB），仓库含 204 个小样本共 438,986 字节；真实语料 manifest 覆盖 206 grammar、982 条源文件记录。
- `docs/ci-gate-coverage.md` 是 CI 分层与 job 归属的权威地图；`cmd/citestplan` 用测试检查该地图与工作流一致。

---

## 2. 测试架构总结

### 2.1 模块与构建标签分层

1. **默认根模块纯 Go**：`go test ./...` 不碰 cgo/Docker；解析器、query、增量、limits、生命周期都在此覆盖。
2. **cgo 差分是独立 module**：`cgo_harness/go.mod` 单独管理 `github.com/tree-sitter/go-tree-sitter` 与 C oracle 锁定；根模块依赖元数据保持纯 Go。需要 C 工具链的测试用 `treesitter_c_parity` / `treesitter_c_bench` tag 隔离，普通 `go test .` 不编译。
3. **公开 API 测试放 `roottest`**：以 `*_test` 包名从外部调用，验证 facade 行为；内部引擎白盒测试放 `internal/engine`，便于构造小型语法表、注入慢 token source、检查句柄计数等。
4. **夹具库独立于测试文件**：`internal/benchfixtures` 提供跨包复用的不可变 fixture、摘要、编辑会话与账本，避免测试之间各自复制生成逻辑；生产路径不依赖它。

### 2.2 CI 分层：哪些在 PR，哪些在 nightly / benchmark

| 层/触发 | 内容 | 证据 |
|---|---|---|
| Light（每次 PR、push） | 无 race 的根/引擎/grammars/roottest（`draft-correctness`，无 `-run` 过滤，因此 fuzz seed 也会重放）；其余包按 shard 跑无 race（`packages_no_race`）；`compile`（build/guards/vet）；`parity-cgo` 四 shard 中的 smoke（Docker 内固定 `--run` 列表，含 fresh/incremental/edit session/no-errors/GLR canary/query corpus/recovery board 等）；`counter_ledger` 单边 2% ratchet（light 仅 notice）；`admission_route_equality_fuzz` 重放 seed + 45 秒 advisory live fuzz；`ccore-equality-cgo` 在 heavy 常跑、light 按路径触发 | `.github/workflows/ci.yml` 的 `exhaustive_parity_scope`、`draft-correctness`、`packages_no_race`、`parity-cgo`、`counter_ledger`、`admission_route_equality_fuzz`、`docs/ci-gate-coverage.md` |
| Heavy（nightly 03:17 UTC、`workflow_dispatch`、PR 标签 `ci:full`） | `race_root_shards`/`race_packages`（由 `cmd/citestplan -lane` 规划）；`parity-cgo-exhaustive`（120 分钟，fresh + no-errors + issue3 + incremental + GLR + corpus + highlight/YAML）；`perf-regression`（仅 PR `ci:full`，base vs head）；`editor_latency`（heavy manual / `ci:full` PR 且 scope 允许）；`v1_edit_sessions`（仅 heavy manual）；`grammargen_stable`、wasm、apidiff、grammar-lock receipts 等 | 同上；`.github/workflows/ci.yml` 各 job 的 `if` 条件 |
| Nightly 独立工作流 | `fuzz-nightly.yml`（04:41 UTC）自动发现所有 `Fuzz` 目标并逐目标 `-fuzz`；`grammar-receipts.yml`（09:41 UTC）全量 206 grammar + Lean 4 收据；`cross-platform-smoke.yml` 原生平台 `go test -short`；`cliff-report.yml`、`harness-image.yml`、`tablebuild-census.yml`（周） | 各 workflow 文件 |
| 手动性能门 | `perf-scan-gate.yml`（self-hosted perf 机、360 分钟、锁定语料校验、fleet gate） | `.github/workflows/perf-scan-gate.yml` |
| 元测试/接线门 | `cmd/citestplan` 检查：每个 host race 包有 lane、每个 lane 在 heavy 运行、`-run`/`--run` 引用的 Test/Benchmark/Fuzz/Example 存在；`require_test_passes.py` 检查被点名测试确实出现 pass 事件；`cmd/perfcounterledger` 校验账本；`TestParityGateCoverageRatchet` / `TestParityGateRequiredModeRatchet` 读取 `ci.yml` 检查门禁未被悄悄收窄；`repository_hygiene_test.sh` 检查每个 shell 测试都接入 `ci.yml` | `cmd/citestplan/main.go`、`.github/scripts/require_test_passes.py`、`cgo_harness/parity_gate_ratchet_test.go`、`cgo_harness/parity_required_mode_ratchet_test.go` |

要点：**正确性与性能是分开的门**（`cgo_harness/README.md` 明确“Do not infer correctness from perf numbers”）；**轻量层也跑 cgo smoke**，但重差分/重语料/重 fuzz 在 heavy/nightly；**PR 上的 fuzz 只重放 seed corpus**，真正变异只在 nightly（`fuzz-nightly.yml` 注释明确说 fuzz 发现的问题应该开跟踪 issue，而不是阻塞无关 PR）。

### 2.3 测试类型与代表实现

| 类型 | 上游做法 | 代表证据 |
|---|---|---|
| 纯单元/内部实现 | 小型手写语法表、逐方法 nil/边界、分配计数、布局预算 | `internal/engine/tree_test.go#TestNilNodeTreeAndCursorAccessorsDoNotPanic`、`#TestNodeLayoutSizeBudget`、`internal/engine/parser_timeout_cache_test.go#TestActiveParseStopCheckReusesBoundMethod` |
| 公开 API 契约 | 用真实语言测 facade 方法集、scanner 回调、语言表往返 | `parser_test.go#TestExternalLexerMethodSetAndScannerBridge`、`#TestLanguageExportedMapFieldAndBlobRoundTrip` |
| Golden 摘要 | 源/grammar 身份先校验，再比树摘要；query/outline 存规范化 JSON | `internal/benchfixtures/go_fixtures_test.go#TestFixtureAdmissionFailsClosed`、`roottest/query/outline_golden_test.go`、`cgo_harness/ccore_golden_test.go#TestCcoreGolden` |
| 增量不变量 | 自比较（incremental == fresh），clean 范围严格、错误范围单列；allowlist + 账本 + 失效即失败 | `internal/engine/incremental_invariant_gate_test.go`、`roottest/parse/incremental_invariant_ledger_test.go`、`roottest/parse/issue454_session_matrix_test.go` |
| C oracle 差分 | 同输入双解析，节点级 `type/span/point/named/missing/error/field/childCount` 对比 + 深度摘要 | `cgo_harness/parity_cgo_test.go#TestParityFreshParse`、`#TestParityIncrementalParse`、`cgo_harness/parity_edit_session_test.go#TestParityEditSession` |
| 错误恢复 board | 79 个畸形输入，要求 100% `HasError` 一致 + 一致率 ratchet | `cgo_harness/parity_recovery_board_test.go#TestParityRecoveryBoard`、`#checkParityRecoveryBoardRatchet` |
| limits/stopped | 逐 stop reason 断言、确定性迭代数、预算归因、恢复内存上界 | `internal/engine/parser_runtime_test.go`、`roottest/parse/parser_work_limits_test.go`、`roottest/parse/parser_memory_budget_test.go`、`roottest/parse/parser_recovery_memory_bound_test.go` |
| 生命周期/所有权 | 双释放不伤后续树、无 edit 结果持独立句柄、关闭后安全访问、并发不变结果句柄计数 | `roottest/parse/tree_handle_lifetime_test.go`、`internal/engine/tree_handle_utf16_race_test.go`、`internal/engine/tree_handle_lifetime_internal_test.go` |
| 并发/race | `-race` 门、race build tag 常量、延迟 parent link 的并发首访 | `internal/engine/race_enabled_test.go`/`race_disabled_test.go`、`roottest/parse/parent_link_race_test.go`、`roottest/parse/fuzz_scanner_grammars_test.go`（`raceEnabled` 分支） |
| fuzz | PR seed 重放 + nightly 变异；有界输入/时间/内存；分配预算与例外表 | `roottest/parse/fuzz_parser_test.go`、`roottest/parse/fuzz_blob_loader_test.go`、`roottest/query/fuzz_query_test.go`、`.github/workflows/fuzz-nightly.yml` |
| benchmark | 计时前先做完整性与结构 parity 预检；`ReportAllocs`/`SetBytes`；真实语料 manifest；规范增量四向 parity + 机制分类 | `roottest/bench/benchmark_test.go#requireCompleteParse`、`cgo_harness/benchmark_real_corpus_parity_test.go`、`cgo_harness/benchmark_go_canonical_incremental_test.go#BenchmarkParityGoCanonicalIncremental` |
| 测试基础设施自测 | 对比较器、ratchet 函数、故障注入、gate 选择器做单测 | `cgo_harness/c_oracle_contract_test.go`、`cgo_harness/parity_recovery_board_test.go#TestParityRecoveryBoardRatchetContract`、`cgo_harness/parity_csetup_fault_probe_test.go`、`cgo_harness/parity_incremental_d8_probe_test.go` |

### 2.4 摘要、golden 与账本格式

#### （1）深度树摘要 `gts-deep-tree-v1`

证据：`internal/benchfixtures/deep_digest.go#DeepTreeDigest`、`#DeepNode`、`internal/benchfixtures/go_tree_digest.go#InspectGoTree`、`cgo_harness/parity_c_loader_cgo.go#COracleDeepDigest`、`#writeCOracleDeepNodeHeader`。

编码（Go/C 两侧一致）：

- 先写 ASCII `gts-deep-tree-v1` + NUL；随后按**前序遍历**逐节点写：
  - `uint32` 小端 type 字节长度 + UTF-8 type 字节；
  - `uint32` 小端 field 名长度 + field 名；
  - 6 个 `uint32` 小端：start byte、end byte、start row、start column、end row、end column；
  - 1 个 flag 字节：`named=bit0`、`extra=bit1`、`missing=bit2`、`is-error=bit3`、`has-error=bit4`；
  - `uint32` 小端 childCount。
- 流自定界：`open` 初值 1，每节点减 1 再加 childCount；结束时必须 `open==0`；未闭合/多余节点/非法 UTF-8/反向 span 都返回错误（fail-closed）。`Inspection()` 同时返回按 kind 计数的 `NodeKindCoverage`。
- 设计取舍写进了注释：**只把 type + named 作为跨运行时可见符号身份，不写数字 symbol ID**（Go blob 与 C grammar 对相同符号可能分配不同 ID）。
- 特殊规则：`deepDigestTypeName` 把 NUL token 的两种拼法（`"\\0"`、`"\x00"`）都归一为 `""`，与 C 侧一致。
- 契约测试：`internal/benchfixtures/deep_digest_test.go#TestDeepTreeDigestContract` 固定一段两节点输入的期望 SHA-256；`#TestDeepTreeDigestFailsClosed` 验证不完整/多余节点失败；`#TestDeepInspectionRecordsNodeKindsDefensively` 验证 coverage 不泄漏可变 map。
- C 侧摘要额外有 wall timeout：`cOracleDeepDigestWithin` / `errCOracleDeepDigestTimeout`；`cgo_harness/c_oracle_contract_test.go#TestCOracleDeepDigestIterativeDeepAndWide` 用 4096 层深与 20000 宽输入验证迭代遍历不爆栈，`#TestCOracleDeepDigestWallTimeout` 验证超时错误。

#### （2）分歧描述 `dump.v1`

证据：`cgo_harness/parity_dump_v1.go#DumpV1Tree`、`#DumpV1Node`、`#DumpV1Divergence`、`#FirstDivergenceDumpV1`；`cgo_harness/cmd/corpus_parity/main.go`。

- 每节点：`path`（形如 `/source_file/function_definition[0]`）、`type`、`field`、`isNamed`、`isExtra`、`hasError`、`startByte/endByte`、`startPoint/endPoint`、`childCount`。
- 首个分歧带 `Path`、`Category`（`shape`/`type`/`named`/`extra`/`missing`/`error`/`span`/`field`/`child_count` 等）、`GoValue`、`CValue`。
- 大语料工具默认只在失败时落盘 artifact（`--artifact-mode failures`），JSONL 每行有 `pass`、`category`、`first_divergence`、`go_dump_path`/`c_dump_path`、`source_sha256`，并生成 `PARITY.md` 记分板；`--fail-on-mismatch` 用于门禁。
- 对比器 `compareGoNodes` 收集最多 20 条差异后截断（`... and N more`），并打印 `go_root type/end/hasError` + `ParseRuntime().Summary()` 与 `c_root type/end/hasError`。

#### （3）fixture 身份与 grammar blob SHA

证据：`internal/benchfixtures/go_fixtures.go`、`internal/benchfixtures/go_fixtures_test.go`、`cgo_harness/c_oracle_contract_test.go`、`grammars/languages.lock`、`testdata/ccore_certificates.json`。

- `Fixture` 同时固定：`ID`、`Origin`、`OriginRevision`、`UncompressedBytes`、`SHA256`、`CompressedSHA256`、`DeepTreeSHA256`、`WorkloadIdentity{MinMaxStacksSeen, MinMultiStackTokens}`、`requiredNodeKinds`。加载时逐个核对；`VerifyGoGrammarIdentity(GoGrammarCommit, GoGrammarBlobSHA256)` 核对 commit + blob SHA。
- 负向测试固定存在：`TestFixtureAdmissionFailsClosed`（改一字节源/压缩 SHA/深度摘要/清空 workload identity 都必须失败）、`TestFixtureWorkloadIdentityFailsClosed`（单栈或不足 multi-stack token 都失败；缺 required kind 失败）、`TestGoFullParseSuiteNodeKindCoverageFailsClosed`、`TestVerifyGoGrammarIdentityFailsClosed`。
- 语言对象暴露 `Language.GrammarBlobSHA256()`；C/C++ 锁定值在 `E-gotreesitter.md` 记录为 C=`c331c6dd…`、C++=`4144887f…`。`grammars/*_retirement_test.go` 对单个 grammar 也直接 pin blob SHA；`testdata/ccore_certificates.json` 记录 BlobSHA256/Modes/Scanner/Shortcut/Providers，由 `internal/ccore/certgen` 校验，决定哪些 blob 可被认证核心服务。
- `TestCOracleContractPreflight` 固定 binding 模块/版本、runtime commit、grammar commit、编译 flags（含 `-O2`）、linkage、artifact SHA，并打印 `c_oracle_deep_digest_format=gts-deep-tree-v1`。
- 仓库自身还区分 Python 工作区 `GOT_CORPUS_SOURCES_ROOT` 等外部语料路径；缺语料时测试带原因 `t.Skipf`，不静默通过。

#### （4）其他 golden/账本格式

| 文件/生成器 | 格式与更新方式 | 证据 |
|---|---|---|
| outline golden | `testdata/outline/<lang>/*.golden.json`：语言、fixture、purpose、`query_definition_kinds`、`report` 计数（省略原因/owner miss/decline/truncated/treeHasError）、`symbols` 树（kind/name/node_type/range/name_range/owner/children）。更新用 `GTS_UPDATE_OUTLINE_GOLDENS=1`；元测试要求 golden 集包含 error-bearing 源、每个省略计数器都被某份 golden 触发、`TreeHasError` 不恒真/恒假 | `roottest/query/outline_golden_test.go` |
| ccore golden | 每个输入记录 C trace、C 深度摘要、C subtree records hash/count、Go replay 结果；**先在内存 stage 全部结果，全部输入逐项比较通过后**才统一写盘；`CCORE_UPDATE_GOLDEN=1`；自带比较器单测（shared wrong digest 必须被拒） | `cgo_harness/ccore_golden_test.go#TestCcoreGolden` |
| query 语料 | `internal/query/testdata/cases.jsonl`：每行 `ids`/`language`/`class`/`query`/`input`/`usable`/`tree`（`sha256:…`）/`l1..l4` 记录；`GTS_QUERY_CORPUS_UPDATE=1` 重写；`GTS_QUERY_CORPUS_PRINT` 打印 | `cgo_harness/query_corpus_test.go#TestQueryCorpus` |
| 增量不变量账本 | `testdata/incremental_invariant_ledger.json`：`version`、`sessions`（13 grammar × 72 步）、`probes`（5 语言 × 96/73/108/136/96 步），每项记录 `steps` 与允许的 mismatch 上限；mismatch 少于账本只 log 提示收紧 | `roottest/parse/incremental_invariant_ledger_test.go` |
| 增量 allowlist | `testdata/incremental_allowlist.json`：`version`、说明、按 `(language, editClass, signature)` 记录；signature = `<divergingNodeType>:<kind>[detail]`，`childCount` 差值保持精确有符号；**未列出的分歧失败，已修复不再复现的条目也失败** | `internal/engine/incremental_invariant_gate_test.go`、`testdata/incremental_allowlist.json` |
| 确定性计数器账本 | `internal/benchfixtures/counter_ledger.json`：206 grammar × 默认路由一次 full + 一次 edit，记录 tokens/new_nodes/max_live_versions/multi_version_token_share_ppm/reused_bytes/block_splices/stop_reason/root_end/input_bytes/has_error；PR 单边 2% ratchet，heavy 对任何差异失败 | `internal/benchfixtures/README.md`、`cmd/perfcounterledger/main.go` |
| 规范增量 manifest | `cgo_harness/testdata/canonical_go_incremental_edits.json`（schema `canonical-incremental-before-state-v2`）：7 条，含 edit 坐标、old/new 文本、源/编辑后 SHA、正反分类、期望结果、是否可计时；receipt schema `canonical-incremental-before-state-receipt-v1` | `cgo_harness/benchmark_go_canonical_incremental_test.go` |
| parser_result 哈希 | 大文件 SExpr SHA-256 + 折叠 field 的 span 哈希；外部语料缺失时带原因 skip | `roottest/parse/parser_result_go_compat_byte_identity_test.go#TestGoZerrorsNormalizerByteIdentity` |

### 2.5 增量 vs fresh 的测试模型

1. **自比较不变量门（默认开启、纯 Go）**：`internal/engine/incremental_invariant_gate_test.go#TestIncrementalInvariantGate`。对 curated 语料按**固定 stride**（不按机器速度校准，保证 allowlist 跨环境确定）扫单字节删/插/同长替换；只对 **fresh parse 真正干净**的站点硬断言：`full-span`（root 覆盖整个编辑后缓冲）且树中**任何节点都没有 `IsError()`/`IsMissing()`**（递归检查，不用 `HasError()` 当清洁信号）。所有分歧要么命中 allowlist（精确签名），要么失败；allowlist 过期也失败。
2. **长会话/探针账本**：`roottest/parse/incremental_invariant_ledger_test.go` 与 `issue454_session_matrix_test.go` 使用 `benchfixtures.EditingSession`（LCG seed 4242、72 步 insert/delete/replace）和更长随机探针；每步同时做增量与 fresh，并按 D8 规则允许“旧树本来有错/结果有错”的 C 式分裂，记录到 `d8replay.Request`；最后对照 JSON 账本上限。
3. **随机序列**：`roottest/parse/incremental_edit_sequence_test.go#TestParseIncrementalRandomEditSequencesMatchFresh` 固定随机种子（`rand.NewSource(20260919)`）跑 300 轮，只在 fresh clean 时要求增量 == fresh；另测 delete→reinsert 净空、type→delete 撤销、批量/顺序 edit。
4. **定向回归形态**：clamp-start 长度变化替换（`incremental_clamp_replace_test.go`，要求完整结构序列化相等，防“节点数相同但类型错了”）、长度变化后缀复用（`incremental_suffix_reuse_test.go`，同时断言正确性与真实复用，不能被 ancestor-dirty 全拒）、`cmake_large_incremental_reuse_test.go` 等。
5. **错误恢复编辑**：`parser_compact_error_edit_parity_test.go` 显式列出已知分歧（按 `lang/class` map 记录原因），其余要求增量 == fresh；`parser_recover_eof_incremental_reparse_test.go` 固定“发布 recover_eof 根不得污染下一次增量根”的回归；`parser_result_yaml_flow_error_test.go` 要求错误根保留。
6. **四向 parity（带 C oracle）**：`cgo_harness/parity_cgo_test.go#TestParityIncrementalParse` 对每个 grammar 的候选编辑站点构造 Go 旧树/增量/新鲜 与 C 旧树/增量/新鲜；`parityD8Differences` 实现：
   - `HasError` 永远一致；
   - clean 分支：Go 增量 == Go fresh，且 Go fresh == C fresh；
   - error 分支（旧树有错或结果有错）：Go 增量与 C 增量比、Go fresh 与 C fresh 比，允许 C 的增量与 fresh 不同；
   - 差异打印四棵树的摘要/错误标志与第一处分歧，最多 20 条。
   `TestParityD8ErrorHistory` 用表驱动单测 D8 判定本身（包括“Go 用 fresh 冒充增量”必须失败）。
7. **规范增量 admission**：`benchmark_go_canonical_incremental_test.go` 在计时前先验证 Go fresh == C fresh、C 增量 == C fresh、Go 增量 == fresh；用 profile/runtime 证明机制真的发生（`unchanged_snapshot_identity`、`genuine_incremental_glr`、`single_stack_incremental_reparse`、`recovery_incremental`），任何 `ReuseUnsupported`/`full_parse_fallback` 直接失败；receipt 记录四向摘要、root、profile、runtime、`first_difference`，原子落盘。
8. **本地上限/回退行为单列**：`SetParseWorkLimits` 让增量 fail-closed 的行为不在普通 fixture 里断言，而在 limits 测试单独记录（`configured_work_limits`），见 `E-gotreesitter.md`。

### 2.6 limits / stopped / 生命周期 / 并发

#### limits 与 stopped

- `ParseWorkLimits{IterationLimit, NodeLimit}`：`internal/engine/parser_runtime_test.go#TestParseWorkLimitsStopDeterministically` 连跑两次断言 `Iterations` 稳定、负值归一为零；`#TestParseWorkLimitsReportEachConfiguredStop` 分别触发 `ParseStopIterationLimit`/`ParseStopNodeLimit`；`#TestParseWorkLimitsIncludeAcceptRoot` 要求 accept root 也计入上限。
- 公开 API：`roottest/parse/parser_work_limits_test.go#TestPublicParseWorkLimits`、`#TestPublicParseWorkLimitsIncrementalStrict`、`#TestPublicParserPoolParseWorkLimits` 断言 strict 返回 `*ParseStoppedEarlyError`（含 `Reason` 与解析后的 `Runtime` 限制值）且仍带 partial tree；pool 每次 checkout 重置限制（即使调用方改过 parser）。
- timeout/cancel/EOF：`internal/engine/parser_runtime_test.go#TestParserCancellationFlagStopsParse`、`#TestParseStrictReturnsStoppedEarlyError`、`#TestParserTimeoutMicrosStopsParse`、`#TestParseRuntimeReportsTokenSourceEOFEarly`、`#TestAcceptedPrefixOnlyBeforeRealTailDemotesToError`（accepted prefix 不能伪装干净全量）；`internal/engine/parser_stop_test.go` 还验证“最终化阶段超时/取消后不再跑 Go 兼容归一化”、token source factory 的工作也计入 timeout。
- 内存预算：`internal/engine/memory_budget_api_test.go` 覆盖 setter 语义（0 恢复默认、负数关闭、pool 选项、默认预算随输入缩放）、`GOT_PARSE_MEMORY_BUDGET_MB` 每次 parse 只读一次、`ParseRuntime.MemoryBudgetStopSource` 归因（`arena`/`runtime_heap`/`runtime_sys`）；每个断言都带 `rt.Summary()`。
- 恢复搜索有界：`roottest/parse/parser_recovery_memory_bound_test.go` 用 4 个合成/截断 witness（含 4 字节 erlang、56 字节 jsdoc、两个 71/73 字节截断注释），关 GC 测 heap growth ≤ 200 MiB（修复后 12–40 MB，修复前 2.4–2.6 GB），timeout 5 秒作为协作式后墙；`-race` 下整测 skip（说明原因）。`TestGoParseGiantTableLiteralStopsWithinMemoryBudget` 用测试内生成的 30 万条结构体字面量、96 MiB 预算，要求 heap growth < 6× budget，并注释说明为何不用会触发另一路径的截断输入。
- cgo_harness 侧预算/停止分类：`cgo_harness/fresh_memory_oracle_test.go#TestFreshMemoryLockedC`（build tags 含 `treesitter_c_perfscan`）计时前先认证 workload，并用 C allocator instrumentation 记录 `peak_live_bytes`/`baseline_live_bytes`/`requested_bytes`（原生协议逐字段校验）；`cgo_harness/zz_perf_scan_test.go` 用 `GTS_PERF_SCAN=1` 开启，按 file budget/lang timeout/RSS limit 在子进程运行，结果分类要求 `status=ok` 必须 root 覆盖输入且错误信号自洽（`FullSpan` + `RootHasError` + `ParseStoppedEarly`/`ParseStopReason`），失败/停止路径显式 `releaseGoTree`。
- 注意：上游对非 strict `Parse` 的停止返回 `err==nil` + 空 ERROR 根，测试以 `ParseStopReason()` 为准；strict 才返回 `ErrParseStoppedEarly`（`parser_api.go` 语义）。

#### 生命周期/所有权

- 双释放幂等且不伤后续树：`roottest/parse/tree_handle_lifetime_test.go#TestTreeReleaseTwiceKeepsLaterParseValid`。
- 无 edit 增量返回旧树但必须持独立句柄：`#TestParseIncrementalUnchangedResultSurvivesOldTreeRelease`（调用方立刻释放旧树后结果仍可用）、`#TestParseIncrementalUnchangedResultSupportsIdentityCheck`（三次无 edit 增量，`old != tree` 才释放旧树）。
- 句柄计数/并发：`internal/engine/tree_handle_lifetime_internal_test.go#TestTreeExtraHandlesSaturate`、`#TestTreeRetainAfterReleaseDoesNothing`、`#TestConcurrentUnchangedTreeHandles`；`internal/engine/tree_handle_utf16_race_test.go#TestPoolParseIncrementalUTF16UnchangedConcurrent` 32 goroutine 共享无 edit 结果，断言 `TreeExtraHandles == goroutines`，逐个释放后最后一个仍有效。
- 关闭后安全：`internal/engine/tree_test.go#TestTreeReleaseClearsRoot`（root 置 nil，再 Release 幂等）、`#TestSupertypeMaskAfterRelease`；`#TestNilNodeTreeAndCursorAccessorsDoNotPanic` 用反射遍历 `Node`/`Tree`/`TreeCursor` 的**全部导出方法**，nil receiver 调用不得 panic；新增方法若没加入参数表会直接失败。
- 并发只读：`internal/engine/tree_test.go#TestTreeParseRuntimeConcurrentReads` 8 goroutine × 1000 次读 runtime/stop 标志。
- 共享树延迟建 parent link 的 race：`roottest/parse/parent_link_race_test.go#TestParentLinkConcurrentAccessNoRace` 8 goroutine 同时首次遍历同一棵刚解析的树调用 `Parent()`；这是修复过的真实竞态，必须 `-race` 通过。
- 全局缓存不得留住语言：`internal/engine/query_analysis_lifetime_test.go#TestQueryChildAnalysisLanguageLifetime` 用 finalizer sentinel + 5 秒轮询 GC 断言临时语言可回收。
- cgo_harness 的生命周期覆盖主要是“所有路径都释放树”：`cgo_harness/parity_cgo_test.go#releaseGoTree`、`cgo_harness/parity_edit_session_test.go` 的 `t.Cleanup`、`cgo_harness/benchmark_go_canonical_incremental_test.go#requireCanonicalGoIncrementalTree` 在错误路径释放；句柄/并发生命周期仍由根模块 `roottest/parse` 与 `internal/engine` 覆盖。

#### 并发与 race 组织

- race 构建用 `race_enabled_test.go` / `race_disabled_test.go` 导出常量 `raceEnabled`；测试据此在 race 下跳过或抽稀**时间/分配敏感**断言（如 scanner fuzz 的分配预算、恢复内存上界、部分 allocation=0 断言、大 sweep 每 8 步抽 1 步），而不是让 race 抖动误报。
- 解析器本身非并发安全；并发用的是每 goroutine 独立 parser 或 pool（`internal/engine/parser_pool_test.go#TestParserPoolParseConcurrent` 16×64）；共享的是只读 Language 与 Query（每 goroutine 自己的 cursor）。
- 可能挂死的查询/解析用**子进程 + 硬超时**隔离：`roottest/query/query_termination_test.go#TestPublicNullableSiblingRepeatTerminates`（15 秒 parent 超时、子进程 20 秒 timeout；验证 nullable sibling repeat 被编译期拒绝并带源位置，控制组正常）；`internal/engine/query_matcher_budget_test.go#TestQueryMatchWorkBudgetTerminatesPathologicalQuantifier` 用 5 秒 deadline goroutine 排空 cursor，并验证显式 `SetMatchWorkBudget` 触发 `DidExceedMatchLimit()`。

### 2.7 Query / ValidateQueryPatterns 测试

- `ValidateQueryPatterns` 是**默认关闭**的结构性校验（`NewQuery` 不拒绝所有不可能 pattern）；测试分三层：
  1. `roottest/query/query_impossible_pattern_test.go#TestValidateQueryPatternsFlagsHistoricalDeadPatterns`：15 个“C 编译器拒绝但 Go 曾静默接受”的历史死 pattern（javascript/typescript/tsx/rust/java/c/cpp），逐个断言返回 `PatternIssueImpossibleChild` 且 `ParentType`/`ChildType`/`PatternIndex` 正确；
  2. `#TestValidateQueryPatternsPassesCurrentCleanPatterns`、`#TestValidateQueryPatternsAuditedLanguagesPassClean`：合法 pattern 与已审计语言的 shipping tags query 必须零 issue；
  3. `#TestValidateQueryPatternsFleetSweepSmoke`：全 fleet 扫描仅信息性日志；`WithStrictPatternValidation` 可通过 `NewQuery` 选项在编译期失败；nil 安全也有单测。
- 查询语义/行为用 witness 固定：`roottest/query/query_silent_wrong_witness_test.go` 按 D1/D3/D4/D5/D8 分节，每节都有“C oracle 结果”说明与通过/失败断言；`query_capture_order_test.go`、`query_c_parity_fixes_test.go`、`query_predicate_semantics_test.go` 等。
- 查询资源：
  - 分配：`query_capture_allocs_test.go` 对比“1 个 capture vs 4000 个 capture”的 malloc 次数，要求 `NextCapture` 不随 capture 数增长；directive 成本随注释数线性而非二次；都在关闭 GC、取 3 次最小值下测。
  - 上限：`cgo_harness/query_step_limit_c_test.go#TestQueryStepLimitLockedC`（33000 pattern / 66000 step 的 uint16 wrap 与 C 一致）、`query_step_capture_limit_c_test.go`；`query_matcher_budget_test.go`。
- 真实查询语料：`cgo_harness/query_corpus_test.go#TestQueryCorpus` 用固定 JSONL 记录每 case 的 C 结果（L1–L4）；`query_manifest.json` 给解析 gap 报告使用。
- outline golden 额外做“golden 集自身健康度”检查，避免所有 golden 都悄悄空/全错而无人发现。

### 2.8 fuzz 组织

| 目标 | 输入与预算 | 断言 | 文件 |
|---|---|---|---|
| `FuzzGoParseDoesNotPanic` | 任意 bytes，>64 KiB skip；7 个 malformed seed | panic → 失败（带输入长度）；`ParseWithTokenSource` 错误失败 | `roottest/parse/fuzz_parser_test.go` |
| `FuzzGoParseIncrementalDoesNotPanic` | old/new 两段 ≤32 KiB；full-replace `InputEdit` | panic → 失败；增量 parse 错误失败；读取 root child count | 同上 |
| `FuzzLoadLanguage` | 任意 bytes ≤4 MiB；合成 magic + 5 个最小真实 blob | 不 panic；有错不得同时返回非 nil Language；成功不得返回 nil | `roottest/parse/fuzz_blob_loader_test.go` |
| `FuzzQueryCompile` | 任意 pattern ≤64 KiB；含空串/不完整/通配组合 | 不 panic；编译错误允许；成功则读 PatternCount/CaptureNames | `roottest/query/fuzz_query_test.go` |
| `FuzzTaggerTag` | 任意 Go 源 ≤64 KiB | 不 panic | `roottest/query/fuzz_tagger_test.go` |
| `FuzzScanner_<Name>` ×119 | 每 grammar 4 KiB、timeout 250ms、memory 64 MiB；预热多次小输入；耗时 >2s 失败；分配 >16 MiB 失败（min-of-5、先 GC；`-race` 下跳过分配断言） | 不 panic、不超时、不失控分配；例外表项必须有提交的 `testdata/fuzz/FuzzScanner_<Name>/` 复现 | `roottest/parse/fuzz_scanner_grammars_test.go` |
| `FuzzAdmissionRouteEquality` / `FuzzJavaScriptAdmissionRouteEquality` | 4 KiB 上限；curated 语言表 + 已提交 C-oracle witness manifest 作 seed；`f.Cleanup(PurgeEmbeddedLanguageCache)` | 无 panic；root 覆盖或 stop reason 解释缺口；ERROR 根必须 `HasError()`；增量==fresh（D8 例外需 C 重放） | `roottest/admission/fuzz_admission_route_equality_test.go` |
| `FuzzRecoveryMissingTokenSearchStaysBounded` | 4 KiB 上限；witness 与三种语言交叉配对作 seed；timeout 5 秒；关 GC 测 heap growth ≤512 MiB；`-race` 下 skip（wall timeout 无意义） | 无 panic；Parse 不返回 err/nil；不发生 2.4 GB 级恢复内存爆炸；`ParseRuntime().Summary()` 进失败信息 | `roottest/parse/parser_recovery_memory_bound_test.go` |
| `FuzzTokenInvariantTypeScriptNumericFreshParity` | 极小域：spelling ≤16、context 索引、offset、replacement | 增量 vs fresh 深度摘要；不一致时必须用 `GTS_ADMISSION_C_ORACLE` 工作器（5 秒 ctx）重放 C 证明是 C 式分裂 | `roottest/parse/token_invariant_lookahead_typescript_fuzz_test.go` |

运行分层：

- PR：正常 `go test` 只**重放 seed corpus**；`draft-correctness` 无 `-run` 过滤，所以 seed 一定跑，且 `require_test_passes.py` 明确要求 `FuzzAdmissionRouteEquality` 有 pass 事件。
- PR 额外有 `admission_route_equality_fuzz` job：用 Docker 内 pinned C worker 验证两个 seed 集合，然后跑 45 秒 advisory live fuzz（失败只 warning）。
- Nightly（`fuzz-nightly.yml`）：`discover` 用 `go test -json ./... -list '^Fuzz' -run '^$'` 自动发现所有目标；矩阵逐目标 `go test <pkg> -run '^$' -fuzz '^<Target>$' -fuzztime 30s`（部分目标走 Docker worker，默认 15 分钟/目标，特定目标 30 分钟）；失败上传 `**/testdata/fuzz/<Target>` 90 天；`fuzz_issues.py collect/sync` 每目标开/更新一个 issue，连续 N（默认 3）个绿色夜晚才关闭；目标列表里消失的 issue 自动关闭；报告 job 不改变构建结论。
- 模糊测试失败输入会被固化为普通回归（`roottest/parse/testdata/fuzz/FuzzScanner_*`；`cgo_harness/fuzz_nightly_route_locked_c_test.go#TestNightlyFuzzRouteWitnessesLockedC` 把 nightly 找到的 witness 按路由分类固定为 exact / HasError / open 三档）。

### 2.9 benchmark 与性能门

- 纯 Go 基准：`roottest/bench/benchmark_test.go`。`benchmarkFuncCount` 读 `GOT_BENCH_FUNC_COUNT`（`testing.Short()` 默认 100，否则 500）；每个 benchmark 内用 `requireCompleteParse` 校验 root 类型/span/无错误/`ParseStoppedEarly`，失败即 `b.Fatalf`；都调用 `ReportAllocs`、`SetBytes`。
- cgo 对比基准：`cgo_harness/benchmark_top50_parity_test.go`、`benchmark_real_corpus_parity_test.go`、`benchmark_go_canonical_incremental_test.go`。共同模式是**先预检 parity/完整性，再计时**；真实语料从 `corpus_manifest.json` 的 set（language/root/include/order/max_files/max_file_bytes）读取，支持 `GTS_REAL_CORPUS_BENCH_LANGS/ORDER/MAX_FILES/MAX_FILE_BYTES/SKIP_MISMATCH/ALLOW_MISMATCH` 收窄；不匹配文件默认不能进基准；增量 benchmark 还报告 `edit_ns/op`、`parse_wall_ns/op`、reuse、new nodes、tokens、stacks、iterations。
- 规范增量 benchmark 只对 `timing_eligible` 的 lane 计时，且计时前已通过四向 parity；`unchanged_snapshot_identity` 作为语义对照单独报告，不进代表性聚合。
- 真实语料质量门：`cgo_harness/real_corpus_quality_test.go#TestRealCorpusManifestQuality` 要求每个语言 ≥2 个文件且总字节 ≥ `min_medium_bytes`；语料由锁定 commit 构建并记录 SHA-256，可 `--merge-existing` 刷新子集。
- 确定性计数器（非墙钟）：
  - `counter_ledger.json` + `cmd/perfcounterledger`：206 grammar，每项 full + 首 edit；PR 单边允许 ≤2% 增长/≤2% 复用下降，heavy 任何差异失败；异常需在 PR 说明每行新旧值与原因。
  - `internal/engine/w5_editor_latency_gate_test.go`：明确“确定性 counters 是硬门，墙钟只记录”；按语言/位置设 ceiling，要求增量树 == fresh（结构完全相同）、full-span、源码规模相关的节点/内存上限；1 MB 档需 `GTS_W5_SLOW_TIER=1`。
- `editor_latency/editor_latency_test.go` 是独立 benchmark 驱动包，用 sealed receipt（fixture SHA、manifest SHA、初始树 SHA、no-edit allocs、C oracle identity、每步 source/tree SHA 与 counters）做 base/head 对比。
- 性能门禁频率：普通单元测试不断言紧墙钟；`perf-regression` 只在 PR `ci:full`（advisory）；`perf-scan-gate.yml` 手动 self-hosted；`editor_latency` heavy manual/`ci:full`。
- 上游显式记录性能口径冲突：`docs/IMPLEMENTATION_MAP.md` D60 要求纯 Go vs cgo 用统一版本/语料/口径复测；benchmark 里也区分 token-source 与 DFA、warm/real fixture，避免拿旧数据当结论。

### 2.10 失败诊断与“反静默”机制

1. **结构分歧**：`FirstDivergenceDumpV1` 给路径 + 分类 + Go/C 值；`compareGoNodes` 给 `root[0][1]` 式路径与最多 20 条差异；根级摘要含 `ParseRuntime().Summary()`（tokens/stacks/nodes/limits/stop reason 等）。
2. **摘要不匹配**：先区分“grammar blob 变了”和“树结构变了”（golden 头含 blob SHA/version）。
3. **缩短器**：`cgo_harness/cmd/gts_mismatch` 支持 `check`/`min`/`show`/`session`/`incmin`/`chainmin`/`triage`/`receipt-check`/`recovery-equiv`；delta debugging 保持“第一处分歧签名 + C 错误状态”不变；`receipt-check` 验证源文件 SHA/字节数；`recovery-equiv` 按 root HasError、ERROR/MISSING span 重叠、错误区外 named 节点一致来评分。
4. **票据化**：`gts_grammar_receipt` 记录 grammar/C oracle/route/corpus/工具链身份、fresh/incremental parity、根覆盖、ERROR 根报告、no-edit 零分配；超时也写合法 receipt 但状态为失败；PR summary 要求每个计划 grammar 恰好一份 receipt，缺/重/未计划都失败。
5. **测试自身可诊断**：`parityCompletionFailure` 在 `t.Cleanup` 检查 `selected == completed`，防止 `-run` 过滤/跳过把覆盖悄悄变少；`TestParityGateCoverageRatchet` 固定 curated 语言数下限（206）、structural 已知降级上限（0）、no-error 已知降级上限（0）、`paritySkips` 上限（0），以及 highlight 已知降级上限（49，单独记录）；`TestParityGateRequiredModeRatchet` 静态分析工作流选择器，禁止被选中的测试到达“诊断式 skip”入口（除非白名单，且白名单过期也失败）。
6. **CI 接线检查**：`cmd/citestplan -stale-run-names` 检查工作流里引用的测试名是否存在；每个 host race 包必须有 lane；`require_test_passes.py` 要求点名测试实际出现 pass；shell 测试必须被 `ci.yml` 以 `bash <path>` 形式调用。
7. **fuzz 失败**：issue 中含复现命令、前 60 行失败日志、crasher 文件；crasher 作为 artifact 保存 90 天；已知 scanner 分配例外必须在 `testdata/fuzz/` 有提交复现，否则测试失败。
8. **race/alloc 诊断**：`raceEnabled` 分支与注释明确说明为何在某些门禁下跳过/抽稀，避免把抖动当缺陷。

---

## 3. 采纳 / 借鉴 / 拒绝表

| 项 | 上游做法与证据 | lwclangd 结论 | 理由与落地形态 |
|---|---|---|---|
| 树摘要 `gts-deep-tree-v1` | `internal/benchfixtures/deep_digest.go`；Go/C 双实现，自定界 fail-closed，含 field/flags/childCount，排除 symbol ID | **采纳**（字节布局可兼容本地值 `parse.Node`） | 给 golden 一个确定、跨实现可比的锚点；若未来跑 cgo 回退可直接复用同一 golden。注意本地 `Node.Kind()` 需映射 NUL 名为空串。 |
| 先断言 grammar blob SHA 再比 digest | golden 头/`VerifyGoGrammarIdentity`/`testdata/ccore_certificates.json`/`GrammarBlobSHA256()` | **采纳** | grammar 升级时先得到“grammar 变了”的明确信号，而不是难读的树 diff；C/C++ 常量写死在测试。 |
| 不可变 fixture manifest（源 SHA + 压缩 SHA + 深度摘要 + 必需 node kind） | `internal/benchfixtures/go_fixtures.go`、`go_fixtures_test.go` | **采纳** | 防止基准/golden 静默读到变了的工作区文件；缩小真实语料依赖。 |
| 增量 == fresh（clean-only）+ allowlist/ledger ratchet | `incremental_invariant_gate_test.go`、`incremental_allowlist.json`、`incremental_invariant_ledger.json` | **采纳** | 直接对应 lwclangd `Reparse` 的正确性核心；allowlist 过期即失败，避免长期豁免腐烂。 |
| 72 步确定性编辑会话（LCG seed 4242） | `internal/benchfixtures/edit_session.go#EditingSession`；`issue454_session_matrix_test.go` | **采纳（借数据结构与步数，不抄代码）** | 可复现、跨机器一致；固定 session SHA 防止 fixture 漂移。PR 可跑缩短版，nightly 跑完整版。 |
| limits/stopped 契约（reason + runtime summary） | `parser_work_limits_test.go`、`parser_runtime_test.go`、`parser_memory_budget_test.go`、`parser_recovery_memory_bound_test.go` | **采纳** | lwclangd 必须把“静默空树”变成显式 `StopError{Reason}`；测试断言具体 reason、限制值、partial tree/nil 契约和不泄漏。 |
| 生命周期测试（双关闭、无 edit 同树、旧 Node 失效、nil/零值安全） | `tree_handle_lifetime_test.go`、`internal/engine/tree_test.go` | **采纳** | 值类型 `parse.Node` + `Tree.Close` 的所有权语义必须被契约测试钉死；nil/零值方法用反射/表驱动覆盖。 |
| 并发与 race 组织 | `race_enabled_test.go`、`parent_link_race_test.go`、`tree_handle_utf16_race_test.go`、`parser_pool_test.go` | **采纳** | 并发契约（共享 adapter/query/tree 只读、每 goroutine parser/cursor）要显式测试；race 下对时间/分配敏感断言按条件跳过并写明原因。 |
| 分层 fuzz（PR seeds + nightly mutate） | `fuzz_parser_test.go`、`fuzz_scanner_grammars_test.go`、`fuzz-nightly.yml`、`testdata/fuzz/` | **采纳（收窄到 C/C++ + query/tagger）** | 低日常成本，nightly 才找新 crasher；fuzz 失败输入必须固化为 seed；例外表项必须有复现。 |
| 固定输入/时间/内存预算与 `-race` 分支 | `scannerFuzzMaxInputBytes`/`scannerFuzzTimeoutMicros`/`scannerFuzzMemoryBudgetBytes`/`scannerFuzzAllocationBudgetBytes`、`raceEnabled` | **采纳** | 防止 fuzz/恢复用例把 CI 机打爆；也要防把“跳过”变成永久漏洞（注释 + 独立 bounds 断言）。 |
| `ValidateQueryPatterns` 全覆盖 | `query_impossible_pattern_test.go`（历史死 pattern、clean pattern、已审计 shipping query） | **采纳** | lwclangd 自维护 `structure/relations/scopes/macros/tags` 查询；每个 shipping query 必须零 issue，并保留“不可能子节点”负例。 |
| Query/Tags 结果 golden 与分配/终止测试 | `outline_golden_test.go`、`query_capture_allocs_test.go`、`query_termination_test.go` | **采纳（裁剪）** | 查询结果按 `(pattern, capture, span, text)` 规范化存 golden；防挂死用子进程硬超时；分配断言只在非 race 下做。 |
| 失败诊断：第一处分歧 + 路径 + runtime 摘要 | `parity_dump_v1.go`、`compareGoNodes`、`ParseRuntime().Summary()` | **采纳** | lwclangd 的 golden/契约/parity 失败都应输出同样结构；digest 不匹配时至少给 fixture、blob SHA、语言版本、期望/实际 digest。 |
| 测试接线元门（测试名存在/实际通过/门禁不缩水） | `cmd/citestplan`、`require_test_passes.py`、`TestParityGateCoverageRatchet` | **采纳（轻量版）** | 本项目测试预算小，至少保证关键契约/golden 用例在 CI 中真实执行，防止 `-run` 拼错或改名后静默消失。 |
| 基准前预检 parity/完整性 | `requireCompleteParse`、`benchmark_real_corpus_parity_test.go#verifyRealCorpusBenchmarkFreshParity`、规范增量 admission | **采纳** | 不让“解析错的树”进入计时；正确性与性能门分开。 |
| 真实语料 manifest 与质量门 | `corpus_manifest.json`、`real_corpus_quality_test.go`、三档大小 | **采纳（小规模外部语料）** | 只保留少量脱敏/合成 + 外部 C/C++ 语料路径；manifest 记源 SHA/大小/许可证证据；缺语料带原因 skip，不静默通过。 |
| 分配计数 helper（跨窗口计 malloc，容忍一次性 stray） | `roottest/parse/incremental_invariant_ledger_test.go#totalNoEditMallocs` | **采纳** | `testing.AllocsPerRun` 会平均掉 1/100 次分配；no-edit 零分配不变量需要更严格计数。 |
| 测试基础设施自测（比较器/ratchet/故障注入） | `c_oracle_contract_test.go`、`parity_recovery_board_test.go#TestParityRecoveryBoardRatchetContract`、`parity_csetup_fault_probe_test.go` | **借鉴** | 关键比较器和 ratchet 函数值得表驱动自测；故障注入 probe 等规模上来后再借。 |
| C oracle 深度摘要 parity / `dump.v1` artifact / 缩短器 | `cgo_harness/*`、`cmd/gts_mismatch`、`cmd/corpus_parity` | **借鉴（可选/夜间/离线）** | 仅当启用 cgo 回退或离线对照时用；不进入默认 PR/CI 依赖；D17/D60 要求单独锁定版本与复测。 |
| 规范增量 manifest + receipt + 机制分类 | `benchmark_go_canonical_incremental_test.go` | **借鉴** | 若 `parse.Runtime` 暴露 profile，可照此做“真增量 vs 回退”的机制证明；否则先只做正确性与 digest。 |
| 确定性 counter ledger 2% ratchet | `counter_ledger.json`、`cmd/perfcounterledger` | **借鉴（后期）** | 先有稳定 counters 再上 ratchet；light 只 notice、heavy 严格失败的模式值得借用。 |
| 编辑器延迟 gate（确定性 counters） | `w5_editor_latency_gate_test.go`；`editor_latency` receipt | **借鉴（后期）** | 本项目一期不塞紧墙钟断言；若做，按位置/语言 ceiling + 增量==fresh，不靠墙钟。 |
| grammar receipts / 每 grammar 收据 | `grammar_receipts/README.md`、`grammar-receipts.yml` | **借鉴（C/C++ 精简）** | 只对 C/C++ 两份 grammar 做 receipt（blob SHA、语料 SHA、72 步会话、零分配 no-edit），nightly 跑，不入库。 |
| 206 语言 fleet / 119 scanner fuzz / GLR canary/forest/序列化/模板全量 | `cgo_harness/*`、`roottest/parse/fuzz_scanner_grammars_wrappers_test.go` | **拒绝** | lwclangd 只有 C/C++ 与一期子集；这些测试与维护成本不匹配，且依赖上游内部引擎机制。 |
| C oracle 作为默认依赖、Docker-only 测试入口 | `cgo_harness/testmain_cgo_test.go`、`cgo_harness/go.mod` | **拒绝** | 一期纯 Go、`CGO_ENABLED=0` 可交叉编译；cgo 回退只能隔离在可选 tag/包，不能要求用户或默认 CI 装 C 工具链。 |
| `SetParseWorkLimits` 用于增量 parser | `E-gotreesitter.md` 实测 `ReuseUnsupported=true, reason=configured_work_limits` | **拒绝** | 会关掉增量复用；只用 timeout + memory budget + 输入大小上限；如保留 `WorkLimits`，单独建池并测试回退行为。 |
| 全树 golden/大 JSON golden | 上游多数只存 digest/摘要；outline 仅小 fixture 存 JSON | **拒绝（大文件）** | 仓库体积与 review 成本；小 fixture 可存 canonical dump 便于 diff，大文件只存 digest + 元数据。 |
| 只断言“不 panic”的测试 | 上游 fuzz/鲁棒性测试也会断言结果或 stop reason | **拒绝** | 每个语义/错误恢复用例都要有明确结果/原因断言（见 `docs/TEST_STRATEGY.md` §4.7）。 |
| `Node` 尺寸/布局硬编码断言 | `internal/engine/tree_test.go#TestNodeLayoutSizeBudget`（64/120/32） | **拒绝（硬断言）** | 绑定具体实现与 Go/架构，易误报；如关心，改 benchmark 报告，不做单元门禁。 |
| 直接复制上游测试/夹具 | — | **拒绝** | 用户要求只描述思路与用例；同时避免版权与维护耦合。 |

---

## 4. lwclangd `internal/parse` + `internal/parse/gotree` 测试用例矩阵

> 设计基线：`research/notes/E-gotreesitter.md` §4.2 的 `parse.Runtime`（`Parse/Reparse/Query/Tags/ParseUTF16/ReparseUTF16/UTF16Range/ByteRange/Close`）、`Config{MaxSourceBytes, Timeout, MemoryBudgetBytes, MaxMatches, WorkLimits}`、值类型 `Node`、`TreeOps`、`StopError`/`Err*` 哨兵；`internal/parse/gotree` 是唯一 import gotreesitter 的适配器。
> 注：表中“频率”`PR` 表示默认 go test 每次跑；`PR-fast` 表示轻量/短跑；`nightly` 表示长跑/重语料/可选 cgo。

### 4.1 测试布局建议

```text
internal/parse/
  parse_test.go                 // 纯抽象：Tree/Node 零值、TreeOps 假实现、StopError、Config 默认值
  parsetest/                    // 契约套件（仅 _test.go import；archtest 防生产引用）
    contract.go                 // RunContract(t, newRuntime)
    digest.go                   // 摘要 v1、canonical dump、first divergence
  gotree/
    gotree_test.go              // 调用 parsetest.RunContract(t, newAdapter)
    digest_golden_test.go
    incremental_test.go
    recovery_test.go
    limits_test.go
    lifecycle_test.go
    query_tags_test.go
    utf16_test.go
    concurrency_test.go
    fuzz_test.go
    benchmark_test.go
    testdata/
      tree/<lang>/*.golden
      query/<lang>/*.golden
      fuzz/<Target>/...
```

- 纯 `internal/parse` 测试不 import gotreesitter；`internal/parse/gotree` 用真实依赖做组件/集成；契约套件由两者共用（未来 `cgots` 直接复用）。
- archtest 增加两条：`parsetest` 不得被非 `_test.go` 引用；`gotree` 之外不得 import gotreesitter 包。
- 所有 golden/账本更新显式 `-update`；测试运行只读；CI 不允许自动写。

### 4.2 `parse.Runtime` 契约测试矩阵（C 系列，`parsetest.RunContract`）

| 编号 | 契约点 | 用例/步骤 | 断言 | 频率 |
|---|---|---|---|---|
| C-01 | Config 默认值 | `New(Config{})` 后解析小 fixture | `MaxSourceBytes/Timeout/MemoryBudgetBytes/MaxMatches` 取文档默认；零值不 panic | PR |
| C-02 | 输入大小上限 | 构造 > `MaxSourceBytes` 的源（含刚好等于边界） | 超限返回 `ErrTooLarge`（`errors.Is`），不调用底层解析（可用计数 fake 验证），不产生树 | PR |
| C-03 | 未知语言 | `Lang` 零值/非 C/C++ | `ErrUnsupportedLang`；不 panic | PR |
| C-04 | 空/空白/纯注释 | `""`、`"\n"`、`"/* x */"` | 无错树；root 有效；span 规则符合约定；`Walk` 可完成 | PR |
| C-05 | 基本 C 解析 | 函数/结构体/typedef 小 fixture | `Root().Kind()`/span/points 正确；`HasError()==false`；`Source()` 等于输入 | PR |
| C-06 | 基本 C++ 解析 | namespace/class/method/模板小 fixture | 同上；`Node` 的 `Field()`/`ChildByField` 一致 | PR |
| C-07 | 语法错误是数据 | 缺分号/不完整括号/未闭合注释 | tree 非 nil、err nil（或按最终契约）、`HasError()==true`、存在 ERROR/MISSING 节点、root 范围符合文档 | PR |
| C-08 | 遍历一致性 | 同一 fixture 用 `Walk` 与递归 `Child/NamedChild` 遍历 | kind/field/span 序列一致；`ChildCount`/`NamedChildCount` 一致；`Parent`/`NextNamedSibling` 往返正确 | PR |
| C-09 | 定位 API | `NodeAtByte`/`NamedNodeAtByte` 在 token 起点/内部/边界/EOF/越界 | 返回节点 span 包含偏移；越界/EOF 返回无效 `Node` | PR |
| C-10 | `Text` 边界 | 头部/尾部/空 span/越界/关闭后 | 与源码字节一致；越界/关闭返回 `""`，不 panic | PR |
| C-11 | Query 基本 | 固定结构 query 跑 fixture | 捕获 kind/pattern/name/span/text 与 golden 一致；顺序确定 | PR |
| C-12 | Query 提前停止 | 回调在第二个 match 返回 false | 不再回调；返回 nil error（非截断） | PR |
| C-13 | Query 截断 | `MaxMatches` 设很小 | 返回 `ErrTruncated` 或 `Match.Truncated==true`（二选一写入契约），不静默 | PR |
| C-14 | Query 并发 | 同一树多 goroutine 调 `Query`（各自迭代状态） | `-race` 无竞态；结果集合一致 | PR(`-race`) |
| C-15 | Query 错误/关闭 | 已关闭树、nil tree、非法 `QueryKind=0` | `ErrTreeClosed`/参数错误；不 panic | PR |
| C-16 | Tags C | C fixture 覆盖 function/struct body/typedef/macro/enum | `Tag.Kind/Name/Span/NameSpan` 正确；`struct T x;` **不**产生类型定义；`#define` 宏名/参数正确 | PR |
| C-17 | Tags C++ | namespace/class/field/method/using/enum | 同上；`Tags` 返回纯值，不引用 Node | PR |
| C-18 | Tags 不支持 | 未知语言/无 curated query | `ErrUnsupportedLang`（或文档约定） | PR |
| C-19 | Reparse 无 edit 同源 | `Reparse(lang, src, old, nil)` | 返回 `old` 本身；**不关闭** old；调用方 Close 一次即可；无额外分配（可选） | PR |
| C-20 | Reparse 无 edit 异源 | `src` 与 `old.Source()` 不同、edits 为空 | 走 fresh；结果 == fresh；old 被关闭；old Node 无效 | PR |
| C-21 | Reparse 单/多 edit | insert/delete/replace、同长度/变长度、按序多 edit | 结果 digest == 同文本 fresh parse（fresh clean 前提下）；old 被关闭；旧 Node 无效 | PR |
| C-22 | Reparse 非法 edit | `StartByte>OldEndByte`、`OldEndByte>len(old.Source())`、`NewEndByte<StartByte`、多 edit 非单调 | `ErrEditsMismatch`；old 仍被消耗（按契约）；无泄漏、后续解析正常 | PR |
| C-23 | Reparse fresh fallback | 注入一份会让增量结果含 error/missing 的编辑（如畸形输入） | 默认回退 fresh；新树 == fresh；old 关闭；若暴露 profile/统计则断言 fallback 发生 | PR |
| C-24 | UTF-16 基本 | `ParseUTF16` 含 é/emoji/代理对 | 树结构正确；`UTF16Range`/`ByteRange` 往返正确 | PR |
| C-25 | UTF-16 边界 | UTF-8 树调用 `UTF16Range`；UTF-16 树做 `ReparseUTF16` | UTF-8 树返回 `false`；UTF-16 增量 == fresh | PR |
| C-26 | StopError 契约 | 触发 timeout/memory/work limit | `errors.Is(err, ErrStopped)`；`errors.As` 得 `StopError{Reason,...}` 含限制值；`Parse` 返回 nil 树（或按契约 partial tree） | PR |
| C-27 | 关闭后 Runtime | `Runtime.Close()` 后 Parse/Reparse/Query/Tags；二次 Close | `ErrClosed`；二次 Close nil；不 panic | PR |
| C-28 | 不变量：不 panic | 所有公开方法在 nil 输入、关闭状态、空 tree、非法 edits 下 | 返回错误/零值，不 panic；adapter 内部 recover 不应被触发（测试可断言未返回 `ErrInternal`） | PR |
| C-29 | panic recover（adapter） | 用内部测试钩子或构造极端输入触发底层异常路径 | 返回 `ErrInternal`（若契约允许）且释放尚未交付的树；fuzz/契约都把它视为失败信号 | PR/内部 |
| C-30 | 输入所有权 | Parse 后修改调用方切片并再次读取树（按最终契约） | 若契约要求树持有副本/引用不可变，断言独立；否则文档明确“调用方不得改写”并测试不做拷贝 | PR |

### 4.3 Tree digest golden 矩阵（D 系列）

| 编号 | 主题 | fixture/步骤 | 断言 | 频率 |
|---|---|---|---|---|
| D-01 | 摘要编码固定 | 用 fake `TreeOps` 构造 2 节点树，按 v1 编码计算 | 得到固定 SHA-256（与上游 `TestDeepTreeDigestContract` 同思路，但输入按本地 Node 字段）；字段顺序/flag 位/childCount/LE 编码正确 | PR |
| D-02 | fail-closed | 不完整树/多余节点/非法 UTF-8/反向 span | 返回错误，不产出 digest | PR |
| D-03 | 头校验顺序 | 读取 golden 头，先比 `language_version` 与 `grammar_blob_sha256` | blob/version 不匹配时报告“grammar 变了”，不比 digest；C/C++ 常量锁定 | PR |
| D-04 | C 基础 golden | 空文件、注释、`#define` 对象/函数宏、`typedef struct/enum`（匿名+具名）、`struct S {…}` 与 `struct S x;`、函数指针（变量/参数/typedef）、原型 vs 定义、switch/for/if 局部声明、`#if/#ifdef/#elif/#else/#endif` 嵌套 | digest + 可选 canonical sexp 一致；头元数据完整 | PR |
| D-05 | C 缺口/错误 golden | `__IO`/`__STATIC_INLINE`/`__WEAK`/`__PACKED`、`#if 0` 内花括号不平衡、`#ifdef __cplusplus` + `extern "C" {`、`typedef enum __attribute__((packed))`、C51 `interrupt/__irq`、C23 `auto x=1`、`#if __has_include` | 记录 ERROR/MISSING 计数与关键节点（不只“不 panic”）；与提取层修复流程配合的原始树/修复树分开存 | PR |
| D-06 | C++ golden | namespace/class/struct/union/enum、ctor/dtor/operator、类内方法声明与类外定义、`using`/typedef/alias、模板函数/调用、`ns::Widget`、`p->draw`/`w.value`、构造初始化列表、raw string | digest 一致；raw string 依赖 external scanner 的路径有覆盖 | PR |
| D-07 | 非 ASCII/编码 | 非 ASCII 注释/字符串；UTF-8 截断字节；emoji | 解析不 panic；digest 固定；无效 UTF-8 有明确错误/替代行为 | PR |
| D-08 | 字段/标志敏感性 | 用 fake node 改 field 名、改 `named/extra/missing/error/haserror` 任一位 | digest 必须变化（防字段/标志漂移被摘要吞掉） | PR |
| D-09 | node kind coverage（可选） | 同一次遍历产出 `kind→count` | fixture 断言必需 kind 出现（如 `function_definition`/`compound_statement`/`preproc_include`）；不作为硬性跨 grammar 全量要求 | PR |
| D-10 | golden 更新纪律 | `-update` 标记 | 正常测试只读；`-update` 全量通过后才原子写回（参考 ccore golden 的 stage 机制）；CI 不自动更新 | PR |
| D-11 | golden 元测试 | 扫描 golden 集 | 必须包含 error-bearing fixture、匿名节点、带 field 的边；golden 头字段无一缺失；不允许空 digest | PR |
| D-12 | 大文件/真实语料 | 外部 C/C++ 大文件 | 只存 `source_sha256`/大小/`digest`/`grammar_blob_sha256`；不存整树；缺失语料带原因 skip | nightly |
| D-13 | 跨运行时一致（可选 cgo） | 同 fixture 在 `gotree` 与 `cgots` 下计算 | 两边 digest 字节一致（若采用相同 v1 编码）；不一致给第一处分歧 | nightly |

### 4.4 增量 vs fresh 矩阵（I 系列）

| 编号 | 用例 | 步骤/输入 | 断言 | 频率 |
|---|---|---|---|---|
| I-01 | 单字节插入 | C/C++ fixture；位置：文件头/中间/结尾、标识符内、注释内、字符串内、宏体内、预处理条件内 | 每步增量 digest == fresh digest（fresh clean）；若暴露 profile，要求实际复用且非 `ReuseUnsupported` | PR |
| I-02 | 单字节删除 sweep | 小 fixture（≤1 KiB）逐字节删；或固定 stride 抽样 | 对 fresh clean 站点要求相等；结果计入账本/allowlist；不允许“只跑第一个通过站点” | PR-fast（小）/nightly（全） |
| I-03 | 同长度替换 | 标识符/数字/关键字/运算符/注释字符 | 同上；覆盖 token invariant 路径 | PR |
| I-04 | 变长度替换跨 token | 类似 `margin: 14px;`→`margin:px;` 的 clamp-start 形态（用 C/C++ 构造） | 完整结构序列化相等，不只比较节点数；防“类型错了但 HasError=false” | PR |
| I-05 | 多条 edit 批量 | 同一 `Reparse` 前按序应用 2–4 条 edit（含相邻/嵌套范围） | 增量 == fresh；edit 坐标按各自前一步文本校验 | PR |
| I-06 | 无 edit 同源 | 无 edit、源不变 | 返回同一 `*Tree`；不关闭；零分配（用跨窗口 malloc 计数 helper；`-race` 下跳过或放宽并写明） | PR |
| I-07 | 无 edit 异源 | 无 edit、源变了 | 走 fresh；结果 == fresh；old 关闭 | PR |
| I-08 | 净空编辑 | 删除后同位置插回原字节 | 不得错误地整体复用旧树；结果 == fresh | PR |
| I-09 | 撤销往返 | type 一个字符再删掉 | 结果 == fresh；若有 profile，断言发生子树复用 | PR |
| I-10 | 随机编辑序列 | 固定 seed，多轮随机 insert/delete/replace；只比较 fresh clean | 相等；fresh 不干净时跳过并计数，不静默降低覆盖 | PR-fast / nightly |
| I-11 | 72 步确定性 session | seed 4242；C 与 C++ 各一份；每步 insert/delete/replace | 每步 fresh vs 增量；mismatch 对照 ledger（初值 0）；session SHA 锁定 | nightly |
| I-12 | 错误恢复型编辑 | fresh 含 ERROR/MISSING 的编辑（不完整声明、不平衡括号、`#if 0` 等） | 不要求与 fresh 相等；与“期望树/已知差异表”比对；差异必须列出原因（语言/编辑类/签名） | PR（小集） |
| I-13 | 已知差异 allowlist | 任何未通过 I-01..I-12 但确认可接受的案例 | 签名 = `(lang, editClass, divergingNodeType:kind[detail])`；未列出失败；已不再复现的条目失败 | PR |
| I-14 | 消耗旧树 | 成功/fallback/失败三条路径 | old 关闭；旧 Node 失效但方法安全；关闭二次安全；不重复释放（随后解析新树仍正常） | PR |
| I-15 | WorkLimits 与增量 | `Config.WorkLimits != nil` 的专用 Runtime/池 | 按设计回退 fresh（若可观察则断言 `ReuseUnsupported`/fallback 原因）；digest == fresh；不得混入普通 fixture | PR |
| I-16 | 错误历史（可选四向） | 旧树有错/结果有错/都干净；若启用 cgo 回退 | 按上游 D8：clean 分支 incr==fresh 且 fresh==C fresh；error 分支 Go 增量==C 增量、Go fresh==C fresh；`HasError` 永远一致 | nightly（可选） |
| I-17 | 复用有效性 | 大文件在头部做长度变化编辑（若暴露 profile） | `ReusedBytes` 显著 >0、`ReuseUnsupported==false`；或用分配/耗时相对规模做宽松上界，不做脆性墙钟 | PR-fast/nightly |
| I-18 | 增量结果与 fresh 的查询一致 | 对增量树与 fresh 树跑同一 `Query`/`Tags` | 捕获/Tag 列表一致（作为树摘要之外的语义锚点） | PR |

### 4.5 limits / stopped 矩阵（L 系列）

| 编号 | 用例 | 步骤/输入 | 断言 | 频率 |
|---|---|---|---|---|
| L-01 | Timeout | 合成大/病态 C 源 + 极小 `Timeout`（如 100µs–5ms）；或内部注入慢 parser（仅内部测试） | `ErrStopped` 且 reason=timeout；限制值出现在错误/日志；部分树按契约；随后正常 Parse 成功（池状态未污染） | PR |
| L-02 | MemoryBudget | 小预算（如 1–8 MiB）+ 测试内生成的大输入（仿 giant table literal，避免依赖仓库文件） | reason=memory_budget；进程 heap 增长有上界（如 <6× budget，关 GC 测）；随后正常 Parse 成功 | PR（非 race） |
| L-03 | 恢复路径内存上界 | 少量小畸形 witness（C/C++ 构造，如截断注释+控制字节、`#if 0` 不平衡） | 设 timeout 后墙 + heap 上界（如 ≤200 MiB）；`-race` 下跳过并说明；不 OOM | PR |
| L-04 | Node/Iteration limit | `WorkLimits{NodeLimit:1}`、`{IterationLimit:1}`（全量解析池） | reason=node_limit/iteration_limit；连续两次迭代数一致；负值归一为 0；accept root 计入 | PR |
| L-05 | 输入上限 | >`MaxSourceBytes`、等于边界 | 超限返回 `ErrTooLarge`，不解析；等于边界可解析 | PR |
| L-06 | 取消（若提供 ctx/回调） | 取消标志/回调在解析中途置位（内部测试） | reason=cancelled；不再完成后续工作（如最终化/兼容归一化）；结果有界 | PR/内部 |
| L-07 | 池隔离 | 同一 Runtime 先触发 timeout/预算/限额，再正常解析；反复多次 | 后续解析成功且不继承上次限制；无状态泄漏 | PR |
| L-08 | 边界输入 | 深嵌套括号、超长标识符、NUL 字节、纯二进制随机（固定 seed）、空文件 | 不 panic；有界时间；错误/树符合契约；必要时 `ErrStopped`/错误节点 | PR + fuzz |
| L-09 | 停止时不泄漏树 | 触发 timeout/memory 后连续解析 N 次并丢弃 | 句柄/树计数不增长（内部统计）或 RSS 不随次数线性增长；无 double-free | 内部/nightly |
| L-10 | 错误注入 | nil lang、nil source、关闭后调用、非法 UTF-16 代理对 | 返回错误/安全结果，不 panic | PR |

### 4.6 生命周期 / 所有权矩阵（Y 系列）

| 编号 | 用例 | 步骤 | 断言 | 频率 |
|---|---|---|---|---|
| Y-01 | Tree.Close 幂等 | Parse → Close → Close | 无 panic；第二次无效果；Root/Node 失效 | PR |
| Y-02 | 关闭后访问安全 | Close 后调用 `Root`、`Node.Kind/Span/Points/Flags/Child/ChildCount/Text/Parent/Walk` | 返回零值/无效/空串，不 panic；`Valid()==false` | PR |
| Y-03 | 旧 Close 不伤新树 | Parse A → Close A → Parse B → Close A（再次） | B 仍有效且树内容不变（移植上游 `TestTreeReleaseTwiceKeepsLaterParseValid` 思路） | PR |
| Y-04 | Reparse 消耗旧树 | 成功/失败/fallback 三路径后访问 old Node、二次 Close old | old 已关闭；二次 Close 安全；old Node 安全零值；新树有效 | PR |
| Y-05 | 无 edit 同树所有权 | 无 edit 同源 Reparse 返回 old；随后 Close 返回树一次、再 Close | 第一次关闭后失效；第二次安全；不要因内部重复释放而崩溃（需句柄/幂等实现） | PR |
| Y-06 | Runtime.Close | Close 两次；之后所有方法；对仍存活树按契约 | `ErrClosed`；不 panic；不主动释放调用方未关闭的树（若契约如此，则树仍可读，或文档禁止并测试不崩溃） | PR |
| Y-07 | 零值类型 | `parse.Node{}`、`(*parse.Tree)(nil)` 所有导出方法（反射或手写表） | 不 panic；返回值符合零值约定 | PR |
| Y-08 | 内部资源释放 | 解析/查询/出错后检查 adapter 内部池/树句柄（内部测试统计） | 不遗留未释放树；`Close` 清空池与 query | 内部 |
| Y-09 | UTF-16 树所有权 | `ParseUTF16`/`ReparseUTF16` 后关闭与访问 | 与 UTF-8 树同样的生命周期保证；`SourceUTF16` 不泄漏可变切片 | PR |
| Y-10 | 查询回调生命周期 | `Match.Captures` 在回调外保留（按契约仅回调内有效） | 测试在回调内复制 span/string；回调外 Node 访问不崩溃（若允许），否则文档明确禁止 | PR |

### 4.7 Query / Tags / ValidateQueryPatterns 矩阵（Q 系列）

| 编号 | 用例 | 步骤 | 断言 | 频率 |
|---|---|---|---|---|
| Q-01 | shipped query 校验 | 对 `queries/c/*.scm`、`queries/cpp/*.scm` 逐个 `NewQuery` + `ValidateQueryPatterns` | 零 issue；有任何 issue 失败并打印 pattern index/kind/parent/child | PR |
| Q-02 | 不可能 pattern 负例 | 如 `(function_definition (field_identifier) @x)`（C）等历史死 pattern | `ValidateQueryPatterns` 报 `PatternIssueImpossibleChild` 且字段正确；nil 安全 | PR |
| Q-03 | Query golden | 每个 query/fixture 输出规范化 match 列表（pattern/kind/capture name/span/text，按 span 排序） | 与 golden 完全一致；空结果也固定 | PR |
| Q-04 | 结构事实正确性 | `struct S { int a; };` vs `struct S x;`；`typedef`；函数指针；C++ class/namespace/method/field | 前两者中仅前者产生类型定义；declarator 深层形状由 Go 递归解析，不靠堆 pattern | PR |
| Q-05 | 错误树上的 query | 对含 ERROR/MISSING 的树跑全部 query | 不 panic；span 在源范围内；capture 文本可切回源；不产生越界 | PR |
| Q-06 | 截断与上限 | `MaxMatches` 很小；大量 match 的 fixture | 返回截断标志/错误；不静默丢失；已产出部分仍合法 | PR |
| Q-07 | 编译缓存 | 同一 Runtime 连续 Query 同语言；以及两个 Runtime | 每语言只编译一次（内部计数/测试钩子）；不同 Runtime 不共享错误状态 | 内部/PR |
| Q-08 | Tags 语义 | C/C++ 各一组 fixture；宏对象/函数宏、struct/class/union/enum、typedef/using、方法/字段、namespace | kind/name/span/nameSpan 正确；同名不合并规则不在 parser 层断言（交给 extract） | PR |
| Q-09 | Tags 并发 | 多 goroutine 对同一树/不同树调 Tags | `-race` 无竞态；结果一致 | PR(`-race`) |
| Q-10 | 终止性回归 | 对已知易挂 pattern（nullable sibling repeat 等）在子进程硬超时内编译/执行 | 编译期拒绝并带位置，或无匹配快速返回；不得挂死测试进程 | PR |
| Q-11 | Query 结果稳定性 | 同一输入多次执行、不同 goroutine | 顺序与集合确定；不依赖 map 遍历顺序 | PR |

### 4.8 UTF-16 矩阵（U 系列）

| 编号 | 用例 | 断言 | 频率 |
|---|---|---|---|
| U-01 | `ParseUTF16` 含 BMP 外字符（emoji）与 `é` | 节点 span 为 UTF-16 code unit 范围；树结构与 UTF-8 解析一致（按 kind/field/相对结构） | PR |
| U-02 | `ReparseUTF16` 单/多 edit | 结果 == 同文本 fresh UTF-16 树；旧树关闭语义一致 | PR |
| U-03 | `UTF16Range`/`ByteRange` 往返 | 对 UTF-16 树往返一致；UTF-8 树返回 false；越界返回 false | PR |
| U-04 | 代理对边界（高/低/孤立代理、空 span） | 不 panic；错误或 U+FFFD 行为符合契约 | PR |
| U-05 | 默认路径仍是 UTF-8 | 普通 `Parse` 不触发 UTF-16 转换；`Tree` 的编码标记正确 | PR |

### 4.9 并发 / race 矩阵（R 系列）

| 编号 | 用例 | 步骤/输入 | 断言 | 频率 |
|---|---|---|---|---|
| R-01 | 共享 Runtime 并发 Parse | 8–16 goroutine 各自 Parse C/C++ 不同/相同源并 Close；`-race` | 无竞态、无错误、结果 digest 确定 | PR(`-race`) |
| R-02 | 共享 Query 并发 | 同一树/同一语言多 goroutine `Query`/`Tags`（各自 cursor） | 无竞态；结果一致 | PR(`-race`) |
| R-03 | 共享 Tree 并发只读 | 多 goroutine `Walk`/`Parent`/`NodeAtByte`/`Span` | 无竞态；尤其若 adapter 延迟建 parent link，要并发首访测试（上游真实竞态） | PR(`-race`) |
| R-04 | 独立 Reparse 并发 | 多 goroutine 各自持有 tree 做 Reparse（不同 tree） | 无竞态；互不影响 | PR(`-race`) |
| R-05 | 池状态隔离并发 | 并发混合 timeout/正常/不同预算 parse | 每次结果与自身配置一致；限制不串 | PR(`-race`) |
| R-06 | race 分支纪律 | 分配/时间敏感断言在 `raceEnabled` 下跳过或抽稀 | 不把 race 抖动当回归；跳过原因写注释并由普通构建覆盖 | PR |
| R-07 | Runtime.Close 与并发 | 按契约只测试“无并发使用时 Close 幂等”；并发 Close 与 Parse 若定义为不支持则明确文档，不做 race 测试 | 文档与测试一致 | — |

### 4.10 Fuzz 矩阵（Z 系列）

| 编号 | 目标 | 输入/步骤 | 断言与预算 | 频率 |
|---|---|---|---|---|
| Z-01 | `FuzzParseC` / `FuzzParseCpp` | 任意字节；单输入 ≤64 KiB；C/C++ 各一；seed 含空、注释、`#define`、`#if 0`、不平衡括号、截断 UTF-8、宏属性、C++ raw string、模板片段 | panic → fail（带长度/语言）；`ErrInternal` → fail；`Timeout`/`MemoryBudget` 生效；`err==nil` 时树非 nil，且 `ParseStoppedEarly` 等价标志/root 覆盖/`HasError` 之一成立 | PR（seed）+ nightly（-fuzz） |
| Z-02 | `FuzzReparseC/Cpp` | old/new 两段 ≤32 KiB（或 src + 随机单字节 edit）；先 fresh old，再 `Edit`/`Reparse` | panic → fail；`ErrInternal` → fail；若 fresh 新文本 clean 且有 profile：增量 digest == fresh（否则仅断言有界与 stop/err 合法） | PR（seed）+ nightly |
| Z-03 | `FuzzQueryPattern` | 任意 pattern ≤64 KiB；seed 含合法/不完整/通配/`#eq?` | compile/`ValidateQueryPatterns` 不 panic；编译错误允许；成功则读取 PatternCount/CaptureNames 不崩 | PR（seed）+ nightly |
| Z-04 | `FuzzTags` | 固定 curated query + 随机 C/C++ 源 ≤64 KiB | 不 panic；Tag span/nameSpan 在源范围内（可做轻量检查） | PR（seed）+ nightly |
| Z-05 | `FuzzLoadGrammarBlob`（若暴露加载） | 任意 bytes ≤4 MiB；seed 含 magic/截断 gzip/真实 C/C++ blob 片段 | 不 panic；错误时不得返回非 nil Language；成功不得 nil；不超最大解压限制 | PR（seed）+ nightly |
| Z-06 | seed/复现管理 | fuzz 发现输入写入 `testdata/fuzz/<Target>/` 并提交 | PR 重放全部 seed；nightly 变异；若建“已知分配例外表”，每项必须有对应 seed 文件（参考上游 `TestFuzzScannerKnownExceptionsHaveCorpusEntries`） | 持续 |
| Z-07 | fuzz 运行预算 | PR：`go test` 自动重放 seed；nightly：每目标 `-fuzztime 30s`（可调） | 输入上限/超时/内存预算硬编码在目标里；nightly 失败上传 crasher；不阻塞普通 PR | nightly |
| Z-08 | recover 语义 | adapter panic recover 返回 `ErrInternal` | fuzz 与契约测试都把 `ErrInternal` 视为失败（不能因“没有 crash”而漏掉内部错误） | PR |

### 4.11 Benchmark / 真实语料矩阵（B 系列）

| 编号 | 用例 | 步骤 | 指标/断言 | 频率 |
|---|---|---|---|---|
| B-01 | `BenchmarkParseC/Cpp` | 合成 500 函数源 + 小真实 fixture；`ReportAllocs`/`SetBytes`；benchmark 内先校验完整解析（root 覆盖、无错、非 stopped） | ns/op、B/op、allocs/op；错误直接 `b.Fatal`，不把错树计入 | nightly/manual |
| B-02 | `BenchmarkReparseSingleByte` | 单一字节 insert/delete/replace 于头/中/尾；每个 edit 后校验 digest == fresh | ns/op、allocs/op、reused bytes/new nodes（若暴露 profile） | nightly/manual |
| B-03 | `BenchmarkReparseNoEdit` | 无 edit 同源 | 零工作/零分配（用 malloc 计数 helper 不只用 `AllocsPerRun`）；不释放错对象 | nightly/manual |
| B-04 | `BenchmarkQuery`/`BenchmarkTags` | 大 fixture 上 streaming query/tags | ns/op、allocs/op；输出 capture 数校验 | nightly/manual |
| B-05 | 真实语料解析 | 外部 C/C++ 语料 manifest（路径、源 SHA、大小/桶、许可证）；支持按语言/大小/顺序/最大文件数收窄 | 每组至少 N 文件 + 最小字节数；缺语料带原因 skip；不把未验证文件混入 | nightly/manual |
| B-06 | 预检 parity/完整性 | 基准计时前验证 fresh 树满足不变量（无错 root 覆盖/与 golden digest 一致；若启用 cgo：与 C digest 一致） | 不满足则跳过/失败并打印第一处分歧；不让错误结果进入计时 | nightly/manual |
| B-07 | 规范增量 benchmark（可选） | 锁定 2–4 条 canonical edit（插入/删除/替换/同长替换），正反方向；每条先验证四向 parity（含 cgo 时） | `edit_ns/op`、`parse_wall_ns/op`、reuse、tokens、stacks、iterations；无回退；`unchanged` 对照单独报告 | nightly/manual |
| B-08 | 内存/规模 | 3.7MB 级 C 文件、1MB 级 C++、并发数与 LRU 上限 | 峰值 RSS、树 Release 后行为、同时树数量上限；不在普通单测断言紧墙钟 | nightly/manual |
| B-09 | 纯 Go vs cgo（D60） | 统一 gotreesitter 版本、语料、统计口径、`GOMAXPROCS=1`；cgo 走可选 tag | 记录版本/编译 flags/artifact SHA；只做相对报告，不把早期倍数当结论 | nightly/manual |
| B-10 | 计数器 ratchet（可选） | 小规模确定性 counters（tokens/new nodes/reused bytes/stop reason/root 覆盖） | PR 单边 ≤2% 或只 notice；heavy 任何差异失败；异常需评审 | 后期 |

### 4.12 用例落地优先级（与项目测试预算匹配）

1. **P0（Phase 0 必须）**：C-01..C-28 核心契约、D-01..D-08 基础 golden、I-01/I-03/I-04/I-06/I-14、L-01/L-02/L-04/L-05、Y-01..Y-06、Q-01/Q-03/Q-04/Q-08、R-01/R-02、Z-01/Z-02/Z-03 seed 重放。
2. **P1（Phase 1）**：I-02 sweep、I-10 随机、I-11 72 步 session、I-13 allowlist + 账本、L-03/L-07、Q-05/Q-06/Q-10、U-01..U-03、Z-04/Z-06、B-01/B-02/B-03/B-05/B-06。
3. **P2（nightly/后续）**：D-12 大文件、D-13/I-16 cgo 跨运行时、I-15 profile 证明、I-17 复用、B-07..B-10、C-29/C-30 细节、R-05。

---

## 5. 未决问题

1. **摘要字节布局是否直接沿用 `gts-deep-tree-v1`**：本地 `parse.Node` 字段集足够编码，但 `Kind()` 的 NUL token 归一、点坐标列单位（UTF-8 byte column vs UTF-16）需确认；若沿用，cgo 回退可共用 golden，强烈建议。否则需定义 `lwd-tree-v1` 并明确迁移。
2. **增量复用是否有可观察 profile**：当前 `parse.Runtime` 契约只有返回 `*Tree` 和 `StopError`。要测试“确实复用而非全量 fresh”以及 `WorkLimits` 触发 `ReuseUnsupported`，需要：选项 A `Tree` 暴露只读统计（`ReusedBytes/NewNodes/ReuseUnsupportedReason`）；选项 B 可选接口 `IncrementalReporter`；选项 C 只做正确性不做机制断言。需在实现前定。
3. **停止解析的返回形态**：设计文档写 `Parse` 失败/停止返回 `nil tree + ErrStopped`；上游返回 partial tree。lwclangd 的 `extract` 是否需要 partial facts？若永远 nil tree，需测试“停止后零泄漏”；若返回 partial tree，需定义其 `Valid`/`Root`/`Close` 契约。
4. **timeout/memory 默认值与测试可控性**：建议值（Timeout 2s、MemoryBudget `max(128MiB, 64*len)`）需定稿；测试需要“可确定触发”的合成输入与上界，不同机器内存分配噪声要求阈值留余量；归因字段（arena/heap/sys）是否需要暴露到 `parse` 层？
5. **WorkLimits 的归属**：若保留 `Config.WorkLimits`，只在全量池使用，增量路径必须明确拒绝/忽略；否则从 `Config` 移除，避免用户误用导致增量失效。需决定并在契约中写死。
6. **取消如何进入接口**：`Runtime` 方法没有 `context.Context`；LSP 取消需要传递到 parser（gotreesitter 有 cancellation flag/progress callback）。是加 `ParseContext`/`ReparseContext`，还是只靠 timeout？这影响 L-06 与并发测试。
7. **Query 截断的表达**：`ErrTruncated` 还是 `Match.Truncated`/`Runtime` 标志？`MaxMatches` 默认值多少？契约测试需固定。
8. **`Tags` 的查询集与 golden 规模**：C/C++ 的 `structure/relations/scopes/macros/tags` 最终保留哪些模式？`ValidateQueryPatterns` 要求全部零 issue，还是允许有记录的历史 dead pattern？需要 `E-gotreesitter.md` §2.4 的 query 定稿后再生成 golden。
9. **golden 文件内容**：小 fixture 是否同时存 canonical dump/sexp 便于 diff，还是只存 digest + 元数据、失败时用 `-dump` 现算？存 dump 可诊断但增大仓库；建议只对 ≤若干 KB 的 fixture 存 canonical 文本，大文件只存 digest。
10. **`-update` 的精确语义**：项目策略是显式 `-update` 标志；需定名（`-update-parse-golden`？）与是否允许同时更新多个 golden 集；是否要求全部比较通过才写盘（参考 ccore golden）。
11. **`Tree.Source()` 的所有权**：树是否持有调用方字节切片的引用（零拷贝）还是复制？这影响 C-30 与内存测试；需在接口注释写清“调用方在树存活期间不得修改源”。
12. **`Node` 关闭后语义**：返回零值 vs 保留 span/kind 但 `Valid()==false`；值类型 `Node` 含 `tree *Tree`，关闭后应避免悬挂 `raw` 访问。需要定精确行为并让所有访问器一致。
13. **并发契约边界**：同一 `*Tree` 并发只读、`Query`/`Tags` 并发、`Runtime.Close` 与 Parse 的关系、同一树并发 `Reparse` 是否禁止；建议前两者保证、后两者文档禁止并测试不崩溃/报错（不做数据竞争测试）。
14. **race 下的分配/性能断言**：是否像上游一样在 `-race` 下跳过 no-edit 零分配、内存上界、复用统计；需在测试 helper 里统一开关并写明。
15. **真实语料来源与许可证**：嵌入式 C/C++ SDK/驱动样本如何脱敏、放外部路径、manifest 记录许可证证据；至少 N 文件/最小字节数的门限取多少？
16. **cgo 回退的测试范围与时机**：是否 nightly 跑同一 `parse.Runtime` 契约 + 跨运行时 digest + D60 benchmark？`cgots` 构建标签与依赖锁定（`tree-sitter-c v0.24.2` 的 go.mod 问题）需单独验证。
17. **测试预算**：`docs/IMPLEMENTATION_MAP.md` 给一期测试代码 2–3k 行；上面矩阵的 P0 已接近该量级，需要确认是否允许把 golden 数据/账本不计入或调整优先级。
18. **fuzz 与 `ErrInternal`**：adapter 用 recover 防止崩溃，但 fuzz 若把 recover 当作“没崩”会掩盖 bug；建议 fuzz 明确 `ErrInternal` 即失败，并在契约测试里不返回 `ErrInternal`。需确认是否接受这一更严格策略。
19. **64 位/32 位与 Windows 差异**：`Node`/span 用 `uint32` 字节偏移；>4GB 文件不在一期范围？Windows 路径/编码测试属于 `text`/`workspace`，parse 层只测字节与 UTF-16 映射；需确认是否在 Windows runner 复跑 parse golden（digest 应跨平台一致）。
20. **`ValidateQueryPatterns` 的定位**：它只证明“结构不可能”，不证明 pattern 有匹配；是否要求每个 curated query 在 fixture 上至少有一个 match（Q-03 的加强版），还是允许某些 language/query 暂时零匹配但记录？

---

## 6. 关键证据索引（便于实现时跳转）

- 摘要/夹具：`internal/benchfixtures/deep_digest.go`、`go_tree_digest.go`、`go_fixtures.go`、`go_fixtures_test.go`、`deep_digest_test.go`、`edit_session.go`、`clean_edits.go`、`README.md`。
- 增量不变量：`internal/engine/incremental_invariant_gate_test.go`、`roottest/parse/incremental_edit_sequence_test.go`、`incremental_invariant_ledger_test.go`、`issue454_session_matrix_test.go`、`incremental_clamp_replace_test.go`、`incremental_suffix_reuse_test.go`、`parser_big3_incremental_correctness_test.go`、`parser_compact_error_edit_parity_test.go`、`testdata/incremental_allowlist.json`、`testdata/incremental_invariant_ledger.json`。
- limits/生命周期/并发：`internal/engine/parser_runtime_test.go`、`parser_stop_test.go`、`memory_budget_api_test.go`、`tree_test.go`、`tree_handle_lifetime_internal_test.go`、`tree_handle_utf16_race_test.go`、`parser_pool_test.go`、`parser_timeout_cache_test.go`、`query_analysis_lifetime_test.go`、`query_matcher_budget_test.go`；`roottest/parse/parser_work_limits_test.go`、`parser_memory_budget_test.go`、`parser_recovery_memory_bound_test.go`、`tree_handle_lifetime_test.go`、`parent_link_race_test.go`、`release_token_invariant_fallback_test.go`、`parser_recover_eof_incremental_reparse_test.go`；`cgo_harness/fresh_memory_oracle_test.go`、`zz_perf_scan_test.go`。
- Query：`roottest/query/query_impossible_pattern_test.go`、`query_silent_wrong_witness_test.go`、`query_termination_test.go`、`query_capture_allocs_test.go`、`outline_golden_test.go`、`fuzz_query_test.go`、`fuzz_tagger_test.go`；`internal/engine/query_analysis_completeness_test.go`；`cgo_harness/query_corpus_test.go`、`query_step_limit_c_test.go`、`query_step_capture_limit_c_test.go`、`parity_query_*`。
- Fuzz：`roottest/parse/fuzz_parser_test.go`、`fuzz_blob_loader_test.go`、`fuzz_scanner_grammars_test.go`、`fuzz_scanner_grammars_wrappers_test.go`、`token_invariant_lookahead_typescript_fuzz_test.go`；`roottest/admission/fuzz_admission_route_equality_test.go`；`.github/workflows/fuzz-nightly.yml`；`.github/scripts/fuzz_issues.py`；`roottest/parse/testdata/fuzz/`。
- C oracle/parity：`cgo_harness/parity_cgo_test.go`、`parity_edit_session_test.go`、`parity_recovery_board_test.go`、`parity_glr_canary_test.go`、`parity_glr_cap_pressure_test.go`、`parity_gate_ratchet_test.go`、`parity_required_mode_ratchet_test.go`、`parity_dump_v1.go`、`parity_c_loader_cgo.go`、`c_oracle_contract_test.go`、`ccore_golden_test.go`、`benchmark_go_canonical_incremental_test.go`、`benchmark_real_corpus_parity_test.go`、`real_corpus_quality_test.go`、`cmd/gts_mismatch/`、`cmd/corpus_parity/`、`cgo_harness/README.md`、`cgo_harness/grammar_receipts/README.md`。
- Benchmark/门禁：`roottest/bench/benchmark_test.go`、`internal/engine/w5_editor_latency_gate_test.go`、`cgo_harness/editor_latency/editor_latency_test.go`、`internal/benchfixtures/counter_ledger.json`、`cmd/perfcounterledger/main.go`、`.github/workflows/ci.yml`、`.github/workflows/perf-scan-gate.yml`、`docs/ci-gate-coverage.md`、`cmd/citestplan/main.go`。
- 上游行为/坑：`research/notes/E-gotreesitter.md`（本笔记本地基线）、`docs/IMPLEMENTATION_MAP.md` §3.1/§5.1/§4.4、`docs/TEST_STRATEGY.md` §3.3/§5.3/§7。

---

实际行数：536 行
