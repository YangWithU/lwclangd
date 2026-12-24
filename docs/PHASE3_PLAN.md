# 第三期实施计划

状态：已实现并通过验收（2026-12-24）。
依据：`docs/JOURNAL.md` P3-000～P3-021、`AGENTS.md`、`docs/MACRO_EXPANSION_DESIGN.md`、`docs/MAKEFILE_MODE_ANALYSIS.md`、`docs/CORPUS_PLAN.md`。

## 0. 目标与边界

把嵌入式/系统 C 的实用场景做扎实：在 Windows 主机上编辑 Linux 目标代码时，能正确解析 Linux 系统头、平台条件分支、递归 Makefile 与宏，hover 简洁可读，构建机生成的 `*.pb-c.h` 能正常索引。

明确不做：诊断、外部编译器调用、C++ 模板实例化/重载/多继承/虚分派、性能专项优化、格式化/重构。

## 1. 优先级与权重

按“对真实工作流的收益”排序：

| 权重 | 工作项 | 理由 |
|---|---|---|
| 最高 | 1. Linux sysroot + 目标 profile | 决定 Windows 上 Linux 网络/系统头能否解析，影响所有文件的正确性 |
| 最高 | 2. 递归 Makefile + 按目录 flags | 当前解析器对真实仓库基本失效（hostapd 基线 0 include / 11 define） |
| 最高 | 3. Hover 简洁化 + Debug Mode + 宏候选排序 | 日常交互入口；不做则宏展开的 `Expands to:` 也无法干净展示 |
| 高 | 4. 宏展开接入（hide-set 包已完成） | 用户明确要求；纯 Go 包已实现，剩接入与 hover 展示 |
| 中 | 5. protobuf-c 生成头统一处理 | 主要是配置路径与夹具，代码量小但业务强依赖 |
| 中 | 6. 合成工程与语料验收 | 验证基础设施，贯穿各里程碑，不单独算功能 |

实现顺序按依赖排列：先做 hover/候选排序（M0），宏包已就绪可立即接入（M1），同时做 sysroot（M2），再做递归 Makefile（M3）、pb-c.h 与合成工程（M4/M5）。

## 2. 工作项与验收

### M0 Hover 默认简洁 + Debug Mode + 候选排序

- 配置：`.lwclangd.toml` 新增 `[hover] debug = false`；`config.HoverConfig{Debug bool}`，默认 false。
- 默认输出（`debug=false`）：
  - 符号：只显示签名代码块，不显示路径、kind、guard、confidence、evidence、候选列表。
  - 宏：`#define` 签名代码块；有调用点且展开可用时追加 `Expands to:` 代码块；仅异常时追加一行短状态（`conditional` / `partial` / `truncated` / `unknown`）。定义处不显示 `Expands to`。
  - 表达式：类型代码块；未知类型显示 `unknown (<reason>)`。
  - 空结果/不支持保持一行简短说明。
- Debug 输出（`debug=true`）：保留现有全部证据，并追加宏链、一层展开、guard/来源/候选、资源计数等。
- 接线：`analysis.Query.Debug` / `analysis.Hover.Debug` 传给 LSP；`lsp.hoverMarkdown` 的 `Kind`/`Unknown`/`Evidence` 只在 Debug 时追加；adapter 从当前 snapshot 的 config 读取开关。
- 候选排序（P3-010）：真实源定义 > 工程注入 defines > 平台 profile > 内置宏表；同优先级按当前文件/最近 include。hover、类型推导、宏展开共用。
- 验收：默认与 Debug 的 hover 单测/golden；`transcript.golden` 更新；配置解析测试；`CGO_ENABLED=0 go test ./...`。

### M1 宏展开接入

- 纯包 `internal/macroexpand` 已完成（hide-set + caps；对象宏、函数宏、`#`、`##`；variadic 明确 unavailable）。
- 接入 `hoverMacro`：复用 `macroCandidates`，函数宏实参从当前 overlay 文本切取；定义处/无实参不显示 `Expands to`；guard 状态按 P3-003；不新增索引字段、不改 `ExtractVersion`。
- 默认 hover 按 M0 格式输出签名 + `Expands to:`；Debug 输出链/一层展开/资源计数。
- 缓存：本期只做单次 hover 内 memo；不做跨请求 LRU（等性能专项 + overlay 修订）。
- 验收：宏展开语义用例（自引用、互递归、链、参数预展开、`#`/`##`、SET_BIT/BIT、`f(2)(9)`）；hover 集成 golden；`go test`、`vet`、`gofmt`、`GOOS=windows go build`。

