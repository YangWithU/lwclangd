# B1：Norn 设计提取报告（commit `d10faa9`）

- 仓库：`/home/yang/lw_clangd/repos/reference/norn`（Rust，Apache-2.0，tree-sitter C/C++）
- 定位：只取设计与算法，不复制代码；全部映射到 `internal/{config,workspace,parse,extract,analysis,index,index/sqlite}`。
- 基线约束：Go、`CGO_ENABLED=0`、Windows+Linux、低内存（磁盘索引、有界缓存）、默认不要求 `compile_commands.json`。
- 关键前提：Norn 把**全部 FileFacts 和整张 Graph 常驻内存**（`session::Session` 持有 `facts: Vec<FileFacts>` 与 `graph: Graph`），这与我们的 D37 相反。可借的是**判定逻辑与摘要算法**，不是它的内存架构。

---

## 0. 结论速览

| 领域 | 结论 | 取什么 |
|---|---|---|
| 构建系统探测 | **Borrow（二期）** | 文件种类优先级表、只读“写死的 -D”、不执行构建；一期只做 TOML + 可选 compile_commands |
| 条件编译求值 | **Adopt（一期核心）** | 三态 `Tri`、文件内 `Local` 状态、只对确定分支下结论；跨编译 `Readings` 放二期 |
| 宏屏蔽 | **Adopt（一期核心）** | 词法预扫描 + 等长空格覆盖 + 透明宏不动点分类；`#define` 先记录再抹掉 |
| 每文件 facts + 内容哈希 | **Adopt** | `FileFacts` 字段划分、`lex_key` 缓存键、按文件落盘、stamp 先信、哈希裁决 |
| 增量失效 | **Borrow（改造）** | 变更文件 → 宏分类变化扩散 → 条件重算 → 摘要比对决定重解析范围；用 SQLite 存摘要，不常驻 |
| CSR 调用图 | **Reference** | 排序名表 + CSR 前后向边；一期不需要调用图，`nameIndex` 可用同样思路 |
| 函数指针/宏调用解析 | **Borrow（二期）** | `Bind`/`ParamCall`/`ArgPass`/`MemberHint` 数据模型；`expand.rs` 宏展开放二期 |
| local/auto/容器类型跟踪 | **Adopt 局部，Reject 其余** | 局部变量表 + `local_types` + `local_roots`（auto 来自初始化表达式）一期；C++ 容器/智能指针/构造推断二期 |
| 整库常驻内存 | **Reject** | 与 D37 冲突 |

---

## 1. 嵌入式构建系统探测

### 1.1 位置与入口

| 文件 | 关键符号 | 职责 |
|---|---|---|
| `crates/si-core/src/builds.rs` | `find`、`of`、`rank`、`makefile`、`cmake`、`platformio`、`uvision`、`iar`、`msbuild` | 扫描树内构建文件，抽取“写死的” `-D/-U` 与编译器名 |
| `crates/si-core/src/cond.rs` | `Settings`、`Project::found/load_told`、`discover`、`kconfig`、`cproject`、`cpp_properties`、`compile_commands`、`compiler_named`、`compiler_defines`、`include_paths`、`effective` | 构建配置 → 条件集合；Kconfig、Eclipse CDT、VS Code、编译数据库 |
| `crates/si-core/src/kbuild.rs` | `not_built` | 由 `Kbuild`/`Makefile` 的 `obj-$(CONFIG_X) +=` 推出“不参与编译的目录/文件” |
| `crates/si-core/src/scope.rs` | `Scope` | `.norn/config.json` 的 include/exclude，与条件共用同一文件 |

### 1.2 文件种类与优先级

`builds::rank` 返回 0–9，数字越小越优先；`find` 从根向下最多 3 层、最多取 64 个文件，跳过隐藏目录（`.vscode` 除外）、`node_modules`、`target`。排序规则：

1. 项目文件（rank < 8）按 `(rank, depth, path)`；
2. 通用构建文件（rank ≥ 8：CMakeLists/Makefile/`*.mk`）按 `(depth, rank, path)`，且 `cond::discover` 只保留**最浅一层里确实说出了定义的那一层**（更深处是子部件的，不是整个构建的）。

| rank | 文件 | 解析方式 | 取出的内容 |
|---:|---|---|---|
| 0 | `.cproject`（DS-5 / Arm DS / Eclipse CDT） | `cond::cproject` 手写标签扫描 | 每个 `<configuration name=…>`：`definedSymbols`、`undefDefinedSymbols`、`includePath`、`option value` 里的 `-D/-U`；`toolChain`/`tool` 的 `name`/`superClass`/`id` 认编译器；`<fileInfo>` 下的单文件设置忽略 |
| 1 | `.uvprojx` / `.uvproj`（Keil µVision） | `builds::uvision`（`elements` 标签扫描） | 每个 `<Target>`：`<TargetName>`；`<uAC6>=1` → Armclang 否则 Armcc；`<Cads>` 下的 `<Define>`/`<Undefine>`（逗号/空格分隔，XML 实体反转义）；不读组/单文件级设置 |
| 2 | `.ewp`（IAR） | `builds::iar` | 每个 `<configuration>`：`<name>`；`<option><name>CCDefines</name>` 的 `<state>` 列表；编译器固定为 Iar |
| 3 | `.vcxproj`（MSBuild） | `builds::msbuild` | 每个 `<ItemDefinitionGroup Condition=…>`：`<ClCompile>` 的 `PreprocessorDefinitions` / `UndefinePreprocessorDefinitions`（`;` 分隔） |
| 4 | `.vscode/c_cpp_properties.json` | `cond::cpp_properties` | 每个 `configurations[]`：`defines`、`compilerArgs` 里的 `-D`、`compilerPath`；先剥注释与尾逗号再当 JSON 解析；含 `${…}` 的项丢弃 |
| 5 | `compile_commands.json` | `cond::compile_commands` | **所有条目共有的** defines/undefines（逐条取交集），编译器只有全部一致才认；`arguments` 或 shell 风格 `command` 都支持，`-D NAME` 与 `-DNAME` 都认 |
| 6 | `compile_flags.txt` | `builds::of` + `words` | 逐词 `-D/-U` |
| 7 | `platformio.ini` | `builds::platformio` | 每个 `[env:name]` 的 `build_flags`（支持缩进续行、`;`/`#` 注释），继承 `[env]` 的 defines |
| 8 | `CMakeLists.txt` | `builds::cmake` | 只读 `if/foreach/while/function/macro` 嵌套深度为 0 的 `add_definitions`、`add_compile_definitions`、`target_compile_definitions`（跳过 `PRIVATE/PUBLIC/INTERFACE`）；`set(CMAKE_C_COMPILER …)` 认编译器 |
| 9 | `Makefile` / `GNUmakefile` / `*.mk` | `builds::makefile` | 反斜杠续行合并、去 `#` 注释；只读 `ifdef/ifndef/ifeq/ifneq` 深度 0 的行里的 `-D/-U`；`CC = …` 认编译器；**不追踪变量是否真的到达编译器** |
| — | Kconfig（Linux/U-Boot/Buildroot/BusyBox） | `cond::kconfig` | 在根和一级子目录里找带 `Automatically generated file; DO NOT EDIT.` 标记的 `include/generated/autoconf.h` 或 `.config`；优先 `autoconf.h` |

