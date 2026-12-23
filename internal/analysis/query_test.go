package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func TestDefinitionImplementationDeclaration(t *testing.T) {
	hdr := model.FileID(1)
	impl := model.FileID(2)
	decl := symAt(1, hdr, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	decl.Flags = model.FlagDeclaration
	def := symAt(2, impl, "noop", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("void", 0)))
	def.Flags = model.FlagDefinition
	pure := symAt(3, hdr, "draw", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("void", 0), builtin("int", 0)))
	pure.Flags = model.FlagDeclaration | model.FlagDefinition
	pure.Signature = "virtual void draw(int) = 0;"
	onlyDef := symAt(4, impl, "helper", model.SymbolFunction, model.NameSpaceOrdinary, 70, funcType(builtin("void", 0)))
	onlyDef.Flags = model.FlagDefinition

	f := newTestFacts()
	f.addFile(fileFacts(hdr, "/w/shape.h", decl, pure))
	f.addFile(fileFacts(impl, "/w/shape.cpp", def, onlyDef))
	e := newEngine(f)

	// From the declaration: definition/implementation jump to the body.
	ans := e.Definition(ctxBG(), Query{File: hdr, Offset: 10})
	if len(ans.Locations) != 1 || ans.Locations[0].File != impl {
		t.Fatalf("definition from declaration = %+v", ans.Locations)
	}
	ans = e.Implementation(ctxBG(), Query{File: hdr, Offset: 10})
	if len(ans.Locations) != 1 || ans.Locations[0].File != impl {
		t.Fatalf("implementation from declaration = %+v", ans.Locations)
	}
	// From the definition: declaration returns the prototype.
	ans = e.Declaration(ctxBG(), Query{File: impl, Offset: 30})
	if len(ans.Locations) != 1 || ans.Locations[0].File != hdr {
		t.Fatalf("declaration from definition = %+v", ans.Locations)
	}
	// Definition query on the definition stays on the definition.
	ans = e.Definition(ctxBG(), Query{File: impl, Offset: 30})
	if len(ans.Locations) != 1 || ans.Locations[0].File != impl {
		t.Fatalf("definition on definition = %+v", ans.Locations)
	}
	// Pure virtual: definition falls back to the declaration; implementation
	// returns nothing and does not claim a negative result.
	ans = e.Definition(ctxBG(), Query{File: hdr, Offset: 50})
	if len(ans.Locations) != 1 || ans.Locations[0].File != hdr {
		t.Fatalf("pure virtual definition = %+v", ans.Locations)
	}
	ans = e.Implementation(ctxBG(), Query{File: hdr, Offset: 50})
	if len(ans.Locations) != 0 {
		t.Fatalf("pure virtual implementation = %+v, want empty", ans.Locations)
	}
	if !ans.Evidence.Answered || ans.Evidence.SupportsNegativeClaim() {
		t.Fatalf("pure virtual empty evidence = %+v", ans.Evidence)
	}
	// No separate prototype: declaration query returns nothing.
	ans = e.Declaration(ctxBG(), Query{File: impl, Offset: 70})
	if len(ans.Locations) != 0 {
		t.Fatalf("declaration without prototype = %+v, want empty", ans.Locations)
	}
	// Unknown file and cancelled context produce explicit evidence states.
	ans = e.Definition(ctxBG(), Query{File: model.FileID(99), Offset: 0})
	if ans.Evidence.Answered || ans.Evidence.Fidelity != model.FidelityNone {
		t.Fatalf("missing file answer = %+v", ans)
	}
	ctx, cancel := contextWithCancel()
	cancel()
	ans = e.Definition(ctx, Query{File: hdr, Offset: 10})
	if ans.Evidence.Answered || ans.Evidence.Status != model.StatusRefused {
		t.Fatalf("cancelled answer = %+v", ans)
	}
}

func TestOutOfLineMethodImplementationByQualifiedName(t *testing.T) {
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
		t.Fatalf("out-of-line implementation = %+v", ans.Locations)
	}
}

