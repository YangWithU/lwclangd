# ADR-0001: 纯 Go 实现，默认 CGO_ENABLED=0

- 状态：已接受
- 日期：2026-12-27
- 阶段：长期约束
- 关联：`docs/IMPLEMENTATION_MAP.md` D01/D16/D19

## 背景

项目要同时支持 Windows 和 Linux，交付预编译二进制和 VS Code VSIX。引入 C 依赖会带来跨平台构建、发布和崩溃隔离成本。

## 决策

做什么：

- 使用 Go 实现，默认 `CGO_ENABLED=0`；
- 纯 Go 路径使用纯 Go 的解析、索引和数据库实现；
- 保持单一二进制、离线可运行。

不做什么：

- 不引入 libclang/libclangd，不在进程内嵌入 ClangdServer；
- 纯 Go 路径不调用外部编译器，不依赖外部工具或子进程。

## 备选方案与取舍

- 嵌入 clang/libclangd：语义最准，但破坏纯 Go、跨平台和内存目标，不选；
- clangd 子进程精度后端：保留为未来可选方案，不属于当前默认路径。

## 影响与验收

- 构建门禁包含 `GOOS=windows go build ./...` 与 `CGO_ENABLED=0 go test ./...`；
- 纯 Go 性能/内存以项目自身基准校准。