### 1.3 值的取舍规则（很实用）

- `define_one`：只收 `NAME` 或 `NAME=value`，名字必须是标识符；**值里含 `$`、`%`、`` ` `` 的一律丢弃**（变量计算出来的值不可信）；`'NAME="x"'`、`NAME='"x"'` 的 shell 引号剥掉。
- `words`：识别 `-D/-U//D//U`，支持 `-D NAME` 分离写法。
- 编译器内置宏：`compiler_defines` 只模拟“区分编译器的那些”：

| 编译器 | 注入 | 说明 |
|---|---|---|
| Armcc | `__CC_ARM=1`, `__ARMCC_VERSION=5060960` | Keil AC5 / DS-5 |
| Armclang | `__ARMCC_VERSION=6190004`, `__clang__=1`, `__GNUC__=4` | Keil AC6 |
| Iar | `__ICCARM__=1`, `__IAR_SYSTEMS_ICC__=9` | |
| Gcc | `__GNUC__=10` | |
| Clang | `__clang__=1`, `__GNUC__=4` | |
| Msvc | `_MSC_VER=1930`, `_WIN32=1` | |

  对 `COMPILER_MARKS` 中不属于该编译器的标记，`read_source` 会显式 `undefine`，避免 `#ifdef __CC_ARM` 之类走错分支。

- Kconfig 配置额外产出：
  - `assumeUndefined: ["CONFIG_"]`——配置里没写的 `CONFIG_*` 就是没定义；`CONFIG_X=y`→`X=1`，`=m`→`X_MODULE=1`，`=n`/`# X is not set`→未定义；`assumeUndefined: ["*"]` 表示“没写就是没定义”。
  - 从配置头识别架构（`Linux/<arch>` 或 `CONFIG_SYS_ARCH`），生成 `notBuilt`（其他 `arch/*`、`tools`、`scripts`、其他 board）与 `includeFirst`（`include/linux/kconfig.h`，等价 `-include`）。
  - `kbuild: true` 时调用 `kbuild::not_built`，按 `obj-y/obj-m/lib-y/foo-y/foo-objs` + `ifdef/ifeq` 推出未编译源文件；**只把每条相关行都一致说“不编译”的文件排除**，不确定的保留。

### 1.4 优先级与回退链

```
Project::load_told(root):
  读 <root>/.norn/config.json
    有 "configurations"        → 用它，activeConfiguration 指定当前集合
    只有顶层 Settings 旧格式   → 包成 "Default"
    两者都没有                 → Project::found(root)（不落盘，每次重算）：
        kconfig(root)  → 每个 Kconfig 配置一个 Settings（排最前，active 取第一个）
        discover(root) → builds::find 的文件，每个配置生成 Settings{condition_files:["<file>#<config>"]}
  current() → active 对应的 Settings（无则 Default）

Conditions::from_settings:
  1. 依次 read_source(condition_files)：.cproject / c_cpp_properties / compile_commands / IDE 工程 / 头文件
  2. 若条件来自整份 IDE 工程（.cproject#cfg 或 c_cpp_properties#cfg）→ assume_built=true
  3. settings.defines / undefines 最后覆盖，并标为 forced（源码不能改）
  4. assumeUndefined 前缀 / undecided=off / sourceDefines=false / notBuilt / includeFirst / kbuild
```

要点：

- **配置层优先于文件层**，文件层优先于源码自证；`forced` 的宏源码 `#define/#undef` 也改不了。
- `Settings` 的可复用键：`defines`（map）、`undefines`、`assumeUndefined`（前缀，`*` 特殊）、`conditionFiles`（`path#config`）、`sourceDefines`、`undecided`（`both` 默认 / `off`）、`notBuilt`、`includeFirst`、`kbuild`、`activeConfiguration`。
- `include_paths` 只从 `.cproject` 提取 include，且把 `${workspace_loc:/…}`、`${ProjDirPath}`、`${project_loc}` 映射到项目目录；含未知 `${…}` 的丢弃。
- 不运行构建、不展开 CMake/Make 变量、不解析 Keil 组级设置——**宁可少读，不猜**。

### 1.5 映射到 lwclangd

