# 基准、语料与可观测性设计

状态：设计稿（未实现）。
决策依据：ADR-0017、ADR-0007、ADR-0009、ADR-0011；阶段计划：`docs/PHASE4_PLAN.md`（M0）。

## 1. 范围与术语

- 冷索引（cold）：使用全新的空缓存根，从零扫描并建索引；
- 暖启动（warm）：复用已建好的缓存根，文件未变，只做校验并跳过解析；
- 浸泡测试（soak）：在暖启动后的常驻 `serve` 进程上持续发送导航请求，按时间采样内存；
- RSS（resident set size，常驻内存集）：进程实际占用的物理内存；Linux 从 `/proc/<pid>/status` 读取 `VmRSS`（当前值）与 `VmHWM`（历史峰值）；
- 合成语料：由仓库内生成器按固定种子生成的 3 万 C/H 文件仓库，不提交。

## 2. 语料

### 2.1 合成语料生成器

生成逻辑在 `internal/synthrepo`（只依赖标准库），命令行在 `cmd/synthcorpus`。

```
synthcorpus --out DIR --files 30000 --seed 1
```

- `--out` 必填；目录不存在或为空，非空时报错；`--force` 会先清空该目录再生成；
- `--files` 默认 30000，统计 `.c` + `.h` 文件总数（含生成头）；
- `--seed` 默认 1；使用确定性 PRNG（`math/rand/v2` 的 `ChaCha8` 或 `PCG`）。

目录结构：

| 路径 | 内容 |
|---|---|
| `include/` | 公共头文件 |
| `src/modNNN/` | 模块源码与私有头 |
| `gen/` | 类似 `*.pb-c.h` 的生成头（保护宏、宏常量、结构体） |
| `big/` | 少量 1～3 MB 大文件（默认 4 个，填充大量函数与宏） |
| `Makefile` | 简单递归 Makefile（`SUBDIRS` 逐目录 `$(MAKE) -C`） |

内容分布（按文件比例近似）：

- 头文件约 45%，源文件约 55%；
- 每 50～200 个文件一个模块；模块内头文件被多个源文件 `#include`；
- include 闭包：每个源文件 include 1～3 个本模块头 + 0～2 个 `include/` 公共头 + 1 个生成头；公共头之间是有向无环的 include 关系（深度 2～6）；
- 每个头文件有保护宏、2～8 个对象/函数宏、1～3 个 `struct`/`union` 定义；
- 每个源文件定义函数并使用其他模块的函数、宏、`ptr->field`、`obj.field`、`arr[i].field`；
- 名字由模块号与序号组合，保证跨文件引用真实存在（供 M4 跨文件成员引用与 references 基准使用）。

约定：

- 生成器不写 lwclangd 专有文件；在 `<out>/manifest.json` 写
  `{"generator":"synthrepo-v1","seed":1,"files":30000,"c_files":0,"h_files":0,"bytes":0,"dirs":0}`；
- 生成结果不提交；基准时放 `repos/benchmark/synth-30000/`（已被 `.gitignore` 忽略）。

确定性验收：同一种子生成两次，文件列表、每文件字节数、`manifest.json` 除路径内容一致。

### 2.2 Linux 内核子集

脚本 `scripts/bench-checkout-linux.sh`：

- 目标目录 `repos/benchmark/linux-6.12/`；
- `git clone --filter=blob:none --no-checkout --depth 1 --branch v6.12 https://github.com/torvalds/linux.git`；
- `git sparse-checkout set <目录清单>`；目录清单固定在脚本里，目标 2.5 万～3.5 万个 C/H 文件；
- 固定目录清单：`drivers/gpu`、`drivers/net`、`drivers/media`、`drivers/staging`、`drivers/clk`、`include`、`kernel`、`fs`、`mm`、`net`、`lib`、`sound`、`security`、`crypto`、`block`；v6.12 对应 commit `adc218676eef25575469234709c2d87185ca223a`，预估 32018 个 C/H（实际数量以检出后的 manifest 为准）；
- 检出后统计 C/H 文件数，写 `repos/benchmark/linux-6.12.manifest.json`：
  `{"source":"linux","tag":"v6.12","commit":"<完整 sha>","files":0,"c_files":0,"h_files":0,"bytes":0,"sparse_dirs":[]}`；
- 目录已存在时：先校验 `<dir>` 的 commit 与预期一致，一致则只重写 manifest；不一致则报错提示手工删除或加 `--reset`。

