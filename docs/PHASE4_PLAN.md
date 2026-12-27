# 第四期实施计划

状态：进行中：M0-Pre 与 M0 已完成；M1 起未开始（2026-12-27）。
依据：`docs/adr/README.md`（ADR-0001～ADR-0016，原 P4-001～P4-010）、`AGENTS.md`、第三期实现状态与第四期只读审计结论。

## 0. 目标与边界

第四期主题：**让 3 万文件规模的真实 C 仓库在低内存下可用**。

必修两件事：

1. 首次启动和建索引速度慢、并行度低的问题；
2. 内存占用高（峰值曾到 2 GB）且运行中逐渐上涨的问题，并建立有界的冷热缓存策略。

同时补上日常正确性小修，以及两项明确要求的能力：**跨文件结构体/联合体成员引用**、**`#include` 跳转**。

目标场景：

- 产品运行目标：Linux/glibc/x86_64；开发宿主为 Windows，当前性能验收在 Linux 上执行，Windows 后续补测；
- 源码规模：不超过 3 万个 C/H 文件；
- 不使用 `compile_commands.json`；
- 常规机器按 4 个真实 CPU 核心评估；高核数机器可通过配置放开。

明确不做：

- 诊断、格式化、重构；
- C++ 模板实例化、重载解析、多继承、虚分派等深水区；
- clangd 子进程精度后端；
- 可变参数宏（`__VA_ARGS__` / 命名可变参）展开——后置，按后续语料统计再评估；
- ARM/MIPS/musl sysroot 与多目标 profile——目标已确认 x86_64；
- `compile_commands.json` 的 Linux→Windows 路径映射与自动发现——真实仓库不使用；
- Makefile 新语义功能——现状待确认，保留为后续 ToDo；
- 更换存储引擎、列式快照、SCIP/远程索引。

## 1. 验收指标

### 1.1 性能与并行度

| 项目 | 目标 |
|---|---|
| 并发配置 | `[index] jobs` 与命令行 `--jobs`；`0` 表示自动 |
| 自动值 | `max(1, NumCPU - 1)`；4 核默认 3 个解析/提取 worker，另设 1 个 SQLite 写线程 |
| 3 万文件冷索引（4 核约束） | 目标 2～3 分钟内，M0 基准后校准 |
| 3 万文件暖启动（文件未变） | 目标 ≤ 5～10 秒 |
| 数据库体积 | 去除每文件重复注入宏后较现状明显下降（目标一半以上） |
| 长时间索引 | 后续文件不出现明显逐渐变慢 |

### 1.2 内存

| 指标 | 优化目标 | 验收红线 |
|---|---|---|
| 3 万文件建索引峰值内存 | ≤ 800 MB | ≤ 1.8 GB |
| 索引完成后的空闲内存 | ≤ 300 MB | ≤ 1 GB |
| 连续导航 1 小时 | 不持续上涨，回到空闲水平 | 不回退到单调增长 |

说明：

- 红线是“不能超过”的底线，优化目标才是设计目标；
- 现有 `[workspace] memory_limit_mb` 默认 200 调整为 512，作为 Go 软内存上限与热缓存预算的参考值，可配置；
- 验收在 Linux 上按进程 RSS 记录；Windows 工作集口径后续单独验证，不与 Linux 数据混比。

### 1.3 正确性与能力

- 默认配置（含内置 sysroot）下 rename 可用；
- `#include` 行可以跳到解析到的头文件；
- C 结构体/联合体成员的跨文件“查找引用”可用；
- 高频名字的 references 不因逐处校验在 3 万文件下超时；
- 配置变化（如 `assume_undefined`、`[macro_table]`）能触发对应文件重抽。

## 2. 基准语料与测量方法

### 2.1 合成 3 万文件仓库（主要回归基准）

- 生成器提交进项目，生成结果放临时目录，不提交 3 万个文件；
- 固定随机种子、可配置文件数，默认 30,000 个 C/H；
- 覆盖：目录嵌套、`#include` 闭包、头文件保护宏、对象/函数宏、结构体与跨文件成员访问、类似 `*.pb-c.h` 的生成头、少量 1～3 MB 大文件、简单递归 Makefile；
- 每次改动前后记录：冷索引耗时、暖启动耗时、峰值/空闲 RSS、`index.db` 大小、典型查询耗时。

