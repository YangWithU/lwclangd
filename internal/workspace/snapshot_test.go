package workspace

import (
	"context"
	"path/filepath"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// analysisFactsShape mirrors analysis.Facts without importing analysis.
type analysisFactsShape interface {
	File(id model.FileID) (model.FileFacts, bool)
	Overlay(id model.FileID) (model.FileFacts, bool)
	SymbolsByName(ns model.NameSpace, name string) []model.Symbol
	SymbolByID(id model.SymbolID) (model.Symbol, bool)
	Includes(id model.FileID) []model.IncludeEdge
	Includers(id model.FileID) []model.FileID
	FileByPath(path string) (model.FileID, bool)
	AllFileIDs() []model.FileID
	Roots() []model.Root
	HeaderContext(file model.FileID) (model.FileID, bool)
	Generation() uint64
	OccurrencesByName(ctx context.Context, ns model.NameSpace, name string, pageSize int, cursor index.OccurrenceCursor) (index.OccurrencePage, error)
}

var _ analysisFactsShape = (*Snapshot)(nil)

func TestSnapshotMergeIncludesAndGeneration(t *testing.T) {
	root := t.TempDir()
	aPath := writeFile(t, filepath.Join(root, "a.c"), "int shared;\nint local_a;\n")
	bPath := writeFile(t, filepath.Join(root, "b.c"), "int shared;\n")
	cPath := writeFile(t, filepath.Join(root, "c.c"), "int c;\n")

	store := newFakeStore()
	fp := newFakeFactsPipeline()
	ws := New(testConfig(root), store, fp, nil, newFakeClock())
	t.Cleanup(func() { _ = ws.Close() })
	ctx := context.Background()
	mustScan(t, ws)

	idA := model.ComputeFileID(PathKey(aPath))
	idB := model.ComputeFileID(PathKey(bPath))
	idC := model.ComputeFileID(PathKey(cPath))

	diskSharedA := model.Symbol{
		Name: "shared", QualifiedName: "shared", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		Span: model.Span{Start: 4, End: 10},
	}
	diskSharedA.ID = model.ComputeSymbolID(idA, diskSharedA.Kind, diskSharedA.QualifiedName, "", diskSharedA.Span, diskSharedA.Span)
	diskSharedA.File = idA
	sharedB := model.Symbol{
		Name: "shared", QualifiedName: "shared", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		Span: model.Span{Start: 4, End: 10},
	}
	sharedB.ID = model.ComputeSymbolID(idB, sharedB.Kind, sharedB.QualifiedName, "", sharedB.Span, sharedB.Span)
	sharedB.File = idB

	store.putFacts(t, model.FileFacts{
		File: idA, Path: aPath, Lang: model.LangC,
		Symbols: []model.Symbol{diskSharedA},
		Includes: []model.IncludeEdge{{
			File: idA, Line: 1, Raw: `"b.c"`, RawNorm: "b.c", TailKey: "b.c",
			Form: model.IncludeQuoted, Resolved: idB, Resolution: model.ResolutionExact,
		}},
	})
	store.putFacts(t, model.FileFacts{File: idB, Path: bPath, Lang: model.LangC, Symbols: []model.Symbol{sharedB}})
	store.putFacts(t, model.FileFacts{File: idC, Path: cPath, Lang: model.LangC})

	overlayShared := model.Symbol{
		Name: "shared", QualifiedName: "shared", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		Span: model.Span{Start: 20, End: 26},
	}
	overlayShared.ID = model.ComputeSymbolID(idA, overlayShared.Kind, overlayShared.QualifiedName, "", overlayShared.Span, overlayShared.Span)
	localA := model.Symbol{
		Name: "local_a", QualifiedName: "local_a", Kind: model.SymbolVariable,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		Span: model.Span{Start: 30, End: 37}, Flags: model.FlagLocal,
	}
	localA.ID = model.ComputeSymbolID(idA, localA.Kind, localA.QualifiedName, "", localA.Span, localA.Span)
	fp.factsFn = func(req model.IndexRequest) (model.FileFacts, error) {
		return model.FileFacts{
			File:    req.File,
			Path:    req.Path,
			Lang:    req.Lang,
			Symbols: []model.Symbol{overlayShared, localA},
			Includes: []model.IncludeEdge{{
				File: idA, Line: 1, Raw: `"c.c"`, RawNorm: "c.c", TailKey: "c.c",
				Form: model.IncludeQuoted, Resolved: idC, Resolution: model.ResolutionExact,
			}},
		}, nil
	}
	if err := ws.DidOpen(ctx, aPath, []byte("int shared;\nint local_a;\n"), 1); err != nil {
		t.Fatal(err)
	}
	snap := ws.Snapshot()

	// File returns disk facts; Overlay returns overlay facts.
	if f, ok := snap.File(idA); !ok || len(f.Symbols) != 1 || f.Symbols[0].ID != diskSharedA.ID {
		t.Fatalf("File(idA) = %+v, %v", f, ok)
	}
	if ov, ok := snap.Overlay(idA); !ok || ov.ContentHash != hashContent([]byte("int shared;\nint local_a;\n")) {
		t.Fatalf("Overlay(idA) = %+v, %v", ov, ok)
	}

	// SymbolsByName: store's a.c symbol is hidden; overlay's a.c symbol and
	// store's b.c symbol are both returned, plus local symbols.
	shared := snap.SymbolsByName(model.NameSpaceOrdinary, "shared")
	if len(shared) != 2 {
		t.Fatalf("shared symbols = %+v, want 2", shared)
	}
	var sawOverlay, sawB bool
	for _, sym := range shared {
		if sym.ID == diskSharedA.ID {
			t.Fatal("disk symbol from overlay file leaked")
		}
		if sym.ID == overlayShared.ID {
			sawOverlay = true
		}
		if sym.ID == sharedB.ID {
			sawB = true
		}
	}
	if !sawOverlay || !sawB {
		t.Fatalf("missing expected symbols: overlay=%v b=%v", sawOverlay, sawB)
	}
	if locals := snap.SymbolsByName(model.NameSpaceOrdinary, "local_a"); len(locals) != 1 || !locals[0].Flags.Has(model.FlagLocal) {
		t.Fatalf("locals = %+v", locals)
	}

	// SymbolByID: overlay local resolves; disk symbol of the overlay file is hidden.
	if sym, ok := snap.SymbolByID(localA.ID); !ok || sym.ID != localA.ID {
		t.Fatalf("SymbolByID(local) = %+v, %v", sym, ok)
	}
	if _, ok := snap.SymbolByID(diskSharedA.ID); ok {
		t.Fatal("SymbolByID returned disk symbol of overlay file")
	}
	if sym, ok := snap.SymbolByID(sharedB.ID); !ok || sym.ID != sharedB.ID {
		t.Fatalf("SymbolByID(b) = %+v, %v", sym, ok)
	}

	// Includes/Includers: overlay edges replace disk edges for a.c.
	incA := snap.Includes(idA)
	if len(incA) != 1 || incA[0].Resolved != idC {
		t.Fatalf("Includes(idA) = %+v", incA)
	}
	if got := snap.Includers(idB); len(got) != 0 {
		t.Fatalf("Includers(idB) = %v, want empty (overlay replaced a.c edge)", got)
	}
	if got := snap.Includers(idC); len(got) != 1 || got[0] != idA {
		t.Fatalf("Includers(idC) = %v, want [%d]", got, idA)
	}

	if id, ok := snap.FileByPath(aPath); !ok || id != idA {
		t.Fatalf("FileByPath(a) = %d, %v", id, ok)
	}
	if _, ok := snap.FileByPath(filepath.Join(root, "missing.c")); ok {
		t.Fatal("FileByPath(missing) found")
	}
	all := snap.AllFileIDs()
	seen := map[model.FileID]bool{}
	for _, id := range all {
		seen[id] = true
	}
	for _, id := range []model.FileID{idA, idB, idC} {
		if !seen[id] {
			t.Fatalf("AllFileIDs missing %d: %v", id, all)
		}
	}
	if roots := snap.Roots(); len(roots) != 1 {
		t.Fatalf("Roots = %+v", roots)
	}
	if ctxID, ok := snap.HeaderContext(idA); !ok || ctxID != idA {
		t.Fatalf("HeaderContext(source) = %d, %v", ctxID, ok)
	}

	// Generation is captured per snapshot; store updates do not change old snapshots.
	genOld := snap.Generation()
	store.putFacts(t, model.FileFacts{File: idC, Path: cPath, Lang: model.LangC, ParseErrors: 1})
	if snap.Generation() != genOld {
		t.Fatal("old snapshot generation changed after store update")
	}
	if fresh := ws.Snapshot(); fresh.Generation() <= genOld {
		t.Fatalf("new snapshot generation = %d, want > %d", fresh.Generation(), genOld)
	}
	// Old snapshot overlay state is still isolated after further edits.
	if err := ws.DidChange(ctx, aPath, []byte("changed\n"), 2); err != nil {
		t.Fatal(err)
	}
	if c, ok := snap.OverlayContent(idA); !ok || string(c) != "int shared;\nint local_a;\n" {
		t.Fatalf("old snapshot overlay content = %q, %v", c, ok)
	}
}
