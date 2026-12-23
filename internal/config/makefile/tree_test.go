package makefile

import (
	"fmt"
	"go/ast"
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mapRead(files map[string]string) ReadFunc {
	return func(p string) ([]byte, error) {
		if data, ok := files[p]; ok {
			return []byte(data), nil
		}
		return nil, os.ErrNotExist
	}
}

func parseTreeMap(t *testing.T, rootText, invDir, top string, files map[string]string, opts ParseOptions) *Result {
	t.Helper()
	res, err := ParseTree([]byte(rootText), invDir, top, mapRead(files), opts)
	if err != nil {
		t.Fatalf("ParseTree: %v", err)
	}
	return res
}

func scopeForDir(t *testing.T, res *Result, dir string) Scope {
	t.Helper()
	want := host(dir)
	for _, sc := range res.Scopes {
		if sc.Directory == want {
			return sc
		}
	}
	var dirs []string
	for _, sc := range res.Scopes {
		dirs = append(dirs, sc.Directory)
	}
	t.Fatalf("no scope for %s; scopes=%v", want, dirs)
	return Scope{}
}

func scopeDefines(sc Scope) []string {
	out := make([]string, len(sc.Flags.Defines))
	for i, d := range sc.Flags.Defines {
		out[i] = d.Value
	}
	return out
}

func scopeIncludes(sc Scope) []string {
	out := make([]string, len(sc.Flags.Includes))
	for i, inc := range sc.Flags.Includes {
		out[i] = inc.Path
	}
	return out
}

func hasString(xs []string, want string) bool {
	for _, x := range xs {
		if x == want {
			return true
		}
	}
	return false
}

func TestParseTreeScopesAndPropagation(t *testing.T) {
	files := map[string]string{
		"/proj/common.mk":     "COMMON = -DCOMMON\nPRIVATE = -DPRIVATE\nexport EXPORTED = -DEXPORTED\n",
		"/proj/sub1/Makefile": "CFLAGS += $(EXPORTED) $(PRIVATE) -DSUB1\n",
		"/proj/sub2/Makefile": "CFLAGS = -DSUB2\noverride CFLAGS += -DOVR\n",
		"/proj/sub3/Makefile": "CFLAGS += -DSUB3\n",
	}
	root := "include common.mk\nSUBDIRS = sub1 sub2 sub3\nall:\n" +
		"\t@-$(MAKE) -C sub1\n" +
		"\t+${MAKE} --directory=sub2 CFLAGS=-DCLI\n" +
		"\tcd sub3 && $(MAKE)\n"
	res := parseTreeMap(t, root, "/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 4 {
		t.Fatalf("scopes = %d, want 4: %+v", len(res.Scopes), res.Scopes)
	}
	rootScope := scopeForDir(t, res, "/proj")
	if rootScope.Makefile != host("/proj/Makefile") {
		t.Errorf("root Makefile = %q", rootScope.Makefile)
	}
	for _, want := range []string{"COMMON", "PRIVATE", "EXPORTED"} {
		if !hasString(scopeDefines(rootScope), want) {
			t.Errorf("root defines = %v, missing %s", scopeDefines(rootScope), want)
		}
	}

	sub1 := scopeForDir(t, res, "/proj/sub1")
	sub1Defs := scopeDefines(sub1)
	if !hasString(sub1Defs, "EXPORTED") || !hasString(sub1Defs, "SUB1") {
		t.Errorf("sub1 defines = %v, want EXPORTED and SUB1", sub1Defs)
	}
	if hasString(sub1Defs, "PRIVATE") || hasString(sub1Defs, "COMMON") {
		t.Errorf("sub1 inherited non-exported parent vars: %v", sub1Defs)
	}

	sub2 := scopeForDir(t, res, "/proj/sub2")
	sub2Defs := scopeDefines(sub2)
	if !hasString(sub2Defs, "CLI") || !hasString(sub2Defs, "OVR") {
		t.Errorf("sub2 defines = %v, want CLI and OVR", sub2Defs)
	}
	if hasString(sub2Defs, "SUB2") {
		t.Errorf("command-line CFLAGS override did not suppress makefile assignment: %v", sub2Defs)
	}

	sub3 := scopeForDir(t, res, "/proj/sub3")
	if sub3Defs := scopeDefines(sub3); !hasString(sub3Defs, "SUB3") || !hasString(sub3Defs, "EXPORTED") {
		t.Errorf("sub3 defines = %v, want SUB3 and EXPORTED", sub3Defs)
	}
	if sub3.Makefile != host("/proj/sub3/Makefile") {
		t.Errorf("sub3 Makefile = %q", sub3.Makefile)
	}
}

func TestExportedVariableReplaceAndAppend(t *testing.T) {
	files := map[string]string{
		"/proj/rep/Makefile": "CFLAGS = -DREPLACED\n",
		"/proj/app/Makefile": "CFLAGS += -DAPPENDED\n",
	}
	root := "export CFLAGS = -DPARENT\nall:\n\t$(MAKE) -C rep\n\t$(MAKE) -C app\n"
	res := parseTreeMap(t, root, "/proj", "Makefile", files, DefaultParseOptions())
	rep := scopeDefines(scopeForDir(t, res, "/proj/rep"))
	if hasString(rep, "PARENT") || !hasString(rep, "REPLACED") {
		t.Errorf("rep defines = %v, want REPLACED only (plain assignment overrides exported env)", rep)
	}
	app := scopeDefines(scopeForDir(t, res, "/proj/app"))
	if !hasString(app, "PARENT") || !hasString(app, "APPENDED") {
		t.Errorf("app defines = %v, want PARENT and APPENDED", app)
	}
}

func TestIncludeVariableExpansionAndCwd(t *testing.T) {
	files := map[string]string{
		"/proj/hostapd/common.mk":    "COMMON := -DCOMMON -I$(TOPDIR)/inc\n",
		"/proj/hostapd/local.mk":     "LOCAL := -DLOCAL_ROOT\n",
		"/proj/hostapd/sub/Makefile": "include local.mk\ninclude $(TOPDIR)/common.mk\nCFLAGS += -DSUB\n",
		"/proj/hostapd/sub/local.mk": "LOCAL := -DLOCAL_SUB\n",
	}
	root := "TOPDIR := $(CURDIR)\n" +
		"include $(TOPDIR)/common.mk\n" +
		"include local.mk\n" +
		"ROOTDIR := $(dir $(lastword $(MAKEFILE_LIST)))\n" +
		"CFLAGS += -I$(abspath $(ROOTDIR)../src)\n" +
		"all:\n\t$(MAKE) -C sub TOPDIR=$(TOPDIR)\n"
	res := parseTreeMap(t, root, "/proj/hostapd", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 2 {
		t.Fatalf("scopes = %d, want 2", len(res.Scopes))
	}
	rootScope := scopeForDir(t, res, "/proj/hostapd")
	rootDefs := scopeDefines(rootScope)
	if !hasString(rootDefs, "COMMON") || !hasString(rootDefs, "LOCAL_ROOT") || hasString(rootDefs, "LOCAL_SUB") {
		t.Errorf("root defines = %v", rootDefs)
	}
	rootIncs := scopeIncludes(rootScope)
	if !hasString(rootIncs, host("/proj/hostapd/inc")) || !hasString(rootIncs, host("/proj/src")) {
		t.Errorf("root includes = %v, want hostapd/inc and ../src", rootIncs)
	}

	sub := scopeForDir(t, res, "/proj/hostapd/sub")
	subDefs := scopeDefines(sub)
	if !hasString(subDefs, "LOCAL_SUB") || hasString(subDefs, "LOCAL_ROOT") ||
		!hasString(subDefs, "COMMON") || !hasString(subDefs, "SUB") {
		t.Errorf("sub defines = %v", subDefs)
	}
	subIncs := scopeIncludes(sub)
	if !hasString(subIncs, host("/proj/hostapd/inc")) {
		t.Errorf("sub includes = %v, want hostapd/inc via $(TOPDIR)/common.mk", subIncs)
	}
	if !hasString(res.Included, "/proj/hostapd/common.mk") || !hasString(res.Included, "/proj/hostapd/sub/local.mk") {
		t.Errorf("Included = %v", res.Included)
	}
}

func TestUnresolvedIncludeCaveat(t *testing.T) {
	files := map[string]string{}
	res := parseTreeMap(t, "include $(MISSING)/common.mk\n-include $(CONFIG_FILE)\nCFLAGS = -DOK\n",
		"/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Included) != 0 {
		t.Errorf("Included = %v, want empty", res.Included)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "OK" {
		t.Errorf("defines = %v, want [OK]", got)
	}
	unresolved := 0
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnsupported && strings.Contains(c.Detail, "unresolved include") {
			unresolved++
		}
	}
	if unresolved != 2 {
		t.Errorf("unresolved include caveats = %d, want 2 (%v)", unresolved, res.Caveats)
	}
}

func expandExpr(t *testing.T, expr string, vars map[string]string) string {
	t.Helper()
	p := &parser{
		anchor: "/proj/sub",
		opts:   DefaultParseOptions(),
		res:    &Result{},
		vars:   map[string]expansion{},
	}
	for k, v := range vars {
		p.vars[k] = expansion{text: v, defined: true}
	}
	exp := p.expand(expr, fileCtx{}, 0)
	if exp.lossy {
		t.Fatalf("expand(%q) unexpectedly lossy", expr)
	}
	return exp.text
}

func TestPureFunctions(t *testing.T) {
	cases := []struct {
		expr string
		want string
	}{
		{`$(subst ee,EE,feet on the street)`, "fEEt on the strEEt"},
		{`$(patsubst %.c,%.o,x.c.c bar.c)`, "x.c.o bar.o"},
		{`$(strip   a   b  )`, "a b"},
		{`$(findstring a,bcd)`, ""},
		{`$(findstring bc,abcd)`, "bc"},
		{`$(filter %.c %.s,foo.c bar.c baz.s ugh.h)`, "foo.c bar.c baz.s"},
		{`$(filter-out %.c %.s,foo.c bar.c baz.s ugh.h)`, "ugh.h"},
		{`$(sort foo bar lose foo)`, "bar foo lose"},
		{`$(word 2,foo bar baz)`, "bar"},
		{`$(wordlist 2,3,foo bar baz)`, "bar baz"},
		{`$(words foo bar baz)`, "3"},
		{`$(firstword foo bar)`, "foo"},
		{`$(lastword foo bar)`, "bar"},
		{`$(dir src/foo.c hacks)`, "src/ ./"},
		{`$(notdir src/foo.c hacks)`, "foo.c hacks"},
		{`$(suffix src/foo.c src-1.0/bar.c hacks)`, ".c .c"},
		{`$(basename src/foo.c src-1.0/bar.c hacks)`, "src/foo src-1.0/bar hacks"},
		{`$(addsuffix .c,foo bar)`, "foo.c bar.c"},
		{`$(addprefix src/,foo bar)`, "src/foo src/bar"},
		{`$(join a b,.c .o)`, "a.c b.o"},
		{`$(abspath ../src /abs/x)`, "/proj/src /abs/x"},
		{`$(if ,yes,no)`, "no"},
		{`$(if x,yes,no)`, "yes"},
		{`$(or ,,fallback)`, "fallback"},
		{`$(and a,b,c)`, "c"},
		{`$(and a,,c)`, ""},
		{`$(foreach x,a b,$(x).o)`, "a.o b.o"},
		{`$(call reverse,a,b)`, "b a"},
		{`$(call qstrip,  hi  )`, "hi"},
	}
	vars := map[string]string{
		"reverse": "$(2) $(1)",
		"qstrip":  "$(strip $(1))",
	}
	for _, tc := range cases {
		if got := expandExpr(t, tc.expr, vars); got != tc.want {
			t.Errorf("expand(%s) = %q, want %q", tc.expr, got, tc.want)
		}
	}
}

func TestShellEvalWildcardRealpathLossy(t *testing.T) {
	res := parse(t, "CFLAGS = -DOK $(shell echo x) $(eval X=1) $(wildcard *.c) $(realpath .)\n")
	if got := defineValues(res); len(got) != 1 || got[0] != "OK" {
		t.Errorf("defines = %v, want [OK]", got)
	}
	if res.Flags.Defines[0].Confidence != ConfidenceLow {
		t.Errorf("confidence = %v, want low", res.Flags.Defines[0].Confidence)
	}
	found := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatShellExpr {
			found = true
		}
	}
	if !found {
		t.Errorf("no shell-expr caveat: %v", res.Caveats)
	}
}

func TestUnknownExternalIfdefBothBranches(t *testing.T) {
	res := parse(t, `
ifdef CONFIG_X
CFLAGS += -DYES
else
CFLAGS += -DNO
endif
ifdef CURDIR
CFLAGS += -DBUILTIN
endif
KNOWN =
ifdef KNOWN
CFLAGS += -DKNOWN_SET
endif
`)
	got := defineValues(res)
	if strings.Join(got, ",") != "YES,NO,BUILTIN,KNOWN_SET" {
		t.Errorf("defines = %v, want YES,NO,BUILTIN,KNOWN_SET", got)
	}
	for _, d := range res.Flags.Defines {
		want := ConfidenceHigh
		if d.Value == "YES" || d.Value == "NO" {
			want = ConfidenceCondition
		}
		if d.Confidence != want {
			t.Errorf("define %s confidence = %v, want %v", d.Value, d.Confidence, want)
		}
	}
	unknown := 0
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnknownCond {
			unknown++
		}
	}
	if unknown != 1 {
		t.Errorf("unknown-cond caveats = %d, want 1 (%v)", unknown, res.Caveats)
	}
}

