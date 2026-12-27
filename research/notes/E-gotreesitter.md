# Workstream E：gotreesitter 运行时与 C/C++ grammar/query 实操指南

> 基线：`repos/reference/gotreesitter` @ `84b2699`（2026-12-22，**在 v1.0.0-rc.4 之后、v1.0.0 之前**）；`repos/reference/odvcencio-canopy` @ `666be2a`；`repos/reference/lspbridge` @ `248dd0a`。
> 本报告所有 API 结论来自上述源码；标“实测”的数字来自本机在本地 replace 下写的探针（Go 1.27.4 / Linux amd64 / 未设置 `GOMAXPROCS=1`），只用于比较相对开销，不能替代 `docs/IMPLEMENTATION_MAP.md` 的正式 benchmark。
> 文中的路径均相对仓库根（`repos/reference/gotreesitter/...` 等），不写行号以免漂移。

---

## 0. 结论速览

| 主题 | 结论 |
|---|---|
| 运行时封装 | 只在 `internal/parse/gotree` 里 import `github.com/odvcencio/gotreesitter`；`internal/parse` 定义自己的 `Tree/Node/Edit/QueryKind/Tag` 类型，不泄漏 `*gotreesitter.Node`。 |
| Parser 复用 | `Parser` 非并发安全；`ParserPool` **没有 byte 版 `ParseIncremental`**（只有 UTF-16 版）。用每语言一个 `sync.Pool` 存 `*Parser`（canopy 的做法），或 `ParseWithStrict(src, WithOldTree(old))`。 |
| 增量与限制 | `SetParseWorkLimits` 会让增量解析 fail-closed 成 fresh parse（实测 `ReuseUnsupported=true`, `reason=configured_work_limits`）。需要增量复用就只用 `SetTimeoutMicros` + `SetMemoryBudgetBytes`；不要给增量 parser 设 WorkLimits。 |
| 提前停止 | 非 strict 的 `Parse` 在 timeout/budget/work-limit 时返回 **`err == nil`** + 空 `ERROR` 根（`StartByte=EndByte=0`），只能靠 `tree.ParseStoppedEarly()`/`ParseStopReason()` 发现；适配器应统一用 `*Strict` 并在 UTF-16 路径手动检查 `ParseStoppedEarly()`。 |
| 生命周期 | 纯 Go 侧没有 `Parser/Query/QueryCursor/TreeCursor.Close`；唯一需要手动释放的是 `Tree.Release()`（内部是 handle 计数；`Release` 可重入）。`Query` 构造后并发安全，但每个 goroutine 要自己的 cursor。 |
| 旧树释放 | 当前版本明确允许 `ParseIncremental` 后立刻 `old.Release()`（新树共享未变子树但持有自己的 owner/handle）；实测释放旧树后新树遍历/查询正常。lspbridge 里“不要 Release 旧树”的注释来自其 fork 旧版本，不适用于当前 API。 |
| 树内存 | 实测 865KB C 源文件解析后堆持有约 35MB（约 40×源码）；`Release` 后 Go heap 不下降，arena 被池化复用（第二次解析不再增长）。必须限制并发解析数、立即 Release、不要常驻全量树。 |
| Grammar 表内存 | 实测 `Language.Size()`：C 1.39MB、C++ 10.53MB（解码后的表）。按语言懒加载，启动时不要同时加载 C++；全程持有同一个 `*Language` 指针。 |
| 查询开销 | 实测 285KB 源、14,000 个 match：`ExecuteNode` 约 3.17MB/170 allocs；`Exec+NextMatch` 约 1.19MB/130 allocs；`Exec+NextCapture` 仅 674B/1 alloc，但 `NextCapture` 不分组、无 pattern index。默认用 `Exec` 流式 `NextMatch`；单 capture 模式可用 `NextCapture`。 |
| Query 能力 | 无 locals 引擎，也没有上游 `locals.scm`；`@local.*` 只作为 highlighter 忽略的 directive，`#is?/#is-not?` 只是惰性 metadata。作用域/类型/名字解析必须自己在 Go 里实现。 |
| Tags 缺口 | 上游/内置 `tags.scm` 很稀疏且 `struct_specifier` 不要求 body（会把 `struct T x;` 当类型定义）。需要用 body 约束的自定义 query；深层 declarator 形状建议交给 Go 递归解析而不是堆 query pattern。 |
| 锁版本 | 固定精确 `gotreesitter` 版本（D16：rc.4，final 后切 final），并在测试里断言 `Language.GrammarBlobSHA256()`：C=`c331c6dd...`，C++=`4144887f...`；grammar/query 更新可随 patch 改变 CST，golden 会先报 hash 不匹配。 |

---

## 1. 精确 Go API（Parser/Tree/Node/TreeCursor/Query/QueryCursor/UTF-16/Tags）

Root 包是 `cmd/facadegen` 生成的 facade（`parser_api.go`, `tree.go`, `query.go`, `language.go`, `highlight.go`, `load_language.go` 均为生成文件，注释 `DO NOT EDIT`）。公开 facade 内部转发到 `internal/engine`、`internal/ccore`、`internal/query`。

### 1.1 Grammar 加载与语言对象

```go
import (
    gts "github.com/odvcencio/gotreesitter"
    "github.com/odvcencio/gotreesitter/grammars/c"
    "github.com/odvcencio/gotreesitter/grammars/cpp"
)

langC := c.Language()   // *gts.Language，进程级缓存；首次调用加载 c.bin
langCPP := cpp.Language() // cpp 包的 init 会登记 C++ external scanner
tagsQ := c.TagsQuery()   // 内嵌的 tags.scm 字符串
hlQ := c.HighlightQuery()
const cBlobSHA = c.BlobSHA256     // "c331c6dd471e4cc3b50952149453f93bda7c589f1b735e9f0bd3259cb57d4146"
const cppBlobSHA = cpp.BlobSHA256 // "4144887faa8ec2fe548ebd524bc77439e0c89a26eacfaa532f08f06bf9dc2469"
```

- 自定义 grammar blob：`gts.LoadLanguage(data []byte) (*gts.Language, error)`（`load_language.go`）。C++ 需要先 `grammarruntime.RegisterCppSupport()`；独立包 `grammars/cpp` 的 `init` 已做。
- 聚合包 `grammars` 提供 `grammars.CLanguage()`/`grammars.CppLanguage()`/`grammars.ResolveTagsQuery(entry)`/`grammars.DetectLanguageByName` 等，但 import 它会注册全部 206 个语言；只要 C/C++ 时用独立包 `grammars/c`、`grammars/cpp`（两者有 `!grammar_subset || grammar_subset_c/cpp` build tag）。
- `Language` 只读；`GrammarBlobSHA256() ([32]byte,bool)`、`Version() uint32`（本地 C/C++ 均为 15）、`Size() int64`、`FieldByName(name) (FieldID,bool)`、`QuerySymbolByName(name) (Symbol,bool)`。
- 不要把 `c.Language()` 在每次解析时重新取：缓存可能被 purge/evict，而 Query/parser 绑定的是具体 `*Language` 实例；在 `langState` 里持有首次取得的指针。

### 1.2 Parser：全量、增量、严格、限制

`parser_api.go` 公开 facade 的关键签名：

```go
func NewParser(lang *Language) *Parser
func NewParserPool(lang *Language, opts ...ParserPoolOption) *ParserPool

func (p *Parser) Parse(source []byte) (*Tree, error)
func (p *Parser) ParseStrict(source []byte) (*Tree, error)
func (p *Parser) ParseIncremental(source []byte, oldTree *Tree) (*Tree, error)
func (p *Parser) ParseIncrementalStrict(source []byte, oldTree *Tree) (*Tree, error)
func (p *Parser) ParseIncrementalProfiled(source []byte, oldTree *Tree) (*Tree, IncrementalParseProfile, error)
func (p *Parser) ParseUTF16(source []uint16) (*Tree, error)
func (p *Parser) ParseIncrementalUTF16(source []uint16, oldTree *Tree) (*Tree, error)
func (p *Parser) ParseUTF16Bytes(source []byte, order UTF16ByteOrder) (*Tree, error)

func (p *Parser) SetTimeoutMicros(timeoutMicros uint64)
func (p *Parser) SetMemoryBudgetBytes(bytes int64)
func (p *Parser) SetParseWorkLimits(limits ParseWorkLimits)
func (p *Parser) SetCancellationFlag(flag *uint32)
func (p *Parser) SetProgressCallback(cb func(ParseState) bool)
func (p *Parser) ParseWorkLimits() ParseWorkLimits
func (p *Parser) MemoryBudgetBytes() int64
```

要点（源码 `parser_api.go` + `internal/engine/parser_api.go` + `docs/api-guide.md`）：

- **Parser 非并发安全**（`Parser` 类型注释明确：“A Parser is not safe for concurrent use; use ParserPool or one Parser per goroutine”）。
- `ParserPool` 并发安全，checkout 时重置 logger/timeout/cancellation flag/included ranges；有 `Parse/ParseStrict/ParseUTF16/ParseIncrementalUTF16/ParseWith...`，**没有 byte 版 `ParseIncremental`**（已核对 `parser_api.go` 全部 ParserPool 方法）。需要 byte 增量时用自管 `sync.Pool` 或 `pool.ParseWithStrict(src, gts.WithOldTree(old))`。
- `ParseIncremental` 要求调用方先对 old tree 执行每个 `oldTree.Edit(InputEdit)`；无 edit 且 source 未变时内部走指针快路径，返回旧 `*Tree` 并增加一个 handle（`internal/engine/parser_api.go` `ParseIncremental` → `retainUnchangedIncrementalResult`；`internal/engine/tree.go` `extraHandles`）。
- `ParseStrict`/`ParseIncrementalStrict` 在提前停止时返回 `(tree, *ParseStoppedEarlyError)`，`errors.Is(err, gts.ErrParseStoppedEarly)` 为真；非 strict 返回 `(tree, nil)`，必须检查 `tree.ParseStoppedEarly()`。**实测**：100µs timeout 的 `Parse` 返回 `err=nil`、`stop=timeout`、`stoppedEarly=true`、root=`ERROR` 且 `0..0`；`ParseStrict` 返回 `ErrParseStoppedEarly` 且仍带 partial tree。
- 停止原因常量（`ParseStopReason`）：`ParseStopAccepted`、`ParseStopAcceptedPrefix`、`ParseStopTimeout`、`ParseStopMemoryBudget`、`ParseStopNodeLimit`、`ParseStopIterationLimit`、`ParseStopCancelled`、`ParseStopStackDepthLimit`、`ParseStopTokenSourceEOF`、`ParseStopInvariantViolation`、`ParseStopNoStacksAlive`、`ParseStopReuseBudget`、`ParseStopNone`（`parser_api.go` 顶部 const）。可从 `Tree.ParseStopReason()` / `ParseRuntime()` / `RetryStopReason()` 读取。
- **内存预算默认值**：`SetMemoryBudgetBytes(0)` 恢复默认 = `max(512MiB, 512 字节/输入字节)`；正数固定；负数关闭。进程硬顶 = `max(2GiB, 2×budget)`。超限返回空 stopped tree（stop reason `memory_budget`），**不是 error**；strict 才会变成 `ErrParseStoppedEarly`。
- **WorkLimits 陷阱**：显式设置 `ParseWorkLimits{IterationLimit,NodeLimit}` 会让 `ParseIncremental` 的 reuse 不可证明而 fail-closed 成 fresh parse（`IncrementalParseProfile.ReuseUnsupported=true`, `ReuseUnsupportedReason="configured_work_limits"`；**实测**复现）。API guide 还列出 caller `TokenSource`、未认证 grammar、未注册 scanner 等也会 fallback fresh。C/C++ 内置 grammar 本身已认证（206/206 `Incr`、`ErrReuse`）。
- **超时**：`SetTimeoutMicros(0)` 默认关闭；非 strict timeout 可能消耗比设定值更多的墙钟时间（实测 100µs 档实际约 0.8ms），它不是硬实时上限。
- **取消**：`SetCancellationFlag(*uint32)` 或 `SetProgressCallback(func(ParseState) bool)`；回调在解析 goroutine 上运行，不能调用 parser；约每 100 个解析操作调用一次。`SetCancellationFlag` 的 flag 由调用方持有；不要跨并发 parse 共用同一个 parser 的 flag。
- `ParseWith`/`ParseWithStrict(source, opts...)` 支持 `WithOldTree(old)`、`WithProfiling()`、`WithTokenSource(ts)`；`ParseResult{Tree,Profile,ProfileAvailable}`。
- 错误：parser 未设语言返回 `ErrNoLanguage`；没有 token source 返回 `ErrNoTokenSource`/`ErrNoTokenSourceFactory`；syntax error **不是** Go error，而是 `tree.RootNode().HasError()/IsError()/IsMissing()`。

