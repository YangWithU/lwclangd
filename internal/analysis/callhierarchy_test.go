package analysis

import (
	"fmt"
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

// TestCallHierarchyMutualRecursion: two functions calling each other mark the
// edge "mutually recursive with <other>" on both the outgoing and incoming
// views. Detection is limited to one back-edge scan and memoized.
func TestCallHierarchyMutualRecursion(t *testing.T) {
	const file = model.FileID(1)
	a := callHierarchyFunc(1, file, "a", 100, 200)
	b := callHierarchyFunc(2, file, "b", 300, 400)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", a, b))
	addCallSite(f, file, 120, 130, 120, 121, "b", 0, model.NoGuard)
	addCallSite(f, file, 320, 330, 320, 321, "a", 0, model.NoGuard)

	e := newEngine(f)
	out, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	requireCallDetailContains(t, out, "mutually recursive with a")
	in, err := e.IncomingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("IncomingCalls: %v", err)
	}
	requireCallDetailContains(t, in, "mutually recursive with a")
}

// TestCallHierarchyEdgeCacheHitAndGenerationInvalidation: the second outgoing
// query reuses the cached resolution, and a generation bump makes the same
// key miss again.
func TestCallHierarchyEdgeCacheHitAndGenerationInvalidation(t *testing.T) {
	const file = model.FileID(1)
	mainFn := callHierarchyFunc(1, file, "main", 100, 200)
	helper := callHierarchyFunc(2, file, "helper", 10, 40)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", mainFn, helper))
	addCallSite(f, file, 120, 130, 120, 126, "helper", 0, model.NoGuard)

	e := newEngine(f)
	if _, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100}); err != nil {
		t.Fatalf("first OutgoingCalls: %v", err)
	}
	if e.callEdges.misses == 0 {
		t.Fatal("first query did not populate the edge cache")
	}
	hits := e.callEdges.hits
	if _, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100}); err != nil {
		t.Fatalf("second OutgoingCalls: %v", err)
	}
	if e.callEdges.hits <= hits {
		t.Fatal("second query did not hit the edge cache")
	}
	misses := e.callEdges.misses
	f.generation = 1
	if _, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100}); err != nil {
		t.Fatalf("third OutgoingCalls: %v", err)
	}
	if e.callEdges.misses <= misses {
		t.Fatal("generation change did not invalidate the edge cache")
	}
	if n := e.callEdges.len(); n > defaultCallEdgeCacheSize {
		t.Fatalf("edge cache holds %d entries, cap %d", n, defaultCallEdgeCacheSize)
	}
}

// TestCallHierarchyCacheSharedAcrossEngines: the app adapter builds one
// Engine per request; a cache handed to both engines must serve the second
// request from the first request's resolution.
func TestCallHierarchyCacheSharedAcrossEngines(t *testing.T) {
	const file = model.FileID(1)
	mainFn := callHierarchyFunc(1, file, "main", 100, 200)
	helper := callHierarchyFunc(2, file, "helper", 10, 40)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", mainFn, helper))
	addCallSite(f, file, 120, 130, 120, 126, "helper", 0, model.NoGuard)

	shared := NewCallHierarchyCache()
	e1 := newEngine(f)
	e1.SetCallHierarchyCache(shared)
	e2 := newEngine(f)
	e2.SetCallHierarchyCache(shared)
	if _, err := e1.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100}); err != nil {
		t.Fatalf("first OutgoingCalls: %v", err)
	}
	hits := shared.edges.hits
	if _, err := e2.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100}); err != nil {
		t.Fatalf("second OutgoingCalls: %v", err)
	}
	if shared.edges.hits <= hits {
		t.Fatal("second engine did not reuse the shared edge cache")
	}
}

