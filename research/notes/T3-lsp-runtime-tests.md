# T3：LSP 协议、生命周期、并发/取消与进程边界测试调研

- 日期：2026-12-23
- 任务范围：`internal/lsp` 的协议/生命周期/并发/取消/URI/UTF-16/capabilities/转录测试，以及未来进程边界（可选精度后端）的测试隔离原则。
- 输入（本地浅克隆，只读检查，未修改上游仓库）：
  - `repos/reference/grepnavi` @ `dd72be6f27c9`（MIT，Go）
  - `repos/reference/poly-lsp-mcp` @ `ebc933fd48d6`（MIT，Go）
  - `repos/reference/clangd-clangd` @ `d50e969811b0`（Apache-2.0 WITH LLVM-exception，仅发布文档/脚本）
  - `repos/reference/llvm-project-clangd` @ `785696b68b05`（sources of `clang-tools-extra/clangd`，用于对照 clangd 自身测试思路）
- 上位约束：`docs/IMPLEMENTATION_MAP.md` 的 D21/D26/D39–D43/D56/D59/D60、§4.3/§4.4/§4.8/§4.10、§7.1/§7.4，`docs/TEST_STRATEGY.md` §1.2/§2.5/§3.10/§5.4/§6.4–§6.7，以及 `research/notes/C1-go-lsp.md`、`research/notes/A-clangd-libclang.md`。
- 方法：只提取测试组织与用例设计，不复制上游测试代码；引用使用“仓库@commit: 路径/符号名”，不写行号。
- 标记：【采纳】可直接落地；【借鉴】改造后落地或留给未来；【拒绝】不采用。

---

## 0. 结论速览

| 主题 | 结论 | 主要来源 | 落点 |
|---|---|---|---|
| 进程内、走真实 JSON-RPC 帧的 LSP 测试 | 【采纳】用 `net.Pipe` + 真实 `jsonrpc2`/`protocol` 栈 + fake `Service`，不启动编辑器、不依赖 `analysis`/SQLite | grepnavi `lsp/lifecycle_test.go`、`lsp/concurrency_test.go`、`lsp/lsp_test.go` | `internal/lsp` |
| 生命周期与错误码 | 【采纳】初始化前 `-32002`、重复 initialize / shutdown 后 `-32600`、参数错误 `-32602`、取消/超时/内部错误映射；补齐 grepnavi 未覆盖的 `-32601`、通知与 EOF | grepnavi `lsp/lifecycle_test.go:TestLifecycleRejectsOutOfOrderRequests`、`lsp/lsp.go:run` | `internal/lsp` |
| 取消注册先于请求 goroutine | 【采纳】语义必须保留；测试改为通过槽位占满 + 队列取消从线上确定性验证，避免只测内部 map | grepnavi `lsp/lifecycle_test.go:TestCancelArrivingRightAfterTheRequest`、`lsp/concurrency_test.go:TestCancelRequestWhileQueued` | `internal/lsp` |
| shutdown 期间仍能接收 `$/cancelRequest` | 【采纳】shutdown 的等待不能占住读循环；必须有“in-flight 未完成 → shutdown 不回复 → cancel → 先返回取消再返回 shutdown”的用例 | grepnavi `lsp/lifecycle_test.go:TestShutdownStillReadsCancellations`；clangd `ClangdLSPServerTests.cpp:ShutdownDuringRename` | `internal/lsp`、`internal/app` e2e |
| 通知在读循环同步应用 | 【采纳】`didOpen/didChange/didClose` 先于后续请求生效；用 fake `Service` 记录调用序列与 gate 确定性验证，不用 sleep | grepnavi `lsp/lifecycle_test.go:TestDocumentSymbolsFollowTheOpenBuffer`、`lsp/completion.go:handleDidOpen` | `internal/lsp` |
| URI/UTF-16 | 【采纳】URI 特殊字符、Windows 盘符/UNC、非 BMP 字符、CRLF、EOF/越界；Windows 断言放原生 Windows CI | grepnavi `lsp/lifecycle_test.go:TestFileURIRoundTripWithSpecialCharacters`、`lsp/lsp_test.go:TestWordAtPositionUTF16` | `internal/lsp` + `internal/text` |
| 错误码/超时测试的确定性 | 【借鉴】grepnavi 的 15s 只测了 deadline 存在，未测真实超时；lwclangd 需要可注入的 `requestTimeout`/时钟，fake `Service` 只有明确 gate 才阻塞 | grepnavi `lsp/lsp_test.go:TestRequestContextHasDeadline`；poly-lsp-mcp 的包级计时变量不可取 | `internal/lsp` |
| capabilities 与 golden transcript | 【借鉴】两家都没有能力快照和 golden；lwclangd 需要能力 golden + 请求/响应转录 golden，显式 `-update`，只 normalize 易变字段 | `docs/TEST_STRATEGY.md` §2.4/§3.10 | `internal/lsp/testdata` |
| 语义/局部高亮/语料测试放错层的诱惑 | 【拒绝】不把 C/C++ 语义、注释/关键字守卫、局部高亮规则放进 `internal/lsp`；这些属于 `analysis`（或实现守卫的边界适配器） | grepnavi `lsp/features_test.go`、`lsp/decl_test.go`、`lsp/corpus_test.go` | `internal/analysis`、后续 T5 |
| corpus 测试的基线文件与容差 | 【借鉴】环境变量显式开启、缺失跳过、成功指标下降/错误率上升超容差才失败、更新走显式写开关；不放日常 `lsp` 单测 | grepnavi `lsp/precision_corpus_test.go:TestCorpusPrecision`、`lsp/testdata/precision-*.json` | 语料评估（T4/T5） |
| daemon/socket/多进程共享架构 | 【拒绝】一期单进程 stdio、Windows/Linux 双平台，不允许 Unix socket/daemon 作为默认路径 | poly-lsp-mcp `daemon/*` | — |
| daemon 的进程监督/锁/空闲回收/重连测试思路 | 【借鉴】仅用于未来可选 clangd 后端的隔离测试：身份/所有权、stale vs live、zombie、幂等重试边界、空闲回收、崩溃回滚、真实二进制 e2e | poly-lsp-mcp `daemon/identity_test.go`、`lifetime_test.go`、`reconnect_test.go`、`idle_autostart_e2e_test.go`、`rollback_test.go` | 未来 `internal/precision/clangd` |
| clangd 作为测试依赖 | 【拒绝】当前 D47/D59 明确不做；未来只做隔离的 precision 包、`net.Pipe` 假 LSP server 契约测试、`LookPath` 跳过的可选 smoke | `research/notes/A-clangd-libclang.md` §4.4/§4.10；`clangd-clangd:releases.md` | 未来可选 smoke |

---

## 1. 证据

### 1.1 grepnavi @ `dd72be6f27c9`（MIT）

**测试组织**

- `lsp/` 下 10 个 `_test.go`、约 2036 行、55 个 `Test*`；生产代码是该包内的手写最小 LSP 服务器（`lsp/lsp.go`、`lsp/handlers.go`、`lsp/protocol.go`、`lsp/completion.go` 等）。
- CI `.github/workflows/test.yml` 显式运行 `go test -race ./...`，注释说明目的是抓锁外序列化等竞态。
- 三类测试混在同一个包：
  1. **走真实帧的进程内测试**：`lsp/lifecycle_test.go:runServer` 用 `io.Pipe` 启动 `server.run()`，测试代码手写 `Content-Length` 帧，读取 `safeBuf` 中按 ID 索引的响应；
  2. **白盒/处理函数级测试**：直接构造 `server`、调用 `handleDefinition`/`dispatch`，或预填 `s.sem`、写 `s.cancels` 来精确控制并发状态；
  3. **环境门控语料测试**：`GREPNAVI_CORPUS` 未设置时 `t.Skip`。

**关键用例与符号**

| 主题 | 测试/符号 | 实际验证点 | 局限 |
|---|---|---|---|
| framing | `lsp/lsp_test.go:TestReadMessageFraming`、`TestReplyWritesFrame` | 单帧读取；回复的 `Content-Length` 等于响应体字节数 | 未测分片读、多帧连续、非法头/非法 JSON、UTF-8 字节长度、超长帧 |
| 生命周期 | `lsp/lifecycle_test.go:TestLifecycleRejectsOutOfOrderRequests` | initialize 前请求 `-32002`；第二次 initialize `-32600`；shutdown 后请求 `-32600` | 未测 `-32601`、exit/EOF 语义、并发 initialize、通知生命周期 |
| 参数错误 | `lsp/lifecycle_test.go:TestMalformedParamsReturnInvalidParams` | 对多个方法直接调用 `dispatch`，数组参数返回 `-32602` | 绕过了读循环与 JSON 解码，不是 wire 级 |
| 取消竞态 | `lsp/lifecycle_test.go:TestCancelArrivingRightAfterTheRequest`、`lsp/concurrency_test.go:TestCancelRequestWhileQueued` | 占满 `maxInFlight=4` 后发请求再发 cancel；排队请求返回 `-32800`，取消表条目被清理 | 依赖直接访问 `s.sem`/`s.cancels`，且注册顺序靠白盒构造 |
| shutdown + 取消 | `lsp/lifecycle_test.go:TestShutdownStillReadsCancellations` | shutdown 不阻塞读循环；等待期间收到 cancel，先返回 `-32800` 再回复 shutdown | 用 5ms 轮询等待 shutdown 回复；未验证 shutdown 期间对“新请求”的一致性 |
| 并发 | `lsp/concurrency_test.go:TestRunServesRequestsConcurrently` | 多个 definition 请求都得到响应；`didOpen` 在后续请求前被同步应用；未知 ID 的 cancel 被忽略 | 没有断言请求真正并发执行，也没有断言响应顺序/槽位上限 |
| 请求 context | `lsp/lsp_test.go:TestRequestContextHasDeadline`、`lsp/concurrency_test.go:TestRequestContextInheritsCancellation` | 每个请求有 ≤ `requestTimeout` 的 deadline；子 context 继承父取消 | 未真正触发 15s 超时；没有验证错误码 `-32802` 的完整路径 |
| 通知顺序/overlay | `lsp/lifecycle_test.go:TestDocumentSymbolsFollowTheOpenBuffer` | `didOpen` 的未保存内容立即可见，新函数出现在 documentSymbol | 语义由处理器直接完成；lwclangd 应只在协议层验证顺序与转发 |
| URI | `lsp/lifecycle_test.go:TestFileURIRoundTripWithSpecialCharacters`、`lsp/lsp_test.go:TestURIRoundTrip` | 空白、`#`、`%`、日文、`+&`；Windows 盘符 `%3A` 与 UNC 往返；`uriToPath`/`pathToURI` 实现见 `lsp/protocol.go` | Windows 专用断言只在 `runtime.GOOS == "windows"` 执行 |
| UTF-16 | `lsp/lsp_test.go:TestWordAtPositionUTF16`、`lsp/semantic_test.go:TestMacroTokensUTF16Column` | 日文注释后的标识符列号按 UTF-16 单位计算；`utf16Len`/`utf16ByteOffset`（`lsp/completion.go`） | 只有 BMP 字符，没有非 BMP 代理对；没有越界/代理对中间位置 |
| 守卫 | `lsp/decl_test.go:TestWordsInCommentsAndStringsAreIgnored`、`TestCommentWordsAnswerEmptyThroughTheHandlers`、`lsp/lsp_test.go:TestKeywordsAreNotLookedUp` | 注释/字符串中的词与 C 关键字不触发查询；实现见 `lsp/handlers.go:wordAt` | 有 `<200ms` 耗时断言，属于易受机器影响的测试；且语义不应进 `lsp` 包 |
| 范围/结果 | `lsp/decl_test.go:TestDefinitionRangesPointAtTheSymbol`、`TestSymbolRangesAcrossAnswers` | 返回符号标识符范围而不是整行；找不到词时回退整行 `9999` | 属于结果映射与语义混合；lwclangd 在 fake Service 结果映射层断言范围原样转换 |
| 通知 | `lsp/lens_test.go:TestInactiveRegionsAreNotifiedOnOpen` | 打开文档后服务端主动发 `grepnavi/inactiveRegions` 通知，含 `#if 0` 与未定义宏区间 | 是自定义业务通知，lwclangd 只需借“通知闭合/方法名隔离”思路 |
| 语义特性 | `lsp/features_test.go`（18 个用例，如 `TestDocumentHighlightSkipsCommentsAndMarksWrites`、`TestDocumentHighlightScopesLocalsToTheirFunction`、`TestMemberLookupsAreNarrowedByTheReceiverStruct`、`TestFoldingRangesCoverFunctionsDirectivesAndComments`） | 局部高亮 W/R 种类、注释排除、局部/全局作用域、成员接收者类型收窄、折叠范围等 | 绝大部分是 `analysis`/`extract` 规则，不是 `internal/lsp` 职责；折叠、codeLens、signatureHelp 等也不在一期能力内 |
| 语料 | `lsp/corpus_test.go:TestCorpusEditorAnswers`、`lsp/precision_corpus_test.go:TestCorpusPrecision` | 环境变量指定真实 C 树，抽前 N 个文件检查不变量/命中率；`precision-*.json` 基线，命中率降 >2 个百分点或错误率升 >2 个百分点才失败；时间仅记录不断言；`GREPNAVI_PRECISION_WRITE=1` 显式写基线 | 需要真实语料与索引器；有 `time.Sleep(2s)` 等环境假设；适合 nightly/评估，不进日常单测 |