func TestHoverSymbolMacroAndUnknown(t *testing.T) {
	const file = model.FileID(1)
	count := symAt(1, file, "count", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	count.Signature = "int count"
	missing := symAt(2, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 30, named("MissingType", 0, 0))
	macro := model.Macro{File: file, Name: "FULL_NAME_FORMAT", Body: "\"%s\"", Class: model.MacroObject, Guard: model.NoGuard, Span: model.Span{Start: 50, End: 75}}
	deadMacro := model.Macro{File: file, Name: "DEAD", Body: "0", Class: model.MacroConstant, Guard: 0, Span: model.Span{Start: 80, End: 95}}
	ff := fileFacts(file, "/w/a.c", count, missing)
	ff.Macros = []model.Macro{macro, deadMacro}
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardInactive, Span: model.Span{Start: 76, End: 100}}}
	f := newTestFacts().addFile(ff)
	e := newEngine(f)

	h, err := e.Hover(ctxBG(), Query{File: file, Offset: 10, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"int count", "kind: variable", "type: int", "declared in: /w/a.c", "guard: active", "origin: indexed"} {
		if !strings.Contains(h.Markdown, want) {
			t.Errorf("symbol hover missing %q:\n%s", want, h.Markdown)
		}
	}
	if h.Kind != model.SymbolVariable || h.Confidence == model.ConfidenceUnknown {
		t.Fatalf("symbol hover kind=%v conf=%v", h.Kind, h.Confidence)
	}

	// Macro hover shows the definition line, kind and guard.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 55, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#define FULL_NAME_FORMAT", "\"%s\"", "kind: macro", "guard: active", "origin: syntactic"} {
		if !strings.Contains(h.Markdown, want) {
			t.Errorf("macro hover missing %q:\n%s", want, h.Markdown)
		}
	}
	if h.Kind != model.SymbolMacro {
		t.Fatalf("macro hover kind = %v", h.Kind)
	}
	// Inactive macro hover carries the guard caveat.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 85, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.Markdown, "guard: inactive") {
		t.Fatalf("inactive macro hover missing guard:\n%s", h.Markdown)
	}
	if !h.Evidence.HasCaveat(model.CaveatGuardInactive) {
		t.Fatalf("inactive macro hover evidence = %+v", h.Evidence)
	}

	// Unresolved named type hover explains the unknown and does not invent a
	// concrete type.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 30, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.Markdown, "MissingType") || !strings.Contains(h.Markdown, "unresolved") {
		t.Fatalf("unresolved named hover:\n%s", h.Markdown)
	}
	if h.UnknownWhy != model.UnknownUnresolvedTypedef {
		t.Fatalf("unresolved named UnknownWhy = %v", h.UnknownWhy)
	}

	// No symbol at offset: explicit unknown, not an error.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 300, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if h.UnknownWhy == model.UnknownNone || !strings.Contains(h.Markdown, "unknown") {
		t.Fatalf("empty hover = %+v", h)
	}
	if !h.Evidence.Answered {
		t.Fatalf("empty hover should be answered: %+v", h.Evidence)
	}
}

func TestHoverExpressionType(t *testing.T) {
	const file = model.FileID(1)
	count := symAt(1, file, "count", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0)))
	ff := fileFacts(file, "/w/a.c", count)
	f := newTestFacts().addFile(ff)
	call := Expr{Kind: ExprCall, Span: model.Span{Start: 100, End: 107},
		Child: &Expr{Kind: ExprIdent, Name: "count", Span: model.Span{Start: 100, End: 105}}}
	f.addExpr(file, 100, call)
	f.addOcc(file, Occurrence{Span: model.Span{Start: 100, End: 105}, Name: "count", Kind: OccurrenceCall, NS: model.NameSpaceOrdinary, Expr: &call})
	e := newEngine(f)
	h, err := e.Hover(ctxBG(), Query{File: file, Offset: 100, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.Markdown, "int") || h.Confidence == model.ConfidenceUnknown {
		t.Fatalf("call hover:\n%s conf=%v", h.Markdown, h.Confidence)
	}
	if h.Evidence.Fidelity == model.FidelityResolved {
		t.Fatalf("hover must not claim Resolved: %+v", h.Evidence)
	}
}

