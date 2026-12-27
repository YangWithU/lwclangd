# C1：Go LSP 工程模式提取（grepnavi / poly-lsp-mcp / clangd-mcp）

- 日期：2026-12-23
- 输入（浅克隆，未修改）：
  - `repos/reference/grepnavi` @ `dd72be6`（MIT；Go 1.25；外部索引器 GNU Global/ctags/ripgrep；Windows 发布）
  - `repos/reference/poly-lsp-mcp` @ `ebc933f`（MIT；Go 1.27.5；gotreesitter/smacker + 子 LSP；Linux/macOS 发布）
  - `repos/reference/clangd-mcp` @ `360b8fb`（MIT；Go 1.26.8；clangd 子进程 + MCP；Unix daemon）
- 基线：`docs/IMPLEMENTATION_MAP.md` D01–D46、`research/PLAN.md` 工作流 C。
- 方法：只提取设计与工程语义，不复制代码；引用用 `路径:符号`，不写行号。
- 图例：**Adopt**＝一期直接落地；**Borrow**＝改造后落地或放二期；**Reference**＝只作设计参考；**Reject**＝不采用。

---

## 0. 结论速览

| 主题 | 结论 | 关键来源 | 落点 |
|---|---|---|---|
| 手写 JSON-RPC 帧、生命周期、取消、并发上限 | **Adopt 语义**（传输仍用 `go.lsp.dev/jsonrpc2`） | `grepnavi/lsp/lsp.go:server.run/serveRequest/cancelRequest` | `internal/lsp` |
| 通知在读循环内同步应用，保证后续请求看到新文档 | **Adopt** | `grepnavi/lsp/lsp.go:server.run` | `internal/lsp` / `workspace` |
| 增量 `didChange` | **无现成参考**：grepnavi 是 Full，poly 是 `change:0`，clangd-mcp 作为 client 也发全量 | 三家均无 | `internal/lsp` / `internal/text` 自研，或先 Full |
| 慢回退前的廉价守卫（注释/字符串/关键字） | **Adopt** | `grepnavi/lsp/handlers.go:wordAt` | `internal/lsp` / `analysis` |
| 回退链结果来源（engine）与“索引权威空结果” | **Adopt 语义** | `grepnavi/search/definition.go:DefHit.Engine`、`api/handlers_analysis.go:authoritativeGtagsMiss` | `internal/analysis` / `lsp` |
| 索引陈旧行的 anchor heal | **Borrow**（有内容哈希时优先拒绝，不 heal） | `grepnavi/search/anchorheal.go:AnchorKey/UsableAnchor/HealLine` | `internal/index` / `analysis` |
| 全量预加载的尺寸阈值（256MB） | **Adopt 思想** | `grepnavi/search/gtags.go:GtagsPreloadDefsAsync` | `internal/workspace` / `index` |
| build tag 切换 tree-sitter 运行时 + 类型别名 + RuntimeID | **Adopt 结构** | `poly-lsp-mcp/internal/ts/ts_purego.go`、`ts_cgo.go`、`ts.go:RuntimeID` | `internal/parse` |
| clangd 子进程 → tree-sitter 降级；precision pass 只收窄不发明 | **Borrow**（可选精度后端） | `poly-lsp-mcp/server/lsp.go:handleDocumentSymbol`、`mcp/precision.go` | `internal/analysis` / `lsp` |
| 索引级 references/rename、rename fail-closed | **Reference**（一期不做 rename/全局引用） | `poly-lsp-mcp/server/lsp.go:handleReferences/handleRename`、`mcp/rename_gopls.go` | 二期 |
| validated edits（新诊断回滚、批事务、fail-open 但标注） | **Reference**（一期无编辑功能） | `poly-lsp-mcp/mcp/validate.go:editOutcome/validationTxn` | 二期 |
| 共享 daemon / Unix socket | **Reject 一期**（Unix-only，Windows 不可用） | `clangd-mcp/internal/daemon/daemon.go`、`poly-lsp-mcp/daemon` | — |
| 合成 `-include` preamble | **Reference**（clangd 专用）；include 链发现可 **Borrow** | `clangd-mcp/internal/lsp/cdb.go:HeaderOverrideFor` | `internal/config` / `workspace` |
| `compile_commands.json` 导入细节 | **Adopt（D10 范围内）** | `clangd-mcp/internal/lsp/cdb.go:LoadCompileDB/ChangedOnDisk`、`cmd/clangd-mcp/main.go:canonicalizeWorkspace` | `internal/config` / `workspace` |
| 虚函数 override、类层级、调用树 | **Reference**（D05/D14 二期） | `clangd-mcp/internal/tools/tools.go:callTree/GetTypeHierarchy/treeWalker` | 二期 |
| Windows 子进程无窗口、路径大小写对齐 | **Adopt** | `grepnavi/proc/proc.go`、`clangd-mcp/cmd/clangd-mcp/main.go:canonicalizeWorkspace` | `internal/app` / `workspace` |
| 子 LSP 的 job 上限与 LRU 文档上限 | **Borrow**（若做可选 clangd 后端） | `poly-lsp-mcp/multiplex/limits.go:withLimits`、`clangd-mcp/internal/lsp/client.go:maxOpenDocs` | `internal/lsp` / `app` |

