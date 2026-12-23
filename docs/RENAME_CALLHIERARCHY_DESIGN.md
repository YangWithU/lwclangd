# 二期设计：rename（fail-closed）与 call hierarchy

状态：设计稿（未实现）。前置决策引用：D13（局部变量仅打开文件解析）、D26（字节偏移 ↔ UTF-16 边界转换）、D28/D66（occurrence 落库、调用点不写 symbol_id、查询时解析）、D33（作用域与命名空间分离、static 可见性 = 定义文件 + 传递 include 闭包）、D34（候选排序）、D37（只读快照 = 索引 generation + overlay、有界缓存）、D38（Unknown 显式返回、诚实原则）。依据笔记：`research/notes/D2a-loom-techne-canopy.md` §2.3 fail-closed rename 流程、`research/notes/B1-norn.md` §3.5 CSR 调用图。

假设：跨文件按名字反查接口 `OccurrencesByName(ctx, ns, name) ([]model.SymbolOccurrence 位置 + 文件, error)` 已由 OCCURRENCE_LOOKUP_DESIGN 提供；本文只依赖"按 (namespace, name) 返回 use-site 位置"这一契约，不依赖其存储细节。

---

## Part A：rename（fail-closed）

fail-closed 的含义（borrow 自 techne，见 D2a §2.3）：**任何一处引用的证据不足以证明它指向同一符号，就整体拒绝，绝不部分改写。** 宁可拒绝也不写坏代码。这与一期的 `Coverage`/`Caveat` 原则（空结果不等于不存在）是同一立场的写路径版本。

### A.1 流程

三步：`prepareRename` → `rename` → 候选收集 + 逐处校验 → `WorkspaceEdit`。

```
prepareRename(file, position)
  1. 定位光标下符号：走与 definition 相同的入口
     （analysis.Engine.Definition 同款 targetSet 构建，复用
     query.go 中 targetFromExprOcc 的 occurrence 辅助路径）
  2. 无法定位 / 符号是宏拼接产物 / 不支持改名的 kind → 返回 nil（LSP 允许返回 null 表示不可改名）
  3. 返回占位名（symbol.Name）+ symbol 自己 NameToken 的 Range

rename(file, position, newName)
  1. 校验 newName 合法 identifier（C/C++ 词法），否则 fail
  2. prepareRename 的第 1 步再跑一次，拿到 targetSet（多候选时 fail-closed：
     candidates > 1 且 env.sameEntity 无法归并 → 拒绝）
  3. 收集候选引用（见 A.2）
  4. 逐处校验（见 A.3），任意一处 fail → 返回 RenameError，
     带首个失败位置与原因码，整体拒绝
  5. 全部确认 → 生成 WorkspaceEdit（见 A.4）
```

校验通过后还需 occurrence 与符号"同实体"确认：复用 `queryEnv.sameEntity`（`internal/analysis/scope.go`，already exists，做 linkage/kind/qualified-name 归并）。名字解析入口复用 `env.lexicalLookup(name, ns, offset)` + `env.globalCandidates(name, ns)`，与 `targetFromExprOcc`（`internal/analysis/query.go`）在调用点导航走的路径完全一致——rename 不引入第二套名字解析，避免两套结果不一致。

### A.2 候选收集：反查 + overlay 合并

候选来源两路，合并去重：

1. **磁盘索引**：`OccurrencesByName(ctx, ns, name)`，ns 取 targetSet 的 namespace（`model.NameSpaceOrdinary/Tag/Macro/Member`）。注意 occurrences 只存 name/NS，不含 symbol_id（D66），所以反查返回的是**同名候选**，逐处校验负责绑定到目标符号。
2. **打开文件 overlay**：`workspace.Snapshot` 的 overlay（D37）里，打开文件有当前未保存内容的 FileFacts；从其 `FileFacts.Occurrences` 线性过滤 `Name == name && NS == ns`。overlay 内容以**文档版本**为准，磁盘同名位置忽略（overlay 优先，避免编辑缓冲和索引代混合出旧偏移）。

