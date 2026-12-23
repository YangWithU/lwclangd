package analysis

import (
	"testing"

	"lwclangd/internal/model"
)

func TestRegression_ParseSimpleTypeQualifierLayer(t *testing.T) {
	got := parseSimpleType("const int *")
	if TypeString(got) != "Pointer(const int)" {
		t.Fatalf("const int * parsed as %s", TypeString(got))
	}
	got = parseSimpleType("int * const")
	if TypeString(got) != "const Pointer(int)" {
		t.Fatalf("int * const parsed as %s", TypeString(got))
	}
}

func TestRegression_NewArrayStripsArrayLayer(t *testing.T) {
	const file = model.FileID(1)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.cpp"))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(Expr{Kind: ExprNew, Type: array(builtin("int", 0), 0), Span: model.Span{Start: 10, End: 20}})
	if tr.isUnknown() || TypeString(tr.Type) != "Pointer(int)" {
		t.Fatalf("new int[10] = %s why=%v", TypeString(tr.Type), tr.Why)
	}
}

func TestRegression_LexicalCallAppliesArityFilter(t *testing.T) {
	const file = model.FileID(1)
	f1 := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0)))
	f2 := symAt(2, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("double", 0), builtin("int", 0), builtin("int", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.cpp", f1, f2))
	resolver := newTestResolver(t, f, file)
	call := Expr{Kind: ExprCall, Span: model.Span{Start: 100, End: 110},
		Child: &Expr{Kind: ExprIdent, Name: "f", Span: model.Span{Start: 100, End: 101}},
		Args: []Expr{
			{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 102, End: 103}},
			{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 105, End: 106}},
		}}
	tr := resolver.inferExpr(call)
	if tr.isUnknown() || TypeString(tr.Type) != "double" {
		t.Fatalf("two-arg lexical overload = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	noViable := call
	noViable.Args = append(noViable.Args, Expr{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 108, End: 109}})
	tr = resolver.inferExpr(noViable)
	if !tr.isUnknown() || tr.Why != model.UnknownOverload {
		t.Fatalf("no viable lexical overload = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	if tr.Unresolved == nil || tr.Unresolved.Reason != "no-viable-overload" {
		t.Fatalf("unresolved call info = %+v", tr.Unresolved)
	}
}

func TestRegression_TypedefPointerWithTargetKeepsPointer(t *testing.T) {
	const file = model.FileID(1)
	s := symAt(1, file, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	s.Span = model.Span{Start: 10, End: 50}
	x := symAt(2, file, "x", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	x.ScopePath = "S"
	sp := symAt(3, file, "SP", model.SymbolTypedef, model.NameSpaceOrdinary, 60, ptr(named("S", s.ID, 0), 0))
	sp.Target = s.ID
	v := symAt(4, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 80, named("SP", sp.ID, 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", s, x, sp, v))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("v", 100), true, "x", 102))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("SP v; v->x = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestRegression_ForInitDoesNotLeakAfterLoop(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		fnScope   model.ScopeID = 2
		forScope  model.ScopeID = 3
		bodyScope model.ScopeID = 4
	)
	fn := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Scope = fileScope
	fn.Span = model.Span{Start: 10, End: 500}
	i := symAt(2, file, "i", model.SymbolVariable, model.NameSpaceOrdinary, 100, builtin("int", 0))
	i.Scope = forScope
	i.Flags = model.FlagLocal | model.FlagDefinition
	i.Span = model.Span{Start: 100, End: 110}
	// Same-name local without a scope record but inside the for span.
	j := symAt(3, file, "j", model.SymbolVariable, model.NameSpaceOrdinary, 100, builtin("int", 0))
	j.Flags = model.FlagLocal | model.FlagDefinition
	j.Span = model.Span{Start: 100, End: 110}
	j.NameSpan = model.Span{Start: 100, End: 101}
	ff := fileFacts(file, "/w/a.c", fn, i, j)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 600}},
		{ID: fnScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "f", Span: model.Span{Start: 10, End: 500}},
		{ID: forScope, Parent: fnScope, Kind: model.ScopeFor, Span: model.Span{Start: 90, End: 200}},
		{ID: bodyScope, Parent: forScope, Kind: model.ScopeBlock, Span: model.Span{Start: 120, End: 190}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	if hits, _, ok := env.lexicalLookup("i", model.NameSpaceOrdinary, 250); ok {
		t.Fatalf("for-init i leaked after loop: %v", symIDs(hits))
	}
	if hits, _, ok := env.lexicalLookup("j", model.NameSpaceOrdinary, 250); ok {
		t.Fatalf("unscoped for-local j leaked after loop: %v", symIDs(hits))
	}
	if hits, _, ok := env.lexicalLookup("i", model.NameSpaceOrdinary, 150); !ok || hits[0].ID != i.ID {
		t.Fatalf("for-init i not visible inside loop: %v ok=%v", symIDs(hits), ok)
	}
}

func TestRegression_InnermostScopeIgnoresZeroLengthFileScope(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		block     model.ScopeID = 2
	)
	local := symAt(1, file, "x", model.SymbolVariable, model.NameSpaceOrdinary, 100, builtin("int", 0))
	local.Scope = block
	local.Flags = model.FlagLocal | model.FlagDefinition
	local.Span = model.Span{Start: 100, End: 110}
	ff := fileFacts(file, "/w/a.c", local)
	// File scope has an invalid/zero-length span, as hand-built facts often do.
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile},
		{ID: block, Parent: fileScope, Kind: model.ScopeBlock, Span: model.Span{Start: 50, End: 200}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	if got := env.view.innermostScope(120); got != block {
		t.Fatalf("innermostScope = %d, want block %d", got, block)
	}
	if hits, _, ok := env.lexicalLookup("x", model.NameSpaceOrdinary, 120); !ok || hits[0].ID != local.ID {
		t.Fatalf("local x not visible with zero-length file scope: %v ok=%v", symIDs(hits), ok)
	}
}

func TestRegression_FileScopeSymbolWithFileScopeID(t *testing.T) {
	const file = model.FileID(1)
	const fileScope model.ScopeID = 1
	s := symAt(1, file, "global", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	s.Scope = fileScope
	ff := fileFacts(file, "/w/a.c", s)
	ff.Scopes = []model.Scope{{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 100}}}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	if hits, _, ok := env.lexicalLookup("global", model.NameSpaceOrdinary, 50); !ok || hits[0].ID != s.ID {
		t.Fatalf("file-scope symbol with Scope=fileScope not found: %v ok=%v", symIDs(hits), ok)
	}
}

func TestRegression_OutOfLineMemberShadowsGlobal(t *testing.T) {
	const file = model.FileID(1)
	const classScope model.ScopeID = 5
	widget := symAt(1, file, "Widget", model.SymbolClass, model.NameSpaceOrdinary, 10, model.Type{})
	widget.Span = model.Span{Start: 10, End: 100}
	field := symAt(2, file, "size", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	field.Scope = classScope
	field.ScopePath = "Widget"
	method := symAt(3, file, "area", model.SymbolFunction, model.NameSpaceOrdinary, 120, funcType(builtin("int", 0)))
	method.QualifiedName = "Widget::area"
	method.Span = model.Span{Start: 120, End: 200}
	global := symAt(4, file, "size", model.SymbolVariable, model.NameSpaceOrdinary, 5, builtin("double", 0))
	ff := fileFacts(file, "/w/a.cpp", widget, field, method, global)
	ff.Lang = model.LangCPP
	ff.Scopes = []model.Scope{
		{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 300}},
		{ID: classScope, Parent: 1, Kind: model.ScopeClass, Name: "Widget", Qualified: "Widget", Span: model.Span{Start: 10, End: 100}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	hits, _, ok := env.lexicalLookup("size", model.NameSpaceOrdinary, 150)
	if !ok || hits[0].ID != field.ID {
		t.Fatalf("out-of-line member did not shadow global: %v ok=%v", symIDs(hits), ok)
	}
}

func TestRegression_AnonymousMemberQualifiedName(t *testing.T) {
	const file = model.FileID(1)
	inner := symAt(1, file, "Inner", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	inner.Span = model.Span{Start: 10, End: 50}
	x := symAt(2, file, "x", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	x.ScopePath = "Inner"
	outer := symAt(3, file, "Outer", model.SymbolStruct, model.NameSpaceTag, 60, model.Type{})
	outer.Span = model.Span{Start: 60, End: 120}
	anon := symAt(4, file, "", model.SymbolField, model.NameSpaceMember, 80, named("Inner", inner.ID, 0))
	anon.ScopePath = "Outer"
	anon.Flags = model.FlagAnonymous | model.FlagDefinition
	v := symAt(5, file, "o", model.SymbolVariable, model.NameSpaceOrdinary, 130, named("Outer", outer.ID, 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", inner, x, outer, anon, v))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("o", 200), false, "x", 202))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("anonymous member lookup = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestRegression_SmartPointerTemplateArrow(t *testing.T) {
	const file = model.FileID(1)
	node := symAt(1, file, "Node", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	node.Span = model.Span{Start: 10, End: 60}
	value := symAt(2, file, "value", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	value.ScopePath = "Node"
	sp := symAt(3, file, "sp", model.SymbolVariable, model.NameSpaceOrdinary, 70, named("shared_ptr<Node>", 0, 0))
	ff := fileFacts(file, "/w/a.cpp", node, value, sp)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("sp", 100), true, "value", 103))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("shared_ptr<Node>->value = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestRegression_AutoWrapperShapesDetected(t *testing.T) {
	const file = model.FileID(1)
	base := symAt(1, file, "base", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	refAuto := symAt(2, file, "r", model.SymbolVariable, model.NameSpaceOrdinary, 30, ref(builtin("auto", model.QualConst), 0))
	ptrAuto := symAt(3, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 50, ptr(builtin("auto", 0), 0))
	rvAuto := symAt(4, file, "rv", model.SymbolVariable, model.NameSpaceOrdinary, 70, model.Type{Kind: model.TReference, Name: "&&", Elem: typePtr(builtin("auto", 0))})
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", base, refAuto, ptrAuto, rvAuto))
	f.addInit(file, refAuto.ID, identExpr("base", 40))
	f.addInit(file, ptrAuto.ID, Expr{Kind: ExprAddr, Span: model.Span{Start: 60, End: 65}, Child: &Expr{Kind: ExprIdent, Name: "base", Span: model.Span{Start: 61, End: 65}}})
	f.addInit(file, rvAuto.ID, Expr{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 80, End: 82}})
	resolver := newTestResolver(t, f, file)
	if tr := resolver.inferSymbolType(refAuto, false); tr.isUnknown() || TypeString(tr.Type) != "Reference(const int)" {
		t.Fatalf("const auto& = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	if tr := resolver.inferSymbolType(ptrAuto, false); tr.isUnknown() || TypeString(tr.Type) != "Pointer(int)" {
		t.Fatalf("auto* = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	if tr := resolver.inferSymbolType(rvAuto, false); !tr.isUnknown() || tr.Why != model.UnknownUnsupported {
		t.Fatalf("auto&& = %s why=%v, want UnknownUnsupported", TypeString(tr.Type), tr.Why)
	}
}

func TestRegression_StaticDifferentFilesNotSameEntity(t *testing.T) {
	const fileA = model.FileID(1)
	const fileB = model.FileID(2)
	a := symAt(1, fileA, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	a.Flags |= model.FlagStatic
	a.Linkage = model.LinkageInternal
	b := symAt(2, fileB, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	b.Flags |= model.FlagStatic
	b.Linkage = model.LinkageInternal
	f := newTestFacts()
	f.addFile(fileFacts(fileA, "/w/a.c", a))
	f.addFile(fileFacts(fileB, "/w/b.c", b))
	env := newTestEnv(t, f, fileA)
	if env.sameEntity(a, b) {
		t.Fatal("static symbols in different files compared as same entity")
	}
	// Conflicting declarations of the same name are not merged either.
	c := symAt(3, fileA, "shared", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("int", 0))
	d := symAt(4, fileA, "shared", model.SymbolVariable, model.NameSpaceOrdinary, 40, builtin("double", 0))
	env2 := newTestEnv(t, f, fileA)
	merged := env2.collapseSameEntities([]model.Symbol{c, d})
	if len(merged) != 2 {
		t.Fatalf("conflicting declarations merged into %d", len(merged))
	}
}

func TestRegression_ForwardRecordIsIncomplete(t *testing.T) {
	const file = model.FileID(1)
	forward := symAt(1, file, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	forward.Flags = model.FlagDeclaration
	p := symAt(2, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 30, ptr(named("S", forward.ID, 0), 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", forward, p))
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("p", 50), true, "m", 52))
	if !tr.isUnknown() || tr.Detail != "record_incomplete" {
		t.Fatalf("forward record member = %s detail=%q why=%v", TypeString(tr.Type), tr.Detail, tr.Why)
	}
}

func TestRegression_OutOfLineMethodCandidateExpansion(t *testing.T) {
	hdr := model.FileID(1)
	impl := model.FileID(2)
	const classScope model.ScopeID = 10
	widget := symAt(1, hdr, "Widget", model.SymbolClass, model.NameSpaceOrdinary, 10, model.Type{})
	widget.Span = model.Span{Start: 10, End: 80}
	decl := symAt(2, hdr, "grow", model.SymbolFunction, model.NameSpaceMember, 30, funcType(builtin("void", 0), builtin("int", 0)))
	decl.Scope = classScope
	decl.ScopePath = "Widget"
	decl.Flags = model.FlagDeclaration
	def := symAt(3, impl, "grow", model.SymbolFunction, model.NameSpaceOrdinary, 20, funcType(builtin("void", 0), builtin("int", 0)))
	def.QualifiedName = "Widget::grow"
	def.Flags = model.FlagDefinition
	ffHdr := fileFacts(hdr, "/w/widget.h", widget, decl)
	ffHdr.Scopes = []model.Scope{
		{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 100}},
		{ID: classScope, Parent: 1, Kind: model.ScopeClass, Name: "Widget", Qualified: "Widget", Span: model.Span{Start: 10, End: 80}},
	}
	f := newTestFacts()
	f.addFile(ffHdr)
	f.addFile(fileFacts(impl, "/w/widget.cpp", def))
	e := newEngine(f)
	ans := e.Implementation(ctxBG(), Query{File: hdr, Offset: 30})
	if len(ans.Locations) != 1 || ans.Locations[0].File != impl {
		t.Fatalf("out-of-line method implementation = %+v", ans.Locations)
	}
}

func TestRegression_ExprUnknownAndLiteralPropagateWhy(t *testing.T) {
	const file = model.FileID(1)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c"))
	resolver := newTestResolver(t, f, file)
	if tr := resolver.inferExpr(Expr{Kind: ExprUnknown, Why: model.UnknownMacro, Span: model.Span{Start: 1, End: 2}}); tr.Why != model.UnknownMacro {
		t.Fatalf("ExprUnknown why = %v, want macro", tr.Why)
	}
	if tr := resolver.inferExpr(Expr{Kind: ExprLiteral, Type: testUnknown(model.UnknownTemplate), Why: model.UnknownTemplate, Span: model.Span{Start: 1, End: 2}}); tr.Why != model.UnknownTemplate {
		t.Fatalf("ExprLiteral why = %v, want template", tr.Why)
	}
}
