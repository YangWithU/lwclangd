package storetest

import (
	"context"
	"errors"
	"reflect"
	"sort"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

func mustReplaceFiles(t *testing.T, store index.Store, files []model.FileFacts) {
	t.Helper()
	if err := store.ReplaceFiles(ctx(), files); err != nil {
		t.Fatalf("ReplaceFiles(%d files): %v", len(files), err)
	}
}

func mustSummary(t *testing.T, store index.Store, id model.FileID) index.FileSummary {
	t.Helper()
	sum, err := store.FileSummary(ctx(), id)
	if err != nil {
		t.Fatalf("FileSummary(%d): %v", id, err)
	}
	return sum
}

func summaryOf(t *testing.T, facts model.FileFacts) index.FileSummary {
	t.Helper()
	return index.FileSummary{
		File:           facts.File,
		Path:           facts.Path,
		Lang:           facts.Lang,
		Size:           facts.Size,
		MtimeNS:        facts.MtimeNS,
		ContentHash:    facts.ContentHash,
		FlagsHash:      facts.FlagsHash,
		ExtractVersion: facts.ExtractVersion,
		GrammarHash:    facts.GrammarHash,
		QueryHash:      facts.QueryHash,
	}
}

func occurrencesOf(t *testing.T, store index.Store, ns model.NameSpace, name string) []model.SymbolOccurrence {
	t.Helper()
	page, err := store.OccurrencesByName(ctx(), ns, name, 0, index.OccurrenceCursor{})
	if err != nil {
		t.Fatalf("OccurrencesByName(%v,%q): %v", ns, name, err)
	}
	return page.Items
}

func testReplaceFilesAtomicityAndGeneration(t *testing.T, opts Options) {
	store := openNew(t, opts)

	a := newFacts("src/a.c")
	fsA := makeFileScope(a.File)
	a.Scopes = append(a.Scopes, fsA)
	a.Symbols = append(a.Symbols, makeSymbol(a.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "fnA", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}))
	b := newFacts("src/b.c")
	fsB := makeFileScope(b.File)
	b.Scopes = append(b.Scopes, fsB)
	b.Symbols = append(b.Symbols, makeSymbol(b.File, fsB.ID, model.NameSpaceOrdinary, model.SymbolFunction, "fnB", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}))

	// One invalid entry rejects the whole batch before anything is written.
	badPath := newFacts("src/bad.c")
	badPath.Path = ""
	if err := store.ReplaceFiles(ctx(), []model.FileFacts{a, badPath, b}); !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("ReplaceFiles with empty path err = %v, want model.ErrInvalid", err)
	}
	mustGeneration(t, store, 0)
	for _, id := range []model.FileID{a.File, b.File} {
		if _, err := store.FileFacts(ctx(), id); !errors.Is(err, index.ErrNotFound) {
			t.Fatalf("FileFacts(%d) after rejected batch err = %v, want ErrNotFound", id, err)
		}
	}
	badID := newFacts("src/badid.c")
	badID.File = 0
	if err := store.ReplaceFiles(ctx(), []model.FileFacts{a, badID}); !errors.Is(err, model.ErrInvalid) {
		t.Fatalf("ReplaceFiles with zero id err = %v, want model.ErrInvalid", err)
	}
	mustGeneration(t, store, 0)
	if all, err := store.AllFiles(ctx()); err != nil || len(all) != 0 {
		t.Fatalf("AllFiles after rejected batches = (%v,%v), want empty", all, err)
	}

	// A valid batch bumps generation once, not once per file.
	mustReplaceFiles(t, store, []model.FileFacts{a, b})
	mustGeneration(t, store, 1)
	requireEqualFacts(t, mustFacts(t, store, a.File), a)
	requireEqualFacts(t, mustFacts(t, store, b.File), b)

	// Replacing both files in one batch also bumps generation once.
	a2 := newFacts("src/a.c")
	a2.Symbols = append(a2.Symbols, makeSymbol(a2.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "fnA2", "", 20, model.Type{Kind: model.TBuiltin, Name: "int"}))
	b2 := newFacts("src/b.c")
	b2.Symbols = append(b2.Symbols, makeSymbol(b2.File, fsB.ID, model.NameSpaceOrdinary, model.SymbolFunction, "fnB2", "", 20, model.Type{Kind: model.TBuiltin, Name: "int"}))
	mustReplaceFiles(t, store, []model.FileFacts{a2, b2})
	mustGeneration(t, store, 2)
	requireEqualFacts(t, mustFacts(t, store, a2.File), a2)
	requireEqualFacts(t, mustFacts(t, store, b2.File), b2)

	// An empty batch is a no-op and does not bump generation.
	mustReplaceFiles(t, store, nil)
	mustGeneration(t, store, 2)

	// A canceled batch leaves stored facts and generation unchanged.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	a3 := newFacts("src/a.c")
	if err := store.ReplaceFiles(canceled, []model.FileFacts{a3, b2}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ReplaceFiles err = %v, want context.Canceled", err)
	}
	mustGeneration(t, store, 2)
	requireEqualFacts(t, mustFacts(t, store, a2.File), a2)

	// A path conflict within a batch replaces the old file id at that path.
	moved := newFacts("src/a.c")
	moved.File = model.FileID(777777)
	mustReplaceFiles(t, store, []model.FileFacts{moved, b2})
	mustGeneration(t, store, 3)
	if _, err := store.FileFacts(ctx(), a2.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("old file id after path conflict err = %v, want ErrNotFound", err)
	}
	requireEqualFacts(t, mustFacts(t, store, moved.File), moved)
	if id, ok, err := store.FileByPath(ctx(), "src/a.c"); err != nil || !ok || id != moved.File {
		t.Fatalf("FileByPath(src/a.c) = (%d,%v,%v), want (%d,true,nil)", id, ok, err, moved.File)
	}
}