### 1.3 Tree / Node / TreeCursor

`tree.go` 的关键成员（facade）：

```go
type Tree struct { /* ... */ }

func (t *Tree) RootNode() *Node
func (t *Tree) Source() []byte
func (t *Tree) Language() *Language
func (t *Tree) Edit(edit InputEdit)
func (t *Tree) EditUTF16(edit UTF16Edit, newSource []uint16) bool
func (t *Tree) Release()
func (t *Tree) Copy() *Tree
func (t *Tree) ParseStopReason() ParseStopReason
func (t *Tree) ParseStoppedEarly() bool
func (t *Tree) ParseRuntime() ParseRuntime
func (t *Tree) NodeAtByte(byteOffset uint32) *Node
func (t *Tree) NamedNodeAtByte(byteOffset uint32) *Node
func (t *Tree) DescendantForUTF16Range(startCodeUnit, endCodeUnit uint32) *Node
func (t *Tree) UTF16RangeForNode(n *Node) (UTF16Range, bool)
func (t *Tree) UTF16RangeForByteRange(startByte, endByte uint32) (UTF16Range, bool)
func (t *Tree) UTF16OffsetForByte(offset uint32) (uint32, bool)
func (t *Tree) UTF8ByteForUTF16Offset(offset uint32) (uint32, bool)
func (t *Tree) ChangedRanges() []Range
```

Node（`tree.go`）主要方法：

```go
func (n *Node) Type(lang *Language) string
func (n *Node) Child(i int) *Node
func (n *Node) NamedChild(i int) *Node
func (n *Node) ChildCount() int
func (n *Node) NamedChildCount() int
func (n *Node) ChildByFieldName(name string, lang *Language) *Node
func (n *Node) FieldNameForChild(i int, lang *Language) string
func (n *Node) Parent() *Node
func (n *Node) NextSibling() *Node
func (n *Node) PrevSibling() *Node
func (n *Node) StartByte() uint32
func (n *Node) EndByte() uint32
func (n *Node) StartPoint() Point
func (n *Node) EndPoint() Point
func (n *Node) Range() Range
func (n *Node) Text(source []byte) string
func (n *Node) IsNamed() bool
func (n *Node) IsError() bool
func (n *Node) IsMissing() bool
func (n *Node) HasError() bool
func (n *Node) HasErrorOrMissing() bool
func (n *Node) IsExtra() bool
func (n *Node) NodeAtByte(byteOffset uint32) *Node
func (n *Node) DescendantForByteRange(startByte, endByte uint32) *Node
```

- `Point{Row, Column uint32}` 是 0-based row + **UTF-8 byte column**（普通 `Parse` 的源码视图）；`Range{StartByte, EndByte, StartPoint, EndPoint}`。`UTF16Range` 的 `StartPoint/EndPoint` 才是 UTF-16 code-unit column。
- `Node.Edit(edit)` 忽略 trivial no-op 且不记录到 `Tree.Edits()`；**先调 `Tree.Edit`**，不要对单节点做增量编辑。
- `Tree.NodeAtByte`/`NamedNodeAtByte` 为 O(depth)、实测 0 alloc；`DescendantForByteRange` 空 range 的语义在 rc.4 起与 C 对齐（可能返回更大的节点），定位光标优先用 `NamedNodeAtByte`。
- `Node` 在 rc.4 起含 atomic 指针，**禁止按值复制 `*Node`**（`go vet` 会报 `n := *node`）；始终传 `*Node` 或存指针。
- `Node.Type(lang)` 直接返回 grammar 表里的 Go string（无需 `C.GoString`）；`Node.Text(src)` 会分配新 string 并复制。`Children()` 分配 slice；热循环用 `Child(i)`/cursor。
- `Walk(node, fn)`（包级函数，`tree.go`）深度优先遍历，**包含匿名节点**（实测 `int f(...)` 会回调 `(` `)` `{` `;` 等），回调返回 `WalkContinue/WalkSkipChildren/WalkStop`。

TreeCursor（`tree.go`）：

```go
func (t *Tree) TreeCursor() *TreeCursor
func NewTreeCursorFromTree(tree *Tree) *TreeCursor
func (c *TreeCursor) GotoFirstChild() bool
func (c *TreeCursor) GotoFirstNamedChild() bool
func (c *TreeCursor) GotoNextSibling() bool
func (c *TreeCursor) GotoNextNamedSibling() bool
func (c *TreeCursor) GotoParent() bool
func (c *TreeCursor) GotoChildByFieldName(name string) bool
func (c *TreeCursor) GotoChildByFieldID(fid FieldID) bool
func (c *TreeCursor) GotoFirstChildForByte(targetByte uint32) int64
func (c *TreeCursor) CurrentNode() *Node
func (c *TreeCursor) CurrentNodeType() string
func (c *TreeCursor) CurrentNodeText() string
func (c *TreeCursor) CurrentFieldName() string
func (c *TreeCursor) CurrentFieldID() FieldID
func (c *TreeCursor) Reset(node *Node)
func (c *TreeCursor) ResetTree(tree *Tree)
```

- 游标持有节点直接指针，O(1) 均摊移动；`CurrentNode()` 之前不分配公共 `*Node`。可复用 `Reset`/`ResetTree`。
- **在 `Tree.Release()`、`Tree.Edit()` 或增量重解析后必须重建/Reset 游标**；`TreeCursor` 非并发安全。

### 1.4 Query / QueryCursor

`query.go`：

```go
func NewQuery(source string, lang *Language) (*Query, error) // 注意参数顺序：source 在前
func NewQueryWithOptions(source string, lang *Language, opts ...QueryOption) (*Query, error)
func ValidateQueryPatterns(lang *Language, q *Query) []PatternIssue
func WithStrictPatternValidation() QueryOption

func (q *Query) Execute(tree *Tree) []QueryMatch
func (q *Query) ExecuteInto(tree *Tree, dst []QueryMatch) []QueryMatch
func (q *Query) ExecuteNode(node *Node, lang *Language, source []byte) []QueryMatch
func (q *Query) Exec(node *Node, lang *Language, source []byte) *QueryCursor
func (q *Query) PatternCount() int
func (q *Query) CaptureNames() []string
func (q *Query) CaptureCount() uint32
func (q *Query) CaptureNameForID(id uint32) (string, bool)
func (q *Query) DisableCapture(name string)
func (q *Query) DisablePattern(patternIndex uint32)

func (c *QueryCursor) NextMatch() (QueryMatch, bool)
func (c *QueryCursor) NextCapture() (QueryCapture, bool)
func (c *QueryCursor) SetByteRange(startByte, endByte uint32)
func (c *QueryCursor) SetPointRange(startPoint, endPoint Point)
func (c *QueryCursor) SetUTF16Range(tree *Tree, startCodeUnit, endCodeUnit uint32) bool
func (c *QueryCursor) SetMaxStartDepth(depth uint32)
func (c *QueryCursor) SetMatchLimit(limit uint32)
func (c *QueryCursor) SetMatchWorkBudget(limit int)
func (c *QueryCursor) DidExceedMatchLimit() bool
```

`QueryMatch{PatternIndex int; Captures []QueryCapture}`；`QueryCapture` 有 `Name string`、`Node *Node`（facade 字段名是 `Name`，对应 engine 的 `CaptureName`），方法 `Text(source []byte) string`、`Range() Range`、`ByteRange()`、`PointRange()`、`UTF16Range(tree *Tree) (UTF16Range,bool)`。

- **并发**：`Query` 构造后 `Execute/ExecuteInto/ExecuteNode/Exec` 可并发调用；每个 goroutine 必须有自己的 `QueryCursor`（`Exec`/`ExecuteNode` 内部会创建）。`DisableCapture/DisablePattern` 必须在共享前调用，不能与执行并发。
- **无线程安全的 `QueryCursor`**：不能跨 goroutine 共享；`Exec` 每次新建 cursor，当前 API 没有 `Close`，靠 GC 回收。
- **谓词/指令**：支持 `#eq?/#not-eq?/#match?/#not-match?/#lua-match?/#any-of?/#not-any-of?/#any-eq?/#any-match?`、`#has-ancestor?/#has-parent?`、`#count?`、`#is-exported?`、`#set!`、`#offset!`、`#strip!`（`query.go` `QueryPredicate` 文档）。`#is?/#is-not?` 是惰性 property predicate（`QueryPredicate.PropertyPredicate()` → `QueryPropertyPredicate`），**不过滤 match**。
- **验证**：`NewQuery` 对未知节点类型/字段名无条件报错；结构上不可能匹配的 pattern 默认不拒绝（`NewQuery` 不启用 strict）。测试/CI 里跑 `ValidateQueryPatterns(lang,q)`，要求返回空；生产可在开发构建用 `WithStrictPatternValidation()`。注意它不检查 field-constrained child、alternation、anchors/quantifiers，且对超大型 grammar 可能跳过。
- **范围限制**：`SetByteRange(start,end)` 的 `end==0` 是“无上界”哨兵（沿 C 语义），不能把真实的 0 当作右端；`SetMaxStartDepth(0)` 只允许从传入 root 开始匹配；`SetMatchLimit(0)` 为无限，`NextMatch`/`NextCapture` 下计数语义不同（见 `query.go` 文档与 api-guide）。
- **`NextCapture` vs `NextMatch`**：`NextCapture` 按文档顺序（start byte, pattern index）跨 match 流式输出，不按 match 分组；`NextCapture` 之后调用 `NextMatch` 会跳过 `NextCapture` 已经启动的 match（与 C 不同）。需要 `@name` + `@definition.*` 配对时必须用 `NextMatch`（或 `ExecuteNode` + 遍历 `match.Captures`）。
- **限制**：`DidExceedMatchLimit()` 报告 match limit 截断；work budget 默认存在（`SetMatchWorkBudget(0)` 关闭），防止 `(.*)*` 类病态 query；耗尽时返回部分结果并置 `DidExceedMatchLimit`。

### 1.5 Tags / Highlights / Outliner / Locals

`highlight.go` 的高层封装（本任务不需要语法高亮，但 tags/outline 可选用）：

```go
func NewHighlighter(lang *Language, highlightQuery string, opts ...HighlighterOption) (*Highlighter, error)
func NewTagger(lang *Language, tagsQuery string, opts ...TaggerOption) (*Tagger, error)
func NewOutliner(lang *Language, tagsQuery string, opts ...OutlinerOption) (*Outliner, error)

func (tg *Tagger) Tag(source []byte) []Tag
func (tg *Tagger) TagTree(tree *Tree) []Tag
func (tg *Tagger) TagStrict(source []byte) ([]Tag, error)
func (tg *Tagger) TagIncremental(source []byte, oldTree *Tree) ([]Tag, *Tree)
func (tg *Tagger) TagTreeUTF16(tree *Tree) []UTF16Tag

func (o *Outliner) OutlineTree(tree *Tree) ([]OutlineSymbol, OutlineReport)
func (o *Outliner) DefinitionKinds() []string
```

- `Tag{Kind,Name,Range,NameRange}`：`Kind` 是 `definition.function`/`reference.call` 等；`Tagger` 内部有复用 `matchesBuf`、parser 和 cursor（`internal/engine/tagger.go`），**不要并发调用同一个 Tagger**（源码未声明并发安全，字段可变）。
- `Outliner` 文档明确声明可并发使用，返回 `OutlineSymbol{Kind,Name,NodeType,Range,NameRange,Owner,Children}` 和 `OutlineReport`（含 `TreeHasError`、`QueryEmpty` 等）；它只反驳 tags query 能表达的定义，不代表文件完整。
- `Highlighter` 只返回“能着色的 capture”，会过滤私有 `_*`、`@spell/@nospell/@conceal` 以及 `@local.*` directives；`HighlightTreeRange(tree,start,end)` 可对已有树做视口高亮，无需重解析。lwclangd 一期不做语义高亮，可不引入。
- **Locals**：gotreesitter 没有 `locals.scm` 执行器（全仓只有 highlighter 文档提到 `@local.*`，没有 locals 包/API）。上游 tree-sitter-c/cpp 也没有 `locals.scm`。作用域必须由 `internal/extract` 自己用 AST 祖先/区间构建；不要期待 `#is?` 过滤（它只是 metadata）。

