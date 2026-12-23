# T5：lwclangd C/C++ 语义测试用例清单（一期范围）

- 基线：`docs/IMPLEMENTATION_MAP.md` §5（语义层设计）、§7.1（一期范围）；`docs/TEST_STRATEGY.md` §5.1、§6、§7。
- 证据范围（均为只读查阅，未修改上游仓库）：
  - `cpp_ls` @ `7b95635ae8c07dec6eae73b1e7baf476242ddc1a`
  - `norn` @ `d10faa920fcdbaf5ae71035bf9979b039b0e40d8`
  - `Loom` @ `163d935ae620eeab447d94b0de7d841e2ab33453`
  - `techne` @ `c1d734dc495a0bb76ec5af6a6a28f9e3e8610ffa`
  - `si-lite` @ `9d38d59040e484f51b925bc467d4213a4d99276b`
  - `cinsight` @ `72c40c9d01ff5f3845df9f2ab5176baad5e7b607`
  - `odvcencio-canopy` @ `666be2a20be17f7c9d1a0dfec20d5abfe0d0a610`
- 用例只描述输入与断言，不复制上游测试代码；表内代码均为短片段或文字化场景。
- 模块名对应 `internal/*`；测试层对应 `TEST_STRATEGY.md` §1.3/§4：表驱动/单元、golden、契约、组件、端到端。

## 0. 结论摘要

- 一期语义用例最值钱的三组来源：
  1. Norn `cond.rs` / `mask.rs`：`#if` 三态求值、短路径求值、宏值递归、未知/未定义区分、等长 blank 与 guard 顺序，几乎可逐条转成 `analysis`/`extract` 表驱动。
  2. cinsight `scan-members/scan-globals/scan-conditions/include-resolve`：声明符叶子名、匿名聚合、typedef 别名父级、include guard 严格性、include 解析优先级，直接覆盖 C 事实抽取。
  3. cpp_ls `c_declarators/scopes/types/semantic/header_context/library_config/inactive_regions/outline` 与 handshake hover/inactive：给出了期望断言的精确形状（参数列表、局部归属、类型拼写、guard 区间、header context、outline 嵌套、hover 文案）。
- 已确认的设计修正（主代理已同步 `docs/IMPLEMENTATION_MAP.md` D33/§5.4/§5.5 与 `docs/TEST_STRATEGY.md`）：`static` 可见范围是“定义文件 + 传递 include 闭包”，不是仅定义文件；否则头文件 `static inline` 与被 include 的 `.c` 会导航失败。详见 §5.1 与 T5-Q05a~Q05e。
- 需要明确一期的“不做”边界：宏展开（`##`/`#`/`__VA_OPT__`/`__LINE__`/`#line`）、按实参选重载、模板替换/CTAD/ranges、模块与 `import`、clang AST/simplecpp 回退。这些在 cpp_ls/Loom 都有大量测试，但不应进入一期测试目标。
- 一期空结果不能表述为“不存在”：需要 Coverage/Completeness 与 caveat（未索引完、parse error、guard Unknown/Inactive、库 `headers_only`）。

---

## 1. 证据索引

| 主题 | 仓库/commit | 文件或符号 | 用途 |
|---|---|---|---|
| 声明符 | cpp_ls `7b95635` | `crates/cpp_code_analysis/tests/suite/c_declarators.rs`：`a_parenthesised_declarator_keeps_its_parameters`、`a_parenthesised_declarators_parameters_are_locals`、`a_typedef_of_a_pointer_is_followed_for_a_member`、`a_member_of_an_elaborated_cast_is_found` | 括号声明符、函数指针变量、参数局部性、typedef 指针链、elaborated cast |
| 作用域 | cpp_ls `7b95635` | `.../suite/scopes.rs`：`a_class_declares_its_name_outside_itself`、`a_class_with_a_destructor_in_its_body_keeps_its_own_name`、`a_function_binds_its_parameters_in_its_own_scope`、`a_call_statement_declares_nothing`、`a_loop_opens_a_scope_for_its_init_declaration`、`a_typedef_declares_every_name_it_lists`、`a_using_declaration_is_told_apart_from_an_alias` | 作用域树与绑定种类 |
| 类型 | cpp_ls `7b95635` | `.../suite/types.rs`：`an_auto_declaration_takes_the_type_of_its_initializer`、`a_forwarding_reference_collapses`、`auto_reference_on_a_reference_returns_one_reference`、`a_pointer_declaration_needs_a_pointer_initializer`、`a_deduction_cycle_answers_unknown_instead_of_overflowing_the_stack`、`a_name_declared_twice_with_one_type_still_has_that_type`、`a_member_of_an_unnamed_union_has_a_type_and_its_members_are_reachable` | auto、引用折叠、环、重声明、匿名联合 |
| 语义分类 | cpp_ls `7b95635` | `.../suite/semantic.rs`：`the_provenance_says_which_layer_answered`、`a_macro_defined_and_undefed_in_a_header_does_not_colour_a_member_of_the_same_name`、`a_macro_in_an_untaken_branch_is_still_a_macro` | provenance、宏名分类 |
| 条件/宏 | cpp_ls `7b95635` | `.../suite/conditional_environment.rs`、`conditional_definitions.rs`、`nested_conditional.rs`、`inactive_regions.rs`、`macros.rs`、`macro_expansion.rs`、`macro_arguments.rs`、`keyword_macro.rs`、`undef_of_an_included_macro.rs` | 条件时间线、未知分支、宏事实、inactive span |
| header/库 | cpp_ls `7b95635` | `.../suite/header_context.rs`、`library_config.rs` | header context 顺序、库 `headers_only` |
| 定义 | cpp_ls `7b95635` | `.../suite/definition.rs`、`out_of_class_members.rs` | 成员定义位置、类外定义作用域 |
| outline | cpp_ls `7b95635` | `.../suite/outline.rs`：`namespaces_and_classes_nest_in_source_order`、`a_branch_nobody_takes_is_still_in_the_outline`、`a_name_the_file_does_not_write_is_not_in_the_outline`、`locals_are_not_in_the_outline` | documentSymbol |
| LSP hover | cpp_ls `7b95635` | `crates/cpp_ls/tests/suite/handshake/hover.rs`、`inactive.rs` | 宏 hover、inactive caveat、成员/声明 hover |
| 本地高亮 | cpp_ls `7b95635` | `crates/cpp_ls/src/handlers/document_highlight/mod.rs`（声明=Write、使用=Read） | highlight 语义 |
| 条件求值/宏 | norn `d10faa9` | `crates/si-core/src/cond.rs::a_condition_is_worked_out_as_c99_has_it`、`conditions_hold_fail_or_are_not_known`、`a_macro_whose_value_is_an_expression_is_read_as_an_if_would` | C99 `#if` 表驱动 |
| 宏屏蔽 | norn `d10faa9` | `crates/si-core/src/mask.rs::branches_the_build_does_not_compile_are_passed_over`、`blanking_keeps_offsets_and_reports_references`、`a_guard_within_guards_is_one_and_a_default_is_not`、`includes_are_collected` | guard/blank/宏分类 |
| 链接/可见性 | norn `d10faa9` | `crates/si-core/src/link.rs::a_static_function_is_visible_to_a_file_that_includes_it`、`members_of_the_same_name_in_different_structs_are_told_apart`、`an_include_is_looked_up_first_from_a_folder_the_includer_is_in` | static、同名成员、include 顺序 |
| 局部 | norn `d10faa9` | `crates/si-core/src/session.rs::parameters_and_local_variables_are_kept_with_their_uses` | 局部作用域、同名不同函数 |
| 成员扫描 | cinsight `72c40c9` | `test/scan-members.test.ts`、`test/scan-globals.test.ts`、`test/scan-enums.test.ts` | 成员/全局/枚举声明抽取 |
| 条件扫描 | cinsight `72c40c9` | `test/scan-conditions.test.ts` | guard 严格性与条件栈 |
| include | cinsight `72c40c9` | `test/include-resolve.test.ts` | include 候选顺序与拒绝规则 |
| 声明/作用域 | Loom `163d935` | `src/internal/extract/cfamily_test.go`：`TestCppExtract_Defs`、`TestCppExtract_Fields`、`TestCppExtract_Signature`、`TestCExtract_Defs` | 类/字段/方法/类外定义签名 |
| 类型推导 | si-lite `9d38d59` | `src/core/core-test.ts` 的 `RES_SRC` 解析断言、测试夹具 `test/fixture/src/shadow.c` | 成员链、cast、调用返回、遮蔽 |
| 作用域 | canopy `666be2a` | `internal/scope/scope_multilang_test.go::TestBuild_CPPLexicalScope`、`TestBuild_CPPControlBindingsDoNotLeak` | 词法可见绑定、控制流绑定不泄漏 |
| C query | techne `c1d734d` | `techne-lang-c/queries/extends.scm` | struct/union/enum body 才定义、字段/参数/宏模式 |

---

## 2. 语义测试用例（按主题）

> 每条列：ID、输入片段/场景、测试目标、期望断言、lwclangd 模块/测试层。

### 2.1 声明符、声明与事实抽取

