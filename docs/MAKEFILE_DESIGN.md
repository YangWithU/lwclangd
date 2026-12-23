# 二期设计：Makefile 构建配置解析器

> 状态：设计稿（2026-12-23）。仅设计，不含生产代码。
> 相关决策基线：D10（compile_commands 只提取 include/defines/std）、D35（include 解析）、D39/D40/D41（纯函数、不做 I/O）、D43（测试层级）、D49（构建系统探测放二期）、D52（大小写口径）、7.2 二期范围（嵌入式构建系统探测）。

## 0. 目标与非目标

**目标**：用户手写 Makefile 的工程，零配置（无 `.lwclangd.toml`、无 `compile_commands.json`）也能提取出 include roots / defines / std，进配置分层，让 include 解析与 `#if` 求值可用。

**非目标**：
- 不做 make 的完整求值器：不展开 recipe、不执行任何命令、不理解 target 依赖图。
- 不解析 automake/cmake 生成的 Makefile 之外的构建元语言。
- 不追求 100% 还原 `make V=1` 的真实编译命令；目标是"宁可多收 define、不可静默丢"的保守超集（与 D48/D62 的 Unknown 短路哲学一致）。

## 1. 包设计

### 1.1 位置与约束

新包 `internal/config/makefile`。遵守 D40/D41/D42：

- 纯函数，不碰 fs/DB/JSON-RPC/goroutine；读文件由调用方（workspace/app 边界）负责。
- 不做包级可变状态，无 `init()`。
- 输出的中间结构与 compile_commands 导入同形（见 1.3），保证两条导入路径下游一致。

### 1.2 公开 API 草案

```go
package makefile

// SourceTag marks where an extracted item came from, for diagnostics and
// for the config-merge provenance required by section 4.
type SourceTag struct {
    // MakefilePath is the slash-normalized path of the Makefile the item
    // was extracted from (the top-level file, not an included one).
    MakefilePath string
    // Line is the 1-based line number in MakefilePath.
    Line int
}

// Confidence grades how sure we are about an extracted item.
type Confidence int

const (
    ConfidenceHigh    Confidence = iota // direct -I/-D/-std= token, no ambiguity
    ConfidenceCondition                  // survived an unknown-condition "keep both" branch
    ConfidenceLow                        // inferred from a $(shell)/$(wildcard) neighborhood or fallback
)

// Caveat is a non-fatal reason the parse is incomplete.
type Caveat struct {
    MakefilePath string
    Line         int
    Kind         CaveatKind
    Detail       string
}

type CaveatKind int

const (
    CaveatShellExpr   CaveatKind = iota // $(shell ...) / $(wildcard ...) dropped
    CaveatUnknownCond                    // ifeq/ifneq could not be decided; both branches kept
    CaveatIncludeLimit                   // include recursion depth or cycle exceeded
    CaveatUnsupported                    // known-unsupported construct (define ... endif recipe etc.)
)

// ExtractedFlags is the shared intermediate shape produced by both the
// compile_commands importer and the Makefile importer.
type ExtractedFlags struct {
    Defines  []Define  // -DNAME[=VAL] values without the -D prefix, in order
    Includes []Include // resolved, anchored include roots
    Std      string    // last -std= value, or empty
}

type Define struct {
    Value      string     // "NAME=VAL" or "NAME"
    Source     SourceTag
    Confidence Confidence
}

type Include struct {
    Path       string     // resolved against the anchor directory, host separator
    IsSystem   bool       // -isystem instead of -I
    Source     SourceTag
    Confidence Confidence
}

// ParseOptions tunes recursion and size limits.
type ParseOptions struct {
    // MaxIncludeDepth bounds include config.mk recursion (default 3).
    MaxIncludeDepth int
    // MaxCondDepth bounds ifeq/ifdef nesting (default 32, mirroring D62's depth-32 rule).
    MaxCondDepth int
    // MaxExpandDepth bounds recursive variable expansion (default 32).
    MaxExpandDepth int
    // MaxFileSize bounds accepted Makefile text in bytes (default 1 MiB).
    MaxFileSize int
}

func DefaultParseOptions() ParseOptions

// Parse parses one Makefile's text. anchorDir is the directory containing
// the Makefile; relative include paths are resolved against it. read is a
// caller-supplied reader used for `include` lines (keyed by resolved slash
// path), honoring D40: this package never touches the filesystem itself.
// A nil read disables include recursion (the include line is recorded as a
// CaveatIncludeLimit... rather: as CaveatUnsupported detail "include without reader").
func Parse(text []byte, anchorDir string, read ReadFunc, opts ParseOptions) (*Result, error)

// ReadFunc returns the content of a resolved include target. Return an error
// to skip that include with a caveat instead of failing the whole parse.
type ReadFunc func(resolvedSlashPath string) ([]byte, error)

// Result is the immutable parse output.
type Result struct {
    Flags   ExtractedFlags
    Caveats []Caveat
    // StdFrom records where Std came from, empty when Std is empty.
    // Included reports which include files were successfully parsed (cycle/depth-safe).
    Included []string
}

// Std returns "" when no -std= was found (convenience for merge code).
// Note: The exported error return of Parse is reserved for structural
// failure only (e.g., text exceeding MaxFileSize). Per-line problems become
// caveats, never errors: a broken Makefile must degrade, not abort.
```

