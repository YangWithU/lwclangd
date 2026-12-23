# 内置厂商宏屏蔽表 设计文档（二期）

状态：设计稿（未实现）。范围：只做设计与调研，不改生产代码。

术语约定（首次出现就地定义）：

- **宏屏蔽（macro masking）**：把源码中宏的 token 字节替换成等长空格（保留 `\n`），再重新解析（reparse），使 `__IO`、`__WEAK` 这类不存在的 C 关键字不再造成语法损伤。
- **透明宏（transparent macro）**：内容只由 qualifier/attribute/空组成、blank 掉不改变语义的宏。
- ** facts**：lwclangd 的抽取产物 `model.FileFacts`，含 symbols、macros、guards 等。

---

## 1. 接入机制

### 1.1 现状（源码确认）

当前 extract 管线对宏分类知识的获取方式是**纯自推导**，没有任何外部注入点：

| 步骤 | 函数 | 位置 | 说明 |
|---|---|---|---|
| 指令扫描 | `scanDirectives(src)` | `internal/extract/directives.go` | 得到 `dirs []directive` |
| 宏收集 | `parseMacroDefs(dirs, src)` | `internal/extract/macros.go` | 构造 `[]*macroDef`，内部调 `classifyMacros(out, nil)` 做初分类 |
| keyword 表 | `isQualifierKeyword` / `isAttributeKeyword` / `isStandardTypeName` / `isTypeKeywordName` / `isOpaqueSingleKeyword` | `internal/extract/macros.go` | **硬编码 switch**，这是"宏分类知识"真正进入分类器的地方 |
| blank 修复 | `buildBlankedCopy(src, dirs, defs)` | `internal/extract/macros.go` | 按 `m.class ∈ {MacroQualifier, MacroAttribute, MacroObject}` 决定 blank；可 blank 条件不含 Value/TypeName/Opaque |
| 最终分类 | `classifyMacros(defs, st.typedefs)` | `internal/extract/extract.go`（Extract 内） | 带 typedefNames 复跑 |
| 宏模型 | `model.macroDef` 字段 `class/mods/alias/value/transparent` | `internal/extract/macros.go` | `model.MacroClass` 枚举见 `internal/model/types.go` |

关键事实：**Extractor 结构体（`internal/extract/extract.go` 的 `type Extractor struct { rt; assumeUndefined }`）目前不携带任何宏知识表**；`extract.Meta`（File/Path/Lang/各 hash）也不带 defines。用户 defines 的路径目前是：

```
.toml defines / compile_commands -D
  → config.Root.Defines（internal/config/config.go，校验为 NAME 或 NAME=value、无空白）
  → workspace.decode.go：合并到 per-file defines 列表（root → compile_flags）
  → 但目前只进 decode 层与 snapshot 序列化，未传进 Extract
```

即：用户 defines 现在只服务于 workspace 记录；`#if` 求值用的是文件内 `fileCondEnv`（`internal/extract/guards.go` 的 `newFileCondEnv` / `setDefined`），也没有外部预定义注入。这是二期必须先补的缺口。

### 1.2 注入点设计

原则：**内置宏表不发明新通道，转换为已有的三种"知识"形态并入现有数据流**。

**注入形态 A：预定义宏条目（predefined defs）。** 把内置表的每条宏转成一个合成的 `macroDef`（name、functionLike、params、body=等价展开），在 `Extract` 中 `parseMacroDefs` 之后、`classifyMacros` 初分类之前合并进 `defs`。这样：

- `transparentKindOf` / `classifyMacros` 的别名传播（alias 固定点）自然把用户文件里 `#define __IO volatile` 之类与内置表对齐；
- `buildBlankedCopy` 的 `blankable` 判定不需要改：内置宏如果分类为 qualifier/attribute/object，其**使用点**（`__IO uint32_t x;` 里的 `__IO`）即可被 blank。注意 `buildBlankedCopy` 只 blank `blankable` 集合里的名字，内置宏条目必须参与 `byName` 构建（`buildBlankedCopy` 开头的 `byName := ...` 遍历 `defs`，合成条目只要进了 `defs` 就生效）。

