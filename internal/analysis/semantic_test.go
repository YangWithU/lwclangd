package analysis

import (
	"testing"

	"lwclangd/internal/model"
)

func TestSemanticTokensMapping(t *testing.T) {
	const file = model.FileID(1)
	foo := symAt(1, file, "foo", model.SymbolFunction, model.NameSpaceOrdinary, 10, funcType(builtin("int", 0), builtin("int", 0)))
	counter := symAt(2, file, "counter", model.SymbolVariable, model.NameSpaceOrdinary, 20, builtin("int", 0))
	tag := symAt(3, file, "S", model.SymbolStruct, model.NameSpaceTag, 40, model.Type{})
	u32 := symAt(4, file, "u32", model.SymbolTypedef, model.NameSpaceOrdinary, 50, builtin("unsigned int", 0))
	eSym := symAt(5, file, "E", model.SymbolEnum, model.NameSpaceOrdinary, 70, model.Type{})
	eA := symAt(6, file, "E_A", model.SymbolEnumerator, model.NameSpaceOrdinary, 80, builtin("int", 0))
	field := symAt(7, file, "x", model.SymbolField, model.NameSpaceMember, 90, builtin("int", 0))
	field.ScopePath = "S"

	ff := fileFacts(file, "/w/a.c", foo, counter, tag, u32, eSym, eA, field)
	ff.Guards = []model.Guard{
		{State: model.GuardInactive},
		{State: model.GuardUnknown},
	}
	ff.Macros = []model.Macro{
		{File: file, Name: "MYTYPE", Class: model.MacroTypeName, Span: model.Span{Start: 200, End: 220}, Guard: model.NoGuard},
		{File: file, Name: "MYFUNC", Class: model.MacroFunction, Span: model.Span{Start: 240, End: 260}, Guard: model.NoGuard},
	}
	add := func(start, end uint32, name string, kind model.OccurrenceKind, ns model.NameSpace, guard model.GuardID, write bool) {
		ff.Occurrences = append(ff.Occurrences, model.SymbolOccurrence{
			File: file, Span: model.Span{Start: start, End: end}, Name: name,
			Kind: kind, NS: ns, Guard: guard, Write: write,
		})
	}
	add(10, 13, "foo", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, false)
	add(20, 27, "counter", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, false)
	add(20, 27, "counter", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, false)
	add(40, 41, "S", model.OccurrenceType, model.NameSpaceTag, model.NoGuard, false)
	add(60, 63, "u32", model.OccurrenceType, model.NameSpaceOrdinary, model.NoGuard, false)
	add(80, 83, "E_A", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, false)
	add(90, 91, "x", model.OccurrenceMember, model.NameSpaceMember, model.NoGuard, false)
	add(230, 236, "MYTYPE", model.OccurrenceType, model.NameSpaceTag, model.NoGuard, false)
	add(250, 256, "MYFUNC", model.OccurrenceMacro, model.NameSpaceMacro, model.NoGuard, false)
	add(300, 304, "Nope", model.OccurrenceType, model.NameSpaceTag, model.NoGuard, false)
	add(310, 317, "missing", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, false)
	add(320, 327, "counter", model.OccurrenceIdent, model.NameSpaceOrdinary, 0, false)
	add(330, 337, "counter", model.OccurrenceIdent, model.NameSpaceOrdinary, 1, false)
	add(340, 350, "", model.OccurrenceCall, model.NameSpaceOrdinary, model.NoGuard, false)
	add(350, 357, "counter", model.OccurrenceIdent, model.NameSpaceOrdinary, model.NoGuard, true)

	f := newTestFacts().addFile(ff)
	for _, occ := range ff.Occurrences {
		if occ.Kind == model.OccurrenceCall || occ.Kind == model.OccurrenceType {
			continue
		}
		f.addExpr(file, occ.Span.Start, identExpr(occ.Name, occ.Span.Start))
	}
	e := newEngine(f)
	got, err := e.SemanticTokens(ctxBG(), file)
	if err != nil {
		t.Fatalf("SemanticTokens: %v", err)
	}
	tokens := make(map[uint32]SemanticTokenType, len(got))
	for _, tok := range got {
		tokens[tok.Span.Start] = tok.Type
	}
	want := map[uint32]SemanticTokenType{
		10:  SemanticTokenFunction,
		20:  SemanticTokenVariable,
		40:  SemanticTokenStruct,
		60:  SemanticTokenTypeName,
		80:  SemanticTokenEnumMember,
		90:  SemanticTokenProperty,
		230: SemanticTokenKeyword,
		250: SemanticTokenMacro,
		300: SemanticTokenTypeName,
		310: SemanticTokenVariable,
		330: SemanticTokenVariable,
		350: SemanticTokenVariable,
	}
	if len(tokens) != len(want) {
		t.Fatalf("tokens = %v, want %v", tokens, want)
	}
	for start, typ := range want {
		if gotType, ok := tokens[start]; !ok || gotType != typ {
			t.Errorf("token at %d = %v (ok=%v), want %v", start, gotType, ok, typ)
		}
	}
}

