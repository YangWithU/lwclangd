# Completion + SignatureHelp 设计（二期）

> 状态：设计稿（未实施）。对应 `docs/IMPLEMENTATION_MAP.md` D05/D12/D34/D38/D51、§7.2 二期清单。
> 原则：遵循 D12/D38——推导不出就返回空/unknown，绝不猜测；成员访问链深度限制沿用 si-lite 派生的 depth 预算。

---

## 1. 触发上下文分类

入口函数（规划）：`internal/analysis` 新增 `Completion(ctx, Query) CompletionList` 与 `SignatureHelp(ctx, Query) (*SignatureHelp, error)`，挂在 `Engine` 上，与 `Hover` 平级。LSP 层在 `internal/lsp/mapping.go` 的 `serverCapabilities()` 增加 `CompletionProvider` / `SignatureHelpProvider`，`lookupMethod`（`internal/lsp/server.go`）增加 `textDocument/completion`（fast）与 `textDocument/signatureHelp`（fast）两个 methodSpec。

上下文识别的第一步是拿到光标处文本；打开文件的最新字节来自 `Snapshot.OverlayContent`（`internal/workspace/snapshot.go`），与 hover 取文本路径一致。树层信息经 `parse.Node`（`internal/parse/node.go`：`Kind()/Parent()/ChildByField()/IsError()/IsMissing()`）从 overlay 的 tree-sitter 树取得；表达式级信息复用 `analysis.SyntaxProvider.ExprAt`（`internal/analysis/syntax.go`）。

不完整 token 的节点形态注意事项：tree-sitter 对 `X->` 会产出 `field_expression`（`field: MISSING` 或缺 `field` 子节点），对 `usr_` 前缀会产出 `identifier` 且其 span 覆盖前缀本身。识别必须**先按字节文本看光标前缀，再用节点定位容器**，不能只依赖 named child——`MISSING` 节点 `IsMissing()==true`、span 为空，这是前缀识别优先的原因。

| # | 上下文 | 识别方式 | 结果来源 | 例 |
|---|---|---|---|---|
| C1 | 成员访问 `X->` / `X.` / `X->a` | 文本回扫：光标左侧最近非空白为 `->` 或 `.`（`->` 优先匹配两位）；或 tree-sitter `field_expression` 节点，光标在其 `field` 段（含 MISSING field） | 复用 hover 推导路径：`typeResolver.exprType`（`internal/analysis/resolve.go`，receiver 侧走 `resolveMember` 的前半段）→ 拿 receiver 的 `model.Type` → `unwrapPointerLike` 处理 `->`（指针/`operator->`），`unwrapToNamed` → record `Symbol` → 枚举成员（见 2.2）。推导不出（`isUnknown()`，D38）→ 返回空列表，不降级到按名字猜 | `USART1->` 列 `SR/DR/BRR/CR1…`；`pkt->hdr.` 两级链 |
| C2 | 标识符前缀 `usr_|` | 光标左侧是 `[A-Za-z_][A-Za-z0-9_]*` 且不在 C1/C3/C4 上下文；节点为 `identifier` / `type_identifier` / `field_identifier`（`field_identifier` 出现在 C1 位置时归 C1） | 四层可见符号，复用 D34 排序：局部（`fileView.symbolsInScope` + `innermostScope`，`internal/analysis/scope.go`；局部变量用 `declEnd` 过滤"声明后可见"）→ 文件级（`buildFileView` 产出的 file scope 符号）→ include 闭包（`Snapshot.Includes`/`Includers` 的可见性规则）→ workspace（`Engine.WorkspaceSymbols` 的 `fuzzyScore` 路径）→ 库 roots（root priority 排后）。前缀过滤用 `fuzzyScore`/`isSubsequence`（`internal/analysis/query.go`）；无前缀时全列 | `usr_` 列 `uart_send/USART1/usr_fifo_put` |
| C3 | `#include "` / `#include <` | tree-sitter `preproc_include` 节点 + 光标在其 `path` 字符串内；或文本行首匹配 `^\s*#\s*include\s*["<]` | 引号 `"`：当前文件目录 + include roots（D35 顺序：显式 `-I` → `include_roots_above` → tail match），相对路径逐段列出；尖括号 `<`：仅 include roots。结果为文件路径字符串（`CompletionItemKind = File`）。歧义路径都列出，不猜 | `#include "stm32|` → `stm32f1xx.h`、`stm32f1xx_hal.h` |
| C4 | 预处理位置 `#define |` / `#undef |` / `#if defined(|)` | 行首 `#\s*(define|undef|if|elif|ifdef|ifndef)` 且光标处于指令名位置；或 `preproc_def`/`preproc_call` 节点 | 文件内宏（`fileView.macroAtOffset` 所在的宏表）+ include 闭包宏，按 D34 距离排序。`#include MACRO` 场景一期 unresolved（D35），补全同样不展开宏，只列宏名 | `#define USE_HAL_|` → 已知 `USE_HAL_DRIVER` 类宏 |
| C5 | 函数调用参数位 `uart_send(|`、`f(a, |)` | 见 §3：tree-sitter `call_expression` 的 `arguments: argument_list`，光标在括号内 | `signatureHelp`，见 §3 | `uart_send(USART1, |` 高亮第 2 参数 |
| C6 | 不可补全 | 字符串字面量（`string_literal`，C3 除外）、注释（`Node.IsExtra()` 的 comment）、`preproc_arg`（宏体内部，非指令名位置） | 返回 `CompletionList{Items: [], IsIncomplete: false}`，与 D12 "不猜"一致 | `"hello |`、`/* |`、`#define X (A | B)` |