func TestTreeCycleAndDepthLimits(t *testing.T) {
	cycleFiles := map[string]string{
		"/proj/Makefile":     "all:\n\t$(MAKE) -C sub\n",
		"/proj/sub/Makefile": "all:\n\t$(MAKE) -C ..\n",
	}
	res := parseTreeMap(t, cycleFiles["/proj/Makefile"], "/proj", "Makefile", cycleFiles, DefaultParseOptions())
	if len(res.Scopes) != 2 {
		t.Fatalf("cycle scopes = %d, want 2", len(res.Scopes))
	}
	cycle := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatRecursionLimit && strings.Contains(c.Detail, "cycle") {
			cycle = true
		}
	}
	if !cycle {
		t.Errorf("no cycle caveat: %v", res.Caveats)
	}

	files := map[string]string{
		"/proj/Makefile": "all:\n\t$(MAKE) -C d1\n",
	}
	for i := 1; i <= 4; i++ {
		body := "all:\n"
		if i < 4 {
			body += fmt.Sprintf("\t$(MAKE) -C ../d%d\n", i+1)
		}
		files[fmt.Sprintf("/proj/d%d/Makefile", i)] = body
	}
	opts := DefaultParseOptions()
	opts.MaxMakeDepth = 2
	res = parseTreeMap(t, files["/proj/Makefile"], "/proj", "Makefile", files, opts)
	if len(res.Scopes) != 3 {
		t.Fatalf("depth-limited scopes = %d, want 3", len(res.Scopes))
	}
	depth := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatRecursionLimit && strings.Contains(c.Detail, "depth limit") {
			depth = true
		}
	}
	if !depth {
		t.Errorf("no depth caveat: %v", res.Caveats)
	}
}