### 1.6 UTF-16 坐标

gotreesitter 提供显式 UTF-16 输入/坐标 API（`tree.go`, `parser_api.go`, `docs/api-guide.md`）：

```go
units := utf16.Encode([]rune(text))
tree, err := parser.ParseUTF16(units)             // tree 保留 units 和 UTF-8↔UTF-16 映射
defer tree.Release()

rng, ok := tree.UTF16RangeForNode(node)           // UTF16Range{StartCodeUnit,EndCodeUnit,StartPoint,EndPoint}
node2 := tree.DescendantForUTF16Range(6, 7)

tree.EditUTF16(gts.UTF16Edit{
    StartCodeUnit: 6, OldEndCodeUnit: 7, NewEndCodeUnit: 7,
}, newUnits)
tree2, err := parser.ParseIncrementalUTF16(newUnits, tree)
```

- `ParseUTF16` 把 code units 编码成内部 UTF-8 视图再解析，并保留双向映射；`Tree.EditUTF16` + `ParseIncrementalUTF16` 只转换改动区间（需要传新 slice；原地改也能工作但会整篇转换）。UTF-16 字节输入用 `ParseUTF16Bytes(src, UTF16LittleEndian/BigEndian)`/`DecodeUTF16Bytes`。
- **映射只存在于 UTF-16 parse 产生的树**：实测对 `Parse(src)` 的普通 UTF-8 树调用 `UTF16RangeForNode` 返回 `ok=false`、零值；`UTF16OffsetForByte` 同样 false。只有 `ParseUTF16` 的树可用 `QueryCursor.SetUTF16Range`、`TagTreeUTF16`、`HighlightTreeRangeUTF16`。
- `UTF16Range.StartPoint/EndPoint` 的 Column 是 UTF-16 code-unit 列；普通 `Point.Column` 是 UTF-8 byte 列。Node 的 `StartByte/EndByte` 在 UTF-16 树上仍是内部 UTF-8 字节偏移，不要混用。
- **lwclangd 建议**：内部统一用 UTF-8 bytes + `internal/text` 的 `byte ↔ (line, UTF-16 column)` 映射（与 `docs/IMPLEMENTATION_MAP.md` D42 一致）；只有测试/未来接收 UTF-16 buffer 时才走 `ParseUTF16`。`ParseUTF16` 额外保留 units 和映射（实测 UTF-16 树更重），不要为了“LSP 用 UTF-16”而默认走它。
- 没有 `ParseUTF16Strict`/`ParseIncrementalUTF16Strict`：adapter 在 UTF-16 路径必须手动检查 `tree.ParseStoppedEarly()`。

### 1.7 生命周期 / Release / 所有权

| 对象 | 释放方式 | 说明 |
|---|---|---|
| `*Parser` | 无需 Close（GC） | 池化复用；纯 Go 侧无资源句柄 |
| `*ParserPool` | 无需 Close | 内部 `sync.Pool`；GC 掉空闲 parser |
| `*Tree` | **`tree.Release()`** | 释放 core storage；`released` 幂等；`extraHandles` 计数用于无 edit 的增量结果（旧树 `Release` 不会使新结果失效） |
| `*BoundTree` | `Release()` | 是同一 Tree 的绑定视图，`Bind(tree)` 后不要对底层/绑定重复释放 |
| `*Query` | 无需 Close（GC） | rc.4 及之前没有 Close；与 cgo 绑定不同 |
| `*QueryCursor` | 无需 Close（GC） | 每次 `Exec` 新建 |
| `*TreeCursor` | 无需 Close（GC） | 复用 `Reset`/`ResetTree`；树 Release/Edit 后重建 |
| `grammar *Language` | 进程级缓存 | 不要手动释放；持有指针即可 |
| overlay 树 | 不要 Edit/Release | 共享只读；需要自有树用 `Tree.Copy()` |

**增量解析后的树共享规则**（`docs/api-guide.md#incremental-reparsing`）：

```go
tree2, err := parser.ParseIncremental(src, tree)
tree.Release()          // 旧树可立即释放（在下次 Edit 之前释放更好，Edit 才能原地写）
defer tree2.Release()   // 新树和旧树各 Release 一次
```

- 旧树与新树共享未变子树；新树持有自己的 owner/handle。**实测**：`tree.Release()` 后遍历 `tree2.RootNode()` 及用 Query 查询均正常。
- 文档明确要求：不要在 `ParseIncremental` 读取旧树时并发 Edit/Release 旧树；下次 Edit 前先 Release 旧树（性能最佳）。
- `Tree.Edit` 在有其他树共享改动路径时会先拷贝路径；否则原地写。**不要**对同一个树并发 Edit/Release。
- 不要把 `QueryMatch`/`QueryCapture`/`*Node` 缓存在树 Close 之后；它们是指向树 arena 的指针。`Capture.Text(src)` 是复制，`Node.Text(src)` 也是复制；需要保留值就转成 span/string。
- `ParseIncremental` 无 edit 且 source 相同返回同一 `*Tree` 并增加 handle；如果 adapter 用 `old.Close()` 消费旧 wrapper，则必须让新 wrapper 持有新增 handle（不要在对同一底层树只有一个 handle 时调用两次 Release）。最稳妥：Reparse 发现 edits 为空且 `bytes.Equal(src, old.Source())` 时直接返回 old（不发生 handle 变化）。

### 1.8 并发 / 线程安全总表

| 对象/方法 | 并发安全 | 依据/备注 |
|---|---|---|
| `Parser` 全部方法 | 否 | `parser_api.go` `Parser` 注释；每 goroutine/池独占 |
| `ParserPool` | 是 | `ParserPool` 文档；checkout 重置可变状态；无 byte `ParseIncremental` |
| `Tree` 只读方法 | 是（构造后） | `Tree` 文档：“safe for concurrent reads after construction” |
| `Tree.Edit` / `Tree.Release` | 否（且排斥读） | 与并发读/彼此不能同时进行；由 adapter 串行化 |
| `Node` 只读方法 | 是（树存活时） | 不要复制 Node 值（atomic 指针） |
| `TreeCursor` | 否 | 持有直接指针；每 goroutine 一个 |
| `Query` 的 Execute/ExecuteInto/ExecuteNode/Exec | 是 | `Query` 文档明确；`DisableCapture/DisablePattern` 例外 |
| `QueryCursor` | 否 | `query.go` 文档 |
| `TreeCursor`/`QueryCursor` 与树修改 | 否 | Edit/Release/增量后重建 |
| `Highlighter`/`Tagger` | 否（未声明） | `Tagger` 有可变 `matchesBuf/parser/coreCursor`；`Outliner` 明确安全 |
| `Language` | 只读安全 | 加载后不修改；首次加载由包级缓存同步 |

### 1.9 错误处理与 panic

- gotreesitter 的语法错误不进 `error`：`tree.RootNode().HasError()`/`IsError()`/`IsMissing()`/`HasErrorOrMissing()`；错误节点仍在树里，供 `extract` 统计 `ParseErrors` 和做修复。
- 解析“失败”分三类：
  1. 配置/环境错误：`ErrNoLanguage`、`ErrNoTokenSource`、`ErrInvalidUTF16ByteLength/Order/Range` 等普通 `error`；
  2. 提前停止：`ErrParseStoppedEarly`（仅 strict 返回）+ `tree.ParseStopReason()`；
  3. 语法错误：无 error，`HasError()`。
- Query 编译错误在 `NewQuery` 返回；执行阶段没有 error 返回，只能看 `DidExceedMatchLimit()`；谓词错误在编译期拒绝。
- gotreesitter 是纯 Go，但异常输入/边界仍可能 panic（canopy/lspbridge 都在调用边界 `recover`）。adapter 应对 `Parse/Reparse/Query/NewQuery` 包一层 `defer recover()` 转成 `ErrInternal`，并在 recover 时 `Release` 已返回的 partial tree；注意 recover 抓不到 OOM/栈溢出，仍需 `MaxSourceBytes` + timeout + memory budget。
- 错误包装用 `%w`；domain “找不到/类型未知” 不是 error（由 extract/analysis 的 `Result`/`TUnknown` 表达）。

---

## 2. C/C++ grammar 包与 query 文件

### 2.1 包与版本

- 本地 `grammars/c/c.go`：`BlobSHA256 = "c331c6dd471e4cc3b50952149453f93bda7c589f1b735e9f0bd3259cb57d4146"`；对应 D18 的 `tree-sitter-c v0.24.2`。
- 本地 `grammars/cpp/cpp.go`：`BlobSHA256 = "4144887faa8ec2fe548ebd524bc77439e0c89a26eacfaa532f08f06bf9dc2469"`；对应 `tree-sitter-cpp commit c009222`（module cache 中 `tree-sitter-cpp@v0.23.5-0.20260917200152-c00922280863`）。
- 两个 blob 解压后：`c.bin` 37KB、`cpp.bin` 193KB；**解码后的 `Language.Size()`** 实测 C 1,386,057 B、C++ 10,526,944 B（后者是常驻表内存，必须懒加载）。
- 独立包提供：`Language()`、`HighlightQuery()`、`TagsQuery()`；`cpp` 的 `init` 额外调用 `grammarruntime.RegisterCppSupport()`（raw string external scanner）。C 无 external scanner，仅 `RegisterBlob`。

### 2.2 内置 query 覆盖/缺口（C / C++）

内置 `TagsQuery()`（`grammars/c/c.go`, `cpp/cpp.go`）与 `grammars/tags_query_infer.go` 的 `inferredTagsQueryOverrides["c"/"cpp"]` 基本一致：

```scheme
; C（内置，精简）
(function_definition (function_declarator (identifier) @name)) @definition.function
(function_definition (function_declarator (field_identifier) @name)) @definition.function
(type_definition (type_identifier) @name) @definition.type
(struct_specifier (type_identifier) @name) @definition.type
(call_expression (identifier) @name) @reference.call
(call_expression (field_expression (field_identifier) @name)) @reference.call
```

```scheme
; C++（内置）
(namespace_definition (namespace_identifier) @name) @definition.module
(function_definition (function_declarator (identifier) @name)) @definition.function
(function_definition (function_declarator (field_identifier) @name)) @definition.method
(function_definition (function_declarator (qualified_identifier name: (identifier) @name))) @definition.method
(type_definition (type_identifier) @name) @definition.type
(class_specifier (type_identifier) @name) @definition.class
(struct_specifier (type_identifier) @name) @definition.type
(call_expression (identifier) @name) @reference.call
(call_expression (field_expression (field_identifier) @name)) @reference.call
(call_expression function: (qualified_identifier name: (identifier) @name)) @reference.call
```

（canopy 的 `pkg/lang/treesitter/tags.go` 有更全的 curated C/C++ 版本；lspbridge 的 `gtslsp/gts/queries/c/tags.scm`、`cpp/tags.scm` 修正了 body 约束并加了宏定义；本报告给出一份合并后的验证版本见 2.4。）

**实测/源码确认的缺口**：

