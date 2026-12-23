package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func rankCandidate(tier, distance int, guard model.GuardState, def, decl bool, sig, shared, relLen int, path string) candidate {
	flags := model.SymbolFlags(0)
	if def {
		flags |= model.FlagDefinition
	}
	if decl {
		flags |= model.FlagDeclaration
	}
	c := candidate{
		tier:     tier,
		distance: distance,
		guard:    guard,
		sig:      sig,
		shared:   shared,
		relLen:   relLen,
		path:     path,
		fileID:   model.FileID(tier + 1),
	}
	c.sym = model.Symbol{ID: model.SymbolID(tier + 1), Flags: flags}
	return c
}

func TestCandidateRankingTuple(t *testing.T) {
	base := rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a.c")
	check := func(name string, a, b candidate, kind queryKind) {
		t.Helper()
		if !candidateLess(a, b, kind) {
			t.Errorf("%s: expected a before b", name)
		}
		if candidateLess(b, a, kind) {
			t.Errorf("%s: order must be strict", name)
		}
	}
	check("visibility tier", rankCandidate(0, 0, model.GuardInactive, false, true, 2, 0, 99, "/z.c"), base, queryDefinition)
	check("include distance", rankCandidate(2, 1, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"),
		rankCandidate(2, 2, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"), queryDefinition)
	check("guard active before unknown", rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"),
		rankCandidate(1, 0, model.GuardUnknown, true, false, 0, 1, 2, "/w/a.c"), queryDefinition)
	check("guard unknown before inactive", rankCandidate(1, 0, model.GuardUnknown, true, false, 0, 1, 2, "/w/a.c"),
		rankCandidate(1, 0, model.GuardInactive, true, false, 0, 1, 2, "/w/a.c"), queryDefinition)
	check("definition preference", rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"),
		rankCandidate(1, 0, model.GuardActive, false, true, 0, 1, 2, "/w/a.c"), queryDefinition)
	check("declaration preference", rankCandidate(1, 0, model.GuardActive, false, true, 0, 1, 2, "/w/a.c"),
		rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"), queryDeclaration)
	check("signature match", rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a.c"),
		rankCandidate(1, 0, model.GuardActive, true, false, 1, 1, 2, "/w/a.c"), queryDefinition)
	check("shared directory prefix", rankCandidate(1, 0, model.GuardActive, true, false, 0, 3, 2, "/w/a/x.c"),
		rankCandidate(1, 0, model.GuardActive, true, false, 0, 1, 2, "/w/a/x.c"), queryDefinition)
	check("shorter relative path", rankCandidate(1, 0, model.GuardActive, true, false, 0, 2, 1, "/w/a/x.c"),
		rankCandidate(1, 0, model.GuardActive, true, false, 0, 2, 3, "/w/a/x.c"), queryDefinition)
	check("path lexical order", rankCandidate(1, 0, model.GuardActive, true, false, 0, 2, 1, "/w/a/a.c"),
		rankCandidate(1, 0, model.GuardActive, true, false, 0, 2, 1, "/w/a/b.c"), queryDefinition)

	// Root priority is part of the visibility tier and outranks guard state.
	rootA := rankCandidate(4, 0, model.GuardInactive, false, true, 2, 0, 99, "/lib/a.c")
	rootA.hasRoot = true
	rootA.rootKind = model.RootLibrary
	rootA.rootPriority = 1
	rootB := rankCandidate(4, 0, model.GuardActive, true, false, 0, 9, 1, "/lib/b.c")
	rootB.hasRoot = true
	rootB.rootKind = model.RootLibrary
	rootB.rootPriority = 10
	check("root priority before guard", rootA, rootB, queryDefinition)
}

func TestSignatureMatchRank(t *testing.T) {
	sym := symAt(1, 1, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0), builtin("double", 0)))
	if got := signatureMatchRank(sym, &callInfo{arity: 2, argTypes: []model.Type{builtin("int", 0), builtin("double", 0)}, known: true}); got != 0 {
		t.Errorf("exact signature rank = %d, want 0", got)
	}
	if got := signatureMatchRank(sym, &callInfo{arity: 2, known: true}); got != 1 {
		t.Errorf("arity-only signature rank = %d, want 1", got)
	}
	if got := signatureMatchRank(sym, &callInfo{arity: 1, known: true}); got != 2 {
		t.Errorf("mismatched arity rank = %d, want 2", got)
	}
	if got := signatureMatchRank(sym, &callInfo{arity: 2, argTypes: []model.Type{builtin("double", 0), builtin("double", 0)}, known: true}); got != 1 {
		t.Errorf("type mismatch rank = %d, want 1", got)
	}
}

func TestTiesReturnAllCandidates(t *testing.T) {
	const (
		mainFile = model.FileID(1)
		f1       = model.FileID(2)
		f2       = model.FileID(3)
	)
	foo1 := symAt(10, f1, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	foo2 := symAt(11, f2, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts()
	f.roots = []model.Root{{Name: "ws", Path: "/w", Kind: model.RootWorkspace}}
	f.addFile(fileFacts(mainFile, "/w/main.c"))
	f.addFile(fileFacts(f1, "/w/a/one.c", foo1))
	f.addFile(fileFacts(f2, "/w/a/two.c", foo2))
	f.addExpr(mainFile, 50, identExpr("foo", 50))
	f.addOcc(mainFile, Occurrence{Span: model.Span{Start: 50, End: 53}, Name: "foo", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: mainFile, Offset: 50})
	if len(ans.Locations) != 2 {
		t.Fatalf("tied candidates = %d, want 2", len(ans.Locations))
	}
	// Deterministic path ordering: one.c before two.c.
	if ans.Locations[0].Path != "/w/a/one.c" || ans.Locations[1].Path != "/w/a/two.c" {
		t.Fatalf("tie order = %q, %q", ans.Locations[0].Path, ans.Locations[1].Path)
	}
	if ans.Confidence != model.ConfidenceWeak {
		t.Fatalf("tied candidate confidence = %v, want weak", ans.Confidence)
	}
	if ans.Evidence.Fidelity != model.FidelityIndexed {
		t.Fatalf("fidelity = %v, want indexed", ans.Evidence.Fidelity)
	}
	if ans.Evidence.SupportsNegativeClaim() {
		t.Fatal("tied result must not support a negative claim")
	}
	if ans.Evidence.Status != model.StatusDegraded {
		t.Fatalf("status = %v, want degraded", ans.Evidence.Status)
	}
}

func TestEvidenceAndConfidenceRules(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		block     model.ScopeID = 2
	)
	local := symAt(1, file, "local", model.SymbolVariable, model.NameSpaceOrdinary, 100, builtin("int", 0))
	local.Scope = block
	local.Flags = model.FlagLocal | model.FlagDefinition
	global := symAt(2, file, "global", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	unknownGuard := symAt(3, file, "unknownGuard", model.SymbolVariable, model.NameSpaceOrdinary, 20, builtin("int", 0))
	unknownGuard.Guard = 0
	inactiveGuard := symAt(4, file, "inactiveGuard", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("int", 0))
	inactiveGuard.Guard = 1
	assumed := symAt(5, file, "assumedVar", model.SymbolVariable, model.NameSpaceOrdinary, 40, builtin("int", 0))
	assumed.Flags |= model.FlagAssumed
	originUnknown := symAt(6, file, "originUnknown", model.SymbolVariable, model.NameSpaceOrdinary, 50, builtin("int", 0))
	originUnknown.Origin = model.OriginUnknown
	ff := fileFacts(file, "/w/a.c", local, global, unknownGuard, inactiveGuard, assumed, originUnknown)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 500}},
		{ID: block, Parent: fileScope, Kind: model.ScopeBlock, Span: model.Span{Start: 90, End: 200}},
	}
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, State: model.GuardUnknown, Span: model.Span{Start: 15, End: 25}},
		{Parent: model.NoGuard, State: model.GuardInactive, Span: model.Span{Start: 25, End: 35}},
	}
	f := newTestFacts().addFile(ff)
	env := newTestEnv(t, f, file)
	prepare := func(s model.Symbol, lexical bool) candidate {
		c := newSymbolCandidate(s, lexical, false, false, model.ScopeFile)
		env.prepareCandidate(&c, buildOptions{kind: queryDefinition})
		return c
	}

	c := prepare(local, true)
	if c.tier != 0 || c.confidence != model.ConfidenceExact || c.fidelity != model.FidelityIndexed || c.lowered {
		t.Fatalf("local candidate = %+v", c)
	}
	c = prepare(global, false)
	if c.tier != 1 || c.confidence != model.ConfidenceStrong || c.fidelity != model.FidelityIndexed {
		t.Fatalf("same-file candidate = %+v", c)
	}
	c = prepare(unknownGuard, false)
	if c.confidence != model.ConfidenceWeak {
		t.Fatalf("guard unknown confidence = %v, want weak", c.confidence)
	}
	if !c.lowered {
		t.Fatal("guard unknown should mark candidate lowered")
	}
	if len(c.caveats) != 1 || c.caveats[0] != model.CaveatGuardUnknown {
		t.Fatalf("guard unknown caveats = %v", c.caveats)
	}
	c = prepare(inactiveGuard, false)
	if c.confidence != model.ConfidenceHeuristic || c.fidelity != model.FidelitySyntactic {
		t.Fatalf("guard inactive candidate conf=%v fidelity=%v", c.confidence, c.fidelity)
	}
	if len(c.caveats) != 1 || c.caveats[0] != model.CaveatGuardInactive {
		t.Fatalf("guard inactive caveats = %v", c.caveats)
	}
	c = prepare(assumed, false)
	if c.confidence != model.ConfidenceWeak {
		t.Fatalf("assumed confidence = %v, want weak", c.confidence)
	}
	if len(c.caveats) != 1 || c.caveats[0] != model.CaveatAssumed {
		t.Fatalf("assumed caveats = %v", c.caveats)
	}
	c = prepare(originUnknown, false)
	if c.confidence != model.ConfidenceWeak {
		t.Fatalf("origin unknown confidence = %v, want weak", c.confidence)
	}
	if c.confidence == model.ConfidenceExact {
		t.Fatal("heuristic/unknown origin must never be exact")
	}
}