- `internal/config`：新增 `Conditions`/`BuildSet` 值类型（`Defines map[string]string`、`Undefines []string`、`AssumeUndefined []string`、`NotBuilt []string`、`IncludeFirst []string`、`Undecided enum`、`Compiler`），TOML 对应：

```toml
[conditions]
defines = { STM32F407xx = "", USE_HAL_DRIVER = "" }
undefines = ["__MINGW32__"]
assume_undefined = ["CONFIG_"]
undecided = "both"          # both | off
not_built = ["vendor/other-board"]
include_first = ["config/prefix.h"]

[[condition_set]]
name = "Debug"
condition_files = [".cproject#Debug"]
```

- 一期实现：TOML `defines/undefines` + 可选 `compile_commands.json` 导入（取交集）+ 编译器标记表；`.cproject`/Keil/IAR/PlatformIO/CMake/Makefile/Kconfig 探测放在二期，接口先按“探测结果 = 一组 `BuildSet`”设计，避免以后改调用方。
- 探测扫描必须是**有界**的：深度 3、最多 64 个文件、跳过隐藏目录与 `node_modules/target`，只读文本，不写仓库（Norn 把 `.norn/` 写进仓库，我们按 D20 写用户缓存目录，配置仍读 `.lwclangd.toml`）。
- `notBuilt`/`assumeUndefined` 属于排序与过滤信息，应进 `model`/`config` 而不是 `extract`；`extract` 只消费已求值的 `Conditions`。

---

## 2. 活动 `#if` 求值与宏屏蔽

### 2.1 三态求值（`cond.rs`）

```rust
enum Tri { False, True, Unknown }   // and/or/not 三值逻辑
struct Conditions {
  defined: Map<name, value>, undefined: Set<name>,
  assume_undefined: Vec<prefix>, assume_all, assume_built,
  in_source: Set<name>,          // 源码里 #define 过的名字，不参与“假定未定义”
  forced: Set<name>,             // settings 直接定死的名字
  texts: Map<name,(head,body)>,  // 原样宏文本，供展开/求值
  source: Option<Arc<Source>>,   // 跨文件自证
  undecided_off, not_built, include_first,
}
```

- `Conditions::eval_in(local, at, expr)`：递归下降解析 `#if` 表达式（三元、`defined`、整数/字符字面量、算术/位/逻辑、宏值递归展开，深度上限 32，记忆化防指数爆炸）；任何不认识的 token → `Unknown`。
- `View` 是“某文件某行”的视图：`local`（文件内按源码顺序的 `#define/#undef`，三态 `Option<Option<value>>`）→ `defined/undefined` → `Source::get(file, line, name)` → `assume_*` 规则。
- `Conditions::defined` 的判定顺序值得照抄：显式定义 → 显式未定义 → `undecided_off` → `__ASSEMBLER__` 特例 → 未在源码出现且命中 `assume_all` / `assume_built && !builtin(name)` / `assumeUndefined` 前缀 → 否则 `Unknown`。
- `builtin(name)` 用前缀表识别编译器/平台/类型宽度宏（`__GNUC*`、`__clang*`、`__ARM*`、`__SIZEOF_*`、`_MSC_VER`、`__cplusplus` 等 58 个前缀 + 若干精确名），`assume_built` 时这些保持 `Unknown`。

### 2.2 文件内与跨文件

- **文件内**：`mask::lexer` 预扫一遍文件里所有 `#define/#undef` 的名字，把“文件自己会改写的名字”置为 `Local` 的 `None`（未知），这样别处已知的值不会提前生效；随扫描推进逐条更新。
- **跨文件**（`mask::source_of` + `cond::Source`）：判断“宏 `M` 在文件 F 的某行是否确定有值 v”：
  1. 只看被某些 `#if` 测试过的名字（`test` 标记）；
  2. 收集每个名字所有“确定被编译”的定义（`certain`，排除 include guard、`#ifndef M/#define M` 默认值）与“可能改写它的文件”（`open`）；
  3. 以源文件为根，沿“确定 include”反向可达得到 `sure`，沿“任意 include”反向可达得到 `spoiled`；根文件 `sure && !spoiled` 才算好编译单元；
  4. `known = downReach(good) & !downReach(bad)`，用 `[]u64` 位集表示；`brings` 记录“本文件自己 include 进来定义”的文件集合，`Source::get` 用 `line > line_bringing(file, brings)` 决定从哪一行起可见；
  5. 规模保护：`said.len() * (n + edges) > 4e8` 直接放弃。
- **逐编译读法**（`units.rs`）：`read_tree` 把每个源文件当预处理单元，只解释指令（`mask::Op`），维护三态宏状态，遇到树外头文件（构建生成）后未定宏保持未知；输出：
  - `Verdicts: Vec<Vec<(offset, bool)>>`：所有编译都一致的 `#if` 结论；
  - `Readings`：被不同编译读法不同的头文件、每种读法按行段的 `Tri`、每个编译单元读哪些文件（位集）、`overridden`（被源码改写的构建宏）、`unread`（任何编译都不读的头）。
- `Session` 更新时用 `units::Tree` 只重算受影响编译；`Readings` 变化才重解析相关文件。

### 2.3 屏蔽算法（`mask.rs`）

模块注释写得很清楚：不做完整预处理，只抹掉最常把 tree-sitter 带偏的四类东西，并**报告被抹掉的内容**，保证索引不丢东西。

```rust
struct Lexed {
  masked: Vec<u8>,                  // 与原文等长，非换行字节替换为空格
  events: Vec<Event>,               // Macro / Ref / Site，按源码顺序
  includes: Vec<(off, line, under_if)>,
  blocks: Vec<(start, end, last_line)>, // 顶层 { } 配对，错误恢复切坏函数体时兜底
  skipped: Vec<(from, to)>,         // 确定不编译的分支：不索引
  undecided: Vec<(from, to, if_off, branch_key)>, // 可能编译：索引但打标
}
```

