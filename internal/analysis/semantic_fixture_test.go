package analysis

import (
	"context"
	"crypto/sha256"
	"flag"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/extract"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/testkit"
	"lwclangd/internal/text"
)

var updateSemanticGolden = flag.Bool("update", false, "update analysis semantic token golden files")

func extractSemanticFacts(t *testing.T, name, src string, lang model.Lang) (model.FileFacts, *testFacts) {
	t.Helper()
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree, err := rt.Parse(context.Background(), lang, []byte(src))
	if err != nil {
		t.Fatalf("parse %s: %v", name, err)
	}
	defer tree.Release()
	facts, err := extract.New(rt).Extract(context.Background(), tree, extract.Meta{
		File:        model.ComputeFileID(name),
		Path:        name,
		Lang:        lang,
		ContentHash: sha256.Sum256([]byte(src)),
	})
	if err != nil {
		t.Fatalf("extract %s: %v", name, err)
	}
	f := newTestFacts().addFile(facts)
	for i := range facts.Occurrences {
		occ := &facts.Occurrences[i]
		if occ.Kind == model.OccurrenceCall {
			continue
		}
		expr := Expr{Kind: ExprIdent, Name: occ.Name, Span: occ.Span}
		if occ.Kind == model.OccurrenceType {
			expr.Kind = ExprType
		}
		f.addExpr(facts.File, occ.Span.Start, expr)
		kind := OccurrenceIdent
		switch occ.Kind {
		case model.OccurrenceType:
			kind = OccurrenceType
		case model.OccurrenceMacro:
			kind = OccurrenceMacro
		case model.OccurrenceMember:
			kind = OccurrenceMember
		}
		f.addOcc(facts.File, Occurrence{
			Span: occ.Span, Name: occ.Name, Kind: kind, NS: occ.NS, Write: occ.Write,
		})
	}
	return facts, f
}

func semanticGolden(t *testing.T, src string, tokens []SemanticToken) []byte {
	t.Helper()
	idx := text.NewLineIndex([]byte(src))
	var b strings.Builder
	for _, tok := range tokens {
		start := idx.PositionAt(int(tok.Span.Start))
		end := idx.PositionAt(int(tok.Span.End))
		if end.Line != start.Line {
			continue
		}
		fmt.Fprintf(&b, "%d:%d:%d:%s\n", start.Line, start.Column, end.Column-start.Column, tok.Type)
	}
	return []byte(b.String())
}

func TestGoldenSemanticTokens(t *testing.T) {
	cSrc := `typedef unsigned int u32;
struct Point { int x; int y; };
enum Color { RED, GREEN };
#define SCALE(v) ((v) * 2)
int add(int a, int b) { return a + b; }
int main(void) {
    struct Point p;
    u32 n = 1;
    enum Color c = RED;
    p.x = add(n, SCALE(c));
    return p.y;
}
`
	cppSrc := `namespace ns {
struct Base {
  virtual int read() const;
  int value;
};
class Derived : public Base {
public:
  int read() const override;
};
int Derived::read() const { return value; }
}
int use(ns::Derived &d) {
  return d.read() + d.value;
}
`
	macroSrc := `#define API __attribute__((visibility("default")))
#define SCALE(x) ((x) * 2)
#if 0
int dead(void) { return 1; }
#endif
#if UNKNOWN_FLAG
int maybe(void) { return 2; }
#endif
API int live(int v) { return SCALE(v) + maybe(); }
`
	cases := []struct {
		name string
		src  string
		lang model.Lang
	}{
		{name: "c_basic", src: cSrc, lang: model.LangC},
		{name: "cpp_out_of_line", src: cppSrc, lang: model.LangCPP},
		{name: "macro_guards", src: macroSrc, lang: model.LangCPP},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			facts, f := extractSemanticFacts(t, tc.name, tc.src, tc.lang)
			e := newEngine(f)
			tokens, err := e.SemanticTokens(ctxBG(), facts.File)
			if err != nil {
				t.Fatalf("SemanticTokens: %v", err)
			}
			got := semanticGolden(t, tc.src, tokens)
			testkit.CompareGolden(t, filepath.Join("testdata", "semantic_tokens", tc.name+".golden"), got, *updateSemanticGolden)
		})
	}
}