| ID | 输入片段/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-D01 | `void (foo)(int a, char *b); void (*bar)(int a); void plain(int a, char *b);` | 括号声明符 vs 函数指针变量 | `foo`、`plain` 为函数且参数列表 `(int a, char *b)`；`bar` 为变量、类型为 `Pointer(Function(...))`，不把 `(int a)` 当自身参数表 | extract / 表驱动 |
| T5-D02 | 同 T5-D01 的 `foo`，在参数字名处查询 | 参数归属函数作用域 | 解析到 `a` 时 `Local=true`，scope 为 foo，不是文件作用域 | extract + analysis / 表驱动 |
| T5-D03 | `struct sk_buff { int len, *data; unsigned char head[16]; unsigned int flags:3; int (*cb)(void *); };` | 多声明符、位域、函数指针字段 | 成员名恰为 `len,data,head,flags,cb`，parent 为 `sk_buff`，无类型名泄漏 | extract / 表驱动 |
| T5-D04 | `typedef struct { int x,*y; char name[8]; } point_t;`；`typedef struct { int a; } a_t,*b_t;`；`typedef union { int i; float f; } value_t;` | 匿名聚合借 typedef 别名做父名 | 成员 parent 为 `point_t`/`a_t`（首个别名）/`value_t`；多声明符与指针成员都保留 | extract / 表驱动 |
| T5-D05 | `struct outer { union { int x; int y; } u; };`；`struct outer { struct foo { int y; } bar; };` | 内联匿名/命名聚合成员不泄漏 | 仅 `u`/`bar` 归 `outer`，内层 `x/y` 不成为外层成员 | extract / 表驱动 |
| T5-D06 | `struct { int x; } var;`（无 typedef 别名） | 无别名匿名聚合的处理 | 不产出成员（或按决策进匿名 record，见 §5）；至少不把 `x` 挂到假父名 | extract / 表驱动 |
| T5-D07 | `struct opaque; struct opaque *ptr; void f(void){ struct inner { int x; }; }` | tag 使用、前向声明、函数体内类型不是成员/全局 | 不产出 struct 成员；不把 `opaque` 当新定义；函数内 `inner/x` 不进入文件成员表 | extract / 表驱动 |
| T5-D08 | `struct __attribute__((packed)) packed_s { struct list_head node; int value __attribute__((unused)); };`；字段尾缀 `int len __read_mostly; char *buf __packed; unsigned long mask __aligned(8); int __pad;` | 属性/尾缀宏不夺走声明名 | 成员名为 `node,value`；尾缀例为 `len,buf,mask,__pad` | extract / 表驱动 |
| T5-D09 | `static int counter; extern const char *g_name; unsigned char table[16]={0}; int a,b; static void helper(int local){int inner;} typedef struct{int x;} point_t;` | 文件级变量与函数局部/参数/typedef 的区分 | 全局变量恰为 `counter,g_name,table,a,b`；`local,inner` 不出现；`point_t` 为 typedef | extract / 表驱动 |
| T5-D10 | `void (*fp)(void)=baz; static const char *names[]={"a","b"}; int value __attribute__((unused)); static int x=foo(1); int (*handlers[4])(void);` | 函数指针、数组、初始化器保留声明名 | 全局名为 `fp,names,value,x,handlers` | extract / 表驱动 |
| T5-D11 | `struct point origin; struct opaque; struct opaque *handle; enum color current;` | 聚合类型使用 vs 前向声明 | 变量为 `origin,handle,current`；单独 `struct opaque;` 不是变量 | extract / 表驱动 |
| T5-D12 | `int a=1,b=2; static const int x=1,y=2,*z; int t[]={1,2,3},u=4; int p=f(1,2),q=3; int f(int a,int b);`；`int a, f(void);`；`int (*fp)(void), x;` | 多声明符逐一抽取、函数声明符跳过 | 首例 11 个变量全部出现、`f` 不算变量；第二例仅 `a`；第三例 `fp,x` | extract / 表驱动 |
| T5-D13 | `struct point *make(void){...} typedef int foo_t;`（以及 union/enum 返回变体） | 结构体返回函数后的 typedef 不被误解为变量 | 无变量 `foo_t`；`make` 为函数、`foo_t` 为 typedef | extract / 表驱动 |
| T5-D14 | `typedef WCHAR *PWCHAR, *LPWCH, *PWCH;`；`using Alias = int;`；`using ns::f;`；`using namespace std;`；`int ns::x;`；`friend class X;`；`static_assert(...)` | typedef 全名、using 别名/声明/指令、无绑定声明 | 三个 typedef 全绑定；`Alias` 为 Alias、`f` 为 UsingDeclaration、`std` 为 UsingDirective；限定声明/friend/static_assert 不产生本作用域绑定 | extract / 表驱动 |
| T5-D15 | 类 `Engine { int power; void start(int rpm); };` + `int Engine::start(int rpm){...}` + `Engine New(){...}` | 类外定义签名与接收者 | `Engine` Type；`power` Field 且 recv=Engine；`start` Method 且 recv=Engine、签名含 `int Engine::start(int rpm)`；`New` Function | extract / golden |
| T5-D16 | `void (*signal_like(int sig))(int);`；`int (*fp)(int);` | 返回函数指针的函数 vs 函数指针变量 | `signal_like` 为函数，返回 `Pointer(Function(int(int)))`（结构化，不丢函数层）；`fp` 为变量 `Pointer(Function(int(int)))` | extract / 表驱动 |
| T5-D17 | `typedef struct { int x; } T; struct T { int y; };` | C 的 ordinary/tag 独立命名空间 | 产出两个实体：typedef `T`（成员 x）与 tag `T`（成员 y）；`T v` 走 typedef，`struct T t` 走 tag | extract + analysis / 表驱动（设计推导） |
| T5-D18 | `__IO uint32_t CCR;`；`typedef enum __attribute__((packed)) { A } E;`；`typeof(*p)`；`void __irq f(int x){}`（C51） | 厂商宏/属性的同长度 blank 与恢复 | 偏移不变；`CCR` 类型为 `uint32_t`（宏已分类）；枚举常量 `A` 保留；`typeof(*p)` 标 `TUnknown(typeof-expr)`；`f` 名字/参数可恢复、返回类型 Unknown | parse + extract / golden |

### 2.2 作用域与名字解析

| ID | 输入片段/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-S01 | 空文件 | 文件作用域恒存在 | 作用域树恰有一个 File 根 | extract / 表驱动 |
| T5-S02 | `struct Widget { ~Widget(); int size; };`；`struct Outer { struct Inner { int x; }; };`；`class Widget { int value_; void size(); };`；`enum Color { RED, GREEN };`；匿名 enum 带初始化器 | 类名声明在外部、析构/operator 不污染类名、枚举成员归属 | `Widget` 绑在 File，`~Widget`/`size` 在 Class 内；嵌套类两层；枚举常量在枚举作用域，tag 名不在 File（若 C 独立 namespace）；匿名 enum 不以初始化器命名 | extract / 表驱动 |
| T5-S03 | `int add(int a,int b){int sum=a+b;return sum;}`；`void f(int a,double b);` | 参数在函数作用域且只绑定一次；无函数体也绑定 | File 仅 `add`/`f`；参数 `a,b` 与局部 `sum` 在 Function 内；每个参数一条绑定 | extract / 表驱动 |
| T5-S04 | `void f(){ for(int i=0;i<3;++i){int body;} }`；`for(auto x:items){}`；`for(auto [k,v]:map){}`；`if(c){int x;} else {int x;}`；`switch(n){case 1:{int a;} case 2:{int b;}}`；`goto L; L: return;` | for/range-for/结构化绑定/分支/switch/label 作用域 | `i` 在循环作用域、`body` 在内层块；`x` 仅在循环/分支内；两个分支的 `x` 是不同绑定；switch 一个外层 scope；label 绑定为 Label | extract / 表驱动 |
| T5-S05 | `use(x);`、`f();`、`Widget w(1);`、`int x(1);` | 调用语句不声明变量；直接初始化声明变量 | 前两者不产生绑定；后两者产生 `w`/`x`（按实际 grammar 解析，歧义时宁可不声明） | extract / 表驱动 |
| T5-S06 | `void f(){ { int inner; } }`；匿名 namespace；`struct { int x; } var;` | 匿名块/匿名 namespace/匿名类命名 | 块嵌套一层；匿名 namespace 透明且不绑定名字；匿名类以变量名 `var` 命名（按 cpp_ls 行为，若采纳） | extract / 表驱动 |
| T5-S07 | `int run(int limit){ int count=limit; auto [l,r]=pair; for(const auto& item:items){int size=item.size();} if(auto value=lookup()){return value;} return count; }` | 按源码位置收集可见绑定 | 查询点在函数内时可见 `limit,count,l,r,item,size,value`（按位置）；循环外不可见 `item,size`，if 后不可见 `value`；查询点之前的声明可见、之后不可见（canopy 的 `future` 断言） | analysis / 表驱动 |
| T5-S08 | `struct Widget { int size; }; int Widget::area(){ return size; }`；类外定义里写 `gadget_size`（属于 Gadget） | 类外定义的无限定名属于定义类 | `size` 解析为 `Widget::size`；`gadget_size` 不应解析到 `Gadget`，返回 Unknown/No | analysis / 表驱动 |
| T5-S09 | `shadow.c`：参数 `g_counter`、局部 `x`、`struct other { int x; int g_counter; }` 的成员；同文件全局 `g_counter`、`vec2::x` | 同名遮蔽与成员/全局分离 | 参数/局部/成员均不解析为全局 `g_counter` 或 `vec2::x`；`c = 5` 处（函数外/无局部）解析到全局 `int c`，`c += p->c` 处解析到局部 `float c` | analysis / 表驱动 |
| T5-S10 | `struct reader{int (*run)(int);}; struct writer{int (*run)(int);};`；访问 `p->run`、`w.run`、`((struct writer*)p)->run`、`b->rd->run`、`b->wr->run` | 同名成员按接收者类型区分 | 每个访问只命中对应 record 的 `run`；通过别名 `writer_t` 也命中 writer；接收者未知时不跨类型乱配 | analysis / 表驱动 |
| T5-S11 | 两个函数都含 `int count` 参数/局部；函数内使用全局 `total` | 局部不进全局索引、同名不同函数是不同局部 | 两个 `count` 是两个 Local；`total` 不在 locals；局部使用列表只含本函数内位置 | extract / 表驱动 |
| T5-S12 | `int scale(int factor){ return factor*LIMIT; }` + `#define LIMIT 8`；头文件类成员 `w.size` | provenance 分层 | `scale`=DeclaredHere；`factor` 自身+使用=DeclaredHere/Held；`size`/`Widget`=Found；`LIMIT`=Macro；`int/return/struct` 不作为名字分类 | analysis / 表驱动 |
| T5-S13 | 全局 `int a;` 与函数内 `int a = a + 1;`；`int x, y = x;` | 局部声明可见性按声明结束位置 | 初始化器里的 `a` 解析到全局（或 Unknown），不是正在声明的局部；`y` 的初始化器可解析到已完成的 `x` | analysis / 表驱动（设计推导，修复 si-lite 缺陷） |
| T5-S14 | `struct foo { int x; }; int foo;`；`struct foo v;` vs `foo v;` | C ordinary/tag 分离 | 变量 `foo` 与 tag `foo` 并存；`foo v;` 按 ordinary 找类型（无 typedef 时 Unknown），`struct foo v;` 按 tag 命中 | extract + analysis / 表驱动 |
| T5-S15 | `struct S { void f(); int x; }; void S::f(){ x = 1; }` | record/file 作用域顺序不敏感 | 类外定义中 `x` 解析到 `S::x`（即使成员声明在 f 之后） | analysis / 表驱动 |
| T5-S16 | `void f(int a, double b);` 与调用处 `f`；`extern int g;` 与别处 `int g=1;` | 原型可跳定义、extern 声明匹配定义 | `f` 的调用候选/定义选择去重；`extern g` 与定义合并为同实体，类型一致 | analysis / 表驱动 |

