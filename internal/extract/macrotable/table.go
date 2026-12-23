// Package macrotable holds the built-in vendor macro masking table.
//
// Entries are predefined macros (name -> classification + equivalent C
// expansion) that vendor headers and kernels expect to exist but that user
// source files often reference without including the defining header. They
// flow into extraction through the same channel as user defines (D70): form
// A as synthetic macro defs for classification/blanking, form B as condition
// evaluation presets.
//
// Every entry must carry a source comment pointing at the upstream header
// (file path in the upstream repo). Entries whose exact body could not be
// confirmed against upstream are marked with a "pending-verification"
// comment; the body is still a safe parse-level equivalent but upstream
// wording may differ. See docs/MACRO_TABLE_DESIGN.md (§2, §3) for the
// inclusion rules: only parse-affecting qualifier/attribute/type-name/
// declaration-shape macros are collected; value/constant/function macros
// are covered by the existing machinery (D30) and stay out.
//
// The table is immutable source data; namespace filtering happens at merge
// time via Select.
package macrotable

import "lwclangd/internal/model"

// TableVersion identifies the table content revision. It is appended to
// extract.ExtractVersion so a table change invalidates stored facts. Bump
// this constant whenever any entry body/classification changes or entries
// are added/removed.
const TableVersion = "mt1"

// Namespace groups entries by upstream ecosystem.
type Namespace string

const (
	// NsCompiler holds compiler-keyword compatibility macros (__weak,
	// __packed, __irq ...) used across IAR/Keil/ARM toolchains and ST HAL.
	NsCompiler Namespace = "compiler"
	// NsCMSIS covers ARM CMSIS IO qualifiers and compiler abstraction macros.
	NsCMSIS Namespace = "cmsis"
	// NsLinux covers Linux kernel section/sparse annotations.
	NsLinux Namespace = "linux"
	// NsZephyr covers Zephyr RTOS attribute macros.
	NsZephyr Namespace = "zephyr"
	// NsFreeRTOS covers FreeRTOS portability macros.
	NsFreeRTOS Namespace = "freertos"
	// NsTI covers TI compiler extension keywords.
	NsTI Namespace = "ti"
	// NsIAR covers IAR compiler extension keywords.
	NsIAR Namespace = "iar"
	// NsKeil covers Keil armcc extension keywords.
	NsKeil Namespace = "keil"
)

// AllNamespaces lists namespaces in conflict-resolution order (compiler
// keyword > platform > RTOS). Select walks it in this order.
func AllNamespaces() []Namespace {
	return []Namespace{NsCompiler, NsCMSIS, NsLinux, NsZephyr, NsFreeRTOS, NsTI, NsIAR, NsKeil}
}

// Entry is one built-in predefined macro.
type Entry struct {
	// Name is the macro identifier.
	Name string
	// Class is the intended parse classification. The extraction pipeline
	// re-derives the class from Body via classifyMacros; Class documents
	// intent and is validated against the classifier by tests.
	Class model.MacroClass
	// Body is the equivalent expansion written as standard C so the
	// qualifier/attribute classifier accepts it (enable blank-and-reparse).
	// Empty body means defined-with-no-expansion (still true for defined()).
	Body string
	// Params and FunctionLike describe function-like entries. Most masking
	// entries are object-like; function-like entries must follow the same
	// blank contract as in-file function-like macros.
	Params       []string
	FunctionLike bool
}

// Namespaces returns the known namespace names as strings, in
// AllNamespaces order. Used by config validation.
func Namespaces() []string {
	all := AllNamespaces()
	out := make([]string, 0, len(all))
	for _, ns := range all {
		out = append(out, string(ns))
	}
	return out
}