// TestCallHierarchyOverlayNotCached: a call site in an open overlay file is
// resolved every time; no edge cache entry is created for it.
func TestCallHierarchyOverlayNotCached(t *testing.T) {
	const (
		defFile  = model.FileID(1)
		overFile = model.FileID(2)
	)
	helper := callHierarchyFunc(1, defFile, "helper", 10, 40)
	mainFn := callHierarchyFunc(2, overFile, "main", 100, 200)
	callSpan := model.Span{Start: 120, End: 130}
	calleeSpan := model.Span{Start: 120, End: 126}
	overlay := fileFacts(overFile, "/w/a.c", mainFn)
	overlay.Occurrences = append(overlay.Occurrences,
		model.SymbolOccurrence{File: overFile, Span: callSpan, Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Guard: model.NoGuard},
		model.SymbolOccurrence{File: overFile, Span: calleeSpan, Name: "helper", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard},
	)

	f := newTestFacts()
	f.addFile(fileFacts(defFile, "/w/helper.c", helper))
	f.overlays[overFile] = overlay
	f.addOcc(overFile, Occurrence{Span: calleeSpan, Name: "helper", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	f.addOcc(overFile, Occurrence{Span: callSpan, Kind: OccurrenceCall, NS: model.NameSpaceOrdinary})
	f.addExpr(overFile, calleeSpan.Start, Expr{Kind: ExprIdent, Name: "helper"})

	e := newEngine(f)
	for i := 0; i < 2; i++ {
		if _, err := e.OutgoingCalls(ctxBG(), Query{File: overFile, Offset: 100}); err != nil {
			t.Fatalf("OutgoingCalls %d: %v", i, err)
		}
	}
	if e.callEdges.hits != 0 || e.callEdges.misses != 0 || e.callEdges.len() != 0 {
		t.Fatalf("overlay call sites touched the cache: hits=%d misses=%d entries=%d",
			e.callEdges.hits, e.callEdges.misses, e.callEdges.len())
	}
}

// TestCallHierarchyTreeDepthLimit: a 100-deep call chain is expanded only to
// depth 64 and the root detail carries the truncated caveat.
func TestCallHierarchyTreeDepthLimit(t *testing.T) {
	const file = model.FileID(1)
	syms := make([]model.Symbol, 0, 100)
	for i := 0; i < 100; i++ {
		start := uint32(100 + i*100)
		syms = append(syms, callHierarchyFunc(model.SymbolID(i+1), file, fmt.Sprintf("f%d", i), start, start+80))
	}
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", syms...))
	for i := 0; i < 99; i++ {
		start := uint32(100 + i*100 + 20)
		name := fmt.Sprintf("f%d", i+1)
		addCallSite(f, file, start, start+uint32(len(name))+2, start, start+uint32(len(name)), name, 0, model.NoGuard)
	}

	e := newEngine(f)
	tree, err := e.CallHierarchyTree(ctxBG(), Query{File: file, Offset: 100}, 64)
	if err != nil {
		t.Fatalf("CallHierarchyTree: %v", err)
	}
	if tree == nil || tree.Item.Name != "f0" {
		t.Fatalf("tree root = %+v", tree)
	}
	if !tree.Truncated {
		t.Fatal("tree not marked truncated")
	}
	if !strings.Contains(tree.Item.Detail, "truncated at depth 64") {
		t.Fatalf("root detail = %q, want truncated caveat", tree.Item.Detail)
	}
	maxDepth := 0
	var walk func(*CallHierarchyTree, int)
	walk = func(node *CallHierarchyTree, depth int) {
		if depth > maxDepth {
			maxDepth = depth
		}
		for _, child := range node.Children {
			walk(child, depth+1)
		}
	}
	walk(tree, 0)
	if maxDepth != 64 {
		t.Fatalf("tree depth = %d, want 64", maxDepth)
	}
}

// TestCallHierarchyTreeVisitedPruning: a self-recursive function terminates
// the tree at the repeated symbol instead of expanding forever.
func TestCallHierarchyTreeVisitedPruning(t *testing.T) {
	const file = model.FileID(1)
	fn := callHierarchyFunc(1, file, "spin", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", fn))
	addCallSite(f, file, 120, 130, 120, 124, "spin", 0, model.NoGuard)

	e := newEngine(f)
	tree, err := e.CallHierarchyTree(ctxBG(), Query{File: file, Offset: 100}, 64)
	if err != nil {
		t.Fatalf("CallHierarchyTree: %v", err)
	}
	if len(tree.Children) != 1 {
		t.Fatalf("children = %+v, want the repeated symbol as a leaf", tree.Children)
	}
	if len(tree.Children[0].Children) != 0 {
		t.Fatalf("visited symbol was expanded again: %+v", tree.Children[0])
	}
	if tree.Truncated {
		t.Fatal("cycle pruning must not be reported as depth truncation")
	}
}

// TestCallHierarchyOutgoingCrossFile: a call from one file to a function
// defined in another yields the callee's own file item while the call-site
// range stays in the caller's file.
func TestCallHierarchyOutgoingCrossFile(t *testing.T) {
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
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: callFile, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 1 {
		t.Fatalf("outgoing = %+v, want 1", calls)
	}
	if calls[0].Item.File != defFile || calls[0].Item.Name != "helper" {
		t.Fatalf("callee item = %+v, want helper in def file", calls[0].Item)
	}
	if calls[0].FromFile != callFile {
		t.Fatalf("from file = %d, want caller file %d", calls[0].FromFile, callFile)
	}
}

// TestCallHierarchyArgumentMemberIsNotCallee: a member access inside the
// argument list (f(obj.m)) must not be chosen as the callee name.
func TestCallHierarchyArgumentMemberIsNotCallee(t *testing.T) {
	const file = model.FileID(1)
	target := callHierarchyFunc(1, file, "f", 10, 40)
	mainFn := callHierarchyFunc(2, file, "main", 100, 200)
	f := newTestFacts().addFile(fileFacts(file, "/w/a.c", target, mainFn))
	addCallSite(f, file, 120, 140, 120, 121, "f", 1, model.NoGuard)
	// f(obj.m): the argument's member name sits inside the call span.
	ff := f.files[file]
	ff.Occurrences = append(ff.Occurrences, model.SymbolOccurrence{
		File: file, Span: model.Span{Start: 127, End: 128}, Name: "m",
		Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Guard: model.NoGuard,
	})
	f.files[file] = ff
	f.addOcc(file, Occurrence{Span: model.Span{Start: 127, End: 128}, Name: "m", Kind: OccurrenceMember, NS: model.NameSpaceMember})

	e := newEngine(f)
	calls, err := e.OutgoingCalls(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatalf("OutgoingCalls: %v", err)
	}
	if len(calls) != 1 || calls[0].Item.Name != "f" {
		t.Fatalf("outgoing = %+v, want callee f", calls)
	}
}
