# Linux sysroot 设计与集成契约

状态：M2 产物已落盘；运行时集成（`internal/app` / `internal/config` / 索引接线）是后续独立步骤。
决策依据：`docs/JOURNAL.md` P3-004、P3-015、P3-017，`docs/PHASE3_PLAN.md` M2。

## 目标与范围

为默认目标 **Linux / glibc / x86_64** 提供离线可用的系统头与平台预定义宏，使 Windows 主机上编辑 Linux 设备代码时，`__linux__` 分支、Linux UAPI 与 glibc 头都能解析。目标语义固定，不按宿主 OS 或架构推断；第三期只有这一个 profile（P3-015）。

不包含：第三方库头（`/usr/include` 中的 436 MB 内容大部分属于其他包）、二进制/库文件、ARM/MIPS/musl sysroot。

## 目录与来源

`sysroot/linux-x86_64/` 由 `scripts/gen-sysroot.sh` 生成并提交：

| 路径 | 内容 | 来源 |
|---|---|---|
| `include/` | 486 个 glibc 自有头 + 900 个 Linux UAPI 头 | `pacman -Ql glibc` 与 `pacman -Ql linux-api-headers`（仅 `linux/`、`asm/`、`asm-generic/`） |
| `gcc-include/` | 147 个 GCC 内建 C 头（`stddef.h`、`stdarg.h`、`stdbool.h`、`stdatomic.h`、`limits.h`、`float.h`、`stdint.h` 等） | `gcc -print-file-name=include` |
| `VERSIONS` | 精确来源版本、宿主机目标路径、提取日期、文件数与字节数 | 脚本生成 |

固定版本快照（提取时本机）：

- glibc：`glibc 2.44+r95+ga19add984c22-2`（`glibc 2.44`）
- Linux UAPI：`linux-api-headers 1:7.1-1`
- GCC：`gcc 16.2.1+r501+g4c5507b1d4e9-1`（GCC 16.2.1）

共 1533 个头文件，逻辑大小约 11.0 MB（约 10.5 MiB）。脚本只复制普通头文件文本，符号链接用 `cp -L` 解引用；不复制二进制或库。

### 提取脚本假设

`scripts/gen-sysroot.sh` 面向 Arch/CachyOS 宿主（`pacman` 包归属数据库、`gcc`、`getconf`、`find`），不访问网络。它先写入 `sysroot/.staging.*` 临时目录，校验代表头齐全后再替换 `sysroot/linux-x86_64/`。重跑会刷新 `extracted_utc`；可用 `SYSROOT_INCLUDE_ROOT`、`SYSROOT_GCC_INCLUDE`、`SYSROOT_PACMAN` 指向同构镜像。

### 大小写冲突裁剪（重要 caveat）

Go 的 `embed.FS` 在构建期拒绝仅大小写不同的路径，而 Linux UAPI 自带 8 对仅大小写不同的旧 iptables 头。脚本保留小写（真实定义/现代名）文件，跳过以下 8 个大写变体，并在 `VERSIONS` 记录 `skipped_case_collision_headers=8`：

- `linux/netfilter_ipv4/ipt_ECN.h`
- `linux/netfilter_ipv4/ipt_TTL.h`
- `linux/netfilter_ipv6/ip6t_HL.h`
- `linux/netfilter/xt_CONNMARK.h`
- `linux/netfilter/xt_DSCP.h`
- `linux/netfilter/xt_MARK.h`
- `linux/netfilter/xt_RATEEST.h`
- `linux/netfilter/xt_TCPMSS.h`

小写对应文件均在。如果目标代码显式 `#include` 上述大写头，会解析不到；后续若需要，应改用支持重命名存储/映射的打包方式，而不是在 sysroot 中同时放两份。此裁剪也避免 Windows 检出时大小写不敏感文件系统的路径覆盖问题。

## 嵌入方式

`sysroot/embed.go` 用 `//go:embed all:linux-x86_64` 暴露 `embed.FS`。`all:` 前缀是必需的：glibc 有 `bits/types/__FILE.h` 等下划线开头文件，普通目录模式会跳过它们。

embed 指令放在 `sysroot/` 包而不是 `internal/sysroot`，因为 `go:embed` 不能引用父目录；若把整个头树复制到 `internal/sysroot` 会产生两份易漂移的 10 MB 数据。`sysroot.Embedded` 是 `go:embed` 要求的包级变量，编译期填充后只读；`internal/sysroot` 自身没有 `init`、包级变量或可变全局状态。

## `internal/sysroot` API 契约

- `Materialize(ctx, cacheRoot) (Installation, error)`
  - 版本号是内嵌树的 SHA-256 内容摘要（`EmbeddedVersion`），缓存路径为 `<cacheRoot>/sysroot/linux-x86_64-<digest>/`。
  - 已完整存在（完成标记与必要头检查通过）时直接复用，不重写文件。
  - 先解压到同目录临时目录，写完成标记后 `rename` 原子落位；`rename` 冲突时检查是否已被并发调用者完成，否则清理不完整目录重试一次。
  - 支持 `ctx` 取消与 nil context；解压每个文件前后检查取消，复制过程分块检查。
