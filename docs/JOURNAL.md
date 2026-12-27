# 决策 Journal（项目时间线）

本文件只记录项目时间线：日期、阶段、ADR 链接、里程碑与状态变化。
完整决策（做什么 / 不做什么 / 理由 / 取舍）统一记录在 `docs/adr/`；阶段范围与验收见 `docs/PHASE*_PLAN.md`。
2026-12-27 之前的条目为历史完整日志，已逐步迁移到 ADR；新决策不再直接写入本文件全文。

状态用：已定 / 待确认 / 已撤销 / 已被替代（历史条目使用）。

---

## 2026-12-27（第四期需求对齐）

- 新增基础约束 ADR-0001～ADR-0005（纯 Go、无诊断、compile_commands 非必需、SQLite 磁盘索引与有界内存、C++ 子集边界）。
- 新增第四期 ADR-0006～ADR-0015（原 P4-001～P4-010），实施计划见 `docs/PHASE4_PLAN.md`。
- 进入第四期 Spec 阶段：新增 ADR-0016 与 `docs/CACHE_LAYOUT_DESIGN.md`（M0-Pre 缓存目录布局与生命周期设计定稿）。
- M0-Pre 实现完成：新增 `internal/cache` 包、`[cache]` 配置节、`lwclangd cache list/prune`；`cache_dir` 改为缓存根，布局改为 `workspaces/<键>/` + `shared/sysroot/`；SQLite 关闭时 checkpoint；`internal/testkit.IsolateCache` 测试隔离；完整门禁与 4 核无关的端到端验收通过。
- M0 设计定稿：新增 ADR-0017 与 `docs/BENCHMARK_DESIGN.md`（3 万文件合成语料、Linux v6.12 子集、`cmd/lwbench` 冷/暖/查询/1 小时浸泡、`index --json` 统计、pprof 入口、`lwclangd/indexSummary` 通知）。
- M0 实现完成：`internal/synthrepo` + `cmd/synthcorpus`、`cmd/lwbench`（cold/warm/query/soak/compare）、`scripts/bench-checkout-linux.sh`；运行统计与失败分类、`index --json`/`--cpuprofile`/`--memprofile`、`serve` 的 `LWCLANGD_PPROF_ADDR` 与 `lwclangd/indexSummary`；`lwclangd index` 的 2 分钟硬编码超时移除（原 M1 项，提前到 M0 为基线让路）。
- 语料就绪：合成 3 万/1000/200 文件语料生成于 `repos/benchmark/`（不入库）；Linux v6.12 稀疏检出 32014 个 C/H（commit `adc218676eef25575469234709c2d87185ca223a`）。
- 实测基线（4 核单次）：synth-1000 冷 199.6 s / 峰值 869 MB / DB 155 MB，暖 167.2 s（未跳过未变文件）；synth-200 冷 46.8 s / 713 MB / DB 94 MB，查询 p50 140 ms、6 次 `workspace/symbol` 超时。3 万文件完整基线待 M1 写入路径修复后补测。
- M1 设计定稿：新增 ADR-0018 与 `docs/INDEX_WRITE_DESIGN.md`（批量事务、候选 name 清理、注入宏共享 `macro_sets`、启动元数据跳过、`jobs`、include 重解析批处理、扫描并行、库上限配置）。
- `AGENTS.md` 新增“早期阶段原则”：根治优先、不考虑向前兼容、允许根本性重构。
- M1 实现完成：存储层（schema 4、`ReplaceFiles`、候选 name 清理、`macro_sets`、`FileSummaries`/`FileIncludes`/`ReplaceIncludes`/`UpdateFileStat`）、索引器（单写者 + 64 文件/100 ms 批队列、批钩子、`PendingWrites`）、工作区（启动元数据预填与跳过、有界并行读、include 重解析最小路径、`jobs`/`library_max_files`）三块合并；修复符号 ID 缺少 `NameSpan` 导致的内核批量写库失败、lazy root 条目每次启动被删并重新索引、批次 5 s 超时过短导致的写入失败。
- M1 实测（4 核单次）：synth-30000 冷 49.0 s / 峰值 2.39 GB / DB 482 MB，暖 1.3 s；Linux 内核子集冷 475.9 s / 峰值 5.83 GB / DB 4.89 GB（32833 文件、4.25M 符号、27.8M occurrences），暖 1.7 s。合成语料与暖启动达标；内核冷索引与峰值内存未达标，分别列为 M2 同期性能任务与 M2 内存目标。
- M2 写入优化专项研究完成（独立 worktree，临时产物已清理）：预编译语句缓存 + 批量 name intern + 宏集缓存 + schema 5（`occurrences` `WITHOUT ROWID`、合并冗余索引）+ 有限 pragma + include 延迟收敛，完整内核实验值冷索引 475.9 s → 165.2 s、DB 4.90 → 3.53 GB、峰值 RSS 5.83 → 4.72 GB，符号/未解析 include/失败数与基线一致；occurrence BLOB 模型微基准写 −66%、体积 −65%，因需重写查询路径决定延后到 M4 前评估。
- M2 计划更新：新增 ADR-0019 与 `docs/INDEX_WRITE_DESIGN.md` 第 12 节；M2 拆为批次 1 写入优化（A+C）、批次 2 内存主体、批次 3 冷热分层与查询路径。确认不做 occurrence attrs 打包、`synchronous(OFF)`、`mmap_size`、加大批次。
- M2 批次 1 实现完成并合并（`8f13c10` 存储层 schema 5/语句缓存/批量 name intern/宏集缓存/pragma；`9ea2bd0` workspace 与 app 的 include 延迟收敛、`Ready` 门控、`runIndex`/`serve` 收敛循环）。实测（4 核单次）：synth-30000 冷 20.2 s / DB 342 MB；内核子集冷 149.3 s（原 475.9 s）/ CPU 290.5 s / 峰值 RSS 4.66 GB（原 5.83 GB）/ DB 3.59 GB（原 4.89 GB），`generation` 266485 → 519，符号/未解析 include/失败数与 M1 一致。`lwbench query` 仍有 6/30 次 `workspace/symbol` 超时（批次 3 处理）。
- 确认 3 万 C/H 文件规模、Linux/x86_64、4 核默认并发、内存红线 1.8 GB / 空闲 1 GB；缓存目录与测试隔离修复排入 M0-Pre。
- 手工清理 `~/.cache/lwclangd`（约 4.6 GB）及根目录旧产物 `analysis.test`、`indexer.test`、`lwclangd.exe`。
- 第三方参考/基准仓库统一迁入 `repos/`（`repos/reference/`、`repos/benchmark/`），整体 git 忽略。