### 2.2 公开真实仓库（真实复杂度基准）

- 使用固定 tag/commit 的 Linux 内核稀疏检出，选择约 3 万 C/H 文件（或全量做超大规模压力测试）；
- 仅本地作为基准数据，不提交到项目仓库；
- 记录准确版本，保证可复现；
- 作用是真实规模/include 深度/宏密度压力测试，不作为语义正确性基准；正确性继续使用现有 `synth-ac` 与公开嵌入式语料；
- 所有第三方参考仓库与基准仓库统一放在 `repos/` 下（见 `repos/README.md`），不得随手克隆到其他目录。

### 2.3 4 核约束与测量环境

- 当前验证机器为 Linux x86_64；12 核机器同时用于开发回归，验收用 `taskset -c 0-3` 与 `GOMAXPROCS=4` 模拟 4 核目标机器；
- 记录操作系统、Go 版本、提交号、语料版本；
- 真实公司源码不能提供，不要求分享源码；如需校准，只在本机运行基准并反馈耗时/内存/库大小等数字。

## 3. 里程碑

### M0-Pre 缓存目录与测试隔离修复（P0，前置，已完成 2026-12-27）

设计：`docs/CACHE_LAYOUT_DESIGN.md`；决策：ADR-0016（细化 ADR-0015）。

- sysroot 改为全局共享缓存，不再按工作区重复物化；每个工作区缓存只保留自己的 `index.db` 等数据；
- 测试统一隔离缓存目录：`TestMain` 或测试辅助函数将 `XDG_CACHE_HOME` 指向临时目录，或为测试工作区显式指定临时 `cache_dir`，不得写入真实用户缓存目录；
- 增加缓存生命周期管理：记录工作区缓存最后使用时间，提供 `lwclangd cache list` / `lwclangd cache prune`（或自动清理）按时间/体积回收陈旧缓存，并清理无效/孤儿目录；
- 正常关闭时处理 SQLite WAL/SHM，异常退出后的残留可被后续启动或清理命令回收；
- 已有缓存与旧构建产物已于 2026-12-27 手工清理（`~/.cache/lwclangd` 约 4.6 GB）。

验收（已通过）：重复运行完整测试后真实用户缓存目录不新增工作区目录；多个工作区只共享一份 sysroot；`cache prune` 能回收指定时间/体积之前的缓存；无 WAL/SHM 残留累积。实现与验收细节见 `docs/CACHE_LAYOUT_DESIGN.md`。

### M0 基线与可观测性（P0）

设计：`docs/BENCHMARK_DESIGN.md`；决策：ADR-0017。

- 实现 3 万文件合成语料生成器与基准脚本；
- 拉取并记录固定版本的 Linux 内核子集；
- 接入 Go `pprof` 入口，统一输出冷/暖索引时间、峰值/空闲 RSS、DB 大小、查询延迟；
- 提供 1 小时连续导航浸泡测试（soak），按间隔采样 RSS 并判定是否持续上涨；
- 扩展状态/诊断输出：解析失败/超时文件数、未解析 include 比例、Makefile caveat、库扫描截断、最后错误。
- 去掉 `lwclangd index` 的硬编码 2 分钟超时（原属 M1，因阻塞 3 万文件冷索引基线而提前到 M0）。

验收：可重复的基准报告；后续每个改动有前后对比数据。

实测基线（2026-12-27，4 核 `taskset -c 0-3` + `GOMAXPROCS=4`，单次，报告在本机 `bench-results/`）：

| 语料 | 模式 | 耗时 | 峰值 RSS | index.db | 备注 |
|---|---|---|---|---|---|
| synth-1000（1000 C/H） | 冷索引 | 199.6 s | 869 MB | 155 MB | 1021 文件、40362 符号、未解析 include 4/2848 |
| synth-1000 | 暖启动 | 167.2 s | 872 MB | 156 MB | 重启未跳过未变化文件，与冷索引同量级 |
| synth-200（200 C/H） | 冷索引 | 46.8 s | 713 MB | 94 MB | |
| synth-200 | 查询 30 次 | — | 查询前后 398/318 MB | — | p50 140 ms、p95 10.0 s；6 次 `workspace/symbol` 10 s 超时 |
| synth-200 | soak 30 s | — | 基准 513 MB、峰值 989 MB | — | 工具跑通；30 s 窗口的斜率判定仅供验证 |

