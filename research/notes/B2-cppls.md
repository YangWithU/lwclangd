# B2：cpp_ls 设计提取报告（commit `7b95635`）

- 对象：`repos/reference/cpp_ls`（Rust，MIT，`CppCxy`，commit `7b95635ae8c07dec6eae73b1e7baf476242ddc1a`，2026-12-22）。
- 基线：`docs/IMPLEMENTATION_MAP.md`（Go、Windows+Linux、`CGO_ENABLED=0`、默认无 `compile_commands`、C + 基础 C++、低内存）。
- 说明：cpp_ls 是约 37 万行 Rust 的完整 C++ 前端；本报告只提取能落到 lwclangd 一期/二期的小块设计，不评估其完整语义能力。
- 图例：**Adopt**＝一期直接落地；**Borrow**＝改造后落地或放二期；**Reference**＝只作设计参考；**Reject**＝不做或与硬约束冲突。

## 0. 结论速览

| 主题 | 结论 | 落点 | 一句话理由 |
|---|---|---|---|
| 每文件 facts、qualified scope、`local`、`definition`、`clean` | **Adopt** | `model` / `extract` / `index` | 已有 D28，但 cpp_ls 给出了字段级理由和测量值 |
| `FactGuard` 作为文件内 guard 表索引 | **Adopt** | `model` / `extract` / `analysis` | fact 保持小；guard 表只存“问题”，查询时按环境求值 |
| 单遍 guard sweep（按偏移合并 fact 与 directive 事件） | **Adopt** | `extract` | 简单、可测、避免 AST 嵌套不可靠 |
| 文件自身 include guard 不算条件 | **Adopt** | `extract` | 否则头文件内所有声明都变成 conditional |
| `#if` 三态求值、环境完整性、`Lookup` 四态、`Unknown` 短路 | **Adopt** | `analysis` | 与 D29/D38 完全一致，补上了“何时能确定”的规则 |
| guard 状态按 `Active / Unknown / Inactive` 查询时计算 | **Adopt** | `analysis` | 不把编译配置写进 per-file facts |
| fuzzy include（tail match、裸名拒绝、唯一 quoted 裸名例外） | **Adopt** | `workspace` / `config` / `analysis` | 无 compile_commands 时收益最大；规则比 D35 更精确 |
| `include_roots_above`（向上找 `include/`） | **Borrow** | `workspace` / `analysis` | 窄启发式；但 cpp_ls 把它排在显式 `-I` 前，我们应排后 |
| `#include_next` | **Reference** | `analysis` | 嵌入式少见，依赖 origin 记录，二期再说 |
| header context 选择顺序与失效 | **Adopt** | `workspace` / `config` | D36 只有一行，这里给出完整顺序和失效范围 |
| `[[library]]` 文件选择、`headers_only`、扩展名、深度/数量上限 | **Adopt** | `config` / `workspace` | 与 D07 一致，补上可执行的扫描规则和上限 |
| target `depends` / `[compile.include]` 子树 include | **Borrow** | `config` | 比全局 `[[root]]` 精确，但一期配置复杂度上升 |
| 编译器发现（`-E -v` / `-dM` / MSVC `INCLUDE`）与缓存 | **Borrow**（可选一期后段） | `config` / `workspace` | 系统头解析价值高；执行外部进程需超时和显式开关 |
| `auto`/`new`/临时对象/调用返回/overload 一致返回类型 | **Adopt**（规则子集） | `analysis` | 成本低、覆盖高频；不做完整重载排名 |
| `decltype`/模板替换/lambda/range adaptor/结构化绑定 | **Borrow**（二期） | `analysis` | 依赖完整表达式/模板引擎 |
| 重载排名（`Match`/`Unranked`/偏序） | **Borrow**（二期） | `analysis` | 一期只需要 arity + 返回类型一致 |
| `Known::Yes/No/Unknown(reason)` 封闭原因枚举 | **Adopt** | `model` / `analysis` | 把 D38 的 `UnknownWhy` 从字符串升级为可分支的枚举 |
| `cpp_inspect` JSON envelope、`caps`、`batch` | **Adopt**（子集） | `cmd/lwclangd` | 调试/测试/agent 入口，成本低 |
| `cpp_inspect` 的 diagnostics/sweep/rendering/format/modules 等 | **Reject** | — | 超出导航范围或依赖 cooked 渲染 |
| `MemoryReport` 分表估算 + 预算/LRU + 进程 RSS | **Adopt** | `index` / `workspace` / `app` | 直接服务 D37 和 200MB 目标 |
| 完整 cooked rendering（宏展开、include 内联、诊断映射） | **Reject** | — | D29/D30 明确不做完整预处理 |
| 进程级静态缓存（fuzzy/walk cache） | **Reject** | — | 违反 D42；应挂到 workspace/session 实例 |
| cpp_ls 的 `frees`/use-after-free、`use_filter`、modules、CUDA/UE/Ascend | **Reference / Reject** | — | 与一期导航无关或属于二期 references |

---

## 1. 每文件 facts、scope、guard、错误来源、失效

### 1.1 `FileSummary`：facts 而非结论

`crates/cpp_code_analysis/src/cache/summary.rs::FileSummary`：

```rust
FileSummary {
    path: PathBuf,
    key: SummaryKey,                 // 内容/上下文/环境/格式/reader 指纹
    declarations: Vec<DeclFact>,
    parameters: ParamsStore,         // DeclFact::parameters 的本地参数表
    macros: Vec<MacroFact>,
    includes: Vec<IncludeFact>,
    guards: SummaryGuards,
    macro_readings: Vec<MacroScopeReading>,
    use_filter: Vec<u8>,             // 标识符 Bloom filter（二期 references 用）
    modules: ModuleReading,
}
```

核心不变量（`summary.rs` 模块注释）：**只存“文件说了什么”，不存“解析结论”**。没有“这个 name 指向那个 declaration”，没有“这个类型是 int”，没有展开结果。理由是可失效性：一个 `#define` 会改变所有包含它的文件里名字的含义，存结论就得全项目重算；存 fact 只在文件自身变化时失效。

### 1.2 `DeclFact` 的关键字段

`summary.rs::DeclFact`：

| 字段 | 含义与可落地细节 |
|---|---|
| `name` | 未限定的名字（`ns::Widget` 里是 `Widget`）。 |
| `scope: Option<SmolStr>` | **声明所在 scope 的 qualified name，不含自身**：`ns::C` 表示 `ns::C::x` 的成员；file scope 为 `None`；函数体/块/lambda 里的局部也为 `None`。用字符串而不是 `ScopeId`，因为 `ScopeId` 只在当前语法树内有意义，写盘后会指错。 |
| `local: bool` | scope 链是否经过函数体/块/lambda。**`scope=None` 可能是文件级声明，也可能是局部变量**；跨文件查找必须靠这个标志跳过局部。 |
| `kind` | `Type / Function / Variable / Namespace / Other`；`enumerator: bool` 单独标记枚举常量（匿名 enum 的成员没有 scope，不能靠推断）。 |
| `modifiers` | bitflags：`VIRTUAL/OVERRIDE/FINAL/CONSTEXPR/STATIC/INLINE/EXPLICIT/DEFINED/PURE/CONST/...`。在构建时从 token 算一次，避免消费者反复搜声明文本。 |
| `type_of` / `returns` | 变量/字段/参数的类型与函数返回类型，分开存；`DeclaredType::None` 表示没写或读不到；`split_by_a_directive` 表示类型跨 `#if` 写了两个分支（不能随便取一个）。 |
| `parameters` / `variadic_parameters` | 参数表句柄 + 列表级 `...`（与参数 pack 分开）。 |
| `range` / `name_range` | 整条声明范围 vs 名字范围；跳转/重命名不能混用。 |
| `clean: bool` | **错误来源**：声明是否被 parse error 碰到（见 1.5）。 |
| `guard: FactGuard` | 所在条件区域（见 1.3）。 |
| `access` / `exported` | 类成员访问级别 / 模块导出；一期不做补全时可只存不用。 |
| `definition: bool` | 是否带 body（类/枚举有 body、函数有 compound statement）。用于“声明 vs 定义”选择。 |
| `detail: Option<Box<DeclDetail>>` | 低频字段（bases、template params、constraints、parameter defaults、using target、reflection 等）整体装箱。实测 `size_of::<DeclFact>()` 曾为 424B，486,783 条声明占 196MB（summary 的 83%），装箱后普通变量只付 8B。 |

