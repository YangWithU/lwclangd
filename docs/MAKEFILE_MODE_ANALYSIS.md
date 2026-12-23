# Makefile 解析模式评估：静态解析 vs 执行 make

> 状态：第三期调研与设计评估稿，已评审确认（2026-12-24）。只做调研/评估，不含生产代码变更。
> 范围：P3-008；目标是给出“服务端是否执行 make、第三期静态解析如何补强”的明确决策建议。
> 关联：`docs/MAKEFILE_DESIGN.md`、`docs/JOURNAL.md` 的 P3-008、`docs/IMPLEMENTATION_MAP.md` 的 D10/D69。
> 读者：主代理与用户（用于对齐决策）。

## 0. 结论摘要

**作为 LSP 服务端运行时功能，动态执行 make 的收益不足以抵消风险，第三期不采用。** 真实收益（per-file 精确参数、`$(shell)`/生成配置/工具链路径、target-specific variables）是存在的，但其中大部分落在“按目录生效 flags”这一第三期需求之外的精度上；要在 Windows 开发机上使用，又必须跨到 Linux 构建机、处理路径映射和真实工具链。更关键的是，`make -n` 不是安全沙箱：它仍会执行仓库提供的任意 shell 代码。

**第三期推荐：静态解析为主，不执行 make。**

- **P0**：实现递归子目录、公共 `.mk` 继承、按目录生效 flags；补齐第三期静态解析器的几个关键语义（include 变量展开、每层 make invocation 的 cwd、纯文本函数/内置变量、未知条件处理）。
- **P1**：保留并文档化现有的 `compile_commands.json` 导入能力；当静态解析 caveat 较多时，只**提示**用户在 Linux 构建机上用 `bear`/`compiledb` 显式生成 DB，再交给 lwclangd 读取。服务端不自动执行。
- **P2（条件性）**：不实现内置的 `lwclangd capture-make`。若未来用户明确要求，才考虑一个独立的、仅在 Linux、由用户显式调用的离线采集命令；它不得由 LSP 的 initialize/open/save/索引流程自动触发，且优先复用 `bear`/`compiledb` 而不是自己写 make 输出解析器。

一句话：**动态方案“服务端自动做”是否决项；“离线显式做”有条件值得做，但在第三期应由用户侧外部工具完成，而不是塞进语言服务器。**

---

## 1. 动态方案的具体形态

先统一术语：

- **recipe**：Makefile 规则下以 tab 开头的命令块，make 读完 Makefile 后实际执行的 shell 命令。
- **target-specific variables**：形如 `foo.o: CFLAGS += -DX`，只对某个 target 生效的变量。
- **automatic variables**：`$@`、`$<`、`$^` 等，make 在展开 recipe 时按当前 target 注入。
- **compilation database**：`compile_commands.json`，每个 translation unit（TU，翻译单元）一条编译命令。
- **dry-run**：`make -n`，打印大多数 recipe 但不执行。
- **preload / wrapper**：Bear 的两种捕获机制；preload 通过动态库加载钩子拦截 `exec`，wrapper 把 `CC`/`CXX` 等替换成自己的转发程序。

| 形态 | 能得到的核心信息 | 递归子目录 / 变量展开 | 是否执行仓库代码 | 主要限制 |
|---|---|---|---|---|
| `make -n` / `make -B -n` | make 认为要执行的 shell 命令行；含 target-specific variables 与 automatic variables 展开后的结果；每行可对应一个 TU | 会因 `$(MAKE) -C sub` 进入子 make（子 make 也处于 dry-run）；`$(shell)`、`$(wildcard)` 在读取/展开时求值 | **会**：`$(shell)`、`+` recipe、含 `$(MAKE)` 的 recipe、重建 included makefile 的 recipe | 正常 recipe 不执行；不生成目标/头文件；目标已是最新时无输出；输出是 shell 文本，仍需按 shell 语法解析 |
| `make -p` / `make -pn` / `make -qp`（`--print-data-base`） | 变量数据库、规则、target-specific 变量赋值、include 关系、变量定义位置 | 变量/函数会被求值；递归 make 可能对每个子 make 重复打印 | **会**（读取/展开和 include 重建阶段） | 输出巨大、含内建规则；recipe 与部分变量常以未展开文本出现；不是面向程序解析的稳定接口 |
| 自定义 wrapper / 拦截编译器 | 每次实际编译器调用的 argv、cwd、环境（由 wrapper 记录） | 需真正执行完整构建；递归 make 自然覆盖 | **会**，且会真正编译/链接 | 改变构建环境；compiler 版本探测、绝对路径调用、ccache/distcc 等会干扰；仍需完整构建成功或容错 |
| Bear | 真实构建期间捕获的每次 compiler invocation，直接产出 `compile_commands.json` | 覆盖实际构建的所有子 make；自动变量由 shell/make 展开后捕获 | **会**（`bear -- <build>` 会跑构建） | Linux 上依赖 preload；换平台可用 wrapper；仍需真实构建环境；构建失败/目标缺失会不完整 |
| compiledb | 解析 `make -n`/`make -Bnwk` 输出或用户提供的 build log，产出 `compile_commands.json` | 与 `make -n` 相同；也支持从日志解析 | 默认会运行构建；使用 `-n/--no-build` 时只走 make 解析 | Python 工具、依赖 make 输出格式；`make -n` 的执行例外仍然存在 |
| 在 Linux 构建机生成 DB | 一份真实构建产生的 `compile_commands.json`，可离线导入 | 取决于生成工具（Bear/compiledb） | 生成时**会**；lwclangd 读取时不会 | 路径是构建机路径；需要路径映射；代码/配置变更后可能过期；生成步骤在服务端之外 |
| 读取 build log | 从 `make V=1` 或 CI 日志中提取编译命令行 | 只覆盖日志中实际出现的 TU | **不会**（只解析文本） | 要求日志保留完整命令；日志截断/并行交织/包装器会丢信息；必须识别真正的编译命令 |
| `bear parse-sh` / `compiledb --parse` | 不运行构建，直接从 dry-run 文本或 build log 生成 DB | 覆盖文本中出现的命令 | **不会**（只解析文本） | 上游工具较新；文本质量决定结果；`make -n` 的安全例外发生在生成文本之前，不属于解析阶段 |

按信息维度归纳：

- **per-file flags**：`make -n` 的每条命令（需先识别 compile 命令并解析 shell）、wrapper/Bear、compiledb，以及包含完整命令的 build log；`make -p` 主要给变量/规则数据库，不直接给已展开的 per-file 命令行。
- **递归目录**：`make -n`、compiledb、Bear（依赖真实递归 make）；`make -p` 也能看到递归子 make 的数据库（通常重复且巨大）；静态二期的单文件 Parse 不会进入子目录。
- **`$(shell)`/`$(wildcard)` 展开**：所有实际运行 make 的形态都会求值；build log 只能看到求值后的结果；纯日志解析不会重新求值。
- **生成 `config.h`/`autoconf.h`/`*.pb-c.h`**：`make -n` 和 `make -p` **不会**生成这些常规构建产物（除非某个 included makefile 本身由规则生成）；只有真正执行 recipe 的形态（wrapper、Bear、未加 `-n` 的 compiledb、Linux 构建机上的完整 make）才会生成。
- **target-specific variables**：`make -n`/编译命令行工具在展开后可见；`make -p` 能看到赋值但未必已应用到某个 command；静态 P0 不作为目标。
- **automatic variables**：`make -n`/wrapper/Bear/compiledb 在命令中展开；`make -p` 的 recipe 文本通常仍是 `$</$@`；静态解析需要目标图才能算，不作为 P0。

### 1.1 `make -n` 的具体能力与边界