---

## 1. grepnavi（`dd72be6`，MIT）

### 1.1 手写 LSP 的骨架与生命周期

`lsp/lsp.go` 是一个约 370 行的最小 JSON-RPC/LSP 服务器，结构清晰，适合作为 `internal/lsp` 语义测试的参照：

- **帧**：`readMessage` 手写 `Content-Length` 头 + 空行 + JSON；`reply`/`notify` 用 `outMu` 串行化写入，保证并发请求下帧不交错；request ID 用 `json.RawMessage`（数值/字符串都能回显）。
- **读循环拥有生命周期**：`initialize` 只允许一次，初始化前请求回 `-32002`，`shutdown` 后回 `-32600`；`shutdown` 不阻塞读循环——另起 goroutine `wg.Wait()` 后再回复，这样处理中的请求仍能收到 `$/cancelRequest`（测试 `lsp/lifecycle_test.go:TestShutdownStillReadsCancellations`）；`exit`/EOF 等 shutdown 回复写完再退出。
- **请求 goroutine + 信号量**：`maxInFlight = 4`；等待信号量时 `select` 到 `ctx.Done()` 直接回 `RequestCancelled`；`dispatch` 用带 15s 超时的 `requestContext`；处理完若 `ctx.Err()!=nil` 丢弃结果回 `-32800`。
- **取消竞态**：取消函数在启动 goroutine **之前** 注册到 `cancels`，否则紧随其后的 `$/cancelRequest` 会被当作未知 ID 丢掉（测试 `lsp/concurrency_test.go:TestCancelRequestWhileQueued`、`lsp/lifecycle_test.go:TestCancelArrivingRightAfterTheRequest`）。
- **错误码映射**：`searchError` 按 `ctx.Err()` 区分编辑器取消 `-32800`、服务器超时 `-32802`、内部错误 `-32603`；参数错误 `-32602`。
- **能力声明**：只声明实际实现的 capability；`textDocumentSync: 1`（Full）；`codeLensProvider.resolveProvider: true` 把“计数”这种贵计算推迟到 `codeLens/resolve`，位置先返回（VSCode 只 resolve 可见项）。
- **通知顺序**：`didOpen/didChange/didClose` 在读循环里同步应用（`lsp/completion.go:handleDidOpen/handleDidChange/handleDidClose`），保证之后到达的请求一定看到更新后的文档；文档表用 `RWMutex` 保护。
- **Full sync 的理由**：补全需要未保存缓冲区；`didChange` 取 `contentChanges` 最后一项作为全文。代价是每次按键整文件复制，大文件/高频输入时明显；grepnavi 的目标是中小型 C 树，可以接受。
- **UTF-16 / URI**：`lsp/protocol.go:uriToPath/pathToURI` 用 `net/url` 处理 UNC、Windows `%3A` 盘符、空白/`#`/非 ASCII；`lsp/completion.go:utf16ByteOffset/utf16Len` 做 UTF-16 列转换。lwclangd 用 `go.lsp.dev/uri`，但应保留同类 Windows/UNC 往返测试。
- **服务端主动通知**：`lsp/inactive.go:publishInactive` 用自定义方法 `grepnavi/inactiveRegions` 推送 `#if` 死分支，其他编辑器忽略即可。lwclangd 若推送索引进度/无效区，可借鉴“自定义通知不污染标准请求”的做法。

**对 lwclangd**：D21 已选 `go.lsp.dev/protocol + jsonrpc2`，不必手写帧；但上述生命周期、取消注册顺序、信号量、错误码、通知顺序应成为 `internal/lsp` 的契约测试（用 `net.Pipe` 驱动）。

### 1.2 并发、超时与昂贵查询的守卫

