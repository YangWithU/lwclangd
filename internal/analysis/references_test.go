package analysis

import (
	"context"
	"testing"

	"lwclangd/internal/model"
)

// addUse registers one identifier use-site in the syntax provider (per-file
// occurrences plus the expression at the span start) so target resolution at
// that offset enters the ExprIdent path.
func addUse(f *testFacts, file model.FileID, start, end uint32, name string) {
	f.addOcc(file, Occurrence{Span: model.Span{Start: start, End: end}, Name: name, Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	f.addExpr(file, start, Expr{Kind: ExprIdent, Name: name})
}

// addModelUse registers a persisted use-site occurrence row feeding the
// by-name streaming lookup.
func addModelUse(f *testFacts, file model.FileID, kind model.OccurrenceKind, ns model.NameSpace, start, end uint32, name string) {
	f.addModelOcc(file, model.SymbolOccurrence{Name: name, Kind: kind, NS: ns, Span: model.Span{Start: start, End: end}, Guard: model.NoGuard})
}

// TestReferencesExternSymbolAcrossFiles: an external-linkage function used in
// three files reports every use site, ordered same file first then by include
// distance, and includeDeclaration appends the definition span once.
func TestReferencesExternSymbolAcrossFiles(t *testing.T) {
	const (
		defFile = model.FileID(1)
		useFile = model.FileID(2)
		farFile = model.FileID(3)
	)
	fn := symAt(1, defFile, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Flags = model.FlagDefinition
	ffDef := fileFacts(defFile, "/w/helper.c", fn)
	ffUse := fileFacts(useFile, "/w/main.c")
	ffUse.Includes = []model.IncludeEdge{{File: useFile, Raw: `"helper.c"`, TailKey: "helper.c", Resolved: defFile, Resolution: model.ResolutionExact}}
	ffFar := fileFacts(farFile, "/w/other.c")

	f := newTestFacts()
	f.addFile(ffDef)
	f.addFile(ffUse)
	f.addFile(ffFar)
	// Use-site rows in the query file and an unrelated file.
	addModelUse(f, useFile, model.OccurrenceCall, model.NameSpaceOrdinary, 40, 46, "helper")
	addModelUse(f, useFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 80, 86, "helper")
	addModelUse(f, farFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 20, 26, "helper")
	// A false friend: same name bound to a different local symbol in far.c
	// must not surface as a reference of the global helper.
	addModelUse(f, farFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 60, 66, "helper")
	localHelper := symAt(9, farFile, "helper", model.SymbolVariable, model.NameSpaceOrdinary, 50, builtin("int", 0))
	localHelper.Flags = model.FlagLocal
	localHelper.Span = model.Span{Start: 50, End: 56}
	localHelper.NameSpan = localHelper.Span
	localHelper.Scope = 7
	ffFar = fileFacts(farFile, "/w/other.c", localHelper)
	ffFar.Scopes = []model.Scope{
		{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 10000}},
		{ID: 7, Parent: 1, Kind: model.ScopeFunction, Name: "run", Qualified: "run", Span: model.Span{Start: 45, End: 200}},
	}
	f.addFile(ffFar)
	// Syntax-provider occurrences in the query file for cursor resolution.
	addUse(f, useFile, 40, 46, "helper")
	addUse(f, useFile, 80, 86, "helper")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: useFile, Offset: 40, IncludeDeclaration: true})
	if err != nil {
		t.Fatalf("References: %v", err)
	}
	if len(locs) != 4 {
		t.Fatalf("references = %+v, want 4 (2 uses + 1 far use + decl)", locs)
	}
	// Ordering: same-file hits first (distance 0), then the closure file
	// (helper.c via include), then far.c (no closure edge), then declaration.
	if locs[0].File != useFile || locs[0].Span.Start != 40 {
		t.Fatalf("first hit = %+v, want main.c:40", locs[0])
	}
	if locs[1].File != useFile || locs[1].Span.Start != 80 {
		t.Fatalf("second hit = %+v, want main.c:80", locs[1])
	}
	if locs[2].File != farFile || locs[2].Span.Start != 20 {
		t.Fatalf("third hit = %+v, want other.c:20", locs[2])
	}
	if locs[3].File != defFile || locs[3].Span.Start != 10 {
		t.Fatalf("declaration = %+v, want helper.c:10", locs[3])
	}

	// Without includeDeclaration: use sites only, far false friend excluded.
	locs, err = e.References(ctxBG(), ReferencesRequest{File: useFile, Offset: 40})
	if err != nil {
		t.Fatalf("References no-decl: %v", err)
	}
	if len(locs) != 3 {
		t.Fatalf("references without declaration = %+v, want 3", locs)
	}
	for _, loc := range locs {
		if loc.Span.Start == 60 {
			t.Fatalf("false friend leaked: %+v", loc)
		}
	}
}