**生产实现中值得对着测的语义**（`lsp/lsp.go`）

- `server.run`：读循环拥有 initialize/shutdown；通知同步处理；`initialize` 只允许一次；shutdown 后请求 `-32600`；shutdown 用独立 goroutine `wg.Wait()` 后回复，读循环继续。
- `server.serveRequest`：先注册 cancel（`run` 中启动 goroutine 前写入 `cancels`）；等待 `sem` 时 `select` `ctx.Done()` 返回 `-32800`；`dispatch` 后检查 `ctx.Err()`；错误码由 `searchError` 按 `ctx.Err()` 区分 `-32800`/`-32802`，其余 `-32603`。
- `server.readMessage`/`reply`/`notify`：`readMessage` 只覆盖最简单的 `Content-Length` 循环，`reply`/`notify` 用 `outMu` 串行化写入；`reply` 即使结果为 nil 也写 `result` 字段。
- 常量：`maxInFlight = 4`、`requestTimeout = 15s`、错误码 `codeInvalidRequest=-32600`、`codeMethodNotFound=-32601`、`codeInvalidParams=-32602`、`codeInternalError=-32603`、`codeServerNotInitialized=-32002`、`codeRequestCancelled=-32800`、`codeServerCancelled=-32802`。

### 1.2 poly-lsp-mcp @ `ebc933fd48d6`（MIT）

**测试组织**

- `daemon/` 下 23 个 `_test.go`、约 3963 行、58 个 `Test*`（另有 `TestMain`）。两层：
  1. **进程内组件测试**：在测试进程里启动 `Serve`/`Registry`/HTTP handler，或只用 registry/lock/state 纯逻辑；
  2. **真实二进制 e2e**：`go build` 到临时目录，启动真实 `daemon`/`mcp --daemon` 子进程，`testing.Short()` 时跳过；隔离 `$POLY_LSP_HOME`/`XDG_RUNTIME_DIR`；失败时打印子进程日志。
- 大量测试使用真实时间（`time.Sleep`、20ms 轮询、5–30s deadline）；部分通过包级变量缩短计时（`lifetime_test.go:shortIdle` 改 `emptyExitWait`/`idleCheck`，`identity_test.go:TestServeRefusesWhileTheLockIsHeld` 改 `lockWait`）。这些做法**不能照搬**到 lwclangd（D42 禁止包级可变状态；TEST_STRATEGY §4.6 禁止日常测试依赖真实时间/轮询）。
- `daemon/lsp_off_test.go:TestMain` 把测试二进制自身当作子 LSP 重新执行（`--fake-daemon-lsp`），`runFakeLSP` 用 stdin/stdout 走 JSON-RPC，支持 `initialize`、`shutdown`、`didOpen/didChange`、按文本发布诊断、可选 `documentFormattingProvider`；`fakeLSP` 返回指向自身可执行文件的配置。这样不需要 PATH 上有任何语言服务器。

**关键用例与符号**

| 主题 | 测试/符号 | 实际验证点 | 对 lwclangd 的可用性 |
|---|---|---|---|
| daemon e2e | `daemon/daemon_test.go:TestDaemonEndToEnd`、`proxy_test.go:TestProxyParityWithTheStdioServer` | 真实 socket/HTTP 上 open、tools/list、查询、拒绝 allow 列表外路径；`proxyHarness`（`newHarness`/`request`/`await`/`reply`/`logged`）按消息类型/ID/日志通知等待，超时是防挂死保护 | 借“独立本地 harness + 按条件等待”的结构；socket/HTTP 架构拒绝 |
| 锁/身份 | `daemon/identity_test.go:TestBuildIDNamesRevisionAndHash`、`TestLockExcludesASecondHolder`、`TestServeRefusesWhileTheLockIsHeld` | BuildID 为 `<revision>/<exe hash 前 8 位>`；第二个持锁者得到 `ErrLocked`；持锁时 `Serve` 在绑定前失败；`Release` 幂等 | 【借鉴】单一所有者、失败前不产生副作用、幂等清理；未来子进程锁/单例可参考 |
| 身份/状态所有权 | `daemon/identity_test.go:TestStateCarriesBuildAndIsRemovedOnlyByItsOwner` | state 文件记录 build/protocol/pid；旧 daemon 退出不删除已经被新 daemon 覆写的 state | 【借鉴】只清理“属于自己”的状态文件/临时目录，用 owner/epoch 判定 |
| 路径/身份边界 | `daemon/identity_test.go:TestSocketPathFitsSunPath`、`TestDaemonHomeMovesEveryPath`、`daemon_test.go:TestDetachedDaemonRunsInItsHome` | `sun_path` 长度上限、深目录回退哈希短名；相对 home 转绝对并 0700；flag/env 优先级；自动拉起的 daemon 工作目录固定在 home，不读仓库配置 | 【借鉴】路径长度/相对路径/环境隔离的边界用例；Unix socket 本身拒绝 |
| stale vs live | `daemon/daemon_test.go:TestListenUnixReclaimsStaleSocket`、`TestListenUnixRefusesLiveSocket` | 崩溃遗留 socket 可回收；活 socket 不能被抢占 | 【借鉴】对“遗留资源 vs 存活资源”的显式区分；未来换成子进程/状态文件/锁 |
| zombie 判定 | `daemon/daemon_test.go:TestPidAliveFalseForZombie` | `kill(pid,0)` 对僵尸进程也成功，必须另外识别；`PidAlive` 对僵尸返回 false，对自身 true | 【采纳思想】未来进程监督/清理必须处理已退出未回收进程，不能只查 PID 存在 |
| 空闲/生命周期 | `daemon/lifetime_test.go:TestDaemonExitsWithNoClientAndNoRoot`、`TestDaemonExitsAfterIdleExitWithARootKept` | 有客户端不退出；最后客户端离开后按 idle 退出；清理 state/socket/锁；下一次启动可接管；root 保留时按 `--idle-exit` 退出，期间子 LSP 按 grace 停止；`/health` 请求会刷新 idle 时钟 | 【借鉴】生命周期分层（连接空闲、root 保留、子进程 grace）；lwclangd 只有单进程 stdio，不需要 daemon，但未来 precision 子进程空闲回收可借 |
| root 生命周期/LRU | `daemon/daemon_test.go:TestRegistryEvictsOnlyClientlessRoots`、`TestRegistryStopsLSPsAfterTheGrace`、`TestRegistryIdleRootsLRU`、`options_test.go:TestOpenWithOtherOptionsRebuildsTheRoot`、`TestOpenWithEqualOptionsKeepsTheRoot` | 仍被持有的 root 不淘汰；最后持有者离开且超预算才淘汰；grace 内重新获取取消停止；按常驻估算做 LRU；等价选项（分隔符/顺序不同）不重建 root，变化才重建并通知所有会话 | 【借鉴】配置等价归一化、只在有效变化时重建、通知所有观察者；不需要客户端会话/root LRU 的一期不落地 |
| 缓存持久化 | `daemon/daemon_test.go:TestRegistryCachePersistence` | 解析缓存 save/load 跨 registry 恢复 | 参考；lwclangd 索引持久化由 SQLite 测试覆盖，不在这里重复 |
| 批次回滚/断开 | `daemon/daemon_test.go:TestDaemonRollsBackBatchOnDisconnect`、`TestDaemonReadOnlyIsPerConnection` | 客户端断开时未提交批次回滚；只读策略按连接生效，读写连接仍可写 | 【拒绝】编辑/权限模型不在一期；只借“断开连接必须清理会话资源”的原则 |
| 连接丢失重试 | `daemon/reconnect_test.go:TestProxyRetriesOnlyReadOnlyCallsAcrossALostDaemon` | 用 `dyingDaemon`（HTTP hijack 断连）模拟 daemon 在调用中消失；只读查询重试一次并成功；编辑不重试，明确返回“可能已应用，请重读重试”；随后重连后下一次调用成功 | 【借鉴】只对幂等只读请求重试一次；非幂等请求不重试并暴露不确定状态；未来 precision 后端只做只读查询，正好适用 |
| 内存限制 | `daemon/memlimit_test.go:TestApplyMemoryLimit`、`TestAutoMemoryLimit`、`resident_measure_test.go`（`//go:build measure`） | 未设 `GOMEMLIMIT` 时 `debug.SetMemoryLimit` 生效，设了环境变量则不覆盖；`autoMemoryLimit` 表驱动（0、8GiB→10%、64GiB→封顶 2GiB）；测量测试独立 build tag，只记录不设紧阈值 | 【借鉴】资源策略写成纯函数表驱动；真实 RSS 测量放独立 build tag；Go 内存限制与未来 clangd RSS 上限是两回事，别混 |
| 失败回滚/升级 | `daemon/rollback_test.go:TestFailingBuildIsRefusedAfterTwoAttempts`、`upgrade_e2e_test.go:TestBlueGreenUpgradeEndToEnd`、`options_test.go:TestWarmArgCarriesTheOptions` | 新二进制起不来时尝试上限次数后拒绝，旧 daemon 持续服务，保留 `exe.prev`；升级结束后新 daemon 继承 root/选项 | 【借鉴】连续失败上限、旧路径继续服务、状态转移通知；蓝绿升级/守护进程架构拒绝 |
| 真实二进制 e2e | `daemon/idle_autostart_e2e_test.go:TestIdleExitAutoStartEndToEnd`、`daemon/default_e2e_test.go`、`home_e2e_test.go`、`config_e2e_test.go` | `testing.Short` 跳过构建；一次构建后启动真实二进制；隔离 home/env；等待 state 文件；失败时打印 daemon/proxy 日志；`t.Cleanup` 杀进程并等待 | 【采纳】lwclangd 的 `app`/stdio e2e 采用同样纪律（构建一次、短模式跳过、隔离 cache/环境、清理并收集日志） |
| 假子 LSP | `daemon/lsp_off_test.go:TestMain`/`runFakeLSP`/`fakeLSP`、`TestTwoClientsOneWithLSPOff`、`TestServersFileChangeIsPickedUpOnNextOpen` | 测试二进制充当日志可控的假子 LSP；lsp_off 不启动子进程、不做诊断但保留解析检查；另一连接开启子 LSP 也不重建 root；配置文件变化在下次 open 生效 | 【借鉴】未来 precision 的“假 clangd 子进程”可复用 test binary re-exec 模式；当前不涉及子 LSP |