- `mask::blank(buf, start, end)`：逐字节写空格、保留 `\n` —— **偏移与行号完全不变**，之后所有 span 直接取原文件字节。这正是我们 D31 的同长度 blank 思路，Norn 把它系统化了。
- `mask::script(src)`：独立扫描出指令流 `Op::{If,Elif,Else,Endif,Define,Undef,Include}`，识别 `#pragma once` 与 include guard（`guard_of`/`guard_name`），产出 `Skeleton{shape, branches, ats, lines, include_lines}` 用于“只移动了指令”的编辑判断。
- `Lexer::run` 维护 `Cond` 栈：每组记录 `nest`（花括号深度）、`spans`（要抹掉的指令区间）、`test`（`#if NAME == value` 形式，供宏 `guard` 记录）、`taken`/`compiled: Tri`、`undecided` 起点与 `branch_key`（指令文本哈希，跨文件可比的“同一分支”标识）。确定不编译的分支整段进 `skipped` 并 `blank`；未知分支进 `undecided`，内容保留。
- 其它顺带修复：`#if` 里裸运算符参数替换为 `0`（`BOP (LSHIFT, <<)`）、反斜杠续行字符串改写成等长相邻字面量、`extern "C" {` 与配对的 `}` 抹掉（`blank_linkage`），以及 `template_macros` 对 C++ 模板宏的处理。
- 宏分类 `MacroSets`（全语料固定点）：
  - **transparent**：每个定义体只由属性关键字（`__attribute__`、`__declspec`、`inline`、`constexpr`、`__extension__`、`_Noreturn` 等）和其他 transparent 宏调用组成 → 最小不动点（依赖计数 + 就绪队列）；使用点直接抹掉并记 `Event::Ref`。
  - **expanding**：宏体“制造名字”（`##` 拼接、`int name;`、把参数交给别的宏）或引用 expanding 宏 → 反向可达闭包；使用点记 `Event::Site`，留到 link 阶段展开。
  - **kept**：展开能触达的宏体文本，随 facts 保存。
  - 其它字段：`discards`（参数从不被宏体使用的位图，参数里写的调用不算调用）、`pasted`/`forwards`（参数被拼接/转发）、`scoped`/`reach`（宏只在某些文件可见）、`rivals`（同一 `#if` 不同分支互斥的头）、`apart`（`notBuilt` 目录里的宏）。
- `Define`（`mask::defines_of` 产出，随文件保存）：`name, function_like, deps, hides, refs, value, certain, fallback, guard, undef, include, test, line, local, system, head, branch, unused, pasted, forwards`。它是“文件贡献给宏集合的全部信息”，也是 `store` 里与 facts 一起保存的内容。

### 2.4 映射与取舍

- `internal/extract`：实现 `mask` 等价物——先扫指令得到 `guard 栈 + skipped/undecided 区间 + 宏定义事件`，生成 masked 副本；再 `parse` 解析副本，抽取时按原偏移回填宏事件。`FileFacts` 增加 `Inactive []LineRange`、`Undecided []UndecidedRange{From,To,IfLine,BranchKey}`、`Skeleton`。
- `internal/analysis`：候选排序里把 `Undecided` 作为降权项（我们 D34 的 guard 状态）。
- 一期只做：文件内 `#ifdef/#ifndef`、简单常量 `#if`、`#define/#undef` 顺序、`undecided=both`；`Source` 跨文件自证、`units::Readings`、`includeFirst`、`notBuilt` 属二期（对应 D29 的“只对确定分支下结论”）。
- **不采用** Norn 的“确定未编译分支完全不索引”的绝对做法作为默认：我们保留区间并标记，便于 hover 解释“被哪条 `#if` 关掉”；但 `skipped` 区间不产出符号引用，这一点照做。

---

## 3. 每文件 facts、哈希、增量、CSR、调用解析

### 3.1 `FileFacts`（`model.rs`）

```rust
struct FileFacts {
  path, hash: u64,                 // xxh3_64(原文)
  skeleton: Skeleton, bytes: u32, has_error: bool,
  lex_key: u64,                    // 缓存键：原文 + cpp + masked + events + includes + blocks + skipped + undecided
  discards_asked: Vec<(name, discards, pasted)>, // 抽取时问过 MacroSets 的参数丢弃位
  names: Names,                    // 文件本地名表（名字全局驻留，见 names.rs）
  defs: Vec<Def>, refs: Refs,      // Ref 用 varint + zigzag 按行/作用域差分压缩
  includes, include_conditional,
  inactive: Vec<(first,last)>, undecided: Vec<(first,last,if_line,branch)>,
  macros: Vec<MacroBody>, sites: Vec<Site>, binds: Vec<Bind>, inits: Vec<InitSite>,
  records, aliases, field_types, param_calls, arg_passes, hints, hint_path, ref_hints,
  typed, defined_names, locals, local_uses, cxx: Option<Box<Cxx>>,
}
```

- 依赖声明：“facts 只依赖本文件文本 + 透明宏集合（`lex_key`）”，所以可并行、可缓存、可跨 root 复用（`extract_reusing` 比对 `lex_key` 与 `discards_asked`）。
- `Def{name,line,end_line,kind,flags}`；`Ref{name,line,scope,kind}`，`scope` 是所在 def 下标（0=文件）；`kind` 见 `refkind`：`CALL/USE/MEMBER/ICALL/BIND/PCALL`，高位 `MAYBE=0x80` 表示“只在某些配置成立”。
- `Refs` 压缩：每条 ref 用 varint 存 name、行号与 scope 相对上一条的 zigzag 差值、kind，约 5 字节 vs 16 字节——我们 SQLite 里可不用，但内存 overlay 解析结果可借鉴。
- `Local{name,line,scope,param,type_name}` + `local_uses: (local_idx,line)`：局部变量不进图，只随文件。