对我们：`model.Symbol` 已有 `qualified_name`，建议再加 `ScopePath string`（`::` 连接，file scope 为空）、`Local bool`、`Definition bool`、`Clean bool`、`SplitByDirective bool`。SQLite 表可把 `local`、`definition`、`clean` 做成整数列；`detail` 类低频字段放独立表或 JSON 列，不要塞进每行固定宽度。

补充：out-of-line 定义的 scope 用**完全限定**的类名。cpp_ls 在 `sema/declarations.rs` 里把 `namespace report { Report::f() }` 记成 `report::Report`，否则 interface unit 里的 `report::Report` 与实现文件里的 `Report` 会被当成两个类，Go to Implementation 找不到定义。我们生成 `qualified_name` 时也要把 namespace 链和类 qualifier 合并，不能只用写出的 qualifier。

### 1.3 `FactGuard` 与 `SummaryGuards`：fact 只带索引

`summary.rs::FactGuard`：

```rust
enum FactGuard { Unconditional, Region(u32) }
```

- 每个 fact 只存“我在哪个条件区域里”，不存条件文本，更不存答案。
- `SummaryGuards` 每文件一份：`regions: Vec<SourceRange>`（区域条件的 span，作为区域身份）、`conditionals: Vec<ConditionalRegion>`（每个 `#if` 的分支链、`parent` 区域索引、各分支 body 范围）、`own_guard: Option<u32>`（文件自身 include guard 的区域）、`visit_once: bool`（`#pragma once`）。
- 区域按打开顺序编号，`parent` 一定小于子区域。
- **答案不在 summary 里**：区域是否进入取决于编译配置（`-D`、`-std` 决定的 `__cplusplus`、编译器预定义宏），而 summary key 不包含这些；查询时用环境求值，没环境就 `Unknown`。

### 1.4 单遍 guard sweep

`crates/cpp_code_analysis/src/sema/declarations.rs::assign_guards`。输入：按起始偏移排序的 `(&mut FactGuard, offset)`（declaration/macro/include/import 一起）、`FilePreprocessing`、输出 `SummaryGuards`。

```text
conditionals = 从 directives 构建:
    regions[i]      = 条件 span
    conditionals[i] = { branches: [GuardBranch{kind, tokens/name, body}], parent: Option<u32> }
    directives      = [ { index, close: bool, observed_by: usize } ]  // observed_by = 指令结束偏移

open = []
cursor = 0
for (guard, at) in facts_sorted_by_offset:
    while cursor < directives.len && directives[cursor].observed_by <= at:
        d = directives[cursor]
        if !d.close: open.push(d.index)
        else:
            // 畸形文件可能关掉没打开的区域；不要盲 pop
            if let Some(pos) = open.rposition(|i| i == d.index):
                open.truncate(pos)
        cursor += 1

    // 只取“已经打开且开始位置 <= fact 偏移”的最内层
    innermost = open.iter().rev().find(|i| regions[i].start_offset <= at)
    *guard = innermost.map(FactGuard::Region).unwrap_or(Unconditional)
```

要点：

- `observed_by` 用指令**结束**偏移：写在 `#if A` 同一行的声明不属于该区域。
- 畸形 `#endif` 用 `rposition + truncate`，不假设栈顶就是目标区域。
- 区域编号由 sweep 分配，必须与 `SummaryGuards.regions/conditionals` 同一份数据，不能第二次遍历重算。

查询时：`SummaryGuards::conditions_of(region)` 沿 `parent` 链由内向外走，**跳过 `own_guard`**；`visibility_of(guard, offset, macros_at)` 对链上每个条件调用 `macros_at(condition_at)` —— 注意是**条件自身所在偏移**，不是 fact 偏移。原因：`#ifndef GUARD` 后面紧接 `#define GUARD`，若按 fact 偏移查宏表，`GUARD` 已被定义，整个 guard 会被判成 `Inactive`（反向）。这是所有 include guard 都会踩的坑。

### 1.5 错误来源（error provenance）

cpp_ls 把“解析器恢复了，但这条声明不可信”做成 per-fact 位，而不是 per-file 位：

- `DeclFact.clean`（`summary.rs`，计算在 `sema/declarations.rs::Declarations::is_clean`）：
  - 收集文件内所有 `declaring_kinds` 节点，按 start 排序，记录 `(start, end, has_body, touched)`；`touched` = 是否有 parse error 与节点范围重叠。
  - 对每条 fact，用**包含 `name_range` 的最内层声明节点**的 `touched` 作为 `clean`；没有包含节点时回退到 `own_range` 是否与 error 重叠。
  - 实测（`<vector>` 闭包，279 文件、8499 声明、5388 条在解析不干净的文件里）：按文件判会丢 5388 条；按“任何包含该名字的声明节点”判会误伤 2907 条；按最内层节点只标 214 条（4%），保留 8285 条。多出的 108 条正是错误落在类型部分/template 头而非 declarator 的情况。
- `split_by_a_directive`：声明类型跨 `#if` 分支（如 `emplace_back` 返回类型在 `__cplusplus` 两分支不同），此时 `returns/type_of = None`，消费者可决定是否用渲染后的读取补。
- `CookedDiagnostic`（`summary.rs`）+ `IndexedRendering`（`index/project/mod.rs`）：cooked 渲染的 parse error 会把 range 映射回**原文件**；`unplaced` 计数表示映射不回去的错误（宏体在别的文件、paste 拼出的 token）。`unplaced != 0` 时不能声称“没有错误”。
- 对我们：一期不报告诊断，但 `clean=false` 的 fact 应在候选排序中降置信度或标 `Unknown`；`unplaced` 对应的 cooked 概念不引入，只保留 `ParseErrors` 计数/范围即可。`split_by_a_directive` 可直接进 `Symbol`，避免把跨分支类型硬取一支。

### 1.6 失效（invalidation）

- **文件修改**：只重建该文件 summary，不失效 includer（`index/watch.rs` 模块注释）。因为 summary 是 `(text, directory, config, 候选头文件是否存在)` 的函数，不含被 include 文件的宏环境；查询走实时 index，头文件替换后立刻可见。
- **文件创建/删除**：summary 记录 include 的 `resolved` 路径，这是文件系统事实。创建 `generated.h` 后，原来 `resolved=None` 的 `a.cpp` 变错。`index/watch.rs` 从**每个文件自己的 include spelling + 目录 + 配置 include paths** 枚举候选路径，与新建路径集合求交；创建在搜索顺序更前的候选会“接管”。`SummaryStore::get` 把磁盘 summary 当**候选**，使用前重新核对 include 是否仍解析到同一路径（防止 watcher 漏事件）。
- **指令变化才影响依赖者**：`session/edits.rs::directives_moved` 用 `directive_signature` 区分 `environment`（`#define/#undef/#include/#if`）与 `layout`；只有 environment 变化才 `invalidate_dependents`（`ProjectIndex::dependents_of`），丢掉依赖者的 cooked reading。普通函数体/注释/声明变化不触发。
- **忘记一个文件的读取**（`session/edits.rs::forget_the_reading`）：timeline、summary、refinement、renderings、`asked` 集合、per-file config memo 全部丢掉并重新入队。header context 切换就是调用它（`session/header_context.rs::set_header_context`）。
- **工作队列**（`index/worklist.rs::Worklist`）：两个队列，先 open 文件及其 include 传递闭包，再项目其余文件及其闭包；`seen` 去重。理由：项目列表有 10k 文件时，单队列会把用户正打开文件的 include 闭包排在最后。
- 对我们：D28 的“只更新头文件 facts”已对；需要补的是 **include 解析结果的再验证**（或文件系统 generation）和 **创建/删除文件触发的重解析**；若二期做宏展开/渲染，再引入 directive signature 门控。

---

## 2. 条件编译：`environment.rs`、已知/未知、为什么不猜 `#if`

### 2.1 环境是“查询时传入的值”，不是 summary 的一部分

`crates/cpp_code_analysis/src/index/environment.rs` 明确三个来源：

```text
编译器预定义宏（-dM，一次询问）
命令行 -D / -U（compile database 或配置）
当前文件在当前位置之上的 #define/#undef（summary 的 MacroFact）
```

