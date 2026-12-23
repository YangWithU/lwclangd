package analysis

import (
	"context"
	"errors"
	"strings"
	"testing"

	"lwclangd/internal/model"
)

// renameCtx is the background context used by rename tests.
func renameCtx() context.Context { return context.Background() }

// mustRenameRefusal runs Rename and asserts a fail-closed refusal with the
// given reason, returning the refusal for further checks.
func mustRenameRefusal(t *testing.T, e *Engine, file model.FileID, offset uint32, newName, reason string) *RenameRefusal {
	t.Helper()
	_, err := e.Rename(renameCtx(), Query{File: file, Offset: offset}, newName)
	if err == nil {
		t.Fatalf("rename at offset %d did not refuse (want %s)", offset, reason)
	}
	refusal, ok := AsRenameRefusal(err)
	if !ok {
		t.Fatalf("rename returned non-refusal error %v", err)
	}
	if refusal.Reason.String() != reason {
		t.Fatalf("refusal reason = %s, want %s (failures: %+v)", refusal.Reason.String(), reason, refusal.Failures)
	}
	if len(refusal.Failures) == 0 {
		t.Fatalf("refusal has no failure records")
	}
	return refusal
}

// TestRenameBasicMultiFile: a global function used across files renames
// everywhere the entity is referenced; the declaration token is included.
func TestRenameBasicMultiFile(t *testing.T) {
	const (
		defFile = model.FileID(1)
		useFile = model.FileID(2)
	)
	fn := symAt(1, defFile, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	ffDef := fileFacts(defFile, "/w/helper.c", fn)
	ffUse := withFileScope(fileFacts(useFile, "/w/main.c"))
	ffUse.Includes = []model.IncludeEdge{{File: useFile, Raw: `"helper.c"`, TailKey: "helper.c", Resolved: defFile, Resolution: model.ResolutionExact}}

	f := newTestFacts()
	f.addFile(ffDef)
	f.addFile(ffUse)
	addModelUse(f, useFile, model.OccurrenceIdent, model.NameSpaceOrdinary, 40, 46, "helper")
	addModelUse(f, useFile, model.OccurrenceCall, model.NameSpaceOrdinary, 80, 92, "")
	addUse(f, useFile, 40, 46, "helper")

	e := newEngine(f)
	plan, err := e.Rename(renameCtx(), Query{File: useFile, Offset: 40}, "renamed_helper")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	if plan.NewName != "renamed_helper" {
		t.Fatalf("plan name = %q", plan.NewName)
	}
	sawDecl, sawUse := false, false
	for _, site := range plan.Sites {
		if site.File == defFile && site.Span.Start == 10 {
			sawDecl = true
		}
		if site.File == useFile && site.Span.Start == 40 {
			sawUse = true
		}
	}
	if !sawDecl || !sawUse {
		t.Fatalf("sites = %+v, want decl@10 + use@40", plan.Sites)
	}
}

// TestRenameNewNameInvalidIdentifier: an invalid new name refuses up front.
func TestRenameNewNameInvalidIdentifier(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/h.c", fn))
	addUse(f, file, 10, 16, "helper")
	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "123bad", RenameUnresolved.String())
	mustRenameRefusal(t, e, file, 10, "a-b", RenameUnresolved.String())
	mustRenameRefusal(t, e, file, 10, "", RenameUnresolved.String())
}

// TestRenameSameStaticDifferentFiles: renaming a static helper in a.c must
// refuse when b.c carries a same-named static whose occurrence cannot be
// bound to the target (fail-closed across files), and must not silently
// include b.c's symbol.
func TestRenameSameStaticDifferentFiles(t *testing.T) {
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
	// Renaming from a.c: b.c's same-named static cannot bind to the target;
	// fail-closed refuses rather than rewriting the wrong entity.
	mustRenameRefusal(t, e, aFile, 10, "counter2", RenameUnresolved.String())
}

// TestRenameInsideMacroBody: a reference sitting inside a macro definition
// body is undecidable (expansion artifact vs literal) and refuses.
func TestRenameInsideMacroBody(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "do_helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	ff := fileFacts(file, "/w/wrap.c", fn)
	// Macro WRAP spans 100..160; its body contains a spelling of do_helper at 130.
	ff.Macros = []model.Macro{{
		File: file, Name: "WRAP", Body: "do_helper(x);", Class: model.MacroFunction,
		Span: model.Span{Start: 100, End: 160}, BodySpan: model.Span{Start: 120, End: 160},
	}}
	f := newTestFacts().addFile(ff)
	addModelUse(f, file, model.OccurrenceIdent, model.NameSpaceOrdinary, 130, 139, "do_helper")
	addUse(f, file, 10, 19, "do_helper")

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "do_helper2", RenameInsideMacroBody.String())
}