---

## 2026-12-24（第三期需求对齐）

### P3-000 第三期总方向
- **决策**：第三期按"把嵌入式/系统 C 实用场景做扎实"推进：宏展开、构建系统探测（Makefile）、
  真实语料正确率；性能专项优化后置。
- **理由**：用户实际工作环境是"Windows 主机 + Linux 目标 + 递归 Makefile + 混编开源网络代码"，
  这与"再加更多 LSP 功能"相比更痛。
- **状态**：已定。

### P3-001 诊断功能
- **决策**：完全不做诊断；不接外部编译器（gcc/clang）做诊断。
- **理由**：用户平时直接用编译器校验，诊断工作量与误报风险不值得；保持纯 Go 静态分析。
- **状态**：已定。

### P3-002 Hover 分层与 Debug Mode
- **决策**：默认 hover 只显示简洁的签名/类型（宏带 `Expands to:`），不显示定义路径与
  证据元数据；定义位置改由 Ctrl+点击呈现；Debug Mode 打开后才显示完整证据块
  （kind/type/confidence/declared in/definition/flags/guard/origin/other candidates）。
- **开关**：`.lwclangd.toml` 的 `[hover] debug`，默认 `false`；VS Code 设置映射以后可选。
- **理由**：日常开发只要快速确认"这是什么"，详细证据会干扰阅读；保留 Debug Mode 供排障。
- **状态**：已定。

