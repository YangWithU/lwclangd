# T4：索引、工作区、真实语料评估、CI 分层与性能/内存测试调研

> 调研对象（本地浅克隆，只读）：
>
> - `repos/reference/gortex`，commit `6f772161534d648b26dbe254b7f5574fc1d2e3b4`，Go，Apache-2.0；
> - `repos/reference/cpp_ls`，commit `7b95635ae8c07dec6eae73b1e7baf476242ddc1a`，Rust，MIT；
> - `repos/reference/norn`，commit `d10faa920fcdbaf5ae71035bf9979b039b0e40d8`，Rust，Apache-2.0。
>
> 本文只提取测试思路、用例设计与评估方法，不复制上游代码；所有结论附仓库、commit、文件路径与符号名。上位约束以 `docs/TEST_STRATEGY.md` 与 `docs/IMPLEMENTATION_MAP.md`（D28–D38、D48–D60）为准。

---

## 0. 结论速览

1. **gortex 把评估分成三条独立轴线**：检索质量（NDCG/recall fixture）、agent 行为（任务集 + 标准答案 + WITH/WITHOUT + (a)/(b)/(c) 分类 + 负结果强制报告）、系统性能（cold-index/query/impact/RSS + budgets）。lwclangd 一期只取“检索/导航质量”和“系统性能”两条；agent 评测矩阵明确拒绝。
2. **gortex 的 CI 核心是“分层 + 可缩放 + 可审计”**：PR 受影响包选择、nightly/deep 全量、`GORTEX_TEST_DEEP` 只缩放工作量不缩放断言、失败重跑与 flaky 识别、`CI result` 结果门禁、CI 选择器自身有隔离 Git/Go 模块测试。lwclangd 包数少，不应照搬选择器，但应采纳 deep 缩放、慢测试独立门禁、结果可审计。
3. **gortex 的 budget 体系证明“性能门禁必须可复现、可解释”**：重复次数、重复中位数、每次重复都检查的硬上限/安全计数、缺失指标显式失败、指标/场景闭表、host class。其 885 行策略表对本项目过重；lwclangd 用 10–20 行小表 + 3 次重复即可。
4. **cpp_ls 的延迟测试最值得借的是“拆开断言”**：把请求总延迟与后台更新持锁时间分开，把索引填充期与稳态预算分开；并明确 release/非 race 才测时间，debug/race 直接跳过而不是给出无意义失败。
5. **cpp_ls 的 watcher/progress/idle 测试都是真实二进制 stdio + 日志或 wire 断言**；lwclangd 日常用 fake watcher/fake clock 测确定性状态机，真实 fsnotify 与 wire 断言放 e2e/nightly。
6. **norn 的 `si/status` 轮询**（`loading`/`symbols`）解决了“索引未完成时查询”的测试时序问题；lwclangd 需要一个廉价、非阻塞的 status/readiness 查询，测试用带 deadline 的轮询而不是 sleep。
7. **norn 的 session 测试覆盖了增量索引最关键的语义**：stamp 相同但内容变化、内容未变但 mtime 变、宏变化导致使用者重抽取、文件新增/删除、按名字 include 的反查；这些可直接转成 workspace/indexer 的表驱动用例。
8. **内存测量必须区分 HeapAlloc 与 OS RSS**：gortex 的 `bench/perf/runner.go::residentBytes` 实际返回 `runtime.MemStats.HeapAlloc`，却放在 `RSSBytes` 字段里，是明确反例；gotreesitter 树约为源码 40 倍且 `Release` 不把 RSS 还给 OS（`E-gotreesitter.md` 实测），因此缓存按字节限额、解析并发 1–2、峰值与稳态分开测。
9. **语料评估必须固定版本并报告全部指标**：tool commit、grammar blob SHA、extract/schema 版本、配置 hash、corpus commit 任一变化都不可直接比较；必须同时报告 unknown 率、错误命中率、解析失败率、错误负声明率，不能只报 top-1 命中率。
10. **`index.Store` 契约测试应先固定语义再写用例**：generation 何时递增、同内容重复替换是否幂等、删除不存在文件、未解析 include 保留、删除目标后 raw include 行如何变化、查询排序、Close 后行为；再用表驱动 + 随机操作序列对内存参考模型做对照。SQLite 组件测试重点补 per-connection pragma、事务回滚、query plan、WAL/损坏/迁移、参数上限。

---

## 1. 证据与测试/评估架构总结

### 1.1 gortex（Go，Apache-2.0，`6f772161534d`）

#### 1.1.1 评估方法：三条轴 + 任务集 + 负结果强制

- `docs/04-evaluation/methodology.md`：
  - 5 类任务：架构解释、重构安全、bug 定位、影响分析、契约提取；每类 3 个，共 15 个任务；
  - 同一任务集跑 3 个 agent/model × WITH/WITHOUT 两种模式；WITH 还跑“默认 prompt”和“去掉工具引导语的 ablation prompt”，专门检查收益是否只来自 prompt；
  - judge 用 (a) helped / (b) no difference / (c) hurt 三分类；**发布时必须报告 (c) 的数量**，负结果不可隐藏；
  - 每任务有 token/wall-clock 预算，超预算记“无答案”而不是 (c)；成本单独报告；
  - 明确不测 NDCG/recall（由 `bench/baselines/` 测）和系统性能（由 `bench/perf/` 测），三条轴分开。
- `docs/04-evaluation/task-set.md`：
  - 15 个种子任务都带人类专家预先写好的 canonical answer；
  -  curation rules：先写标准答案再看 agent 输出；一个任务只问一个主题；标准答案必须能用工具手工复现；优先真实用户会话中的 prompt。
- `eval/` Python harness 与其自测：
  - `eval/tests/test_smoke.py`：对 bridge 脚本做 `bash -n`、prompt 模板渲染、config 发现、二进制 `--help` 退出码（二进制不存在时 skip）；
  - `eval/tests/test_results_properties.py` 等：用 Hypothesis 对结果完整性、序列化、聚合做属性测试；
  - 说明“评估框架本身也要有测试”，且外部依赖缺失时 skip 而不是静默通过。

#### 1.1.2 CI 分层、deep 测试与选择器

- `docs/ci-testing.md`：
  - PR 默认按 import 图选择受影响包：从改动生产包反向找传递消费者；测试文件的 import 也算消费者；test-only 改动选择所属包但不当作库改动；源码审计类测试（如 `internal/graph` 的 `TestSchemaParityAudit`）是“终止型读者”，不会继续向上传播；
  - 删除/重命名、非 Go 文件、fixture、embed、生成文件、未知所有权、缺少比较 revision 等一律回退全量；
  - 支持 `ci:full` 标签、`CI_FULL_TESTS=true`、`ci:macos` 标签；文档-only 与 bench-only 有严格准入和结果门禁；
  - **deep 运行**：nightly、手动、`ci:full` 才跑 deep-only 工作（macOS `indexer-race`、`bench/` 下 harness）；deep 运行设置 `GORTEX_TEST_DEEP=1`；普通运行/本地默认缩小工作量但保留同一不变量；
  - `internal/testenv/deep.go::Deep` 严格解析布尔值，拼写错误直接 `Fatalf`，避免静默跑缩小版；
  - 测试分片：`internal/indexer`/`internal/mcp` 因编译峰值 5.6 GB 拆文件分片（每片 4.4/4.6 GB），用 build tag 控制；按 `internal/citest/durations.json` 的实测时长做分片均衡；每片日志打印计划时长；
  - 失败重跑规则：无 race/panic/crash/timeout 的批次可重跑一次；能定位到具体失败测试则单独重跑；单独通过报告为 flaky；race/panic/crash/timeout 永不重跑；`rest` 分区失败包单独重跑；
  - 缓存策略：PR 只恢复不保存，只有 main push/nightly 保存，避免 PR 污染缓存；
  - `go run ./scripts/ci-test --check-workflow .github/workflows/ci.yml` 检查每个 target 恰好覆盖每个测试组一次；
  - 选择器/分区器本身在 `internal/citest` 与 `scripts/ci-result` 中有测试：用隔离 Git/Go 模块构造反向 import、test-only/race/platform import、本地 replacement、新增/删除/重命名、fallback、override、陈旧 manifest；fixture 会真实跑分区 runner 对比 full/affected 模式实际执行的测试；
  - 专门提醒“import 图之外的读者”：模块根查找、树遍历、glob、父目录相对读取、源码解析；这类测试要么纳入选择，要么用失败 fixture 暴露漏选。
- `internal/indexer/builder_property_shared_test.go`：
  - 默认 3 个 seed，deep 12 个，`GORTEX_BUILDER_PROPERTY_SEEDS` 可覆盖；额外 seed 6 保证普通运行也覆盖“移除依赖”路径；
  - 性质是差分：稀疏增量 builder 与 flat index 在相同配置下结果一致；明确关闭 clone 检测并声明限制，避免性质测到别的 pass；
  - 这是“增量 vs fresh”在索引构建层的直接应用。
- `internal/indexer/shutdown_cancellation_test.go`：
  - 默认 10 个、deep 50 个真实 Git checkout 的 coordinator，构造时间排除，要求 3 秒内全部 join；
  - 断言关闭后 `Running()` 为 false、不能再打开 admission；
  - 明确不用假 timer/假 done channel 代替真实 actor。
- `internal/citest` 测试文件：`deep_tier_test.go`、`durations_test.go`、`documentation_test.go`、`macos_test.go`、`benchmark_test.go`、`policy_test.go`、`rest_cli_bench_partition_test.go`；对应地，CI 策略本身被测试固定。

#### 1.1.3 benchmark、预算与内存

- `bench/index-perf/index_perf_test.go`（`TestColdIndexNoWallClockRegression`）：
  - 通过真实 `indexer.New` / `Index` 冷索引固定 fixture，记录 wall-clock、`TotalAlloc`、`GCCPUFraction`、`NumGC`、`PauseTotalNs`、files/nodes/edges；
  - 默认 16 次取最小值（最小值比均值稳定，抖动只会加时间）；超过提交 baseline 15% 才失败；
  - 环境变量门控：`GORTEX_BENCH_INDEX_GATE=1` 才启用，`..._UPDATE_BASELINE=1` 显式更新，`..._FIXTURE`/`..._RUNS` 可调；
  - `-race` 下只打印不判定；baseline JSON 记录 Go 版本、GOOS/GOARCH；
  - 防“空基准”：files/nodes 为 0 直接失败；每次 run 的 graph counts 必须一致。
- `bench/perf/runner.go`：
  - 每个 repo 用真实 SQLite store 做冷索引，记录 LoC/files/nodes/edges、cold-index、search p50/p95（50 条 `bench/perf/queries.json` 混合标识符/自然语言查询）、impact p50/p95/p99、touch 5 个文件后的增量重索引、DB 大小（含 WAL）、`RSSBytes`；
  - 预算 flag：impact p95 默认 1.0ms、search p95 默认 50ms、cold-index 默认关闭；`-strict` 在 CI 中任一违规退出 1；
  - **反例**：`residentBytes()` 的实现是强制 GC 后读 `runtime.MemStats.HeapAlloc`，不是 OS RSS；字段名与注释也承认“true OS RSS adds fixed Go runtime overhead”。lwclangd 必须分开报告。
- `bench/perf/main_test.go` 与 `bench/baselines/main_test.go`：
  - 对 repo spec 解析、query 文件加载（缺失/非法 JSON）、nearest-rank 百分位、NDCG@10 数学（完美排序/错序/全 miss）、adapter 注册顺序做单元测试；
  - 说明 benchmark harness 的数学与配置解析也属于测试范围。