### 1.3 clangd / LLVM（仅作未来隔离原则参考，当前不做）

- `repos/reference/clangd-clangd` @ `d50e969811b0` 只有 `README.md`、`releases.md`、`scripts/`、`logo/`；`releases.md` 说明发布物是 `clangd` 二进制的 zip 包（加内建头文件），**没有库**。与 `research/notes/A-clangd-libclang.md` 的结论一致。
- `repos/reference/llvm-project-clangd` @ `785696b68b05`：
  - `clang-tools-extra/clangd/unittests/LSPClient.h`/`LSPClient.cpp`：进程内测试客户端，负责 ID 配对、请求/响应/通知队列、`expectServerCall`、`takeNotifications`，`CallResult::take` 用 60s 等待作为防挂死保护并记录测试失败；`ClangdLSPServerTests.cpp` 的 `LSPTest` fixture 用 `MockFS` + 进程内 `ClangdLSPServer::run` + `start()`/`stop()`。
  - `ClangdLSPServerTests.cpp:ShutdownDuringRename`：在 rename 在飞时直接 `shutdown`+`exit`+停止 server，只断言有响应且不崩（回归 issue）；`CompletionOutOfRangePosition`：越界行号请求必须返回响应而不是崩。
  - `JSONTransportTests.cpp:StandardDense`、`DelimitedPretty`、`EndOfFile`：以预置输入/输出缓冲区驱动 transport，覆盖标准 `Content-Length` 流、pretty 分隔风格、EOF 结束；测试夹具用 `fmemopen`，Windows/旧 macOS 直接不编译该分支。
- `research/notes/A-clangd-libclang.md` §4.4/§4.10 的隔离原则（当前决策 D47/D59：暂不做、未来再考虑）：
  - 默认单测不需要 clangd；`enabled=false` 时 `app` 不创建 resolver、不启动 goroutine、不 `LookPath`、不读 clangd 文件；
  - precision 包用 `net.Pipe` 假 LSP server + fake resolver 做契约测试；
  - 真实 clangd 测试用 `exec.LookPath` 找不到就跳过，不进入默认 CI 必需项，只做可选 smoke；
  - 版本兼容矩阵（clangd 17–23）单独跑；编码/位置转换单独测；
  - 结果只用于单次查询，写 `Evidence`，不写回 `FileFacts`/SQLite；失败一律回退纯 Go。

---

## 2. 测试架构总结

### 2.1 两家的共同结构与差异

| 维度 | grepnavi | poly-lsp-mcp | 对 lwclangd 的结论 |
|---|---|---|---|
| 主要驱动方式 | 进程内 server + `io.Pipe` 手写帧；辅以直接调用 handler/dispatch | 进程内 `Registry`/`Serve`/HTTP；辅以真实二进制 stdio e2e | `internal/lsp` 以进程内 `net.Pipe` + 真实 `go.lsp.dev/jsonrpc2`/`protocol` 栈为主；少量白盒用于不可在线观测的状态 |
| 外部依赖替身 | 假项目目录；`rg`/`gtags` 不存在时 `t.Skip` | 测试二进制自身作为假子 LSP；真实 clangd/gopls 缺失时 skip | `internal/lsp` 只用 fake `Service`，不碰 `analysis`/SQLite/FS；外部二进制只在可选的未来 precision smoke 中出现 |
| 并发控制方式 | 直接占满 `s.sem`、预写 `s.cancels`，用 channel/`wg`；也有 5ms 轮询 | 大量 `time.Sleep`/轮询/真实计时；包级变量缩短等待 | 借“占满槽位制造排队”的确定性手法，但用 fake `Service` 的 channel gate 和注入时钟，不用 sleep/包级变量 |
| e2e 组织 | 没有真实二进制 LSP e2e（测试基本都在进程内） | 真实二进制 daemon/proxy e2e，`testing.Short()` 跳过构建，隔离 home，失败打印日志 | `app`/`cmd` 承担少量 stdio 真实二进制 e2e；`internal/lsp` 不重复 e2e |
| 能力/转录 | 没有 capability 快照或 golden；直接断言解码后的 JSON 字段 | 没有 golden；断言 HTTP/JSON 结果与日志通知 | lwclangd 保留显式 golden：capabilities 快照 + 协议转录；normalize 易变字段 |
| 语料/基准 | 环境变量门控 corpus 测试 + 基线 JSON + 容差；`measure` 同类做法在 poly | `//go:build measure` 的测量测试只打日志，不做紧阈值断言 | 语料评估放 nightly/独立任务；PR 只跑确定性 fixture；benchmark/RSS 独立门禁 |
| 上游测试的薄弱点 | framing 仅单帧；无 golden/能力检查；超时只查 deadline；少数耗时断言 | 依赖真实时间与包级计时变量；Unix socket/daemon 架构不适配 Windows；重试只针对 HTTP 语义 | 这些正是 lwclangd 测试矩阵要补齐的部分 |

### 2.2 `internal/lsp` 测试夹具建议

1. **包内测试（`package lsp`）**：只测无法从线上观察或不值得走完整帧的内部不变量：默认值（`maxInFlight=4`、`requestTimeout=15s`）、取消注册表清理、请求 context 派生、帧写入串行化、错误映射函数。避免把业务处理器写成白盒测试。
2. **包外测试（`package lsp_test`）**：主战场。`net.Pipe` 或内存 `io.Pipe` 连接 `Serve`/构造的 server，使用真实 `go.lsp.dev/jsonrpc2` + `protocol` 类型；fake `Service` 实现 `lsp.Service`（`Definition`/`Implementation`/`Declaration`/`Hover`/`DocumentSymbols`/`WorkspaceSymbols`/`DidOpen`/`DidChange`/`DidClose`）。fake 提供：每方法可替换函数、调用按序记录、入口/释放 channel gate、观察 `ctx` 的 deadline/取消、可返回预置错误。
3. **导入方向注意**：若 fake `Service` 放在 `internal/testkit`，`testkit` 必须 import `internal/lsp` 才能实现接口；此时只有 `lsp_test` 包外测试能 import `testkit`，包内测试若也 import 会形成测试循环。建议：主 fake 放 `internal/lsp` 测试文件或独立的 `internal/testkit/lspfake`（需确认 archtest 允许 testkit 只被 `_test.go` 引用），包内白盒测试用最小本地 fake。此项列入未决问题。
4. **确定性时间**：构造函数注入 `requestTimeout`（默认 15s）和时钟/定时器工厂（或仅注入 timeout，超时由 fake `Service` 等 `ctx.Done()` 触发）。测试不等待真实 15s；默认值单独断言。不要用 `time.Sleep` 作为同步，channel/barrier 优先，超时仅作防挂死保护（`t.Cleanup` 关闭 pipe、取消 ctx、等 server 退出）。
5. **wire 客户端 helper**：能发送原始字节（测试非法帧/分片）和语义帧（测试正常请求）；后台读帧并按 ID 分发给等待者；能在一条写中批量发送多条消息以固定顺序；记录所有服务端通知；对“不应有响应”的通知断言无输出（用短超时/drain，不靠 sleep）。
6. **golden helper**：规范化后写/比对 `testdata/transcripts/*.json`，显式 `-update` 才覆盖；能力快照与请求转录分开文件，便于 diff 定位。
7. **超时/清理**：每个测试独立的 server、pipe、fake；`t.Cleanup` 中关闭连接并等待 server goroutine 退出（带 deadline），防止 goroutine 泄漏掩盖问题；`-race` 下全量运行。

---

## 3. 采纳 / 借鉴 / 拒绝表