不提交到版本库（`/repos/*` 已忽略）。

## 3. 运行统计

### 3.1 数据来源

- 解析/提取失败分类：`model.PipelineStatus` 增加 `Timeout`、`Budget`、`TooLarge`、`OtherFailed` 四个计数字段。`indexer` 在任务失败时按错误分类累加：`parse.StopError` 中 `Reason == StopTimeout` 计入 `Timeout`；`StopMemoryBudget`、`StopNodeLimit`、`StopWorkLimit` 等其它停止原因计入 `Budget`；`parse.ErrTooLarge` 计入 `TooLarge`；其余计入 `OtherFailed`；`Failed` 仍是总数。
- 未解析 include：`index.Status` 增加 `IncludesTotal`、`IncludesUnresolved`，由 `sqlite.Store.Status` 用一条查询统计 `includes` 表总行数与 `resolved_file_id IS NULL` 行数；不修改 `index.Store` 接口。
- 库扫描截断：`workspace.Status` 增加 `ScanLimitHits []workspace.ScanLimitHit`，字段 `Root`（root 名）、`Path`（扫描起点）、`Limit`；`discoverLibrary` 命中 `libraryMaxFiles` 时记录（上限 20000 本轮不变，M1 再调整）。
- 最后错误：`workspace.Status` 增加 `LastError string`、`LastErrorAt time.Time`，由现有的错误记录路径更新。
- Makefile caveat：应用层读取 `config.Makefile.Caveats`，按 `CaveatKind.String()`（`shell-expr`、`unknown-cond`、`include-limit`、`unsupported`、`recursion-limit`）计数。

### 3.2 `lwclangd index --json`

带 `--json` 时，结束时只向 stdout 输出一个 JSON 对象（不打印进度文本）：

| 字段 | 类型 | 含义 |
|---|---|---|
| `files` | int | 扫描到的文件数（`ws.Status().Files`） |
| `indexed_files` | int | 数据库中已索引文件数（`store.Status().IndexedFiles`） |
| `symbols` | int64 | 符号数 |
| `generation` | uint64 | 索引 generation |
| `failed` | int | 失败任务总数（`PipelineStatus.Failed`） |
| `failed_timeout` | int | 超时停止数 |
| `failed_budget` | int | 预算/节点/工作上限停止数 |
| `failed_too_large` | int | 超过最大源大小数 |
| `failed_other` | int | 其它失败数 |
| `includes_total` | int64 | include 边总数 |
| `includes_unresolved` | int64 | 未解析 include 边数 |
| `includes_unresolved_ratio` | float64 | 未解析比例；分母为 0 时为 0 |
| `scan_limit_hits` | array | `[{"root":"...","path":"...","limit":20000}]` |
| `makefile_caveats` | object | 只含非零项，如 `{"shell-expr":2}` |
| `last_error` | string | 最后一条错误文本，无错误为空串 |
| `errors` | int | `ws.Status().Errors` |
| `elapsed_ms` | int64 | 从开始扫描到完成的总毫秒 |
| `peak_rss_kb` | int64 | 峰值 RSS；Linux 读 `/proc/self/status` 的 `VmHWM`，非 Linux 省略 |

不带 `--json` 时保持原有 `files=... symbols=... generation=...` 一行输出。

### 3.3 `serve` 的汇总

- 初始扫描进入 Ready 后（每个进程只一次）：
  - stderr 日志一行：`logger.Info("indexing summary", ...)`，字段与 3.2 相同（不含 `elapsed_ms`、`peak_rss_kb`）；
  - 同时发一条服务器通知 `lwclangd/indexSummary`，参数为同样的对象（不含 `elapsed_ms`、`peak_rss_kb`）。
- LSP 层：`internal/lsp` 新增选项 `WithReadyNotice`，回调形式与现有 `WithProgress` 一致：连接开始时调用一次 `fn(ctx, notify)`，`notify(method, params)` 发送 JSON-RPC notification；不依赖客户端 capability，客户端不声明也会收到。
- 该通知是基准工具等待"索引就绪"的确定性信号（暖启动时扫描很快，`$/progress` 可能完全不触发）。

## 4. pprof 入口

- `lwclangd index --cpuprofile FILE --memprofile FILE`：
  - `--cpuprofile`：开始扫描前 `pprof.StartCPUProfile`，结束（成功或失败）时停止并关闭文件；
  - `--memprofile`：结束前 `runtime.GC()` 后把 `pprof.Lookup("heap")` 写入文件。