| 输入/结构 | 内置 tags 结果 | 需要的处理 |
|---|---|---|
| `struct Point local;`（仅使用，无 body） | 被 `(struct_specifier (type_identifier) @name)` 当作 `definition.type`（假定义） | query 必须加 `body: (field_declaration_list)`；匿名 `typedef struct { ... } X;` 由 `type_definition` 取 `X` |
| `union U { ... };` / `enum E { ... };` | 内置 C 无 union/enum；C++ 也无 enum | 加 union/enum（enum 同样加 `body: (enumerator_list)`） |
| `enumerator`（`RED`、`GREEN = 2`） | 未捕获 | `(enumerator name: (identifier) @name)` |
| 结构体/类字段 `int x;` | 未捕获 | `(field_declaration declarator: (field_identifier) @name)` + declarator 递归 |
| 变量/局部变量 `int t;` / `int t = ...;` | 未捕获 | structural query + Go 解析 declarator |
| 函数原型/声明 `int add(int,int);` | 内置只匹配 `function_definition`；C++ 内置不匹配 prototype | 捕获 `declaration` 后 Go 识别 `function_declarator` |
| `#define MAX(a,b)` / `#define BUF 64` | 未捕获 | `(preproc_def ...)`/`(preproc_function_def ...)`（body 是 `preproc_arg` 不透明 token） |
| C++ 方法声明（类内 `void draw(int) const;`） | 内置只匹配 `field_identifier` 的 definition（外层 definition 形状不同）；C++ 内置为 `function_definition` + `field_identifier`，对 `declaration`/`field_declaration` 不匹配 | structural query 捕获 `declaration`/`field_declaration`，Go 按 enclosing class 判 method |
| C++ 构造/析构/运算符 | 构造函数被当作 `definition.function`；析构 `~W()` 不匹配；`operator()` 节点是 `operator_name`，不匹配 | 捕获 `declaration`/`field_declaration`/`function_definition`，Go 用名称/enclosing class/`destructor_name`/`operator_name` 分类 |
| C++ 模板函数/模板调用 | `template_declaration` 包裹的 `function_definition` 可被普通 pattern 匹配；`template_function` 调用不被内置 call pattern 匹配 | 捕获 `call_expression function: (_)` 后在 Go 里递归解 `template_function`/`template_method` |
| `using T = int;` / `typedef` | C++ 内置不含 `alias_declaration` | 加 `alias_declaration` |
| 函数指针变量/参数 `int (*fp)(int)` | 所有简单 pattern 都漏（declarator 嵌套：`function_declarator -> parenthesized_declarator -> pointer_declarator -> identifier`） | **不要**用无限枚举 pattern；Go 递归 declarator 解析（见 2.5） |
| 字段访问 `p->y` / `w.value` | 内置只有 `field_expression` 调用名字，没有 field 访问节点 | `(field_expression argument: (_) @object field: (field_identifier) @name)`；注意它也会匹配 `p->draw`（由 Go 看父节点是否 `call_expression` 排除/归类） |
| C++ 构造初始化列表 `: value(v)` | 未捕获 | `(field_initializer (field_identifier) @name)`（C++ only） |
| 标签/highlight | 内置 `HighlightQuery` 是语法着色 query，不是符号 query；capture 会被 `Highlighter` 过滤私有/`@local.*` | 导航不要依赖 highlight query；若未来做 semantic tokens，用 `HighlightTreeRange` 从已有树取范围 |
| locals | 上游无 `locals.scm`，gotreesitter 无 locals API | 自己建 scope 栈/区间；`#is?` 不参与过滤 |

**注意**：`struct_specifier` 的 body 约束只对定义有效；`typedef struct Point {...} Point;` 同时命中 `type_definition`（名字 `Point` 在末尾）和 `struct_specifier`（名字 `Point` 在 `struct` 后）。extract 需要按 `(nameSpan)`/`(name,startByte)` 去重；匿名 `typedef struct {...} Anon;` 的 `struct_specifier` 无 name，只由 `type_definition` 产出 `Anon`。

### 2.3 在 Go 里跑 query 的正确方式

```go
q, err := gts.NewQuery(queryText, lang) // (source, lang)
if err != nil { return err }
if issues := gts.ValidateQueryPatterns(lang, q); len(issues) > 0 { /* 测试失败 */ }

cur := q.Exec(root, lang, src)
for {
    match, ok := cur.NextMatch()
    if !ok { break }
    kind := q // 由 captures 识别 pattern
    for _, capture := range match.Captures {
        if capture.Node == nil { continue } // nil 防御
        span := capture.Node.Range()
        text := string(src[span.StartByte:span.EndByte]) // 比 capture.Node.Text(src) 少一次边界检查
        _ = text
        _ = capture.Name
        _ = kind
    }
}
if cur.DidExceedMatchLimit() { /* 标记结果截断，不能静默当完整 */ }
```

- 编译一次、共享 `*Query`；每次调用 `Exec` 得到独立 cursor。
- 需要全量结果且复用 buffer 时用 `q.ExecuteInto(tree, dst[:0])`；需要流式/低峰值时用 `Exec`+`NextMatch`；单 capture 独立扫描（例如全文件 identifier 引用）可用 `NextCapture`（实测几乎零分配），但无法按 match 配对。
- 范围查询（hover 所在函数、按行引用）：`cur.SetByteRange(start,end)`；end 为 0 会被当无界哨兵，空 range 时用 `start+1` 或改用 `SetPointRange`/`SetMaxStartDepth`。
- 自定义 query 捕获多个同层元素（例如同一 pattern 里 `(preproc_params (identifier) @param)`）会产生笛卡尔积式重复 match：把“定义名/值”和“参数列表”拆成不同 pattern，或按 `(def span, param span)` 去重。实测 `#define MAX(a,b)` 的 name+param 同 pattern 产生 2 个 match。
- Query 对 hidden node/field 的处理：`ChildByFieldName` 在 query 中用 `field: (type)` 约束；没有 field 的匿名 token 用字符串字面量匹配；不要假设 SExpr 里看到的直接子节点等于所有可见节点（hidden wrapper 会改变层级）。
- 匹配顺序：`NextMatch` 按 cursor 遍历顺序，不保证跨 pattern 的文档序；需要排序时对结果按 `Span.StartByte` 排序。`NextCapture` 才保证按 start byte + pattern index。

### 2.4 建议的自定义 query 文件（已验证可编译）

把 query 放到 `internal/parse/gotree/queries/<lang>/*.scm`，用 `//go:embed` 读入，按语言在 `langState` 里编译一次。建议拆成：

**A. `structure.scm`（C 与 C++ 共用，捕获语法节点，语义分类交给 Go）**

```scheme
(function_definition) @item.function
(declaration) @item.declaration
(field_declaration) @item.field_declaration
(type_definition) @item.type_definition
(struct_specifier body: (field_declaration_list)) @item.record
(union_specifier body: (field_declaration_list)) @item.record
(enum_specifier body: (enumerator_list)) @item.enum
(enumerator name: (identifier) @name) @item.enumerator
(parameter_declaration) @item.parameter
(preproc_def name: (identifier) @name) @item.macro
(preproc_function_def name: (identifier) @name) @item.macro
```

C++ 追加：

```scheme
(namespace_definition) @item.namespace
(class_specifier body: (field_declaration_list)) @item.record
(alias_declaration name: (type_identifier) @name) @item.type_definition
```

（以上 `structure` 在 C 和 C++ 上均实测 `NewQuery` 成功、`ValidateQueryPatterns` 无 issue；C++ 额外 pattern 已在 `cpp` 上验证。）

**B. `relations.scm`（C 与 C++ 共用部分）**

```scheme
(call_expression function: (_) @callee) @reference.call
(field_expression argument: (_) @object field: (field_identifier) @name) @reference.field
(preproc_include path: (_) @path) @include
```

C++ 追加：

```scheme
(qualified_identifier scope: (_) @qualifier name: (_) @name) @reference.qualified
(field_initializer (field_identifier) @name) @item.field_initializer
```

- 通用 `(call_expression function: (_) @callee)` 能覆盖直接调用、`obj.method()`/`p->draw()`、`ns::f()`、`maxv<int>(...)`（`template_function`）、`(*fp)(x)`（`parenthesized_expression`）等；实测被调节点类型依次为 `identifier`、`field_expression`、`qualified_identifier`、`template_function`、`parenthesized_expression`。extract 递归解析 `@callee` 得到 name/qualifier/indirect 标记，比枚举具体形状稳健。
- `field_expression` 也会命中调用 `p->draw`；extract 检查其父节点是 `call_expression` 且是 `function` 字段时，归到 calls 而不是 field read。
- C++ 的 `qualified_identifier` 可作为类型使用（`ns::Widget`）和调用使用；捕获后由父节点/上下文分类。
- C/C++ 的宏调用（`SET_BIT(...)`、`READ_REG(...)`）在语法上就是 `call_expression` + `identifier`；extract 用同文件/已知宏表标记 `callee_is_macro`，不要试图用 query 区分。

**C. `scopes.scm`（可选；extract 也可在一次 Walk 中用祖先栈生成）**

C：

```scheme
(function_definition body: (compound_statement) @scope.function)
(compound_statement) @scope.block
(struct_specifier body: (field_declaration_list)) @scope.record
(union_specifier body: (field_declaration_list)) @scope.record
(enum_specifier body: (enumerator_list)) @scope.enum
(for_statement) @scope.block
```

C++ 追加：

```scheme
(namespace_definition body: (declaration_list) @scope.namespace)
(class_specifier body: (field_declaration_list)) @scope.record
(lambda_expression) @scope.lambda
```

（C 版本 6 个 pattern、C++ 追加 3 个（namespace/class/lambda），均实测编译通过。`compound_statement` 会与函数体 pattern 重复，按 span 去重；`for_statement` 的初始化声明作用域覆盖整个 for header，不能只用 body 的 compound_statement。`preproc_*` 节点范围包含整个条件块，绝不能拿来当作用域。）

**D. `macros.scm`（预处理器/宏，C 与 C++ 共用）**

```scheme
(preproc_def name: (identifier) @name value: (preproc_arg) @value) @item.macro.object
(preproc_function_def name: (identifier) @name value: (preproc_arg) @value) @item.macro.function
(preproc_ifdef name: (identifier) @name) @preproc.ifdef
(preproc_if) @preproc.if
(preproc_elif) @preproc.elif
(preproc_else) @preproc.else
(preproc_include path: (_) @path) @include
```

- 宏函数参数：`preproc_function_def` 下有 `preproc_params`（含多个 `identifier`）；在 Go 里取 `preproc_params` 子节点遍历，不要和 name/value 同 pattern（避免重复 match）。
- `preproc_ifdef`/`preproc_if` 的节点范围一直覆盖到 `#endif`/`#else`；`preproc_elif`/`preproc_else` 是嵌套在 `preproc_ifdef`/`preproc_if` 里的子节点；没有 `preproc_endif` 节点（实测 C/C++ 均无）。因此 guard 栈仍按 D29：用这些节点的起始字节/类型/条件做锚点，按字节偏移扫描 `#if/#elif/#else/#endif`，不要用 AST 范围。
- `preproc_include` 的 `path` 可能是 `system_lib_string`（`<stdint.h>`）或 `string_literal`（`"local.h"`），提取后仍需去掉引号/尖括号并处理相对 include 路径。

**E. 建议的 `tags.scm`（用于 `Tags`/`Outliner`/简单 workspace symbols，已验证）**

C（12 pattern）：

```scheme
(function_definition declarator: (function_declarator declarator: (identifier) @name)) @definition.function
(function_definition declarator: (pointer_declarator declarator: (function_declarator declarator: (identifier) @name))) @definition.function
(type_definition declarator: (type_identifier) @name) @definition.type
(struct_specifier name: (type_identifier) @name body: (field_declaration_list)) @definition.type
(union_specifier name: (type_identifier) @name body: (field_declaration_list)) @definition.type
(enum_specifier name: (type_identifier) @name body: (enumerator_list)) @definition.type
(enumerator name: (identifier) @name) @definition.constant
(field_declaration declarator: (field_identifier) @name) @definition.field
(preproc_def name: (identifier) @name) @definition.macro
(preproc_function_def name: (identifier) @name) @definition.macro
(call_expression function: (identifier) @name) @reference.call
(call_expression function: (field_expression field: (field_identifier) @name)) @reference.call
```

C++：在 C 的 12 条基础上追加以下 13 条（合并后共 25 条，未逐条去重；下面每条均在 `cpp` grammar 上验证编译通过；本报告早先验证的完整 24 条 C++ 版本只差 `operator_name`/部分重复形态，可按需合并去重）：

