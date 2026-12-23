package analysis

import (
	"testing"

	"lwclangd/internal/model"
)

func memberExpr(recv Expr, arrow bool, name string, start uint32) Expr {
	return Expr{Kind: ExprMember, Name: name, Arrow: arrow, Span: model.Span{Start: start, End: start + uint32(len(name))}, Child: &recv}
}

func identExpr(name string, start uint32) Expr {
	return Expr{Kind: ExprIdent, Name: name, Span: model.Span{Start: start, End: start + uint32(len(name))}}
}

func TestMemberResolutionByReceiverType(t *testing.T) {
	const file = model.FileID(1)
	reader := symAt(1, file, "reader", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	reader.Span = model.Span{Start: 10, End: 60}
	rRun := symAt(2, file, "run", model.SymbolField, model.NameSpaceMember, 30, funcType(builtin("int", 0), builtin("int", 0)))
	rRun.ScopePath = "reader"
	writer := symAt(3, file, "writer", model.SymbolStruct, model.NameSpaceTag, 70, model.Type{})
	writer.Span = model.Span{Start: 70, End: 120}
	wRun := symAt(4, file, "run", model.SymbolField, model.NameSpaceMember, 90, funcType(builtin("double", 0), builtin("double", 0)))
	wRun.ScopePath = "writer"
	readerVar := symAt(5, file, "r", model.SymbolVariable, model.NameSpaceOrdinary, 130, named("reader", reader.ID, 0))
	readerPtr := symAt(6, file, "rp", model.SymbolVariable, model.NameSpaceOrdinary, 150, ptr(named("reader", reader.ID, 0), 0))
	writerVar := symAt(7, file, "w", model.SymbolVariable, model.NameSpaceOrdinary, 170, named("writer", writer.ID, 0))
	// typedef pointer chain: typedef writer *writer_ptr;
	writerPtr := symAt(8, file, "writer_ptr", model.SymbolTypedef, model.NameSpaceOrdinary, 190, ptr(named("writer", writer.ID, 0), 0))
	writerPtr.Target = writer.ID
	wpVar := symAt(9, file, "wp", model.SymbolVariable, model.NameSpaceOrdinary, 210, named("writer_ptr", writerPtr.ID, 0))

	ff := fileFacts(file, "/w/a.c", reader, rRun, writer, wRun, readerVar, readerPtr, writerVar, writerPtr, wpVar)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)

	cases := []struct {
		name string
		expr Expr
		want string
		why  model.UnknownWhy
	}{
		{"r.run", memberExpr(identExpr("r", 300), false, "run", 302), "Function(Ret=int, Params=[int])", model.UnknownNone},
		{"rp->run", memberExpr(identExpr("rp", 310), true, "run", 314), "Function(Ret=int, Params=[int])", model.UnknownNone},
		{"w.run", memberExpr(identExpr("w", 320), false, "run", 322), "Function(Ret=double, Params=[double])", model.UnknownNone},
		{"wp->run", memberExpr(identExpr("wp", 330), true, "run", 334), "Function(Ret=double, Params=[double])", model.UnknownNone},
		{"rp.run", memberExpr(identExpr("rp", 340), false, "run", 343), "", model.UnknownUnsupported},
		{"r->run", memberExpr(identExpr("r", 350), true, "run", 353), "", model.UnknownUnsupported},
	}
	for _, tc := range cases {
		tr := resolver.inferExpr(tc.expr)
		if tc.why != model.UnknownNone {
			if !tr.isUnknown() || tr.Why != tc.why {
				t.Errorf("%s = %s why=%v detail=%s, want unknown why=%v", tc.name, TypeString(tr.Type), tr.Why, tr.Detail, tc.why)
			}
			continue
		}
		if tr.isUnknown() {
			t.Errorf("%s unknown why=%v detail=%s", tc.name, tr.Why, tr.Detail)
			continue
		}
		if got := TypeString(tr.Type); got != tc.want {
			t.Errorf("%s type = %s, want %s", tc.name, got, tc.want)
		}
	}
}

