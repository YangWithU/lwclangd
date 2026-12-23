package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

// addCallSite registers one direct call `name(...)` at callStart..callEnd with
// its callee name token at calleeStart..calleeEnd. It feeds the persisted
// occurrence facts (call site + callee name, the latter also into the by-name
// lookup), the syntax provider's occurrences and the expression at the callee
// offset, mirroring what the extractor persists for a real call.
func addCallSite(f *testFacts, file model.FileID, callStart, callEnd, calleeStart, calleeEnd uint32, name string, arity uint16, guard model.GuardID) {
	callSpan := model.Span{Start: callStart, End: callEnd}
	calleeSpan := model.Span{Start: calleeStart, End: calleeEnd}
	ff := f.files[file]
	ff.Occurrences = append(ff.Occurrences,
		model.SymbolOccurrence{File: file, Span: callSpan, Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Args: arity, Guard: guard},
		model.SymbolOccurrence{File: file, Span: calleeSpan, Name: name, Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: guard},
	)
	f.files[file] = ff
	f.addModelOcc(file, model.SymbolOccurrence{Name: name, Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Span: calleeSpan, Guard: guard})
	f.addOcc(file, Occurrence{Span: calleeSpan, Name: name, Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	f.addOcc(file, Occurrence{Span: callSpan, Kind: OccurrenceCall, NS: model.NameSpaceOrdinary})
	f.addExpr(file, calleeStart, Expr{Kind: ExprIdent, Name: name})
}

func callHierarchyFunc(id model.SymbolID, file model.FileID, name string, nameStart, end uint32, params ...model.Type) model.Symbol {
	fn := symAt(id, file, name, model.SymbolFunction, model.NameSpaceOrdinary, nameStart, funcType(builtin("void", 0), params...))
	fn = withSpan(fn, nameStart, end)
	return fn
}

func requireCallDetailContains(t *testing.T, calls []CallHierarchyCall, want string) {
	t.Helper()
	if len(calls) == 0 {
		t.Fatalf("no call hierarchy edges, want detail containing %q", want)
	}
	for _, call := range calls {
		if strings.Contains(call.Item.Detail, want) {
			return
		}
	}
	t.Fatalf("no detail contains %q: %+v", want, calls)
}

// TestCallHierarchyPrepareAndOutgoingDirect: preparing on a function yields an
// item with its enclosing span and name selection span; outgoing calls resolve
// the direct callee through the shared target path and report the call-site
// span relative to the caller.
func TestCallHierarchyPrepareAndOutgoingDirect(t *testing.T) {
	const file = model.FileID(1)
	helper := callHierarchyFunc(1, file, "helper", 10, 40)
	mainFn := callHierarchyFunc(2, file, "main", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", helper, mainFn))
	addCallSite(f, file, 120, 130, 120, 126, "helper", 0, model.NoGuard)

	e := newEngine(f)
	items, err := e.PrepareCallHierarchy(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("PrepareCallHierarchy: %v", err)
	}
	if len(items) != 1 || items[0].Name != "main" || items[0].Kind != model.SymbolFunction {
		t.Fatalf("prepare items = %+v, want main", items)
	}
	if items[0].Span != (model.Span{Start: 100, End: 200}) {
		t.Fatalf("item span = %+v", items[0].Span)
	}
	if items[0].SelectionSpan != (model.Span{Start: 100, End: 104}) {
		t.Fatalf("item selection span = %+v", items[0].SelectionSpan)
	}
	if !strings.Contains(items[0].Detail, "a.c::main") {
		t.Fatalf("item detail = %q, want qualified file name", items[0].Detail)
	}

	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("outgoing = %+v, want 1", calls)
	}
	call := calls[0]
	if call.Item.Name != "helper" || call.FromFile != file {
		t.Fatalf("outgoing call = %+v", call)
	}
	if len(call.FromRanges) != 1 || call.FromRanges[0] != (model.Span{Start: 120, End: 130}) {
		t.Fatalf("from ranges = %+v", call.FromRanges)
	}
	if !strings.Contains(call.Item.Detail, "a.c::helper") {
		t.Fatalf("callee detail = %q", call.Item.Detail)
	}
}

// TestCallHierarchyPrepareNonFunction: a variable cursor prepares nothing
// (LSP null), so the response never invents a function item.
func TestCallHierarchyPrepareNonFunction(t *testing.T) {
	const file = model.FileID(1)
	v := symAt(1, file, "flag", model.SymbolVariable, model.NameSpaceOrdinary, 20, builtin("int", 0))
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", v))
	e := newEngine(f)
	items, err := e.PrepareCallHierarchy(ctxBG(), Query{File: file, Offset: 20})
	if err != nil {
		t.Fatalf("PrepareCallHierarchy: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("prepare on variable = %+v, want none", items)
	}
}

// TestCallHierarchyRecursiveSelfCall: a function calling itself marks the edge
// recursive in both the outgoing item and the incoming caller item.
func TestCallHierarchyRecursiveSelfCall(t *testing.T) {
	const file = model.FileID(1)
	fn := callHierarchyFunc(1, file, "spin", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fn))
	addCallSite(f, file, 120, 130, 120, 124, "spin", 0, model.NoGuard)

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	requireCallDetailContains(t, calls, "recursive")

	incoming, err := e.IncomingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("IncomingCalls: %v", err)
	}
	requireCallDetailContains(t, incoming, "recursive")
}

// TestCallHierarchyAmbiguousCallee: two same-arity overloads are two edges,
// each marked with the candidate count.
func TestCallHierarchyAmbiguousCallee(t *testing.T) {
	const file = model.FileID(1)
	fooInt := callHierarchyFunc(1, file, "foo", 10, 40, builtin("int", 0))
	fooLong := callHierarchyFunc(2, file, "foo", 50, 80, builtin("long", 0))
	mainFn := callHierarchyFunc(3, file, "main", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fooInt, fooLong, mainFn))
	addCallSite(f, file, 120, 130, 120, 123, "foo", 1, model.NoGuard)

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 2 {
		t.Fatalf("outgoing = %+v, want 2 overload edges", calls)
	}
	requireCallDetailContains(t, calls, "ambiguous (2 candidates)")
}