去重键：`(file, span)`，file 用 `model.FileID`。

### A.3 逐处校验（fail-closed 核心）

对每个候选 occurrence `(file, span, name, kind, ns, guard)`：

1. **重新解析**：在该文件的 facts 上执行与 A.1 第 2 步相同的 targetSet 解析（`lexicalLookup` → 失败则 `globalCandidates`，D34 排序在 rename 场景**不用于猜测**：只有 top 候选与 rename 目标 `sameEntity` 为 true 才算通过，并列多候选一律 fail）。
2. **static 可见性检查**：目标符号 `Engine.isStaticSymbol` 为 true 时，引用文件必须在 `Engine.includeClosure(defFile)` 闭包内（`queryEnv.staticVisible` / `queryEnv.inClosure`）。闭包外的同名 occurrence → fail（原因码 `static-outside-closure`）。
3. **宏体 / Guard 不确定处**：
   - occurrence 的 `Guard != model.NoGuard` 且 `queryEnv.guardState(file, g)` 返回 Unknown → fail（原因码 `guard-unknown`，D38：不确定显式返回）。
   - occurrence 落在**某个宏定义体 span 内**（`fileView.macroAtOffset` 判定属于哪个宏，再用 `model.Macro` 的定义 span 判断）→ 该 occurrence 是宏展开产物还是字面引用不可区分 → fail（原因码 `inside-macro-body`）。
4. **写操作（Write=true）同样参与**：`SymbolOccurrence.Write` 不影响校验流程，改名必须连写点一起改。

**失败即整体拒绝**，返回 LSP error（`internal/lsp/errors.go` 已有错误形态可扩展），message 含首失败位置（`path:line:col`）+ 原因码 + 简短解释。同时返回全部失败点的摘要（数量 + 前 5 个），供用户决策（手动改或先修 guard）。

### A.4 逐处校验成本分析

设 N = 候选 occurrence 数（同名 use-site 总数）：

- 每处校验 = 该文件 `factsFor`/`view`（`Engine.view` 有缓存，scope.go）+ `lexicalLookup`/`globalCandidates`。同文件内 scope chain 计算（`queryEnv.scopeChain`）与 cache（`includeClosureCache`，IMPLEMENTATION_MAP §索引缓存行）可复用；**跨文件冷查询是主要成本**：每个文件首次校验需建 `queryEnv`（`Engine.newEnv`，一次 includeClosure，约 O(闭包文件数)），之后同文件 occurrences 共享 env。
- 预算：单文件 env 构建 ≈ 一期 definition 查询同量级（目标 < 50ms/文件）；`lexicalLookup` 每处 < 1ms（scope 内符号按 name 索引）。N ≤ 500、涉及文件 ≤ 50 时总延迟预算 **< 2s**（LSP rename 是一次性交互操作，可接受）。
- **批量优化**：v1 不做。按文件分组处理天然共享 env；若实测超预算，v2 再加（a）同文件 occurrences 按 `(name, ns)` 分组合并解析、（b）`sameEntity` 结果 memo（scope.go 同名候选集合对 offset 之外的输入不变时结果不变）。**不要预加缓存**：rename 频率低，复杂度换不回收益。

### A.5 文本编辑生成

1. **字节偏移 → UTF-16**（D26）：复用 `text.LineIndex`（`internal/text/lineindex.go`）：
   - `PositionAt(offset)` 给 (line, utf16Col)，`UTF16Len(b)` / `utf16PrefixUnits` 支撑列换算；`ByteOffsetAt(line, utf16Col)` 反向。LSP 层已有先例 `spanToRange(idx, span)`（`internal/lsp/mapping.go`）。
   - overlay（未保存缓冲）文件用 `session.lineIndex(file)`（`internal/lsp/docs.go`，基于 didChange 后的当前文本建 `text.NewLineIndex`）；磁盘文件由 app 层读当前盘上字节建 index。**每个编辑用其所属文档的 LineIndex，不混用。**