结论：当前写入路径下 3 万文件冷索引预计需数小时（1000 文件已 200 s、DB 155 MB，注入宏重复写入占大头），3 万文件完整基线在 M1 前两项修复（去掉 `cleanupNames` 全表扫描、宏去重/批量事务）之后补测；Linux 内核子集已检出（32014 C/H，commit `adc218676eef25575469234709c2d87185ca223a`，manifest 在本地 `repos/benchmark/linux-6.12.manifest.json`），同期待测。

### M1 索引吞吐与写入路径（P0，必修 1）

设计：`docs/INDEX_WRITE_DESIGN.md`；实现决策：ADR-0018。

- `[index] jobs` / `--jobs`：解析/提取 worker 可配置；默认自动 `max(1, NumCPU-1)`；SQLite 单写线程独立于解析 worker；
- 消除每文件 `cleanupNames` 的全表扫描（批量清理/延迟清理/引用计数方案实现前评估）；
- 跨文件批量事务（如 32～64 文件或 50～100 ms 窗口），批量插入，减少逐条 SQL；
- 全局平台宏与内置 vendor 宏只保存/维护一份，查询时与文件局部宏合并；文件级 `-D` 保留文件上下文；
- 启动时从数据库加载文件元数据（路径、mtime、size、content_hash、flags_hash），未变化文件不读正文、不重解析；去掉未变化判断前的全量 facts 读取；
- storedHook / include 重解析移出 worker 关键路径，统一批量解析；重解析 include 只更新 include 相关记录，不整文件重写；修复并发读改写窗口；
- 扫描阶段并行读/解码/哈希（受内存预算约束）；每个文件只算一次 SHA-256；排序换标准排序；避免每文件全量复制工作区文件表；
- 提供索引进度/汇总输出；
- 库 root 扫描上限（当前 2 万）调整到覆盖 3 万规模并可配置，触发截断时显式报告。

验收：满足 1.1 指标；数据库体积明显下降；重复/增量索引无逐渐变慢。

状态（2026-12-27）：实现完成并通过全部门禁；实测与偏差见 `docs/INDEX_WRITE_DESIGN.md` 第 11 节。合成 3 万文件冷索引 49 s、暖启动 1.3 s 达标；Linux 内核子集暖启动 1.7 s 达标，但冷索引 476 s、峰值 RSS 5.8 GB 未达 1.1 / 1.2 目标（内存由 M2 处理，冷索引的 occurrences 写入与 include 批重解析列为 M2 同期或后续性能任务）。

### M2 写入优化、内存有界与冷热分层（P0，必修 2）

状态（2026-12-28）：批次 1 写入优化完成（见 `docs/INDEX_WRITE_DESIGN.md` 第 12.5 节）：内核子集冷索引 475.9 → 149.3 s、DB 4.89 → 3.59 GB、峰值 RSS 5.83 → 4.66 GB，synth-30000 49.0 → 20.2 s，正确性指标一致。批次 2、3 未开始。

依据：ADR-0019、`docs/INDEX_WRITE_DESIGN.md` 第 12 节（批次 1）、后续 `docs/MEMORY_CACHE_DESIGN.md`（批次 2、3）。

#### 批次 1（先做）：写入优化（ADR-0019）

- SQLite 写入路径（schema 5）：写事务预编译语句缓存、整批批量 name intern、注入宏集合缓存；`occurrences` 改 `WITHOUT ROWID` 并删 `id`/`occurrences_by_file`，`occurrences_by_name` 列序 `(name_id, ns, file_id, file_order)` 合并掉 `occurrences_by_occurrence_name_id`，`symbols_by_name` 列序 `(name_id, ns)` 合并掉 `symbols_by_symbol_name_id`；旧库直接丢弃重建；
- 有限 pragma 调优：writer `temp_store(MEMORY)`、`cache_size(-16384)`、`wal_autocheckpoint(4000)`；保持 `synchronous(NORMAL)`、`mmap_size(0)`；
- include 延迟收敛：批量冷索引期间推迟 include 重解析，管线排空后循环收敛（只处理仍有未解析边的文件、`Store` 新增 `UnresolvedIncludeFileIDs` / `ReplaceIncludesMany` 单事务批量替换、只 bump 一次 `generation`、`Ready` 需等收敛完成），`runIndex` 与 `serve` 初始扫描都接入；增量/服务路径保持原有批钩子；
- 不做 occurrence BLOB 存储（延后到 M4 之前评估）、不做 attrs 打包、不启用 `synchronous(OFF)` / `mmap_size`、不改批大小。研究实验参考值：完整内核冷索引 475.9 s → 165.2 s、DB 4.90 → 3.53 GB、峰值 RSS 5.83 → 4.72 GB。