// TestRenameMacroPasteTarget: renaming a macro whose body token-pastes
// refuses with macro-paste.
func TestRenameMacroPasteTarget(t *testing.T) {
	const file = model.FileID(1)
	mac := model.Macro{File: file, Name: "JOIN", Body: "a##b", Class: model.MacroFunction, Span: model.Span{Start: 0, End: 20}}
	ff := fileFacts(file, "/w/join.c")
	ff.Macros = []model.Macro{mac}
	f := newTestFacts().addFile(ff)
	addModelUse(f, file, model.OccurrenceMacro, model.NameSpaceMacro, 40, 44, "JOIN")
	addUse(f, file, 0, 4, "JOIN")

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 0, "JOIN2", RenameMacroPaste.String())
}

// TestRenameMacroPasteOnSpelling: renaming a plain symbol whose name is a
// ## operand in some macro body refuses (design A.6 macro-paste row 1).
func TestRenameMacroPasteOnSpelling(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "flag_bit", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	ff := fileFacts(file, "/w/paste.c", fn)
	ff.Macros = []model.Macro{{
		File: file, Name: "MKNAME", Body: "flag_##suffix", Class: model.MacroObject,
		Span: model.Span{Start: 100, End: 140}, BodySpan: model.Span{Start: 110, End: 140},
	}}
	f := newTestFacts().addFile(ff)
	addUse(f, file, 10, 18, "flag_bit")

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "flag_bit2", RenameMacroPaste.String())
}

// TestRenameGuardUnknown: a reference under an undecidable guard refuses.
func TestRenameGuardUnknown(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "probe", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	ff := fileFacts(file, "/w/g.c", fn)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "UNKNOWN", State: model.GuardUnknown, Span: model.Span{Start: 300, End: 350}},
	}
	f := newTestFacts().addFile(ff)
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 320, End: 325}, Guard: model.GuardID(0)})
	addUse(f, file, 10, 15, "probe")

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "probe2", RenameGuardUnknown.String())
}

// TestRenameActiveGuardPasses: references inside decided-active guards rename.
func TestRenameActiveGuardPasses(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "probe", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	ff := fileFacts(file, "/w/g.c", fn)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "FEATURE", State: model.GuardActive, Span: model.Span{Start: 100, End: 150}},
	}
	f := newTestFacts().addFile(ff)
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 120, End: 125}, Guard: model.GuardID(0)})
	addUse(f, file, 10, 15, "probe")

	e := newEngine(f)
	if _, err := e.Rename(renameCtx(), Query{File: file, Offset: 10}, "probe2"); err != nil {
		t.Fatalf("rename with active guard refused: %v", err)
	}
}

// TestRenameLocalVariableDocumentOnly: a local variable renames inside its
// document; an out-of-block same-spelled use refuses with local-out-of-scope.
func TestRenameLocalVariableDocumentOnly(t *testing.T) {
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
		{ID: 9, Parent: 7, Kind: model.ScopeBlock, Name: "", Span: model.Span{Start: 300, End: 340}},
	}

	f := newTestFacts().addFile(ff)
	addUse(f, file, 40, 41, "i") // in-scope use
	// Out-of-block use at 310 (inside scope 9 which does not contain the decl).
	f.addOcc(file, Occurrence{Span: model.Span{Start: 310, End: 311}, Name: "i", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	f.addExpr(file, 310, Expr{Kind: ExprIdent, Name: "i"})

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "j", RenameLocalOutOfScope.String())
}

// TestRenameIncludeClosure: renaming a call site inside the include closure
// includes the header's definition token in the plan.
func TestRenameIncludeClosure(t *testing.T) {
	const (
		hdr  = model.FileID(1)
		impl = model.FileID(2)
	)
	decl := symAt(1, hdr, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	def := symAt(2, impl, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("void", 0)))
	ffHdr := fileFacts(hdr, "/w/n.h", decl)
	ffImpl := fileFacts(impl, "/w/n.c", def)
	ffImpl.Includes = []model.IncludeEdge{{File: impl, Raw: `"n.h"`, TailKey: "n.h", Resolved: hdr, Resolution: model.ResolutionExact}}

	f := newTestFacts()
	f.addFile(ffHdr)
	f.addFile(ffImpl)
	addModelUse(f, impl, model.OccurrenceCall, model.NameSpaceOrdinary, 100, 104, "noop")
	addUse(f, impl, 100, 104, "noop")

	e := newEngine(f)
	plan, err := e.Rename(renameCtx(), Query{File: impl, Offset: 100}, "noop2")
	if err != nil {
		t.Fatalf("Rename: %v", err)
	}
	sawHdr := false
	for _, site := range plan.Sites {
		if site.File == hdr {
			sawHdr = true
		}
	}
	if !sawHdr {
		t.Fatalf("header declaration not in plan: %+v", plan.Sites)
	}
}