| # | 来源与做法 | 决策 | 理由 | 落点/替代 |
|---|---|---|---|---|
| 1 | grepnavi：进程内 server + 手写 `Content-Length` 帧驱动（`lsp/lifecycle_test.go:runServer`、`lsp/concurrency_test.go:safeBuf`/`frame`） | 【采纳】结构 | 不依赖编辑器/外部进程，能验证真实协议边界；lwclangd 传输用 `jsonrpc2`，测试走真实库组合 | `internal/lsp` 包外测试 |
| 2 | grepnavi：生命周期乱序拒绝、非法参数、初始化前 `-32002`、shutdown 后 `-32600`（`TestLifecycleRejectsOutOfOrderRequests`、`TestMalformedParamsReturnInvalidParams`） | 【采纳】并补齐 | D56 要求的状态机；上游缺 `-32601`、EOF、exit 语义、并发 initialize、通知生命周期 | `internal/lsp` 生命周期/错误码矩阵 |
| 3 | grepnavi：shutdown 时仍读取消、shutdown 等待放独立 goroutine（`TestShutdownStillReadsCancellations`、`lsp.go:run`） | 【采纳】 | 否则 in-flight 请求无法取消，shutdown 可能永久卡住；和 LSP 客户端行为一致 | `internal/lsp` shutdown 矩阵 |
| 4 | grepnavi：取消口在启动请求 goroutine 前注册（`TestCancelArrivingRightAfterTheRequest`、`serveRequest`） | 【采纳】语义；测试方式改造 | 防止紧随请求的 cancel 被当成未知 ID；白盒读 `s.cancels` 不可移植，改为槽位占满/队列取消的黑盒验证 + 包内顺序测试 | `internal/lsp` 取消矩阵 |
| 5 | grepnavi：通知在读循环同步应用，打开缓冲区优先（`TestDocumentSymbolsFollowTheOpenBuffer`、`completion.go:handleDidOpen`） | 【采纳】顺序原则 | 保证后续请求看到最新文档；语义正确性由 workspace/analysis 测，这里只测调用顺序与转发 | `internal/lsp` 通知顺序矩阵 |
| 6 | grepnavi：URI 特殊字符/Windows 盘符/UNC 往返（`TestFileURIRoundTripWithSpecialCharacters`、`TestURIRoundTrip`） | 【采纳】并扩展 | D26/D27 硬约束；上游只覆盖少量字符，且 Windows 分支未在 Linux 执行 | `internal/lsp` URI 矩阵 + 原生 Windows CI |
| 7 | grepnavi：UTF-16 列转换测试（`TestWordAtPositionUTF16`、`TestMacroTokensUTF16Column`） | 【采纳】并扩展 | 只测 BMP 不够，必须覆盖非 BMP 代理对、CRLF、EOF、越界、增量编辑范围 | `internal/lsp` + `internal/text` |
| 8 | grepnavi：注释/字符串/关键字守卫与耗时断言（`TestCommentWordsAnswerEmptyThroughTheHandlers`、`TestKeywordsAreNotLookedUp`） | 【借鉴】语义；【拒绝】位置与耗时断言 | 守卫值在省查询，但 C 关键字/注释识别不属于 `internal/lsp`；`<200ms` 断言易抖动。应放在实现守卫的边界（`analysis` 或薄适配器）并用“fake Service 调用次数为 0”代替墙钟 | 语义测试归 T5/analysis |
| 9 | grepnavi：标识符范围而非整行（`TestDefinitionRangesPointAtTheSymbol`、`TestSymbolRangesAcrossAnswers`） | 【借鉴】结果映射 | 范围计算是分析层职责；lsp 只验证 `Location`/`Range` 保真映射、空结果表示和顺序 | `internal/lsp` 结果映射用例 |
| 10 | grepnavi：`features_test.go` 的局部高亮、成员收窄、折叠、codeLens、签名帮助等 | 【拒绝】放进 `internal/lsp`；【借鉴】用例思想给 analysis | `lsp` 不得依赖语义实现；折叠/codeLens/签名帮助不在一期能力 | T5 语义测试；二期再评估协议 |
| 11 | grepnavi：`TestInactiveRegionsAreNotifiedOnOpen` 的服务端主动通知 | 【借鉴】通知闭合/方法命名隔离 | lwclangd 有 `$/progress` 等通知需闭合；自定义方法不能污染标准请求空间 | `internal/lsp`/`app` 通知用例 |
| 12 | grepnavi：环境变量门控语料 + 基线 JSON + 容差 + 显式写入（`TestCorpusEditorAnswers`、`TestCorpusPrecision`） | 【借鉴】整体设计 | 适合真实嵌入式语料评估；不在 PR `lsp` 单测中运行；基线时间只记录 | T4/T5 语料评估、nightly |
| 13 | poly-lsp-mcp：daemon/Unix socket/HTTP/共享服务架构与蓝绿升级 | 【拒绝】一期 | 一期 stdio 单进程、Windows/Linux；Windows 无对应 daemon/peercred 方案；增加复杂度 | 仅作未来可选进程后端参考 |
| 14 | poly-lsp-mcp：单一锁/身份/状态所有权、stale vs live 资源（`identity_test.go`、`TestListenUnixReclaimsStaleSocket`/`RefusesLiveSocket`、`TestStateCarriesBuildAndIsRemovedOnlyByItsOwner`） | 【借鉴】概念 | 未来若管 clangd 子进程，需要单例/清理边界；当前无 Unix socket/daemon | 未来 `internal/precision/clangd` 测试 |
| 15 | poly-lsp-mcp：空闲退出、grace、LRU、配置等价重建（`lifetime_test.go`、`TestRegistry*`、`options_test.go`） | 【借鉴】生命周期分层与配置等价 | 单进程 stdio 无 daemon 生命周期，但未来子进程 idle 回收、配置重载可复用；改用注入 Clock | 未来 precision/workspace |
| 16 | poly-lsp-mcp：断开重连时只重试只读调用，编辑不重试并明确告知（`TestProxyRetriesOnlyReadOnlyCallsAcrossALostDaemon`） | 【借鉴】重试边界 | 未来 precision 全部是只读请求，可安全重试一次；非幂等操作（若二期编辑）绝不能静默重试 | 未来 precision 客户端 |
| 17 | poly-lsp-mcp：`debug.SetMemoryLimit`/`GOMEMLIMIT` 与自动内存策略纯函数测试（`memlimit_test.go`） | 【借鉴】策略测试方式 | 资源策略应为纯函数表驱动；lwclangd 的 Go 内存限制与 clangd RSS 监控不同，真实 RSS 测量放 `measure`/nightly | 未来资源策略 |
| 18 | poly-lsp-mcp：测试二进制 re-exec 作假子 LSP（`lsp_off_test.go:TestMain`/`runFakeLSP`） | 【借鉴】未来 precision 测试 | 无需安装 clangd 即可测子进程握手/崩溃/超时/取消；当前无子 LSP | 未来 `internal/precision` 测试 |
| 19 | poly-lsp-mcp：真实二进制 e2e，`testing.Short` 跳过构建，隔离 home/env，失败收集日志，`t.Cleanup` 杀进程 | 【采纳】 | 与 TEST_STRATEGY §3.11 一致；lwclangd 用 `serve --stdio` 而非 proxy/daemon | `internal/app` e2e |
| 20 | poly-lsp-mcp：包级变量缩短计时、`time.Sleep`/轮询、真实时间截止 | 【拒绝】 | 违反 D42 与 TEST_STRATEGY §4.6；并行/慢机器上不稳定 | 注入配置/Clock、channel gate |
| 21 | clangd/LLVM：进程内 `LSPClient` 配对 ID/通知、`ShutdownDuringRename`、`JSONTransportTests` 的标准/分隔/EOF 流 | 【借鉴】 | 仅借测试 harness 与回归场景；不把 clangd 作为默认依赖，不复制其测试代码 | 未来 precision 测试；`internal/lsp` 自研类似 harness |
| 22 | clangd：真实 clangd 常驻/默认调用 | 【拒绝】当前 | D47/D59 暂不做；默认 CI 不要求 clangd；只有未来隔离包 + `LookPath` 跳过的可选 smoke | 未来可选 smoke |

---

## 4. 针对 lwclangd `internal/lsp` 的具体测试用例矩阵

> 说明：以下均为**建议用例**，不是上游测试名；fake `Service` 指实现 `internal/lsp.Service` 的测试替身。每个用例都必须能独立运行、不依赖包级状态、可在 `-race` 下运行。上游依据列只在直接对应时标注。

### 4.1 Framing（帧与传输）

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| F1 | 单条合法帧 | 写一个 `Content-Length` + JSON 请求（initialize） | 收到 JSON-RPC 响应；帧头长度等于响应体字节数；`jsonrpc:"2.0"`、`id` 回显 |
| F2 | 一条 write 连续多条消息 | initialize、didOpen、definition、shutdown、exit 依次拼接后一次写入 | 按顺序处理；通知不产生响应；所有请求有响应；exit 后服务退出 |
| F3 | 分片读 | 把帧头、`\r\n\r\n`、JSON 体分别按 1 字节/任意边界分多次写入 | 行为与完整写入一致，不在帧未完整时提前分发 |
| F4 | UTF-8 字节长度 | 请求参数含中文/emoji；`Content-Length` 按字节数写；另测按 rune 数写错的帧 | 正确帧被解析；错误长度导致协议错误/连接关闭，不越界读、不吞下一帧 |
| F5 | 头变体 | 多个头（含 `Content-Type`、大小写不同的 `Content-Length` 若库接受）、空行前多一个 `\r\n`、头字段前后空白 | 按约定接受或明确拒绝；行为固定并有测试，不崩溃 |
| F6 | 非法头/缺长度 | 非数字/负数长度、重复 `Content-Length`、缺 `Content-Length`、没有空行 | 返回/关闭策略确定（应为 JSON-RPC 错误或关闭连接）；无 panic；不阻塞读循环 |
| F7 | 非法 JSON/JSON-RPC | 合法长度但 body 不是 JSON、缺 `method`、`jsonrpc` 非 `2.0`、批量数组、`id` 为 null | 按策略返回 `-32700`/`-32600` 或关闭；错误不带 `result`；无 panic |
| F8 | 超大帧/头部 | 超过配置上限的长度或超长头 | 在分配大缓冲前拒绝；返回错误/关闭；进程内存不失控（上限应有测试常量） |
| F9 | EOF 位置 | 消息之间 EOF、头中间 EOF、body 中间 EOF、shutdown 回复后 EOF | 消息间：按退出策略处理（见 L 系列）；截断帧：返回错误/取消 in-flight；不 panic、不挂死 |
| F10 | ID 类型与回显 | 数字 ID、字符串 ID、看起来像数字的字符串 ID；错误响应和取消匹配 | 响应原样回显类型；`1` 与 `"1"` 不混淆；取消按同类型匹配（按 JSON 语义） |
| F11 | 单写者 | 并发发起多个请求/通知，fake 快速返回；同时服务端发通知 | 所有输出帧完整、可逐帧解析、无交错/撕裂；`-race` 通过 |
| F12 | stdout 纯净性 | 在 `lsp` 层包装 writer 记录非帧字节；构造正常/错误/取消路径 | 生产路径只写协议帧；日志不得写入协议流（日志走 `slog` stderr，由 `app` e2e 再验证） |
| F13 | 帧解析 fuzz | 对任意字节/任意分片序列作为输入，带最大消息长度与超时 | 不 panic、不无限循环、不超限分配；允许正常返回协议错误/EOF |
| F14 | JSON 参数 fuzz | 对请求 `params` 做任意 JSON 输入（位置/URI/范围/编辑） | 不 panic；错误码符合策略；`-race` 下无数据竞争 |

### 4.2 生命周期

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| L1 | initialize 前请求 | 未 initialize 时对 definition/hover/documentSymbol/workspaceSymbol 等逐一请求 | 全部返回 `-32002`；fake 未收到调用 |
| L2 | 正常初始化 | 发 `initialize`，再发 `initialized` 通知 | initialize 有 `result.capabilities`；`initialized` 无响应；状态变为已初始化；fake 未因 initialized 被调用 |
| L3 | 重复 initialize | 已初始化后再发 initialize | 返回 `-32600`；不重置状态/能力；不重复初始化 fake |
| L4 | 连续两次 initialize 背靠背 | 同一 write 发两个 initialize | 读循环串行处理：第一个成功、第二个 `-32600`；状态只初始化一次 |
| L5 | initialize 参数错误 | 缺失 `rootUri`（或按实现决定必填字段）、错误类型、缺 `params` | 按策略返回 `-32602` 或使用默认根；失败的 initialize 不进入已初始化状态，随后合法 initialize 仍可成功 |
| L6 | initialize 后、initialized 前请求 | initialize 响应后立即发 definition（未发 initialized） | 策略固定（建议按 LSP 允许处理）；测试记录并锁定行为，不因 fake 时序改变 |
| L7 | 未知方法 | 已初始化后发 `textDocument/completion` 或任意 `foo/bar` | 返回 `-32601`；能力中未声明；fake 未调用 |
| L8 | shutdown 后请求 | 收到 shutdown 结果后再发 definition，再发 exit | 请求返回 `-32600`，不调用 fake；exit 无响应并使服务正常退出 |
| L9 | exit 在 shutdown 前 | 未 shutdown 直接发 exit | 不回复；返回约定的退出状态/错误（`app` 映射非零退出码）；in-flight 被取消；无 panic |
| L10 | shutdown 后 exit | 正常 shutdown 回复后发 exit | 服务返回 nil/正常退出；提前发送的 shutdown 回复已写完 |
| L11 | EOF 语义 | 分别在初始化前、初始化后、shutdown 后、shutdown 请求在飞时关闭连接 | 返回约定错误/正常退出；in-flight 被取消或完成；不挂死；资源由调用方清理 |
| L12 | 通知生命周期 | 初始化前发 didOpen/didChange/didClose/didSave/initialized；初始化后发未知通知、畸形参数通知 | 初始化前通知被忽略（不调用 fake、不产生响应）；未知通知被忽略；畸形通知不崩溃，策略固定（忽略或关闭） |
| L13 | initialize 前未知方法 | 未初始化发 `foo/bar` | 生命周期检查优先：返回 `-32002`（而不是 `-32601`），除非实现有不同且已文档化的优先级 |
| L14 | 重复 shutdown | 已 shutdown 再发 shutdown | 返回 `-32600`（或按 LSP 约定固定策略）；不重复等待/回复两次 |
| L15 | shutdown 以通知形式到达 | 发无 ID 的 shutdown | 不改变状态（或按策略忽略）；不产生响应；测试锁定行为 |
| L16 | 消息在 exit 后到达 | exit 后继续写合法帧（若连接尚未关闭） | 服务已退出，不再调用 fake、不再输出帧；写端得到关闭/错误而非服务端 panic |