func testCandidateNameCleanup(t *testing.T, opts Options) {
	store := openNew(t, opts)
	occ := func(fid model.FileID, name string, start uint32) model.SymbolOccurrence {
		return model.SymbolOccurrence{
			File:  fid,
			Span:  model.Span{Start: start, End: start + uint32(len(name))},
			Name:  name,
			Kind:  model.OccurrenceIdent,
			NS:    model.NameSpaceOrdinary,
			Guard: model.NoGuard,
		}
	}
	fileA := newFacts("src/a.c")
	fsA := makeFileScope(fileA.File)
	fileA.Scopes = append(fileA.Scopes, fsA)
	fileA.Symbols = append(fileA.Symbols,
		makeSymbol(fileA.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "shared", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
		makeSymbol(fileA.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "orphan_sym", "", 30, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	fileA.Occurrences = append(fileA.Occurrences,
		occ(fileA.File, "shared", 50),
		occ(fileA.File, "orphan_occ", 70),
	)
	fileB := newFacts("src/b.c")
	fsB := makeFileScope(fileB.File)
	fileB.Scopes = append(fileB.Scopes, fsB)
	fileB.Symbols = append(fileB.Symbols,
		makeSymbol(fileB.File, fsB.ID, model.NameSpaceOrdinary, model.SymbolFunction, "shared", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	fileB.Occurrences = append(fileB.Occurrences, occ(fileB.File, "shared", 30))
	mustReplace(t, store, fileA)
	mustReplace(t, store, fileB)

	// Replace A removing shared and orphan names: shared is still referenced
	// by B, while A's orphan names are cleaned.
	fileA2 := newFacts("src/a.c")
	fileA2.Symbols = append(fileA2.Symbols,
		makeSymbol(fileA2.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "fresh", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	mustReplace(t, store, fileA2)
	sharedSyms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared")
	if err != nil || len(sharedSyms) != 1 || sharedSyms[0].File != fileB.File {
		t.Fatalf("shared symbols after replacing A = (%#v,%v), want B's symbol", sharedSyms, err)
	}
	sharedOccs := occurrencesOf(t, store, model.NameSpaceOrdinary, "shared")
	if len(sharedOccs) != 1 || sharedOccs[0].File != fileB.File {
		t.Fatalf("shared occurrences after replacing A = %#v, want B's occurrence", sharedOccs)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "orphan_sym"); err != nil || len(syms) != 0 {
		t.Fatalf("orphan symbol after replacing A = (%#v,%v), want empty", syms, err)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "orphan_occ"); len(occs) != 0 {
		t.Fatalf("orphan occurrence after replacing A = %#v, want empty", occs)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "fresh"); err != nil || len(syms) != 1 {
		t.Fatalf("fresh symbol after replacing A = (%#v,%v), want 1", syms, err)
	}

	// Deleting A cleans its own names without touching B's shared names.
	mustDelete(t, store, fileA2.File)
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "fresh"); err != nil || len(syms) != 0 {
		t.Fatalf("fresh symbol after deleting A = (%#v,%v), want empty", syms, err)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared"); err != nil || len(syms) != 1 {
		t.Fatalf("shared symbol after deleting A = (%#v,%v), want B's symbol", syms, err)
	}

	// Replacing B without the shared name cleans it for symbols and occurrences.
	fileB2 := newFacts("src/b.c")
	fileB2.Symbols = append(fileB2.Symbols,
		makeSymbol(fileB2.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "replacement", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	mustReplace(t, store, fileB2)
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared"); err != nil || len(syms) != 0 {
		t.Fatalf("shared symbol after replacing B = (%#v,%v), want empty", syms, err)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "shared"); len(occs) != 0 {
		t.Fatalf("shared occurrence after replacing B = %#v, want empty", occs)
	}

	// DeleteFile cleans occurrence-only names as well.
	fileC := newFacts("src/c.c")
	fileC.Occurrences = append(fileC.Occurrences, occ(fileC.File, "only_occ", 10))
	mustReplace(t, store, fileC)
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "only_occ"); len(occs) != 1 {
		t.Fatalf("only_occ before delete = %#v, want 1", occs)
	}
	mustDelete(t, store, fileC.File)
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "only_occ"); len(occs) != 0 {
		t.Fatalf("only_occ after delete = %#v, want empty", occs)
	}
}

func injectedMacros(fileID model.FileID) []model.Macro {
	hse := int64(8000000)
	return []model.Macro{
		{
			File:     fileID,
			Name:     "__IO",
			Body:     "volatile",
			Class:    model.MacroQualifier,
			Mods:     []string{"volatile"},
			Guard:    model.NoGuard,
			Injected: true,
		},
		{
			File:     fileID,
			Name:     "HSE_VALUE",
			Body:     "8000000",
			Class:    model.MacroConstant,
			Guard:    model.NoGuard,
			Value:    &hse,
			Alias:    "",
			Injected: true,
		},
	}
}

func withInjected(facts model.FileFacts, injected []model.Macro) []model.Macro {
	out := make([]model.Macro, len(injected))
	copy(out, injected)
	for i := range out {
		out[i].File = facts.File
	}
	return out
}

func testInjectedMacroSetRoundTrip(t *testing.T, opts Options) {
	store := openNew(t, opts)

	fileA := newFacts("src/a.c")
	fileA.Macros = append(fileA.Macros,
		model.Macro{
			File:     fileA.File,
			Name:     "AT_START",
			Body:     "1",
			BodySpan: model.Span{Start: 0, End: 1},
			Class:    model.MacroConstant,
			Guard:    model.NoGuard,
			Span:     model.Span{Start: 0, End: 4},
		},
		model.Macro{
			File:     fileA.File,
			Name:     "LATER",
			Body:     "2",
			BodySpan: model.Span{Start: 100, End: 101},
			Class:    model.MacroConstant,
			Guard:    model.NoGuard,
			Span:     model.Span{Start: 95, End: 110},
		},
	)
	fileA.Macros = append(fileA.Macros, withInjected(fileA, injectedMacros(fileA.File))...)
	fileB := newFacts("src/b.c")
	fileB.Macros = append(fileB.Macros, model.Macro{
		File:     fileB.File,
		Name:     "B_OWN",
		Body:     "3",
		BodySpan: model.Span{Start: 50, End: 51},
		Class:    model.MacroConstant,
		Guard:    model.NoGuard,
		Span:     model.Span{Start: 45, End: 60},
	})
	fileB.Macros = append(fileB.Macros, withInjected(fileB, injectedMacros(fileB.File))...)

	mustReplace(t, store, fileA)
	mustReplace(t, store, fileB)

	gotA := mustFacts(t, store, fileA.File)
	wantNamesA := []string{"AT_START", "__IO", "HSE_VALUE", "LATER"}
	if gotNames := macroNames(gotA.Macros); !reflect.DeepEqual(gotNames, wantNamesA) {
		t.Fatalf("A macro order = %v, want %v", gotNames, wantNamesA)
	}
	for _, m := range gotA.Macros {
		if m.File != fileA.File {
			t.Fatalf("A macro %q File = %d, want %d", m.Name, m.File, fileA.File)
		}
	}
	ioMacro := gotA.Macros[1]
	if !ioMacro.Injected || ioMacro.Guard != model.NoGuard || ioMacro.Span != (model.Span{}) || ioMacro.BodySpan != (model.Span{}) {
		t.Fatalf("A injected __IO fields = %+v", ioMacro)
	}
	if !reflect.DeepEqual(ioMacro.Mods, []string{"volatile"}) {
		t.Fatalf("A injected __IO mods = %v", ioMacro.Mods)
	}
	hseMacro := gotA.Macros[2]
	if !hseMacro.Injected || hseMacro.Value == nil || *hseMacro.Value != 8000000 {
		t.Fatalf("A injected HSE_VALUE = %+v", hseMacro)
	}
	if gotA.Macros[0].Injected || gotA.Macros[3].Injected {
		t.Fatalf("file macros marked injected: %+v", gotA.Macros)
	}
	if gotA.Macros[0].Span.Start != 0 || gotA.Macros[3].Span.Start != 95 {
		t.Fatalf("file macro spans changed: %+v", gotA.Macros)
	}

	gotB := mustFacts(t, store, fileB.File)
	wantNamesB := []string{"__IO", "HSE_VALUE", "B_OWN"}
	if gotNames := macroNames(gotB.Macros); !reflect.DeepEqual(gotNames, wantNamesB) {
		t.Fatalf("B macro order = %v, want %v", gotNames, wantNamesB)
	}
	for _, m := range gotB.Macros {
		if m.File != fileB.File {
			t.Fatalf("B macro %q File = %d, want %d", m.Name, m.File, fileB.File)
		}
	}
	if !gotB.Macros[0].Injected || gotB.Macros[2].Injected {
		t.Fatalf("B macro injected flags = %+v", gotB.Macros)
	}

	// Changing A's injected set leaves B on the old set.
	changed := injectedMacros(fileA.File)
	changedValue := int64(16000000)
	changed[1].Body = "16000000"
	changed[1].Value = &changedValue
	fileA2 := newFacts("src/a.c")
	fileA2.Macros = append(fileA2.Macros, withInjected(fileA2, changed)...)
	mustReplace(t, store, fileA2)
	gotA2 := mustFacts(t, store, fileA2.File)
	if len(gotA2.Macros) != 2 || gotA2.Macros[1].Body != "16000000" {
		t.Fatalf("A changed injected macros = %+v", gotA2.Macros)
	}
	gotB = mustFacts(t, store, fileB.File)
	if len(gotB.Macros) != 3 || gotB.Macros[1].Body != "8000000" {
		t.Fatalf("B injected macros changed unexpectedly: %+v", gotB.Macros)
	}

	// Replacing A with no macros clears its macro set reference.
	emptyA := newFacts("src/a.c")
	mustReplace(t, store, emptyA)
	if got := mustFacts(t, store, emptyA.File); len(got.Macros) != 0 {
		t.Fatalf("A macros after clearing = %+v", got.Macros)
	}
	requireEqualFacts(t, mustFacts(t, store, fileB.File), gotB)
}

func macroNames(macros []model.Macro) []string {
	out := make([]string, 0, len(macros))
	for _, m := range macros {
		out = append(out, m.Name)
	}
	return out
}

func testFileSummariesAndFileSummary(t *testing.T, opts Options) {
	store := openNew(t, opts)
	a := newFacts("src/a.c")
	a.Lang = model.LangCPP
	a.Size = 1234
	a.MtimeNS = 1700000000123456789
	a.ExtractVersion = "extract-a"
	a.GrammarHash = "grammar-a"
	a.QueryHash = "query-a"
	b := newFacts("src/b.c")
	b.Lang = model.LangC
	b.Size = 99
	b.MtimeNS = 42
	b.ExtractVersion = "extract-b"
	b.GrammarHash = "grammar-b"
	b.QueryHash = "query-b"
	mustReplaceFiles(t, store, []model.FileFacts{b, a})

	sums, err := store.FileSummaries(ctx())
	if err != nil {
		t.Fatalf("FileSummaries: %v", err)
	}
	want := []index.FileSummary{summaryOf(t, a), summaryOf(t, b)}
	if !reflect.DeepEqual(sums, want) {
		t.Fatalf("FileSummaries mismatch\n got: %#v\nwant: %#v", sums, want)
	}
	if got := mustSummary(t, store, a.File); !reflect.DeepEqual(got, want[0]) {
		t.Fatalf("FileSummary(a) = %#v, want %#v", got, want[0])
	}
	if _, err := store.FileSummary(ctx(), model.FileID(424242)); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileSummary missing err = %v, want index.ErrNotFound", err)
	}

	a2 := newFacts("src/a.c")
	a2.Lang = model.LangC
	a2.Size = 4321
	a2.MtimeNS = 999
	a2.ContentHash = hash32("content:a2")
	a2.FlagsHash = hash32("flags:a2")
	a2.ExtractVersion = "extract-a2"
	a2.GrammarHash = "grammar-a2"
	a2.QueryHash = "query-a2"
	mustReplace(t, store, a2)
	sums, err = store.FileSummaries(ctx())
	if err != nil {
		t.Fatalf("FileSummaries after replace: %v", err)
	}
	want = []index.FileSummary{summaryOf(t, a2), summaryOf(t, b)}
	if !reflect.DeepEqual(sums, want) {
		t.Fatalf("FileSummaries after replace mismatch\n got: %#v\nwant: %#v", sums, want)
	}

	mustDelete(t, store, a2.File)
	sums, err = store.FileSummaries(ctx())
	if err != nil {
		t.Fatalf("FileSummaries after delete: %v", err)
	}
	if !reflect.DeepEqual(sums, []index.FileSummary{summaryOf(t, b)}) {
		t.Fatalf("FileSummaries after delete = %#v", sums)
	}
	if _, err := store.FileSummary(ctx(), a2.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileSummary deleted err = %v, want index.ErrNotFound", err)
	}
}

func testFileIncludesAndReplaceIncludes(t *testing.T, opts Options) {
	store := openNew(t, opts)
	target := newFacts("inc/target.h")
	source := newFacts("src/source.c")
	fs := makeFileScope(source.File)
	source.Scopes = append(source.Scopes, fs)
	source.Symbols = append(source.Symbols,
		makeSymbol(source.File, fs.ID, model.NameSpaceOrdinary, model.SymbolFunction, "main", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	source.Macros = append(source.Macros, model.Macro{
		File:     source.File,
		Name:     "KEEP",
		Body:     "1",
		BodySpan: model.Span{Start: 20, End: 21},
		Class:    model.MacroConstant,
		Guard:    model.NoGuard,
		Span:     model.Span{Start: 15, End: 30},
	})
	source.Includes = append(source.Includes,
		makeInclude(source.File, target.File, 1, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		makeInclude(source.File, 0, 2, `<missing.h>`, "missing.h", "missing.h", true, model.ResolutionUnresolved),
	)
	other := newFacts("src/other.c")
	other.Includes = append(other.Includes,
		makeInclude(other.File, target.File, 1, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
	)
	mustReplace(t, store, target)
	mustReplace(t, store, source)
	mustReplace(t, store, other)

	gotInc, err := store.FileIncludes(ctx(), source.File)
	if err != nil {
		t.Fatalf("FileIncludes: %v", err)
	}
	if !reflect.DeepEqual(gotInc, normalizeFacts(source).Includes) {
		t.Fatalf("FileIncludes = %#v, want %#v", gotInc, normalizeFacts(source).Includes)
	}
	emptyInc, err := store.FileIncludes(ctx(), target.File)
	if err != nil || emptyInc == nil || len(emptyInc) != 0 {
		t.Fatalf("FileIncludes(no includes) = (%#v,%v), want non-nil empty", emptyInc, err)
	}
	if _, err := store.FileIncludes(ctx(), model.FileID(424242)); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileIncludes missing err = %v, want index.ErrNotFound", err)
	}

	before := mustFacts(t, store, source.File)
	genBefore, err := store.Generation(ctx())
	if err != nil {
		t.Fatalf("Generation: %v", err)
	}
	newIncludes := []model.IncludeEdge{
		makeInclude(source.File, target.File, 5, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		makeInclude(source.File, model.FileID(999999), 1, `"gone.h"`, "gone.h", "gone.h", false, model.ResolutionExact),
	}
	if err := store.ReplaceIncludes(ctx(), source.File, newIncludes); err != nil {
		t.Fatalf("ReplaceIncludes: %v", err)
	}
	genAfter, err := store.Generation(ctx())
	if err != nil || genAfter != genBefore+1 {
		t.Fatalf("Generation after ReplaceIncludes = (%d,%v), want %d", genAfter, err, genBefore+1)
	}
	gotInc, err = store.FileIncludes(ctx(), source.File)
	if err != nil {
		t.Fatalf("FileIncludes after replace: %v", err)
	}
	if len(gotInc) != 2 {
		t.Fatalf("FileIncludes after replace = %#v, want 2", gotInc)
	}
	if gotInc[0].Line != 1 || gotInc[0].Resolved != 0 || gotInc[0].Resolution != model.ResolutionUnresolved {
		t.Fatalf("downgraded edge = %+v, want unresolved at line 1", gotInc[0])
	}
	if gotInc[1].Line != 5 || gotInc[1].Resolved != target.File || gotInc[1].Resolution != model.ResolutionExact {
		t.Fatalf("resolved edge = %+v, want target exact at line 5", gotInc[1])
	}
	for _, edge := range gotInc {
		if edge.File != source.File {
			t.Fatalf("edge File = %d, want %d", edge.File, source.File)
		}
	}
	after := mustFacts(t, store, source.File)
	if !reflect.DeepEqual(after.Symbols, before.Symbols) || !reflect.DeepEqual(after.Scopes, before.Scopes) ||
		!reflect.DeepEqual(after.Macros, before.Macros) || !reflect.DeepEqual(after.Guards, before.Guards) {
		t.Fatalf("ReplaceIncludes touched non-include facts:\nbefore: %#v\nafter: %#v", before, after)
	}
	if !reflect.DeepEqual(after.Includes, gotInc) {
		t.Fatalf("FileFacts.Includes = %#v, want %#v", after.Includes, gotInc)
	}
	otherInc, err := store.FileIncludes(ctx(), other.File)
	if err != nil || len(otherInc) != 1 || otherInc[0].Resolved != target.File {
		t.Fatalf("other file includes changed: (%#v,%v)", otherInc, err)
	}

	// Empty replacement clears all include rows.
	if err := store.ReplaceIncludes(ctx(), source.File, nil); err != nil {
		t.Fatalf("ReplaceIncludes empty: %v", err)
	}
	gotInc, err = store.FileIncludes(ctx(), source.File)
	if err != nil || gotInc == nil || len(gotInc) != 0 {
		t.Fatalf("FileIncludes after clear = (%#v,%v), want non-nil empty", gotInc, err)
	}

	// Missing file and canceled context errors.
	if err := store.ReplaceIncludes(ctx(), model.FileID(424242), nil); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("ReplaceIncludes missing err = %v, want index.ErrNotFound", err)
	}
	genBefore, _ = store.Generation(ctx())
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.ReplaceIncludes(canceled, source.File, newIncludes); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ReplaceIncludes err = %v, want context.Canceled", err)
	}
	mustGeneration(t, store, genBefore)
}

func testUpdateFileStat(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := richFacts("src/stat.c")
	mustReplace(t, store, facts)
	mustGeneration(t, store, 1)

	if err := store.UpdateFileStat(ctx(), facts.File, 5555, 7777777777); err != nil {
		t.Fatalf("UpdateFileStat: %v", err)
	}
	mustGeneration(t, store, 1)
	got := mustFacts(t, store, facts.File)
	if got.Size != 5555 || got.MtimeNS != 7777777777 {
		t.Fatalf("FileFacts stat = (%d,%d), want (5555,7777777777)", got.Size, got.MtimeNS)
	}
	want := normalizeFacts(facts)
	want.Size = 5555
	want.MtimeNS = 7777777777
	requireEqualFacts(t, got, want)
	sum := mustSummary(t, store, facts.File)
	if sum.Size != 5555 || sum.MtimeNS != 7777777777 {
		t.Fatalf("FileSummary stat = (%d,%d), want (5555,7777777777)", sum.Size, sum.MtimeNS)
	}

	if err := store.UpdateFileStat(ctx(), model.FileID(424242), 1, 2); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("UpdateFileStat missing err = %v, want index.ErrNotFound", err)
	}
	mustGeneration(t, store, 1)
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.UpdateFileStat(canceled, facts.File, 1, 2); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled UpdateFileStat err = %v, want context.Canceled", err)
	}
	if got := mustFacts(t, store, facts.File); got.Size != 5555 || got.MtimeNS != 7777777777 {
		t.Fatalf("stat changed after canceled UpdateFileStat: (%d,%d)", got.Size, got.MtimeNS)
	}

	mustDelete(t, store, facts.File)
	if err := store.UpdateFileStat(ctx(), facts.File, 1, 2); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("UpdateFileStat deleted err = %v, want index.ErrNotFound", err)
	}
}

func testReplaceFilesSharedNames(t *testing.T, opts Options) {
	store := openNew(t, opts)
	existing := newFacts("src/existing.c")
	fsExisting := makeFileScope(existing.File)
	existing.Scopes = append(existing.Scopes, fsExisting)
	existing.Symbols = append(existing.Symbols,
		makeSymbol(existing.File, fsExisting.ID, model.NameSpaceOrdinary, model.SymbolFunction, "shared", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	mustReplace(t, store, existing)

	occ := func(fid model.FileID, name string, start uint32) model.SymbolOccurrence {
		return model.SymbolOccurrence{
			File: fid, Span: model.Span{Start: start, End: start + uint32(len(name))},
			Name: name, Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard,
		}
	}
	a := newFacts("src/a.c")
	fsA := makeFileScope(a.File)
	a.Scopes = append(a.Scopes, fsA)
	a.Symbols = append(a.Symbols,
		makeSymbol(a.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "shared", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
		makeSymbol(a.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "only_a", "", 30, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	a.Occurrences = append(a.Occurrences, occ(a.File, "shared", 50), occ(a.File, "only_occ_a", 70))
	b := newFacts("src/b.c")
	fsB := makeFileScope(b.File)
	b.Scopes = append(b.Scopes, fsB)
	b.Symbols = append(b.Symbols,
		makeSymbol(b.File, fsB.ID, model.NameSpaceOrdinary, model.SymbolFunction, "shared", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
		makeSymbol(b.File, fsB.ID, model.NameSpaceOrdinary, model.SymbolFunction, "only_b", "", 30, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	b.Occurrences = append(b.Occurrences, occ(b.File, "shared", 50), occ(b.File, "only_occ_b", 70))
	mustReplaceFiles(t, store, []model.FileFacts{a, b})

	sharedSyms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared")
	if err != nil || len(sharedSyms) != 3 {
		t.Fatalf("SymbolsByName(shared) = (%d,%v), want 3", len(sharedSyms), err)
	}
	sharedOccs := occurrencesOf(t, store, model.NameSpaceOrdinary, "shared")
	if len(sharedOccs) != 2 {
		t.Fatalf("OccurrencesByName(shared) = %d, want 2", len(sharedOccs))
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "only_a"); err != nil || len(syms) != 1 {
		t.Fatalf("SymbolsByName(only_a) = (%v,%v), want 1", syms, err)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "only_b"); err != nil || len(syms) != 1 {
		t.Fatalf("SymbolsByName(only_b) = (%v,%v), want 1", syms, err)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "only_occ_a"); len(occs) != 1 {
		t.Fatalf("OccurrencesByName(only_occ_a) = %#v, want 1", occs)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "only_occ_b"); len(occs) != 1 {
		t.Fatalf("OccurrencesByName(only_occ_b) = %#v, want 1", occs)
	}

	// Replacing the batch files clears their names while the pre-existing
	// file keeps the shared name alive.
	mustReplaceFiles(t, store, []model.FileFacts{newFacts("src/a.c"), newFacts("src/b.c")})
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "only_a"); err != nil || len(syms) != 0 {
		t.Fatalf("only_a after clear = (%v,%v), want empty", syms, err)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "only_occ_b"); len(occs) != 0 {
		t.Fatalf("only_occ_b after clear = %#v, want empty", occs)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared"); err != nil || len(syms) != 1 {
		t.Fatalf("shared after clear = (%v,%v), want 1", syms, err)
	}
	if occs := occurrencesOf(t, store, model.NameSpaceOrdinary, "shared"); len(occs) != 0 {
		t.Fatalf("shared occurrences after clear = %#v, want empty", occs)
	}
}

func testUnresolvedIncludeFileIDsAndReplaceIncludesMany(t *testing.T, opts Options) {
	store := openNew(t, opts)

	target := newFacts("inc/target.h")
	sourceA := newFacts("src/a.c")
	fsA := makeFileScope(sourceA.File)
	sourceA.Scopes = append(sourceA.Scopes, fsA)
	sourceA.Symbols = append(sourceA.Symbols,
		makeSymbol(sourceA.File, fsA.ID, model.NameSpaceOrdinary, model.SymbolFunction, "main", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}),
	)
	sourceA.Includes = append(sourceA.Includes,
		makeInclude(sourceA.File, target.File, 1, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		makeInclude(sourceA.File, 0, 2, `<missing.h>`, "missing.h", "missing.h", true, model.ResolutionUnresolved),
	)
	sourceB := newFacts("src/b.c")
	sourceB.Includes = append(sourceB.Includes,
		makeInclude(sourceB.File, target.File, 1, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
	)
	sourceC := newFacts("src/c.c")
	sourceC.Includes = append(sourceC.Includes,
		makeInclude(sourceC.File, 0, 1, `"other.h"`, "other.h", "other.h", false, model.ResolutionUnresolved),
	)
	mustReplaceFiles(t, store, []model.FileFacts{target, sourceA, sourceB, sourceC})
	mustGeneration(t, store, 1)

	ids, err := store.UnresolvedIncludeFileIDs(ctx())
	if err != nil {
		t.Fatalf("UnresolvedIncludeFileIDs: %v", err)
	}
	wantIDs := []model.FileID{sourceA.File, sourceC.File}
	sort.Slice(wantIDs, func(i, j int) bool { return wantIDs[i] < wantIDs[j] })
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("UnresolvedIncludeFileIDs = %v, want %v", ids, wantIDs)
	}

	// Empty batch is a no-op.
	if err := store.ReplaceIncludesMany(ctx(), []index.IncludeUpdate{}); err != nil {
		t.Fatalf("ReplaceIncludesMany(empty): %v", err)
	}
	mustGeneration(t, store, 1)

	missingID := model.FileID(424242)
	newA := []model.IncludeEdge{
		makeInclude(sourceA.File, target.File, 5, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		makeInclude(sourceA.File, model.FileID(999999), 6, `"gone.h"`, "gone.h", "gone.h", false, model.ResolutionExact),
	}
	beforeA := mustFacts(t, store, sourceA.File)
	err = store.ReplaceIncludesMany(ctx(), []index.IncludeUpdate{
		{File: sourceA.File, Includes: newA},
		{File: sourceB.File, Includes: nil},
		{File: missingID, Includes: []model.IncludeEdge{
			makeInclude(missingID, target.File, 1, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		}},
	})
	if err != nil {
		t.Fatalf("ReplaceIncludesMany: %v", err)
	}
	mustGeneration(t, store, 2)

	gotA := mustFacts(t, store, sourceA.File)
	if len(gotA.Includes) != 2 {
		t.Fatalf("A includes = %#v, want 2", gotA.Includes)
	}
	if gotA.Includes[0].Line != 5 || gotA.Includes[0].Resolved != target.File || gotA.Includes[0].Resolution != model.ResolutionExact {
		t.Fatalf("A resolved edge = %+v", gotA.Includes[0])
	}
	if gotA.Includes[1].Line != 6 || gotA.Includes[1].Resolved != 0 || gotA.Includes[1].Resolution != model.ResolutionUnresolved {
		t.Fatalf("A downgraded edge = %+v, want unresolved with no target", gotA.Includes[1])
	}
	if !reflect.DeepEqual(gotA.Symbols, beforeA.Symbols) || !reflect.DeepEqual(gotA.Scopes, beforeA.Scopes) {
		t.Fatalf("ReplaceIncludesMany touched non-include facts: before %#v after %#v", beforeA, gotA)
	}
	gotB, err := store.FileIncludes(ctx(), sourceB.File)
	if err != nil || len(gotB) != 0 {
		t.Fatalf("B includes after clear = (%#v,%v), want empty", gotB, err)
	}
	if _, err := store.FileFacts(ctx(), missingID); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("missing file appeared after ReplaceIncludesMany: %v", err)
	}

	ids, err = store.UnresolvedIncludeFileIDs(ctx())
	if err != nil {
		t.Fatalf("UnresolvedIncludeFileIDs after batch: %v", err)
	}
	wantIDs = []model.FileID{sourceA.File, sourceC.File}
	sort.Slice(wantIDs, func(i, j int) bool { return wantIDs[i] < wantIDs[j] })
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("UnresolvedIncludeFileIDs after batch = %v, want %v", ids, wantIDs)
	}

	// A batch where every file is missing does not bump generation.
	err = store.ReplaceIncludesMany(ctx(), []index.IncludeUpdate{
		{File: missingID, Includes: newA},
		{File: model.FileID(515151), Includes: nil},
	})
	if err != nil {
		t.Fatalf("ReplaceIncludesMany(all skipped): %v", err)
	}
	mustGeneration(t, store, 2)

	// Canceled context leaves includes and generation unchanged.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.ReplaceIncludesMany(canceled, []index.IncludeUpdate{{File: sourceA.File, Includes: nil}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled ReplaceIncludesMany err = %v, want context.Canceled", err)
	}
	mustGeneration(t, store, 2)
	if got, err := store.FileIncludes(ctx(), sourceA.File); err != nil || len(got) != 2 {
		t.Fatalf("A includes after cancel = (%#v,%v), want 2", got, err)
	}

	// Deleting the resolved target makes its edge unresolved and puts the
	// affected files back in UnresolvedIncludeFileIDs.
	mustDelete(t, store, target.File)
	ids, err = store.UnresolvedIncludeFileIDs(ctx())
	if err != nil {
		t.Fatalf("UnresolvedIncludeFileIDs after delete: %v", err)
	}
	wantIDs = []model.FileID{sourceA.File, sourceC.File}
	sort.Slice(wantIDs, func(i, j int) bool { return wantIDs[i] < wantIDs[j] })
	if !reflect.DeepEqual(ids, wantIDs) {
		t.Fatalf("UnresolvedIncludeFileIDs after delete = %v, want %v", ids, wantIDs)
	}
}
