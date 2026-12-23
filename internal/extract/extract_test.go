package extract

import (
	"context"
	"crypto/sha256"
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
)

func testRuntime(t *testing.T) *gotree.Adapter {
	t.Helper()
	rt := gotree.New(parse.Config{})
	t.Cleanup(func() { _ = rt.Close() })
	return rt
}

func parseTestTree(t *testing.T, rt parse.Runtime, lang model.Lang, src string) *parse.Tree {
	t.Helper()
	tree, err := rt.Parse(context.Background(), lang, []byte(src))
	if err != nil && tree == nil {
		t.Fatalf("Parse(%v): %v", lang, err)
	}
	if tree == nil {
		t.Fatal("Parse returned nil tree")
	}
	t.Cleanup(tree.Release)
	return tree
}

func extractSrc(t *testing.T, rt parse.Runtime, lang model.Lang, src string, opts ...Option) model.FileFacts {
	t.Helper()
	tree := parseTestTree(t, rt, lang, src)
	facts, err := New(rt, opts...).Extract(context.Background(), tree, Meta{
		File:        model.ComputeFileID("test.c"),
		Path:        "test.c",
		Lang:        lang,
		ContentHash: sha256.Sum256([]byte(src)),
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	checkFactInvariants(t, facts, len(src))
	return facts
}

func checkFactInvariants(t *testing.T, facts model.FileFacts, srcLen int) {
	t.Helper()
	if len(facts.Scopes) == 0 || facts.Scopes[0].Kind != model.ScopeFile {
		t.Fatalf("facts must start with a file scope: %+v", facts.Scopes)
	}
	scopeIDs := make(map[model.ScopeID]bool, len(facts.Scopes))
	fileScopes := 0
	for _, sc := range facts.Scopes {
		scopeIDs[sc.ID] = true
		if sc.Kind == model.ScopeFile {
			fileScopes++
		}
		if sc.ID == 0 {
			t.Fatalf("zero scope ID: %+v", sc)
		}
		checkSpan(t, "scope", sc.Span, srcLen)
	}
	if fileScopes != 1 {
		t.Fatalf("file scope count = %d, want 1", fileScopes)
	}
	for _, s := range facts.Symbols {
		if s.ID == 0 {
			t.Fatalf("zero symbol ID: %+v", s)
		}
		if s.File != facts.File {
			t.Fatalf("symbol file = %d, want %d", s.File, facts.File)
		}
		checkSpan(t, "symbol "+s.Name, s.Span, srcLen)
		checkSpan(t, "name "+s.Name, s.NameSpan, srcLen)
		if s.Guard != model.NoGuard && (s.Guard < 0 || int(s.Guard) >= len(facts.Guards)) {
			t.Fatalf("symbol %s guard %d out of range %d", s.Name, s.Guard, len(facts.Guards))
		}
		if s.Scope != 0 && !scopeIDs[s.Scope] {
			t.Fatalf("symbol %s scope %d missing", s.Name, s.Scope)
		}
	}
	for _, sc := range facts.Scopes {
		if sc.Parent != 0 && !scopeIDs[sc.Parent] {
			t.Fatalf("scope %s parent %d missing", sc.Qualified, sc.Parent)
		}
	}
	for _, m := range facts.Macros {
		checkSpan(t, "macro "+m.Name, m.Span, srcLen)
		checkSpan(t, "macro body "+m.Name, m.BodySpan, srcLen)
		if m.Guard != model.NoGuard && (m.Guard < 0 || int(m.Guard) >= len(facts.Guards)) {
			t.Fatalf("macro %s guard %d out of range", m.Name, m.Guard)
		}
	}
	for i, g := range facts.Guards {
		checkSpan(t, "guard span", g.Span, srcLen)
		checkSpan(t, "guard region", g.Region, srcLen)
		if g.Parent != model.NoGuard && (g.Parent < 0 || int(g.Parent) >= len(facts.Guards)) {
			t.Fatalf("guard %d parent %d out of range", i, g.Parent)
		}
		if g.Parent != model.NoGuard && int(g.Parent) >= i {
			t.Fatalf("guard %d parent %d must be earlier", i, g.Parent)
		}
	}
	for _, inc := range facts.Includes {
		if inc.Guard != model.NoGuard && (inc.Guard < 0 || int(inc.Guard) >= len(facts.Guards)) {
			t.Fatalf("include %s guard %d out of range", inc.Raw, inc.Guard)
		}
	}
	if facts.ParseErrors < 0 {
		t.Fatalf("negative parse errors: %d", facts.ParseErrors)
	}
}

func checkSpan(t *testing.T, label string, sp model.Span, srcLen int) {
	t.Helper()
	if sp.End < sp.Start {
		t.Fatalf("%s inverted span: %+v", label, sp)
	}
	if int(sp.Start) > srcLen || int(sp.End) > srcLen {
		t.Fatalf("%s span out of bounds: %+v len=%d", label, sp, srcLen)
	}
}

func findSymbol(facts model.FileFacts, name string) (model.Symbol, bool) {
	for _, s := range facts.Symbols {
		if s.Name == name {
			return s, true
		}
	}
	return model.Symbol{}, false
}

func findSymbols(facts model.FileFacts, name string) []model.Symbol {
	out := make([]model.Symbol, 0, 2)
	for _, s := range facts.Symbols {
		if s.Name == name {
			out = append(out, s)
		}
	}
	return out
}

func requireSymbol(t *testing.T, facts model.FileFacts, name string) model.Symbol {
	t.Helper()
	s, ok := findSymbol(facts, name)
	if !ok {
		t.Fatalf("symbol %q not found; have %s", name, symbolNames(facts))
	}
	return s
}

func symbolNames(facts model.FileFacts) string {
	names := make([]string, 0, len(facts.Symbols))
	for _, s := range facts.Symbols {
		names = append(names, s.Kind.String()+":"+s.QualifiedName)
	}
	return strings.Join(names, ", ")
}

func qualString(q model.QualSet) string {
	var b strings.Builder
	if q.Has(model.QualConst) {
		b.WriteString("const ")
	}
	if q.Has(model.QualVolatile) {
		b.WriteString("volatile ")
	}
	if q.Has(model.QualRestrict) {
		b.WriteString("restrict ")
	}
	if q.Has(model.QualAtomic) {
		b.WriteString("atomic ")
	}
	return b.String()
}

func typeString(t model.Type) string {
	q := qualString(t.Quals)
	switch t.Kind {
	case model.TBuiltin:
		return q + t.Name
	case model.TNamed:
		return q + t.Name
	case model.TPointer:
		inner := "?"
		if t.Elem != nil {
			inner = typeString(*t.Elem)
		}
		if t.Quals != 0 {
			return "ptr[" + strings.TrimSpace(q) + "](" + inner + ")"
		}
		return "ptr(" + inner + ")"
	case model.TArray:
		inner := "?"
		if t.Elem != nil {
			inner = typeString(*t.Elem)
		}
		return "array(" + inner + ")"
	case model.TReference:
		inner := "?"
		if t.Elem != nil {
			inner = typeString(*t.Elem)
		}
		return "ref(" + inner + ")"
	case model.TFunction:
		ret := "?"
		if t.Ret != nil {
			ret = typeString(*t.Ret)
		}
		params := make([]string, 0, len(t.Params))
		for _, p := range t.Params {
			params = append(params, typeString(p))
		}
		out := "fn(ret=" + ret + ",params=[" + strings.Join(params, ",") + "]"
		if t.Variadic {
			out += ",variadic"
		}
		return out + ")"
	default:
		return "unknown(" + t.UnknownWhy.String() + ")"
	}
}

func TestDeclaratorShapes(t *testing.T) {
	rt := testRuntime(t)
	cases := []struct {
		name string
		src  string
		kind model.SymbolKind
		typ  string
	}{
		{"a", "int *a[10];", model.SymbolVariable, "array(ptr(int))"},
		{"p", "int (*p)[10];", model.SymbolVariable, "ptr(array(int))"},
		{"fp", "int (*fp)(int);", model.SymbolVariable, "ptr(fn(ret=int,params=[int]))"},
		{"f", "int *f(int);", model.SymbolFunction, "fn(ret=ptr(int),params=[int])"},
		{"signal_like", "void (*signal_like(int sig))(int);", model.SymbolFunction, "fn(ret=ptr(fn(ret=void,params=[int])),params=[int])"},
		{"handlers", "int (*handlers[4])(void);", model.SymbolVariable, "array(ptr(fn(ret=int,params=[])))"},
		{"f2", "int *f2(int a, char *b, ...);", model.SymbolFunction, "fn(ret=ptr(int),params=[int,ptr(char)],variadic)"},
		{"pp", "int **pp;", model.SymbolVariable, "ptr(ptr(int))"},
		{"cp", "const int *cp;", model.SymbolVariable, "ptr(const int)"},
		{"pc", "int * const pc;", model.SymbolVariable, "ptr[const](int)"},
		{"rp", "int * restrict rp;", model.SymbolVariable, "ptr[restrict](int)"},
		{"cb", "int (*cb)(void *);", model.SymbolField, "ptr(fn(ret=int,params=[ptr(void)]))"},
		{"cb", "int (*cb)(void);", model.SymbolField, "ptr(fn(ret=int,params=[]))"},
		{"f", "void f(void);", model.SymbolFunction, "fn(ret=void,params=[])"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := tc.src
			if tc.kind == model.SymbolField {
				src = "struct S { " + tc.src + " };"
			}
			facts := extractSrc(t, rt, model.LangC, src)
			sym := requireSymbol(t, facts, tc.name)
			if sym.Kind != tc.kind {
				t.Fatalf("%s kind = %v, want %v", tc.name, sym.Kind, tc.kind)
			}
			if got := typeString(sym.Type); got != tc.typ {
				t.Fatalf("%s type = %s, want %s", tc.name, got, tc.typ)
			}
		})
	}
}

func TestSymbolKindsAndFlags(t *testing.T) {
	rt := testRuntime(t)
	src := `
static int counter;
extern const char *g_name;
unsigned char table[16] = {0};
int a, b;
static int helper(int local) { int inner; return local + inner; }
inline int inl(void) { return 1; }
typedef int myint;
struct S { int field; };
union U { int i; float f; };
enum Color { RED = 1, GREEN };
int prototype(int x);
`
	facts := extractSrc(t, rt, model.LangC, src)

	counter := requireSymbol(t, facts, "counter")
	if counter.Kind != model.SymbolVariable || !counter.Flags.Has(model.FlagStatic) || counter.Linkage != model.LinkageInternal {
		t.Fatalf("counter = %+v", counter)
	}
	gname := requireSymbol(t, facts, "g_name")
	if gname.Kind != model.SymbolVariable || !gname.Flags.Has(model.FlagExtern) || !gname.Flags.Has(model.FlagDeclaration) || gname.Linkage != model.LinkageExternal {
		t.Fatalf("g_name = %+v", gname)
	}
	if !gname.Type.IsUnknown() && gname.Type.Kind != model.TPointer {
		t.Fatalf("g_name type = %s", typeString(gname.Type))
	}
	table := requireSymbol(t, facts, "table")
	if table.Kind != model.SymbolVariable || !table.Flags.Has(model.FlagDefinition) || !table.Flags.Has(model.FlagClean) {
		t.Fatalf("table = %+v", table)
	}
	if got := typeString(table.Type); got != "array(unsigned char)" {
		t.Fatalf("table type = %s", got)
	}
	if len(findSymbols(facts, "a")) != 1 || len(findSymbols(facts, "b")) != 1 {
		t.Fatalf("multi declarators missing: %s", symbolNames(facts))
	}
	helper := requireSymbol(t, facts, "helper")
	if helper.Kind != model.SymbolFunction || !helper.Flags.Has(model.FlagDefinition) || !helper.Flags.Has(model.FlagStatic) {
		t.Fatalf("helper = %+v", helper)
	}
	local := requireSymbol(t, facts, "local")
	if local.Kind != model.SymbolParameter || !local.Flags.Has(model.FlagLocal) {
		t.Fatalf("local = %+v", local)
	}
	inner := requireSymbol(t, facts, "inner")
	if inner.Kind != model.SymbolVariable || !inner.Flags.Has(model.FlagLocal) {
		t.Fatalf("inner = %+v", inner)
	}
	inl := requireSymbol(t, facts, "inl")
	if !inl.Flags.Has(model.FlagInline) {
		t.Fatalf("inl flags = %d", inl.Flags)
	}
	myint := requireSymbol(t, facts, "myint")
	if myint.Kind != model.SymbolTypedef || typeString(myint.Type) != "int" {
		t.Fatalf("myint = %+v type=%s", myint, typeString(myint.Type))
	}
	s := requireSymbol(t, facts, "S")
	if s.Kind != model.SymbolStruct || s.NS != model.NameSpaceTag {
		t.Fatalf("S = %+v", s)
	}
	field := requireSymbol(t, facts, "field")
	if field.Kind != model.SymbolField || field.NS != model.NameSpaceMember || field.ScopePath != "S" {
		t.Fatalf("field = %+v", field)
	}
	u := requireSymbol(t, facts, "U")
	if u.Kind != model.SymbolUnion {
		t.Fatalf("U = %+v", u)
	}
	color := requireSymbol(t, facts, "Color")
	if color.Kind != model.SymbolEnum || color.NS != model.NameSpaceTag {
		t.Fatalf("Color = %+v", color)
	}
	red := requireSymbol(t, facts, "RED")
	if red.Kind != model.SymbolEnumerator || red.ScopePath != "Color" || red.QualifiedName != "Color::RED" {
		t.Fatalf("RED = %+v", red)
	}
	proto := requireSymbol(t, facts, "prototype")
	if proto.Kind != model.SymbolFunction || !proto.Flags.Has(model.FlagDeclaration) || proto.Flags.Has(model.FlagDefinition) {
		t.Fatalf("prototype = %+v", proto)
	}
	px := requireSymbol(t, facts, "x")
	if px.Kind != model.SymbolParameter || !px.Flags.Has(model.FlagLocal) {
		t.Fatalf("prototype param x = %+v", px)
	}
	if proto.Linkage != model.LinkageExternal {
		t.Fatalf("prototype linkage = %v", proto.Linkage)
	}
	// Symbols must be in source order.
	for i := 1; i < len(facts.Symbols); i++ {
		if facts.Symbols[i-1].Span.Start > facts.Symbols[i].Span.Start {
			t.Fatalf("symbols not in source order at %d", i)
		}
	}
}

func TestTypedefSignatureSingleKeyword(t *testing.T) {
	rt := testRuntime(t)
	cases := []struct {
		name string
		lang model.Lang
		src  string
		want map[string]string
	}{
		{
			name: "normal",
			lang: model.LangC,
			src:  "typedef int myint;",
			want: map[string]string{"myint": "typedef int myint"},
		},
		{
			name: "function_pointer",
			lang: model.LangC,
			src:  "typedef void (*rpc_done_cb)(int status, const char *msg);",
			want: map[string]string{"rpc_done_cb": "typedef void (*rpc_done_cb)(int status, const char *msg)"},
		},
		{
			name: "named_function_type",
			lang: model.LangC,
			src:  "typedef int (callback_t)(void *ctx);",
			want: map[string]string{"callback_t": "typedef int (callback_t)(void *ctx)"},
		},
		{
			name: "struct_alias",
			lang: model.LangC,
			src:  "struct Foo { int x; }; typedef struct Foo Foo;",
			want: map[string]string{"Foo": "typedef struct Foo Foo"},
		},
		{
			name: "anonymous_struct",
			lang: model.LangC,
			src:  "typedef struct { int x; } point_t;",
			want: map[string]string{"point_t": "typedef struct { int x; } point_t"},
		},
		{
			name: "multi_declarators",
			lang: model.LangC,
			src:  "typedef struct { int a; } a_t, *b_t;",
			want: map[string]string{
				"a_t": "typedef struct { int a; } a_t",
				"b_t": "typedef struct { int a; } *b_t",
			},
		},
		{
			name: "enum",
			lang: model.LangC,
			src:  "typedef enum { A, B } E;",
			want: map[string]string{"E": "typedef enum { A, B } E"},
		},
		{
			name: "cpp_template_typedef",
			lang: model.LangCPP,
			src:  "template <typename T> struct Box { T value; }; typedef Box<int> IntBox;",
			want: map[string]string{"IntBox": "typedef Box<int> IntBox"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts := extractSrc(t, rt, tc.lang, tc.src)
			for name, want := range tc.want {
				var sym model.Symbol
				found := false
				for _, s := range facts.Symbols {
					if s.Name == name && s.Kind == model.SymbolTypedef {
						sym = s
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("typedef %s not found; have %s", name, symbolNames(facts))
				}
				if sym.Signature != want {
					t.Fatalf("%s signature = %q, want %q", name, sym.Signature, want)
				}
				if strings.Contains(sym.Signature, "typedef typedef") {
					t.Fatalf("%s signature duplicates typedef: %q", name, sym.Signature)
				}
			}
		})
	}
}

func TestCppSymbolsScopesAndOutOfLine(t *testing.T) {
	rt := testRuntime(t)
	src := `
namespace ns {
using Size = unsigned long;
enum class Mode { Fast, Slow };
class Widget {
public:
    Widget(int value);
    ~Widget();
    int value() const;
    void draw(int scale);
private:
    int value_;
};
int free_fn();
}
Widget::Widget(int value) : value_(value) {}
Widget::~Widget() {}
int Widget::value() const { return value_; }
void Widget::draw(int scale) { int local = value_ * scale; }
namespace {
int hidden;
}
`
	facts := extractSrc(t, rt, model.LangCPP, src)

	ns := requireSymbol(t, facts, "ns")
	if ns.Kind != model.SymbolNamespace || ns.QualifiedName != "ns" {
		t.Fatalf("ns = %+v", ns)
	}
	alias := requireSymbol(t, facts, "Size")
	if alias.Kind != model.SymbolTypeAlias || alias.QualifiedName != "ns::Size" {
		t.Fatalf("Size = %+v", alias)
	}
	mode := requireSymbol(t, facts, "Mode")
	if mode.Kind != model.SymbolEnum || mode.NS != model.NameSpaceOrdinary || mode.QualifiedName != "ns::Mode" {
		t.Fatalf("Mode = %+v", mode)
	}
	widget := requireSymbol(t, facts, "Widget")
	if widget.Kind != model.SymbolClass || widget.QualifiedName != "ns::Widget" || widget.ScopePath != "ns" {
		t.Fatalf("Widget = %+v", widget)
	}
	value := requireSymbol(t, facts, "value_")
	if value.Kind != model.SymbolField || value.NS != model.NameSpaceMember || value.ScopePath != "ns::Widget" || value.QualifiedName != "ns::Widget::value_" {
		t.Fatalf("value_ = %+v", value)
	}
	draws := findSymbols(facts, "draw")
	if len(draws) != 2 {
		t.Fatalf("draw symbols = %d, want 2: %s", len(draws), symbolNames(facts))
	}
	var declDraw, defDraw model.Symbol
	for _, d := range draws {
		if d.Flags.Has(model.FlagDefinition) {
			defDraw = d
		} else {
			declDraw = d
		}
	}
	if declDraw.QualifiedName != "ns::Widget::draw" || declDraw.NS != model.NameSpaceMember {
		t.Fatalf("draw decl = %+v", declDraw)
	}
	if defDraw.QualifiedName != "Widget::draw" || defDraw.NS != model.NameSpaceOrdinary || defDraw.ScopePath != "Widget" {
		t.Fatalf("draw def = %+v", defDraw)
	}
	if !strings.Contains(defDraw.Signature, "void Widget::draw(int scale)") {
		t.Fatalf("draw signature = %q", defDraw.Signature)
	}
	var dtor model.Symbol
	for _, s := range findSymbols(facts, "~Widget") {
		if s.QualifiedName == "Widget::~Widget" {
			dtor = s
		}
	}
	if dtor.ID == 0 || dtor.Kind != model.SymbolFunction {
		t.Fatalf("~Widget definition = %+v", dtor)
	}
	local := requireSymbol(t, facts, "local")
	if !local.Flags.Has(model.FlagLocal) || local.ScopePath != "Widget::draw" {
		t.Fatalf("local = %+v", local)
	}
	hidden := requireSymbol(t, facts, "hidden")
	if hidden.QualifiedName != "hidden" || hidden.ScopePath != "" {
		t.Fatalf("anonymous namespace must be transparent: %+v", hidden)
	}
	// Out-of-line method scope must be a class scope named Widget.
	foundClassScope := false
	for _, sc := range facts.Scopes {
		if sc.Kind == model.ScopeClass && sc.Qualified == "Widget" {
			foundClassScope = true
		}
	}
	if !foundClassScope {
		t.Fatalf("missing synthetic class scope Widget: %+v", facts.Scopes)
	}
}

func TestScopesLocalsAndShadowing(t *testing.T) {
	rt := testRuntime(t)
	src := `
int global_x;
void f(int param) {
    int local = param;
    for (int i = 0; i < 3; ++i) {
        int body = i;
    }
    if (local) {
        int x;
    } else {
        int x;
    }
    {
        int inner;
    }
    switch (local) {
    case 1: {
        int y;
    }
    }
    goto done;
done:
    return;
}
void g(int a, double b);
`
	facts := extractSrc(t, rt, model.LangC, src)

	var fileScope model.ScopeID
	for _, sc := range facts.Scopes {
		if sc.Kind == model.ScopeFile {
			fileScope = sc.ID
		}
	}
	fnScope := model.ScopeID(0)
	for _, sc := range facts.Scopes {
		if sc.Kind == model.ScopeFunction && sc.Name == "f" {
			fnScope = sc.ID
		}
	}
	if fnScope == 0 {
		t.Fatal("missing function scope f")
	}
	param := requireSymbol(t, facts, "param")
	if !param.Flags.Has(model.FlagLocal) || param.Scope != fnScope {
		t.Fatalf("param scope = %d want %d flags=%d", param.Scope, fnScope, param.Flags)
	}
	local := requireSymbol(t, facts, "local")
	if local.Scope != fnScope || !local.Flags.Has(model.FlagLocal) {
		t.Fatalf("local = %+v", local)
	}
	iSym := requireSymbol(t, facts, "i")
	var forScope model.Scope
	for _, sc := range facts.Scopes {
		if sc.ID == iSym.Scope && sc.Kind == model.ScopeFor {
			forScope = sc
		}
	}
	if forScope.ID == 0 {
		t.Fatalf("i is not in a for scope: %+v", iSym)
	}
	body := requireSymbol(t, facts, "body")
	if body.Scope == forScope.ID {
		t.Fatal("body should be in a nested block, not the for scope")
	}
	xs := findSymbols(facts, "x")
	if len(xs) != 2 || xs[0].Scope == xs[1].Scope {
		t.Fatalf("branch x scopes = %+v", xs)
	}
	inner := requireSymbol(t, facts, "inner")
	var innerScope model.Scope
	for _, sc := range facts.Scopes {
		if sc.ID == inner.Scope {
			innerScope = sc
		}
	}
	if innerScope.Kind != model.ScopeBlock || innerScope.Parent != fnScope {
		t.Fatalf("inner scope = %+v", innerScope)
	}
	y := requireSymbol(t, facts, "y")
	if y.Scope == inner.Scope {
		t.Fatal("switch case y should be in its own block")
	}
	label := requireSymbol(t, facts, "done")
	if label.Kind != model.SymbolLabel || label.NS != model.NameSpaceLabel || !label.Flags.Has(model.FlagLocal) {
		t.Fatalf("label = %+v", label)
	}
	g := requireSymbol(t, facts, "g")
	if g.Kind != model.SymbolFunction || !g.Flags.Has(model.FlagDeclaration) {
		t.Fatalf("g = %+v", g)
	}
	a := requireSymbol(t, facts, "a")
	if !a.Flags.Has(model.FlagLocal) || a.Scope == fnScope {
		t.Fatalf("prototype param a = %+v", a)
	}
	var protoScope model.Scope
	for _, sc := range facts.Scopes {
		if sc.ID == a.Scope && sc.Kind == model.ScopePrototype {
			protoScope = sc
		}
	}
	if protoScope.ID == 0 {
		t.Fatalf("prototype param not in prototype scope: %+v", a)
	}
	if globalX := requireSymbol(t, facts, "global_x"); globalX.Scope != fileScope {
		t.Fatalf("global_x scope = %d want %d", globalX.Scope, fileScope)
	}
}

func TestAnonymousAggregates(t *testing.T) {
	rt := testRuntime(t)
	src := `
typedef struct { int x, *y; char name[8]; } point_t;
typedef struct { int a; } a_t, *b_t;
struct outer {
    union { int ux; int uy; } u;
    struct foo { int z; } bar;
    struct { int q; };
};
struct { int lone; } var;
`
	facts := extractSrc(t, rt, model.LangC, src)
	x := requireSymbol(t, facts, "x")
	if x.ScopePath != "point_t" || x.QualifiedName != "point_t::x" {
		t.Fatalf("point_t x = %+v", x)
	}
	y := requireSymbol(t, facts, "y")
	if typeString(y.Type) != "ptr(int)" {
		t.Fatalf("point_t y type = %s", typeString(y.Type))
	}
	name := requireSymbol(t, facts, "name")
	if typeString(name.Type) != "array(char)" {
		t.Fatalf("point_t name type = %s", typeString(name.Type))
	}
	at := requireSymbol(t, facts, "a_t")
	if at.Kind != model.SymbolTypedef {
		t.Fatalf("a_t = %+v", at)
	}
	bt := requireSymbol(t, facts, "b_t")
	if bt.Kind != model.SymbolTypedef || typeString(bt.Type) != "ptr(a_t)" {
		t.Fatalf("b_t = %+v type=%s", bt, typeString(bt.Type))
	}
	var u model.Symbol
	for _, s := range findSymbols(facts, "u") {
		if s.Kind == model.SymbolField {
			u = s
		}
	}
	if u.ID == 0 || u.ScopePath != "outer" {
		t.Fatalf("field u = %+v", u)
	}
	ux := requireSymbol(t, facts, "ux")
	if ux.ScopePath != "outer::u" {
		t.Fatalf("ux scope = %q, want outer::u", ux.ScopePath)
	}
	bar := requireSymbol(t, facts, "bar")
	if bar.ScopePath != "outer" || typeString(bar.Type) != "foo" {
		t.Fatalf("bar = %+v type=%s", bar, typeString(bar.Type))
	}
	z := requireSymbol(t, facts, "z")
	if z.ScopePath != "outer::foo" {
		t.Fatalf("z scope = %q", z.ScopePath)
	}
	q := requireSymbol(t, facts, "q")
	if q.ScopePath == "outer" {
		t.Fatalf("anonymous member q leaked into outer: %+v", q)
	}
	var varSym model.Symbol
	for _, s := range findSymbols(facts, "var") {
		if s.Kind == model.SymbolVariable {
			varSym = s
		}
	}
	if varSym.ID == 0 {
		t.Fatalf("variable var missing: %s", symbolNames(facts))
	}
	lone := requireSymbol(t, facts, "lone")
	if lone.ScopePath == "" {
		t.Fatalf("anonymous struct member lone should have an anonymous record scope: %+v", lone)
	}
	// Anonymous member field (no declarator) is kept with FlagAnonymous.
	foundAnonField := false
	for _, s := range facts.Symbols {
		if s.Kind == model.SymbolField && s.Name == "" && s.Flags.Has(model.FlagAnonymous) && s.ScopePath == "outer" {
			foundAnonField = true
		}
	}
	if !foundAnonField {
		t.Fatalf("missing anonymous field member in outer: %s", symbolNames(facts))
	}
}

func TestSplitByDirective(t *testing.T) {
	rt := testRuntime(t)
	src := `
#ifdef __cplusplus
int f(void);
#else
long f(void);
#endif
#ifdef A
int same(void);
#else
int same(void);
#endif
`
	facts := extractSrc(t, rt, model.LangC, src)
	fs := findSymbols(facts, "f")
	if len(fs) != 2 {
		t.Fatalf("f symbols = %d: %s", len(fs), symbolNames(facts))
	}
	for _, s := range fs {
		if !s.Flags.Has(model.FlagSplitByDirective) {
			t.Fatalf("f not marked SplitByDirective: %+v", s)
		}
		if !s.Type.IsUnknown() || s.Type.UnknownWhy != model.UnknownAmbiguous {
			t.Fatalf("f type = %+v, want Unknown(ambiguous)", s.Type)
		}
	}
	for _, s := range findSymbols(facts, "same") {
		if s.Flags.Has(model.FlagSplitByDirective) {
			t.Fatalf("same-type branches marked split: %+v", s)
		}
	}
}

func TestCleanFlags(t *testing.T) {
	rt := testRuntime(t)
	src := `
int clean_one;
int __irq broken_one(int x) {}
int clean_two;
`
	facts := extractSrc(t, rt, model.LangC, src)
	cleanOne := requireSymbol(t, facts, "clean_one")
	if !cleanOne.Flags.Has(model.FlagClean) {
		t.Fatalf("clean_one should be clean: %+v", cleanOne)
	}
	cleanTwo := requireSymbol(t, facts, "clean_two")
	if !cleanTwo.Flags.Has(model.FlagClean) {
		t.Fatalf("clean_two should be clean: %+v", cleanTwo)
	}
	broken := requireSymbol(t, facts, "broken_one")
	if broken.Flags.Has(model.FlagClean) {
		t.Fatalf("broken_one should not be clean: %+v", broken)
	}
	if broken.Type.Kind != model.TFunction || broken.Type.Ret == nil || broken.Type.Ret.UnknownWhy != model.UnknownParseError {
		t.Fatalf("broken_one return type = %+v, want unknown(parse-error)", broken.Type)
	}
	if len(broken.Type.Params) != 1 {
		t.Fatalf("broken_one params = %+v", broken.Type.Params)
	}
	if facts.ParseErrors == 0 || !hasCaveat(facts.Caveats, model.CaveatParseError) {
		t.Fatalf("expected parse error caveat: errors=%d caveats=%v", facts.ParseErrors, facts.Caveats)
	}
}

func hasCaveat(cs []model.Caveat, want model.Caveat) bool {
	for _, c := range cs {
		if c == want {
			return true
		}
	}
	return false
}

func TestMetaDefaultsAndVersionHashes(t *testing.T) {
	rt := testRuntime(t)
	e := New(rt)
	ev, gh, qh := e.VersionHashes()
	if ev != ExtractVersion || gh != GrammarHash || qh != QueryHash {
		t.Fatalf("VersionHashes = (%q,%q,%q)", ev, gh, qh)
	}
	tree := parseTestTree(t, rt, model.LangC, "int x;\n")
	facts, err := e.Extract(context.Background(), tree, Meta{File: 7, Path: "a.c", Lang: model.LangC})
	if err != nil {
		t.Fatal(err)
	}
	if facts.ExtractVersion != ev || facts.GrammarHash != gh || facts.QueryHash != qh {
		t.Fatalf("defaults = (%q,%q,%q)", facts.ExtractVersion, facts.GrammarHash, facts.QueryHash)
	}
	if facts.File != 7 || facts.Path != "a.c" || facts.Lang != model.LangC {
		t.Fatalf("meta not copied: %+v", facts)
	}
	facts2, err := e.Extract(context.Background(), tree, Meta{File: 7, Path: "a.c", Lang: model.LangC, ExtractVersion: "custom", GrammarHash: "g", QueryHash: "q"})
	if err != nil {
		t.Fatal(err)
	}
	if facts2.ExtractVersion != "custom" || facts2.GrammarHash != "g" || facts2.QueryHash != "q" {
		t.Fatalf("explicit versions overwritten: %+v", facts2)
	}
}

func TestDeterminism(t *testing.T) {
	rt := testRuntime(t)
	src := fixtureBytes(t, "c/basic.c")
	tree := parseTestTree(t, rt, model.LangC, string(src))
	e := New(rt)
	meta := Meta{File: model.ComputeFileID("c/basic.c"), Path: "c/basic.c", Lang: model.LangC, ContentHash: sha256.Sum256(src)}
	f1, err := e.Extract(context.Background(), tree, meta)
	if err != nil {
		t.Fatal(err)
	}
	f2, err := e.Extract(context.Background(), tree, meta)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f1, f2) {
		t.Fatal("Extract is not deterministic for the same input")
	}
	if f1.Symbols == nil || f1.Scopes == nil || f1.Macros == nil || f1.Includes == nil || f1.Guards == nil || f1.Caveats == nil {
		t.Fatal("facts slices must be non-nil")
	}
}

// --- fake tree ops for stopped/partial tree tests ---

type fakeNode struct {
	kind     string
	field    string
	text     string
	start    uint32
	end      uint32
	missing  bool
	err      bool
	children []*fakeNode
	parent   *fakeNode
}

type fakeOps struct {
	root    *fakeNode
	stopped bool
	reason  parse.StopReason
}

func (o *fakeOps) TreeRoot(t *parse.Tree) parse.Node { return parse.MakeNode(o, o.root, t.Source()) }
func (o *fakeOps) TreeStopped(t *parse.Tree) (bool, parse.StopReason) {
	return o.stopped, o.reason
}
func (o *fakeOps) ReleaseTree(t *parse.Tree) {}
func (o *fakeOps) node(n parse.Node) *fakeNode {
	v, _ := n.Raw().(*fakeNode)
	return v
}
func (o *fakeOps) NodeKind(n parse.Node) string {
	if v := o.node(n); v != nil {
		return v.kind
	}
	return ""
}
func (o *fakeOps) NodeField(n parse.Node) string {
	if v := o.node(n); v != nil {
		return v.field
	}
	return ""
}
func (o *fakeOps) NodeSpan(n parse.Node) parse.Span {
	if v := o.node(n); v != nil {
		return parse.Span{Start: v.start, End: v.end}
	}
	return parse.Span{}
}
func (o *fakeOps) NodeIsNamed(n parse.Node) bool { return o.node(n) != nil }
func (o *fakeOps) NodeIsError(n parse.Node) bool {
	if v := o.node(n); v != nil {
		return v.err
	}
	return false
}
func (o *fakeOps) NodeIsMissing(n parse.Node) bool {
	if v := o.node(n); v != nil {
		return v.missing
	}
	return false
}
func (o *fakeOps) NodeHasError(n parse.Node) bool {
	v := o.node(n)
	if v == nil {
		return false
	}
	if v.err || v.missing {
		return true
	}
	for _, ch := range v.children {
		if o.NodeHasError(parse.MakeNode(o, ch, n.Source())) {
			return true
		}
	}
	return false
}
func (o *fakeOps) NodeChildCount(n parse.Node) int {
	if v := o.node(n); v != nil {
		return len(v.children)
	}
	return 0
}
func (o *fakeOps) NodeNamedChildCount(n parse.Node) int { return o.NodeChildCount(n) }
func (o *fakeOps) NodeChild(n parse.Node, i int) parse.Node {
	v := o.node(n)
	if v == nil || i < 0 || i >= len(v.children) {
		return parse.Node{}
	}
	return parse.MakeNode(o, v.children[i], n.Source())
}
func (o *fakeOps) NodeNamedChild(n parse.Node, i int) parse.Node { return o.NodeChild(n, i) }
func (o *fakeOps) NodeChildByField(n parse.Node, name string) parse.Node {
	v := o.node(n)
	if v == nil {
		return parse.Node{}
	}
	for _, ch := range v.children {
		if ch.field == name {
			return parse.MakeNode(o, ch, n.Source())
		}
	}
	return parse.Node{}
}
func (o *fakeOps) NodeParent(n parse.Node) parse.Node {
	v := o.node(n)
	if v == nil || v.parent == nil {
		return parse.Node{}
	}
	return parse.MakeNode(o, v.parent, n.Source())
}
func (o *fakeOps) NodeNextNamedSibling(n parse.Node) parse.Node { return parse.Node{} }
func (o *fakeOps) NodeText(n parse.Node) string {
	if v := o.node(n); v != nil {
		return v.text
	}
	return ""
}
func (o *fakeOps) NodeValid(n parse.Node) bool { return o.node(n) != nil }

func TestParseStoppedPartialFacts(t *testing.T) {
	src := []byte("int partial;\n")
	typeNode := &fakeNode{kind: "primitive_type", field: "type", text: "int", start: 0, end: 3}
	nameNode := &fakeNode{kind: "identifier", field: "declarator", text: "partial", start: 4, end: 11}
	decl := &fakeNode{kind: "declaration", text: "int partial;", start: 0, end: 12, children: []*fakeNode{typeNode, nameNode}}
	typeNode.parent = decl
	nameNode.parent = decl
	root := &fakeNode{kind: "translation_unit", text: string(src), start: 0, end: uint32(len(src)), children: []*fakeNode{decl}}
	decl.parent = root
	ops := &fakeOps{root: root, stopped: true, reason: parse.StopTimeout}
	tree := parse.NewTree(ops, root, src, model.LangC)
	facts, err := New(nil).Extract(context.Background(), tree, Meta{File: 9, Path: "partial.c", Lang: model.LangC})
	if err != nil {
		t.Fatal(err)
	}
	if !facts.ParseStopped || !hasCaveat(facts.Caveats, model.CaveatParseStopped) {
		t.Fatalf("stopped facts = stopped:%v caveats:%v", facts.ParseStopped, facts.Caveats)
	}
	sym, ok := findSymbol(facts, "partial")
	if !ok || sym.Kind != model.SymbolVariable || sym.Type.Name != "int" {
		t.Fatalf("partial symbol = %+v ok=%v", sym, ok)
	}
	checkFactInvariants(t, facts, len(src))
}

func TestExtractNilTree(t *testing.T) {
	if _, err := New(nil).Extract(context.Background(), nil, Meta{}); err == nil {
		t.Fatal("expected error for nil tree")
	}
}