**头文件里定义的宏不在其中**：未出现的名字是 `Lookup::Unanswered`，不是 `Undefined`。否则 `#ifdef NT_INCLUDED` 会在包含它的头文件里被错误判成 false，隐藏真实代码。只有环境声明“完整”（`MacroValues::is_complete()`，即编译器预定义 + 命令行 + 当前文件都已知）时，未出现名字才是 `Undefined`（按标准为 0）。

`crates/cpp_toolchain/src/preprocess/condition.rs::Lookup` 四态：

| Lookup | `defined(NAME)` | `#if NAME` | 何时返回 |
|---|---|---|---|
| `Defined(&MacroDef)` | true | 读宏体求值 | 表里有完整定义 |
| `DefinedWithoutAValue` | true | `Unknown` | 知道是宏，但当前表没有可求值的 body（如只有宏事实、没有 body 文本） |
| `Undefined` | false | `0` | 表是完整的，且没有该名字 |
| `Unanswered` | `Unknown` | `Unknown` | 表不完整（只读了一部分程序/没有编译器预定义） |

`Value` 只有 `Known(i128)` / `Unknown`。求值规则：

- `defined(NAME)` 查 `is_defined()`，`None` → `Unknown`。
- 裸 `Identifier`：`Undefined → 0`；`DefinedWithoutAValue → Unknown`；`Unanswered → Unknown`；`Defined → macro_value`（单整数 body 或单标识符 alias 链）。
- `&&`/`||` 短路且**未知可被另一侧决定**：`Unknown || 1 = true`，`Unknown && 0 = false`；`Unknown || 0 = Unknown`，`Unknown && 1 = Unknown`。cpp_ls 实测：不做这条会丢掉 nlohmann/json 里 95 个测试文件的 `JSON_HEDLEY_LIKELY`。
- `__has_include` 等 builtin 的 `None`（没人能回答）→ `Unknown`，不是 `false`。
- `defined(__has_include)` 为 true（builtin 运算符是预定义宏）；`defined(int)` 为 false（关键字不可能是宏名）。
- 单个数字 token 的 `#if 0` / `#if 1` 直接决定，不碰宏表；**不推广到** `#if 0 && FOO`（需要 parse）。
- 解析缓存优化（`guard.rs::Branch::an_expression_holds`）：只有“函数式宏调用”会改变 `#if` 的 parse（对象式宏名在 `eval` 里查表即可）；`defined`/builtin 后的 `(` 不是调用。因此大多数条件可 parse 一次并保留。这是性能项，不是正确性项。

### 2.2 分支与 guard 的三态

`crates/cpp_toolchain/src/preprocess/guard.rs`：

```rust
enum Visibility { Active, Inactive, Unknown }
```

`Region::visibility(macros) -> Option<bool>`（区域是否被编译）：

```text
unknown_before = false
for (i, branch) in branches:
    h = branch.holds(macros)          // Some(true/false) / None
    if i < active_branch:
        if h == Some(true):  return Some(false)   // 更早分支已选中
        if h == None:        unknown_before = true
        continue
    if i > active_branch: break
    if h == None:    return None
    if h == Some(false): return Some(false)       // 本分支自身不成立，确定不编译
    if unknown_before: return None                // 本分支成立，但更早分支可能被选中
    return Some(true)
```

`Guard::visibility(macros)` 沿嵌套链：任一区域 `Some(false)` → `Inactive`；否则任一 `None` → `Unknown`；否则 `Active`。外层 `#if 0` 优先于内层未知：内层未知也仍是 `Inactive`。

`crates/cpp_toolchain/src/preprocess/environment.rs::a_branch_is_taken` 是 include 图 walk 的入口决策，只回答 `#ifdef NAME` / `#ifndef NAME`，其他返回 `None`；`guard.rs::Branch::holds` 在查询时仍会对有宏表的 `#if` 做完整表达式求值（2.1 的 `eval`），但表不完整或表达式无法决定时返回 `None`。两条路径都不猜。模块注释说明理由：

> 一个分支被错误地判成 dead，会丢掉真实存在的 `#define`；被错误地判成 live，只会保留一个可能遮蔽更好定义的 `#define`。只有环境**确定**的答案才转成决定。

这就是“为什么永远不猜 `#if`”：`#if X > 2`、`#if defined(X) && ...` 需要 body 或分支顺序，猜错会静默删代码；编辑器必须保留所有分支（`Guard` 是 region 列表而不是布尔），只把确定不编译的标成 `Inactive`。

`Visibility` 的消费者语义（`guard.rs`）：

- `is_reachable() = !Inactive`：补全/查找用，`Unknown` 仍可见。
- `is_diagnosable() = Active`：诊断只在确定编译的分支报。

### 2.3 文件自身 include guard 不是条件

`crates/cpp_toolchain/src/preprocess/guards.rs`：

- `#pragma once` 只在 `condition_depth == 0` 时算数；`#if 0` 里的 `#pragma once` 不算。
- 宏 guard 必须是文件**第一个** depth 0 的条件区域，且区域前**没有代码**（注释、指令不算代码）；紧接的下一条指令必须是 depth 1 的 `#define NAME`，且名字与 `#ifndef NAME` 相同。
- 代码前有声明、`#ifndef A/#define B`、缺少 `#define`、`#define` 嵌套更深，都判 `Guard::None`。
- `Guard::Macro(name)` 只有在 `name` 已定义（且由该头文件定义）时才阻止第二次访问；`#pragma once` 无条件阻止。
- `FileGuard.defines` 记录该文件顶层定义的所有宏名，供第二次访问被跳过时恢复宏环境。

`SummaryGuards.own_guard` 存这个区域索引；`conditions_of` 跳过它。否则 `<string>` 整个 body 在 `#ifndef _GLIBCXX_STRING` 里，所有声明/`#include` 都被判成 conditional，跨文件查找全变 `ConditionalCompilation`（cpp_ls 实测 `<string>` 闭包“每一条跨文件答案”都中招）。

### 2.4 映射到我们的 Active / Unknown / Inactive

| cpp_ls | 我们 | 何时 | 消费者 |
|---|---|---|---|
| `Visibility::Active` | `Active` | 链上所有区域确定 true | 正常候选、可诊断（若将来做） |
| `Visibility::Unknown` | `Unknown` | 没有区域确定 false，但至少一个区域 `None` | 保留候选，标低置信度；不删代码 |
| `Visibility::Inactive` | `Inactive` | 任一区域确定 false | 保留在 facts 中，排序最后；不删除 |

落地要点：

1. `extract` 只产出 `Guard` 表 + 每 fact 的 `Region` 索引（存问题）。
2. `analysis` 用 `Facts` + 当前环境（编译器预定义、`-D/-U`、文件自身宏）在查询时求值；无环境 → `Unknown`。
3. `#define` 在 `Unknown` 区域不能直接丢掉：编译器总会走其中一个分支，名字大概率仍被定义。cpp_ls 用 `MacroFact::settles_the_name` 标记“无论走哪支，这个名字都是宏”（如 `#ifndef NAME/#define NAME`，或 `#if A/#define NAME 1/#else/#define NAME 2`）；`#undef` 是镜像。我们可在宏 fact 上加 `Settles bool`，或至少在“宏是否存在”查询里对 `Unknown` 区域保守返回“可能定义”。
4. `Inactive` 区域里的 `#define` 才可安全地从该环境的宏表移除（cpp_ls 的 `dead_macros` 由 unit walk 计算后传入 indexer；我们一期没有 unit walk，可在查询时按 guard 过滤）。
5. 性能：cpp_ls 在 unit walk 内把 guard 答案按 `(region, branch)` 缓存，宏表 generation 变化时清空（不能只按 region 缓存：同一区域的不同分支答案不同）。我们若在一次查询/一次 include 闭包遍历里反复求值，可用同样的 per-query memo，key 至少 `(region, branch, env_hash)`。

---

## 3. include 解析、fuzzy、头文件语言/上下文

### 3.1 精确解析顺序

`crates/cpp_toolchain/src/include/mod.rs::IncludeResolver::resolve`：

