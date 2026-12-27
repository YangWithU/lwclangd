# ADR-0017: 基准语料、运行指标与性能剖析

- 状态：已接受
- 日期：2026-12-27
- 阶段：第四期 M0
- 关联：ADR-0006、ADR-0007、ADR-0009、ADR-0011、`docs/BENCHMARK_DESIGN.md`、`docs/PHASE4_PLAN.md`

## 背景

第四期的验收目标是"3 万文件冷索引 2～3 分钟、峰值 RSS ≤ 800 MB、暖启动 5～10 秒、数据库减半、连续导航 1 小时不持续上涨"。现状没有任何一项可以被测量：没有 3 万文件语料；没有统一的测量工具和口径；`lwclangd index` 只输出 `files/symbols/generation`，解析失败、未解析 include、Makefile caveat、库扫描截断都不可见；没有 pprof 入口；常驻 `serve` 的内存走势从未被观察。

不做基线就进入 M1/M2 优化，既无法判断改动是否有效，也无法定出批量事务大小、并发默认值、热缓存容量这些参数。

## 决策

做什么：

- 仓库内提供确定性合成语料生成器（`internal/synthrepo` + `cmd/synthcorpus`），默认 3 万 C/H 文件、固定种子，生成结果不入库；
- 用固定 tag 的 Linux 内核稀疏检出作为真实复杂度基准，只放 `repos/benchmark/`；
- 新增 `cmd/lwbench` 作为唯一基准入口：冷索引、暖启动、查询延迟、连续导航浸泡测试（soak），固定 4 核约束（`taskset` + `GOMAXPROCS`），结果写 JSON 到 `bench-results/`，提供 `compare`；
- 指标口径：耗时用墙钟；峰值内存用进程 RSS（Linux `/proc` 的 `VmHWM` 与 `index --json` 的 `peak_rss_kb` 取大者）；空闲内存为索引完成后静置采样；数据库体积取 `index.db` 字节数；
- 扩展运行统计：`lwclangd index --json` 输出机器可读汇总（解析失败分类、未解析 include 分子/分母、库扫描截断、Makefile caveat、最后错误）；`serve` 在初始扫描就绪后写同样的汇总到日志并发一条 `lwclangd/indexSummary` 通知；
- 接入 pprof：`lwclangd index --cpuprofile/--memprofile`；`lwclangd serve` 通过环境变量 `LWCLANGD_PPROF_ADDR` 开启 `net/http/pprof`（默认关闭，只监听给定地址）；
- 浸泡测试工具实现 1 小时连续导航（`lwbench soak --duration 1h`），按间隔采样 RSS 并给出斜率与 `stable`/`growing` 判定。

不做什么：

- 不把生成语料、内核检出、基准报告、pprof 文件提交进版本库；
- 不引入外部基准框架或基准数据库；本轮不测 Windows 工作集（后续单独补）；
- 不在 `serve` 默认开启 pprof 监听；
- 不把 3 万文件基准做成每次提交自动运行的 CI 门禁（成本高，按需手动执行）；
- 不改变现有建索引流程的性能参数（并发、批量写入、缓存属 M1/M2）。

## 备选方案与取舍

- 只用手工 `time` 命令和人工记录：口径不一（冷/暖缓存是否清理、有没有绑核），无法对比，不选。
- 引入第三方基准框架（如 hyperfine）：只能测墙钟，不了解 lwclangd 的 JSON 指标、RSS 采样、LSP 查询延迟和浸泡测试，还要额外依赖；直接实现 `lwbench` 更贴合口径。
- 只用真实仓库或只用合成语料：真实仓库不可控、不便复现且有体积/许可限制；合成语料分布理想化；两者都保留，各有分工。
- `serve` 默认监听 pprof 端口：方便但有暴露面；改为环境变量显式开启。

## 影响与验收

- 影响：新增 `internal/synthrepo`、`cmd/synthcorpus`、`cmd/lwbench`、`scripts/`；修改 `internal/model`、`internal/indexer`、`internal/index`、`internal/index/sqlite`、`internal/workspace`、`internal/lsp`、`internal/app`；
- 新增外部可见接口：`lwclangd index --json/--cpuprofile/--memprofile`、环境变量 `LWCLANGD_PPROF_ADDR`、LSP 通知 `lwclangd/indexSummary`；
- 具体字段、分布与参数见 `docs/BENCHMARK_DESIGN.md`；验收以该文档第 7 节为准。