### 2.3 类型推导与成员访问

| ID | 输入片段/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-T01 | `int count(); auto n=count();`；`struct Widget{int size;}; auto w=Widget{};`；`int base=1; const auto& r=base;`；`auto p=&base;`；`auto many=new int[10];`；`auto boxed=new Box<int>();` | auto 从初始化器推导并保留写出的修饰 | 依次为 `int`、`Widget`、`const int&`、`int*`、`int*`、`Box<int>*`（模板实参保留拼写） | analysis / 表驱动 |
| T5-T02 | `auto first=count(); auto second=first; const auto& third=second;` | auto 链式推导与深度上限 | `first/second=int`，`third=const int&`；超过深度上限返回 `TUnknown(depth_exceeded)` | analysis / 表驱动 |
| T5-T03 | `auto* wrong=base;`（base 非指针）；`auto&& bound=42;`；`int base=1; auto&& bound=base;`；`Widget& the_widget(); auto& widget=the_widget();` | 非法/易猜的 auto 形态 | `auto*` 非指针→Unknown；一期 `auto&&`→`TUnknown(unsupported_expr)`（见未决 2）；`auto&` 接引用返回→`Widget&`（只一层引用） | analysis / 表驱动 |
| T5-T04 | `auto x=x;`；`auto n;`；头文件 `auto measured=count();`，源文件用 `measured` | 自引用/无初始化器/跨文件 auto | 均返回 Unknown（self-ref/depth 或 no_initializer；跨文件 `auto` 不能当类型词），不返回字面量 `auto` | analysis / 表驱动 |
| T5-T05 | `const Widget* w = nullptr;` | 声明类型优先、限定符保留 | 类型拼写 `const Widget*`，不丢 `const`；指针/限定符/数组层级结构化保存 | analysis / 表驱动 |
| T5-T06 | 同一头文件 `extern Widget shared; extern Widget shared;`；改为 `extern One shared; extern Two shared;` | 同名重声明类型一致/冲突 | 一致时仍可推导 `shared`→`Widget`、`shared.size`→`int`；冲突时 `shared`→Unknown，不取第一个 | analysis / 表驱动 |
| T5-T07 | `struct Tokens{...}; const char* lookup(const char*); auto text_of(int f){ return lookup(text_of(f).content); }` | 推导环终止 | 返回 Unknown，不栈溢出；有 visited/深度/step 预算；结果可解释为 depth/cycle | analysis / 表驱动 |
| T5-T08 | `struct pkt{int c;int size;}; typedef struct{float c;} s2_t; struct pkt g_pkt; struct pkt* get_pkt(void);`；`p->c`、`sp->c`、`((s2_t*)p)->c`、`g_pkt.c`、`get_pkt()->size` | 成员访问的接收者来源（参数/局部/全局/typedef/cast/调用返回） | 分别命中 `pkt::c`、`s2_t::c`、`s2_t::c`、`pkt::c`、`pkt::size`；类型不丢失层级 | analysis / 表驱动 |
| T5-T09 | `typedef struct StackValue *StkId;`；`s->val`（局部 `StkId s`）；`ci->func.p->val`（匿名 union 成员 `StkId p`） | typedef 指针链与联合成员链 | `val` 类型为 `int`；typedef 链最多 16 跳；`StkId` 解析到 `Pointer(TNamed(StackValue))` | analysis / 表驱动 |
| T5-T10 | `union GCUnion { void *gc; union Closure cl; };`；`((union GCUnion*)object)->cl.l.p->nup` | elaborated cast 与多层 `->` | `nup` 类型为 `int`；cast 类型规范化去 `union` 关键字只用于查成员，不破坏原始拼写 | analysis / 表驱动 |
| T5-T11 | `int **p; p->x;`；`int x; x.y;`；不完整 record `struct S; struct S* p; p->m;`；完整 record 无成员 `p->missing` | 成员失败原因分层 | 分别 `Unknown(not_pointer/not_record)`、`Unknown(record_incomplete)`、`Known::No(member_not_found)`；不把后者报成 Unknown，也不把不完整 record 报成 No | analysis / 表驱动 |
| T5-T12 | `auto x = get(); x->m;`，`get` 返回未知 | receiver 未知 | 类型推导返回 `Unknown(receiver_unknown)`；导航可回退同名成员但标 `Heuristic/text_matched`，不进入类型结论 | analysis / 表驱动 |
| T5-T13 | `struct ops{int (*open)(void);};`；`ops->open()`；`int (*fp)(int); fp(1);`；`int f(void); auto x=f();` | 调用返回类型（函数指针/成员/直接函数） | 分别得 `int`、`int`、`int`；成员函数指针声明符构造为 `Pointer(Function(...))`；不靠截取签名文本 | analysis / 表驱动 |
| T5-T14 | `struct O{int get(int); double get(const char*);}; O s; s.get(0); s.get("z"); s[0]; s["z"];` | 重载按实参/下标选返回类型 | 一期只做 arity + 同返回类型一致：`get(int)` 若只有一套声明→`int`；参数类型选择与 `operator[]` 选择放二期；返回类型不一致→`Unknown(ambiguous_overload)` | analysis / 表驱动（一期子集） |
| T5-T15 | `struct MarkEvent { union { struct { int Parent; int Kind; } Start; struct { int Index; } Token; } U; };`；`e.U.Start.Kind` | 匿名 union/struct 成员链 | `U` 类型为 `MarkEvent::U`，`Start` 为 `MarkEvent::U::Start`，`Kind` 为 `int` | analysis / 表驱动（范围待定，见未决 7） |
| T5-T16 | `template<class T> struct Box{T value;}; new Box<int>()`；`std::vector<int> v; v._Ty` 类成员 | 模板实参保留 vs 替换 | 一期只保留 `Box<int>*` 拼写；不做 `_Ty→int` 替换，相关成员类型标 Unknown(模板) 或 phase 2 | analysis / 表驱动 |
| T5-T17 | `#define GET(p) ((p)->member)`；`GET(x)`；函数宏参数里的 `x->field` | 宏未展开时的成员访问 | 宏调用结果类型 Unknown(macro_expansion)；参数内 `x->field` 仍按 x 的类型解析（若 extract 记录参数内表达式）；不靠渲染/cook | analysis + extract / 表驱动 |

### 2.4 宏分类、条件求值与 guard

#### 2.4.1 `#if` 表达式求值（直接转 Norn `cond.rs` 表）

