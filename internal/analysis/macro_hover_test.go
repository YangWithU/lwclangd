package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func directiveSpan(t *testing.T, src, directive string) model.Span {
	t.Helper()
	start := strings.Index(src, directive)
	if start < 0 {
		t.Fatalf("directive %q not found in source", directive)
	}
	end := strings.IndexByte(src[start:], '\n')
	if end < 0 {
		end = len(src)
	} else {
		end += start
	}
	return model.Span{Start: uint32(start), End: uint32(end)}
}

func appendMacro(t *testing.T, ff *model.FileFacts, src, directive, name string, params []string, body string, variadic bool, class model.MacroClass, guard model.GuardID) model.Macro {
	t.Helper()
	m := model.Macro{
		File:     ff.File,
		Name:     name,
		Body:     body,
		Params:   params,
		Variadic: variadic,
		Class:    class,
		Guard:    guard,
		Span:     directiveSpan(t, src, directive),
	}
	ff.Macros = append(ff.Macros, m)
	return m
}

func addMacroUse(t *testing.T, f *testFacts, file model.FileID, src, snippet, word string) uint32 {
	t.Helper()
	base := strings.Index(src, snippet)
	if base < 0 {
		t.Fatalf("snippet %q not found in source", snippet)
	}
	rel := strings.Index(src[base:], word)
	if rel < 0 {
		t.Fatalf("word %q not found in snippet %q", word, snippet)
	}
	off := base + rel
	span := model.Span{Start: uint32(off), End: uint32(off + len(word))}
	f.addOcc(file, Occurrence{Span: span, Name: word, Kind: OccurrenceMacro, NS: model.NameSpaceMacro})
	return uint32(off)
}

func hoverMarkdown(t *testing.T, e *Engine, file model.FileID, off uint32, debug bool) string {
	t.Helper()
	h, err := e.Hover(ctxBG(), Query{File: file, Offset: off, Debug: debug})
	if err != nil {
		t.Fatalf("hover: %v", err)
	}
	if h == nil {
		t.Fatal("hover returned nil")
	}
	return h.Markdown
}

func TestHoverMacroObjectChain(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A B
#define B C
#define C 42
int value = A;
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define A B", "A", nil, "B", false, model.MacroConstant, model.NoGuard)
	appendMacro(t, &ff, src, "#define B C", "B", nil, "C", false, model.MacroConstant, model.NoGuard)
	appendMacro(t, &ff, src, "#define C 42", "C", nil, "42", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff)
	off := addMacroUse(t, f, file, src, "int value = A;", "A")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, off, false)
	want := "```c\n#define A B\n```\n\nExpands to:\n```c\n42\n```\n"
	if md != want {
		t.Fatalf("default macro hover =\n%s\nwant\n%s", md, want)
	}
	for _, forbidden := range []string{"- kind:", "defined in:", "- guard:", "- origin:", "expansion steps", "expansion chain"} {
		if strings.Contains(md, forbidden) {
			t.Errorf("default hover contains metadata %q:\n%s", forbidden, md)
		}
	}

	debug := hoverMarkdown(t, e, file, off, true)
	if !strings.HasPrefix(debug, want) {
		t.Fatalf("debug hover should keep default expansion:\n%s", debug)
	}
	for _, wantDebug := range []string{
		"- kind: macro (constant)",
		"- defined in: /w/a.c",
		"- guard: active",
		"- origin: syntactic",
		"- expansion: complete",
		"- expansion steps: 3",
		"- expansion depth: 3",
		"- expansion tokens: 1",
		"- expansion truncated: false",
		"- expansion chain: A -> B -> C",
		"- expansion one-level: B",
	} {
		if !strings.Contains(debug, wantDebug) {
			t.Errorf("debug hover missing %q:\n%s", wantDebug, debug)
		}
	}
}