`make -n` 会打印 make 计划执行的 recipe；对递归 make，只要 recipe 行包含 `$(MAKE)`/`${MAKE}`（或 `+` 前缀），该行即使在 `-n` 下也会执行，子 make 继承 `-n` 后继续打印子目录的命令。因此它能覆盖“根 Makefile 只递归、子目录真正编译”的结构，也能得到自动变量展开后的命令行。

限制：

- 目标已是最新时不会打印命令；需要 `-B`（always make）或 `-W` 等强制方式。`-B` 可能连带触发头文件生成、代码生成、工具构建，甚至运行原本不该在“分析”时运行的 recipe。
- 只能看到实际被默认目标（或指定目标）依赖图覆盖的 TU；未启用的功能、未加入默认 target 的源文件不会出现。动态方案不是静态方案的全集。
- 如果 recipe 使用字面 `make` 而不是 `$(MAKE)`，`make -n` 不会执行子 make，只能看到一行 `make -C ...`，子目录命令不会展开；这类仓库的动态覆盖会不完整。
- 不执行普通 recipe，所以不会生成 `config.h`、`autoconf.h`、`*.pb-c.h` 等产物；如果 include 目录依赖构建产物，dry-run 可能找不到。
- 输出是 shell 文本，可能含 `cd dir &&`、环境赋值、`ccache`/`distcc` 包装器、续行、shell 元字符/转义、response file（`@file`）等；把它变成“文件 → flags”需要额外的 shell 语法处理和命令分类，不是读取 JSON 那样简单。
- `make -n` 的输出受 make 方言、locale、并行度、`-w` 等影响；文本解析的鲁棒性成本不低。

### 1.2 `make -p` / `-pn` / `-qp`

`-p` 打印 make 的规则/变量数据库；它本身随后仍按正常方式执行，所以常见组合是 `make -pn`（打印数据库 + dry-run）或 `make -qp`（打印数据库 + question 模式，不真正 remake）。数据库里有变量值、变量来源、规则、target-specific 变量赋值，以及 recipe 文本。

它能补充静态解析拿不到的内容：include 展开后的变量、环境/命令行覆盖后的值、条件判断后的赋值。但：

- 输出含大量内建规则/变量，体积可达数 MB；格式是调试用途，不适合作为稳定协议。
- recipe 中的 automatic variables 通常仍是文本（如 `$<`），只有实际展开 recipe 时才会变成具体文件名；因此“per-file flags”更适合从 `make -n` 的命令行拿，而不是从 `-p` 的 recipe 文本拿。
- `-q` 并不阻止 make 更新 included makefile；`-pn`/`-qp` 仍会执行 `$(shell)` 和 `$(MAKE)` 行，安全模型与 `-n` 相同。

### 1.3 自定义 wrapper、Bear、compiledb

- **自定义 wrapper**：把一个记录 argv 的脚本放在 `CC`、`CXX` 前面，或把 `PATH` 前置。最简单，但会污染构建；有些 Makefile 会检查 `CC` 是否支持某些选项，wrapper 可能改变探测结果。它也不是“无侵入”的。
- **Bear**：在真实构建期间捕获 compiler invocation。文档说明它支持两种捕获机制：Linux/BSD 上的 `LD_PRELOAD`（`DYLD_INSERT_LIBRARIES` 用于 macOS）与基于 `PATH`/`CC` 的 wrapper；preload 在 Windows 不可用，wrapper 可跨平台，但 workspace 仍需运行真正的编译器。Bear 还有 `intercept`/`semantic` 分离模式，以及从 dry-run 文本/日志生成 DB 的 `parse-sh`。
- **compiledb**：定位是 GNU make 构建系统的外部 DB 生成器。README 明确说它使用 `-n`/`--dry-run` 与 `-k` 来提取编译命令，从而通常不需要 clean build；它默认会作为 make wrapper 运行真实构建，`-n/--no-build` 才跳过；也支持从 build log 解析。

### 1.4 在 Linux 构建机生成、读 build log

对 lwclangd 而言，最可控的动态形态是“**离线生成**”：用户在 Linux 构建机上执行 Bear/compiledb，产生 `compile_commands.json`，把它放进工作区或让现有导入路径读取。服务端只读 JSON，不调用 make。这样保留了精确 per-file 信息，且不把执行权限放进语言服务器。

需要注意的是，生成 DB 的机器路径和 lwclangd 运行机器路径必须可对齐：

- 当前 `config.ParseCompileCommands` 会把 `directory`/`file` 解析成路径，`CompileCommands.Lookup` 按文件/目录匹配；它不会自动把 `/build/...` 映射到 `C:\...`。
- 如果源代码在 Windows、构建在 Linux 容器/远程机，DB 里的绝对路径通常与 Windows 工作区不同；需要显式的路径映射策略，否则 DB 即使存在也无法命中。
- 这一限制对 Bear/compiledb 生成的 DB 同样适用，是“动态方案”落到用户 Windows 主机场景时最实际的门槛之一。

---

## 2. 收益分析

### 2.1 静态解析在用户仓库/同类项目中会错/漏的场景

下表按第三期需求（递归 Makefile、公共 `.mk` 继承、按目录 flags）和用户仓库形状（根 Makefile 只递归、子目录编译、OpenWrt/hostapd 风格代码）列出。第三列是“当前二期实现的边界”；第四列是“动态能得到的结果”。

| 场景（示例） | 静态（当前实现） | 动态（make 执行/采集） |
|---|---|---|
| 根 Makefile 只做 `$(MAKE) -C sub` | 只解析顶层；子目录 Makefile 不进入，子目录 flags 缺失。第三期必须修 | 子 make 自然进入，得到子目录命令 |
| `include $(TOPDIR)/rules.mk` / `-include $(CONFIG_FILE)` | 现有 `doInclude` 直接对原始参数求路径，不先展开变量；`$(VAR)` 形式的 include 读不到（可选 include 甚至静默跳过）。第三期必须修 | 变量已展开，include 正常读取 |
| 被 include 的文件用相对路径（如 hostapd 的 `build.rules` 中 `-include .config`，相对的是本次 make 的 cwd） | 二期实现用单一顶层 anchor；单次 make 通常等于 cwd，但第三期递归时必须为每个 make invocation 传独立 cwd | make 本来就按 invocation cwd 解析 |
| `ROOTDIR := $(dir $(lastword $(MAKEFILE_LIST)))`、`-I$(abspath ../src)`（hostapd） | `MAKEFILE_LIST`/`dir`/`lastword`/`abspath` 等内置变量和纯函数被当作不可解析；包含这些 token 的 include 路径会被丢弃 | 全部按真实值求值 |
| `TARGET_CPPFLAGS += $(patsubst %,-I%,$(TOOLCHAIN_INC_DIRS))`、`$(call qstrip,...)`、`$(eval...)`（OpenWrt rules.mk 风格） | `patsubst`/`call`/`eval` 未实现；即使实现了部分纯函数，`$(shell ...)` 生成的工具链路径仍无法静态获得 | 精确求值；工具链来自真实配置 |
| `$(shell ...)`/`$(wildcard ...)` 参与的路径或条件 | `$(shell)` 永久不能静态执行；`$(wildcard)` 依赖文件系统；当前一律按 unknown/lossy 处理 | 在真实文件系统/环境下求值 |
| 生成的 `.config`、`include/autoconf.h`、`config.h` 决定分支 | 文件不存在/未被 include 时，`ifdef CONFIG_X` 会被当 false；存在但通过变量 include 时当前也读不到 | 读取配置生成后的真实文件 |
| 命令行/环境覆盖：`make CONFIG_X=y CFLAGS=...`、导出的 `STAGING_DIR` | 静态没有环境/命令行输入；只能全分支或按未定义处理，可能漏 flag | 看到实际环境与命令行 |
| target-specific variables：`foo.o: CFLAGS += -DX` | 二期整行跳过 + caveat；不能得到 per-file 差异 | 得到 `foo.o` 的真实 per-file flags |
| recipe 内联 flags：`$(CC) -DPER_FILE -c $<` | recipe 行整体跳过；只从变量赋值提取，inlining 的 flags 全丢 | 命令中直接可见 |
| automatic variables 驱动的递归：libopencm3 的 `$(MAKE) --directory=$@`（`$@` 来自 `$(wildcard ...)` 的 target 列表） | `$@` 无法静态解析；需要目标图/自动变量展开，等价于部分重实现 make | make 在真实 target 上展开 |
| `$(shell $(CC) -print-file-name=include)` 或工具链探测得到的系统 include | 静态无法执行 shell；即使有 bundling sysroot（P3-004），自定义交叉工具链路径仍可能不同 | 真实工具链/命令中可见 |