func TestMemberAccessFailureReasons(t *testing.T) {
	const file = model.FileID(1)
	forward := symAt(1, file, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	forward.Flags = model.FlagDeclaration
	pForward := symAt(2, file, "pf", model.SymbolVariable, model.NameSpaceOrdinary, 30, ptr(named("S", forward.ID, 0), 0))
	complete := symAt(3, file, "T", model.SymbolStruct, model.NameSpaceTag, 50, model.Type{})
	complete.Span = model.Span{Start: 50, End: 100}
	x := symAt(4, file, "x", model.SymbolField, model.NameSpaceMember, 70, builtin("int", 0))
	x.ScopePath = "T"
	pComplete := symAt(5, file, "pt", model.SymbolVariable, model.NameSpaceOrdinary, 110, ptr(named("T", complete.ID, 0), 0))
	intVar := symAt(6, file, "i", model.SymbolVariable, model.NameSpaceOrdinary, 130, builtin("int", 0))
	pp := symAt(7, file, "pp", model.SymbolVariable, model.NameSpaceOrdinary, 150, ptr(ptr(builtin("int", 0), 0), 0))
	ff := fileFacts(file, "/w/a.c", forward, pForward, complete, x, pComplete, intVar, pp)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)

	cases := []struct {
		name       string
		expr       Expr
		wantDetail string
	}{
		{"forward record missing member", memberExpr(identExpr("pf", 200), true, "m", 204), "record_incomplete"},
		{"complete record missing member", memberExpr(identExpr("pt", 210), true, "missing", 214), "member_not_found"},
		{"dot on int", memberExpr(identExpr("i", 220), false, "x", 222), "not_record"},
		{"arrow on int", memberExpr(identExpr("i", 230), true, "x", 233), "not_pointer"},
		{"arrow on int**", memberExpr(identExpr("pp", 240), true, "x", 243), "not_record"},
	}
	for _, tc := range cases {
		tr := resolver.inferExpr(tc.expr)
		if !tr.isUnknown() {
			t.Errorf("%s = %s, want unknown", tc.name, TypeString(tr.Type))
			continue
		}
		if tr.Detail != tc.wantDetail {
			t.Errorf("%s detail = %q, want %q (why=%v)", tc.name, tr.Detail, tc.wantDetail, tr.Why)
		}
	}
}

func TestForwardDeclarationThenDefinitionResolves(t *testing.T) {
	const file = model.FileID(1)
	forward := symAt(1, file, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	forward.Flags = model.FlagDeclaration
	def := symAt(2, file, "S", model.SymbolStruct, model.NameSpaceTag, 30, model.Type{})
	def.Span = model.Span{Start: 30, End: 80}
	x := symAt(3, file, "x", model.SymbolField, model.NameSpaceMember, 50, builtin("int", 0))
	x.ScopePath = "S"
	p := symAt(4, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 90, ptr(named("S", forward.ID, 0), 0))
	ff := fileFacts(file, "/w/a.c", forward, def, x, p)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("p", 120), true, "x", 122))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("p->x after forward declaration = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestUnknownReceiverWeakMatchAndLowConfidence(t *testing.T) {
	const file = model.FileID(1)
	a := symAt(1, file, "A", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	a.Span = model.Span{Start: 10, End: 50}
	ax := symAt(2, file, "shared", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	ax.ScopePath = "A"
	b := symAt(3, file, "B", model.SymbolStruct, model.NameSpaceTag, 60, model.Type{})
	b.Span = model.Span{Start: 60, End: 100}
	bx := symAt(4, file, "shared", model.SymbolField, model.NameSpaceMember, 80, builtin("double", 0))
	bx.ScopePath = "B"
	get := symAt(5, file, "get", model.SymbolFunction, model.NameSpaceOrdinary, 110, testUnknown(model.UnknownUnresolvedTypedef))
	ff := fileFacts(file, "/w/a.c", a, ax, b, bx, get)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)

	expr := memberExpr(
		Expr{Kind: ExprCall, Span: model.Span{Start: 200, End: 205},
			Child: &Expr{Kind: ExprIdent, Name: "get", Span: model.Span{Start: 200, End: 203}}},
		true, "shared", 206)
	tr := resolver.inferExpr(expr)
	if !tr.isUnknown() {
		t.Fatalf("unknown receiver must not infer a type, got %s", TypeString(tr.Type))
	}
	if tr.Detail != "receiver unknown" {
		t.Fatalf("unknown receiver detail = %q", tr.Detail)
	}

	// Navigation falls back to weak name matching and marks low confidence.
	f.addExpr(file, 206, expr)
	f.addOcc(file, Occurrence{Span: model.Span{Start: 206, End: 212}, Name: "shared", Kind: OccurrenceMember, NS: model.NameSpaceMember})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 206})
	if len(ans.Locations) != 2 {
		t.Fatalf("weak member candidates = %d, want 2", len(ans.Locations))
	}
	for _, loc := range ans.Locations {
		if loc.Confidence != model.ConfidenceHeuristic {
			t.Errorf("weak member confidence = %v, want heuristic", loc.Confidence)
		}
		if loc.Evidence.Fidelity != model.FidelitySyntactic {
			t.Errorf("weak member fidelity = %v, want syntactic", loc.Evidence.Fidelity)
		}
	}
	if ans.Evidence.SupportsNegativeClaim() {
		t.Fatal("weak result must not support a negative claim")
	}
}