### 4.3 错误码与错误映射

| 编号 | 场景 | 触发方式 | 断言 |
|---|---|---|---|
| E1 | 解析错误 | 非法 JSON body | `-32700`（或库约定的关闭行为）；无 `result`；连接状态符合策略 |
| E2 | 非法请求 | 缺 `method`/非法 `jsonrpc`/batch 数组 | `-32600`；响应结构完整 |
| E3 | 方法不存在 | 未知方法（已初始化） | `-32601`；能力未声明该方法 |
| E4 | 参数结构错误 | params 为数组/null/字符串；缺 `textDocument`/`position`；URI 非字符串；位置字段类型错误 | `-32602`（表驱动逐方法）；fake 未调用 |
| E5 | 位置/URI 边界参数 | 负 line/character、超出文件范围、非法 URI 语法、非 `file` scheme | 按统一策略：`-32602` 或空结果（必须文档化并测试）；不 panic |
| E6 | 服务取消 | fake 返回 `context.Canceled`；或请求 ctx 被 cancel | 客户端主动 cancel → `-32800` |
| E7 | 服务超时 | fake 在注入的 deadline 后返回 `context.DeadlineExceeded`，或服务端强制超时 | `-32802`（服务器超时）；不是 `-32800` |
| E8 | 内部错误 | fake 返回普通 `error` | `-32603`；错误消息稳定/不泄露绝对路径、SQL、堆栈；不把错误变空结果 |
| E9 | 取消优先于服务错误 | fake 阻塞到 ctx 取消后返回其他错误 | 响应仍是 `-32800`（取消/超时原因优先，策略固定） |
| E10 | 错误响应形状 | 对以上每种错误 | `id` 存在且类型一致；有 `error.code`/`error.message`；无 `result`；通知永远不产生错误响应 |
| E11 | 成功响应形状 | 结果为 nil/空切片/多候选 | 始终有 `result` 字段（可为 `null`/`[]`）；无 `error`；语义为空由上层决定，不伪造“找到” |
| E12 | panic 防护 | fake 或映射逻辑 panic（若实现 recover） | 服务不崩；返回 `-32603`；后续请求仍可服务；若不做 recover，则明确测试进程会崩并文档化限制 |
| E13 | 错误码常量回归 | 包内直接构造错误映射 | 常量值 `-32600/-32601/-32602/-32603/-32002/-32800/-32802` 固定；避免与 LSP 规范偏移 |

### 4.4 取消竞态

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| C1 | in-flight 取消 | fake 进入后阻塞并监听 `ctx.Done()`；测试收到入口信号后发 `$/cancelRequest` | fake 观察到 `ctx.Err()==context.Canceled`；客户端只收到一个 `-32800`；无第二个响应 |
| C2 | 排队取消（核心竞态） | 用 4 个阻塞 gate 占满 `maxInFlight`；发第 5 个请求，再发 cancel；释放 4 个 | 第 5 个不进入 fake；返回 `-32800`；取消表清理；后续新请求可用满 4 个槽位 |
| C3 | 取消先于 goroutine 启动的证明 | 包内测试：在注册/启动边界使用可注入 hook，或构造等价的等待 gate；确认 cancel 已登记后才允许 fake 入口 | 取消不会因“goroutine 还没跑”而丢失；不依赖 `time.Sleep` 猜测竞态 |
| C4 | 未知 ID 取消 | 发 `$/cancelRequest` 指向不存在的 ID（数字和字符串各一） | 无响应、无错误、服务继续处理后续请求 |
| C5 | 已完成后取消 | 请求已返回后发同 ID 取消；再用该 ID 发新请求 | 旧取消不产生副作用；新请求正常响应；无残留取消项 |
| C6 | 重复取消 | 对同一 in-flight ID 连发多次 cancel | 只产生一个 `-32800`；后续 cancel 被忽略；无 panic |
| C7 | ID 类型匹配 | 数字 `7` 与字符串 `"7"` 分别请求/取消 | 取消只作用于同 JSON 语义的 ID；混淆场景有明确结果 |
| C8 | 取消与完成同时发生 | fake 在 cancel 前后不同步点返回结果；多次重复/并发运行 | 不变量：每个请求恰好一个响应；若响应成功则不含错误，若取消生效则 `-32800`；`-race` 无数据竞争 |
| C9 | 取消无响应服务 | fake 永久忽略 ctx（仅由测试在 cleanup 释放） | 若服务端按超时/取消主动回复：及时得到 `-32800`；后续 fake 返回时结果被丢弃、无重复帧；否则应明确记录为已知限制 |
| C10 | 取消与超时 | 同一请求同时接近 deadline 与 cancel | 优先级固定（建议客户端取消优先或按 ctx 原因）；错误码只有一个；无重复回复 |
| C11 | 畸形取消通知 | 无 ID、ID 类型错误、非对象 params | 忽略该通知；无响应；服务不崩 |
| C12 | 取消竞态压力 | 多 goroutine 并发请求 + cancel + 通知（fake 用 gate 可控） | `-race` 通过；取消表不增长；槽位计数在测试结束后归零 |

### 4.5 并发上限与超时

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| Q1 | `maxInFlight=4` 上限 | fake 阻塞 4 个请求；发第 5 个；逐个释放 | fake 的最大并发数为 4；第 5 个在槽位释放前不进入 fake；释放后进入并正确响应 |
| Q2 | 默认值回归 | 包内构造默认 server / 配置函数 | `maxInFlight=4`、`requestTimeout=15s`（常量或注入默认值）；不靠等待 15s |
| Q3 | 排队顺序 | 4 个占满后发第 5/6 个，依次释放 | 排队请求都执行且不丢；是否严格 FIFO 按实现策略断言（建议 FIFO 并测试） |
| Q4 | 排队超时 | 4 个占满；第 5 个设置短超时（注入时钟），在排队期间到期 | 第 5 个不进入 fake，返回 `-32802`；释放后槽位/计数正常 |
| Q5 | 请求期限注入 | 注入 `requestTimeout=T` 与假时钟；fake 记录 `ctx.Deadline()` | deadline 等于请求开始/接收时点 + T（明确是否包含排队时间并测试）；默认值不依赖真实时间 |
| Q6 | 服务忽略 ctx 时超时 | fake 阻塞且不监听 ctx；假时钟推进过 T | 服务端按策略回复 `-32802` 并释放槽位；fake 稍后返回不产生第二帧 |
| Q7 | 超时与内部错误竞争 | fake 在 deadline 后返回普通错误 | 返回 `-32802`（超时原因），不把之后的服务错误当成功/内部错误重复回复 |
| Q8 | 慢请求不阻塞快请求（若双信号量） | 4 个 definition 阻塞；发 hover | 若 D56/§4.3 的“不阻塞 hover”通过独立配额实现：hover 立即响应，不被慢槽位占满；若共用 4 槽：记录为有界排队，并把“不阻塞”要求列为待定（见未决问题） |
| Q9 | 并发 initialize/shutdown | 多个 initialize/shutdown/请求交错发送 | 生命周期状态只按读循环顺序变化；无竞态；shutdown 后无新 fake 调用 |
| Q10 | Serve ctx 取消 | 取消传给 `Serve` 的父 ctx | 读循环退出；in-flight ctx 被取消；所有 goroutine 在 deadline 内退出；无泄漏 |
| Q11 | 通知与请求并发 | 请求阻塞在 fake 时发 didOpen/didChange | 通知仍被读循环处理（若读循环未被同步通知本身阻塞）；后续请求看到新状态；`-race` 通过；明确通知处理是否允许阻塞读循环 |
| Q12 | 槽位泄漏回归 | 混合成功/错误/取消/超时/排队取消后，再做一轮 4 并发请求 | 仍能同时跑满 4 个；超过 4 个会被限制；无永久占用 |

### 4.6 shutdown

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| S1 | 无 in-flight 的 shutdown | 已初始化后直接 shutdown | 立即返回 `result:null`；不调用 fake；状态变为 shutting down |
| S2 | shutdown 等待 in-flight | fake 阻塞一个请求；发 shutdown | shutdown 响应在 in-flight 响应之后到达（或至少不早于其完成）；期间不发新请求；不调用 fake 新请求 |
| S3 | shutdown 等待期间可取消 | 接 S2，在收到 shutdown 前发 `$/cancelRequest` | in-flight 返回 `-32800`；随后 shutdown 回复 `null`；证明读循环未被等待阻塞 |
| S4 | shutdown 期间新请求 | in-flight 尚未完成时发 definition | 返回 `-32600`；fake 未调用；不影响已有 in-flight |
| S5 | shutdown 期间通知 | in-flight 期间发 didOpen/didChange/cancel | 按 LSP 与实现策略：cancel 必须处理；文档通知至少不崩溃并记录行为（建议忽略或应用后不再启动请求） |
| S6 | shutdown 与多 in-flight 顺序 | 4 个 in-flight 由 gate 控制；发 shutdown；逐个释放 | 所有 in-flight 响应都先于 shutdown 响应写出；没有响应丢失/重复；shutdown 只回复一次 |
| S7 | second shutdown | 已 shutdown 再 shutdown | `-32600`（策略固定）；不重复等待 |
| S8 | shutdown 后 exit | 收到 shutdown 结果后 exit | `Serve` 正常返回；无遗留帧写出；连接清理 |
| S9 | shutdown 请求在飞时 exit | shutdown 等待 in-flight 时直接发 exit | 按 LSP 约定：exit 使服务尽快退出；应取消/终止 in-flight 并清理，不永久挂住；与 S3 的行为差异有明确测试 |
| S10 | shutdown 后 EOF | shutdown 回复后关闭连接（不发 exit） | 正常返回/按策略返回错误；无 goroutine 泄漏 |
| S11 | shutdown 被当作通知 | 无 ID 的 shutdown | 不进入 shutting down 状态；不产生响应（策略固定） |
| S12 | 在飞请求忽略 ctx 时 shutdown | fake 忽略 ctx 并阻塞；shutdown 后客户端不再 cancel | 记录为风险用例：若实现无内建超时则 shutdown 等待；测试要么证明有上限，要么明确该限制并建议调用方先 cancel/超时 |

### 4.7 通知顺序