```scheme
(namespace_definition name: (namespace_identifier) @name) @definition.module
(class_specifier name: (type_identifier) @name body: (field_declaration_list)) @definition.class
(alias_declaration name: (type_identifier) @name) @definition.type
(function_definition declarator: (function_declarator declarator: (field_identifier) @name)) @definition.method
(function_definition declarator: (function_declarator declarator: (qualified_identifier name: (identifier) @name))) @definition.method
(function_definition declarator: (function_declarator declarator: (destructor_name) @name)) @definition.method
(function_definition declarator: (function_declarator declarator: (qualified_identifier name: (destructor_name) @name))) @definition.method
(declaration declarator: (function_declarator declarator: (identifier) @name)) @definition.function
(declaration declarator: (function_declarator declarator: (field_identifier) @name)) @definition.method
(declaration declarator: (function_declarator declarator: (destructor_name) @name)) @definition.method
(field_declaration declarator: (function_declarator declarator: (field_identifier) @name)) @definition.method
(call_expression function: (qualified_identifier name: (identifier) @name)) @reference.call
(call_expression function: (template_function name: (identifier) @name)) @reference.call
```

（C 12 条与 C++ 追加 13 条均实测编译通过且无 `ValidateQueryPatterns` issue；C++ 里构造函数仍以 `@definition.function` 出现，需 Go 按 enclosing class + 名称归类为 constructor；`operator_name`/`operator()` 需要时再加 pattern，或由 structural query+Go 处理。）

### 2.5 符号/作用域/调用/字段/宏的 Go 提取策略

**核心建议：query 捕获“节点”，Go 做 declarator/scope 解析**。原因实测：

- `int (*fp)(int)` / `int *(*a[10])(void)` 的 declarator 嵌套任意深，query pattern 只能枚举有限形状；
- `struct Point local;` 的 `struct_specifier` 无 body 是使用而非定义；
- C++ 构造/析构/方法/模板重载在语法上都是 `function_definition`/`declaration`，kind 取决于 enclosing scope 和名字；
- 多重声明 `int a, b;` 是一个 `declaration` 下多个 declarator。

建议在 `internal/extract` 实现：

```go
// 递归沿 declarator 字段向下，返回被声明名字节点。
func declaratorName(n parse.Node) parse.Node {
    for n.Valid() {
        switch n.Kind() {
        case "identifier", "field_identifier", "type_identifier",
             "destructor_name", "operator_name", "namespace_identifier":
            return n
        case "qualified_identifier", "template_function", "template_method":
            if name := n.ChildByField("name"); name.Valid() { n = name; continue }
        case "function_declarator", "pointer_declarator", "reference_declarator",
             "array_declarator", "parenthesized_declarator", "init_declarator",
             "bitfield_declarator":
            if d := n.ChildByField("declarator"); d.Valid() { n = d; continue }
        }
        // fallback：在第一个 named declarator-ish 子节点里找；找不到返回无效
        break
    }
    return parse.Node{}
}
```

分类规则：

- `function_definition`：`declaratorName` 取名字；若 enclosing scope 是 `class_specifier`/`struct_specifier` 且名字等于 scope 名 → constructor；`destructor_name` 或名字以 `~` 开头 → destructor；否则在类内 → method，文件/namespace → function。`qualified_identifier` 的 `scope` 可提供类名，用于 out-of-line 方法。
- `declaration`/`field_declaration`：遍历声明中的 declarator；顶层是 `function_declarator`（声明的是函数原型/方法）还是 `function_declarator` 嵌在 `pointer_declarator`/`array_declarator`/`parenthesized_declarator` 下（变量/函数指针/数组）来区分；多个 declarator 逐个产出符号；字段声明在 record scope 下 → field，否则 method/function/variable。
- `type_definition`：名字是 `declarator` 的 `type_identifier`；匿名 record/enum 的 typedef 名由这里提供，`struct_specifier` 本身无 name。
- `struct_specifier`/`union_specifier`/`enum_specifier` 只在有 body 时产出定义；`name` 字段为空时由外层 `type_definition` 命名；`struct Point x;`（无 body）只作为类型引用，不产出定义。
- `enumerator`：name + 可选 value，kind 可细分 `constant`/`enum_member`。
- `parameter_declaration`：name 来自 declarator 递归；type 需要从 `type` 字段/type specifier 取，注意 `int (*fp)(int)` 的递归。
- 宏：`preproc_def` 是 object-like；`preproc_function_def` 是 function-like；`preproc_params` 逐个 identifier；`preproc_arg` 是原始 token 文本，不展开。分类（qualifier/attribute/type-alias/value/function）在 extract 按 D30 做。
- 作用域：在 Walk 中维护活动 scope 栈（file/namespace/record/function/block/for/lambda），每个声明按最近 scope 归属；不要依赖 query match 顺序；`for_statement` 的 header 声明归属 for scope。
- guard：preproc 节点只提供偏移锚点；按 D29 字节扫描维护 guard 栈，输出 `Active/Unknown/Inactive`。

---

## 3. 性能 / 内存坑

### 3.1 实测数据（本地探针）

**树/查询规模**：285,580B 的 C 源（2000 个 struct+function，约 14,000 个 tags match）：

| 操作 | 时间 | B/op | allocs/op |
|---|---:|---:|---:|
| `Parser.Parse`（热 arena 复用） | 12.60 ms | 11,967 | 17 |
| `Query.ExecuteNode`（物化全部） | 7.54 ms | 3,170,800 | 170 |
| `Query.ExecuteInto`（复用 dst） | 7.67 ms | 1,232,784 | 150 |
| `Query.Exec` + `NextMatch` | 7.47 ms | 1,193,535 | 130 |
| `Query.Exec` + `NextCapture` | 8.71 ms | 674 | 1 |
| `gotreesitter.Walk` + `Node.Type(lang)` | 4.20 ms | 5 | 0 |

**树内存**：865,580B 的 C 源（6000 个 struct+function）首次 `Parse` 约 40.9ms；`runtime.GC()` 后 `HeapAlloc` 从基线 2.5MB 升到约 35.7MB（树约 33MB，~40×源码）。`tree.Release()` 后仍约 35MB（arena 被池化保留），但第二次 `Parse` 不再增长（复用同一批 arena）。**Release 降低长期持有/可复用，不等于把 RSS 还给 OS**。

**Grammar 表**：`Language.Size()` 实测 C 1,386,057B、C++ 10,526,944B；C++ 只在遇到 C++ 文件时加载。

**UTF-16**：对普通 UTF-8 树调用 `UTF16RangeForNode` 返回 `ok=false`；`ParseUTF16` 树才返回有效映射（实测 range `{StartCodeUnit:21,EndCodeUnit:27,...}`）。UTF-16 树额外保留原 units 与偏移表，不要默认使用。

### 3.2 坑清单（按影响排序）

1. **非 strict 提前停止静默返回空树**：`Parse` timeout/budget 返回 `err=nil`、root `ERROR` 长度 0；必须用 strict 或检查 `ParseStoppedEarly()`。adapter 统一走 strict。
2. **WorkLimits 破坏增量复用**：显式 `SetParseWorkLimits` 使 `ParseIncremental` 变成 fresh parse（实测 `ReuseUnsupported=true`）。增量 parser 只设 `SetTimeoutMicros` + `SetMemoryBudgetBytes`；需要确定性 node/iteration 上限时单独给首次全量解析用（并接受增量 fallback 或每次 fresh）。
3. **树内存 ~40×源码且高水位不回落**：不要同时解析大量文件；indexer worker 池 1–2 个并发解析足够（3.87MB 文件纯 Go 83ms 量级）；解析→extract→立即 `Release`；只对打开的少量文档做 LRU（按源码字节数限额，例如 8–16MB/16 文件），不要像 canopy `WatchState` 那样固定 64 棵大树。
4. **`ParserPool` 缺少 byte 增量方法**：`ParserPool` 只有 `ParseIncrementalUTF16`/`ParseIncrementalUTF16Bytes`；需要 byte 增量时自建 `sync.Pool` 的 `*Parser`（canopy 的 `incrementalParserPool`），或用 `ParserPool.ParseWithStrict(src, WithOldTree(old))`。
5. **Parser 非并发安全且池化状态**：每个 parser 同时只给一个 goroutine；如果使用 `SetProgressCallback`/`SetCancellationFlag` 做请求级取消，checkout 时设置、用完清零，避免状态泄漏到下一个请求；不要给共享 parser 并发设置不同 flag。
6. **`Query.ExecuteNode` 物化**：14k match 约 3MB；全量抽取优先 `Exec`+`NextMatch` 流式（约 1.2MB）或 `ExecuteInto` 复用；只有“每个 pattern 单 capture、按文档序消费”时才用 `NextCapture`（674B/1 alloc）。不要把 `QueryMatch` 长期存在内存里（里面的 `*Node` 指向树 arena）。
7. **`Node.Text`/`Capture.Text` 分配**：每个 name 都会复制 string；只在需要保存符号名时调用一次，或直接用 `Span` 切 `tree.Source()`（注意边界检查；`Node.Text` 会做安全切片）。`Node.Type(lang)` 纯 Go 返回表内 string，不分配（对比官方 cgo `Kind()` 每次 `C.GoString` 复制）。
8. **循环里的字符串查找**：`ChildByFieldName(name, lang)` 每次查字段表；热路径缓存 `Language.FieldByName` 的 `FieldID` 并用 `TreeCursor.GotoChildByFieldID`，或直接比较 `Node.Type(lang)` 常量。
9. **`Walk` 包含匿名节点**：遍历时先 `IsNamed()` 过滤（符号/声明只需 named），表达式需要操作符时再读匿名；`Children()` 分配 slice，优先 `Child(i)`/cursor。
10. **不要复制 `Node` 值**：rc.4 起 `Node` 内有 atomic 指针；`*Node` 保持指针，别 `n := *node`。
11. **旧树所有权**：增量后旧树可 `Release`，但必须在 `ParseIncremental` 返回之后、且不能与解析并发；下一次 `Edit` 前先释放旧树（影响 `Tree.Edit` 是否能原地写）。adapter 的 `Reparse` 建议直接消耗旧树。
12. **增量结果可能带旧 ERROR**：lspbridge 在 C grammar 实测“修复一行后增量树仍保留旧 ERROR，fresh parse 是干净的”；其 `server.go` 策略是：**增量结果只要 `err != nil || stopped || root.HasErrorOrMissing()` 就重新 fresh parse**。对打开文档建议 adopt 这个 fallback；索引初始解析本来就 fresh。注意极端输入下增量树与 fresh 树可能不同（C runtime 亦然）；需要“树只依赖字节”时用 fresh。
13. **多编辑必须顺序应用**：LSP `contentChanges` 逐个作用于前一次结果；每个 `InputEdit` 的 `StartPoint/OldEndPoint/NewEndPoint` 必须按当时文本计算（0-based row、UTF-8 byte column），不能拿原始文本一次性算所有点。`internal/text` 已有 byte↔(line,UTF-16) 转换，byte column 可由行偏移直接得到；也可复用 lspbridge `Doc.Apply` 的写法（见第 5 节）。
14. **`ParseWorkLimits`/`SetTimeoutMicros` 的单位**：timeout 是微秒，不是毫秒；`SetMemoryBudgetBytes` 是字节；预算默认 512MiB 对低内存目标偏高，建议按文件大小设置（例如 `max(128MiB, 64×len(src))` 并配合 `MaxSourceBytes` 上限），超限返回空 stopped tree 而不是 OOM。
15. **`ParseUTF16` 成本**：整篇转 UTF-8 + 偏移映射；增量 UTF-16 需要 `EditUTF16` + 新 slice，否则整篇转换。内部统一 UTF-8 + `internal/text` 时不要默认使用。
16. **C++ grammar 表 10.5MB**：启动时不加载 C++；每个进程/适配器只加载一次并缓存指针。grammar cache evict 不影响已持有的 `*Language`（GC 保持）。
17. **query 编译成本/异常**：query 编译必须每语言一次（约 ms 级），不要在每次解析/每文件调用 `NewQuery`；编译失败视为启动/配置错误（adapter 缓存错误并返回）；测试里跑 `ValidateQueryPatterns`。执行时设置 `SetMatchLimit`（例如 200k）并检查 `DidExceedMatchLimit`，防止语料/宏展开导致 match 爆炸；`SetMatchWorkBudget` 默认已防病态 pattern。
18. **正则 predicate**：`#match?` 在 query 引擎里按捕获文本跑 regex，嵌套在大量 identifier 的 query 上会显著变慢；能用 Go 侧简单规则（前缀/长度/字符集）就不要用 regex predicate。highlight query 里的 `((identifier) @constant (#match? ...))` 不适合当符号 query。
19. **Tagger/Highlighter 的隐式 parser**：`Tagger.TagStrict`/`Highlighter.Highlight` 会自己创建/持有 parser 且物化结果；已有 tree 时用 `TagTree`/`HighlightTreeRange`，不要每请求重新 parse。Tagger 非并发安全；Outliner 并发安全。
20. **官方 cgo 回退差异**：cgo 绑定必须 `Close` Parser/Tree/Query/QueryCursor/TreeCursor；没有 error 返回（parse 失败返回 nil）；`Kind()`/`FieldNameForChild()` 每次复制 C string；`ParseCtx` 在 v0.25 已标记 deprecated（0.26 移除），其实现会起 goroutine 轮询 `CancellationFlag`；Go 纯实现用 progress callback 可在解析 goroutine 内协作取消。