**设计取舍**：
- `read ReadFunc` 让包可递归处理 `include` 而不违反 D40；测试注入假 reader，workspace 层注入真实 fs。depth 3 + 环检测在包内实现（用 resolved path 的规范化 key 集合判环）。
- 不复用 `config.CompileFlags` 直接作为输出，因为 Makefile 提取每条要带 `Source/Confidence`（compile_commands 的条目天然高置信）。提供 `Result.Flags` → 可后续加一个纯函数映射到 `config.CompileFlags`（二期集成时决定放 `config` 还是调用方）。

## 2. 解析算法逐条规则

### 2.1 行分类（第一遍 sweep）

1. 剥离 BOM（UTF-8 `EF BB BF`）、`\r\n` → `\n`；续行 `\` 行尾连接下一行（连接后仍是一行，Source.Line 记首行）。
2. **tab 语义**：以 tab 开头的行视为 recipe 行，**跳过不解析**（recipe 是 shell 命令，`-I`/`-D` 出现在里面也不代表编译 flags——除非将来做 echo 分析，明确不做）。空行、纯注释行（`#` 开头，注意 tab+`#` 在 target 上下文仍是 recipe）跳过。
3. `define NAME ... endef` 多行块：整个块跳过，记一条 `CaveatUnsupported`（块内的 `-D` token 属于 shell 变量，不提取）。
4. 其余行：变量赋值行、条件行、`include` 行、其他（忽略）。

### 2.2 变量赋值

四种赋值符：`=`、`:=`、`::=`、`+=`、`?=`（GNU make 亦接受 `::=`/`:::=`，二期只认四种核心的，其余按 `=` 处理并记 caveat）。

- 语义：`=` 延迟展开（存原文）；`:=` 立即展开（赋值时展开右侧）；`+=` 追加（若此前未定义等价 `=`）；`?=` 仅在未定义时赋值。
- 本解析器统一处理为：**右侧文本立即按"当前可见的变量表"展开，存最终字符串**。延迟/立即的差别对提取 flags 无影响（我们不做 make 的两阶段求值），文档明确声明这是近似：极少数依赖延迟展开中间态的写法可能多收或漏收，通过置信度标签体现（`ConfidenceHigh` 仅当展开链全是字面量/简单引用）。
- **递归展开与环检测**：展开用 memo + in-progress 标记，深度上限 `MaxExpandDepth`（默认 32）。检测到环：该引用展开为空串，记一条 caveat（引用处行号 + 变量名）。例：
  ```make
  X = $(Y)
  Y = $(X)
  CFLAGS += -I$(X)/inc   # $(X) → ""，-I 后路径为 "/inc" → 丢弃该 token 并记 caveat
  ```
