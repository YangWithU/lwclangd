package analysis

import (
	"testing"

	"lwclangd/internal/model"
)

func symIDs(syms []model.Symbol) []model.SymbolID {
	out := make([]model.SymbolID, 0, len(syms))
	for _, s := range syms {
		out = append(out, s.ID)
	}
	return out
}

func requireIDs(t *testing.T, label string, syms []model.Symbol, want ...model.SymbolID) {
	t.Helper()
	got := symIDs(syms)
	if len(got) != len(want) {
		t.Fatalf("%s: got %v, want %v", label, got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("%s: got %v, want %v", label, got, want)
		}
	}
}

func TestCNamespacesSeparate(t *testing.T) {
	const file = model.FileID(1)
	v := symAt(1, file, "foo", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	tag := symAt(2, file, "foo", model.SymbolStruct, model.NameSpaceTag, 30, model.Type{})
	field := symAt(3, file, "x", model.SymbolField, model.NameSpaceMember, 50, builtin("int", 0))
	label := symAt(4, file, "L", model.SymbolLabel, model.NameSpaceLabel, 70, model.Type{})
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", v, tag, field, label))
	env := newTestEnv(t, f, file)
	hits, _, ok := env.lexicalLookup("foo", model.NameSpaceOrdinary, 100)
	if !ok {
		t.Fatal("ordinary foo not found")
	}
	requireIDs(t, "ordinary foo", hits, v.ID)
	hits, _, ok = env.lexicalLookup("foo", model.NameSpaceTag, 100)
	if !ok {
		t.Fatal("tag foo not found")
	}
	requireIDs(t, "tag foo", hits, tag.ID)
	hits, _, ok = env.lexicalLookup("x", model.NameSpaceMember, 100)
	if !ok {
		t.Fatal("member x not found")
	}
	requireIDs(t, "member x", hits, field.ID)
	hits, _, ok = env.lexicalLookup("L", model.NameSpaceLabel, 100)
	if !ok {
		t.Fatal("label L not found")
	}
	requireIDs(t, "label L", hits, label.ID)
	if hits, _, ok := env.lexicalLookup("foo", model.NameSpaceLabel, 100); ok {
		t.Fatalf("label lookup must not see ordinary foo: %v", symIDs(hits))
	}
}

func TestSourceOrderAndShadowing(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		fnScope   model.ScopeID = 2
		block     model.ScopeID = 3
	)
	globalX := symAt(1, file, "x", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	globalP := symAt(2, file, "p", model.SymbolVariable, model.NameSpaceOrdinary, 20, builtin("int", 0))
	lateGlobal := symAt(3, file, "z", model.SymbolVariable, model.NameSpaceOrdinary, 400, builtin("int", 0))
	fn := symAt(4, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("int", 0)))
	fn.Scope = fileScope
	fn.Span = model.Span{Start: 50, End: 500}
	param := symAt(5, file, "p", model.SymbolParameter, model.NameSpaceOrdinary, 60, builtin("int", 0))
	param.Scope = fnScope
	param.Flags = model.FlagLocal | model.FlagDefinition
	param.Span = model.Span{Start: 60, End: 70}
	localX := symAt(6, file, "x", model.SymbolVariable, model.NameSpaceOrdinary, 150, builtin("int", 0))
	localX.Scope = block
	localX.Flags = model.FlagLocal | model.FlagDefinition
	localX.Span = model.Span{Start: 150, End: 170}
	localY := symAt(7, file, "y", model.SymbolVariable, model.NameSpaceOrdinary, 180, builtin("int", 0))
	localY.Scope = block
	localY.Flags = model.FlagLocal | model.FlagDefinition
	localY.Span = model.Span{Start: 180, End: 200}

	ff := fileFacts(file, "/w/a.c", globalX, globalP, lateGlobal, fn, param, localX, localY)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 600}},
		{ID: fnScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "f", Span: model.Span{Start: 50, End: 500}},
		{ID: block, Parent: fnScope, Kind: model.ScopeBlock, Span: model.Span{Start: 100, End: 300}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)

	// File scope is order-insensitive.
	hits, _, ok := env.lexicalLookup("z", model.NameSpaceOrdinary, 60)
	if !ok {
		t.Fatal("file-scope symbol declared later should be visible")
	}
	requireIDs(t, "late global z", hits, lateGlobal.ID)

	// Before the local declaration ends, the local is not visible: the
	// initializer sees the outer declaration.
	hits, _, ok = env.lexicalLookup("x", model.NameSpaceOrdinary, 140)
	if !ok {
		t.Fatal("outer x should be visible before local declaration")
	}
	requireIDs(t, "x before local", hits, globalX.ID)
	hits, _, ok = env.lexicalLookup("x", model.NameSpaceOrdinary, 160)
	if !ok {
		t.Fatal("outer x should be visible inside local initializer span")
	}
	requireIDs(t, "x inside initializer", hits, globalX.ID)
	// After the declaration ends, the local shadows the global.
	hits, _, ok = env.lexicalLookup("x", model.NameSpaceOrdinary, 175)
	if !ok {
		t.Fatal("local x should be visible after declaration")
	}
	requireIDs(t, "x after local", hits, localX.ID)
	if hits, _, ok := env.lexicalLookup("y", model.NameSpaceOrdinary, 190); ok {
		t.Fatalf("y visible before its declaration ends: %v", symIDs(hits))
	}
	hits, _, ok = env.lexicalLookup("y", model.NameSpaceOrdinary, 205)
	if !ok {
		t.Fatal("y not visible after its declaration ends")
	}
	requireIDs(t, "y after end", hits, localY.ID)

	// Parameter shadows a global of the same name and is only visible after
	// its declaration end.
	hits, _, ok = env.lexicalLookup("p", model.NameSpaceOrdinary, 65)
	if !ok {
		t.Fatal("outer p should remain visible before parameter declaration ends")
	}
	requireIDs(t, "outer p before parameter end", hits, globalP.ID)
	hits, _, ok = env.lexicalLookup("p", model.NameSpaceOrdinary, 80)
	if !ok {
		t.Fatal("parameter p not found after declaration")
	}
	requireIDs(t, "parameter p", hits, param.ID)

	// File-scope symbols with an explicit file scope ID must remain visible.
	globalScopeSym := symAt(8, file, "withFileScope", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("int", 0))
	globalScopeSym.Scope = fileScope
	f2 := newTestFacts().addFile(fileFacts(file, "/w/b.c", globalScopeSym))
	ff2 := f2.files[file]
	ff2.Scopes = []model.Scope{{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 100}}}
	f2.files[file] = ff2
	env2 := newTestEnv(t, f2, file)
	hits, _, ok = env2.lexicalLookup("withFileScope", model.NameSpaceOrdinary, 50)
	if !ok {
		t.Fatal("file-scope symbol with Scope=fileScope not visible")
	}
	requireIDs(t, "file-scope symbol", hits, globalScopeSym.ID)
}