func TestSemanticTokensWriteBitDoesNotChangeType(t *testing.T) {
	const file = model.FileID(1)
	counter := symAt(1, file, "counter", model.SymbolVariable, model.NameSpaceOrdinary, 10, builtin("int", 0))
	ff := fileFacts(file, "/w/a.c", counter)
	ff.Occurrences = []model.SymbolOccurrence{
		{File: file, Span: model.Span{Start: 20, End: 27}, Name: "counter", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard},
		{File: file, Span: model.Span{Start: 30, End: 37}, Name: "counter", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard, Write: true},
	}
	f := newTestFacts().addFile(ff)
	f.addExpr(file, 20, identExpr("counter", 20))
	f.addExpr(file, 30, identExpr("counter", 30))
	e := newEngine(f)
	got, err := e.SemanticTokens(ctxBG(), file)
	if err != nil {
		t.Fatalf("SemanticTokens: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("tokens = %v, want 2", got)
	}
	for _, tok := range got {
		if tok.Type != SemanticTokenVariable {
			t.Fatalf("token %v type = %v, want variable (Write must not affect type)", tok.Span, tok.Type)
		}
	}
}

func TestSemanticTokensBaseMemberAccess(t *testing.T) {
	const file = model.FileID(1)
	base := symAt(1, file, "Base", model.SymbolStruct, model.NameSpaceOrdinary, 10, model.Type{})
	base.Span = model.Span{Start: 10, End: 60}
	field := symAt(2, file, "value", model.SymbolField, model.NameSpaceMember, 20, builtin("int", 0))
	field.ScopePath = "Base"
	method := symAt(3, file, "read", model.SymbolFunction, model.NameSpaceMember, 30, funcType(builtin("int", 0)))
	method.ScopePath = "Base"
	derived := symAt(4, file, "Derived", model.SymbolClass, model.NameSpaceOrdinary, 70, model.Type{})
	derived.Span = model.Span{Start: 70, End: 110}
	dVar := symAt(5, file, "d", model.SymbolVariable, model.NameSpaceOrdinary, 120, named("Derived", derived.ID, 0))
	ff := fileFacts(file, "/w/a.cpp", base, field, method, derived, dVar)
	ff.Lang = model.LangCPP
	ff.Occurrences = []model.SymbolOccurrence{
		{File: file, Span: model.Span{Start: 200, End: 205}, Name: "value", Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Guard: model.NoGuard},
		{File: file, Span: model.Span{Start: 210, End: 214}, Name: "read", Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Guard: model.NoGuard},
	}
	f := newTestFacts().addFile(ff)
	f.addBases(file, derived.ID, base.ID)
	f.addExpr(file, 200, memberExpr(identExpr("d", 198), false, "value", 200))
	f.addExpr(file, 210, memberExpr(identExpr("d", 208), false, "read", 210))
	e := newEngine(f)
	got, err := e.SemanticTokens(ctxBG(), file)
	if err != nil {
		t.Fatalf("SemanticTokens: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("tokens = %v, want 2", got)
	}
	if got[0].Type != SemanticTokenProperty {
		t.Fatalf("base field token = %v, want property", got[0].Type)
	}
	if got[1].Type != SemanticTokenMethod {
		t.Fatalf("base method token = %v, want method", got[1].Type)
	}
}