// TestReferencesStaticSymbolsDistinguishedByClosure: two files each define a
// static symbol of the same name; references of one must not include hits
// bound to the other (D33 include-closure visibility).
func TestReferencesStaticSymbolsDistinguishedByClosure(t *testing.T) {
	const (
		aFile = model.FileID(1)
		bFile = model.FileID(2)
	)
	fnA := symAt(1, aFile, "counter", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	fnA.Flags = model.FlagDefinition | model.FlagStatic
	fnA.Linkage = model.LinkageInternal
	fnB := symAt(2, bFile, "counter", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	fnB.Flags = model.FlagDefinition | model.FlagStatic
	fnB.Linkage = model.LinkageInternal

	f := newTestFacts()
	f.addFile(fileFacts(aFile, "/w/a.c", fnA))
	f.addFile(fileFacts(bFile, "/w/b.c", fnB))
	addModelUse(f, aFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 30, 37, "counter")
	addModelUse(f, bFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 30, 37, "counter")
	addUse(f, aFile, 10, 17, "counter")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: aFile, Offset: 10, IncludeDeclaration: true})
	if err != nil {
		t.Fatalf("References a.c: %v", err)
	}
	for _, loc := range locs {
		if loc.File != aFile {
			t.Fatalf("static symbol leaked across files: %+v", loc)
		}
	}
	if len(locs) != 2 {
		t.Fatalf("a.c static references = %+v, want use + decl in a.c", locs)
	}

	locs, err = e.References(ctxBG(), ReferencesRequest{File: bFile, Offset: 10, IncludeDeclaration: true})
	if err != nil {
		t.Fatalf("References b.c: %v", err)
	}
	for _, loc := range locs {
		if loc.File != bFile {
			t.Fatalf("b static leaked across files: %+v", loc)
		}
	}
	if len(locs) != 2 {
		t.Fatalf("b.c static references = %+v, want use + decl in b.c", locs)
	}
}

// TestReferencesMacroUseResolution: a macro reference resolves through the
// macro path; the definition span appears only with includeDeclaration.
func TestReferencesMacroUseResolution(t *testing.T) {
	const file = model.FileID(1)
	mac := model.Macro{File: file, Name: "LOG", Class: model.MacroFunction, Guard: model.NoGuard, Span: model.Span{Start: 0, End: 12}}
	ff := fileFacts(file, "/w/log.c")
	ff.Macros = []model.Macro{mac}
	f := newTestFacts().addFile(ff)
	addModelUse(f, file, model.OccurrenceMacro, model.NameSpaceMacro, 40, 43, "LOG")
	addUse(f, file, 0, 3, "LOG")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: file, Offset: 0, IncludeDeclaration: true})
	if err != nil {
		t.Fatalf("References macro: %v", err)
	}
	if len(locs) != 2 {
		t.Fatalf("macro references = %+v, want 1 use + 1 decl", locs)
	}
	if locs[0].Span.Start != 40 || locs[0].Kind != model.SymbolMacro {
		t.Fatalf("macro use = %+v", locs[0])
	}
	if locs[1].Span.Start != 0 || locs[1].Kind != model.SymbolMacro {
		t.Fatalf("macro decl = %+v", locs[1])
	}
}