func TestTreeFileLimitAndIncludeDepth(t *testing.T) {
	files := map[string]string{
		"/proj/a.mk": "CFLAGS += -DA\n",
		"/proj/b.mk": "CFLAGS += -DB\n",
	}
	opts := DefaultParseOptions()
	opts.MaxMakeFiles = 2
	res := parseTreeMap(t, "include a.mk\ninclude b.mk\n", "/proj", "Makefile", files, opts)
	if len(res.Included) != 1 || res.Included[0] != "/proj/a.mk" {
		t.Errorf("Included = %v, want [/proj/a.mk]", res.Included)
	}
	if got := defineValues(res); len(got) != 1 || got[0] != "A" {
		t.Errorf("defines = %v, want [A]", got)
	}
	limited := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatRecursionLimit && strings.Contains(c.Detail, "make file limit") {
			limited = true
		}
	}
	if !limited {
		t.Errorf("no make file limit caveat: %v", res.Caveats)
	}

	// Default include depth is 8: a 9-file chain stops at the 9th.
	chain := map[string]string{}
	for i := 1; i <= 9; i++ {
		next := ""
		if i < 9 {
			next = fmt.Sprintf("include a%d.mk\n", i+1)
		}
		chain[fmt.Sprintf("/proj/a%d.mk", i)] = next + fmt.Sprintf("CFLAGS += -DA%d\n", i)
	}
	res = parseTreeMap(t, "include a1.mk\n", "/proj", "Makefile", chain, DefaultParseOptions())
	if len(res.Included) != 8 {
		t.Errorf("Included = %d, want 8 (default include depth 8)", len(res.Included))
	}
	if got := defineValues(res); len(got) != 8 {
		t.Errorf("defines = %v, want 8 entries", got)
	}
}