func TestHoverDefaultConcise(t *testing.T) {
	const file = model.FileID(1)
	count := symAt(1, file, "count", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	count.Signature = "int count"
	missing := symAt(2, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 30, named("MissingType", 0, 0))
	macro := model.Macro{File: file, Name: "FULL_NAME_FORMAT", Body: "\"%s\"", Class: model.MacroObject, Guard: model.NoGuard, Span: model.Span{Start: 50, End: 75}}
	ff := fileFacts(file, "/w/a.c", count, missing)
	ff.Macros = []model.Macro{macro}
	f := newTestFacts().addFile(ff)
	lit := Expr{Kind: ExprLiteral, Type: builtin("long", 0), Span: model.Span{Start: 100, End: 104}}
	f.addExpr(file, 100, lit)
	ident := Expr{Kind: ExprIdent, Name: "missing_value", Span: model.Span{Start: 120, End: 133}}
	f.addExpr(file, 120, ident)
	f.addOcc(file, Occurrence{Span: model.Span{Start: 120, End: 133}, Name: "missing_value", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary, Expr: &ident})
	e := newEngine(f)

	h, err := e.Hover(ctxBG(), Query{File: file, Offset: 10})
	if err != nil {
		t.Fatal(err)
	}
	if want := "```c\nint count\n```\n"; h.Markdown != want {
		t.Fatalf("concise symbol hover = %q, want %q", h.Markdown, want)
	}
	if h.Debug {
		t.Fatal("default hover must have Debug=false")
	}

	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 55})
	if err != nil {
		t.Fatal(err)
	}
	if want := "```c\n#define FULL_NAME_FORMAT \"%s\"\n```\n"; h.Markdown != want {
		t.Fatalf("concise macro hover = %q, want %q", h.Markdown, want)
	}

	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatal(err)
	}
	if want := "```c\nlong\n```\n"; h.Markdown != want {
		t.Fatalf("concise expression hover = %q, want %q", h.Markdown, want)
	}

	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 120})
	if err != nil {
		t.Fatal(err)
	}
	if want := "```c\nunknown (unresolved-typedef)\n```\n"; h.Markdown != want {
		t.Fatalf("concise unknown expression hover = %q, want %q", h.Markdown, want)
	}

	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 400})
	if err != nil {
		t.Fatal(err)
	}
	if h.Markdown != "unknown (unsupported)" {
		t.Fatalf("concise unsupported hover = %q", h.Markdown)
	}

	h, err = e.Hover(ctxBG(), Query{File: 999, Offset: 0})
	if err != nil {
		t.Fatal(err)
	}
	if h.Markdown != "file not found in facts" {
		t.Fatalf("concise missing-file hover = %q", h.Markdown)
	}

	// Debug mode preserves the detailed evidence blocks.
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 10, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if !h.Debug {
		t.Fatal("debug hover must have Debug=true")
	}
	for _, want := range []string{"- kind: variable", "- type: int", "- declared in: /w/a.c", "- guard: active", "- origin: indexed"} {
		if !strings.Contains(h.Markdown, want) {
			t.Errorf("debug symbol hover missing %q:\n%s", want, h.Markdown)
		}
	}
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 55, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"#define FULL_NAME_FORMAT", "- kind: macro (object)", "- defined in: /w/a.c", "- guard: active", "- origin: syntactic"} {
		if !strings.Contains(h.Markdown, want) {
			t.Errorf("debug macro hover missing %q:\n%s", want, h.Markdown)
		}
	}
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 100, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(h.Markdown, "- type: long (confidence:") {
		t.Fatalf("debug expression hover missing type bullet:\n%s", h.Markdown)
	}
	h, err = e.Hover(ctxBG(), Query{File: file, Offset: 120, Debug: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"```c\nunknown\n```", "- type: unknown (unresolved-typedef)"} {
		if !strings.Contains(h.Markdown, want) {
			t.Errorf("debug unknown expression hover missing %q:\n%s", want, h.Markdown)
		}
	}
}