// table is the source-of-truth map. Order within a namespace does not matter;
// Select deduplicates by name in AllNamespaces order (first wins).
var table = map[Namespace][]Entry{
	// Compiler-keyword compatibility macros. Sources:
	//   - ST HAL compat branch: STM32CubeF4Drivers/Inc/stm32f4xx_hal_def.h
	//     https://github.com/STMicroelectronics/stm32f4xx-hal-driver/blob/master/Inc/stm32f4xx_hal_def.h
	//   - IAR extended keywords: docs.iar.com ewarm __weak/__task/__no_init pages
	//   - Keil armcc: https://developer.arm.com/documentation/dui0375/g/Compiler-specific-Features
	NsCompiler: {
		// source: stm32f4xx_hal_def.h `#ifndef __weak / #define __weak __attribute__((weak))`
		{Name: "__weak", Class: model.MacroAttribute, Body: "__attribute__((weak))"},
		// source: stm32f4xx_hal_def.h `#define __packed __attribute__((packed))` (also armcc keyword)
		{Name: "__packed", Class: model.MacroAttribute, Body: "__attribute__((packed))"},
		// source: Keil armcc manual (dui0375) __irq keyword; parse-level empty attribute
		{Name: "__irq", Class: model.MacroAttribute, Body: "__attribute__((interrupt))"},
		// source: IAR docs __task extended keyword; parse-level approximation
		{Name: "__task", Class: model.MacroAttribute, Body: "__attribute__((noreturn))"},
		// source: IAR docs __no_init extended keyword (variable never initialized)
		{Name: "__no_init", Class: model.MacroQualifier, Body: "volatile"},
		// source: ARM Compiler armclang __attribute__((used)) via CMSIS __USED
		{Name: "__used", Class: model.MacroAttribute, Body: "__attribute__((used))"},
		// pending-verification: __monitor is an IAR keyword (interrupt-disabled region);
		// body is a parse-level approximation, exact upstream expansion not confirmed.
		// source: IAR ewarm docs __monitor extended keyword
		{Name: "__monitor", Class: model.MacroAttribute, Body: "__attribute__((interrupt))"},
	},

	// ARM CMSIS. Sources:
	//   - CMSIS_5 CMSIS/Core/Include/core_cm7.h (IO qualifiers, __IM/__OM/__IOM)
	//     https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core/Include/core_cm7.h
	//   - CMSIS_5 CMSIS/Core/Include/cmsis_gcc.h (compiler abstraction)
	//     https://github.com/ARM-software/CMSIS_5/blob/develop/CMSIS/Core/Include/cmsis_gcc.h
	//   - CMSIS_5 CMSIS/Core_A/Include/cmsis_compiler.h (cross-check)
	NsCMSIS: {
		// source: core_cm7.h `#define __IO volatile`
		{Name: "__IO", Class: model.MacroQualifier, Body: "volatile"},
		// source: core_cm7.h `#define __O volatile`
		{Name: "__O", Class: model.MacroQualifier, Body: "volatile"},
		// source: core_cm7.h `#define __I volatile const` (C branch; C++ is volatile)
		{Name: "__I", Class: model.MacroQualifier, Body: "volatile const"},
		// source: core_cm7.h `#define __IOM volatile`
		{Name: "__IOM", Class: model.MacroQualifier, Body: "volatile"},
		// source: core_cm7.h `#define __IM volatile const`
		{Name: "__IM", Class: model.MacroQualifier, Body: "volatile const"},
		// source: core_cm7.h `#define __OM volatile`
		{Name: "__OM", Class: model.MacroQualifier, Body: "volatile"},
		// source: cmsis_gcc.h `#define __ASM __asm` (kept opaque-equivalent: __asm token)
		{Name: "__ASM", Class: model.MacroOpaque, Body: "__asm"},
		// source: cmsis_gcc.h `#define __INLINE inline`
		{Name: "__INLINE", Class: model.MacroQualifier, Body: "inline"},
		// source: cmsis_gcc.h `#define __STATIC_INLINE static inline`
		{Name: "__STATIC_INLINE", Class: model.MacroQualifier, Body: "static inline"},
		// source: cmsis_gcc.h `#define __STATIC_FORCEINLINE __attribute__((always_inline)) static inline`
		{Name: "__STATIC_FORCEINLINE", Class: model.MacroQualifier, Body: "__attribute__((always_inline)) static inline"},
		// source: cmsis_gcc.h `#define __NO_RETURN __attribute__((__noreturn__))`
		{Name: "__NO_RETURN", Class: model.MacroAttribute, Body: "__attribute__((__noreturn__))"},
		// source: cmsis_gcc.h `#define __WEAK __attribute__((weak))`
		{Name: "__WEAK", Class: model.MacroAttribute, Body: "__attribute__((weak))"},
		// source: cmsis_gcc.h `#define __PACKED __attribute__((packed, aligned(1)))`
		{Name: "__PACKED", Class: model.MacroAttribute, Body: "__attribute__((packed, aligned(1)))"},
		// source: cmsis_gcc.h `#define __ALIGNED(x) __attribute__((aligned(x)))`
		{Name: "__ALIGNED", Class: model.MacroAttribute, Body: "__attribute__((aligned(x)))", Params: []string{"x"}, FunctionLike: true},
		// source: cmsis_gcc.h `#define __RESTRICT __restrict`
		{Name: "__RESTRICT", Class: model.MacroQualifier, Body: "__restrict"},
		// source: cmsis_compiler.h `#define __USED __attribute__((used))` (gcc branch)
		{Name: "__USED", Class: model.MacroAttribute, Body: "__attribute__((used))"},
	},

	// Linux kernel. Sources:
	//   - include/linux/init.h
	//     https://github.com/torvalds/linux/blob/master/include/linux/init.h
	//   - include/linux/compiler_types.h + compiler_attributes.h
	//   - include/linux/cache.h
	//   - include/linux/module.h (MODULE_* declaration-shape macros)
	NsLinux: {
		// source: init.h `#define __init __section(".init.text") __cold ...` (parse-level: section attribute)
		{Name: "__init", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".init.text\")))"},
		// source: init.h `#define __initdata __section(".init.data")`
		{Name: "__initdata", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".init.data\")))"},
		// source: init.h `#define __initconst __section(".init.rodata")`
		{Name: "__initconst", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".init.rodata\")))"},
		// source: init.h `#define __exit __section(".exit.text") __exitused __cold notrace`
		{Name: "__exit", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".exit.text\")))"},
		// source: init.h `#define __exitdata __section(".exit.data")`
		{Name: "__exitdata", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".exit.data\")))"},
		// source: init.h `#define __ref __section(".ref.text") noinline`
		{Name: "__ref", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".ref.text\")))"},
		// source: init.h `#define __refdata __section(".ref.data")`
		{Name: "__refdata", Class: model.MacroAttribute, Body: "__attribute__((__section__(\".ref.data\")))"},
		// source: compiler_types.h sparse branch `#define __iomem __attribute__((noderef, address_space(__iomem)))`;
		// non-sparse build keeps the address-space qualifier out (parse-safe volatile).
		{Name: "__iomem", Class: model.MacroQualifier, Body: "volatile"},
		// source: compiler_types.h sparse branch `#define __user __attribute__((noderef, address_space(__user)))`;
		// non-sparse build defines it empty.
		{Name: "__user", Class: model.MacroQualifier, Body: ""},
		// source: compiler_types.h sparse branch `#define __force __attribute__((force))`; non-sparse empty
		{Name: "__force", Class: model.MacroQualifier, Body: ""},
		// source: compiler_types.h sparse branch `#define __percpu __attribute__((noderef, address_space(__percpu)))`; non-sparse empty
		{Name: "__percpu", Class: model.MacroQualifier, Body: ""},
		// source: compiler_types.h sparse branch `#define __rcu __attribute__((noderef, address_space(__rcu)))`; non-sparse empty
		{Name: "__rcu", Class: model.MacroQualifier, Body: ""},
		// source: compiler_types.h sparse branch `#define __private __attribute__((noderef))`; non-sparse empty
		{Name: "__private", Class: model.MacroQualifier, Body: ""},
		// source: cache.h `#ifndef __read_mostly / #define __read_mostly` (empty on most arches)
		{Name: "__read_mostly", Class: model.MacroAttribute, Body: ""},
		// source: compiler_attributes.h `#define __always_inline inline __attribute__((__always_inline__))`
		{Name: "__always_inline", Class: model.MacroQualifier, Body: "inline __attribute__((__always_inline__))"},
		// pending-verification: noinline lives in compiler_attributes.h as `noinline`
		// (no leading underscores); __noinline is the conventional misspelling seen in
		// vendor drivers. Empty attribute is the parse-safe equivalent.
		// source: include/linux/compiler_attributes.h noinline (vendor drivers use __noinline)
		{Name: "__noinline", Class: model.MacroAttribute, Body: "__attribute__((__noinline__))"},
		// source: compiler_attributes.h `#define noinline __attribute__((__noinline__))`
		{Name: "noinline", Class: model.MacroAttribute, Body: "__attribute__((__noinline__))"},
		// source: compiler_types.h `#define __cold __attribute__((__cold__))` (gcc branch)
		{Name: "__cold", Class: model.MacroAttribute, Body: "__attribute__((__cold__))"},
		// pending-verification: __must_check confirmed in compiler_attributes.h
		// (`#define __must_check __attribute__((__warn_unused_result__))`).
		// source: include/linux/compiler_attributes.h __must_check
		{Name: "__must_check", Class: model.MacroAttribute, Body: "__attribute__((__warn_unused_result__))"},
		// source: compiler_attributes.h `#define __deprecated` (documented no-op on modern kernels)
		{Name: "__deprecated", Class: model.MacroAttribute, Body: ""},
		// source: compiler_attributes.h `#define __maybe_unused __attribute__((__unused__))`
		{Name: "__maybe_unused", Class: model.MacroAttribute, Body: "__attribute__((__unused__))"},
		// source: cache.h `#define __cacheline_aligned __section__(".data..cacheline_aligned") __aligned(...)` family;
		// aligned-only approximation is parse-safe.
		{Name: "__cacheline_aligned", Class: model.MacroAttribute, Body: "__attribute__((__aligned__(64)))"},
		// pending-verification: ____cacheline_aligned (in-struct variant) exact SMP_CACHE_BYTES
		// expansion is arch-dependent; 64 is the common L1_CACHE_BYTES parse-safe stand-in.
		// source: include/linux/cache.h ____cacheline_aligned (in-struct variant)
		{Name: "____cacheline_aligned", Class: model.MacroAttribute, Body: "__attribute__((__aligned__(64)))"},
		// pending-verification: ____cacheline_aligned_in_smp (in-struct SMP variant), same stand-in.
		// source: include/linux/cache.h ____cacheline_aligned_in_smp
		{Name: "____cacheline_aligned_in_smp", Class: model.MacroAttribute, Body: "__attribute__((__aligned__(64)))"},
		// MODULE_* macros wrap MODULE_INFO(...) which breaks top-level parsing when the
		// module header is missing; blanked as empty declaration-shape macros.
		// source: module.h `#define MODULE_LICENSE(_license) MODULE_FILE MODULE_INFO(license, _license)`
		{Name: "MODULE_LICENSE", Class: model.MacroAttribute, Body: "", Params: []string{"_license"}, FunctionLike: true},
		// source: module.h `#define MODULE_AUTHOR(_author) MODULE_INFO(author, _author)`
		{Name: "MODULE_AUTHOR", Class: model.MacroAttribute, Body: "", Params: []string{"_author"}, FunctionLike: true},
		// source: module.h `#define MODULE_DESCRIPTION(_description) MODULE_INFO(description, _description)`
		{Name: "MODULE_DESCRIPTION", Class: model.MacroAttribute, Body: "", Params: []string{"_description"}, FunctionLike: true},
		// pending-verification: MODULE_PARM_DESC confirmed present in module.h
		// (`#define MODULE_PARM_DESC(_parm, desc) MODULE_INFO(parm, desc)`); body kept empty.
		// source: include/linux/module.h MODULE_PARM_DESC
		{Name: "MODULE_PARM_DESC", Class: model.MacroAttribute, Body: "", Params: []string{"_parm", "desc"}, FunctionLike: true},
		// EXPORT_SYMBOL family: definition-shape function macros, blanked to keep
		// top-level parsing intact when module.h is absent.
		// source: module.h / export.h `#define EXPORT_SYMBOL(sym) ...`
		{Name: "EXPORT_SYMBOL", Class: model.MacroAttribute, Body: "", Params: []string{"sym"}, FunctionLike: true},
		// pending-verification: EXPORT_SYMBOL_GPL variant confirmed by name in export.h;
		// body kept empty (definition-shape, parse-level only).
		// source: include/linux/export.h EXPORT_SYMBOL_GPL
		{Name: "EXPORT_SYMBOL_GPL", Class: model.MacroAttribute, Body: "", Params: []string{"sym"}, FunctionLike: true},
	},

	// Zephyr RTOS. Sources:
	//   - include/zephyr/toolchain/gcc.h
	//     https://github.com/zephyproject-rtos/zephyr/blob/main/include/zephyr/toolchain/gcc.h
	//   - include/zephyr/linker/section_tags.h (__noinit)
	NsZephyr: {
		// source: toolchain/gcc.h `#define __packed __attribute__((__packed__))`
		{Name: "__packed", Class: model.MacroAttribute, Body: "__attribute__((__packed__))"},
		// source: toolchain/gcc.h `#define __aligned(x) __attribute__((__aligned__(x)))`
		{Name: "__aligned", Class: model.MacroAttribute, Body: "__attribute__((__aligned__(x)))", Params: []string{"x"}, FunctionLike: true},
		// source: toolchain/gcc.h `#define __unused __attribute__((__unused__))`
		{Name: "__unused", Class: model.MacroAttribute, Body: "__attribute__((__unused__))"},
		// source: toolchain/gcc.h `#define __maybe_unused __attribute__((__unused__))`
		{Name: "__maybe_unused", Class: model.MacroAttribute, Body: "__attribute__((__unused__))"},
		// source: toolchain/gcc.h `#define __deprecated __attribute__((deprecated))`
		{Name: "__deprecated", Class: model.MacroAttribute, Body: "__attribute__((deprecated))"},
		// source: toolchain/gcc.h `#define __fallthrough __attribute__((fallthrough))` (GCC>=7 branch)
		{Name: "__fallthrough", Class: model.MacroAttribute, Body: "__attribute__((fallthrough))"},
		// source: toolchain/gcc.h `#define __used __attribute__((__used__))`
		{Name: "__used", Class: model.MacroAttribute, Body: "__attribute__((__used__))"},
		// source: linker/section_tags.h `#define __noinit __in_section_unique(_NOINIT_SECTION_NAME)`;
		// section machinery is opaque, blank-to-attribute keeps member parsing intact.
		{Name: "__noinit", Class: model.MacroAttribute, Body: ""},
	},

	// FreeRTOS. Sources:
	//   - portable/GCC/ARM_CM4F/portmacro.h, portable/GCC/ARM_CR5/portmacro.h
	//     https://github.com/FreeRTOS/FreeRTOS-Kernel/blob/main/portable/GCC/ARM_CR5/portmacro.h
	NsFreeRTOS: {
		// source: ARM_CM4F portmacro.h `#define portINLINE __inline`
		{Name: "portINLINE", Class: model.MacroQualifier, Body: "inline"},
		// source: ARM_CM4F portmacro.h `#define portFORCE_INLINE inline __attribute__((always_inline))`
		{Name: "portFORCE_INLINE", Class: model.MacroQualifier, Body: "inline __attribute__((always_inline))"},
		// source: ARM_CR5 portmacro.h `#define portTASK_FUNCTION_PROTO(v,p) void v(void *p)`;
		// the void prefix is what parsing needs, so expand function-like to "void" only.
		{Name: "portTASK_FUNCTION_PROTO", Class: model.MacroAttribute, Body: "void", Params: []string{"vFunction", "pvParameters"}, FunctionLike: true},
		// source: ARM_CR5 portmacro.h `#define portTASK_FUNCTION(v,p) void v(void *p)`
		{Name: "portTASK_FUNCTION", Class: model.MacroAttribute, Body: "void", Params: []string{"vFunction", "pvParameters"}, FunctionLike: true},
	},

	// TI compiler extensions. Sources:
	//   - TI optimizing C/C++ compiler guide (C28x __interrupt, __cregister);
	//   pending-verification items were not confirmed against an accessible
	//   upstream header; bodies are parse-safe approximations.
	NsTI: {
		// pending-verification: __interrupt is a TI C28x/CCS interrupt keyword;
		// parse-level interrupt attribute approximation.
		// source: TI C28x compiler guide __interrupt keyword
		{Name: "__interrupt", Class: model.MacroAttribute, Body: "__attribute__((interrupt))"},
		// pending-verification: __cregister is a TI C28x register keyword; blanked.
		// source: TI C28x compiler guide __cregister keyword
		{Name: "__cregister", Class: model.MacroQualifier, Body: ""},
	},

	// IAR compiler extensions (beyond NsCompiler shared ones). Sources:
	//   - IAR ewarm docs: __data16, __regvar extended keywords.
	NsIAR: {
		// pending-verification: __data16 is an IAR placement keyword; blanked.
		// source: IAR ewarm docs __data16 extended keyword
		{Name: "__data16", Class: model.MacroQualifier, Body: ""},
		// pending-verification: __regvar is an IAR register-variable keyword; blanked.
		// source: IAR ewarm docs __regvar extended keyword
		{Name: "__regvar", Class: model.MacroQualifier, Body: ""},
	},

	// Keil armcc extensions (beyond NsCompiler shared ones). Sources:
	//   - Keil armcc manual dui0375: __swi function keyword.
	NsKeil: {
		// pending-verification: __swi(n) is an armcc software-interrupt function
		// keyword; function-like blank keeps the declaration parseable.
		// source: Keil armcc manual dui0375 __swi function keyword
		{Name: "__swi", Class: model.MacroAttribute, Body: "", Params: []string{"n"}, FunctionLike: true},
	},
}

// Select returns the merged entries of the enabled namespaces, deduplicated
// by name in AllNamespaces order (earlier namespace wins, matching the
// compiler > platform > RTOS conflict rule of the design doc). Namespaces not
// listed are disabled; passing every namespace (the default configuration)
// yields the full table. The returned slice is fresh; entries are shared and
// must not be mutated.
func Select(active []string) []Entry {
	if len(active) == 0 {
		return nil
	}
	enabled := make(map[Namespace]bool, len(active))
	for _, ns := range active {
		enabled[Namespace(ns)] = true
	}
	seen := make(map[string]bool, 64)
	out := make([]Entry, 0, 64)
	for _, ns := range AllNamespaces() {
		if !enabled[ns] {
			continue
		}
		for _, e := range table[ns] {
			if seen[e.Name] {
				continue
			}
			seen[e.Name] = true
			out = append(out, e)
		}
	}
	return out
}

// Count returns the number of unique entries in the full selection (names
// shared across namespaces are counted once).
func Count() int {
	return len(Select(Namespaces()))
}
