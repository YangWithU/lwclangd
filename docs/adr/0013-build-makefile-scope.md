# ADR-0013: 构建配置与 Makefile 范围

- 状态：已接受
- 日期：2026-12-27
- 阶段：第四期
- 关联：`docs/PHASE4_PLAN.md`、原 P4-008、ADR-0003

## 背景

真实仓库不使用 `compile_commands.json`；Makefile 现状尚不明确，不能在没有案例的情况下扩大解析承诺。

## 决策

做什么：

- 保持静态解析 Makefile、不执行 make 的既有决策；
- Makefile 语义增强（外部变量注入、`$(shell)`/`.config` 等）保留为后续 ToDo，按真实案例再评估；
- 当前阶段只保证既有递归 Makefile 与按目录 flags 不被破坏。

不做什么：

- 不做 `compile_commands.json` 的 Linux→Windows 路径映射与自动发现；
- 不做 ARM/MIPS/musl sysroot 与多目标 profile；
- 不在本期承诺新的 Makefile 语义功能。

## 备选方案与取舍

- 预先扩展 Makefile 解析器：缺少真实样本，容易做错方向，不选；
- 引入 make 执行：违反 ADR-0003 与跨平台约束，不选。

## 影响与验收

- 现有 Makefile 测试与语料回归保持通过；
- 后续新增 Makefile 决策必须新建 ADR 并带真实案例。