### P3-003 宏展开
- **决策**：支持递归宏展开，函数宏做参数替换（`#`/`##` 按 C 语义处理），hover 展示
  `Expands to:`，行为参考 clangd；详细设计见 `docs/MACRO_EXPANSION_DESIGN.md`。
- **算法**：hide-set（Prosser 算法，对应 C11 6.10.3.4）+ 资源 caps；不使用朴素深度上限递归，
  也不做完整预处理器。
- **上限**：深度 64、步数 512、输出 2048 tokens、默认展示 2048 bytes、单次展开时间预算
  10 ms；宏体/实参各 64 KiB、实参/形参各 64。超限显式返回 partial/truncated，不静默截断。
- **阶段**：第三期做 P0+P1（对象宏、函数宏基本替换、`#`/`##`）；`__VA_ARGS__`/命名可变参
  等 P2 内容暂缓，按语料统计再评估。
- **hover**：默认显示签名 + `Expands to:` + 完整递归展开（最多 2 KB）；宏链、一层展开、
  guard、来源、候选、资源计数放到 Debug；定义处不显示 `Expands to`。
- **缓存**：本期只做单次 hover 内 memo；跨请求 LRU 等性能专项、且具备 overlay 修订后再做。
- **理由**：hide-set 是正确性机制，caps 只防资源爆炸；完整预处理器成本过高，且与
  “纯 Go、低内存、无需完整构建环境”的定位冲突。
- **状态**：已定。

### P3-004 自带 Linux/glibc 头
- **决策**：内置 Linux/glibc 系统头作为索引 root，提供默认 Linux 目标 profile
  （预定义 `__linux__`、`__GLIBC__`、架构宏等），Windows 主机上也按 Linux 目标语义解析。
- **理由**：用户在 Windows 上改 Linux 网络设备代码，宿主缺少 Linux 系统头，此前 clangd 因此
  大量解析失败；产品不会在 Windows 构建/运行，故目标语义可固定为 Linux。
- **许可证**：用户明确不关心许可证（自用工具）；仍按惯例保留来源声明。
- **默认目标**：先按 Linux/glibc/x86_64，架构可配置；不按宿主 Windows 推断目标语义。
  若确认产品实际为 ARM/MIPS，再调整默认 profile。
- **补充（语料调研）**：sysroot 除 glibc 头外必须同时包含 Linux UAPI 的 `linux/`、`asm/`、
  `asm-generic/`。hostapd 与 libuv 大量使用 `<linux/if_ether.h>`、`<linux/wireless.h>`、
  `<linux/errqueue.h>` 等内核 UAPI 头；只内置 glibc 会导致网络/系统 C 头解析率明显下降。
  合成工程保留 `<linux/if_ether.h>` 用例锁住该能力。
- **状态**：已定。

### P3-005 公开嵌入式样本
- **决策**：采用组合语料：STM32CubeF4 + libopencm3 + hostapd/libuv 扩展 + 自建"行业形状"合成工程；
  公开语料分析/筛选可外包给子代理，结果报回决策中心。
- **理由**：没有单一公开仓库能覆盖"厂商宏、递归 Makefile、Linux 网络 C"三种形态。
- **角色调整（语料调研）**：STM32CubeF4 v1.29.0 的 `Projects/*` 没有 Makefile（只有
  Keil/IAR/STM32CubeIDE 工程和 CMSIS-DSP 的 CMakeLists），因此它只用于 CMSIS/HAL 宏、
  条件编译与导航语料，不承担递归 Makefile/公共 `.mk` 覆盖；Makefile 覆盖由 libopencm3、
  hostapd 与合成工程承担。合成验收查询集不包含尚未承诺的 variadic 宏。
- **状态**：已定。

### P3-006 真实仓库形状
- **决策**：记录并作为第三期需求来源：根 Makefile + 公共 `.mk`（默认 `-O2`）只做递归分发；
  子目录 Makefile 编译 `.c/.h` 为 `.o` 并链接 `.so`/ELF；代码来源 OpenWrt/hostapd/
  freeradius/openldap/winbindd；protobuf + unixsocket 做进程间 RPC；libuv 异步事件循环；
  产品为 Linux AC 控制器。详细描述见根目录 `AGENTS.md`。