// TestCallHierarchyGuardUnknown: a call site in an undecidable guard is kept
// but its edge detail carries the guard annotation instead of guessing.
func TestCallHierarchyGuardUnknown(t *testing.T) {
	const file = model.FileID(1)
	mainFn := callHierarchyFunc(1, file, "main", 100, 200)
	helper := callHierarchyFunc(2, file, "helper", 10, 40)
	ff := fileFacts(file, "/w/a.c", mainFn, helper)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "FEATURE", State: model.GuardUnknown, Span: model.Span{Start: 0, End: 300}},
	}
	f := newTestFacts().addFile(ff)
	addCallSite(f, file, 120, 130, 120, 126, "helper", 0, model.GuardID(0))

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	requireCallDetailContains(t, calls, "guard: FEATURE")
	requireCallDetailContains(t, calls, "(unknown)")
}

// TestCallHierarchyGuardInactiveDropped: a call site in a known-inactive guard
// produces no edge at all.
func TestCallHierarchyGuardInactiveDropped(t *testing.T) {
	const file = model.FileID(1)
	mainFn := callHierarchyFunc(1, file, "main", 100, 200)
	helper := callHierarchyFunc(2, file, "helper", 10, 40)
	ff := fileFacts(file, "/w/a.c", mainFn, helper)
	ff.Guards = []model.Guard{
		{Parent: model.NoGuard, Kind: model.GuardIfdef, CondText: "FEATURE", State: model.GuardInactive, Span: model.Span{Start: 0, End: 300}},
	}
	f := newTestFacts().addFile(ff)
	addCallSite(f, file, 120, 130, 120, 126, "helper", 0, model.GuardID(0))

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 0 {
		t.Fatalf("outgoing = %+v, want inactive guard edge dropped", calls)
	}
}