- 每请求 `requestTimeout = 15s`；外部命令统一走 `proc.CommandContext`，ctx 取消会杀掉 `rg`/`global` 子进程。
- `wordAt` 在进入查询前拒绝注释/字符串内的词和 C 关键字：注释里按 Ctrl 悬停会触发整树 `rg`；`unsigned` 这类关键字在 openssl 上实测曾让 4 个并发槽之一被占 20 分钟。这个“先廉价排除，再昂贵查询”的规则对 lwclangd 同样成立（关键字/注释/字面量无定义，直接返回空，不要启动查询）。
- 回退搜索自身也有预算：`rg` 线程数上限 `min(8, max(2, NumCPU/2))`（`search/definition.go:_defRgThreads`）、`--max-count` 上限、找到 N 个真实定义后立即 kill（`errDone`）。
- API 层的单飞与缓存（`api/cache.go:defInflightDo`、`_defCacheMax=200`、TTL 2 分钟）：相同 key 的并发请求只跑一次；**超时/取消的结果不缓存**（“没答完”不等于“没有”）；缓存命中后写 `Engine` 前先复制切片，避免共享底层数组的并发写。这些属于全局可变状态，若借鉴必须改成实例字段（D42）。

### 1.3 回退链、结果来源与“权威空结果”

- 定义查询固定链：gtags → ctags → ripgrep（`lsp/handlers.go:findDefinitions`）；hover 同样按此顺序（`search/hover.go:FindHover`），并返回所用 engine。
- **来源可见**：`DefHit.Engine` 记录 `gtags`/`ctags`/`rg`，`DefHit.Healed` 记录位置被修正；hover 卡片直接打印 `(engine)`，因为“索引”与“全文搜索的推断”可信度不同。没有独立 confidence 枚举，来源 + 是否修正就是全部证据。
- **权威空结果**：`api/handlers_analysis.go:authoritativeGtagsMiss(answered, stale, preloaded, direct)` 只在索引已应答、未过期、且是预加载完整表或直接查询时才跳过 rg；否则回退。0 结果能否当“没有”取决于索引是否权威——这正对应 lwclangd 的 `Known::Yes/No/Unknown`。
- **预加载有上限**：`GtagsPreloadDefsAsync` 在 `GTAGS` 文件 > 256MB 时放弃内存表，退回每查询起进程；内核级索引不把内存吃满。
- **近邻优先的并行回退**：`FindDefinitionsSmart` 并行启动 include 链 + 同目录 → 父目录 → 根的分层搜索，`collectNearest` 必须等更近层完成，只有更近层无“真正定义”才用更远层；超时返回“无答案”而不是“无定义”，并取消其余 goroutine。适合映射到 lwclangd 的多候选排序/取消。

**对 lwclangd**：没有外部引擎，但可借两点：(1) 查询结果带来源与“是否降级”；(2) 只有在索引快照完整（generation 已覆盖、无待索引文件）时，空结果才是 `Known::No`，否则是 `Unknown(reason)`。若二期做可选 clangd 精度后端，也必须给每个结果打来源。

### 1.4 陈旧索引与 anchor heal

`search/anchorheal.go` 处理“索引建好后文件又改了”：

- 不做行号加减（无法知道索引在编辑前还是编辑后，重建后会双重修正）。
- `AnchorKey` 把行文本空白折叠；`UsableAnchor` 拒绝纯标识符行（ctags 的行号地址没有模式文本，用标识符去匹配会误中初始化器里的单独一行）。
- 只有当前文件中与 anchor 文本**恰好唯一匹配**时才移动行号；0 个或多个都保持索引值，并置 `Healed` 让调用方可见。宁可不动，也不“看起来合理地错”。
- 修正必须在“用当前文件过滤索引命中”之前做，否则偏移的行会因行上没有该符号而被提前丢弃。

**对 lwclangd**：lwclangd 有 `content_hash`，文件变化会重索引；但 debounce/overlay/未完成索引期间仍可能读到旧行。更稳的规则是：查询时发现索引记录的内容哈希与当前文件不符 → 拒绝该候选或标 `Unknown(stale_index)`；anchor heal 只作为没有哈希的导入数据（例如未来导入外部索引）的兜底。**Borrow**，不默认启用。

### 1.5 Windows/Linux 分发