```text
if form == Macro:                  return Unresolved(searched=[])   // #include HEADER 不猜
if target 是绝对路径:              存在则 Resolved(LocalDirectory)，否则 Unresolved

candidates = []
if form == Quote && !is_next:
    candidates += including_dir / target                      (LocalDirectory)
if form == Quote && !is_next:
    for root in include_roots_above(including_dir, target):   // 最多 6 层祖先，找 include/ 子目录
        candidates += root / target                           (LocalDirectory)
for (i, inc) in config.include_paths:                         // 顺序敏感，用户路径先于系统
    if is_next && i < skip_through: continue
    candidates += resolve_working_dir(inc) / target           (SearchPath(i))
for c in candidates: if exists(c) return Resolved(c)
// 所有精确候选失败后才 fuzzy
```

细节：

- 引号 include 先搜当前文件目录；尖括号不搜（避免系统头误撞项目同名文件）。
- `#include_next` 从当前文件被找到的位置之后继续（`FoundIn::SearchPath(i)` → skip `i+1`；`LocalDirectory` → skip 0）。
- 相对 `-I` 相对编译工作目录，不是相对文件。
- `existing()` 在大小写不敏感平台先试原路径，再试全小写路径（跨平台 checkout 常见）。
- `Unresolved { name, searched: Vec<PathBuf> }` 保留所有试过的候选，供“找不到头文件”提示；不是错误。
- `Resolved { file, path, found_in: LocalDirectory | SearchPath(i) }`；`found_in` 供 `#include_next`，也供区分项目头/系统头。
- **顺序陷阱**：cpp_ls 把 `include_roots_above` 推断出的目录放在显式 `config.include_paths` 之前（注释里也承认曾导致 `<vector>` 被项目 `include/vector` 抢走，后来只对 quoted 生效）。我们应把显式配置的 roots 放前、推断目录放最后，或直接不启用推断。

### 3.2 fuzzy tail match

`crates/cpp_toolchain/src/include/fuzzy.rs::FuzzyIndex`：

- 索引：对 root 做 DFS，`MAX_DEPTH = 8`，`MAX_FILES = 200_000`；跳过目录名（小写）`build/out/.git/.svn/cmakefiles/node_modules/target/.cache/cmake-build-debug`。按“最后一个路径组件的 lower-case”建 `HashMap<String, Vec<PathBuf>>`。
- 匹配：把 include 拼写按 `/` 和 `\` 切分、去掉空段和 `.`、全部小写；**少于 2 段（裸文件名）直接拒绝**。取最后一段查表，再对候选做“从尾部逐组件完全相等”的过滤；按路径组件数升序（最浅优先），再按路径字典序。
- 唯一裸名例外：`the_only_file_named(written)` 仅当 root 下恰好一个同名文件时返回；**只用于 quoted include**。尖括号 `<vector>` 永不走裸名匹配。
- 触发条件：所有精确候选都失败后，且 `config.fuzzy_includes == true` 且 `config.root` 存在。`fuzzy_includes` 缺省值 = **没有 compile database 时开启**，有 database 时关闭。
- 记录为 `FoundIn::LocalDirectory`（因为答案来自“文件在哪”，不是某个搜索目录）。
- 索引是**进程级静态缓存**（`OnceLock<Mutex<HashMap<PathBuf, Arc<FuzzyIndex>>>>`），且直接读 `std::fs`，不走 session 的 `FileProvider`/overlay。我们应把索引挂到 workspace/session 实例（D42），并明确 overlay 不参与 fuzzy（或按需重扫）。

### 3.3 深度/数量上限汇总

| 位置 | 常量 | 值 | 用途 |
|---|---|---:|---|
| fuzzy 索引 | `MAX_DEPTH` / `MAX_FILES` | 8 / 200,000 | 防全盘扫描 |
| include 图遍历 | `MAX_INCLUDE_DEPTH` | 64 | 防 include 环/深链 |
| 跨文件可见性 | `MAX_VISIBILITY_DEPTH` | 128 | 防病态图 |
| 向上找 `include/` | `LEVELS` | 6 | 防 checkout 在盘根 |
| 库文件扫描 | `MAX_DEPTH` / `MAX_FILES` | 12 / 20,000 | 防 SDK 根是整块盘 |
| 类型推导 | `MAX_TYPE_DEPTH` / `MAX_NESTED_TYPE_DEPTH` | 24 / 8 | 防递归/成员环 |
| 类型答案缓存 | `MAX_TYPE_ANSWERS` | 8,192 | 每 index 上限 |

### 3.4 头文件语言与 header context

**语言**（`crates/cpp_toolchain/src/include/config.rs::CompilerConfig::language_for`），优先级从高到低：

1. `stated_language`（session 已根据 program/client 算好的答案）。
2. compile database 中该文件自己的 `-std=`。
3. 项目 `[compile] standard`（只接受与扩展名同族的 `-std`：`.c/.i` 不能吃 C++ 标准）。
4. `[compile] extra_args` 里的 `-std=`。
5. 相邻源文件（同 stem 的 `.c/.cpp/...`）的 compile command 中**明确写出的 family**（仅对不自己声明 family 的 `.h` 等；且 `.c` 不吃 C++ 标准）。
6. `.c/.i` 扩展名 → C。
7. 否则 `permissive`。

`.h` 不按扩展名猜 C；独立打开时按上述证据，没有证据才 permissive。`states_its_own_family` 只对 `.c/.cpp/.hpp` 等返回 true。

**header context**（`session/units.rs::the_unit_that_reads`、`session/header_context.rs::header_context_sites`）：

```text
1. 读者本次选择（session override，持久化到 .cppls/header_context.json）
2. [header_context] 配置映射（header 相对路径 -> source）
3. 同目录同 stem 的源文件，扩展名顺序 cpp, cc, cxx, c++, c
4. include 图的 includer：按层 BFS，每层按路径排序，取第一个“可作为根”的文件
   （根 = 在项目文件列表中，且有 compile command 或没有任何 includer）
5. 都没有 -> None
```

- 选中 context 后，header 的 include paths、defines、语言、cooked rendering、summary、refinement 全部属于该 TU；切换 context 调 `forget_the_reading` 丢弃并按新环境重排。
- `HeaderContextOrigin` 记录来源（Choice/Configuration/Sibling/Includer），`FileContext` 可整体报告“为什么这个文件被这样读”。
- 对我们：一期可只实现 2→3→4 的静态顺序，不持久化读者选择；把 `[header_context]` 放进 `.lwclangd.toml`。关键是**不要把 `.h` 按扩展名当 C**，且 header 的 include/defines 应来自选中的 TU，而不是 header 自己。

---

## 4. 库 root、编译器发现与缓存

### 4.1 `[[library]]` 与文件扫描

`crates/cpp_toolchain/src/project/config.rs::LibrarySection`：

```toml
[[library]]
name = "widgets"
path = "E:/SDK/widgets"        # 绝对或相对 workspace
includes = ["include"]         # path 下的头文件目录；空 = path 本身
modules = ["src"]              # path 下的 .cppm 目录；空 = path 本身
defines = ["WIDGETS_STATIC"]
headers_only = true            # 默认 true
```

- **没有 `priority` 字段**。库的 include/defines 只对 `[[compile.target]]` 中 `depends = ["widgets"]` 的目标可见；`[compile].include` 的子树规则和 target 是同一机制（`targets_for`）。
- 多 target 匹配同一文件时按 `sources` 模式的具体程度排序（`*` 匹配一个组件，`**` 任意多组件，大小写不敏感）；越近的 include 越靠前。
- 依赖库的 include 目录被 prepend 到该文件搜索路径（`for_file_with`），且去重。

文件选择（`crates/cpp_code_analysis/src/session/mod.rs::library_files_to_read`）：

```text
roots = headers_only
    ? library.include_directories() ++ library.module_directories()
    : [library.root()] ++ library.include_directories() ++ library.module_directories()
sort + dedup
DFS depth <= 12，全局 found.len() < 20_000
wanted:
  headers_only: ext in {h,hpp,hxx,h++,inl,ipp} 或 cppm
  else:          is_a_source_file(path)（项目 source 扩展名 + extra_extensions）