2. **WorkspaceEdit 组装**：按文件分组，组内 span 按倒序排列（从后往前替换，避免偏移漂移）；单文件内多个 occurrence 合并为一个 `TextDocumentEdit`（version 标 overlay 文档版本，磁盘文件用 `version: nil`）。多文件包成 `changes: map[uri][]TextEdit`。
3. **overlay 一致性**：overlay 文件的编辑基于**当前文档版本**的偏移（occurrences 来自 overlay 解析，天然一致）；磁盘文件的编辑基于**索引代（generation）**。若 rename 处理期间 generation 前进或目标 overlay 文档被再次 didChange → 全部作废重算（应用层在生成 WorkspaceEdit 前比对快照 generation + overlay version，变了就从头跑 A.1；这是 rename 的自愈，不是 fail）。
4. **提交前 drift 检查（borrow techne seal）**：v1 只改 overlay 打开文件 + 磁盘文件一次性写回；写盘前对每个磁盘文件比对收集时读到的 content_hash（`files` 表已有该列，D53），不一致 → 拒绝（原因码 `file-drift`）。v1 不做 editor 侧 sha256 双向握手，依赖 LSP 客户端按 WorkspaceEdit 原子应用。

### A.6 边界

| 场景 | 行为 |
|---|---|
| 宏拼接 `x##y` | extract 侧检测到 token-pasting（`internal/extract` 有 paste 标记时；若当前未标记，则在 rename 校验阶段：目标符号 name 出现在任一 `Macro` 定义体且体中含相邻 `##` → fail）。原因码 `macro-paste`。检测到即 fail-closed，不做拼接重写。 |
| 局部变量 | 只考虑**打开文件**（D13：局部变量仅对打开文件解析）。目标符号 `isLocalSymbol`（scope.go）为 true 时：候选只从 overlay 打开文件的 occurrences 收集，且 `fileView.localOutOfScope` 排除闭包外同名。磁盘索引不参与。 |
| `#define` 宏名改名 | 目标 kind = `model.SymbolMacro`：反查用 `ns = model.NameSpaceMacro`（`env.macroCandidates` 同源）；调用点 kind 为 `OccurrenceMacro` 的全部纳入。宏体的 A.3 第 3 条规则对宏名本身不适用（定义体不是"别的宏的展开"），但**嵌套：宏 A 的体里调用宏 B，改 B 名时 A 的体落 inside-macro-body** —— B 的名字在 A 体中是字面拼写，校验规则改为：该处解析能唯一定位到 B → 通过；定位到别的宏或并列 → fail。即对宏名 rename，`inside-macro-body` 收窄为 `macro-body-candidate-ambiguous`。 |
| 函数指针赋值右值（`fp = f;`） | occurrence kind 为 `OccurrenceIdent`，正常解析；解析不唯一 → fail，不特殊处理。v1 不建模取址语义。 |
| 目标符号在 `headers_only` 库 root | 引用收集覆盖了库源码 root 的 occurrences（headers_only=false 的 root）→ 可以 rename；root 被排除/未索引 → `Coverage != Total` → 整体 fail（原因码 `coverage-partial`）。对应 D2a §2.3 "rename 要求 Coverage=Total"。 |

### A.7 测试（golden 转录用例清单）

| 用例 | 要点 |
|---|---|
| `rename/same-static-different-files` | a.c 与 b.c 各有 `static int helper(...)`；对 a.c 的 helper rename，b.c 的同名 helper 及其引用必须**不被触碰**（D33 static 闭包）；对 b.c 里的 a-helper 越界引用构造 → 整体拒绝 |
| `rename/macro-body` | `#define WRAP(x) do_helper(x)`；rename do_helper，WRAP 体内引用按 A.6 宏名规则判定；构造歧义宏体 → fail（`macro-body-candidate-ambiguous`） |
| `rename/macro-paste` | `#define JOIN(a,b) a##b`，rename JOIN → 直接 fail（`macro-paste`） |
| `rename/guard-unknown` | `#if FEATURE` 内引用，FEATURE 无定义 → fail（`guard-unknown`）；FEATURE 已定义（TActive）→ 通过 |
| `rename/local-variable` | 局部变量在打开文件 rename 成功；磁盘上另一文件含同名局部变量（未打开）→ 不触碰；局部变量出块引用 → fail |
| `rename/cross-include-closure` | main.c → a.h（static inline helper）→ main.c 引用；rename main.c 中的调用点，头文件定义 rename 一并完成 |
| `rename/multi-file-edit` | 3 文件 7 处引用，WorkspaceEdit 结构、倒序 span、UTF-16 列含中文/emoji 行 |
| `rename/ambiguity-refuse` | 重载同名函数（arity 无法唯一区分）→ fail-closed 拒绝，错误列出并列候选 |
| `rename/overlay-consistency` | didChange 后未保存再 rename：编辑基于 overlay 版本偏移；rename 过程中再次 didChange → 重算 |