func TestDocumentSymbolsHierarchyAndDeadBranch(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		nsScope   model.ScopeID = 2
		clsScope  model.ScopeID = 3
	)
	ns := symAt(1, file, "ns", model.SymbolNamespace, model.NameSpaceOrdinary, 0, model.Type{})
	ns.Scope = fileScope
	ns.Span = model.Span{Start: 0, End: 100}
	widget := symAt(2, file, "Widget", model.SymbolClass, model.NameSpaceOrdinary, 10, model.Type{})
	widget.Scope = nsScope
	widget.QualifiedName = "ns::Widget"
	widget.ScopePath = "ns"
	widget.Span = model.Span{Start: 10, End: 80}
	size := symAt(3, file, "size", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	size.Scope = clsScope
	size.ScopePath = "ns::Widget"
	size.Span = model.Span{Start: 20, End: 30}
	grow := symAt(4, file, "grow", model.SymbolFunction, model.NameSpaceMember, 35, funcType(builtin("void", 0)))
	grow.Scope = clsScope
	grow.ScopePath = "ns::Widget"
	grow.Span = model.Span{Start: 35, End: 45}
	freeFn := symAt(5, file, "free_function", model.SymbolFunction, model.NameSpaceOrdinary, 50, funcType(builtin("int", 0)))
	freeFn.Scope = nsScope
	freeFn.ScopePath = "ns"
	freeFn.Span = model.Span{Start: 50, End: 70}
	after := symAt(6, file, "after", model.SymbolVariable, model.NameSpaceOrdinary, 110, builtin("int", 0))
	after.Scope = fileScope
	after.Span = model.Span{Start: 110, End: 120}
	dead := symAt(7, file, "NeverCompiled", model.SymbolStruct, model.NameSpaceTag, 130, model.Type{})
	dead.Scope = fileScope
	dead.Guard = 0
	dead.Span = model.Span{Start: 130, End: 150}
	local := symAt(8, file, "local", model.SymbolVariable, model.NameSpaceOrdinary, 40, builtin("int", 0))
	local.Scope = clsScope
	local.Flags = model.FlagLocal | model.FlagDefinition
	local.Span = model.Span{Start: 40, End: 44}
	macro := model.Macro{File: file, Name: "M", Body: "1", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 90, End: 98}}

	ff := fileFacts(file, "/w/a.cpp", ns, widget, size, grow, freeFn, after, dead, local)
	ff.Lang = model.LangCPP
	ff.Macros = []model.Macro{macro}
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 200}},
		{ID: nsScope, Parent: fileScope, Kind: model.ScopeNamespace, Name: "ns", Qualified: "ns", Span: model.Span{Start: 0, End: 100}},
		{ID: clsScope, Parent: nsScope, Kind: model.ScopeClass, Name: "Widget", Qualified: "ns::Widget", Span: model.Span{Start: 10, End: 80}},
	}
	ff.Guards = []model.Guard{{Parent: model.NoGuard, State: model.GuardInactive, Span: model.Span{Start: 130, End: 150}}}
	f := newTestFacts().addFile(ff)
	e := newEngine(f)
	syms, err := e.DocumentSymbols(ctxBG(), file)
	if err != nil {
		t.Fatal(err)
	}
	// Roots are in source order: ns, macro M, after, dead.
	var rootNames []string
	for _, s := range syms {
		rootNames = append(rootNames, s.Name)
	}
	wantRoots := []string{"ns", "M", "after", "NeverCompiled"}
	if len(rootNames) != len(wantRoots) {
		t.Fatalf("roots = %v, want %v", rootNames, wantRoots)
	}
	for i := range wantRoots {
		if rootNames[i] != wantRoots[i] {
			t.Fatalf("roots = %v, want %v", rootNames, wantRoots)
		}
	}
	nsSym := syms[0]
	if len(nsSym.Children) != 2 || nsSym.Children[0].Name != "Widget" || nsSym.Children[1].Name != "free_function" {
		t.Fatalf("namespace children = %+v", nsSym.Children)
	}
	widgetSym := nsSym.Children[0]
	if len(widgetSym.Children) != 2 || widgetSym.Children[0].Name != "size" || widgetSym.Children[1].Name != "grow" {
		t.Fatalf("class children = %+v", widgetSym.Children)
	}
	// Local variables are not in the outline.
	for _, child := range widgetSym.Children {
		if child.Name == "local" {
			t.Fatal("local variable leaked into document symbols")
		}
	}
	deadSym := syms[3]
	if deadSym.Guard != model.GuardInactive {
		t.Fatalf("dead symbol guard = %v", deadSym.Guard)
	}
	if len(deadSym.Caveats) == 0 || deadSym.Caveats[0] != model.CaveatGuardInactive {
		t.Fatalf("dead symbol caveats = %v", deadSym.Caveats)
	}
	if syms[0].Caveats != nil {
		t.Fatalf("active namespace has caveats: %v", syms[0].Caveats)
	}
	if syms[1].Kind != model.SymbolMacro || syms[1].Detail != "1" {
		t.Fatalf("macro document symbol = %+v", syms[1])
	}
	// Name span is contained in the full span for every symbol.
	var checkSpan func(list []DocumentSymbol)
	checkSpan = func(list []DocumentSymbol) {
		for _, s := range list {
			if !(s.Span.Start <= s.NameSpan.Start && s.NameSpan.End <= s.Span.End) {
				t.Errorf("symbol %s name span %+v not inside span %+v", s.Name, s.NameSpan, s.Span)
			}
			checkSpan(s.Children)
		}
	}
	checkSpan(syms)
}