- 所有外部命令经 `proc.Command/CommandContext`；`proc/proc_windows.go:hide` 设置 `CREATE_NO_WINDOW`，避免 GUI 子进程（`grepnaviw.exe`，`-H=windowsgui`）启动 `rg/global` 时闪控制台窗口。`release.yml` 在 `windows-latest` 上构建 `grepnavi.exe` + `grepnaviw.exe` 并 zip；`test.yml` 在 Ubuntu 跑 `-race` + staticcheck。
- GNU Global 在 Windows 上可能只能经 MSYS/Cygwin bash 或“输出到文件”运行：`search/gtags.go:runGlobalSticky` 记忆上次成功的 transport（direct/file/bash），`persistTransport` 持久化；记忆路径返回空时，若本进程尚未验证过非空输出，则 `demoteTransportToDirect` 回退全路径级联。这是“记住可用传输方式，但空结果要怀疑”的工程化处理。
- 这套复杂度来自外部索引器；lwclangd 不依赖它们。**Adopt** 的只有 `CREATE_NO_WINDOW` 与“外部工具失败要降级并可见”；sticky transport **Reject**（若做可选 clangd 后端，直接 spawn 即可）。

---

## 2. poly-lsp-mcp（`ebc933f`，MIT）

### 2.1 build tag 切换 tree-sitter 运行时

`internal/ts` 是唯一接触 tree-sitter 的包，两个实现共享同一 API 形状：

- `ts_purego.go`：`//go:build !(cgo && treesitter_cgo)`，使用 `github.com/odvcencio/gotreesitter`；包装 `Language/Parser`，节点/点类型用 `gts` 别名。
- `ts_cgo.go`：`//go:build cgo && treesitter_cgo`，使用 `github.com/smacker/go-tree-sitter`；`Node/Tree/Parser/Language/Query/...` 全部是类型别名（“aliases, not wrappers”），调用点零改动。
- `ts.go:Runtime()` 返回 `"pure-go"`/`"cgo"`，`RuntimeID()` 通过 `debug.ReadBuildInfo()` 取模块版本，`FastPathHint` 在 doctor/索引预算错误里提示“装 C 编译器 + `-tags treesitter_cgo` 可快 10 倍”。纯 Go 是默认，cgo 是 opt-in。
- **性能口径冲突**：`ts.go` 注释记录 2026-10-24 实测纯 Go 解析约慢 10 倍、索引慢约 6 倍（gotreesitter v0.57.0 vs smacker）。这与 `IMPLEMENTATION_MAP.md` §3.1 的“gotreesitter 比 cgo 快 3.7–4.6 倍”相反；差异来自运行时版本、cgo 绑定（smacker vs 官方 go-tree-sitter）与测试方法。**结论：不要把 3.7–4.6 倍当定论，实施前在目标语料上重测；但 build-tag 隔离让两种运行时都能跑，正是应对这种不确定性的办法。**
- **对 lwclangd**：`internal/parse/gotree` 可照此结构：纯 Go 默认、cgo 回退同 API、`RuntimeID()` 进日志/doctor、`FastPathHint` 进诊断；两套实现跑同一契约测试（D41/D43）。类型别名只适用于 cgo 侧 API 完全一致的情况，否则用薄包装。

### 2.2 clangd 子进程 → tree-sitter 降级

- `multiplex.Manager` 按语言启动子 LSP；二进制不存在或 Initialize 失败的语言被丢弃，由 tree-sitter 索引兜底（`server/lsp.go` initialize 注释：“binaries that fail to start are skipped — fallback path serves them”）。
- 逐方法降级：`handleDocumentSymbol` 先转发子 LSP（`forwardTimeout = 30s`），失败或超时后回退到本进程索引；capability 合并子 LSP 的声明并叠加自己的（自己的优先，例如 rename 必须由跨语言层拥有）。
- **precision pass**（`mcp/precision.go`）是“可选精度后端”的范本：
  - **只在不确定时问**：只有一个候选的边不问；只有 `>1` 候选的歧义边才发起 LSP 往返。
  - **只收窄、不发明**：LSP 结果只用于从词法已找到的候选中挑选；若 LSP 指向本树未建模的位置（stdlib、vendored、生成代码），保留词法候选，不新增边。
  - **每条边带来源**：`refLexical`（名字在工作区唯一，无需 LSP 即确定）/ `refLSP`（子 LSP 选定）/ `refUnsettled`（多候选且无 LSP，是猜测，列出候选）。
  - **预算有界且随输入调节**：每次定义往返 `lspResolveTimeout = 2s`；总次数 `tunedLSPCap(ambiguous)` = `64 + 4×歧义名数`，上限 1500；超过预算的边保持 lexical 并明说。
  - **降级要大声**：无 manager、无对应语言子进程、超时、子进程死亡都返回可解释状态，不静默当成功。