func TestCaveatCap(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 20; i++ {
		fmt.Fprintf(&sb, "V%d = $(shell echo %d)\n", i, i)
	}
	opts := DefaultParseOptions()
	opts.MaxCaveats = 3
	res, err := Parse([]byte(sb.String()), "/proj", nil, opts)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(res.Caveats) != 3 {
		t.Errorf("caveats = %d, want cap 3", len(res.Caveats))
	}
	if len(res.Scopes) != 1 || len(res.Scopes[0].Caveats) != 3 {
		t.Errorf("scope caveats = %+v, want 3", res.Scopes)
	}
}

func TestSemanticFlagsOnly(t *testing.T) {
	res := parse(t, "CFLAGS = -O2 -fPIC -Wall -Werror -DGOOD -Iinc -isystem sys -std=gnu11 -Llib -lm\n")
	if got := defineValues(res); strings.Join(got, ",") != "GOOD" {
		t.Errorf("defines = %v, want [GOOD]", got)
	}
	if got := includePaths(res); strings.Join(got, ",") != host("/proj/inc")+","+host("/proj/sys") {
		t.Errorf("includes = %v", got)
	}
	if res.Flags.Std != "gnu11" {
		t.Errorf("Std = %q, want gnu11", res.Flags.Std)
	}
	sc := res.Scopes[0]
	if sc.Flags.Std != "gnu11" || len(sc.Flags.Defines) != 1 || len(sc.Flags.Includes) != 2 {
		t.Errorf("scope flags = %+v", sc.Flags)
	}
	if len(sc.Flags.Includes) == 2 && !sc.Flags.Includes[1].IsSystem {
		t.Errorf("second include should be -isystem: %+v", sc.Flags.Includes)
	}
}