func TestControlFlowInitBindings(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope  model.ScopeID = 1
		fnScope    model.ScopeID = 2
		forScope   model.ScopeID = 3
		bodyScope  model.ScopeID = 4
		ifScope    model.ScopeID = 5
		whileScope model.ScopeID = 6
	)
	fn := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Scope = fileScope
	fn.Span = model.Span{Start: 10, End: 1000}
	forI := symAt(2, file, "i", model.SymbolVariable, model.NameSpaceOrdinary, 105, builtin("int", 0))
	forI.Scope = forScope
	forI.Flags = model.FlagLocal | model.FlagDefinition
	forI.Span = model.Span{Start: 105, End: 115}
	ifV := symAt(3, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 305, builtin("int", 0))
	ifV.Scope = ifScope
	ifV.Flags = model.FlagLocal | model.FlagDefinition
	ifV.Span = model.Span{Start: 305, End: 315}
	whileW := symAt(4, file, "w", model.SymbolVariable, model.NameSpaceOrdinary, 405, builtin("int", 0))
	whileW.Scope = whileScope
	whileW.Flags = model.FlagLocal | model.FlagDefinition
	whileW.Span = model.Span{Start: 405, End: 415}
	unscoped := symAt(5, file, "j", model.SymbolVariable, model.NameSpaceOrdinary, 505, builtin("int", 0))
	unscoped.Flags = model.FlagLocal | model.FlagDefinition
	unscoped.Span = model.Span{Start: 505, End: 515}
	// The unscoped local lies inside the for scope span.
	unscoped.Span = model.Span{Start: 105, End: 115}
	unscoped.NameSpan = model.Span{Start: 105, End: 106}

	ff := fileFacts(file, "/w/a.c", fn, forI, ifV, whileW, unscoped)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 1100}},
		{ID: fnScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "f", Span: model.Span{Start: 10, End: 1000}},
		{ID: forScope, Parent: fnScope, Kind: model.ScopeFor, Span: model.Span{Start: 100, End: 200}},
		{ID: bodyScope, Parent: forScope, Kind: model.ScopeBlock, Span: model.Span{Start: 120, End: 190}},
		{ID: ifScope, Parent: fnScope, Kind: model.ScopeBlock, Span: model.Span{Start: 300, End: 350}},
		{ID: whileScope, Parent: fnScope, Kind: model.ScopeBlock, Span: model.Span{Start: 400, End: 450}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)

	check := func(name, symName string, offset uint32, wantID model.SymbolID, wantOK bool) {
		t.Helper()
		hits, _, ok := env.lexicalLookup(symName, model.NameSpaceOrdinary, offset)
		if ok != wantOK {
			t.Fatalf("%s: ok=%v want %v (hits=%v)", name, ok, wantOK, symIDs(hits))
		}
		if wantOK {
			requireIDs(t, name, hits, wantID)
		}
	}
	check("i inside loop", "i", 150, forI.ID, true)
	check("i after loop", "i", 250, 0, false)
	check("v inside if", "v", 330, ifV.ID, true)
	check("v after if", "v", 380, 0, false)
	check("w inside while", "w", 430, whileW.ID, true)
	check("w after while", "w", 480, 0, false)
	check("unscoped j inside loop", "j", 150, unscoped.ID, true)
	check("unscoped j after loop", "j", 250, 0, false)
}

