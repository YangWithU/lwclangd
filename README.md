# lwclangd

面向嵌入式 C/C++ 的轻量代码导航服务器：纯 Go、`CGO_ENABLED=0`、低内存、项目级配置，不要求 `compile_commands.json`，通过标准 LSP 提供定义/实现/声明、悬停、查找引用、重命名、调用层级、语义高亮、补全与签名帮助、符号与局部变量类型信息。

第三期增强：递归 Makefile 与按目录编译参数、内置 Linux/glibc/x86_64 sysroot（含 Linux UAPI 头与平台预定义宏）、hide-set 递归宏展开与 hover `Expands to:`、默认简洁 hover + `[hover] debug` 调试模式、`*.pb-c.h` 生成头统一索引。

## 命令行

```sh
lwclangd serve --stdio [--config PATH]
lwclangd index [--config PATH]
lwclangd init [--config PATH] [--force] [--print]
lwclangd version
```

`lwclangd init` 生成带检测摘要的 `.lwclangd.toml` 模板；不写文件时可用 `--print` 查看内容，`--force` 才覆盖已有文件。没有配置文件时使用默认值，并自动导入 `compile_commands.json` 与 `GNUmakefile`/`makefile`/`Makefile`。配置文件只用于覆盖自动发现结果。

## VS Code

扩展在 [`extension/`](extension/)，发布 VSIX 内置 `windows-amd64` 与 `linux-amd64` 二进制，一个包可在 Windows 和 Linux 上使用。通过 **Extensions: Install from VSIX** 安装，或设置 `lwclangd.path` 指向自定义二进制。

扩展会在 C/C++ 工作区打开时激活并开始索引，状态栏常驻显示索引/就绪/错误状态；配置文件和构建输入变化后自动重启服务。可用命令包括 `lwclangd: Restart Server`、`lwclangd: Diagnose`、`lwclangd: Create Config File` 等，详见 [`extension/README.md`](extension/README.md)。

服务端在 `initialize` 时使用 `workspaceFolders`（回退到 `rootUri`、`rootPath`、进程 cwd）确定工作区根目录，不再只依赖进程 cwd。

## 文档

- [架构决策记录（ADR）索引](docs/adr/README.md)
- [第三期实施计划](docs/PHASE3_PLAN.md)
- [第四期实施计划](docs/PHASE4_PLAN.md)
- [决策时间线](docs/JOURNAL.md)
- [实现地图与技术基线](docs/IMPLEMENTATION_MAP.md)
- [测试策略与测试用例方案](docs/TEST_STRATEGY.md)
- [上游调研计划](research/PLAN.md)
- [上游调研汇总](research/SYNTHESIS.md)
- 调研笔记：`research/notes/`

## 许可证

MIT，见 [LICENSE](LICENSE)。