- `bench/baselines/`：
  - `queries.json` + `groundtruth.json`（每 query 期望文件路径列表），NDCG@10；对 adapter 失败 query 从均值中跳过但保留明细；
  - `README.md` 说明新增 adapter 必须注册到统一列表，smoke 只检查 wiring。
- `bench/fixtures/retrieval.yaml`：
  - 手工维护的 gold labels；tier 分 exact / concept / multi_hop；
  - 任何 expected ID 出现在 top-K 即算命中（any-hit recall）；strict 默认，judged 模式用 LLM judge 复核 miss 但只算 R@20，且缓存 verdict；
  - 按 tier 展示弱点，避免一个总均值掩盖某类查询全面失败。
- `bench/check-budgets/`：
  - `README.md`：885 条策略（733 block、148 guard、4 deferred），38 条 PR smoke；至少 3 次重复；取重复中位数而不是 pooled percentile；硬上限/安全计数每次重复都检查；缺失/null/单位不符/缺少 censor 计数/不完整报告/不可比测量都显式失败；host class 与观测机器绑定；smoke 中 p95 还要求不比 main 差 20% 以上；smoke 初始 report-only（明确“readiness 不是 acceptance”）；
  - `specs.go`：指标名与场景名是闭表，未知字段拒绝；`check.go::assess` 实现 block/guard/deferred、median-of-repeats、every-repeat 检查；`measure.go::quantile`/`readP95` 从原始 attempts 计算；`microbench.go` 用同一 fixture、同 revision 对 main/candidate 跑 Go benchmark 并用 benchstat 比较，fixture 变更直接拒绝；`history.go` 回放 nightly 产物；
  - `check_test.go`/`budgets_test.go`/`history_test.go`/`microbench_test.go` 覆盖：block/median、guard 噪声与命名 allowance、硬上限不能隐藏单次坏 run、缺失/错单位失败、stop20 不能用 3 次零替代、fixture 运行中被改拒绝、历史重放拒绝不同表。
- `internal/indexer/bench_lowmem_test.go`：
  - `BenchmarkIndex_Self_Memory` 在计时外强制 GC、计时内索引、结束后再 GC，`ReportMetric` 输出 `heap-bytes`/`files`/`nodes`/`edges`；
  - 另有增量与单文件基准；面向低资源设备（RPi）的显式内存基准。
- `Makefile::test`：
  - `go test -trimpath -race -gcflags=modernc.org/sqlite/lib=-race=false -gcflags=modernc.org/libc/...=-race=false $(PKGS)`；
  - 这是纯 Go SQLite 在 `-race` 下的实用折中：对生成库关闭 race 插桩以控制耗时，但保留业务代码的 race 检查（是否适合 lwclangd 需实测，且不能掩盖我们代码的竞态）。

#### 1.1.4 架构/模式审计与 fixture

- `internal/graph/parity_audit_test.go::TestSchemaParityAudit`：
  - 解析仓库内全部 Go 源码（含测试），断言每个声明的 `NodeKind`/`EdgeKind` 常量至少在声明文件之外被引用一次；
  - 允许显式 `reservedKinds` allowlist，且每条必须写原因；
  - 失败信息指出孤儿常量与声明位置，把“schema 声明了但没人发射”变成 CI 失败；
  - 对应 lwclangd 的 `UnknownWhy`/`CaveatCode`/`Fidelity`/`Completeness` 等封闭枚举与 schema 字段。
- `internal/fixtures/scanner.go`：
  - 按路径段识别 `testdata/`、`bench/fixtures/`、`__fixtures__/`，测试覆盖 POSIX/Windows 分隔符与保留调用方路径拼写；
  - 思路可借：fixture 分类应只依赖路径规则且可表驱动测试，但 gortex 的图节点产物本身不适用于 lwclangd。

#### 1.1.5 SQLite/存储组件测试（可借鉴的具体用例）

`internal/graph/store_sqlite` 下的测试提供了很多真实 bug 类：

- `TestLargeAddBatchRollbackRemovesEarlierSuccessfulChunks`、`TestAddBatchLaterChunkEncodingFailureRollsBackEarlierChunks`、`TestCheckedBatchContextRollsBackEarlierChunksAndBuiltinAdmission`：批量写入跨多个 chunk 时，后续失败要回滚前面已写 chunk；
- `TestAddBatchUsesBoundedMultiRowStatements`、`TestAddBatchUsesRuntimeVariableLimitWithBoundedStatements`、`TestAddBatchAutomaticallyFallsBackToWriterVariableLimit`：批量语句有参数上限，不能假设一个固定常量；
- `TestAnalysisGenerationQueryPlansUseBoundedIndexes`、`TestOpenDropsRedundantAnalysisProcessStepIndex`：用 `EXPLAIN QUERY PLAN` 断言热点查询走索引，并删除冗余索引；
- `TestAnalysisGenerationV4MigrationPreservesGraphAndDropsProvisionalCache`、`TestAnalysisGenerationCorruptionClearsActivePointer`、`TestAnalysisGenerationReopenMarksBuildingStale`：迁移保留正式数据、清理派生缓存；损坏时清指针；重开时把“构建中”标为陈旧；
- `TestCheckpointWALPoolWaitHonorsContext`、`TestAnalysisReadersDoNotTakeWriteMu`、`TestAnalysisPagedReads...`：WAL checkpoint 等待可取消；读路径不拿写锁；长读事务会 pin WAL；
- `TestAnalysisGenerationActivationMutationRaceNeverPublishesStale`：写入与发布交错时不能把旧结果标成新代；
- `TestAnalysisGenerationForeignKeysEnabledOnPoolAndNoLiveNodeFK`：外键 pragma 必须在连接池每个连接上生效，且没有悬空外键。

这些用例的共同点是：**断言的是可观察行为（回滚、锁、query plan、代际、损坏恢复），不是 SQL 文本**。

---

### 1.2 cpp_ls（Rust，MIT，`7b95635ae8c0`）

#### 1.2.1 延迟/锁预算（`crates/cpp_ls/tests/suite/latency.rs`）

- 模块注释直接给出动机：用户报“输入 `s` 补全很久”，实测前四次 1623/1049/2552/685ms；基准只说明某机器某天，**边界**才能把“应该快”变成可失败的断言；数值故意宽松（目标是 1 秒级，不是 20ms），因为抓到的回归在 700ms–5.8s 之间。
- 常量与分工：
  - `UPDATE_BUDGET = 1000ms`：后台更新持有分析锁的时间；
  - `COMPLETION_BUDGET = 2500ms`：索引仍在填充时一次补全的总时间；
  - `STEADY_BUDGET = 50ms`：索引稳定后补全时间；`STEADY_FROM = 9`，前 9 次不计入稳态；
  - 测试分别断言“总延迟”和服务器自报的 `AnalysisState::worst_write_hold`：锁持有久 → 调锁；锁持有短但请求慢 → 查查询自身工作；二者失败含义不同。
- 运行条件：
  - `not_the_product()` 在 debug 构建直接跳过并打印“请用 --release”，因为 debug 数字比 release 慢 10–50 倍，按 release 选的预算在 debug 下必然误报；
  - `CPPLS_LATENCY_STRICT=1` 时才断言“超过稳态预算的尝试个数”，因为 workspace 并行跑测试时该计数是噪声；两个关于代码的断言（填充期预算、稳态中位数）始终运行；
  - 所有样本都打印（包括通过的），因为“前四次 1.6s 降到 40ms”这种形状变化才是修复的证明，只看失败列表看不出来。
- 大增量编辑用例：打开大文件（1000 个全局变量）和小文件；对大文件做 20 次增量编辑，同时请求无关小文件补全，断言 p95 < 500ms；同文件补全 p95 < 1000ms；诊断 p95 < 3s；同时断言结果仍正确（补全包含 `member`）。
- 另一个测试等到服务器报告 worst write hold 后再断言 ≤ UPDATE_BUDGET，确保测的是整个索引 pass 的最坏持有，而不是某个切片。

#### 1.2.2 watcher 风暴、progress、idle（真实二进制 stdio）

- `crates/cpp_ls/tests/suite/watch_rescan.rs::a_watcher_storm_reconciles_instead_of_reloading`：
  - 默认 120 个文件，`CPPLS_WATCH_STORM_FILES=3000` 模拟 kernel 级目录；写 `compile_commands.json` 让索引来自 DB 列表；
  - 等日志出现“the workspace is indexed”再开始风暴；
  - 风暴 = 6 轮（超过 2 秒窗口，保证“reconcile 运行期间到达的事件会 arm 下一次而不是丢失”）：重写全部文件、每轮新增 20 个生成文件、删除 20 个文件；
  - 4 秒后发真实 `textDocument/diagnostic` 请求；
  - 断言日志没有 “reloading the workspace”，有 “asking the disk what moved”/“reconciled with the disk”，且响应是 result 不是 error；
  - 测的是契约“storm → reconcile，不是全量 reload”，不是事件条数。
- `crates/cpp_ls/tests/suite/progress.rs::a_workspace_load_ends_its_progress_bar`：
  - 真实二进制 stdio；客户端必须回应服务器发来的 `workspace/configuration`、`window/workDoneProgress/create`、`client/registerCapability`，否则测到的是“服务器卡在等回复”；
  - 断言 `$/progress` 的 `begin > 0` 且 `begin == end`；
  - 单独起线程 drain stderr，避免 stderr 管道满导致服务器阻塞；最后 `kill + wait` 回收子进程，避免僵尸进程。
- `crates/cpp_ls/tests/suite/idle.rs::an_idle_session_sends_the_client_nothing`：
  - 客户端只声明会让测试“有内容可发”的 refresh 能力（否则静默什么也证明不了）；
  - 等稳定：`textDocument/diagnostic` 有回答且服务器 quiet；
  - 监听 5 秒空闲窗口，断言没有 `refresh`/`publishDiagnostics`/`progress`；
  - 一次编辑后最多 3 条 refresh 请求（`EDIT_BUDGET`），且包含 `workspace/diagnostic/refresh`；再 pull 一次诊断不应触发新的 refresh（防止 pull/refresh 循环）。

#### 1.2.3 源码级架构约束与测试组织

- `crates/cpp_ls/tests/suite/global_allocator.rs`：
  - 读 `src/bin/cpp_ls.rs` 源码断言二进制直接安装 `MiMalloc`，不包 `Counting` 包装；
  - 遍历所有 shipped crate 的 `src/`，断言没有 `impl GlobalAlloc`（测试内允许，因为测量分配只能用计数 allocator）。
- `crates/cpp_code_analysis/tests/suite/no_global_state.rs`：
  - 源码扫描 `thread_local!` 必须为零；
  - `static OnceLock<Mutex/RwLock>` 只允许出现在 `ALLOWED` 列表，且每条写理由（walk census、fuzzy、cache_db 的跨 session 写者）；
  - 新进程级缓存会让测试失败，直到删除或带理由加入 allowlist。
- `crates/cpp_ls/tests/suite/common.rs::a_temp_directory`：进程 ID + 原子计数器，解决并行测试共享 `cppls-<name>` 目录导致的互相 `remove_dir_all`；注释记录了四个 suite 在全量并行下各失败一次的真实 flake。
- `crates/cpp_ls/tests/suite.rs`：把 `tests/suite/` 下所有模块合并为一个测试 target；原因是 142 个测试二进制每个链接约 2 秒（294 秒）而测试本身只跑 4.85 秒。Go 的测试二进制按包生成，不能直接照搬，但“先测链接/启动成本再决定拆不拆”的思路适用。
- `crates/cpp_ls/tests/suite/implementation_declaration.rs`：以 bug 命名并固定语义——definition 是事实标记，不是根据文本猜 `}`；C 头文件声明能跳到 `.c` 实现，C++ 类内声明能跳到 out-of-line 定义，没有定义时返回空而不是声明自身。