- `$(shell ...)`、`$(wildcard ...)`、`$(patsubst ...)` 等 **函数调用不执行**：整个 `$(...)` 引用以空串代入，并记 `CaveatShellExpr`。周边若无其他 token 则该赋值仍保留变量名（可能被后续引用），但展开结果是"部分为空"标记——引用到含未展开函数的变量的地方，结果标 `ConfidenceLow`。
- **实现细化（2026-12-23，随二期实现敲定）**：赋值右侧展开为 lossy（含被丢弃的函数调用/环/未定义引用）时，**该赋值的 include token 全部丢弃**（路径不可信，见上例 `-I$(X)/inc`），define/std token 保留并以 `ConfidenceLow` 收取（宁多勿丢）。每条 lossy 赋值记一条 `CaveatShellExpr`（Detail 为变量名）。提取的 defines/includes 去重（同值取首个，与 compile_commands 导入的 append-unique 一致）。`else ifeq (...)` 对未决分支重新三态求值；Unknown 分支的两个 body 都已收取时不再重复。`define`/`endef` 块在块首记一条 `CaveatUnsupported`（含 EOF 截断的未配对 define）。
- 变量名合法字符：`[A-Za-z0-9_.-]`；含 `$` 的名字（computed names）不支持，跳过 + caveat。
- `$(VAR)` 与 `${VAR}` 两种引用形式均支持，可混合嵌套（`${$(X)}` 二级引用按递归展开处理，深度计入 expand 深度）。
- 特殊变量（`CFLAGS`、`CXXFLAGS`、`CPPFLAGS`、`CC`、`CXX`、`TARGET_CFLAGS` 等）没有注册表——**我们不做变量名白名单**：任何变量展开后的文本都进 token 分类（2.4），分类器只认 `-I/-D/-std=` 形态。这样 `CUSTOM_FLAGS = -DFOO` 也能被收。风险是误收（如 `LDFLAGS = -L...` 会被 token 分类忽略，无害；`-D` 出现在链接变量里会被误收为 define——接受，宁多勿丢，置信度仍标 High，因为 token 形态正确）。

### 2.3 条件块

```
ifeq (a,b) / ifeq "a" "b" / ifneq ... / ifdef NAME / ifndef NAME
else / else ifeq (...) / endif
```

- **常量比较三态求值**：比较两侧先做变量展开；若结果两侧都是完全展开的常量（无 caveat 残留），求值为 True/False；任一侧含未定项（引用了 shell/wildcard/未定义变量/环），结果为 **Unknown**。
- `ifdef NAME`：NAME 在当前变量表中已定义（含空值）→ True；未定义 → False；NAME 本身需要展开才能确定 → Unknown。
- **Unknown 的降级**：两边的 body 都收（`CaveatUnknownCond` 一次 + 条目置信度降为 `ConfidenceCondition`）。即：真分支的 define 收，假分支的 define 也收。理由：宁可多收 define 不可静默丢（与 0 节哲学一致）。
- `else` / `else ifeq`：在 Unknown 时 `else ifeq` 的条件同样三态求值，仍未知的分支继续两边都收（可能最终三个分支全收——明确接受）。
- **嵌套深度**：上限 `MaxCondDepth`（默认 32，对齐 D62 的 depth-32）。超深的 `ifeq` 之后的行无条件全收（当作 Unknown 处理），记一条 caveat（只记一次，不每行记）。
- 条件块内可以有变量赋值与嵌套条件；条件块内出现 recipe 行同样跳过。

### 2.4 token 分类

对每个（展开后的）赋值右侧文本做空白分词（沿用 `splitCommand` 的引号规则太重——Makefile 里引号少见，简化为：空白 + 双引号包裹去引号即可），逐 token：