// TestReferencesGuardBranchFiltering: hits inside an active guard stay, hits
// inside an inactive guard are dropped, and guard-unknown hits are retained
// (dead-branch retention policy, D38 keeps the hit with degraded evidence).
func TestReferencesGuardBranchFiltering(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "probe", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Flags = model.FlagDefinition
	ff := fileFacts(file, "/w/g.c", fn)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "FEATURE", State: model.GuardActive, Span: model.Span{Start: 100, End: 150}},
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "OTHER", State: model.GuardInactive, Span: model.Span{Start: 200, End: 260}},
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "UNKNOWN", State: model.GuardUnknown, Span: model.Span{Start: 300, End: 350}},
	}
	f := newTestFacts().addFile(ff)
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 120, End: 125}, Guard: 0})
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 220, End: 225}, Guard: 1})
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 320, End: 325}, Guard: 2})
	addUse(f, file, 10, 15, "probe")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: file, Offset: 10, IncludeDeclaration: false})
	if err != nil {
		t.Fatalf("References: %v", err)
	}
	if len(locs) != 2 {
		t.Fatalf("guarded references = %+v, want active + unknown-guard hits", locs)
	}
	if locs[0].Span.Start != 120 || locs[1].Span.Start != 320 {
		t.Fatalf("hits = %+v", locs)
	}
}

// TestReferencesLocalSymbolDocumentOnly: a local variable reports
// document-internal uses only and never streams global rows (D13).
func TestReferencesLocalSymbolDocumentOnly(t *testing.T) {
	const file = model.FileID(1)
	local := symAt(1, file, "i", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	local.Flags = model.FlagDefinition | model.FlagLocal
	local.Span = model.Span{Start: 10, End: 11}
	local.NameSpan = local.Span
	local.Scope = 7
	ff := fileFacts(file, "/w/loop.c", local)
	ff.Scopes = []model.Scope{
		{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 10000}},
		{ID: 7, Parent: 1, Kind: model.ScopeFunction, Name: "run", Qualified: "run", Span: model.Span{Start: 0, End: 200}},
	}

	other := symAt(2, model.FileID(2), "i", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("int", 0))
	other.Flags = model.FlagDefinition | model.FlagLocal
	other.Span = model.Span{Start: 30, End: 31}
	other.NameSpan = other.Span

	f := newTestFacts()
	f.addFile(ff)
	f.addFile(withFileScope(fileFacts(model.FileID(2), "/w/other.c", other)))
	addModelUse(f, model.FileID(2), model.OccurrenceIdent, model.NameSpaceOrdinary, 50, 51, "i")
	addUse(f, file, 10, 11, "i")
	addUse(f, file, 40, 41, "i")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: file, Offset: 10, IncludeDeclaration: false})
	if err != nil {
		t.Fatalf("References local: %v", err)
	}
	if len(locs) != 1 || locs[0].Span.Start != 40 || locs[0].File != file {
		t.Fatalf("local references = %+v, want single document hit at 40", locs)
	}
}

// TestReferencesIncludeDeclarationDedup: the same-entity declaration span is
// reported once even when a definition and a prototype both exist.
func TestReferencesIncludeDeclarationDedup(t *testing.T) {
	const (
		hdr  = model.FileID(1)
		impl = model.FileID(2)
	)
	decl := symAt(1, hdr, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	decl.Flags = model.FlagDeclaration
	def := symAt(2, impl, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("void", 0)))
	def.Flags = model.FlagDefinition
	ffHdr := fileFacts(hdr, "/w/n.h", decl)
	ffImpl := fileFacts(impl, "/w/n.c", def)
	ffImpl.Includes = []model.IncludeEdge{{File: impl, Raw: `"n.h"`, TailKey: "n.h", Resolved: hdr, Resolution: model.ResolutionExact}}

	f := newTestFacts()
	f.addFile(ffHdr)
	f.addFile(ffImpl)
	addModelUse(f, impl, model.OccurrenceCall, model.NameSpaceOrdinary, 100, 104, "noop")
	addUse(f, impl, 100, 104, "noop")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: impl, Offset: 100, IncludeDeclaration: true})
	if err != nil {
		t.Fatalf("References: %v", err)
	}
	declCount := 0
	for _, loc := range locs {
		if loc.File == hdr && loc.Span.Start == 10 {
			declCount++
		}
	}
	if declCount != 1 {
		t.Fatalf("declaration span reported %d times: %+v", declCount, locs)
	}
	if len(locs) != 3 {
		t.Fatalf("references = %+v, want use + decl + def", locs)
	}
}

