# 二期设计：语义高亮（semantic tokens）与 C++ 增强（override hover / 模板-lite）

> 状态：设计稿（未实现）。范围依据 `docs/IMPLEMENTATION_MAP.md` 的 D02（一期语言范围）、D05/D14（二期决策）、D38（未知处理）、D51（类型规则）、7.2 二期清单。本文只做设计，不改动任何 `.go` 生产代码。

---

## Part A. 语义高亮（`textDocument/semanticTokens/full`）

### A.1 协议形态

- 只做 `textDocument/semanticTokens/full`。`range` 版与 delta 版（`semanticTokens/full/delta`）一期二不做。理由：
  - lwclangd 文档同步是 **full sync**（`internal/lsp/mapping.go` 的 `serverCapabilities()` 声明 `TextDocumentSyncKindFull`），每次改动重发整个文件即可，delta 编码的增量价值不大；
  - `full` 是无状态单请求，出错即重算，不需要维护服务端 token 缓存与 previousResultId 生命周期，与现有 `service.go` 的无状态请求处理形态一致；
  - range 版需要 occurrence 到行区间的裁剪逻辑，属于纯增量优化，放到三期再看。
- 能力注册：在 `internal/lsp/mapping.go` 的 `serverCapabilities()` 中新增 `SemanticTokensProvider`（`protocol.SemanticTokensOptions{Legend: …, Full: true}`）。legend 与请求处理共用一个常量定义，避免 legend 与实际输出漂移。
- 多语言说明：`tokenModifiers` 一期不下发（`defaultLibrary`/`declaration` 等 modifier 需要"跨文件判断是否标准库"的信息，当前 occurrences 模型给不出可靠来源，不虚报）。legend 声明为空 modifiers 列表。

### A.2 Legend 子集（依据 OccurrenceKind + NameSpace + Symbol.Kind 的实际表达能力）

数据源是 `model.SymbolOccurrence`（见 `internal/model/types.go`：五种 `OccurrenceKind`——`Ident/Call/Type/Macro/Member`，加 `Write` 位、`NS`、`Guard`）与 `model.Symbol.Kind`。下表是**能可靠区分**的 token types；列不出依据的类型不进 legend：

| Legend token type | 判定依据 | 备注 |
|---|---|---|
| `macro` | occurrence kind `OccurrenceMacro`（NS=Macro） | 宏调用点；宏定义名走 Symbol.Kind=Macro |
| `function` | Symbol.Kind=SymbolFunction，或 Ident/Call 解析到函数符号 | C 函数与 C++ 普通函数共用 |
| `method` | Symbol.Kind=SymbolFunction 且符号 scope 为 Class/Record（C++ 类内成员函数） | 需要符号的 `Scope.Kind`，`Member` occurrence 解析到类成员函数时 |
| `variable` | Symbol.Kind=SymbolVariable / SymbolUnknown 降级 | 见 A.4 unknown 策略 |
| `parameter` | Symbol.Kind=SymbolParameter | 局部符号来自打开文件 overlay 的 facts |
| `type` | Symbol.Kind=SymbolTypedef / SymbolTypeAlias，及解析失败的 `OccurrenceType` | 兜底类型色 |
| `struct` | Symbol.Kind=SymbolStruct / SymbolUnion / SymbolClass | LSP 标准集无 `class` 之外更细的 union 区分；union 并入 `struct`（或并入 `type`，实现时二选一并在 golden 中固定） |
| `enum` | Symbol.Kind=SymbolEnum | |
| `enumMember` | Symbol.Kind=SymbolEnumerator | |
| `namespace` | Symbol.Kind=SymbolNamespace（NS=Ordinary，来自 `namespace_definition` 提取） | |
| `property` | Symbol.Kind=SymbolField，或 `OccurrenceMember` 解析到数据成员 | 方法成员走 `method` |
| `keyword` | **仅宏伪装关键字场景**：Macro.Class ∈ {MacroQualifier, MacroAttribute, MacroTypeName}（`model.MacroClass`）的宏调用点 | 普通关键字由语法高亮负责，语义层不重复下发（见 A.3） |

**明确给不出的类型（不进 legend，防止客户端依赖）**：

- `class`（与 `struct` 无法可靠区分使用点 vs 定义点的访问级别；C++ `class` 与 `struct` 在我们的模型里都是 SymbolClass/SymbolStruct，用点只知 NS=Tag）——合并进 `struct`；
- `interface`、`enum` 之外的 `decorator`、`regexp`、`operator`（operator 重载是 D14 范围，提取器不产 operator 符号）；
- `typeParameter`：模板-lite（Part B）落地下，模板参数名能识别为符号后可追加，本设计把它列为**可选追加项**，随 B 部分一起评估；
- `string`/`number`/`comment`：词法层，语义层不做。