| 编号 | 场景 | 驱动/fake 行为 | 断言 |
|---|---|---|---|
| N1 | didOpen → 请求 | 发 didOpen 后紧接着发 definition；fake 在 DidOpen 记录内容、Definition 读取状态 | fake 调用顺序为 DidOpen 先于 Definition；Definition 看到最新内容；无 sleep |
| N2 | didChange 全量替换 | didOpen `A`，didChange 全文 `B`，再 definition | fake 收到 `DidChange` 在 Definition 之前；请求使用 `B`；全量更新取最后一个 `contentChanges` 项 |
| N3 | didChange 多 contentChanges | 单项/多项全量变更、空 `contentChanges` | 按约定取最后一项/忽略空变更，策略固定并测试；不崩溃 |
| N4 | didClose → 请求 | didOpen 后 didClose，再 definition | fake 先收到 DidClose；后续请求不再假设 overlay 存在（由 fake 状态验证） |
| N5 | 未打开就 didChange/didClose | 不发 didOpen 直接发变更/关闭 | 不崩溃；按策略忽略/报错（通知无响应）；行为固定 |
| N6 | didSave | 已打开文档发 didSave | 不产生响应；接受并忽略或按实现转发；不影响后续请求；能力声明与实际处理一致 |
| N7 | 通知在一条 write 中先于请求 | 将 didOpen+didChange+definition 拼成一个写操作 | 读循环按序处理；请求观察最终内容；响应帧顺序不依赖 fake 返回顺序的断言用按 ID 收集 |
| N8 | 通知与 in-flight 请求交错 | 请求 A 阻塞在 fake；期间发 didOpen B | 读循环仍能处理通知（除非有意同步阻塞）；B 生效；A 的取消/完成不破坏 B；`-race` 通过 |
| N9 | 重复 didOpen | 对同一 URI 连续 didOpen 不同内容 | 以最新内容为准（或按约定拒绝重复）；fake 收到顺序明确；不产生陈旧覆盖 |
| N10 | shutdown/exit 与通知顺序 | shutdown 回复后发 didOpen，再发 exit | didOpen 在 shutting down 后被忽略/不调用 fake；exit 正常结束；无额外响应 |
| N11 | 进度通知闭合 | fake/服务端发出 begin/report/end（若由 lsp 层注入） | wire 上 begin→report*→end 顺序正确；token 一致；错误/取消路径也 end；end 后无 report；不与响应帧交错 |
| N12 | 通知无响应 | 对每个通知方法（initialized、didOpen、didChange、didClose、didSave、cancel、exit、未知） | 客户端读不到任何带 id 的响应；未知通知不触发错误响应 |
| N13 | 文档版本 | 若请求/通知带 version，fake 记录传入值 | lwclangd 只做协议层透传/策略判断；版本单调/陈旧处理策略明确并有测试（若一期不校验则记录） |

### 4.8 URI 与 UTF-16

**URI**

| 编号 | 场景 | 驱动 | 断言 |
|---|---|---|---|
| U1 | 普通绝对路径往返 | Linux `/tmp/.../a.c`、Windows `C:\...\a.c` | `PathToURI` 与 `URIToPath` 往返一致；URI 为 `file://`；路径分隔符正确 |
| U2 | 特殊字符 | 路径含空格、`#`、`%`、`?`、`+`、`&`、`=`、`:`、`@`、非 ASCII（中文/日文）、Emoji | `#`/`?`/`%` 等被正确转义，不被当作 fragment/query；文件名字面百分号可往返；不留下未转义空白/非 ASCII（按 URI 规范） |
| U3 | Windows 盘符 | `C:\work\a.c` → `file:///C:/work/a.c`；接收 VSCode 风格 `file:///c%3A/work/a.c` | 往返一致；大小写在路径层按 D27 处理（不在此处折叠 `path_key`）；不丢掉盘符 |
| U4 | UNC | `\\server\share\dir\x.c` ↔ `file://server/share/dir/x.c`；含空格/非 ASCII 的 UNC | 保留 authority/host 与共享名；往返一致 |
| U5 | 本地 authority | `file://localhost/path/x.c`、`file:///path/x.c` | 统一映射到本地路径；不把 `localhost` 当 UNC host |
| U6 | 非 file/非法 URI | `untitled:Untitled-1`、`git:/...`、非法百分号编码、空 URI | 按策略返回 `-32602`/空结果；不 panic；不读 FS |
| U7 | 路径规范化边界 | `.`/`..`、尾斜杠、混合分隔符、符号链接路径（仅字面） | lsp 只做 URI/路径转换，不做 FS 解析/清洗；转换不丢信息；由 workspace 做 `path_key` |
| U8 | `rootUri`/`workspaceFolders` | `rootUri` 特殊字符、null/缺省、`workspaceFolders` 多根 | 一期单根策略固定（取第一个/拒绝多根并说明）；URI 转换与 U2 一致；不静默拼错路径 |
| U9 | 非 UTF-8 文件名 | 字面 GBK 字节无法直接进 URI；测试 UTF-8 文件名（Windows 原生） | 转换不 panic；Windows 原生 CI 验证；编码策略与 D26 一致 |

**UTF-16 位置与范围**

| 编号 | 场景 | 驱动 | 断言 |
|---|---|---|---|
| U10 | ASCII 位置 | 行首、标识符中间、行末、最后一个字符之后 | 位置↔字节偏移准确；光标在词尾仍可命中（策略与 analysis 一致，lsp 只透传字节偏移） |
| U11 | BMP 非 ASCII | 日文/中文注释或字符串后接标识符；多个字符 | 列按 UTF-16 code unit 计，不按 UTF-8 字节计；响应范围列正确 |
| U12 | 非 BMP 代理对 | emoji/数学符号（UTF-8 4 字节、UTF-16 2 units）在标识符前/行中；多个 | 位置转换按 2 个单位计；符号起止列正确；不产生 UTF-8 字节索引错位 |
| U13 | 代理对中间/非法列 | character 指向代理对第二个 unit；负值、超出 UTF-16 行长度 | 策略固定：拒绝 `-32602` 或夹取到边界并有测试；不 panic、不切出半个 rune |
| U14 | CRLF/换行 | 文件含 `\r\n`、空行、行尾无换行、混合 `\r\n`/`\n` | 行号与列按 LSP 行规则；`\r` 不进入行内列计数；EOF 位置准确；范围不包含下一行 |
| U15 | 越界/EOF | line=行数、负 line、行尾后字符、空文件、BOM 文件 | 按统一策略夹取到行尾或返回 `-32602`；U15 与 E5 一致；不越界访问 |
| U16 | 双向/单调性质 | 对合法字节偏移做 byte→(line,UTF-16 col)→byte 往返；按字节单调递增检查位置 | 合法偏移往返一致；列随字节偏移单调；UTF-8 BOM/CRLF 处理与 `internal/text` 契约一致 |
| U17 | 结果范围映射 | fake 返回字节范围（Symbol Span）跨越含 emoji 的行 | LSP `Range` 转换为 UTF-16 列；start/end 对应正确；不把行尾 `\r` 算入 |
| U18 | UTF-8 协商路径 | 客户端在 initialize 声明 `general.positionEncodings:["utf-8"]`（若实现协商），发同一位置 | 若声明 utf-8：按 UTF-8 偏移解释/返回，不误用 UTF-16；若一期只支持 UTF-16：不声明 utf-8，客户端强制 utf-8 时策略固定（忽略/拒绝） |
| U19 | 增量编辑范围（若/当支持） | Full 声明时发全量变更；切 Incremental 后发跨行/空范围/行尾/代理对边界的 range edit | Full 阶段按最后一个全量项处理；Incremental 的 range 转换精确；与 `Service.DidChange(edits)` 契约一致；全量→增量降级路径有单独用例 |
| U20 | 位置编码 fuzz/表驱动 | 对 `internal/text` 位置转换做表驱动 + fuzz 的交叉引用（lsp 不重复实现转换） | lsp 只调用 `internal/text`；不出现第二套 UTF-16 算法；越界/非法输入不 panic |

### 4.9 capabilities

| 编号 | 场景 | 驱动 | 断言 |
|---|---|---|---|
| P1 | initialize 能力快照 | 合法 initialize（客户端能力为空/缺省） | 返回的 `capabilities` 与 golden 完全一致（normalize 后）；只含已实现能力 |
| P2 | 已声明能力对应处理器 | 表驱动：definition/implementation/declaration/hover/documentSymbol/workspaceSymbol/documentHighlight/typeDefinition（若提供） | 每个声明 provider 的方法都返回成功响应（fake 提供结果）；不出现“声明了但 `-32601`” |
| P3 | 未声明能力被拒绝 | completion/signatureHelp/rename/references/semanticTokens/foldingRange/codeLens/callHierarchy/formatting 等 | 均未出现在能力中，且请求返回 `-32601`；fake 未调用 |
| P4 | 同步能力 | `textDocumentSync` 的模式与 `didOpen/didChange/didClose/didSave` 行为一致；Full（1）阶段不声明 Incremental | 能力值、文档变更处理、降级路径一致；切 Incremental 时同步更新 golden 和测试 |
| P5 | positionEncoding | 客户端不提供、提供 utf-16、提供 utf-8、提供多种 | 返回编码属于客户端支持且服务端实现的集合；默认 UTF-16；只声明真正实现的编码；与 U18 联动 |
| P6 | serverInfo | initialize 结果中的 `serverInfo.name`/`version` | name 固定；version 由构建信息注入，测试固定注入值；golden normalize version 或使用稳定测试值 |
| P7 | 客户端能力差异 | 客户端 capabilities 缺失、只有最小字段、带未知字段 | 服务端能力不因无关字段变化；`initializationOptions` 未知键忽略；不 panic |
| P8 | workspace 能力 | `workspaceFolders`/`rootUri` 支持声明与实际一致 | 若仅支持单根：能力不宣称多根支持，或明确拒绝多根；测试锁定 |
| P9 | 服务端主动请求 | 任何 initialize/请求流程中 | 一期不发 `client/registerCapability`/`window/workDoneProgress/create` 等未处理的服务器请求；若发送，测试客户端必须能应答（golden 中体现） |
| P10 | 能力变更回归 | 修改 capability 常量 | 必须同步更新 capability golden；普通测试不允许自动覆盖；CI diff 明确显示能力变化 |

### 4.10 golden transcript

| 编号 | 场景 | 输入/驱动 | 断言与 normalize |
|---|---|---|---|
| G1 | 初始化正常流 | initialize → initialized → didOpen → definition（单候选）→ shutdown → exit | 请求/响应 JSON 序列 golden；方法、ID 顺序、结果结构（URI `<ROOT>`、range）完整；exit 后无帧 |
| G2 | 空结果/多候选/未知/caveat | hover（Markdown/未知原因）、definition 多候选、documentSymbol 嵌套、workspaceSymbol、documentHighlight、typeDefinition 空 | 结果形状、顺序、标记/caveat 保留；空结果不伪装成命中；golden 只比语义字段 |
| G3 | 错误码转录 | 初始化前请求、`-32601`、`-32602`、fake 返回错误映射 `-32603` | 每条错误响应含 `id`/`code`/`message`（message 可 normalize 或只保留稳定前缀）；无 `result` |
| G4 | 取消转录 | 4 槽占满 + 排队请求 + cancel；或 in-flight cancel | 取消响应 `-32800` 与后续响应顺序固定（用 gate 排序）；只出现一次 |
| G5 | 超时转录 | 注入短 timeout/假时钟，fake 等 deadline | `-32802`；不出现真实时间戳；顺序确定 |
| G6 | shutdown 等待 | in-flight gate + shutdown + cancel + exit | 先 `-32800` 后 shutdown `null`；关闭前所有帧完整；顺序确定 |
| G7 | 通知/进度转录（若在 lsp 层） | didOpen 触发 begin/report/end（由 fake 驱动或 notifier 注入） | begin/end 成对闭合；token 一致；通知与响应无交错；end 后无 report |
| G8 | normalize 规则 | 所有 golden | ID 可用固定序列或按序替换；绝对路径/URI root 替换为 `<ROOT>`；Windows/Linux 分隔符统一或分平台 golden；进度 token 替换 `<TOKEN>`；版本替换 `<VERSION>`；JSON 键排序/缩进固定；无时间戳、耗时、临时目录、PID；文件换行 LF |
| G9 | 并发 golden | 多个请求并发 | 不把响应到达顺序写死为 golden；按 ID normalize/排序，或改为分别校验响应集合；只有顺序不变量（如 shutdown 在所有 in-flight 后）用 golden |
| G10 | 更新机制 | `go test ./internal/lsp -run TestGolden -update` | 正常运行只比对不覆盖；更新 diff 必须人工审查；能力 golden 与行为 golden 分开文件，避免能力变化掩盖响应变化 |