- **影响**：现有"仅根 Makefile"的解析在真实仓库中基本无效；第三期必须实现递归 Makefile、
  公共 `.mk` 继承与按目录生效的 flags，不能再用单一全局 flags。
- **状态**：已定。

### P3-007 protobuf-c 生成头
- **决策**：支持对编译机提取的 `*.pb-c.h`（protobuf-c 生成的 Message 结构体/枚举/函数声明）
  进行索引、符号查询与类型推导。
- **状态**：已定（具体接入与测试方案待设计）。

### P3-008 Makefile 执行方式（动态 vs 静态）
- **决策**：服务端不执行 `make`（包括 `make -n`/`-p`/`-q` 等）；第三期以静态递归解析为主：
  跟随 `$(MAKE) -C`、公共 `.mk` 继承、按目录生效 flags。需要的 per-file 精确参数由用户在
  Linux 构建机上显式用 Bear/compiledb 生成 `compile_commands.json`，lwclangd 只读导入；
  本期不实现内置 `capture-make`。
- **理由**：`make -n` 仍执行 `$(shell)`、含 `$(MAKE)` 的 recipe 及被 include makefile 的
  生成规则，自动执行等于运行仓库代码；用户是 Windows 主机 + Linux 目标，工具链/路径/生成物
  不匹配；动态只覆盖实际构建图而非静态超集；现有 `compile_commands.json` 导入已能在
  Linux 构建机显式生成后提供精确信息。详细评估见 `docs/MAKEFILE_MODE_ANALYSIS.md`。
- **业界对照**：clangd 消费编译数据库而不执行 make；ccls 的编译数据库命令需显式开启；
  CMake Tools 是独立构建扩展，不是 LSP 默认行为。
- **状态**：已定。

### P3-009 跨代理共享约定
- **决策**：根目录 `AGENTS.md`（≤900 行硬限制）记录跨代理共享的项目事实与约定；
  `docs/JOURNAL.md` 记录所有决策（含不做）。后续所有功能/非功能取舍必须落 Journal。
- **状态**：已定。

### P3-010 宏候选优先级与 hover 证据门控
- **决策**：宏候选按“真实源定义（当前文件/HeaderContext/include 闭包）> 工程注入 defines >
  平台 profile > 内置宏表”排序；同优先级按当前文件、最近 include。展开、hover、类型推导共用
  这一选择。默认 hover 的 Kind/Unknown/Evidence 等证据字段必须由 Debug 开关门控。
- **理由**：现有候选按 include 距离排序，距离为 0 的合成宏可能排在真实头文件定义之前；
  `hoverMarkdown` 无条件追加证据会让默认简洁 hover 失效。详见 `docs/MACRO_EXPANSION_DESIGN.md`。
- **状态**：已定（已实现）。

### P3-011 Makefile 未定义外部变量策略
- **决策**：在解析图中从未赋值、且不是已知内置变量或可静态判定的变量，在 `ifdef`/`ifndef`
  中判 Unknown（两边都收，标 `ConfidenceCondition` 并记 `CaveatUnknownCond`）；有明确赋值或
  已知内置的仍按 make 语义判 true/false。对 caveat/include/define 数量设上限。
- **理由**：变量可能来自环境、命令行或生成的 `.config`；当前 `isDefined` 只看解析到的变量，
  直接判 false 会造成假阴性。Unknown 两边收与“未知是一等结果”一致，代价是 caveat 和结果
  放宽。详细评估见 `docs/MAKEFILE_MODE_ANALYSIS.md`。
- **状态**：已定（已实现）。

### P3-012 外部编译数据库路径映射
- **决策**：第三期不新增 `compile_commands.json` 的 Linux→Windows 路径前缀映射；只保留现有
  导入能力并文档化“在 Linux 构建机用 Bear/compiledb 显式生成”的路径。未来确认实际使用外部
  DB 后，再单独评估映射配置。