func TestWindowsPathHandling(t *testing.T) {
	files := map[string]string{
		"C:/Proj/Makefile": "CFLAGS = -IC:/Proj/inc -I..\\shared -I$(abspath ..\\src)\n" +
			"all:\n\t$(MAKE) -C ..\\sub\n",
		"C:/sub/Makefile": "CFLAGS = -DSUBWIN -I..\\subinc\n",
	}
	root := files["C:/Proj/Makefile"]
	res := parseTreeMap(t, root, `C:\Proj`, "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 2 {
		t.Fatalf("scopes = %d, want 2: %+v", len(res.Scopes), res.Scopes)
	}
	rootScope := scopeForDir(t, res, "C:/Proj")
	rootIncs := scopeIncludes(rootScope)
	for _, want := range []string{"C:/Proj/inc", "C:/shared", "C:/src"} {
		if !hasString(rootIncs, host(want)) {
			t.Errorf("root includes = %v, missing %s", rootIncs, want)
		}
	}
	sub := scopeForDir(t, res, "C:/sub")
	if !hasString(scopeDefines(sub), "SUBWIN") {
		t.Errorf("sub defines = %v", scopeDefines(sub))
	}
	if !hasString(scopeIncludes(sub), host("C:/subinc")) {
		t.Errorf("sub includes = %v, want C:/subinc", scopeIncludes(sub))
	}
}