// TestCallHierarchyIncomingCrossFile: a caller in another translation unit is
// reported with its own item and a call-site range in the caller's file.
func TestCallHierarchyIncomingCrossFile(t *testing.T) {
	const (
		defFile  = model.FileID(1)
		callFile = model.FileID(2)
	)
	helper := callHierarchyFunc(1, defFile, "helper", 10, 40)
	caller := callHierarchyFunc(2, callFile, "caller", 100, 200)
	f := newTestFacts()
	f.addFile(fileFacts(defFile, "/w/helper.c", helper))
	f.addFile(fileFacts(callFile, "/w/caller.c", caller))
	addCallSite(f, callFile, 120, 130, 120, 126, "helper", 0, model.NoGuard)

	e := newEngine(f)
	calls, err := e.IncomingCalls(ctxBG(), Query{File: defFile, Offset: 10})
	if err != nil {
		t.Fatalf("IncomingCalls: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("incoming = %+v, want 1", calls)
	}
	if calls[0].Item.Name != "caller" || calls[0].FromFile != callFile {
		t.Fatalf("incoming item = %+v", calls[0])
	}
	if !strings.Contains(calls[0].Item.Detail, "caller.c::caller") {
		t.Fatalf("caller detail = %q", calls[0].Item.Detail)
	}
	if len(calls[0].FromRanges) != 1 || calls[0].FromRanges[0] != (model.Span{Start: 120, End: 130}) {
		t.Fatalf("from ranges = %+v", calls[0].FromRanges)
	}
}

// TestCallHierarchyMacroWrappedCall: a real call passed through a function
// macro stays a call edge annotated "via macro", while the macro invocation
// itself is not an edge and preparing on the macro yields the honest
// "expand not supported" item.
func TestCallHierarchyMacroWrappedCall(t *testing.T) {
	const file = model.FileID(1)
	doHelper := callHierarchyFunc(1, file, "do_helper", 50, 90)
	mainFn := callHierarchyFunc(2, file, "main", 100, 300)
	ff := fileFacts(file, "/w/a.c", doHelper, mainFn)
	ff.Macros = []model.Macro{{
		File:  file,
		Name:  "WRAP",
		Body:  "do_helper(x)",
		Class: model.MacroFunction,
		Span:  model.Span{Start: 0, End: 30},
		Guard: model.NoGuard,
	}}
	f := newTestFacts().addFile(ff)
	// WRAP(do_helper(x)): outer macro invocation [150,170], inner call [155,168].
	addCallSite(f, file, 150, 170, 150, 154, "WRAP", 1, model.NoGuard)
	addCallSite(f, file, 155, 168, 155, 165, "do_helper", 1, model.NoGuard)

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("outgoing = %+v, want only the real do_helper call", calls)
	}
	if calls[0].Item.Name != "do_helper" {
		t.Fatalf("outgoing callee = %q, want do_helper", calls[0].Item.Name)
	}
	if !strings.Contains(calls[0].Item.Detail, "via macro WRAP") {
		t.Fatalf("detail = %q, want via macro WRAP", calls[0].Item.Detail)
	}

	items, err := e.PrepareCallHierarchy(ctxBG(), Query{File: file, Offset: 150})
	if err != nil {
		t.Fatalf("PrepareCallHierarchy: %v", err)
	}
	if len(items) != 1 || items[0].Kind != model.SymbolMacro {
		t.Fatalf("prepare on macro = %+v, want macro item", items)
	}
	if !strings.Contains(items[0].Detail, "macro; expand not supported") {
		t.Fatalf("macro detail = %q", items[0].Detail)
	}
}

// TestCallHierarchyIndirectFunctionPointer: a call through a function pointer
// variable is listed as a non-drillable indirect edge, and cursor resolution
// at that call site does not fabricate a function target.
func TestCallHierarchyIndirectFunctionPointer(t *testing.T) {
	const file = model.FileID(1)
	fp := symAt(1, file, "fp", model.SymbolVariable, model.NameSpaceOrdinary, 50, ptr(funcType(builtin("void", 0)), 0))
	mainFn := callHierarchyFunc(2, file, "main", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fp, mainFn))
	addCallSite(f, file, 120, 130, 120, 122, "fp", 0, model.NoGuard)

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 1 || calls[0].Item.Name != "fp" {
		t.Fatalf("outgoing = %+v, want fp placeholder", calls)
	}
	if !strings.Contains(calls[0].Item.Detail, "indirect (function pointer, not resolved)") {
		t.Fatalf("detail = %q, want indirect function pointer", calls[0].Item.Detail)
	}
	items, err := e.PrepareCallHierarchy(ctxBG(), Query{File: file, Offset: 120})
	if err != nil {
		t.Fatalf("PrepareCallHierarchy: %v", err)
	}
	if len(items) != 0 {
		t.Fatalf("prepare on indirect callee = %+v, want none (not drillable)", items)
	}
	drill, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 120})
	if err != nil {
		t.Fatalf("OutgoingCalls on indirect: %v", err)
	}
	if len(drill) != 0 {
		t.Fatalf("outgoing on indirect callee = %+v, want none", drill)
	}
}