### 3.3 与官方 `tree-sitter/go-tree-sitter` 的 API 对照

| 关注点 | gotreesitter（本仓库） | 官方 cgo 绑定（v0.25.0） |
|---|---|---|
| 构造 | `NewParser(lang *Language) *Parser`（无 error） | `NewParser() *Parser` + `SetLanguage(lang) error` |
| 解析 | `Parse(src) (*Tree,error)`、`ParseStrict`、`ParseIncremental(src,old)`；旧树需先 `Edit` | `Parse(src, oldTree) *Tree`（无 error）、`ParseCtx`（deprecated）、`ParseWithOptions` |
| 限制/取消 | `SetTimeoutMicros`、`SetMemoryBudgetBytes`、`SetParseWorkLimits`、`SetCancellationFlag`、`SetProgressCallback` | `SetTimeoutMicros`、`CancellationFlag`、`ParseOptions` 回调 |
| 编辑 | `Tree.Edit(InputEdit)`（值） | `Tree.Edit(*InputEdit)`（指针） |
| 释放 | 仅 `Tree.Release()`（refcount/handle，可重入）；其余 GC | `Parser.Close`、`Tree.Close`、`Query.Close`、`QueryCursor.Close`、`TreeCursor.Close`、`LookaheadIterator.Close` |
| Query 构造 | `NewQuery(source string, lang *Language) (*Query,error)` | `NewQuery(lang *Language, source string) (*Query,*QueryError)` |
| Query 执行 | `Exec` → `NextMatch/NextCapture`；`ExecuteNode`/`ExecuteInto`；无 Close | `NewQueryCursor()` + `Matches(...)`/`Captures(...)`；cursor 必须 Close |
| Node 类型/字段 | `Type(lang) string`（表内 string，无 C 复制）；`ChildByFieldName(name,lang)` | `Kind() string`（`C.GoString` 每次复制）；`ChildByFieldName(name)`（`C.CString`+free） |
| UTF-16 | `ParseUTF16`/`EditUTF16`/`UTF16RangeForNode`/`SetUTF16Range`；映射只在 UTF-16 树 | `ParseUTF16LE/BE`/`Utf16Text`；无树级 UTF-16 range 转换 helper |
| 错误/停止 | 返回 `error` + `ErrParseStoppedEarly` + tree stop reason | 无 error 返回；失败/提前停止需看 nil tree / 选项 |
| 并发 | Query 可并发；Parser/TreeCursor/QueryCursor 非并发 | 同样非并发；C 侧必须手动 Close 防泄漏/悬垂 |

---

## 4. 推荐的 `internal/parse` 设计与精确签名

### 4.1 包结构 / build tags

```text
internal/parse/
  types.go        // Lang 别名、Point/Span/Edit/UTF16*、Flags、TreeOps、QueryKind、Match、Tag
  tree.go         // 具体 *Tree + 值类型 Node（零 per-node wrapper 分配）
  runtime.go      // Runtime 接口、Config、错误哨兵
  digest.go       // TreeDigest/QueryDigest 测试辅助（或放 parse/testutil）
  gotree/         // 默认纯 Go 适配器（唯一 import gotreesitter 的包）
    adapter.go    // Adapter 实现 Runtime；langState；sync.Pool of *Parser
    ops.go        // TreeOps 实现（把 *gotreesitter.Tree/*Node 适配成 parse 值）
    query.go      // 组合 query、QueryKind 过滤、流式 match 转换
    tags.go       // Tags()（curated tags query 或 Query 转换）
    utf16.go      // ParseUTF16/ReparseUTF16/UTF16Range/ByteRange
    limits.go     // strict/stop reason/panic recover/错误映射
    queries/
      c/{structure,relations,scopes,macros,tags}.scm
      cpp/{structure,relations,scopes,macros,tags}.scm
    *_test.go
    testdata/{src,tree,query}/*.golden
  cgots/          // cgo 回退（可选）：//go:build treesitter_cgo && cgo
```

`internal/parse` 只 import `internal/model`（遵循 map 的 `parse -> model`）；`gotree` import `internal/parse` + gotreesitter。build tags：

```go
// internal/parse/cgots/*.go
//go:build treesitter_cgo && cgo

// internal/app/parse_pure.go
//go:build !treesitter_cgo
// newParseRuntime(cfg) 返回 gotree.New(cfg)

// internal/app/parse_cgo.go
//go:build treesitter_cgo && cgo
// newParseRuntime(cfg) 返回 cgots.New(cfg)
```

- 默认（无 tag）永远不编译 cgo 包，`CGO_ENABLED=0` 可交叉编译 Windows/Linux。
- 需要裁剪 grammar 时加 `-tags 'grammar_subset grammar_subset_c grammar_subset_cpp'`（已验证可构建；注意 `grammar_subset` 必须同时带两个子 tag，否则独立包无文件）。
- `gotreesitter_no_copyleft` 与 C/C++ 无关；无需加。
- `grammars/c`、`grammars/cpp` 自带 `init()` 注册 blob/scanner（第三方包的 init 无法避免；我们自己的包仍遵守 D40 不写 `init()`）。

### 4.2 类型与接口（建议精确签名）

```go
package parse

import "github.com/.../internal/model"

type Lang = model.Lang

type Point struct{ Row, Column uint32 } // 0-based; UTF-8 byte column (UTF-8 parse)
type Span struct{ StartByte, EndByte uint32 }

type Edit struct {
    StartByte, OldEndByte, NewEndByte uint32
    StartPoint, OldEndPoint, NewEndPoint Point
}

type UTF16Edit struct {
    StartCodeUnit, OldEndCodeUnit, NewEndCodeUnit uint32
}

type UTF16Span struct {
    StartUnit, EndUnit uint32
    StartPoint, EndPoint Point // UTF-16 code-unit columns
}

type Flags uint8
const (
    FlagNamed Flags = 1 << iota
    FlagExtra
    FlagMissing
    FlagError
    FlagHasError
)

// TreeOps 是适配器实现细节；extract/analysis 不直接使用。
type TreeOps interface {
    Source(impl any) []byte
    Root(impl any) any
    HasError(impl any) bool
    NamedNodeAtByte(impl any, off uint32) any
    Close(impl any)
    Walk(impl any, fn func(raw any, field string, depth int) bool)

    Kind(impl, raw any) string
    Span(impl, raw any) Span
    Points(impl, raw any) (Point, Point)
    Flags(impl, raw any) Flags
    Field(impl, raw any) string
    ChildCount(impl, raw any) int
    NamedChildCount(impl, raw any) int
    Child(impl, raw any, i int) any
    NamedChild(impl, raw any, i int) any
    ChildByField(impl, raw any, name string) any
    Parent(impl, raw any) any
    NextNamedSibling(impl, raw any) any
}

type Tree struct {
    ops    TreeOps
    impl   any
    lang   Lang
    closed bool
}

func NewTree(ops TreeOps, impl any, lang Lang) *Tree
func (t *Tree) Lang() Lang
func (t *Tree) Source() []byte
func (t *Tree) Root() Node
func (t *Tree) HasError() bool
func (t *Tree) NamedNodeAtByte(off uint32) Node
func (t *Tree) Walk(fn func(Node, int) WalkAction)
func (t *Tree) Close()

type Node struct {
    tree  *Tree
    raw   any
    field string // Walk/ChildByField 创建时已知；否则为空
    hasField bool
}

func (n Node) Valid() bool
func (n Node) Kind() string
func (n Node) Span() Span
func (n Node) Points() (Point, Point)
func (n Node) Flags() Flags
func (n Node) Field() string
func (n Node) IsNamed() bool
func (n Node) IsError() bool
func (n Node) IsMissing() bool
func (n Node) HasError() bool
func (n Node) ChildCount() int
func (n Node) NamedChildCount() int
func (n Node) Child(i int) Node
func (n Node) NamedChild(i int) Node
func (n Node) ChildByField(name string) Node
func (n Node) Parent() Node
func (n Node) NextNamedSibling() Node
func (n Node) Text() string // 边界安全的 source 切片复制

type QueryKind uint8
const (
    QuerySymbols  QueryKind = 1 << iota
    QueryScopes
    QueryCalls
    QueryFields
    QueryMacros
    QueryAll = QuerySymbols | QueryScopes | QueryCalls | QueryFields | QueryMacros
)

type Capture struct {
    Name string
    Span Span
    Node Node
}
type Match struct {
    Kind     QueryKind
    Pattern  uint32
    Captures []Capture // 仅回调期间有效；回调内复制 span/string
}
type MatchFunc func(Match) bool

type Tag struct {
    Kind     string // "definition.function", "reference.call", ...
    Name     string
    Span     Span   // 定义/引用整体范围
    NameSpan Span
}

type Config struct {
    MaxSourceBytes    int           // <=0 表示默认（建议 2–4 MiB，可按 workspace 配置）
    Timeout           time.Duration // 0 = 关闭；建议 2s
    MemoryBudgetBytes int64         // 0 = 按输入计算 max(128MiB, 64*len(src))
    MaxMatches        uint32        // 0 = 默认（例如 200_000）；超限标记 truncated
    WorkLimits        *WorkLimits   // 非 nil 会禁用增量复用，默认 nil
}

type WorkLimits struct{ IterationLimit, NodeLimit int }

type Runtime interface {
    Parse(lang Lang, src []byte) (*Tree, error)
    Reparse(lang Lang, src []byte, old *Tree, edits []Edit) (*Tree, error)
    Query(lang Lang, tree *Tree, kinds QueryKind, fn MatchFunc) error
    Tags(lang Lang, tree *Tree) ([]Tag, error)
    ParseUTF16(lang Lang, src []uint16) (*Tree, error)
    ReparseUTF16(lang Lang, src []uint16, old *Tree, edit UTF16Edit) (*Tree, error)
    UTF16Range(tree *Tree, span Span) (UTF16Span, bool)
    ByteRange(tree *Tree, span UTF16Span) (Span, bool)
    Close() error
}
```

**为什么值类型 `Node` + `TreeOps` 而不是 interface Node**：gotreesitter 的 `*Node` 本身是指针；如果 `parse.Node` 是 interface，adapter 每返回一个 child 就要分配一个 wrapper struct，遍历 40 万节点会引入大量堆分配/GC。值类型 `Node` 里 `raw any` 直接存 `*gotreesitter.Node`（指针进 interface 不分配），`TreeOps` 每语言/每 adapter 实现一次，按 `impl/raw` 类型断言；`Walk` 由 adapter 用 `gotreesitter.TreeCursor` 实现，可同时填 `field`（`CurrentFieldName`），extract 全程零 per-node 分配。若团队更看重简洁，可先用 interface Node 实现，但必须 benchmark，必要时切回此设计。

**语义约定**：