func TestPhaseOneEvidenceBoundsAndNegativeClaim(t *testing.T) {
	// The model predicate itself requires Resolved + ScopeTotal.
	ev := model.Evidence{Fidelity: model.FidelityResolved, Completeness: model.CompletenessScopeTotal}
	if !ev.SupportsNegativeClaim() {
		t.Fatal("Resolved+ScopeTotal should support a negative claim")
	}
	for _, e := range []model.Evidence{
		{Fidelity: model.FidelityResolved, Completeness: model.CompletenessScopePartial},
		{Fidelity: model.FidelityIndexed, Completeness: model.CompletenessScopeTotal},
		{Fidelity: model.FidelitySyntactic, Completeness: model.CompletenessScopeTotal},
	} {
		if e.SupportsNegativeClaim() {
			t.Errorf("%+v should not support a negative claim", e)
		}
	}
	// Phase 1 answers never claim Resolved, including non-empty answers.
	const file = model.FileID(1)
	foo := symAt(1, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", foo))
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 10})
	if len(ans.Locations) != 1 {
		t.Fatalf("definition locations = %d", len(ans.Locations))
	}
	if ans.Evidence.Fidelity != model.FidelityIndexed {
		t.Fatalf("phase 1 fidelity = %v, want indexed", ans.Evidence.Fidelity)
	}
	if ans.Locations[0].Evidence.Fidelity == model.FidelityResolved {
		t.Fatal("phase 1 location must not claim Resolved fidelity")
	}
	if ans.Evidence.SupportsNegativeClaim() {
		t.Fatal("phase 1 answer must not support a negative claim")
	}
	// Empty answers are Answered=true but never negative claims.
	ans = e.Definition(ctxBG(), Query{File: file, Offset: 200})
	if len(ans.Locations) != 0 {
		t.Fatalf("empty query locations = %d", len(ans.Locations))
	}
	if !ans.Evidence.Answered {
		t.Fatal("empty phase 1 answer should be marked answered")
	}
	if ans.Evidence.SupportsNegativeClaim() {
		t.Fatal("empty phase 1 answer must not support a negative claim")
	}
}