missing directory -> skip（不报错；discovery 层已报告配置问题）
```

- 默认只读“导出面”：头文件 + module interface；`headers_only=false` 才走库根读实现文件（`.cpp` 等）。
- 库文件会加入项目文件列表（`session/lifecycle.rs`），与 workspace 文件一起索引。
- 实测/文档：`headers_only=false` 会显著增加冷启动文件数；这是默认关闭的原因。

**与我们的 `[[root]]` 对照**：

| 能力 | cpp_ls | 我们当前 map | 建议 |
|---|---|---|---|
| 根类型 | `[[library]]` + `[[compile.target]]` | `[[root]]`（kind/priority） | 保留 `[[root]]`；`priority` 是我们的扩展，cpp_ls 无对应 |
| 默认只头文件 | `headers_only=true` | D07 已定 | 已覆盖 |
| 源码 opt-in | `headers_only=false` | 已定 | 已覆盖 |
| 头文件扩展名 | h,hpp,hxx,h++,inl,ipp + cppm | 未列 | Adopt 明确列表 |
| 扫描上限 | 深度 12 / 20k 文件 | 未定 | Adopt |
| 库 include 可见性 | 仅 `target.depends` 的 target | 全局 root + priority | 一期保留全局 + priority；二期可加 target `depends` |
| 空 `includes` | 使用 `path` 本身 | 未明确 | Adopt：空 = root 本身 |
| 子树 include 规则 | `[compile.include]` 按路径前缀 | 无 | Borrow（便宜且实用） |

### 4.2 编译器发现

`crates/cpp_toolchain/src/include/toolchain.rs`：

- 发现顺序（`discover_with` 文档）：项目显式（`[compile] compiler` > compile database > CMakeCache）→ `CXX` → `CC` → 平台默认（Windows MSVC）→ 安装器常见路径（`Program Files` 下的 LLVM 等）→ `PATH` 上的 `clang++/g++/c++/...` → 无编译器时退回系统头目录。
- 询问方式：`-E -v` 解析 `#include "..." search starts here:` / `#include <...> search starts here:` / `End of search list.`；`-dM` 取预定义宏；`--version` 取版本。**不把 `-D/-U/-std` 传给发现过程**（它们改变语义而非位置，避免宏环境进入 summary key）。
- MSVC：`cl` 没有 `-v`，从 `INCLUDE` 取头目录；直接设 `INCLUDE` 环境跑 `cl`（约 50ms），比 `vcvars64.bat`（约 1.3s）快。`Output` 同时保留 stdout/stderr 和退出码（`cl` 的退出码 1/2/4 有区别）。
- 缓存：`CachedCommands` 位于 `CommandRunner` 边界，key = 程序路径 + 参数 + 调用方传入环境 + **编译器文件身份**（size、mtime 纳秒、created、Unix dev/ino/ctime、Windows creation/last_write/attributes、文件头尾各 4KB 内容）+ 编译器读取的环境变量（`PATH, CPATH, CPLUS_INCLUDE_PATH, C_INCLUDE_PATH, INCLUDE, LIB, LIBRARY_PATH, SDKROOT, VCINSTALLDIR, WindowsSdkDir, VCToolsInstallDir`）。命中则不启动进程；解析仍执行。
- 成本：一次 `-E -v` 实测约 84ms；`Session::open` 因 3–4 次编译器调用曾 141ms，缓存后避免。
- 文档明确：**语言查询期间不运行编译器进程**；发现结果缓存，session 内复用。

**对我们**：

- 建议加可选 `[compile]` 段（或 `[toolchain]`）：`compiler = "auto" | "path"`、`standard`、`args/extra_args/remove_args`、`fuzzy_includes`（缺省 = 无 compile database 时开）。
- 一期先做“内存缓存 + 每 session 一次询问”，超时（例如 2s）、失败回退到无系统头；磁盘缓存可二期，key 至少包含编译器路径 + 文件大小/高精度 mtime + 环境变量；不要用整秒 mtime（cpp_ls 专门指出会漏掉同尺寸替换）。
- 安全/平台：执行外部编译器需要显式开启或至少可关闭；Windows 下 `cl` 需要构造 `INCLUDE`，不能依赖用户从开发者命令行启动编辑器。不要 shell 拼接参数。
- 与 D10 的关系：`compile_commands.json` 仍只提取 include/defines/std；编译器发现是它的补充，不是替代。

---

## 5. 类型推导、名字解析、Known、cpp_inspect、内存报告

### 5.1 `Known<T>` 三态与封闭原因

`crates/cpp_code_analysis/src/sema/symbol.rs::Known`：

```rust
enum Known<T> {
    Yes(T),
    No,                       // 确定不存在
    Unknown(UnknownReason),   // 不知道，且带原因
}
```

`UnknownReason`（封闭枚举，新增来源会让所有 match 编译失败）：`MacroExpansion(name)`、`ConditionalCompilation`、`UnresolvedInclude`、`UnresolvedModule`、`DependentName`、`UnexpandedTemplate`、`UnparsableName`、`IncompleteMacroContext`、`NotDeclaredHere(name)`、`Ambiguous(name)`、`Undef` 等。`No` 与 `Unknown` 的区别是硬规则：`No` 才能说“没声明”，`Unknown` 必须闭嘴。

`Known::map` / `then_unknown` 保留 `No` 不被变成 `Unknown`：一个问题已经有确定答案时，后续细化失败不应把它变不确定。

对我们：`model` 里用 `Kind uint8 + Reason uint16 + Detail string`（或 `UnknownReason` 结构体）替代 `UnknownWhy string`；hover 直接按 reason 给一句话。原因值建议至少覆盖：`MacroExpansion`、`ConditionalCompilation`、`UnresolvedInclude`、`UnparsableName`、`IncompleteMacroContext`、`NotDeclaredHere`、`Ambiguous`、`DependentName`、`UnsupportedExpression`。

### 5.2 类型引擎的形状与边界

`crates/cpp_code_analysis/src/index/project/type_of.rs`：

- 入口 `type_of_expression_memoed`，`TypeMemo` 在一次请求内共享；memo key = `(normalized path, range.start, range.end, syntax kind, text)`（同一拼写在类内/类外是两个问题；模板里的 `T` 与文件级 `T` 不同）。
- 深度上限 `MAX_TYPE_DEPTH = 24`（为宏展开后的深层括号链从 8 提高；`MAX_NESTED_TYPE_DEPTH = 8` 用于成员类型链）；答案缓存 `MAX_TYPE_ANSWERS = 8192`。
- 基本形状：`a name`（声明类型）、`this`（外层类）、`a.b` / `a->b`（递归求 `a` 类型 → 查成员 → 读成员 `type_of`）。调用、解引用、下标、算术等需要“计算类型”的走更后面的分支，否则 `Unknown(UnknownType(spelling))`。
- `auto` 规则（`deductions.rs` / `type_of.rs::auto_substituted`）：
  - `auto n = count()` → 初始化表达式类型；`const auto& r = n` → 保留写在外面的 `const`/`&`；`auto* p = x` 要求 `x` 是 pointer，否则 `Unknown`；`auto&&` 因值类别无法从类型判断，直接 `Unknown`（不猜）。
  - `auto x = Widget{}` / `auto z = std::vector<int>()` → 类型名（花括号/函数式临时对象）。
  - `auto y = x.back()` → 成员函数返回类型，按成员声明所在类的 template 实参替换（如 `std::string` 的 `_Elem` → `char`）。
  - `for (auto x : v)` → range 的 element（数组、容器、`pair` 等）；`auto` 结构化绑定、generic lambda 参数、range adaptor 属于更后面。
  - `decltype(auto)` → 表达式的类型本身；`decltype(expr)` 单独处理（二期）。
  - 保留 alias 拼写（`auto a = q;` 其中 `q` 是 alias → 用 alias 拼写展示）。
- `new T` / `new T[n]` → `Pointer(T)`（`new_expression_allocates` 取 `TypeId` 子节点，去掉数组后缀）。
- 函数调用（`calls.rs`）：
  - lambda / 函数指针 / `operator()` / 重载集。
  - `std::move` / `std::forward`：只认**限定拼写**（`std::move`、`::std::move`），未限定的 `move(x)` 可能是项目自己的函数，不特殊处理。
  - 重载集：`the_return_the_overloads_agree_on` —— 过滤 deleted；只丢弃“确定不可行”的候选（`conversion_to == Refused`），不确定的保留；对每个幸存者取返回拼写，代入调用处写出的 template 实参；若幸存者返回类型一致 → 该类型，否则 `None`（交给 overload ranking 或 `Unknown`）。`std::to_string` 五个重载、`std::get<int>` 两个重载都靠这条。
  - 工厂表（`the_factory_the_call_names`）：仅按 callee 最后一段名字匹配 `make_shared → shared_ptr`、`make_unique` / `make_unique_for_overwrite → unique_ptr`；不是相似名不猜。
  - smart pointer `->`：`the_pointee_of_a_handle` 优先用 `element_type` alias（`shared_ptr<Node>` → `Node`）并做 template 实参替换；失败再走 `operator->` 的返回类型，沿基类链（`shared_ptr` 的 `operator->` 在 `__shared_ptr_access` 两层基类上），替换基类自己的 typedef；有深度上限。