func TestMinimalSpanEnclosingFunction(t *testing.T) {
	const file = model.FileID(1)
	outer := symAt(1, file, "outer", model.SymbolFunction, model.NameSpaceOrdinary, 100, funcType(builtin("void", 0)))
	outer.Span = model.Span{Start: 100, End: 900}
	inner := symAt(2, file, "inner", model.SymbolFunction, model.NameSpaceOrdinary, 200, funcType(builtin("void", 0)))
	inner.Span = model.Span{Start: 200, End: 300}
	ff := fileFacts(file, "/w/a.c", outer, inner)
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	if fn, ok := env.view.enclosingFunction(250); !ok || fn.ID != inner.ID {
		t.Fatalf("enclosingFunction(250) = %+v ok=%v, want inner", fn, ok)
	}
	if fn, ok := env.view.enclosingFunction(500); !ok || fn.ID != outer.ID {
		t.Fatalf("enclosingFunction(500) = %+v ok=%v, want outer", fn, ok)
	}
}

func TestOutOfLineClassScopeResolution(t *testing.T) {
	const file = model.FileID(1)
	const classScope model.ScopeID = 10
	widget := symAt(1, file, "Widget", model.SymbolClass, model.NameSpaceOrdinary, 10, model.Type{})
	widget.Span = model.Span{Start: 10, End: 600}
	size := symAt(2, file, "size", model.SymbolField, model.NameSpaceMember, 500, builtin("int", 0))
	size.Scope = classScope
	size.ScopePath = "Widget"
	area := symAt(3, file, "area", model.SymbolFunction, model.NameSpaceOrdinary, 200, funcType(builtin("int", 0)))
	area.QualifiedName = "Widget::area"
	area.Span = model.Span{Start: 200, End: 400}
	globalSize := symAt(4, file, "size", model.SymbolVariable, model.NameSpaceOrdinary, 5, builtin("double", 0))
	ff := fileFacts(file, "/w/a.cpp", widget, size, area, globalSize)
	ff.Lang = model.LangCPP
	ff.Scopes = []model.Scope{
		{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 700}},
		{ID: classScope, Parent: 1, Kind: model.ScopeClass, Name: "Widget", Qualified: "Widget", Span: model.Span{Start: 10, End: 600}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	hits, _, ok := env.lexicalLookup("size", model.NameSpaceOrdinary, 350)
	if !ok {
		t.Fatal("out-of-line member size not found")
	}
	requireIDs(t, "out-of-line member size shadows global", hits, size.ID)
	if hits, _, ok := env.lexicalLookup("gadget_size", model.NameSpaceOrdinary, 350); ok {
		t.Fatalf("unexpected resolution of gadget_size: %v", symIDs(hits))
	}
	// Class members are order-insensitive: size is declared after area.
	hits, _, ok = env.lexicalLookup("size", model.NameSpaceOrdinary, 250)
	if !ok {
		t.Fatal("class member declared after method should still resolve")
	}
	requireIDs(t, "class member order-insensitive", hits, size.ID)
}

func staticFixture() (*testFacts, model.FileID, model.FileID, model.FileID, model.FileID, model.SymbolID, model.SymbolID) {
	impl := model.FileID(1)
	a := model.FileID(2)
	mid := model.FileID(3)
	b := model.FileID(4)
	other := model.FileID(5)
	helper := symAt(100, impl, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	helper.Flags |= model.FlagStatic
	helper.Linkage = model.LinkageInternal
	f := newTestFacts()
	f.addFile(fileFacts(impl, "/w/gas/impl.c", helper))
	f.addFile(model.FileFacts{File: a, Path: "/w/gas/a.c", Lang: model.LangC, Includes: []model.IncludeEdge{
		{File: a, Raw: "impl.c", Resolved: impl, Resolution: model.ResolutionExact, Guard: model.NoGuard},
	}})
	f.addFile(model.FileFacts{File: mid, Path: "/w/mid.h", Lang: model.LangC, Includes: []model.IncludeEdge{
		{File: mid, Raw: "gas/impl.c", Resolved: impl, Resolution: model.ResolutionTailMatch, Guard: model.NoGuard},
	}})
	f.addFile(model.FileFacts{File: b, Path: "/w/b.c", Lang: model.LangC, Includes: []model.IncludeEdge{
		{File: b, Raw: "mid.h", Resolved: mid, Resolution: model.ResolutionExact, Guard: model.NoGuard},
	}})
	f.addFile(fileFacts(other, "/w/ld/other.c"))
	return f, impl, a, b, other, helper.ID, 0
}

func TestStaticVisibilityIncludeClosure(t *testing.T) {
	f, impl, a, b, other, helperID, _ := staticFixture()
	// Definition file sees its own static symbol.
	env := newTestEnv(t, f, impl)
	requireIDs(t, "static in definition file", env.globalCandidates("helper", model.NameSpaceOrdinary), helperID)
	// Direct includer sees it.
	env = newTestEnv(t, f, a)
	requireIDs(t, "static in direct includer", env.globalCandidates("helper", model.NameSpaceOrdinary), helperID)
	// Transitive includer sees it at distance 2.
	env = newTestEnv(t, f, b)
	requireIDs(t, "static in transitive includer", env.globalCandidates("helper", model.NameSpaceOrdinary), helperID)
	if d, ok := env.distance(impl); !ok || d != 2 {
		t.Fatalf("include distance = %d ok=%v, want 2", d, ok)
	}
	// Unrelated file must not see it.
	env = newTestEnv(t, f, other)
	requireIDs(t, "static in unrelated file", env.globalCandidates("helper", model.NameSpaceOrdinary))
	// Definition query from the includer resolves to the static definition.
	f.addExpr(a, 50, Expr{Kind: ExprIdent, Name: "helper", Span: model.Span{Start: 50, End: 56}})
	f.addOcc(a, Occurrence{Span: model.Span{Start: 50, End: 56}, Name: "helper", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: a, Offset: 50})
	if len(ans.Locations) != 1 || ans.Locations[0].File != impl {
		t.Fatalf("definition from includer = %+v, want impl.c", ans.Locations)
	}
	// The unrelated file gets an empty, non-negative result.
	ans = e.Definition(ctxBG(), Query{File: other, Offset: 50})
	if len(ans.Locations) != 0 {
		t.Fatalf("definition from unrelated file = %+v, want empty", ans.Locations)
	}
	if ans.Evidence.SupportsNegativeClaim() {
		t.Fatal("phase 1 empty result must not support a negative claim")
	}
}

func TestStaticInlineHeaderVisibleToAllIncluders(t *testing.T) {
	util := model.FileID(10)
	a := model.FileID(11)
	b := model.FileID(12)
	other := model.FileID(13)
	clamp := symAt(200, util, "clamp", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0), builtin("int", 0), builtin("int", 0)))
	clamp.Flags |= model.FlagStatic | model.FlagInline
	clamp.Linkage = model.LinkageInternal
	f := newTestFacts()
	f.addFile(fileFacts(util, "/w/util.h", clamp))
	for _, id := range []model.FileID{a, b} {
		f.addFile(model.FileFacts{File: id, Path: "/w/src.c", Lang: model.LangC, Includes: []model.IncludeEdge{
			{File: id, Raw: "util.h", Resolved: util, Resolution: model.ResolutionExact, Guard: model.NoGuard},
		}})
	}
	f.addFile(fileFacts(other, "/w/other.c"))
	for _, id := range []model.FileID{a, b} {
		env := newTestEnv(t, f, id)
		requireIDs(t, "static inline header includer", env.globalCandidates("clamp", model.NameSpaceOrdinary), clamp.ID)
	}
	env := newTestEnv(t, f, other)
	requireIDs(t, "static inline non-includer", env.globalCandidates("clamp", model.NameSpaceOrdinary))
}