### A.8 原子提交拆分（rename）

1. **C1：prepareRename + rename 请求分发与不可改名判定**。`internal/lsp/service.go` Service 接口加 `PrepareRename`/`Rename`，`internal/lsp/mapping.go` 加 protocol 映射（复用 `spanToRange`/`text.LineIndex`）；此提交 fail-closed 只做"定位 + 明确不可改名"，返回 nil/null。不含跨文件。
2. **C2：候选收集 + 逐处校验引擎**。新增 `internal/analysis/rename.go`（或 app 层）：`OccurrencesByName` 反查 + overlay occurrences 合并 + `lexicalLookup`/`sameEntity`/`staticVisible`/guardState 校验；含原因码常量与单测。
3. **C3：WorkspaceEdit 生成 + drift 检查 + golden e2e 转录**。多文件编辑组装、倒序替换、UTF-16 映射、generation 比对、content_hash 校验；补 A.7 全部用例进 `internal/lsp/testdata` golden。

---

## Part B：call hierarchy

### B.1 数据模型与协议形态

调用边（call edge）= 一条 `OccurrenceCall`（`model.OccurrenceKind`，`internal/model/types.go`）occurrence，其**查询时解析**出的目标符号是 callee；occurrence 所在的 `enclosingFunction(offset)`（`internal/analysis/scope.go`）是 caller。不建持久化图（对照 B1-norn §3.5 CSR 图：Norn 需要 `out_off/out/in_off/inc` 全内存常驻，违反 D37；我们按需惰性查，图是查询的派生物）。

LSP 协议三段：

```
textDocument/prepareCallHierarchy (file, position)
  → 定位函数符号（与 definition 同路径 targetSet），
    返回 CallHierarchyItem { name, kind, uri, range, selectionRange,
    detail: qualifiedName + guard 标注 }
callHierarchy/incomingCalls (item)
  → 找 callee = item 的函数符号；
    反查 OccurrencesByName(ctx, Ordinary, callee.Name) 过滤 Kind == OccurrenceCall；
    每条 occurrence：resolveCallTarget(occ) == callee（sameEntity）→
    caller = enclosingFunction(occ.Span.Start)；从 spans 构造 CallHierarchyIncomingCall
callHierarchy/outgoingCalls (item)
  → 在 caller 函数体 span 内取 OccurrencesByName 本文件 occurrences（或文件全量
    occurrences 过滤 caller 体内，用 enclosingFunction 判定归属）过滤 Kind == OccurrenceCall，
    逐条解析 callee；去重后返回 CallHierarchyOutgoingCall
```

`resolveCallTarget` 是新增的纯函数：输入 occurrence 所在文件 env + occurrence，输出 `targetSet`（`lexicalLookup`/`globalCandidates`/D34 排序），与 definition 的调用点导航共用逻辑。调用点解析多候选时：**每个候选算一条边**，边标 `ambiguous`（见 B.2 标注）；这与 D34 "并列返回多候选"一致，也与 canopy "effKey 未解析退化为裸名匹配、承认同名合并"（D2a §1）形成对照——我们不合并同名节点，而是并列列出。

incoming/outgoing 都是**逐层惰性**：客户端每点开一层发一次请求，服务器只算一层，不预展开整棵树。