### A.3 数据流

1. **输入**：`analysis.Engine` 已有 `Facts.Occurrences(file)`（`internal/analysis/syntax.go` 的 `OccurrencesProvider` 形态）。打开文件的最新解析结果通过 workspace overlay 进入快照（`internal/workspace/discovery.go` 的 overlay 处理），与磁盘索引一致：请求处理时取当前 generation 的 facts，不做额外缓存。
2. **映射**：新增一个 pure function（建议放 `internal/analysis`，如 `SemanticTokens(file)`，或放 lsp 层 mapper），输入 `[]model.SymbolOccurrence` + 符号解析结果，输出 `[]Token{Line, Col, Len, Type}`。每个 occurrence 解析到符号时按上表取 Symbol.Kind 细化；解析不到时按 A.4 降级。
   - 注意 `OccurrenceCall` 的 Span 覆盖"名字+括号"（见 `internal/extract/occurrences.go` 的 `recordCall`：callee 名单独记一条 Ident/Member occurrence，Call span 另记），所以 token 只从**名字 occurrence** 生成，Call span 本身跳过，避免重复 token。
3. **delta 编码**：按 LSP 规范输出 u32 数组 `[deltaLine, deltaStart, length, tokenType, tokenModifiers]`。occurrences 需先按 (line, column) 排序——`SymbolOccurrence.Span` 是字节 offset（`model.Span`），需经现有 UTF-16/行映射（`internal/lsp/mapping.go` 已有的 position 映射、`internal/text` 的行索引）转 (line, utf16 col)。同位置多 occurrence（如名字 occurrence 与 Call span 重叠）按 A.2 第 2 步去重。
4. **与语法高亮的关系**：语义层**只下发标识符类 token**（上面 legend 的 12 类），不下发 keyword/string/number/comment；客户端里语义 token 与 TextMate 语法叠加、语义优先。这样 `macro` 一类即使识别为 `MacroQualifier`（如 `#define PUBLIC public`）也以 `keyword` type 覆盖语法的 identifier 色，而普通关键字完全交给语法层，两层职责不重叠。

### A.4 Guard 区域策略

`SymbolOccurrence.Guard` 是 `GuardID`，可查 `FileFacts.Guards` 得到 `GuardState`（Active/Unknown/Inactive，`internal/model/types.go`）。

**选择：Active 与 Unknown 下发，Inactive 不下发。**

理由：

- Inactive 区域（`#if 0` / 假分支）的符号解析本身不可信（D62：dead-branch 符号只随 documentSymbol 带 caveat 保留），下发会得到大量降级 `variable` 色噪声；
- 客户端 TextMate 会继续给 Inactive 区域上"注释/禁用"色（主流主题对预处理禁用区有 grammar 规则），语义层缺 token 反而是正确效果；
- Unknown 条件分支是我们无法判定真假的嵌入式常见形态（D62 的 `assume_undefined` 语义），代码实际可能活跃，不下发会闪断高亮，下发并按正常规则解析（结果本来就带 Unknown 降级）。

不采用"Inactive 置为 comment token"方案：LSP 语义 token 会覆盖语法色，把 Inactive 区域标成 `comment` 会干扰真正注释的着色语义，且 `comment` 不在标识符 legend 内，会破坏 A.3 第 4 步的分层约定。

### A.5 多定义与 unknown 符号

- **多候选**：token type 取候选集的**主 kind**（`analysis` 排序后的第一候选，复用现有 `sortCandidates`/`filterCallableSymbols` 语义）。不做按候选分裂 token（一个位置只能有一个 token）。多候选不影响 type 的场景（都是 function）直接取；kind 冲突（函数 vs 变量同名，C++ 少见、C 常见于函数名与全局变量）取第一候选并在 golden 测试固定行为。
- **unknown / 解析失败**：
  - `OccurrenceType` 解析失败 → `type`（NS 已表达类型意图，降级保真）；
  - `OccurrenceMacro` 不解析也永远是 `macro`（宏调用点是纯语法事实）；
  - `OccurrenceIdent`/`OccurrenceMember` 解析失败 → `variable`（LSP 无 `identifier` 标准类型；`variable` 是最小噪声降级）。设计不引入非标准 `identifier` type。
  - `TUnknown` 类型符号（D38）不影响 token type——token 只分类**名字**，不分类**类型推导结果**，所以 hover 的 UnknownWhy 机制在这里不需要镜像。

### A.6 测试（golden）

沿用 `internal/lsp/golden_test.go` / `internal/extract/golden_test.go` 的 canonical-dump 风格，输出排序后的 token 列表（`line:col:len:type`）为 golden 文件：

