package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func TestDeclaratorMatrix(t *testing.T) {
	ident := &declarator{kind: declIdent}
	base := builtin("int", 0)
	param := builtin("int", 0)
	cases := []struct {
		name string
		d    *declarator
		want string
	}{
		{
			name: "int *a[10]",
			// Declarator nodes are ordered from the base type toward the
			// identifier: pointer wraps int, then array wraps the pointer.
			d:    &declarator{kind: declPointer, inner: &declarator{kind: declArray, inner: ident}},
			want: "Array(Pointer(int))",
		},
		{
			name: "int (*p)[10]",
			d:    &declarator{kind: declArray, inner: &declarator{kind: declPointer, inner: ident}},
			want: "Pointer(Array(int))",
		},
		{
			name: "int (*fp)(int)",
			d: &declarator{
				kind:   declFunction,
				inner:  &declarator{kind: declPointer, inner: ident},
				params: []model.Type{param},
			},
			want: "Pointer(Function(Ret=int, Params=[int]))",
		},
		{
			name: "int *f(int)",
			d: &declarator{
				kind:  declPointer,
				inner: &declarator{kind: declFunction, inner: ident, params: []model.Type{param}},
			},
			want: "Function(Ret=Pointer(int), Params=[int])",
		},
		{
			name: "int &r(int)",
			d: &declarator{
				kind:  declReference,
				inner: &declarator{kind: declFunction, inner: ident, params: []model.Type{param}},
			},
			want: "Function(Ret=Reference(int), Params=[int])",
		},
		{
			name: "int (*fp)(int, ...)",
			d: &declarator{
				kind:     declFunction,
				inner:    &declarator{kind: declPointer, inner: ident},
				params:   []model.Type{param},
				variadic: true,
			},
			want: "Pointer(Function(Ret=int, Params=[int], Variadic))",
		},
	}
	for _, tc := range cases {
		got := buildType(base, tc.d)
		if s := TypeString(got); s != tc.want {
			t.Errorf("%s: TypeString = %q, want %q", tc.name, s, tc.want)
		}
	}
}

func TestDeclaratorQualifiersPerLayer(t *testing.T) {
	ident := &declarator{kind: declIdent}
	// const int * : const qualifies the element.
	ptrToConst := buildType(builtin("int", model.QualConst), &declarator{kind: declPointer, inner: ident})
	if got := TypeString(ptrToConst); got != "Pointer(const int)" {
		t.Fatalf("const int * = %s", got)
	}
	if got := TypeSpelling(ptrToConst); got != "const int *" {
		t.Fatalf("const int * spelling = %q", got)
	}
	// int * const : const qualifies the pointer.
	constPtr := buildType(builtin("int", 0), &declarator{kind: declPointer, quals: model.QualConst, inner: ident})
	if got := TypeString(constPtr); got != "const Pointer(int)" {
		t.Fatalf("int * const = %s", got)
	}
	if got := TypeSpelling(constPtr); got != "int * const" {
		t.Fatalf("int * const spelling = %q", got)
	}
	if typesEqual(ptrToConst, constPtr, false) {
		t.Fatal("const int * and int * const must not compare equal")
	}
	// const int * const
	both := buildType(builtin("int", model.QualConst), &declarator{kind: declPointer, quals: model.QualConst, inner: ident})
	if got := TypeSpelling(both); got != "const int * const" {
		t.Fatalf("const int * const spelling = %q", got)
	}
}

func TestTypeStringAndSpelling(t *testing.T) {
	cases := []struct {
		t       model.Type
		str     string
		spelled string
	}{
		{builtin("int", 0), "int", "int"},
		{builtin("unsigned int", 0), "unsigned int", "unsigned int"},
		{named("Widget", 7, 0), "Widget", "Widget"},
		{ptr(builtin("int", 0), 0), "Pointer(int)", "int *"},
		{array(ptr(builtin("int", 0), 0), 0), "Array(Pointer(int))", "int *[]"},
		{ptr(array(builtin("int", 0), 0), 0), "Pointer(Array(int))", "int (*)[]"},
		{ptr(funcType(builtin("int", 0), builtin("int", 0)), 0), "Pointer(Function(Ret=int, Params=[int]))", "int (*)(int)"},
		{funcType(ptr(builtin("int", 0), 0), builtin("int", 0)), "Function(Ret=Pointer(int), Params=[int])", "int *(int)"},
		{ref(builtin("int", model.QualConst), 0), "Reference(const int)", "const int &"},
		{testUnknown(model.UnknownDepth), "unknown(depth)", "unknown (depth)"},
	}
	for _, tc := range cases {
		if got := TypeString(tc.t); got != tc.str {
			t.Errorf("TypeString(%s) = %q, want %q", tc.spelled, got, tc.str)
		}
		if got := TypeSpelling(tc.t); got != tc.spelled {
			t.Errorf("TypeSpelling(%s) = %q, want %q", tc.str, got, tc.spelled)
		}
	}
}

func TestParseSimpleTypeQualifiers(t *testing.T) {
	cases := []struct {
		spelling string
		str      string
	}{
		{"const int *", "Pointer(const int)"},
		{"int * const", "const Pointer(int)"},
		{"const char * const", "const Pointer(const char)"},
		{"unsigned long long", "unsigned long long"},
		{"struct Foo *", "Pointer(Foo)"},
		{"Box<int> *", "Pointer(Box<int>)"},
		{"const Widget &", "Reference(const Widget)"},
		{"int (*)(int)", "int (*)(int)"},
	}
	for _, tc := range cases {
		got := parseSimpleType(tc.spelling)
		if s := TypeString(got); s != tc.str {
			t.Errorf("parseSimpleType(%q) = %s, want %s", tc.spelling, s, tc.str)
		}
	}
}