func TestWorkspaceSymbols(t *testing.T) {
	f1 := model.FileID(1)
	f2 := model.FileID(2)
	alpha := symAt(1, f1, "alpha", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("void", 0)))
	alphabet := symAt(2, f1, "alphabet", model.SymbolFunction, model.NameSpaceOrdinary, 30, funcType(builtin("void", 0)))
	beta := symAt(3, f2, "beta", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	container := symAt(4, f2, "member", model.SymbolField, model.NameSpaceMember, 30, builtin("int", 0))
	container.ScopePath = "ns"
	container.QualifiedName = "ns::member"
	local := symAt(5, f2, "alpha_local", model.SymbolVariable, model.NameSpaceOrdinary, 50, builtin("int", 0))
	local.Flags = model.FlagLocal | model.FlagDefinition
	tmpl := symAt(6, f2, "alpha_tmpl", model.SymbolFunction, model.NameSpaceOrdinary, 70, testUnknown(model.UnknownTemplate))
	macro := model.Macro{File: f2, Name: "ALPHA_MACRO", Body: "1", Class: model.MacroConstant, Guard: model.NoGuard, Span: model.Span{Start: 90, End: 105}}
	ff1 := fileFacts(f1, "/w/a.c", alpha, alphabet)
	ff2 := fileFacts(f2, "/w/b.c", beta, container, local, tmpl)
	ff2.Macros = []model.Macro{macro}
	f := newTestFacts()
	f.addFile(ff1)
	f.addFile(ff2)
	e := newEngine(f)

	got, err := e.WorkspaceSymbols(ctxBG(), WorkspaceSymbolRequest{Query: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]model.Confidence{}
	for _, ws := range got {
		names[ws.Name] = ws.Confidence
	}
	if _, ok := names["alpha"]; !ok {
		t.Fatalf("exact symbol missing: %+v", got)
	}
	if _, ok := names["alphabet"]; !ok {
		t.Fatalf("prefix symbol missing: %+v", got)
	}
	if _, ok := names["ALPHA_MACRO"]; !ok {
		t.Fatalf("macro missing: %+v", got)
	}
	if _, ok := names["alpha_local"]; ok {
		t.Fatal("local symbol leaked into workspace symbols")
	}
	if _, ok := names["alpha_tmpl"]; ok {
		t.Fatal("template symbol leaked into workspace symbols")
	}
	// Exact match is ordered before prefix match and has stronger confidence.
	if len(got) < 2 || got[0].Name != "alpha" || got[1].Name != "alphabet" {
		t.Fatalf("workspace order = %+v", got)
	}
	if got[0].Confidence < got[1].Confidence {
		t.Fatalf("exact confidence %v < prefix confidence %v", got[0].Confidence, got[1].Confidence)
	}
	// Limit is applied.
	limited, err := e.WorkspaceSymbols(ctxBG(), WorkspaceSymbolRequest{Query: "alpha", Limit: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(limited) != 1 || limited[0].Name != "alpha" {
		t.Fatalf("limited workspace symbols = %+v", limited)
	}
	// Fuzzy subsequence and case-insensitive prefix.
	fuzzy, err := e.WorkspaceSymbols(ctxBG(), WorkspaceSymbolRequest{Query: "bt"})
	if err != nil {
		t.Fatal(err)
	}
	foundBeta := false
	for _, ws := range fuzzy {
		if ws.Name == "beta" {
			foundBeta = true
			if ws.Confidence != model.ConfidenceHeuristic {
				t.Errorf("subsequence confidence = %v, want heuristic", ws.Confidence)
			}
		}
	}
	if !foundBeta {
		t.Fatalf("fuzzy subsequence did not find beta: %+v", fuzzy)
	}
	ci, err := e.WorkspaceSymbols(ctxBG(), WorkspaceSymbolRequest{Query: "AlP"})
	if err != nil {
		t.Fatal(err)
	}
	if len(ci) == 0 {
		t.Fatal("case-insensitive prefix returned nothing")
	}
	for _, ws := range ci {
		if ws.Confidence > model.ConfidenceWeak {
			t.Fatalf("case-insensitive prefix confidence = %v (%s)", ws.Confidence, ws.Name)
		}
	}
	// Qualified query and container name.
	qual, err := e.WorkspaceSymbols(ctxBG(), WorkspaceSymbolRequest{Query: "ns::member"})
	if err != nil {
		t.Fatal(err)
	}
	if len(qual) != 1 || qual[0].ContainerName != "ns" {
		t.Fatalf("qualified workspace query = %+v", qual)
	}
}

func TestHighlightsOnlyCurrentLocalBinding(t *testing.T) {
	const file = model.FileID(1)
	const (
		fileScope model.ScopeID = 1
		fScope    model.ScopeID = 2
		gScope    model.ScopeID = 3
	)
	fFn := symAt(1, file, "f", model.SymbolFunction, model.NameSpaceOrdinary, 0, funcType(builtin("void", 0)))
	fFn.Scope = fileScope
	fFn.Span = model.Span{Start: 0, End: 250}
	gFn := symAt(2, file, "g", model.SymbolFunction, model.NameSpaceOrdinary, 300, funcType(builtin("void", 0)))
	gFn.Scope = fileScope
	gFn.Span = model.Span{Start: 300, End: 450}
	r := symAt(3, file, "r", model.SymbolVariable, model.NameSpaceOrdinary, 30, builtin("int", 0))
	r.Scope = fScope
	r.Flags = model.FlagLocal | model.FlagDefinition
	r.Span = model.Span{Start: 30, End: 31}
	otherR := symAt(4, file, "r", model.SymbolVariable, model.NameSpaceOrdinary, 320, builtin("int", 0))
	otherR.Scope = gScope
	otherR.Flags = model.FlagLocal | model.FlagDefinition
	otherR.Span = model.Span{Start: 320, End: 321}
	global := symAt(5, file, "g_counter", model.SymbolVariable, model.NameSpaceOrdinary, 500, builtin("int", 0))
	global.Scope = fileScope
	global.Span = model.Span{Start: 500, End: 509}
	ff := fileFacts(file, "/w/a.c", fFn, gFn, r, otherR, global)
	ff.Scopes = []model.Scope{
		{ID: fileScope, Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 600}},
		{ID: fScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "f", Span: model.Span{Start: 0, End: 250}},
		{ID: gScope, Parent: fileScope, Kind: model.ScopeFunction, Name: "g", Span: model.Span{Start: 300, End: 450}},
	}
	f := newTestFacts().addFile(ff)
	// Occurrences: declaration of r, one read, one write, and a use in g
	// resolving to the other local r.
	f.addOcc(file, Occurrence{Span: model.Span{Start: 30, End: 31}, Name: "r", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary})
	f.addOcc(file, Occurrence{Span: model.Span{Start: 100, End: 101}, Name: "r", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary, Write: false})
	f.addOcc(file, Occurrence{Span: model.Span{Start: 200, End: 201}, Name: "r", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary, Write: true})
	f.addOcc(file, Occurrence{Span: model.Span{Start: 350, End: 351}, Name: "r", Kind: OccurrenceIdent, NS: model.NameSpaceOrdinary, Write: false})
	e := newEngine(f)

	// Query on a use in f.
	hl, err := e.Highlights(ctxBG(), Query{File: file, Offset: 100})
	if err != nil {
		t.Fatal(err)
	}
	want := []Highlight{
		{Span: model.Span{Start: 30, End: 31}, Kind: HighlightWrite},
		{Span: model.Span{Start: 100, End: 101}, Kind: HighlightRead},
		{Span: model.Span{Start: 200, End: 201}, Kind: HighlightWrite},
	}
	if len(hl) != len(want) {
		t.Fatalf("highlights = %+v, want %+v", hl, want)
	}
	for i := range want {
		if hl[i] != want[i] {
			t.Errorf("highlight %d = %+v, want %+v", i, hl[i], want[i])
		}
	}
	// Query on a use in g only returns g's binding.
	hl, err = e.Highlights(ctxBG(), Query{File: file, Offset: 350})
	if err != nil {
		t.Fatal(err)
	}
	if len(hl) != 2 || hl[0].Span.Start != 320 || hl[1].Span.Start != 350 {
		t.Fatalf("highlights in g = %+v", hl)
	}
	// Globals are not highlighted.
	hl, err = e.Highlights(ctxBG(), Query{File: file, Offset: 500})
	if err != nil {
		t.Fatal(err)
	}
	if len(hl) != 0 {
		t.Fatalf("global highlights = %+v, want none", hl)
	}
}

func TestTypeDefinitionQuery(t *testing.T) {
	const file = model.FileID(1)
	node := symAt(1, file, "Node", model.SymbolStruct, model.NameSpaceTag, 10, model.Type{})
	node.Span = model.Span{Start: 10, End: 60}
	alias1 := symAt(2, file, "NodeT", model.SymbolTypedef, model.NameSpaceOrdinary, 70, named("Node", node.ID, 0))
	alias1.Target = node.ID
	alias2 := symAt(3, file, "NodeAlias", model.SymbolTypeAlias, model.NameSpaceOrdinary, 90, named("NodeT", alias1.ID, 0))
	alias2.Target = alias1.ID
	v := symAt(4, file, "v", model.SymbolVariable, model.NameSpaceOrdinary, 110, named("NodeAlias", alias2.ID, 0))
	plain := symAt(5, file, "n", model.SymbolVariable, model.NameSpaceOrdinary, 130, builtin("int", 0))
	ff := fileFacts(file, "/w/a.cpp", node, alias1, alias2, v, plain)
	ff.Lang = model.LangCPP
	f := newTestFacts().addFile(ff)
	f.addExpr(file, 200, identExpr("v", 200))
	e := newEngine(f)

	for _, offset := range []uint32{70, 90, 110, 200} {
		ans := e.TypeDefinition(ctxBG(), Query{File: file, Offset: offset})
		if len(ans.Locations) != 1 || ans.Locations[0].Span.Start != node.Span.Start {
			t.Fatalf("TypeDefinition(%d) = %+v, want Node", offset, ans.Locations)
		}
	}
	ans := e.TypeDefinition(ctxBG(), Query{File: file, Offset: 130})
	if len(ans.Locations) != 0 {
		t.Fatalf("TypeDefinition(int variable) = %+v, want empty", ans.Locations)
	}
}