func TestLowerOnlyWeakens(t *testing.T) {
	res := model.Result[int]{
		Value:      1,
		Confidence: model.ConfidenceStrong,
		Evidence: model.Evidence{
			Fidelity:     model.FidelityIndexed,
			Completeness: model.CompletenessScopeTotal,
			Status:       model.StatusOK,
		},
	}
	res.Lower(model.FidelitySyntactic, model.CompletenessScopePartial, model.ConfidenceWeak)
	if res.Evidence.Fidelity != model.FidelitySyntactic ||
		res.Evidence.Completeness != model.CompletenessScopePartial ||
		res.Confidence != model.ConfidenceWeak || !res.Evidence.Lowered {
		t.Fatalf("Lower did not weaken result: %+v", res)
	}
	// Attempting to strengthen must be ignored.
	res.Lower(model.FidelityResolved, model.CompletenessScopeTotal, model.ConfidenceExact)
	if res.Evidence.Fidelity != model.FidelitySyntactic ||
		res.Evidence.Completeness != model.CompletenessScopePartial ||
		res.Confidence != model.ConfidenceWeak {
		t.Fatalf("Lower strengthened result: %+v", res)
	}

	// A guard-lowered candidate propagates Lowered into the answer evidence.
	const file = model.FileID(1)
	foo := symAt(1, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	foo.Guard = 0
	ff := fileFacts(file, "/w/a.c", foo)
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardUnknown}}
	f := newTestFacts().addFile(ff)
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 10})
	if !ans.Evidence.Lowered {
		t.Fatal("answer evidence should be marked lowered")
	}
	if ans.Locations[0].Confidence > model.ConfidenceWeak {
		t.Fatalf("lowered confidence = %v, want at most weak", ans.Locations[0].Confidence)
	}
	if !ans.Evidence.HasCaveat(model.CaveatGuardUnknown) {
		t.Fatal("answer evidence missing guard-unknown caveat")
	}
	if ans.Evidence.Completeness != model.CompletenessScopePartial {
		t.Fatalf("completeness = %v, want partial", ans.Evidence.Completeness)
	}
}