- `lwclangd serve`：环境变量 `LWCLANGD_PPROF_ADDR` 非空时（如 `127.0.0.1:6060`）启动 `net/http/pprof` 监听该地址，退出时关闭；默认不启动；文档建议只写回环地址。
- `internal/app` 增加平台相关峰值 RSS 读取：`rss_linux.go`（`//go:build linux`）读 `/proc/self/status` 的 `VmHWM`；`rss_other.go` 返回 0。

## 5. `cmd/lwbench` 基准工具

放在 `cmd/lwbench`；Linux 专用采集（`/proc`、`taskset`）放 `//go:build linux` 文件，其它平台为返回错误的 stub，保证 `GOOS=windows go build ./...` 通过。

公共参数：

| 参数 | 默认 | 含义 |
|---|---|---|
| `--lwclangd` | `lwclangd` | 被测二进制路径，默认从 PATH 查找 |
| `--corpus` | 必填 | 工作区目录 |
| `--cache-root` | 必填（cold 可省略） | 作为子进程 `XDG_CACHE_HOME`，实际缓存为 `<DIR>/lwclangd` |
| `--corpus-manifest` | 空 | 可选，manifest 文件路径，内容写入报告 |
| `--cpus` | 空 | 如 `0-3`；设置时用 `taskset -c 0-3` 运行子进程 |
| `--gomaxprocs` | 等于 `--cpus` 的 CPU 数 | 子进程 `GOMAXPROCS`；未给 `--cpus` 且未设置时不强制 |
| `--label` | 空 | 报告标签 |
| `--out` | `bench-results/<mode>-<UTC时间>.json` | 报告文件 |
| `--timeout` | `30m` | 单次子命令总超时 |
| `--repeat` | `1` | 重复次数 |

测量口径：

- `wall_ms`：子进程启动到退出的墙钟毫秒；
- `cpu_ms`：子进程用户态 + 内核态 CPU 时间（`ProcessState.UserTime()` + `SystemTime()`）；
- `peak_rss_kb`：`index --json` 的 `peak_rss_kb` 与 100 ms 轮询 `/proc/<pid>/status` 的 `VmHWM` 取较大值；
- `index_db_bytes`：`<cache-root>/lwclangd/workspaces/*/index.db` 字节数之和；
- 多次重复时 `runs` 保存每次结果，`summary` 保存各指标中位数。

子命令：

- `cold`：在空缓存根（不存在或空目录；不满足报错）上运行 `lwclangd index --json`；
- `warm`：在已有缓存根上再运行一次 `lwclangd index --json`（缓存根内没有工作区目录时报错）；
- `query`：
  - 启动 `lwclangd serve --stdio`（cwd=`--corpus`，`XDG_CACHE_HOME`=`--cache-root`）；
  - 最小 LSP 客户端流程：`initialize` → `initialized` → 等 `lwclangd/indexSummary` 通知（超时按 `--timeout`）→ 发 `--requests`（默认 100）个请求；
  - 样本位置：按路径排序遍历语料中的 `.c` 文件，用固定正则选出函数定义的名字和位置；
  - 请求构成：60% `textDocument/definition`、20% `textDocument/hover`（先 `didOpen` 文本）、20% `workspace/symbol`（名字为刚选中的名字）；
  - 串行执行、逐条计时（毫秒），记录是否返回空结果、是否单请求超时（10 s）；
  - 记录查询前/后的进程 `VmRSS`；
  - 报告：`latency_ms` 的 p50/p95/max/mean、`empty_results`、`errors`、`rss_before_kb`、`rss_after_kb`；
- `soak`：
  - 在暖启动的 `serve` 上持续导航：`--duration`（默认 `1h`）、`--interval`（RSS 采样间隔，默认 `15s`）、`--qps`（默认 `5`）；
  - 请求按 `definition`/`hover`/`references`/`workspace/symbol` 轮转，复用 `query` 的样本选择；
  - 每个采样点记录 `t_s`、`rss_kb`、`hwm_kb`；
  - 可选 `--heap-profile FILE`：给子进程设 `LWCLANGD_PPROF_ADDR=127.0.0.1:<空闲端口>`，结束时拉取 `/debug/pprof/heap?debug=1` 存文件；
  - 判定：`baseline_rss_kb` 为开始发请求后前 5 个采样点的中位数；`slope_kb_per_hour` 为从 10% 时间点到结束的采样做最小二乘斜率；`verdict` 为 `stable` 当且仅当 `slope_kb_per_hour <= baseline_rss_kb / 100` 且 `last_rss_kb <= baseline_rss_kb + 64 * 1024`，否则 `growing`；
  - 报告：`samples`、`baseline_rss_kb`、`last_rss_kb`、`peak_rss_kb`、`slope_kb_per_hour`、`verdict`、请求统计（总数/错误/p50/p95）；
