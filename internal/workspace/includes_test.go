package workspace

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"lwclangd/internal/model"
)

func includeEdge(file model.FileID, raw string, angled bool) model.IncludeEdge {
	form := model.IncludeQuoted
	if angled {
		form = model.IncludeAngled
	}
	return model.IncludeEdge{
		File: file, Line: 1, Raw: raw, Angled: angled, Form: form, Guard: model.NoGuard,
	}
}

func TestResolveIncludesOrderAndFuzzy(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	writeFile(t, filepath.Join(root, "src", "x.h"), "int rel;\n")
	writeFile(t, filepath.Join(inc, "x.h"), "int root;\n")
	writeFile(t, filepath.Join(inc, "from_root.h"), "int fr;\n")
	writeFile(t, filepath.Join(root, "sub", "main2.c"), "int m2;\n")
	writeFile(t, filepath.Join(root, "sub", "include", "y.h"), "int above;\n")
	writeFile(t, filepath.Join(inc, "y.h"), "int root_y;\n")
	writeFile(t, filepath.Join(root, "include", "above.h"), "int above_only;\n")
	writeFile(t, filepath.Join(root, "deep", "a", "b", "tail.h"), "int tail;\n")
	writeFile(t, filepath.Join(root, "a", "tail.h"), "int shallow;\n")
	writeFile(t, filepath.Join(root, "deep", "a", "tail.h"), "int deeper;\n")
	writeFile(t, filepath.Join(root, "d1", "x", "amb.h"), "int a1;\n")
	writeFile(t, filepath.Join(root, "d2", "x", "amb.h"), "int a2;\n")
	writeFile(t, filepath.Join(root, "vector"), "not a header\n")
	writeFile(t, filepath.Join(root, "one", "dup.h"), "int d1;\n")
	writeFile(t, filepath.Join(root, "two", "dup.h"), "int d2;\n")
	absTarget := writeFile(t, filepath.Join(root, "abs", "target.h"), "int abs;\n")

	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	mustScan(t, env.ws)

	facts := &model.FileFacts{
		File: model.ComputeFileID(PathKey(main)),
		Path: main,
		Includes: []model.IncludeEdge{
			includeEdge(0, `"x.h"`, false),                                            // 0 relative wins
			includeEdge(0, `<x.h>`, true),                                             // 1 include root
			includeEdge(0, `"from_root.h"`, false),                                    // 2 include root
			includeEdge(0, `"b/tail.h"`, false),                                       // 3 fuzzy tail
			includeEdge(0, `"a/tail.h"`, false),                                       // 4 fuzzy shallowest
			includeEdge(0, `"x/amb.h"`, false),                                        // 5 ambiguous
			includeEdge(0, `<vector>`, true),                                          // 6 bare angled rejected
			includeEdge(0, `"vector"`, false),                                         // 7 unique quoted bare
			includeEdge(0, `"dup.h"`, false),                                          // 8 ambiguous bare
			includeEdge(0, `"dir/Foo.h"`, false),                                      // 9 unresolved but raw fields set
			includeEdge(0, absTarget, false),                                          // 10 absolute
			{Line: 12, Raw: "HEADER", Form: model.IncludeMacro, Guard: model.NoGuard}, // 11 macro
		},
	}
	mustResolve(t, env.ws, facts)
	got := facts.Includes
	check := func(i int, wantPath string, wantRes model.Resolution) {
		t.Helper()
		if wantPath == "" {
			if got[i].Resolution != wantRes || got[i].Resolved != 0 {
				t.Fatalf("edge %d (%s) = resolved %d %s, want unresolved %s", i, got[i].Raw, got[i].Resolved, got[i].Resolution, wantRes)
			}
			return
		}
		wantID := model.ComputeFileID(PathKey(wantPath))
		if got[i].Resolved != wantID || got[i].Resolution != wantRes {
			t.Fatalf("edge %d (%s) = resolved %d %s, want %d (%s) %s", i, got[i].Raw, got[i].Resolved, got[i].Resolution, wantID, wantPath, wantRes)
		}
	}
	check(0, filepath.Join(root, "src", "x.h"), model.ResolutionExact)
	check(1, filepath.Join(inc, "x.h"), model.ResolutionIncludeRoot)
	check(2, filepath.Join(inc, "from_root.h"), model.ResolutionIncludeRoot)
	check(3, filepath.Join(root, "deep", "a", "b", "tail.h"), model.ResolutionTailMatch)
	check(4, filepath.Join(root, "a", "tail.h"), model.ResolutionTailMatch)
	check(5, "", model.ResolutionUnresolved)
	check(6, "", model.ResolutionUnresolved)
	check(7, filepath.Join(root, "vector"), model.ResolutionTailMatch)
	check(8, "", model.ResolutionUnresolved)
	check(9, "", model.ResolutionUnresolved)
	check(10, absTarget, model.ResolutionExact)
	check(11, "", model.ResolutionMacroUnresolved)
	if got[9].RawNorm != "dir/foo.h" || got[9].TailKey != "foo.h" {
		t.Fatalf("raw fields = %q/%q", got[9].RawNorm, got[9].TailKey)
	}

	// Above search is quoted-only and ordered after explicit include roots.
	subFacts := &model.FileFacts{
		File: model.ComputeFileID(PathKey(filepath.Join(root, "sub", "main2.c"))),
		Path: filepath.Join(root, "sub", "main2.c"),
		Includes: []model.IncludeEdge{
			includeEdge(0, `"above.h"`, false),
			includeEdge(0, `"y.h"`, false),
			includeEdge(0, `<above.h>`, true),
		},
	}
	mustResolve(t, env.ws, subFacts)
	if subFacts.Includes[0].Resolution != model.ResolutionAbove {
		t.Fatalf("above include = %+v", subFacts.Includes[0])
	}
	if subFacts.Includes[1].Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("include root should precede above: %+v", subFacts.Includes[1])
	}
	if subFacts.Includes[2].Resolution != model.ResolutionUnresolved {
		t.Fatalf("angled include must not use above: %+v", subFacts.Includes[2])
	}
}