- 成员查找（`members.rs`）：`object.member` → 求 object 类型 → 取 class → `members_of` 查 own + 基类（基类链**查询时走，不存**；理由：基类成员变化只需重查，不会让 derived 的 summary 过期）；同名来自两个基类都列出并标 `ambiguous`，不丢；访问控制只用于补全过滤，查找仍可返回 private（跳转到可见声明与“能否写出这个名字”是两回事）。基类链有 `MAX_NESTED_TYPE_DEPTH` 上限；无法列出的基类进 `unlisted`。
- 跨文件定义选择（`queries.rs::definition_across_files`）：先去掉 `DeclKind::Other` 的同义声明（如 `using std::cout;`）如果存在真实声明；多个候选中若只有一个 `definition` → 选它；多个类型定义（模板主模板 + 特化）→ 取 template 参数最多的主模板；否则 `Ambiguous`。
- 重载排名（`sema/overload.rs`）：`Match { Exact, Promotion, Conversion, Unranked, NotViable }`；`Unranked` 表示参数类型未知，既不胜也不负（不能因未知把真实候选删掉，也不能让它赢过已知 Exact）；可行候选按“每个参数都不差于对方且至少一个更好”的偏序；平局时非模板胜模板、更特化模板胜、使用参数更少者胜（`f(int)` 胜 `f(int,int=0)`）；仍平局 → `Ambiguous`。**这是给诊断/检查用的**，导航一期不需要。

### 5.3 一期 vs 二期

| 能力 | 一期 | 二期 | 说明 |
|---|---|---|---|
| 声明类型 lowering、declarator 包裹、qualifiers | Adopt | | 已在 map 5.3 |
| `auto`/`__auto_type` 从初始化推导（含 `const auto&`、`auto*` 拒绝、`auto&&` unknown） | Adopt | | 低成本高收益 |
| `new T` → `T*`、`T{}`/`T(args)` 临时对象、cast | Adopt | | 规则短 |
| 函数返回类型（声明/尾置返回）；函数指针返回 | Adopt | | 已在 map 5.3 |
| 重载集“所有可行候选返回类型一致才给类型” | Adopt | | 不做排名也能覆盖大量 `auto x = f()` |
| `std::move/forward` 身份函数 | Adopt（小表） | | 只认限定拼写 |
| `make_shared/make_unique` 工厂表 | Adopt（小表） | | 仅最后一段名字 |
| `shared_ptr/unique_ptr` 的 `element_type` 与 `operator->` | Borrow（一期后段/二期） | | 需要 alias 替换；可先做 `element_type` 直接成员 |
| 成员查找（own + 单继承基类链，查询时走） | Adopt | | 已在 map 5.4，补“不存基类闭包” |
| range-for element、结构化绑定、lambda、range adaptor | | Borrow | 依赖更多表达式/模板 |
| `decltype` / `decltype(auto)` | | Borrow | 表达式类型成熟后再做 |
| 模板实参替换、类模板成员、`CTAD` | | Borrow | 二期/三期 |
| 完整重载排名（`Match`/`Unranked`/偏序） | | Borrow | 一期只做 arity + 返回一致 |
|  deduced return type from body（`auto f(){return x;}`） | | Borrow | 需要读 body 的 return 表达式 |
| `Known` 封闭原因枚举 | Adopt | | 直接改进 hover/unknown |

### 5.4 `cpp_inspect` JSON 与调试入口

`crates/cpp_inspect/src/main.rs` + `docs/inspect.md`：

- 成功 envelope：`{"schema":1,"ok":true,"command":"hover","answer":{...}}`；失败：`{"schema":1,"ok":false,"error":{"code":"failed","message":"..."}}`。`schema` 只在 envelope 形状变化时变；`command` 在成功响应（含 batch）中出现。退出码：0 有答案，2 命令无法运行，3 worker panic。
- 位置：`--at <byte>` / `--needle <text>`（`--occurrence/--last/--shift`）/ `--line/--col`（1-based byte column）。
- `caps`：机器可读命令列表（命令名、summary、是否需要位置、参数名/类型、全局选项），是 agent/脚本的发现入口。
- `batch`：stdin 每行一个 JSON 请求，输出每行一个响应；同一 project/file/mode/database 复用 session；坏请求只影响该行。
- 命令集合：`type/hover/define/members/macro/complete/facts/inlay/diagnostics/summary/tree/grep/inactive/rendering/format/stats/sweep/modules/caps/batch`。
- `--project/--file` 用项目索引；`--index` 全量；`--cook` 才构建渲染；`--fixture name=text` 写临时项目；`--time` 打 stage 计时到 stderr；DB 用 `inspect.db` 与 server 缓存分开，避免共享 generation。

**建议**：在 `cmd/lwclangd` 加 `lwclangd query`（或 `inspect`）子命令，采用同样 envelope，一期只实现：

```text
type, hover, define, members, macro, facts, summary, inactive, tree, grep, stats, caps, batch
```

不实现 `diagnostics/sweep/rendering/format/modules/inlay/complete`（依赖 cooked/诊断/补全，超范围）。`--fixture` 和 `batch` 对测试/agent 很有价值，建议一期就做；DB 用独立只读连接或单独 db，避免与 server 写连接竞争。

### 5.5 内存报告与预算

`crates/cpp_code_analysis/src/cache/memory.rs::MemoryReport`：

- 分表估算：`vfs`（文件文本+行索引）、`summaries`、`cooked`、`definitions`、`units`、`renderings`、`views`、`bookkeeping`、`walk_cache`、`prefetched`、`index tables`（names/scope postings、edges、member lists、memos）等；每个数字标明计数方法：`size_of` 结构体 + 堆字符串/数组，**不包含** allocator overhead、HashMap spare capacity；因此报告通常小于 RSS，差值本身是“slack”数据（碎片/超配）。
- `total()` 把各表相加并减去 `shared_timeline_bytes`（同一 `Arc<TranslationUnit>` 被两个表同时持有，实测 40.4MB+46.6MB 但进程只占 47MB，报告曾算成 87MB）；`total_with_the_process()` 再加进程级 walk cache。
- LSP 扩展 `cppls/memoryReport`：返回 `{report, totalBytes, processId, generatedAtMs, version, workspace, processMemory, text}`；`processMemory` 是 OS 侧 RSS，与估算并列，便于和任务管理器对比；不广告 capability，客户端知道才调；同时把单行 `Display` 写日志。
- 预算/上限（`cache/cache_lru.rs`）：
  - renderings：8 条 / 64MB；views：8 条 / 64MB（估的是 rowan tree，树约为文本 8–24 倍）；rendering views：4 条 / 256MB；macro environments：16 条 / 64K 名字；effects：4096 条。
  - `DEFAULT_COOKED_BUDGET_BYTES = 256MB`（`index/project/mod.rs`）；超出按字节淘汰。
  - summary byte budget（`session/memory.rs::enforce_the_summary_budget`）：从最大的 summary 开始丢，但**保护**打开文件、本 session refined 的文件、仍在队列中的文件、上次 pass 之后 parse 过的文件。
  - `MAX_TYPE_ANSWERS = 8192`、`MAX_TYPE_DEPTH = 24`、`MAX_NESTED_TYPE_DEPTH = 8`。

**对我们**：Go 的 `unsafe.Sizeof` + 字符串/切片 backing 估算同样可行；但不要照搬 256MB/64MB（我们目标稳态 ≤200MB）。一期至少做：

