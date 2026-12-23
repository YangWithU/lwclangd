# 宏展开（第三期）设计文档

状态：设计已评审确认（2026-12-24）；实现待做。本文只做调研、算法与接入设计，不修改任何 `.go` 文件。
范围：hover 的宏展开（`Expands to:`）、函数宏实参替换、递归展开；给出第三期宏展开算法、资源上限、接入点、输出格式、测试与风险结论。类型推导只设计共享接口与使用边界，不在本期重写表达式语义。

术语约定（首次出现就地定义）：

- **预处理 token（preprocessing token）**：C 预处理阶段处理的最小单位，包括标识符、pp-number、字符串/字符常量、标点等；宏展开在 token 序列上做，不是在字符上做。
- **宏环境（macro environment）**：某个使用点“当前可见”的宏定义集合。C 的宏定义有顺序：`#include` 之后、`#define` 之后才可见，`#undef` 之后不可见。
- **hide set（隐藏集）**：给每个 token 附带的一组宏名；该 token 再次遇到这些宏名时不再展开。Prosser 的算法与 C 标准 6.10.3.4 的自引用约束等价。
- **参数预展开（argument prescan）**：函数宏替换前，先对实参做完整的宏替换；但 `#` 的操作数、`##` 两侧的那次参数出现不预展开（按出现位置判断，同一个参数可以在普通位置展开、在 `##` 旁不展开）。
- **字符串化 / 拼接**：`#`（stringize）与 `##`（token paste）两个预处理运算符。
- **guard（条件编译守卫）**：extract 的三态 `Active / Unknown / Inactive`；`Unknown` 不是“没定义”，而是“现有信息无法判定”。
- **MacroOpaque**：`model.MacroClass` 中的不透明类别，来自 `##`、语句表达式、冲突定义、`__asm` 等；它是**索引期的安全降级标签**，不是“禁止查询期显示”的硬开关。
- **展开深度 / 步数**：深度是同时活跃的宏展开栈层数；步数是成功触发的宏展开次数。两者是资源保护，不是 C 标准的正确性规则。
- **LRU**：有界“最近最少使用”缓存；超过容量淘汰最久未使用项。

---

## 0. 结论摘要

1. **推荐 hide-set（Prosser 算法）作为唯一正确性机制**，不采用“只加深度上限的朴素递归”。C 标准 6.10.3.4 要求“正在替换的宏名在重扫描时不再替换，且这个 token 以后也不可再替换”；朴素深度上限做不到这一点，会在 `#define A A`、互递归 `A -> B -> A` 上产生错误的多份输出。
2. **资源 caps 只是保护，不是语义**：深度 64、展开步数 512、输出 2048 tokens、单次 hover 展开时间预算 10 ms。达到任一项时必须显式返回 partial/truncated，不能把截断结果当作完整展开。
3. **不做完整预处理器**：不执行外部编译器、不要求 `compile_commands.json`、不把 TU 的宏环境常驻内存。展开只消费 `model.Macro` + 现有 include 闭包 + 注入宏，缺什么就明确 unknown。
4. **P0 只做对象宏与函数宏的基本替换**；P1 做 `#` / `##`；P2 做 `__VA_ARGS__` / 命名可变参 / `__VA_OPT__` 等扩展。函数宏重载/类型推导不在 P0。
5. **默认 hover 显示完整递归展开**，不显示宏链；Debug Mode 再显示链、一层展开、guard/来源/候选/资源计数。默认输出不显示定义路径与证据元数据（依赖 P3-002 的 Debug Mode 开关落地）。
6. **查询期只读**：不修改 `FileFacts`、符号、occurrence、schema，不写回索引。共享的展开器接口可供后续类型推导使用；P0 不改类型推导行为。
7. **缓存必须有环境版本**：仅靠 `Facts.Generation()` 不足以覆盖 overlay 修改；需要“生成代 + overlay 修订”或明确的 overlay 指纹。没有版本信息时宁可不缓存。

---

## 1. 算法选项对比

### 1.1 与现有代码的衔接事实（本设计的起点）

以下事实来自当前仓库源码；本设计不改变这些接口：

- `internal/extract/macros.go` 的 `classifyMacros` / `transparentKindOf` / `buildBlankedCopy` 负责宏分类与等长 blank 修复；`MacroOpaque` 是分类结果，不是展开器。
- `internal/extract/condition.go` 与 `evaluator.go` 提供三态 `#if` 求值：`condMaxDepth = 32`，`condCtx.stackSet` 是**表达式求值器**内的环检测；它不是 token 级 hide-set，不能直接用于 hover 文本展开。
- `internal/extract/macrotable` 已通过 D70 通道把内置表作为合成 `model.Macro` 注入文件 facts。当前表有 70 个 `Entry`，`Select` 去重后是 66 个名字；这些合成宏的 `Span`/`BodySpan` 无效（零长度），因此可作为“predefined 合成条目”的信号。
- `internal/extract/occurrences.go` 收集使用点，但当前 extract **没有产出** `model.OccurrenceMacro`；hover 对宏使用点的绑定主要靠 `analysis.targetAt` / `targetFromExprOcc` 按名字调用 `macroCandidates`。因此不能依赖 `OccurrenceMacro` 找宏调用位置。
- `internal/analysis/scope.go` 的 `macroCandidates` 已经覆盖“当前文件、HeaderContext、include 闭包”，并按 include 距离排序；它过滤 `GuardInactive`，保留 `GuardUnknown`；同文件内的定义只在 use offset 之前可见。**这是本设计应复用的唯一候选入口**，不要另造第二套宏绑定。
- `internal/analysis/query.go` 的 `hoverMacro` 目前输出的是“定义 + kind + defined in + guard + origin + other definitions”证据块；`internal/lsp/mapping.go` 的 `hoverMarkdown` 还会无条件追加 `Kind`、`Unknown`、confidence/evidence。要实现 P3-002 的默认简洁 hover，必须同时改这两处（或至少给 LSP 映射加 Debug 开关），只改宏展开文本不够。
- `internal/model/types.go` 的 `Macro` 目前**没有宏 ID、没有 FunctionLike、没有 Origin/来源字段、没有 NamedVariadic**。`model.Macro` 只有 `File/Name/Body/BodySpan/Params/Variadic/Class/Mods/Guard/Span/Value/Alias`。本设计中的“按宏 ID 缓存”只能先退化为复合键，详见 §3.4。
- `internal/analysis/facts.go` 的 `Facts` 没有磁盘源文本；`analysis.ContentProvider`（在 `completion.go`）提供当前打开文件的 overlay 字节，已被 completion/signatureHelp 使用。函数宏实参的取得应复用这个能力，而不是往索引里增加字段。
- 当前仓库没有 Debug Mode 配置/字段（只有 `docs/JOURNAL.md` 的 P3-002 决策）；本文只约定“Debug 开启时应显示什么”，开关位置由 P3-002 落实。
- 相关 Journal 条目是 `P3-003 宏展开`；`AGENTS.md` 中把宏展开写成 `P3-001` 是旧编号（P3-001 实际是诊断功能）。

这些事实带来的直接结论：**展开器应当位于查询期，读取已有的 `model.Macro`、guard、include 闭包与可选 overlay 文本；不要改 extract 的索引格式，也不要让 `#if` 求值器变成文本预处理器。**

### 1.2 四个候选算法

#### 选项 A：朴素深度上限递归（naive depth-limited）

做法：遇到宏名就递归展开，最多 N 层；自引用/互递归只靠深度截断。可选地加总 token 数上限。

- 优点：实现最短；没有 hide set 的数据结构，容易写。
- 致命问题：**不符合 C 6.10.3.4**。`#define A A` 会展开成 64 个 `A`；`#define A B` / `#define B A` 会交替 64 层；`#define foo (4 + foo)` 会变成 `(4 + (4 + ...))`。这些不是“资源不够所以截断”，而是**语义错误**。
- 若调小深度，连合法链式宏也会过早截断；若调大，输出爆炸。深度上限无法区分“合法链”与“自引用”。

#### 选项 B：C 标准语义的 hide-set（Prosser 算法）

做法：每个 token 携带 hide set；展开对象宏时把宏名加入替换 token 的 hide set；函数宏调用时按标准/Prosser 规则取右括号的 hide set 做交集，再加入宏名；替换前对实参做预展开（`#`/`##` 例外）；对替换结果继续重扫描。

- 正确性：C11 6.10.3.4 的直接实现；可处理自引用、互递归、链式、参数预展开、`#`/`##`、可变参数的组合。clang、GCC 用不同的数据结构（token 标志 / 上下文栈）实现同一语义。
- 复杂度：中等。需要 pp-token 词法器、token 序列、hide set 的并/交、参数分割、`#`/`##` 处理。
- 性能：受输出和步数上限约束；典型宏上的工作与输出 token 数线性。hide set 的并/交是主要常数成本。
- 内存：`O(输出 token × hide set 大小)`，由 caps 有界；可实现为可变/不可变集合的共享。
- 契合度：高。只依赖 `model.Macro`，不需要 tree-sitter，也不把整文件预处理常驻内存。

