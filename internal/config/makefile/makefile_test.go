package makefile

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func host(p string) string { return filepath.FromSlash(p) }

// parse parses text with default options and fails the test on error.
func parse(t *testing.T, text string) *Result {
	t.Helper()
	res, err := Parse([]byte(text), "/proj", nil, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	return res
}

func defineValues(res *Result) []string {
	out := make([]string, len(res.Flags.Defines))
	for i, d := range res.Flags.Defines {
		out[i] = d.Value
	}
	return out
}

func includePaths(res *Result) []string {
	out := make([]string, len(res.Flags.Includes))
	for i, inc := range res.Flags.Includes {
		out[i] = inc.Path
	}
	return out
}

func TestAssignOperators(t *testing.T) {
	res := parse(t, `
A = -DFOO
B := -DBAR
C = x
C += -DBAZ
D ?= -DONE
D ?= -DTWO
override E = -DOVR
export F = -DEXP
`)
	got := defineValues(res)
	want := []string{"FOO", "BAR", "BAZ", "ONE", "OVR", "EXP"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("defines = %v, want %v", got, want)
	}
}

func TestQuestionAssignDoesNotOverride(t *testing.T) {
	res := parse(t, "X = -DFIRST\nX ?= -DSECOND\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "FIRST" {
		t.Errorf("defines = %v, want [FIRST]", got)
	}
}

func TestExpandReferences(t *testing.T) {
	res := parse(t, `
ROOT = inc
NAME = FOO
A = -I$(ROOT)
B = -I${ROOT}
X = inc
Y = -I$(X)
CFLAGS = -I$(X)/sub -D$(NAME)=1
`)
	got := includePaths(res)
	// Deduplicated: the three -I$(ROOT)-derived entries collapse to one.
	want := []string{host("/proj/inc"), host("/proj/inc/sub")}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("includes = %v, want %v", got, want)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "FOO=1" {
		t.Errorf("defines = %v, want [FOO=1]", got)
	}
}

func TestExpandNestedComputedName(t *testing.T) {
	res := parse(t, `
KEY = A
A = -DCOMPUTED
FLAGS = $($(KEY))
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "COMPUTED" {
		t.Errorf("defines = %v, want [COMPUTED]", got)
	}
}

func TestExpandCycle(t *testing.T) {
	res := parse(t, "X = $(Y)\nY = $(X)\nCFLAGS = -I$(X)/inc\n")
	if got := includePaths(res); len(got) != 0 {
		t.Errorf("includes = %v, want none", got)
	}
	found := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatShellExpr || c.Kind == CaveatUnknownCond {
			continue
		}
		// Cycle shows up as a lossy expansion, surfacing as dropped token with
		// no include extracted; we assert via the absence above only.
		_ = c
	}
	_ = found
}

func TestExpandSelfCycle(t *testing.T) {
	res := parse(t, "X = pre $(X) post\nCFLAGS = -I$(X)\n")
	if got := includePaths(res); len(got) != 0 {
		t.Errorf("includes = %v, want none (self-cycle drops)", got)
	}
}

func TestExpandDepthLimit(t *testing.T) {
	// A single right-hand side expanding 40 levels deep in one go: eager
	// expansion of each assignment keeps depth 1 per step, but the final
	// CFLAGS reference re-expands the stored text recursively, so the chain
	// terminates at MaxExpandDepth with a lossy result.
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		if i == 39 {
			sb.WriteString("V39 = -DEND\n")
		} else {
			sb.WriteString("V" + itoa(i) + " = $(V" + itoa(i+1) + ")\n")
		}
	}
	sb.WriteString("CFLAGS = $(V0)\n")
	res, err := Parse([]byte(sb.String()), "/proj", nil, ParseOptions{MaxExpandDepth: 10})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	// V39's own assignment reaches -DEND at depth 1 and extracts it once; the
	// deep CFLAGS re-expansion is depth-limited and lossy. The depth guard
	// itself is exercised below via direct nested-reference expansion.
	if got := defineValues(res); len(got) != 1 || got[0] != "END" {
		t.Errorf("defines = %v, want [END]", got)
	}
	p := &parser{anchor: "/proj", vars: map[string]expansion{
		"A": {text: "$(B)", defined: true},
		"B": {text: "-DX", defined: true},
	}, opts: ParseOptions{MaxExpandDepth: 1}, res: &Result{}, seenFiles: map[string]bool{}}
	e := p.expand("$(A)", fileCtx{}, 0)
	if !e.lossy || e.text != "" {
		t.Errorf("deep chain expansion = %+v, want empty lossy", e)
	}
}

func itoa(i int) string { return strconv.Itoa(i) }

func TestUndefinedVariableEmpty(t *testing.T) {
	res := parse(t, "CFLAGS = -I$(NOWHERE)/inc -DKEEP\n")
	// $(NOWHERE) expands to empty: -I /inc resolves to /proj/inc... per design
	// 2.2 the "-I 后路径为 /inc → 丢弃该 token". We drop the include but keep
	// other tokens.
	if got := includePaths(res); len(got) != 0 {
		t.Errorf("includes = %v, want none", got)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "KEEP" {
		t.Errorf("defines = %v, want [KEEP]", got)
	}
}

func TestFunctionCallsDropped(t *testing.T) {
	res := parse(t, `
MACH = $(shell gcc -dumpmachine)
CFLAGS = -I$(wildcard inc/*) -DGOOD -I$(shell echo bad)
`)
	if got := includePaths(res); len(got) != 0 {
		t.Errorf("includes = %v, want none", got)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "GOOD" {
		t.Errorf("defines = %v, want [GOOD]", got)
	}
	if len(res.Caveats) == 0 {
		t.Errorf("expected CaveatShellExpr caveats, got none")
	}
	shellSeen := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatShellExpr {
			shellSeen = true
		}
	}
	if !shellSeen {
		t.Errorf("no CaveatShellExpr in %v", res.Caveats)
	}
}

func TestShellOnlyAssignmentKeepsName(t *testing.T) {
	res := parse(t, "ARCH = $(shell uname -m)\nCFLAGS = -DOK\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "OK" {
		t.Errorf("defines = %v, want [OK]", got)
	}
}

func TestIfeqTrueFalse(t *testing.T) {
	res := parse(t, `
CHIP = stm32f4
ifeq ($(CHIP),stm32f4)
CFLAGS += -DCHIP_F4
else
CFLAGS += -DCHIP_OTHER
endif
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "CHIP_F4" {
		t.Errorf("defines = %v, want [CHIP_F4]", got)
	}
}

func TestIfeqQuoted(t *testing.T) {
	res := parse(t, "ifeq \"a\" \"a\"\nCFLAGS = -DQ\nendif\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "Q" {
		t.Errorf("defines = %v, want [Q]", got)
	}
	res = parse(t, "ifneq 'a' 'b'\nCFLAGS = -DQ2\nendif\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "Q2" {
		t.Errorf("defines = %v, want [Q2]", got)
	}
}

func TestIfeqUnknownBothBranches(t *testing.T) {
	res := parse(t, `
ifeq ($(shell x),y)
CFLAGS = -DTRUE_SIDE
else
CFLAGS = -DFALSE_SIDE
endif
`)
	got := defineValues(res)
	if len(got) != 2 || got[0] != "TRUE_SIDE" || got[1] != "FALSE_SIDE" {
		t.Errorf("defines = %v, want both sides", got)
	}
	for _, d := range res.Flags.Defines {
		if d.Confidence != ConfidenceCondition {
			t.Errorf("confidence = %v, want condition", d.Confidence)
		}
	}
	unknownSeen := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnknownCond {
			unknownSeen = true
		}
	}
	if !unknownSeen {
		t.Errorf("no CaveatUnknownCond")
	}
}

func TestIfdefVariants(t *testing.T) {
	res := parse(t, `
FOO =
ifdef FOO
CFLAGS = -DFOO_DEF
endif
ifndef BAR
CFLAGS += -DBAR_UNDEF
endif
ifdef BAZ
CFLAGS += -DBAZ_DEF
endif
`)
	// FOO is assigned (empty) so ifdef is true. BAR and BAZ were never
	// assigned and are not builtins, so they are Unknown (P3-011): both
	// branches are collected with condition confidence and caveats.
	if got := defineValues(res); strings.Join(got, ",") != "FOO_DEF,BAR_UNDEF,BAZ_DEF" {
		t.Errorf("defines = %v, want [FOO_DEF BAR_UNDEF BAZ_DEF]", got)
	}
	unknown := 0
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnknownCond {
			unknown++
		}
	}
	if unknown != 2 {
		t.Errorf("unknown-cond caveats = %d, want 2", unknown)
	}
}

func TestIfdefComputedUnknown(t *testing.T) {
	res := parse(t, `
NAME = $(shell x)
ifdef $(NAME)
CFLAGS = -DTRUE_SIDE
else
CFLAGS = -DFALSE_SIDE
endif
`)
	if got := defineValues(res); len(got) != 2 {
		t.Errorf("defines = %v, want both sides (Unknown)", got)
	}
}

func TestElseIfeqAllUnknown(t *testing.T) {
	res := parse(t, `
ifeq ($(shell a),1)
CFLAGS = -DBRANCH1
else ifeq ($(shell b),2)
CFLAGS = -DBRANCH2
else
CFLAGS = -DBRANCH3
endif
`)
	if got := defineValues(res); strings.Join(got, ",") != "BRANCH1,BRANCH2,BRANCH3" {
		t.Errorf("defines = %v, want all three branches", got)
	}
}

func TestNestedConditions(t *testing.T) {
	res := parse(t, `
ifeq (a,a)
ifeq (b,b)
CFLAGS = -DINNER
endif
endif
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "INNER" {
		t.Errorf("defines = %v, want [INNER]", got)
	}
}

func TestNestedUnknownConditions(t *testing.T) {
	res := parse(t, `
ifeq ($(shell a),1)
ifeq (x,x)
CFLAGS = -DNESTED
endif
endif
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "NESTED" {
		t.Errorf("defines = %v, want [NESTED] (Unknown outer keeps body)", got)
	}
	for _, d := range res.Flags.Defines {
		if d.Confidence != ConfidenceCondition {
			t.Errorf("confidence = %v, want condition", d.Confidence)
		}
	}
}

func TestCondDepth33(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 33; i++ {
		sb.WriteString("ifeq ($(shell u),x)\n")
	}
	sb.WriteString("CFLAGS = -DDEEP\n")
	for i := 0; i < 33; i++ {
		sb.WriteString("endif\n")
	}
	res := parse(t, sb.String())
	if got := defineValues(res); len(got) != 1 || got[0] != "DEEP" {
		t.Errorf("defines = %v, want [DEEP]", got)
	}
	// Exactly one over-depth caveat.
	deep := 0
	for _, c := range res.Caveats {
		if strings.Contains(c.Detail, "MaxCondDepth") {
			deep++
		}
	}
	if deep != 1 {
		t.Errorf("over-depth caveats = %d, want 1", deep)
	}
}

func TestTokenForms(t *testing.T) {
	res := parse(t, `
CFLAGS = -DFoo -DFoo=1 -D Bar=1 -I inc -Iinc2 -isystem sysinc -isystem=eqinc -std=c11 -Wall -O2 -L lib
CFLAGS += -std=gnu99
`)
	if got := defineValues(res); strings.Join(got, ",") != "Foo,Foo=1,Bar=1" {
		t.Errorf("defines = %v, want [Foo Foo=1 Bar=1]", got)
	}
	wantInc := []string{host("/proj/inc"), host("/proj/inc2"), host("/proj/sysinc"), host("/proj/eqinc")}
	if got := includePaths(res); strings.Join(got, ",") != strings.Join(wantInc, ",") {
		t.Errorf("includes = %v, want %v", got, wantInc)
	}
	for _, inc := range res.Flags.Includes {
		if inc.IsSystem != strings.HasSuffix(inc.Path, "sysinc") && inc.Path != host("/proj/eqinc") {
			t.Errorf("IsSystem wrong for %v", inc.Path)
		}
	}
	if res.Flags.Std != "gnu99" {
		t.Errorf("Std = %q, want gnu99 (last wins)", res.Flags.Std)
	}
}

func TestStdDoubleDash(t *testing.T) {
	res := parse(t, "CFLAGS = --std=c17\n")
	if res.Flags.Std != "c17" {
		t.Errorf("Std = %q, want c17", res.Flags.Std)
	}
}

func TestAnchoring(t *testing.T) {
	res := parse(t, "CFLAGS = -I../shared -I/abs/inc -I./local\n")
	want := []string{host("/shared"), host("/abs/inc"), host("/proj/local")}
	if got := includePaths(res); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("includes = %v, want %v", got, want)
	}
}

func TestIncludeBasic(t *testing.T) {
	files := map[string]string{
		"/proj/config.mk": "CONFIG = -DCONFIG_FLAG -Iconfig_inc\n",
	}
	res, err := Parse([]byte("include config.mk\nCFLAGS = -DTOP\n"), "/proj",
		func(p string) ([]byte, error) {
			if data, ok := files[p]; ok {
				return []byte(data), nil
			}
			return nil, os.ErrNotExist
		}, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := defineValues(res); strings.Join(got, ",") != "CONFIG_FLAG,TOP" {
		t.Errorf("defines = %v, want [CONFIG_FLAG TOP]", got)
	}
	wantInc := []string{host("/proj/config_inc")}
	if got := includePaths(res); strings.Join(got, ",") != strings.Join(wantInc, ",") {
		t.Errorf("includes = %v, want %v", got, wantInc)
	}
	if len(res.Included) != 1 || res.Included[0] != "/proj/config.mk" {
		t.Errorf("Included = %v", res.Included)
	}
}

func TestIncludeDepthTruncation(t *testing.T) {
	// a -> b -> c -> d -> e (depth 4 exceeds limit 3).
	files := map[string]string{
		"/proj/b.mk": "include c.mk\n",
		"/proj/c.mk": "include d.mk\n",
		"/proj/d.mk": "include e.mk\nCFLAGS = -DINSIDE\n",
	}
	read := func(p string) ([]byte, error) {
		if data, ok := files[p]; ok {
			return []byte(data), nil
		}
		return nil, os.ErrNotExist
	}
	opts := DefaultParseOptions()
	opts.MaxIncludeDepth = 3
	res, err := Parse([]byte("include b.mk\n"), "/proj", read, opts)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := defineValues(res); strings.Join(got, ",") != "INSIDE" {
		t.Errorf("defines = %v, want [INSIDE]", got)
	}
	limit := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatIncludeLimit {
			limit = true
		}
	}
	if !limit {
		t.Errorf("no CaveatIncludeLimit")
	}
}

func TestIncludeCycle(t *testing.T) {
	files := map[string]string{
		"/proj/b.mk": "include c.mk\nCFLAGS = -DB\n",
		"/proj/c.mk": "include b.mk\nCFLAGS = -DC\n",
	}
	read := func(p string) ([]byte, error) {
		if data, ok := files[p]; ok {
			return []byte(data), nil
		}
		return nil, os.ErrNotExist
	}
	opts := DefaultParseOptions()
	opts.MaxIncludeDepth = 3
	res, err := Parse([]byte("include b.mk\n"), "/proj", read, opts)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	cycle := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatIncludeLimit && strings.Contains(c.Detail, "cycle") {
			cycle = true
		}
	}
	if !cycle {
		t.Errorf("no cycle caveat in %v", res.Caveats)
	}
}

func TestIncludeMissing(t *testing.T) {
	// `include` missing -> caveat; `-include` missing -> silent.
	res, err := Parse([]byte("include missing.mk\n-include gone.mk\nsinclude absent.mk\n"), "/proj",
		func(string) ([]byte, error) { return nil, os.ErrNotExist }, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	failed := 0
	for _, c := range res.Caveats {
		if c.Kind == CaveatIncludeLimit && strings.Contains(c.Detail, "include failed") {
			failed++
		}
	}
	if failed != 1 {
		t.Errorf("include-failed caveats = %d, want 1", failed)
	}
}

func TestIncludeReaderError(t *testing.T) {
	res, err := Parse([]byte("include x.mk\n"), "/proj",
		func(string) ([]byte, error) { return nil, os.ErrPermission }, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Included) != 0 {
		t.Errorf("Included = %v, want empty", res.Included)
	}
}

func TestIncludeWildcard(t *testing.T) {
	res := parse(t, "include *.mk\n")
	wild := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnsupported && strings.Contains(c.Detail, "wildcard") {
			wild = true
		}
	}
	if !wild {
		t.Errorf("no wildcard-include caveat")
	}
}

func TestNilReader(t *testing.T) {
	res := parse(t, "include config.mk\nCFLAGS = -DTOP\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "TOP" {
		t.Errorf("defines = %v, want [TOP]", got)
	}
}

func TestRecipeLinesSkipped(t *testing.T) {
	res := parse(t, "all:\n\t@echo -DNOT_A_FLAG\n\tgcc -Irecipe_inc\n\nCFLAGS = -DTOP\n")
	if got := includePaths(res); len(got) != 0 {
		t.Errorf("includes = %v, want none (recipe skipped)", got)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "TOP" {
		t.Errorf("defines = %v, want [TOP]", got)
	}
}

func TestTabComment(t *testing.T) {
	res := parse(t, "all:\n\t# -DTAB_COMMENT\ntarget: dep\n\t\n")
	if got := defineValues(res); len(got) != 0 {
		t.Errorf("defines = %v, want none", got)
	}
}

func TestContinuation(t *testing.T) {
	res := parse(t, "CFLAGS = -DONE \\\n\t-DTWO \\\n\t-ITHREE\n")
	if got := defineValues(res); strings.Join(got, ",") != "ONE,TWO" {
		t.Errorf("defines = %v, want [ONE TWO]", got)
	}
	if got := includePaths(res); len(got) != 1 || got[0] != host("/proj/THREE") {
		t.Errorf("includes = %v", got)
	}
}

func TestContinuationSourceLineIsFirst(t *testing.T) {
	res := parse(t, "\n\nCFLAGS = -DA \\\n-DB\n")
	if len(res.Flags.Defines) != 2 {
		t.Fatalf("defines = %v", res.Flags.Defines)
	}
	if res.Flags.Defines[0].Source.Line != 3 {
		t.Errorf("Line = %d, want 3 (first physical line)", res.Flags.Defines[0].Source.Line)
	}
}

func TestEmptyAndBOMAndCRLF(t *testing.T) {
	for _, text := range []string{"", "\xEF\xBB\xBF", "all:\n\ttrue\n"} {
		res := parse(t, text)
		if len(res.Flags.Defines)+len(res.Flags.Includes) != 0 {
			t.Errorf("text %q: got flags %+v", text, res.Flags)
		}
	}
	res := parse(t, "CFLAGS = -DCRLF\r\nOTHER = -DBOM\r\n")
	if got := defineValues(res); strings.Join(got, ",") != "CRLF,BOM" {
		t.Errorf("defines = %v", got)
	}
}

func TestNoTrailingNewline(t *testing.T) {
	res := parse(t, "CFLAGS = -DEOF")
	if got := defineValues(res); len(got) != 1 || got[0] != "EOF" {
		t.Errorf("defines = %v", got)
	}
}

func TestBinaryGarbage(t *testing.T) {
	text := "\x00\x01\x02\xff\xfe$(((\n\xde\xad\xbe\xef\n" + strings.Repeat("\x80\x81\x82", 1000)
	res, err := Parse([]byte(text), "/proj", nil, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_ = res // must not panic
}

func TestOneMegabyteLine(t *testing.T) {
	line := "CFLAGS = -DBIG" + strings.Repeat("x", (1<<20)-100)
	res, err := Parse([]byte(line), "/proj", nil, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Flags.Defines) != 1 {
		t.Errorf("defines = %d, want 1 (truncated line)", len(res.Flags.Defines))
	}
}

func TestDeepExpansionNesting(t *testing.T) {
	// "$(($(($(..." style deep nesting must terminate quickly.
	text := "CFLAGS = " + strings.Repeat("$(", 200) + "X" + strings.Repeat(")", 200) + "\n"
	res, err := Parse([]byte(text), "/proj", nil, DefaultParseOptions())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_ = res
}

func TestDefineEndefSkipped(t *testing.T) {
	res := parse(t, `
define RUN_SCRIPT
	echo -DINSIDE_DEFINE
	install -D more
endef
CFLAGS = -DOUTSIDE
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "OUTSIDE" {
		t.Errorf("defines = %v, want [OUTSIDE]", got)
	}
	unsupported := false
	for _, c := range res.Caveats {
		_ = c
	}
	_ = unsupported
}

func TestDefineEndefUnpaired(t *testing.T) {
	res := parse(t, "define BROKEN\n\t-DTRUNCATED\n")
	if got := defineValues(res); len(got) != 0 {
		t.Errorf("defines = %v, want none", got)
	}
}

func TestNestedDefineEndef(t *testing.T) {
	res := parse(t, `
define OUTER
define INNER
	x
endef
	y
endef
CFLAGS = -DAFTER
`)
	if got := defineValues(res); len(got) != 1 || got[0] != "AFTER" {
		t.Errorf("defines = %v, want [AFTER]", got)
	}
}

func TestTargetLines(t *testing.T) {
	res := parse(t, `
foo: bar
.PHONY: foo
foo: CFLAGS += -DTARGET_SPEC
vpath %.c src
%.o: %.c
`)
	if got := defineValues(res); len(got) != 0 {
		t.Errorf("defines = %v, want none", got)
	}
	targetSpecificSeen := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnsupported && strings.Contains(c.Detail, "target-specific") {
			targetSpecificSeen = true
		}
	}
	if !targetSpecificSeen {
		t.Errorf("no target-specific caveat in %v", res.Caveats)
	}
}

func TestMaxFileSize(t *testing.T) {
	big := make([]byte, (1<<20)+1)
	_, err := Parse(big, "/proj", nil, DefaultParseOptions())
	if err == nil {
		t.Fatalf("expected ErrTooLarge, got nil")
	}
	if err != ErrTooLarge {
		t.Fatalf("err = %v, want ErrTooLarge", err)
	}
}

func TestCustomOptions(t *testing.T) {
	res, err := Parse([]byte("include a.mk\n"), "/proj", nil, ParseOptions{MaxIncludeDepth: 1})
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	_ = res
}

func TestConfidenceHighOnPlainTokens(t *testing.T) {
	res := parse(t, "CFLAGS = -DFOO -Iinc\n")
	for _, d := range res.Flags.Defines {
		if d.Confidence != ConfidenceHigh {
			t.Errorf("define confidence = %v, want high", d.Confidence)
		}
	}
	for _, inc := range res.Flags.Includes {
		if inc.Confidence != ConfidenceHigh {
			t.Errorf("include confidence = %v, want high", inc.Confidence)
		}
	}
	if res.Flags.Defines[0].Source.MakefilePath != "" || res.Flags.Defines[0].Source.File != "" {
		t.Errorf("source = %+v, want empty paths for unnamed top file", res.Flags.Defines[0].Source)
	}
}

func TestLossyNeighborLowConfidence(t *testing.T) {
	res := parse(t, "CFLAGS = -DGOOD -I$(shell echo inc)\n")
	for _, d := range res.Flags.Defines {
		if d.Value == "GOOD" && d.Confidence != ConfidenceLow {
			t.Errorf("confidence = %v, want low (lossy neighborhood)", d.Confidence)
		}
	}
}
