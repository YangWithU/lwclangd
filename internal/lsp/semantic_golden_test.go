package lsp_test

import (
	"context"
	"crypto/sha256"
	"path/filepath"
	"strings"
	"testing"

	"go.lsp.dev/protocol"

	"lwclangd/internal/analysis"
	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/testkit"
)

// goldenFacts is a minimal in-memory analysis.Facts used to run the real
// semantic-token engine over extracted fixture facts in transport tests.
type goldenFacts struct {
	files   map[model.FileID]model.FileFacts
	byID    map[model.SymbolID]model.Symbol
	byName  map[goldenNameKey][]model.Symbol
	byPath  map[string]model.FileID
	allIDs  []model.FileID
	generat uint64
}

type goldenNameKey struct {
	ns   model.NameSpace
	name string
}

func newGoldenFacts() *goldenFacts {
	return &goldenFacts{
		files:  make(map[model.FileID]model.FileFacts),
		byID:   make(map[model.SymbolID]model.Symbol),
		byName: make(map[goldenNameKey][]model.Symbol),
		byPath: make(map[string]model.FileID),
	}
}

func (f *goldenFacts) add(ff model.FileFacts) {
	f.files[ff.File] = ff
	f.allIDs = append(f.allIDs, ff.File)
	if ff.Path != "" {
		f.byPath[ff.Path] = ff.File
	}
	for _, sym := range ff.Symbols {
		f.byID[sym.ID] = sym
		key := goldenNameKey{ns: sym.NS, name: sym.Name}
		f.byName[key] = append(f.byName[key], sym)
	}
}

func (f *goldenFacts) File(id model.FileID) (model.FileFacts, bool) {
	ff, ok := f.files[id]
	return ff, ok
}
func (f *goldenFacts) Overlay(model.FileID) (model.FileFacts, bool) { return model.FileFacts{}, false }
func (f *goldenFacts) SymbolsByName(ns model.NameSpace, name string) []model.Symbol {
	return f.byName[goldenNameKey{ns: ns, name: name}]
}
func (f *goldenFacts) SymbolByID(id model.SymbolID) (model.Symbol, bool) {
	sym, ok := f.byID[id]
	return sym, ok
}
func (f *goldenFacts) Includes(model.FileID) []model.IncludeEdge { return nil }
func (f *goldenFacts) Includers(model.FileID) []model.FileID     { return nil }
func (f *goldenFacts) FileByPath(path string) (model.FileID, bool) {
	id, ok := f.byPath[path]
	return id, ok
}
func (f *goldenFacts) AllFileIDs() []model.FileID { return f.allIDs }
func (f *goldenFacts) Roots() []model.Root        { return nil }
func (f *goldenFacts) HeaderContext(model.FileID) (model.FileID, bool) {
	return 0, false
}
func (f *goldenFacts) Generation() uint64 { return f.generat }
func (f *goldenFacts) OccurrencesByName(context.Context, model.NameSpace, string, int, index.OccurrenceCursor) (index.OccurrencePage, error) {
	return index.OccurrencePage{}, nil
}

func (f *goldenFacts) ExprAt(file model.FileID, offset uint32) (analysis.Expr, bool) {
	ff, ok := f.File(file)
	if !ok {
		return analysis.Expr{}, false
	}
	var best *model.SymbolOccurrence
	for i := range ff.Occurrences {
		occ := &ff.Occurrences[i]
		if !occ.Span.Valid() || !occ.Span.Contains(offset) {
			continue
		}
		if best == nil || occ.Span.Len() < best.Span.Len() {
			best = occ
		}
	}
	if best == nil {
		return analysis.Expr{}, false
	}
	kind := analysis.ExprIdent
	if best.Kind == model.OccurrenceType {
		kind = analysis.ExprType
	}
	return analysis.Expr{Kind: kind, Name: best.Name, Span: best.Span}, true
}

func (f *goldenFacts) Occurrences(file model.FileID) []analysis.Occurrence {
	ff, ok := f.File(file)
	if !ok {
		return nil
	}
	out := make([]analysis.Occurrence, 0, len(ff.Occurrences))
	for i := range ff.Occurrences {
		occ := &ff.Occurrences[i]
		kind := analysis.OccurrenceIdent
		switch occ.Kind {
		case model.OccurrenceType:
			kind = analysis.OccurrenceType
		case model.OccurrenceMacro:
			kind = analysis.OccurrenceMacro
		case model.OccurrenceMember:
			kind = analysis.OccurrenceMember
		case model.OccurrenceCall:
			kind = analysis.OccurrenceCall
		}
		out = append(out, analysis.Occurrence{Span: occ.Span, Name: occ.Name, Kind: kind, NS: occ.NS, Write: occ.Write})
	}
	return out
}

func extractSemanticFixture(t *testing.T, id model.FileID, path, src string, lang model.Lang) model.FileFacts {
	t.Helper()
	rt := gotree.New(parse.Config{})
	defer rt.Close()
	tree, err := rt.Parse(context.Background(), lang, []byte(src))
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	defer tree.Release()
	facts, err := extract.New(rt).Extract(context.Background(), tree, extract.Meta{
		File:        id,
		Path:        path,
		Lang:        lang,
		ContentHash: sha256.Sum256([]byte(src)),
	})
	if err != nil {
		t.Fatalf("extract %s: %v", path, err)
	}
	return facts
}