### 3.2 落盘与哈希（`store.rs`）

- 每个源文件一个小文件，路径 = `xxh3_64(相对路径)` 的十六进制前 2 位分目录；`Saved{stamp, defines, facts}`；`Manifest{format, sets_digest, files, verdicts, readings, keys}`。
- `stamp = (size, mtime_ns)`：**stamp 相同就信**，不同再比内容哈希（`Session::update_listed` 里 `xxh3_64(src) == facts[i].hash` 则视为未变，只更新 stamp）。
- `FORMAT` 常量随 facts 布局递增，旧缓存直接不读。
- 事实、展开缓存（`expand::Cache`）、graph、`link::Last` 都随索引保存，重启只解析变化的文件。

### 3.3 增量失效（`session.rs`）

一次 `update(paths)` 的判定链（按代价从低到高）：

```
1. 内容哈希相同 → 只更新 stamp，结束
2. 解析指令流 script/skeleton
   - 条件开启 sourceDefines 且 branches 摘要相同、仅 ats/lines/include_lines 变化
     → 把旧结论“平移”到新偏移（Source::moved / units 的 moved），不重算
3. 比较该文件的 Define 列表（忽略行号，只比 branch 相对组号）
   - 变了 → defines_changed；同时用 MacroSets::same_for_sets 判断透明/展开分类是否变化
   - 分类变化 → 所有“提及该宏名”的文件需要重抽取（edited 集合 + users_of 反向依赖）
   - 值变化但分类没变 → 只需重算宏展开缓存（expand::Cache 按 lex_key 失效）
4. 判断是否需要重算条件：
   - 文件增删 → whole=true，全部重算
   - 指令结构变了 → told_changed，全部重算
   - 只有未参与任何 #if 的宏定义值变了 → settle_again（从旧结论增量重算）
   - 否则 → 跳过条件重算
5. 条件重算后，被“告知不同”的文件重新抽取
6. 重链接（link::link_cached），返回 Update{changed,added,removed,extracted,macros_reclassified,settled,...}
```

`Update` 统计字段本身就是很好的可观测性设计（`extracted`、`macros_reclassified`、`settled_again`、`settled_from_readers`），建议我们的 `indexer` 也产出类似计数。

### 3.4 增量重链接的摘要（`link.rs` 的 `Last`）

不是 Merkle 树，而是**“每个文件被别的文件读取的那部分”的 64 位摘要**：

- `seen(f, directives)`：文件对外可见内容（defs、records、aliases、typed、param_calls、macros、path；def 只记录所在 undecided `#if` 组与指令行区间，不记录绝对行号）。
- `shape(f)`：只看函数/全局变量以外的定义，且函数/变量用 `(name, kind, 同名的第几个)` 身份代替下标 → 插入/删除函数不改变 shape。
- `redefined(was, now)`：找出“签名变了”的函数/变量名，以及旧 def 下标 → 新下标映射。
- 重链接时：只有 `keys` 变化（文件内容/展开时间）、`seen` 变化、`handing`（参数回调行号）变化、`environment`（路径集合、includes、options、wrappers、Readings）变化的文件才重新解析引用；其余文件直接复用上一张 graph 里的出边（`kept_edges`）。新增类型/记录/宏/C++ 文件时退化为全量解析。
- 这套判定**可以搬到 SQLite 侧**：在 `files` 表存 `seen_digest`/`shape_digest`/`env_digest`，文件更新时重算并比较；只有摘要变化的文件进入重解析队列。代价是每个文件一次 O(defs+refs) 摘要计算，远小于全库重解析。

### 3.5 CSR 图（`graph.rs`）

```rust
struct Graph {
  str_bytes, str_off,           // 所有名字按字典序拼接；name_id = lower_bound
  files: Vec<FileRec>,          // {hash, path_name, sym_start}
  syms: Vec<Sym>,               // {name, file, line, end_line, kind, flags}
  by_name_off, by_name,         // name id -> symbol ids (CSR)
  out_off, out,                 // symbol -> outgoing edges (CSR)
  in_off, inc,                  // symbol -> incoming edges (CSR)
  owner,                        // C++: symbol -> (scope, name) 稀疏表
}
```

- 名字排序使 `find(name)` = 二分 + 连续区间，`prefix(prefix)` 是连续范围（workspaceSymbol 直接可用），无哈希表。
- `EdgeHalf{other, meta}`，`meta` 打包行号、是否多目标、边类型；`transposed` 用计数排序一次构建反向邻接。
- `symbol_at(file, line)` 在文件内符号区间里二分 + 回退找包含行，O(log n)。
- 我们一期不需要调用图（D04/D05），但 `nameIndex: (ns, name_fold) -> []SymbolID` 与 `prefix` 思路可直接用于 SQLite 索引或内存 name 表。

### 3.6 名字解析顺序与函数指针/宏调用

- 解析顺序（`link_all` 注释）：本文件定义 → 本文件 include 闭包内定义 → 其他外部可见定义；成员按 `MemberHint` 找到结构体；C++ 处理类/重载/转换（我们一期只做简单单继承）。
- 数据模型（`model.rs`）：
  - `Bind{slot, index, func, var, hint, unit}`：把函数“存进”成员或变量（`w.run = do_write`、`{ .run = do_write }`、设计化初始化）；链接时若 `func` 是函数则生成 `BIND` 边。
  - `ParamCall{scope, index, line}`：函数通过第 `index` 个参数调用；`ArgPass{callee, index, func}`：调用处把函数名传给该参数 → 组合出“回调”调用边。
  - `MemberHint{root_kind: TYPE|VAR|FUNC, root, path, len}`：`a.b.c` 从类型名/变量/函数出发的成员路径，用于区分同名成员的不同结构体（`MAX_MEMBER_CANDIDATES = 8`，`MAX_CANDIDATES = 128`）。
  - `PCALL`：局部函数指针变量被赋值某函数后调用（`local_sources`/`local_calls` 在 extract 收集）；`ICALL`：通过成员调用。
  - `Forward`：宏把参数转发给别的函数/宏（`#define LogInfo(...) LogPrintLevel_(..., __VA_ARGS__)`），配合 `expand.rs`。