func TestHoverMacroSelfReferenceAndMutualRecursion(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A A
#define M1 M2
#define M2 M1
int a = A;
int m1 = M1;
int m2 = M2;
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define A A", "A", nil, "A", false, model.MacroConstant, model.NoGuard)
	appendMacro(t, &ff, src, "#define M1 M2", "M1", nil, "M2", false, model.MacroConstant, model.NoGuard)
	appendMacro(t, &ff, src, "#define M2 M1", "M2", nil, "M1", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	aOff := addMacroUse(t, f, file, src, "int a = A;", "A")
	m1Off := addMacroUse(t, f, file, src, "int m1 = M1;", "M1")
	m2Off := addMacroUse(t, f, file, src, "int m2 = M2;", "M2")
	e := newEngine(f)

	for _, tc := range []struct {
		name string
		off  uint32
		want string
	}{
		{"self", aOff, "A"},
		{"m1", m1Off, "M1"},
		{"m2", m2Off, "M2"},
	} {
		md := hoverMarkdown(t, e, file, tc.off, false)
		if !strings.Contains(md, "Expands to:\n```c\n"+tc.want+"\n```\n") {
			t.Errorf("%s hover:\n%s", tc.name, md)
		}
	}
	debug := hoverMarkdown(t, e, file, m1Off, true)
	if !strings.Contains(debug, "- expansion chain: M1 -> M2") {
		t.Fatalf("mutual recursion debug chain missing:\n%s", debug)
	}
	if !strings.Contains(debug, "- expansion one-level: M2") {
		t.Fatalf("mutual recursion debug one-level missing:\n%s", debug)
	}
}

func TestHoverMacroFunctionArgsAndNestedMacros(t *testing.T) {
	const file = model.FileID(1)
	src := `#define BIT(n) (1UL << (n))
#define SET_BIT(REG, BIT) ((REG) |= (BIT))
int x = SET_BIT(GPIOA->ODR, BIT(5));
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define BIT(n) (1UL << (n))", "BIT", []string{"n"}, "(1UL << (n))", false, model.MacroFunction, model.NoGuard)
	appendMacro(t, &ff, src, "#define SET_BIT(REG, BIT) ((REG) |= (BIT))", "SET_BIT", []string{"REG", "BIT"}, "((REG) |= (BIT))", false, model.MacroFunction, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = SET_BIT(GPIOA->ODR, BIT(5));", "SET_BIT")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, off, false)
	want := "```c\n#define SET_BIT(REG, BIT) ((REG) |= (BIT))\n```\n\nExpands to:\n```c\n((GPIOA->ODR) |= ((1UL << (5))))\n```\n"
	if md != want {
		t.Fatalf("function macro hover =\n%s\nwant\n%s", md, want)
	}
	debug := hoverMarkdown(t, e, file, off, true)
	if !strings.Contains(debug, "- expansion chain: SET_BIT -> BIT") {
		t.Fatalf("function macro debug chain missing:\n%s", debug)
	}
	if !strings.Contains(debug, "- expansion one-level: ((GPIOA->ODR) |= (BIT(5)))") {
		t.Fatalf("function macro debug one-level missing:\n%s", debug)
	}
}

func TestHoverMacroStringizeAndPaste(t *testing.T) {
	const file = model.FileID(1)
	src := `#define STR(x) #x
#define CAT(a,b) a##b
#define OBJ one
const char *s = STR(a   b);
int t = CAT(foo,bar);
int u = CAT(OBJ,2);
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define STR(x) #x", "STR", []string{"x"}, "#x", false, model.MacroOpaque, model.NoGuard)
	appendMacro(t, &ff, src, "#define CAT(a,b) a##b", "CAT", []string{"a", "b"}, "a##b", false, model.MacroOpaque, model.NoGuard)
	appendMacro(t, &ff, src, "#define OBJ one", "OBJ", nil, "one", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	strOff := addMacroUse(t, f, file, src, "const char *s = STR(a   b);", "STR")
	catOff := addMacroUse(t, f, file, src, "int t = CAT(foo,bar);", "CAT")
	catObjOff := addMacroUse(t, f, file, src, "int u = CAT(OBJ,2);", "CAT")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, strOff, false)
	if !strings.Contains(md, "Expands to:\n```c\n\"a b\"\n```\n") {
		t.Fatalf("stringize hover:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, catOff, false)
	if !strings.Contains(md, "Expands to:\n```c\nfoobar\n```\n") {
		t.Fatalf("token paste hover:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, catObjOff, false)
	if !strings.Contains(md, "Expands to:\n```c\nOBJ2\n```\n") {
		t.Fatalf("token paste operand must not be pre-expanded:\n%s", md)
	}
}

func TestHoverMacroZeroArgFunction(t *testing.T) {
	const file = model.FileID(1)
	src := `#define F() [0]
#define G(x) [x]
int x = F();
int y = G();
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define F() [0]", "F", nil, "[0]", false, model.MacroFunction, model.NoGuard)
	appendMacro(t, &ff, src, "#define G(x) [x]", "G", []string{"x"}, "[x]", false, model.MacroFunction, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	fOff := addMacroUse(t, f, file, src, "int x = F();", "F")
	gOff := addMacroUse(t, f, file, src, "int y = G();", "G")
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, fOff, false)
	if !strings.Contains(md, "```c\n#define F() [0]\n```\n") {
		t.Fatalf("zero-arg signature:\n%s", md)
	}
	if !strings.Contains(md, "Expands to:\n```c\n[0]\n```\n") {
		t.Fatalf("zero-arg expansion:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, gOff, false)
	if !strings.Contains(md, "Expands to:\n```c\n[]\n```\n") {
		t.Fatalf("one-parameter empty argument expansion:\n%s", md)
	}
}

func TestHoverMacroNestedParenthesesStringsCommentsInArgs(t *testing.T) {
	const file = model.FileID(1)
	src := `#define ID(x) x
const char *s = ID(f(1, "a,b", /* c */ 2));
int t = ID(g(1, 2));
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define ID(x) x", "ID", []string{"x"}, "x", false, model.MacroFunction, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	sOff := addMacroUse(t, f, file, src, `const char *s = ID(f(1, "a,b", /* c */ 2));`, "ID")
	tOff := addMacroUse(t, f, file, src, "int t = ID(g(1, 2));", "ID")
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, sOff, false)
	if !strings.Contains(md, `Expands to:`+"\n```c\nf(1, \"a,b\", 2)\n```\n") {
		t.Fatalf("nested argument with string/comment:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, tOff, false)
	if !strings.Contains(md, "Expands to:\n```c\ng(1, 2)\n```\n") {
		t.Fatalf("nested parentheses argument:\n%s", md)
	}
}

func TestHoverMacroVariadicUnavailable(t *testing.T) {
	const file = model.FileID(1)
	src := `#define LOG(fmt, ...) printf(fmt, __VA_ARGS__)
void f(void) { LOG("x", 1); }
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define LOG(fmt, ...) printf(fmt, __VA_ARGS__)", "LOG", []string{"fmt"}, "printf(fmt, __VA_ARGS__)", true, model.MacroFunction, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, `LOG("x", 1);`, "LOG")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, off, false)
	if !strings.Contains(md, "Expands to: unavailable (") || !strings.Contains(md, "variadic macros are not supported") {
		t.Fatalf("variadic hover:\n%s", md)
	}
	if strings.Contains(md, `printf("x", 1)`) || strings.Contains(md, "Expands to:\n```c") {
		t.Fatalf("variadic hover fabricated an expansion:\n%s", md)
	}
}

func TestHoverMacroConditionalGuard(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A 42
#define WRAP A
int x = WRAP;
int y = A;
`
	ff := fileFacts(file, "/w/a.c")
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardUnknown, Span: model.Span{Start: 0, End: 11}}}
	appendMacro(t, &ff, src, "#define A 42", "A", nil, "42", false, model.MacroConstant, 0)
	appendMacro(t, &ff, src, "#define WRAP A", "WRAP", nil, "A", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	wrapOff := addMacroUse(t, f, file, src, "int x = WRAP;", "WRAP")
	aOff := addMacroUse(t, f, file, src, "int y = A;", "A")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, wrapOff, false)
	want := "```c\n#define WRAP A\n```\n\nExpands to:\n```c\n42\n```\n_conditional: definition guard is unknown_\n"
	if md != want {
		t.Fatalf("nested conditional hover =\n%s\nwant\n%s", md, want)
	}
	debug := hoverMarkdown(t, e, file, wrapOff, true)
	if !strings.Contains(debug, "- expansion: complete, conditional") {
		t.Fatalf("conditional debug missing:\n%s", debug)
	}
	md = hoverMarkdown(t, e, file, aOff, false)
	if !strings.Contains(md, "Expands to:\n```c\n42\n```\n_conditional: definition guard is unknown_\n") {
		t.Fatalf("top-level conditional hover:\n%s", md)
	}

	// Assumed guards are conditional too, never Active.
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardUnknown, Assumed: true}}
	f2 := newTestFacts().addFile(ff).addContent(file, src)
	addMacroUse(t, f2, file, src, "int y = A;", "A")
	e2 := newEngine(f2)
	md = hoverMarkdown(t, e2, file, aOff, false)
	if !strings.Contains(md, "_conditional: definition guard is assumed_\n") {
		t.Fatalf("assumed conditional hover:\n%s", md)
	}
}

func TestHoverMacroInactiveNoExpansion(t *testing.T) {
	const file = model.FileID(1)
	src := `#define DEAD 99
#define WRAP DEAD
int x = WRAP;
`
	ff := fileFacts(file, "/w/a.c")
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardInactive, Span: model.Span{Start: 0, End: 11}}}
	dead := appendMacro(t, &ff, src, "#define DEAD 99", "DEAD", nil, "99", false, model.MacroConstant, 0)
	appendMacro(t, &ff, src, "#define WRAP DEAD", "WRAP", nil, "DEAD", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	wrapOff := addMacroUse(t, f, file, src, "int x = WRAP;", "WRAP")
	e := newEngine(f)

	// Hovering the inactive definition still shows the signature but no
	// Expands to section.
	defOff := dead.Span.Start + 2
	md := hoverMarkdown(t, e, file, defOff, false)
	if md != "```c\n#define DEAD 99\n```\n" {
		t.Fatalf("inactive definition hover =\n%s", md)
	}
	debug := hoverMarkdown(t, e, file, defOff, true)
	if !strings.Contains(debug, "- guard: inactive") || strings.Contains(debug, "Expands to:") {
		t.Fatalf("inactive debug hover:\n%s", debug)
	}

	// A nested reference to an inactive macro is not expanded.
	md = hoverMarkdown(t, e, file, wrapOff, false)
	if !strings.Contains(md, "Expands to:\n```c\nDEAD\n```\n") {
		t.Fatalf("nested inactive resolution:\n%s", md)
	}
	if strings.Contains(md, "99") {
		t.Fatalf("inactive macro expanded:\n%s", md)
	}
}

func TestHoverMacroMultipleDefinitionsUnknown(t *testing.T) {
	const cur = model.FileID(1)
	const hdrA = model.FileID(2)
	const hdrB = model.FileID(3)
	src := "int x = WIDTH;\n"
	ffCur := fileFacts(cur, "/w/a.c")
	ffCur.Includes = []model.IncludeEdge{
		{File: cur, Raw: "a.h", Resolved: hdrA, Resolution: model.ResolutionExact, Guard: model.NoGuard},
		{File: cur, Raw: "b.h", Resolved: hdrB, Resolution: model.ResolutionExact, Guard: model.NoGuard},
	}
	ffA := fileFacts(hdrA, "/w/a.h")
	appendMacro(t, &ffA, "#define WIDTH 32\n", "#define WIDTH 32", "WIDTH", nil, "32", false, model.MacroConstant, model.NoGuard)
	ffB := fileFacts(hdrB, "/w/b.h")
	appendMacro(t, &ffB, "#define WIDTH 64\n", "#define WIDTH 64", "WIDTH", nil, "64", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ffCur).addFile(ffA).addFile(ffB).addContent(cur, src)
	off := addMacroUse(t, f, cur, src, "int x = WIDTH;", "WIDTH")
	e := newEngine(f)

	md := hoverMarkdown(t, e, cur, off, false)
	if !strings.Contains(md, "\nExpands to: unknown (multiple visible definitions)\n") {
		t.Fatalf("multiple definitions hover:\n%s", md)
	}
	if strings.Contains(md, "Expands to:\n```c") {
		t.Fatalf("multiple definitions must not pick one:\n%s", md)
	}
	debug := hoverMarkdown(t, e, cur, off, true)
	if !strings.Contains(debug, "- expansion: unknown") || !strings.Contains(debug, "- expansion reason: multiple visible definitions") {
		t.Fatalf("multiple definitions debug:\n%s", debug)
	}

	// Identical definitions at the same visibility are deduplicated.
	ffB.Macros = nil
	appendMacro(t, &ffB, "#define WIDTH 32\n", "#define WIDTH 32", "WIDTH", nil, "32", false, model.MacroConstant, model.NoGuard)
	f2 := newTestFacts().addFile(ffCur).addFile(ffA).addFile(ffB).addContent(cur, src)
	addMacroUse(t, f2, cur, src, "int x = WIDTH;", "WIDTH")
	e2 := newEngine(f2)
	md = hoverMarkdown(t, e2, cur, off, false)
	if !strings.Contains(md, "Expands to:\n```c\n32\n```\n") {
		t.Fatalf("identical definitions should dedupe:\n%s", md)
	}
}

func TestHoverMacroDefinitionSiteNoExpansion(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A 1
int x = A;
`
	ff := fileFacts(file, "/w/a.c")
	m := appendMacro(t, &ff, src, "#define A 1", "A", nil, "1", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	e := newEngine(f)
	defOff := m.Span.Start + 3
	md := hoverMarkdown(t, e, file, defOff, false)
	if md != "```c\n#define A 1\n```\n" {
		t.Fatalf("definition site hover =\n%s", md)
	}
	debug := hoverMarkdown(t, e, file, defOff, true)
	if strings.Contains(debug, "Expands to:") {
		t.Fatalf("definition site debug hover has expansion:\n%s", debug)
	}
	if !strings.Contains(debug, "- expansion: none (definition site)") {
		t.Fatalf("definition site debug missing note:\n%s", debug)
	}
}

func TestHoverMacroMissingOverlayAndArgs(t *testing.T) {
	const file = model.FileID(1)
	src := `#define F(x) [x]
int a = F(1);
int b = F + 1;
int c = F(1, 2);
int d = F /* c */ (7);
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define F(x) [x]", "F", []string{"x"}, "[x]", false, model.MacroFunction, model.NoGuard)

	// No overlay content: arguments are unavailable, never fabricated.
	f := newTestFacts().addFile(ff)
	noOverlayOff := addMacroUse(t, f, file, src, "int a = F(1);", "F")
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, noOverlayOff, false)
	if !strings.Contains(md, "Expands to: unavailable (invocation arguments unavailable)") {
		t.Fatalf("missing overlay hover:\n%s", md)
	}
	if strings.Contains(md, "Expands to:\n```c") {
		t.Fatalf("missing overlay fabricated expansion:\n%s", md)
	}

	f = newTestFacts().addFile(ff).addContent(file, src)
	noCallOff := addMacroUse(t, f, file, src, "int b = F + 1;", "F")
	wrongArgsOff := addMacroUse(t, f, file, src, "int c = F(1, 2);", "F")
	commentOff := addMacroUse(t, f, file, src, "int d = F /* c */ (7);", "F")
	e = newEngine(f)

	md = hoverMarkdown(t, e, file, noCallOff, false)
	if md != "```c\n#define F(x) [x]\n```\n" {
		t.Fatalf("function macro without invocation:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, wrongArgsOff, false)
	if !strings.Contains(md, "Expands to: unavailable (") || !strings.Contains(md, "expects 1 argument") {
		t.Fatalf("argument count mismatch hover:\n%s", md)
	}
	md = hoverMarkdown(t, e, file, commentOff, false)
	if !strings.Contains(md, "Expands to:\n```c\n[7]\n```\n") {
		t.Fatalf("comment before paren hover:\n%s", md)
	}
}

func TestHoverMacroEmptyExpansion(t *testing.T) {
	const file = model.FileID(1)
	src := `#define EMPTY
int x = EMPTY;
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define EMPTY", "EMPTY", nil, "", false, model.MacroObject, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = EMPTY;", "EMPTY")
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, off, false)
	want := "```c\n#define EMPTY\n```\n\nExpands to: (empty)\n"
	if md != want {
		t.Fatalf("empty macro hover =\n%s\nwant\n%s", md, want)
	}
}

func TestHoverMacroDisplayTruncation(t *testing.T) {
	const file = model.FileID(1)
	body := strings.Repeat("abcd ", 600)
	body = strings.TrimSpace(body) // 2999 bytes
	src := "#define BIG " + body + "\nint x = BIG;\n"
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define BIG ", "BIG", nil, body, false, model.MacroObject, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = BIG;", "BIG")
	e := newEngine(f)

	md := hoverMarkdown(t, e, file, off, false)
	const marker = "Expands to:\n```c\n"
	idx := strings.Index(md, marker)
	if idx < 0 {
		t.Fatalf("expansion block missing:\n%s", md)
	}
	rest := md[idx+len(marker):]
	end := strings.Index(rest, "\n```")
	if end < 0 {
		t.Fatalf("expansion block unterminated")
	}
	text := rest[:end]
	if len(text) > macroHoverDisplayLimit {
		t.Fatalf("displayed expansion = %d bytes, want <= %d", len(text), macroHoverDisplayLimit)
	}
	if text == "" || strings.TrimSpace(strings.ReplaceAll(text, "abcd", "")) != "" {
		t.Fatalf("display truncation did not stop on a token boundary: %q", text)
	}
	if !strings.Contains(md, "_truncated: display limit (2048 bytes)_") {
		t.Fatalf("display truncation marker missing:\n%s", md)
	}

	debug := hoverMarkdown(t, e, file, off, true)
	if !strings.Contains(debug, "- expansion display truncated: true") {
		t.Fatalf("debug display truncation missing:\n%s", debug)
	}
	idx = strings.Index(debug, marker)
	rest = debug[idx+len(marker):]
	end = strings.Index(rest, "\n```")
	if end < 0 || len(rest[:end]) > macroHoverDisplayLimit {
		t.Fatalf("debug relaxed the display limit (%d bytes)", end)
	}
}

func TestHoverMacroOpaqueZeroParamUnavailable(t *testing.T) {
	const file = model.FileID(1)
	src := `#define F() a##b
int x = F();
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define F() a##b", "F", nil, "a##b", false, model.MacroOpaque, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = F();", "F")
	e := newEngine(f)
	md := hoverMarkdown(t, e, file, off, false)
	if !strings.Contains(md, "Expands to: unavailable (") || !strings.Contains(md, "zero-parameter opaque macro kind is ambiguous") {
		t.Fatalf("opaque zero-param hover:\n%s", md)
	}
}

func TestHoverMacroContextCancellation(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A 1
int x = A;
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define A 1", "A", nil, "1", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = A;", "A")
	e := newEngine(f)
	ctx, cancel := contextWithCancel()
	cancel()
	if _, err := e.Hover(ctx, Query{File: file, Offset: off}); err == nil {
		t.Fatal("cancelled hover should return an error, not a disguised unknown")
	}
}

func TestHoverMacroDoesNotMutateFacts(t *testing.T) {
	const file = model.FileID(1)
	src := `#define A B
#define B 42
int x = A;
`
	ff := fileFacts(file, "/w/a.c")
	appendMacro(t, &ff, src, "#define A B", "A", nil, "B", false, model.MacroConstant, model.NoGuard)
	appendMacro(t, &ff, src, "#define B 42", "B", nil, "42", false, model.MacroConstant, model.NoGuard)
	before := append([]model.Macro(nil), ff.Macros...)
	f := newTestFacts().addFile(ff).addContent(file, src)
	off := addMacroUse(t, f, file, src, "int x = A;", "A")
	e := newEngine(f)
	if _, err := e.Hover(ctxBG(), Query{File: file, Offset: off}); err != nil {
		t.Fatal(err)
	}
	got := f.files[file].Macros
	if len(got) != len(before) {
		t.Fatalf("facts macros changed: %d -> %d", len(before), len(got))
	}
	for i := range before {
		if got[i].Body != before[i].Body || got[i].Span != before[i].Span {
			t.Fatalf("facts macro %d mutated: %+v -> %+v", i, before[i], got[i])
		}
	}
	if occ := f.occs[file]; len(occ) != 1 {
		t.Fatalf("occurrences mutated: %+v", occ)
	}
}

func TestHoverMacroSharedCandidateOrdering(t *testing.T) {
	const cur = model.FileID(1)
	const hdr = model.FileID(2)
	src := "int x = LIMIT;\n"
	ffCur := fileFacts(cur, "/w/a.c")
	ffCur.Includes = []model.IncludeEdge{
		{File: cur, Raw: "limits.h", Resolved: hdr, Resolution: model.ResolutionExact, Guard: model.NoGuard},
	}
	// A synthetic (zero-Span) injected definition in the current file must
	// lose to the real header definition, as fixed by M0.
	ffCur.Macros = []model.Macro{{File: cur, Name: "LIMIT", Body: "synthetic", Class: model.MacroConstant, Guard: model.NoGuard}}
	ffHdr := fileFacts(hdr, "/w/limits.h")
	appendMacro(t, &ffHdr, "#define LIMIT 32\n", "#define LIMIT 32", "LIMIT", nil, "32", false, model.MacroConstant, model.NoGuard)
	f := newTestFacts().addFile(ffCur).addFile(ffHdr)
	off := addMacroUse(t, f, cur, src, "int x = LIMIT;", "LIMIT")
	e := newEngine(f)

	md := hoverMarkdown(t, e, cur, off, false)
	if !strings.Contains(md, "```c\n#define LIMIT 32\n```\n") {
		t.Fatalf("real definition should beat synthetic:\n%s", md)
	}
	if !strings.Contains(md, "Expands to:\n```c\n32\n```\n") {
		t.Fatalf("expansion should use real definition:\n%s", md)
	}
}