func TestSameNameStaticNotMerged(t *testing.T) {
	hdrA := model.FileID(20)
	hdrB := model.FileID(21)
	main := model.FileID(22)
	hA := symAt(300, hdrA, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	hA.Flags |= model.FlagStatic
	hA.Linkage = model.LinkageInternal
	hB := symAt(301, hdrB, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	hB.Flags |= model.FlagStatic
	hB.Linkage = model.LinkageInternal
	f := newTestFacts()
	f.addFile(fileFacts(hdrA, "/w/a/cfg.h", hA))
	f.addFile(fileFacts(hdrB, "/w/b/cfg.h", hB))
	f.addFile(model.FileFacts{File: main, Path: "/w/main.c", Lang: model.LangC, Includes: []model.IncludeEdge{
		{File: main, Raw: "a/cfg.h", Resolved: hdrA, Resolution: model.ResolutionExact, Guard: model.NoGuard},
		{File: main, Raw: "b/cfg.h", Resolved: hdrB, Resolution: model.ResolutionExact, Guard: model.NoGuard},
	}})
	env := newTestEnv(t, f, main)
	hits := env.globalCandidates("helper", model.NameSpaceOrdinary)
	if len(hits) != 2 {
		t.Fatalf("same-name static candidates = %v, want 2 distinct symbols", symIDs(hits))
	}
	seen := map[model.SymbolID]bool{}
	for _, s := range hits {
		seen[s.ID] = true
	}
	if !seen[hA.ID] || !seen[hB.ID] {
		t.Fatalf("static candidates missing: %v", symIDs(hits))
	}
	if env.sameEntity(hA, hB) {
		t.Fatal("static symbols in different files must not be the same entity")
	}
}

func TestExternDeclarationMatchesDefinition(t *testing.T) {
	hdr := model.FileID(30)
	src := model.FileID(31)
	decl := symAt(400, hdr, "g", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	decl.Flags = model.FlagDeclaration | model.FlagExtern
	decl.Linkage = model.LinkageExternal
	def := symAt(401, src, "g", model.SymbolVariable, model.NameSpaceOrdinary, 20, builtin("int", 0))
	def.Flags = model.FlagDefinition
	def.Linkage = model.LinkageExternal
	f := newTestFacts()
	f.addFile(fileFacts(hdr, "/w/g.h", decl))
	f.addFile(fileFacts(src, "/w/g.c", def))
	f.addExpr(hdr, 50, Expr{Kind: ExprIdent, Name: "g", Span: model.Span{Start: 50, End: 51}})
	f.addOcc(hdr, Occurrence{Span: model.Span{Start: 50, End: 51}, Name: "g", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: hdr, Offset: 50})
	if len(ans.Locations) != 1 || ans.Locations[0].File != src {
		t.Fatalf("definition of extern decl = %+v, want definition in g.c", ans.Locations)
	}
	// Declaration query from the definition returns the header declaration.
	ans = e.Declaration(ctxBG(), Query{File: src, Offset: 20})
	if len(ans.Locations) != 1 || ans.Locations[0].File != hdr {
		t.Fatalf("declaration of definition = %+v, want declaration in g.h", ans.Locations)
	}
}

func TestMacroCandidateRealSourceBeatsSynthetic(t *testing.T) {
	cur := model.FileID(2)
	hdr := model.FileID(3)
	synth := model.Macro{File: cur, Name: "LIMIT", Body: "synthetic", Class: model.MacroConstant, Guard: model.NoGuard}
	local := model.Macro{File: cur, Name: "LIMIT", Body: "local", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 10, End: 30}}
	header := model.Macro{File: hdr, Name: "LIMIT", Body: "header", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 5, End: 25}}

	ffCur := fileFacts(cur, "/w/a.c")
	ffCur.Macros = []model.Macro{synth}
	ffCur.Includes = []model.IncludeEdge{{File: cur, Raw: "limits.h", Resolved: hdr, Resolution: model.ResolutionExact, Guard: model.NoGuard}}
	ffHdr := fileFacts(hdr, "/w/limits.h")
	ffHdr.Macros = []model.Macro{header}

	f := newTestFacts().addFile(ffCur).addFile(ffHdr)
	env := newTestEnv(t, f, cur)
	got := env.macroCandidates("LIMIT", 100)
	if len(got) != 2 {
		t.Fatalf("macroCandidates = %+v, want 2 candidates", got)
	}
	if !got[0].macro.Span.Valid() || got[0].macro.Body != "header" || got[0].file != hdr {
		t.Fatalf("first macro = %+v, want real header definition", got[0])
	}
	if got[1].macro.Span.Valid() || got[1].macro.Body != "synthetic" {
		t.Fatalf("second macro = %+v, want synthetic current-file macro", got[1])
	}

	// A real current-file definition still beats the real header definition.
	ffCur.Macros = []model.Macro{synth, local}
	f = newTestFacts().addFile(ffCur).addFile(ffHdr)
	env = newTestEnv(t, f, cur)
	got = env.macroCandidates("LIMIT", 100)
	if len(got) != 3 {
		t.Fatalf("macroCandidates = %+v, want 3 candidates", got)
	}
	if got[0].macro.Body != "local" || got[1].macro.Body != "header" || got[2].macro.Body != "synthetic" {
		t.Fatalf("macro order = %+v, want local, header, synthetic", got)
	}
}

func TestHeaderContextSelectsTUEnvironment(t *testing.T) {
	hdr := model.FileID(40)
	a := model.FileID(41)
	b := model.FileID(42)
	clamp := symAt(500, hdr, "clamp", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	clamp.Flags |= model.FlagStatic
	clamp.Linkage = model.LinkageInternal
	sub := model.FileID(43)
	subStatic := symAt(501, sub, "sub_only", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	subStatic.Flags |= model.FlagStatic
	subStatic.Linkage = model.LinkageInternal
	helperA := symAt(502, a, "only_a", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	helperA.Flags |= model.FlagStatic
	helperA.Linkage = model.LinkageInternal
	helperB := symAt(503, b, "only_b", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	helperB.Flags |= model.FlagStatic
	helperB.Linkage = model.LinkageInternal
	macroA := model.Macro{File: a, Name: "WIDTH", Body: "32", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 20, End: 31}}
	macroB := model.Macro{File: b, Name: "WIDTH", Body: "64", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 20, End: 31}}
	ffHdr := fileFacts(hdr, "/w/util.h", clamp)
	ffHdr.Includes = []model.IncludeEdge{{File: hdr, Raw: "sub.h", Resolved: sub, Resolution: model.ResolutionExact, Guard: model.NoGuard}}
	ffA := fileFacts(a, "/w/a.c", helperA)
	ffA.Includes = []model.IncludeEdge{{File: a, Raw: "util.h", Resolved: hdr, Resolution: model.ResolutionExact, Guard: model.NoGuard}}
	ffA.Macros = []model.Macro{macroA}
	ffB := fileFacts(b, "/w/b.c", helperB)
	ffB.Includes = []model.IncludeEdge{{File: b, Raw: "util.h", Resolved: hdr, Resolution: model.ResolutionExact, Guard: model.NoGuard}}
	ffB.Macros = []model.Macro{macroB}
	f := newTestFacts()
	f.addFile(ffHdr)
	f.addFile(fileFacts(sub, "/w/sub.h", subStatic))
	f.addFile(ffA)
	f.addFile(ffB)
	f.headerCtx[hdr] = a

	env := newTestEnv(t, f, hdr)
	requireIDs(t, "context a static", env.globalCandidates("only_a", model.NameSpaceOrdinary), helperA.ID)
	requireIDs(t, "non-context b static", env.globalCandidates("only_b", model.NameSpaceOrdinary))
	requireIDs(t, "sub static via context closure", env.globalCandidates("sub_only", model.NameSpaceOrdinary), subStatic.ID)
	macros := env.macroCandidates("WIDTH", 100)
	if len(macros) == 0 || macros[0].macro.Body != "32" || macros[0].file != a {
		t.Fatalf("header context macro = %+v, want a.c WIDTH=32", macros)
	}

	// Switching the header context changes the visible environment.
	f.headerCtx[hdr] = b
	env = newTestEnv(t, f, hdr)
	requireIDs(t, "context b static", env.globalCandidates("only_b", model.NameSpaceOrdinary), helperB.ID)
	requireIDs(t, "non-context a static", env.globalCandidates("only_a", model.NameSpaceOrdinary))
	macros = env.macroCandidates("WIDTH", 100)
	if len(macros) == 0 || macros[0].macro.Body != "64" || macros[0].file != b {
		t.Fatalf("switched header context macro = %+v, want b.c WIDTH=64", macros)
	}
}