优先级与去重：一个光标位置只命中一类。判定顺序 C6 → C3 → C4 → C1 → C5 → C2（字符串/注释先排除，防止 `X.` 出现在字符串里误触发；`->` 判定在标识符前缀之前，因为 `X->a` 的 `a` 同时满足 C1 与 C2 前缀形态）。

## 2. 数据流与响应路径

### 2.1 总体链路

```
LSP position (UTF-16) → byte offset（复用 internal/text 现有 UTF-16 转换，hover 同路径）
  → Snapshot（OverlayContent + Overlay facts + store）       ← 读快照，见 §4
  → 上下文识别（文本回扫 + parse.Node）                       ← 纯函数，可表驱动测试
  → 符号收集（analysis 各 provider）
  → 排序（D34 candidateLess 排序轴） + 截断（上限 100 条）
  → CompletionItem 映射（internal/lsp/mapping.go 新增 completionItem()）
```

### 2.2 符号收集细则

- **C1 成员枚举**：现有 `resolveMember`/`memberLookup` 是"按名字找"，补全需要"列全部"。新增 `enumerateMembers(rec model.Symbol) []model.Symbol`：直接调 `env.memberSymbols(rec, "")` 若其实现支持空前缀，否则在 `queryEnv` 上加按 record scope 聚合的枚举（复用 `memberSymbols` 的查询路径与 `anonymousMembers`/`baseMembers` 的匿名展开 + 基类链逻辑，基类链深度沿用现有 guard）。成员带所属声明类型 `model.Type`（`TypeString`，`internal/analysis/type.go`）作 detail。overload 组按 D51 "不合并"原则：方法只列一次（label 为名字），签名在 detail 里给首个声明，不展开重载数组——重载排名是二期更后阶段。
- **C2 可见符号**：局部直接遍历 `fileView` 当前 scope 链（不走 name lookup）；文件级以上走 `SymbolsByName`/workspace 查询需前缀非空（无前缀的"全列"只做到 include 闭包层，workspace 层必须有前缀，避免全库扫描——低内存目标 D37）。
- **C3 头文件**：复用 `internal/workspace/includes.go` 的 include 解析候选集；只列 `.h/.hh/.hpp` 等头扩展，引号模式额外允许当前目录相对路径。

### 2.3 排序与截断