### B.2 环处理与标注

LSP 无原生 cycle 字段，用 `detail` 字段 + 客户端约定表达（detail 是自由文本，已有先例 `symbolAnnotations(guard, caveats)`，`internal/lsp/mapping.go`）：

1. **visited 集合**：服务器不维护跨请求状态（每个请求独立）。环的处理放在**调用方（客户端/VS Code 侧由 item.detail 提示）**，服务器侧做的是**边的诚实标注**，不做深度遍历——每个请求只算一层，天然无栈溢出。
2. **递归自标注**：某函数 F 的体内 OccurrenceCall 解析回 F 自身 → 对应 outgoing/incoming call 的 detail 追加 `"recursive"`。具体：`resolveCallTarget` 返回的 symbol 与 caller `sameEntity` → 该边标 `recursive`。
3. **互递归 / cycle**：只靠逐层请求，客户端展开会无限；服务器在 detail 提供线索：若 caller 与 callee 在同一强连通分量（v1 只检测两函数互调：A 体内调 B 且 B 体内调 A，缓存见 B.4）→ detail 追加 `"mutually recursive with <name>"`。
4. **深度上限**：服务器实现一个可选的整树 helper（`callHierarchy tree`，给测试/CLI 用）：`maxDepth = 64`，超过后截断并在根节点 detail 标 `"truncated at depth 64"`（`CaveatTruncated` 语义，见 D2a §2.4 caveat 表）。LSP 协议路径不暴露该 helper。
5. 标注呈现形态汇总（detail 字段模板）：

```
detail = "[guard: FEATURE] a.c::helper"                       基础形态（guard 标注复用 D38 诚实原则）
       + " · recursive"                                        自递归边
       + " · mutually recursive with b_helper"                 互递归
       + " · ambiguous (3 candidates)"                         调用点解析并列，边不可归一
       + " · indirect (function pointer, not resolved)"        间接调用占位（v1 不解析，见 B.3）
       + " · via macro WRAP"                                   调用点被函数宏包裹
       + " · truncated at depth 64"                            仅 tree helper
```

### B.3 函数指针间接调用与宏调用

- **函数指针 / 虚分派**：v1 **不纳入**解析。理由：(a) 一期类型推导（`internal/analysis/resolve.go`）对 `inferCallMember`/函数指针变量指向的解析是 best-effort，把它当直接调用会制造假边（违反 D38"假准确比空更糟"）；(b) Norn 的 `Bind/ParamCall/ArgPass/PCALL/ICALL` 模型（B1 §20）需要链接期赋值跟踪，是独立工程量；(c) canopy 的做法（D2a §1）是退化为裸名匹配 + README 承认同名合并——我们可以做得更好：**不猜**，`OccurrenceCall` 解析到非函数符号或通过 `inferExpr` 得到函数指针类型（`typeLooksCallable`，resolve.go）时，边不产出，调用点以 `indirect` 标注出现在 caller 的 outgoing 列表里（target 为空、detail 标 indirect），用户能看见间接调用存在但不能继续下钻。未来扩展（v2+）按 Norn Bind 模型在链接期补 resolved 边。
- **宏调用（函数宏包裹调用）**：`WRAP(do_helper(x))` 里 `do_helper` 的 occurrence 正常是 `OccurrenceCall`，解析正常进行；**外层宏调用点**本身是 `OccurrenceMacro`（`env.macroCandidates`），若宏展开体含调用，展开属于解析器职责，v1 不展开宏（7.3 非目标）——宏调用点边不产出，若用户 prepare 在宏名上，detail 标 `"macro; expand not supported"`。被宏**包裹**的真实调用照常入图，必要时 detail 加 `via macro WRAP`（occurrence 的 Guard/位置可判定是否在宏调用参数内：落在宏调用的 argument span 内 → 标注）。

### B.4 延迟预算与缓存

每层查询成本：一次反查（SQLite 索引，`OccurrencesByName`，预算 < 100ms/千级 occurrence）+ 每条边一次 `resolveCallTarget`（同文件 env 复用，约 < 1ms/边；跨文件 env 构建 < 50ms/文件）。