1. **C 文件**：函数调用、变量读写（`Write` 位不影响 type，但 golden 里记录以验证 Write 位未被误用）、struct tag 使用点、enum 成员、typedef、宏调用。
2. **C++ 文件**：类定义、方法声明与 out-of-line 定义（`Box::get()` 的 `Box` 为 `struct`、`get` 为 `method`）、命名空间、单继承下通过 `baseMembers` 解析的基类成员访问（`property`/`method`）、成员访问 `.`/`->`。
3. **宏密集文件**：对象宏/函数宏调用（`macro`）、`MacroTypeName` 宏参与声明（`keyword`）、`#if 0` Inactive 区域内符号不出现在输出、Unknown guard 区域符号正常出现。另加一个 delta 编码单元测试：跨行、同行多 token、单行首 token 的 deltaLine/deltaStart 正确性。

---

## Part B. C++ 增强

### B.1 override / 类层级 hover

**复用点**：

- 单继承链：`internal/analysis/syntax.go` 的 `BaseProvider.Bases(file, rec)`，实现侧 `internal/analysis/resolve.go` 的 `baseMembers`（经 `recordForNamed` 拿到 record 符号后沿 `Bases` 上溯一层）。
- 成员查找：`resolveMember` / `memberLookup`（`internal/analysis/resolve.go`）已实现"先本类，miss 后走基类"。
- hover 主路径：`Engine.Hover` → `hoverSymbol`（`internal/analysis/query.go`），输出 markdown 的拼装就在这里。

**设计**：

1. **判定虚函数**：一期提取器不记录 `virtual_specifier` 为符号属性（`virtual` 只进 keyword 词表，见 `internal/extract/condition.go` 的关键字表与 `internal/extract/decl.go` 的 `virtual_specifier` 忽略）。需要新增最小事实：在 `emitField`/函数符号提取处，当声明路径含 `virtual_specifier` 或 `override` 标识符时给 Symbol.Flags 新增一位（设计上新增 `FlagVirtual`；`override`/`final` 具体名字可先只认 `virtual` 与显式 `override`，`final` 只影响边界提示）。这是**提取层一个字段**的改动，不扩类型模型。
2. **hover 输出格式**（追加在 `hoverSymbol` 现有 markdown 之后，不动现有行）：

   ```
   - virtual: 静态绑定到 Base::read；运行时可能分派到 N 个 override
     - Derived1::read (path:line)
     - Derived2::read (path:line)
   ```

   非虚函数不输出该段。纯虚（`virtual … = 0`，可从 Signature 或新增 `FlagPureVirtual` 判断）额外标注 `(pure)`，且 implementation 为空不伪造（T5-Q03 语义）。
3. **override 收集范围 = 单继承链**：从当前类沿 `BaseProvider.Bases` 向上收集"此符号覆盖的基类虚函数"（同名同参，参数比对用现有 `filterMemberSymbolsByCall` 的 arity 逻辑即可，一期不做参数类型级比对，arity+名字是上限），以及**向下**扫描 workspace 中派生类（需要反向查询：`Bases` 只能给正向；二期新增 index 层的 derived 反查，或采用低成本方案——遍历 record 符号按 `ScopePath`/基类名匹配。**设计选择**：一期 hover 只做**向上**（静态绑定 + 该符号 override 了谁）；向下 override 候选集需要 index 反查，列为可选增强，首提交不做，避免为 hover 扩 index 查询契约）。
   - 若实现向下收集：上限为单继承链（每个 record 至多一个 base），多继承（`base_class_clause` 多项）与虚继承不做，`base_class_clause` 目前在 `internal/extract/decl.go` 的 decl-walk 中被显式跳过，多继承落地前不解析其内容——这是明确的 D14 边界，不放宽。
4. **类层级 hover**：hover 到 record 符号（SymbolClass/SymbolStruct）时追加一行 `- inherits: Base (path)`（单继承，来自 `Bases`）。不做完整 type hierarchy 请求（`textDocument/typeHierarchy` 是独立 LSP capability，三期）。

**边界声明**：多继承、虚继承、虚基类偏移、协变返回、模板类中的虚函数——不做，hover 不输出误导性的"可能分派"描述（只对确认单继承链上的虚函数输出）。

### B.2 模板-lite

**定位**：D14 边界从"完全不碰"放宽为"**认出不展开**"。不做实例化、不做依赖名（`T` 类型的成员查找）、不做模板参数推导（`UnknownTemplate` 的 `UnknownWhy` 语义保持不变）。

**现状**（已确认代码事实）：

- `internal/extract/decl.go` 的 decl-walk 已处理 `template_declaration`（case `"template_declaration"` → `handleTemplate`），`template_parameter_list` 也有 case；`template_type` 在 `baseTypeForOpt` 的类型节点 switch（`"qualified_identifier", "template_type", "scoped_type_identifier"`）里作为命名类型处理，签名会拼上 `templatePrefix`（`buildSignature`）。
- `internal/analysis/type.go` 的 `splitTemplateName` 已能把 `"shared_ptr<Node>"` 拆成 (base, args)；hover 里 `strings.Contains(name, "<")` 已避免把模板名当未解析 typedef 报错。