func TestEchoNotRecursiveAndUnresolvedDir(t *testing.T) {
	files := map[string]string{
		"/proj/fake1/Makefile": "CFLAGS = -DFAKE1\n",
		"/proj/fake2/Makefile": "CFLAGS = -DFAKE2\n",
		"/proj/fake3/Makefile": "CFLAGS = -DFAKE3\n",
	}
	root := "all:\n" +
		"\t@echo \"$(MAKE) -C fake1\"\n" +
		"\t@echo $(MAKE) -C fake2\n" +
		"\tprintf '%s\\n' \"$(MAKE) -C fake3\"\n" +
		"\t$(MAKE) -C $(UNKNOWN_DIR)\n"
	res := parseTreeMap(t, root, "/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 1 {
		t.Fatalf("echo lines were treated as recursive make: scopes=%+v", res.Scopes)
	}
	unresolved := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnsupported && strings.Contains(c.Detail, "unresolved recursive make directory") {
			unresolved = true
		}
	}
	if !unresolved {
		t.Errorf("no unresolved recursive make caveat: %v", res.Caveats)
	}
}

func TestRecursiveMakeFlagForms(t *testing.T) {
	files := map[string]string{
		"/proj/sub4/Makefile": "CFLAGS += -DSUB4\n",
		"/proj/sub5/Makefile": "CFLAGS += -DSUB5\n",
	}
	root := "all:\n\t$(MAKE) -Csub4\n\t$(MAKE) --directory sub5\n"
	res := parseTreeMap(t, root, "/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 3 {
		t.Fatalf("scopes = %d, want 3", len(res.Scopes))
	}
	if !hasString(scopeDefines(scopeForDir(t, res, "/proj/sub4")), "SUB4") {
		t.Error("sub4 not parsed")
	}
	if !hasString(scopeDefines(scopeForDir(t, res, "/proj/sub5")), "SUB5") {
		t.Error("sub5 not parsed")
	}
}

func TestDirectoryScanFallback(t *testing.T) {
	files := map[string]string{
		"/proj/sub1/Makefile": "CFLAGS += -DSUB1\n",
		"/proj/sub2/Makefile": "CFLAGS += -DSUB2\n",
	}
	root := "PRIVATE = -DPRIVATE\nall:\n\t$(MAKE) --directory=$@\n"
	opts := DefaultParseOptions()
	opts.ListDirs = func(dir string) ([]string, error) {
		if dir != "/proj" {
			t.Errorf("ListDirs called for %q", dir)
		}
		return []string{"sub1", "sub2", "empty", ".hidden", "build"}, nil
	}
	res := parseTreeMap(t, root, "/proj", "Makefile", files, opts)
	if len(res.Scopes) != 3 {
		t.Fatalf("scopes = %d, want 3 (root + 2 subdirs): %+v", len(res.Scopes), res.Scopes)
	}
	rootScope := scopeForDir(t, res, "/proj")
	if !hasString(scopeDefines(rootScope), "PRIVATE") {
		t.Errorf("root defines = %v", scopeDefines(rootScope))
	}
	for _, dir := range []string{"/proj/sub1", "/proj/sub2"} {
		sc := scopeForDir(t, res, dir)
		defs := scopeDefines(sc)
		if hasString(defs, "PRIVATE") {
			t.Errorf("%s guessed inheritance of non-exported PRIVATE: %v", dir, defs)
		}
	}
	if !hasString(scopeDefines(scopeForDir(t, res, "/proj/sub1")), "SUB1") {
		t.Error("sub1 not parsed in scan fallback")
	}
	found := false
	for _, c := range res.Caveats {
		if c.Kind == CaveatUnsupported && strings.Contains(c.Detail, "scanned subdirectories") {
			found = true
		}
	}
	if !found {
		t.Errorf("no scan fallback caveat: %v", res.Caveats)
	}
}