func TestGoldenSemanticTokensTranscript(t *testing.T) {
	const cSrc = `typedef unsigned int u32;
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
	const cppSrc = `namespace ns {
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
	const macroSrc = `#define API __attribute__((visibility("default")))
#define SCALE(x) ((x) * 2)
#if 0
int dead(void) { return 1; }
#endif
#if UNKNOWN_FLAG
int maybe(void) { return 2; }
#endif
API int live(int v) { return SCALE(v) + maybe(); }
`
	fixtures := []struct {
		path string
		src  string
		lang model.Lang
	}{
		{path: "/w/c_basic.c", src: cSrc, lang: model.LangC},
		{path: "/w/cpp_out_of_line.cpp", src: cppSrc, lang: model.LangCPP},
		{path: "/w/macro_guards.cpp", src: macroSrc, lang: model.LangCPP},
	}

	h := newHarness(t, lsp.WithServerInfo("lwclangd", "test-version"))
	gf := newGoldenFacts()
	for i := range fixtures {
		id, err := h.res.EnsureFile(fixtures[i].path)
		if err != nil {
			t.Fatal(err)
		}
		gf.add(extractSemanticFixture(t, id, fixtures[i].path, fixtures[i].src, fixtures[i].lang))
	}
	eng := analysis.New(gf, nil)
	h.svc.semanticTokens = func(ctx context.Context, file model.FileID) ([]lsp.SemanticToken, error) {
		tokens, err := eng.SemanticTokens(ctx, file)
		if err != nil {
			return nil, err
		}
		out := make([]lsp.SemanticToken, 0, len(tokens))
		for _, tok := range tokens {
			out = append(out, lsp.SemanticToken{Span: tok.Span, Type: semanticTypeFromAnalysis(tok.Type)})
		}
		return out, nil
	}

	var frames [][]byte
	initResp := h.request(1, protocol.MethodInitialize, map[string]any{
		"rootUri":      nil,
		"capabilities": map[string]any{},
	})
	if initResp.Error != nil {
		t.Fatalf("initialize: %+v", initResp.Error)
	}
	frames = append(frames, initResp.Raw)
	h.sendNotification(protocol.MethodInitialized, map[string]any{})
	for i := range fixtures {
		h.sendNotification(protocol.MethodTextDocumentDidOpen, map[string]any{
			"textDocument": map[string]any{
				"uri":        string(lsp.PathToURI(fixtures[i].path)),
				"languageId": fixtures[i].lang.String(),
				"version":    1,
				"text":       fixtures[i].src,
			},
		})
	}
	for i := range fixtures {
		resp := h.request(uint32(2+i), protocol.MethodTextDocumentSemanticTokensFull, map[string]any{
			"textDocument": map[string]any{"uri": string(lsp.PathToURI(fixtures[i].path))},
		})
		if resp.Error != nil {
			t.Fatalf("semantic tokens %s: %+v", fixtures[i].path, resp.Error)
		}
		frames = append(frames, resp.Raw)
	}
	shutdownResp := h.request(9, protocol.MethodShutdown, nil)
	frames = append(frames, shutdownResp.Raw)
	h.sendNotification(protocol.MethodExit, nil)
	res := h.waitServe()
	if res.code != lsp.ExitSuccess || res.err != nil {
		t.Fatalf("serve result = %+v", res)
	}
	var b strings.Builder
	for i, raw := range frames {
		if i > 0 {
			b.WriteString("\n")
		}
		b.Write(normalizeFrame(t, raw))
	}
	testkit.CompareGolden(t, filepath.Join("testdata", "semantic_tokens_transcript.golden"), []byte(b.String()), *update)
}

func semanticTypeFromAnalysis(t analysis.SemanticTokenType) lsp.SemanticTokenType {
	switch t {
	case analysis.SemanticTokenMacro:
		return lsp.SemanticTokenMacro
	case analysis.SemanticTokenFunction:
		return lsp.SemanticTokenFunction
	case analysis.SemanticTokenMethod:
		return lsp.SemanticTokenMethod
	case analysis.SemanticTokenVariable:
		return lsp.SemanticTokenVariable
	case analysis.SemanticTokenParameter:
		return lsp.SemanticTokenParameter
	case analysis.SemanticTokenTypeName:
		return lsp.SemanticTokenTypeName
	case analysis.SemanticTokenStruct:
		return lsp.SemanticTokenStruct
	case analysis.SemanticTokenEnum:
		return lsp.SemanticTokenEnum
	case analysis.SemanticTokenEnumMember:
		return lsp.SemanticTokenEnumMember
	case analysis.SemanticTokenNamespace:
		return lsp.SemanticTokenNamespace
	case analysis.SemanticTokenProperty:
		return lsp.SemanticTokenProperty
	case analysis.SemanticTokenKeyword:
		return lsp.SemanticTokenKeyword
	default:
		return lsp.SemanticTokenVariable
	}
}