| token | 归类 | 说明 |
|---|---|---|
| `-D` / `-DNAME` / `-DNAME=VAL` | defines | 存 `NAME` / `NAME=VAL`（去 `-D` 前缀），`-D` 单独成 token 时取下一个 token |
| `-I` / `-IPATH` | includes（锚定） | 相对路径按 Makefile 所在目录（`anchorDir`）resolve 成绝对/规范化路径；`-I` 单独成 token 时取下一个 |
| `-isystem` / `-isystemPATH` | includes（IsSystem=true） | 同上锚定 |
| `-std=c99` 等（含 `--std=`） | std | 取最后一个；多个 Makefile/include 合并时也取最后 |
| `-U` | 忽略不报错（与 compile_commands 对齐，可不导出；一期先忽略） |
| 其余（`-Wall`、`-O2`、`-mcpu=...`、`-c` 等） | 忽略，不记 caveat（量太大） |
| 空展开产物、`$` 残片 | 忽略 |

**锚定规则**：`-I inc` 中 `inc` 为相对路径时，resolve 相对**该 Makefile 文件所在目录**（不是 workspace root），与 compile_commands 的 entry directory 锚定一致（D10）。`anchorDir` 由调用方传入。

### 2.5 `include config.mk` / `-include` / `sinclude`

- `include`、`-include`、`sinclude` 都支持；`-include`/`sinclude` 文件缺失只是静默跳过，`include` 缺失记 caveat，均不失败。
- 路径相对**当前 Makefile 所在目录** resolve（GNU make 语义：相对 cwd，但我们的 anchor 即调用方语义，声明近似即可）。
- 递归：通过 `ReadFunc` 读文本，递归调 `Parse` 内核；**深度上限 3**（`MaxIncludeDepth`），超出记 `CaveatIncludeLimit` 并停止下钻。**环检测**：用规范化 resolved path key 的集合，重复出现即环，停止 + caveat。
- include 文件里提取到的条目 `Source.MakefilePath` 记**顶层文件**、`Source.Line` 记 include 内的行号并在 caveat/Detail 说明文件——实现上 SourceTag 增加语义即可，具体字段形状在实现期敲定（本设计允许微调）。
- 通配 include（`include *.mk`）：不支持，记 caveat。

### 2.6 明确不支持项与降级行为

| 不支持项 | 降级行为 |
|---|---|
| target-specific variables（`foo: CFLAGS += ...`） | 整行跳过 + `CaveatUnsupported`。该文件提取结果若整体为空，则该文件回退 workspace 默认 + TOML，来源标注 `makefile:skipped` |
| 命令行 `make VAR=...` 传入的 override | 无法知道；`override` 关键字行照常解析（当作普通赋值），不特殊处理 |
| `$(shell ...)` / `$(wildcard ...)` / 任何函数求值 | 空串代入 + caveat，周边 token 置信度降级 |
| `define ... endef` | 跳过 + caveat |
| vpath / 模式规则 / 自动变量（`$@ $< $^`） | 自动变量展开为空串 + caveat；模式规则行跳过 |
| `export`/`unexport`/`override` 前缀 | 剥前缀后按普通赋值解析 |
| 多 Makefile 聚合（子目录 Makefile 不主动下钻） | 二期只解析 discovery 命中的**顶层** Makefile + 其 include 链；子目录 Makefile 不扫描（明确范围边界，未来可增强） |

**整体降级语义**：`Parse` 永不因内容错误返回 error（除超 `MaxFileSize`）。Result 含 caveats；调用方（workspace/app）在 caveats 数量异常或 flags 全空时，把该来源标为 `degraded`，配置分层中退回默认行为（见 4）。

## 3. 测试计划

### 3.1 表驱动纯单元测试（`makefile_test.go`，零 fs）