// TestReferencesCancelled: cancellation during the streamed collection returns
// the context error instead of a partial authoritative answer.
func TestReferencesCancelled(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Flags = model.FlagDefinition
	f := newTestFacts().addFile(fileFacts(file, "/w/h.c", fn))
	for i := 0; i < 50; i++ {
		addModelUse(f, file, model.OccurrenceIdent, model.NameSpaceOrdinary, uint32(100+i*10), uint32(106+i*10), "helper")
	}
	addUse(f, file, 10, 16, "helper")
	e := newEngine(f)
	ctx, cancel := context.WithCancel(ctxBG())
	cancel()
	if _, err := e.References(ctx, ReferencesRequest{File: file, Offset: 10, IncludeDeclaration: false}); err == nil {
		t.Fatal("cancelled References returned no error")
	}
}

// TestReferencesGenerationChangeRefuses: a generation bump during collection
// refuses the answer rather than returning mixed-generation results.
func TestReferencesGenerationChangeRefuses(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Flags = model.FlagDefinition
	f := newTestFacts().addFile(fileFacts(file, "/w/h.c", fn))
	f.generation = 7
	addModelUse(f, file, model.OccurrenceIdent, model.NameSpaceOrdinary, 100, 106, "helper")
	addUse(f, file, 10, 16, "helper")
	// Bump generation on the first streamed page fetch: the snapshot view
	// changed underneath the query.
	f.occLookupHook = func() { f.generation = 8 }

	e := newEngine(f)
	_, err := e.References(ctxBG(), ReferencesRequest{File: file, Offset: 10, IncludeDeclaration: false})
	if err == nil {
		t.Fatal("generation change did not refuse the answer")
	}
}

// TestReferencesOverlayMergeDedups: an open overlay file contributes its
// current (unsaved) occurrences, and identical (file, span) streamed rows are
// not reported twice.
func TestReferencesOverlayMergeDedups(t *testing.T) {
	const (
		defFile  = model.FileID(1)
		openFile = model.FileID(2)
	)
	fn := symAt(1, defFile, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	fn.Flags = model.FlagDefinition
	f := newTestFacts()
	f.addFile(fileFacts(defFile, "/w/helper.c", fn))
	overlayFacts := withFileScope(fileFacts(openFile, "/w/main.c"))
	f.overlays[openFile] = overlayFacts
	// Streamed row already contains the overlay file's saved use at 40.
	addModelUse(f, openFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 40, 46, "helper")
	// Overlay (unsaved) content has a new use at 100 in addition.
	addUse(f, openFile, 40, 46, "helper")
	addUse(f, openFile, 100, 106, "helper")
	addUse(f, defFile, 10, 16, "helper")

	e := newEngine(f)
	locs, err := e.References(ctxBG(), ReferencesRequest{File: defFile, Offset: 10, IncludeDeclaration: false})
	if err != nil {
		t.Fatalf("References: %v", err)
	}
	if len(locs) != 2 {
		t.Fatalf("references = %+v, want overlay use at 100 + saved use at 40 (deduped)", locs)
	}
	seen := map[uint32]int{}
	for _, loc := range locs {
		seen[loc.Span.Start]++
	}
	if seen[40] != 1 || seen[100] != 1 {
		t.Fatalf("dedup failed: %v", seen)
	}
}

func withFileScope(ff model.FileFacts) model.FileFacts {
	if len(ff.Scopes) == 0 {
		ff.Scopes = []model.Scope{{ID: 1, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 10000}}}
	}
	return ff
}
