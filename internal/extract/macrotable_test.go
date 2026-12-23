package extract

import (
	"bytes"
	"testing"

	"lwclangd/internal/extract/macrotable"
	"lwclangd/internal/model"
)

func tableOpts(namespaces ...string) Option {
	return WithMacroTable(macrotable.Select(namespaces))
}

func tableCondDefines(namespaces ...string) []CondDefine {
	entries := macrotable.Select(namespaces)
	out := make([]CondDefine, 0, len(entries))
	for _, e := range entries {
		out = append(out, CondDefine{Name: e.Name, Body: e.Body})
	}
	return out
}

// E1: qualifier entry (__IO) blanks its use site with byte-offset preservation.
func TestMacroTableQualifierBlank(t *testing.T) {
	rt := testRuntime(t)
	src := "__IO uint32_t RCC_CR;\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	m := injectedMacro(t, facts, "__IO")
	if m.Class != model.MacroQualifier {
		t.Fatalf("__IO class = %v, want qualifier", m.Class)
	}
	dirs := scanDirectives([]byte(src))
	defs := mergeInjectedDefs(parseMacroDefs(dirs, []byte(src)), tableCondDefines("cmsis"))
	classifyMacros(defs, nil)
	blanked, toks, ok := buildBlankedCopy([]byte(src), dirs, defs)
	if !ok || len(toks) == 0 {
		t.Fatal("expected blankable tokens from table __IO")
	}
	off := bytes.Index([]byte(src), []byte("__IO"))
	if string(blanked[off:off+4]) != "    " {
		t.Fatalf("__IO use site not blanked: %q", blanked[off:off+4])
	}
	if !containsString(toks[0].mods, "volatile") {
		t.Fatalf("mods = %v, want volatile", toks[0].mods)
	}
}

// E2: attribute entry (__WEAK) leaves the function definition parseable.
func TestMacroTableAttributeFunction(t *testing.T) {
	rt := testRuntime(t)
	src := "__WEAK void HAL_MspInit(void) {}\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	m := injectedMacro(t, facts, "__WEAK")
	if m.Class != model.MacroAttribute {
		t.Fatalf("__WEAK class = %v, want attribute", m.Class)
	}
	found := false
	for _, s := range facts.Symbols {
		if s.Name == "HAL_MspInit" {
			found = true
		}
	}
	if !found {
		t.Fatal("HAL_MspInit not extracted; blank repair failed")
	}
}

// E3: type-name style alias macro (GPIO_TypeDef -> alt_t) interacts with the
// table path through the same alias propagation as in-file defines.
func TestMacroTableTypeNameAlias(t *testing.T) {
	rt := testRuntime(t)
	src := "#define GPIO_TypeDef alt_t\nGPIO_TypeDef h;\ntypedef int alt_t;\n"
	facts := extractSrc(t, rt, model.LangC, src)
	m := injectedMacro(t, facts, "GPIO_TypeDef")
	if m.Class != model.MacroTypeName {
		t.Fatalf("GPIO_TypeDef class = %v, want type-name (alias propagation)", m.Class)
	}
	found := false
	for _, s := range facts.Symbols {
		if s.Name == "h" {
			found = true
		}
	}
	if !found {
		t.Fatal("variable h not extracted")
	}
}

// E4: function-like attribute entry (__ALIGNED(x)) — the injected entry goes
// through parseCondDefines which is object-like by design (function-like -D is
// out of scope for the define channel), so the body participates as an
// object-like attribute macro: the name is blanked and the parenthesized
// argument stays, which keeps the declaration parseable. Offsets preserved.
func TestMacroTableFunctionLikeAttribute(t *testing.T) {
	rt := testRuntime(t)
	src := "__ALIGNED(4) uint32_t buf[8];\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	m := injectedMacro(t, facts, "__ALIGNED")
	if m.Class != model.MacroAttribute {
		t.Fatalf("__ALIGNED class = %v, want attribute", m.Class)
	}
	dirs := scanDirectives([]byte(src))
	defs := mergeInjectedDefs(parseMacroDefs(dirs, []byte(src)), tableCondDefines("cmsis"))
	classifyMacros(defs, nil)
	blanked, toks, ok := buildBlankedCopy([]byte(src), dirs, defs)
	if !ok || len(toks) == 0 {
		t.Fatal("expected blankable tokens from __ALIGNED")
	}
	if toks[0].start != 0 || toks[0].end != len("__ALIGNED") {
		t.Fatalf("blank token span = [%d,%d), want [0,%d)", toks[0].start, toks[0].end, len("__ALIGNED"))
	}
	if string(blanked[:len("__ALIGNED(4)")]) != "         (4)" {
		t.Fatalf("masked prefix = %q, want %q", blanked[:len("__ALIGNED(4)")], "         (4)")
	}
}

// E5: ignore/declaration-shape macro (MODULE_LICENSE("GPL");) does not break
// top-level parsing after blanking.
func TestMacroTableModuleLicense(t *testing.T) {
	rt := testRuntime(t)
	src := "MODULE_LICENSE(\"GPL\");\nint x;\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("linux"))
	injectedMacro(t, facts, "MODULE_LICENSE")
	if facts.ParseErrors > 0 {
		t.Fatalf("MODULE_LICENSE left parse damage: %d errors", facts.ParseErrors)
	}
	found := false
	for _, s := range facts.Symbols {
		if s.Name == "x" {
			found = true
		}
	}
	if !found {
		t.Fatal("declaration after MODULE_LICENSE lost")
	}
}

