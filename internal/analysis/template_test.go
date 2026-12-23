package analysis

import (
	"strings"
	"testing"

	"lwclangd/internal/model"
)

func TestTemplateLiteHover(t *testing.T) {
	src := `template<class T>
struct Box {
  T item;
};
Box<int> gbox;
`
	facts, f := extractSemanticFacts(t, "template_box.cpp", src, model.LangCPP)
	e := newEngine(f)
	off := strings.Index(src, "Box<int>")
	if off < 0 {
		t.Fatal("Box<int> use not found")
	}
	h, err := e.Hover(ctxBG(), Query{File: facts.File, Offset: uint32(off), Debug: true})
	if err != nil {
		t.Fatalf("hover: %v", err)
	}
	if !strings.Contains(h.Markdown, "- template: 声明于 template_box.cpp，实参 [int]") {
		t.Fatalf("template hover missing declaration line:\n%s", h.Markdown)
	}
}

func TestTemplateLiteUnresolvedStaysUnknownTemplate(t *testing.T) {
	src := `Nope<int> missing;
`
	facts, f := extractSemanticFacts(t, "missing_template.cpp", src, model.LangCPP)
	e := newEngine(f)
	off := strings.Index(src, "Nope<int>")
	h, err := e.Hover(ctxBG(), Query{File: facts.File, Offset: uint32(off), Debug: true})
	if err != nil {
		t.Fatalf("hover: %v", err)
	}
	if !strings.Contains(h.Markdown, "- type: unknown (template)") {
		t.Fatalf("unresolved template hover = %s, want unknown (template)", h.Markdown)
	}
	if h.UnknownWhy != model.UnknownTemplate {
		t.Fatalf("unknown why = %v, want template", h.UnknownWhy)
	}
}

func TestTemplateLiteExplicitSpecializationWins(t *testing.T) {
	fileA := model.FileID(1)
	fileB := model.FileID(2)
	main := symAt(1, fileA, "Box", model.SymbolStruct, model.NameSpaceOrdinary, 10, model.Type{})
	main.Flags = model.FlagDefinition | model.FlagTemplate
	main.Signature = "template<class T> struct Box"
	spec := symAt(2, fileB, "Box<int>", model.SymbolStruct, model.NameSpaceOrdinary, 10, model.Type{})
	spec.Flags = model.FlagDefinition | model.FlagTemplate
	spec.Signature = "template<> struct Box<int>"

	ffA := fileFacts(fileA, "/w/a.h", main)
	ffA.Lang = model.LangCPP
	ffA.Occurrences = []model.SymbolOccurrence{
		{File: fileA, Span: model.Span{Start: 100, End: 108}, Name: "Box<int>", Kind: model.OccurrenceType, NS: model.NameSpaceTag, Guard: model.NoGuard},
	}
	ffB := fileFacts(fileB, "/w/b.h", spec)
	ffB.Lang = model.LangCPP
	f := newTestFacts().addFile(ffA).addFile(ffB)
	f.addExpr(fileA, 100, Expr{Kind: ExprType, Name: "Box<int>", Span: model.Span{Start: 100, End: 108}})
	f.addOcc(fileA, Occurrence{Span: model.Span{Start: 100, End: 108}, Name: "Box<int>", Kind: OccurrenceType, NS: model.NameSpaceTag})
	e := newEngine(f)
	h, err := e.Hover(ctxBG(), Query{File: fileA, Offset: 100, Debug: true})
	if err != nil {
		t.Fatalf("hover: %v", err)
	}
	if !strings.Contains(h.Markdown, "- template: 声明于 /w/b.h，实参 [int]") {
		t.Fatalf("explicit specialization hover missing declaration line:\n%s", h.Markdown)
	}
}

func TestSemanticTokensTemplateUseNarrowsToBaseName(t *testing.T) {
	src := `template<class T>
struct Box {
  T item;
};
Box<int> gbox;
`
	facts, f := extractSemanticFacts(t, "template_tokens.cpp", src, model.LangCPP)
	e := newEngine(f)
	tokens, err := e.SemanticTokens(ctxBG(), facts.File)
	if err != nil {
		t.Fatalf("SemanticTokens: %v", err)
	}
	off := uint32(strings.Index(src, "Box<int>"))
	found := false
	for _, tok := range tokens {
		if tok.Span.Start != off {
			continue
		}
		found = true
		if tok.Type != SemanticTokenStruct {
			t.Fatalf("Box<int> token type = %v, want struct", tok.Type)
		}
		if got := tok.Span.End - tok.Span.Start; got != uint32(len("Box")) {
			t.Fatalf("Box<int> token length = %d, want %d", got, len("Box"))
		}
	}
	if !found {
		t.Fatalf("template use token at %d not found in %v", off, tokens)
	}
}