| ID | 输入/表达式 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-C01 | `010 == 8`、`0x1F == 31`、`0b101 == 5`、`10u/10UL/10ull/10LLU == 10` | 整数常量与后缀 | True；非法后缀 `10uu`、`10lL`、`10.0`、`08` → Unknown | analysis / 表驱动 |
| T5-C02 | `'a' == 97`、`'\n'==10`、`'\x41'==65`、`'\101'==65`、`'\377' < 0`、`L'a'==97`；`'ab'` | 字符常量 | 前一组 True（`'\377'<0` 按 norn 的 signed char 语义）；多字符常量 `'ab'` → Unknown | analysis / 表驱动 |
| T5-C03 | `VER+0==2`、`(FLAGS & 1)==1`、`2+3*4==14`、`7/2==3 && -7/2==-3 && -7%2==-1`、`1<<4==16`、`1<2==1`、`VER==2?1:0`、`0?1:2?3:0` | 运算符优先级/结合性/三元 | 均按 C99 得 True/False；`1<2==1` 为 True（关系优先于相等） | analysis / 表驱动 |
| T5-C04 | `-1 > 0u`、`-1 > 0`、`0xFFFFFFFFFFFFFFFF == -1`、`-1u == 0xFFFFFFFFFFFFFFFF`、`0u - 1 > 0`、`(1 ? -1 : 0u) > 0` | 无符号算术与通常转换 | 按 C01 语义给 True/False（`-1>0u` True、`-1>0` False、`0u-1>0` True） | analysis / 表驱动 |
| T5-C05 | `UNKNOWN + 1`、`1/0`、`VER % 0`、`1<<64`、`1<<-1`、`-1<<1`、`0x7FFF... + 1`、`1, 2` | 不可判定/未定义运算 | 全部 Unknown，不返回猜测值，不崩溃 | analysis / 表驱动 |
| T5-C06 | `0 && UNKNOWN+1`、`1 \|\| 1/0`、`0 && 1/0`、`UNKNOWN ? 1 : 1`、`1 ? 2 : 1/0` | 短路与三态逻辑 | False/True/False/True/True；`UNKNOWN \|\| 0`、`UNKNOWN && 1` 仍 Unknown | analysis / 表驱动 |
| T5-C07 | 宏 `#define VER 2`、`#define MK(a,b) (((a)<<16)\|(b))`、`MK(1,2)==65538`、`MK(1)==1`、`VA(...) 1` 后 `VA(1)`、`SQ(VER+1)==9` | 宏值递归、函数宏实参不足/可变参 | `MK(1,2)` True；缺参 `MK(1)` Unknown；可变参 `VA(1)` Unknown；递归宏有深度/记忆化上限 | analysis / 表驱动 |
| T5-C08 | `defined(CONFIG_SMP)`、`defined CONFIG_DEBUG`、`defined(HAVE_Z)`、`defined(HAVE_Z) \|\| defined(CONFIG_SMP)`、`defined(HAVE_Z) && defined(CONFIG_DEBUG)`、`defined(HAVE_Z) && defined(CONFIG_SMP)` | 已定义/未定义/未知与短路 | 定义→True、明确未定义→False、表里没见→Unknown；`Unknown \|\| True=True`、`Unknown && False=False`、`Unknown && True=Unknown` | analysis / 表驱动 |
| T5-C09 | `#if 0` 无任何配置；`#if defined(X)` 无任何配置；`#if X==1` 无任何配置；`#if (ARCH_SIZE==64`（缺右括号） | 无环境/残缺表达式 | `#if 0` False；含未知名 Unknown；缺括号 Unknown，不猜测 | analysis / 表驱动 |
| T5-C10 | `#define ENABLE_SELF_TEST (0 && ENABLE_OPT && !WIN32)`；`LOOP_A (LOOP_B && 1)` / `LOOP_B (LOOP_A \|\| 0)`；`LONG (0 && X)`（重复 40 项） | 宏体作为 `#if` 表达式、循环、深度 | `ENABLE_SELF_TEST=False`、`ENABLE_ON=True`、`LOOP_A/B=Unknown`、`LONG=False`；循环不无限递归 | analysis / 表驱动 |

#### 2.4.2 宏分类、blank 与解析修复

| ID | 输入/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-C11 | `#define UNUSED __attribute__((__unused__))`、`#define UNUSED`、`#define AU UNUSED`、`#define NONNULL(m) __attribute__((__nonnull__(m)))`、`#define PRINTF_1 NONNULL(1) AU`；`#define ID(x) x`、`#define LABEL UNUSED ;`、`#define EXTERN extern` | 透明宏不动点与不透明宏 | 前四个判为透明（含链）；`ID`、`LABEL`、`EXTERN` 不透明；使用点可安全 blank | extract / 表驱动 |
| T5-C12 | `int f(bfd *abfd UNUSED) NONNULL(g(1));` | blank 等长、偏移/行号不变、事件引用 | masked 与原文等长、换行不变；去掉空白后结构仍可解析；`UNUSED`、`NONNULL`、`g` 事件按位置记录 | extract / golden |
| T5-C13 | `#define dump(a,b)` 后 `static int dump=1; void f(){ dump(1,2); }` | 函数宏名未调用时仍是普通名字/宏事实 | 声明 `int dump` 保留；调用处按宏使用记录；不把声明当宏调用 | extract / 表驱动 |
| T5-C14 | `#ifdef A`、`int a;`、`#endif` 位于数组初始化器/函数中间；空行/注释/字符串里的伪指令 | 只在 grammar 拒绝处隐藏指令；伪指令不算 | 指令行只在必要处 blank；注释/字符串中的 `#ifdef` 不建 guard | extract / golden |
| T5-C15 | `T t[] = {\n{\n#ifdef A\n1,\n#endif\n2},\n};`；`void f(){\n#ifdef A\nif(!a)\n#endif\na=1;\n}`；`#if A\nvoid f(int a\n#else\nvoid f(long a\n#endif\n)` | 表行/截断语句/互斥分支的括号平衡 | 不改坏初始化器与语句；alternative 分支不破坏后续嵌套；后续 `#ifdef B` 仍可识别 | extract / golden |
| T5-C16 | `f("ab\\\ncd\\n");`；`BOP(LSHIFT, <<);`；`BOPN('<', <);` | 续行字符串与 `#if` 运算符参数 | 续行字符串改为等长相邻字面量；裸运算符参数按规则替换且偏移不变 | extract / golden |
| T5-C17 | `#include "a/b.h"`、`# include <c.h> /* x */` | include 事实抽取（含 `#` 后空白） | 记录 `a/b.h`（quoted）与 `c.h`（angled），行号正确 | extract / 表驱动 |
| T5-C18 | `#   define STD std::`（`#` 后有空白）与使用 `STD c;` | 指令扫描容忍 `#` 后空白 | 宏事实存在，hover 能显示定义行 | extract / 表驱动 |
| T5-C19 | `#if defined(int)`、`#if defined(__has_include)` | 关键字不能作宏名、builtin 宏名可 defined | `defined(int)=False`；`defined(__has_include)=True`；但 `__has_include(<x.h>)` 自身→Unknown | analysis / 表驱动 |

#### 2.4.3 guard、inactive 区域与宏时间线

| ID | 输入/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-C20 | `#define ON 1`、`#define OFF 0`、`#if ON int live; #else int dead; #endif`、`#if OFF int also_dead; #endif` | 死分支区间与活分支隔离 | 活分支不在区间内；两个死分支各有 span；span 不越界；无指令文件返回空集合而非“未读” | extract + analysis / 表驱动 |
| T5-C21 | 死分支里含 `#include "not_here.h"` 和语句 | 死分支整段为一个 span、include 行在 span 内 | span 覆盖 include 行与普通代码；`#if/#else/#endif` 自身不作为灰色区间边界外溢 | extract / 表驱动 |
| T5-C22 | 文件定义 `#define ON 1` 决定分支 + `#if UNDEFINED_ANYWHERE` 另一分支 | 猜测分支不遮蔽精确分支 | 精确分支仍在 exact 集合；未定义名分支计入 `assumed_undefined`，整体非 exact | extract + analysis / 表驱动 |
| T5-C23 | `#ifndef X` 后紧跟 `#define X`，声明在 `#ifndef` 内 | 条件在条件自身偏移求值；自己 guard 跳过 | 声明判 Active（不因 fact 偏移处 X 已定义而反向 Inactive）；`#ifndef X/#define X` 不把后续整文件变 conditional | extract + analysis / 表驱动 |
| T5-C24 | 头部 `#include "defines.h"`（`#define GUARDED(x) int x;`）… `#include "undefines.h"`（`#undef GUARDED`）… 之间写 `GUARDED(first)` 与 `long after;` | 文件内宏定义/取消时间线 | 使用点在 `#define` 之后、`#undef` 之前，宏名可见；`after` 仍属当前类/作用域。一期只需文件内顺序（跨 include 见未决 6） | extract + analysis / 表驱动 |
| T5-C25 | `#define SAME 1` 后 `#ifdef SAME #define OWN_INSIDE 1 #endif` | 同文件顺序求值（cpp_ls `nested_conditional` 是 ignored/failing 的回归用例） | `OWN_INSIDE` 在 `#ifdef SAME` 处为 Defined；不重演 cpp_ls 的缺陷 | extract + analysis / 表驱动 |
| T5-C26 | `#define A_FEATURE_VALUE`（无值）后 `#if A_FEATURE_VALUE == 1 ... #else ... #endif` | DefinedWithoutAValue → Unknown；未知分支不丢 define | 两侧分支都 Unknown；两分支的 `#define` 都保留，宏名记为可确定存在（`Settles`）；不判成 Inactive 丢分支 | extract + analysis / 表驱动 |
| T5-C27 | `#pragma once` 位于 `#if 0` 内；`#ifndef G/#define G` 前有代码或 `#define` 名字不同/缺 `#define`/嵌套更深 | own guard 识别边界 | `#pragma once` 在非 depth 0 不算；非规范 guard 不记为 OwnGuard；规范 guard 不算条件 | extract / 表驱动 |
| T5-C28 | cinsight guard 变体：`#if !defined(FOO_H)`、`#if !defined FOO_H`、`#if ! defined(FOO_H)` 后紧跟 `#define FOO_H` 覆盖全文件；`#ifndef FOO_H` 无 define / 未覆盖全文件 / `#else` 在 define 前 / define 前有嵌套条件 | include guard 严格性 | 规范形式透明；缺条件/半覆盖/提前 `#else`/先嵌套条件均不算 guard；guard 内部非 guard 条件仍保留 | extract / 表驱动 |
| T5-C29 | `#ifndef GMOCK_H_/#define GMOCK_H_` 内再嵌 `#ifndef GMOCK_PORT_H_/#define ...` 并 include | 嵌套 guard 与条件 include | 外层 guard 跳过；被内层 guard 包住的 include 标 conditional=true，另一 include 不标 | extract / 表驱动 |
| T5-C30 | 宏来自 `#define WIDTH 32`，分支 `#if WIDTH==64 ... #elif WIDTH==32 ... #else ...`、`#ifdef WINDOWS` 被 undef、`#ifdef UNKNOWN`、`#if 0` | 已知环境精确判分支；仅 `#if 0` 无配置也可判 | wide/none/win/nested 被跳过；narrow/unix_/always 保留；maybe（未知宏）保留并标 Unknown；无配置时只跳过 `#if 0` 的 dead | extract / 表驱动 |
| T5-C31 | `#if 0` 内花括号不平衡；`#ifdef __cplusplus` + `extern "C" {` 与 `#endif` | guard 用偏移扫描而非 AST 祖先 | `#if 0` 后的声明不吞进条件节点；`extern "C"` 声明仍可解析；guard 边界正确 | extract / golden |
| T5-C32 | 文件内 `#define D 1`、`#undef D`、`#ifdef D` 交替；条件只影响后半 | 文件内 Local 顺序状态 | 每个 fact 的 guard 由“所在偏移之前”的宏状态决定；`#undef` 后分支判 Inactive | extract + analysis / 表驱动 |

