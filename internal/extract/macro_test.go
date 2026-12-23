package extract

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

func macroByName(t *testing.T, facts model.FileFacts, name string) model.Macro {
	t.Helper()
	for _, m := range facts.Macros {
		if m.Name == name {
			return m
		}
	}
	t.Fatalf("macro %q not found; have %v", name, macroNames(facts))
	return model.Macro{}
}

func macroNames(facts model.FileFacts) []string {
	out := make([]string, 0, len(facts.Macros))
	for _, m := range facts.Macros {
		out = append(out, m.Name)
	}
	return out
}

func TestMacroClassification(t *testing.T) {
	rt := testRuntime(t)
	src := `
#define EMPTY
#define OBJ 42
#define HEX 0x1F
#define NEG -3
#define STR "hi"
#define EXPR (1 << 2)
#define ALIAS OBJ
#define TYPE1 uint32_t
#define TYPE2 unsigned long
#define TYPE3 struct foo
#define UNUSED __attribute__((__unused__))
#define AU UNUSED
#define NONNULL(m) __attribute__((__nonnull__(m)))
#define PRINTF_1 NONNULL(1) AU
#define ID(x) x
#define LABEL UNUSED ;
#define EXTERN extern
#define CAT(a,b) a##b
#define STRINGIZE(x) #x
#define STMT(x) do { (x); } while (0)
#define SET_BIT(REG, BIT) ((REG) |= (BIT))
#define EMPTY_FN()
`
	facts := extractSrc(t, rt, model.LangC, src)
	cases := []struct {
		name  string
		class model.MacroClass
	}{
		{"EMPTY", model.MacroObject},
		{"OBJ", model.MacroConstant},
		{"HEX", model.MacroConstant},
		{"NEG", model.MacroConstant},
		{"STR", model.MacroValue},
		{"EXPR", model.MacroValue},
		{"ALIAS", model.MacroConstant},
		{"TYPE1", model.MacroTypeName},
		{"TYPE2", model.MacroTypeName},
		{"TYPE3", model.MacroTypeName},
		{"UNUSED", model.MacroAttribute},
		{"AU", model.MacroAttribute},
		{"NONNULL", model.MacroAttribute},
		{"PRINTF_1", model.MacroAttribute},
		{"ID", model.MacroFunction},
		{"LABEL", model.MacroOpaque},
		{"EXTERN", model.MacroOpaque},
		{"CAT", model.MacroOpaque},
		{"STRINGIZE", model.MacroOpaque},
		{"STMT", model.MacroFunction},
		{"SET_BIT", model.MacroFunction},
		{"EMPTY_FN", model.MacroFunction},
	}
	for _, tc := range cases {
		m := macroByName(t, facts, tc.name)
		if m.Class != tc.class {
			t.Errorf("macro %s class = %v, want %v (body=%q)", tc.name, m.Class, tc.class, m.Body)
		}
	}
	if m := macroByName(t, facts, "OBJ"); m.Value == nil || *m.Value != 42 {
		t.Errorf("OBJ value = %v", m.Value)
	}
	if m := macroByName(t, facts, "HEX"); m.Value == nil || *m.Value != 31 {
		t.Errorf("HEX value = %v", m.Value)
	}
	if m := macroByName(t, facts, "NEG"); m.Value == nil || *m.Value != -3 {
		t.Errorf("NEG value = %v", m.Value)
	}
	if m := macroByName(t, facts, "ALIAS"); m.Alias != "OBJ" || m.Value == nil || *m.Value != 42 {
		t.Errorf("ALIAS = %+v", m)
	}
	if m := macroByName(t, facts, "AU"); m.Alias != "UNUSED" || !containsString(m.Mods, "__attribute__") || !containsString(m.Mods, "__unused__") {
		t.Errorf("AU = %+v", m)
	}
	if m := macroByName(t, facts, "NONNULL"); !m.Variadic && len(m.Params) != 1 || m.Params[0] != "m" || !containsString(m.Mods, "__nonnull__") {
		t.Errorf("NONNULL = %+v", m)
	}
	if m := macroByName(t, facts, "PRINTF_1"); !containsString(m.Mods, "__attribute__") || !containsString(m.Mods, "__unused__") {
		t.Errorf("PRINTF_1 mods = %v", m.Mods)
	}
	if m := macroByName(t, facts, "TYPE1"); m.Body != "uint32_t" {
		t.Errorf("TYPE1 body = %q", m.Body)
	}
	// Macros also appear as SymbolMacro entries with NameSpaceMacro.
	sym := requireSymbol(t, facts, "OBJ")
	if sym.Kind != model.SymbolMacro || sym.NS != model.NameSpaceMacro {
		t.Errorf("macro symbol = %+v", sym)
	}
}