- `Parse`：输入不可变 `src`；adapter 检查 `MaxSourceBytes`；用 strict parse；返回的 `*Tree` 持有 `gotreesitter.Tree` 与 source 引用；`Parse` 失败/停止时返回 nil tree + `ErrStopped`/`ErrInternal` 等。
- `Reparse`：**消耗 old**（成功失败都 `old.Close()`），`edits` 必须已按顺序对应当前文本（byte offset + Point 都在各自前一步文本上）；无 edits 时：若 `bytes.Equal(src,old.Source())` 返回 old（不 close），否则 fresh Parse + close old。成功返回新树；增量结果 `HasErrorOrMissing()` 时按 Config（默认）重试一次 fresh parse，然后 close 旧树。
- `Query`：`kinds` 是位掩码；adapter 运行每语言编译好的组合 query，按 capture/pattern 归类过滤；`Match.Captures` 仅回调期间有效（adapter 可复用底层 slice），回调返回 false 立即停止；`MaxMatches` 截断时返回 `ErrTruncated` 或 `Match.Truncated`（建议在 Match 加 `Truncated bool` 或 Runtime 返回 error，不能静默）。
- `Tags`：运行 curated tags query（2.4E），按 match 配对 `@name` + `@definition.*`/`@reference.*`，产出值类型 `[]Tag`（不返回 Node，便于跨树/索引层保存）；无 query 的语言返回 `ErrUnsupportedLang`。
- `ParseUTF16`/`ReparseUTF16`：调用 `ParseUTF16`/`ParseIncrementalUTF16` 后手动检查 `ParseStoppedEarly`（无 strict 版本）；`UTF16Range`/`ByteRange` 只对 UTF-16 树返回 true，UTF-8 树返回 false（由 `internal/text` 负责 LSP 坐标转换）。
- `Close`：幂等；丢弃缓存的 query/pool；不主动关闭仍由调用方持有的 `*Tree`（调用方必须先 Close 所有树）；关闭后新的 Parse/Reparse 返回 `ErrClosed`。
- 错误哨兵：`ErrClosed`、`ErrTreeClosed`、`ErrUnsupportedLang`、`ErrStopped`（`StopError{Reason string}` 实现 `Unwrap() error`）、`ErrTooLarge`、`ErrEditsMismatch`、`ErrTruncated`、`ErrInternal`。`ErrInternal` 由 panic recover 产生。
- 验证：`Parse` 内部 `NewParser` 失败（nil lang）要 guard；`Reparse` 校验 `edit.StartByte<=edit.OldEndByte<=len(old.Source())`、`edit.NewEndByte` 与单调性（多个 edit 顺序）；`ParseIncremental` 返回语言不匹配等错误要包装。

### 4.3 gotree adapter 结构

```go
type Adapter struct {
    cfg    parse.Config
    states [2]langState // index by lang
}

type langState struct {
    once sync.Once
    lang *gotreesitter.Language
    pool sync.Pool // of *gotreesitter.Parser
    q    *gotreesitter.Query // combined custom query
    tags *gotreesitter.Query // curated tags query
    err  error
}

func (a *Adapter) state(lang parse.Lang) (*langState, error) {
    // once.Do: load c.Language()/cpp.Language(), compile queries, set err
    // pool.New: NewParser(ls.lang); SetTimeoutMicros(cfg.Timeout);
    //            不设置 ParseWorkLimits（除非 cfg.WorkLimits != nil 且只用于全量池）
}
```

- `langState` 按 `Lang` 固定数组（只有 C/C++），不建 map；`sync.Once` 保证并发首次初始化只加载/编译一次。
- 每个 `*gotreesitter.Parser` 独占使用：`p := pool.Get().(*Parser)`；`defer pool.Put(p)`；如果设置了 progress callback（ctx 取消）在 `defer p.SetProgressCallback(nil)`。
- Per-parse budget：checkout 后 `p.SetMemoryBudgetBytes(budgetFor(len(src)))`；`SetTimeoutMicros` 可固定 config；不要每次 SetParseWorkLimits（会关增量复用）。
- `TreeOps` 的 `impl` 是 `*treeImpl{tree *gotreesitter.Tree, lang *gotreesitter.Language, langID parse.Lang, src []byte}`；`raw` 是 `*gotreesitter.Node`。`Ops.Kind` 用 `raw.(*gotreesitter.Node).Type(ti.lang)`；`Ops.Span` 用 StartByte/EndByte；`Ops.Flags` 用 IsNamed/IsExtra/IsMissing/IsError/HasError；`Ops.Walk` 用 `ti.tree.TreeCursor()` + `GotoFirstChild/GotoNextSibling/GotoParent`（或 `gotreesitter.Walk` + 字段补齐）。
- `gotree` 的 panic recover 放在每个公开 Runtime 方法的入口（`defer func(){...}`），尤其 `Parse/Reparse/Query/Tags`；recover 时释放尚未交给调用方的 tree。
- **缓存/限流**：Adapter 不持有 Document 树；open-doc 树缓存放 `workspace`/`lsp` 层（LRU，按源码字节数 + 条目数双限，替换/关闭/evict 时 Release）。索引 pipeline 每个文件 `Parse → extract → tree.Close()`，不同时保留两棵树；需要旧树的增量只在 open-doc 路径做。
- **fresh fallback**：`Reparse` 内部先应用 edits（`old.Edit` 序列）→ `ParseIncrementalStrict`；若 `err` 或 `tree.RootNode().HasErrorOrMissing()` 或 `stopped`：释放增量树、fresh `ParseStrict(src)`；无论哪条路径都关闭旧树。注意：一旦调用了 `old.Edit`，旧树已变，不能失败后继续把旧树给调用方。

### 4.4 测试 / golden tree digest

**树摘要**（放 `internal/parse/digest.go` 或 `testutil`，不进生产二进制）：
- 确定性遍历**所有节点（含匿名）**，写 `Kind`, `Field`, `StartByte..EndByte`, `StartPoint/EndPoint`, flags（named/extra/missing/error/haserror），可附 depth；用 SHA-256/FNV-1a 得 hex。不要包含指针、symbol ID、时间、地址。
- golden 文件头写 `lang`、`Language.Version()`（15）、`GrammarBlobSHA256()`（C/C++ 常量）、fixture 名、digest；测试先断言 blob hash，再比 digest——grammar 升级时会给出明确“grammar 变了”而不是难懂的 diff。
- Query golden：每个 fixture 输出 `kind/pattern/capture name/span/text` 的规范列表（按 span 排序），过滤器/匹配器变化可直接对比。
- 片段清单（最小但覆盖缺口）：
  - C：空文件/纯注释；`#define` 对象/函数宏；`typedef struct/enum`（匿名+具名）；`struct S { int a; }` 与使用 `struct S x;`；函数指针变量/参数/typedef；原型 vs 定义；switch/for/if 局部声明；`#if/#ifdef/#elif/#else/#endif` 嵌套；嵌入式中断宏（`__IO`/`__STATIC_INLINE`/`__WEAK`/`__PACKED`，会产生 ERROR，用于验证 extract 容错/修复流程）；非 ASCII 注释/字符串。
  - C++：namespace/class/struct/union/enum；类内构造/析构/运算符/方法声明与 out-of-line 定义；`using`/typedef/alias；模板函数/模板调用/`ns::Widget`；成员访问 `p->draw`/`w.value`；构造初始化列表；raw string（external scanner）。
  - UTF-16：含 BMP 外字符（emoji）和 `é` 的源，断言 `ParseUTF16` 的 `UTF16Range`；普通 UTF-8 树断言 `UTF16Range` 返回 false。
- 增量测试：脚本化 `Parse → Edit + ParseIncremental → ...`（插入/删除/替换/多编辑/无 edit），每一步比较 golden digest 与 fresh parse digest；同时断言 `ReuseUnsupported==false`（用 `ParseIncrementalProfiled` 或内部测试）；已知增量/fresh 可能不同的极端输入单独列出，不混入普通 fixture。
- 停止/限制测试：用极小 timeout / 小 memory budget / 小 NodeLimit 触发 `ParseStoppedEarly`；验证 `Parse`/`Reparse` 返回 `ErrStopped` + 正确 reason，且不泄漏 tree；验证 `SetParseWorkLimits` 增量时确实 fallback fresh（记录为已知行为）。
- 生命周期测试：`Close` 幂等；`Node` 在树 Close 后返回零值/无效而不 panic；`Reparse` 消耗旧树后旧 Node 不可用；无 edit Reparse 返回同一树且不重复 Release。
- 并发测试：`go test -race` 下 N goroutine 并发 `Parse`/`Query`（共享 Adapter/Query，各自 pool parser/cursor）/`Tags`；断言 Query 并发安全。`Tagger` 不放入并发测试（或加锁）。
- 模糊测试：`FuzzParse` 任意字节 + 两个语言，带 MaxSourceBytes/Timeout；任何 panic 记为失败（adapter recover 后应返回 ErrInternal，但 fuzz 仍可断言不 crash）；`FuzzQuery` 对固定 query 跑随机源。
- 性能回归：`BenchmarkParseC/Cpp`、`BenchmarkExtract`、`BenchmarkQueryCalls`、`BenchmarkIncrementalSingleByte`，单独跑（不进单元测试）；断言关键 alloc 上限（如 Parse 每次 < 100 alloc、Query streaming 不随节点数线性分配 wrapper、TreeCursor Walk 0 alloc）。

---

## 5. 可复用代码模式（带文件路径）

### gotreesitter 自身

| 路径/符号 | 用途 |
|---|---|
| `docs/api-guide.md` | 权威用法：strict/limits、incremental、UTF-16、query `NextMatch`/`NextCapture`、TreeCursor、Highlight/Tags/Outline、overlay 生命周期。 |
| `cmd/gotreesitter/symbols.go` | `tags`/`outline`/`highlight` CLI 的最小正确用法：`NewTagger`/`NewOutliner`、`ResolveTagsQuery`、`defer tree.Release()`、`OutlineBound`。 |
| `parser_api.go`, `tree.go`, `query.go`, `highlight.go`, `load_language.go` | API 签名与并发/生命周期注释的来源（生成 facade，不要手改）。 |
| `grammars/c/c.go`, `grammars/cpp/cpp.go` | 独立 grammar 包、BlobSHA256、TagsQuery/HighlightQuery、build tag。 |
| `grammars/tags_query_infer.go` | 内置/推断 tags query 的种类与缺口、impossible-pattern 说明。 |
| `grammars/runtime/blob_source.go`, `grammars/embedded_grammars_gen.go` | 语言缓存/加载；聚合包与独立包差异。 |
| `docs/versioning.md`, `docs/v1-migration.md`, `CHANGELOG.md` | v1 兼容政策、API 破坏、upgrade notes。 |

### odvcencio-canopy @ 666be2a

| 路径/符号 | 可复用模式/注意 |
|---|---|
| `pkg/lang/treesitter/parser.go` | `fullParserPool` + `incrementalParserPool` (`sync.Pool` of `*Parser`)、`safeParseCall` recover、`extractTags` 按 capture name 配对、`singleEdit`/`pointAtOffset`（注意：`pointAtOffset` 每次扫描全文算行号，大文件应换预计算 line starts）、`treeLocks` 按树加锁（同一树并发 Edit 保护）。 |
| `pkg/lang/treesitter/tags.go` | C/C++ curated tags query（可借数据/思路，仍建议加 union/enum/宏/字段并按本报告补全）；`ResolveTagsQuery` 优先级（entry 覆盖 > curated > 推断）。 |
| `pkg/scope/build.go` | `sync.Map` 缓存 `*gotreesitter.Query`，key 用 `(langName, *Language)` 而非仅名字；`Query.Exec` + `NextMatch` 流式；按 `(name,startRow,startCol)` 去重。注意 `rules/*.scm` 只有 go/java/kotlin/python/rust/tsx/typescript，没有 C/C++。 |
| `pkg/index/watch_incremental.go` | 有界 tree LRU（`DefaultWatchStateMaxEntries=64`），替换/evict/Close 时 `Tree.Release()`；lwclangd 应改为按源码字节数限额（64 棵大树内存不可接受）。 |
| `pkg/facts/fact_program.go` | 说明 FactProgram 已从 gotreesitter 移到 canopy；lwclangd 不应引入 canopy 依赖，只借“编译 fact/query 程序 + 树遍历”思路。 |
| 版本注意 | `go.mod` 固定 `gotreesitter v1.0.0-rc.2.0.20261216030010-688b8b00754d`，早于 rc.3/rc.4；API 用法大体兼容，但不要复制其版本相关字段（如 `NewTree` 已 deprecated、`NextCapture` 顺序在 rc.3 改了）。 |

### lspbridge @ 248dd0a（gtslsp）