### 2.5 include、header context 与库 root

| ID | 输入/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-I01 | `include/macros.h`：`#define EXTERN extern`、`#define INIT(...)`；`include/globals.h`：`EXTERN colnr_T dollar_vcol INIT(=-1);`；`a.c` 包含 globals.h；`b.c` 不包含；编译参数 `-I/p` | header 的 `-I`/宏来自包含它的 TU | `a.c` 中 `dollar_vcol` 解析到 globals.h、类型 `colnr_T`；`b.c` 中不可见（Unknown/未解析，不误报 No） | workspace + analysis / 组件 |
| T5-I02 | `include/items.h` 被 `src/a.c`、`src/b.c` include | header context 站点与顺序 | 站点为两文件（带 include 行）；默认 context 取最浅根且路径最小者 `a.c` | workspace / 组件 |
| T5-I03 | 同头文件被 `a.c`（`#define VALUE int`）和 `b.c`（`#define VALUE double`）包含；配置 `[header_context]` 指定 b | header context 配置与切换 | 默认按 sibling/includer 顺序；配置/override 后 header 按 b 的宏读，`VALUE` 类型变 `double`；清除后恢复；切换丢弃该 header 派生缓存 | workspace + config / 组件 |
| T5-I04 | `.c` 源文件、`.cppm`、`notes.txt` | 源文件无 header context | `.c` 的 sites 为空且拒绝设置 context；`.cppm`/非源文件无站点 | workspace / 表驱动 |
| T5-I05 | `widget.h` + `widget.cpp`（cpp 不 include h） | sibling 对是无 include 行的站点 | sites 仅 `widget.cpp`，`at=None`；header context 选它 | workspace / 表驱动 |
| T5-I06 | 项目 `[[root]]`（对应 cpp_ls `[[library]]`）`headers_only=true`：SDK 头 `widget.h` 与实现 `widget.cpp`；源文件通过依赖 target/root 引入 include；再改 `headers_only=false` | 默认只索引库头文件；include 路径来自配置 | 默认索引头、不索引实现；显式 false 后两者都索引；配置 include 目录进入该文件搜索路径 | config + workspace + index / 组件 |
| T5-I07 | include 解析：`src/main.c` 引 `"sub/a.h"`；根 include `inc/`；另有同尾路径；`../` 逃逸、绝对路径、Windows `\` | include 解析优先级与拒绝规则 | including 目录优先→显式 root→root 前缀候选；未解析不猜；逃逸/绝对路径命中 workspace 外文件被拒绝；分隔符归一化 | workspace + analysis / 表驱动 |
| T5-I08 | 类 `-I src`：`src/rpc/mempool.cpp` include `"rpc/util.h"` 命中 `src/rpc/util.h` 而非 `src/wallet/rpc/util.h`；`tools/include/...` 与 `include/...` 同名树 | 相对 includer 目录优先、树隔离 | 结果与 Norn 相同（显式 `-I` 先于推断）；注意我们把 `include_roots_above` 排在显式 include 之后 | workspace / 表驱动 |
| T5-I09 | `a/conf.h` 定义 `SIZE 4`、`b/conf.h` 定义 `SIZE 8`；`a/x.c` include `"conf.h"`；`c/y.c` 不 include 直接用 `SIZE` | include 决定同名宏取值 | `x.c` 的 `SIZE`→4；`y.c`→Unknown（无环境），不取任意一个全局同名宏 | analysis / 组件（跨文件宏，可能二期） |
| T5-I10 | `defined.h` 定义 `min` 宏，`pch.h` include 后 `#undef min`，`main.cpp` include pch.h 后写 `std::min(...)` | 宏 define/undef 跨 include 的时间线 | 使用点 `min` 不再按宏展开；宏事实 guard/顺序正确（一期只存事实，不 cook） | extract + analysis / 组件（跨文件部分见未决 6） |
| T5-I11 | 库扫描：目录含 `.h/.hpp/.hxx/.h++/.inl/.ipp/.cppm/.c/.cpp`，深层目录 >12、>20000 文件 | 库文件选择与上限（按 B2 契约） | headers_only 只取头扩展名 + cppm；深度 12、总文件 20k 截断；空 `includes` 取 root 本身；缺失目录跳过不报错 | config + workspace / 契约 |

### 2.6 定义/声明选择与跨文件

| ID | 输入/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-Q01 | `struct Shape { virtual double area() const; void noop(); Shape(int x); };` | 类内声明与实现查询 | `area` 的 definition 默认无实现时返回声明（带 qualifiers/参数）；`noop` 有类内 body 时 definition 到 body；纯虚 `=0` 不算实现 | analysis / 表驱动 |
| T5-Q02 | `shape.h` 声明 `void noop();`；`shape.cpp` 定义 `void Shape::noop(){}` | 声明↔实现跨文件 | `definition` 从声明跳 `shape.cpp` 定义；`declaration` 从定义回到 `shape.h`；类内 body 不被再当“缺失定义” | analysis / 组件 |
| T5-Q03 | 纯虚 `virtual void draw(int)=0;` 与派生类 `Circle : Shape { void draw(int) override; }` | 接口与覆盖 | `draw` 的 implementation 为空且带 Coverage/原因（不伪造定义）；可有“未覆盖纯虚”列表能力但不进入一期 LSP | analysis / 表驱动 |
| T5-Q04 | `events.h`：`typedef enum auto_event { EVENT_BUFADD=0, EVENT_BUFCREATE=1 } event_T;`；`use.c` include 后 `return EVENT_BUFADD;` | 枚举常量跨头可见 | definition 指向 `events.h` 的枚举常量，kind=Enumerator，scope 正确 | analysis + index / 组件 |
| T5-Q05a | Norn 场景：`gas/impl.c` 定义 `static void helper()`；`gas/a.c` 写成 `#include "impl.c"` 并调用 helper；`ld/other.c` 只调用 helper（不 include） | `static` 可见范围 = 定义文件 + 传递 include 闭包 | `a.c` 的 helper 解析到 `impl.c`（include 距离 1）；`other.c` 不可见（空结果带 Partial/Unknown，不误导到 impl.c） | analysis / 表驱动 |
| T5-Q05b | 头文件 `util.h` 含 `static inline int clamp(int x,int lo,int hi){...}`；`a.c` 与 `b.c` 都 include `util.h` 并调用 `clamp`；`other.c` 不 include | 头文件 `static inline` 对多个包含者可见 | `a.c`、`b.c` 的 `clamp` 都解析到 `util.h` 同一 static 符号；`other.c` 不可见；两个 TU 不因“重复定义”产生伪候选 | analysis + index / 组件 |
| T5-Q05c | `a/cfg.h` 与 `b/cfg.h` 各定义同名 `static int helper(void)`；`a.c` include `a/cfg.h`、`b.c` include `b/cfg.h`；另造 `main.c` 直接 include `near.h`（距离 1）与经 `mid.h` 包含 `deep.h`（距离 2）各定义同名 static | 同名 static 不合并、按 include 距离/guard 排序 | `a.c` 只命中 `a/cfg.h` 的 helper，`b.c` 只命中 `b/cfg.h`；不同文件同名 static 是两个候选而非合并；`main.c` 两个候选都保留，距离 1 的排前，`Active < Unknown < Inactive`，并列给多候选与置信度 | analysis / 表驱动 |
| T5-Q05d | `util.h` 中 `#if FEATURE ... static inline int clamp(...)`；`a.c` include 且 `FEATURE` 未知；再把 `FEATURE` 设为 0 | guard 状态参与 static 候选排序与 caveat | `FEATURE` Unknown：候选保留、状态 Unknown、排在 Active 之后并带 `guard_unknown` caveat；`FEATURE=0`：候选 Inactive 保留但仅低置信/Heuristic，类型推导不用它；不因 static 过滤直接删候选 | analysis / 表驱动 |
| T5-Q05e | `util.h` 有 `static inline` 与 `#if WIDTH == 32` 分支；`a.c` include 前 `#define WIDTH 32`，`b.c` include 前 `#define WIDTH 64`；header context 依次选 a.c、b.c | 头文件内查询按 header context 的 TU 环境，不跨 TU 借用 | 选 `a.c` 时按 WIDTH=32 的 TU 读 `util.h`；切到 `b.c` 后按 WIDTH=64 结果变化并丢弃旧派生缓存；无 context/上下文冲突时不用任意包含者环境，返回 Unknown/Partial 并带 caveat | workspace + analysis / 组件 |
| T5-Q06 | `cleanup.h` 定义 `__GUARD`/`GUARD` 宏生成 `class_##n##_constructor`；`mutex.h` include 后在后面再 `#define class_mutex_constructor(l)`；`a.c` include mutex.h 并调用 | 宏生成声明与后定义宏的顺序 | 仅有一个函数定义；调用解析到函数而非宏；宏定义后于 include 时不反向影响先前展开（一期只记录宏事实/phase 2） | extract + analysis / 组件（宏生成部分 phase 2） |
| T5-Q07 | `lib/api.h` 声明 `int api(int);`，`lib/api.c` 定义；`app/main.c` include `../inc/api.h` 调用 | 头文件声明导到实现定义 | `api` 的 definition 选 `lib/api.c` 有 body 的候选；签名/参数一致优先；`static` 候选过滤按 Q05 规则 | analysis / 组件 |
| T5-Q08 | `items.cpp`：`#define ITEM(name,value) k##name=value,` 后 include `items.h`；`items.h` 使用 `ITEM(red,0)` | header 宏来自包含它的 unit | 在 header 查 `ITEM` 能定位到 `items.cpp` 的定义（cpp_ls 该测试为 `#[ignore]`，是已知缺口） | workspace + analysis / 组件（可能二期） |
| T5-Q09 | 一个文件含一条宏损伤声明和一个干净声明 | per-fact `Clean` 错误来源 | 干净声明 `Clean=true` 可正常导航；损伤声明 `Clean=false` 降置信/标 caveat，不拖累同文件其他符号 | extract + model / 表驱动（设计推导） |
| T5-Q10 | `#ifdef __cplusplus` 两分支给同一函数不同返回类型（如 `int f()` vs `long f()`） | `SplitByDirective` | 该符号 `SplitByDirective=true`、类型 Unknown（不硬取一支）；hover 显示原因 | extract + analysis / 表驱动（设计推导） |