#### 选项 C：仅展开一层 / 只显示定义（现状近似）

做法：不递归；hover 只显示 `#define` 定义，或只替换一次（不重扫描）。

- 正确性：对自引用不会无限展开，但这不是 C 语义；对链式宏只走一步，对函数宏参数基本不做替换；`#`/`##` 不做或做错。
- 优点：成本最低；与当前 `hoverMacro` 的定义块最接近。
- 结论：可以作为降级展示（例如 P0 对 `##` 宏显示定义并说明 unavailable），但不能作为第三期宏展开的最终算法；它不能满足“递归展开、函数宏参数替换、检测 clangd 的 `Expands to`”的要求。

#### 选项 D：完整预处理器（clang/gcc/mcpp 级）

做法：实现 C 预处理阶段 1–4：include 搜索、条件编译、`-D/-U`、行号、`#pragma`、内建宏、宏展开、`#`/`##`、`__VA_ARGS__`，并真正执行/preprocess 整个 TU。

- 正确性：理论上可以做得很高；但它是一个完整前端项目。
- 成本：需要每个 TU 的完整 include 闭包、定义顺序、条件分支、构建 flags；与 D30/D37/D49 的“只做分类/不完整预处理/低内存”直接冲突。把 TU 环境常驻会违背 D37；每个 hover 重新跑完整 preprocess 又可能引入不可接受的延迟，且需要 `compile_commands.json` 或等效构建信息。
- 契合度：低。当前项目明确“不做完整预处理器用于索引”；本设计也只需要展示/推导所需的有界 token 展开，不需要 `#include`、行号、`#pragma`。
- 结论：**不采用**。可以将它作为“正确的开发期对照 oracle”（`gcc -E` / `clang -E` / mcpp），但不能进入运行时。

### 1.3 正确性对比

| 场景 | A 朴素深度上限 | B hide-set | C 一层/仅定义 | D 完整预处理器 |
|---|---|---|---|---|
| 自引用 `#define A A` | 错误：展开成多层 `A` 直到截断 | 正确：输出 `A` | 一层：输出 `A`（但未实现递归语义） | 正确 |
| 互递归 `A -> B -> A` | 错误：交替到深度上限 | 正确：各自在回到自己时停止 | 一层：各自只走一步 | 正确 |
| 链式 `A -> B -> C -> 42` | 深度内正确，超限截断 | 正确 | 只走一步 | 正确 |
| 函数宏参数预展开 | 需要额外实现；易重复展开/不展开 | 正确：替换前预展开非 `#`/`##` 参数 | 通常不做或只做一层 | 正确 |
| `#` 字符串化 | 不支持或错误 | 正确（P1 实现） | 不支持 | 正确 |
| `##` 拼接 | 不支持或错误 | 正确（P1 实现） | 不支持 | 正确 |
| 可变参数 `__VA_ARGS__` | 不支持 | 正确（P2 实现） | 不支持 | 正确 |
| 标准允许的未指定行为（如 `f(2)(9)`） | 无法稳定选择 | 可按 Prosser 交集选择，结果确定；gcc/clang 验证为 `2*9*g` | 不适用 | 依实现 |

C 标准依据：