- **理由**：第三期主线是静态递归解析；现有导入不会自动映射构建机绝对路径，先确认需求，
  避免为可选路径增加配置面。
- **状态**：已定（本期不做）。

### P3-013 `#undef` 与 include 顺序
- **决策**：第三期沿用现有 include 闭包/同文件 offset 的可见性近似，不承诺完整 TU 语义；
  当前打开 buffer 的有限 `#undef` 修正可作为 P1 的可选改进，头文件级精确时间线不做。
  遇到无法唯一确定的定义时显式标记 unknown/多候选，不猜。
- **理由**：完整 `#undef`/include 顺序需要记录预处理事件，属于完整预处理器范围；当前
  设计只做查询期展开，不改变索引事实。后续如需要再单独设计。
- **状态**：已定（已实现）。

### P3-014 Makefile flags 口径
- **决策**：语义索引只提取 `-D`、`-I`、`-isystem`、`-std=`；`-O2`、`-fPIC`、告警等非语义
  flags 不进入 `makefile.Result`，不做语义断言。合成工程保留这些 flags，用于验证解析器
  遇到它们不会误收；验收只断言 `-D/-I/-std`。
- **理由**：这些 flags 不改变 include/define/std，当前也没有消费方；用户需求是让语义解析
  正确，而不是保存完整构建命令行。确需展示完整 flags 时另做 Debug/原始接口，不塞进索引。
- **状态**：已定。

### P3-015 多目标 profile
- **决策**：第三期只支持默认 Linux 目标 profile，不新增 per-root `target` 字段。STM32CubeF4
  与 libopencm3 语料只做宏定义/导航 smoke，不对 ARM 条件分支做硬断言；Linux 语料承担
  条件分支验证。后续若要同时分析 Linux 与 bare-metal，再单独立项加 per-root profile。
- **理由**：用户产品是 Linux；ARM bare-metal 还需对应的 newlib/CMSIS 系统头和预定义宏，
  超出本期；不为了测试语料扩充生产配置。当前 Config/Root 没有 target 字段，保持现状。
- **状态**：已定（本期不做）。

### P3-016 protobuf-c 生成头统一处理
- **决策**：不写专用解析器，不按 `*.pb-c.h` 文件名特判；生成头按普通 C 头索引。通过
  `[[root]]`（`kind = "library"`、`headers_only = true`）或 root 的 `includes` 配置生成头目录，
  也可由 Makefile `-I`/compile_commands 提供；`protobuf-c/protobuf-c.h` 由用户加入同一
  include 路径或 root。
- **理由**：生成头本质是 struct/enum/宏/函数声明，现有 extract 已支持；已有 include 目录
  机制能统一处理，特判只增加维护面。唯一额外要求是 protobuf-c 公共头可见，否则相关宏
  不可见、类型与展开会降级。
- **注意**：工作区外的生成头目录必须配置为 library root 才会被扫描索引；工作区内若命中默认
  exclude（`build`、`**/generated/**`），需调整 `[index] exclude` 或改用独立 root。
- **验收**：合成工程放 fake `protobuf-c/protobuf-c.h` 与 `*.pb-c.h`，验证索引、跳转、hover、
  宏展开与 include 解析。
- **状态**：已定。

### P3-017 sysroot 来源与打包
- **决策**：第三期内置 `sysroot/linux-x86_64/`：精选 glibc 头 + Linux UAPI（`linux/`、
  `asm/`、`asm-generic/`）+ GCC 内建头；由一次性脚本从固定版本提取并提交，运行时经
  `go:embed` 内嵌、首次使用解压到缓存目录，作为隐式 `library` root（`headers_only=true`）
  加入索引；平台预定义宏经 D70 defines 通道注入。默认使用本机已验证的 glibc 2.44 +
  linux-api-headers 7.1（x86_64），版本记录在 sysroot 的 VERSIONS 文件。
- **理由**：本机 `/usr/include` 有完整 glibc/UAPI，无需从内核源码重建；整目录 436 MB 含大量
  第三方库，精选后约 10 MB。提交精选目录 + 内嵌可保证 Windows 单二进制离线可用、版本可追溯。
  若目标实际是 ARM/MIPS 或 musl，需替换/新增对应 sysroot。