**判断**：动态的收益主要集中在“**执行环境**”和“**生成物**”两个维度：shell/工具链探测、环境变量、生成的配置、per-file 差异。这不是“静态多写几个函数”能完全覆盖的。

### 2.2 动态并不是静态的超集

把动态当作“更准确的静态”会高估它：

- 动态只覆盖**被选中 target 的依赖图**中真正会执行的命令。被条件关闭的模块、未纳入默认 target 的源文件、开发中尚未接入构建系统的文件，动态看不到；静态至少还能从配置文本给出一部分 flags。
- 动态在目标已是最新、缺少生成文件、构建失败、交叉工具链不完整时可能什么都不给或只给一部分；静态不依赖这些状态。
- 动态的“完整命令行”里有大量对 lwclangd 无用的信息（`-O2`、`-Wall`、链接参数等）。D10 只需要 includes/defines/std；真正有用的增量缩小为“路径和宏”，而不是整条命令。
- P3 对齐的范围是**按目录生效 flags**，不是 per-file 精确 command。per-file 差异（target-specific variables、自动变量）是动态的独特价值，但超出当前范围，且可用显式导入 `compile_commands.json` 满足。
- lwclangd 本身要处理的是“Windows 主机上的 Linux 目标代码”。动态必须实际运行 Linux 编译器，才能得到真实的 Linux/交叉编译路径；这与本地编辑体验不是同一条执行链。

### 2.3 量化/实测证据

**hostapd Makefile 基线（临时副本，2026-12-24 本地实测）**：用二期 `makefile.Parse` 解析 hostapd 的 `hostapd/Makefile` 及其 `../src/build.rules`（临时副本中放置了 `.config`）：

- 提取结果：**0 个 include、11 个 define、37 条 caveat**；`included` 只有 `src/build.rules`。
- hostapd `hostapd/Makefile` 里只有 2 行 `-I`，两行都是 `-I$(abspath ../src)` / `-I$(abspath ../src/utils)`；由于 `abspath` 不可解析，**2/2 个 include 目录全部丢失**。
- 把 `.config` 显式 `include` 进临时副本（而不是通过 `-include $(CONFIG_FILE)`）后，define 从 11 增至 35。说明配置生成物和 include 变量展开对结果影响很大。
- 该 Makefile 有 133 行 `CFLAGS +=`、250 个 `ifdef/ifndef/ifeq/ifneq`、1 个 `$(shell ...)`；条件分支多，但多数可由 `.config` 的 `CONFIG_*` 决定。

**OpenWrt `rules.mk`（648 行，作为风格样本）**：8 个 `$(shell)`、43 个 `$(call)`、5 个 `$(eval)`、6 个 `$(wildcard)`、23 个条件指令；include 路径和 `TOOLCHAIN_INC_DIRS` 通过 `patsubst`/`call`/配置生成。若用户仓库的公共 `.mk` 采用这种风格，静态解析必须实现一部分纯函数，否则依赖工具链/配置的 `-I` 会系统性缺失。

**libopencm3 根 Makefile**：用 `$(foreach)`/`$(wildcard)` 生成 `LIB_DIRS`，再用 `$(MAKE) --directory=$@` 递归；这是静态解析难以完整跟随、动态 make 天然能覆盖的典型写法，也是衡量静态边界的好压力样本。

**用户仓库的预期**：按背景描述，根 Makefile 本身不编译、公共 `.mk`（`-O2` 等）只负责递归；如果子目录 flags 只在子目录 Makefile 或由公共 `.mk` 继承，二期“只解析顶层 + 不跟随递归”的行为会系统性漏掉子目录 flags。第三期必须实现递归和继承；这不是动态存在的理由，而是第三期范围。

**动态收益的上限**：它能提供“实际构建图内”的精确命令；但不能替代静态对未构建代码的覆盖，也不能消除 Windows/Linux 路径、工具链、生成物和代码执行问题。考虑 D10 只保留 includes/defines/std，动态在功能精度上的净收益小于“执行 make 的麻烦”。

---

## 3. 风险与成本

### 3.1 `make -n` 不是安全沙箱