func TestOverloadGroupingAndNoMerging(t *testing.T) {
	const file = model.FileID(1)
	f1 := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0), builtin("int", 0)))
	f2 := symAt(2, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("void", 0), builtin("int", 0), builtin("int", 0)))
	f2.QualifiedName = "f"
	g1 := symAt(3, file, "g", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("void", 0), builtin("int", 0)))
	g2 := symAt(4, file, "g", model.SymbolFunction, model.NameSpaceOrdinary, 70, funcType(builtin("void", 0), builtin("double", 0)))
	tmpl := symAt(5, file, "h", model.SymbolFunction, model.NameSpaceOrdinary, 90, funcType(builtin("void", 0), named("T", 0, 0)))
	tmpl.Signature = "template <typename T> void h(T)"
	tmpl2 := symAt(6, file, "h", model.SymbolFunction, model.NameSpaceOrdinary, 110, testUnknown(model.UnknownTemplate))
	ff := fileFacts(file, "/w/a.cpp", f1, f2, g1, g2, tmpl, tmpl2)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	if hits := env.globalCandidates("f", model.NameSpaceOrdinary); len(hits) != 2 {
		t.Fatalf("overloads by arity = %d, want 2", len(hits))
	}
	if hits := env.globalCandidates("g", model.NameSpaceOrdinary); len(hits) != 2 {
		t.Fatalf("overloads by parameter type = %d, want 2", len(hits))
	}
	if env.sameEntity(f1, f2) {
		t.Fatal("overloads with different arity must not be merged")
	}
	if env.sameEntity(g1, g2) {
		t.Fatal("overloads with different parameter types must not be merged")
	}
	if hits := env.globalCandidates("h", model.NameSpaceOrdinary); len(hits) != 0 {
		t.Fatalf("template declarations must be excluded, got %d", len(hits))
	}
	if !env.e.isTemplateSymbol(tmpl) || !env.e.isTemplateSymbol(tmpl2) {
		t.Fatal("template detection missed")
	}
}

func TestMemberCallOverloadByArity(t *testing.T) {
	const file = model.FileID(1)
	o := symAt(1, file, "O", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	o.Span = model.Span{Start: 10, End: 100}
	get1 := symAt(2, file, "get", model.SymbolFunction, model.NameSpaceMember, 30, funcType(builtin("int", 0), builtin("int", 0)))
	get1.ScopePath = "O"
	get2 := symAt(3, file, "get", model.SymbolFunction, model.NameSpaceMember, 50, funcType(builtin("double", 0), builtin("int", 0), builtin("int", 0)))
	get2.ScopePath = "O"
	oVar := symAt(4, file, "o", model.SymbolVariable, model.NameSpaceOrdinary, 110, named("O", o.ID, 0))
	ff := fileFacts(file, "/w/a.cpp", o, get1, get2, oVar)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	callOne := Expr{Kind: ExprCall, Span: model.Span{Start: 200, End: 210},
		Child: &Expr{Kind: ExprMember, Name: "get", Span: model.Span{Start: 200, End: 203},
			Child: &Expr{Kind: ExprIdent, Name: "o", Span: model.Span{Start: 198, End: 199}}},
		Args: []Expr{{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 204, End: 205}}}}
	tr := resolver.inferExpr(callOne)
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("o.get(1) = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	callTwo := Expr{Kind: ExprCall, Span: model.Span{Start: 220, End: 232},
		Child: &Expr{Kind: ExprMember, Name: "get", Span: model.Span{Start: 220, End: 223},
			Child: &Expr{Kind: ExprIdent, Name: "o", Span: model.Span{Start: 218, End: 219}}},
		Args: []Expr{
			{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 224, End: 225}},
			{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 227, End: 228}},
		}}
	tr = resolver.inferExpr(callTwo)
	if tr.isUnknown() || TypeString(tr.Type) != "double" {
		t.Fatalf("o.get(1,2) = %s why=%v", TypeString(tr.Type), tr.Why)
	}
	// The call site narrows navigation candidates by arity too.
	f.addExpr(file, 200, callOne)
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 200})
	if len(ans.Locations) != 1 {
		t.Fatalf("o.get(1) navigation candidates = %d, want 1", len(ans.Locations))
	}
}