- 宏调用（`expand.rs`，二期）：只展开 `expanding` 宏；每个使用点尝试所有可能同处一个编译单元的 `#define`（`MAX_CANDIDATES=16`），每个不同结果记一份（`MAX_VARIANTS=24`，逐编译时 40），展开出的名字生成定义/引用副本；限制 `MAX_STEPS=500`、`MAX_TOKENS=20000`、`MAX_UNITS=32`，失败即停。成本高，**不进一期**。

---

## 4. 局部/auto/容器类型跟踪

`extract.rs` 的 `Walk` 是单遍前序遍历的状态机，关键字段：

| 字段 | 含义 |
|---|---|
| `locals` / `local_ids` | 当前函数内名字 → facts 的 `locals` 下标 |
| `params` | 参数名 → 位置 |
| `local_types` | 局部/参数名 → 结构体/联合/typedef 类型名（`type_name_of` 从声明取） |
| `local_roots` | C++ `auto` 局部：成员访问的起点 `(root_kind, root, path)`，来自初始化表达式 |
| `local_elems` / `local_keys` | C++ 容器局部：元素类型 / map 的键类型 |
| `local_sources` / `local_calls` | 局部函数指针的来源与调用 |
| `returns_object` | 当前函数按值返回的类（用于 `return s;` 的拷贝构造推断） |
| `pending_hints` / `ref_hints` | 成员访问处生成的 `MemberHint`，按名字位置挂到引用上 |

- 类型来源优先级：**声明类型 > 初始化表达式推导**；`auto x = expr` 走 `local_source`/`local_roots`，从 `x.member` 回溯到 `expr` 的根（类型名、变量、函数返回类型、`new T`、`T{}`、`make_unique<T>`）。
- C++ 容器（二期）：`CONTAINERS`（vector/array/deque/list/set/span/queue/stack/SmallVector…）、`MAPS`（map/unordered_map/flat_map…）、`SMART_POINTERS`（unique_ptr/shared_ptr/optional…）；`for (const auto& x : container)` 从 `local_elems` 推元素类型，再在其上做成员解析。
- 构造推断（二期）：`constructed_class`/`push_construction` 识别 `T x(a)`、`new T`、`T{a}`、成员初始化 `: Base(a)`、拷贝构造 `copies`；`Cxx.constructs` 记录构造调用点。
- 成员查找：`MemberHint` 只描述“从哪出发、走了哪些成员名”，真正解析结构体在 `link.rs`（`Types`），这样同名成员不混淆；`member_hint` 在 extract 生成。
- 一期建议：
  - **Adopt**：`Local` 表、`local_types`（声明类型）、`local_roots`（`auto` 来自初始化表达式，限 identifier / field / call / cast / 取地址 / 解引用）、函数返回类型、`MemberHint` 的 `TYPE|VAR|FUNC` 三根与路径、`typed` 表。
  - **二期**：`CONTAINERS/MAPS/SMART_POINTERS`、range-for 元素类型、构造/拷贝构造推断、重载/转换、`Cxx` 的其余字段（`bases` 简单单继承可一期保留）。
  - **Reject**：为 C++ 成员访问引入“每个成员名全局索引后弱匹配”的兜底（我们的 D34 用 include 闭包 + 候选排序，不需要）。

---

## 5. 文件/函数 → lwclangd 模块映射

| Norn 位置/符号 | 做什么 | lwclangd 落点 |
|---|---|---|
| `builds.rs::{rank,find,of}`、`cond.rs::{discover,kconfig,cproject,cpp_properties,compile_commands}` | 探测构建文件、抽 defines/compiler | `internal/config`（探测纯函数，返回 `[]BuildSet`）；`internal/workspace` 负责调用时机（打开工作区/配置文件变更） |
| `cond.rs::{Settings,Project,Effective,effective}` | 配置合并、优先级、来源追踪 | `internal/config` 的 `Conditions`/`Config`；`Effective` 思路用于 hover 说明“宏来自哪个配置” |
| `cond.rs::{Conditions,View,Tri,Source}`、`units.rs` | `#if` 三态求值、跨文件自证、逐编译读法 | 一期：`internal/extract` 内联 `Tri` 求值 + 文件内 `Local`；二期：`internal/analysis` 或独立 `conditions` 包 |
| `mask.rs::{script,guard_of,guard_name,Skeleton}` | 指令流与骨架摘要 | `internal/extract`（guard/skeleton 产出进 `model.FileFacts`） |
| `mask.rs::{lexer,Lexer,blank,Lexed,Event}` | 词法预扫描、等长覆盖、宏事件 | `internal/extract`（生成 masked 副本；`internal/parse` 只看到字节，不需要改接口） |
| `mask.rs::{MacroSets,Define,defines_of,source_of}` | 宏分类固定点、每文件宏贡献、跨文件宏来源 | `internal/extract` + `internal/model.Macro`（分类、deps、unused/pasted 位图）；`internal/index` 存宏表 |
| `model.rs::{FileFacts,Def,Ref,Refs,Local,Bind,MemberHint,Site}` | 事实数据契约 | `internal/model.FileFacts`（现有结构已接近；补 `ContentHash`、`LexKey`、`Inactive/Undecided`、`Locals`、`Macros`、`Sites`、`Binds`、`Hints`） |
| `store.rs::{Stamp,Saved,Manifest,FORMAT}` | 每文件落盘、stamp+哈希、版本号 | `internal/index/sqlite`（`files` 表存 size/mtime_ns/content_hash/format；`meta` 存 schema/format 版本）；`internal/workspace` 判断是否重解析 |
| `session.rs::{Session,update_listed,Update}` | 增量更新判定链 | `internal/workspace`（事件→失效集合）+ `internal/indexer`（重抽取队列）；不照搬常驻 `facts` |
| `link.rs::{Last,seen,shape,redefined,digest}` | 重链接范围摘要 | `internal/index` 存摘要列 + `internal/analysis` 查询时使用；二期调用图时启用 |
| `graph.rs::Graph`、`link.rs::transposed` | CSR 名字/边索引 | `internal/index`（`nameIndex`/`memberIndex` 的查询契约）；二期 `callers/callees` |
| `link.rs::{link_all,Types,Closure,Readers}` | 名字解析顺序、include 闭包、成员/重载 | `internal/analysis`（一期简化：本文件→include 闭包→工作区；成员按 `MemberHint`） |
| `expand.rs::{expand,Cache}` | 链接期宏展开 | 二期；一期 `internal/extract` 只记录 `Site`/`MacroBody`，不展开 |
| `extract.rs::Walk`（`local_types/local_roots/local_elems/...`） | 局部/auto/容器类型跟踪 | `internal/extract`（一期 `local_types/local_roots` + `MemberHint`）；`internal/analysis` 消费 |
| `names.rs` | 全局名字驻留 | 不照搬（我们用 SQLite `name_fold` 索引 + 进程内 LRU）；可借“名字按字典序编号”用于稳定排序 |
| `scope.rs::Scope` | 工作区 include/exclude 与配置共用文件 | `internal/config`（TOML `include/exclude`）+ `internal/workspace` 文件发现 |