**对 lwclangd**：若二期/可选后端接 clangd，采用同一纪律：只在多候选/类型不确定时调用；clangd 只用于排序或裁剪候选，不把未索引的符号塞进结果；每条结果标注 `resolved_by`；每次请求有总预算与单次超时；失败时保留纯 Go 结果并标 `Unknown`/降级原因。

### 2.3 索引级 references/rename 与 fail-closed

- `server/lsp.go:handleReferences` 直接从跨语言索引 `Index.Lookup(name)` 按名字取所有 site，不看光标上下文、不做作用域消歧；`Site.Confidence` 区分 comment/lexical/declared/LSP。适合“跨语言、高召回、明确标低置信”的场景，不是编译器级引用。
- `handleRename` 策略：有 `ConfidenceDeclared` 的 site 就只改 declared；否则退回全部 lexical（best effort）；每个 site 写入前用 `siteTextMatches` 读文件确认该位置文本确实等于旧名（防止 declared 绑定把别名位置误改）；注释 site 不参与 rename。
- `mcp/rename_gopls.go:goplsRenameEdits` 体现 **fail-closed**：有子 LSP 时优先走 `textDocument/rename`；子 LSP 存在但拒绝/失败 → 直接报错，**不**回退到词法 rename（词法路径正是会导致同名符号误改的不安全路径）；只有完全没有子 LSP 的语言才允许词法路径 + 守卫。
- 坐标转换很小心：发往子 LSP 的列是 UTF-16 code unit（先 `byteOffsetToUTF16Col`），收回的 `WorkspaceEdit` 再按 UTF-16 转回字节偏移，并回读 `OldText` 供下游 apply 做文本匹配守卫。

**对 lwclangd**：D04 一期不做全局引用/rename；二期做时，rename 必须 fail-closed（任何歧义/缺类型/跨 root 未决 → 拒绝并说明），不能把 `text_matched` 候选直接改写。references 可借鉴“结果带 confidence、注释/文本命中单独标”。

### 2.4 validated edits（一期不需要，但概念可借）

`mcp/validate.go` 的编辑校验：写入后对比全工作区 error fingerprint，出现**新**错误就整批回滚；`validationTxn` 保证多文件重构要么全成要么全回；`editBatch` 支持 `commit:false` 暂存后一次性提交；没有子 LSP / 超时 / 结果未确认时 **fail-open 但明确标注**（`validated:false` + `Skipped` 原因）；`lostWrites` 检查“删掉了最后一个赋值但仍有读取”的语义盲区（编译器不报错）；文件在批处理期间被外部修改则报 conflict、不覆盖也不回滚。lwclangd 一期没有编辑功能（D06），**Reference**；但“无法证明安全时不要假装已验证，要标注 skipped + reason”与 lwclangd 的 `Known/Unknown` 一致，可写进可选后端的设计约束。

### 2.5 子进程生命周期与跨平台

- `multiplex/lifecycle.go:Lifecycle` + `fleet.go:Fleet`：IdleStop、MaxRSS、Linux PSI、macOS memory pressure、MaxChildren、RSSBudgetPct；停止 = LSP shutdown+exit（不是 SIGSTOP，内存要还给 OS），下次 `RouteByURI` 再懒启动并重放 didOpen；有请求在飞的子进程不淘汰。
- `multiplex/limits.go:withLimits` 给 clangd 自动加 `-j=min(max(ceil(ncpu/2),1),8)`（用户自带 `-j` 优先），子进程 nice=10。
- `internal/lspbin/lspbin.go:Resolve`：先 PATH，再固定的用户 bin 目录（GUI/daemon 继承不到 shell rc PATH）；fallback 永不压过 PATH 命中；必要时为脚本补解释器 PATH。
- **跨平台事实**：poly 发布矩阵只有 Linux/macOS（`release.yml`），daemon 的 `peercred` 在非 Linux/darwin 直接拒绝；文件监听 inotify/kqueue 分平台；没有 Windows 发布。`.h` 被归到 cpp（`segment/languages.go`、`config/config.go`），理由：C++ grammar 是超集，C 头在 C++ grammar 下仍可解析，而 C++ 头在 C grammar 下会大量 ERROR；代价是纯 C 仓库的头被标成 cpp。
- **对 lwclangd**：Windows 是硬约束，daemon/peercred/Unix socket 一律不采用；`-j` 上限与 nice 在可选 clangd 后端有用；`.h` 默认按 C++ grammar 解析是 D36 启发式的更简单替代，可评估（C 头在 C++ grammar 下可能有少量差异，需要语料验证）。