func TestResolveIncludesCaseInsensitiveRetry(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "int main;\n")
	writeFile(t, filepath.Join(root, "src", "Rel.h"), "int rel;\n")
	target := writeFile(t, filepath.Join(inc, "MixedCase", "Header.h"), "int h;\n")

	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}

	// Case-sensitive mode leaves mismatched case unresolved. Pass
	// WithCaseInsensitiveFS(false) explicitly: on Windows the default is
	// case-insensitive matching (runtime.GOOS), which would resolve here.
	store := newFakeStore()
	envWs := New(cfg, store, newFakePipeline(), nil, newFakeClock(), WithCaseInsensitiveFS(false), WithFuzzyIncludes(false))
	t.Cleanup(func() { _ = envWs.Close() })
	facts := &model.FileFacts{
		File: model.ComputeFileID(PathKey(main)),
		Path: main,
		Includes: []model.IncludeEdge{
			includeEdge(0, `"mixedcase/header.h"`, false),
			includeEdge(0, `"rel.h"`, false),
		},
	}
	mustResolve(t, envWs, facts)
	for i := range facts.Includes {
		if runtime.GOOS == "windows" {
			// The on-disk filesystem itself is case-insensitive on Windows,
			// so even with case-insensitive *retry* disabled the exact-path
			// os.Stat hits the differently-cased file through any search dir.
			// Resolution is a plain direct hit (exact, include-root or above),
			// never the case-insensitive retry marker.
			switch facts.Includes[i].Resolution {
			case model.ResolutionCaseInsensitive:
				t.Errorf("edge %d must not report case-insensitive retry when the FS answered directly: %+v", i, facts.Includes[i])
			case model.ResolutionUnresolved:
				t.Errorf("case-sensitive resolution unexpectedly unresolved on a case-insensitive FS, edge %d: %+v", i, facts.Includes[i])
			}
			continue
		}
		if facts.Includes[i].Resolution != model.ResolutionUnresolved {
			t.Fatalf("case-sensitive resolution unexpectedly resolved edge %d: %+v", i, facts.Includes[i])
		}
	}

	// Case-insensitive retry resolves to the actual path.
	ws := New(cfg, newFakeStore(), newFakePipeline(), nil, newFakeClock(), WithCaseInsensitiveFS(true), WithFuzzyIncludes(false))
	t.Cleanup(func() { _ = ws.Close() })
	facts2 := &model.FileFacts{
		File: model.ComputeFileID(PathKey(main)),
		Path: main,
		Includes: []model.IncludeEdge{
			includeEdge(0, `"mixedcase/header.h"`, false),
			includeEdge(0, `"rel.h"`, false),
		},
	}
	mustResolve(t, ws, facts2)
	for i, wantPath := range []string{target, filepath.Join(root, "src", "Rel.h")} {
		wantID := model.ComputeFileID(PathKey(wantPath))
		if facts2.Includes[i].Resolved != wantID {
			t.Fatalf("case-insensitive edge %d = %+v, want %d", i, facts2.Includes[i], wantID)
		}
		if runtime.GOOS == "windows" {
			// The host filesystem resolves the exact path directly, so the
			// case-insensitive retry marker never appears on Windows.
			if facts2.Includes[i].Resolution == model.ResolutionUnresolved {
				t.Fatalf("edge %d unresolved despite case-insensitive FS: %+v", i, facts2.Includes[i])
			}
			continue
		}
		if facts2.Includes[i].Resolution != model.ResolutionCaseInsensitive {
			t.Fatalf("case-insensitive edge %d = %+v, want %s", i, facts2.Includes[i], model.ResolutionCaseInsensitive)
		}
	}
}