#### 1.2.4 库、header context、compile_commands

- `crates/cpp_code_analysis/tests/suite/library_config.rs`：
  - `a_library_is_read_through_its_headers_and_named_by_the_diagnostic`：外部 `[[library]]` 默认 `headers_only=true`，头文件进索引、`.cpp` 不进；`depends` 让库 include 目录进入目标文件搜索路径；缺 include 的诊断点名库头文件；补上 include 后诊断消失；
  - `headers_only_false_also_reads_the_libraries_implementation_files`：显式关闭后才索引实现文件。
- `crates/cpp_code_analysis/tests/suite/header_context.rs`：
  - 内存文件 + `-I` 配置；头文件被某 TU include 时，该 TU 的宏解锁的声明对该 TU 可见，对不 include 的文件不可见；
  - `header_context_sites` 返回所有 includer（resolved 的排前，带 include 行号）；`header_context_of` 取最浅根、路径最小；
  - 用户选择/清除 header context；**重复设置同一个 context 也要重新排队读取**（第一次 cook 可能发生在 includer 索引前）；
  - source 文件没有 context 可选；sibling `.h/.cpp` 即使没有 `#include` 也算 site；模块接口/文本文件不算；
  - 注意测试隔离：多个 fixture 共用 `/p`，持久化的 `/p/.cppls/header_context.json` 会在测试间泄漏，所以每个测试开头显式删除。