| 组 | 用例 |
|---|---|
| 赋值 | `=`/`:=`/`+=`/`?=` 各一；`?=` 二次不覆盖；`+=` 空格拼接；`override` 前缀剥离 |
| 展开 | 单级引用 `$(A)`/`${A}`；嵌套 `${$(X)}`；环检测 `X=$(Y) Y=$(X)`；自环 `X=$(X)Y`；展开深度超限；未定义变量→空串 |
| 函数 | `$(shell gcc -dumpmachine)` 丢弃 + caveat；`$(wildcard inc/*)` 丢弃 + caveat；丢弃后相邻 token 的置信度 |
| 条件 | `ifeq (a,a)` 真/假；`ifeq` 两侧含未定引用→Unknown 双收；`ifneq`；`ifdef/ifndef` 真/假/Unknown；`else`；`else ifeq` 三分支全 Unknown；嵌套 2/32/33 层；嵌套 Unknown 内赋值双收 |
| token | `-DFoo`、`-DFoo=1`、`-D Foo=1`（分 token）、`-I inc`、`-Iinc`、`-isystem inc`、`-std=c11`、`-std=gnu99` 后者覆盖前者、`-Wall/-O2` 忽略、`-L` 忽略 |
| 锚定 | 相对 include 以 anchorDir resolve；`..` 归一化；绝对路径原样 |
| include | 单层 include；深度 4 截断；A→B→A 环；`-include` 缺文件；reader 返回 error |
| 行法 | tab 开头 recipe 跳过（tab 后是 `-D` 也不收）；tab+注释；`\` 续行；空文件；仅 BOM；CRLF；无尾换行 |
| 恶意/退化 | 循环展开（性能：有限时间）、`$(($($(...` 深嵌套、超长行（1 MB 单行）、二进制垃圾字节、BOM+`\r` 混合、`define/endef` 不配对（EOF 截断） |
| 目标行 | `foo: bar` 跳过；`foo: CFLAGS += -DX` 跳过 + caveat；`.PHONY:` 忽略 |

### 3.2 golden 测试

`testdata/golden/<case>/`：`Makefile` 输入 + `expected.json`（ExtractedFlags + caveats 的规范化序列化，路径统一 slash、confidence 用字符串）。用例设计 5 个：
1. `simple`：直接 `CFLAGS = -Iinc -DFOO`。
2. `conditional-sdk`：`ifeq ($(CHIP),stm32f4)` 双分支 defines。
3. `included-config`：顶层 + config.mk + depth 环。
4. `kbuild-lite`：模仿内核风格（`obj-y`、target-specific、`$(shell uname)`），验证大面积 caveat 下仍提取出 `-I`。
5. `degenerate`：空文件/全 recipe/BOM/CRLF。

golden 与 compile_commands 导入的一个共享 sample 输出同结构（契约对照：两条导入路径中间结构一致，D10）。

### 3.3 property / fuzz

- `FuzzParse`：`f.Add` 种子含上述所有输入；属性——(a) 不 panic；(b) 有限时间（fuzz 框架超时即覆盖）；(c) `len(result.Included) <= MaxIncludeDepth`；(d) 任意输入下 error 只有 `MaxFileSize` 一种。
- 随机 token 语料：`-D`、`-I`、`-std=`、`$(...)`、`ifeq`、tab、`\` 组合生成器（Go 侧非 fuzz 的快速属性测试，跑 10k 组合）。

## 4. 集成点

### 4.1 workspace 发现（discovery 层）

- `internal/workspace/discovery.go` 的 walk 中，每个 workspace root 目录（及 walk 到的目录）命中 `Makefile` / `makefile` / `GNUmakefile`（GNU make 的真实查找顺序）即记为候选。**只取 root 目录下命中的第一个**（GNU make 同目录三名的优先序）作为该 root 的构建配置文件；不进入子目录下钻（见 2.6）。
- 发现后：调用方读文本（fs 在 workspace 层）、构造 `ReadFunc`（resolve 相对 include 路径、限制在 workspace root 内防止越界读取——路径必须仍在 root 下，否则跳过 + caveat）、调 `makefile.Parse`。
- Makefile 文件本身要进 watcher 监听（`fsnotify` 目录已在 watch 集合里即可，文件变更触发配置重载，复用 compile_commands 的 Stamp/NeedsReload 模式——mtime+size Stamp 同构）。

### 4.2 配置分层与优先级

**建议：`compile_commands.json` > Makefile > TOML `[root].includes/defines` > 默认。**

逐项理由：

1. **compile_commands 最高**：它是编译器真实视角（per-file），D10 已定；Makefile 是静态近似。两者并存时以真实为准。
2. **Makefile 高于 TOML**：TOML 是用户显式手写……这里要辨析：显式手写通常应最高，但 Makefile 的提取结果与 TOML 的 `[root].includes/defines` 语义不同——TOML 是"额外追加的 roots/宏"，Makefile 是"工程构建事实"。用户显式写了 TOML 说明他对构建有额外修正意图（例如 Makefile 里有条件分支他只想要某一个）。**采纳的规则**：TOML 显式条目 **追加（append）** 在 Makefile 结果之后而不是覆盖——include roots 是集合语义，追加更安全；defines 同为集合，追加去重；`std` 是单值，**TOML 未来若支持 std 字段则覆盖 Makefile 的 std**（当前 TOML 无 std 字段，无冲突）。即：集合类 append、单值类"越显式越优先"。
3. 都没有时回退 workspace 默认 + D50 的 `include_roots_above` 探测。

**落地形态**：`config.Config` 增加 `Makefile *makefile.Result`（或合并后的 CompileFlags 形态），merge 逻辑放 `config` 包（新纯函数 `WithMakefile(cfg, res)`，镜像 `WithCompileCommands`）：提取的 includes/defines append 进第一个 workspace root，带 `Source/Confidence` 的原始 Result 挂在 Config 上供诊断（hover/diagnostics 未做，但 LSP log 边界可打 caveat 摘要，D42 允许边界日志）。

**per-file 覆盖**：一期 Makefile 提取是 root 级（不区分 target），不提供 per-file 覆盖；compile_commands 的 ByFile 优先级天然高于它（存在即用 cc 的 Lookup）。

### 4.3 查询顺序（最终）

```
compile_commands.Lookup(path)   → 命中即用
否则 root 级合并 flags（TOML + Makefile append 结果）
否则默认 + include_roots_above 探测（D50）
```

## 5. 风险与验收

### 5.1 已知无法覆盖的场景

- `$(shell ...)` 生成的 include 路径（如 `gcc -print-file-name=include`）：系统性丢失，caveat 提示用户改用 TOML 补。
- `make CONFIG_FOO=y` 命令行切换的变体：全分支 defines 双收，可能多出互斥宏（后果：`#if` 多 resolve 几个分支，导航无害）。
- 递归 make（顶层 Makefile `$(MAKE) -C subdir`）：不跟随，子目录 flags 缺失。
- 自动生成的 Makefile（cmake/automake 产物）里用户不该手改的部分：能解析但可能收进 build 目录路径（`-Ibuild/...`）——可接受，但 discovery 排除 `build` 目录时 Makefile 发现不受影响（顶层 Makefile 通常在 root）。
- Windows 路径 Makefile（`C:\...` 反斜杠）：resolve 时按 host 分隔符处理（与 config 包 `resolveSlash` 一致），但 Makefile 内 `\` 转义/续行与 Windows 路径撞车的写法可能解析错。

### 5.2 验收标准

1. **单测**：3.1/3.2/3.3 全绿，`-race` 干净，fuzz 30 分钟无 crash（CI 跑短种子集）。
2. **真实工程 3 个**（人工核对 defines/includes 提取正确率）：
   - 一个 Linux 内核风格（kbuild-lite）或 RT-Thread；
   - 一个 STM32 Cube HAL 工程（典型 `Makefile` + `config.mk` + `ifeq` 芯片选择）；
   - 一个 ESP-IDF 之外的传统 avr/freebsd-arm 类手写 Makefile（如 libopencm3 示例）。
   - 核对方法：`make V=1` 抓真实命令行，对比提取结果——defines 召回率 ≥ 90%（缺失项逐条归类为已知不支持场景）、includes 召回率 ≥ 80%、误收 defines 不引起 `#if` 关键分支错判（抽 10 个文件人工核对 hover/条件求值合理）。
3. **零配置冒烟**：上述 3 个工程无 `.lwclangd.toml` 无 `compile_commands.json` 启动，头文件 include 解析 resolve 率不低于只用默认探测时的 +30%（相对提升），无崩溃。
4. **降级验证**：故意构造含 target-specific variables / 超大文件的工程，服务照常启动，caveat 出现在日志边界，flags 回退默认。