**设计**：

1. **模板符号记录**：`handleTemplate` 落地的符号（类/函数/方法）带 `templatePrefix` 签名。设计上给这类符号加 `FlagTemplate`（提取层一位），并在 `Signature` 中保留 `template<class T>` 前缀（现状已拼）。`typeParameter` 符号（模板参数名 `T`）：设计为**可选第二提交**——若落地，`T` 以 `SymbolKind` 新值或复用 `SymbolTypedef`+flag 记录，scope 为 Record/Function，供 hover 与 semantic tokens 的 `typeParameter` 使用；首提交不做。
2. **显式特化/实例化名识别**：`Foo<int>` 用点（`template_type` occurrence，NS=Ordinary/Tag）解析时：
   - 用 `splitTemplateName` 取 base 名，按 base 名做常规符号查找；
   - 找到主模板符号即命中，`SymbolID` 指向主模板（不创建 per-instance 符号，不进索引——保持"认出不展开"）；
   - hover 显示主模板声明位置 + `- template: 声明于 <path>，实参 [int]`（实参列表来自 split 结果，仅展示不解析）。未找到 base 符号 → 维持现有 `TNamed` 未解析路径（`UnknownTemplate`/unresolved note，D38 不变）。
   - 显式全特化 `template<> struct Foo<int>`：tree-sitter-cpp 中也是 `template_declaration`，提取出普通 struct 符号 `Foo<int>` 名字带参数——按名字精确匹配优先于主模板（排序权重按现有 `sortCandidates` 规则自然处理，golden 固定）。
3. **不做清单**：成员模板的依赖类型（`T::iterator`）、`typename` 依赖名、模板实参推导、偏特化选择、模板函数重载决议（`resolveCallableSymbols` 对模板的处理维持 `filterMemberTemplates`/`isTemplateSymbolStatic` 的现有排除逻辑不变）。

**tree-sitter-cpp 节点对应表**（与现有 query/extract 覆盖对照）：

| 节点类型 | 现状 | 模板-lite 动作 |
|---|---|---|
| `template_declaration` | `decl.go` decl-walk 已 case（`handleTemplate`） | 符号加 `FlagTemplate`；hover/semantic tokens 用 |
| `template_parameter_list` / `type_parameter` / `non_type_parameter` | 已 case（`decl.go:1982` 附近） | 可选：`type_parameter` 记为模板参数符号（第二提交） |
| `template_type` | `baseTypeForOpt` 已作为命名类型 | 用点解析走 `splitTemplateName` + base 查找 |
| `scoped_type_identifier` | 已 case | `A::B<int>` 取末段 base 同上 |
| `optional_parameter_declaration` / `parameter_list`（模板内） | 现有函数参数路径 | 不改，依赖名不做 |
| `explicit_instantiation` / `explicit_specialization` | 未确认现有 query 是否覆盖（decl-walk 未显式 case） | 首提交不处理；显式特化若被 `template_declaration` 捕获则按 2 处理，否则按未知（golden 记录现状） |

### B.3 测试计划与原子提交拆分

**提交 1（A：semantic tokens full）**
- `internal/analysis`：occurrences → token 映射 pure function + 单测（delta 编码、去重、Guard 过滤）。
- `internal/lsp`：`serverCapabilities()` 增 `SemanticTokensProvider`；`mapping.go` 增请求处理与 legend；capability 拒绝测试从"semanticTokens 未声明返回 -32601"翻转为已声明（见 `research/notes/T3-lsp-runtime-tests.md` P3 项的对称更新）。
- golden：C / C++ / 宏密集三组 fixture。

**提交 2（A 收尾）**：golden 补充与 legend 微调（struct/union 归并选择固定、Write 位验证用例），纯测试与文档改动。

**提交 3（B：override hover）**
- `internal/extract`：`FlagVirtual`（+ 纯虚标记）提取，最小改动。
- `internal/analysis`：`hoverSymbol` 追加 virtual/override 段与 record 的 `inherits:` 行；单继承链向上收集单测（`member_test.go` 风格）。

**提交 4（B：模板-lite）**
- `internal/extract`：`FlagTemplate`。
- `internal/analysis`：`template_type` 用点解析（`splitTemplateName` + base 查找）与 hover 声明位置行；单测 + golden（`Foo<int>` 命中/未命中、显式特化优先）。可选第二子提交：`typeParameter` 符号。

每个提交独立可编译、`go test ./...` 通过；golden 文件随功能同一提交进，避免 split-commit 期间 golden 缺失。