---

## 3. clangd-mcp（`360b8fb`，MIT）

### 3.1 共享 daemon（Unix-only）

- `internal/daemon/daemon.go:DefaultSocketPath` 按 `(cdbDir, workspace)` 哈希出 `$XDG_RUNTIME_DIR/clangd-mcp/<hash>.sock`（否则 `/tmp/clangd-mcp-<uid>/`），`0600`；`Serve` 先探测是否已有活 socket，再删陈旧 socket；启动用文件锁 `acquireLock`（flock）防并发拉起；子进程 `Setsid` detach；HTTP over Unix socket 暴露 `/health`、`/call`、`/shutdown`；`EnsureRunning` 轮询 ping 直到 deadline，失败时附带 daemon 日志尾部；`daemonProxy.Call` 在传输失败时重启 daemon 并重试一次。
- `proc_windows.go` 的 `detachAttr`/`acquireLock` 是空实现，`DefaultSocketPath` 用了 `os.Getuid()`，所以这不是 Windows 方案；README 只支持 WSL2 里经 `wsl.exe -e` 调用。
- **对 lwclangd**：一期 stdio、单进程、Windows+Linux，**Reject** daemon。若未来做可选 clangd 后端，lwclangd 自己就是长驻进程，不需要额外 socket daemon；可借 `EnsureRunning` 的“探活 → 锁 → 拉起 → 轮询 → 失败带日志”思路管理 clangd 子进程，以及“传输失败重启一次”的容错。

### 3.2 `compile_commands.json` 管理

- `LoadCompileDB`：解析 `arguments` 或 `command`（`splitCommand` 处理引号/转义）；`file` 相对 `directory` 归一化；建 `byFile`、`byDir` 索引；`ChangedOnDisk` 用 mtime+size 判断，变化时 `reloadCDBLocked` 重新加载并通知 clangd `workspace/didChangeWatchedFiles`。
- `canonicalizeWorkspace`：把 workspace 前缀大小写对齐到 CDB 里记录的实际路径（如 `/mnt/c/Users/i566688` vs `I566688`），避免 clangd 索引查找与 socket 哈希因大小写不一致。这是 Windows/WSL 上真实的坑，对应 lwclangd D27 的路径键折叠。
- 启动参数 `--compile-commands-dir=<dir>`；打开 CDB 第一条 TU 触发 clangd 建后台索引（clangd 只在有文档打开后才加载 CDB/开始索引）。
- **对 lwclangd**：D10 只导入 include dirs/defines/std + per-file 覆盖；可直接采用 `LoadCompileDB` 的解析与索引结构、`directory` 基准、mtime+size 重载、Windows 大小写对齐。不要采用“必须有 CDB”。

### 3.3 合成 `-include` preamble（header context）

`internal/lsp/cdb.go:HeaderOverrideFor` 为非自包含头文件构造编译上下文：

1. 找包含它的 TU：`findDirectTUIncluder` 优先同目录同 stem 的 `.c/.cpp`，再同目录其它 TU，最后扫全部条目；找不到再经同目录 umbrella 头做 BFS，深度上限 3。
2. `extractPrefix` 取包含行之前的文本作为 preamble：跳过 `#pragma once`，跟踪 `#if/#ifdef/#ifndef` 深度并在末尾补 `#endif`，未闭合块注释补 `*/`，保证 preamble 可单独 `-include`。
3. `buildHeaderArgs` 从 TU 参数里删 `-c`、`-o` 和源文件本身，把 `-x` 映射成 `c-header`/`c++-header`（缺省补 `-x c++-header`），加 `-iquote` 到链上各头文件目录。
4. preamble 写到临时目录（文件名是头路径 sha256 前 8 字节），通过 `workspace/didChangeConfiguration` 的 `compilationDatabaseChanges` 为头文件注册 `workingDirectory` + `compilationCommand`（含 `-include preamble`）。
5. `maxOpenDocs = 32`，超出按 lastUsed 关闭最久未用文档；`configureHeaderLocked` 每个头只配置一次，CDB 重载后清空重配。