- `Installation`
  - `Root`：解压根目录，含 `include/`、`gcc-include/`、`VERSIONS`，只含头文件，可直接作为后续集成的 `headers_only` library root。
  - `IncludeDir` / `GCCIncludeDir` / `VersionsFile`：具体路径。
  - `IncludeDirs()`：按 GCC 搜索顺序返回 `[]string{GCCIncludeDir, IncludeDir}`（GCC 内建头在前，glibc+UAPI 在后，与 `gcc -E -v` 顺序一致）。
- `PredefinedDefines() []string`
  - 每次返回新的确定性切片，元素为 `NAME=VALUE`（空值即裸定义），可直接交给 `extract.ParseCmdDefines`。
  - 不读取 `runtime.GOOS`；Windows 与 Linux 宿主返回相同结果。
- `Profile = "linux-x86_64"`，`Target = "linux-glibc-x86_64"`。

## 平台预定义宏 profile

来源：提取宿主机上 `gcc -dM -E -x c /dev/null`（GCC 16.2.1，x86_64-pc-linux-gnu，glibc 2.44）。保留所有对象宏，排除：

- 动态宏：`__LINE__`、`__FILE__`、`__BASE_FILE__`、`__INCLUDE_LEVEL__`、`__DATE__`、`__TIME__`、`__TIMESTAMP__`、`__COUNTER__`；
- 依赖编译选项/编译器字符串的宏：`__PIC__`、`__pic__`、`__PIE__`、`__pie__`、`__NO_INLINE__`、`__OPTIMIZE__`、`__OPTIMIZE_SIZE__`、`__SSP_STRONG__`、`__VERSION__`；
- GCC 内部包含保护 `_STDC_PREDEF_H`；
- 函数式宏（`ParseCmdDefines` 只建模对象式 define）。

显式补充 glibc 版本宏：`__GLIBC__=2`、`__GLIBC_MINOR__=44`。`__STDC_HOSTED__=1` 是确定性的 hosted 目标值，保留它是因为 GCC 的 `stdint.h` 包装头会据此选择 `include_next <stdint.h>`。

必需覆盖的核心宏包括：`__linux__`、`__linux`、`linux`、`__unix__`、`__unix`、`unix`、`__ELF__`、`__x86_64__`、`__amd64__`、`__LP64__`、`_LP64`、`__GNUC__`、`__GNUC_MINOR__`、`__GNUC_PATCHLEVEL__`、`__GLIBC__`、`__GLIBC_MINOR__`，以及 glibc/GCC 头需要的尺寸、类型、字节序、浮点与原子宏（`__SIZEOF_*`、`__*_TYPE__`、`__BYTE_ORDER__`、`__ORDER_*_ENDIAN__`、`__CHAR_BIT__`、`__*_MAX__`、`__GCC_ATOMIC_*` 等）。完整静态列表见 `internal/sysroot/macros.go` 的 `predefinedMacroList` 常量。

## 后续集成契约（本里程碑不改 app/config/索引）

1. 启动时调用 `sysroot.Materialize(ctx, cacheRoot)`（缓存根由 app 决定，例如用户缓存目录下的 lwclangd 子目录）。
2. 把 `Installation.Root` 作为隐式 `library` root（`headers_only = true`）加入索引，使系统头可索引、可跳转，且不被当作工作区源码；把 `IncludeDirs()` 加入系统 include 搜索路径。
3. 把 `sysroot.PredefinedDefines()` 经现有 D70 defines 通道注入所有文件（与 `ParseCmdDefines` 现有格式一致），优先级低于工程注入 defines 与真实源定义（P3-010）。
4. 用户仍可通过 `[[root]]` 追加/覆盖自己的 sysroot 或 include 路径；不新增 per-root target 字段（P3-015）。

## 版本与目标差异说明

- 当前 profile 固定为 x86_64 + glibc 2.44 + linux-api-headers 7.1。若产品实际目标不同（ARM/MIPS、musl、不同 glibc/内核），需要新增对应 sysroot 目录与宏 profile，而不是复用本目录。替换时保持 `include/`、`gcc-include/`、`VERSIONS` 布局即可；`Materialize` 按内容摘要自动换缓存目录。
- 预定义宏中的 `__GNUC__=16`、`__GLIBC__=2`、`__GLIBC_MINOR__=44` 与提交的 sysroot 快照绑定；更新 sysroot 时应同步更新 `macros.go` 并跑 `internal/sysroot` 测试。
- 该 sysroot 不包含 C++ 标准库头、第三方库头或 libc 二进制；只保证 C 系统头与 Linux UAPI 的解析。