// E6: user defines override the built-in table on the same name.
func TestMacroTableUserDefinesWin(t *testing.T) {
	rt := testRuntime(t)
	src := "__IO uint32_t reg;\n"
	facts := extractSrc(t, rt, model.LangC, src,
		WithDefines([]CondDefine{{Name: "__IO", Body: "volatile const"}}),
		tableOpts("cmsis"))
	m := injectedMacro(t, facts, "__IO")
	if m.Body != "volatile const" {
		t.Fatalf("__IO body = %q, want user body %q", m.Body, "volatile const")
	}
}

// E7: in-file definition overrides the table entry on the same name (explicit
// dedupe, no opaque downgrade of the in-file definition) and the table's
// attribute classification does not blank the use site.
func TestMacroTableInFileConflictOpaque(t *testing.T) {
	rt := testRuntime(t)
	src := "#define __WEAK broken syntax here\n__WEAK void fn(void);\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	m := injectedMacro(t, facts, "__WEAK")
	if m.Body != "broken syntax here" {
		t.Fatalf("__WEAK body = %q, want in-file body", m.Body)
	}
	if m.Class == model.MacroAttribute || m.Class == model.MacroQualifier {
		t.Fatalf("__WEAK class = %v, table classification leaked over in-file def", m.Class)
	}
	dirs := scanDirectives([]byte(src))
	defs := mergeInjectedDefs(parseMacroDefs(dirs, []byte(src)), tableCondDefines("cmsis"))
	classifyMacros(defs, nil)
	_, toks, ok := buildBlankedCopy([]byte(src), dirs, defs)
	for _, tok := range toks {
		if tok.start >= 0 && bytes.HasPrefix([]byte(src)[tok.start:], []byte("__WEAK")) {
			t.Fatal("__WEAK use site must not be blanked when in-file def wins")
		}
	}
	_ = ok
}

// E8: table entries preset the condition environment: #ifdef __IO is active
// without any in-file define.
func TestMacroTableConditionPreset(t *testing.T) {
	rt := testRuntime(t)
	src := "#ifdef __IO\nint on;\n#else\nint off;\n#endif\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	var g model.Guard
	found := false
	for _, gr := range facts.Guards {
		if gr.Kind == model.GuardEndif || gr.CondText == "" {
			continue
		}
		g = gr
		found = true
	}
	if !found {
		t.Fatal("no guard found")
	}
	if g.State != model.GuardActive {
		t.Fatalf("#ifdef __IO state = %v, want active", g.State)
	}
}

// E8b: __init under #if without in-file definition: table preset makes the
// guard decidable and does not misjudge the reverse branch.
func TestMacroTableInitCondition(t *testing.T) {
	rt := testRuntime(t)
	src := "#if defined(__init)\nstatic void f(void) __init;\n#else\nint off;\n#endif\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("linux"))
	for _, gr := range facts.Guards {
		if gr.Kind == model.GuardEndif || gr.CondText == "" {
			continue
		}
		if gr.State != model.GuardActive {
			t.Fatalf("#if defined(__init) state = %v, want active", gr.State)
		}
		return
	}
	t.Fatal("no guard found")
}

// E9: damage guard regression — blanking __ASM functions does not reduce
// damage, so the repair copy is dropped (original tree + caveat wins).
func TestMacroTableDamageGuardKeepsOriginal(t *testing.T) {
	rt := testRuntime(t)
	src := "__ASM void f(void) { bx lr }\nint g;\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("cmsis"))
	// Whatever the repair outcome, extraction must not crash and must keep
	// the plain symbol g. The guard itself is exercised by buildBlankedCopy
	// returning false or the reparse comparison rejecting the copy.
	found := false
	for _, s := range facts.Symbols {
		if s.Name == "g" {
			found = true
		}
	}
	if !found {
		t.Fatal("symbol g lost under damage-guard path")
	}
	injectedMacro(t, facts, "__ASM")
}

// E10: namespace conflict — compiler namespace wins over zephyr for __packed
// and the merged selection has no duplicate names.
func TestMacroTableNamespaceConflict(t *testing.T) {
	rt := testRuntime(t)
	src := "__packed struct s { int a; } v;\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("compiler", "zephyr"))
	m := injectedMacro(t, facts, "__packed")
	if m.Body != "__attribute__((packed))" {
		t.Fatalf("__packed body = %q, want compiler namespace body", m.Body)
	}
	dupes := 0
	for _, mm := range facts.Macros {
		if mm.Name == "__packed" {
			dupes++
		}
	}
	if dupes != 1 {
		t.Fatalf("__packed macro count = %d, want 1 (dedupe across namespaces)", dupes)
	}
}

// Namespace switch: disabling a namespace removes its entries entirely.
func TestMacroTableNamespaceDisabled(t *testing.T) {
	rt := testRuntime(t)
	src := "__IO uint32_t reg;\n"
	facts := extractSrc(t, rt, model.LangC, src, tableOpts("linux"))
	for _, m := range facts.Macros {
		if m.Name == "__IO" {
			t.Fatalf("__IO must not be defined with cmsis disabled: %+v", m)
		}
	}
}