### 2.7 LSP / 查询层（hover、documentSymbol、highlight）

| ID | 输入/场景 | 测试目标 | 期望断言 | 模块/层 |
|---|---|---|---|---|
| T5-L01 | `#define FULL_NAME_FORMAT "..."`、`#   define STD std::`、`main` 中 `STD c;` | 宏 hover 显示自己的定义行 | hover 结果包含 `define`、`STD`、`std::`，不包含无关的 `int main` 正文 | analysis + lsp / 契约+e2e |
| T5-L02 | `#define OFF 0`、`#if OFF int dead_name=1; #else int live_name=2; #endif` | inactive 内 hover 带 guard 提示 | `dead_name` hover 含 Inactive 说明 + 名字；`live_name` 不带；一期没有灰色区间时仍须在 hover 显示 guard caveat | analysis + lsp / 契约 |
| T5-L03 | 头文件声明函数、类成员、调用点 hover；重载声明列表 | hover 内容与可达声明 | hover 显示签名/类型/声明位置/来源；成员 hover 经对象类型解析；调用 hover 只列可达声明；重载按 arity 过滤并保留多候选（不排名） | analysis + lsp / 契约 |
| T5-L04 | `ITEM` 宏定义在 `.cpp`、使用在 `.h`；header context 已选该 cpp | 跨 unit 宏 hover | 找到宏定义；未选 context 时 Unknown/无定义，不误连到别的宏 | workspace + lsp / 组件 |
| T5-L05 | `namespace ns { struct Widget { int size; void grow(); }; int free_function(); } int after;` | documentSymbol 嵌套与顺序 | 根为 `ns,after`（源码顺序）；`Widget`、`free_function` 在 ns 下；`size,grow` 在 Widget 下；`range` 包含 `name_range` | analysis + lsp / 契约 |
| T5-L06 | `#if 0 struct NeverCompiled { int x; }; #endif struct Always { int y; };` | outline 保留死分支（cpp_ls 用 written 文本）；局部不进 outline | 两个类都出现（按决策，见未决 8）；类成员嵌套；函数内局部不出现 | extract + lsp / 契约（待定） |
| T5-L07 | `#define DECLARE_HANDLE(name) ...` 后 `DECLARE_HANDLE(HWND);` | 宏生成名不进入文件 outline | outline 中不出现文件没有写出的 `HWND__`/`HWND`；索引可在 cooked 概念下持有但 outline 不展示 | extract + lsp / 表驱动 |
| T5-L08 | 本地变量 `r`：`int r = helper(p.x); printf("%d", r); return r;`；全局 `g_counter` 在另一文件有同名参数/成员；`vec2::x` 在另一文件有 `other::x`/局部 x | documentHighlight 只给当前文件局部/绑定精确匹配 | 对 `r` 高亮声明（Write）+ 使用（Read），全在 main.c；全局 `g_counter` 不包含 shadow.c 的同名参数/成员；`vec2::x` 不包含 other::x/局部 x | analysis + lsp / 契约 |
| T5-L09 | `#if 0 #define ONLY_HERE 1 #endif int f(){ return ONLY_HERE; }`；头文件 define 后 `#undef max/remove`，源文件用 `std::max`、`list.remove` | 名称分类不把非宏误标为宏；死分支宏仍可识别 | `ONLY_HERE` 分类为 Macro（带 guard 信息）；`max`/`remove` 不因头文件曾定义就标 Macro | analysis / 表驱动 |
| T5-L10 | 对未知类型/未知表达式请求 hover | Unknown 原因可见且不伪装 | hover 显示 `UnknownWhy`（receiver_unknown/unresolved_named/parse_error/ambiguous_overload 等）与候选（如有）；不编造 `void` 或首候选类型 | analysis + lsp / 契约 |

---

## 3. 已知边界 / unknown 用例

> 这些用例的期望是 **Unknown/Partial** 而不是 `Known::No`；一期空结果必须带 Coverage/Caveat（`TEST_STRATEGY` §5.1、D2a techne）。

| ID | 场景 | 期望 | 证据 |
|---|---|---|---|
| T5-E01 | `#if` 中出现未知标识符（无配置、环境不完整） | 分支 Unknown，保留代码；不得假设为 0 后删分支 | B2 §2.1；cpp_ls `inactive_regions.rs::a_branch_decided_by_an_undefined_name_is_not_exact` |
| T5-E02 | `#if A == 1`，A 定义为空（`DefinedWithoutAValue`） | Unknown；两侧 define 都保留并标可确定存在 | cpp_ls `conditional_definitions.rs` + B2 §2.1 |
| T5-E03 | `#if __has_include(<foo.h>)`；`#if defined(__has_include)` | 前者 Unknown；后者 True | `IMPLEMENTATION_MAP` §5.1/§5.2；B2 §2.1 |
| T5-E04 | `#if 0` 内花括号不平衡；`#ifdef __cplusplus` + `extern "C" {` 的 `#endif` 被消费 | guard 用偏移扫描，声明仍可解析，不吞后续 | `IMPLEMENTATION_MAP` §5.1 |
| T5-E05 | `#if 0 && FOO` | 不能只靠“单数字 token”快路径当未知；应解析后按短路得 False（若解析失败则 Unknown） | B2 §2.1 vs Norn `cond.rs`；见未决 4 |
| T5-E06 | `auto&& x = ...`（一期） | `TUnknown(unsupported_expr)`；不能猜成 `T&&` | B2 §5.3；D1 §2.3；见未决 2 |
| T5-E07 | `auto* p = non_pointer;`、`auto x = x;`、`auto n;`、跨文件 `auto` | Unknown（不是 `int`/`auto`） | cpp_ls `types.rs` 对应测试 |
| T5-E08 | `typedef` 环、成员链深度超限、表达式深度超 8、step 预算耗尽 | `TUnknown(typedef_cycle/depth_exceeded/step_budget_exceeded)`，不死循环、不首匹配 | D1 §2.3/§4.1；cpp_ls `a_deduction_cycle...` |
| T5-E09 | 多个声明/重载候选类型不一致；`ambiguous_overload` | Unknown + 候选列表；不能取第一个 | cpp_ls `two_declarations_that_disagree...`；D1 §4.4 |
| T5-E10 | 接收者未知、非指针 `->`、非 record `.`、不完整 record 缺成员 | Unknown（receiver_unknown/not_pointer/not_record/record_incomplete），不按同名成员猜 | D1 §4.3/§4.5 |
| T5-E11 | 函数宏调用结果、宏生成声明、`typeof(expr)`、未解析 typedef | Unknown 对应原因；宏参数内表达式仍可正常解析 | `IMPLEMENTATION_MAP` §5.2/§5.3；B2 §5.1 |
| T5-E12 | 声明类型跨 `#if` 两分支不同 | `SplitByDirective=true`，类型 Unknown | B2 §1.5；见 T5-Q10 |
| T5-E13 | 后台索引未完成、文件超限/排除、parse error、guard Unknown/Inactive、库 `headers_only=true` | 结果标 `Fidelity/Completeness` + `Caveats`（index_warming/parse_error/guard_unknown/headers_only…）；空结果不能当 `Known::No` | D2a techne §2.1/§2.2；`TEST_STRATEGY` §5.1 |
| T5-E14 | 声明位于 parse error 中（`Clean=false`）；record 有错误/条件成员/未知宏 | 符号仍可返回但降置信；缺成员报 `record_incomplete` 而非 `member_not_found` | B2 §1.5；D1 §4.3/§4.5 |
| T5-E15 | `#include MACRO`（宏拼出的头文件名） | unresolved，不猜 | B2 §3.1；`IMPLEMENTATION_MAP` §5.6 |
| T5-E16 | C23 `auto x = 1;` 在 C grammar 下 ERROR | 标 Unknown 或尝试 C++ grammar；不产出错误类型 | `IMPLEMENTATION_MAP` §5.1 |
| T5-E17 | C51 `interrupt` / `__irq` 函数：函数名/参数可恢复但返回类型 Unknown | 保留函数符号，类型 Unknown；不丢函数 | `IMPLEMENTATION_MAP` §5.1 |
| T5-E18 | `__IO uint32_t` 等 qualifier 宏导致 ERROR | blank 修复后保留偏移；修复仅在新树损伤更小时采用 | `IMPLEMENTATION_MAP` §5.1/§5.2；Norn mask 透明宏 |
| T5-E19 | `struct Tag *p;` / `struct Tag;` | 只是类型使用/前向声明，不是“第二次 struct 定义” | techne `extends.scm`；cpp_ls `semantic.rs` 相关 |
| T5-E20 | 变量初始化器引用自身：`int a = a + 1;` | 右侧 `a` 不应绑定到正在声明的局部；解析到外层同名或 Unknown | D1 §2.2/§4.2（修复 si-lite 起点可见缺陷） |
| T5-E21 | 未知宏/条件分支里的 `#define`（`Settles`） | 宏名不丢；用点按“可能定义”处理并带 guard 原因，不能反向判成未定义 | B2 §2.4；cpp_ls `a_macro_in_an_untaken_branch_is_still_a_macro` |
| T5-E22 | include guard 的非规范写法（`#ifndef` 无 define、未覆盖全文、`#if !defined` 变体） | 只有规范形式当 OwnGuard；其余条件保留 | cinsight `scan-conditions.test.ts`；Norn `mask.rs`；见未决 5 |
| T5-E23 | `#define bool _Bool`（C） vs `#define int ...`（C++ 关键字） | C 中 `bool` 可作为宏类型名；C++ 关键字宏不展开且 `defined(int)=False` | cpp_ls `keyword_macro.rs`；B2 §2.1 |
| T5-E24 | `#undef min` 位于被 include 的头、宏定义在更早的头，`std::min` 使用在后 | 宏使用点应按时间线判未定义；一期文件内可测，跨 include 放二期 | cpp_ls `undef_of_an_included_macro.rs`；见未决 6 |