func TestBaseClassMemberLookup(t *testing.T) {
	const file = model.FileID(1)
	base := symAt(1, file, "Base", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	base.Span = model.Span{Start: 10, End: 60}
	bx := symAt(2, file, "x", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	bx.ScopePath = "Base"
	derived := symAt(3, file, "Derived", model.SymbolClass, model.NameSpaceTag, 70, model.Type{})
	derived.Span = model.Span{Start: 70, End: 110}
	dVar := symAt(4, file, "d", model.SymbolVariable, model.NameSpaceOrdinary, 120, named("Derived", derived.ID, 0))
	ff := fileFacts(file, "/w/a.cpp", base, bx, derived, dVar)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	f.addBases(file, derived.ID, base.ID)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("d", 200), false, "x", 202))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("derived base member d.x = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
	if tr.Confidence > model.ConfidenceStrong {
		t.Fatalf("base member confidence = %v, want at most strong", tr.Confidence)
	}
}

func TestNamedInlineUnionDoesNotLeakMembers(t *testing.T) {
	const file = model.FileID(1)
	inner := symAt(1, file, "Inner", model.SymbolUnion, model.NameSpaceTag, 10, model.Type{})
	inner.Span = model.Span{Start: 10, End: 50}
	x := symAt(2, file, "x", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	x.ScopePath = "Inner"
	outer := symAt(3, file, "Outer", model.SymbolStruct, model.NameSpaceTag, 60, model.Type{})
	outer.Span = model.Span{Start: 60, End: 120}
	u := symAt(4, file, "u", model.SymbolField, model.NameSpaceMember, 80, named("Inner", inner.ID, 0))
	u.ScopePath = "Outer"
	oVar := symAt(5, file, "o", model.SymbolVariable, model.NameSpaceOrdinary, 130, named("Outer", outer.ID, 0))
	ff := fileFacts(file, "/w/a.c", inner, x, outer, u, oVar)
	f := newTestFacts().addFile(ff)
	resolver := newTestResolver(t, f, file)
	tr := resolver.inferExpr(memberExpr(identExpr("o", 200), false, "x", 202))
	if !tr.isUnknown() || tr.Detail != "member_not_found" {
		t.Fatalf("named union member leak: type=%s detail=%q why=%v", TypeString(tr.Type), tr.Detail, tr.Why)
	}
	tr = resolver.inferExpr(memberExpr(memberExpr(identExpr("o", 210), false, "u", 212), false, "x", 214))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("o.u.x = %s why=%v detail=%s", TypeString(tr.Type), tr.Why, tr.Detail)
	}
}

func TestSameNameStructsInDifferentFilesNotConflated(t *testing.T) {
	fileA := model.FileID(1)
	fileB := model.FileID(2)
	sA := symAt(1, fileA, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	sA.Span = model.Span{Start: 10, End: 60}
	aField := symAt(2, fileA, "a", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	aField.ScopePath = "S"
	pA := symAt(3, fileA, "p", model.SymbolVariable, model.NameSpaceOrdinary, 70, ptr(named("S", sA.ID, 0), 0))

	sB := symAt(4, fileB, "S", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	sB.Span = model.Span{Start: 10, End: 60}
	bField := symAt(5, fileB, "a", model.SymbolField, model.NameSpaceMember, 30, builtin("double", 0))
	bField.ScopePath = "S"

	f := newTestFacts()
	f.addFile(fileFacts(fileA, "/w/a.c", sA, aField, pA))
	f.addFile(fileFacts(fileB, "/w/b.c", sB, bField))
	resolver := newTestResolver(t, f, fileA)
	tr := resolver.inferExpr(memberExpr(identExpr("p", 200), true, "a", 202))
	if tr.isUnknown() || TypeString(tr.Type) != "int" {
		t.Fatalf("p->a = %s why=%v detail=%s, want int from file A", TypeString(tr.Type), tr.Why, tr.Detail)
	}
	if len(tr.Candidates) != 1 || tr.Candidates[0].File != fileA {
		t.Fatalf("p->a candidates = %+v, want only file A member", tr.Candidates)
	}
}