- 排序完全复用 D34 轴：可见性层级（局部 > 同文件 > include 闭包距离 > workspace > 库 root priority > 系统）→ guard 状态 → 声明/定义偏好（`isDefinitionForNav`）→ 路径接近度。补全不使用 `signatureMatchRank`（无 call context）。
- C1 内部追加微调：位域/静态成员不特殊处理；函数指针成员排后（插入成本高，编辑器行为差异大）。
- 截断：排序后取前 **100** 条，`CompletionList.IsIncomplete = true` 当且仅当"被截断或 workspace 层因无前缀未扫"。`IsIncomplete=false` 的列表客户端不会再请求，必须保证语义完整。

### 2.4 CompletionItem 映射

| LSP 字段 | 来源 |
|---|---|
| `label` | 符号名 / 头文件相对路径 |
| `kind` | `model.SymbolKind` → LSP Kind 映射（复用 hover/workspace 已有映射习惯：`Struct/Variable/Function/Enum/EnumMember/Field/Constant/Macro(`kind`=Function)/Keyword 不做） |
| `detail` | `hoverSignature(s)`（`internal/analysis/query.go`）或 `TypeString(s.Type)`；C3 为绝对路径 |
| `documentation` | 空（一期无注释抽取，不造）；guard 非全 Active 时附 caveat 文本（沿用 `guardCaveats` 风格） |
| `insertText` | 缺省用 label；函数补 `name(` 不带参数占位（snippet 支持一期未声明 capability，不做 `insertTextFormat: Snippet`） |
| `sortText` / `filterText` | 不设——已按 D34 排序，客户端按序展示；`filterText` 缺省等于 label |
| `data` | 不设（无 resolve provider；`completionItem/resolve` 一期不注册） |

### 2.5 runQuick 适用性

适用。`server.go` 的 `fastSem`（`defaultFastSlots = 2`，`queryHover` 已走 `heavy: false` 路径）正好覆盖补全的请求特征：高频、低延迟预算、无跨文件重查询。两个 methodSpec 注册为 `heavy: false`。注意：C2 无前缀 + workspace 层被禁（见 2.2），C3 首次触发可能扫 root 目录——若该路径实测超预算，将 C3 升级为 `heavy: true`（改动仅 `lookupMethod` 一行），设计上预留此开关。取消支持沿用现有 `cancelByID`/`reqEntry` 机制（`$ /cancelRequest` 已注册），completion 处理函数需在收集循环内检查 `ctx.Done()`（收集可能上万符号，这是与 hover 不同的强制要求）。

## 3. signatureHelp 设计

### 3.1 活跃参数定位

1. tree-sitter 定位光标所在的 `call_expression` → `arguments: argument_list` 节点；`IsMissing` 的空参数列表也认（`f(|` 形态）。
2. 若节点缺失（如刚删了括号），文本回扫：从光标向左找最近未配对 `(`，同时计数逗号与嵌套括号/下标/大括号深度；`(`、`[`、`{` 加深度，`)`、`]`、`}` 减，深度回到 0 的 `(` 即调用开括号；期间逗号深度为 0 时 `activeParameter++`。
3. `activeParameter` 上限为候选签名参数数 - 1（C 可变参数 `...` 对应最后一个形参位置）。逗号之后、下一实参之前的光标位置算下一参数（与 clangd 一致）。
4. 宏调用 `MACRO(a, |)` 一期不支持：宏体非函数形参语义（D49 不做宏展开），返回空。

### 3.2 候选集与一期策略

被调函数解析复用 hover/definition 的 callee 路径：`targetFromExprOcc` → `filterTargetSymbolsByCall`（`internal/analysis/query.go`，已有 `callInfo` arity 过滤）。

**建议采用 D51 口径的弱化版："全列出不排名，但按 arity 预过滤"**：

- 解析出唯一 symbol：给该签名单候选（`TFunction.Ret/Params` 来自抽取的结构化类型，D51 禁止从 signature 文本截取）。
- 解析出多个 symbol（overload 集或跨 include 同名）：**全部列出**，不做类型匹配排名（D51 明确 overload 排名二期），但丢弃 arity 明显不匹配（参数位数 < activeParameter 且非 variadic）的候选，避免用户翻页到不可能的签名——这是过滤不是排名，不违反 D51。
- 解析不出（receiver unknown / 未在闭包内）：返回空 `SignatureHelp`，标 `activeSignature=0`，不猜。
- `SignatureInformation`：`label` 用 `hoverSignature`；`parameters` 逐个 `ParameterInformation{label: 参数名或类型拼写}`；`documentation` 空。

### 3.3 取消

与 completion 同路径：`ctx.Done()` 检查 + 现有 `$ /cancelRequest`。signatureHelp 通常被客户端在每次按键重复触发，旧请求必须可取消以免占满 fastSem。

## 4. 增量解析与去抖

### 4.1 现状

`Workspace.DidChange`（`internal/workspace/overlay.go`）立即更新 overlay 内容与 `ov.Seq`，但 fact 抽取是 **debounced**（`opts.debounce` / `maxDebounce` 双闸）；`Snapshot` 是一次性拷贝（`Workspace.Snapshot()` → `newSnapshot()`），携带 `Generation` 与 overlay 状态。`queryAdapter.DidChange` 走 `ws.DidChange(..., 2)`，即版本比较防回退已就位。

### 4.2 竞态与策略

补全请求可能在 overlay 内容已更新、facts 尚未重抽的窗口内到达。后果与处理：

| 数据 | 窗口内状态 | 处理 |
|---|---|---|
| overlay 文本（C1-C6 的光标/节点判定） | 总是最新 | 直接用 `Snapshot.OverlayContent`，无竞态 |
| 局部符号（C2 局部层、C1 receiver 是刚输入的局部变量） | facts 落后：刚声明的变量可能不在 | 可接受：下一键击 facts 到齐后自然出现；**不做**轻量即时重抽（违反 D37 低内存/低 CPU 预算且引入双解析竞态） |
| 文件级以上符号 | 上一次抽取的稳定快照 | 正确 |

关键不变量：**一次 completion 请求内所有读操作必须落在同一个 `Snapshot` 上**（拷贝即一代，overlay + store 一致）。实现上 `Engine.Completion` 与 `Hover` 同样只接受 facts/快照入参，不在 analysis 层二次访问 workspace——这一条写进 `internal/archtest`（现有架构测试包）约束。

### 4.3 延迟预算（p95 < 50ms 可达性）

- 文本回扫 + 单文件 tree-sitter 节点定位：µs 级（tree 已在 overlay 抽取时建好；若 overlay 树未随 Snapshot 暴露，需要在 Snapshot 中带上该文件最近的 parse tree 句柄——parse 包已有 tree 生命周期管理 `ErrTreeClosed`，补全只读不重 parse）。
- C1：`enumerateMembers` 是单 record 内遍历，量级 < 数百成员，< 1ms。
- C2：局部+文件级+闭包为 map/有序遍历；workspace 层需前缀且走现有 SQLite name intern 查询（`SymbolsByName` 路径），单次 < 5ms 量级（一期 hover/workspace 已验证此路径延迟）。
- C3：首次扫 root 可能数百 ms——放 cold cache（session 级缓存路径列表，进程内非全局，符合 D42），首次不达预算、后续 < 5ms。
- 结论：C1/C2/C4/C5 p95 < 50ms 可达；C3 首次除外（文档标注）。风险点在 100 条上限内的排序开销，`candidateLess` 已是 O(n log n)，可忽略。

## 5. C++ 子集边界

支持（一期已有的语义之上）：

- **类成员**：单继承基类链（`baseMembers`）、匿名成员展开（`anonymousMembers`）、`operator->` 智能指针解引用（D51 小规则，resolve.go 已实现）→ C1 全部继承这些能力。
- **命名空间成员**：C2 局部/文件层之后插入 namespace 层（`fileView.scopeByQualified` + `nsMatches`）；`ns::` 前缀（光标在 `::` 后）按 C1 同构处理：receiver 推导走 namespace 而非 record，识别方式为文本回扫 `::`（成员访问识别加一个 `::` 分支，结果来源是 scope 枚举而非 struct 字段）。
- **方法补全**：C1 对 record 的 member scope 枚举自然包含方法（member `NameSpace` 过滤放宽到 member+ordinary of record scope）。

降级（显式不做，per D51/7.3）：

| 特性 | 降级行为 |
|---|---|
| 模板（`vector<T>.` 等） | `splitTemplateName` 识别出模板名 → receiver 标 `UnknownUnsupported` → C1 返回空 |
| 重载排名 | 全列出（§3.2），C1 方法名只列一次 |
| 多继承/虚函数 | `baseMembers` 只走单继承链，多基类取第一个能命中的，其余忽略（与 hover 一致，不新造行为） |
| ADL / lambda / `auto` 推导失败 | receiver unknown → 空 |

## 6. 测试计划

### 6.1 上下文分类表驱动（analysis 层，纯函数）

表驱动：`(source, cursorOffset) → contextKind`，覆盖：

- C1：`.`、`->`、`X->a`（token 中间）、`X.`（无空格/有空格）、链式两级、receiver 为 typedef、receiver unknown（期望空）、`operator->` 链。
- C2：有前缀/无前缀、前缀横跨 token（`usr_` 是完整 token）、`::` 分支。
- C3：`"` 与 `<`、`#include MACRO`（期望 C4 或空）、字符串里的 `"x.`（期望 C6）。
- C4：`#define`/`#undef`/`defined(`、宏体内（期望 C6）。
- C5：空参、逗号后、嵌套括号、`IsMissing` 参数列表。
- C6：行注释、块注释、字符串。

### 6.2 golden LSP 转录（internal/lsp/golden_test.go 体系）

| 用例 | 要点 |
|---|---|
| EDGE_CURSOR_MID_TOKEN | 光标在 `USART1` 中间发 completion → 前缀取 token 已输入部分，不崩不重复 |
| EDGE_NO_PREFIX | `X.` 后无字符 + `foo(` 内无字符 → 全列/签名候选 |
| EDGE_ARROW_NO_CHAR | `->` 后光标即 EOF/行尾 → C1 正常（文本回扫到 `->`） |
| EDGE_MACRO_MEMBER | `#define REG ((USART_TypeDef*)0x40011000)` 后 `REG->` → 宏损伤场景：receiver 推导按现有宏表规则，推导不出则空（不猜，D12） |
| EDGE_CANCEL | completion 后立即 `$ /cancelRequest` → 无泄漏（对齐 concurrency_test 习惯） |
| EDGE_RACE_DIDCHANGE | didChange 后立刻 completion（对齐 T1 笔记 `TestLSP_NotificationOrder`）→ 看到更新后文本 |
| EDGE_ISINCOMPLETE | 前缀命中 > 100 → IsIncomplete=true 且前 100 排序正确 |

### 6.3 性能冒烟

对齐 T1 的 `TestApp_LatencyBudget` 形态（nightly/性能门禁）：steady 状态下 completion p95 采样；C3 冷/热缓存分离统计。

## 7. 原子提交拆分

依赖顺序，每个提交可独立验证（编译 + 既有测试全绿）：

1. **commit 1 — analysis 层补全内核**：`Engine.Completion` + 上下文识别（C1-C6 纯函数）+ `enumerateMembers` + C2 四层收集与 D34 排序；表驱动测试（6.1）。不含 LSP 映射。C3 头文件路径枚举含在接口后（返回 root 扫描委托），实现可 stub。
2. **commit 2 — analysis 层 signatureHelp**：`Engine.SignatureHelp` + 活跃参数定位 + D51 口径候选过滤；C5 相关测试。依赖 commit 1 的上下文识别框架。
3. **commit 3 — LSP 接线**：`serverCapabilities` 注册、`lookupMethod` 两个 fast methodSpec、`mapping.go` CompletionItem/SignatureHelp 映射、Service 接口扩展（`internal/lsp/service.go`）、golden 转录用例（6.2）、archtest 快照一致性约束（4.2）。
4. **commit 4 — include 补全与缓存**：C3 头文件路径枚举实现 + session 级路径缓存 + 取消检查点补齐 + 性能冒烟（6.3）。依赖 commit 3 的 Service 通道。