1. 每个缓存表有 `(entries, maxEntries, bytes, maxBytes, evictions)` 计数；
2. 打开文件语法树缓存按字节 LRU（例如 8 个 view / 32–64MB，按我们的 200MB 目标调）；
3. 查询级 `TypeMemo` 有条目上限（例如 4096–8192），跨请求不保留或只保留小表；
4. `runtime.MemStats`（HeapAlloc/HeapInuse）+ OS RSS（Linux `/proc/self/statm`，Windows `GetProcessMemoryInfo` via `syscall.NewLazyDLL`，不引入 cgo）并列输出；
5. `lwclangd stats` 或 LSP 扩展方法（可选）打印分表 + RSS；CLI `query stats` 复用。

---

## 6. 与当前 `IMPLEMENTATION_MAP` 的差异

### 6.1 已覆盖（无需重做）

| map 决策 | cpp_ls 对应 | 结论 |
|---|---|---|
| D28 每文件 facts、不存跨文件结论 | `FileSummary` 模块注释 | 已覆盖；补字段（clean/local/definition/split） |
| D29 guard 偏移扫描、Active/Unknown/Inactive、不丢分支 | `Guard`/`Visibility`/`GuardStack` | 已覆盖；补“条件在自身偏移求值”、`own_guard`、sweep 细节 |
| D30/D31 宏分类、blank reparse | cpp_ls 走完整 cook，不是同一路线 | 已覆盖；不引入 cook |
| D32 类型模型、UnknownWhy | `Known`/`UnknownReason`、`ComputedType` | 已覆盖；把原因变枚举 |
| D34 候选排序 | cpp_ls 用 visibility + definition + overload，排序较少 | 已覆盖；补 definition/primary template 规则 |
| D35 include 顺序、tail match、拒绝裸名、Windows 大小写 | `IncludeResolver`/`FuzzyIndex` | 已覆盖；补 quoted 唯一裸名、`searched`、上限 |
| D36 header 语言/上下文 | `language_for`/`the_unit_that_reads` | 已覆盖；补完整顺序与 `.h` 不猜 C |
| D37 内存策略 | `MemoryReport`/LRU/预算 | 已覆盖；补测量与预算 |
| D38 Known 三态 | `Known<T>` | 已覆盖；补封闭 reason |
| D07 库 root 默认 headers_only | `LibrarySection` | 已覆盖；补文件选择/上限/扩展名 |
| D09 `.lwclangd.toml` | `.cppls.toml` | 已覆盖；可借 section-by-section 报错 |

### 6.2 新增可落地细节

- `FactGuard` 是**文件内 guard 表索引**，不是内联条件；`SummaryGuards` 存 regions/conditionals/parent/own_guard/visit_once。
- `assign_guards` 的单遍 sweep（`observed_by`、`rposition+truncate`、最内层 open 且 start <= fact）。
- 查询时条件在**条件自身偏移**求值；`conditions_of` 沿 parent 链并跳过 `own_guard`。
- include guard 识别规则（pragma once depth 0；首个 depth 0 `#ifndef` + 紧邻 depth 1 `#define` 同名；前无代码）。
- `Lookup` 四态 + `is_complete` + `Value::Unknown` 短路规则；无环境/不完整环境 → `Unknown`。
- `a_branch_is_taken` 只决定 `#ifdef/#ifndef`；`#if` 表达式由 `Branch::holds` 在宏表可用时求值，否则 `None`。
- fuzzy 索引细节：按 last component 建表、深度 8/20 万文件、跳过 build 目录、最浅优先、quoted 唯一裸名例外、`fuzzy_includes` 默认仅无 DB 开启。
- `include_roots_above`（6 层，quoted only）；注意我们应把它排在显式 include 之后。
- `Unresolved.searched`；`Resolved.found_in`；`#include_next` 的 origin 语义。
- header context 顺序：override → `[header_context]` → sibling（cpp/cc/cxx/c++/c）→ includer BFS 到根；切换 context 的失效范围。
- 库扫描：扩展名列表、深度 12、总文件 20k、空 includes = root；库 include 只对 target `depends` 可见。
- 编译器发现顺序、`-E -v` 解析标记、`-dM`、MSVC `INCLUDE`、`CachedCommands` 的 key 组成。
- `DeclFact.clean` 的“最内层声明节点包含名字”规则及实测比例；`split_by_a_directive`；`CookedDiagnostic` + `unplaced`（若未来 cook）。
- `definition` 标志与跨文件选择：去同义 `Other`、唯一 definition 优先、多类型定义取主模板。
- `auto` 细节：`const auto&` 保留 qualifiers、`auto*` 校验、`auto&&` unknown、`new T`、临时对象、`for(auto x:v)`。
- 重载集“返回类型一致”规则；`Unranked` 语义；`Match` 偏序（二期）。
- smart pointer：`element_type` alias 优先、`operator->` 沿基类、template 实参替换。
- `Known` 封闭原因枚举。
- `cpp_inspect` envelope、`caps`、`batch`、独立 DB。
- `MemoryReport` 分表估算 + overlap 减法 + 进程 RSS + 预算保护规则。
- 失效：文件创建/删除的 include 重解析、stored summary 的 include 再验证、directive signature 门控 dependents、worklist 双队列、summary budget 保护。

### 6.3 过度/不适用（Reference 或 Reject）

- 完整 cooked rendering：include 展开、宏展开、`#`/`##`/`__VA_OPT__`、诊断映射、`IndexedRendering`、`unplaced`。我们的 D29/D30 明确不做完整预处理；只保留 `clean` 与 `split_by_a_directive` 即可。
- 完整 C++ 语义：模板实参替换、CTAD、concepts、modules、reflection、contracts、coroutines、range adaptors、lambda 捕获、`decltype` 全量。
- 重载排名用于一期导航：我们只需要 arity + 返回类型一致；排名是诊断/检查需求。
- `frees`/use-after-free、`use_filter` Bloom、`macro_readings`、`settles_the_name` 的完整宏环境重建：与一期导航无关或依赖 cook。
- `[[compile.target]]` 全模型、CUDA/UE/Ascend 配置、模块图：超出嵌入式 C/基础 C++ 一期。
- cpp_ls 的 256MB cooked budget、256MB rendering view budget：与 200MB 目标冲突，不可照搬。
- 进程级 `OnceLock` 静态缓存（fuzzy index、walk cache）：违反 D42；必须挂到实例。
- `cpp_inspect` 的 diagnostics/sweep/rendering/format/modules/inlay/complete：超范围。
- 完整 `#include_next` 与宏 include 展开：`#include MACRO` 直接 unresolved；`#include_next` 二期。

---

## 7. 映射到我们的包

### `internal/extract`

- `FileFacts` 增加：`GuardRegions []GuardRegion`、`GuardBranches`、`OwnGuard int32`、`VisitOnce bool`；每个 `Symbol/Macro/Include` 带 `Guard uint32`（`^0` 表示 unconditional）。
- `assignGuards(facts []FactRef, directives []DirectiveEvent, guards *GuardTable)` 按 1.4 伪代码实现；fact 与 directive 各自按 offset 排序。
- `detectOwnGuard`：`#pragma once` depth 0；`#ifndef X` 为首个 depth 0 条件且前无代码、紧邻 depth 1 `#define X`；同时记录 `FileGuardDefines`。
- `Symbol` 增加 `ScopePath string`（`::` 连接）、`Local bool`、`Definition bool`、`Clean bool`、`SplitByDirective bool`、`Enumerator bool`；`Macro` 增加 `Kind`（define/undef）、`FunctionLike`、`BodyRange`、`Value`（单整数文本）、`Alias`（单标识符）、`Settles bool`；`IncludeEdge` 增加 `Form`、`Spelling`、`Resolved`（可选）、`IsNext`、`Guard`。
- 错误来源：把 parser 的 error ranges 传入 `extract`，按 `is_clean` 规则给每个 symbol 标 `Clean`；记录 `ParseErrors` 计数（不存全量诊断）。
- 上限：单文件 fact 数/宏数不设硬上限，但解析失败/超大文件走降级（只提取 include/宏，不提取符号）。

### `internal/analysis`

