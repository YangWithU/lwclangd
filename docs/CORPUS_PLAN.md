# 第三期语料计划：公开嵌入式语料与合成行业形状工程

> 状态：调研稿（2026-12-24）。仅调研与文档，不含生产代码、语料落地脚本或 CI 配置。
>
> 相关基线：`AGENTS.md`、`docs/JOURNAL.md`（P3-005/P3-007/P3-011）、`docs/TEST_STRATEGY.md` §5.5、`docs/MAKEFILE_DESIGN.md`、`docs/IMPLEMENTATION_MAP.md` D60/D65。
>
> 数据采集：2026-12-24。仓库元数据、文件数和大小来自 GitHub REST API 的 pinned tree；行数来自官方/归档 tarball 的 `wc -l`，或 C/H blob 字节数。未克隆 STM32CubeF4、RT-Thread 等大仓库；只下载了 hostapd、libuv、libopencm3 的小 tarball。`#if`、function-like macro、function-pointer 计数是文本 grep 指标，只用于判断形态，不代表语义统计。

---

## 0. 结论摘要

1. **推荐组合**：`synth-ac` 合成工程 + `libopencm3 v0.8.0` + `hostapd 2.12.2` + `STM32CubeF4 v1.29.0`（小样本）；`libuv v1.53.0` 作为推荐扩展（产品 95% 进程用 libuv，成本很低）。
2. **STM32CubeF4 不承担 Makefile 覆盖**：v1.29.0 的 `Projects/*` 没有 Makefile，只有 Keil/IAR/STM32CubeIDE 工程和 CMSIS-DSP 的 41 个 CMakeLists；抽查 v1.27.1 也只有 Middlewares 第三方自带 Makefile。它只用于 CMSIS/HAL 厂商宏、条件编译与导航。
3. **Linux UAPI 是 sysroot 必需项**：hostapd 使用 `<linux/if_ether.h>`、`<linux/wireless.h>` 等，libuv 使用 `<linux/errqueue.h>`、`<sys/epoll.h>` 等。sysroot 必须包含 `linux/`、`asm/`、`asm-generic/`；否则网络/系统 C 的 include 解析率会被系统性拉低。
4. **公开语料没有 `*.pb-c.h`**：在本次检查的 STM32CubeF4、libopencm3、libuv、hostapd、FreeRADIUS、OpenLDAP、FreeRTOS 中均未发现；protobuf-c 生成头的索引、导航与类型推导由 `synth-ac` 覆盖。
5. **macros**：合成查询集只覆盖 object-like、function-like、`#`、`##`、递归展开与条件编译；variadic macro 仍在 deferred，不进入验收门槛。
6. **target profile 限制**：Phase 3 只有 Linux/glibc/x86_64 一个 target profile，不增加 per-root target。STM32CubeF4、libopencm3 是 macro/navigation smoke test，不对 ARM 专用分支（`__ARM_ARCH*`、`__thumb__` 等）做断言。
7. **Makefile flags 口径**：语义 flags 只有 `-D`/`-I`/`-isystem`/`-std=`；`-O2`、`-fPIC` 等非语义 flags 不进入提取结果。合成工程仍保留 `CFLAGS ?= -O2` 和子目录 `-fPIC` 以复现真实形状，但验收只断言语义 flags。
8. **hostapd 2.12.2 的 tarball 没有 `.config`**：`hostapd/Makefile` 通过 `src/build.rules` 的 `-include $(CONFIG_FILE)` 读取 `.config`；语料落地时必须固定一份 `.config`（例如从 `hostapd/defconfig` 复制并记录 sha256），否则 `CONFIG_*` 会落到 Unknown 分支。

### 0.1 Pin 摘要

| 语料 | Pin | 规模/行数 | 许可证 | 角色 |
|---|---|---|---|---|
| `synth-ac` | 随仓库 | 约 30 文件、1,100–1,500 行目标 | 随仓库 | 必选验收 |
| `libopencm3` | `v0.8.0` @ `d60d7802fd20821a766675545b6ef7a2207207a3` | 1,106 文件；131,883 C/H 行 | LGPL-3.0-or-later | 必选：Makefile/宏/导航 |
| `hostapd` | `2.12.2`，tarball sha256 `f5288647328d761c618929a5b3f012ab534bbaaff597975f4f53332126e31f44` | 685 文件；489,764 C/H 行 | BSD-3-Clause（个别文件 GPL-2.0/ISC） | 必选：Linux 网络头/函数指针 |
| `STM32CubeF4` | `v1.29.0` @ `94895b5f5f42522741f49d902ad9b8af32ded191` | 全树 648.6 MB blobs；C/H 13,043 文件/288 MB；取小样本 | 混合（CMSIS Apache-2.0、HAL BSD-3-Clause、部分 SLA0044） | 必选小样本：厂商宏/导航 |
| `libuv` | `v1.53.0` @ `840404ce8ba7cc0204be52389a6cfff9f2c90fb6` | 483 文件；114,707 C/H 行 | MIT | 推荐扩展：Linux 头/回调/导航 |
| `FreeRADIUS` | `release_3_2_11` @ `6f62142bc4bada1fcfe189d8a54855594f4ad68f` | 342 C/H 文件；5.81 MB C/H | GPL-2.0 | 可选小样本：RADIUS |
| `OpenLDAP` | `OPENLDAP_REL_ENG_2_7_2` @ `5030280ed039f03fe7725a21f892d7f4e0b98076` | 718 C/H 文件；11.53 MB C/H | OpenLDAP Public License 2.8 | 可选小样本：BER/LDAP |
| `FreeRTOS-Kernel` | `V11.3.3` @ `89592801dd8b73329a7583719b7e3567b50910e5` | 655 C/H 文件；16.48 MB C/H | MIT | 可选小样本：RTOS port |
| `RT-Thread` | `v5.3.0` @ `99428a1e7f7447955aa860f7c969273a12095b8f` | 仓库约 1.0 GB；C 567.9 MB | Apache-2.0 | 不纳入基线；必要时只取一个 BSP |

---

## 1. 候选仓库分析

### 1.1 STM32CubeF4