### M2 Linux sysroot + 目标 profile

- 来源：本机（CachyOS x86_64）已有完整 `/usr/include`：glibc 2.44 + `linux-api-headers` 7.1；无需从 Linux 内核源码获取。整套 `/usr/include` 有 436 MB（含第三方库），只需精选：
  - glibc 头（`bits/`、`sys/`、`arpa/`、`netinet/`、`net/`、`gnu/` 及顶层 glibc 头）：约 2.3 MB。
  - Linux UAPI（`linux/`、`asm/`、`asm-generic/`）：约 7.0 MB。
  - GCC 内建头（`stddef.h`、`stdarg.h`、`stdbool.h`、`stdatomic.h`、`limits.h`、`float.h` 等）：约 3.1 MB。
- 落盘形态：`sysroot/linux-x86_64/`（`include/` + `gcc-include/` + `VERSIONS`），由一次性脚本从固定版本提取；仓库提交精选目录，保证离线可构建、版本可追溯。若目标 glibc/内核版本不同，替换该目录即可；若产品实际是 ARM/MIPS 或 musl，需另做对应 sysroot（当前默认 x86_64/glibc）。
- 运行时：`go:embed` 内嵌，首次运行解压到缓存目录；作为隐式 `library` root（`headers_only=true`）加入索引；用户可通过 `[[root]]` 覆盖/追加自己的 sysroot。
- 平台预定义宏：通过现有 D70 defines 通道注入所有文件，值固定为 Linux/x86_64/glibc 目标（如 `__linux__`、`__linux`、`linux`、`__unix__`、`__x86_64__`、`__LP64__`、`_LP64`、`__ELF__`、`__GNUC__`、`__GLIBC__`、`__GLIBC_MINOR__` 等）；不注入 `__LINE__` 等动态宏；不使用宿主 Windows 语义。
- 验收：`<linux/if_ether.h>`、`<linux/wireless.h>`、`<linux/errqueue.h>`、`<sys/epoll.h>`、`<arpa/inet.h>` 在 Windows/Linux 主机都能解析；`#ifdef __linux__` 分支激活；系统头可跳转；`GOOS=windows go build`。

### M3 递归 Makefile + 按目录 flags

- 数据模型：`makefile.Result` 增加 `Scopes []Scope`；`Scope{Directory, Makefile, Flags, Caveats}`；保留聚合 `Flags` 兼容。`Directory` 为该次 make invocation 的 cwd。
- 解析：每次 invocation 独立 cwd/变量表；`include` 先展开参数、相对 invocation cwd；识别 `$(MAKE) -C`、`${MAKE} --directory=`、`cd dir && $(MAKE)` 及命令行 `VAR=value`；按 make 语义传播（只有 `export`/命令行/环境变量可见，父普通变量不自动灌给子目录）；补 `CURDIR`、`MAKEFILE_LIST`、`MAKE`、`MAKELEVEL` 和纯文本函数（`abspath`、`dir`、`notdir`、`basename`、`suffix`、`addprefix`、`addsuffix`、`subst`、`patsubst`、`strip`、`findstring`、`filter`、`filter-out`、`sort`、`word`、`wordlist`、`words`、`firstword`、`lastword`、`join`、`if`、`or`、`and`、`foreach`、`call`）；`$(shell)`/`$(eval)` 不执行并记 caveat；`wildcard`/`realpath` 可经可选回调；未定义外部变量在 `ifdef` 判 Unknown（两边收）。
- 递归限制：深度 8、文件数 512、include 深度 8、caveat 上限；`(cwd, makefile)` 防环；`$(MAKE) --directory=$@` 等无法静态跟随的模式可做有界目录扫描兜底并标 caveat，不猜继承。
- 配置集成：`Config.Makefile` 保存 scopes；新增 `MakefileFlagsFor(path)` 按最长目录前缀匹配；优先级 `compile_commands > Makefile scope > TOML root`；更新 `effectiveFlagsFor`、`includeSearchDirs`、`headercontext`；不再把父目录 flags 全局灌给所有文件。语义 flags 仅 `-D`/`-I`/`-isystem`/`-std=`。
- 验收：合成 fixture 断言各目录 scope、export/命令行传递、include 变量展开、未知条件、防环/上限；hostapd 的 `-I$(abspath ../src)` 2/2 恢复；不启动 make、不引入 `os/exec`。