### 5.1 建议的最小数据结构改动

```go
// model
type FileFacts struct {
    File        FileID
    Lang        Lang
    ContentHash [32]byte   // 保留 SHA-256；lex_key 用 64 位快速哈希做缓存键
    LexKey      uint64
    Skeleton    Skeleton   // shape, branches, ats, lines, includeLines
    Symbols     []Symbol
    Scopes      []Scope
    Macros      []Macro    // Name, FunctionLike, Value, Deps, UnusedMask, PastedMask, Guard, Certain, Fallback, Local
    Includes    []IncludeEdge
    Guards      []Guard
    Inactive    []LineRange
    Undecided   []UndecidedRange
    Locals      []Local
    LocalUses   []LocalUse
    Hints       []MemberHint
    ParseErrors int
}
```

```go
// config
type Conditions struct {
    Defines         map[string]string
    Undefines       []string
    AssumeUndefined []string // 前缀，* 特殊
    Undecided       UndecidedMode // Both | Off
    Compiler        Compiler
    NotBuilt        []string
    IncludeFirst    []string
}
```

---

## 6. 许可证与可移植性

- **许可**：Norn 本体 Apache-2.0（`LICENSE`、`NOTICE`；第三方许可见 `THIRD_PARTY_NOTICES.txt`）。Apache-2.0 允许借鉴/改写并需保留声明，但项目 D45/D46 已定“只借设计，不复制 Rust 代码”，本报告全部为算法/数据结构的重述，不拷贝代码。
- **Rust 特有、不能直译的部分**：
  - `bincode` 序列化、`bytemuck` 零拷贝、`rayon` 并行、`rustc_hash`、`xxhash_rust`、`serde`——Go 侧用 `encoding/binary`、`sync`/worker 池、`hash/maphash` 或自实现 xxh3、`database/sql`。
  - `tree_sitter` crate 的 `Node`/`Language` 动态 ID 缓存（`Ids`）——我们在 `internal/parse` 已有抽象，`Ids::new` 的“启动时缓存 node kind/field id”思路适用于 gotreesitter。
  - `names.rs` 的 `unsafe` 全局驻留表——我们禁止包级可变状态（D42），不采用。
  - `std::sync::atomic` 的全局开关（`FOLLOW_FOUND`、`OPEN` 统计）——用配置注入代替。