---

## 4. 采纳 / 拒绝说明

### 4.1 采纳（直接转一期测试）

| 来源 | 采纳内容 | 落点 |
|---|---|---|
| Norn `cond.rs` | C99 `#if` 三态、短路、整数/字符常量、宏值递归、循环保护、`defined` 四态 | `internal/analysis` 表驱动 + fuzz 边界 |
| Norn `mask.rs` | 分支跳过、等长 blank、条件栈、透明宏不动点、include/guard 识别、顺序宏状态 | `internal/extract` 表驱动/golden |
| Norn `link.rs` | 同名成员按 record 区分、static 在 include 闭包内可见（已确认，见 §5.1）、include 解析从 includer 目录起 | `internal/analysis` |
| Norn `session.rs` | 局部/参数同名不跨函数、局部使用列表 | `internal/extract`/`analysis` |
| cinsight `scan-members/globals/enums` | 声明符叶子名、匿名聚合、typedef 别名父级、尾缀属性、多声明符 | `internal/extract` |
| cinsight `scan-conditions` | 条件栈、guard 严格性、注释/字符串伪指令过滤、嵌套上限 | `internal/extract` |
| cinsight `include-resolve` | 相对→root→前缀、拒绝逃逸/绝对路径、分隔符归一化 | `internal/workspace` |
| cpp_ls `c_declarators` | 括号声明符/函数指针变量/参数局部性/typedef 指针链/elaborated cast | `extract`/`analysis` |
| cpp_ls `scopes.rs` | 类名在外部、析构/operator、参数只绑一次、调用语句不声明、循环/分支/switch/label、typedef 全名 | `extract` |
| cpp_ls `types.rs` | auto 子集、`const auto&`、`auto*` 拒绝、`new T`、`auto&` 引用折叠、自引用/无初始化器/跨文件、重声明一致/冲突、推导环、匿名 union 链 | `analysis` |
| cpp_ls `semantic.rs` | provenance 分层、宏名不染色成员、死分支宏仍分类 | `analysis` |
| cpp_ls `header_context.rs` | flags 随 TU、header 站点、sibling 站点、源文件无 context | `workspace` |
| cpp_ls `library_config.rs` | `headers_only` 默认只头、false 才实现、include 路径来自依赖 | `config`/`workspace` |
| cpp_ls `inactive_regions.rs` | 死分支 span、死 include 在 span 内、精确/猜测分离、warm start 一致 | `extract`/`analysis`/`index` |
| cpp_ls `outline.rs` | 嵌套按 facts、源码顺序、宏生成名不展示、局部不展示 | `lsp` documentSymbol |
| cpp_ls handshake hover/inactive | 宏 hover 自己定义行、inactive caveat、成员/声明 hover 内容 | `lsp` 契约 |
| cpp_ls `document_highlight` | 声明 Write、使用 Read | `lsp` 契约 |
| si-lite core-test / shadow 夹具 | 成员链（cast/typedef/调用返回/全局）、局部遮蔽、同名不串 | `analysis` |
| Loom `cfamily_test.go` | 类/字段/方法/类外签名、C struct/function | `extract` golden |
| techne `extends.scm` | body 才算 struct/union/enum；function pointer 多层；field/param/macro/import/label 模式 | `extract` query 清单 |
| canopy scope tests | for/if 绑定不泄漏、声明在查询点后才可见、参数+结构化绑定 | `analysis` |

### 4.2 改造后采纳（Borrow）

| 来源 | 内容 | 改造 / 阶段 |
|---|---|---|
| cpp_ls header context `a_reader_can_choose...` | 读者 override 与持久化 | 一期只做静态顺序（`[header_context]` → sibling → includer），不持久化；测试配置与切换失效 |
| cpp_ls `nested_conditional.rs` | 宏在 include 之后/同文件顺序 | 一期文件内顺序必测；跨 include 顺序（`a_guarded_define_is_in_force_after_the_include...`）放二期 |
| norn `units.rs` | 跨文件 `Source`/`Readings`、按行生效 | 二期；一期只做文件内 `Local` |
| norn `link.rs` 函数指针赋值/回调 | `calls_through_a_variable...`、`calls_through_a_member...`、`every_branch_of_an_if_in_an_initializer...` | 二期（调用图/引用）；一期只取其成员解析部分 |
| cpp_ls `definition.rs` | “缺失定义”文本生成 | 不实现写操作；只保留“声明↔定义选择/纯虚=0 不算实现”的查询断言 |
| cpp_ls `overload_by_arguments.rs` | 按实参选重载、`operator[]` 选择 | 一期只 arity + 返回类型一致；实参类型选择/排名放二期 |
| cpp_ls `types.rs` 匿名 union 链 | `MarkEvent::U::Start.Kind` | 若一期不支持匿名成员展开，至少保存 `U` 的类型并标 `Unknown(unsupported_expr)`；测试锁定行为 |
| cpp_ls `macro_expansion.rs` | `##/#/__LINE__/#line`、格式化、块参数分号 | 一期拒绝完整展开；只保留 `#define` 宏事实/参数/宏体范围索引 |
| cpp_ls `macros.rs` 的 completion 相关 | 补全宏名、函数宏带括号 | 一期不做补全；保留宏 hover/分类测试 |
| cpp_ls `undef_of_an_included_macro.rs` | 跨 include 的 `#undef` | 宏时间线跨文件二期；一期可测“同一文件内 `#undef` 后使用不按宏” |
| Loom `.h` 双 grammar + 主层优先回填 | 损伤比较、fallback | `IMPLEMENTATION_MAP` §5.6 一期已有；补一个 `.h` 同时含 C/C++ 关键字/宏的 golden（上游无直接测试） |
| techne 两轴证据/Coverage | Fidelity/Completeness/Caveats、空结果不可负声明 | 一期结果模型 + LSP caveat；不引入 clangd |

### 4.3 拒绝（不进入一期测试目标）

| 来源 | 拒绝内容 | 理由 |
|---|---|---|
| cpp_ls `macro_expansion.rs`、`macro_arguments.rs`、`keyword_macro.rs`（展开部分）、`undef...`（cook 部分） | 完整宏展开、`##`/`#`/`__VA_OPT__`、空实参、`__LINE__`/`__FILE__`/`#line`、死分支不渲染 | D29/D30：一期不完整预处理，只做分类/blank/guard/hover 事实 |
| cpp_ls `conditional_environment.rs` 中依赖 `GUARDED(x)` 宏展开的声明断言 | 通过 cook 展开函数宏再抽声明 | 依赖完整宏展开；一期只测 guard 与未展开宏事实 |
| cpp_ls `conditional_definitions.rs` 的 module/`import` 场景 | 模块接口单元驱动条件定义 | 模块是二期；一期只保留“未知分支 define 不丢”的抽象测试 |
| cpp_ls `alias_members.rs`、`types.rs` 模板成员替换、`ranges.rs`、`ctad.rs`、`outline` 的 rendered 部分 | 模板实参替换、别名成员、CTAD、ranges/lambda、cooked 声明 outline | 完整 C++ 语义超一期；`IMPLEMENTATION_MAP` §7.1 基础 C++ 子集 |
| cpp_ls `overload_by_arguments.rs`、`signature.rs` 重载排名、`hover` 的重载标记 | 完整重载解析/签名帮助/参数高亮 | 一期只 arity + 返回一致；补全/签名帮助二期 |
| cpp_ls `completion*.rs`、`inlay.rs`、`diagnostics.rs`、`format.rs`、`reflection.rs`、`module_*`、`lifetime.rs`、`graph.rs` 等 | 补全、inlay、诊断、格式化、反射、模块、生命周期、调用图 | 非一期导航范围（`IMPLEMENTATION_MAP` §7.2/§7.3） |
| cpp_ls `definition.rs` 的“写缺失定义”文本/代码动作 | 生成实现骨架 | 非导航 LSP 能力 |
| cpp_ls `library_config.rs` 的 `[[compile.target]] depends` 精确依赖模型 | target 级 include 隔离 | 一期用 `[[root]]` + priority；target depends 放二期（B2 §4.1） |
| cpp_ls `macro_member_types.rs`、`cond` 的 cook 渲染路径 | 通过 rendered 文本做成员类型 | 依赖 cook；一期只结构化声明类型 |
| Loom `cfamily_fp_test.go::TestClangExtract_FuncPtrWrites`、`TestCExtract_FallbackOnPreprocGuardedDeclarations` | clang AST/simplecpp 回退 | 一期纯 Go、无 clang 依赖；仅可作设计参考 |
| Loom `TestCppExtract_Defs` 的 clang 依赖/全量内存 resolution | 全量 resolution 写回 | D28/D37 禁止 |
| cinsight `highlight-colors.test.ts`、`definition-groups.test.ts` 的 UI 主题/多副本折叠 | 主题配色、定义分组折叠 UI | 非语义层一期；多副本分组可留二期 references |
| si-lite `externalPaths` 平铺、`baseTypeName` 丢层、`findDefinitions` 首匹配、全量 SQLite 导出 | 扁平外部路径、文本类型、首候选 | 与 D34/D37 及结构化 Type 冲突 |
| canopy 每次查询重解析/全量内存 Index、位置相关 ID | 架构实现 | 违反 D28/D37/D42；只借算法 |
| techne 的 clangd 必需/`Server()`、ask 多引擎编排（一期） | 外部 LSP 依赖 | D59 暂不做 |

