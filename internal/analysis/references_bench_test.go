package analysis

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/index/sqlite"
	"lwclangd/internal/indexer"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"

	"lwclangd/internal/extract"
)

// benchFacts adapts a SQLite store to the analysis.Facts interface for the
// references benchmark (no overlay, no header context: pure index queries).
type benchFacts struct {
	store  *sqlite.Store
	paths  []string
	byPath map[string]model.FileID
	ids    []model.FileID
}

func newBenchFacts(store *sqlite.Store, dir string, numFiles int) *benchFacts {
	bf := &benchFacts{store: store, byPath: make(map[string]model.FileID, numFiles)}
	for i := 0; i < numFiles; i++ {
		path := filepath.Join(dir, fmt.Sprintf("src/f%03d.c", i))
		id := model.ComputeFileID(path)
		bf.byPath[path] = id
		bf.paths = append(bf.paths, path)
		bf.ids = append(bf.ids, id)
	}
	return bf
}

func (bf *benchFacts) File(id model.FileID) (model.FileFacts, bool) {
	f, err := bf.store.FileFacts(context.Background(), id)
	return f, err == nil
}

func (bf *benchFacts) Overlay(id model.FileID) (model.FileFacts, bool) {
	return model.FileFacts{}, false
}

func (bf *benchFacts) SymbolsByName(ns model.NameSpace, name string) []model.Symbol {
	syms, err := bf.store.SymbolsByName(context.Background(), ns, name)
	if err != nil {
		return nil
	}
	return syms
}

func (bf *benchFacts) SymbolByID(id model.SymbolID) (model.Symbol, bool) {
	sym, ok, err := bf.store.SymbolByID(context.Background(), id)
	return sym, ok && err == nil
}

func (bf *benchFacts) Includes(id model.FileID) []model.IncludeEdge {
	edges, err := bf.store.Includes(context.Background(), id)
	if err != nil {
		return nil
	}
	return edges
}

func (bf *benchFacts) Includers(id model.FileID) []model.FileID {
	ids, err := bf.store.Includers(context.Background(), id)
	if err != nil {
		return nil
	}
	return ids
}

func (bf *benchFacts) FileByPath(path string) (model.FileID, bool) {
	id, ok := bf.byPath[path]
	return id, ok
}

func (bf *benchFacts) AllFileIDs() []model.FileID { return bf.ids }

func (bf *benchFacts) Roots() []model.Root { return nil }

func (bf *benchFacts) HeaderContext(file model.FileID) (model.FileID, bool) { return file, true }

func (bf *benchFacts) Generation() uint64 {
	gen, err := bf.store.Generation(context.Background())
	if err != nil {
		return 0
	}
	return gen
}

func (bf *benchFacts) OccurrencesByName(ctx context.Context, ns model.NameSpace, name string, pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error) {
	return bf.store.OccurrencesByName(ctx, ns, name, pageSize, after)
}

// ExprAt maps the stored occurrence at offset into an expression so target
// resolution reuses the production identifier path.
func (bf *benchFacts) ExprAt(file model.FileID, offset uint32) (Expr, bool) {
	facts, err := bf.store.FileFacts(context.Background(), file)
	if err != nil {
		return Expr{}, false
	}
	for i := range facts.Occurrences {
		occ := &facts.Occurrences[i]
		if !occ.Span.Valid() || !occ.Span.Contains(offset) {
			continue
		}
		if occ.Name == "" {
			continue
		}
		return Expr{Kind: ExprIdent, Name: occ.Name}, true
	}
	return Expr{}, false
}

// Occurrences maps stored per-file occurrence rows into the syntax provider
// shape so target resolution at the cursor reuses the production entry path.
func (bf *benchFacts) Occurrences(file model.FileID) []Occurrence {
	facts, err := bf.store.FileFacts(context.Background(), file)
	if err != nil {
		return nil
	}
	out := make([]Occurrence, 0, len(facts.Occurrences))
	for i := range facts.Occurrences {
		mo := &facts.Occurrences[i]
		kind := OccurrenceIdent
		switch mo.Kind {
		case model.OccurrenceCall:
			kind = OccurrenceCall
		case model.OccurrenceType:
			kind = OccurrenceType
		case model.OccurrenceMacro:
			kind = OccurrenceMacro
		case model.OccurrenceMember:
			kind = OccurrenceMember
		}
		out = append(out, Occurrence{Span: mo.Span, Name: mo.Name, Kind: kind, NS: mo.NS, Write: mo.Write})
	}
	return out
}

// noopResolver satisfies indexer.IncludeResolver for the benchmark workspace
// (synthetic files carry no cross-file includes worth resolving).
type noopResolver struct{}

func (noopResolver) ResolveIncludes(context.Context, *model.FileFacts) error { return nil }