func TestIncludeReverseNewHeaderResolvesUnresolved(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	if err := os.MkdirAll(inc, 0o755); err != nil {
		t.Fatal(err)
	}
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	mainID := model.ComputeFileID(PathKey(main))
	keep := model.Symbol{
		Name: "main", QualifiedName: "main", Kind: model.SymbolFunction,
		NS: model.NameSpaceOrdinary, Guard: model.NoGuard, Span: model.Span{Start: 20, End: 24},
	}
	keep.ID = model.ComputeSymbolID(mainID, keep.Kind, keep.QualifiedName, "", keep.Span, keep.Span)
	env.store.putFacts(t, model.FileFacts{
		File: mainID, Path: main, Lang: model.LangC,
		Symbols: []model.Symbol{keep},
		Includes: []model.IncludeEdge{{
			File: mainID, Line: 1, Raw: `"target.h"`, RawNorm: "target.h",
			TailKey: "target.h", Form: model.IncludeQuoted,
		}},
	})
	genBefore := env.store.generation()

	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	env.store.putFacts(t, model.FileFacts{
		File: model.ComputeFileID(PathKey(target)),
		Path: target,
		Lang: model.LangC,
	})
	mustScan(t, env.ws)
	if got := env.pipeline.submitCount(); got != 1 {
		t.Fatalf("scan submits = %d, want 1 (new header only)", got)
	}
	if got := env.pipeline.deletes; len(got) != 0 {
		t.Fatalf("unexpected deletes: %v", got)
	}
	facts, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 {
		t.Fatalf("main includes = %+v", facts.Includes)
	}
	edge := facts.Includes[0]
	if edge.Raw != `"target.h"` || edge.RawNorm != "target.h" || edge.TailKey != "target.h" {
		t.Fatalf("raw fields lost: %+v", edge)
	}
	wantID := model.ComputeFileID(PathKey(target))
	if edge.Resolved != wantID || edge.Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("edge not re-resolved: %+v", edge)
	}
	if len(facts.Symbols) != 1 || facts.Symbols[0].ID != keep.ID {
		t.Fatalf("symbols lost during include-only replace: %+v", facts.Symbols)
	}
	if env.store.generation() <= genBefore {
		t.Fatal("generation did not increase after include re-resolution")
	}
}