- `compare BASE NEW`：读两份报告，按指标打印 `base → new (Δ%)` 文本表。

报告 JSON 顶层字段：

`schema`（1）、`mode`、`label`、`started_at`、`lwclangd_version`、`commit`、`go_version`、`os`、`arch`、`corpus`（`path`、`files`、`manifest`）、`env`（`gomaxprocs`、`cpus`）、`runs`、`summary`。

`commit` 取 `git -C <仓库根> rev-parse --short HEAD`（取不到留空）。

### 5.1 报告字段（实现定稿）

`cold`/`warm`：

- `runs[i]`：`run`（1 起序号）、`wall_ms`、`cpu_ms`、`peak_rss_kb`、`index_db_bytes`，并合入 `lwclangd index --json` 的全部字段（见 3.2）；重复键以测量值为准；
- `summary`：所有数值 run 字段（除 `run`）的多次运行中位数（`float64`）；`--repeat 1` 时也存在。

`query`：

- `runs`：`[{"run":1,"latencies_ms":[...]}]`（逐条请求毫秒，失败/超时请求也记录）；
- `summary`：`requests`、`latency_ms`（`p50`、`p95`、`max`、`mean`）、`empty_results`（只统计成功且结果为空）、`errors`、`rss_before_kb`、`rss_after_kb`。

`soak`：

- `runs`：`[{"run":1,"latencies_ms":[...]}]`；
- `summary`：`samples`（`[{"t_s","rss_kb","hwm_kb"}]`）、`baseline_rss_kb`、`last_rss_kb`、`peak_rss_kb`、`slope_kb_per_hour`、`verdict`（`stable`/`growing`）、`requests`、`errors`、`latency_ms`（`p50`、`p95`）。

`compare BASE NEW`：按 `summary` 共有数值指标输出 `<metric>  <base> → <new> (<Δ%>)`，嵌套 map 用点号展开（如 `latency_ms.p50`），base 为 0 时输出 `n/a`。

实现细节约定：

- `soak` 的 `--timeout` 只约束启动与等待 `lwclangd/indexSummary`，不限制 soak 总时长；`query` 的整体超时仍为 `--timeout`；单请求超时均为 10 秒；
- 样本函数定义正则同时支持同一行 `{` 与次行 `{`（内核风格），排除无返回类型的调用/控制语句；
- `cold` 未给 `--cache-root` 时用临时目录并在结束后删除；`cold --repeat` 每次重复前清空缓存根；`warm --repeat` 不清理；
- `--heap-profile` 的空闲端口在启动 serve 前获取，存在标准端口竞争窗口（失败只警告）；
- 非 Linux 平台 `cold`/`warm`/`query`/`soak` 返回 `lwbench: linux only`；`compare` 跨平台可用；
- `--lwclangd` 为含路径分隔符的相对路径时转绝对路径后再作为子进程可执行文件；
- `soak` 立即取第一个采样点，之后每 `--interval` 一点，停止时补最后一点。

## 6. 产物管理

- `bench-results/`（已忽略）保存报告 JSON 与 pprof 文件（`.pprof` 已忽略）；
- `repos/benchmark/`（已忽略）保存合成语料、内核检出与内核 manifest；
- 临时脚本、临时缓存根用后删除。

## 7. 验收

- `internal/synthrepo` 单测通过：确定性、计数与 manifest 一致、覆盖 `#include`/宏/`struct`/`->`/生成头/大文件；
- `synthcorpus --out <tmp> --files 30000` 能生成 3 万文件并记录耗时；
- `scripts/bench-checkout-linux.sh` 能检出内核子集并写 manifest；
- `lwbench cold`/`warm`/`query`/`soak --duration 1m` 在小语料上跑通并产出 JSON 报告；`compare` 输出差值；
- `lwclangd index --json` 字段与 3.2 一致；`--cpuprofile`/`--memprofile` 生成可用 pprof 文件；`serve` 设置 `LWCLANGD_PPROF_ADDR` 后可访问 `/debug/pprof/`；`serve` 发出 `lwclangd/indexSummary`；
- 全部门禁通过：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发改动加 `-race`。