- 定义 `Environment` 接口（由 workspace 提供）：`Lookup(name, offset) Lookup`、`IsComplete() bool`、`BuiltinOperator(name, operand) (Value, bool)`；`Lookup` 四态与 cpp_ls 对齐。
- `GuardVisibility(guard, offset, env)`：沿 parent 链由内向外，跳过 `OwnGuard`；每个条件在 `condition_at` 偏移求值；返回 `Active/Unknown/Inactive`。
- `ConditionEval`：递归下降解析 `#if` 表达式（`defined`、整数、一元/二元、`?:`、`&&`/`||` 短路、builtin）；未知规则按 2.1；单数字常量快路径。
- `TypeMemo`：每次查询新建，key `(file, start, end, kind, text)`；`maxDepth=24`、`maxNested=8`、`maxEntries=8192`。
- 类型规则：先声明类型；`auto` 子集（5.3）；`new T`；临时对象；调用返回（函数/函数指针/lambda/成员/overload 一致）；`std::move/forward`；工厂表；`element_type` smart pointer；成员查找 own + 基类链（查询时走，不存）；返回 `Known[T]` + `UnknownReason`。
- 候选排序：`Active < Unknown < Inactive`；definition 优先；跨文件去 `Other` 同义声明、唯一 definition、主模板；歧义返回多候选并标 `Ambiguous`。
- `hover`：显示 `Known` 原因、guard 状态、`Clean=false` 警告（例如“声明所在位置有解析错误，类型可能不可靠”）。

### `internal/index`

- 表：`guard_regions(file_id, idx, start, end, parent, own_guard)`；`guard_branches(region_id, idx, kind, cond_text, body_start, body_end)`；`macros` 增 `kind/function_like/body_range/value/alias/settles/guard`；`includes` 增 `form/spelling/is_next/guard/resolved`。
- 只存 forward include；反向 `Includers` 可由 SQL 索引或内存派生（cpp_ls 强调 reverse map 是派生结论，写盘会与 forward 不一致；我们 SQLite 可建索引但把它当派生数据，重建时从 includes 重算）。
- summary 读取时核对 `resolved`（或记录文件系统 generation）；创建/删除事件触发候选路径重算。
- `SummaryKey`：`content_hash + context_hash（配置+目录）+ format_version + parser_version`；若将来有 env-dependent 读取再加 `env_hash`。
- 内存计数：`StoreStats` 增加 `entries/bytes`；LRU 字节预算；`MemoryReport` 结构体；`sqlite` page cache 8MiB 已定。
- 索引 generation/overlay 与 cpp_ls 的 `SummaryKey` 对齐：查询拿到快照后不受写入影响。

### `internal/workspace`

- header context：`HeaderContext(file) -> (unit, origin)`，顺序按 3.4；切换时丢弃该 header 的 overlay/cache（若有）。
- watcher：过滤 cache 目录、`.git`、`compile_commands.json`（配置变化信号）；创建/删除触发 include 重解析；修改只重索引本文件。
- worklist：双队列（open 闭包优先，project 其次），`seen` 去重；后台索引按 slice 推进。
- 预算：打开文件/正在编辑/队列中的文件不被 summary 预算淘汰。
- overlay：fuzzy 不读 overlay（明确文档化）；header context 切换时清 overlay 派生缓存。

### `internal/config`

- `[compile]`（可选）：`compiler`、`standard`、`args`、`extra_args`、`remove_args`、`fuzzy_includes`、`database`；`[[root]]` 增 `extensions`/`max_depth`/`max_files` 可选覆盖（默认 12/20k）；空 `includes` = root。
- `[header_context]` map：header 相对路径 → source 相对路径；路径相对 workspace，允许绝对；stale 路径忽略并回退。
- section-by-section 解析：每个 section 独立 decode，错误只影响该 section，其他 section 仍生效；未知 section/key 报给用户（cpp_ls 的做法）。配置文件**不写回**。
- 编译器发现结果报告（path/version/source/note）可放入 `lwclangd query` 的 `fileContext` 子命令（可选）。

---

## 8. 许可证与可移植性

- **许可证**：cpp_ls 为 MIT（`LICENSE`，Copyright (c) 2026 CppCxy）。可以复制代码并保留版权声明，但本项目是 Go 重写，建议只借设计、不复制 Rust 源码；不存在 GPL 传染问题。
- **Rust 特性不可直接搬**：`rowan` 语法树、`SmolStr`（22B 内联）、`Arc`、`OnceLock`、`redb`+`zstd` 磁盘缓存、`tokio`、`rust-i18n`。Go 侧用 `string` 头（16B）+ 可选 interning、`sync.Map`/实例缓存、SQLite、`context`。`SmolStr` 的“短名字零分配”在 Go 里可用 intern 表或直接接受 string header 成本；不要为它引入 unsafe 复杂结构。
- **进程级静态缓存**：`fuzzy.rs::cache()`、`cache/env` 的 walk cache 是 `OnceLock<Mutex<...>>`，违反 D42（无包级可变状态）。落地时挂到 `workspace.Snapshot`/`index.Index` 实例；测试可显式清空。
- **文件系统 vs overlay**：fuzzy 直接 `std::fs::read_dir`，不走 `FileProvider`；库扫描也用 `std::fs`。我们的 `workspace` 有 overlay，必须明确“fuzzy/库扫描只看磁盘”，否则测试/未保存编辑会出现不一致。若要可测，给 `workspace` 注入 `FileLister` 接口。
- **Windows**：
  - 路径大小写折叠、`#include` 反斜杠当分隔符、盘符/UNC；cpp_ls 用 `normalize_path(path, cfg!(windows))`，我们已有 `path_key` 约定。
  - 编译器发现会执行外部进程；Windows `cl` 需构造 `INCLUDE` 环境，不能依赖开发者命令行。必须设置超时、不 shell 拼接、允许关闭。
  - 文件系统事件：cpp_ls 的 watcher 逻辑与 `notify` 解耦，可测；我们沿用 fsnotify + 过滤/合并思路。
- **性能数字不可移植**：84ms `-E -v`、141ms open、64MB/256MB 预算、424B `DeclFact` 都是 Rust/特定机器测量。Go 的 struct 布局、GC、gotreesitter 内存不同；只能借方法，数值需在目标机重测（map 9.2 已有基准流程）。
- **范围警示**：cpp_ls 的 `type_of.rs`/`members.rs`/`calls.rs` 合计约 9k 行，依赖完整模板/重载/渲染引擎；直接照搬会范围失控。只取 5.3 标为 Adopt 的规则，其余放二期或 Reference。
- **文档一致性**：cpp_ls 的 `docs/configuration.md` 说编译器答案“cached”，而 `toolchain.rs` 模块注释曾写“not cached on disk”，代码里已有 `CachedCommands` 磁盘缓存。以代码为准：有缓存；实现时自行决定一期只做内存缓存。

---

## 9. 建议落地顺序

1. **模型/抽取**：`FileFacts` 加 guard 表 + `FactGuard` + sweep；`Symbol` 加 `ScopePath/Local/Definition/Clean/SplitByDirective`；`Macro` 加 `Kind/FunctionLike/BodyRange/Value/Alias`；`IncludeEdge` 加 `Form/Spelling/IsNext/Guard/Resolved`；`assignGuards` 单测覆盖嵌套/畸形/自身 guard。
2. **条件求值**：`Lookup` 四态 + `ConditionEval` + `GuardVisibility`；表驱动测试 `#if 0`、`#ifdef`、`#if unknown`、`Unknown || 1`、`#ifndef X/#define X`、`#pragma once` 在 `#if 0` 内。
3. **include/fuzzy**：按 3.1 顺序 + 3.2 fuzzy；加 `MAX_*` 上限；测试裸名拒绝、quoted 唯一裸名、最浅优先、build 目录跳过、case-insensitive。
4. **header context/库**：header 语言顺序、sibling/includer 选择；库扫描扩展名/上限；空 includes = root。
5. **类型子集**：`auto`/`new`/临时对象/调用返回/overload 一致/成员查找；`TypeMemo` 与深度上限；`KnownReason`。
6. **调试/内存**：`lwclangd query` 子集（`type/hover/define/members/macro/facts/summary/inactive/caps/batch`）；`MemoryReport` 计数 + 预算。
7. **可选后段**：编译器发现（内存缓存 + 超时）、`make_shared/make_unique`、`element_type`、`std::move`；二期再考虑 `decltype`、模板替换、重载排名、cook。

---

*本笔记只提取 cpp_ls 的设计；未修改 `repos/reference/cpp_ls` 或 `docs/IMPLEMENTATION_MAP.md`。*