---

## 5. 设计修正与未决问题

### 5.1 已确认的设计修正：`static` 在 include 闭包内可见

- 结论：C 的 `#include` 是文本包含，`static` 是内部链接；可见范围是**定义文件 + 传递 include 闭包内包含它的文件**，不是“仅定义文件”。主代理已同步修改 `docs/IMPLEMENTATION_MAP.md`（D33、§5.4、§5.5）与 `docs/TEST_STRATEGY.md` 对应条目，并给 D1/D2a 笔记加修正说明；主代理也用 `cc -std=c99` 验证：包含 `static inline` 头文件的 `a.c` 编译通过，未包含的 `other.c` 报隐式声明。
- 证据 1（上游测试）：Norn @ `d10faa9`，`crates/si-core/src/link.rs::a_static_function_is_visible_to_a_file_that_includes_it`。夹具 `gas/impl.c` 定义 `static void helper()`，`gas/a.c` 通过 include 调用它，`ld/other.c` 不 include 直接调用；断言 `a.c → helper` 的 target 为 `impl.c`，`other.c → helper` 为空。
- 证据 2（头文件 `static inline` 多包含者）：`util.h` 写 `static inline int clamp(...)`，`a.c`/`b.c` 都 include 并调用；两者都必须解析到 `util.h` 的同一 static 符号（见 T5-Q05b）。这是嵌入式 `__STATIC_INLINE`/HAL 头文件的高频形态。
- 证据 3（反例）：未包含定义文件/头文件的 `other.c` 不得看见该 static（T5-Q05a/Q05b）；否则全局同名 static 会跨文件乱配。
- 断言建议（多候选与排序）：不同头文件/定义文件的同名 static **不合并**，每个候选保留文件身份；同一查询多个可见候选时按 include 距离（直接 include 优先于传递 include）与 guard 状态（`Active < Unknown < Inactive`）排序，并列返回多候选并带置信度（T5-Q05c）；guard Unknown/Inactive 的 static 候选保留、降权并带 caveat，不直接删（T5-Q05d）。
- 边界（header 查询）：头文件自身被查询时，其可见环境来自 header context 选中的 TU（`a.c` 的 include 路径/宏/语言），不能把另一个包含者 `b.c` 的宏或可见性混进来；切换 context 丢弃旧派生缓存；无 context 或上下文冲突时返回 Unknown/Partial（T5-Q05e）。
- 上述用例由 T5-Q05a~Q05e 固化；`extern` 声明仍可跨文件匹配定义。

### 5.2 未决问题

1. **`auto&&` 一期行为**
   - `IMPLEMENTATION_MAP` §5.3/B2 写 `auto&&` → Unknown；cpp_ls 后续实现 `a_forwarding_reference_collapses` 按初始化器形状（名字=lvalue、字面量/调用=prvalue）给 `T&`/`T&&`。
   - 建议：一期保持 `TUnknown(unsupported_expr)` 并写测试（T5-T03）；二期若要支持，用 cpp_ls 三条用例（值/引用返回/具名变量）改造，避免误把 `Widget&` 说成 `Widget&&`。

2. **`#if` 中未定义标识符：Unknown 还是 0**
   - B2 要求表不完整时 `Unanswered→Unknown`，只有“编译器预定义 + 命令行 + 当前文件”完整时才把未出现名当 `Undefined`；cpp_ls `inactive_regions` 把“按未定义名判分支”标为 guess、非 exact；Norn 默认 Unknown，另有 `assumeUndefined` 配置。
   - 建议：默认 Unknown；提供显式 `assume_undefined`（前缀/开关）时才对结果标“assumed/非 exact”；测试覆盖两种模式。

3. **`#if` 常量求值实现深度**
   - Norn 的 C99 表（字符常量、无符号算术、`08`/`10uu` 非法、移位溢出、`1/0` 等）很完整但代码量不小；`IMPLEMENTATION_MAP`/B2 一期只写“简单常量 `#if`”。
   - 建议先落地：整数字面量（十/八/十六/二进制/后缀）、一元/二元算术位运算、比较、`&&`/`||`/`?:`、`defined`、宏值递归（深度 32 + 记忆化）、非法/未知→Unknown；字符常量与无符号转换可作为二批，但必须在测试里把当前行为锁成 Unknown 或正确值，不能静默错算。

4. **include guard 识别规则**
   - cpp_ls 只认“首个 depth 0 `#ifndef NAME` + 紧邻 depth 1 `#define NAME`、前无代码”；cinsight 还接受 `#if !defined(X)`/`#if !defined X`/`#if ! defined(X)`，且要求覆盖到文件末尾；Norn `a_default_is_no_include_guard` 把 `#ifndef M/#define M` 默认值排除在“确定定义”外。
   - 建议：严格按 B2 规范形式 + depth 0 `#pragma once`；`#if !defined(X)` 三种写法可作为等价扩展（成本低、C 头常见），其余不认；无论哪种都测“非规范不算”。

5. **宏时间线跨 include 的边界**
   - 文件内顺序（`#define`/`#undef`）一期必做；跨 include 顺序（cpp_ls `a_guarded_define...`、`undef_of_an_included_macro`，Norn `units.rs::a_condition_is_decided_by_what_was_read_before_it`）依赖 include 闭包/跨文件环境。
   - 建议：一期 `facts` 只存文件内宏事件 + guard；查询时环境由 workspace 组装（可选）；跨文件时间线明确标二期，相关测试先以“文件内等价场景”落地。

6. **匿名 union/struct 成员**
   - cinsight `scan-members` 跳过匿名成员（只保留命名内联成员 `u`）；cpp_ls `types.rs` 能通过 `U.Start.Kind` 解析匿名 union；D1 §4.3 列“C11 匿名 struct/union 成员展开”为成员解析步骤。
   - 建议：至少保留 `U` 字段及匿名成员的类型信息，使 `e.U.Start.Kind` 可解析；若一期实现成本高，就用 T5-T15 锁定 Unknown 并标 phase 2，避免把 `U` 类型丢弃。

7. **documentSymbol 是否包含死分支（Inactive）**
   - cpp_ls `outline.rs` 明确使用 written 文本，`#if 0` 内声明仍进 outline，宏生成但未写出的名字不进；`IMPLEMENTATION_MAP` 只写“当前文件文件级/嵌套符号”。
   - 建议：保留 dead 分支符号（facts 已有 guard），在 outline 中正常展示（可附 guard），与编辑者预期一致；测试见 T5-L06/L07。

8. **空结果的负声明策略**
   - cpp_ls 部分测试对“无定义/不可见”用 `Known::No`（如 b.c 不 include 时 `!Yes`）；`TEST_STRATEGY`/D2a 要求一期 `Fidelity` 最高 Indexed，`SupportsNegativeClaim` 只在 Resolved+Total，空结果只能 Partial/Unknown。
   - 建议：LSP 空结果一律带 caveat/置信度，不输出“未找到/不存在”；只有索引完整、无 parse error、无 guard Unknown 的已解析 record 成员缺失才允许 `Known::No`（且仍不宣传为编译级精确）。

9. **`recv`/成员索引键与同名 record**
    - cpp_ls/cinsight 用 parent 名或 qualname 字符串；D1 §4.3 要求 `record_id`（符号 ID）区分同名 struct 副本；B2 §5.2 要求成员元数据查询时算、不存基类闭包。
    - 建议：所有成员测试断言“按 record_id 命中”；补一个同名 `struct S` 在两文件/两匿名副本的用例（C 不同 TU 同名 struct），确认不会跨 record 串。

10. **`.h` 双 grammar 与语言选择**
    - `IMPLEMENTATION_MAP` §5.6 要求 `.h` 跟随包含者语言、独立时启发式、双 grammar 损伤比较；cpp_ls 测试主要覆盖 flags/context，没有直接覆盖双 grammar；Loom 给的是合并/回填思路（我们不无条件合并）。
    - 需补独立测试：同一 `.h` 含 C++ 关键字/宏时，主/备 grammar 损伤计数与选择；平手用 hint；结果缓存键 `(contentHash, langHint)`。

11. **`Settles` 与 Unknown 分支宏的使用点**
    - B2 §2.4 建议 `MacroFact::Settles` 标记“无论走哪支名字都定义”；cpp_ls `semantic.rs::a_macro_in_an_untaken_branch_is_still_a_macro` 说明死分支宏仍参与分类。
    - 建议：宏事实保留全部 guard 分支，分类/候选按 guard 状态降权并带原因；是否设显式 `Settles` 字段由模型复杂度决定（可先由条件结构推导）。

---

## 6. 建议的首批测试（Phase 0/1 优先级）

1. `analysis` 表驱动：T5-C01~C10（Norn `#if` 表）、T5-C05~C08、T5-E01~E05；T5-T01~T07（auto 子集/环/重声明）、T5-T11~T13。
2. `extract` golden/表驱动：T5-C11~C16、C20~C31（guard/blank/宏分类）、T5-D01~D18（声明符/声明）、T5-S01~S06（作用域树）。
3. `workspace`/`config` 组件：T5-I01~I08、I11（header context/库 root/include 顺序）。
4. `analysis` 跨文件：T5-Q01~Q05e、Q07、Q10；T5-S07~S10（成员/遮蔽/局部）；T5-Q05a~Q05e 为已确认 static 规则的必测项。
5. `lsp` 契约/e2e：T5-L01~L08（宏 hover、inactive caveat、outline、局部 highlight）；T5-E13 的 caveat 序列化。

---

实际行数：396 行（`wc -l` 实测，见文件末尾）。