func TestGuardAndPreferenceOrderingEndToEnd(t *testing.T) {
	const file = model.FileID(1)
	active := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	active.Guard = 0
	unknown := symAt(2, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("int", 0)))
	unknown.Guard = 1
	decl := symAt(3, file, "g", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("int", 0)))
	decl.Flags = model.FlagDeclaration
	def := symAt(4, file, "g", model.SymbolFunction, model.NameSpaceOrdinary, 70, funcType(builtin("int", 0)))
	def.Flags = model.FlagDefinition
	ff := fileFacts(file, "/w/a.c", active, unknown, decl, def)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, State: model.GuardActive},
		{Parent: model.NoGuard, State: model.GuardUnknown},
	}
	f := newTestFacts().addFile(ff)
	e := newEngine(f)
	// Query at a use site inside the file: both f definitions compete.
	f.addExpr(file, 200, identExpr("f", 200))
	f.addOcc(file, Occurrence{Span: model.Span{Start: 200, End: 201}, Name: "f", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 200})
	if len(ans.Locations) != 2 {
		t.Fatalf("f candidates = %d, want 2", len(ans.Locations))
	}
	if ans.Locations[0].Span.Start != active.Span.Start {
		t.Fatalf("active guard should rank first, got span %d", ans.Locations[0].Span.Start)
	}
	// Definition query on g prefers the definition over the declaration.
	ans = e.Definition(ctxBG(), Query{File: file, Offset: 50})
	if len(ans.Locations) != 1 || ans.Locations[0].Span.Start != def.Span.Start {
		t.Fatalf("definition preference got %+v, want def span %d", ans.Locations, def.Span.Start)
	}
	// Declaration query on g prefers the declaration.
	ans = e.Declaration(ctxBG(), Query{File: file, Offset: 70})
	if len(ans.Locations) != 1 || ans.Locations[0].Span.Start != decl.Span.Start {
		t.Fatalf("declaration preference got %+v, want decl span %d", ans.Locations, decl.Span.Start)
	}
}

func TestSignatureMatchRankingEndToEnd(t *testing.T) {
	const file = model.FileID(1)
	fInt := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0)))
	fDouble := symAt(2, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("int", 0), builtin("double", 0)))
	ff := fileFacts(file, "/w/a.cpp", fInt, fDouble)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	call := Expr{Kind: ExprCall, Span: model.Span{Start: 100, End: 106},
		Child: &Expr{Kind: ExprIdent, Name: "f", Span: model.Span{Start: 100, End: 101}},
		Args:  []Expr{{Kind: ExprLiteral, Type: builtin("int", 0), Span: model.Span{Start: 102, End: 103}}}}
	f.addExpr(file, 100, call)
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: file, Offset: 100})
	if len(ans.Locations) < 1 {
		t.Fatal("no locations for overloaded call")
	}
	if ans.Locations[0].Span.Start != fInt.Span.Start {
		t.Fatalf("exact signature should rank first, got span %d", ans.Locations[0].Span.Start)
	}
}

