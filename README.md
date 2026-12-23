# lwclangd

面向嵌入式 C/C++ 的轻量代码导航服务器：纯 Go、`CGO_ENABLED=0`、低内存、项目级配置，不要求 `compile_commands.json`，通过标准 LSP 提供定义/实现/声明、悬停、查找引用、重命名、调用层级、语义高亮、补全与签名帮助、符号与局部变量类型信息。

## VS Code

A VS Code extension lives in [`extension/`](extension/) and ships in the release VSIX with prebuilt `windows-amd64` and `linux-amd64` binaries bundled — one package works on both platforms. Install via **Extensions: Install from VSIX** from a GitHub release, or set `lwclangd.path` to a custom binary. A workspace `.lwclangd.toml` is optional (see `lwclangd.configPath`).

## 文档

- [实现地图与决策基线](docs/IMPLEMENTATION_MAP.md)
- [测试策略与测试用例方案](docs/TEST_STRATEGY.md)
- [上游调研计划](research/PLAN.md)
- [上游调研汇总](research/SYNTHESIS.md)
- 调研笔记：`research/notes/`

## 许可证

MIT，见 [LICENSE](LICENSE)。
