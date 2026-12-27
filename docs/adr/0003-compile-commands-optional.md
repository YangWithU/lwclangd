# ADR-0003: 不要求 compile_commands.json

- 状态：已接受
- 日期：2026-12-27
- 阶段：长期约束
- 关联：`docs/IMPLEMENTATION_MAP.md` D19、`docs/JOURNAL.md` P3-008/P3-012

## 背景

用户的真实仓库使用递归 Makefile，开发机是 Windows，构建/运行在 Linux；生成并映射 per-file 编译数据库成本高。

## 决策

做什么：

- 以项目级 `.lwclangd.toml` 为主配置；
- 允许可选导入已有的 `compile_commands.json` 补充精准参数；
- Makefile 使用纯静态解析，按目录生效 flags。

不做什么：

- 不要求 `compile_commands.json` 作为可用前提；
- 不执行 `make` / `make -n` / `make -p`，不内置 `capture-make`；
- 不做 Linux→Windows 编译数据库路径映射（第四期确认真实仓库不使用）。

## 备选方案与取舍

- 以内置捕获 make 为默认：会执行仓库脚本，且跨平台路径/工具链不一致，不选；
- 完全只读编译数据库：对无编译数据库的嵌入式仓库不友好，不选。

## 影响与验收

- 配置不完整时必须降级可用，并在状态/caveat 中说明原因；
- Makefile 解析产物用于 `-D`/`-I`/`-isystem`/`-std=` 语义参数。