- **平台**：Norn 本身支持 Windows/Linux/macOS；解析路径时统一 `/`，但 `builds::of` 同时按 `/` 和 `\` 切文件名，XML 解析不依赖系统库。其 `scope::write_over` 对 Windows 只读/隐藏文件的处理（先清只读、重试 5 次）可借鉴到我们的缓存写入。
- **规模/内存**：Norn 全量常驻内存，且为每个文件保存 `Packed(Box<[u8]>)` 的宏定义、全量 `Macros`/`Graph`。我们只在边界用有界缓存，绝不照搬；其“内存报告”风格（`LinkStats` 分阶段 ms、`FileFacts::parts()` 分项字节）可作为我们 benchmark/诊断输出的参考。

---

## 7. 逐项裁定

| # | 设计 | 裁定 | 理由 |
|---|---|---|---|
| 1 | 构建文件优先级表 + 深度/数量上限 + 只读写死 `-D` | **Borrow（二期）** | 思路完整、实现小；一期按 D10 只做 TOML + compile_commands |
| 2 | `compile_commands` 取所有条目交集 + 编译器一致才认 | **Adopt** | 与 D10“只提取公共 include/defines”一致，可直接进 `internal/config` |
| 3 | 编译器内置宏表 + 反选 `COMPILER_MARKS` | **Adopt（一期）** | 成本极低，显著改善 `#ifdef __GNUC__` 类分支；只需 6 种编译器 |
| 4 | Kconfig `.config/autoconf.h` 解析、`CONFIG_` 前缀假定未定义、`notBuilt`、`includeFirst` | **Borrow（二期）** | 对 Linux/U-Boot 价值大，但需要 `assumeUndefined`/`notBuilt` 全套语义；一期 TOML 可先支持 `assume_undefined` |
| 5 | Keil/IAR/DS-5/PlatformIO/CMake/Makefile 字符串扫描 | **Borrow（二期）** | 不执行构建、只读显式值，符合“不猜”；解析器各自独立、易测 |
| 6 | `Tri` 三态 + 递归下降 `#if` 求值（含宏值递归、深度/记忆化上限） | **Adopt（一期）** | 直接替换我们 D29 的“简单常量求值”，行为可控、可单测 |
| 7 | 文件内 `Local` 顺序状态（`#define/#undef` 影响后续行） | **Adopt（一期）** | 成本低，避免“配置宏覆盖文件内 `#undef`”的错误 |
| 8 | 跨文件 `Source`（位集可达、`brings`、按行生效） | **Borrow（二期）** | 解决“配置头里 `#define` 全局生效”的误判；实现量大（需 include 图 + 根集合） |
| 9 | `units::Readings` 逐编译读法、`Verdicts`、`overridden` | **Borrow（二期）** | 只有多编译单元读同一头文件不同才需要；与我们的“按文件 facts”不冲突但先不做 |
| 10 | `mask` 词法预扫描 + `blank` 等长覆盖 + `skipped/undecided` 区间 | **Adopt（一期）** | 与 D29/D31 完全一致，Norn 给出了可落地的区间与事件结构 |
| 11 | 透明宏/展开宏最小不动点分类 | **Adopt（一期）** | 比我们 D30 的“按类别表”更通用；`Define` 的 `deps/hides/unused/pasted` 是具体字段设计 |
| 12 | `#define` 先记录再抹掉、`Event::{Macro,Ref,Site}` 回填 | **Adopt（一期）** | 解决 tree-sitter 把宏体当不透明 token 的问题 |
| 13 | 链接期宏展开（`expand.rs`） | **Reject（一期）/ Reference（二期）** | 成本高（候选×变体×编译单元），一期只索引函数宏不展开（D30） |
| 14 | `FileFacts` 字段划分 + `lex_key` 缓存键 + `discards_asked` | **Adopt** | 与 D28/D37 兼容；`lex_key` 可用于 overlay/解析缓存 |
| 15 | 每文件落盘 + stamp 先信 + 哈希裁决 + `FORMAT` 版本 | **Adopt（改造进 SQLite）** | 我们已有 `content_hash/mtime_ns`；补“stamp 相同跳过哈希/解析”和 schema 版本 |
| 16 | `Session::update` 判定链 + `Update` 统计 | **Borrow（改造）** | 逻辑可搬到 `workspace` 事件循环；不照搬常驻 `facts` |
| 17 | `link::Last` 摘要式增量重链接 | **Borrow（二期/按需）** | 一期无调用图/全局引用，收益小；全局 references 或调用层级上线时启用 |
| 18 | CSR 图（排序名表、前后向边、`transposed`、`symbol_at`） | **Reference** | 一期用 SQLite；`prefix` 连续区间与 `symbol_at` 思路可用于 workspaceSymbol/文档符号 |
| 19 | 函数指针/回调模型（`Bind/ParamCall/ArgPass/MemberHint/PCALL/ICALL`） | **Borrow（二期）** | 数据模型清晰，但需要链接期解析与调用图；一期 `MemberHint` 可用于成员访问 |
| 20 | `MemberHint`（TYPE/VAR/FUNC + 路径）与 `typed` 表 | **Adopt（一期）** | 直接提升成员访问与 `->` 解析准确度，不依赖调用图 |
| 21 | 局部变量 `Local` + `local_types` + `auto` 的 `local_roots` + 返回类型 | **Adopt（一期）** | 对应 D12/D13；`auto` 只从初始化表达式取根，不做控制流 |
| 22 | C++ 容器/智能指针/range-for 元素类型、构造/拷贝构造推断 | **Reference（二期）** | 依赖模板参数解析与重载，超出基础 C++ 子集 |
| 23 | 全量 facts + Graph 常驻内存 | **Reject** | 与 D37 内存硬约束冲突 |
| 24 | 全局 `names.rs` 驻留（`unsafe` + 原子指针） | **Reject** | 违反 D42（禁止包级可变状态）；用 SQLite 名表 + 有界缓存替代 |
| 25 | `.norn/` 配置与缓存写入仓库 | **Reject** | 我们按 D20 写用户缓存目录，只读 `.lwclangd.toml` |
| 26 | `notBuilt` 仅降权不删除索引（仍可搜索，但名字优先解析到别处） | **Borrow（二期）** | 比“直接排除”更符合导航场景；需要候选排序支持 |

---

## 8. 建议的落地顺序（与现有 IMPLEMENTATION_MAP 对齐）

1. **一期第一批（extract 纯逻辑）**：`Tri` 求值器 + 文件内 `Local` + `mask` 指令扫描/等长覆盖 + 透明宏不动点 + `FileFacts` 新增字段。测试：表驱动 `#if` 表达式、golden masked 文本、偏移不变断言。
2. **一期第二批（config/indexer）**：`Conditions` 配置类型（TOML + compile_commands 交集 + 编译器宏表）、`Skeleton` 摘要、stamp/hash 判定、`Update` 统计。
3. **一期第三批（analysis）**：`Local`/`local_types`/`local_roots`/`MemberHint`/`typed`，成员访问与 `auto` 推导按 D12 返回 `TUnknown` 或候选。
4. **二期**：构建文件探测（`builds.rs` 等价物）、跨文件 `Source`/`Readings`、`notBuilt`/`assumeUndefined`、`Bind/ParamCall/ArgPass` 与调用图、`expand` 宏展开。