**对 lwclangd**：`-include` preamble 是 clangd 专用，不进入默认路径。可 **Borrow** 的是 include 链发现与“头文件的编译参数继承自包含它的 TU”这一规则：lwclangd 已有 include 边，可直接反查 includer；若导入 CDB，可按 `findDirectTUIncluder` 的优先级（同 stem → 同目录 → 全表）为头文件挑 TU 的 flags，并缓存结果。成本：全表扫描 O(entries)，需缓存；umbrella BFS 要限深。

### 3.4 虚函数、类层级与调用树

- `tools.go:callTree` 用 `textDocument/prepareCallHierarchy` + `incomingCalls/outgoingCalls` 递归展开；`GetTypeHierarchy` 用 `prepareTypeHierarchy` + `supertypes/subtypes`。
- `treeWalker`：`maxDepth` 限制、`maxTreeNodes` 截断、`expanded` 集合避免递归/菱形重复展开（已展开节点打印 `(expanded above)`）、按名字/位置排序保证输出确定；调用边携带 `fromRanges` 行号列表。
- `definitionElsewhere` 处理 clangd 特性：对虚函数声明做 go-to-definition 时 clangd 会把 override 一起返回，因此先取 implementation 并从 definition 结果里减掉，避免把 override 当定义。
- **对 lwclangd**：D05/D14 一期不做调用层级/虚函数分派，**Reference**；`treeWalker` 的环/菱形/截断规则在二期做调用图输出时可直接用。`definitionElsewhere` 是 clangd 语义怪癖，只有接可选后端时才需要。

### 3.5 client 侧可借细节

- `conn.callRaw` 在 ctx 超时/取消时删除 pending 并发送 `$/cancelRequest`，不把 clangd 留在无用请求上。
- `openVersioned` 按 mtime+size 判断文件变化，变化时发全量 `didChange` + `didChangeWatchedFiles`；CDB 重载或其它文档变化可强制关闭重开以刷新诊断（`refreshOnDepChange`）。
- 诊断按文档版本记录（`diagState.version/seq`），避免拿到旧版本诊断；初始化声明 `publishDiagnostics.versionSupport`、`workDoneProgress`。

---

## 4. 映射到 lwclangd 模块

| 模块 | 可落地项 | 来源 | 成本/注意 |
|---|---|---|---|
| `internal/lsp` | 生命周期状态机、取消注册顺序、4 并发信号量、15s 超时、错误码映射、通知同步应用、只声明已实现能力 | grepnavi `lsp/lsp.go` | 传输用 `go.lsp.dev/jsonrpc2`；测试用 `net.Pipe` 转录；纯包不碰 goroutine（D40） |
| `internal/lsp` | Full sync 先行：把 `contentChanges` 最后一项转成整文件 `Edit`，保持 `Service.DidChange(edits)` 不变，后续切 Incremental | 无现成实现 | 大文件带宽/复制成本；`internal/text` 需支持 range edit 才可切 |
| `internal/lsp` | 查询前守卫：注释/字符串/关键字直接返回空 | grepnavi `wordAt` | 避免昂贵查询；lwclangd 无 rg，但可省解析/索引 IO |
| `internal/lsp` | 结果来源/降级标注（engine 或 `resolved_by`、`healed`、`unknown reason`） | grepnavi `DefHit`、poly `refConf` | 与 D34/D38 的 confidence 对齐，不新增第二套词表 |
| `internal/workspace` | 快照带“是否完整”标志；不完整时空结果只能是 `Unknown` | grepnavi `authoritativeGtagsMiss` | 与 index generation/待索引队列结合 |
| `internal/workspace` | 打开文档/缓存 LRU 上限（32 或按内存预算），关闭即释放语法树 | clangd-mcp `maxOpenDocs` | 已有 D37；把“上限”写成显式配置/常量并测试 |
| `internal/workspace` | 预加载阈值：超过阈值不建内存表 | grepnavi `GtagsPreloadDefsAsync` | lwclangd 已不预加载全量表，保留原则 |
| `internal/config` | CDB 解析：`arguments`/`command`、`directory` 基准、byFile/byDir、mtime+size 重载、Windows 大小写对齐 | clangd-mcp `LoadCompileDB`、`canonicalizeWorkspace` | D10 范围内；不要求 CDB；相对路径/引号要测试 |
| `internal/config` | `.h` 缺省按 C++ grammar（可选） | poly `config.go` cpp entry | 需语料验证与 D36 启发式对比；C 头在 C++ grammar 下的差异要测 |
| `internal/analysis` | 候选排序/空结果三态；可选后端只在多候选时询问、只收窄不发明、每结果带来源 | poly `precision.go` | 二期/可选；预算与超时按请求计 |
| `internal/analysis` | 索引行与当前文件不一致时拒绝候选或唯一 anchor 修正 | grepnavi `anchorheal.go` | 有 content_hash 时优先拒绝；heal 仅兜底 |
| `internal/analysis` | rename fail-closed；references 标 confidence、排除注释 | poly `handleRename`、`goplsRenameEdits` | 二期（D04/D05）；一期不做 |
| `internal/parse` | build-tag 运行时切换、同 API、`RuntimeID()`、契约测试 | poly `internal/ts` | 两套实现都要测；重测纯 Go vs cgo 性能 |
| `internal/app` | 可选 clangd 子进程：懒启动、`-j` 上限、nice、超时发 `$/cancelRequest`、idle/RSS 停止、失败回退纯 Go | poly `Lifecycle/Fleet`、clangd-mcp `conn.callRaw` | 一期不做；Windows 直接 spawn，不走 daemon/socket |
| `internal/app` | Windows 子进程 `CREATE_NO_WINDOW` | grepnavi `proc` | 若调用 clangd/工具时需要，避免闪窗 |

