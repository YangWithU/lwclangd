# lwclangd

面向嵌入式 C/C++ 的轻量代码导航服务器：纯 Go、`CGO_ENABLED=0`、低内存、项目级配置，不要求 `compile_commands.json`，通过标准 LSP 提供定义/实现/声明、悬停、符号与局部变量类型信息。

## 文档

- [实现地图与决策基线](docs/IMPLEMENTATION_MAP.md)
- [测试策略与测试用例方案](docs/TEST_STRATEGY.md)
- [上游调研计划](research/PLAN.md)
- [上游调研汇总](research/SYNTHESIS.md)
- 调研笔记：`research/notes/`

## 许可证

MIT，见 [LICENSE](LICENSE)。