**注入形态 B：条件求值预定义。** `buildGuards` 创建 `newFileCondEnv()` 后，把内置/用户 define 的 `NAME=value` 以 `env.setDefined(name, body, nil, false, false)` 预置，使 `#ifdef __IO` / `#if defined(__WEAK)` 等守卫可判定。**文件内 `#define/#undef` 必须覆盖预定义**：`setDefined` 是直接写 map，需要保证预置只发生在文件内定义写入之前，且文件内第一次写同名时覆盖（现有 `setDefined` 语义已满足"后者覆盖"，只需控制时序：预置在循环开始前、文件指令处理中同名字段照常覆盖）。与 Norn 的思路一致：Norn 把"文件自己会改写的名字"置为 Local 未知，避免外部已知值提前生效（research/notes/B1-norn.md §2.2）。由于 `fileCondEnv` 只区分 defined/undefined，不存顺序时间线，最简做法：预置时记一个 `predefined` 标记，文件内同名 `#define/#undef` 直接覆盖即可；文件内 `#undef M` 后再 `#ifdef M` 判定，取到 undefined——正确。

**注入形态 C：已知名登记，避免误判。** 对 `ignore` 类（如 `MODULE_LICENSE`、调试/文档宏），不 blank、不展开，仅保证它们不出现在 caveat/未知标记里。若现有实现没有"未知宏标记"输出通道，此项降级为不做（见 §1.4 开放问题）。

**Merge 优先级**（从高到低）：

1. compile_commands `-D`（工程事实）
2. `.lwclangd.toml` `defines`（用户意图）
3. **用户文件内 `#define`（源码自证）**——注意：文件内定义与预定义表同 class 时无冲突；冲突时 `classifyMacros` 现有的"同名不同体 → MacroOpaque"逻辑（macros.go 末段 conflict 处理）会把两者都打成 opaque。这是安全兜底，可接受。
4. 内置表（按 namespace 顺序：编译器内建 → 平台 → RTOS）
5. 无定义（现状行为）

即"用户定义覆盖内置"。实现上：合并时先放内置条目，后放用户/工程条目到 `defs` 尾部？——**不行**，`byName` 取第一个出现的同名（`classifyMacros` 的 `byName` 构建用 `if _, ok := byName[m.name]; !ok`）。所以合并规则必须是：**同名时丢弃内置条目、保留用户/工程条目**（在合并函数里显式去重，而不是依赖顺序）。

### 1.3 注入代码位置（建议，不改码）

- 新增 `internal/extract/macrotable/` 包（见 §3）：输出 `type Entry struct { Name string; Class model.MacroClass; Body string; Params []string; FunctionLike bool }` 与 `func Merged(namespaceSelectors, userDefines) []Entry`。
- `Extractor` 增加 Option：`WithPredefinedMacros([]Entry)`（构造时注入，符合现有 `WithAssumeUndefined` 模式——**构造时注入**，因为 Extractor 可并发使用，查表必须不可变）。
- `Extract` 中 `parseMacroDefs` 后：`defs = mergeMacroDefs(defs, e.predefined)`；`buildGuards` 前：把 predefined 转入 env（需要给 `buildGuards`/`newFileCondEnv` 增加初始 map 参数——最小侵入改法是给 Extractor 存 `map[string]CondMacro`，`buildGuards` 签名加一个参数或改由 Extractor 传入）。
- `FlagsHash`/缓存：内置表版本号必须进 `ExtractVersion`（`internal/extract/extract.go` 的 `ExtractVersion` 常量拼接 macro-table 版本），否则换表后 facts 不失效。

### 1.4 开放问题（需要一期接口确认）