- **有界缓存（D37）**：`callEdgeCache: (fileID, occurrenceSpan, name, ns, generation) -> resolvedEdges`，LRU 上限 256 条目（具体数值实测调）；key 必须含 **generation**（D74 风格的有界缓存原则：缓存必须带失效键，不追求跨代命中）。generation 前进 → 自然失效。overlay 文件（打开文件）每次 didChange 重算，**不缓存**（overlay debounce 后解析本身便宜）。
- **互递归检测缓存**：`pairCache: (symA, symB, generation) -> bool`，上限 128。
- 命中预算：热路径（同一层重复展开）< 5ms；冷路径一层 < 200ms（500 边规模）。

### B.5 测试

| 用例 | 要点 |
|---|---|
| `callhier/recursion` | `f` 调自身：outgoing/incoming 均含 f→f，detail 标 `recursive` |
| `callhier/mutual` | `a` 调 `b`、`b` 调 `a`：两边 detail 标 `mutually recursive with ...` |
| `callhier/depth-limit` | 链式 100 层：tree helper 截断于 64，根 detail 标 `truncated at depth 64` |
| `callhier/ambiguous-callee` | 同名重载两函数：一条调用点产出 2 条边，detail 标 `ambiguous (2 candidates)` |
| `callhier/macro-wrapped` | `WRAP(f(x))`：f 边正常 + `via macro WRAP`；prepare 在 WRAP 上 → detail `macro; expand not supported` |
| `callhier/indirect` | `fp = f; fp();`：fp() 调用点入 outgoing 但 target 空、`indirect` 标注，不下钻 |
| `callhier/guard` | 调用点在 inactive guard 内 → 边 detail 带 `[guard: ...]`（或按 D38 直接不产出，测试断言其中一种并固定） |
| `callhier/incoming-crossfile` | 多文件调用方，incoming 按文件分组，UTF-16 range 正确 |
| golden 转录 | 上述全部走 `internal/lsp/golden_test.go` 的 e2e 转录（一期 harness 复用） |

### B.6 原子提交拆分（call hierarchy）

1. **C1：prepareCallHierarchy + outgoingCalls**。协议映射（`internal/lsp/mapping.go` 新增 CallHierarchyItem 构造）、`resolveCallTarget` 纯函数与单测、detail 标注模板（recursive/guard/ambiguous）。
2. **C2：incomingCalls + 宏/间接调用标注**。反查 + `enclosingFunction` 归属 + sameEntity 过滤；宏调用点与 indirect 边的 detail 规则落地。
3. **C3：有界缓存 + tree helper + golden e2e**。`callEdgeCache`/`pairCache`（generation keyed、LRU 256/128）、64 层截断 helper（供 CLI/测试）、B.5 全部用例进 golden。

---

## 附：依赖与不动清单

- 依赖现有：`analysis.Engine.view/factsFor/newEnv`、`queryEnv.lexicalLookup/globalCandidates/macroCandidates/sameEntity/staticVisible/inClosure/guardState/scopeChain`、`fileView.symbolAtSpanOffset/enclosingFunction/macroAtOffset/localOutOfScope/isLocalSymbol`、`Engine.isStaticSymbol/includeClosure`、`model.SymbolOccurrence/OccurrenceKind/NameSpace/GuardID`、`text.LineIndex.{PositionAt,ByteOffsetAt,UTF16Len}`、`lsp.session.lineIndex`、`lsp.spanToRange`、workspace 快照（generation + overlay）。
- 新增接口：`OccurrencesByName`（外部代理设计，本文只消费）、`internal/analysis/rename.go`（校验引擎）、`resolveCallTarget`、`callEdgeCache`。
- 不改 `internal/model` 类型（rename/call hierarchy 不需要新持久化字段；occurrence 无 symbol_id 是 D66 既定，逐处解析承担绑定）。
- 本文档不涉及任何 `.go` 生产代码修改。