- **状态**：已定。

### P3-018 Hover 默认格式与 Debug 接线
- **决策**：默认（`debug=false`）符号只显示签名代码块；宏显示 `#define` 签名，有调用点且
  展开可用时追加 `Expands to:` 代码块，仅异常时追加一行状态；表达式显示类型代码块；
  不显示路径、kind、guard、confidence、evidence、候选列表。Debug 保留现有证据并追加宏链、
  一层展开、来源/候选、资源计数。开关为 `.lwclangd.toml` `[hover] debug`（默认 false），
  由 `analysis.Query.Debug`/`analysis.Hover.Debug` 传入 LSP，`hoverMarkdown` 的
  `Kind`/`Unknown`/`Evidence` 只在 Debug 追加。
- **理由**：默认回答“这是什么/展开成什么”，详细证据放 Debug；必须同时改 analysis 与 LSP
  映射，否则通用证据追加会让简洁模式失效。候选排序按 P3-010 共用。
- **状态**：已定（已实现）。

### P3-019 递归 Makefile 设计定稿
- **决策**：`makefile.Result` 增加 `Scopes []Scope`（`Directory/Makefile/Flags/Caveats`），保留
  聚合 `Flags` 兼容；新增树形解析入口，每次 make invocation 独立 cwd/变量表，识别
  `$(MAKE) -C`/`--directory=`/`cd && $(MAKE)` 及命令行 `VAR=value`，按 make 语义传播
  export/命令行变量（父普通变量不自动继承）；补 `CURDIR`/`MAKEFILE_LIST`/`MAKE`/`MAKELEVEL`
  与纯文本函数；`$(shell)`/`$(eval)` 不执行并记 caveat；未定义外部变量按 P3-011 判 Unknown；
  递归深度 8、文件数 512、include 深度 8，`(cwd, makefile)` 防环。配置层新增
  `MakefileFlagsFor(path)` 按最长目录前缀匹配，优先级 compile_commands > Makefile scope >
  TOML root。
- **理由**：真实仓库根 Makefile 只递归、子目录独立编译；当前全局 flags 合并会污染兄弟目录，
  必须按目录作用域解析。静态解析不执行 make，符合 P3-008。
- **状态**：已定（已实现）。

### P3-020 第三期实施计划与权重
- **决策**：按 `docs/PHASE3_PLAN.md` 推进。权重：sysroot/profile、递归 Makefile、hover 分层+
  候选排序最高；宏展开接入次之；pb-c.h 与语料验收随后。实现顺序：M0 hover/Debug/候选排序 →
  M1 宏展开接入 → M2 sysroot/profile → M3 递归 Makefile → M4 pb-c.h → M5 合成工程与语料。
- **理由**：按真实工作流收益与依赖关系排序；宏展开纯包已完成，可并行接入。
- **状态**：已定。

### P3-021 宏展开 cap 状态语义
- **决策**：所有资源 cap（深度、步数、输出 token、时间、宏体/实参字节、实参/形参数量）触发
  均返回 `partial`/`truncated` 并带原因；语法/语义错误（变参宏、参数个数不匹配、非法粘贴、
  非法算子位置）返回 `unavailable`。额外设置 worklist 上限 4×MaxTokens 作为保护。
- **理由**：cap 是资源保护，不是语义错误；统一返回 partial 便于调用方展示已确定前缀并标明
  截断。`docs/MACRO_EXPANSION_DESIGN.md` 的 cap 表按此对齐。
- **状态**：已定（`internal/macroexpand` 已按此实现）。

### P3-022 Include 解析与索引顺序解耦
- **决策**：`indexer` 新增 `WithFileStoredHook`，在文件 facts 成功写入 store 后、任务完成前
  回调（带 `created` 标记）；app 通过 `resolverAdapter.FileStored` 把新建文件交给
  `Workspace.NoteIndexedFile`，复用 `reResolveForNewFile` 只重解析 tail/raw 匹配的
  includer 边。store 保留既有行为与 schema：目标文件行不存在时 include 边仍记录为
  unresolved；不改 `ExtractVersion`，不引入外部工具。