func TestRootPriorityAndPathProximityRanking(t *testing.T) {
	const (
		mainFile = model.FileID(1)
		wsFile   = model.FileID(2)
		libLow   = model.FileID(3)
		libHigh  = model.FileID(4)
	)
	wsFoo := symAt(10, wsFile, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	lowFoo := symAt(11, libLow, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	highFoo := symAt(12, libHigh, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts()
	f.roots = []model.Root{
		{Name: "ws", Path: "/w", Kind: model.RootWorkspace, Priority: 100},
		{Name: "lib-low", Path: "/libs/low", Kind: model.RootLibrary, Priority: 10},
		{Name: "lib-high", Path: "/libs/high", Kind: model.RootLibrary, Priority: 1},
	}
	f.addFile(fileFacts(mainFile, "/w/main.c"))
	f.addFile(fileFacts(wsFile, "/w/src/foo.c", wsFoo))
	f.addFile(fileFacts(libLow, "/libs/low/foo.c", lowFoo))
	f.addFile(fileFacts(libHigh, "/libs/high/foo.c", highFoo))
	f.addExpr(mainFile, 50, identExpr("foo", 50))
	f.addOcc(mainFile, Occurrence{Span: model.Span{Start: 50, End: 53}, Name: "foo", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: mainFile, Offset: 50})
	if len(ans.Locations) != 3 {
		t.Fatalf("root candidates = %d, want 3", len(ans.Locations))
	}
	// Workspace tier 3 ranks before library roots; higher priority library
	// root (lower number) ranks before lower priority.
	wantFiles := []model.FileID{wsFile, libHigh, libLow}
	for i, want := range wantFiles {
		if ans.Locations[i].File != want {
			t.Fatalf("location %d file = %d, want %d (paths: %v)", i, ans.Locations[i].File, want, locPaths(ans))
		}
	}

	// Path proximity: same directory wins over a different directory.
	const (
		qFile = model.FileID(20)
		near  = model.FileID(21)
		far   = model.FileID(22)
	)
	nearFoo := symAt(20, near, "bar", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	farFoo := symAt(21, far, "bar", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f2 := newTestFacts()
	f2.roots = []model.Root{{Name: "ws", Path: "/w", Kind: model.RootWorkspace}}
	f2.addFile(fileFacts(qFile, "/w/src/a/main.c"))
	f2.addFile(fileFacts(near, "/w/src/a/near.c", nearFoo))
	f2.addFile(fileFacts(far, "/w/src/b/far.c", farFoo))
	f2.addExpr(qFile, 50, identExpr("bar", 50))
	f2.addOcc(qFile, Occurrence{Span: model.Span{Start: 50, End: 53}, Name: "bar", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e2 := newEngine(f2)
	ans = e2.Definition(ctxBG(), Query{File: qFile, Offset: 50})
	if len(ans.Locations) != 2 {
		t.Fatalf("path candidates = %d, want 2", len(ans.Locations))
	}
	if ans.Locations[0].File != near {
		t.Fatalf("near path should rank first, got %v", locPaths(ans))
	}
	sharedA, relA, _ := pathProximity("/w/src/a/main.c", "/w/src/a/near.c")
	sharedB, relB, _ := pathProximity("/w/src/a/main.c", "/w/src/b/far.c")
	if sharedA <= sharedB || relA >= relB {
		t.Fatalf("pathProximity near=(%d,%d) far=(%d,%d)", sharedA, relA, sharedB, relB)
	}
}

func locPaths(ans Answer) string {
	var b strings.Builder
	for i, loc := range ans.Locations {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(loc.Path)
	}
	return b.String()
}

func TestHeadersOnlyCaveat(t *testing.T) {
	const (
		app = model.FileID(1)
		lib = model.FileID(2)
	)
	decl := symAt(1, lib, "lib_fn", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	decl.Flags = model.FlagDeclaration
	f := newTestFacts()
	f.roots = []model.Root{
		{Name: "ws", Path: "/w", Kind: model.RootWorkspace},
		{Name: "sdk", Path: "/sdk", Kind: model.RootLibrary, HeadersOnly: true, Priority: 1},
	}
	f.addFile(fileFacts(app, "/w/app.c"))
	f.addFile(fileFacts(lib, "/sdk/api.h", decl))
	f.addExpr(app, 50, identExpr("lib_fn", 50))
	f.addOcc(app, Occurrence{Span: model.Span{Start: 50, End: 56}, Name: "lib_fn", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	e := newEngine(f)
	ans := e.Definition(ctxBG(), Query{File: app, Offset: 50})
	if len(ans.Locations) != 1 {
		t.Fatalf("library declaration locations = %d, want 1", len(ans.Locations))
	}
	if !ans.Evidence.HasCaveat(model.CaveatHeadersOnly) {
		t.Fatalf("answer evidence missing headers-only caveat: %+v", ans.Evidence)
	}
	if ans.Locations[0].Confidence > model.ConfidenceWeak {
		t.Fatalf("library root confidence = %v, want at most weak", ans.Locations[0].Confidence)
	}
}