### 4.11 结果映射与其他测试（补充）

| 编号 | 场景 | 断言 |
|---|---|---|
| R1 | definition/implementation/declaration 结果 | fake 返回的 `[]Location` 原样映射；多候选顺序保留；空切片与 nil 的线上表示符合策略（`null` 或 `[]` 固定）；URI/range 转换正确 |
| R2 | hover | MarkupContent kind（markdown/plaintext）保留；内容中的签名/未知原因/证据标注不被截断；无结果时返回 `null` 或空结果按策略 |
| R3 | documentSymbol/workspaceSymbol | 层级/名称/kind/range/selectionRange 映射正确；workspaceSymbol 的限制/排序由 Service 决定，lsp 不重排；空结果正确 |
| R4 | documentHighlight/typeDefinition | highlight kind（Read/Write/Text）不被改成常量；typeDefinition 空结果表示正确 |
| R5 | 错误不吞 | fake 返回 error 时 lsp 返回错误响应；fake 返回空结果时 lsp 返回空结果；两者不在测试/实现中混为一谈 |
| R6 | 架构约束 | `lsp` 不 import `analysis`/`workspace`/`index/sqlite`/`parse`；`testkit` 不被生产代码 import；无 `init()`/包级可变状态（由 `internal/archtest` 检查） |
| R7 | 并发 race | 上述所有 wire 用例在 `go test -race ./internal/lsp` 下通过；每个测试自有 server/pipe/fake，不共享状态 |
### 4.12 优先级建议

1. **Phase 0 先落**：wire harness + fake Service + F1/F3/F6/F10/F11、L1/L2/L3/L8/L9/L10、E3/E4/E6/E7/E8、C1/C2/C4/C5、Q1/Q2/Q4/Q5、S1/S2/S3/S4/S8、N1/N2/N4/N12、U1/U2/U3/U10/U11/U12/U14、P1/P2/P3/P4、G1/G3/G4/G8。
2. **Phase 1 补**：U16/U17/U18/U19、Q8（双信号量定案后）、S9/S12、N11、P5/P8/P9、G2/G5/G6/G7/G9、F13/F14、R1–R7。
3. **不在 `internal/lsp` 做**：注释/关键字守卫、局部高亮作用域、成员收窄、折叠/codeLens/签名帮助、语料评估；分别落到 `analysis`、T5 语义测试、T4 语料/CI。

---

## 5. 未来进程边界测试建议（可选 precision / clangd 后端；当前不做）

> 前提：遵循 D47/D59 与 `research/notes/A-clangd-libclang.md`。**默认路径不得启动 clangd、不得 `LookPath`、不得读写 clangd 文件；默认单测不需要 clangd；真实 clangd 永不进入默认 CI 必需项。**

### 5.1 测试分层

| 层级 | 对象 | 替身/依赖 | 运行时机 |
|---|---|---|---|
| 纯策略单测 | `-j` 截断、nice、RSS/内存预算公式、退避序列、最大重启/隔离阈值、超时默认值 | 纯函数表驱动；注入时钟 | PR |
| 协议契约测试 | precision 客户端/监督器与假 LSP server 的初始化、请求映射、取消、超时、错误/回退 | `net.Pipe` 内存流 + 假 LSP server + fake resolver；不启动进程 | PR |
| 进程组件测试 | 子进程生命周期、stdin/stdout 帧、stderr 排水、崩溃/挂死/重启、epoch fencing、空闲回收、并发上限 | 测试二进制 re-exec 作为假 clangd（poly `lsp_off_test.go:TestMain`/`runFakeLSP` 模式）或小型 helper；使用真实 `os/exec` + pipes | PR（快、确定性、无网络）或 nightly（若依赖平台行为） |
| 可选真实 smoke | 真实 clangd 进程：启动、握手、一次 hover/definition、关闭/退出、失败回退 | `exec.LookPath("clangd")` 找不到即 `t.Skip`；独立 build tag/env 显式开启 | 可选/ nightly，不阻塞 PR |
| 版本/性能矩阵 | clangd 17–23 兼容性、RSS/延迟、长稳/空闲回收 | 独立任务、隔离环境、`measure` 风格只记录/宽阈值 | nightly/release |

### 5.2 具体建议用例

| 编号 | 场景 | 驱动/假实现 | 断言 |
|---|---|---|---|
| X1 | 默认关闭零副作用 | precision `enabled=false`，构造整个 app/lsp | 不 `exec`、不 `LookPath`、不创建子进程/goroutine、不读 clangd 文件；所有结果与纯 Go 路径完全一致（可用 fake resolver 断言未被调用） |
| X2 | 惰性启动 | 首次可委托请求前发 initialize/didOpen | 只在实际委托请求时启动；启动前无进程；失败时先纯 Go 结果可用 |
| X3 | 握手超时/失败 | 假子 LSP 拒绝 initialize、关闭 stdout、返回畸形帧、永不响应 | 按 `start_timeout` 失败；进入退避；连续失败达到上限后 quarantined；主流程纯 Go 继续；错误可见于 debug 日志/状态，不暴露给用户为崩溃 |
| X4 | 单请求超时与回退 | 假子 LSP 收到 hover 后 hang；或返回错误/空 | 达到 1.5s/3s（注入短超时）后回退纯 Go；结果标 `clangd-resolved` 只在成功时；失败结果不缓存为否定答案 |
| X5 | 取消传播 | 请求 ctx 取消/客户端 `$/cancelRequest` | 客户端向子进程发 `$/cancelRequest`（若实现）；本地 pending 清理；不等待挂死进程；超时后 watchdog kill+重启（未来设计） |
| X6 | 进程崩溃/退出 | 假子 LSP 在请求中途 exit/被 kill | 所有 pending 请求立即失败并回退；epoch 递增；旧 epoch 的迟到响应/缓存被丢弃；重启/退避行为确定 |
| X7 | 挂死检测 | 假子 LSP 不读 stdin 导致写阻塞、或不再写 stdout | 有界写/读超时；达到挂死宽限后 kill 并重启；测试不永久阻塞（带 deadline） |
| X8 | stderr 排水 | 假子 LSP 大量写 stderr | 父进程持续读取/丢弃/记录 stderr，子进程不会因管道满而阻塞；stderr 不混入协议 stdout |
| X9 | 并发/队列 | 默认 1–2 in-flight；超过直接回退或排队策略 | 子进程不会被并发请求压垮；等待请求有超时/取消；不阻塞纯 Go 快路径；最大并发有断言 |
| X10 | 空闲回收 | 注入假时钟，空闲超过 10min（测试缩短） | 发 `shutdown`→`exit`，超时后 kill；进程退出并被 `Wait` 回收；下次请求再惰性启动；有 in-flight 时不被回收 |
| X11 | 进程清理/zombie | 假子进程立即退出但暂不 `Wait`（对照 poly `TestPidAliveFalseForZombie`） | 存活判断不把 zombie 当活；`t.Cleanup` 保证 kill+Wait；父进程退出/测试失败不留下子进程 |
| X12 | 状态所有权 | 若引入状态/锁/缓存目录（非 Unix socket） | 只删除自己的状态（owner/epoch 匹配）；遗留 vs 存活资源区分；路径过长/相对路径/权限错误有测试 |
| X13 | 崩溃回滚/隔离 | 假子 LSP 连续崩溃；新版本启动失败 | 达到 `max_restarts` 后保持 quarantined；旧路径/纯 Go 始终可用；不会无限拉起（对照 poly `rollback_test.go`） |
| X14 | 只读重试边界 | 假子进程在请求中消失；重放查询 | 只读、幂等查询最多重试一次（或设计上限）；不产生重复副作用；若未来有编辑/非幂等请求，绝不自动重试，向调用方报告可能已应用 |
| X15 | 参数/证据映射 | 假 LSP 返回 clangd 扩展结果（如 `symbolInfo`、多位置、空结果） | 只收窄/裁剪已有候选，不发明未索引符号；每条结果带 backend/version/epoch/content hash/flags hash 证据；不写回 `FileFacts`/SQLite |
| X16 | UTF-16/编码转换 | 假 LSP 用 UTF-16 列返回含 emoji/CRLF 的位置 | 与 `internal/text` 转换一致；非 UTF-8 源码不委托（或按配置策略）；GBK 结果不丢失；与纯 Go 路径位置一致 |
| X17 | 版本探测/参数 | 假 `clangd --version` 输出不同版本/畸形输出 | 版本门槛/兼容性策略确定；参数构造（`-j=1`、nice、`--background-index=false`、`--pch-storage=disk`、`--enable-config=0`、不设 `--query-driver`）由纯函数测试固定；不因版本差异崩溃 |
| X18 | 真实 clangd smoke | `exec.LookPath` + 显式 build tag/env；临时最小工程、隔离缓存目录 | 握手、一次定义/hover、无 CDB 时 fallbackFlags/空 CDB 可工作（按设计）；退出序列 `shutdown`→`exit`→超时 kill；不写工程目录；失败跳过而非 PR 红灯 |
| X19 | 真实 clangd 版本矩阵 | 单独 nightly/手动任务，clangd 17–23 | 记录兼容性/参数/扩展行为；不阻塞默认 CI；只做 smoke，不重复语义正确性 |
| X20 | Windows 进程边界 | 原生 Windows CI：含空格/Unicode 的路径、stdio 管道、无窗口创建（如需要）、进程清理 | 不用 Unix socket/daemon；`clangd.exe` 由 PATH/配置提供；子进程退出被回收；不申请管理员权限 |
| X21 | 测试自身隔离 | 所有进程测试 | `t.Setenv` 隔离 HOME/XDG/cache（注意 `t.Setenv` 不能与 `t.Parallel` 混用）；每测试独立临时 workspace；失败时输出子进程日志；`testing.Short` 跳过构建/重进程测试；无包级可变计时器 |

### 5.3 不建议的做法（明确拒绝）

- 默认 CI 安装/要求 clangd；在 `go test ./...` 中隐式探测 PATH 上的 clangd。
- 把 clangd 作为 `internal/lsp` 测试依赖或让 `internal/lsp` 知道 clangd。
- 复用 poly 的 Unix socket/daemon/HTTP 架构；Windows 硬约束下没有对应路径。
- 用真实时间 `time.Sleep` 验证退避/空闲/超时；应注入时钟/定时器，真实时间只留在可选 smoke。
- 在 PR 中跑完整 clangd 版本矩阵或紧 RSS/延迟阈值；它们放 nightly/measure。
- 依赖 `clangd-clangd` 发布物中的库/头文件（不存在；发布只有二进制 + 内建头）。