- **理由**：`includes.resolved_file_id` 外键要求目标文件行已存在，初始扫描或异步索引中
  includer 可能先于 header 落库，边被降级后不再有重解析时机，导致解析/闭包依赖处理顺序。
  在目标文件落库后按文件定向重解析，避免全量 rescan 与 O(n²)；hook 在任务完成前运行，
  pipeline 空闲即代表重解析已完成。
- **状态**：已实现。

### P3-023 sysroot 运行时集成
- **决策**：app 启动时按既有缓存目录策略调用 `sysroot.Materialize`，失败只告警并继续启动；成功后把
  sysroot 作为隐式 `library` root（`headers_only=true`、默认 library priority、稳定名 `sysroot`）
  加入已加载配置，并把 `IncludeDirs()` 作为隐式 include 目录（排在工程/compile_commands include
  之后）和 `PredefinedDefines()` 作为最低优先级平台 defines 注入所有文件；不修改用户 `.lwclangd.toml`。
  平台 define 与用户/root/compile_commands define 同名时保留用户定义；源码 `#define/#undef` 仍覆盖注入。
  隐式 sysroot root 采用按需（lazy）索引：初始扫描跳过，include 解析到 sysroot 头时才入队索引，并在
  目标头入库后重解析引用它的 include 边。注入的合成 define 不再生成零宽 `Symbol`（保留 `Macro` 事实），
  避免大量平台宏挤占 completion 结果。
- **理由**：全量索引 1533 个 sysroot 头在测试中 10 秒仅完成约 178 个（单文件 SQLite 写入开销），会拖垮
  启动与 E2E 超时；按需索引只覆盖实际 include 闭包，默认工程几乎零开销。`extract` 的透明宏递归补环检测，
  处理 GCC `stdbool.h` 的 `bool`/`_Bool` 条件分支互定义。
- **状态**：已定（已实现）。

### P3-024 `#include_next` 解析
- **决策**：`IncludeEdge.IsNext` 为真时，`Workspace.ResolveIncludes` 通过 `includeNextDirs` 仅保留
  有效搜索目录（compile_commands → Makefile scope → root includes → 隐式/sysroot includes）中
  位于当前文件目录之后的项；当前文件目录按清理后的路径精确匹配，找到则从下一项开始搜索，
  不先搜自身目录，也不在剩余目录耗尽后回退到当前文件目录、向上查找或 fuzzy 匹配。找不到当前
  文件目录时保守回退：搜索全部有效目录但排除当前文件目录本身，避免自解析；找不到则记为
  unresolved。`include_next` 不再区分引号/尖括号（与 GCC 一致，都走剩余搜索路径），普通
  `#include` 的引号规则与解析顺序不变。
- **理由**：GCC 内建头（如 `gcc-include/stdint.h`、`limits.h`）用 `#include_next` 转发到 glibc；
  旧解析会回到同一 gcc-include 文件形成自环，且 glibc 头尾部的 `#include_next` 也需在无剩余
  目录时保持 unresolved。按当前文件目录精确匹配可覆盖 sysroot 与显式 `-I` 场景；当前目录不在
  搜索路径时（如子目录内的头文件通过根目录 `-I` 找到）采用排除自身的保守回退，不猜测祖先目录位置。
- **状态**：已定（已实现，含单元测试与 sysroot 端到端回归）。

### P3-025 typedef 签名与 typeDefinition 回退
- **决策**：`extract` 生成 typedef 符号签名时直接使用 `buildSignature`，不再额外拼接 `typedef`
  前缀，确保各种 typedef 形式（普通、函数指针、结构体别名、匿名聚合、多声明符、枚举、C++
  模板 typedef）只出现一个 `typedef` 关键字。`analysis` 的 typeDefinition 在沿 typedef 链
  找不到更深目标（函数指针类型、不完整结构体别名、未解析目标）时，回退返回光标所指的
  typedef/type alias 声明；可解析的 typedef/struct/enum 与模板解析路径保持不变。自引用
  typedef 同样回退到其声明本身，循环 typedef 上的变量查询仍返回空结果并正常终止。