- C11 6.10.3.4 p1/p2：替换后的 token 序列与后续源 token 一起重扫描；正在替换的宏名（以及嵌套替换中再次遇到该宏名）不再替换，且这个不替换的 token 以后也不可再替换。见 [N1570 6.10.3.4](https://port70.net/~nsz/c/c11/n1570.html#6.10.3.4)。
- 参数替换与预展开：C11 6.10.3.1 p1；`#`：6.10.3.2；`##`：6.10.3.3；作用域/`#undef`：6.10.3.5。
- 函数宏只有在宏名后紧跟 `(` 时才调用：C11 6.10.3 p10；`F()` 在零参数宏和单参数宏下含义不同，见 6.10.3 p11。
- Prosser 的完整算法（含 `subst`、`glue`、`hsadd`、右括号 hide set 交集）见 [A complete macro expansion algorithm (X3J11/86-196, annotated)](https://www.spinellis.gr/blog/20060626/cpp.algo.pdf) 与 [Spinellis 的整理页](https://www.spinellis.gr/blog/20060626/)。
- GCC 的自引用说明（`#define foo (4 + foo)`、间接自引用）见 [GCC: Self-Referential Macros](https://gcc.gnu.org/onlinedocs/cpp/Self-Referential-Macros.html)；GCC 的上下文栈/`NO_EXPAND` token 标记说明见 [GCC: Macro Expansion](https://gcc.gnu.org/onlinedocs/cppinternals/Macro-Expansion.html)。
- clang 用 `Token::DisableExpand` 实现等价的“不可再展开”状态，并在函数宏名后检查 `(`，见 [clang Token.h](https://github.com/llvm/llvm-project/blob/main/clang/include/clang/Lex/Token.h) 与 [clang Preprocessor.cpp](https://github.com/llvm/llvm-project/blob/main/clang/lib/Lex/Preprocessor.cpp)。
- mcpp 是一个以一致性/验证套件著称的独立预处理器；可作为测试 oracle，参考 [mcpp 项目页](https://mcpp.sourceforge.net/)。

> 注意：hide-set 是 C 标准语义的一种**表示**。clang 的 token 标志、GCC 的 context stack 与 `NO_EXPAND` 是等价语义的不同实现；本文推荐 Go 侧显式 hide-set，是因为它最直接地表达 6.10.3.4 的“不再替换”约束，也最容易在单元测试里断言。

### 1.4 工程属性对比

| 维度 | A 朴素深度上限 | B hide-set | C 一层/仅定义 | D 完整预处理器 |
|---|---|---|---|---|
| 实现复杂度 | 低 | 中 | 低 | 极高 |
| 性能 | 输出可能指数/线性增长；深度上限不能阻止宽度爆炸 | 受步数/输出/时间上限约束，典型与输出成线性 | 很低 | 需要对整个 TU 预处理 |
| 内存 | 可达输出上限；自引用时输出很大 | `O(tokens × hide set)`，有界；可共享 hide set | 很低 | TU 级，常驻会违反 D37 |
| 与现有解析器契合度 | 不用 parser，但语义不符 | 只读 `model.Macro`/facts，不依赖 tree-sitter | 直接复用现状 | 需要完整 include/条件/flags，违背 D30/D49 |
| 与“未知不猜”关系 | 自引用会“猜”出错误展开 | 自引用/互递归有标准答案；缺定义时显式 unknown | 不展开不猜，但功能不足 | 理论正确但工程边界大 |
| 结论 | 不采用 | **推荐** | 仅作降级展示 | 不进入运行时 |

---

## 2. 推荐方案：hide-set + 资源 caps

### 2.1 算法建议

推荐实现一个纯 Go 的 token 级展开器（建议新包 `internal/macroexpand`，只依赖 `internal/model`；若不希望新包，可放在 `internal/analysis` 内，但必须保持纯函数、无包级状态）。分析层负责：

1. 从 `queryEnv.macroCandidates` 取得可见宏（这是唯一绑定入口）；
2. 把 `model.Macro` 适配成展开器需要的 `Definition`；
3. 从当前 overlay 文本切出函数宏实参；
4. 调展开器，渲染 Markdown；
5. 管理有界缓存。

展开器本身不读文件、不读数据库、不调用 parser、不执行外部进程。

核心规则：

- **对象宏**：把宏名加入 hide set，替换为 `Body` 的 token 序列；替换后与剩余输入一起重扫描。
- **函数宏**：只有宏名后紧跟 `(` 时才展开；按顶层逗号分割实参（括号内的逗号不分割）；对每个非 `#`/`##` 的普通参数出现，使用预展开后的实参；`#` 操作数和 `##` 两侧的**那次参数出现**使用未展开实参；按 C 规则做参数替换，再合并 `#`/`##` 结果；重扫描。
- **hide set 更新**：
  - 对象宏：`HS' = HS(token) ∪ {macro}`；
  - 函数宏：`HS' = (HS(token) ∩ HS(rparen)) ∪ {macro}`；
  - `HS'` 应用到替换结果的全部 token 上；实参自身的 token 保留原本的 hide set，仅在最后加上 `HS'`。
- **自引用/互递归**：由 hide set 终止；不依赖深度上限。
- **未指定行为**：C 标准对 `f(2)(9)` 这类嵌套替换允许两种结果；我们采用 Prosser 的“右括号 hide set 交集”选择，结果确定为 `2*9*g`（gcc 16.2.1/clang 23.1.7 `-E -P` 实测一致）。这类选择必须写进测试注释，不能依赖“当前实现碰巧这样”。
- **不合法/未支持**：
  - `#` 后不是参数、`##` 在替换表首尾、粘贴结果不是合法预处理 token：按“undefined behavior / unsupported”处理，返回 unavailable，不猜合法 token；
  - 参数个数不匹配：返回 unavailable，不展开；
  - 可变参数（P0/P1）：返回 unavailable（P2 支持）。

算法伪代码（概念级）：

```text
expand(TS, HS):
  i = 0
  while i < len(TS):
    t = TS[i]
    if t is identifier and t.name ∈ t.hideSet:
      emit t; i++; continue
    if t is object-like macro M:
      step++; checkCaps()
      replacement = substitute(M, noArgs, HS(t) ∪ {M})
      prefix = TS[:i]
      TS = prefix + replacement + TS[i+1:]   // 只重扫描 replacement 与后续输入
      i = len(prefix); continue
    if t is function-like M and TS[i+1] == "(":
      step++; checkCaps()
      args, rparen = collectArgs(TS, i+1)
      if arity unmatch: return unavailable
      args' = prescanArguments(args, M, HS)
      replacement = substitute(M, args', (HS(t) ∩ HS(rparen)) ∪ {M})
      prefix = TS[:i]
      TS = prefix + replacement + TS[rparen+1:]
      i = len(prefix); continue
    emit t; i++
  return output
```

`substitute` 内部：

- `# param`：使用**未预展开**的实参原始 token 拼写生成字符串字面量；空白折叠成一个空格，转义 `"` 和 `\`；空实参得到 `""`。
- `##`：按 C 6.10.3.3 处理 placemarker；参数在 `##` 旁不预展开；结果必须是单个合法预处理 token，否则 unsupported。
- 普通参数：使用预展开后的实参 token 序列。
- 替换结果上的 hide set 按上面的 `HS'` 统一添加。

### 2.2 数据结构建议

```text
type tokenKind uint8 // ident, number, string, char, punct, placemarker
type token struct {
    kind   tokenKind
    text   string
    space  bool // 前面是否有空白；用于 # 字符串化的空白折叠
    hideID uint32 // 指向查询期 intern 表里的不可变 hide set
}

type Definition struct {
    Name     string
    Body     string
    Params   []string
    Variadic bool
}
```

hide set 的实现建议：

- 查询期给宏名分配稳定 ID（per-request name interning），hide set 是**不可变有序 ID 集合**；
- token 只存集合 ID；并/交产生新集合，按值 intern；
- 典型的集合大小只有个位数；即使达到深度上限 64，也远小于“每个 token 拷一个 map”的开销；
- 若实现先用简单 map，必须先跑内存/分配测试；不要把 `map[string]struct{}` 直接复制到每个 token 上，否则长展开会制造大量短命对象。

token 化要求：

- 复用/参考 `extract.tokenizeMacroBody` 的 ident/number/string 识别，但不能把该内部函数直接跨包复制成“第二套不一致规则”；建议把低层 pp-token 词法规则在 `internal/macroexpand` 内独立实现并用同一组 C 用例覆盖。
- `##` 与 `#` 必须是独立 token；多字符运算符按最长匹配；字符串/字符字面量整体成一个 token，内部不找宏名。
- 宏体在 extract 里已经过 `cleanMacroBody`（注释替换为空格、行继续已拼接、首尾空白裁剪），可以直接 token 化；函数宏实参来自当前 buffer 的原始字节，需要单独跳过注释并保留字符串/字符字面量。
- 本设计不要求保留原始空白做逐字节重现；hover 展示的是 token 序列的安全拼接（必要时在标识符/运算符间补空格，避免 `a`+`+` 被误解为 `++`）。

### 2.3 资源上限（caps）

**caps 不是正确性机制。** hide set 才是保证自引用/互递归终止的机制；以下上限只防止病态输入、超大宏体和弹窗爆炸。任何上限触发都必须返回显式状态，不能静默把截断文本当成完整展开。

| 上限 | 建议值 | 作用/依据 |
|---|---|---|
| 展开深度 | **64** | 同时活跃宏展开栈层数；与 D74 call hierarchy 的 64 一致，远高于真实代码常见 <10 层。 |
| 展开步数 | **512** | 成功触发的宏展开次数；限制宽分支爆炸；典型宏 <50 步。 |
| 输出 token 数 | **2048** | 算法层硬上限；与 clangd `MacroContentsLimit` 默认 2048 同量级。超过则返回 partial（前缀 + 原因）。 |
| 默认展示字节数 | **2048 bytes** | clangd 的 `Hover.MacroContentsLimit` 默认 2048 字符；默认 hover 超过时在 token 边界截断并标记 `truncated`。Debug 模式也不放宽这个展示上限，只追加诊断信息。 |
| 单次 hover 展开时间 | **10 ms** | 软预算；每 64 步检查一次单调时钟，超限返回 partial（不计为语义失败）。整个 hover 仍受 D65 的 50–100 ms 查询目标约束。 |
| 宏体字节数 | **64 KiB** | 防止超大 `#define` 被反复 token 化；超过按 cap 返回 partial。 |
| 实参总字节数 | **64 KiB** | 防止把整段源码当宏实参；超过按 cap 返回 partial。 |
| 实参个数 | **64** | 防止参数收集/预展开爆炸；超过按 cap 返回 partial。 |
| 形参个数 | **64** | 同理；标准允许更多，但第三期不面向这种极端宏；超过按 cap 返回 partial。 |
| 跨请求缓存 | **256 项 / 每项 8 KiB** | 与 D74 的 call cache 256 项同一量级；最坏约 2 MiB，不随工程规模增长。 |
| 输入/输出 token 工作集 | 输出上限；中间 worklist 不得超过 4×2048 | 防止替换后临时序列膨胀；超过按 cap 返回 partial。 |

为什么是这些数：

- **深度 64 / 步数 512**：与已有代码习惯一致（`condMaxDepth=32`、call hierarchy 64），对嵌入式/系统 C 的真实宏链有足够余量，同时把最坏情况压到毫秒级。
- **输出 2048 tokens / 展示 2048 bytes**：clangd 自己也把 hover 宏展开限制在 2048 字符左右，理由是“极长展开在 hover 卡片里本来也读不了”；保留算法上界与展示上界两层，前者保护引擎，后者保护 UI。见 [clangd 配置文档](https://clangd.llvm.org/config) 的 `Hover.MacroContentsLimit` 与 [clangd Hover.cpp](https://github.com/llvm/llvm-project/blob/main/clang-tools-extra/clangd/Hover.cpp) 中的 `// Expands to` 追加逻辑。
- **10 ms**：典型宏应远低于此；它是超过 512 步/2048 token 保护之外的“最后防线”，不作为主要工作量控制。
- **64 KiB 输入**：STM32/HAL、protobuf-c 的宏体通常只有几十到几百字节；64 KiB 足以覆盖极端手写宏，同时防止恶意/hover 触发巨量 token 化。
- **缓存 256×8 KiB**：有界且与现有缓存策略一致；不缓存超限结果可以进一步降低峰值。

**状态语义必须区分：**

- `complete`：hide-set 扫描完成，未触发展开/输出/时间 cap；展示可能被 `truncated for display` 截断。
- `partial`：达到任一项资源 cap（深度/步数/输出/时间/宏体/实参/形参），或嵌套宏歧义导致某 token 未展开；必须带 reason。
- `unavailable`：语法/语义错误（算子不支持或位置非法、实参不可得、参数个数不匹配、变参宏等）。
- `conditional`：定义/嵌套定义位于 `GuardUnknown`（或 assumed）分支；展开文本可用，但必须标记条件性。
- `unknown`：没有唯一可见定义，或存在多个不同定义；不猜。

### 2.4 分阶段实施

**P0（第三期 hover 的最小闭环，建议先做）**

- 对象宏：递归展开，hide set 终止。
- 函数宏：顶层逗号实参分割、实参预展开、普通参数替换；要求宏名后紧跟 `(`。
- 解析 `#`/`##`/`__VA_ARGS__` 为“不支持”并返回 unavailable（不能错误解析成普通 token）。
- 任意宏体 token 化；字符串/字符字面量内的宏名不展开。
- 所有 caps、guard 状态、歧义/unknown、缓存接口、hover 输出框架。
- 不修改 `#if` 求值器、不修改类型推导。

**P1**

- `#` 字符串化：空白折叠、转义、空实参 `""`。
- `##`：placemarker、参数不预展开、粘贴结果合法性校验；标准例子 `join(x, y) -> "x ## y"`。
- 标准未指定 `#`/`##` 的求值顺序；本设计固定采用从左到右、先完成参数替换再处理算子的确定性顺序，并在测试中固定结果。
- 对 `MacroOpaque` 中由 `#`/`##` 导致的类别，hover 可以展示展开（索引分类仍不变）；索引/类型推导仍不使用 opaque 展开。
- P1 仍把 `Variadic` 宏、`__VA_ARGS__`、`__VA_OPT__` 判为 unavailable（varargs 属于 P2），不要因为没有 `#`/`##` 就误当普通标识符展开。
- 可选：对象宏链在类型推导中的只读使用（只在展开状态 complete 且最终文本是简单类型/整数字面量时；不解析复杂表达式）。
- 可选：当前文件内 `#undef` 的查询期可见性修正（见 §6）。

**P2**

- `__VA_ARGS__`、`__VA_OPT__`、GNU 命名可变参、GNU `,##__VA_ARGS__` 的逗号吞并。
- 内建宏的部分求值（`__LINE__`/`__FILE__` 是否替换需要单独决策；不默认猜）。
- 对更多 C 方言/扩展的支持；是否需要修改 `model.Macro` 的 `NamedVariadic` 字段（见 §6）另行评审。
- 若要做函数宏的类型推导/表达式语义，需要独立的表达式解析方案；不能仅靠 token 展开器，也不能在本期偷偷引入完整 C++ 前端。

### 2.5 与现有 `#if` 求值器的关系

- `EvalCondition` 处理的是整数表达式与三态逻辑；`condCtx.stackSet` 只解决求值时的宏递归，不是文本展开。
- 本设计**不替换**、不修改 `condition.go`/`evaluator.go` 的既有行为；`condMaxDepth=32` 保持。
- 两者共享“哪些宏可见”的候选语义，但求值发生在 extract 期（含注入 defines），hover 展开发生在查询期（含当前文件/overlay）。不要为了让两者共用实现而把完整预处理器引入索引期。
- 若某宏在 `#if` 中求值为 unknown，并不自动意味着 hover 不能展开文本；反之，hover 能展开也不代表 `#if` 条件可判定。两种 unknown 的原因必须分别呈现。

---

## 3. 数据流与接入点

### 3.1 总体数据流

```text
LSP textDocument/hover
  -> analysis.Engine.Hover(ctx, Query{File, Offset})
    -> targetAt(...) / targetFromExprOcc(...)
       -> 现有 macroCandidates(name, offset) 绑定宏候选
    -> hoverMacro(...)
       1. 签名（现有 model.Macro）
       2. 可选展开：
          a. 确定是定义处还是使用点
          b. 若为函数宏使用点：从 ContentProvider 的当前 buffer 切出实参
          c. 构造查询期宏解析器（按 §3.2 优先级）
          d. 调 macroexpand.Expand(definition, args, resolver, options)
          e. 缓存结果（§3.4）
       3. 默认摘要 / Debug 详情（§4）
```

关键约束：

- **只读**：不写 `FileFacts`、不写 `Macros`/`Occurrences`、不 bump `ExtractVersion`、不改 schema。
- **不新增索引字段**：P0/P1 只用现有 `model.Macro`。
- **不按 workspace 猜**：解析器只在当前文件、HeaderContext、include 闭包和注入/内置来源中找定义；找不到就保持未展开，不在 workspace 搜索同名宏。
- **不依赖 tree-sitter 做展开**：extract 的宏体已经是字符串 facts；hover 期不重新 parse 整个文件。
- **不执行外部编译器/子进程**：产品路径绝不调用 gcc/clang/mcpp；这些仅用于开发期对照测试。

### 3.2 宏定义从哪里来

| 来源 | 现有表示 | 建议优先级 | 说明 |
|---|---|---|---|
| 当前文件 `#define`（use offset 之前） | `FileFacts.Macros`，非零 Span | 1 | 同文件最新定义优先；use offset 之后的定义不可见。 |
| HeaderContext / include 闭包 | `queryEnv.closure` + `macroCandidates` | 2 | 按 include 距离；距离相同且定义不同即 ambiguous。 |
| 工程/构建注入 defines（`-D`、`.toml`） | D70 合成 `Macro`，Span 无效 | 3 | 编译器命令行预置；真实源文件中的 `#define` 仍应覆盖它。 |
| 平台目标 profile（P3-004） | P3-004 落地后经同一 D70/预定义通道 | 4 | 目标 Linux/glibc/架构预定义；不要把宿主机 `runtime.GOOS` 当宏来源。 |
| 内置厂商宏表（D71） | 合成 `Macro`，0 Span；当前 70 Entry/66 名字 | 5 | 解析辅助兜底；真实头文件定义应优先。 |

**重要修正点（当前代码现状）：** `macroCandidates` 目前会先遍历当前文件，再遍历 include 闭包；合成内置宏的 `Span` 无效但 `file` 是当前文件、`distance=0`，因此当同名宏同时存在于头文件和内置表时，**内置表可能排在真实头文件之前**，`pickMacro` 会选到内置表。展开器不能只按现有排序直接用；建议把 `macroCandidates` / `pickMacro` 的候选选择统一改成：

1. 实际源定义（当前文件/HeaderContext/include 闭包）优先；
2. 工程注入 defines 次之；
3. 平台 profile / 内置表最后；
4. 同一优先级内：同文件最新定义；include 距离最近；距离相同且内容不同则 ambiguous；内容相同则去重。

这一步是**共用的候选排序修正**，hover 目标、类型推导和展开器都用同一结果，避免出现“hover 选 A、展开用 B”的第二套绑定。它是本设计发现的现有代码缺口，不应在展开器里私自绕过。

还有一个现有事实：`macroCandidates` 只按 include 距离排序，并没有精确的 include 顺序/`#undef` 时间线。第三期先接受“闭包近似 + 歧义显式化”，不把它包装成完整 TU 环境。详见 §6。

### 3.3 guard 状态过滤

对每个候选宏使用 `env.guardState(candidate.File, candidate.Guard)`：

- **Active**：可展开。
- **Unknown**：可展开，但结果标记 `conditional`；默认在 `Expands to` 后加一行简短说明（如 `_conditional: definition guard is unknown_`），Debug 再展开具体 guard。
- **Inactive**：**不展开**。如果 hover 的只是 inactive 分支里的宏定义，仍可显示签名以便导航，但不显示 `Expands to`；Debug 显示 inactive 及原始 guard。
- **Assumed**（`assume_undefined` 造成的 assumed guard）：按 Unknown 处理并标记 conditional；不要当作 Active。
- 同一名字同时存在 Active 与 Unknown 候选：Active 优先；若 Active 也不唯一（多个不同 Active 定义）→ ambiguous。只有多个 Unknown 且内容不同 → ambiguous。
- 嵌套展开中遇到 guard 为 Unknown 的定义：继续展开该层并让**整个结果**带 conditional 标记；不是只在一个 token 上标记，避免用户忽略条件性。
- 嵌套展开中遇到 Inactive：把它当作未定义，保留宏名 token，不选择该定义。
- 保护：`env.guardState` 只返回三元状态；如某候选的 `known=false`，按 Unknown 处理，不把它误判为 Active。

### 3.4 函数宏实参与调用识别

1. 只有 `model.Macro` 为函数宏（`len(Params)>0 || Variadic || Class==MacroFunction`）才需要实参；对象宏不要求 `(`。
2. C11 6.10.3 p10：函数宏名后必须紧跟 `(` 作为下一个预处理 token 才构成调用。空白、注释可以跳过；如果下一个 token 不是 `(`，不展开。
3. 实参从**当前打开文件的 overlay 文本**切取：
   - 通过 `analysis.ContentProvider.OverlayContent(q.File)` 取得字节；这是 completion/signatureHelp 已经在用的可选能力。
   - 以 `targetSet.span` 结束位置为起点，跳过空白/注释，要求下一个字符是 `(`；若 span 文本与宏名不一致，则只显示定义，不做实参展开（避免把 Call span 当名字）。
   - 用有界的括号平衡扫描：字符串、字符字面量、注释、嵌套括号都要正确处理；顶层逗号分隔参数；上限见 §2.3。
   - 当前文件不是 overlay、或没有 `ContentProvider` 时：无法取得实参 → 返回 `unavailable (invocation arguments unavailable)`，不回退到“猜一个参数模板”。
4. 参数计数：
   - 零形参宏 `F()`：0 个实参；
   - 单形参宏 `F()`：1 个空实参（C11 6.10.3 p11）；
   - 非变参宏实参个数必须等于形参个数；变参 P2 之前返回 unavailable。
5. 只有定义处、`#define` 体内、宏实参内部等没有“调用点”的位置：不强行编造实参，显示定义即可；这与 clangd 对定义处/宏实参位置不提供 expansion 的限制一致（见 [D127082](https://reviews.llvm.org/D127082)）。
6. 实参文本保留 token 拼写与（用于 `#` 的）空白信息；注释按 C 预处理规则作为空白处理，不把注释内容带入展开。

**不新增索引字段的代价：** 如果用户从未打开某个 `.c` 文件，`ContentProvider` 没有该文件文本，函数宏实参无法取得；这是可接受降级，不应为此把整个源文件复制进索引。

### 3.5 展开缓存

现状：`model.Macro` 没有 ID；“按宏 ID + 参数签名”需要先定义等价键。

建议的键（查询期复合键）：

```text
key = {
  generation,             // Facts.Generation()
  overlayRevision,        // 若可提供；见下
  queryFile,
  macroFile, macroSpan,   // 或合成的 name/body identity
  macroBodyHash,
  argSignatureHash,       // 原始实参 token 序列的稳定哈希
  optionsVersion          // caps/phase 版本
}
```

- 对真实源宏：`macroFile + macroSpan + macroBodyHash` 作为 identity；对零 Span 的注入/内置宏：用 `name + body + params/variadic` 作为 identity。
- **参数签名**：对实参 token 序列（含空白/token 拼写）做稳定哈希；不要用“实参个数”代替，因为 `F(A)` 与 `F(B)` 的展开不同。
- **generation 失效**：索引 generation 变化时直接 miss；共享缓存可以在一开始比较 generation，变化即清空（或靠 key 自然淘汰，但显式清空更省内存）。
- **overlay 失效（重要）**：`Facts.Generation()` 只来自 store generation，overlay 修改不一定推进它；D74 的 call hierarchy cache 因此“overlay 文件不缓存”。hover 的查询文件通常正是 overlay 文件，如果简单照搬“overlay 不缓存”，宏展开缓存几乎永远用不上。
  - 方案 A（推荐）：workspace/app 提供一个 `overlayRevision`（任何 overlay 变更递增），或 Facts 上的 `EnvironmentRevision()`；缓存键包含它。这是查询接口扩展，不涉及索引 schema。
  - 方案 B（降级）：没有 revision 时不跨请求缓存，只保留单次 hover 内的 memo；或只缓存“定义全部来自非 overlay 文件”的结果，并接受同名 overlay 阴影的风险（不推荐）。
  - 本文不假设 P0 立即实现跨请求缓存；先把缓存接口/键设计好，P0 可先用每请求 memo + 可选共享 LRU，P1 再接 overlayRevision。
- **缓存边界**：LRU 256 项、每项最多 8 KiB、不持久化；不放宽 caps。时间预算触发的结果不缓存（因为它是运行时间相关、不确定的）；步数/输出 cap 触发的结果可以缓存（确定性）。
- **生命周期**：`analysis.Engine` 当前每个请求新建，所以缓存必须像 `CallHierarchyCache` 一样由 app adapter 跨请求共享，通过 setter 注入 Engine；不要使用包级变量（D42）。
- **与类型推导共用**：如果 P1 让类型推导使用展开结果，使用同一个 key 和 cache；但类型推导仍只接受 complete 且文本简单的 case。

### 3.6 与现有 extract 事实的关系

| 现有事实 | 本设计如何使用 | 是否修改 |
|---|---|---|
| `model.Macro.Body/BodySpan/Params/Variadic/Class/Guard/Span` | 展开定义、签名、guard、宏身份 | 否 |
| `FileFacts.Macros` | 查询期可见宏的来源 | 否 |
| `FileFacts.Guards` | Active/Unknown/Inactive 与 assumed 过滤 | 否 |
| `FileFacts.Includes` + `queryEnv.closure` | include 闭包可见性 | 否 |
| `model.Span`/`FileID` | 定义位置/缓存 identity/Debug 展示 | 否 |
| `ContentProvider.OverlayContent` | 函数宏实参切取 | 否（复用现有可选能力） |
| `OccurrenceMacro` | **不使用**（extract 当前未产出） | 否 |
| `macrotable` 合成宏 | 作为 predefined 候选，优先级最低 | 否 |
| `MacroOpaque` | 不直接禁止展示；由唯一性与算子支持决定；类型推导不使用 opaque 展开 | 否 |

明确不做：

- 不新增 `Macro.Origin`、`Macro.ID`、`HasSource` 等字段；
- 不修改 `ExtractVersion`/索引 schema；
- 不把展开结果写回 `FileFacts`；
- 不把宏体重新拼成 C 源并 reparse，除非未来有单独的类型推导决策。

### 3.7 类型推导如何使用（预留接口，不在 P0 落地）

当前 `typeResolver.pickMacro` 已经用 `macroCandidates`，并在同名歧义时返回 false；`macroTypeResult` 对函数宏、不可求值的对象宏返回 `UnknownMacro`。建议：

- **P0**：类型推导完全不变；`hoverMacro` 不调用 `macroTypeResult` 的新展开路径。展开结果只影响 hover 展示。
- **P1**：对象宏/简单链式宏在展开状态为 `complete` 时，若最终 token 序列是单个简单类型名或整数字面量，可让 `macroTypeResult` 使用该文本（仍走现有 `parseSimpleType`/integer 判断）；否则保持 `Unknown`。
- **P1/P2**：函数宏类型推导继续保守返回 `UnknownMacro`；要支持必须引入有界表达式解析/类型推导，不能只把展开文本交给字符串匹配。
- 无论何时，类型推导不得把 `MacroOpaque`（冲突定义、语句表达式、`##` 结果）直接升级为确定类型；不确定就保持 `Unknown`。
- 共享解析器（`resolveVisibleMacro` 等）可以让类型推导与 hover 使用同一候选结果，避免“hover 说 A、类型说 B”。

---

## 4. Hover 输出格式

### 4.1 默认（简洁模式）

对普通宏使用点：

1. 一行 `#define` 签名（保留参数列表；函数宏带 `(...)`）；
2. 空行；
3. 一行 `Expands to:`；
4. 展开文本用 fenced code block（`c`）；
5. 只有状态异常时追加一行短说明（conditional/partial/truncated/unknown）。

**默认完整展开**（不是只展开一层）。理由：

- 第三期明确要“递归展开”；clangd 的 hover 也是给出完整展开 token 序列。
- 只显示一层会把嵌套宏名留给用户再次 hover，反而降低效率。
- 完整展开配 caps 与 token 边界截断，已经有界；宏链信息在 Debug 中提供即可。

**默认不显示宏链。** 链在 Debug Mode 显示；默认展开文本已经回答“最终是什么”，链会重复 token 并制造噪音。若展开被截断，仍不自动加链；Debug 中给出链和一层展开用于排障。

签名与展开的代码块内容必须转义：使用比内容中最长反引号串更长的 fence，或使用 fenced block 并在内容中避免提前闭合；不要把宏体作为原始 HTML 放入 Markdown。宏体来自源码，虽通常是可信输入，但不能让其中的反引号/代码围栏/HTML 破坏 hover 文档。

### 4.2 对象宏示例

````markdown
```c
#define GPIOA_BASE 0x40020000UL
```

Expands to:
```c
0x40020000UL
```
````

链式对象宏同样显示最终结果，例如 `A -> B -> 42` 时：

````markdown
```c
#define A B
```

Expands to:
```c
42
```
````

### 4.3 函数宏 / ST `SET_BIT` 示例

假设：

```c
#define BIT(n) (1UL << (n))
#define SET_BIT(REG, BIT) ((REG) |= (BIT))
```

悬停在 `SET_BIT(GPIOA->ODR, BIT(5))` 的 `SET_BIT` 上：

````markdown
```c
#define SET_BIT(REG, BIT) ((REG) |= (BIT))
```

Expands to:
```c
((GPIOA->ODR) |= ((1UL << (5))))
```
````

这里同时验证了：对象宏 `BIT` 的递归、函数宏实参的预展开、`SET_BIT` 自身的替换，以及 hide-set 不会重复展开已处理的宏。`SET_BIT` 的定义可在 STM32 CMSIS device 头文件中查到（如 [stm32f4xx.h](https://github.com/STMicroelectronics/cmsis-device-f4/blob/master/Include/stm32f4xx.h)）。

若 `SET_BIT` 名后没有 `(`，或悬停在 `#define` 的定义处，则不显示 `Expands to`（只显示定义）；这是 C11 6.10.3 p10 和“没有调用点”的自然结果。

### 4.4 protobuf-c 生成头示例

protobuf-c 生成的 `.pb-c.h` 典型形态（见 [Generated Code](https://protobuf-c.github.io/protobuf-c/gencode.html)）：

```c
#define FOO__BAR__BAZ_BAH__INIT \
  { PROTOBUF_C_MESSAGE_INIT (&foo__bar__baz_bah__descriptor), 0 }
```

其中 `PROTOBUF_C_MESSAGE_INIT(descriptor)` 在 `protobuf-c.h` 中定义为 `{ descriptor, 0, NULL }`（见 [protobuf-c Public API](https://protobuf-c.github.io/protobuf-c/group__api.html)）。悬停在 `FOO__BAR__BAZ_BAH__INIT` 上：

````markdown
```c
#define FOO__BAR__BAZ_BAH__INIT { PROTOBUF_C_MESSAGE_INIT (&foo__bar__baz_bah__descriptor), 0 }
```

Expands to:
```c
{ { &foo__bar__baz_bah__descriptor, 0, NULL }, 0 }
```
````

前提是 `protobuf-c.h` 在 include 闭包中，且 `PROTOBUF_C_MESSAGE_INIT` 可见。若没看到它（例如头文件未被解析、条件分支 unknown），则保留未展开的 `PROTOBUF_C_MESSAGE_INIT` token，并在 Debug 中标明未解析；默认不为它“猜一个值”。

### 4.5 自引用 / 互递归示例

```c
#define EPERM EPERM
```

悬停 `EPERM` 使用点：

````markdown
```c
#define EPERM EPERM
```

Expands to:
```c
EPERM
```
````

```c
#define M1 M2
#define M2 M1
```

`M1` 展开为 `M1`，`M2` 展开为 `M2`（不是无限交替，也不是 `M1 M2` 交替 64 层）。这类用例必须在自动测试中锁定。

### 4.6 partial / unknown / 其他状态

- **空宏**（`#define EMPTY`）：显示 `Expands to: (empty)`，不要留一个空白代码块。
- **guard unknown**：仍显示展开，但在代码块后加一行 `_conditional: definition guard is unknown_`；`assumed` 同理。
- **inactive 定义**：不显示 `Expands to`；签名后以短后缀 `(inactive branch)` 提示（如不希望默认出现 guard 信息，可在 P3-002 中改为 Debug-only，但必须有明确决策）。
- **没有唯一可见定义 / 多个不同定义**：`Expands to: unknown (multiple visible definitions)` 或 `Expands to: unknown (no visible definition)`；不选其中一个。
- **实参不可得**（文件未打开、无 ContentProvider）：`Expands to: unavailable (invocation arguments unavailable)`；不回退到参数模板或猜值。
- **参数个数不匹配**：`Expands to: unavailable (macro expects N arguments, invocation has M)`。
- **P0 遇到 `#`/`##`**：`Expands to: unavailable (token paste ## requires P1)`；不把 `##` 当普通标点输出成看似合法的展开。
- **超过深度/步数/输出/时间**：先输出已确定的前缀，再标记 `_truncated: reached expansion limit (depth|steps|tokens|time)_`；状态为 `partial`。如果安全前缀为空，直接输出 unavailable。
- **展示字节超限**：算法可能已完成，但 UI 只展示前 2048 bytes，标记 `_truncated for display_`；这与算法 cap 是不同的状态，不能混为语义失败。
- **未解析的标识符**：默认保留其原样（这通常就是预处理结果）；不把“没有可见宏定义”当成错误。Debug 中可以列出“未解析标识符”，方便排障。

### 4.7 Debug Mode 额外信息

P3-002 的 Debug Mode 打开时，在默认内容之后追加（不改变默认内容）。建议字段：

- `kind: macro (function|object|opaque...)`；
- 定义位置（路径/文件，不给文档级代码行号；运行时 hover 可以显示位置）；
- `guard: active|unknown|inactive`、是否 assumed；
- 来源：`file / header / injected define / platform profile / builtin table`（当前若无法精确区分，至少区分“源码定义”与“预定义合成”）；
- 其他同名候选及其 include 距离/guard；
- 展开状态、深度/步数/token 数、是否命中 cache；
- 宏链 `A → B → C`；
- 一层展开（如果与完整展开不同）；
- `partial/unknown` 的具体原因；
- 现有 `Evidence`/`Confidence`/`UnknownWhy`。

Debug 仍然不能绕过 caps 制造无限输出；它只是让原因和来源可见。当前 LSP 的 `hoverMarkdown` 会追加 `Kind`/`Evidence`，这些通用信息在默认模式应被 P3-002 的开关抑制，否则即使 `hoverMacro` 改成简洁格式，最终响应仍会带元数据。

### 4.8 当前 clangd 对照

- clangd 当前源码把展开以 `// Expands to` 追加到 `Definition` 中（见 [Hover.cpp](https://github.com/llvm/llvm-project/blob/main/clang-tools-extra/clangd/Hover.cpp)），并通过 `Config.Hover.MacroContentsLimit` 限制长度（默认 2048，见 [clangd 配置](https://clangd.llvm.org/config)）。
- 本设计使用独立的 `Expands to:` 行 + code block，便于 Markdown 阅读和默认/display 截断；对照时比较的是**展开 token 序列**，不是 clangd 的标签排版。
- clangd 的已知限制（定义处、宏实参、builtin 等处不提供 expansion，超过限制时放弃 expansion）见 [D127082](https://reviews.llvm.org/D127082)。本设计同意“定义处不展开”的降级，但函数宏的使用点（参数可得时）应比 clangd 的旧限制更完整地支持。

---

## 5. 测试计划

测试分层遵循 `docs/TEST_STRATEGY.md`：语义用例用纯引擎值级测试；接入用 `analysis` 内存 facts；协议输出用 golden transcript；fuzz 验证健壮性；编译器对照只作开发期 oracle，不是产品依赖。

### 5.1 展开引擎表驱动语义用例

输入：宏定义集合（name/params/variadic/body） + 可选实参 token 序列；
断言：**归一化 token 序列**，不比较原始空白（除非 `#` 的字符串字面量内部空白，按 C 规则折叠）。

| # | 宏/调用 | 期望 | 依据/备注 |
|---|---|---|---|
| 1 | `#define A A`，调用 `A` | `A` | C11 6.10.3.4 p2 |
| 2 | `#define M1 M2`、`#define M2 M1`，调用 `M1` | `M1` | 互递归；调用 `M2` 得 `M2` |
| 3 | `#define C1 C2`、`#define C2 C3`、`#define C3 42`，调用 `C1` | `42` | 链式 |
| 4 | `#define foo (4 + foo)`，调用 `foo` | `(4 + foo)` | 间接自引用；对应 GCC 文档例子 |
| 5 | `#define F(x) ((x)+(x))`、`#define ONE 1`，`F(ONE)` | `((1)+(1))` | 参数预展开 |
| 6 | `#define f(a) a*g`、`#define g(a) f(a)`，`f(2)(9)` | `2*9*g` | C 标准允许另一种；gcc/clang 实测；记录选择 |
| 7 | `#define SET_BIT(REG, BIT) ((REG) |= (BIT))`、`#define BIT(n) (1UL << (n))`，`SET_BIT(GPIOA->ODR, BIT(5))` | `((GPIOA->ODR) |= ((1UL << (5))))` | 函数宏实参 + 链式 |
| 8 | `#define F(x) x`，`F`（后面不是 `(`） | `F` | C11 6.10.3 p10；不调用 |
| 9 | `#define F(x) [x]`，`F()` | `[]` | 单形参宏的空实参 |
| 10 | `#define G() [0]`，`G()` | `[0]` | 零形参宏调用 |
| 11 | `#define A 1`，`"A"` / `'A'` | `"A"` / `'A'` | 字符串/字符字面量内部不找宏名（C11 footnote 171） |
| 12 | `#define EMPTY`，`EMPTY` | 空 token 序列 | 空体 |
| 13 | `#define STR(x) #x`，`STR(a   b)` | `"a b"` | P1；空白折叠 |
| 14 | `#define CAT(a,b) a##b`，`CAT(foo,bar)` | `foobar` | P1 |
| 15 | `CAT(OBJ,2)`，其中 `#define OBJ one` | `OBJ2` | P1；`##` 操作数不预展开 |
| 16 | `CAT(,x)` / `CAT(x,)` | `x` | P1；空实参/placemarker |
| 17 | C11 6.10.3.3 的 `hash_hash` / `join(x, y)` | `"x ## y"` | P1；`#`/`##` 顺序与重扫描 |
| 18 | `#define LOG(fmt, ...) printf(fmt, __VA_ARGS__)`，`LOG("x", 1)` | `printf("x", 1)` | P2；P0/P1 应明确 unavailable |
| 19 | `#define F(x) x`，`F()` 参数个数与宏形参不匹配 | unavailable | 不猜 |
| 20 | `#define A 1`，调用 `A` 后接 `#undef A`（若 P1 做时间线） | 后者不可见 | 见 §6 的边界 |

用真实编译器对照的样例（开发期）：本地 `gcc 16.2.1` 与 `clang 23.1.7` 用 `-E -P` 对 `A A`、互递归、链式、`F(ONE)`、`f(2)(9)`、`STR(a b)`、`CAT(foo,bar)`、`CAT(OBJ,2)`、`join(x,y)`、`EPERM` 的结果一致；逐项记录在测试注释或 `testdata` 中。该对照不进入常规 CI 的硬依赖（缺编译器时 `t.Skip`）；产品运行时绝不调用它们。

建议把这些用例放在 `internal/macroexpand/testdata/` 或测试源码的表里，输入宏定义 + 调用，输出期望 token 序列。涉及 `#`/`##`/varargs 的用例按 P1/P2 分组，P0 先断言“unavailable 而不是乱展开”。

### 5.2 接入与 guard 用例

在 `internal/analysis` 用内存 facts fixture 覆盖：

- 当前文件先定义、后使用；use offset 之后的定义不参与（复用 `macroCandidates` 的本地 offset 规则）。
- include 闭包含定义；HeaderContext；未包含的头文件中的定义**不得**被找到。
- `GuardActive` 展开；`GuardUnknown` 展开但带 conditional；`GuardInactive` 不展开。
- `assume_undefined=true` 的 assumed guard 标记 conditional。
- 同名不同定义（同文件/不同 include 距离）→ ambiguous；同名同定义去重。
- 源码头文件定义 vs 内置 `__IO`/`__WEAK` 等合成宏 → **源码头文件优先**（回归 §3.2 的排序缺口）。
- 注入 defines 与源码头文件同名 → 源文件优先；无源文件定义 → 注入值。
- `#undef`（如果 P1 做）：当前文件 `#define` 后被 `#undef` 的使用点不可见。
- 函数宏：`F(X)` 与 `F(Y)` 的缓存 key 不同；实参中含嵌套括号/字符串/注释；`F` 无 `(` 不展开；实参不可得时 unavailable。
- 宏体含 `#`/`##`：P0 返回 unavailable，P1 返回正确展开；`MacroOpaque` 不错误升级类型。
- 展开结果不改变 facts/symbol/occurrence（快照前后比较）。

### 5.3 Fuzz

Go fuzz 目标（PR 跑 seed，nightly 长跑；不把 `recover` 当通过）：

- `FuzzTokenize`：任意字节做 pp-token 化，不 panic；
- `FuzzExpand`：任意字节作为宏体/实参，随机组合对象/函数宏定义；断言：
  - 不 panic；
  - 返回受 caps 约束：`depth <= 64`、`steps <= 512`、`tokens <= 2048`；
  - 不产生超长字符串（输入/输出字节上限）；
  - 结果确定（相同输入相同 token 序列）；
  - 若结果 complete，token 序列可被 tokenizer 重新切成同样的 token（语义 token 合法性断言）；
  - 自引用/互递归随机图最终终止。
- `FuzzArgs`：任意 C 片段作为函数调用实参区域，括号平衡、字符串/注释不越界；返回参数不超过 64 个、总字节不超过 64 KiB。
- `FuzzRender`：任意展开文本渲染 Markdown，确保 fence 不会被提前闭合（可选，若渲染在 analysis/lsp 层）。

### 5.4 Golden hover 转录

- 在 `internal/analysis` 增加宏 hover 的 golden（或继续使用现有 LSP 转录设施），输入包含：
  - 对象宏、函数宏、ST `SET_BIT`、protobuf-c 风格对象宏；
  - 自引用 `EPERM`；
  - `GuardUnknown`、`GuardInactive`；
  - P0/`##` unavailable；
  - 一个带 `Debug Mode` 的用例（当 P3-002 实现后）。
- 断言默认输出**不包含**路径、`kind:`、`defined in:`、`guard:` 等元数据；Debug 输出才包含。
- LSP 层 golden 检查 `Expands to:` 标签、fence 转义、`Range` 仍然指向宏名 span。
- golden 更新沿用显式 `-update` 规则（`docs/TEST_STRATEGY.md`），不自动覆盖。

### 5.5 与 clangd 对照样例

- 用 `gcc -E -P` / `clang -E -P` 对照 token 序列（可靠、可脚本化）；clangd 只作为人工/开发期 UX 参照。
- 固定一个包含上述宏的最小 fixture，手工记录 clangd hover（当前格式为 `// Expands to`）与 lwclangd 默认输出；差异只允许在标签/排版，不允许在展开 token 上。
- 不对 clangd 的具体文案做 CI 硬断言（不同 clangd 版本会变化）；把语义断言放在 `macroexpand` 层。

### 5.6 性能/内存验收

- `BenchmarkExpandTypical`：ST/protobuf 级宏；目标典型 `< 1 ms`（软目标）。
- `BenchmarkExpandWorst`：`A -> A`、64 层链、512 步宽分支；确认在 caps 内结束；记录分配与峰值，不把时间作为脆弱 CI 门禁。
- 缓存：构造相同 key 的重复 hover，验证命中；比较 generation/overlayRevision 变化后的 miss；验证缓存大小不超过 256、每项不超过 8 KiB。
- 确认没有包级可变状态/`init`（D42），没有新增对 `extract`/`index`/`lsp` 的依赖，符合现有 archtest 边界。

---

## 6. 风险与边界

### 6.1 宏定义在未包含的头文件里

- `macroCandidates` 只在当前文件、HeaderContext、include 闭包中找；**不会**为 hover 扫描整个 workspace 的同名宏。
- 如果用户包含关系不完整、include 解析失败、或宏由命令行 `-include` 引入：展开器只保留未展开 token 或返回 unavailable；Debug 说明“visible definition not found”。
- 这是“低内存 + 不猜”的必然代价，不应通过加全局宏搜索来掩盖。

### 6.2 未知 guard 与平台差异

- `GuardUnknown` 的展开是条件性的：输出可用但必须标记 conditional；不能把未知分支当 Active。
- 平台语义以 P3-004 的 Linux/glibc/架构 profile 为准；**不得**用 `runtime.GOOS` 或宿主 Windows 的宏去填充。目标平台的宏缺失时保留 token，不猜。
- `__LINE__`/`__FILE__`/`__COUNTER__` 等动态内建宏默认不替换；需要 P2 单独决定是否及如何用当前 offset/文件名求值。
- 不同编译器（gcc/clang/armcc/IAR）的扩展宏/预定义不同；内置宏表是解析辅助，不是完整的编译器仿真。遇到方言差异，宁可不展开。

### 6.3 `#undef` 与 include 顺序：现有 facts 的时间线缺口

- `macroCandidates` 以 include 距离和同文件 offset 近似可见性，但 facts 没有记录 `#undef` 事件，也没有精确的 include 处理顺序。
- 因此：
  - 当前文件 `#define A` → `#undef A` → 使用 `A`：现有候选仍可能给出 A（hover 也有同样问题）。本设计 P0 沿用同一候选入口，不新增错误；但**不宣称完整 TU 语义**。
  - 头文件中的 `#define` 与后续 `#undef`、条件 include 的先后顺序无法完全还原；同名不同赋值时按 ambiguous 处理，避免猜。
- 建议 P1 仅在当前打开 buffer 上做一个有界的 `#undef` 时间线修正（不写索引）；头文件的精确时间线需要更大的 include/预处理事实，不在第三期承诺。

### 6.4 不要影响索引正确性

- 展开只发生在查询期；不写回 `FileFacts`、不改变 `MacroClass`、不生成/修改 `Symbol`、不改变 `Occurrence`。
- 不参与 references/rename：宏展开产生的 token 不是索引事实，不应成为引用站点。
- 不改变 `#if` 三态求值、blank-and-reparse 修复或宏表合并。
- 不因为能展开 `MacroOpaque` 就把它从 opaque 升级类型；D30 的索引期策略不变（建议在 D30 旁注里明确“hover 查询期文本展开是独立展示层”）。

### 6.5 与 MacroOpaque 的降级关系

- `MacroOpaque` 可能来自：
  1. 冲突定义（同名不同体）：**不能展开**，因为候选不唯一；
  2. `#`/`##`/语句表达式/`__asm` 等：P0 对 `#`/`##` 明确 unavailable；语句表达式/`__asm` 在 token 层可展开时，hover 可以展示，但仅限展示；
  3. 非展开原因（如 `isOpaqueSingleKeyword`）：可按 token 展开文本，但类型推导仍不采用。
- 总结：**展开器由唯一性 + 算子支持 + guard 决定，不由 `MacroClass` 一票否决；类型推导则继续拒绝把 opaque/不完整展开当作确定类型。** 这是“显示可以尽力，语义不越界”的分界。

### 6.6 数据模型缺口

- **没有宏 ID**：缓存使用 `File/Span/BodyHash` 或 `Name/Body/Params` 复合键；未来若加 `Macro.ID` 可替换。
- **没有 FunctionLike 字段**：用 `len(Params)>0 || Variadic || Class==MacroFunction` 判断；注意 `#define F()` 与 `#define F` 的区别靠 `Class`。当零参数函数宏同时被分类为 `MacroOpaque` 时（例如 `#define F() a##b`），`Params` 为空、`Variadic=false`、`Class=MacroOpaque`，现有字段**无法判断它是函数宏还是对象宏**。P0 基本替换不覆盖这种形态；P1 若支持 `#`/`##`，需要先从定义源或新增 FunctionLike 字段解决（新增字段会触及 `ExtractVersion`/schema，另行评审）。如果未来改变分类器，必须同步测试。
- **没有 Origin**：零 Span 合成宏只能统一显示为“predefined”；Debug 若要精确区分工程 defines/platform/builtin，需要扩展来源通道，但不能在本设计偷偷写入索引。
- **没有 NamedVariadic**：`#define F(a, ...)` 与 `#define F(a...)` 在现有 `Params`/`Variadic` 上不可区分（都可能是 params=[a], variadic=true）。P2 实现命名可变参前必须解决：要么在查询期按宏体/定义源推断（受限、可能错误），要么做一次 model/extract 扩展（会触及 `ExtractVersion`，需单独决策）。P0/P1 不支持可变参，不受影响。
- **当前 extract 未产出 OccurrenceMacro**：实参定位依赖名字 span 与 overlay 文本；如果未来 extract 改变 occurrence 种类，不能直接把宏识别绑死在该字段上。

### 6.7 输出安全与性能

- Markdown fence 转义：宏体中的反引号/围栏/HTML 不能逃逸出代码块；用动态 fence 或等价策略。字符串字面量内的反引号也必须被 fence 包住。
- 输出 caps 对“宽分支”与“深链”使用不同计数；不能只限深度。
- 使用 `context.Context` 检查取消；取消按现有约定返回错误，时间预算超限才降级 partial。不要把取消伪装成“宏 unknown”。
- Go 的递归实现要显式传 depth/step 预算，不能依赖 Go 栈溢出；达到 caps 时返回 partial，不 panic。
- 不缓存依赖时间预算的结果；overlay 版本缺失时不跨请求缓存，避免 hover 显示旧展开。

### 6.8 明确不做

- 不做完整 C/C++ 预处理器、不做 `#include` 递归展开、不做 `#if` 驱动文本展开、不做 `-include`/`_Pragma`/行号语义。
- 不做函数宏重载/类型推导/表达式求值。
- 不做 C++ 模板实例化、重载决议、多继承、虚分派相关宏语义。
- 不在任何运行时路径执行 gcc/clang/mcpp 或子进程。

---

## 7. 决策建议摘要（供主代理/用户对齐）

### 7.1 建议直接确认

1. **算法**：采用 hide-set（Prosser）+ 资源 caps；不采用朴素深度递归；不采用完整预处理器。
2. **P0 范围**：对象宏 + 函数宏基本替换；`#`/`##` 进 P1，可变参进 P2；P0 遇到这些特性明确 unavailable。
3. **默认 hover**：签名 + `Expands to:` + 完整递归展开（不显示链/路径/证据）；Debug Mode 显示链、一层展开、guard/来源/候选/资源计数。依赖 P3-002 的 Debug 开关，当前仓库尚未实现。
4. **资源上限**：深度 64、步数 512、输出 2048 tokens、默认展示 2048 bytes、时间预算 10 ms；caps 仅作保护，超限显式 partial/truncated；不静默截断。
5. **查询期只读**：不新增索引字段、不改 schema、不改 `ExtractVersion`；展开结果不进入 references/rename；类型推导 P0 不变。建议在 D30 旁注中明确：hover 的查询期 token 展开是展示层，不改变 D30 的“函数宏只索引/不展开”索引期策略；类型推导若要消费展开结果需单独决策。
6. **缓存**：有界 LRU（256 项/每项 8 KiB），键为复合宏身份 + 参数签名 + generation + overlay 修订；没有 overlay 修订时先不跨请求缓存，P1 再接。不按 workspace 猜宏定义。

### 7.2 需要主代理/用户进一步拍板

> 2026-12-24：用户已确认按本文推荐执行（hide-set + caps、默认完整递归展开、Debug 开关放
> `.lwclangd.toml` `[hover] debug`、候选排序修正、第三期 P0+P1 范围）。仍未承诺：
> `#undef` 精确时间线、NamedVariadic 数据模型、平台 profile 接入形态；其中 `#undef` 见
> Journal P3-013，其余按 P2 或后续设计处理。
- **Debug Mode 的位置与默认值**：当前仓库没有开关实现；是 TOML 配置、LSP 初始化选项，还是 VSCode 扩展设置？这决定 `hoverMarkdown` 的证据追加如何 gating。
- **默认是否显示完整展开还是仅一层**：本文建议完整展开；若更偏好“默认一层，按住/悬停再 full”，需要额外 UI 交互，当前 LSP hover 不支持交互式展开。
- **Debug 是否放宽 2048 bytes 展示上限**：本文建议不放宽（避免超长 hover），只增加诊断信息；若排障需要完整文本，需要单独配置/命令。
- **是否现在修正 `macroCandidates` 的“内置合成宏优先于真实头文件”排序**：本文建议作为共用候选选择的修正一并做；若暂不动，展开应使用同一旧排序以保持现状（但那会把内置表当成头文件定义，显示可能不准确）。
- **`#undef` 时间线是否进 P1/P2**：本文建议 P1 先做当前 buffer 的有限修正（不写索引），头文件精确时间线后置。
- **P2 的 NamedVariadic 数据缺口**：是在查询期推断还是修改 `model.Macro`/extract（后者需要 schema/ExtractVersion 决策）？
- **平台 profile 的接入形态**：P3-004 最终通过 D70 合成 facts，还是新增只读预定义 provider？如果新增 provider，展开器的优先级表需按实际实现调整。
- **是否接受 clangd 显示格式差异**：clangd 当前用 `// Expands to`，本文用 `Expands to:` 行；需要确认产品文案偏好。

### 7.3 建议的落地顺序

1. 先落 P3-002 的 Debug/默认 hover 分层（或至少给 LSP 映射加显式 Debug 开关），否则宏 hover 的默认简洁无法真正生效。
2. 实现纯展开器 + 表驱动语义用例 + fuzz；先 P0。
3. 接入 `hoverMacro`，复用 `macroCandidates`；修正合成宏优先级；处理 guard/argument/caching。
4. 加 golden hover 转录与编译器 oracle（开发期可选）。
5. P1 做 `#`/`##` 与当前文件 `#undef`（可选）；P2 做 varargs，并先解决 NamedVariadic 数据缺口。

---

## 附录 A：引用与验证记录

外部参考：

- C11 N1570（WG14 草案，公开 PDF）：<https://www.open-std.org/jtc1/sc22/wg14/www/docs/n1570.pdf>；本设计引用的 6.10.3.1–6.10.3.5、6.10.3 p10–p12 便于阅读的 HTML 版本：<https://port70.net/~nsz/c/c11/n1570.html#6.10.3.4>
- Dave Prosser, *A complete macro expansion algorithm*（X3J11/86-196 修订/注释版）：<https://www.spinellis.gr/blog/20060626/cpp.algo.pdf>；整理说明：<https://www.spinellis.gr/blog/20060626/>
- GCC, *Self-Referential Macros*：<https://gcc.gnu.org/onlinedocs/cpp/Self-Referential-Macros.html>
- GCC internals, *Macro Expansion*：<https://gcc.gnu.org/onlinedocs/cppinternals/Macro-Expansion.html>
- clang `Token::DisableExpand`：<https://github.com/llvm/llvm-project/blob/main/clang/include/clang/Lex/Token.h>
- clang `Preprocessor` 函数宏调用检查：<https://github.com/llvm/llvm-project/blob/main/clang/lib/Lex/Preprocessor.cpp>
- clangd `Hover.cpp`（宏展开 hover 与 `// Expands to`）：<https://github.com/llvm/llvm-project/blob/main/clang-tools-extra/clangd/Hover.cpp>
- clangd 配置（`MacroContentsLimit` 默认 2048）：<https://clangd.llvm.org/config>
- clangd D127082（宏展开 hover 的限制讨论）：<https://reviews.llvm.org/D127082>
- mcpp（C/C++ 预处理器与验证套件）：<https://mcpp.sourceforge.net/>
- STM32 `SET_BIT` 定义：<https://github.com/STMicroelectronics/cmsis-device-f4/blob/master/Include/stm32f4xx.h>
- protobuf-c 生成宏 `FOO__...__INIT`：<https://protobuf-c.github.io/protobuf-c/gencode.html>
- protobuf-c `PROTOBUF_C_MESSAGE_INIT`：<https://protobuf-c.github.io/protobuf-c/group__api.html>

本地验证（2026-12-24，仅调研；产品运行时不调用编译器）：

用 `gcc 16.2.1` 和 `clang 23.1.7` 分别执行 `-E -P` 验证了下列行为，两者输出一致：

| 输入 | 观察输出 |
|---|---|
| `#define A A`，`A` | `A` |
| `#define M1 M2` / `#define M2 M1`，`M1` / `M2` | `M1` / `M2` |
| `#define C1 C2` / `C2 C3` / `C3 42`，`C1` | `42` |
| `#define F(x) ((x)+(x))` / `#define ONE 1`，`F(ONE)` | `((1)+(1))` |
| `#define f(a) a*g` / `#define g(a) f(a)`，`f(2)(9)` | `2*9*g` |
| `#define STR(x) #x`，`STR(a   b)` | `"a b"` |
| `#define CAT(a,b) a##b`，`CAT(foo,bar)` / `CAT(OBJ,2)` | `foobar` / `OBJ2` |
| C11 `hash_hash`/`join(x, y)` 例子 | `"x ## y"` |
| `#define LOG(fmt, ...) printf(fmt, __VA_ARGS__)`，`LOG("x", 1)` | `printf("x", 1)` |
| `#define SELF (4 + SELF)`，`SELF` | `(4 + SELF)` |

这些结果用于校准测试期望；不意味着运行时需要或允许调用外部预处理器。

本地代码事实（实现前复核）：

- `internal/analysis/scope.go`：`macroCandidates` 的 include 距离排序、guard 过滤、同文件 offset 规则；内置合成宏的零 Span 与“源码头文件优先”修正点。
- `internal/analysis/query.go`：`hoverMacro` 和 `lsp.hoverMarkdown` 目前仍会输出完整元数据。
- `internal/extract/extract.go`：D70 的注入 defines 被合成进 `defs`，再写入 `FileFacts.Macros`；注入条目没有 Origin。
- `internal/extract/macrotable`：当前 70 个 Entry、`Select` 去重后 66 个名字；这是现有“内置宏表”的展开来源。

---

本文的 `P3-003` 宏展开结论与 caps 建议，待实现前由主代理/用户确认；确认后再更新 `docs/JOURNAL.md` 与 `docs/IMPLEMENTATION_MAP.md` 的决策表。本文不修改任何 `.go` 代码，也不提交 git commit。