func TestIncludeRemovedHeaderClearsResolved(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	ctx := context.Background()
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	mainID := model.ComputeFileID(PathKey(main))
	targetID := model.ComputeFileID(PathKey(target))
	facts := model.FileFacts{
		File: mainID, Path: main, Lang: model.LangC,
		Includes: []model.IncludeEdge{{
			File: mainID, Line: 1, Raw: `"target.h"`, RawNorm: "target.h",
			TailKey: "target.h", Form: model.IncludeQuoted,
		}},
	}
	mustResolve(t, env.ws, &facts)
	if facts.Includes[0].Resolved != targetID {
		t.Fatalf("setup resolution failed: %+v", facts.Includes[0])
	}
	env.store.putFacts(t, facts)
	env.store.putFacts(t, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})

	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	mustScan(t, env.ws)
	if got := env.pipeline.deletedIDs(); len(got) != 1 || got[0] != targetID {
		t.Fatalf("deletes = %v, want [%d]", got, targetID)
	}
	got, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Includes) != 1 {
		t.Fatalf("includes = %+v", got.Includes)
	}
	edge := got.Includes[0]
	if edge.Raw != `"target.h"` || edge.RawNorm != "target.h" || edge.TailKey != "target.h" {
		t.Fatalf("raw include not retained: %+v", edge)
	}
	if edge.Resolved != 0 || edge.Resolution != model.ResolutionUnresolved {
		t.Fatalf("edge not cleared: %+v", edge)
	}
}

// TestNoteIndexedFileReResolvesAfterAsyncTargetStore models an async pipeline
// whose store downgrades include edges whose target row is not present yet.
// The watcher's synchronous re-resolution runs before the new header is stored,
// so only the indexer's post-store hook (NoteIndexedFile) converges the edge.
func TestNoteIndexedFileReResolvesAfterAsyncTargetStore(t *testing.T) {
	root := t.TempDir()
	inc := filepath.Join(root, "inc")
	main := writeFile(t, filepath.Join(root, "src", "main.c"), "#include \"target.h\"\nint main;\n")
	cfg := testConfig(root)
	cfg.Roots[0].Includes = []string{inc}
	env := newTestEnv(t, cfg, false)
	env.store.downgradeTargets = true
	ctx := context.Background()
	mustScan(t, env.ws)
	env.pipeline.resetCounts()

	mainID := model.ComputeFileID(PathKey(main))
	env.store.putFacts(t, model.FileFacts{
		File: mainID, Path: main, Lang: model.LangC,
		Includes: []model.IncludeEdge{{
			File: mainID, Line: 1, Raw: `"target.h"`, RawNorm: "target.h",
			TailKey: "target.h", Form: model.IncludeQuoted,
		}},
	})

	target := writeFile(t, filepath.Join(inc, "target.h"), "int target;\n")
	targetID := model.ComputeFileID(PathKey(target))
	if err := env.ws.DidChangeWatchedFiles(ctx, []Event{{Path: target, Kind: EventCreate}}); err != nil {
		t.Fatal(err)
	}
	if err := env.ws.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	facts, err := env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 || facts.Includes[0].Resolved != 0 ||
		facts.Includes[0].Resolution != model.ResolutionUnresolved {
		t.Fatalf("edge before target store = %+v, want downgraded unresolved", facts.Includes)
	}

	// The async pipeline finishes storing the target and invokes the hook.
	env.store.putFacts(t, model.FileFacts{File: targetID, Path: target, Lang: model.LangC})
	env.ws.NoteIndexedFile(ctx, target)
	facts, err = env.store.FileFacts(ctx, mainID)
	if err != nil {
		t.Fatal(err)
	}
	if len(facts.Includes) != 1 {
		t.Fatalf("includes after hook = %+v", facts.Includes)
	}
	edge := facts.Includes[0]
	if edge.Resolved != targetID || edge.Resolution != model.ResolutionIncludeRoot {
		t.Fatalf("edge after hook = %+v, want resolved %d include-root", edge, targetID)
	}
	if edge.Raw != `"target.h"` || edge.RawNorm != "target.h" || edge.TailKey != "target.h" {
		t.Fatalf("raw include fields lost: %+v", edge)
	}
}