- `crates/cpp_code_analysis/tests/suite/discovery.rs`：
  - CMake 风格 `compile_commands.json`（正斜杠、build 目录、绝对源路径）被发现，且被 DB 命名的文件才“在 DB 中”；
  - 真实项目 fixture 不存在时直接 return（不 skip 整个测试，也不失败）；
  - Windows `\\?\` verbatim 路径与普通拼写视为同一文件；
  - root 原样与 canonicalize 后都能识别 DB 成员。
- `crates/cpp_code_analysis/tests/suite/file.rs`：
  - 词法 token 列表与语法树对注释的看法一致；token 必须无缝覆盖整个文件；
  - 范围查询遇到部分重叠 token 时排除而不是裁剪（裁剪会破坏 token 文本与范围的一致性）；
  - `token_at` 越过 EOF 返回 `None`；行范围包含换行；最后一行无换行仍是行；
  - 宏展开使用“该区域当时生效的宏表”，不是文件最终宏表（同名宏定义两次的场景）。

#### 1.2.5 e2e 握手与轮询

- `crates/cpp_ls/tests/suite/handshake/support.rs`：
  - `ask_until`/`ask_until_it` 带 deadline 轮询直到回答“非 null 且满足条件”；注释明确：懒索引下 `references` 在索引未完成时返回 null 是“不声称部分结果”，轮询是行为的一部分而非测试脚手架；
  - `wait_for` 收集并回答服务器发来的请求（`workspace/*/refresh` 等），否则服务器会卡住；
  - 捕获服务器日志（`--log-level`/`--log-path` 可控）并在失败时打印；URI 由测试自己计算，不复用服务器 util，避免与服务器同一个 bug 互相印证；
  - `position_of` 用 needle 计算“needle 之后”的行列，避免手写位置漂移；请求超时 120 秒，标准库闭包类测试 180 秒；
  - 可选 `refuse_registrations` 模拟“声明能力但拒绝注册”的客户端错误路径。
- `crates/cpp_ls/tests/suite/handshake/navigation.rs`：
  - 打开后第一次请求 `documentLink`/`typeDefinition` 就能解析刚 include 的头文件；
  - macro 可在所有使用处重命名，普通名字重命名被拒绝（返回 null），并说明原因（需要每个候选文件的 scope，代价高且不能“重命名一半”）。

#### 1.2.6 CI

- `.github/workflows/test.yml`：`cargo test --release --workspace --all-features`；clippy `-D warnings`；项目自定义 lint 脚本及其自身测试；typos；pre-commit。
- 标准库闭包类测试用 `#[ignore]` 并注明“release 下单独跑”，因为 debug 下要读 `<utility>`/`<vector>` 分钟级；与 `latency.rs` 的 debug skip 一致：**慢/依赖优化级别的测试不混入日常运行**。

---

### 1.3 norn（Rust，Apache-2.0，`d10faa920fcd`）

#### 1.3.1 真实二进制 LSP 与轮询

- `crates/si-cli/tests/lsp_ready.rs`：
  - 启动 `norn lsp <root> --no-cache`，用 `NORN_RUN_DIR` 隔离锁/运行目录；
  - `a_request_before_the_index_is_ready_does_not_break_one_after`：initialize/initialized 后立刻发 hover（索引可能还没建好）必须应答；然后每 50ms 轮询 `si/status`，直到 `loading == false && symbols > 0`（60 秒 deadline）；再次 hover 必须包含 `add_one`；
  - `an_agents_tool_asked_through_the_editor_waits_for_the_index`：索引未完成时通过 `si/mcp` 发 `tools/call`（`find_callers`），回答要等索引可用且内容正确；通知类消息没有回答（返回 null）。
- `crates/si-cli/tests/lsp_relation.rs`：
  - `a_static_function_s_callees_are_its_own_and_not_another_file_s`：两个文件各有 `static helper`，各自 callees 只指向本文件目标，不串；
  - `callers_the_configuration_leaves_out_are_listed_when_asked_for`：`.vscode/c_cpp_properties.json` 定义 `DEBUG=1`；默认 `si/relation` callers 只返回当前配置编译的分支；请求 `excluded: true` 时额外返回被 `#ifdef FEATURE_X` 排除的调用者，并给出 `excludedBy` 的行号与条件文本。
- `crates/si-cli/tests/live_callers.rs`：
  - `norn live` 的 JSONL 协议；首行 `{"ready":true}`；
  - 同名函数/宏多副本时 callers 去重；`count` 是总数，`limit` 截断 `results` 但 `count` 不变，`truncated: true`；未截断时不出现 `truncated`；截断结果等于完整结果的前缀；
  - 这类“总数/截断/去重/稳定前缀”语义可直接用于 lwclangd 的 `workspace/symbol`、`documentSymbol` 以及二期 references/callers。

#### 1.3.2 增量、缓存、session

- `crates/si-core/src/session.rs` 的测试（文件名即用例名）：
  - `a_saved_index_is_read_back_and_only_changes_are_parsed`：第一次 open `loaded=0, extracted=3`；第二次 `loaded=3, extracted=0`；编辑一个文件后 `loaded=3, changed=1, extracted=1`；宏定义变化时用户文件也重抽取（`extracted=2`）；删除/新增文件后 `loaded/removed/added` 计数与 `files()` 正确；再次 open 不重抽取；
  - `a_file_said_to_change_that_did_not_is_not_parsed_again`：模拟 Windows 只读导致的 mtime 变化，内容未变 → `changed=0, extracted=0`；真正改内容才 `changed=1, extracted=1`；
  - `a_file_included_by_name_is_found_again_without_reading_the_sources`：`.def` 文件按名字 include，缓存重开后仍能找到，不需要重读所有源；
  - `files_come_and_go`：先有调用 `b()` 但无定义；新增 `b.c` 后 `added=1` 且调用解析到 `b`；删除后 `removed=1` 且符号消失；
  - `a_loop_macro_does_not_lose_the_functions_after_it`：循环宏之后的函数定义不丢；通过宏的调用者也能找到；
  - `a_macro_is_only_seen_where_its_definition_can_be_read`：不同目录下同名宏/函数只在对应编译单元可见，不串；
  - `a_header_its_readers_decide_otherwise_now_is_read_again`、`a_header_a_source_decides_otherwise_now_is_read_again`：头文件读者配置变化时重读头文件；
  - `an_edit_that_only_moves_directives_is_indexed_as_from_nothing`：只移动指令的编辑，条件/行号平移后的结果要正确；
  - 另有大量 `#if`/Kconfig/编译单元分支的语义用例。
- `crates/si-core/src/store.rs`：
  - `Stamp = (size, mtime_ns)`；stamp 相同先信，不同再比内容哈希；`FORMAT` 常量随 facts 布局递增，旧缓存直接不读；每文件一个小文件，路径用相对路径哈希前缀分目录；`Manifest` 保存版本、文件集、verdicts/readings/keys；graph 与 `link::Last` 一起落盘，重启只解析变化文件。
- `crates/si-core/src/sqlite.rs`：
  - 实现 `Flavor::Naive` 与 `Flavor::Tuned` 两套 schema 作为 CSR store 的对照：Naive 文本列 + 插入时维护索引；Tuned 名字 intern、`WITHOUT ROWID` 边表、批量加载后再建二级索引、只读连接 + prepared statement cache 16；
  - 这是“先用基准对比 schema，再决定是否优化”的可借鉴做法（lwclangd 不切存储，但可用来验证 D53 schema/索引选择）。

#### 1.3.3 构建配置与条件求值

- `crates/si-core/src/builds.rs` 测试：
  - `a_makefile_says_what_it_defines_outright`：只提取显式 `-D`/`-U`，忽略注释、`ifdef` 里的条件赋值、未展开变量；`rules.mk` 没有显式配置时返回空；
  - `a_cmake_file_says_what_it_defines_outright`：`add_definitions`/`add_compile_definitions`/`target_compile_definitions`，支持跨行与注释；
  - `an_ide_project_gives_its_configurations`：Keil `.uvprojx`、IAR `.ewp`、VS `.vcxproj`、PlatformIO `platformio.ini`、`compile_flags.txt` 各自解析出配置名与 defines；多 target 保留多个配置。
- `crates/si-core/src/cond.rs` 测试：
  - `a_condition_is_worked_out_as_c99_has_it`：C99 6.10.1 的整数常量（十进制/八进制/十六进制/二进制、后缀、字符常量）、无符号转换、运算符优先级、短路、除零/移位越界/有符号溢出 → `Unknown`；`0 && UNKNOWN` 为 False、`1 || 1/0` 为 True 等；
  - Kconfig/autoconf 风格输入（`CONFIG_SMP=y`、`# CONFIG_DEBUG is not set`、`#define`/`#undef`、`assume_undefined` 前缀）进入 `Conditions`。
- `crates/si-core/src/kbuild.rs` 测试：
  - `what_the_makefiles_build_and_what_not`：从 `Makefile` 的 `obj-y`/`obj-$(CONFIG_*)`/`libs-y` 与配置值推导未构建文件；
  - `a_path_is_made_plain`：路径归一化与 `..` 越界返回 None。
- `crates/si-core/src/mask.rs` 测试（节选）：
  - 透明宏链、blanking 保持偏移并报告引用、`#define` 记录 body 引用、只在 grammar 拒绝的位置隐藏指令、跳过未编译分支、文件自身 define 影响下方条件、跨文件可见的 define、无参数函数宏只是名字、续行字符串、零列预处理行等。
- `crates/si-core/src/progress.rs`：进程级 `AtomicU8`/`AtomicUsize` 的 phase/done/total。lwclangd 禁止包级可变状态（D42），不能照搬；只借“status 暴露 phase/done/total”的接口形状。

---

### 1.4 既有笔记中与 T4 相关的结论

- `D1-index-typeinfer.md`：
  - §1.4.2 给出“何时切自定义列式索引”的决策门（查询 p95、冷启动、索引体积/写入放大、modernc CPU/Windows WAL、mmap/共享需求）；切换前必须用 `index.Store` 契约固定语义；
  - §3.2 给出事实身份键 `(content_hash, lang, extract_version, flags_hash)`、事件→动作表、raw include + resolution 反查、`include` 闭包不写库、按 generation 失效的有界缓存；
  - §5.1 给出 schema 修正（names intern、`type_blob`、`includes.raw_norm/tail_key/angled/resolution`、`scopes` 只持久化文件级、`files` 增加 hash/flags/extract 版本、每文件单事务）；
  - §7 Phase 0/1/2 与 Reject 清单（不常驻全量快照、不做 delta 第二套持久化、不无界缓存）。
- `B2-cppls.md`：
  - §5.5 `MemoryReport`：分表 entries/bytes、计数方法说明、重叠减法、进程 RSS 并列、预算与淘汰保护规则；明确不要照搬 256MB cooked budget（与 200MB 目标冲突）；
  - §6.3 拒绝完整 cook/render、模板/重载排名、进程级 `OnceLock` 静态缓存；
  - §7 给出 `internal/index` 的 `SummaryKey`、`StoreStats`、`includes` 派生 reverse map、`TypeMemo` 上限等落点。
- `B1-norn.md`：
  - §3.2 stamp + hash、§3.3 `Update` 判定链与统计字段、§3.4 `link::Last` 摘要（二期）、§5.1 建议的 `FileFacts` 字段；明确不照搬常驻 facts/Graph 与全局 `names.rs`。
- `D2a-loom-techne-canopy.md`：
  - §4.2 启动扫描“哈希权威、stat 仅快速路径”、事件直接读+哈希、单事务、批量写；
  - §4.3 派生缓存内容寻址 + “先取 epoch 再计算”的缓存写入模式；
  - §4.4 SQLite pragma/索引建议（不建 Loom 式 20+ 索引、用 `EXPLAIN QUERY PLAN` 验证、启动扫描流式读、`LargeFileThreshold` 串行、结果截断记 caveat）；
  - §4.5 明确拒绝 1GiB mmap、64MiB page cache、`temp_store=MEMORY`、NumCPU 读写混合池、全量 resolution 内存重算。
- `E-gotreesitter.md`：
  - §3.1 实测：树内存约源码 40 倍；`Release` 后 RSS 不回落；`Query.ExecuteNode` 物化约 3MB，流式 `Exec`+`NextMatch` 约 1.2MB；C++ grammar 表 10.5MB 懒加载；
  - §3.2 坑：非 strict 提前停止返回空树、`ParseWorkLimits` 破坏增量、树高水位不回落、Parser 非并发安全、增量带旧 ERROR 时 fresh fallback、多编辑顺序应用；
  - §4.4 测试/golden digest 建议（blob SHA 先行、digest 后比、增量 vs fresh、limits/生命周期/并发/fuzz/benchmark）。

---

## 2. 采纳 / 借鉴 / 拒绝表

| 来源 | 做法/测试思路 | 裁定 | 理由与 lwclangd 落点 |
|---|---|---|---|
| gortex `docs/04-evaluation/methodology.md` | 三轴分离（检索/agent/系统性能） | 【采纳】 | 一期只做检索质量 + 系统性能；agent 评测拒绝 |
| gortex `task-set.md` | 任务集先写 canonical answer、一题一主题、真实 prompt、可用工具复现 | 【采纳】 | 语料任务集 curation 规则直接采用 |
| gortex methodology | 负结果强制报告、(a)/(b)/(c) 分类、prompt ablation | 【拒绝（agent 层）】 | 无 LLM agent 工具面；只借“负结果/错误命中必须报告”到语料指标 |
| gortex `bench/fixtures/retrieval.yaml` | tier 化 gold labels、any-hit top-K、strict/judged | 【借鉴】 | 采用 tier + any-hit top-K；不引入 LLM judge，改用人工/clangd oracle |
| gortex `bench/baselines` | NDCG@10、groundtruth、adapter 注册自测 | 【借鉴】 | 数学/解析做单元测试；指标改为 top-1/top-k/unknown/错误命中 |
| gortex `eval/tests` | 评估框架自身的 smoke + property 测试；缺二进制 skip | 【采纳】 | 语料/评分/预算解析器都要有自测；缺外部语料 skip 并打印原因 |
| gortex `docs/ci-testing.md` | PR 受影响包选择、manifest、`CI result` 门禁 | 【拒绝（一期）】 | 包数少、全量测试便宜；等 CI >10 分钟或包数显著增长再引入 |
| gortex ci-testing | 选择器必须把“源码审计类测试”当终止型读者 | 【借鉴】 | 若未来做选择器，`archtest`/schema audit 不能漏选；用失败 fixture 验证 |
| gortex ci-testing | deep 运行 + `GORTEX_TEST_DEEP` 严格布尔 + 缩放工作量不缩放断言 | 【采纳】 | 改为 `LWCLANGD_TEST_DEEP`；见 §3.6 |
| gortex ci-testing | 按实测时长分片、文件分片、duration 表 | 【拒绝（当前）】 | 规模不匹配；先记录测试耗时，确实超预算再拆 |
| gortex ci-testing | 失败重跑规则、隔离重跑、flaky 报告、race/panic/timeout 不重跑 | 【借鉴】 | 只对非 race/panic/timeout 重跑；报告 flaky 标题 |
| gortex ci-testing | 缓存 PR 只恢复不保存、受信任分支保存 | 【借鉴】 | 低成本防污染；Go build/module cache 按 OS/arch/Go 版本/go.sum 分 key |
| gortex ci-testing | 文档-only/bench-only 跳过产品 job | 【拒绝】 | 复杂度高、收益小；lwclangd 保持简单路径过滤即可 |
| gortex `bench/check-budgets` | 重复 3 次、取重复中位数、硬上限/安全计数每次重复检查、缺失指标失败、闭表、host class、report-only→acceptance | 【借鉴】 | 用 10–20 行小表 + 3 次重复；不建 885 行策略/多 host 矩阵 |
| gortex `bench/check-budgets` | 885 行预算、38 条 smoke、多 agent load、benchstat 双构建、history 回放 | 【拒绝】 | 一期无 daemon/MCP/多 agent；保留设计记录 |
| gortex `bench/index-perf` | 环境门控 cold-index、min-of-N、baseline 含 Go/OS/arch、15% 容差、race skip、no-op guard、计数一致 | 【采纳】 | 落 `bench/index-perf` 或 `internal/bench`；见 §3.5 |
| gortex `bench/perf` | 真实 SQLite 冷索引、query p50/p95、增量、DB 大小、budget flag | 【采纳（结构）】 | 本地/外部语料路径，不默认 clone 网络仓库 |
| gortex `bench/perf/runner.go::residentBytes` | 用 HeapAlloc 充当 RSS | 【拒绝】 | 必须分别测 HeapAlloc 与 OS RSS（Linux `/proc`，Windows `GetProcessMemoryInfo`） |
| gortex `internal/testenv` | 严格解析 deep 环境变量 | 【采纳】 | 拼写错误直接失败，避免静默缩小 |
| gortex `builder_property_shared_test.go` | 增量 vs flat 的差分性质测试、seed 3→12、额外 seed 覆盖移除路径 | 【采纳】 | indexer/Store 差分/模型测试；见 §3.3 |
| gortex `shutdown_cancellation_test.go` | 多真实 actor、构造时间排除、3 秒 join 预算、关闭后不可重开 | 【借鉴】 | workspace/indexer 关闭/取消测试用真实组件；不引入假 timer |
| gortex `internal/graph/store_sqlite` | 回滚、参数上限、query plan、WAL 取消、读者不拿写锁、迁移/损坏/重开 | 【采纳】 | 见 §3.2 的具体用例 |
| gortex `TestSchemaParityAudit` | 声明枚举/常量必须在声明文件外被引用，allowlist 带理由 | 【采纳】 | 用于 `UnknownWhy`/`CaveatCode`/`Fidelity`/`Completeness`、schema 表/查询字段 |
| gortex `internal/fixtures/scanner.go` | 路径规则 fixture 分类 | 【拒绝（产物）】 | lwclangd 不需要图节点；只借“路径规则表驱动测试” |
| gortex `Makefile::test` | `-race` 下对 modernc sqlite 生成库关闭 race 插桩 | 【借鉴】 | 先实测；若采用，必须确认业务代码仍被 race 覆盖，并写清原因 |
| cpp_ls `latency.rs` | 请求总延迟与内部 worst write hold 分开断言；填充期/稳态分预算；release/非 race 才测 | 【采纳】 | 见 §3.3；Go 侧用非 `-race` + 独立 job；暴露内部 hold 指标 |
| cpp_ls `latency.rs` | 打印所有样本（含通过）、`CPPLS_LATENCY_STRICT` 控制易抖计数、大增量编辑 p95 | 【采纳】 | 计时测试报告形状，不只报失败 |
| cpp_ls `watch_rescan.rs` | 风暴 → reconcile 而非 reload；6 轮超过窗口；日志断言 + 仍能应答 | 【采纳】 | 日常 fake watcher 测状态机；nightly 真实 fsnotify smoke 用日志/轮询 |
| cpp_ls `progress.rs` | wire 上 begin==end；回应 server→client 请求；drain stderr；kill+wait | 【采纳】 | 已有 e2e 计划，补这些细节 |
| cpp_ls `idle.rs` | 空闲不发 refresh/diagnostics/progress；一次编辑有界 refresh；pull 不循环 | 【借鉴】 | lwclangd 断言空闲无 progress/无后台工作；e2e 可断言无多余请求 |
| cpp_ls `global_allocator.rs`/`no_global_state.rs` | 源码扫描禁止全局分配器包装/thread_local/进程级缓存，allowlist 带理由 | 【采纳】 | 扩展现有 `archtest`（D42）；加扫描器自测 |
| cpp_ls `common.rs` | 唯一临时目录（pid+原子计数） | 【采纳】 | Go 用 `t.TempDir()`；子进程/跨进程 fixture 用唯一目录并清理 |
| cpp_ls `suite.rs` | 合并测试 target 降低链接成本 | 【参考】 | Go 按包生成二进制，不能直接照搬；先测启动成本 |
| cpp_ls `implementation_declaration.rs` | bug 命名的回归测试；definition 是事实标记 | 【采纳】 | 已列在 TEST_STRATEGY §4.3；补“C 头→.c、C++ 类内→out-of-line、无定义返回空” |
| cpp_ls `library_config.rs` | headers_only 默认/关闭、depends include 路径、诊断点名头文件 | 【采纳】 | workspace/config 组件测试；见 §3.3 |
| cpp_ls `header_context.rs` | sites/最浅根/选择/清除/重复设置重读/sibling/source 无 context/持久化隔离 | 【采纳】 | 见 §3.3；注意测试间清理持久化状态 |
| cpp_ls `discovery.rs` | CMake 正斜杠 DB、真实项目缺失时 return、verbatim `\\?\` 路径 | 【采纳】 | config/workspace 跨平台测试；见 §3.3 |
| cpp_ls `file.rs` | token 与树一致、范围不裁剪、EOF None、宏按区域生效 | 【借鉴】 | `internal/text`/`extract` 的边界用例（部分已在 TEST_STRATEGY） |
| cpp_ls `handshake/support.rs` | `ask_until` 带 deadline 轮询；null 表示“尚无权威结果”；独立计算 URI/位置；日志捕获 | 【采纳】 | 见 §3.3/§3.6；lwclangd e2e 需要状态轮询 |
| cpp_ls `handshake/navigation.rs` | 首次请求即可解析刚 include 的头；macro rename vs ordinary rename 拒绝 | 【借鉴】 | 首次请求可用性作为 e2e 用例；rename 超一期范围 |
| cpp_ls CI | release 跑全量、`#[ignore]` 慢测试单独跑 | 【借鉴】 | Go 无 debug/release 测试 profile；用非 race、独立 job、env gate 区分 |
| norn `lsp_ready.rs` | 索引未完成请求也应答；`si/status` 轮询 loading/symbols；ready 后答案正确 | 【采纳】 | 需要 lwclangd 的廉价 status 查询；见 §3.3 |
| norn `lsp_relation.rs` | static 作用域不跨文件；被配置排除的 callers 默认隐藏，`excluded` 显式返回并带 `excludedBy` | 【借鉴】 | 一期用 guard/caveat 表达；二期 callers 沿用 excluded 形状 |
| norn `live_callers.rs` | 去重、count 不变、limit/truncated、截断为稳定前缀 | 【借鉴】 | 用于 workspaceSymbol/documentSymbol 截断；二期 references/callers |
| norn `session.rs` | stamp/hash 判定、宏变化重抽取、文件增删、include 反查、reader 配置变化重读 | 【采纳】 | 转成 workspace/indexer 表驱动用例；见 §3.3 |
| norn `builds.rs`/`cond.rs`/`kbuild.rs` | 显式构建配置解析、C99 `#if` 真值表、Kconfig 未构建推导 | 【借鉴】 | 一期 `compile_commands`/defines 用例；构建探测放二期（D49） |
| norn `store.rs` | `FORMAT` 版本不匹配直接不读；stamp+hash | 【采纳】 | 与 D53 `extract_version`/schema 重建一致 |
| norn `sqlite.rs` | Naive/Tuned schema 对照、只读连接、prepared cache | 【借鉴】 | 用于验证 lwclangd schema/索引选择，不切存储 |
| norn `progress.rs` | 进程级原子 phase/done/total | 【拒绝】 | 违反 D42；改为实例级 status |
| norn `setup.rs` | CLI 安装/卸载幂等、保留用户内容、CRLF 识别 | 【参考】 | lwclangd 无 agent setup；若未来 CLI 写配置可借“幂等/保留用户内容” |
| 三家共同 | 真实二进制 stdio e2e、带 deadline 轮询、隔离运行目录/缓存 | 【采纳】 | `--no-cache`/独立 cache dir、kill+wait、drain stderr |
| cpp_ls 完整 cook/render/complete/诊断测试 | 完整 C++ 前端测试规模 | 【拒绝】 | 超出一期范围（D14/D30） |
| gortex agent 评测/MCP/daemon/load/885 行预算 | 大规模 harness | 【拒绝】 | 无对应产品面；只保留设计记录 |

---

## 3. 针对 lwclangd 的具体建议

### 3.1 `index.Store` 契约测试

**先写契约文档，再写套件。** 建议在 `internal/index` 的接口注释中固定以下语义，契约用例逐条对应：

- `ReplaceFile`：单事务写入 files 行 + facts（符号/宏/include/guard/scope）+ hash/flags/generation；成功后 generation 严格递增；失败（含 ctx 取消）不留半文件状态、generation 不变；对同一文件重复调用是幂等的（查询结果一致），是否每次递增 generation 必须明确（建议：每次成功 replace 都递增，内容未变由 indexer 的 hash 快路径跳过，Store 不替调用方判断）。
- `DeleteFile`：存在则级联删除 symbols/macros/guards/scopes 及该文件自己的 include 行，generation 递增；不存在则无错误、不递增；删除目标文件后，其他文件指向它的 include 行保留 raw 字段，`resolved_file_id` 置空、resolution 回到 unresolved（或按 D53 约定），`Includers(oldID)` 不再返回该目标。
- `FileFacts`：文件不存在返回明确错误或空结果（二选一写死）；返回内容不得与 Store 内部共享可变切片（调用方修改返回值不影响后续查询）。
- `SymbolsByName`：按 `(NameSpace, name)` 精确匹配，大小写敏感；排序稳定（建议按 path、start offset、id）；空数据库返回空切片而非错误。
- `Includes`/`Includers`：raw include 行在 unresolved 时仍保留；`tail_key`/`raw_norm` 反查可用；删除目标后 raw 行可再次被解析；排序稳定。
- `Generation`/快照：只增不减；重新打开后保持；读连接拿到快照后写入不干扰其查询。
- `Close`：幂等；关闭后操作返回 `ErrClosed` 而不是 panic；关闭后连接/事务全部释放。
- `Stats`（若暴露）：entries/bytes 与实际行数一致，删除/替换后更新。

**契约套件结构**（放在 `internal/testkit/storetest` 或 `internal/index/storetest`，只被 `_test.go` 引用）：

| 契约点 | 用例 | 断言 |
|---|---|---|
| 文件替换 | 同一文件 replace 两次；空 facts 替换非空 facts | 旧符号/宏/include 不残留；空文件清空旧行；查询结果稳定 |
| 事务原子性 | 注入失败（SQLite 用 `export_test.go` 的测试钩子在 commit 前失败；通用契约用已取消 ctx） | 旧 facts 保留；无半文件状态；generation 不变 |
| 删除级联 | 删除存在/不存在文件；删除后重新打开 Store | 级联清理；幂等；generation 语义正确；raw include 行保留 |
| raw include | quoted/angled/宏 include/未解析 include；删除目标后反查 | `raw_norm`/`tail_key`/`angled`/resolution 保存；`Includers` 变化正确 |
| 名字/命名空间 | ordinary/tag/member 同名；大小写不同；非 ASCII；长名字 | 精确匹配、命名空间隔离；`name_fold` 不参与等值 |
| 类型/作用域 | 含 `type_blob`、qualifiers、文件级 scope 的完整 facts 往返 | 结构化类型与 span 往返一致；局部作用域不持久化 |
| 排序/确定性 | 多文件同名符号、多 include 行 | 每次查询顺序一致，不依赖 map 遍历 |
| 并发/快照 | 单写 + N 读；写提交期间读旧快照；`-race` | 读到完整旧状态或新状态；无竞态 |
| 关闭/错误 | Close 幂等；Close 后各方法 | 返回 `ErrClosed`，不 panic |
| 版本/重建 | schema/extract 版本不匹配（实现特有，放 SQLite 组件测） | 不静默读坏数据 |

**随机序列模型对照**（高价值、成本低）：

- 在 `testkit` 写一个极简内存参考模型（`map[FileID]FileFacts` + 名字/include 派生查询）；
- 用固定 seed 生成随机操作序列：Replace/Delete/FileFacts/SymbolsByName/Includes/Includers/Generation/Close+reopen；
- 每一步对比 Store 与参考模型的逻辑结果（不比较 ID 分配细节，用路径/名字/span 归一）；
- 默认 3 个 seed，deep 12 个（借 gortex `propDefaultSeeds`/`propDeepSeeds` 的缩放方式）；断言不缩放；
- 同一套序列跑 SQLite 与未来自定义索引，确保替换实现语义一致。

**不要**把 SQL 细节写进契约套件；不要在契约里断言内部 `SymbolID` 数值或数据库行号。测试名按契约条款命名，便于失败定位。

### 3.2 SQLite 组件测试

在契约之外，`internal/index/sqlite` 需要覆盖实现特有的 bug 类：

| 主题 | 用例 | 断言 |
|---|---|---|
| schema/版本 | 新建库；旧 `schema_version`/`extract_version`/`grammar_hash`/`query_hash` 不匹配；未来版本 | 旧版本按策略重建/清派生数据；未来版本拒绝并报明确错误；meta 更新 |
| 事务/回滚 | 大 facts 写到一半失败；替换中途 ctx 取消；空 facts 替换 | 前一次数据完整保留；generation 不变；重开后一致 |
| 批量写入 | 多行 INSERT 参数超过 SQLite 上限；分块提交 | 自动降级到单行/更小批；不因参数上限失败；失败跨 chunk 回滚 |
| per-connection pragma | 读池开 2 个连接，逐个查 pragma；写连接查 pragma | 每个连接都满足 `foreign_keys=ON`、`query_only=ON`（读）、`cache_size=-8192`、`mmap_size=0`、`journal_mode=WAL`、`busy_timeout=5000`；不是只设到第一个连接 |
| 读/写并发 | 写事务进行中，读连接查询；读事务持有期间写提交 | 读见旧快照或提交后新快照；读者不阻塞写者；`-race` 无竞态 |
| query plan | 对 `SymbolsByName`、`MembersOf`、`IncludesByTail`、`Includers`、`FileFacts` 做 `EXPLAIN QUERY PLAN`（填充 1 万文件/10 万符号） | 走预期索引，不出现全表 `SCAN`；索引集合与预期一致，删除冗余索引 |
| WAL/checkpoint | 大量 replace/delete 后 checkpoint；读事务 pin WAL 时写者提交；ctx 取消等待 | WAL 大小有界；读事务释放后可 checkpoint；等待可取消 |
| 损坏 | 截断 DB、垃圾头、缺失 WAL、损坏页 | Open 返回错误或走重建路径；不 panic；`PRAGMA integrity_check`/`foreign_key_check` 在正常操作后为空 |
| 迁移 | 若有迁移：旧 schema 正式数据保留、派生缓存丢弃；若只重建：明确验证旧行不残留 | 与 D53 版本策略一致；不静默读坏数据 |
| 名字/路径 | 同名跨文件 intern；大小写不同；非 ASCII；`path_key` 在 Windows 规则下折叠、Linux 原样 | names 去重；符号名不折叠；路径折叠只作用于 path_key（用注入的 path-key 策略测，不依赖 `runtime.GOOS`） |
| 类型 blob | 深嵌套 `Type`、qualifiers、`TUnknown` 原因、签名/参数 | 往返一致；损坏 blob 返回错误而非 panic |
| 统计/体积 | `StoreStats` 行数/字节；DB 文件 + WAL 大小；重复编辑后体积 | 计数准确；体积不随编辑次数线性增长（若 SQLite 页复用/checkpoint 做不到，明确记录并加 VACUUM 策略） |
| 关闭/泄漏 | Close 后连接数归零；重复 Open/Close 循环 | `sql.DB.Stats().OpenConnections == 0`；goroutine 数稳定（nightly，宽松阈值） |

**实现建议**：

- 回滚/失败注入用 `export_test.go` 暴露一个仅测试可见的钩子（例如 commit 前回调返回错误），不要在生产接口加故障参数；
- 大 facts 生成器放 `testkit`，避免每个测试手写几百个符号；
- query plan 测试用固定小规模数据（如 1000 文件/5000 符号）即可，避免 PR 变慢；大规模放 nightly；
- `-race` 下 modernc SQLite 可能很慢：可参考 gortex Makefile 对生成库关闭 race 插桩，但先实测；若采用，在 CI 注释和 TEST_STRATEGY 中写明“只对生成库关闭，业务代码仍覆盖”。

### 3.3 workspace / indexer

**日常确定性测试（fake watcher/clock/pipeline）**：

| 主题 | 用例 | 断言 |
|---|---|---|
| watcher 事件 | create/modify/delete/rename；重复事件；debounce 内多次修改；create+delete 抵消；目录创建/删除 | 最终状态与事件序列一致；pipeline 调用次数符合去重/合并规则；不依赖真实时间 |
| 事件风暴 | 100+ 文件批量写入、新增目录、删除；reconcile 期间再来事件 | 合并为 reconcile；运行中到达的事件会 arm 下一次而非丢失；不触发全量 reload（用 fake pipeline 计数断言） |
| overflow | fake watcher 注入 overflow | 触发 rescan/reconcile；索引仍可查询；进度事件闭合 |
| overlay | didOpen/didChange/didClose/didSave；overlay 优先于磁盘；关闭恢复；保存写回；fuzzy/库扫描忽略 overlay | 查询结果符合 overlay 优先；未保存编辑不影响磁盘 facts；保存后 DB 一致 |
| 快照/generation | 查询拿旧快照时发生写入；generation 递增；旧快照查询不受影响 | 快照隔离；新查询见新 generation；不持有全量符号表（用 MemoryReport/Stats 断言缓存上限） |
| include 反查 | 新增头文件命中 unresolved 的 tail；删除头文件；root/include 配置变化；歧义 tail | 只重解析候选 include 行，不重解析全部文件；歧义保持 unresolved；`resolution` 质量正确 |
| header context | sites 顺序（resolved 优先）、最浅根、选择/清除/重复设置、stale 回退、sibling site、source 无 context | 与 cpp_ls `header_context.rs` 同形；切换 context 清派生缓存；持久化状态在测试间隔离 |
| library root | `headers_only=true` 默认只索引头文件；`headers_only=false` 索引实现；`depends` 把 include 路径给目标；root priority | 与 cpp_ls `library_config.rs` 同形；root 变化只重解析 include 边 |
| 增量判定 | mtime 变内容不变；内容变；宏定义变导致使用者重抽取；文件增删；按名字 include 的 `.def` 文件；仅移动指令的编辑 | 借 norn `session.rs` 用例：解析/抽取次数、Update 计数、最终查询结果正确；内容哈希权威、stat 仅快路径 |
| 配置失效 | defines/std/flags_hash 变；include roots 变；header_language 变；extract/grammar/query 版本变 | 只重抽取受影响范围；include 路径变化只重解析 include 边；语法/query 版本变化全量重建 |
| 取消/关闭 | 取消排队任务；in-flight 任务完成/退出；关闭后不可再入队；关闭等待在途任务 | 无新任务派发；无死锁；关闭后 `Running()` 类状态为 false；`-race` 通过 |
| 进度 | begin/report/end；成功/失败/取消都要 end；无工作不 begin | 事件闭合、计数正确；失败也结束进度 |
| 空闲 | 队列清空后推进 fake clock；无 pipeline 调用/无进度 | 后台不空转；空闲窗口无事件（对应 cpp_ls `idle.rs` 的确定性版本） |
| 大文件/并发上限 | 注入 `LargeFileThreshold` 与 worker 上限；大文件只串行 | 并发解析数不超上限；解析后树立即释放（缓存计数归零） |

**真实 fsnotify smoke（nightly，带超时）**：

- 临时目录 + 少量文件；真实 `fsnotify` 监听；写/建/删/重命名；用 deadline 轮询索引状态（文件数/符号数）直到收敛，不断言精确事件数；
- 覆盖 watcher overflow（如果可触发）与目录新增；断言服务仍能回答查询；
- 子进程/服务测试：kill + wait、drain stderr、回应 server→client 请求、独立 cache/run dir。

**延迟/锁预算（独立 perf job，非 race）**：

- 在 workspace/indexer 暴露内部指标：最坏写锁/事务持有时间、索引填充期查询时间、稳态查询 p95；
- 参考 cpp_ls 拆两层断言：
  - 后台更新持锁/持事务时间 ≤ 宽松预算（例如 1–2 秒，按实测校准）；
  - 索引填充期请求 ≤ 更宽预算（例如 3–5 秒），稳态 p95 ≤ 更严预算（例如 100–200ms，按真实机器校准）；
- 大文件增量编辑时，无关文件查询 p95 不被拖垮；同文件查询允许更高预算；
- 测试打印所有样本（含通过），区分“锁等太久”和“请求自身慢”；
- 仅在非 `-race`、独立 `-p 1` job 中跑；`LWCLANGD_LATENCY_STRICT=1` 才断言易抖的“超预算次数”；
- Go 测试二进制默认优化，但仍受 `-race`/并行/GC 影响；不要用 `time.Sleep` 等索引，改用 status 轮询。

**状态/就绪接口（建议新增）**：

- 一个廉价、非阻塞的 status 查询（LSP 扩展方法如 `lwclangd/status`，或 CLI `lwclangd index --status`，或 `lwclangd query status`），返回：`indexing`（bool）、`indexedFiles`、`totalFiles`、`generation`、`errors`、可选 `phase`（discover/parse/extract/store）；
- 供 e2e/语料/benchmark 轮询使用，避免 sleep；实现为实例字段（不用包级原子变量，D42）；
- 测试：status 在索引中可答、不阻塞在写锁上；ready 后 `indexing=false` 且计数稳定；关闭后行为明确。

**测试隔离要点（来自 cpp_ls/norn 的坑）**：

- 每个测试独立 `t.TempDir()`；子进程用独立 cache/run 目录（类似 `NORN_RUN_DIR`），不写用户真实缓存；
- header context/配置选择若持久化，测试必须用独立 workspace 或显式清理，避免 `/p` 这类共享假路径泄漏（cpp_ls 的 `/p/.cppls/header_context.json` 是现成教训）；
- 并行测试不共享 SQLite、env、日志文件；`t.Setenv` 不能与 `t.Parallel` 同用；
- 测试进程内的 fake watcher/clock 可注入；真实 fsnotify 只放 smoke；
- 测试名表达行为（如 `TestInclude_NewHeaderResolvesUnresolvedTail`、`TestOverlay_DidChangeDoesNotTouchDiskFacts`），上游 bug 固化为回归用例。

### 3.4 语料任务集与指标

**任务集结构**（放 `testdata/corpus/tasks/` 或外部语料目录；JSON/YAML 均可，字段固定）：

| 字段 | 含义 |
|---|---|
| `id` | 稳定唯一 ID，回归对比用 |
| `tier` | exact / include / library / type / guard / unknown / symbol-index / highlight |
| `query_kind` | definition / implementation / declaration / hover / documentSymbol / workspaceSymbol / documentHighlight / typeDefinition |
| `file` + `position` | 文件相对路径 + 行/列，或 `needle` + 偏移；测试自己计算行列，避免手写漂移 |
| `config` | root/defines/std/header context 等任务级配置（同一文件不同配置可产生不同期望） |
| `expected` | 一个或多个 `{file, line, kind, type, confidence, caveats, unknown_why}`；多候选用 any-hit |
| `oracle` | `manual` / `clangd:<version>` / `compiler:<name/version>` / `expected-unknown` |
| `notes` | 为什么是这个答案、已知边界 |

**任务层级**：

1. **exact**：同文件函数/变量/宏/typedef/struct 字段，期望唯一或明确多候选；
2. **include**：跨文件 include 闭包内的声明/定义/成员；含 `#include` 相对路径、`-I`、`include_roots_above`、fuzzy tail；
3. **library**：`[[root]]` library + `headers_only` + priority；库头文件可见、库实现默认不可见；
4. **type**：声明符矩阵（数组/指针/函数指针/返回指针）、typedef 链、`auto`/`__auto_type`、成员访问、调用返回、函数指针；期望结构化类型；
5. **guard/config**：`#ifdef`/`#if` 已知/未知/非活动分支；同一任务两套 defines 期望不同答案；被排除的调用者/符号（二期 callers 可加 `excluded` 期望）；
6. **unknown**：`auto&&`、`typeof`、模板、未解析 typedef、不透明宏、解析错误、深度超限；期望明确 `Unknown` 原因，而不是猜一个类型；
7. **symbol-index**：`documentSymbol`/`workspaceSymbol` 的排序、截断、count/truncated（借 norn `live_callers` 语义）；
8. **highlight**：打开文件内局部变量/参数高亮，不跨文件；
9. **negative/absence**：一期只验证“不错误声称不存在”；若做 `Known::No` 用例，必须满足 `Fidelity==Resolved && Completeness==ScopeTotal` 且只在测试专用场景（一期纯 Go 最高 `Indexed`，正常不产生负声明）。

**指标**（每次评估输出 JSON + Markdown，分 tier 与 query_kind 汇总）：

| 指标 | 定义 | 用途 |
|---|---|---|
| top-1 accuracy | 第一个候选命中 expected 的任务比例 | 主指标，但必须与 unknown/错误分开 |
| top-k recall (k=3/5) | expected 出现在前 k 个候选（any-hit） | 多候选/排序容忍 |
| MRR | 首个命中排名的倒数均值 | 排序质量（可选） |
| hover type exact | 结构化类型与 expected 相等（归一 qualifiers/空白） | 类型推导质量 |
| unknown rate | 返回 `TUnknown`/`Unknown` 的任务比例 | 诚实度；expected-unknown 单列 |
| wrong-answer rate | 返回了具体但错误的 file/line/type 的比例 | 比 unknown 更严重，必须单列 |
| wrong negative-claim rate | 声称“不存在”但实际存在/证据不足的比例 | 一期应为 0；出现即失败 |
| parse failure rate | 语料中 ERROR/MISSING 文件比例；宏修复成功率 | 解析/宏修复质量 |
| include resolution 分布 | exact/root/tail/unresolved/ambiguous 计数 | include 解析质量与歧义率 |
| guard Unknown 比例 | 查询路径上 guard 求值 Unknown 的比例 | 条件编译覆盖度 |
| 索引统计 | 文件数、符号数、索引耗时、DB 字节、峰值/稳态内存 | 性能与规模 |
| 查询延迟 | 按 query_kind 的 p50/p95 | 与 perf harness 对接（可选） |

**语料与版本**：

- 仓库内放小型确定性合成语料（覆盖上述层级、厂商宏、`#if`、重复头文件、同名符号、C++ 基础子集）；真实嵌入式 SDK/驱动/RTOS 语料按许可证/体积放外部或用户提供路径，不提交厂商源码；
- 记录语料 revision（git commit 或文件清单 hash）、文件数、总行数；大型语料支持 `LWCLANGD_CORPUS` 环境变量；
- 结果 key 包含：tool commit、grammar blob SHA、extract_version、schema_version、config hash、corpus revision；任一不同拒绝与旧 baseline 直接比较；
- baseline 存 JSON（可放 `research/eval/baselines/` 或 CI artifact），nightly 对比并列出新增失败任务；不把旧机器数字当跨机器承诺。

**任务集规则（借 gortex）**：

- 先写 canonical answer 再跑工具；一题一主题；标准答案必须能人工复现；优先真实嵌入式代码中的查询；
- 每个 tier 至少 5–10 个任务，整体规模控制在 nightly 可跑完（例如 100–300 个任务，视语料大小）；
- 负结果/错误命中必须在报告中可见，不能只报平均值；按 tier 展示，避免 exact 高分掩盖 unknown/guard 崩盘。

**harness 自测**：

- 评分函数单测：top-1/top-k、any-hit、unknown/wrong 分类、MRR、截断；空 expected、重复 ID、缺失文件、非法位置、配置不匹配；
- 缺语料/缺二进制时 skip 并打印原因（借 gortex `test_smoke.py` 与 cpp_ls `a_real_project_is_in_its_database`）；
- 语料任务 schema 校验（字段、ID 唯一、position 在文件内、expected 文件存在）；
- 结果确定性：同一语料用不同 worker 数/文件输入顺序跑两次，结果一致（metamorphic）；同一任务两次运行一致；
- 可选 oracle：clangd/编译器离线生成候选答案，记录版本与编译参数；与 lwclangd 有意保留的 unknown 冲突时以任务标注 `expected-unknown` 为准。

### 3.5 benchmark / RSS / 内存

**基准分层**：

| 层 | 位置 | 内容 | 运行时机 |
|---|---|---|---|
| 单元基准 | 各包 `*_test.go` 的 `Benchmark*` | Parse C/Cpp、Extract、Query、SQLite 单查询、Store Replace/Delete | PR 可选短跑 / nightly 全跑；不设墙钟断言 |
| cold-index 回归门 | `bench/index-perf` 或 `internal/bench` | 固定 fixture 冷索引、min-of-N、baseline JSON | 独立 job，env gate；nightly/release |
| 参考语料性能 | `bench/perf` | 真实 SQLite 冷索引、查询 p50/p95、增量、DB 大小、RSS/峰值 | nightly/release；本地/外部语料 |
| 编辑/延迟 | `bench/latency` 或 workspace 测试 | 大文件增量编辑、无关文件查询、持锁时间 | nightly/release，非 race，独立 job |
| 内存报告 | 单元 + nightly | MemoryReport、StoreStats、HeapAlloc/HeapInuse、OS RSS/峰值 | nightly/release；单测断言缓存计数 |

**Go benchmark 约定**：

- 用 `b.ReportAllocs()`；用 `b.ReportMetric` 报告 files/nodes/edges/bytes/evictions 等业务量；
- 计时外准备 fixture/强制 GC；计时内不调用 `runtime.GC()`；循环用 `b.Loop()`（Go 1.24+）；
- 每个 benchmark 只测一个变量（parse vs extract vs query vs store）；大文件与典型文件分开；
- `BenchmarkParseC/Cpp`、`BenchmarkExtract`、`BenchmarkQueryByKind`、`BenchmarkStoreReplaceFile`、`BenchmarkIndexBuild`、`BenchmarkIncrementalSingleEdit`、`BenchmarkMemoryReport`；
- 断言 allocs/op 只在稳定后、nightly 用宽松阈值（例如相对 baseline +20%）；不在 PR 断言紧时间。

**cold-index 门（借 gortex `index-perf`）**：

- 固定 fixture（放 `testdata/`，`go test ./...` 不编译它）；
- 环境变量门控（如 `LWCLANGD_BENCH_INDEX_GATE=1`），默认 skip 并打印命令；
- 默认 N=16 次取最小值；baseline JSON 记录 wall-clock、alloc、GC 统计、files/nodes/symbols、Go 版本、GOOS/GOARCH、CPU 型号；
- 容差 15%–25%（按噪声校准）；`-race` 下跳过墙钟断言；显式 `..._UPDATE_BASELINE=1` 更新；
- 防 no-op：files/symbols 为 0 失败；每次 run 计数一致；fixture 被 exclude 规则误跳过要能暴露；
- baseline 按 host class 分开（至少 Linux/x86_64、Windows/x86_64；不要用一台 ARM 机器的 baseline 判 x86）。

**参考语料性能（借 gortex `bench/perf`，修正 RSS）**：

- 使用真实 SQLite store（不是内存 map），因为冷索引/查询/DB 大小都依赖 store；
- 查询集 `queries.json`：混合标识符、限定名、自然语言/前缀（workspaceSymbol）、成员名；记录 p50/p95/p99；
- 增量：touch k 个文件后重索引，记录耗时与 `Update` 计数；
- DB 大小：主文件 + `-wal`（若存在）+ 索引页；记录 page_count/page_size；
- 内存：同时报告 HeapAlloc/HeapInuse/HeapSys 与 OS RSS/峰值（见下）；不要用 HeapAlloc 冒充 RSS；
- 预算 flag 默认关闭 cold-index（语料差异大），search/查询延迟与内存预算可在 nightly `-strict`；PR 只 report-only（借 gortex “readiness 不是 acceptance”）。

**内存测量**：

- `MemoryReport` 分项：每个缓存（打开文件树/渲染视图、include 闭包缓存、macroEnv 缓存、TypeMemo、查询结果缓存等）记录 `entries/maxEntries/bytes/maxBytes/evictions`；`total()` 对共享/重复持有的数据做重叠减法（cpp_ls `shared_timelines_are_subtracted_once` 的教训）；
- `StoreStats`：文件/符号/宏/include 行数、DB 字节、WAL 字节、page cache 配置；
- 进程内存：
  - Linux：`/proc/self/status` 的 `VmRSS`/`VmHWM`（或 `/proc/self/statm` 计算）；容器内注意 cgroup 限制；
  - Windows：`GetProcessMemoryInfo`（`syscall.NewLazyDLL`，不引入 cgo）取 WorkingSetSize/PeakWorkingSetSize；
  - Go 运行时：`runtime.ReadMemStats` 的 HeapAlloc/HeapInuse/HeapSys/NumGC/PauseTotal；
  - 输出并列，不合并成一个数字；
- 测量时点：
  - 稳态：冷索引完成 + 查询后强制 GC 再读（HeapAlloc 可回落；RSS 不一定）；
  - 峰值：索引期间采样（后台 goroutine 定期读 RSS）或用 OS 峰值字段（VmHWM/PeakWorkingSetSize）；
  - 关闭后：关闭 Store/释放树后再次读，检查 HeapAlloc 与缓存计数下降；
- 预算（暂定，待真实语料校准）：
  - 100 万行稳态 RSS ≤ 200MB（D37/IMPLEMENTATION_MAP §9.1）；
  - 打开文件语法树缓存按源码字节限额（例如 32–64MB / 8–16 文件，按实测调）；关闭文件不保留树；
  - 解析并发 1–2（gotreesitter 树约 40×源码，`Release` 不归还 RSS）；大文件串行；
  - SQLite page cache 8MiB/连接、`mmap_size=0`、`temp_store=FILE`；C++ grammar 10.5MB 懒加载；
- 测试：
  - `MemoryReport` 求和/重叠减法/LRU 淘汰/字节上限的单元测试（填满缓存 → evictions 增加、bytes 不超限）；
  - 反复打开/关闭/索引循环后 HeapAlloc 与 goroutine 数稳定（nightly，宽松阈值，GC 后测）；
  - 解析后树立即释放：缓存计数归零；不要断言 RSS 下降（arena 池会保留）；
  - 数据库反复替换/删除后体积不线性增长；WAL checkpoint 后大小有界；
  - 大文件峰值单独测，不和稳态 200MB 混为一谈。

**常见坑（写进测试注释/实现约束）**：

- 不要用 `runtime.GC()` 步进生产流程（Loom 反例）；测试可在测量前强制 GC；
- 不要用 `mmap_size` 大值/64MiB page cache/`temp_store=MEMORY`；
- 不要在 `-race` 下断言墙钟；不要在并行测试里断言紧时间；
- 不要把 `HeapAlloc` 叫 RSS；不要把单台机器 baseline 当跨平台承诺；
- 不要在 benchmark 循环里重新读文件/建 grammar/编译 query（预热或复用实例）。

### 3.6 CI 分层 / deep tests

**建议门禁矩阵**：

| 门禁 | 内容 | 频率 |
|---|---|---|
| PR Linux | `CGO_ENABLED=0 go test ./...`；并发相关包 `go test -race`（lsp/workspace/indexer/index/sqlite/parse）；archtest；`index.Store` 契约；golden；短 fuzz（text/parse/extract/config/LSP 帧，各 10s）；组件测试；最小 stdio e2e | 每次 PR |
| PR Windows | 原生 Windows runner：`CGO_ENABLED=0 go test ./...` 或重点包（path_key、GBK/GB18030、CRLF、UTF-16、compile_commands、LSP e2e）；交叉编译不算 | 每次 PR |
| Nightly deep | `LWCLANGD_TEST_DEEP=1`；长 fuzz（5–10 分钟/target）；语料评估（合成 + 外部可用时）；benchmark/RSS/MemoryReport；真实 fsnotify smoke；Windows 完整 e2e；纯 Go vs cgo 契约（若 cgo 回退存在）；cold-index 门；参考语料 perf；大文件/泄漏/soak；延迟预算 | 每日 |
| Release | Linux/Windows 预编译二进制；二进制 smoke（`version`/`index`/`serve --stdio`）；性能验收；语料 baseline 快照 | 发布前 |

**deep 缩放（借 `GORTEX_TEST_DEEP`）**：

- 新增 `internal/testenv/deep.go`：`LWCLANGD_TEST_DEEP` 严格解析布尔，拼写错误 `Fatalf`；
- 默认缩小但保留同一不变量：
  - 随机/性质 seed 3 → 12；
  - watcher storm 120 → 3000 文件；
  - SQLite 规模 1 万 → 10 万文件；
  - fuzz 10s → 5–10 分钟；
  - 重复次数 3 → 20；
  - 语料任务子集 → 全量；
- **只缩放工作量，不缩放断言**；测试日志打印当前规模。

**慢测试/性能门禁纪律**：

- 墙钟断言必须 opt-in（env gate），默认 skip 并打印运行命令；
- 独立 job、`-p 1`、非 `-race`、专用 runner 或宽松预算；不要在 `go test ./...` 里跑；
- 初始 report-only（输出表格/JSON，不失败），baseline 稳定后再升级为 blocking；
- 报告所有样本与 host 信息；缺失指标/单位不符/不完整报告显式失败（借 gortex check-budgets，但只做小表）；
- 小预算表建议 10–20 行：`metric`、`scenario`、`unit`、`mode`（block/guard/deferred）、`target`、`allowance`、`host_class`；3 次重复取中位数；硬上限/安全计数（panic/OOM/错误负声明）每次重复检查；指标/场景名闭表；
- 不在 PR 用紧阈值卡性能；性能结论必须同版本/同语料/同口径（D60）。

**测试组织与 flaky 处理**：

- PR 默认全量测试（包少、成本低）；只有 CI 超过约 10 分钟或包数显著增长时，才考虑 gortex 式受影响包选择；届时选择器必须有隔离 Git/Go 模块测试，并把 `archtest`/schema audit 作为终止型读者；
- 若未来分片：先记录每个测试的实测时长（`-json` 解析或 CI 日志），再按时间均衡；不要一开始上文件分片/build tag；
- 失败重跑只针对非 race/panic/crash/timeout；单独重跑通过报告为 flaky 并保留首次输出；反复 flaky 当 bug 处理；
- 子进程 e2e 必须 kill+wait、drain stderr、回应 server→client 请求、独立 cache/run dir；
- e2e/stdio 测试用 deadline 轮询 status，不用 sleep 假定调度；每个请求有超时，测试整体有 `-timeout`；
- 缓存：PR 只恢复不保存，main/nightly 保存；key 含 OS/arch/Go 版本/go.sum hash；
- 产物：失败日志、perf JSON、语料报告、MemoryReport 作为 artifact；不覆盖已有输出文件；PR 评论只放摘要，原始证据留 artifact；
- 不用“文档-only 跳过”这类复杂作用域；保持工作流简单可审计。

**CI 自测（低成本高收益）**：

- `archtest` 的扫描器自测：在临时模块/源码树放一个禁止 import/`init()`/包级变量/testkit 泄漏样本，断言扫描器能报错；否则扫描器坏掉会静默通过；
- 若引入 CI 选择/分片脚本：用临时 Git/Go 模块 fixture 测反向 import、test-only 改动、删除/重命名 fallback、override；
- 工作流策略检查：解析 `.github/workflows/ci.yml`，断言每个必需 job/命令存在（不必做到 gortex 的完整 manifest，但至少防止 job 被误删）；
- 评分/预算数学单测：百分位（nearest-rank）、median-of-repeats、NDCG/top-k、缺失/非法输入；
- 评估 harness smoke：缺语料/缺二进制 skip 并打印原因。

**`-race` 与 modernc**：

- 先跑 `go test -race ./...` 测耗时；若 modernc SQLite 生成库导致不可接受，可参考 gortex 对 `modernc.org/sqlite/lib` 与 `modernc.org/libc/...` 关闭 race 插桩，但保留业务代码 race 检查，并在 Makefile/CI 注释说明；不要用关闭 race 来掩盖我们的竞态。

### 3.7 测试可观测性与夹具约定（补充）

- **状态/统计 JSON 稳定 schema**：`lwclangd index --stats` 或 status 返回 discover/parse/extract/store 阶段耗时、indexed/unchanged/skipped/removed/errors 计数、DB/WAL 字节、MemoryReport、RSS/峰值；schema 版本化，测试用 golden/字段断言；benchmark 与语料评估复用同一输出，避免各写一套统计。
- **fixture 分层**（TEST_STRATEGY §4.2 已定）：内联片段 → 内存工程 → 临时目录；不要为了测类型推导启动 SQLite/LSP。
- **临时目录**：Go `t.TempDir()` 已保证唯一；跨进程/子进程 fixture 用 `os.MkdirTemp` + pid/counter，并在 `t.Cleanup`/defer 中删除；不要复用固定路径（如 `/p`）而不清理持久化状态。
- **fake 设计**：fake watcher 可注入事件/overflow/Errors；fake clock 手动推进；fake pipeline 记录调用并可阻塞（测取消/合并）；fake Store 记录调用并可注入错误。手写，不引入 mock 框架。
- **日志**：核心包不打印；边界用 `slog`；e2e 捕获 stderr 并在失败时输出；stdout 只允许 JSON-RPC（lwclangd 已有约束）。
- **时间/随机**：测试不用真实时间/随机；需要时间注入 `Clock`；随机/性质测试固定 seed，deep 才扩 seed 数。
- **不复制上游代码**：所有用例用 Go 重写，只借测试结构和断言维度；gortex Apache-2.0、cpp_ls MIT、norn Apache-2.0 均允许参考，但本项目按 D45/D46 只借设计。

---

## 4. 未决问题

1. **`index.Store` 契约套件最终位置与接口**：`internal/testkit/storetest` 还是 `internal/index/storetest`？工厂函数返回 `Store` + cleanup 的签名？是否需要一个仅测试可见的故障注入装饰器？
2. **`ReplaceFile` 的 generation 语义**：每次成功调用都递增，还是仅内容 hash 变化时递增？`TouchStat` 是否属于 `Store` 接口？`DeleteFile` 不存在时是否递增？这些必须先写进接口注释，否则契约测试无法统一。
3. **删除目标后的 raw include 行**：`resolved_file_id` 置空并保留 raw 行（D1 建议）还是删除该行？`Includers`/`Includes` 的返回语义需要固定。
4. **SQLite 版本策略**：`schema_version`/`extract_version` 不匹配时是重建还是迁移？未来版本是拒绝还是重建？`files` 的 `grammar_hash`/`query_hash` 是否一期就加列？
5. **状态/就绪接口形状**：LSP 扩展方法 `lwclangd/status`、CLI `index --status`，还是 `lwclangd query status`？是否需要 phase/done/total？该接口是否广告 capability？
6. **真实语料来源与许可证**：哪些嵌入式 SDK/RTOS/驱动可作为外部语料？如何脱敏、如何固定 revision、是否允许在 CI 缓存？没有真实语料时，200MB/延迟目标只能先用合成语料校准。
7. **语料 oracle**：clangd/编译器版本与参数如何固定？clangd 与 lwclangd 有意保留的 unknown（模板/重载）如何标注，避免把“诚实 unknown”算成 miss？
8. **性能预算数值**：查询延迟 <50ms/<100ms、稳态 RSS ≤200MB、cold-index 时间、打开文件树缓存字节上限、解析并发数——都需要真实机器 + 真实语料校准；Linux/Windows 是否分别设 baseline？
9. **CI 运行环境**：GitHub Actions 还是自托管？是否有稳定 runner 跑墙钟门禁？没有稳定 runner 时，性能门禁只能 report-only 或只在 release 跑。
10. **`-race` 范围与 modernc 折中**：全包 `-race` 的耗时是否可接受？是否采用 gortex 的 `-gcflags` 对 modernc 生成库关闭 race 插桩？关闭后如何证明业务代码竞态仍被覆盖？
11. **fuzz 预算与语料**：PR 短跑时长、nightly 长跑时长、是否提交 seed corpus、crash artifact 保存策略；`FuzzParse`/`FuzzExtract` 的超时/内存上限如何与 `MaxSourceBytes` 配合？
12. **e2e 测试驱动方式**：Go 测试内启动二进制 + `net.Pipe`/stdio 客户端，还是直接 `exec.Command`？服务器在 initialize 后是否发送 `workspace/configuration`/`client/registerCapability`？测试需要回应哪些 server→client 请求？
13. **header context/配置持久化位置**：写 workspace 根还是用户缓存目录？测试如何隔离（独立 temp workspace 还是显式清理）？持久化文件损坏/过期如何回退？
14. **是否增加 `lwclangd query`/inspect 子命令**：B2 建议用 envelope + `caps`/`batch` 便于测试与调试；一期是否值得做，还是只做 `index --stats`？
15. **测试代码预算与优先级**：D44 给 2–3k 行测试预算；契约 + SQLite + workspace 增量 + 语料评分 + CI 自测如何分配？是否先做契约/组件，性能/语料 harness 放 Phase 1 后段？
16. **自定义列式索引的切换门**：D1 §1.4.2 的门是否需要在 Phase 1 就埋好测量点（查询 p95、冷启动、DB 体积、WAL 写入放大）？契约套件是否在第二实现出现前就冻结？
17. **Windows 原生测试细节**：`\\?\` verbatim 路径、盘符/UNC、大小写折叠、GBK/GB18030、CRLF、UTF-16、`GetProcessMemoryInfo` 是否在 `CGO_ENABLED=0` 下可用；Windows runner 上哪些测试需要 skip/放宽？
18. **大文件/生成文件策略**：`LargeFileThreshold`、`SkipTreeParse` 的具体阈值与行为（只扫 include/宏？完全不索引？）需要先定，测试才能断言；是否与 D37 的“打开文件按需解析”冲突？
19. **SQLite 体积与 VACUUM**：重复编辑/删除后 DB 文件是否自动复用页？是否需要定期 `VACUUM`/`PRAGMA optimize`/`ANALYZE`？如何测试“体积不线性增长”？
20. **评测结果发布形式**：语料报告放 CI artifact 还是仓库 `research/eval/`？是否每次 nightly 生成 Markdown 摘要？谁审阅负结果/新增失败？

---

## 5. 证据索引（便于实现时跳转）

| 仓库/commit | 文件/符号 | 用途 |
|---|---|---|
| gortex `6f772161534d` | `docs/04-evaluation/methodology.md`、`task-set.md`、`run.md` | 评估方法、任务集、负结果要求 |
| gortex | `eval/tests/test_smoke.py`、`test_results_properties.py` | 评估框架自测 |
| gortex | `docs/ci-testing.md` | CI 选择、deep、分片、重跑、缓存、结果门禁 |
| gortex | `internal/testenv/deep.go::Deep` | deep 环境变量严格解析 |
| gortex | `internal/indexer/builder_property_shared_test.go` | 差分性质测试、seed 缩放 |
| gortex | `internal/indexer/shutdown_cancellation_test.go` | 多 actor 关闭/取消预算 |
| gortex | `internal/indexer/bench_lowmem_test.go` | 低内存 benchmark 与 `ReportMetric` |
| gortex | `bench/index-perf/index_perf_test.go` | cold-index 墙钟门、min-of-N、baseline |
| gortex | `bench/perf/runner.go`、`main_test.go`、`queries.json` | 参考语料性能与 harness 单测；`residentBytes` 反例 |
| gortex | `bench/baselines/`、`bench/fixtures/retrieval.yaml` | NDCG/recall、tier、gold labels |
| gortex | `bench/check-budgets/`（`README.md`、`specs.go`、`check.go`、`measure.go`、`microbench.go`、`history.go` 及测试） | 预算策略、重复中位数、硬上限、闭表、自测 |
| gortex | `internal/graph/parity_audit_test.go::TestSchemaParityAudit` | schema/枚举孤儿审计 |
| gortex | `internal/fixtures/scanner.go`、`scanner_test.go` | 路径规则 fixture 分类 |
| gortex | `internal/graph/store_sqlite/*_test.go`（回滚、参数上限、query plan、WAL、迁移、损坏、race） | SQLite 组件测试用例 |
| gortex | `internal/citest/*_test.go`、`scripts/ci-test`、`scripts/ci-result` | CI 选择/分区/结果门禁自测 |
| gortex | `Makefile::test` | `-race` + modernc `-gcflags` |
| cpp_ls `7b95635ae8c0` | `crates/cpp_ls/tests/suite/latency.rs` | 请求/持锁拆分预算、填充期/稳态、release/race 门控 |
| cpp_ls | `crates/cpp_ls/tests/suite/watch_rescan.rs` | watcher 风暴 reconcile 而非 reload |
| cpp_ls | `crates/cpp_ls/tests/suite/progress.rs` | wire 上 progress begin==end、回应 server 请求、kill+wait |
| cpp_ls | `crates/cpp_ls/tests/suite/idle.rs` | 空闲无消息、一次编辑有界 refresh、pull 不循环 |
| cpp_ls | `crates/cpp_ls/tests/suite/global_allocator.rs`、`crates/cpp_code_analysis/tests/suite/no_global_state.rs` | 源码级架构约束与 allowlist |
| cpp_ls | `crates/cpp_ls/tests/suite/common.rs`、`suite.rs` | 唯一临时目录、单测试 target 降链接成本 |
| cpp_ls | `crates/cpp_ls/tests/suite/implementation_declaration.rs` | bug 命名回归、definition 事实标记 |
| cpp_ls | `crates/cpp_code_analysis/tests/suite/library_config.rs`、`header_context.rs`、`discovery.rs`、`file.rs` | 库/header context/compile_commands/token 边界 |
| cpp_ls | `crates/cpp_ls/tests/suite/handshake/support.rs`、`navigation.rs` | `ask_until` 轮询、null-until-authoritative、日志/位置/URI |
| cpp_ls | `.github/workflows/test.yml` | release 全量、独立 lint/typos |
| norn `d10faa920fcd` | `crates/si-cli/tests/lsp_ready.rs` | 索引未完成请求、`si/status` 轮询、ready 后正确 |
| norn | `crates/si-cli/tests/lsp_relation.rs` | static 作用域、excluded/excludedBy 配置分支 |
| norn | `crates/si-cli/tests/live_callers.rs` | count/limit/truncated/去重/稳定前缀 |
| norn | `crates/si-core/src/session.rs`（测试） | 缓存重开、stamp/hash、宏变化、文件增删、include 反查 |
| norn | `crates/si-core/src/store.rs` | stamp+hash、FORMAT、manifest |
| norn | `crates/si-core/src/sqlite.rs` | Naive/Tuned schema 对照、只读连接、prepared cache |
| norn | `crates/si-core/src/builds.rs`、`cond.rs`、`kbuild.rs`、`mask.rs`（测试） | 构建配置、C99 `#if`、Kbuild、宏屏蔽 |
| norn | `crates/si-core/src/progress.rs` | 进程级 status 反例（D42 不允许） |

---

实际行数：747 行