---

## 6. 未决问题

1. **排队与超时语义**：`maxInFlight=4` 满时第 5 个请求是排队（grepnavi 语义）还是立即拒绝？`requestTimeout=15s` 是从收包开始计（含排队）还是从获得槽位开始计？需在实现前定案并写成 Q1/Q4/Q5。
2. **快/慢查询隔离**：TEST_STRATEGY §5.4 要求“不阻塞 hover/definition”，IMPLEMENTATION_MAP D58 提到快/慢双信号量，但 D56 只写 `maxInFlight=4`。是否实现独立快槽/保留槽？若共用 4 槽，需修正验收表述或增加测试约束（Q8）。
3. **shutdown 对已排队/在飞请求的处理**：shutdown 是否等待所有已接收请求（含排队）完成？是否主动取消排队者？若 in-flight 服务忽略 ctx，shutdown 是否有内部上限？需要明确，否则可能挂死（S2/S3/S12 需据此定断言）。
4. **exit 未收到 shutdown 的退出语义**：`lsp.Serve` 返回何种错误/哨兵、`app` 如何映射退出码（LSP 规范建议非 0）；EOF 与 exit 是否区分错误。
5. **错误码细节**：
   - 非法 JSON 是 `-32700` 还是直接关闭连接（`jsonrpc2` 库行为）；
   - 非法 URI 是 `-32602` 还是空结果；
   - 内部错误消息是否允许包含路径/原因（golden 中如何 normalize）；
   - 取消与超时同时发生时 `-32800`/`-32802` 的优先级。
6. **服务忽略 ctx 时的响应策略**：服务端是等 handler 返回后再回复（grepnavi 行为），还是另起 select 在 ctx.Done 时立即回复并丢弃迟到结果？后者更稳但引入“迟到写”防护；需要定案并测 C9/Q6。
7. **请求 ID 语义**：数字与字符串 ID 区分；`null` ID、重复 ID（并发同名 ID）、取消过期 ID 的处理；错误响应是否必须保留原始 ID 类型。
8. **通知阻塞读循环的边界**：IMPLEMENTATION_MAP 要求通知在读循环内同步应用；若 fake/真实 Service 的 `DidOpen` 慢（解析大文件），是否允许阻塞读循环？是否需要把通知处理做成有序队列但仍保证顺序？测试 N8/Q11 需要明确预期。
9. **didChange 版本与降级**：版本号是否校验单调/忽略陈旧变更；Full 声明时收到 range 变更如何处理；`Service.DidChange(edits)` 的 Full→Incremental 降级路径具体契约（单个全量 Edit？多个 range Edit？空 edit 列表？）；U19 需据此补全。
10. **positionEncoding 协商**：一期是否只支持 UTF-16？D26 说“可协商 UTF-8”；若协商，返回编码规则、客户端不支持时的回退、位置解释切换点与 golden/能力测试需一并定案（U18/P5）。
11. **golden 的粒度与平台差异**：只存语义 JSON 还是也存原始帧（含 Content-Length）？Windows 路径/URI 是分平台 golden 还是统一 normalize 为 `<ROOT>`？message 文案是否进入 golden？并发响应的排序规则（G8/G9）。
12. **进度通知归属与 token**：`$/progress` 由 `lsp`、`app` 还是 `workspace` 发出？是否使用 `workDoneProgress/create`？token 生成是否可注入/稳定；错误/取消时 end 的保证（N11/G7）。
13. **测试替身放置与导入方向**：`internal/testkit` 的 fake `Service` 会 import `internal/lsp`，是否需要独立 `lspfake` 子包，或把 fake 放在 `_test.go` 内，避免包内测试循环导入（§2.2 第 3 点）。
14. **initialize 与 initialized 的严格度**：initialize 响应后但 `initialized` 通知前到达的请求是否服务；`initialized` 前通知是否忽略；rootUri/workspaceFolders 多根策略（L6/P8）。
15. **结果线上表示**：空结果为 `null` 还是 `[]`；Location 返回 `Location[]` 还是单个/`null`；hover 的 `MarkupContent.kind`；workspaceSymbol 上限/排序由哪层负责。需要统一约定并进入 R1–R4/golden。
16. **迟到结果与重复回复防护**：请求被取消/超时后，服务 handler 稍后返回，是否保证绝不写第二帧；如何测试 goroutine 退出/槽位释放与潜在泄漏（C9/Q6/Q12）。
17. **未来 precision 的测试代码位置与触发条件**：假子 LSP 放 `internal/precision/...` 还是 `testkit`；真实 clangd smoke 用 build tag 还是环境变量；版本矩阵谁拥有；以及 `go test -race` 是否覆盖进程测试（建议覆盖纯协议/假进程，真实 clangd 不强制）。
18. **默认超时/上限常量是否可配置**：除测试注入外，用户配置是否允许修改 `maxInFlight`/`requestTimeout`；若可配置，capabilities/golden/默认值测试需要覆盖配置文件来源。
19. **stdout/stderr 约束的测试落点**：`internal/lsp` 只保证协议 writer 纯净；`app` 需要真实二进制 e2e 验证日志只走 stderr、stdout 只有帧；如何避免测试中 `slog` 默认输出干扰。
20. **测试预算与 golden 维护**：TEST_STRATEGY 给一期总测试 2–3k 行；`internal/lsp` 需要 wire harness/fake/golden 基础设施，是否允许与 `internal/testkit` 共享以减少重复；golden 文件数量控制在可审查范围。

---

## 7. 证据索引（速查）

| 来源 | 路径/符号 | 用途 |
|---|---|---|
| grepnavi@`dd72be6f27c9` | `lsp/lsp.go`: `run`/`serveRequest`/`cancelRequest`/`dispatch`/`readMessage`/`reply`/`notify`；常量 `maxInFlight`、`requestTimeout`、`code*` | 生命周期、取消、错误码、帧写入语义 |
| grepnavi@`dd72be6f27c9` | `lsp/lifecycle_test.go`: `runServer`、`TestCancelArrivingRightAfterTheRequest`、`TestShutdownStillReadsCancellations`、`TestLifecycleRejectsOutOfOrderRequests`、`TestMalformedParamsReturnInvalidParams`、`TestFileURIRoundTripWithSpecialCharacters`、`TestDocumentSymbolsFollowTheOpenBuffer` | 生命周期/取消/URI/overlay 测试原型 |
| grepnavi@`dd72be6f27c9` | `lsp/concurrency_test.go`: `safeBuf`、`frame`、`TestRunServesRequestsConcurrently`、`TestCancelRequestWhileQueued`、`TestRequestContextInheritsCancellation` | 并发/排队取消/请求 ctx |
| grepnavi@`dd72be6f27c9` | `lsp/lsp_test.go`: `TestReadMessageFraming`、`TestReplyWritesFrame`、`TestWordAtPositionUTF16`、`TestURIRoundTrip`、`TestKeywordsAreNotLookedUp`、`TestRequestContextHasDeadline` | framing/UTF-16/URI/守卫/超时 |
| grepnavi@`dd72be6f27c9` | `lsp/decl_test.go`、`lsp/features_test.go`、`lsp/lens_test.go`、`lsp/semantic_test.go` | 范围/语义/通知用例（多数归 analysis） |
| grepnavi@`dd72be6f27c9` | `lsp/corpus_test.go`: `TestCorpusEditorAnswers`；`lsp/precision_corpus_test.go`: `TestCorpusPrecision`；`lsp/testdata/precision-openssl-1.1.1q.json` | 语料不变量/基线/容差设计 |
| grepnavi@`dd72be6f27c9` | `.github/workflows/test.yml`（`go test -race ./...`） | race 运行方式 |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/daemon_test.go`: `testSocket`、`startTestDaemon`、`TestDaemonEndToEnd`、`TestRegistryEvictsOnlyClientlessRoots`、`TestRegistryIdleRootsLRU`、`TestListenUnixReclaimsStaleSocket`、`TestListenUnixRefusesLiveSocket`、`TestPidAliveFalseForZombie`、`TestDetachedDaemonRunsInItsHome` | e2e/空闲/LRU/stale/zombie/路径 |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/identity_test.go`: `TestBuildIDNamesRevisionAndHash`、`TestLockExcludesASecondHolder`、`TestServeRefusesWhileTheLockIsHeld`、`TestStateCarriesBuildAndIsRemovedOnlyByItsOwner`、`TestSocketPathFitsSunPath` | 身份/锁/所有权/路径边界 |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/lifetime_test.go`: `shortIdle`、`serveIdle`、`TestDaemonExitsWithNoClientAndNoRoot`、`TestDaemonExitsAfterIdleExitWithARootKept`；`daemon/idle_autostart_e2e_test.go`: `TestIdleExitAutoStartEndToEnd` | 空闲回收/真实二进制 e2e |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/memlimit_test.go`: `TestApplyMemoryLimit`、`TestAutoMemoryLimit`；`daemon/resident_measure_test.go`（`measure`） | 内存策略/测量分层 |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/reconnect_test.go`: `dyingDaemon`、`TestProxyRetriesOnlyReadOnlyCallsAcrossALostDaemon` | 断连/只读重试边界 |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/lsp_off_test.go`: `TestMain`、`runFakeLSP`、`fakeLSP`、`TestTwoClientsOneWithLSPOff`；`daemon/proxy_test.go`: `proxyHarness`、`TestProxyParityWithTheStdioServer` | 假子 LSP/协议 harness/可选 LSP |
| poly-lsp-mcp@`ebc933fd48d6` | `daemon/rollback_test.go`: `TestFailingBuildIsRefusedAfterTwoAttempts`；`daemon/options_test.go`: `TestOpenWithOtherOptionsRebuildsTheRoot`、`TestOpenWithEqualOptionsKeepsTheRoot` | 失败回滚/配置等价 |
| clangd-clangd@`d50e969811b0` | `releases.md` | 发布物只有 clangd 二进制 + 内建头，无库 |
| llvm-project-clangd@`785696b68b05` | `clang-tools-extra/clangd/unittests/JSONTransportTests.cpp`: `StandardDense`、`DelimitedPretty`、`EndOfFile` | transport 帧/EOF 用例参考 |
| llvm-project-clangd@`785696b68b05` | `clang-tools-extra/clangd/unittests/ClangdLSPServerTests.cpp`: `ShutdownDuringRename`、`CompletionOutOfRangePosition`；`LSPClient.h`/`LSPClient.cpp` | in-flight shutdown 回归/测试客户端 harness |
| `docs/IMPLEMENTATION_MAP.md` | D21/D26/D27/D39–D43/D56/D59/D60、§4.3/§4.4/§4.8/§4.10、§7.1/§7.4 | lwclangd 约束与边界 |
| `docs/TEST_STRATEGY.md` | §1.2/§2.5/§2.7/§3.10/§4.6/§5.4/§6.4–§6.7/§7.5 | 测试分层、预算、CI 门禁 |
| `research/notes/C1-go-lsp.md` | grepnavi/poly 工程语义提取；§1.1/§1.2/§2.5/§3.1 | 现有调研结论与拒绝项 |
| `research/notes/A-clangd-libclang.md` | D47/D59、§4.4/§4.7/§4.10 | 未来 precision 隔离原则（当前不做） |

---

实际行数：497 行