---

## 5. 成本、风险与许可证

- **许可证**：三家均 MIT。项目政策（D45/D46）是只借设计、不复制上游代码；即使 MIT 允许带版权声明复用，这三家的代码也与各自领域强耦合（grepnavi 依赖外部索引器、poly 依赖 smacker/gotreesitter 双运行时与多语言注册表、clangd-mcp 依赖 clangd CDB 语义），cherry-pick 的维护成本高于按设计重写。
- **全局状态**：grepnavi 的 `_defCache`、`_gtagsDefsAll`、`_globalTransport` 等是包级可变状态，违反 D42；任何借鉴都必须改成实例字段 + 注入。
- **性能口径**：poly 实测纯 Go 慢约 10 倍，与 IMPLEMENTATION_MAP 的 3.7–4.6 倍快相反；版本/绑定/语料不同，实施前必须重测。build-tag 结构本身就是降低该风险的手段。
- **增量同步缺失**：三家都没有可抄的 Incremental 实现；grepnavi 的 Full sync 是其产品取舍（补全看未保存缓冲），不能证明 Incremental 无价值。lwclangd 计划里 `Service.DidChange(edits []Edit)` 已留接口，建议先 Full 后 Incremental，并保留全文→单 Edit 的降级路径。
- **Windows 约束**：poly 与 clangd-mcp 的 daemon/peercred/Unix socket 均非 Windows 方案；不要把它们当跨平台组件。grepnavi 的 Windows 经验集中在 `CREATE_NO_WINDOW`、windowsgui 构建与路径/URI 处理，这些可直接用。
- **clangd 专用语义**：合成 `-include` preamble、`compilationDatabaseChanges`、`definitionElsewhere` 的 override 减法、虚函数/类型层级都依赖 clangd 的编译级语义；只放在可选后端，不能污染默认纯 Go 路径。
- **Go 版本**：poly 要求 Go 1.27.5（高于 lwclangd 最低 1.26）；clangd-mcp 1.26.8；grepnavi 1.25。只提取设计，不受影响。
- **安全/隐私**：grepnavi 把 `defines` 从 `initializationOptions` 读入用于 `#if` 求值（`handleInitialize`），lwclangd 已有 `.lwclangd.toml` 的 defines；若支持客户端覆盖，需明确优先级与信任边界（客户端可影响“哪些分支可见”，但不执行代码）。

---

## 6. 建议的落地顺序（C1 视角）

1. **一期直接做**：`internal/lsp` 生命周期/取消/并发/错误码/通知顺序契约测试；查询前守卫；结果来源与 `Known/Unknown` 语义；`internal/parse` 的 build-tag 适配结构；CDB 导入细节与 Windows 路径大小写；`CREATE_NO_WINDOW`（若调用子进程）。
2. **一期评估**：`.h` 缺省 C++ grammar；Full sync 先行；快照完整性标志；LRU/预加载阈值。
3. **二期再做**：可选 clangd 精度后端（precision pass 纪律、fail-closed rename、每结果来源、预算）；调用/类型层级；全局 references；anchor heal 兜底。
4. **明确不做**：Unix socket daemon、外部索引器回退链（GNU Global/ctags/rg）、合成 `-include` preamble 作为默认路径、跨语言 declared bindings。
