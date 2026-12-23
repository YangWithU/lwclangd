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