- **URL**：<https://github.com/STMicroelectronics/STM32CubeF4>
- **License**：混合。`LICENSE.md` 表把 CMSIS 标为 Apache-2.0、STM32F4 HAL/LL 与 BSP 标为 BSD-3-Clause，部分中间件（USB、STemWin、TouchGFX、Audio）标为 SLA0044；GitHub API 的仓库级 license 因此是 `NOASSERTION`。见 [LICENSE.md](https://github.com/STMicroelectronics/STM32CubeF4/blob/v1.29.0/LICENSE.md)。
- **稳定 ref**：tag `v1.29.0`，commit `94895b5f5f42522741f49d902ad9b8af32ded191`（2026-11-18）。没有 GitHub release 页面，但 tag 存在。
- **规模**：pinned tree 40,394 entries、29,008 blobs、56 gitlinks，blob 总计 648.59 MB；C/H 13,043 文件、288.15 MB。`Projects` 占 27,599 blobs/562.13 MB，整仓不适合 CI。
- **构建系统**：没有 `Makefile`/`.mk`；41 个 `CMakeLists.txt`（CMSIS-DSP 示例/源码）和 3 个 `.cmake`；Projects 主要是 Keil `.uvprojx`、IAR `.ewp`、STM32CubeIDE `.cproject`。`Projects/STM32F4-Discovery/Examples/GPIO/GPIO_EXTI` 是典型的 `Src`/`Inc` + CubeIDE 工程，但没有 Makefile。
- **递归 Makefile / 公共 .mk**：无。抽查 `v1.27.1` 同样没有 `Projects/*` Makefile，只有 `Middlewares/Third_Party/{LwIP,mbedTLS}` 的 6 个 Makefile。**因此它不能作为“递归 Makefile/公共 .mk”语料。**
- **厂商宏/CMSIS**：有。`Drivers/CMSIS/Core/Include/cmsis_gcc.h` 定义 `__STATIC_INLINE`、`__WEAK`、`__PACKED`、`__ALIGNED` 等；HAL 头通过 `stm32f4xx_hal_conf.h` 选择模块。CMSIS Device 与 HAL 是 git submodule：Device `8c79dcf2f1d866d139a5d66240083ae6194b6dd1`，HAL `6ef30cf0ef6cc29ad518f37b9e6de89b6b815f90`；不初始化子模块会看不到 `stm32f4xx_hal.h`。
- **条件编译/函数指针/protobuf-c**：大量 `#if`/`#ifdef`（`USE_HAL_DRIVER`、`STM32F407xx`、编译器/内核分支）；HAL 以 weak callback 为主，函数指针表不是主形态；无 `*.pb-c.h`。
- **小样本**：`Drivers/CMSIS/Core`（32 文件，2.86 MB）+ `Drivers/CMSIS/Include`（30 文件，2.86 MB）+ 两个子模块（约 2 MB + 3.2 MB）+ `Projects/STM32F4-Discovery/Examples/GPIO/GPIO_EXTI`（21 文件，0.24 MB）。总检查出约 11 MB，比整仓小两个数量级。
- **clone/CI 成本**：全树不可取；用 sparse partial clone + 只初始化两个子模块。该小样本适合 PR；全量树只适合一次性研究。
- **适合度**：**厂商宏/CMSIS 与导航**。不适合 Makefile、不适合网络头。Phase 3 仅提供 Linux target profile，因此它的 ARM 条件分支结果是 smoke，不能做 ARM 分支正确率断言。

### 1.2 libopencm3

- **URL**：<https://github.com/libopencm3/libopencm3>
- **License**：README 与 `COPYING.LGPL3` 表明 **LGPL-3.0-or-later**；GitHub license 分类显示 GPL-3.0，是分类器对 LGPL 文本的近似，采用时应以 README/COPYING.LGPL3 为准。见 [README.md](https://github.com/libopencm3/libopencm3/blob/v0.8.0/README.md)。
- **稳定 ref**：唯一稳定 tag `v0.8.0`，commit `d60d7802fd20821a766675545b6ef7a2207207a3`（2020-10-07）。当前 master 最新 commit 为 `a3977e14519e4cff8d1feb96445655465797908b`（2026-11-06），但它是滚动分支，不建议作为基线默认。
- **规模**：1,106 文件；853 个 C/H；131,883 C/H 行；C/H 4.22 MB；tarball 829 KB；GitHub repo 约 7.2 MB。
- **构建系统**：手写 GNU Make。根 `Makefile` 对 `lib/<target>` 逐个执行 `$(MAKE) --directory`；`lib/stm32/f4/Makefile` 包含 `../../Makefile.include`；测试工程通过 `../rules.mk` 和 `mk/` 下的公共规则组合。`mk/gcc-config.mk`、`mk/gcc-rules.mk`、`mk/genlink-config.mk`、`mk/genlink-rules.mk` 是公共 `.mk`；`lib/Makefile.include` 是库公共 include。
- **递归 Makefile / 公共 .mk**：有，是主要目标。
- **厂商宏/CMSIS**：有大量 device-specific 宏和头（STM32/EFM32/SAM/LPC 等）；`-DSTM32F4` 等按目标生效。没有 ARM CMSIS 本体，但有 `include/libopencmsis` 兼容层。
- **条件编译/函数指针/protobuf-c**：`#if*` 约 737 处；function-like macro 定义约 2,293 个；头文件里的 function-pointer-ish 约 29 处；无 `*.pb-c.h`。
- **clone/CI 成本**：tarball 829 KB、1,106 文件，极低；全量可用于 PR/nightly。
- **适合度**：**递归 Makefile、公共 `.mk`、宏分类/展开、容器导航**。无 Linux 网络头；ARM 分支按 Phase 3 限制不做断言。

### 1.3 hostapd

- **URL**：<https://w1.fi/hostapd/>；最新 release `hostapd-2.12.2.tar.gz`。
- **License**：BSD-3-Clause（README 明确“the one with advertisement clause removed”）；`COPYING` 说明自 2012 年起不再使用 GPL v2 选项；个别源文件仍保留 GPL-2.0/ISC 双许可声明（如 `src/utils/radiotap.c`）。以 README/COPYING 为准。
- **稳定 ref**：`2.12.2`；tarball 3,044,116 bytes；sha256 `f5288647328d761c618929a5b3f012ab534bbaaff597975f4f53332126e31f44`。没有官方 GitHub tag；建议以 release tarball + sha256 固定。
- **规模**：685 文件；489,764 C/H 行；C/H 13.75 MB；26 个 Makefile/mk 文件。
- **构建系统**：顶层 `Makefile` 通过 `for dir in $(SUBDIRS)` + `$(MAKE) -C` 进入 `hostapd`（tarball 没有 `wpa_supplicant`）；`hostapd/Makefile` 先 `CONFIG_FILE = .config`，再 `include ../src/build.rules`。`src/build.rules` 会 `-include $(CONFIG_FILE)`，默认 `CFLAGS = -MMD -O2 -Wall -g`，并按对象列表递归构建库。`src/objs.mk`、`src/drivers/drivers.mk` 是公共对象/驱动规则。
- **递归 Makefile / 公共 .mk**：有，且是“根 Makefile 只递归、子目录 Makefile 真正编译”的形态；`src/build.rules`/`src/objs.mk`/`drivers.mk` 提供公共规则。
- **厂商宏/CMSIS**：无 CMSIS；有大量 `CONFIG_*` 条件、平台/协议条件宏；`#if*` 约 4,603 处；function-like macro 约 415 个；头文件里的 function-pointer-ish 约 642 处。
- **系统头**：使用 `<sys/socket.h>`、`<sys/epoll.h>`、`<netinet/in.h>`、`<linux/if_ether.h>`、`<linux/wireless.h>` 等，是检验 Linux/glibc + Linux UAPI sysroot 的主力。
- **protobuf-c**：无 `*.pb-c.h`。
- **CI 成本**：tarball 3.0 MB、685 文件；全量索引成本很低，适合 PR 子集 + nightly 全量。
- **适合度**：**Linux 系统头/网络宏、条件编译、函数指针、递归 Makefile**；是 `hostapd/libuv` 组里的主力。
- **重要落地项**：tarball 不含 `.config`。固定一份 `.config`（建议从 `hostapd/defconfig` 复制，记录 sha256）后再做 Makefile 提取；否则 `-include .config` 缺失会让大量 `CONFIG_*` 走 Unknown 分支，define 集合不可重复。

### 1.4 libuv

- **URL**：<https://github.com/libuv/libuv>
- **License**：MIT（`LICENSE`/`COPYING` 均为 MIT 文本）。
- **稳定 ref**：`v1.53.0`，commit `840404ce8ba7cc0204be52389a6cfff9f2c90fb6`（2026-09-24，release 名称明确标注 Stable）。
- **规模**：483 文件；369 个 C/H；114,707 C/H 行；C/H 3.31 MB；tarball 1.4 MB；GitHub repo 约 18.6 MB。
- **构建系统**：CMake 为主（`CMakeLists.txt`），保留 autotools（`Makefile.am`、`configure.ac`）；不提供递归 `.mk` 构建。它的 Makefile 覆盖不是 Phase 3 目标；它主要做 include/头/符号导航。
- **系统头**：`<sys/epoll.h>`、`<sys/eventfd.h>`、`<sys/inotify.h>`、`<linux/errqueue.h>`、`<netinet/in.h>`、`<netinet/tcp.h>` 等；需要 Linux UAPI + glibc sysroot。
- **厂商宏/CMSIS**：无 CMSIS；`#if*` 约 2,266 处；function-like macro 约 306 个；function-pointer-ish 约 44 处；无 `*.pb-c.h`。
- **CI 成本**：tarball 1.4 MB、483 文件，极低。
- **适合度**：**Linux 头、callback/function pointer、符号导航**。它也是产品 95% 进程使用的事件循环，建议作为扩展纳入。

### 1.5 备选简评

| 项目 | License | 规模 | 构建 | 递归 Makefile/公共 .mk | 特征 | 稳定 ref | 成本 | 适合 |
|---|---|---|---|---|---|---|---|---|
| [FreeRADIUS](https://github.com/FreeRADIUS/freeradius-server) | GPL-2.0 | 342 C/H 文件、5.81 MB C/H、23.36 MB checkout；repo 185 MB | autotools + 自定义 GNU Make；`Make.inc` 必需，`main.mk` 用 `SUBMAKEFILES` 汇总 `src/all.mk` 等 | **否**（`SUBMAKEFILES`，非 `$(MAKE) -C` 递归）；公共规则在 `Make.inc`/`main.mk` | 有大量雷达/认证条件与函数指针（未精确计数）；无 `*.pb-c.h` | `release_3_2_11` @ `6f62142...` | 中；只取小样本 | RADIUS 协议、认证代码小样本 |
| [OpenLDAP](https://github.com/openldap/openldap) | OpenLDAP Public License 2.8 | 718 C/H 文件、11.53 MB C/H、28.31 MB checkout；repo 57 MB | autotools；顶层 `Makefile.in` 的 `SUBDIRS` 进入 libs/servers；`build/dir.mk` 用 `(cd $$i && $(MAKE) all)` | **是**；公共 `build/top.mk`、`rules.mk`、`lib.mk` | 条件/函数指针（未精确计数）；无 `*.pb-c.h` | `OPENLDAP_REL_ENG_2_7_2` @ `5030280...` | 中 | BER/ASN.1/LDAP 类型与导航 |
| [RT-Thread](https://github.com/RT-Thread/rt-thread) | Apache-2.0 | repo 约 1.0 GB；C 567.9 MB | 入口是每个 BSP 的 `SConstruct`/`SConscript`/`rtconfig.py` + Kconfig；根目录没有统一 SConstruct | **否**（SCons，不是 Make） | 部分 BSP 带 CMSIS；条件/厂商宏多；无 `*.pb-c.h` 全树核对 | `v5.3.0` @ `99428a1...` | 极高；不纳入 | 只适合单 BSP 的 RTOS 探索 |
| [FreeRTOS-Kernel](https://github.com/FreeRTOS/FreeRTOS-Kernel) | MIT | 655 C/H 文件、16.48 MB C/H、20.86 MB checkout；repo 128 MB | CMake（根 `CMakeLists.txt`）；vendor port 在 `portable/`，例如 `portable/GCC/ARM_CM4F` | **否**（CMake） | `portable` 有大量编译器/架构条件宏与汇编；无 `*.pb-c.h` | `V11.3.3` @ `8959280...` | 中；只取一个 port | RTOS 宏/port 小样本 |

补充：

- FreeRADIUS 的 RADIUS 小样本可直接取 `src/include/radius.h`、`src/include/libradius.h`、`src/lib/radius.c`，必要时加 `src/main/radiusd.c`；这比 23 MB checkout 更适合 PR。
- OpenLDAP 的小样本可取 `include/lber.h`、`include/ldap.h`、`libraries/liblber`、`libraries/libldap`；用于 BER/ASN.1 与 LDAP 客户端导航。
- FreeRTOS 的小样本可取 `include/`、`portable/GCC/ARM_CM4F/` 和核心 `tasks.c/queue.c/list.c`；用于 RTOS 宏和 port 文件。
- RT-Thread 仓库约 1 GB，C 567.9 MB；即使只取一个 BSP，也会引入大量组件和头文件，Phase 3 不建议进入常规 CI。若确需 RTOS 覆盖，优先 FreeRTOS 小样本。
- **winbindd/Samba 未纳入**：仓库规模与构建复杂度显著高于本计划的预算；如果产品代码强依赖 winbindd，可在后续单独做“少量文件”切片，不应在 Phase 3 基线中整仓引入。

### 1.6 覆盖矩阵

| 目标 | 主覆盖 | 辅助/说明 |
|---|---|---|
| 递归 Makefile、公共 `.mk`、按目录 flags | libopencm3、hostapd、`synth-ac` | STM32CubeF4 不覆盖；libuv 不覆盖 |
| CMSIS/厂商宏、条件编译 | STM32CubeF4、libopencm3 | 只做 macro/navigation smoke；不做 ARM 分支断言 |
| Linux 系统头、网络宏 | hostapd、libuv、`synth-ac` | sysroot 必须含 glibc + Linux UAPI |
| 函数指针/回调 | hostapd、libuv、`synth-ac` | libopencm3/STM32 也有少量 |
| protobuf-c 生成头 | `synth-ac` | 公开候选均无 `*.pb-c.h` |
| libuv 事件循环、unixsocket、RPC 两阶段、RADIUS | `synth-ac` | libuv/hostapd 提供真实背景；FreeRADIUS 可选小样本 |
| C++ 模板/重载 | 不覆盖 | Phase 3 明确不做 |

---

## 2. 推荐语料矩阵

### 2.1 分档

| 档位 | 语料 | 范围 | 测什么 | CI 用法 |
|---|---|---|---|---|
| **P0 必选** | `synth-ac` | 全部 | 递归 Makefile、公共 `.mk`、宏/`#`/`##`、条件编译、函数指针、include、protobuf-c、unixsocket/RPC/RADIUS、libuv 调用形态 | PR 必过；50 条查询全部执行 |
| **P0 必选** | `libopencm3` | 全量（1,106 文件） | 递归 Makefile/公共 `.mk`、device 宏、条件、导航 | PR 跑选定的 100–200 文件子集；nightly 全量 |
| **P0 必选** | `hostapd` | `src/` + `hostapd/`，固定 `.config` | Linux/glibc/UAPI、网络宏、函数指针、递归 Makefile | PR 跑 `src/ap`、`src/radius`、`src/utils`、`src/drivers` 等子集；nightly 全量 |
| **P0 必选（小样本）** | `STM32CubeF4` | CMSIS Core/Include + Device/HAL 子模块 + 一个 GPIO_EXTI 工程 | CMSIS 厂商宏、条件编译、导航；不做 ARM 分支正确率 | PR 只跑该小样本 |
| **推荐扩展** | `libuv` | 全量（483 文件） | Linux 头、callback/function pointer、符号导航 | PR 可选；nightly 全量。成本极低，建议纳入 |
| **可选小样本** | `FreeRADIUS` | RADIUS 相关 3–4 个文件 | RADIUS 结构/导航 | nightly/可选，不进门禁 |
| **可选小样本** | `OpenLDAP` | BER/LDAP 头与库目录切片 | BER/ASN.1 与导航 | nightly/可选 |
| **可选小样本** | `FreeRTOS-Kernel` | include + GCC/ARM_CM4F + 核心 C | RTOS 宏/port | nightly/可选 |
| **不纳入** | `RT-Thread` | 不纳入 | — | 除非后续有单 BSP 需求 |

“**只用少量样例**”的具体对象是：STM32CubeF4（CMSIS/HAL/1 工程）、FreeRADIUS（RADIUS 文件）、OpenLDAP（BER/LDAP 头与库）、FreeRTOS（一个 port）；RT-Thread 不进入基线。

### 2.2 固定版本/commit 建议

| 语料 | 建议 pin | 备注 |
|---|---|---|
| STM32CubeF4 | tag `v1.29.0` / `94895b5f5f42522741f49d902ad9b8af32ded191`；CMSIS Device `8c79dcf2f1d866d139a5d66240083ae6194b6dd1`；HAL `6ef30cf0ef6cc29ad518f37b9e6de89b6b815f90` | tag 存在；子模块 SHA 记录在 manifest |
| libopencm3 | tag `v0.8.0` / `d60d7802fd20821a766675545b6ef7a2207207a3` | v0.8.0 是 2020 年的唯一稳定 release；如需新 target，可在单独 job 用 master `a3977e14519e4cff8d1feb96445655465797908b` 做探索，不改基线 |
| hostapd | release `2.12.2`；sha256 `f5288647328d761c618929a5b3f012ab534bbaaff597975f4f53332126e31f44` | 无官方 GitHub tag；以 tarball + sha256 为 pin |
| libuv | tag `v1.53.0` / `840404ce8ba7cc0204be52389a6cfff9f2c90fb6` | 2026-09-24 Stable |
| FreeRADIUS | tag `release_3_2_11` / `6f62142bc4bada1fcfe189d8a54855594f4ad68f` | 可选 |
| OpenLDAP | tag `OPENLDAP_REL_ENG_2_7_2` / `5030280ed039f03fe7725a21f892d7f4e0b98076` | 可选 |
| FreeRTOS-Kernel | tag `V11.3.3` / `89592801dd8b73329a7583719b7e3567b50910e5` | 可选 |
| RT-Thread | tag `v5.3.0` / `99428a1e7f7447955aa860f7c969273a12095b8f` | 不纳入基线 |

### 2.3 target profile 与已知限制

Phase 3 只支持一个 target profile：**Linux/glibc/x86_64**。`system` 头与预定义宏按该 profile 激活；Windows 主机也按该 target 语义解析。

因此：

- `hostapd`、`libuv`、`synth-ac` 的 Linux 分支断言是有效的。
- `STM32CubeF4`、`libopencm3` 是 **macro/navigation smoke test**：可以测宏定义、展开、符号/类型导航、include 解析，但**不把 `__ARM_ARCH*`/`__thumb__` 等 ARM 分支结果计入正确率门禁**。它们的 `#if` 结果可能受 Linux profile 影响；这是已知限制，不是实现缺陷。
- 如果后续需要提高嵌入式语料的条件编译覆盖，需要单独决策“per-root target profile”；**Phase 3 不做**。

---

## 3. 合成工程 `synth-ac`

### 3.1 目标与边界

- **位置建议**：`testdata/corpus/synth-ac/`（随仓库提交）；查询集 `testdata/corpus/synth-ac/tests/queries.json`。不进入 Go module 编译，不依赖真实 libuv/protobuf-c。
- **规模目标**：约 30 个文件；C/H 约 1,000–1,400 行；Makefile/config 约 180 行；总代码/构建文本 ≤ 1,600 行（查询 JSON 不计入）。
- **覆盖**：根 Makefile 只递归、`common.mk`、`config/*.mk`、5 个子目录 Makefile、`.o`/`.so`/ELF 链接、`-I`/`-isystem`、`-D`、`-std=`、Unknown make variable、libuv 事件循环、unixsocket、RPC 两阶段、RADIUS 报文、fake protobuf-c 风格 `*.pb-c.h`、条件编译、object/function-like 宏、`#`/`##`、function pointer、跨目录 include、`<linux/if_ether.h>` 与 `<arpa/inet.h>`。
- **非目标**：variadic macro（deferred）；真实 libuv/protobuf-c 运行时；真实 RADIUS 加密/认证；诊断；C++；真实网络 I/O；在 CI 中执行 `make` 或 C 编译器。
- 如果将来要做“可编译 smoke”，可把 `third_party/libuv`、`third_party/protobuf-c` 换成真实依赖并链接；默认不这样做，保持零外部依赖。

### 3.2 目录结构

```text
testdata/corpus/synth-ac/
├── Makefile
├── common.mk
├── README.md
├── config/
│   ├── linux.mk
│   └── vendor.mk
├── include/
│   ├── ac_log.h
│   ├── ac_types.h
│   └── auth_result.h
├── proto/
│   └── auth.pb-c.h
├── third_party/
│   ├── libuv/include/uv.h
│   └── protobuf-c/protobuf-c.h
├── src/
│   ├── main/
│   │   ├── Makefile
│   │   └── main.c
│   ├── auth/
│   │   ├── Makefile
│   │   ├── auth.h
│   │   ├── auth_stage1.c
│   │   ├── auth_stage2.c
│   │   ├── auth_policy.h
│   │   └── auth_policy.c
│   ├── rpc/
│   │   ├── Makefile
│   │   ├── rpc.h
│   │   ├── rpc_client.c
│   │   ├── rpc_server.c
│   │   └── rpc_frame.c
│   ├── radius/
│   │   ├── Makefile
│   │   ├── radius.h
│   │   ├── radius_packet.c
│   │   └── radius_attrs.c
│   └── ac/
│       ├── Makefile
│       ├── session.h
│       ├── session.c
│       └── ac_log.c
└── tests/
    └── queries.json
```

### 3.3 Makefile 设计

**根 Makefile**：只递归，不编译。`SUBDIRS` 是简单变量，recipe 用 hostapd 风格的 `for` 循环；这与真实根 Makefile 的形状一致。

```makefile
ROOT := .
include $(ROOT)/common.mk

SUBDIRS := src/auth src/rpc src/radius src/ac src/main

.PHONY: all clean
all:
	@for d in $(SUBDIRS); do $(MAKE) -C $$d || exit 1; done
clean:
	@for d in $(SUBDIRS); do $(MAKE) -C $$d clean; done
```

**common.mk**：只使用简单变量和 `include`，不使用 `$(shell)`/`$(wildcard)`/`$(abspath)`；这样 Makefile 解析器不会因函数调用而把路径丢弃。`ROOT` 由调用方设置（根 Makefile 为 `.`，子目录为 `../..`），`-I`/`-isystem` 相对解析。

```makefile
CC ?= cc
TARGET_OS ?= linux
CFLAGS ?= -O2 -g -std=gnu99 -Wall -Wextra -Wshadow
CPPFLAGS ?= -D_GNU_SOURCE

# 语义 include roots；third_party 用 -isystem
INCLUDES = -I$(ROOT) -I$(ROOT)/include -I$(ROOT)/src -I$(ROOT)/proto
SYS_INCLUDES = -isystem $(ROOT)/third_party -isystem $(ROOT)/third_party/libuv/include

ifeq ($(TARGET_OS),linux)
include $(ROOT)/config/linux.mk
endif
include $(ROOT)/config/vendor.mk
```

**config/linux.mk**：

```makefile
CPPFLAGS += -D__linux__ -D__GLIBC__ -DAC_ENABLE_RPC -DAC_ENABLE_RADIUS
```

**config/vendor.mk**：`AC_VENDOR_PROFILE` 故意不赋值，用于验收 P3-011 的 Unknown 语义——`ifeq` 两边都要收，标 `ConfidenceCondition`/`CaveatUnknownCond`。

```makefile
ifeq ($(AC_VENDOR_PROFILE),network)
CPPFLAGS += -DAC_VENDOR_NETWORK
else
CPPFLAGS += -DAC_VENDOR_DEFAULT
endif
```

**子目录 Makefile**（以 `src/auth` 为例）：`ROOT := ../..`，include 公共 `.mk`，追加目录级 `-D`；`-fPIC` 只给共享库，保留真实形状但不属于语义 flags。

```makefile
ROOT := ../..
include $(ROOT)/common.mk

CFLAGS += -fPIC
CPPFLAGS += -DAC_AUTH_STAGE2

TARGET := libauth.so
SRCS := auth_stage1.c auth_stage2.c auth_policy.c
OBJS := $(SRCS:.c=.o)

all: $(TARGET)
$(TARGET): $(OBJS)
	$(CC) -shared $(LDFLAGS) -o $@ $^
%.o: %.c
	$(CC) $(CPPFLAGS) $(CFLAGS) $(INCLUDES) $(SYS_INCLUDES) -c -o $@ $<
clean:
	rm -f $(OBJS) $(TARGET)
```

- `src/radius` 追加 `-DAC_RADIUS_V2`，`src/main` 追加 `-DAC_DAEMON` 并链接 `.so` 生成 `acd` ELF。
- **递归发现**：当前 `makefile.Parse` 跳过 recipe 行，`$(MAKE) -C` 的跟随必须在 Phase 3 的 config/workspace 层实现；根 Makefile 的 `for d in $(SUBDIRS)` 是验收用例，和 hostapd/libopencm3 的根 Makefile 同形。
- **语义 flags 口径**：只断言 `-D`/`-I`/`-isystem`/`-std=`；`-O2`、`-g`、`-fPIC` 等不进入 `ExtractedFlags`，也不作为门禁。

### 3.4 关键代码形态

#### 3.4.1 宏与条件

```c
/* include/ac_log.h */
typedef enum { AC_LOG_LEVEL_INFO, AC_LOG_LEVEL_WARN, AC_LOG_LEVEL_ERROR } ac_log_level_t;
void ac_log_write(ac_log_level_t level, const char *msg);

#define AC_VERSION 1.0
#define AC_STR_(x) #x
#define AC_STR(x) AC_STR_(x)
#define AC_CAT_(a, b) a##b
#define AC_CAT(a, b) AC_CAT_(a, b)
#define AC_MAX_USERNAME_LEN 64
#define AC_MAX_ATTR_LEN 253
#define AC_MIN(a, b) (((a) < (b)) ? (a) : (b))
#define AC_ARRAY_SIZE(a) (sizeof(a) / sizeof((a)[0]))
#define AC_LOG_WARN(msg) ac_log_write(AC_LOG_LEVEL_WARN, (msg))
```

```c
/* include/ac_types.h */
#include <stdint.h>
#if defined(__linux__)
#define AC_RPC_SOCKET_PATH "/run/acd/rpc.sock"
#else
#define AC_RPC_SOCKET_PATH "/tmp/acd-rpc.sock"
#endif

typedef struct ac_session ac_session_t;
typedef enum { AC_OK = 0, AC_ERR_AUTH = -1, AC_ERR_RPC = -2, AC_ERR_BUFFER = -3 } ac_status_t;
typedef struct {
  uint8_t code;
  uint8_t identifier;
  uint16_t length;
  uint8_t authenticator[16];
  uint8_t attributes[256];
  size_t attributes_len;
} radius_packet_t;
```

#### 3.4.2 fake protobuf-c 生成头

`third_party/protobuf-c/protobuf-c.h` 只提供最小运行时形状：

```c
#ifndef PROTOBUF_C_H
#define PROTOBUF_C_H
#include <stddef.h>
#include <stdint.h>
#ifdef __cplusplus
#define PROTOBUF_C__BEGIN_DECLS extern "C" {
#define PROTOBUF_C__END_DECLS }
#else
#define PROTOBUF_C__BEGIN_DECLS
#define PROTOBUF_C__END_DECLS
#endif
#define PROTOBUF_C_VERSION_NUMBER 1005000
typedef struct ProtobufCMessage ProtobufCMessage;
typedef struct ProtobufCMessageDescriptor ProtobufCMessageDescriptor;
typedef struct ProtobufCAllocator ProtobufCAllocator;
struct ProtobufCMessage {
  const ProtobufCMessageDescriptor *descriptor;
  unsigned n_unknown_fields;
  void *unknown_fields;
};
#define PROTOBUF_C_MESSAGE_INIT(descriptor) { (descriptor), 0, NULL }
size_t protobuf_c_message_get_packed_size(const ProtobufCMessage *message);
size_t protobuf_c_message_pack(const ProtobufCMessage *message, uint8_t *out);
ProtobufCMessage *protobuf_c_message_unpack(const ProtobufCMessageDescriptor *descriptor,
                                            ProtobufCAllocator *allocator,
                                            size_t len, const uint8_t *data);
#endif
```

`proto/auth.pb-c.h` 复现 protobuf-c 的命名、`__INIT`、descriptor、`unpack/pack/get_packed_size` 形态：

```c
#include "protobuf-c/protobuf-c.h"
PROTOBUF_C__BEGIN_DECLS

typedef struct Auth__Stage1Request Auth__Stage1Request;
typedef struct Auth__RpcRequest Auth__RpcRequest;
typedef struct Auth__RadiusReply Auth__RadiusReply;

struct Auth__Stage1Request {
  ProtobufCMessage base;
  char *username;
  char *password;
  uint32_t client_id;
};
struct Auth__RpcRequest {
  ProtobufCMessage base;
  uint32_t session_id;
  uint32_t stage;
  uint32_t challenge_id;
  char *response;
  Auth__Stage1Request *stage1;
};
struct Auth__RadiusReply {
  ProtobufCMessage base;
  uint32_t session_id;
  int32_t result;
  uint32_t radius_id;
  char *reply_message;
};
#define AUTH__STAGE1_REQUEST__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__stage1_request__descriptor), NULL, NULL, 0 }
#define AUTH__RPC_REQUEST__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__rpc_request__descriptor), 0, 0, 0, NULL, NULL }
#define AUTH__RADIUS_REPLY__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&auth__radius_reply__descriptor), 0, 0, 0, NULL }

extern const ProtobufCMessageDescriptor auth__stage1_request__descriptor;
extern const ProtobufCMessageDescriptor auth__rpc_request__descriptor;
extern const ProtobufCMessageDescriptor auth__radius_reply__descriptor;
Auth__Stage1Request *auth__stage1_request__unpack(ProtobufCAllocator *allocator,
                                                   size_t len, const uint8_t *data);
size_t auth__stage1_request__get_packed_size(const Auth__Stage1Request *message);
size_t auth__stage1_request__pack(const Auth__Stage1Request *message, uint8_t *out);

PROTOBUF_C__END_DECLS
```

#### 3.4.3 fake libuv 头与事件循环

`third_party/libuv/include/uv.h` 只保留被用到的类型、回调和函数；真实 libuv 可以用同样 API 替换。

```c
#include <stddef.h>
#include <stdint.h>
#include <sys/types.h>

typedef struct uv_loop_s uv_loop_t;
typedef struct uv_stream_s uv_stream_t;
typedef struct uv_pipe_s uv_pipe_t;
typedef struct uv_handle_s uv_handle_t;
typedef struct uv_connect_s uv_connect_t;
typedef struct uv_write_s uv_write_t;
typedef struct uv_timer_s uv_timer_t;
typedef struct uv_buf_t { char *base; size_t len; } uv_buf_t;

typedef enum { UV_RUN_DEFAULT = 0, UV_RUN_ONCE, UV_RUN_NOWAIT } uv_run_mode;
typedef void (*uv_connect_cb)(uv_connect_t *req, int status);
typedef void (*uv_read_cb)(uv_stream_t *stream, ssize_t nread, const uv_buf_t *buf);
typedef void (*uv_write_cb)(uv_write_t *req, int status);
typedef void (*uv_connection_cb)(uv_stream_t *server, int status);
typedef void (*uv_alloc_cb)(uv_handle_t *handle, size_t suggested, uv_buf_t *buf);
typedef void (*uv_timer_cb)(uv_timer_t *timer);

uv_loop_t *uv_default_loop(void);
int uv_pipe_init(uv_loop_t *loop, uv_pipe_t *handle, int ipc);
int uv_pipe_bind(uv_pipe_t *handle, const char *name);
int uv_pipe_connect(uv_connect_t *req, uv_pipe_t *handle, const char *name, uv_connect_cb cb);
int uv_listen(uv_stream_t *stream, int backlog, uv_connection_cb cb);
int uv_read_start(uv_stream_t *stream, uv_alloc_cb alloc_cb, uv_read_cb read_cb);
int uv_write(uv_write_t *req, uv_stream_t *handle, const uv_buf_t bufs[],
             unsigned int nbufs, uv_write_cb cb);
uv_buf_t uv_buf_init(char *base, unsigned int len);
int uv_timer_init(uv_loop_t *loop, uv_timer_t *handle);
int uv_timer_start(uv_timer_t *handle, uv_timer_cb cb, uint64_t timeout, uint64_t repeat);
int uv_run(uv_loop_t *loop, uv_run_mode mode);
void uv_stop(uv_loop_t *loop);
const char *uv_strerror(int err);
```

```c
/* src/main/main.c */
#include "uv.h"
#include "ac/session.h"
#include "rpc/rpc.h"
#include "proto/auth.pb-c.h"
#include "ac_log.h"

static void on_heartbeat(uv_timer_t *timer) {
  ac_log_write(AC_LOG_LEVEL_INFO, "heartbeat");
}

int main(void) {
  uv_loop_t *loop = uv_default_loop();
  uv_timer_t timer;
  ac_session_t session;
  uv_timer_init(loop, &timer);
  uv_timer_start(&timer, on_heartbeat, 5000, 5000);
  if (rpc_server_init(loop, AC_RPC_SOCKET_PATH) != AC_OK) return 1;
  ac_session_init(&session, loop, NULL, AUTH_HANDLER_RPC);
  ac_session_set_handler(&session, auth_select_handler(AUTH_HANDLER_RPC));
  uv_run(loop, UV_RUN_DEFAULT);
  return 0;
}
```

#### 3.4.4 unixsocket、RPC 与两阶段认证

```c
/* src/auth/auth_stage1.c */
#include "auth.h"
#include "auth_policy.h"
#include "rpc/rpc.h"
#include "ac_log.h"

static void auth_stage1_rpc_done(ac_status_t status, Auth__RadiusReply *reply, void *userdata);

#if 0
static int dead_legacy_auth(void) { return 0; }
#endif

static auth_stage1_result_t auth_stage1_local(ac_session_t *session, const char *username,
                                              const char *password, auth_stage1_reply_t *reply) {
  if (!auth_policy_check_password(username, password)) return AUTH_STAGE1_REJECT;
  reply->result = AUTH_STAGE1_OK;
  return AUTH_STAGE1_OK;
}

static auth_stage1_result_t auth_stage1_remote(ac_session_t *session, const char *username,
                                               const char *password, auth_stage1_reply_t *reply) {
  Auth__Stage1Request req = AUTH__STAGE1_REQUEST__INIT;
  Auth__RpcRequest rpc = AUTH__RPC_REQUEST__INIT;
  req.username = (char *)username;
  req.password = (char *)password;
  rpc.session_id = session->id;
  rpc.stage = 1;
  rpc.stage1 = &req;
  if (rpc_client_call(session->loop, &rpc, auth_stage1_rpc_done, session) != AC_OK)
    return AUTH_STAGE1_REJECT;
  return AUTH_STAGE1_CHALLENGE;
}

static const auth_ops_t auth_ops[] = {
  { auth_stage1_local, auth_stage2_handle, AUTH_HANDLER_LOCAL, "local" },
  { auth_stage1_remote, auth_stage2_handle, AUTH_HANDLER_RPC, "rpc" },
};

auth_handler_fn auth_select_handler(auth_mode_t mode) {
  return auth_ops[mode].stage1;
}

auth_stage1_result_t auth_stage1_handle(ac_session_t *session, const char *username,
                                        const char *password, auth_stage1_reply_t *reply) {
  if (!session || !username || !password) return AUTH_STAGE1_REJECT;
  AC_LOG_WARN("auth timeout");
  return auth_select_handler(session->mode)(session, username, password, reply);
}

const char *auth_local_name(void) {
  return AC_STR(AC_CAT(auth_, local));
}
```

为便于对照查询集，关键类型/会话声明如下（节选；`auth_stage1_rpc_done` 是前向声明，`rpc_on_write`、`rpc_on_connection` 等回调实现略）：

```c
/* src/auth/auth.h（节选） */
typedef enum { AUTH_HANDLER_LOCAL, AUTH_HANDLER_RPC } auth_mode_t;
typedef auth_stage1_result_t (*auth_handler_fn)(ac_session_t *, const char *,
                                                const char *, auth_stage1_reply_t *);
typedef struct auth_ops {
  auth_handler_fn stage1;
  auth_handler_fn stage2;
  auth_mode_t mode;
  const char *name;
} auth_ops_t;
auth_handler_fn auth_select_handler(auth_mode_t mode);
auth_stage1_result_t auth_stage1_handle(ac_session_t *session, const char *username,
                                        const char *password, auth_stage1_reply_t *reply);
auth_stage1_result_t auth_stage2_handle(ac_session_t *session, uint32_t challenge_id,
                                        const char *response, auth_stage1_reply_t *reply);

/* src/rpc/rpc.h（节选） */
#include "uv.h"
#include "auth.pb-c.h"
#include "ac_types.h"
typedef void (*rpc_done_cb)(ac_status_t status, Auth__RadiusReply *reply, void *userdata);
int rpc_client_call(uv_loop_t *loop, const Auth__RpcRequest *request,
                    rpc_done_cb cb, void *userdata);
int rpc_server_init(uv_loop_t *loop, const char *socket_path);
int rpc_send_frame(uv_stream_t *handle, const ProtobufCMessage *message);
int rpc_read_frame(const uint8_t *data, size_t len, Auth__RpcRequest *out);

/* src/ac/session.h（节选） */
#include "uv.h"
#include "auth/auth.h"
struct ac_session {
  uv_loop_t *loop;
  uv_pipe_t *pipe;
  uint32_t id;
  auth_mode_t mode;
  auth_handler_fn handler;
  void *userdata;
};
void ac_session_init(ac_session_t *session, uv_loop_t *loop, uv_pipe_t *pipe, auth_mode_t mode);
void ac_session_set_handler(ac_session_t *session, auth_handler_fn handler);
auth_stage1_result_t ac_session_dispatch(ac_session_t *session, const Auth__Stage1Request *req);

/* src/ac/session.c（节选） */
void ac_session_init(ac_session_t *session, uv_loop_t *loop, uv_pipe_t *pipe, auth_mode_t mode) {
  session->loop = loop;
  session->pipe = pipe;
  session->mode = mode;
  session->handler = auth_select_handler(mode);
}
auth_stage1_result_t ac_session_dispatch(ac_session_t *session, const Auth__Stage1Request *req) {
  auth_stage1_reply_t reply;
  if (!session || !req || !session->handler) return AUTH_STAGE1_REJECT;
  memset(&reply, 0, sizeof reply);
  return session->handler(session, req->username, req->password, &reply);
}
```

其余关键文件（节选）：

```c
/* src/auth/auth_policy.c */
#include "auth_policy.h"
#include "ac_log.h"
#include <linux/if_ether.h>
#include <string.h>
#define AC_MAC_ADDR_LEN ETH_ALEN

int auth_policy_check_password(const char *username, const char *password) {
  return username && password && strlen(username) < AC_MAX_USERNAME_LEN;
}

/* src/rpc/rpc_client.c */
#include "rpc.h"
int rpc_client_call(uv_loop_t *loop, const Auth__RpcRequest *request,
                    rpc_done_cb cb, void *userdata) {
  uv_pipe_t *pipe = calloc(1, sizeof *pipe);
  uv_connect_t *connect = calloc(1, sizeof *connect);
  if (!pipe || !connect) return AC_ERR_BUFFER;
  uv_pipe_init(loop, pipe, 0);
  uv_pipe_connect(connect, pipe, AC_RPC_SOCKET_PATH, rpc_client_on_connect);
  return AC_OK;
}

/* src/radius/radius.h */
#include "auth.pb-c.h"
int radius_packet_init(radius_packet_t *pkt, uint8_t code, uint8_t id);
int radius_packet_add_string(radius_packet_t *pkt, uint8_t type, const char *value);
int radius_build_access_accept(radius_packet_t *pkt, const Auth__RadiusReply *reply);

/* src/radius/radius_packet.c */
#include "radius.h"
#include <arpa/inet.h>
#include <string.h>
int radius_packet_add_string(radius_packet_t *pkt, uint8_t type, const char *value) {
  size_t len = AC_MIN(strlen(value), AC_MAX_ATTR_LEN);
  return radius_packet_add_attr(pkt, type, value, len);
}
int radius_build_access_accept(radius_packet_t *pkt, const Auth__RadiusReply *reply) {
  if (radius_packet_init(pkt, 2, (uint8_t)reply->radius_id) != AC_OK) return AC_ERR_BUFFER;
  return radius_packet_add_string(pkt, 18, reply->reply_message);
}
```

```c
/* src/rpc/rpc_frame.c：长度前缀 + ProtobufCMessage */
int rpc_send_frame(uv_stream_t *handle, const ProtobufCMessage *message) {
  size_t body = protobuf_c_message_get_packed_size(message);
  if (body > 65535) return AC_ERR_BUFFER;
  uint8_t *wire = malloc(sizeof(rpc_frame_header_t) + body);
  if (!wire) return AC_ERR_BUFFER;
  rpc_frame_header_t header = { .magic = RPC_FRAME_MAGIC, .length = (uint32_t)body };
  memcpy(wire, &header, sizeof header);
  protobuf_c_message_pack(message, wire + sizeof header);
  uv_buf_t buf = uv_buf_init((char *)wire, (unsigned)(sizeof header + body));
  uv_write_t *req = calloc(1, sizeof *req);
  return uv_write(req, handle, &buf, 1, rpc_on_write) == 0 ? AC_OK : AC_ERR_RPC;
}
```

```c
/* src/rpc/rpc_server.c：B 进程收到 RPC 后做 stage2 + RADIUS 应答 */
static int rpc_dispatch_request(ac_session_t *session, const Auth__RpcRequest *req,
                                Auth__RadiusReply *reply) {
  auth_stage1_reply_t stage2;
  radius_packet_t packet;
  if (auth_stage2_handle(session, req->challenge_id, req->response, &stage2) != AUTH_STAGE1_OK)
    return AC_ERR_AUTH;
  radius_packet_init(&packet, 2, (uint8_t)req->session_id);
  if (radius_build_access_accept(&packet, reply) != AC_OK) return AC_ERR_AUTH;
  return rpc_send_frame(session->pipe, (const ProtobufCMessage *)reply);
}

int rpc_server_init(uv_loop_t *loop, const char *socket_path) {
  rpc_server_pipe = calloc(1, sizeof *rpc_server_pipe);
  if (!rpc_server_pipe) return AC_ERR_BUFFER;
  uv_pipe_init(loop, rpc_server_pipe, 0);
  if (uv_pipe_bind(rpc_server_pipe, socket_path) != 0) return AC_ERR_RPC;
  if (uv_listen((uv_stream_t *)rpc_server_pipe, 16, rpc_on_connection) != 0) return AC_ERR_RPC;
  return AC_OK;
}
```

```c
/* src/radius/radius_attrs.c：function pointer 表 */
typedef int (*radius_attr_writer_fn)(radius_packet_t *, uint8_t, const void *, size_t);
typedef struct { uint8_t type; radius_attr_writer_fn write; } radius_attr_codec_t;

static int radius_write_string(radius_packet_t *pkt, uint8_t type, const void *data, size_t len) {
  return radius_packet_add_string(pkt, type, (const char *)data);
}
static int radius_write_uint32(radius_packet_t *pkt, uint8_t type, const void *data, size_t len) {
  return radius_packet_add_uint32(pkt, type, *(const uint32_t *)data);
}

static const radius_attr_codec_t radius_writers[] = {
  { 1, radius_write_string },
  { 18, radius_write_string },
  { 8, radius_write_uint32 },
};

int radius_attr_codec_count(void) {
  return (int)AC_ARRAY_SIZE(radius_writers);
}
```

- **unixsocket**：`uv_pipe_bind`/`uv_pipe_connect` 在 Unix 上使用 Unix domain socket 路径（`AC_RPC_SOCKET_PATH`）；无需真实运行即可完成符号/类型验收。
- **两阶段认证**：A 进程 `auth_stage1_remote` 构造 `Auth__RpcRequest` → `rpc_client_call`；B 进程 `rpc_dispatch_request` 调 `auth_stage2_handle` → `radius_build_access_accept` → `rpc_send_frame`。
- **function pointer**：`auth_ops_t` 的 `stage1`/`stage2`、`rpc_done_cb`、`radius_attr_writer_fn` 三组；`session->handler` 是间接调用，作为负例。
- **跨目录 include**：`auth_stage1.c` 通过 `-I$(ROOT)/src` include `"rpc/rpc.h"`；`rpc.h` 通过 `-I$(ROOT)/proto` include `"auth.pb-c.h"`；`main.c` 通过 `-I$(ROOT)` include `"proto/auth.pb-c.h"`；`proto/auth.pb-c.h` 通过 `-isystem $(ROOT)/third_party` include `"protobuf-c/protobuf-c.h"`。
- **Linux UAPI**：`auth_policy.c` include `<linux/if_ether.h>`；`radius_packet.c` include `<arpa/inet.h>`；同时验证 glibc 与 UAPI。

### 3.5 验收查询集

**Schema**：每条查询用“文件 + anchor + occurrence”定位，不使用行号，避免行号漂移。`method` 映射到 LSP 方法；`include` 是内部 include 图断言（不依赖 `textDocument/definition` 是否支持 include 路径）。`expected` 使用 repo-relative path、symbol、type 或 expansion。

```json
{
  "id": "S-001",
  "file": "src/rpc/rpc_server.c",
  "anchor": "auth_stage2_handle(",
  "occurrence": 1,
  "method": "definition",
  "tier": "definition",
  "expected": { "path": "src/auth/auth_stage2.c", "symbol": "auth_stage2_handle", "kind": "function" }
}
```

共 **50 条**：definition/implementation/declaration 16 条、typeDefinition 8 条、hover 7 条、macro hover 9 条、include 8 条、负例 2 条。负例不参与 top-1 命中率分母。

#### 3.5.1 definition / implementation / declaration

| ID | 文件 + anchor | method | 期望 |
|---|---|---|---|
| S-001 | `src/rpc/rpc_server.c`：`auth_stage2_handle(` | definition | `src/auth/auth_stage2.c` |
| S-002 | `src/rpc/rpc_server.c`：`radius_build_access_accept(` | definition | `src/radius/radius_packet.c` |
| S-003 | `src/main/main.c`：`rpc_server_init(` | definition | `src/rpc/rpc_server.c` |
| S-004 | `src/ac/session.c`：`auth_select_handler(` | definition | `src/auth/auth_stage1.c` |
| S-005 | `src/rpc/rpc_server.c`：`rpc_send_frame(` | definition | `src/rpc/rpc_frame.c` |
| S-006 | `src/auth/auth_stage1.c`：`rpc_client_call(` | definition | `src/rpc/rpc_client.c` |
| S-007 | `src/auth/auth_stage1.c`：`auth_policy_check_password(` | definition | `src/auth/auth_policy.c` |
| S-008 | `src/main/main.c`：`ac_session_init(` | definition | `src/ac/session.c` |
| S-009 | `src/rpc/rpc_server.c`：`rpc_dispatch_request(` | definition | `src/rpc/rpc_server.c` |
| S-010 | `src/main/main.c`：`ac_session_set_handler(` | definition | `src/ac/session.c` |
| S-011 | `src/rpc/rpc.h`：`rpc_send_frame(` | implementation | `src/rpc/rpc_frame.c` |
| S-012 | `src/auth/auth.h`：`auth_stage1_handle(` | implementation | `src/auth/auth_stage1.c` |
| S-013 | `src/radius/radius.h`：`radius_build_access_accept(` | implementation | `src/radius/radius_packet.c` |
| S-014 | `src/ac/session.h`：`ac_session_dispatch(` | implementation | `src/ac/session.c` |
| S-015 | `src/rpc/rpc_frame.c`：`rpc_send_frame(` | declaration | `src/rpc/rpc.h` |
| S-016 | `src/auth/auth_stage1.c`：`auth_stage1_handle(` | declaration | `src/auth/auth.h` |

#### 3.5.2 typeDefinition

| ID | 文件 + anchor | 期望 |
|---|---|---|
| T-001 | `src/radius/radius_packet.c`：`radius_packet_t *pkt` | `include/ac_types.h` |
| T-002 | `src/rpc/rpc_server.c`：`const Auth__RpcRequest *req` | `proto/auth.pb-c.h` |
| T-003 | `src/radius/radius_packet.c`：`const Auth__RadiusReply *reply` | `proto/auth.pb-c.h` |
| T-004 | `src/auth/auth_stage1.c`：`auth_ops_t` | `src/auth/auth.h` |
| T-005 | `src/rpc/rpc.h`：`rpc_done_cb` | `src/rpc/rpc.h` |
| T-006 | `src/rpc/rpc_frame.c`：`const ProtobufCMessage *message` | `third_party/protobuf-c/protobuf-c.h` |
| T-007 | `src/rpc/rpc_client.c`：`uv_pipe_t *pipe` | `third_party/libuv/include/uv.h` |
| T-008 | `src/ac/session.h`：`struct ac_session` | `src/ac/session.h` |

#### 3.5.3 hover（类型/签名）

| ID | 文件 + anchor | 期望 |
|---|---|---|
| H-001 | `src/auth/auth_stage1.c`：`auth_stage1_handle(ac_session_t *session` | `ac_session_t *` |
| H-002 | `src/auth/auth_stage1.c`：`auth_stage1_handle` 签名中的 `auth_stage1_reply_t *reply` | `auth_stage1_reply_t *` |
| H-003 | `src/ac/session.h`：`auth_handler_fn handler;` | `auth_handler_fn` |
| H-004 | `src/radius/radius_packet.c`：`radius_packet_add_string(radius_packet_t *pkt` | `radius_packet_t *` |
| H-005 | `src/auth/auth_stage1.c`：`Auth__RpcRequest rpc = ...` | `Auth__RpcRequest` |
| H-006 | `src/auth/auth.h`：`typedef auth_stage1_result_t (*auth_handler_fn)` | `auth_handler_fn` 的完整函数指针签名 |
| H-007 | `src/rpc/rpc_frame.c`：`rpc_send_frame(uv_stream_t *handle` | `int rpc_send_frame(uv_stream_t *, const ProtobufCMessage *)` |

#### 3.5.4 macro expansion（默认 hover 的 `Expands to:`）

| ID | 文件 + anchor | 期望 expansion |
|---|---|---|
| M-001 | `src/auth/auth_policy.c`：`AC_MAX_USERNAME_LEN` | `64` |
| M-002 | `src/radius/radius_packet.c`：`AC_MIN(len, AC_MAX_ATTR_LEN)` | `(((len) < (253)) ? (len) : (253))` |
| M-003 | `src/auth/auth_stage1.c`：`AC_STR(AC_VERSION)` | `"1.0"` |
| M-004 | `src/auth/auth_stage1.c`：`AC_CAT(auth_, local)` | `auth_local` |
| M-005 | `src/auth/auth_stage1.c`：`AC_STR(AC_CAT(auth_, local))` | `"auth_local"` |
| M-006 | `src/radius/radius_attrs.c`：`AC_ARRAY_SIZE(radius_writers)` | `(sizeof(radius_writers) / sizeof((radius_writers)[0]))` |
| M-007 | `src/auth/auth_stage1.c`：`AC_LOG_WARN("auth timeout")` | `ac_log_write(AC_LOG_LEVEL_WARN, ("auth timeout"))` |
| M-008 | `src/rpc/rpc_client.c`：`AC_RPC_SOCKET_PATH` | `"/run/acd/rpc.sock"` |
| M-009 | `proto/auth.pb-c.h`：`PROTOBUF_C_MESSAGE_INIT (&auth__stage1_request__descriptor)` | `{ &auth__stage1_request__descriptor, 0, NULL }` |

#### 3.5.5 include

| ID | 文件 + anchor | 期望 |
|---|---|---|
| I-001 | `src/auth/auth_stage1.c`：`#include "rpc/rpc.h"` | `src/rpc/rpc.h` |
| I-002 | `src/auth/auth_stage1.c`：`#include "auth.h"` | `src/auth/auth.h` |
| I-003 | `src/rpc/rpc.h`：`#include "auth.pb-c.h"` | `proto/auth.pb-c.h` |
| I-004 | `src/rpc/rpc.h`：`#include "uv.h"` | `third_party/libuv/include/uv.h` |
| I-005 | `proto/auth.pb-c.h`：`#include "protobuf-c/protobuf-c.h"` | `third_party/protobuf-c/protobuf-c.h` |
| I-006 | `src/auth/auth_policy.c`：`#include <linux/if_ether.h>` | sysroot 中的 Linux UAPI 头 |
| I-007 | `src/radius/radius_packet.c`：`#include <arpa/inet.h>` | sysroot 中的 glibc 头 |
| I-008 | `src/main/main.c`：`#include "proto/auth.pb-c.h"` | `proto/auth.pb-c.h` |

#### 3.5.6 负例/guard

| ID | 文件 + anchor | method | 期望 |
|---|---|---|---|
| N-001 | `src/auth/auth_stage1.c`：`dead_legacy_auth`（`#if 0`） | hover | 不得作为 active 定义；返回 `inactive` guard 或 `unknown` |
| N-002 | `src/ac/session.c`：`session->handler(session` | implementation | 不得假装唯一目标；返回候选集 `{auth_stage1_local, auth_stage1_remote}` 或 `ambiguous/unknown` |

### 3.6 Makefile 验收断言

| 断言 | 期望 |
|---|---|
| 递归发现 | 根 Makefile 的 `SUBDIRS` 展开后能发现 5 个子目录：`src/auth`、`src/rpc`、`src/radius`、`src/ac`、`src/main`；根不产生对象编译规则 |
| 公共 `.mk` include | 子目录能解析 `include $(ROOT)/common.mk`，再跟随 `config/linux.mk` 与 `config/vendor.mk`；include 深度在 `MaxIncludeDepth` 内 |
| `src/auth/auth_stage1.c` | 具备 base defines + `AC_AUTH_STAGE2`；**没有** `AC_RADIUS_V2`/`AC_DAEMON`；项目 include roots 齐全；`-std=gnu99` 被提取 |
| `src/radius/radius_packet.c` | 具备 base defines + `AC_RADIUS_V2`；**没有** `AC_AUTH_STAGE2`/`AC_DAEMON` |
| `src/main/main.c` | 具备 base defines + `AC_DAEMON`；**没有** `AC_AUTH_STAGE2`/`AC_RADIUS_V2` |
| `-isystem` | `third_party` 与 `third_party/libuv/include` 被标为 system include；项目 `include`/`src`/`proto` 是普通 `-I` |
| Unknown variable | `AC_VENDOR_PROFILE` 未赋值时，`AC_VENDOR_NETWORK` 与 `AC_VENDOR_DEFAULT` 都收，至少一条 `CaveatUnknownCond`/`ConfidenceCondition`；不得静默只选一支 |
| 非语义 flags | `-O2`、`-g`、`-fPIC` 不进入 `ExtractedFlags`，不作为失败条件 |

### 3.7 合成工程验收方式

- **建议入口**：新增环境变量门控的 corpus 测试（例如 `LWCLANGD_CORPUS=1 go test ./... -run CorpusSynth`），读取 `tests/queries.json`，统一从 LSP 或内部分析层执行；这是实施阶段的工作，不在本文件落地。
- **默认 hover**：使用简洁签名/类型和 `Expands to:`；Debug evidence 用 `[hover] debug = true` 单独测，不混入主基线。
- **门禁**：50 条全部按期望行为通过（含 2 条负例）；任何 anchor 找不到、查询超时、panic 或返回错误实体都算失败。首次落地时固定 `queries.json` 与 source hash。

---

## 4. 测量方法与指标

### 4.1 真值标注

- **合成工程**：查询集就是真值。由作者写期望，reviewer 对照源码/宏定义/头文件逐条复核；负例必须写清“可接受结果”。
- **公开语料**：每个语料先选 30–50 条查询，按 definition/implementation、include、hover、macro、guard/unknown 分层；不要只挑容易的。
  - 两条独立人工标注；冲突由第三人裁决并记录理由。
  - 可用 clangd、`gcc -E -H`/`clang -H` 作为离线参考，但不把工具输出直接当唯一真值；尤其 `#if` 涉及 target/profile 时要记录假设。
  - 用 anchor + occurrence 固定查询位置，不用行号；标注结果记录 path、symbol、kind、type/expansion、target profile、corpus commit。
  - 负例来自源码语义（`#if 0`、function pointer 间接调用、缺失 include），不是从 lwclangd 的输出反推。
- 每条公开语料查询保存为 JSON；变更语料 ref 或 target profile 时，必须重新标注或明确标记不可比。

### 4.2 指标定义

| 指标 | 计算 |
|---|---|
| top-1 definition 命中率 | `命中的 definition/implementation/declaration 查询数 / 计分查询数`；只算 expected 有唯一实体的查询；负例不计入分母 |
| top-k（k=3/5） | 前 k 个结果中出现期望实体即命中；用于观察排序问题 vs 完全找不到 |
| include 解析率 | `解析到期望 target 的 include 指令数 / include 查询数`；分开报告 project / glibc / Linux UAPI，未解析也算 miss |
| hover 类型正确率 | `类型/签名规范化后匹配的 hover 查询数 / 计分 hover 查询数`；忽略空格、参数名、`struct` 与 typedef 等价写法；function pointer 用完整签名比较 |
| macro 展开正确率 | `token 序列与期望 expansion 相等的查询数 / 计分 macro 查询数`；忽略空白/注释；variadic 不在本指标内；命中 cap/Unknown 另计 |
| unknown 率 | `返回 unknown/ambiguous 的查询数 / 查询总数`；按 tier 分开；unknown 不计入命中 |
| 错误负声明率 | `期望存在但返回 unknown/not found 的查询数 / 查询总数`；与 unknown 率分开报告 |
| 错误命中/假阳性 | 负例返回 active 实体、或返回错误实体；负例必须报告，目标为 0 假阳性（在定义的负例范围内） |
| parse failure 率 | `解析失败文件数 / 选中文件数`；作为诊断指标，不直接作为语义命中率 |
| 冷索引/查询耗时 | 只记录 p50/p95/冷索引时间；Phase 3 性能专项后置， correctness job 不做硬时间断言 |

**归一化**：实体用 `(repo-relative path, symbol, kind)`；宏用 token 序列；hover 签名忽略空白与参数名。路径比较统一 slash；Windows 盘符/大小写按项目 URI 规则归一。

### 4.3 基线文件

建议保存 `testdata/corpus/baseline-v1.json`，schema 至少包含：

```json
{
  "schema": "lwclangd-corpus-baseline/v1",
  "corpus_version": "p3-2026-12-24",
  "tool_commit": "<git sha>",
  "go_version": "<go version>",
  "os": "linux/amd64",
  "target_profile": "linux-x86_64-glibc",
  "grammar_version": "<blob sha>",
  "extractor_schema": "<version>",
  "manifest_hash": "<sha256>",
  "results": {
    "synthetic": { "definition_top1": { "hits": 0, "total": 16 } },
    "libopencm3": { "definition_top1": { "hits": 0, "total": 0 } },
    "hostapd": { "definition_top1": { "hits": 0, "total": 0 } }
  },
  "caveats": []
}
```

**版本键**：corpus commit/tarball sha256、tool commit、grammar blob SHA、extractor/schema 版本、manifest hash、target profile。任一变化都不可直接比较；必须生成新 baseline。

### 4.4 CI 稳定策略

- **固定 ref**：只用 tag/commit/tarball sha256；不在 CI 里取 `master`；不使用“最新 release”。
- **只取子集**：PR 跑合成工程 + 每个公开语料 100–200 个选定文件；nightly 跑全量选定语料。STM32CubeF4 只跑 CMSIS/HAL/一个工程；RT-Thread 不跑。
- **skip 大文件**：PR 跳过 > 1 MiB 或 > 20,000 行的单文件；nightly 可以单独列出并运行，但不默认进入 correctness 门槛。跳过清单必须输出。
- **不跑 make/编译器**：corpus job 只做下载、索引、LSP 查询；不执行 `make`、不调用外部编译器。标注阶段的 `gcc -E` 是离线工具，不在 CI 运行时依赖里。
- **确定性**：文件遍历排序；anchor 定位；语义结果归一化；`go test -count=1`；不使用 map 迭代顺序相关的输出；不把墙钟时间写进断言。
- **Windows 主机**：Linux job 跑完整基线；Windows job 至少跑合成工程和 hostapd/libuv 小型 parity 子集，验证 `__linux__`、UAPI、glibc 与 target semantics 一致。Windows 上不要求运行 C 编译器或真实产品。
- **缓存**：下载物放在 CI cache/artifact，key 由 manifest hash 决定；每次使用前校验 sha256 与文件数；缓存 miss 时重新获取。测试运行时无网络。
- **失败语义**：本地开发缺少语料可以 `t.Skip` 并打印原因；CI 的 corpus job 必须 fail，不允许静默 skip。任何 checksum/sha256 错误 fail-closed。
- **基线更新**：显式环境变量/独立 job 才可写 baseline；PR 只能读取并比较；更新 baseline 必须 review，并记录语料 ref/工具 commit。

### 4.5 建议门禁

- **Phase 3 首轮**：先产出 `baseline-v1.json`，不预设公开语料的绝对命中率；合成工程 50/50 行为必须全部符合期望。
- **合入门禁**：合成工程全绿；公开语料任何 top-1/include/hover/macro 指标下降超过 2 个百分点即失败；unknown/错误负声明/假阳性不得增加；不得新增 panic、超时、协议错误。
- **Nightly**：全量报告，阈值可放宽到 5 个百分点；与基线差异必须列出新增/消失的失败项。
- **Release**：`baseline-v1` 与当前工具 commit 绑定；如果目标 profile、grammar 或语料 ref 变化，重新生成 baseline；没有新 baseline 不允许把旧数字当验收结论。

---

## 5. 获取与维护

### 5.1 下载体积与 CI 成本

| 语料 | 下载/解压形态 | 体积 | 文件数 | CI 结论 |
|---|---|---|---|---|
| `synth-ac` | 随仓库 | < 1 MB | 约 30 | 可进 PR |
| `libopencm3` | GitHub tarball | 829 KB（解压约 5.37 MB） | 1,106 | 可进 PR/nightly |
| `hostapd` | w1.fi tarball | 3.0 MB；C/H 13.75 MB | 685 | 可进 PR 子集/nightly 全量 |
| `libuv` | GitHub tarball | 1.4 MB（blobs 4.7 MB） | 483 | 可进 PR/nightly |
| `STM32CubeF4` | sparse clone + 2 submodules | 全树 648.6 MB；小样本约 11 MB | 全树 29,008 blobs；小样本约 110 | 只跑小样本 |
| `FreeRADIUS` | tarball 或 sparse | checkout 23.36 MB；repo history 185 MB | 342 C/H | 只取小样本 |
| `OpenLDAP` | tarball 或 sparse | checkout 28.31 MB；repo 57 MB | 718 C/H | 只取小样本 |
| `FreeRTOS-Kernel` | tarball 或 sparse | checkout 20.86 MB；repo 128 MB | 655 C/H | 只取一个 port |
| `RT-Thread` | 不下载 | repo 约 1.0 GB | 全树未统计 | 不纳入 |

### 5.2 获取命令（建议）

**hostapd**（需要固定 `.config`；tarball 本身没有）：

```sh
curl -fsSL -o hostapd-2.12.2.tar.gz https://w1.fi/releases/hostapd-2.12.2.tar.gz
echo "f5288647328d761c618929a5b3f012ab534bbaaff597975f4f53332126e31f44  hostapd-2.12.2.tar.gz" | sha256sum -c -
tar -xzf hostapd-2.12.2.tar.gz
cp hostapd-2.12.2/hostapd/defconfig hostapd-2.12.2/hostapd/.config
```

建议把复制的 `.config` 也记入 manifest（sha256）；如果团队想要更小的配置，固定一份 `corpus.config`，不要用未固定的默认值。

**libuv**：

```sh
curl -fsSL -o libuv-v1.53.0.tar.gz \
  https://github.com/libuv/libuv/archive/refs/tags/v1.53.0.tar.gz
echo "279f3f67a24bb9921fe999ca6cd5e332fade8d515873ef9ba054b70e70a31d9e  libuv-v1.53.0.tar.gz" | sha256sum -c -
tar -xzf libuv-v1.53.0.tar.gz
```

**libopencm3**：

```sh
curl -fsSL -o libopencm3-v0.8.0.tar.gz \
  https://github.com/libopencm3/libopencm3/archive/refs/tags/v0.8.0.tar.gz
echo "0acbc805d2c1450591412a109290cec2b3fb7c302a57ade34f2247d632c405a3  libopencm3-v0.8.0.tar.gz" | sha256sum -c -
tar -xzf libopencm3-v0.8.0.tar.gz
```

**STM32CubeF4**（推荐：sparse partial clone；不下载全树；只初始化两个子模块）：

```sh
git clone --depth=1 --filter=blob:none --sparse --branch v1.29.0 \
  https://github.com/STMicroelectronics/STM32CubeF4.git STM32CubeF4
cd STM32CubeF4
git sparse-checkout set \
  Drivers/CMSIS/Core Drivers/CMSIS/Include \
  Drivers/CMSIS/Device/ST/STM32F4xx Drivers/STM32F4xx_HAL_Driver \
  Projects/STM32F4-Discovery/Examples/GPIO/GPIO_EXTI
git submodule update --init --depth 1 \
  Drivers/CMSIS/Device/ST/STM32F4xx Drivers/STM32F4xx_HAL_Driver
```

命令中的子模块目录同时写进 sparse-checkout；如果 CI 的 Git 版本不支持 `--filter`，退化为只下载两个子模块的 tarball 并手工拼目录，不要 `--recurse-submodules` 拉全部 56 个 gitlink。

**可选小样本**：FreeRADIUS/OpenLDAP/FreeRTOS 用 tag archive 或 sparse clone；只保留 5.1 表中写明的目录。不要下载 RT-Thread 全树。

### 5.3 缓存

- 缓存目录建议：`$LWCLANGD_CORPUS_CACHE`，默认 `$HOME/.cache/lwclangd/corpus/`；CI 用 artifact/cache。
- 每个条目包含：`manifest.json`（repo、ref、commit/tarball sha256、target profile、subset、expected file count）、源码目录、提取后的 baseline/查询结果。
- cache key：`sha256(manifest.json)`；工具/grammar 版本变化不改变源码 cache，但会使 baseline 失效。
- 目录校验：文件数、关键文件存在、tarball sha256；不通过则删除并重取。
- 不要在 Go test 运行时下载；物化在 setup 步骤完成。测试只读本地路径。

### 5.4 更新策略

- **Baseline 冻结**：2026-12-24 组合（hostapd 2.12.2、libuv 1.53.0、libopencm3 v0.8.0、STM32CubeF4 v1.29.0、FreeRADIUS 3.2.11、OpenLDAP 2.7.2、FreeRTOS V11.3.3）。不随上游自动滚动。
- **复核节奏**：每 6 个月或上游发生与 C 语法/系统头/生成头相关的重要 release 时复核；变更必须同时更新 manifest、queries/baseline，并 commit 新版本号。
- **libopencm3 特别注意**：v0.8.0 是 2020 年 release，唯一稳定 tag；如果希望覆盖 2026 年代码，可在单独 job 用 master 固定 commit `a3977e1...` 做探索，不改变主基线。切到 master 时需重新标定查询。
- **hostapd 特别注意**：不要使用未固定的 `.config`；上游更新后 `.config` 的 `CONFIG_*` 变化会改变 define 集合。
- **STM32CubeF4**：版本 tag 更新时同时记录两个子模块 SHA；不要用 `master` 子模块。
- **许可证/存储**：第三方语料不提交进仓库（避免体积与许可证扩散）；合成工程随仓库许可证提交。用户已说明许可证不是当前阻塞项，但仍记录来源与 version/sha256。

---

## 6. 待决策项

1. **公开语料绝对门槛**：本计划只给出“首轮实测后冻结 + 相对 baseline 不退化”的机制；是否要把公开语料的绝对 top-1/include 百分比写入 Phase 3 验收，需要决策中心在首轮数据后确认。建议先跑合成（必须全绿）和公开语料 baseline，再定绝对数值。
2. **hostapd `.config` 内容**：用 `hostapd/defconfig` 原样固定，还是维护一份更小的 `corpus.config`？两者都要记录 sha256；建议先用 `defconfig`，更贴近真实。
3. **libopencm3 版本**：主基线用 v0.8.0，还是直接固定一个 master commit？本计划建议 v0.8.0（稳定 tag），master 只做探索。
4. **可选小样本是否进 nightly**：FreeRADIUS/OpenLDAP/FreeRTOS 目前是可选；如果 CI 预算允许，建议 nightly 跑 RADIUS/BER/一个 port，不进入 PR 门禁。
5. **`winbindd`/Samba**：本计划因体积未纳入；如果产品代码对 winbindd 依赖强，需要另立一个“少量文件”切片并重新评估。
6. **`wpa_supplicant`**：hostapd 2.12.2 tarball 只含 hostapd；如果产品代码包含 wpa_supplicant，需要另取 `hostap.openwrt`/hostap 官方发布的 wpa_supplicant tarball 或从同一 hostap git 固定 commit 取子集，当前未纳入。

---

## 7. 参考链接

- STM32CubeF4：<https://github.com/STMicroelectronics/STM32CubeF4>；[LICENSE.md](https://github.com/STMicroelectronics/STM32CubeF4/blob/v1.29.0/LICENSE.md)；[v1.29.0](https://github.com/STMicroelectronics/STM32CubeF4/tree/v1.29.0)。子模块：[cmsis_device_f4](https://github.com/STMicroelectronics/cmsis_device_f4)、[stm32f4xx_hal_driver](https://github.com/STMicroelectronics/stm32f4xx_hal_driver)。
- libopencm3：<https://github.com/libopencm3/libopencm3>；[v0.8.0](https://github.com/libopencm3/libopencm3/tree/v0.8.0)；[README](https://github.com/libopencm3/libopencm3/blob/v0.8.0/README.md)；[mk/](https://github.com/libopencm3/libopencm3/tree/v0.8.0/mk)。
- hostapd：<https://w1.fi/hostapd/>；[hostapd-2.12.2.tar.gz](https://w1.fi/releases/hostapd-2.12.2.tar.gz)。
- libuv：<https://github.com/libuv/libuv>；[v1.53.0](https://github.com/libuv/libuv/releases/tag/v1.53.0)；[src/unix/linux.c](https://github.com/libuv/libuv/blob/v1.53.0/src/unix/linux.c)。
- FreeRADIUS：<https://github.com/FreeRADIUS/freeradius-server>；[release_3_2_11](https://github.com/FreeRADIUS/freeradius-server/tree/release_3_2_11)。
- OpenLDAP：<https://github.com/openldap/openldap>；[LICENSE](https://github.com/openldap/openldap/blob/OPENLDAP_REL_ENG_2_7_2/LICENSE)。
- RT-Thread：<https://github.com/RT-Thread/rt-thread>；[v5.3.0](https://github.com/RT-Thread/rt-thread/tree/v5.3.0)。
- FreeRTOS-Kernel：<https://github.com/FreeRTOS/FreeRTOS-Kernel>；[V11.3.3](https://github.com/FreeRTOS/FreeRTOS-Kernel/tree/V11.3.3)。
- protobuf-c 生成头形态参考：<https://github.com/protobuf-c/protobuf-c>。

---

**维护备注**：本文是调研稿，不是 `docs/JOURNAL.md` 决策记录。确认后的 pin、必选/可选、target profile 限制、baseline 门禁和 hostapd `.config` 方案，应按项目约定追加到 `docs/JOURNAL.md`；实现阶段再把语料/harness 落到 `testdata/corpus/` 和 CI。