#### 批次 2（内存主体）

- 初始扫描分块流式提交，不再保存全量待处理文件内容；
- 索引队列只存路径/元数据，worker 取任务再读盘；队列有界并形成背压；
- 接入 `memory_limit_mb`：Go `GOMEMLIMIT` 软上限、热缓存预算、单文件解析内存预算；批量索引后主动释放内存；
- 大文件/大生成头限制解析并发或单独排队；解析预算触发可见。

#### 批次 3（冷热分层与查询路径）

- 新增按字节预算的有界 LRU 热缓存：打开/overlay 文件 facts、当前 include 闭包 facts、近期查询/宏展开结果、行号索引、name→id 缓存；按 generation + 内容/参数哈希失效；
- 每个请求内部缓存已加载 facts，减少 `Snapshot.File` 每文件多次 SQL 与 include 闭包重复加载；
- LSP `session.docs` 改为有界缓存，`didClose` 释放未打开文件全文；
- `workspace/symbol` 限制返回数量、走名称索引，不加载全仓 facts/全文。

验收：满足 1.2 指标；连续导航不单调增长；查询路径不再反复全量加载。

### M3 正确性与日常体验（P1）

- 修复默认配置下 rename 因隐式只读 sysroot 被全局拒绝的问题，收窄为仅目标位于覆盖不完整只读 root 时拒绝；补默认 sysroot 端到端回归；
- `#include` 跳转与 documentLink：为 `IncludeEdge` 补充定位信息；未解析 include 明确不跳转；
- 编辑期一致性：overlay 解析完成后刷新 semantic tokens / 按最新内容校验；透传客户端 LSP 文档版本；去掉 `didSave` 的重复抽取；
- 可观测性：状态/诊断汇总解析失败、未解析 include、Makefile caveat、扫描截断、最后错误；只报状态，不做编辑器内诊断波浪线；
- 配置失效：`assume_undefined`、`[macro_table]` 纳入需要重抽的判断。

验收：默认配置下 rename 可用；include 可跳转；编辑后高亮与文档版本一致；状态可解释 unknown/未解析原因。

### M4 查询与语义能力（P1）

- 跨文件结构体/联合体成员查找引用：覆盖 `ptr->field`、`obj.field`；按名称索引 + 接收者类型/所属 record 绑定校验；保持未知不猜与 guard 过滤；字段 rename 在同一套校验可安全扩展时一起支持，否则先保证 references；
- references/rename 批量校验与同实体缓存，避免高频名在 3 万文件下触发 LSP 超时；
- `workspace/symbol` 使用数据库名称索引并限制结果；
- 可变参数宏后置，不在本期承诺。

验收：合成跨文件成员访问用例与公开语料通过；高频名 references 不超时；无明确绑定时显式降级。

### M5 升级迁移与规模维护（P2）

- 索引格式/提取器/宏表版本变化不再整库 DROP 重建：按文件版本懒重建或旧库继续可用、后台逐步重建；
- 升级迁移与 schema 变更提供可回退/可中断路径；
- Makefile 语义增强保留在 ToDo，不排本期承诺；如果后续有真实例子驱动，再单独评估外部变量注入等小改。

## 4. 测试与门禁

- 常规门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发改动加 `-race`；
- 基准门禁：3 万文件合成语料冷/暖索引、4 核约束验收；Linux 内核子集定期复测；
- 不把生成语料、第三方参考仓库、基准结果提交进版本库；临时产物用后清理；
- 文档不写行号，引用使用符号名/提交号/文档章节。