### M4 protobuf-c 生成头统一处理

- 决策：**不写专用解析器、不按 `*.pb-c.h` 特判**；按普通 C 头处理。生成头本质是 struct/enum/宏/函数声明，现有 extract 已能解析。
- 配置：通过 `[[root]]` 指定生成头目录（`kind = "library"`、`headers_only = true`），或把工作区内的目录加入 workspace root 的 `includes`：
  ```toml
  [[root]]
  name = "generated"
  path = "/path/to/generated"
  kind = "library"
  headers_only = true
  ```
  工作区外的目录必须用 library root 才能被扫描索引；若生成头位于工作区内且路径命中默认 exclude（`build`、`**/generated/**`、`**/.git/**`），需要调整 `[index] exclude` 或把生成头放在独立 root。
- 同时保证 `protobuf-c/protobuf-c.h` 可达（把 protobuf-c 头目录加入 includes/root，或使用构建机已有路径）；否则 `PROTOBUF_C__BEGIN_DECLS`、`PROTOBUF_C_MESSAGE_INIT` 等宏不可见，类型/宏展开会降级。
- 验收：合成工程放入 fake `protobuf-c/protobuf-c.h` 与 `*.pb-c.h`；验证生成头内 struct/枚举/函数声明索引、字段跳转、hover 类型、`FOO__...__INIT` 宏展开、include 解析。

### M5 合成工程与语料验收

- 按 `docs/CORPUS_PLAN.md` 建立 `synth-ac`（根 Makefile + `common.mk` + `config/*.mk` + 5 个子目录 Makefile、libuv 事件循环、unixsocket、两阶段 RPC、RADIUS、fake pb-c、条件编译、`#`/`##`、`<linux/if_ether.h>`、`<arpa/inet.h>`）。
- 公开语料：STM32CubeF4（仅宏/导航，不做 ARM 分支断言）、libopencm3、hostapd、libuv 扩展；按文档的 50 条查询与指标记录基线；不在默认 CI 执行 make/外部工具。

## 3. 实施顺序与门禁

1. M0：hover 分层 + 配置开关 + 候选排序修正。
2. M1：合入 `internal/macroexpand` 并接入 hover。
3. M2：sysroot 提取/嵌入 + 平台 profile。
4. M3：递归 Makefile scopes + config 分层。
5. M4/M5：pb-c.h 夹具、synth-ac 与语料指标。

每项门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发改动加 `-race`。纯 Go 路径不引入外部进程；文档不写行号。

## 4. 待确认假设

- 目标默认 Linux/glibc/x86_64；若产品实际为 ARM/MIPS 或 musl，需调整 sysroot 与 profile。
- 主工作区存在其他会话的未提交改动；第三期实现继续在独立 worktree 进行，合入前再处理这些改动。

## 5. 实施状态（2026-12-24）

M0～M5 主体已实现并合入 `phase3-integ`：

- M0 hover 默认简洁 + `[hover] debug` + 宏候选排序：已实现。
- M1 hide-set 宏展开包与 hover `Expands to:`：已实现。
- M2 内嵌 sysroot + Linux 平台预定义宏 + 懒索引：已实现；`#include_next` 已修复。
- M3 递归 Makefile `Scopes` + 按目录 flags + config/workspace 分层：已实现。
- M4 `*.pb-c.h` 统一索引与 fake protobuf-c 夹具：已实现。
- M5 `synth-ac` 50 条查询执行器：**50/50 通过，0 known gap**。

额外修复（由语料/集成发现）：

- 初始 include 解析顺序解耦（文件入库后定向重解析 include 边）。
- typedef 签名重复 `typedef` 前缀、`typeDefinition` 回退到 typedef 声明。
- 调用实参内 occurrence 递归采集。
- 宏冲突分类按 guard 层选择（互斥条件分支不再误判 opaque）。

已知限制：系统头懒索引（只有被 include/打开才入索引）；`#include_next` 对“通过祖先 `-I` 目录找到的子目录头”未跟踪来源目录，采用排除自身的保守回退；sysroot 固定 Linux/glibc/x86_64（glibc 2.44 + linux-api-headers 7.1 + GCC 16.2.1）；`#undef` 精确时间线仍不做。