// benchWorkspace builds the synthetic indexed workspace and the references
// engine over it: numFiles files, each using the workspace-wide common name
// `init` hits times (via the common helper), plus one per-file rare name.
func benchWorkspace(t testing.TB, numFiles, hits int) (*Engine, string, model.FileID, uint32) {
	t.Helper()
	dir := t.TempDir()
	rt := gotree.New(parse.Config{})
	t.Cleanup(func() { _ = rt.Close() })
	ex := extract.New(rt)
	store, err := sqlite.Open(filepath.Join(dir, "index.db"))
	if err != nil {
		t.Fatalf("sqlite.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ix := indexer.New(rt, ex, store, indexer.WithWorkers(4),
		indexer.WithIncludeResolver(noopResolver{}))
	t.Cleanup(ix.Shutdown)
	ctx := context.Background()
	var flags [32]byte

	path := filepath.Join(dir, "src/f000.c")
	fid := model.ComputeFileID(path)
	content := benchFile(0, hits)
	if err := ix.IndexContent(ctx, model.IndexRequest{File: fid, Path: path, Content: []byte(content), Lang: model.LangC, FlagsHash: flags}); err != nil {
		t.Fatalf("IndexContent f000: %v", err)
	}
	for i := 1; i < numFiles; i++ {
		p := filepath.Join(dir, fmt.Sprintf("src/f%03d.c", i))
		c := benchFile(i, hits)
		if err := ix.IndexContent(ctx, model.IndexRequest{File: model.ComputeFileID(p), Path: p, Content: []byte(c), Lang: model.LangC, FlagsHash: flags}); err != nil {
			t.Fatalf("IndexContent f%03d: %v", i, err)
		}
	}

	facts := newBenchFacts(store, dir, numFiles)
	engine := New(facts, nil)
	// Cursor on the first `init` use in f000.c (after its definition).
	off := strings.Index(content, "init();")
	if off < 0 {
		t.Fatalf("common name not found in synthetic file")
	}
	return engine, dir, fid, uint32(off)
}

// benchFile generates one C file declaring a common-name helper `init` and
// calling it `hits` times plus one per-file rare symbol.
func benchFile(i, hits int) string {
	var b strings.Builder
	line := func(format string, args ...any) {
		fmt.Fprintf(&b, format+"\n", args...)
	}
	line("#include <stdio.h>")
	line("static int rare_local_%d = %d;", i, i)
	line("void init(void) { rare_local_%d++; }", i)
	line("int run_%d(int argc) {", i)
	for j := 0; j < hits; j++ {
		line("    if (argc > %d) { init(); }", j)
	}
	line("    return rare_local_%d + argc;", i)
	line("}")
	return b.String()
}

// BenchmarkReferencesLowFrequency: rare per-file name, few hits, full result.
func BenchmarkReferencesLowFrequency(b *testing.B) {
	engine, _, fid, _ := benchWorkspace(b, 1000, 3)
	ctx := context.Background()
	// Offset onto the rare symbol's definition name span.
	rareOff := uint32(strings.Index(benchFile(0, 3), "rare_local_0"))
	locs, err := engine.References(ctx, ReferencesRequest{File: fid, Offset: rareOff, IncludeDeclaration: false})
	if err != nil || len(locs) == 0 {
		b.Fatalf("warmup references: %v locs=%d", err, len(locs))
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		if _, err := engine.References(ctx, ReferencesRequest{File: fid, Offset: rareOff, IncludeDeclaration: false}); err != nil {
			b.Fatalf("References: %v", err)
		}
	}
}

// BenchmarkReferencesHighFrequencySinglePage: common name, one page drained
// (measures the per-page cost LSP clients can pay incrementally).
func BenchmarkReferencesHighFrequencyPageSize1(b *testing.B) {
	engine, _, fid, off := benchWorkspace(b, 1000, 10)
	ctx := context.Background()
	// Page size 1: worst-case per-page overhead, full stream drained.
	total, err := engine.BenchmarkRunReferences(ctx, ReferencesRequest{File: fid, Offset: off}, 1)
	if err != nil {
		b.Fatalf("warmup: %v", err)
	}
	if total == 0 {
		b.Fatal("warmup returned no hits")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		hits, err := engine.BenchmarkRunReferences(ctx, ReferencesRequest{File: fid, Offset: off}, 1)
		if err != nil {
			b.Fatalf("page-size-1 drain: %v", err)
		}
		if hits != total {
			b.Fatalf("drain = %d hits, want %d", hits, total)
		}
	}
}

// BenchmarkReferencesHighFrequencyFull: common name, every page drained.
func BenchmarkReferencesHighFrequencyFull(b *testing.B) {
	engine, _, fid, off := benchWorkspace(b, 1000, 10)
	ctx := context.Background()
	total, err := engine.BenchmarkRunReferences(ctx, ReferencesRequest{File: fid, Offset: off}, 0)
	if err != nil {
		b.Fatalf("warmup: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		hits, err := engine.BenchmarkRunReferences(ctx, ReferencesRequest{File: fid, Offset: off}, 0)
		if err != nil {
			b.Fatalf("full drain: %v", err)
		}
		if hits != total {
			b.Fatalf("full drain = %d hits, want %d", hits, total)
		}
	}
}