- **理由**：重复前缀是提取层拼接错误，会污染 hover 签名；函数指针与不完整结构体没有可跳转的
  底层类型定义，返回光标所指 typedef 声明比返回空候选更符合“转到类型定义”的语义，也满足
  合成语料 T-005/T-007/H-006 的期望。
- **状态**：已定（已实现，含提取与分析单测、golden 更新）。

### P3-026 调用表达式出现位置递归采集
- **决策**：`recordCall` 不再只为调用名写一个标识符出现位置，而是把 `call_expression` 的
  callee（function）与 arguments 子树交给同一套 `walkOccurrenceTree` 递归采集；callee 为
  `field_expression` 时由字段访问逻辑统一记录对象与成员，去掉原先额外补写成员导致的重复项。
  调用点本身仍记录 `OccurrenceCall` 与顶层实参数量，供 arity 过滤使用。递归深度沿用
  `maxWalkDepth`，实参里的宏样标识符、成员访问、嵌套调用、cast 类型名、一元/二元表达式均按
  语法节点类型落到对应 occurrence kind/namespace；字符串/字符字面量不产生标识符出现位置。
- **理由**：此前实参子树不进入 occurrence 表，analysis 的 targetAt 只能回退到外层
  `ExprCall`，导致嵌套宏/标识符 hover 返回 `unknown (unsupported)`（reason: call without
  callee）。递归复用现有分类逻辑避免为每种表达式维护特例，同时保留成员调用的成员名与调用点
  span/arity 语义。合成语料 M-004 已通过；M-008 现能解析 `AC_RPC_SOCKET_PATH`，剩余差距改为
  条件分支冲突导致宏退化为 opaque、`Expands to` 不可用，已在 known-gap 中如实记录。
- **状态**：已定（已实现，含提取/分析与语料回归测试）。

### P3-027 宏冲突分类的 guard 感知
- **决策**：`classifyMacros` 保留原签名并委托给内部 `classifyMacrosWithGuards`；`Extract` 在修复前先用 `guardBuild` 预处理定义分类，最终合并注入定义后再带 `guardBuild` 与 typedef 表重分类一次。同名定义按 guard 状态分层：先比较 Active 定义（唯一 Active 定义胜出且不被其他层污染；多个不同 Active 定义仍冲突为 `MacroOpaque`），没有 Active 时才比较 Unknown 定义，最后才比较 Inactive 定义；只有胜出层内的不同 body/params/variadic 会降级为 `MacroOpaque`，低层定义保留各自的分类，保证在非激活定义处 hover 仍可用。透明/别名解析按同一优先级选代表定义，`buildBlankedCopy` 也只按胜出层决定可空白化与修饰符合并，避免非激活定义压制 Active 定义的 qualifier/attribute 空白化。
- **理由**：此前同名定义只要 body 不同就全部降级为 `MacroOpaque`，导致 `#ifdef __linux__ ... #else ... #endif` 这类互斥分支在 Linux profile 下也变成 opaque，合成语料 M-008 的 `AC_RPC_SOCKET_PATH` hover 报 `Expands to: unavailable (zero-parameter opaque macro kind is ambiguous)`。按 guard 层比较与 analysis 的候选过滤/优先级一致，同时保留真实同分支冲突、宏表冲突与文件内定义覆盖注入定义的既有语义。
- **状态**：已定（已实现，含提取分类/空白化单测、analysis guard hover 集成测试与合成语料回归；基线更新为 50/50 通过、0 known gap）。

---

## 2026-12-23（一期/二期）

一期与二期的技术决策已按编号记录在 `docs/IMPLEMENTATION_MAP.md`（D01–D76 及对应设计文档）。
本 Journal 从第三期对齐开始完整逐条记录；历史决策以 IMPLEMENTATION_MAP 为准，不重复抄录。