func containsString(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestMacroConflictingDefinitions(t *testing.T) {
	rt := testRuntime(t)
	// Both CONF definitions are in the same (active) guard tier: a genuine
	// conflict that stays opaque. Guard-exclusive conflicts are covered by
	// TestMacroGuardExclusiveClassification.
	src := `
#define SAME 1
#define SAME 1
#define CONF 1
#define CONF 2
`
	facts := extractSrc(t, rt, model.LangC, src)
	for _, m := range facts.Macros {
		if m.Name == "SAME" && m.Class != model.MacroConstant {
			t.Fatalf("identical redefinition SAME = %+v", m)
		}
		if m.Name == "CONF" && m.Class != model.MacroOpaque {
			t.Fatalf("conflicting CONF = %+v", m)
		}
	}
	confs := 0
	for _, m := range facts.Macros {
		if m.Name == "CONF" {
			confs++
		}
	}
	if confs != 2 {
		t.Fatalf("CONF facts = %d, want 2", confs)
	}
}

func TestMacroFunctionAndObjectFacts(t *testing.T) {
	rt := testRuntime(t)
	src := `
#define MAX(a, b) ((a) > (b) ? (a) : (b))
#define LOG(fmt, ...) log_impl(fmt, __VA_ARGS__)
#define NOARGS() 1
`
	facts := extractSrc(t, rt, model.LangC, src)
	maxM := macroByName(t, facts, "MAX")
	if maxM.Class != model.MacroFunction || len(maxM.Params) != 2 || maxM.Params[0] != "a" || maxM.Params[1] != "b" || maxM.Variadic {
		t.Fatalf("MAX = %+v", maxM)
	}
	if maxM.Body != "((a) > (b) ? (a) : (b))" {
		t.Fatalf("MAX body = %q", maxM.Body)
	}
	if maxM.Span.Len() == 0 || maxM.BodySpan.Len() == 0 {
		t.Fatalf("MAX spans = %+v body=%+v", maxM.Span, maxM.BodySpan)
	}
	logM := macroByName(t, facts, "LOG")
	if logM.Class != model.MacroFunction || len(logM.Params) != 1 || !logM.Variadic {
		t.Fatalf("LOG = %+v", logM)
	}
	noargs := macroByName(t, facts, "NOARGS")
	if noargs.Class != model.MacroFunction || len(noargs.Params) != 0 {
		t.Fatalf("NOARGS = %+v", noargs)
	}
}

func TestBlankRepairRecoversVendorDeclarations(t *testing.T) {
	rt := testRuntime(t)
	src := fixtureBytes(t, "c/vendor.c")
	facts := extractSrc(t, rt, model.LangC, string(src))
	if facts.ParseErrors != 0 {
		t.Fatalf("ParseErrors = %d, want 0 after repair; caveats=%v", facts.ParseErrors, facts.Caveats)
	}
	if hasCaveat(facts.Caveats, model.CaveatParseError) {
		t.Fatalf("unexpected parse error caveat: %v", facts.Caveats)
	}
	ccr := requireSymbol(t, facts, "CCR")
	if got := typeString(ccr.Type); got != "uint32_t" {
		t.Fatalf("CCR type = %s", got)
	}
	delay := requireSymbol(t, facts, "delay")
	if !delay.Flags.Has(model.FlagStatic) || !delay.Flags.Has(model.FlagInline) || !delay.Flags.Has(model.FlagClean) {
		t.Fatalf("delay flags = %d", delay.Flags)
	}
	if delay.Linkage != model.LinkageInternal {
		t.Fatalf("delay linkage = %v", delay.Linkage)
	}
	if got := typeString(delay.Type); got != "fn(ret=void,params=[uint32_t])" {
		t.Fatalf("delay type = %s", got)
	}
	n := requireSymbol(t, facts, "n")
	if n.Kind != model.SymbolParameter || typeString(n.Type) != "uint32_t" {
		t.Fatalf("delay param = %+v type=%s", n, typeString(n.Type))
	}
	weak := requireSymbol(t, facts, "weak_fn")
	if weak.Flags.Has(model.FlagStatic) || !weak.Flags.Has(model.FlagClean) {
		t.Fatalf("weak_fn flags = %d", weak.Flags)
	}
	for _, name := range []string{"len", "buf", "mask", "__pad"} {
		sym := requireSymbol(t, facts, name)
		if sym.Kind != model.SymbolField || !sym.Flags.Has(model.FlagClean) {
			t.Fatalf("field %s = %+v", name, sym)
		}
	}
	if got := typeString(requireSymbol(t, facts, "buf").Type); got != "ptr(char)" {
		t.Fatalf("buf type = %s", got)
	}
	if got := typeString(requireSymbol(t, facts, "mask").Type); got != "unsigned long" {
		t.Fatalf("mask type = %s", got)
	}
	for _, name := range []string{"A", "B"} {
		en := requireSymbol(t, facts, name)
		if en.Kind != model.SymbolEnumerator || !en.Flags.Has(model.FlagClean) {
			t.Fatalf("enumerator %s = %+v", name, en)
		}
	}
	// Repaired spans must point into the original bytes.
	for _, sym := range facts.Symbols {
		if !sym.NameSpan.Valid() {
			continue
		}
		got := string(src[sym.NameSpan.Start:sym.NameSpan.End])
		if got != sym.Name && sym.Kind != model.SymbolMacro && sym.Name != "" && sym.Kind != model.SymbolEnumerator {
			t.Fatalf("name span for %s points to %q in original bytes", sym.Name, got)
		}
	}
}

func TestNoRuntimeSkipsRepair(t *testing.T) {
	src := fixtureBytes(t, "c/vendor.c")
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree, err := rt.Parse(context.Background(), model.LangC, src)
	if err != nil && tree == nil {
		t.Fatalf("parse: %v", err)
	}
	defer tree.Release()
	facts, err := New(nil).Extract(context.Background(), tree, Meta{File: 1, Path: "vendor.c", Lang: model.LangC})
	if err != nil {
		t.Fatal(err)
	}
	if facts.ParseErrors == 0 || !hasCaveat(facts.Caveats, model.CaveatParseError) {
		t.Fatalf("without runtime repair should not run: errors=%d caveats=%v", facts.ParseErrors, facts.Caveats)
	}
	checkFactInvariants(t, facts, len(src))
}

func TestBlankedCopyPreservesOffsetsAndSkipsNonCode(t *testing.T) {
	src := []byte("#define __IO volatile\n/* __IO in comment */\nconst char *s = \"__IO\";\n__IO int x;\n")
	dirs := scanDirectives(src)
	defs := parseMacroDefs(dirs, src)
	blanked, toks, ok := buildBlankedCopy(src, dirs, defs)
	if !ok || len(toks) == 0 {
		t.Fatal("expected blankable macro token")
	}
	if len(blanked) != len(src) {
		t.Fatalf("length changed: %d -> %d", len(src), len(blanked))
	}
	if bytes.Count(blanked, []byte{'\n'}) != bytes.Count(src, []byte{'\n'}) {
		t.Fatal("newlines changed")
	}
	// The #define line, comment and string literal stay untouched.
	for _, keep := range []string{"#define __IO volatile", "/* __IO in comment */", "\"__IO\""} {
		if !strings.Contains(string(blanked), keep) {
			t.Fatalf("blanked copy lost %q:\n%s", keep, blanked)
		}
	}
	// The use site is blanked in place.
	useOff := bytes.Index(src, []byte("__IO int x;"))
	if useOff < 0 {
		t.Fatal("missing use site")
	}
	if string(blanked[useOff:useOff+4]) != "    " {
		t.Fatalf("use site not blanked: %q", blanked[useOff:useOff+4])
	}
	if toks[0].start != useOff || toks[0].end != useOff+4 {
		t.Fatalf("blank token = %+v, want [%d,%d)", toks[0], useOff, useOff+4)
	}
	if !containsString(toks[0].mods, "volatile") {
		t.Fatalf("blank token mods = %v", toks[0].mods)
	}
}

func TestBlankedFunctionMacroCallAndAttribute(t *testing.T) {
	src := []byte("#define NONNULL(m) __attribute__((__nonnull__(m)))\nint f(int *p) NONNULL(1);\nint g(void) __attribute__((unused));\n")
	dirs := scanDirectives(src)
	defs := parseMacroDefs(dirs, src)
	blanked, _, ok := buildBlankedCopy(src, dirs, defs)
	if !ok {
		t.Fatal("expected blanking")
	}
	if len(blanked) != len(src) {
		t.Fatalf("length changed")
	}
	// Both the macro invocation and the raw attribute are blanked in the copy.
	if strings.Contains(string(blanked), "NONNULL(1)") || strings.Contains(string(blanked), "__attribute__((unused))") {
		t.Fatalf("code was not blanked:\n%s", blanked)
	}
	if !strings.Contains(string(blanked), "#define NONNULL") {
		t.Fatalf("macro definition was blanked:\n%s", blanked)
	}
}

func TestMacroTimelineUndefAndDeadBranch(t *testing.T) {
	rt := testRuntime(t)
	src := `
#define D 1
#ifdef D
int yes_d;
#endif
#undef D
#ifdef D
int no_d;
#endif
#if 0
#define DEAD 1
#endif
#ifdef DEAD
int maybe_dead;
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	yes := requireSymbol(t, facts, "yes_d")
	no := requireSymbol(t, facts, "no_d")
	maybe := requireSymbol(t, facts, "maybe_dead")
	if facts.Guards[yes.Guard].State != model.GuardActive {
		t.Fatalf("yes_d guard = %v", facts.Guards[yes.Guard].State)
	}
	if facts.Guards[no.Guard].State != model.GuardInactive {
		t.Fatalf("no_d guard = %v", facts.Guards[no.Guard].State)
	}
	if facts.Guards[maybe.Guard].State != model.GuardUnknown {
		t.Fatalf("maybe_dead guard = %v", facts.Guards[maybe.Guard].State)
	}
	dead := macroByName(t, facts, "DEAD")
	if dead.Guard == model.NoGuard || facts.Guards[dead.Guard].State != model.GuardInactive {
		t.Fatalf("DEAD macro guard = %v", dead.Guard)
	}
	if deadSym := requireSymbol(t, facts, "DEAD"); deadSym.Kind != model.SymbolMacro || deadSym.Guard != dead.Guard {
		t.Fatalf("DEAD symbol = %+v", deadSym)
	}
}

func TestAssumeUndefinedMarksAssumed(t *testing.T) {
	rt := testRuntime(t)
	src := `
#if X
int a;
#endif
#ifndef Y
int b;
#endif
`
	plain := extractSrc(t, rt, model.LangC, src)
	for _, name := range []string{"a", "b"} {
		s := requireSymbol(t, plain, name)
		if plain.Guards[s.Guard].State != model.GuardUnknown || plain.Guards[s.Guard].Assumed {
			t.Fatalf("plain %s guard = %+v", name, plain.Guards[s.Guard])
		}
		if s.Flags.Has(model.FlagAssumed) {
			t.Fatalf("plain %s unexpectedly assumed", name)
		}
	}
	assumed := extractSrc(t, rt, model.LangC, src, WithAssumeUndefined(true))
	a := requireSymbol(t, assumed, "a")
	b := requireSymbol(t, assumed, "b")
	if assumed.Guards[a.Guard].State != model.GuardInactive || !assumed.Guards[a.Guard].Assumed {
		t.Fatalf("assumed a guard = %+v", assumed.Guards[a.Guard])
	}
	if assumed.Guards[b.Guard].State != model.GuardActive || !assumed.Guards[b.Guard].Assumed {
		t.Fatalf("assumed b guard = %+v", assumed.Guards[b.Guard])
	}
	if !b.Flags.Has(model.FlagAssumed) {
		t.Fatalf("assumed b flags = %d", b.Flags)
	}
}

func TestMacroBodySpanFromSource(t *testing.T) {
	rt := testRuntime(t)
	src := "#define MULTI(a, b) \\\n    ((a) + (b))\n#define CMT 1 /* trailing */\n"
	facts := extractSrc(t, rt, model.LangC, src)
	multi := macroByName(t, facts, "MULTI")
	if multi.Body != "((a) + (b))" {
		t.Fatalf("MULTI body = %q", multi.Body)
	}
	if !multi.BodySpan.Valid() {
		t.Fatalf("MULTI body span = %+v", multi.BodySpan)
	}
	if got := string(src[multi.BodySpan.Start:multi.BodySpan.End]); !strings.Contains(got, "((a) + (b))") {
		t.Fatalf("MULTI body span points to %q", got)
	}
	cmt := macroByName(t, facts, "CMT")
	if cmt.Body != "1" || cmt.Value == nil || *cmt.Value != 1 {
		t.Fatalf("CMT = %+v", cmt)
	}
	if got := string(src[cmt.BodySpan.Start:cmt.BodySpan.End]); got != "1" {
		t.Fatalf("CMT body span points to %q", got)
	}
}

func TestExtractConditionFunctionStillPasses(t *testing.T) {
	// Guard against accidental coupling between condition evaluation and macro
	// classification: the pure evaluator stays unchanged.
	if got := EvalCondition("1 + 1 == 2", StaticCondEnv{}, CondOptions{}); got.State != CondTrue {
		t.Fatalf("EvalCondition = %v", got.State)
	}
}

func TestMacroBodyWithCommentLikeString(t *testing.T) {
	rt := testRuntime(t)
	src := "#define URL \"http://example.com/*x*/\"\n"
	facts := extractSrc(t, rt, model.LangC, src)
	u := macroByName(t, facts, "URL")
	if u.Body != "\"http://example.com/*x*/\"" {
		t.Fatalf("URL body = %q", u.Body)
	}
	if u.Class != model.MacroValue {
		t.Fatalf("URL class = %v", u.Class)
	}
}

// Guard-exclusive definitions of the same name must not downgrade the active
// definition to MacroOpaque; lower guard tiers keep their own class so a
// hover at the inactive definition site remains usable.
func TestMacroGuardExclusiveClassification(t *testing.T) {
	rt := testRuntime(t)
	src := `
#ifdef LINUX
#define SOCK "/run/acd/rpc.sock"
#else
#define SOCK "/tmp/acd-rpc.sock"
#endif
`
	t.Run("active branch wins", func(t *testing.T) {
		facts := extractSrc(t, rt, model.LangC, src,
			WithDefines([]CondDefine{{Name: "LINUX", Body: "1"}}))
		defs := macroFactsByName(t, facts, "SOCK")
		if len(defs) != 2 {
			t.Fatalf("SOCK facts = %d, want 2", len(defs))
		}
		for _, m := range defs {
			if m.Class == model.MacroOpaque {
				t.Fatalf("guard-exclusive SOCK downgraded to opaque: %+v", m)
			}
			if m.Class != model.MacroValue {
				t.Fatalf("SOCK class = %v, want value (body=%q)", m.Class, m.Body)
			}
		}
		if defs[0].Guard == model.NoGuard || facts.Guards[defs[0].Guard].State != model.GuardActive {
			t.Fatalf("first SOCK guard = %v (%+v), want active", defs[0].Guard, facts.Guards)
		}
		if defs[1].Guard == model.NoGuard || facts.Guards[defs[1].Guard].State != model.GuardInactive {
			t.Fatalf("second SOCK guard = %v (%+v), want inactive", defs[1].Guard, facts.Guards)
		}
	})
	t.Run("unknown guard stays opaque", func(t *testing.T) {
		facts := extractSrc(t, rt, model.LangC, src)
		for _, m := range macroFactsByName(t, facts, "SOCK") {
			if m.Class != model.MacroOpaque {
				t.Fatalf("unknown-guard SOCK class = %v, want opaque (body=%q)", m.Class, m.Body)
			}
		}
	})
}

// When no definition is active, the inactive tier is compared directly.
func TestMacroInactiveConflictClassification(t *testing.T) {
	rt := testRuntime(t)
	src := `
#if 0
#define DEAD 1
#endif
#if 0
#define DEAD 2
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	defs := macroFactsByName(t, facts, "DEAD")
	if len(defs) != 2 {
		t.Fatalf("DEAD facts = %d, want 2", len(defs))
	}
	for _, m := range defs {
		if m.Class != model.MacroOpaque {
			t.Fatalf("inactive conflicting DEAD class = %v, want opaque (body=%q)", m.Class, m.Body)
		}
		if m.Guard == model.NoGuard || facts.Guards[m.Guard].State != model.GuardInactive {
			t.Fatalf("DEAD guard = %v (%+v), want inactive", m.Guard, facts.Guards)
		}
	}
}

// Same-branch conflicts inside one active guard stay opaque; a single
// inactive definition is classified individually and remains hoverable.
func TestMacroSameBranchAndSingleInactive(t *testing.T) {
	rt := testRuntime(t)
	src := `
#ifdef LINUX
#define CONFLICT 1
#define CONFLICT 2
#define SOLO 7
#else
#define ONLY_ELSE "else"
#endif
`
	t.Run("same active branch conflicts", func(t *testing.T) {
		facts := extractSrc(t, rt, model.LangC, src,
			WithDefines([]CondDefine{{Name: "LINUX", Body: "1"}}))
		for _, m := range macroFactsByName(t, facts, "CONFLICT") {
			if m.Class != model.MacroOpaque {
				t.Fatalf("same-branch CONFLICT class = %v, want opaque", m.Class)
			}
		}
	})
	t.Run("single inactive definition", func(t *testing.T) {
		facts := extractSrc(t, rt, model.LangC, src,
			WithDefines([]CondDefine{{Name: "LINUX", Body: "1"}}))
		m := macroByName(t, facts, "ONLY_ELSE")
		if m.Class != model.MacroValue {
			t.Fatalf("inactive ONLY_ELSE class = %v, want value", m.Class)
		}
		if m.Guard == model.NoGuard || facts.Guards[m.Guard].State != model.GuardInactive {
			t.Fatalf("ONLY_ELSE guard = %v, want inactive", m.Guard)
		}
	})
}

// The active definition's classification drives blanking; an inactive
// definition of the same name must not suppress a qualifier/attribute.
func TestMacroGuardBlankingUsesActiveDefinition(t *testing.T) {
	src := []byte(`
#ifdef LINUX
#define __IO volatile
#else
#define __IO int
#endif
__IO uint32_t reg;
`)
	dirs := scanDirectives(src)
	gb := buildGuards(src, dirs, false, []CondDefine{{Name: "LINUX", Body: "1"}})
	defs := parseMacroDefs(dirs, src)
	classifyMacrosWithGuards(defs, nil, &gb)
	blanked, toks, ok := buildBlankedCopy(src, dirs, defs)
	if !ok || len(toks) == 0 {
		t.Fatal("expected active qualifier definition to blank its use site")
	}
	off := bytes.Index(src, []byte("__IO uint32_t reg;"))
	if off < 0 {
		t.Fatal("missing __IO use site")
	}
	if string(blanked[off:off+4]) != "    " {
		t.Fatalf("__IO use site not blanked: %q", blanked[off:off+4])
	}
	if !containsString(toks[0].mods, "volatile") {
		t.Fatalf("blank token mods = %v, want volatile", toks[0].mods)
	}
}

func macroFactsByName(t *testing.T, facts model.FileFacts, name string) []model.Macro {
	t.Helper()
	out := make([]model.Macro, 0, 2)
	for _, m := range facts.Macros {
		if m.Name == name {
			out = append(out, m)
		}
	}
	return out
}