func TestDirectoryScanFallbackWithoutCallback(t *testing.T) {
	files := map[string]string{"/proj/sub1/Makefile": "CFLAGS += -DSUB1\n"}
	root := "all:\n\t$(MAKE) --directory=$@\n"
	res := parseTreeMap(t, root, "/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 1 {
		t.Fatalf("scopes = %d, want 1 without ListDirs", len(res.Scopes))
	}
	if len(res.Caveats) == 0 {
		t.Error("expected unresolved recursive make caveat")
	}
}

func TestSyntheticRepoFixture(t *testing.T) {
	dir := filepath.Join("testdata", "synth")
	rels := []string{
		"Makefile", "common.mk",
		filepath.Join("config", "Makefile"),
		filepath.Join("lib", "Makefile"),
		filepath.Join("apps", "Makefile"),
	}
	files := map[string]string{}
	for _, rel := range rels {
		data, err := os.ReadFile(filepath.Join(dir, rel))
		if err != nil {
			t.Fatalf("read fixture %s: %v", rel, err)
		}
		files["/proj/"+filepath.ToSlash(rel)] = string(data)
	}
	res := parseTreeMap(t, files["/proj/Makefile"], "/proj", "Makefile", files, DefaultParseOptions())
	if len(res.Scopes) != 4 {
		t.Fatalf("fixture scopes = %d, want 4", len(res.Scopes))
	}
	root := scopeForDir(t, res, "/proj")
	if len(scopeDefines(root)) != 0 || len(scopeIncludes(root)) != 0 {
		t.Errorf("root scope should have no semantic flags: %+v", root.Flags)
	}
	cfg := scopeForDir(t, res, "/proj/config")
	if !hasString(scopeDefines(cfg), "CONFIG_BOARD") || !hasString(scopeIncludes(cfg), host("/proj/config/inc")) {
		t.Errorf("config scope = %+v", cfg.Flags)
	}
	lib := scopeForDir(t, res, "/proj/lib")
	libDefs := scopeDefines(lib)
	if !hasString(libDefs, "LIB_CORE") || hasString(libDefs, "CONFIG_BOARD") {
		t.Errorf("lib defines = %v", libDefs)
	}
	if lib.Flags.Std != "gnu11" {
		t.Errorf("lib std = %q, want gnu11", lib.Flags.Std)
	}
	libIncs := scopeIncludes(lib)
	if !hasString(libIncs, host("/proj/lib/inc")) || !hasString(libIncs, host("/proj/lib/sysinc")) {
		t.Errorf("lib includes = %v", libIncs)
	}
	apps := scopeForDir(t, res, "/proj/apps")
	if !hasString(scopeDefines(apps), "APP_MAIN") || !hasString(scopeIncludes(apps), host("/proj/lib/inc")) {
		t.Errorf("apps scope = %+v", apps.Flags)
	}
	for _, sc := range res.Scopes {
		for _, d := range sc.Flags.Defines {
			if d.Value == "O2" || strings.HasPrefix(d.Value, "fPIC") {
				t.Errorf("non-semantic define leaked: %v", d.Value)
			}
		}
	}
}

// TestNoForbiddenImports keeps the parser package pure: no filesystem, exec,
// network, or database imports in non-test files, and no init functions.
func TestNoForbiddenImports(t *testing.T) {
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	forbidden := map[string]bool{
		"os": true, "os/exec": true, "io/fs": true, "database/sql": true,
		"syscall": true, "net": true, "plugin": true,
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := goparser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if forbidden[path] {
				t.Errorf("%s imports forbidden package %q", name, path)
			}
		}
		for _, decl := range f.Decls {
			if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "init" {
				t.Errorf("%s declares init()", name)
			}
		}
	}
}