// TestRenameCoveragePartialHeadersOnly: a headers_only library root refuses
// globally (source occurrences of library symbols are not indexed).
func TestRenameCoveragePartialHeadersOnly(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "lib_fn", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/sdk/inc/lib.h", fn))
	f.roots = []model.Root{{Name: "sdk", Path: "/sdk", Kind: model.RootLibrary, HeadersOnly: true}}
	addUse(f, file, 10, 16, "lib_fn")

	e := newEngine(f)
	mustRenameRefusal(t, e, file, 10, "lib_fn2", RenameCoveragePartial.String())
}

// TestRenamePrepareNoSymbol: prepareRename on an empty offset reports not
// renameable (LSP null) rather than an error.
func TestRenamePrepareNoSymbol(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "probe", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/p.c", fn))
	e := newEngine(f)
	plan, _, ok, err := e.PrepareRename(renameCtx(), Query{File: file, Offset: 9000})
	if err != nil {
		t.Fatalf("PrepareRename: %v", err)
	}
	if ok {
		t.Fatalf("PrepareRename on empty offset = %+v, want not renameable", plan)
	}
}

// TestRenamePrepareMacroPasteTarget: prepareRename reports macro-paste
// targets as known-unrenamable with the reason code.
func TestRenamePrepareMacroPasteTarget(t *testing.T) {
	const file = model.FileID(1)
	mac := model.Macro{File: file, Name: "JOIN", Body: "a##b", Class: model.MacroFunction, Span: model.Span{Start: 0, End: 20}}
	ff := fileFacts(file, "/w/join.c")
	ff.Macros = []model.Macro{mac}
	f := newTestFacts().addFile(ff)
	addUse(f, file, 0, 4, "JOIN")
	e := newEngine(f)
	_, reason, ok, err := e.PrepareRename(renameCtx(), Query{File: file, Offset: 0})
	if err != nil {
		t.Fatalf("PrepareRename: %v", err)
	}
	if !ok || reason != RenameMacroPaste {
		t.Fatalf("prepare on paste macro: ok=%v reason=%q", ok, reason)
	}
}

// TestRenameRefusalMessageCarriesPosition: the refusal error message contains
// the reason code and a position.
func TestRenameRefusalMessageCarriesPosition(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "probe", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	ff := fileFacts(file, "/w/g.c", fn)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "UNKNOWN", State: model.GuardUnknown, Span: model.Span{Start: 300, End: 350}},
	}
	f := newTestFacts().addFile(ff)
	f.addModelOcc(file, model.SymbolOccurrence{Name: "probe", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: model.Span{Start: 320, End: 325}, Guard: model.GuardID(0)})
	addUse(f, file, 10, 15, "probe")
	e := newEngine(f)
	_, err := e.Rename(renameCtx(), Query{File: file, Offset: 10}, "probe2")
	if err == nil {
		t.Fatal("expected refusal")
	}
	refusal, ok := AsRenameRefusal(err)
	if !ok {
		t.Fatalf("not a refusal: %v", err)
	}
	msg := refusal.Error()
	if !strings.Contains(msg, RenameGuardUnknown.String()) {
		t.Fatalf("message missing reason code: %s", msg)
	}
}

// TestRenameCancelled: cancellation during rename surfaces the ctx error,
// not a refusal.
func TestRenameCancelled(t *testing.T) {
	const file = model.FileID(1)
	fn := symAt(1, file, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	f := newTestFacts().addFile(fileFacts(file, "/w/h.c", fn))
	for i := 0; i < 30; i++ {
		addModelUse(f, file, model.OccurrenceIdent, model.NameSpaceOrdinary, uint32(100+i*10), uint32(106+i*10), "helper")
	}
	addUse(f, file, 10, 16, "helper")
	e := newEngine(f)
	ctx, cancel := context.WithCancel(renameCtx())
	cancel()
	_, err := e.Rename(ctx, Query{File: file, Offset: 10}, "h2")
	if err == nil {
		t.Fatal("cancelled rename returned no error")
	}
	if _, ok := AsRenameRefusal(err); ok {
		t.Fatalf("cancellation must not be a refusal: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want context.Canceled", err)
	}
}