| 路径/符号 | 可复用模式/注意 |
|---|---|
| `gtslsp/gts/lang.go` | `Lang` 的 lazy 加载 + `sync.Mutex` 保护 parser/highlighter/tagger/outliner；`parse` 用 `ParseStrict`/`ParseIncrementalStrict`、timeout 10s、panic recover；`tagsQuery` 覆盖优先；`Features` 报告能力。局限：每语言单 parser + 全局锁，串行化同语言请求；lwclangd 应换 pool。 |
| `gtslsp/gts/queries/c/tags.scm`, `cpp/tags.scm` | body 约束的 `struct/class/enum/union` 定义、宏定义、C++ 方法/qualified call 的 seed query（本报告 2.4E 在此基础上扩展）。 |
| `gtslsp/gts/server.go` | `reparse`：按 `Change.Edits` 顺序 `old.Edit`，增量结果有 error/stopped 时重新 fresh parse；**其“旧树故意不 Release”注释基于 fork v0.52.1，与当前 gotreesitter 文档/实测相反，不要照搬**。 |
| `pkg/lspserver/docstore.go`, `pkg/lspserver/position.go` | 不可变 `Doc` 快照（Text + 行起点）、UTF-16↔byte `OffsetAt/PositionAt`、`Apply` 顺序应用 LSP changes 并计算 `Edit` 的 byte/point（含 `\r\n`/surrogate 处理）。可借到 `internal/text`/LSP overlay；注意 Point 是 byte column。 |
| `gtslsp/gts/features.go`, `tokens.go` | documentSymbol/selectionRange/semanticTokens 的 LSP 映射（名称匹配是 HEURISTIC；不适用语义层）。 |
| `pkg/lsp/...` | 纯 Go LSP 类型/帧/生命周期实现，lwclangd 已选 `go.lsp.dev/protocol`，只作参考。 |

---

## 6. API 不稳定 / 迁移注意事项（克隆 commit）

1. **本地 HEAD 不是 rc.4**：`84b2699` 在 `v1.0.0-rc.4`（2026-12-22）之后，`CHANGELOG.md` 的 `[Unreleased]` 已包含破坏性变更：移除 75 个 `Register<Name>Support`、`RegisterExternalLexStates`/`Lookup...`/`ReservedWordTable`、7 个手写 lexer 构造器、`QueryCapture.TextOverride`、`grammars.OutlineTier/OutlineCensus*`、13 个 scanner 可选方法等。**实施时按 D16 固定 rc.4 或等 final，不要依赖 HEAD 的 Unreleased API**。
2. **rc.4 → 本地 HEAD 的根包公开 API 差异（用 `go doc -all` 对比）**：仅 `QueryCapture.TextOverride` 字段被删除（Unreleased），其它根包导出签名相同；`grammars/c`、`grammars/cpp` 的导出签名完全相同；`grammars/runtime` 只是注释变化。因此基于 rc.4 写的 adapter 切到 HEAD 时，不要读 `TextOverride`（改用 `capture.Text(src)`）。
3. **v1.0.0-rc.4 已有关键升级点**：
   - `Node` 不可按值复制（含 atomic 指针；`go vet` 会查）；
   - 多栈迭代计数器字段从 `uint64` 改为 `int`（`IncrementalParseProfile` 等）；
   - `DescendantForByteRange/PointRange`（含 named/UTF16）空 range 语义改为与 C 一致，可能返回更大节点；定位用 `NodeAtByte/NamedNodeAtByte`；
   - `QueryCursor.NextCapture` 改为文档序（不再是 match 分组）；`NextMatch` 后才保持分组；`NextCapture` 后调用 `NextMatch` 会跳过已启动 match（与 C 不同）；
   - `grammars` 查找返回共享只读 `LangEntry`（修改需 copy + `Register`）；
   - `FactProgram`/`DeclarationRule`/`ExtractCalls`/`ExtractImports*` 等 syntax-fact 提取器从 gotreesitter 移到 `m31labs.dev/canopy/pkg/facts`（v1.0.0-rc.3 起）；gotreesitter 只保留 parse/query/highlight/tag/outline。
4. **v0.59 → v1.0 是 628 个导出声明的破坏性迁移**（`docs/v1-migration.md`）：双引擎路由、forest/GLR 追踪、旧 external scanner 接口全部移除；C/C++ 均走 `internal/ccore`。新项目无需兼容旧 API，但不要照抄老文章/示例中的 `ParseForestExperimental`、`SetGLR...` 等。
5. **lspbridge 使用的是 fork**：`gtslsp/go.mod` 用 `github.com/davidwalter0/gotreesitter v0.52.1-dw.3`（不是 upstream odvcencio 的 rc.4），且 `lspbridge` 根模块 Go 版本 `1.27`；其 `NextCapture`/`Release`/parser pool 行为可能不同。可借其 tags 数据和 docstore/position 逻辑，但所有 runtime 调用都要以 upstream rc.4 文档为准重写。尤其是 `server.go` 的“旧树不 Release”注释不要带入。
6. **canopy 固定的是 rc.2 前 pseudo-version**：`v1.0.0-rc.2.0.20261216030010-688b8b00754d`；它使用 `NewTree`（已 deprecated）、`ExecuteNode` 等仍存在的 API，但没有 rc.3/rc.4 的 `NextCapture` 顺序、`QueryCapture` 字段变化；同时 its `pkg/lang/treesitter/parser.go` 的 `ParseWithTree` 用 `NewTree(nil, src, lang)` 构造空树，rc.4 仍然能编译但未来 v2 可能移除。
7. **grammar/query 版本会随 patch 改变 CST**：`docs/versioning.md` 明确 grammar 表、bundled highlight/tags/injection query 可在 minor/patch 更新，可能改变节点类型、field、错误恢复形状。对策：go.mod 精确 pin + `go.sum`；测试断言 `Language.GrammarBlobSHA256()`（C/C++ 常量见 2.1）；golden digest 先报 hash 变化；需要更强可复现性时直接 embed 锁定 blob 通过 `LoadLanguage` 加载（C++ 需先注册 scanner support）。
8. **官方 cgo 回退也有版本坑**：`docs/IMPLEMENTATION_MAP.md` 已记录 `go-tree-sitter v0.25.0` GitHub tag/archive 不可用、`tree-sitter-c v0.24.2` go.mod 声明不存在的 `go-tree-sitter v0.24.1` 等；cgo 绑定 v0.25 的 `ParseCtx` 已 deprecated、计划 0.26 移除；回退组合必须单独测试并 pin（D17）。
9. **`ValidateQueryPatterns` 是默认关闭的**：`NewQuery` 不会拒绝所有结构不可能的 pattern（仓库自己还有 shipped query 被它标 dead）；不要因为 `NewQuery` 成功就假设 pattern 有效，golden 测试必须验证实际 match。
10. **`Node` 布局/API 是性能敏感区**：`TestNodeLayoutSizeBudget` 约束布局；rc.4 changelog 提到 `Node` 从 80B 降到 64B；不要用 unsafe 假设 Node 大小或复制，也不要依赖 `Symbol()`/`ParseState()` 等低层字段做业务逻辑（它们可能随 grammar/运行时变）。

---

## 7. Adopt / Borrow / Reference / Reject 汇总

| 项 | 结论 | 理由 |
|---|---|---|
| `github.com/odvcencio/gotreesitter` 作为默认解析运行时 | **Adopt** | 纯 Go、CGO_ENABLED=0、跨平台；C/C++ 已认证；解析/内存性能满足低内存目标（需限制并发/大小）。 |
| 独立 `grammars/c`、`grammars/cpp` 包（不 import 聚合 `grammars`） | **Adopt** | 避免 206 语言注册与推断 query 开销；C++ 表懒加载；blob 小（37KB/193KB）。 |
| `internal/parse` 值类型 Node + TreeOps / 统一 `*Tree.Close` | **Adopt（本报告推荐）** | 避免 per-node wrapper 分配；把 gotreesitter 类型完全挡在 `parse/gotree` 内。 |
| strict parse + 手动 stopped 检查（UTF-16） | **Adopt** | 防止 timeout/budget 静默空树；统一 ErrStopped。 |
| 组合 query + `Exec`/`NextMatch` 流式；`NextCapture` 仅单 capture | **Adopt** | 实测内存 1.2MB vs 3.2MB；兼顾零分配扫描。 |
| `structure.scm` + Go declarator 递归（而非全枚举 pattern） | **Adopt** | 处理任意嵌套 declarator/函数指针/多声明；query 稳定。 |
| curated tags query（body 约束 + 宏/字段/枚举）作为 `Tags`/Outliner 输入 | **Adopt** | 修掉 `struct T x;` 假定义；canopy/lspbridge 验证过方向。 |
| 每语言 `sync.Pool` of `*Parser`（不直接用 ParserPool 做 byte 增量） | **Adopt** | ParserPool 无 byte 增量；canopy 已验证模式；注意清 per-request 状态。 |
| 增量后旧树立即 Release；Reparse 消耗旧树 | **Adopt** | 当前文档/实测支持；避免 arena 双份持有。 |
| 增量结果带 error/stopped 时 fresh fallback | **Adopt** | lspbridge 实测 C grammar 错误恢复不 canonical；代码简单、代价可控。 |
| lspbridge `docstore`/`position` 的 UTF-16/顺序编辑处理 | **Adopt（思路/代码适配）** | 与 LSP 语义对齐；内部统一 UTF-8 bytes，仅用 text 做转换。 |
| canopy `watch_incremental` 的 LRU + Release | **Borrow** | 思路可借，容量策略要按字节/低内存改（64 棵大树不可取）。 |
| canopy `safeParseCall` recover、lockTree、query cache keyed by Language pointer | **Borrow** | 防御性和正确性模式；用 adapter 的 sync.Once/sync.Pool/每树独占所有权替代全局锁。 |
| canopy `pkg/lang/treesitter/tags.go` 的 C/C++ curated query | **Borrow** | 数据可借；补齐 union/enum/字段/宏/模板/body 约束。 |
| lspbridge `gtslsp/gts/queries/{c,cpp}/tags.scm` | **Borrow** | body 约束和宏定义；仍缺 enum/字段/析构/运算符/模板调用。 |
| lspbridge `gtslsp` 的 Lang/单 parser 设计 | **Reference** | 能力探测/懒加载可看；单 parser+全局锁不适合服务并发。 |
| 官方 `tree-sitter/go-tree-sitter` cgo 绑定 | **Reference / 回退（D17）** | API 需手动 Close、字符串 C 复制、Windows MinGW；仅作 gotreesitter 事故回退，接口相同。 |
| gotreesitter `Highlighter`/`Tagger`/`Outliner` 高层 API | **Reference** | Outliner 可并发、可做 outline；Tagger 非并发且有自己的 parser；lwclangd 自己用 Query 更可控。 |
| 内置 `tags.scm`/`locals.scm` | **Reject（直接用于语义）** | 缺项多、无 locals 引擎；仅作 seed。 |
| 把 `ParseUTF16` 作为默认路径 | **Reject** | 额外内存/转换；LSP 坐标用 `internal/text`；UTF-16 仅测试/特殊输入。 |
| 照搬 lspbridge“旧树不 Release” | **Reject** | 旧 fork 行为，与当前 gotreesitter 文档/实测矛盾。 |
| 在增量 parser 上设 `ParseWorkLimits` | **Reject** | 会禁用增量复用；改用 timeout + memory budget + 输入大小上限。 |

---

## 8. 参考文件索引（便于实现时跳转）

- gotreesitter API/行为：`repos/reference/gotreesitter/parser_api.go`、`tree.go`、`query.go`、`language.go`、`highlight.go`、`load_language.go`、`docs/api-guide.md`、`docs/build-tags.md`、`docs/versioning.md`、`docs/v1-migration.md`、`CHANGELOG.md`。
- C/C++ grammar：`repos/reference/gotreesitter/grammars/c/c.go`、`grammars/cpp/cpp.go`、`grammars/tags_query_infer.go`、`grammars/runtime/blob_source.go`、`grammars/runtime/support_cpp.go`。
- 高层算法参考：`docs/IMPLEMENTATION_MAP.md` §3.1/§5.1/§5.2（D16–D18、D29–D31、D39–D45）。
- canopy 可借模式：`pkg/lang/treesitter/{parser.go,tags.go}`、`pkg/scope/build.go`、`pkg/index/watch_incremental.go`。
- lspbridge 可借模式：`gtslsp/gts/{lang.go,server.go,queries.go}`、`gtslsp/gts/queries/{c,cpp}/tags.scm`、`pkg/lspserver/{docstore.go,position.go}`。
- 官方 cgo 绑定对照（本地 module cache）：`github.com/tree-sitter/go-tree-sitter@v0.25.0/{parser.go,tree.go,query.go,node.go}`。