1. 用户 defines 当前没进 Extract——二期第 0 步应先把 `.toml defines` / compile_commands defines 打通到 `Extractor`（这正是内置表需要的同一通道，一次打通两用）。
2. `buildGuards` 的签名改动是否破坏"signatures are frozen"约束（`internal/extract/extract.go` 注释声称签名冻结）——备选：不改签名，改为 Extractor 在调用前把预定义合并进一个 wrapper `CondEnv`。守卫求值发生在 `buildGuards` 内部自建 env，wrapper 方案需要把 env 创建提出来。设计倾向：把 `newFileCondEnv` 改为接受初始 map，属于 extract 包内部函数，冻结约束不针对包内私有函数。

---

## 2. 宏表内容调研

分类对应 `model.MacroClass`：qualifier / attribute / type-name / value / constant / function / opaque / ignore（ignore 用现有 opaque 表达或新增，见 §3）。"等价展开"是内置表写入的合成 body。

### 2.1 STM32 / ARM CMSIS

来源：CMSIS_5 `CMSIS/Core/Include/cmsis_gcc.h` / `cmsis_armclang.h` / `cmsis_compiler.h`；寄存器 IO 限定符定义在各 `core_cm*.h`（如 [core_cm7.h](https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core/Include/core_cm7.h)、[cmsis_compiler.h](https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core_A/Include/cmsis_compiler.h)、[CMSIS_6 compiler control](https://arm-software.github.io/CMSIS_6/latest/Core/group__compiler__conntrol__gr.html)、[__I 差异 KB](https://developer.arm.com/documentation/ka002980/1-0)）。

| 宏 | 分类 | 等价展开 | 备注 | 置信度 |
|---|---|---|---|---|
| `__IO` | qualifier | `volatile` | 所有 core_cm*.h，C/C++ 均同 | 已验证（[CMSIS 源](https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core/Include/core_armv8mml.h)） |
| `__O` | qualifier | `volatile` | 同上 | 已验证 |
| `__I` | qualifier | `volatile`（C++ 下）/ `volatile const`（C 下） | C 与 C++ 定义不同；对解析而言 blank 掉均安全。表值取 `volatile const` 或 `volatile` 皆可，建议 `volatile const` | 已验证 |
| `__IM` / `__OM` | qualifier | `volatile const` / `volatile` | Fast-mode IO defs（ARMv8-M 及部分 core 头） | 需验证（存在性随 CMSIS 版本）——验证途径：grep CMSIS_5/6 各 `core_*.h` |
| `__WEAK` | attribute | `__attribute__((weak))` | cmsis_compiler.h gcc/armclang 分支 | 已验证（[CMSIS_6](https://arm-software.github.io/CMSIS_6/latest/Core/group__compiler__conntrol__gr.html)） |
| `__PACKED` | attribute | `__attribute__((packed))` | 同上 | 已验证 |
| `__PACKED_STRUCT` | attribute | `struct __attribute__((packed))` | 展开含 `struct` 关键字前缀，blank 时需连 `struct` 一起处理——**建议分类为 opaque 并由表提供该组合体展开**，或单独作为"prefix 型"条目（见 §3 风险） | 已验证展开；接入方式待定 |
| `__ALIGN(x)` | function-like attribute | `__attribute__((aligned(x)))` | 旧版 CMSIS 为 object 型 `__ALIGNED(x)`/`__ALIGN(n)`；gcc 分支 `__ALIGNED(x)=__attribute__((aligned(x)))` | 需验证各编译器分支——途径：cmsis_gcc.h grep `__ALIGNED` |
| `__STATIC_INLINE` | qualifier | `static inline` | cmsis_compiler.h | 已验证（[来源](https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core_A/Include/cmsis_compiler.h)） |
| `__STATIC_FORCEINLINE` | qualifier | `static inline __attribute__((always_inline))` | 同上 | 已验证 |
| `__INLINE` | qualifier | `inline`（gcc/clang）/ `__inline`（armcc） | | 已验证 |
| `__INLINE__` | qualifier | `inline` | 部分版本别名 | 需验证 |
| `__ASM` | opaque | `__asm` | 关键词级；blank 后内联 asm 仍会伤解析，但比保留 `__ASM` 好。asm 语句建议整体标 caveat | 已验证展开 |
| `__ASM volatile` | — | 组合使用 | 不单独建条目 | — |
| `__NO_RETURN` | attribute | `__attribute__((__noreturn__))` | | 已验证（CMSIS_6 文档） |
| `__attribute__((section(...)))` 包装宏如 `__ attribute__` 变体 | attribute | 直透 `__attribute__` | CMSIS 定义了 `__ATTRIBUTE_DEPRECATED` 等少量包装 | 需验证确切名单 |
| `USE_HAL_DRIVER` / `STM32F4xx` 等芯片宏 | value/constant | 由工程/工具链 -D 提供 | 不进内置表；STM32CubeMX 生成于工程配置 | 不收录 |
| `__HAL_LOCK(h)` 等 `__HAL_*` 函数宏 | function | 不展开，只索引 | D30 已定策略：函数宏只索引 | 不收录 |
| `__weak`（ST HAL stm32f4xx_hal_def.h 用小写，经由编译器宏） | attribute | 见 §2.4 | | 已验证 HAL 头有 `#ifndef __weak` 分支（[stm32f4xx_hal_def.h](https://github.com/STMicroelectronics/stm32f4xx-hal-driver/blob/master/Inc/stm32f4xx_hal_def.h)） |

### 2.2 Linux 内核

来源：[include/linux/init.h](https://github.com/torvalds/linux/blob/master/include/linux/init.h)、[include/linux/compiler_types.h](https://github.com/torvalds/linux/blob/master/include/linux/compiler_types.h)、[include/linux/cache.h](https://github.com/torvalds/linux/blob/master/include/linux/cache.h)、[include/asm-generic/io.h](https://github.com/torvalds/linux/blob/master/include/asm-generic/io.h)、[kernelnewbies FAQ](https://kernelnewbies.org/FAQ/InitExitMacros)。

| 宏 | 分类 | 等价展开 | 置信度 |
|---|---|---|---|
| `__init` | attribute | `__attribute__((__section__(".init.text")))` | 已验证（init.h + kernelnewbies） |
| `__initdata` | attribute | `__attribute__((__section__(".init.data")))` | 已验证 |
| `__initconst` | attribute | `__attribute__((__section__(".init.rodata")))` | 需验证确切 section 名 |
| `__initdata 系`（`__initconst_or_module` 等） | attribute | 同族 | 需验证 |
| `__exit` | attribute（多数配置下为空/`__used` 变体） | 建议 blank（attribute 空展开） | 已验证"模块未编译时为空"是常见分支；建议展开为空 attribute |
| `__exitdata` | attribute | 空 | 同上 |
| `__iomem` | qualifier | `volatile __attribute__((noderef, address_space(1)))`（sparse 下）/ 非 sparse 为空 | 已验证（asm-generic/io.h、compiler_types.h）；**建议展开为 `volatile`**——noderef/address_space GCC 不识别，会让 clang 报 warning 但能解析；最简取 `volatile` |
| `__force` | ignore/qualifier | sparse 类型强转标记，展开为空 | 需验证非 sparse 下为空（确认：compiler_types.h 非 sparse 定义为空） |
| `__user` | qualifier | 空（非 sparse） | 已验证 |
| `__percpu` / `__rcu` / `__private` | qualifier | 空 | 已验证（均为 sparse 注解，非 sparse 空） |
| `__read_mostly` | attribute | `__attribute__((__section__(".data..read_mostly")))` | 已验证（cache.h） |
| `__always_inline` | qualifier | `inline __attribute__((always_inline))` | 已验证（compiler_types.h） |
| `__noinline` | attribute | `__attribute__((noinline))`（`noinline` 属性包装） | 已验证 |
| `__cold` / `__hot` | attribute | `__attribute__((cold))` / `__attribute__((hot))` | 已验证（compiler_types.h，依 `CONFIG_BRANCH_PROFILE` 无关，均存在） |
| `____cacheline_aligned`（四下划线） | attribute | `__attribute__((__aligned__(SMP_CACHE_BYTES)))` | 已验证（cache.h）；注意还有双下划线 `__cacheline_aligned` 与 in-struct 版本 `____cacheline_aligned_in_smp` |
| `__cacheline_aligned_in_smp` 等变体 | attribute | 同族 | 需验证全名单 |
| `likely(x)` / `unlikely(x)` | function-like | `__builtin_expect(!!(x), 1)` / `(…,0)` | 已验证（compiler.h）。function-like 宏在 blank 策略外（D30：函数宏只索引不展开）；`if (likely(x))` 解析是否损伤取决于语法树——**需测试确认是否需要 builtin fallback**（`likely` → 恒等 `x`）。作为宏表条目登记为 function，body 保留 |
| `MODULE_LICENSE(s)` / `MODULE_AUTHOR` / `MODULE_DESCRIPTION` / `MODULE_PARM_DESC` | ignore | 文件级声明宏，出现在函数外 | 已验证（module.h）。若不屏蔽，`MODULE_LICENSE("GPL");` 在文件顶层会解析失败（字符串+分号不是声明）→ 建议展开为空声明或 blank 后补空语句；**待验证 blank 后顶层残缺分号是否被 tree-sitter-c 接受** |
| `EXPORT_SYMBOL*` / `DEFINE_MUTEX` 等定义型函数宏 | opaque | 不展开只索引 | 已验证类别 |
| `CONFIG_*` | value/constant | 由 Kconfig/-D 提供 | 不进内置表（Norn 走 assumeUndefined 前缀策略，见 B1-norn.md §2.1） |
| `__must_check` / `__deprecated` / `__maybe_unused` | attribute | `__attribute__((warn_unused_result))` / `__attribute__((deprecated))` / `__attribute__((unused))` | 已验证 |

### 2.3 Zephyr / FreeRTOS

来源：[zephyr util_macro.h](https://github.com/zephyproject-rtos/zephyr/blob/main/include/zephyr/sys/util_macro.h)（注意正确 repo 为 zephyproject-rtos/zephyr）、[zephyr util.h 文档](https://docs.zephyrproject.org/apidoc/latest/sys_2util_8h.html)、[FreeRTOS portmacro.h](https://github.com/FreeRTOS/FreeRTOS-Kernel/blob/main/portable/GCC/ARM_CR5/portmacro.h)、[FreeRTOS HAL PACKED](https://freertoshal.github.io/doxygen/group__SYSTEM.html)。

| 宏 | 分类 | 等价展开 | 置信度 |
|---|---|---|---|
| `__packed`（Zephyr 结构体修饰，实际多为 `__attribute__((__packed__))` 别名 `__packed`） | attribute | `__attribute__((packed))` | 需验证（Zephyr `__packed` 定义在 `sys/util_internal` 或 linker 头）——途径：grep zephyr `include/zephyr/toolchain/` 各 compiler 分支 |
| `__unused` / `__deprecated` / `__noinit`（Zephyr） | attribute | unused/deprecated/空段属性 | 需验证 |
| `STRUCT_ALIGN` 等链接脚本型宏 | opaque | 不展开 | 需验证名单 |
| `STATIC_INLINE`（部分旧 FreeRTOS 风格） | qualifier | `static inline` | 需验证（FreeRTOS 官方 kernel 用 `static inline` 直写，`STATIC_INLINE` 见于历史移植层） |
| `portINLINE` | qualifier | `inline` | 需验证（随 portmacro.h 各 port 不同） |
| `portMAX_DELAY` | value | `( TickType_t ) 0xffffffffUL` | 已验证（ARM_CR5 port）；值宏不需要屏蔽（value 推导已覆盖），可不收 |
| `portTASK_FUNCTION(f,p)` / `portTASK_FUNCTION_PROTO(f,p)` | function-like attribute 组合 | `void f(void *p)` 类展开 | 需验证；建议先 blank+展开 `void` 前缀或标 opaque |
| `configUSE_PREEMPTION` 等 `config*` | constant | 由 FreeRTOSConfig.h 提供 | 不收录 |
| `pdMS_TO_TICKS(t)` 等函数宏 | function | 只索引 | 不收录 |

### 2.4 TI / IAR / Keil 编译器内建

来源：[IAR __weak 文档](https://docs.iar.com/ewarm/10.1x/en/iar-c-c---development/extended-keywords/descriptions-of-extended-keywords/__weak.html)、[IAR __task](https://docs.iar.com/ewarm/10.1x/en/iar-c-c---development/extended-keywords/descriptions-of-extended-keywords/__task.html)、[IAR __no_init](https://docs.iar.com/ewarm/10.1x/en/iar-c-c---development/extended-keywords/descriptions-of-extended-keywords/__no_init.html)、[Keil armcc 手册](https://www.keil.com/support/man/docs/armcc/)、[armcc __packed](https://support.arm.com/documentation/dui0375/g/Compiler-specific-Features/--packed)。

这些是**编译器关键字**而非宏，但用户代码经一层 `#define __weak __attribute__((weak))` 兼容宏（STM32 HAL 即如此）使用；表内直接按"宏名 → 分类"收录，命中即屏蔽。

| 宏/关键字 | 分类 | 等价展开 | 置信度 |
|---|---|---|---|
| `__weak` | attribute | `__attribute__((weak))` | 已验证（IAR/Keil/ARM 编译器关键字 + HAL 兼容宏） |
| `__packed` | attribute | `__attribute__((packed))` | 已验证（armcc/IAR） |
| `__irq` | attribute | `__attribute__((interrupt("IRQ")))` 近似；语义特殊，解析期只求不伤语法 → blank | 已验证为 armcc/IAR 关键字；展开值仅用于分类，建议空 attribute |
| `__task` | attribute | `__attribute__((noreturn))` 近似（IAR 语义为省寄存器保存） | 已验证（IAR 文档）；建议空 attribute |
| `__no_init` | qualifier/attribute | IAR 变量属性（不初始化）；建议 blank | 已验证（IAR） |
| `__data16` / `__regvar` 等 IAR 存储修饰 | qualifier | blank | 需验证全名单 |
| `__swi(n)` / `__monitor` | attribute/function-like | blank | 需验证 |
| `__interrupt`（TI C28x/CCS） | attribute | `__attribute__((interrupt))` 近似 | 需验证（TI 编译器手册） |
| `__cregister` / `iomem`（TI 专有） | qualifier | 待查 TI 手册 | 待验证 |
| `__asm` / `asm`（关键字直写） | opaque | 已在 `isOpaqueSingleKeyword` 等现有机制处理 | 不收 |
| `__INLINE`（TI） | qualifier | `inline` | 需验证 |
| `near` / `far`（部分 TI/Freescale 编译器无下划线） | qualifier | blank | 需验证；**谨慎**：`near`/`far` 可能为用户标识符，仅当确认编译器方言时按 namespace 启用 |

**待验证项的统一验证途径**：从 CMSIS_5/6、zephyr、FreeRTOS-Kernel、linux、ti ccstudio 头文件直接 grep `#define __X`，取展开文本；或查对应编译器手册（IAR docs、Keil armcc/armclang 手册、TI optimizing C compiler guide）。二期实现前应建一个 `research/notes/T6-macro-table-verify.md` 清单逐条核对。

### 2.5 不收录原则

- 纯文档性宏（doxygen 标记、`__DBG` 系列）：不进表。
- 值宏/常量宏（`portMAX_DELAY`、寄存器地址宏 `GPIOA`）：现有 value 推导已覆盖，不重复。
- 强依赖工程的宏（`STM32F407xx`、`USE_HAL_DRIVER`、`CONFIG_*`、`config*`）：属 defines，不属屏蔽表。
- `__HAL_*`、`SET_BIT` 等函数宏：D30 已定只索引不展开。

---

## 3. 数据结构与文件组织

### 3.1 Go 源码表 vs 资源文件（TOML/JSON）

**建议：Go 源码表**。理由：

1. 表条目需要带 `model.MacroClass` 类型和参数元数据；TOML 侧 `Defines []string` 只有字符串，`NAME=body` 无法表达 function-like、params、分类——要扩展格式等于发明新 schema。
2. 分类逻辑强耦合 `internal/extract` 内部 switch（`isQualifierKeyword` 等）；Go 表可直接被静态检查/测试引用，编译期保证。
3. 表体量小（估 200–400 条），无运行时热更新需求；解析成本可以忽略。
4. Norn/cpp_ls 的教训（T1/T2 notes）：表数据与解释器分离带来的只是部署灵活，换来 schema 漂移风险。lwclangd 是单二进制分发（见 lwclangd.exe），嵌入资源文件收益低。

备选：若未来允许用户离线扩充第三方表，提供"用户 TOML 扩展表"通道（`[macro_table]` 段，schema 与 Entry 对齐），与内置表同型合并、用户优先。**一期内置表不落 TOML。**

### 3.2 Namespace 设计

```go
// internal/extract/macrotable/table.go（新包，示例形态）
package macrotable

type Namespace string

const (
    NsCompiler  Namespace = "compiler"  // 编译器内建关键字兼容宏（__weak/__packed/__irq/__task…）
    NsCMSIS     Namespace = "cmsis"     // ARM CMSIS / STM32
    NsLinux     Namespace = "linux"     // Linux 内核
    NsZephyr    Namespace = "zephyr"
    NsFreeRTOS  Namespace = "freertos"
    NsTI        Namespace = "ti"
)

type Entry struct {
    Name         string
    Class        model.MacroClass // qualifier/attribute/object/opaque/…
    Body         string           // 等价展开；attribute/qualifier 展开为可 blank 的标准 C
    Params       []string
    FunctionLike bool
}

// table.go 按包内 map[Namespace][]Entry 组织；Merged(active []Namespace) 做去重。
```

namespace 启用方式：

- **默认全开**（表只影响解析损伤修复，错误命中最多导致一次无效 blank，`buildBlankedCopy` 已有"损伤下降才采纳"的守卫，D31 保证误伤有兜底）。
- 配置开关预留 `[macro_table] disable = ["linux"]` 或 `enable = [...]`。默认全开的依据：不同 namespace 极少同名冲突（内核 `__init` vs CMSIS 无冲突；`__packed` 在 compiler/CMSIS/Zephyr 同义），冲突时按 namespace 顺序 compiler > 平台 > RTOS 取先者，并在 dev 日志提示。

### 3.3 体积控制

- 只收影响解析的宏：qualifier/attribute/type-name/顶层声明形状（如 `MODULE_LICENSE`）类；value/constant/函数宏不收（现有机制已处理）。
- 目标上限：全部 namespaces 合计 ≤ 500 条、≤ 40KB Go 源码；每条必须有 `source` 注释（头文件 URL），无来源不进表。
- 测试驱动收敛：端到端用例（§4）失败的条目出表，不留"看起来对"的条目。

---

## 4. 测试计划

全部表驱动（`internal/extract/macrotable/table_test.go` + `internal/extract` 端到端），模式：给定带宏的 C 源 → `parseMacroDefs`/`buildBlankedCopy`/`Extract` → 断言 facts。

| # | 分类 | 用例输入 | 断言 |
|---|---|---|---|
| E1 | qualifier | `__IO uint32_t RCC_CR;`（CMSIS ns） | `__IO` 进 blankable，masked 副本为 `     uint32_t RCC_CR;`；`RCC_CR` 符号为 volatile field/var，span 对齐原文 |
| E2 | attribute | `__WEAK void HAL_MspInit(void) {}`（CMSIS ns） | blank 后函数定义解析无错误；`HAL_MspInit` 为 function symbol |
| E3 | type-name | `typedef struct { int a; } foo_t;` + `foo_bar x;` 不适用宏——改用 `#define GPIO_TypeDef alt_t` 型别名宏：`GPIO_TypeDef h;`（表条目 type-name → `alt_t`） | alias 传播后 `h` 类型为 `alt_t`（验证类型别名宏与表交互） |
| E4 | function-like attribute | `__ALIGN(4) uint32_t buf[8];` | function-like blank 含括号参数整体；`buf` 符号偏移不变 |
| E5 | ignore/顶层声明宏 | `MODULE_LICENSE("GPL");`（linux ns） | blank 后顶层无残留语法损伤，或展开为合法空声明；文件 facts 无 unexpected parse error |
| E6 | 用户覆盖 | 用户 `.toml defines = ["__IO volatile const"]` + 内置表 `__IO=volatile` | 合并结果以用户为准（class 一致即可，展开不一致不报警） |
| E7 | 用户同名冲突 | 用户 `#define __WEAK (bad syntax body)` 于源文件 + 内置 `__WEAK` attribute | 冲突 → MacroOpaque 兜底，不 blank，parse 按原文走 |
| E8 | 条件求值 | `#ifdef __IO … #endif` 包裹的声明，无任何 `#define __IO` | 内置表经 env 预置后 guard 判定为 active，内部符号进 facts |
| E9 | 损伤守卫回归 | 一个无论 blank 与否都损伤的宏（`__ASM void f(void){…}`） | blank 后损伤未下降 → 放弃修复副本，facts 走原树 + caveat |
| E10 | namespace 冲突 | 同时启用 compiler+cmsis，同名 `__packed` | 取 compiler ns，条目唯一，无重复 blank |

另配表内容完整性测试：遍历全部 Entry，断言 `Body` 为可被 `tokenizeMacroBody` 接受的形态、attribute/qualifier 条目的 body 展开后命中 `isQualifierKeyword`/`isAttributeKeyword`（保证 `transparentKindOf` 推导与表声明一致），防止手写表条目和分类器脱节。

---

## 5. 风险

| 风险 | 说明 | 缓解 |
|---|---|---|
| 用户工程自定义同名宏 | 用户 `#define __IO int`（重定义语义）与内置 `__IO=volatile` 冲突 → 表分类错、blank 错误 | merge 优先级：用户/工程 defines 覆盖内置（§1.2）；源文件内 `#define` 与内置冲突 → 走现有 MacroOpaque 兜底；`buildBlankedCopy` 损伤下降守卫（D31）兜底误伤 |
| 表过期 | CMSIS/内核版本演进（`__IM/__OM` 仅部分版本；`likely/unlikely` 曾多次改实现） | ① 每条目强制 source 注释 + 版本号；② 表版本进 `ExtractVersion`，改表即失效缓存；③ 定期（随 CMSIS 大版本）review，条目带 `verified` 日期 |
| 过度收录 | 收了 value/函数宏导致多余展开、性能下降 | 收录原则（§2.5）+ E 类测试 + 体积上限 |
| blank 组合形态（`__PACKED_STRUCT`） | 展开含 `struct` 前缀，单 token blank 语义不完整 | 该类条目单独验证；必要时按多 token blank 处理或标 opaque 不收 |
| `#if` 求值误判 | 内置预置使 `#if defined(__WEAK)` 变 active，而真实编译器下可能因编译器宏缺失走另一分支 | 表的 condition 预置只对"编译器无关宏"生效；`__CC_ARM`/`__ICCARM__` 等编译器探测宏由 §2.4 ns 提供，与 Norn 的 compiler marks 思路一致（B1-norn.md §2.1）；不确定时可不预置（只入 defs 不入 env） |
| 缓存失效粒度 | 表变更需全量重抽取 | 表版本拼入 `ExtractVersion`（已有机制） |

---

## 附：一期遗留依赖（二期前置）

1. 打通 defines → Extract 通道（`.toml defines` / compile_commands → Extractor Option → mergeMacroDefs + cond env 预置）。这是内置表接入的同一通道，必须先做。
2. `newFileCondEnv` 支持初始预置 map（extract 包内私有改动）。
3. `isQualifierKeyword`/`isAttributeKeyword` 硬编码表与内置表条目的双向校验测试（防漂移）。