GNU make 手册对 `-n` 的原文说明是：打印 recipes 但通常不执行，**“some recipes are still executed”**；具体包括含 `$(MAKE)`/`${MAKE}` 或以 `+` 开头的 recipe 行。手册还说明，`-t`、`-n`、`-q` 不影响这些 recipe 行（[Instead of Execution](https://www.gnu.org/software/make/manual/html_node/Instead-of-Execution.html)、[How the MAKE Variable Works](https://www.gnu.org/software/make/manual/html_node/MAKE-Variable.html)）。

此外：

- `$(shell ...)` 在函数展开时执行（[Shell Function](https://www.gnu.org/software/make/manual/html_node/Shell-Function.html)）。即使 `-n`，make 也要展开变量/recipe 才能打印，因此 recipe 里的 `$(shell ...)` 也会执行。
- **更新 included makefile 的 recipe 会执行**。GNU 手册明确说 `-n` 不阻止更新 makefile，因为过期的 makefile 会让其他 target 的输出不正确（[Remaking Makefiles](https://www.gnu.org/software/make/manual/html_node/Remaking-Makefiles.html)）。
- `-p` 本身会“打印数据库后按正常方式执行”；即使 `-qp`，`-q` 也不阻止 included makefile 更新（[Options Summary](https://www.gnu.org/software/make/manual/html_node/Options-Summary.html)、[Remaking Makefiles](https://www.gnu.org/software/make/manual/html_node/Remaking-Makefiles.html)）。

本地合成工程（GNU Make 4.4.1）验证了这些例外：

- 一个 recipe 里的 `$(shell echo ran > marker_shell)` 在 `make -n` 后确实写出了文件；
- 普通 recipe 的 `@touch marker_recipe` 没有执行（`@` 不影响 `-n` 打印该行）；
- 含 `$(MAKE) -C sub` 的 recipe 被实际执行，子 make 进入并打印子目录的 dry-run 命令，普通子 recipe 没有执行；
- 一个 `include gen.mk`，`gen.mk` 由规则生成：`make -n` 实际执行了该规则、生成了 `gen.mk`，然后读取它；
- 目标已是最新时 `make -n` 只报 “up to date”，不打印命令；加 `-B` 才打印。

因此，**“只解析、不执行”这个承诺只能由静态解析器提供**。把 `make -n` 或 `-p` 称为“只读分析”在安全上是不成立的。

### 3.2 安全风险

- Makefile 就是可执行代码：`$(shell)`、include 生成规则、`$(MAKE)` 行、`+` 行、`$(eval ...)`、自定义函数都可以执行任意命令。运行 make 等于在打开工作区时，以当前用户权限执行仓库作者提供的代码。
- 风险场景包括：打开不明来源的第三方仓库、评审 PR、CI 中运行不可信分支、用户从 OpenWrt/hostapd 等开源项目复制源码。LSP 通常在打开文件时自动启动/索引；如果自动触发 make，就是**打开仓库即执行代码**。
- 即使只执行 `make -n`，也可能通过 `$(shell)` 读取环境变量、访问网络、写入仓库；`make -p`/`-q` 也不能避免。
- VS Code 的 Workspace Trust 会限制未信任目录的自动代码执行（[Workspace Trust](https://code.visualstudio.com/docs/editing/workspaces/workspace-trust)），但这依赖客户端和扩展遵循信任策略；lwclangd 是可被其他客户端/独立运行的 LSP，不能把“客户端会拦”当作安全模型。
- Bear/compiledb 由用户显式执行时，用户已做了一次“我知道这会跑构建”的决定；把它放进服务端自动流程会改变这个信任边界。
- 默认 target 未必是“只编译”：它可能包含 `menuconfig`、`install`、`flash`、上传、下载、`clean` 等动作。`make -n` 虽然不执行大多数 recipe，但 `$(shell)`/`$(MAKE)`/include 重建仍可能触发这些路径；Bear 则会实际执行完整构建。

### 3.3 构建环境、产物与路径

- 用户开发主机是 Windows，产品只能在 Linux 构建；执行 make 需要 Linux + 真实（交叉）工具链（OpenWrt 目标还可能是 musl/uClibc，未必等于 P3-004 内置的 glibc）。Windows 上直接跑需要 WSL、Docker、远程构建机，且容器/WSL 需要安装完整工具链、libuv/protobuf-c 等依赖。
- **路径映射**：Linux 容器/构建机上的 DB 条目使用 Linux 绝对路径；Windows 工作区通常是 `C:\...` 或 WSL 的 `/mnt/c/...`。当前 `compile_commands` 导入按 `directory`/`file` 解析，不做跨 OS 映射；不处理会导致 DB 命中失败。
- **生成物**：`make -n` 不生成 `config.h`、`*.pb-c.h`、`autoconf.h`、中间头目录；这些可能正是 include 路径的根。Fresh checkout 上直接 dry-run 可能失败或得到残缺命令；完整 Bear 构建会生成，但会花时间并可能因工具链/依赖失败。
- **配置来源**：OpenWrt 的 `.config` 常由 `make defconfig`/menuconfig 生成；hostapd 的 `.config` 可能由 OpenWrt 的 `Build/Configure` 复制。服务端看到的静态文件未必是构建时实际使用的配置。
- **环境变量**：`STAGING_DIR`、`TOOLCHAIN_DIR`、`PATH`、`CC`、`CFLAGS` 覆盖等都可能改变结果；静态没有这些输入，动态则强依赖它们是否配置正确。
- **构建机器与工作区一致性**：源码同步延迟、构建目录位置、符号链接、文件大小写（Windows 大小写不敏感 vs Linux 敏感）都会让 DB 与实际源文件不匹配。

### 3.4 速度、超时与锁

- 一次 `make -n` 要遍历整个目标图；用户产品可能是多进程网络设备的完整工程，默认 target 可能包含大量子模块、工具、镜像、安装目标。即使不编译，读取/展开/打印也可能耗时数十秒到数分钟。
- `$(shell ...)` 可能调用工具链、git、网络、包管理；`-B` 会扩大要重做的目标集合。
- 需要超时、取消、后台任务、进程组终止、输出上限；索引线程通常应避免阻塞在外部构建上。当前 lwclangd 的“纯函数、低内存、无外部进程”架构没有这些基础设施。
- Bear 会实际构建，可能长时间占用 CPU/磁盘、修改 build 目录、写生成文件，和编辑器 watcher 产生竞争；并行 LSP 实例可能同时构建并竞争锁/缓存。
- 输出可能非常大（`-p` 尤其），引入内存/日志/解析成本；需要上限和截断策略。
- 构建日志/DB 可能过期：Makefile、`.config`、生成的 `.pb-c.h` 变化后需要重新生成；服务端如果自动运行，还要处理失效/重试，复杂度进一步上升。

### 3.5 make 方言与可移植性

- 目标 Linux 构建通常使用 GNU make；但 `-p`/`--print-data-base`、`$(shell)`、`-B`、`$(MAKE)` 语义都是 GNU make 的假设。BSD make 的 `.if`/`!=`/`.include` 语法完全不同；Windows 上还可能是 `nmake`、MSYS/MinGW make、WSL make。若动态工具要“自动探测并执行”，需要支持多种方言或在缺少 GNU make 时失败。
- Windows/WSL/MSYS 的路径转换、`/bin/sh` 与 `cmd` 的 shell 差异、locale 导致的输出翻译，都会让文本解析更脆弱。
- Bear 的 preload 在 Windows 不可用（需 wrapper），BSD 也有差异；compiledb 依赖 Python 和 make 输出格式。把工具作为服务端依赖，会把这种平台矩阵带进产品支持范围。

### 3.6 输出解析与失败模式

- `make -n` 输出是面向人/终端的 shell 命令行，不是机器协议。需要识别编译命令（而非链接、`echo`、检查、代码生成）、处理 `cd`/环境变量/引号/续行/后台符/`@` response file、区分 `ccache`/`distcc` 包装器、处理并发输出和本地化消息。真正的健壮做法是拦截 `exec`（Bear）或让 make 直接生成数据库（CMake），而不是解析 dry-run 文本。
- `make -p` 是调试格式；布局会随 make 版本变化，包含大量内建规则，解析器需要过滤。GNU 手册把它称为 complex environments 的调试工具，而不是稳定接口。
- make 退出码可能因“目标已是最新”“缺少 include 文件”“部分 recipe 被跳过”等呈现不同状态；`-k` 可以容忍错误，但会加大解析噪声。
- `-n` 可能因目标已最新而完全没有命令；若调用者不知道，容易把“空输出”误判为“没有 flags”。
- 若用 wrapper/拦截，构建失败、编译器探测、target-specific 规则、shell 内联函数都可能在真实构建中表现不同；失败时的部分结果需要定义可信度。

### 3.7 与产品定位的冲突

- 项目硬约束是纯 Go、`CGO_ENABLED=0`、纯 Go 路径不引入外部工具或子进程（AGENTS.md）。在服务端执行 make 或捕获工具，需要新增 `os/exec`、进程管理、超时/取消、平台分支（Windows job object、POSIX 进程组）、安全提示和错误恢复；这是对“低复杂度、低内存、单二进制”的实质性改变。
- 项目明确“不接外部编译器做诊断”（P3-001）、“不要求 `compile_commands.json`”。动态执行会让构建环境成为准确性的前置条件，弱化“零配置纯静态”的定位；即使做成可选，也会增加用户对“为什么静态结果不对”的认知成本。
- 需要更新的决策表/约束若没有用户明确同意，不应默默改变。若未来要改变，应先走 Journal/决策表流程。
- 维护成本：make/compiledb/Bear/工具链/容器版本、Linux/Windows 差异、CI 环境、安全审查、支持问题；这些成本不会因为“只跑 `-n`”而消失。
- 许可证：Bear 是 GPLv3、compiledb 也是 GPL-3.0-or-later；如果直接捆绑进产品发行物会有合规工作（本次不建议捆绑，只把用户自装工具写进文档）。项目背景虽表示用户不关心许可证，但分发层面仍应避免无意捆绑。

### 3.8 成本小结

动态方案在服务端会引入至少这些新组件：进程启动与超时/取消、构建目录与 cwd 管理、make 方言/输出解析、per-file 命令→flags 提取、路径映射、生成物/环境状态、数据库缓存与失效、安全提示与用户同意、跨平台错误处理、测试语料。与此同时，如果同样投入在静态递归/纯函数/caveat 上，可以直接改善零配置体验，并且能在 Windows 上工作。因此即使排除安全因素，动态在第三期的投入产出比也不占优。

---

## 4. 业界做法调研

| 项目/工具 | 如何获得编译参数 | 是否在 LSP/编辑器进程内执行构建 | 用户入口/约束 | 启示 |
|---|---|---|---|---|
| **clangd** | 读取 `compile_commands.json` 或 `compile_flags.txt`；从文件所在目录向上查找；没有 DB 时用简单 fallback command；头文件借用包含者的命令，或用文件名最接近的条目；`--query-driver` 可查询编译器默认 include/目标 | 否；文档说“Build systems are responsible for collecting the right flags for each file”，clangd 负责消费 DB | DB 由外部构建系统/用户生成；`--query-driver` 必须显式开启，因为“会执行本来未知的二进制” | LSP 与构建系统分离；标准 DB 是成熟接口；执行外部二进制需要显式同意 |
| **Bear** | 在真实构建期间拦截 compiler invocation，产出 `compile_commands.json`；也支持 `parse-sh` 从 dry-run/日志文本生成 | 否，独立工具 | 用户执行 `bear -- <build>`；需真实构建环境；Linux preload/Windows wrapper | 生成 DB 是独立、显式的用户步骤；捕获与语义分析可分离 |
| **compiledb** | 包装 GNU make，使用 `-n`/`--dry-run` 和 `-k` 从输出中提取命令；也支持解析 build log；默认运行构建，可用 `-n/--no-build` 跳过 | 否，独立工具 | 用户执行 `compiledb make` 或 `compiledb -n make`；依赖 Python/make | 使用 dry-run 生成 DB 是成熟做法，但安全性仍受 `make -n` 执行例外影响 |
| **ccls** | 读取 `compile_commands.json`；另有 `compilationDatabaseCommand` 初始化选项，可让 ccls 执行一个外部命令，stdout 返回 JSON DB | **仅在用户显式配置时**执行外部命令；不是默认行为 | 用户通过 `.ccls`/初始化选项提供命令；源码注释说明行为 | LSP 可以支持外部 DB 生成，但应作为显式 opt-in；不要偷偷做 |
| **CMake Tools（VS Code 扩展）** | 集成 CMake configure/build；`cmake.configureOnOpen` 默认 true；`cmake.exportCompileCommandsFile` 默认 true，可直接生成 DB | 是，但它是专门的构建系统扩展，不是语言服务器；受 VS Code Workspace Trust 限制 | 用户在构建工具中显式配置/触发（或按默认配置自动 configure） | 构建系统集成可自动执行，但应独立于 LSP；用户应能感知/控制信任边界 |

**结论**：

1. clangd 的官方定位很明确：**构建系统负责产生编译参数，clangd 消费 DB**；clangd 不内置 make 执行。其 fallback 也只是简单命令，且 `--query-driver` 这种执行外部程序的能力都要显式开启。
2. Bear/compiledb 是独立、显式的生成工具；它们的价值是“用户已经决定运行构建”之后再把结果交给 LSP。
3. ccls 的 `compilationDatabaseCommand` 说明 LSP **可以**做外部命令，但它是显式初始化配置，不是默认。调研中没有发现 clangd/ccls 在默认配置下自动执行 make 的行为。
4. CMake Tools 的自动 configure 是专门的构建工具集成，并放在受 Workspace Trust 约束的扩展中；这更适合作为“构建集成”而不是“语言服务器核心”的参考。

**风险对照**：CMake Tools 的 `configureOnOpen` 默认会运行 CMake configure，这意味着打开一个不可信工程也会执行 `CMakeLists.txt` 中的逻辑；它之所以可接受，是因为它是专门的构建工具、用户预期它会配置项目，且 VS Code 有 Workspace Trust。ccls 的 `compilationDatabaseCommand` 也会执行外部命令，但只在用户显式配置后发生。两者都不构成“语言服务器默认自动跑 make”的先例；反过来，lwclangd 若把构建执行内置到服务端，会让用户在“只想打开代码看看”时也承担代码执行风险。

来源：

- clangd Compile commands：<https://clangd.llvm.org/design/compile-commands>
- GNU make Instead of Execution：<https://www.gnu.org/software/make/manual/html_node/Instead-of-Execution.html>
- GNU make How the MAKE Variable Works：<https://www.gnu.org/software/make/manual/html_node/MAKE-Variable.html>
- GNU make Shell Function：<https://www.gnu.org/software/make/manual/html_node/Shell-Function.html>
- GNU make Remaking Makefiles：<https://www.gnu.org/software/make/manual/html_node/Remaking-Makefiles.html>
- GNU make Options Summary：<https://www.gnu.org/software/make/manual/html_node/Options-Summary.html>
- Bear How it works：<https://rizsotto.github.io/Bear/understanding/how-it-works.html>
- Bear Command-line options：<https://rizsotto.github.io/Bear/reference/command-line.html>
- Bear 仓库（GPLv3 的 COPYING）：<https://github.com/rizsotto/Bear>
- compiledb README：<https://github.com/nickdiego/compiledb>
- compiledb PyPI：<https://pypi.org/project/compiledb/>
- ccls `compilationDatabaseCommand` 定义：<https://github.com/MaskRay/ccls/blob/master/src/config.hh>
- ccls 自定义入口示例：<https://gist.github.com/theburn/e19b9063a66ce3b0d4517519a5fa0fa5>
- CMake Tools 设置（configureOnOpen/exportCompileCommandsFile）：<https://github.com/microsoft/vscode-cmake-tools/blob/main/docs/cmake-settings.md>
- VS Code Workspace Trust：<https://code.visualstudio.com/docs/editing/workspaces/workspace-trust>
- hostapd Makefile（示例）：<https://github.com/sensepost/hostapd-mana/blob/master/hostapd/Makefile>
- OpenWrt rules.mk（风格样本）：<https://github.com/openwrt/openwrt/blob/master/rules.mk>
- libopencm3 Makefile：<https://github.com/libopencm3/libopencm3/blob/master/Makefile>

---

## 5. 推荐结论与分阶段建议

### 5.1 选项判定

| 选项 | 判定 | 理由 |
|---|---|---|
| A. LSP 自动运行 `make -n` / `-pn` | **否决** | 打开工作区即执行仓库代码；`-n` 仍执行 shell/MAKE/include 重建；需 Linux 构建环境；路径不匹配；与纯 Go/无子进程定位冲突 |
| B. LSP 提供显式命令运行 make | **第三期否决**（未来可单独评估） | 仍需执行仓库代码、依赖构建环境、路径映射和进程管理；用户已有更好的外部工具；独立 CLI 甚至外部工具比放进 LSP 更清楚 |
| C. 用户/CI 在 Linux 构建机用 Bear/compiledb 生成 `compile_commands.json`，lwclangd 导入 | **推荐** | 现有 `ParseCompileCommands`/`CompileFlagsFor` 已支持；精确 per-file；用户显式触发；不在服务端执行 |
| D. 内置 `lwclangd capture-make` 离线命令 | **暂不做（P2 条件性）** | 仅当 C 无法满足且用户明确要求；必须 Linux-only、显式、离线、无 LSP 自动调用；优先封装 bear/compiledb，不自研 make 输出解析器 |
| E. 静态递归解析 + 公共 `.mk` 继承 + 按目录 flags | **第三期 P0 必做** | 零配置、Windows 可用、符合项目定位；当前缺失是第三期范围 |

### 5.2 为什么“服务端动态”收益不抵风险

1. **安全**：`-n` 不是只读，make 仓库可执行任意代码；默认 target 可能包含非编译动作。LSP 自动触发会改变信任边界。
2. **宿主不匹配**：用户开发主机 Windows、产品和编译在 Linux；在 Windows 上无法直接跑真实编译，需 WSL/Docker/远程构建机。生成的 DB 又是 Linux 路径，需要路径映射。
3. **产品定位**：纯 Go、`CGO_ENABLED=0`、纯 Go 路径不引入外部工具/子进程；P3-001 也不接外部编译器做诊断。把 make 执行放进服务端会改变这个架构，且不是用户本次要求。
4. **动态不是超集**：只覆盖被选中的 target；不会生成头文件；构建失败/过期/环境缺失会失效；lwclangd 只使用 includes/defines/std，整条命令的额外价值有限；per-file 精度超出 P3 的“按目录”范围。
5. **现有能力已覆盖精确路径**：`compile_commands.json` 导入本来就是支持的、优先级最高；需要精确信息时只需让用户显式生成 DB。
6. **静态缺口主要可实现**：hostapd 实验中的 0 include 来自 `abspath` 与 include 变量展开；这些都能在静态解析器内修复。真正无法静态化的 shell/工具链探测，可以留给外部 DB 或用户 TOML 补充。
7. **成本**：进程管理、超时/取消、多平台、make 方言、输出解析、测试/安全审查、文档支持；维护成本高于静态函数实现。

### 5.3 分阶段建议

**P0（第三期必做，静态）**

- 递归子目录：从根 Makefile 跟随 `$(MAKE) -C` 等形式，建立按目录的 scope；不能只做“每个目录独立解析”。
- 公共 `.mk` 继承：实现 include 变量展开、每层 make invocation 的 cwd、`export`/命令行传递语义；不要把所有父目录 flags 无条件灌给子目录。
- 按目录 flags：`config` 层从“单一 root 级 flags”升级为“目录作用域”；`compile_commands` 的 per-file 优先级保持不变。
- 解析器能力：纯文本函数、内置变量、未知条件策略、caveat、未解析变量标记（详见第 6 节）。
- 不执行任何 make/编译器；默认零配置可用；Windows 主机可运行。

**P1（第三期可选增强，提示性）**

- 在 README/`lwclangd init`/日志中说明：当 Makefile 依赖 `$(shell)`/工具链探测/生成配置时，可在 Linux 构建机显式运行 Bear/compiledb 生成 `compile_commands.json`，再由 lwclangd 导入。
- 可考虑在 caveat 较多时给出“可尝试导入外部 DB”的提示；但只提示，不执行、不下载、不自动生成。
- 保留现有 `compile_commands` 导入与 `Makefile` 结果的优先级；文档写清路径映射限制（Linux 构建机 → Windows 主机）。

**P2（条件性，非第三期默认）**

只有同时满足以下条件才考虑：

- 用户明确要求，并愿意接受“显式执行仓库构建代码”的安全边界；
- 运行环境是 Linux 且具备真实工具链；
- 命令是独立的 CLI/离线步骤，不由 LSP 的 initialize/open/save/后台索引自动调用；
- 输出只写用户指定位置，不修改仓库构建状态（或明确在副本/容器中执行）；
- 优先调用用户已安装的 Bear/compiledb，不自研 make 输出解析器；
- 有 `--allow-exec` 等显式同意标志、清晰警告和取消/超时；
- 测试只用受控合成工程，不在 CI 对公共/不可信仓库真跑 make。

**不建议**在第三期实现 `lwclangd capture-make`：它能解决的问题已有成熟外部工具，而自研会引入最大的一段脆弱代码（make 输出/shell 解析）。如果未来确实需要，可作为独立项目或独立 CLI 而非 LSP 核心。

### 5.4 建议写入 Journal 的决策条目（草稿）

> **P3-008 Makefile 执行方式（动态 vs 静态）**
> - **决策**：第三期以静态解析为主，LSP 服务端不执行 `make`（包括 `make -n`/`-p` 及内置捕获）。需要 per-file 精确参数时，由用户在 Linux 构建机显式使用 Bear/compiledb 生成 `compile_commands.json`，再经现有导入路径提供；第三期不新增 `capture-make`。
> - **理由**：`make -n` 仍执行 `$(shell)`、`$(MAKE)` recipe 及 included makefile 重建，自动执行会带来任意代码执行风险；用户为 Windows 主机 + Linux 目标，路径/工具链/生成物不匹配；产品保持纯 Go、无子进程、低复杂度；动态只覆盖实际构建图，且 `compile_commands` 导入已覆盖精确需求。静态侧可通过 include 变量展开、cwd、纯函数和未知条件策略补强，零配置路径可在 Windows 工作。
> - **状态**：已定（2026-12-24 用户确认；正式条目见 `docs/JOURNAL.md` P3-008）。

---

## 6. 静态解析器第三期设计建议（与动态的分工）

本节按“静态优先”给出 P0 设计要点；目标是把“第三期需求”做扎实，而不是复刻 make。

### 6.1 需要修正/补齐的语义点

1. **include 参数先展开，再解析**
   - `include $(TOPDIR)/rules.mk`、`-include $(CONFIG_FILE)`、`include $(COMMON_MK)` 必须先把变量展开，再按路径解析；展开失败或含未知变量时记录 unresolved/caveat，不能把字面 `$(VAR)` 当路径。
   - 多个 include 文件按空白分隔；支持 `-include`/`sinclude` 可选语义；通配 include 要么实现（需 `ListFunc`）要么明确 caveat。
   - include 的路径基准是**本次 make invocation 的 cwd**，不是当前被 include 文件所在目录，也不是固定的顶层根；每次递归 scope 要做独立 cwd。

2. **递归 make 的识别与传播**
   - 第三期需要检查 recipe 行中的递归 make（二期把所有 recipe 行整体跳过，这一策略要为新需求让路）。至少识别：
     - `$(MAKE) -C <dir>`、`${MAKE} --directory=<dir>`、`cd <dir> && $(MAKE)`；
     - 命令行上的变量覆盖（如 `PREFIX=...`、`CFLAGS=...`、`TOPDIR=...`）；
     - 子 invocation 的 cwd 要叠加 `-C` 或 `cd <dir>`；这与 include 路径、`-I` 相对路径的解析直接相关；
     - 递归 make 的 target 列表（可忽略，但需要记录）。
   - 变量/命令含未知片段（如 `$(MAKE) -C $(WILDCARD_DIRS)`）时，记录 caveat，不猜目录。
   - 不把字面 `echo "$(MAKE)"` 误判为递归；无法确认时宁可记 caveat。
   - 递归还要考虑 `define` 块、`$(foreach ...)`/`$(eval ...)` 生成的规则；目前不支持的部分继续归入 caveat，不要为了覆盖而执行。
   - 如果递归依赖 `$@`/`$^` 等 automatic variables（libopencm3 风格），静态无法可靠跟随；用目录扫描作为**受限兜底**（见 6.3），并标注来源。

3. **变量继承必须按 make 语义，而不是“父目录全局并集”**
   - 子 make 默认看不到父 make 中的普通变量；只有 `export` 的变量、命令行传入的变量、环境变量才可见。第三期若建模递归变量表，需要跟踪 `export`/`override`/命令行覆盖。
   - 若子 Makefile 自己 `include ../common.mk`，按它自己的 include 解析即可；不要因为在根目录解析到一份 `common.mk` 就强行把 root 的 CFLAGS 全部继承给子目录。
   - 这条会直接影响用户仓库：如果公共 `.mk` 是根 include 且没有 export/传参，子 make 实际拿不到 flags；静态如果“为了覆盖率”强行继承，会制造错误结果。应按真实语义显示缺失，并给 caveat/提示。

4. **内置变量与纯函数**
   - 内置变量至少提供当前 invocation 的 `CURDIR`、`MAKEFILE_LIST`（随 include 积累）、适度的 `MAKE`/`MAKELEVEL`；这些能覆盖 hostapd 的 `ROOTDIR` 模式。
   - 纯文本函数优先实现：`subst`、`patsubst`、`strip`、`findstring`、`filter`、`filter-out`、`sort`、`word`、`wordlist`、`words`、`firstword`、`lastword`、`dir`、`notdir`、`suffix`、`basename`、`addsuffix`、`addprefix`、`join`、`abspath`（词法展开，不访问文件系统）；`if`/`or`/`and`/`foreach`/`call` 视实现成本逐步支持。
   - `$(wildcard ...)`/`$(realpath ...)` 需要文件系统；可作为可选 `ListFunc`/`StatFunc` 注入（保持 parser 纯函数），否则继续 lossy + caveat。`$(shell ...)`/`$(eval ...)` 不执行；`eval` 可以忽略或按 caveat，绝不调用外部命令。
   - 函数求值也必须有深度/长度/次数上限；避免 `$(foreach $(foreach ...))` 造成放大。

5. **未知条件策略：未定义不等于“确定为空”**
   - 当前 `ifdef` 对未定义变量判 False；但 make 的变量还可以来自环境/命令行/生成的 `.config`，静态看不到。用户仓库若依赖 `make CONFIG_FOO=y` 或生成配置，这会产生**假阴性**。
   - 建议：对“在本 parse 图中从未赋值、且不属于已知内置变量”的变量，在条件求值中判 `Unknown`（两边都收 + confidence 标记 + caveat），而不是直接 False；这样与“宁多勿丢/Unknown 是一等结果”一致。代价是 caveat/宏数量可能上升，需要聚合和上限。
   - 生成文件存在时要先读取（include 展开修复后）；同时可在 caveat 中提示用户提供 `.config` 或用 TOML 补 flags。
   - 对 `$(origin ...)` 等无法决定的函数调用判 Unknown；不要伪造 origin。
   - 如果用户希望更精确，可考虑未来在 `.lwclangd.toml` 提供 make 变量假设（例如 `CONFIG_X=y`）——这比服务端执行 make 更可控；但不是 P0 必需项。

6. **target-specific variables / automatic variables**
   - P3 的核心是“按目录生效”，不是 per-file 精确编译命令。P0 可以继续对 `target: VAR += ...` 记 `CaveatUnsupported`，不应用；但需要记录它存在，避免用户以为已处理。
   - 若将来要支持，必须解决 target→source 映射、模式规则、`$@/$<`，复杂度接近部分 make 求值器；更好的路径是外部 `compile_commands.json`（per-file 优先）。明确分工，不要半实现。
   - recipe 里的 `getline`/自动变量对递归的贡献只做递归方向识别；不解析整条 recipe 的 flags。

7. **输出模型：按目录 scope**
   - 建议 `makefile.Result` 从单一 `Flags` 扩展为按目录的 scopes（例如 `Scope{Directory, Flags, Caveats}`），保留聚合 Flags 以兼容现有 `WithMakefile`；每个递归 make invocation 对应一个 scope，scope 内是该目录上下文生效的 flags。
   - `SourceTag` 继续记录顶层 Makefile + 实际文件；建议补 `InvocationDir`/`Scope` 便于证据展示。
   - `config` 层新增按路径取 Makefile flags 的纯函数/方法；`compile_commands` 仍按 per-file/dir 优先；TOML 仍是追加；最终查询优先级保持 D10/MAKEFILE_DESIGN 的约定（compile_commands > Makefile > TOML）。
   - 对于头文件，使用其所在目录匹配的 scope（必要时向父目录回退），与现有 `CompileCommands.ByDir` 的 header fallback 类似；不要把某个子目录的 CFLAGS 应用到兄弟目录。

8. **限制与降级**
   - 递归 make 图：`MaxMakeDepth`（建议 8，可调）、`MaxMakeFiles`（建议 512–1024）、include 深度（现为 3，可评估升到 8）、总 caveat 上限、总输出/展开上限。
   - 去重/防环：以规范化 `(invocationCwd, makefilePath)` 为 key；includes 用路径 key；父→子→父的递归必须停止。
   - 目录扫描兜底要有根目录限制、排除目录（`.git`、构建产物、第三方 vendor，如果配置排除）、文件数上限；扫描到但无法确认继承的 Makefile，按独立上下文解析并标注 `inherited: unknown`。
   - 任何未解析路径/变量都进入 `Unresolved`/caveat，不注入 `config` 的真实 include root，避免把 `/inc` 之类错误路径送进 include 解析。

### 6.2 建议的最小 API/数据流（不要求本期敲定字段名）

- 纯函数层：`Parse` 保持单文件兼容；新增树形入口（例如 `ParseTree(root, anchor, read, opts)`）或在 `ParseOptions` 中启用递归。入口需要知道 `cwd`；`read` 继续由调用方注入（遵守 D40/D41，不碰 fs）。
- 递归发现：优先跟随 recipe 中的 `$(MAKE) -C/--directory`；对无法跟随的递归，调用方可通过目录扫描提供候选 Makefile；每个候选仍需按真实变量继承规则处理，不凭空继承。
- 可选回调：`ListFunc`/`StatFunc` 用于 `$(wildcard)`/`$(realpath)`/目录扫描；没有回调时按 lossy + caveat，不执行 shell。
- 返回结构：`Scopes` + 聚合 `Flags` + `Caveats` + `Unresolved`；调用方插入 config 时保持 compile_commands per-file 优先。

### 6.3 静态与动态的分工

| 信息 | 静态 P0 | 外部分析（可选的 compile_commands） |
|---|---|---|
| 根/子目录结构、`$(MAKE) -C` 显式递归 | 解析 | 也可见 |
| 公共 `.mk` 的 include、纯文本函数、内置变量、文件/环境无关的条件 | 解析，尽量精确 | 也可见 |
| `$(shell)` 工具链探测、任意命令求值、生成物 | 不执行；caveat/unresolved | 真实环境可见 |
| per-file target-specific variables、`$@/$<` 递归 | 不追求；caveat 或目录扫描兜底 | 精确 |
| 构建产物（`config.h`/`*.pb-c.h`）是否已生成 | 依赖现有文件 | 可先构建生成 |
| 未构建/未启用源码的 flags | 可按文本给出保守超集 | 不一定覆盖 |
| 安全/权限 | 纯解析，不执行 | 用户显式执行外部构建 |

**分工原则**：静态负责“结构性、可证明、可解释”的配置；动态（外部）负责“执行环境相关、生成物相关、per-file 精确”的信息。两者通过同一中间结构（includes/defines/std）汇合，compile_commands 优先。

---

## 7. 验证与验收

### 7.1 静态解析验收

**单元/golden（不依赖 make）**

- include 参数展开：`include $(VAR)`、`-include $(CONFIG_FILE)`、多文件、缺文件、通配 include、循环/深度。
- 每层 cwd：`$(MAKE) -C sub` 后，sub 中 `include ../common.mk`、`-I.`、`-I../include` 的解析基准正确；父目录的 `-I` 不会被误用。
- 变量继承：`export CFLAGS`、命令行覆盖、未 export 的父变量不可见；子 Makefile 自己 include 公共 `.mk` 时能拿到。
- 纯函数/内置变量：`$(abspath)`、`$(dir)`、`$(lastword $(MAKEFILE_LIST))`、`$(patsubst)`、`$(foreach)`、`$(call)`、`$(strip)` 等；函数不可解析时保留 unresolved/caveat，不造错误路径。
- 条件：`ifeq/ifneq/ifdef/ifndef` 的 true/false/unknown；未定义外部变量的策略；`-include .config` 后条件变化。
- 递归：`$(MAKE) -C`、`--directory=`、`cd ... && $(MAKE)`、变量覆盖、字面 `make`、`$@` 驱动的递归、环、深度/总数上限。
- target-specific variables：记录 caveat，不污染目录 flags；recipe 内联 flags 的边界有测试。
- 平台：Windows 分隔符/大小写、Linux 路径、BOM/CRLF、绝对/相对路径；`CGO_ENABLED=0` 全流程。
- 无执行保证：静态测试不启动 make；parser 路径不引入 `os/exec`；CI 可用静态检查/依赖检查守护。

**合成“行业形状”工程（必须新增）**

至少包含：

- 根 Makefile + 公共 `.mk`（通过 `include $(ROOT)/common.mk` 引入）+ 3 个子目录（应用、库、工具）；
- 子目录用 `$(MAKE) -C` 递归，公共变量显式传参（或 export）；
- 子目录 A `CFLAGS += -I$(CURDIR)/../include -DAPP`；子目录 B 通过 `-I$(abspath ...)` 或 `$(lastword $(MAKEFILE_LIST))` 生成路径；
- `.config` 控制的条件分支（如 `CONFIG_USE_MQTT`）；
- 一个 target-specific variable 和一个 recipe 内联 flag，作为“应记录 caveat/不应误收”的负例；
- 一个生成头占位（由规则生成）和 include 变量路径，验证“文件不存在/存在”的差异。

对每个文件/目录断言精确的 scope、flags 集合、caveat 类型；所有路径按预期的 cwd 解析。这个 fixture 是 P0 的硬门槛。

**公开语料（Linux 上离线生成 ground truth，不作为普通 CI 门禁）**

1. **hostapd**：
   - 目标：验证 `$(abspath)`、`$(MAKEFILE_LIST)`、`-include $(CONFIG_FILE)`、`$(shell)` 和大量 `CONFIG_*` 条件。
   - 方法：固定 commit；在 Linux 容器/构建机准备真实工具链和 `.config`，用 `make -n -B -k`（或 Bear）生成 per-file 命令作为 ground truth；人工抽取 includes/defines 后固化为 golden。
   - P0 门槛：`-I$(abspath ../src)` / `../src/utils` 两个目录必须恢复（2/2）；define 召回率沿用二期基线（≥90%）；caveat 必须能解释未恢复项。
2. **STM32CubeF4**：
   - 目标：CubeMX 生成的工程 Makefile，验证大量字面 `-I`、`-DUSE_HAL_DRIVER`/`-DSTM32F4xx`、按目录/按工程配置。
   - 方法：选 2–3 个 example/template 工程，固定 commit，Linux 上准备 arm-none-eabi 工具链；用 `make -n` 生成 ground truth。
   - P0 门槛：includes/defines 召回率达到二期基线（includes ≥80%、defines ≥90%）；不因 Windows 主机推断 Linux 语义。
3. **libopencm3**：
   - 目标：压力测试 `$(foreach)`/`$(wildcard)`/`$(MAKE) --directory=$@` 这类静态天然困难的结构。
   - 方法：选固定 target，Linux 上用 `make -n -B` 生成 ground truth；记录覆盖率和未覆盖原因。
   - 验收：不设不切实际的 100% 门槛；必须无崩溃、无错误路径注入、所有主要缺口有 caveat 或明确的设计边界说明。若 P0 实现目录扫描兜底，应能覆盖大部分 `lib/` 子目录，但不应声称还原了自动变量。

**验收指标与方式**

- 指标：per-file include/define 的 recall/precision 对照 ground truth；按目录 scope 是否正确；caveat 覆盖未解析项的比例；`#if` 关键分支误判抽查（沿用二期的人工核对方法）。
- 基线：二期的文档给出 defines ≥90%、includes ≥80%；第三期保持或提高，不降级。hostapd 的 2 个 `-I$(abspath)` 单独设为硬指标。
- 生成 ground truth 的 make 只在 Linux 的离线/受控任务中运行，不放进默认产品 CI；默认 CI 用固定的 expected JSON，不依赖 make/工具链。
- 运行工程门禁：`CGO_ENABLED=0 go test ./...`、`go vet ./...`、`GOOS=windows go build ./...`、`gofmt -l` 为空；并发路径按项目约定加 `-race`；fuzz 保持二期计划。
- 静态验收必须覆盖 Windows 主机解析 Linux 目标工程：不根据宿主 OS 推断 target 语义（与 P3-004 对齐）。

### 7.2 动态路径（仅当未来提供可选工具时）

由于本次不实现动态路径，P0 的 CI **不应**启动 make 或 Bear。若未来进入 P2：

- 只在 Linux job 中，用临时合成工程（非公共不可信仓库）测试：显式 `--allow-exec` 才能执行；未显式同意时拒绝；非 Linux 拒绝或明确提示不适用；超时/取消/清理进程组有效。
- 合成工程固定包含递归子 make、target-specific variables、`$(shell)` 生成的 include 路径、`include gen.mk` 规则；验证生成的 DB 覆盖预期文件；验证 canary 文件（例如 `$(shell touch ...)`）的行为符合文档的安全警告，而不是被当作“dry-run 安全”来宣传。
- 验证路径映射：在容器中生成的 `/build/...` 条目能被映射到宿主机工作区路径；映射失败应报告而不是静默忽略。
- 验证不会从 LSP initialize/open/save 自动触发（可用进程记录/测试断言）。
- 使用受控环境、固定版本工具（Bear/compiledb/make）；不捆绑 GPL 工具；不在 CI 对公共/不可信仓库执行。
- 若只是读取外部生成的 `compile_commands.json`，则属于现有导入能力，测试继续走 `config` 层的纯解析/查找（已有测试覆盖）。

### 7.3 动态收益的验证结论如何固化

把“静态 vs 动态”的对比数据（hostapd 的 0 include/11 defines 基线、显式 `.config` 的 35 defines、make -n 的安全例外）写入本文件/JOURNAL 作为决策证据；后续若静态实现使这些数字改变，应更新记录，而不是把动态方案重新包装成“无风险”。

---

## 8. 结论

- **服务端动态执行 make：否决。** 收益真实存在，但集中在执行环境、生成物、per-file 精度；对第三期“按目录 flags”不是必需，且会引入任意代码执行、Linux 工具链、路径映射、超时/锁、make 方言、输出解析和产品定位冲突。**结论是“收益不足以抵消风险”，不是“动态没有收益”。**
- **第三期做法：静态递归解析 + 公共 `.mk` 继承 + 按目录 flags（P0）；现有 `compile_commands.json` 导入作为可选精确路径（P1 文档化）。** 静态解析器要修复 include 变量展开、每层 cwd、纯函数/内置变量、未知条件策略和未解析变量标记；这些是当前 hostapd 实验中 0 include/11 defines 的主要可修部分。
- **动态的有条件价值**：只在 Linux 构建机上，由用户显式、离线地用 Bear/compiledb 生成 DB；lwclangd 只消费 DB。**不建议**在第三期自研 `lwclangd capture-make`。若未来要做，必须 Linux-only、独立命令、显式 opt-in、绝不自动触发，并优先封装现成工具。
- **确认结果（2026-12-24）**：用户接受“不做服务端 make，只做静态 + 外部 DB 提示”的边界；内置 `capture-make` 不进入第三期路线图；未定义外部变量采用 `Unknown`（两边都收）。正式条目见 `docs/JOURNAL.md` P3-008、P3-011。