func TestBuiltinSignedUnsignedPreserved(t *testing.T) {
	signed := parseSimpleType("int")
	unsigned := parseSimpleType("unsigned int")
	if signed.Kind != model.TBuiltin || unsigned.Kind != model.TBuiltin {
		t.Fatalf("kinds = %v, %v", signed.Kind, unsigned.Kind)
	}
	if signed.Name != "int" || unsigned.Name != "unsigned int" {
		t.Fatalf("names = %q, %q", signed.Name, unsigned.Name)
	}
	if typesEqual(signed, unsigned, true) {
		t.Fatal("int and unsigned int must not compare equal")
	}
}

func TestTypedefAndUsingChainResolution(t *testing.T) {
	const file = model.FileID(1)
	node := symAt(1, file, "Node", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	node.Span = model.Span{Start: 10, End: 60}
	field := symAt(2, file, "value", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	field.ScopePath = "Node"
	alias1 := symAt(3, file, "NodeT", model.SymbolTypedef, model.NameSpaceOrdinary, 70, named("Node", node.ID, 0))
	alias1.Target = node.ID
	alias2 := symAt(4, file, "NodeAlias", model.SymbolTypeAlias, model.NameSpaceOrdinary, 90, named("NodeT", alias1.ID, 0))
	alias2.Target = alias1.ID
	alias3 := symAt(5, file, "NodeAlias2", model.SymbolTypeAlias, model.NameSpaceOrdinary, 110, named("NodeAlias", alias2.ID, 0))
	alias3.Target = alias2.ID
	varVar := symAt(6, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 130, ptr(named("NodeAlias2", alias3.ID, 0), 0))

	ff := fileFacts(file, "/w/a.c", node, field, alias1, alias2, alias3, varVar)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(Expr{
		Kind:  ExprMember,
		Name:  "value",
		Arrow: true,
		Span:  model.Span{Start: 200, End: 210},
		Child: &Expr{
			Kind: ExprIdent,
			Name: "p",
			Span: model.Span{Start: 198, End: 199},
		},
	})
	if tr.isUnknown() {
		t.Fatalf("member through typedef chain unknown: %+v", tr)
	}
	if got := TypeString(tr.Type); got != "int" {
		t.Fatalf("p->value type = %s, want int", got)
	}
}

func TestTypedefCycleReturnsUnknownAndTerminates(t *testing.T) {
	const file = model.FileID(1)
	a := symAt(1, file, "A", model.SymbolTypedef, model.NameSpaceOrdinary, 10, named("B", 2, 0))
	a.Target = 2
	b := symAt(2, file, "B", model.SymbolTypedef, model.NameSpaceOrdinary, 20, named("A", 1, 0))
	b.Target = 1
	varVar := symAt(3, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 30, named("A", 1, 0))
	ff := fileFacts(file, "/w/a.c", a, b, varVar)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(Expr{Kind: ExprMember, Name: "x", Arrow: false, Span: model.Span{Start: 50, End: 51},
		Child: &Expr{Kind: ExprIdent, Name: "v", Span: model.Span{Start: 49, End: 50}}})
	if !tr.isUnknown() {
		t.Fatalf("cycle member type = %s, want unknown", TypeString(tr.Type))
	}
	if tr.Why != model.UnknownUnresolvedTypedef {
		t.Fatalf("cycle why = %v, want %v", tr.Why, model.UnknownUnresolvedTypedef)
	}
	// Type definition over a cycle must terminate and return no targets.
	e := New(f, nil)
	ans := e.TypeDefinition(ctxBG(), Query{File: file, Offset: 30})
	if len(ans.Locations) != 0 {
		t.Fatalf("type definition of cyclic typedef returned %d locations", len(ans.Locations))
	}
}

func TestTypedefSelfReferentialTypeTerminates(t *testing.T) {
	const file = model.FileID(1)
	a := symAt(1, file, "A", model.SymbolTypedef, model.NameSpaceOrdinary, 10, named("A", 0, 0))
	ff := fileFacts(file, "/w/a.c", a)
	f := newTestFacts().addFile(ff)
	// Type definition on a self-referential typedef terminates and falls back
	// to the typedef declaration itself (no deeper target exists).
	e := New(f, nil)
	ans := e.TypeDefinition(ctxBG(), Query{File: file, Offset: 10})
	if len(ans.Locations) != 1 || ans.Locations[0].Span.Start != a.Span.Start {
		t.Fatalf("self typedef returned %+v, want typedef declaration at %d", ans.Locations, a.Span.Start)
	}
}

func TestTypeDefinitionTypedefFallback(t *testing.T) {
	const file = model.FileID(1)
	fnPtr := symAt(1, file, "rpc_done_cb", model.SymbolTypedef, model.NameSpaceOrdinary, 10,
		ptr(funcType(builtin("void", 0), builtin("int", 0)), 0))
	incomplete := symAt(2, file, "uv_pipe_t", model.SymbolTypedef, model.NameSpaceOrdinary, 40,
		named("uv_pipe_s", 0, 0))
	node := symAt(3, file, "Node", model.SymbolStruct, model.NameSpaceTag, 200, model.Type{})
	resolvable := symAt(4, file, "NodeT", model.SymbolTypedef, model.NameSpaceOrdinary, 150,
		named("Node", node.ID, 0))
	resolvable.Target = node.ID
	ff := fileFacts(file, "/w/a.h", fnPtr, incomplete, resolvable, node)
	f := newTestFacts().addFile(ff)
	// A type use of the incomplete-struct typedef (like T-007) resolves
	// through an occurrence to the typedef symbol.
	f.addOcc(file, Occurrence{
		Span: model.Span{Start: 300, End: 309},
		Name: "uv_pipe_t",
		Kind: OccurrenceType,
		NS:   model.NameSpaceOrdinary,
	})
	e := New(f, nil)

	cases := []struct {
		name      string
		offset    uint32
		wantStart uint32
		wantKind  model.SymbolKind
	}{
		{name: "function_pointer_typedef", offset: 10, wantStart: 10, wantKind: model.SymbolTypedef},
		{name: "incomplete_struct_typedef", offset: 40, wantStart: 40, wantKind: model.SymbolTypedef},
		{name: "incomplete_struct_typedef_use", offset: 305, wantStart: 40, wantKind: model.SymbolTypedef},
		{name: "resolvable_typedef", offset: 150, wantStart: 200, wantKind: model.SymbolStruct},
	}
	for _, tc := range cases {
		ans := e.TypeDefinition(ctxBG(), Query{File: file, Offset: tc.offset})
		if len(ans.Locations) != 1 {
			t.Fatalf("%s: locations = %+v, want 1", tc.name, ans.Locations)
		}
		loc := ans.Locations[0]
		if loc.Span.Start != tc.wantStart || loc.Kind != tc.wantKind {
			t.Fatalf("%s: location = span %d kind %s, want span %d kind %s",
				tc.name, loc.Span.Start, loc.Kind, tc.wantStart, tc.wantKind)
		}
	}
}

func TestExpressionDepthLimit(t *testing.T) {
	const file = model.FileID(1)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c"))
	resolver := newTestResolver(t, f, file)
	leaf := &Expr{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 1, End: 2}}
	wrap := func(n int) Expr {
		e := *leaf
		for i := 0; i < n; i++ {
			child := e
			e = Expr{Kind: ExprParen, Child: &child, Span: model.Span{Start: 1, End: uint32(2 + i)}}
		}
		return e
	}
	if tr := resolver.inferExpr(wrap(7)); tr.isUnknown() {
		t.Fatalf("7 nested parens should resolve, got %+v", tr)
	}
	tr := resolver.inferExpr(wrap(8))
	if !tr.isUnknown() || tr.Why != model.UnknownDepth {
		t.Fatalf("8 nested parens = %+v, want UnknownDepth", tr)
	}
}

func TestAutoDeduction(t *testing.T) {
	const file = model.FileID(1)
	count := symAt(1, file, "count", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	widget := symAt(2, file, "Widget", model.SymbolStruct, model.NameSpaceTag, 30, model.Type{})
	base := symAt(3, file, "base", model.SymbolVariable, model.NameSpaceOrdinary, 50, builtin("int", 0))
	theWidget := symAt(4, file, "the_widget", model.SymbolFunction, model.NameSpaceOrdinary, 70, funcType(ref(named("Widget", widget.ID, 0), 0)))
	badAutoPtr := symAt(5, file, "wrong", model.SymbolVariable, model.NameSpaceOrdinary, 90, ptr(builtin("auto", 0), 0))
	rvAuto := symAt(6, file, "bound", model.SymbolVariable, model.NameSpaceOrdinary, 110, model.Type{Kind: model.TReference, Name: "&&", Elem: typePtr(builtin("auto", 0))})
	autoN := symAt(7, file, "n", model.SymbolVariable, model.NameSpaceOrdinary, 130, builtin("auto", 0))
	autoW := symAt(8, file, "w", model.SymbolVariable, model.NameSpaceOrdinary, 150, builtin("auto", 0))
	constAutoRef := symAt(9, file, "r", model.SymbolVariable, model.NameSpaceOrdinary, 170, ref(builtin("auto", model.QualConst), 0))
	autoPtr := symAt(10, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 190, builtin("auto", 0))
	autoPtr2 := symAt(11, file, "p2", model.SymbolVariable, model.NameSpaceOrdinary, 210, ptr(builtin("auto", 0), 0))
	autoRefWidget := symAt(12, file, "widget", model.SymbolVariable, model.NameSpaceOrdinary, 230, ref(builtin("auto", 0), 0))
	autoNoInit := symAt(13, file, "noinit", model.SymbolVariable, model.NameSpaceOrdinary, 250, builtin("auto", 0))
	autoSelf := symAt(14, file, "self", model.SymbolVariable, model.NameSpaceOrdinary, 300, builtin("auto", 0))
	autoSelf.Span = model.Span{Start: 300, End: 330}

	ff := fileFacts(file, "/w/a.c", count, widget, base, theWidget, badAutoPtr, rvAuto, autoN, autoW,
		constAutoRef, autoPtr, autoPtr2, autoRefWidget, autoNoInit, autoSelf)
	f := newTestFacts().addFile(ff)
	f.addInit(file, autoN.ID, Expr{Kind: ExprCall, Span: model.Span{Start: 140, End: 147},
		Child: &Expr{Kind: ExprIdent, Name: "count", Span: model.Span{Start: 140, End: 145}}})
	f.addInit(file, autoW.ID, Expr{Kind: ExprTemp, Type: named("Widget", widget.ID, 0), Span: model.Span{Start: 160, End: 170}})
	f.addInit(file, constAutoRef.ID, Expr{Kind: ExprIdent, Name: "base", Span: model.Span{Start: 180, End: 184}})
	f.addInit(file, autoPtr.ID, Expr{Kind: ExprAddr, Span: model.Span{Start: 200, End: 205},
		Child: &Expr{Kind: ExprIdent, Name: "base", Span: model.Span{Start: 201, End: 205}}})
	f.addInit(file, autoPtr2.ID, Expr{Kind: ExprAddr, Span: model.Span{Start: 220, End: 225},
		Child: &Expr{Kind: ExprIdent, Name: "base", Span: model.Span{Start: 221, End: 225}}})
	f.addInit(file, autoRefWidget.ID, Expr{Kind: ExprCall, Span: model.Span{Start: 240, End: 252},
		Child: &Expr{Kind: ExprIdent, Name: "the_widget", Span: model.Span{Start: 240, End: 250}}})
	f.addInit(file, autoSelf.ID, Expr{Kind: ExprIdent, Name: "self", Span: model.Span{Start: 310, End: 314}})
	f.addInit(file, badAutoPtr.ID, Expr{Kind: ExprIdent, Name: "base", Span: model.Span{Start: 100, End: 104}})
	f.addInit(file, rvAuto.ID, Expr{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 120, End: 122}})

	resolver := newTestResolver(t, f, file)
	cases := []struct {
		name string
		sym  model.Symbol
		want string
		why  model.UnknownWhy
	}{
		{"auto n=count()", autoN, "int", model.UnknownNone},
		{"auto w=Widget{}", autoW, "Widget", model.UnknownNone},
		{"const auto& r=base", constAutoRef, "Reference(const int)", model.UnknownNone},
		{"auto p=&base", autoPtr, "Pointer(int)", model.UnknownNone},
		{"auto* p2=&base", autoPtr2, "Pointer(int)", model.UnknownNone},
		{"auto& widget=the_widget()", autoRefWidget, "Reference(Widget)", model.UnknownNone},
		{"auto* wrong=base", badAutoPtr, "", model.UnknownInitializer},
		{"auto&& bound=42", rvAuto, "", model.UnknownUnsupported},
		{"auto noinit", autoNoInit, "", model.UnknownInitializer},
		{"auto self=self", autoSelf, "", model.UnknownInitializer},
	}
	for _, tc := range cases {
		tr := resolver.inferSymbolType(tc.sym, false)
		if tc.why != model.UnknownNone {
			if !tr.isUnknown() || tr.Why != tc.why {
				t.Errorf("%s: got %s why=%v, want unknown why=%v", tc.name, TypeString(tr.Type), tr.Why, tc.why)
			}
			continue
		}
		if tr.isUnknown() {
			t.Errorf("%s: unexpected unknown why=%v detail=%s", tc.name, tr.Why, tr.Detail)
			continue
		}
		if got := TypeString(tr.Type); got != tc.want {
			t.Errorf("%s: type = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestAutoChainAndDepth(t *testing.T) {
	const file = model.FileID(1)
	count := symAt(1, file, "count", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	first := symAt(2, file, "first", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("auto", 0))
	second := symAt(3, file, "second", model.SymbolVariable, model.NameSpaceOrdinary, 50, builtin("auto", 0))
	third := symAt(4, file, "third", model.SymbolVariable, model.NameSpaceOrdinary, 70, ref(builtin("auto", model.QualConst), 0))
	ff := fileFacts(file, "/w/a.c", count, first, second, third)
	f := newTestFacts().addFile(ff)
	f.addInit(file, first.ID, Expr{Kind: ExprCall, Span: model.Span{Start: 40, End: 47},
		Child: &Expr{Kind: ExprIdent, Name: "count", Span: model.Span{Start: 40, End: 45}}})
	f.addInit(file, second.ID, Expr{Kind: ExprIdent, Name: "first", Span: model.Span{Start: 60, End: 65}})
	f.addInit(file, third.ID, Expr{Kind: ExprIdent, Name: "second", Span: model.Span{Start: 80, End: 86}})
	resolver := newTestResolver(t, f, file)
	if tr := resolver.inferSymbolType(first, false); TypeString(tr.Type) != "int" {
		t.Fatalf("first = %s", TypeString(tr.Type))
	}
	if tr := resolver.inferSymbolType(second, false); TypeString(tr.Type) != "int" {
		t.Fatalf("second = %s", TypeString(tr.Type))
	}
	if tr := resolver.inferSymbolType(third, false); TypeString(tr.Type) != "Reference(const int)" {
		t.Fatalf("third = %s", TypeString(tr.Type))
	}

	// A chain longer than the resolver depth limit returns UnknownDepth.
	const file2 = model.FileID(2)
	var syms []model.Symbol
	base0 := symAt(100, file2, "a0", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("auto", 0))
	syms = append(syms, base0)
	for i := 1; i <= 8; i++ {
		s := symAt(model.SymbolID(100+i), file2, "a"+string(rune('0'+i)), model.SymbolVariable, model.NameSpaceOrdinary, uint32(20+i*10), builtin("auto", 0))
		syms = append(syms, s)
	}
	ff2 := fileFacts(file2, "/w/b.c", syms...)
	f2 := newTestFacts().addFile(ff2)
	// a0 initializer is a function call to count declared in the same file.
	count2 := symAt(200, file2, "count", model.SymbolFunction, model.NameSpaceOrdinary, 5, funcType(builtin("int", 0)))
	ff2.Symbols = append(ff2.Symbols, count2)
	f2 = newTestFacts().addFile(ff2)
	f2.addInit(file2, base0.ID, Expr{Kind: ExprCall, Span: model.Span{Start: 15, End: 22},
		Child: &Expr{Kind: ExprIdent, Name: "count", Span: model.Span{Start: 15, End: 20}}})
	for i := 1; i <= 8; i++ {
		id := model.SymbolID(100 + i)
		prev := "a" + string(rune('0'+i-1))
		f2.addInit(file2, id, Expr{Kind: ExprIdent, Name: prev, Span: model.Span{Start: uint32(20 + i*10 + 5), End: uint32(20 + i*10 + 6)}})
	}
	resolver2 := newTestResolver(t, f2, file2)
	if tr := resolver2.inferSymbolType(syms[8], false); !tr.isUnknown() || tr.Why != model.UnknownDepth {
		t.Fatalf("9-step auto chain = %s why=%v, want UnknownDepth", TypeString(tr.Type), tr.Why)
	}
}

func TestNewExpression(t *testing.T) {
	const file = model.FileID(1)
	box := symAt(1, file, "Box", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	ff := fileFacts(file, "/w/a.cpp", box)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	cases := []struct {
		name string
		expr Expr
		want string
	}{
		{"new int", Expr{Kind: ExprNew, Type: builtin("int", 0)}, "Pointer(int)"},
		{"new int[10] array type", Expr{Kind: ExprNew, Type: array(builtin("int", 0), 0)}, "Pointer(int)"},
		{"new int[10] flag", Expr{Kind: ExprNew, Type: builtin("int", 0), Array: true}, "Pointer(int)"},
		{"new Box<int>()", Expr{Kind: ExprNew, Type: named("Box<int>", 0, 0)}, "Pointer(Box<int>)"},
	}
	for _, tc := range cases {
		tr := resolver.inferExpr(tc.expr)
		if tr.isUnknown() {
			t.Errorf("%s: unexpected unknown why=%v", tc.name, tr.Why)
			continue
		}
		if got := TypeString(tr.Type); got != tc.want {
			t.Errorf("%s: type = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestFactoryCallsAndSmartPointers(t *testing.T) {
	const file = model.FileID(1)
	node := symAt(1, file, "Node", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	node.Span = model.Span{Start: 10, End: 60}
	field := symAt(2, file, "value", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	field.ScopePath = "Node"
	elemAlias := symAt(3, file, "element_type", model.SymbolTypeAlias, model.NameSpaceOrdinary, 70, named("Node", node.ID, 0))
	elemAlias.Target = node.ID
	smart := symAt(4, file, "Smart", model.SymbolStruct, model.NameSpaceTag, 90, model.Type{})
	smart.Span = model.Span{Start: 90, End: 150}
	elemField := symAt(5, file, "element_type", model.SymbolTypeAlias, model.NameSpaceMember, 110, named("Node", node.ID, 0))
	elemField.ScopePath = "Smart"
	opArrow := symAt(6, file, "operator->", model.SymbolFunction, model.NameSpaceMember, 130, funcType(ptr(named("Node", node.ID, 0), 0)))
	opArrow.ScopePath = "Smart"
	smart2 := symAt(7, file, "Smart2", model.SymbolStruct, model.NameSpaceTag, 160, model.Type{})
	smart2.Span = model.Span{Start: 160, End: 220}
	opArrow2 := symAt(8, file, "operator->", model.SymbolFunction, model.NameSpaceMember, 190, funcType(ptr(named("Node", node.ID, 0), 0)))
	opArrow2.ScopePath = "Smart2"
	spVar := symAt(9, file, "sp", model.SymbolVariable, model.NameSpaceOrdinary, 230, named("Smart", smart.ID, 0))
	sp2Var := symAt(10, file, "sp2", model.SymbolVariable, model.NameSpaceOrdinary, 250, named("Smart2", smart2.ID, 0))
	sharedVar := symAt(11, file, "sp3", model.SymbolVariable, model.NameSpaceOrdinary, 270, named("shared_ptr<Node>", 0, 0))
	ff := fileFacts(file, "/w/a.cpp", node, field, elemAlias, smart, elemField, opArrow, smart2, opArrow2, spVar, sp2Var, sharedVar)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)

	// Factory calls.
	makeShared := Expr{
		Kind:     ExprCall,
		TypeArgs: []model.Type{named("Node", node.ID, 0)},
		Span:     model.Span{Start: 300, End: 320},
		Child:    &Expr{Kind: ExprMember, Name: "make_shared", Span: model.Span{Start: 300, End: 311}, Child: &Expr{Kind: ExprIdent, Name: "std", Span: model.Span{Start: 300, End: 303}}},
	}
	if tr := resolver.inferExpr(makeShared); TypeString(tr.Type) != "shared_ptr<Node>" {
		t.Fatalf("make_shared type = %s", TypeString(tr.Type))
	}
	makeUnique := Expr{
		Kind:     ExprCall,
		TypeArgs: []model.Type{builtin("int", 0)},
		Span:     model.Span{Start: 330, End: 350},
		Child:    &Expr{Kind: ExprIdent, Name: "make_unique", Span: model.Span{Start: 330, End: 341}},
	}
	if tr := resolver.inferExpr(makeUnique); TypeString(tr.Type) != "unique_ptr<int>" {
		t.Fatalf("make_unique type = %s", TypeString(tr.Type))
	}
	// smart pointer via element_type, operator->, and template spelling.
	for _, tc := range []struct {
		name string
		recv string
	}{
		{"element_type", "sp"},
		{"operator->", "sp2"},
		{"shared_ptr<Node>", "sp3"},
	} {
		tr := resolver.inferExpr(Expr{
			Kind:  ExprMember,
			Name:  "value",
			Arrow: true,
			Span:  model.Span{Start: 400, End: 410},
			Child: &Expr{Kind: ExprIdent, Name: tc.recv, Span: model.Span{Start: 398, End: 401}},
		})
		if tr.isUnknown() {
			t.Errorf("%s: member unknown why=%v detail=%s", tc.name, tr.Why, tr.Detail)
			continue
		}
		if got := TypeString(tr.Type); got != "int" {
			t.Errorf("%s: member type = %s, want int", tc.name, got)
		}
	}
}

func TestOverloadReturnAgreement(t *testing.T) {
	const file = model.FileID(1)
	fInt := symAt(1, file, "agree", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0)))
	fDouble := symAt(2, file, "agree", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("int", 0), builtin("double", 0)))
	gInt := symAt(3, file, "disagree", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("int", 0), builtin("int", 0)))
	gDouble := symAt(4, file, "disagree", model.SymbolFunction, model.NameSpaceOrdinary, 70, funcType(builtin("double", 0), builtin("double", 0)))
	ff := fileFacts(file, "/w/a.cpp", fInt, fDouble, gInt, gDouble)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)

	// Unknown argument type: both overloads survive, same return type wins.
	agreeCall := Expr{Kind: ExprCall, Span: model.Span{Start: 100, End: 110},
		Child: &Expr{Kind: ExprIdent, Name: "agree", Span: model.Span{Start: 100, End: 105}},
		Args:  []Expr{{Kind: ExprIdent, Name: "unknownArg", Span: model.Span{Start: 106, End: 107}}}}
	tr := resolver.inferExpr(agreeCall)
	if tr.isUnknown() {
		t.Fatalf("agreeing overloads should yield a type, got why=%v", tr.Why)
	}
	if TypeString(tr.Type) != "int" || tr.Confidence > model.ConfidenceWeak {
		t.Fatalf("agreeing overloads = %s conf=%v", TypeString(tr.Type), tr.Confidence)
	}
	if len(tr.Candidates) != 2 {
		t.Fatalf("agreeing overload candidates = %d, want 2", len(tr.Candidates))
	}
	disagreeCall := Expr{Kind: ExprCall, Span: model.Span{Start: 120, End: 130},
		Child: &Expr{Kind: ExprIdent, Name: "disagree", Span: model.Span{Start: 120, End: 128}},
		Args:  []Expr{{Kind: ExprIdent, Name: "unknownArg", Span: model.Span{Start: 129, End: 130}}}}
	tr = resolver.inferExpr(disagreeCall)
	if !tr.isUnknown() || tr.Why != model.UnknownOverload {
		t.Fatalf("disagreeing overloads = %s why=%v, want UnknownOverload", TypeString(tr.Type), tr.Why)
	}
	// Known int argument selects the int overload by exact parameter type.
	exactCall := Expr{Kind: ExprCall, Span: model.Span{Start: 140, End: 150},
		Child: &Expr{Kind: ExprIdent, Name: "disagree", Span: model.Span{Start: 140, End: 148}},
		Args:  []Expr{{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 149, End: 150}}}}
	tr = resolver.inferExpr(exactCall)
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("exact int overload = %s why=%v", TypeString(tr.Type), tr.Why)
	}
}

func TestAnonymousUnionAndStructMembers(t *testing.T) {
	const file = model.FileID(1)
	inner := symAt(1, file, "Inner", model.SymbolUnion, model.NameSpaceTag, 10, model.Type{})
	inner.Span = model.Span{Start: 10, End: 50}
	x := symAt(2, file, "x", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	x.ScopePath = "Inner"
	outer := symAt(3, file, "Outer", model.SymbolStruct, model.NameSpaceTag, 60, model.Type{})
	outer.Span = model.Span{Start: 60, End: 120}
	anon := symAt(4, file, "", model.SymbolField, model.NameSpaceMember, 80, named("Inner", inner.ID, 0))
	anon.ScopePath = "Outer"
	anon.Flags = model.FlagAnonymous | model.FlagDefinition
	oVar := symAt(5, file, "o", model.SymbolVariable, model.NameSpaceOrdinary, 130, named("Outer", outer.ID, 0))

	// MarkEvent e; e.U.Start.Kind
	startRec := symAt(6, file, "Start", model.SymbolStruct, model.NameSpaceTag, 200, model.Type{})
	startRec.Span = model.Span{Start: 200, End: 260}
	kind := symAt(7, file, "Kind", model.SymbolField, model.NameSpaceMember, 220, builtin("int", 0))
	kind.ScopePath = "Start"
	uRec := symAt(8, file, "U", model.SymbolUnion, model.NameSpaceTag, 270, model.Type{})
	uRec.Span = model.Span{Start: 270, End: 320}
	startField := symAt(9, file, "Start", model.SymbolField, model.NameSpaceMember, 290, named("Start", startRec.ID, 0))
	startField.ScopePath = "U"
	mark := symAt(10, file, "MarkEvent", model.SymbolStruct, model.NameSpaceTag, 330, model.Type{})
	mark.Span = model.Span{Start: 330, End: 400}
	uField := symAt(11, file, "U", model.SymbolField, model.NameSpaceMember, 350, named("U", uRec.ID, 0))
	uField.ScopePath = "MarkEvent"
	eVar := symAt(12, file, "e", model.SymbolVariable, model.NameSpaceOrdinary, 410, named("MarkEvent", mark.ID, 0))

	ff := fileFacts(file, "/w/a.c", inner, x, outer, anon, oVar, startRec, kind, uRec, startField, mark, uField, eVar)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(Expr{Kind: ExprMember, Name: "x", Span: model.Span{Start: 500, End: 501},
		Child: &Expr{Kind: ExprIdent, Name: "o", Span: model.Span{Start: 499, End: 500}}})
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("anonymous member o.x = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
	tr = resolver.inferExpr(Expr{Kind: ExprMember, Name: "Kind", Span: model.Span{Start: 510, End: 514},
		Child: &Expr{Kind: ExprMember, Name: "Start", Span: model.Span{Start: 506, End: 511},
			Child: &Expr{Kind: ExprMember, Name: "U", Span: model.Span{Start: 504, End: 505},
				Child: &Expr{Kind: ExprIdent, Name: "e", Span: model.Span{Start: 503, End: 504}}}}})
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("e.U.Start.Kind = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestNamedUnresolvedVsUnknown(t *testing.T) {
	const file = model.FileID(1)
	missing := symAt(1, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 10, named("MissingType", 0, 0))
	bad := symAt(2, file, "u", model.SymbolVariable, model.NameSpaceOrdinary, 30, testUnknown(model.UnknownMacro))
	ff := fileFacts(file, "/w/a.c", missing, bad)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferSymbolType(missing, false)
	if tr.isUnknown() {
		t.Fatalf("unresolved named type must stay TNamed, got unknown why=%v", tr.Why)
	}
	if tr.Type.Kind != model.TNamed || tr.Type.Name != "MissingType" || tr.Type.Target != 0 {
		t.Fatalf("unresolved named type = %+v", tr.Type)
	}
	if tr.Detail == "" {
		t.Fatal("unresolved named type should carry a detail note")
	}
	tr = resolver.inferSymbolType(bad, false)
	if !tr.isUnknown() || tr.Why != model.UnknownMacro {
		t.Fatalf("TUnknown(UnknownMacro) = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	// Member access on an unresolved named type becomes unknown, not a guess.
	mr := resolver.inferExpr(Expr{Kind: ExprMember, Name: "x", Span: model.Span{Start: 50, End: 51},
		Child: &Expr{Kind: ExprIdent, Name: "v", Span: model.Span{Start: 49, End: 50}}})
	if !mr.isUnknown() || mr.Why != model.UnknownUnresolvedTypedef {
		t.Fatalf("v.x = %s why=%v, want UnknownUnresolvedTypedef", TypeString(mr.Type), mr.Why)
	}
}

func TestTypeStringDeterministicForQuals(t *testing.T) {
	t1 := ptr(builtin("int", model.QualConst), model.QualVolatile)
	if got := TypeString(t1); got != "volatile Pointer(const int)" {
		t.Fatalf("TypeString = %q", got)
	}
	if !strings.Contains(TypeSpelling(t1), "volatile") {
		t.Fatalf("TypeSpelling lost qualifier: %q", TypeSpelling(t1))
	}
}

func TestDeclarationTypeQualifiersPreserved(t *testing.T) {
	const file = model.FileID(1)
	widget := symAt(1, file, "Widget", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	w := symAt(2, file, "w", model.SymbolVariable, model.NameSpaceOrdinary, 30, ptr(named("Widget", widget.ID, model.QualConst), 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.cpp", widget, w))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferSymbolType(w, false)
	if tr.isUnknown() {
		t.Fatalf("const Widget* unknown why=%v", tr.Why)
	}
	if got := TypeSpelling(tr.Type); got != "const Widget *" {
		t.Fatalf("const Widget* spelling = %q", got)
	}
}

func TestRedeclarationConsistentAndConflictingTypes(t *testing.T) {
	const file = model.FileID(1)
	widget := symAt(1, file, "Widget", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	shared1 := symAt(2, file, "shared", model.SymbolVariable, model.NameSpaceOrdinary, 30, named("Widget", widget.ID, 0))
	shared1.Flags = model.FlagDeclaration
	shared2 := symAt(3, file, "shared", model.SymbolVariable, model.NameSpaceOrdinary, 40, named("Widget", widget.ID, 0))
	shared2.Flags = model.FlagDeclaration
	one := symAt(4, file, "One", model.SymbolStruct, model.NameSpaceTag, 60, model.Type{})
	two := symAt(5, file, "Two", model.SymbolStruct, model.NameSpaceTag, 80, model.Type{})
	conflict1 := symAt(6, file, "conflict", model.SymbolVariable, model.NameSpaceOrdinary, 100, named("One", one.ID, 0))
	conflict2 := symAt(7, file, "conflict", model.SymbolVariable, model.NameSpaceOrdinary, 110, named("Two", two.ID, 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.cpp", widget, shared1, shared2, one, two, conflict1, conflict2))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(identExpr("shared", 200))
	if tr.isUnknown() || TypeString(tr.Type) != "Widget" {
		t.Fatalf("consistent redeclarations = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	tr = resolver.inferExpr(identExpr("conflict", 210))
	if !tr.isUnknown() || tr.Why != model.UnknownAmbiguous {
		t.Fatalf("conflicting redeclarations = %s why=%v, want UnknownAmbiguous", TypeString(tr.Type), tr.Why)
	}
	if len(tr.Candidates) != 2 {
		t.Fatalf("conflicting candidates = %d, want 2", len(tr.Candidates))
	}
}

func TestRecursiveAutoDeductionTerminates(t *testing.T) {
	const file = model.FileID(1)
	textOf := symAt(1, file, "text_of", model.SymbolFunction, model.NameSpaceOrdinary, 10, builtin("auto", 0))
	textOf.Span = model.Span{Start: 10, End: 60}
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", textOf))
	f.addInit(file, textOf.ID, Expr{Kind: ExprCall, Span: model.Span{Start: 40, End: 50},
		Child: &Expr{Kind: ExprIdent, Name: "text_of", Span: model.Span{Start: 40, End: 47}},
		Args:  []Expr{{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 48, End: 49}}}})
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferSymbolType(textOf, false)
	if !tr.isUnknown() {
		t.Fatalf("recursive auto = %s, want unknown", TypeString(tr.Type))
	}
	if tr.Why != model.UnknownDepth && tr.Why != model.UnknownInitializer {
		t.Fatalf("recursive auto why = %v", tr.Why)
	}
}

func TestFunctionPointerAndMemberFunctionPointerCalls(t *testing.T) {
	const file = model.FileID(1)
	fp := symAt(1, file, "fp", model.SymbolVariable, model.NameSpaceOrdinary, 10, ptr(funcType(builtin("int", 0), builtin("int", 0)), 0))
	ops := symAt(2, file, "ops", model.SymbolStruct, model.NameSpaceTag, 30, model.Type{})
	ops.Span = model.Span{Start: 30, End: 80}
	open := symAt(3, file, "open", model.SymbolField, model.NameSpaceMember, 50, ptr(funcType(builtin("int", 0)), 0))
	open.ScopePath = "ops"
	oVar := symAt(4, file, "o", model.SymbolVariable, model.NameSpaceOrdinary, 90, named("ops", ops.ID, 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fp, ops, open, oVar))
	resolver := newTestResolver(t, f, file)
	fpCall := Expr{Kind: ExprCall, Span: model.Span{Start: 100, End: 106},
		Child: &Expr{Kind: ExprIdent, Name: "fp", Span: model.Span{Start: 100, End: 102}},
		Args:  []Expr{{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 103, End: 104}}}}
	if tr := resolver.inferExpr(fpCall); tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("fp(1) = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	memberCall := Expr{Kind: ExprCall, Span: model.Span{Start: 110, End: 118},
		Child: &Expr{Kind: ExprMember, Name: "open", Arrow: false, Span: model.Span{Start: 110, End: 114},
			Child: &Expr{Kind: ExprIdent, Name: "o", Span: model.Span{Start: 108, End: 109}}}}
	if tr := resolver.inferExpr(memberCall); tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("o.open() = %s why=%v", TypeString(tr.Type), tr.Why)
	}
}

func TestTemplateMemberAccessIsUnknown(t *testing.T) {
	const file = model.FileID(1)
	v := symAt(1, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 10, named("std::vector<int>", 0, 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.cpp", v))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("v", 30), false, "_Ty", 32))
	if !tr.isUnknown() || tr.Why != model.UnknownTemplate {
		t.Fatalf("vector<int>._Ty = %s why=%v, want UnknownTemplate", TypeString(tr.Type), tr.Why)
	}
}

func TestFunctionMacroCallUnknownAndArgumentStillResolvable(t *testing.T) {
	const file = model.FileID(1)
	widget := symAt(1, file, "Widget", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	widget.Span = model.Span{Start: 10, End: 60}
	member := symAt(2, file, "field", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	member.ScopePath = "Widget"
	w := symAt(3, file, "w", model.SymbolVariable, model.NameSpaceOrdinary, 70, ptr(named("Widget", widget.ID, 0), 0))
	ff := fileFacts(file, "/w/a.c", widget, member, w)
	ff.Macros = []model.Macro{{File: file, Name: "GET", Body: "((p)->field)", Params: []string{"p"}, Class: model.MacroFunction, Guard: model.NoGuard, Span: model.Span{Start: 90, End: 110}}}
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	call := Expr{Kind: ExprCall, Span: model.Span{Start: 120, End: 130},
		Child: &Expr{Kind: ExprIdent, Name: "GET", Span: model.Span{Start: 120, End: 123}},
		Args:  []Expr{identExpr("w", 124)}}
	tr := resolver.inferExpr(call)
	if !tr.isUnknown() || tr.Why != model.UnknownMacro {
		t.Fatalf("GET(w) = %s why=%v, want UnknownMacro", TypeString(tr.Type), tr.Why)
	}
	if tr.Unresolved == nil || tr.Unresolved.Reason != "macro" {
		t.Fatalf("GET unresolved call = %+v", tr.Unresolved)
	}
	// The member expression inside the macro argument still resolves on its own.
	arg := resolver.inferExpr(memberExpr(identExpr("w", 140), true, "field", 143))
	if arg.isUnknown() || TypeString(arg.Type) != "int" {
		t.Fatalf("w->field = %s why=%v", TypeString(arg.Type), arg.Why)
	}
}
