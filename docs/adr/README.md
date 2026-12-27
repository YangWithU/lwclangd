# 架构决策记录（ADR）索引

本目录保存长期有效的架构/范围/技术取舍决策。一个决策一个文件，短小精炼，记录“做什么 / 不做什么 / 为什么 / 取舍”。

- 命名：`NNNN-slug.md`，编号四位递增；slug 使用 ASCII 小写和连字符。
- 状态：`提议` / `已接受` / `已废弃` / `已被替代`。
- 已接受的 ADR 不修改正文；需要变更时新建 ADR，并在旧文件顶部标注 `状态：已被 ADR-XXXX 替代`。
- 当前阶段的范围、优先级、里程碑和验收记录在 `docs/PHASE*_PLAN.md`；实现细节记录在 `docs/*_DESIGN.md`。
- `docs/JOURNAL.md` 只记录时间线和 ADR/阶段计划链接，不再重复完整决策。
- 决策冲突时的权威顺序：最新已接受 ADR > 当前阶段计划 > 设计文档 > 代码。
- 模板见 [`TEMPLATE.md`](TEMPLATE.md)。

## 索引

| 编号 | 标题 | 状态 | 日期 | 来源 / 关联 |
|---|---|---|---|---|
| [0001](0001-pure-go-no-cgo.md) | 纯 Go 实现，默认 CGO_ENABLED=0 | 已接受 | 2026-12-27 | D01/D16/D19 |
| [0002](0002-no-diagnostics.md) | 不做诊断、格式化与重构 | 已接受 | 2026-12-27 | D06/P3-001 |
| [0003](0003-compile-commands-optional.md) | 不要求 compile_commands.json | 已接受 | 2026-12-27 | D19/P3-008/P3-012 |
| [0004](0004-disk-index-bounded-memory.md) | SQLite 磁盘索引与有界内存 | 已接受 | 2026-12-27 | D19/D37 |
| [0005](0005-cpp-subset-unknown.md) | C/C++ 子集边界与未知不猜 | 已接受 | 2026-12-27 | D02/D14/D30/D75 |
| [0006](0006-phase4-goal.md) | 第四期主题与范围 | 已接受 | 2026-12-27 | 原 P4-001 |
| [0007](0007-target-scale-validation.md) | 目标规模、平台与验证环境 | 已接受 | 2026-12-27 | 原 P4-002 |
| [0008](0008-index-jobs.md) | 索引并发度与 jobs 配置 | 已接受 | 2026-12-27 | 原 P4-003 |
| [0009](0009-memory-targets.md) | 内存目标与 memory_limit_mb | 已接受 | 2026-12-27 | 原 P4-004 |
| [0010](0010-cold-hot-cache-pipeline.md) | 冷热缓存与索引流水线 | 已接受 | 2026-12-27 | 原 P4-005 |
| [0011](0011-benchmark-corpus-repos.md) | 基准语料与本地仓库目录 | 已接受 | 2026-12-27 | 原 P4-006 |
| [0012](0012-query-feature-scope.md) | 查询与功能范围 | 已接受 | 2026-12-27 | 原 P4-007 |
| [0013](0013-build-makefile-scope.md) | 构建配置与 Makefile 范围 | 已接受 | 2026-12-27 | 原 P4-008 |
| [0014](0014-index-write-startup-path.md) | 索引写入路径与启动热路径 | 已接受 | 2026-12-27 | 原 P4-009 |
| [0015](0015-cache-dir-isolation.md) | 缓存目录与测试隔离 | 已接受 | 2026-12-27 | 原 P4-010 |
| [0016](0016-cache-layout-lifecycle.md) | 缓存目录布局与生命周期 | 已接受 | 2026-12-27 | ADR-0015 / M0-Pre，设计见 `docs/CACHE_LAYOUT_DESIGN.md` |
| [0017](0017-benchmark-tooling-and-metrics.md) | 基准语料、运行指标与性能剖析 | 已接受 | 2026-12-27 | M0，设计见 `docs/BENCHMARK_DESIGN.md` |
| [0018](0018-index-write-path.md) | 索引写入路径与启动热路径（M1 实现决策） | 已接受 | 2026-12-27 | ADR-0008 / ADR-0014 / M1，设计见 `docs/INDEX_WRITE_DESIGN.md` |
| [0019](0019-m2-write-optimization.md) | M2 写入优化（SQLite 写入路径与 include 延迟收敛） | 已接受 | 2026-12-27 | M2 批次 1，设计见 `docs/INDEX_WRITE_DESIGN.md` 第 12 节 |

第一、二期的其余历史决策仍保留在 `docs/IMPLEMENTATION_MAP.md` 的 D 表中；后续触碰这些决策时，新建 ADR 并标注与旧 D 编号的关系。
