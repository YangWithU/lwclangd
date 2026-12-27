package storetest

import (
	"context"
	"errors"
	"os"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// Options supplies store constructors to the contract suite.
type Options struct {
	// New returns a freshly opened empty store with isolated backing storage.
	New func(t *testing.T) index.Store
	// Reopen closes prev (if still open) and opens a new store on the same
	// backing storage. When nil, reopen-specific subtests are skipped.
	Reopen func(t *testing.T, prev index.Store) index.Store
}

// Deep reports whether LWCLANGD_TEST_DEEP is enabled. Parsing is strict: any
// value that is not a valid boolean fails the test.
func Deep(t *testing.T) bool {
	t.Helper()
	raw, ok := os.LookupEnv("LWCLANGD_TEST_DEEP")
	if !ok || raw == "" {
		return false
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		t.Fatalf("LWCLANGD_TEST_DEEP=%q is not a valid boolean: %v", raw, err)
	}
	return v
}

// Run executes the index.Store contract suite.
func Run(t *testing.T, opts Options) {
	t.Helper()
	if opts.New == nil {
		t.Fatal("storetest: Options.New is required")
	}
	t.Run("EmptyDatabaseAndClose", func(t *testing.T) { testEmptyAndClose(t, opts) })
	t.Run("ReplaceRoundTrip", func(t *testing.T) { testReplaceRoundTrip(t, opts) })
	t.Run("ReplaceFilesAtomicityAndGeneration", func(t *testing.T) { testReplaceFilesAtomicityAndGeneration(t, opts) })
	t.Run("ReplaceFilesSharedNames", func(t *testing.T) { testReplaceFilesSharedNames(t, opts) })
	t.Run("ReplaceIdempotentAndClear", func(t *testing.T) { testReplaceIdempotentAndClear(t, opts) })
	t.Run("DeleteCascadeAndRawRetention", func(t *testing.T) { testDeleteCascadeAndRawRetention(t, opts) })
	t.Run("CandidateNameCleanup", func(t *testing.T) { testCandidateNameCleanup(t, opts) })
	t.Run("InjectedMacroSetRoundTrip", func(t *testing.T) { testInjectedMacroSetRoundTrip(t, opts) })
	t.Run("FileSummariesAndFileSummary", func(t *testing.T) { testFileSummariesAndFileSummary(t, opts) })
	t.Run("FileIncludesAndReplaceIncludes", func(t *testing.T) { testFileIncludesAndReplaceIncludes(t, opts) })
	t.Run("UnresolvedIncludeFileIDsAndReplaceIncludesMany", func(t *testing.T) { testUnresolvedIncludeFileIDsAndReplaceIncludesMany(t, opts) })
	t.Run("UpdateFileStat", func(t *testing.T) { testUpdateFileStat(t, opts) })
	t.Run("CaseSensitivityAndNamespaces", func(t *testing.T) { testCaseSensitivityAndNamespaces(t, opts) })
	t.Run("TypeRoundTrip", func(t *testing.T) { testTypeRoundTrip(t, opts) })
	t.Run("ScopesFileLevelOnly", func(t *testing.T) { testScopesFileLevelOnly(t, opts) })
	t.Run("DeterministicSorting", func(t *testing.T) { testDeterministicSorting(t, opts) })
	t.Run("FileFactsIndependentSlices", func(t *testing.T) { testFileFactsIndependentSlices(t, opts) })
	t.Run("CanceledContextAtomicity", func(t *testing.T) { testCanceledContextAtomicity(t, opts) })
	t.Run("CloseAndReopen", func(t *testing.T) { testCloseAndReopen(t, opts) })
	t.Run("RandomSequenceModel", func(t *testing.T) { testRandomSequenceModel(t, opts) })
	t.Run("OccurrencesByNameRoundTrip", func(t *testing.T) { testOccurrencesByNameRoundTrip(t, opts) })
	t.Run("OccurrencesByNamePagination", func(t *testing.T) { testOccurrencesByNamePagination(t, opts) })
	t.Run("OccurrencesByNameCursorResume", func(t *testing.T) { testOccurrencesByNameCursorResume(t, opts) })
	t.Run("OccurrencesByNameCaseSensitivityAndNS", func(t *testing.T) { testOccurrencesByNameCaseSensitivityAndNS(t, opts) })
	t.Run("OccurrencesDeleteCascadeLookup", func(t *testing.T) { testOccurrencesDeleteCascadeLookup(t, opts) })
	t.Run("NamesGCKeepOccurrences", func(t *testing.T) { testNamesGCKeepOccurrences(t, opts) })
	t.Run("RebuildMigrationOccurrencesByName", func(t *testing.T) { testRebuildMigrationOccurrencesByName(t, opts) })
	t.Run("OccurrencesByNameRandomSequence", func(t *testing.T) { testOccurrencesByNameRandomSequence(t, opts) })
	t.Run("OccurrencesByNameClosed", func(t *testing.T) { testOccurrencesByNameClosed(t, opts) })
}

func openNew(t *testing.T, opts Options) index.Store {
	t.Helper()
	store := opts.New(t)
	if store == nil {
		t.Fatal("storetest: Options.New returned nil")
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func reopenStore(t *testing.T, opts Options, prev index.Store) index.Store {
	t.Helper()
	if opts.Reopen == nil {
		t.Skip("storetest: Reopen not provided")
	}
	store := opts.Reopen(t, prev)
	if store == nil {
		t.Fatal("storetest: Options.Reopen returned nil")
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func ctx() context.Context { return context.Background() }

func mustReplace(t *testing.T, store index.Store, facts model.FileFacts) {
	t.Helper()
	if err := store.ReplaceFile(ctx(), facts); err != nil {
		t.Fatalf("ReplaceFile(%s): %v", facts.Path, err)
	}
}

func mustDelete(t *testing.T, store index.Store, id model.FileID) {
	t.Helper()
	if err := store.DeleteFile(ctx(), id); err != nil {
		t.Fatalf("DeleteFile(%d): %v", id, err)
	}
}

func mustGeneration(t *testing.T, store index.Store, want uint64) {
	t.Helper()
	got, err := store.Generation(ctx())
	if err != nil {
		t.Fatalf("Generation: %v", err)
	}
	if got != want {
		t.Fatalf("Generation = %d, want %d", got, want)
	}
}

func mustFacts(t *testing.T, store index.Store, id model.FileID) model.FileFacts {
	t.Helper()
	got, err := store.FileFacts(ctx(), id)
	if err != nil {
		t.Fatalf("FileFacts(%d): %v", id, err)
	}
	return got
}

func requireEqualFacts(t *testing.T, got, want model.FileFacts) {
	t.Helper()
	if !reflect.DeepEqual(normalizeFacts(got), normalizeFacts(want)) {
		t.Fatalf("FileFacts mismatch\n got: %#v\nwant: %#v", normalizeFacts(got), normalizeFacts(want))
	}
}

func testEmptyAndClose(t *testing.T, opts Options) {
	store := openNew(t, opts)
	if _, err := store.FileFacts(ctx(), model.FileID(1)); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileFacts missing error = %v, want index.ErrNotFound", err)
	}
	if got, err := store.FileSummaries(ctx()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("FileSummaries = (%v,%v), want non-nil empty", got, err)
	}
	if _, err := store.FileSummary(ctx(), model.FileID(1)); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileSummary missing error = %v, want index.ErrNotFound", err)
	}
	if _, err := store.FileIncludes(ctx(), model.FileID(1)); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileIncludes missing error = %v, want index.ErrNotFound", err)
	}
	if err := store.ReplaceIncludes(ctx(), model.FileID(1), nil); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("ReplaceIncludes missing error = %v, want index.ErrNotFound", err)
	}
	if err := store.UpdateFileStat(ctx(), model.FileID(1), 1, 2); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("UpdateFileStat missing error = %v, want index.ErrNotFound", err)
	}
	if id, ok, err := store.FileByPath(ctx(), "missing.c"); err != nil || ok || id != 0 {
		t.Fatalf("FileByPath missing = (%d,%v,%v), want (0,false,nil)", id, ok, err)
	}
	allFiles, err := store.AllFiles(ctx())
	if err != nil || allFiles == nil || len(allFiles) != 0 {
		t.Fatalf("AllFiles = (%v,%v), want non-nil empty", allFiles, err)
	}
	if got, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "x"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("SymbolsByName = (%v,%v), want non-nil empty", got, err)
	}
	if got, err := store.SymbolsInScope(ctx(), model.ScopeID(1)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("SymbolsInScope = (%v,%v), want non-nil empty", got, err)
	}
	if sym, ok, err := store.SymbolByID(ctx(), model.SymbolID(1)); err != nil || ok || sym.ID != 0 {
		t.Fatalf("SymbolByID missing = (%v,%v,%v), want zero,false,nil", sym, ok, err)
	}
	if got, err := store.Includes(ctx(), model.FileID(1)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Includes = (%v,%v), want non-nil empty", got, err)
	}
	if got, err := store.Includers(ctx(), model.FileID(1)); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("Includers = (%v,%v), want non-nil empty", got, err)
	}
	if got, err := store.IncludesByTail(ctx(), "x.h"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("IncludesByTail = (%v,%v), want non-nil empty", got, err)
	}
	if got, err := store.IncludesByRawNorm(ctx(), "x.h"); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("IncludesByRawNorm = (%v,%v), want non-nil empty", got, err)
	}
	if got, err := store.UnresolvedIncludeFileIDs(ctx()); err != nil || got == nil || len(got) != 0 {
		t.Fatalf("UnresolvedIncludeFileIDs = (%v,%v), want non-nil empty", got, err)
	}
	if err := store.ReplaceIncludesMany(ctx(), nil); err != nil {
		t.Fatalf("ReplaceIncludesMany(empty): %v", err)
	}
	mustGeneration(t, store, 0)
	st, err := store.Status(ctx())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Ready || st.Loading || st.IndexedFiles != 0 || st.Symbols != 0 || st.Generation != 0 {
		t.Fatalf("Status = %+v, want ready empty store", st)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if _, err := store.FileFacts(ctx(), model.FileID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("FileFacts after close err = %v, want ErrClosed", err)
	}
	if _, _, err := store.FileByPath(ctx(), "x"); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("FileByPath after close err = %v, want ErrClosed", err)
	}
	if _, err := store.AllFiles(ctx()); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("AllFiles after close err = %v, want ErrClosed", err)
	}
	if _, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "x"); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("SymbolsByName after close err = %v, want ErrClosed", err)
	}
	if _, err := store.SymbolsInScope(ctx(), model.ScopeID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("SymbolsInScope after close err = %v, want ErrClosed", err)
	}
	if _, _, err := store.SymbolByID(ctx(), model.SymbolID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("SymbolByID after close err = %v, want ErrClosed", err)
	}
	if _, err := store.Includes(ctx(), model.FileID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("Includes after close err = %v, want ErrClosed", err)
	}
	if _, err := store.Includers(ctx(), model.FileID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("Includers after close err = %v, want ErrClosed", err)
	}
	if _, err := store.IncludesByTail(ctx(), "x"); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("IncludesByTail after close err = %v, want ErrClosed", err)
	}
	if _, err := store.IncludesByRawNorm(ctx(), "x"); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("IncludesByRawNorm after close err = %v, want ErrClosed", err)
	}
	if _, err := store.UnresolvedIncludeFileIDs(ctx()); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("UnresolvedIncludeFileIDs after close err = %v, want ErrClosed", err)
	}
	if err := store.ReplaceIncludesMany(ctx(), []index.IncludeUpdate{{File: model.FileID(1)}}); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("ReplaceIncludesMany after close err = %v, want ErrClosed", err)
	}
	if _, err := store.Generation(ctx()); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("Generation after close err = %v, want ErrClosed", err)
	}
	if _, err := store.Status(ctx()); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("Status after close err = %v, want ErrClosed", err)
	}
	if _, err := store.FileSummaries(ctx()); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("FileSummaries after close err = %v, want ErrClosed", err)
	}
	if _, err := store.FileSummary(ctx(), model.FileID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("FileSummary after close err = %v, want ErrClosed", err)
	}
	if _, err := store.FileIncludes(ctx(), model.FileID(1)); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("FileIncludes after close err = %v, want ErrClosed", err)
	}
	if err := store.ReplaceIncludes(ctx(), model.FileID(1), nil); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("ReplaceIncludes after close err = %v, want ErrClosed", err)
	}
	if err := store.UpdateFileStat(ctx(), model.FileID(1), 1, 2); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("UpdateFileStat after close err = %v, want ErrClosed", err)
	}
	facts := newFacts("closed.c")
	if err := store.ReplaceFile(ctx(), facts); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("ReplaceFile after close err = %v, want ErrClosed", err)
	}
	if err := store.ReplaceFiles(ctx(), []model.FileFacts{facts}); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("ReplaceFiles after close err = %v, want ErrClosed", err)
	}
	if err := store.DeleteFile(ctx(), facts.File); !errors.Is(err, index.ErrClosed) {
		t.Fatalf("DeleteFile after close err = %v, want ErrClosed", err)
	}
}

func richFacts(path string) model.FileFacts {
	facts := newFacts(path)
	fileScope := makeFileScope(facts.File)
	classScope := makeScope(facts.File, fileScope.ID, model.ScopeClass, "Widget", 100, 400)
	localScope := makeScope(facts.File, fileScope.ID, model.ScopeFunction, "local_fn", 500, 600)
	facts.Scopes = append(facts.Scopes, classScope, fileScope, localScope)
	facts.Guards = append(facts.Guards,
		model.Guard{Parent: model.NoGuard, Kind: model.GuardIfndef, CondText: "MAIN_H", Branch: 0, Span: model.Span{Start: 0, End: 8}, Region: model.Span{Start: 8, End: 990}, State: model.GuardActive},
		model.Guard{Parent: 0, Kind: model.GuardEndif, CondText: "", Branch: 0, Span: model.Span{Start: 990, End: 998}, Region: model.Span{Start: 990, End: 998}, State: model.GuardActive},
	)
	facts.Symbols = append(facts.Symbols,
		makeSymbol(facts.File, fileScope.ID, model.NameSpaceOrdinary, model.SymbolFunction, "main", "", 20, sampleType()),
		makeSymbol(facts.File, classScope.ID, model.NameSpaceMember, model.SymbolField, "value", "Widget::value", 120, model.Type{Kind: model.TBuiltin, Name: "int"}),
		makeSymbol(facts.File, fileScope.ID, model.NameSpaceTag, model.SymbolStruct, "Widget", "", 110, model.Type{Kind: model.TNamed, Name: "Widget"}),
	)
	facts.Symbols[0].Guard = 0
	facts.Symbols[0].Flags = model.FlagDefinition | model.FlagClean
	facts.Symbols[0].Linkage = model.LinkageInternal
	facts.Symbols[0].Origin = model.OriginResolved
	facts.Symbols[0].Target = model.SymbolID(42)
	facts.Symbols[0].Type.Target = model.SymbolID(1<<63 + 9)
	value := int64(77)
	facts.Macros = append(facts.Macros,
		model.Macro{File: facts.File, Name: "VALUE", Body: "77", BodySpan: model.Span{Start: 30, End: 32}, Class: model.MacroConstant, Guard: 0, Span: model.Span{Start: 25, End: 40}, Value: &value, Alias: ""},
		model.Macro{File: facts.File, Name: "MAX", Body: "(a,b)", BodySpan: model.Span{Start: 60, End: 65}, Params: []string{"a", "b"}, Variadic: true, Class: model.MacroFunction, Mods: []string{"const"}, Guard: model.NoGuard, Span: model.Span{Start: 50, End: 70}, Alias: "VALUE"},
	)
	facts.Includes = append(facts.Includes,
		makeInclude(facts.File, 0, 15, `"foo.h"`, "foo.h", "foo.h", false, model.ResolutionUnresolved),
		makeInclude(facts.File, 0, 35, `<sys/bar.h>`, "sys/bar.h", "bar.h", true, model.ResolutionMacroUnresolved),
	)
	facts.Includes[0].Guard = 0
	facts.Occurrences = append(facts.Occurrences,
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 200, End: 204}, Name: "main", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: 0},
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 210, End: 230}, Name: "", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Args: 2, Guard: 0},
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 240, End: 246}, Name: "Widget", Kind: model.OccurrenceType, NS: model.NameSpaceTag, Guard: model.NoGuard},
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 250, End: 255}, Name: "value", Kind: model.OccurrenceMember, NS: model.NameSpaceMember, Write: true},
	)
	facts.ParseErrors = 2
	facts.ParseStopped = true
	facts.Size = 12345
	facts.MtimeNS = 9876543210
	facts.Caveats = []model.Caveat{model.CaveatGuardUnknown, model.CaveatParseError}
	return facts
}

func testReplaceRoundTrip(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := richFacts("src/main.c")
	mustReplace(t, store, facts)
	mustGeneration(t, store, 1)

	got := mustFacts(t, store, facts.File)
	requireEqualFacts(t, got, facts)

	id, ok, err := store.FileByPath(ctx(), facts.Path)
	if err != nil || !ok || id != facts.File {
		t.Fatalf("FileByPath = (%d,%v,%v), want (%d,true,nil)", id, ok, err, facts.File)
	}
	if _, ok, err := store.FileByPath(ctx(), "other.c"); err != nil || ok {
		t.Fatalf("FileByPath(other) = (_,%v,%v), want (_,false,nil)", ok, err)
	}
	all, err := store.AllFiles(ctx())
	if err != nil || !reflect.DeepEqual(all, []model.FileID{facts.File}) {
		t.Fatalf("AllFiles = (%v,%v), want [%d]", all, err, facts.File)
	}
	st, err := store.Status(ctx())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if !st.Ready || st.Loading || st.IndexedFiles != 1 || st.Symbols != int64(len(facts.Symbols)) || st.Generation != 1 {
		t.Fatalf("Status = %+v", st)
	}

	// SymbolsByName returns exact (ns, name) matches.
	seen := make(map[[2]string]bool)
	for _, sym := range facts.Symbols {
		key := [2]string{sym.NS.String(), sym.Name}
		if seen[key] {
			continue
		}
		seen[key] = true
		gotSyms, err := store.SymbolsByName(ctx(), sym.NS, sym.Name)
		if err != nil {
			t.Fatalf("SymbolsByName(%v,%q): %v", sym.NS, sym.Name, err)
		}
		want := make([]model.Symbol, 0)
		for _, candidate := range facts.Symbols {
			if candidate.NS == sym.NS && candidate.Name == sym.Name {
				want = append(want, candidate)
			}
		}
		sort.SliceStable(want, func(i, j int) bool {
			if want[i].Span.Start != want[j].Span.Start {
				return want[i].Span.Start < want[j].Span.Start
			}
			return want[i].ID < want[j].ID
		})
		if !reflect.DeepEqual(gotSyms, want) {
			t.Fatalf("SymbolsByName(%v,%q) = %#v, want %#v", sym.NS, sym.Name, gotSyms, want)
		}
	}

	// SymbolsInScope returns symbols for a scope id.
	for _, sc := range facts.Scopes {
		gotSyms, err := store.SymbolsInScope(ctx(), sc.ID)
		if err != nil {
			t.Fatalf("SymbolsInScope(%d): %v", sc.ID, err)
		}
		want := make([]model.Symbol, 0)
		for _, sym := range facts.Symbols {
			if sym.Scope == sc.ID {
				want = append(want, sym)
			}
		}
		sort.SliceStable(want, func(i, j int) bool {
			if want[i].Span.Start != want[j].Span.Start {
				return want[i].Span.Start < want[j].Span.Start
			}
			return want[i].ID < want[j].ID
		})
		if !reflect.DeepEqual(gotSyms, want) {
			t.Fatalf("SymbolsInScope(%d) = %#v, want %#v", sc.ID, gotSyms, want)
		}
	}

	// SymbolByID round-trips every symbol.
	for _, sym := range facts.Symbols {
		gotSym, ok, err := store.SymbolByID(ctx(), sym.ID)
		if err != nil || !ok {
			t.Fatalf("SymbolByID(%d) = (_,%v,%v)", sym.ID, ok, err)
		}
		if !reflect.DeepEqual(gotSym, sym) {
			t.Fatalf("SymbolByID(%d) mismatch\n got: %#v\nwant: %#v", sym.ID, gotSym, sym)
		}
	}
	if _, ok, err := store.SymbolByID(ctx(), model.SymbolID(0xdeadbeef)); err != nil || ok {
		t.Fatalf("SymbolByID(missing) = (_,%v,%v), want false,nil", ok, err)
	}

	includes, err := store.Includes(ctx(), facts.File)
	if err != nil {
		t.Fatalf("Includes: %v", err)
	}
	wantIncludes := normalizeFacts(facts).Includes
	if !reflect.DeepEqual(includes, wantIncludes) {
		t.Fatalf("Includes = %#v, want %#v", includes, wantIncludes)
	}
	for _, edge := range facts.Includes {
		byTail, err := store.IncludesByTail(ctx(), edge.TailKey)
		if err != nil {
			t.Fatalf("IncludesByTail(%q): %v", edge.TailKey, err)
		}
		if len(byTail) != 1 || !reflect.DeepEqual(byTail[0], edge) {
			t.Fatalf("IncludesByTail(%q) = %#v, want [%#v]", edge.TailKey, byTail, edge)
		}
		byRaw, err := store.IncludesByRawNorm(ctx(), edge.RawNorm)
		if err != nil {
			t.Fatalf("IncludesByRawNorm(%q): %v", edge.RawNorm, err)
		}
		if len(byRaw) != 1 || !reflect.DeepEqual(byRaw[0], edge) {
			t.Fatalf("IncludesByRawNorm(%q) = %#v, want [%#v]", edge.RawNorm, byRaw, edge)
		}
	}
}

func testReplaceIdempotentAndClear(t *testing.T, opts Options) {
	store := openNew(t, opts)
	path := "src/idem.c"
	v1 := newFacts(path)
	fs := makeFileScope(v1.File)
	v1.Scopes = append(v1.Scopes, fs)
	v1.Symbols = append(v1.Symbols, makeSymbol(v1.File, fs.ID, model.NameSpaceOrdinary, model.SymbolFunction, "foo", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}))
	v1.Includes = append(v1.Includes, makeInclude(v1.File, 0, 1, `"a.h"`, "a.h", "a.h", false, model.ResolutionUnresolved))
	mustReplace(t, store, v1)
	mustGeneration(t, store, 1)
	mustReplace(t, store, v1)
	mustGeneration(t, store, 2)
	requireEqualFacts(t, mustFacts(t, store, v1.File), v1)

	v2 := newFacts(path)
	v2.Symbols = append(v2.Symbols, makeSymbol(v2.File, fs.ID, model.NameSpaceOrdinary, model.SymbolVariable, "bar", "", 20, model.Type{Kind: model.TBuiltin, Name: "long"}))
	v2.Includes = append(v2.Includes, makeInclude(v2.File, 0, 2, `<b.h>`, "b.h", "b.h", true, model.ResolutionUnresolved))
	mustReplace(t, store, v2)
	mustGeneration(t, store, 3)
	requireEqualFacts(t, mustFacts(t, store, v2.File), v2)
	oldSyms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "foo")
	if err != nil || len(oldSyms) != 0 {
		t.Fatalf("old symbol foo still present: %v, %v", oldSyms, err)
	}
	newSyms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "bar")
	if err != nil || len(newSyms) != 1 {
		t.Fatalf("new symbol bar = %v, %v", newSyms, err)
	}
	oldTail, err := store.IncludesByTail(ctx(), "a.h")
	if err != nil || len(oldTail) != 0 {
		t.Fatalf("old include tail still present: %v, %v", oldTail, err)
	}

	empty := newFacts(path)
	mustReplace(t, store, empty)
	mustGeneration(t, store, 4)
	gotEmpty := mustFacts(t, store, empty.File)
	requireEqualFacts(t, gotEmpty, empty)
	if len(gotEmpty.Symbols) != 0 || len(gotEmpty.Includes) != 0 || len(gotEmpty.Scopes) != 0 {
		t.Fatalf("empty replacement left facts: %#v", gotEmpty)
	}
	syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "bar")
	if err != nil || len(syms) != 0 {
		t.Fatalf("bar after empty replacement = %v, %v", syms, err)
	}
	st, err := store.Status(ctx())
	if err != nil || st.IndexedFiles != 1 || st.Symbols != 0 || st.Generation != 4 {
		t.Fatalf("Status after empty replacement = (%+v,%v)", st, err)
	}
}

func testDeleteCascadeAndRawRetention(t *testing.T, opts Options) {
	store := openNew(t, opts)
	target := newFacts("inc/target.h")
	targetFS := makeFileScope(target.File)
	target.Scopes = append(target.Scopes, targetFS)
	targetSym := makeSymbol(target.File, targetFS.ID, model.NameSpaceOrdinary, model.SymbolStruct, "Target", "", 5, model.Type{Kind: model.TNamed, Name: "Target"})
	target.Symbols = append(target.Symbols, targetSym)
	includerA := newFacts("src/a.c")
	includerA.Includes = append(includerA.Includes,
		makeInclude(includerA.File, target.File, 10, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionExact),
		makeInclude(includerA.File, 0, 20, `<other.h>`, "other.h", "other.h", true, model.ResolutionUnresolved),
	)
	includerB := newFacts("src/b.c")
	includerB.Includes = append(includerB.Includes,
		makeInclude(includerB.File, target.File, 5, `"inc/target.h"`, "inc/target.h", "target.h", false, model.ResolutionIncludeRoot),
	)
	mustReplace(t, store, target)
	mustReplace(t, store, includerA)
	mustReplace(t, store, includerB)
	mustGeneration(t, store, 3)

	includers, err := store.Includers(ctx(), target.File)
	if err != nil {
		t.Fatalf("Includers: %v", err)
	}
	wantIncluders := []model.FileID{includerA.File, includerB.File}
	if !reflect.DeepEqual(includers, wantIncluders) {
		t.Fatalf("Includers = %v, want %v", includers, wantIncluders)
	}

	mustDelete(t, store, target.File)
	mustGeneration(t, store, 4)
	if _, err := store.FileFacts(ctx(), target.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileFacts deleted target err = %v, want ErrNotFound", err)
	}
	if _, ok, err := store.SymbolByID(ctx(), targetSym.ID); err != nil || ok {
		t.Fatalf("SymbolByID deleted target = (_,%v,%v), want false,nil", ok, err)
	}
	if syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "Target"); err != nil || len(syms) != 0 {
		t.Fatalf("SymbolsByName deleted target = %v, %v", syms, err)
	}
	if got, err := store.Includes(ctx(), target.File); err != nil || len(got) != 0 {
		t.Fatalf("Includes deleted target = %v, %v", got, err)
	}
	if got, err := store.Includers(ctx(), target.File); err != nil || len(got) != 0 {
		t.Fatalf("Includers deleted target = %v, %v", got, err)
	}

	// Includer raw include rows survive with resolved cleared and resolution reset.
	gotA := mustFacts(t, store, includerA.File)
	if len(gotA.Includes) != 2 {
		t.Fatalf("includer A includes = %#v, want 2 raw edges", gotA.Includes)
	}
	edgeA := gotA.Includes[0]
	if edgeA.Resolved != 0 || edgeA.Resolution != model.ResolutionUnresolved {
		t.Fatalf("edge A after target delete = %+v, want unresolved with no target", edgeA)
	}
	if edgeA.Raw != `"inc/target.h"` || edgeA.RawNorm != "inc/target.h" || edgeA.TailKey != "target.h" || edgeA.Line != 10 {
		t.Fatalf("edge A raw fields changed: %+v", edgeA)
	}
	edgeAOther := gotA.Includes[1]
	if edgeAOther.Raw != "<other.h>" || !edgeAOther.Angled || edgeAOther.Resolved != 0 || edgeAOther.Resolution != model.ResolutionUnresolved {
		t.Fatalf("unresolved edge A changed: %+v", edgeAOther)
	}
	gotB := mustFacts(t, store, includerB.File)
	if len(gotB.Includes) != 1 || gotB.Includes[0].Resolved != 0 || gotB.Includes[0].Resolution != model.ResolutionUnresolved {
		t.Fatalf("edge B after target delete = %#v", gotB.Includes)
	}

	byTail, err := store.IncludesByTail(ctx(), "target.h")
	if err != nil {
		t.Fatalf("IncludesByTail after delete: %v", err)
	}
	if len(byTail) != 2 {
		t.Fatalf("IncludesByTail after delete returned %d edges, want 2", len(byTail))
	}
	if byTail[0].File != includerA.File || byTail[1].File != includerB.File {
		t.Fatalf("IncludesByTail order/files = %#v", byTail)
	}
	byRaw, err := store.IncludesByRawNorm(ctx(), "inc/target.h")
	if err != nil {
		t.Fatalf("IncludesByRawNorm after delete: %v", err)
	}
	if len(byRaw) != 2 || byRaw[0].File != includerA.File || byRaw[1].File != includerB.File {
		t.Fatalf("IncludesByRawNorm after delete = %#v", byRaw)
	}

	// Deleting a missing file is a no-op and does not bump generation.
	mustDelete(t, store, target.File)
	mustGeneration(t, store, 4)
	mustDelete(t, store, model.FileID(0x123456))
	mustGeneration(t, store, 4)

	mustDelete(t, store, includerA.File)
	mustGeneration(t, store, 5)
	if _, err := store.FileFacts(ctx(), includerA.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("deleted includer A: %v", err)
	}
	if got, err := store.IncludesByTail(ctx(), "target.h"); err != nil || len(got) != 1 || got[0].File != includerB.File {
		t.Fatalf("IncludesByTail after deleting A = %#v, %v", got, err)
	}
	mustDelete(t, store, includerB.File)
	mustGeneration(t, store, 6)
	if got, err := store.IncludesByTail(ctx(), "target.h"); err != nil || len(got) != 0 {
		t.Fatalf("IncludesByTail after deleting B = %#v, %v", got, err)
	}
	st, err := store.Status(ctx())
	if err != nil || st.IndexedFiles != 0 || st.Symbols != 0 || st.Generation != 6 {
		t.Fatalf("Status after deleting all = (%+v,%v)", st, err)
	}
}

func testCaseSensitivityAndNamespaces(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := newFacts("src/case.c")
	fs := makeFileScope(facts.File)
	longName := strings.Repeat("x", 300)
	facts.Scopes = append(facts.Scopes, fs)
	add := func(ns model.NameSpace, name string, start uint32) model.Symbol {
		sym := makeSymbol(facts.File, fs.ID, ns, model.SymbolVariable, name, name, start, model.Type{Kind: model.TBuiltin, Name: "int"})
		facts.Symbols = append(facts.Symbols, sym)
		return sym
	}
	ordinaryUpper := add(model.NameSpaceOrdinary, "Foo", 10)
	ordinaryLower := add(model.NameSpaceOrdinary, "foo", 20)
	ordinaryAllCaps := add(model.NameSpaceOrdinary, "FOO", 30)
	tagUpper := add(model.NameSpaceTag, "Foo", 40)
	memberUpper := add(model.NameSpaceMember, "Foo", 50)
	umlautUpper := add(model.NameSpaceOrdinary, "Ä", 60)
	umlautLower := add(model.NameSpaceOrdinary, "ä", 70)
	long := add(model.NameSpaceOrdinary, longName, 80)
	mustReplace(t, store, facts)

	cases := []struct {
		ns    model.NameSpace
		name  string
		want  model.SymbolID
		found bool
	}{
		{model.NameSpaceOrdinary, "Foo", ordinaryUpper.ID, true},
		{model.NameSpaceOrdinary, "foo", ordinaryLower.ID, true},
		{model.NameSpaceOrdinary, "FOO", ordinaryAllCaps.ID, true},
		{model.NameSpaceTag, "Foo", tagUpper.ID, true},
		{model.NameSpaceMember, "Foo", memberUpper.ID, true},
		{model.NameSpaceOrdinary, "Ä", umlautUpper.ID, true},
		{model.NameSpaceOrdinary, "ä", umlautLower.ID, true},
		{model.NameSpaceOrdinary, longName, long.ID, true},
		{model.NameSpaceOrdinary, "FoO", 0, false},
		{model.NameSpaceLabel, "Foo", 0, false},
	}
	for _, tc := range cases {
		got, err := store.SymbolsByName(ctx(), tc.ns, tc.name)
		if err != nil {
			t.Fatalf("SymbolsByName(%v,%q): %v", tc.ns, tc.name, err)
		}
		if !tc.found {
			if len(got) != 0 {
				t.Fatalf("SymbolsByName(%v,%q) = %#v, want empty", tc.ns, tc.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].ID != tc.want {
			t.Fatalf("SymbolsByName(%v,%q) = %#v, want id %d", tc.ns, tc.name, got, tc.want)
		}
	}
}

func testTypeRoundTrip(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := newFacts("src/types.c")
	fs := makeFileScope(facts.File)
	facts.Scopes = append(facts.Scopes, fs)
	types := []model.Type{
		sampleType(),
		nestedPointerType(8),
		{},
		model.UnknownType(model.UnknownTemplate),
		{Kind: model.TArray, Name: "arr", Quals: model.QualRestrict, Elem: &model.Type{Kind: model.TReference, Elem: &model.Type{Kind: model.TNamed, Name: "Node", Target: model.SymbolID(1<<64 - 1)}}},
	}
	for i, typ := range types {
		facts.Symbols = append(facts.Symbols, makeSymbol(facts.File, fs.ID, model.NameSpaceOrdinary, model.SymbolVariable, "v"+strconv.Itoa(i), "", uint32(100+i*20), typ))
	}
	mustReplace(t, store, facts)
	got := mustFacts(t, store, facts.File)
	if len(got.Symbols) != len(facts.Symbols) {
		t.Fatalf("symbols = %d, want %d", len(got.Symbols), len(facts.Symbols))
	}
	for i, want := range facts.Symbols {
		if !reflect.DeepEqual(got.Symbols[i].Type, want.Type) {
			t.Fatalf("symbol %d type mismatch\n got: %#v\nwant: %#v", i, got.Symbols[i].Type, want.Type)
		}
		sym, ok, err := store.SymbolByID(ctx(), want.ID)
		if err != nil || !ok {
			t.Fatalf("SymbolByID(%d) = (_,%v,%v)", want.ID, ok, err)
		}
		if !reflect.DeepEqual(sym.Type, want.Type) {
			t.Fatalf("SymbolByID type mismatch\n got: %#v\nwant: %#v", sym.Type, want.Type)
		}
	}
	// Mutating returned types must not affect later reads.
	if got.Symbols[1].Type.Elem != nil {
		got.Symbols[1].Type.Elem.Name = "mutated"
	}
	again := mustFacts(t, store, facts.File)
	if !reflect.DeepEqual(again.Symbols[1].Type, facts.Symbols[1].Type) {
		t.Fatalf("returned type shares storage: %#v", again.Symbols[1].Type)
	}
}

func testScopesFileLevelOnly(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := newFacts("src/scopes.c")
	fs := makeFileScope(facts.File)
	ns := makeScope(facts.File, fs.ID, model.ScopeNamespace, "ns", 10, 100)
	cl := makeScope(facts.File, fs.ID, model.ScopeClass, "Cls", 20, 200)
	rec := makeScope(facts.File, fs.ID, model.ScopeRecord, "Rec", 30, 300)
	en := makeScope(facts.File, fs.ID, model.ScopeEnum, "En", 40, 400)
	localKinds := []model.ScopeKind{model.ScopeFunction, model.ScopeBlock, model.ScopeFor, model.ScopePrototype, model.ScopeLinkage}
	localScopes := make([]model.Scope, 0, len(localKinds))
	for i, kind := range localKinds {
		localScopes = append(localScopes, makeScope(facts.File, fs.ID, kind, "local"+strconv.Itoa(i), uint32(50+i*10), uint32(500+i*10)))
	}
	facts.Scopes = append(facts.Scopes, localScopes[0], fs, ns, localScopes[1], cl, rec, en, localScopes[2], localScopes[3], localScopes[4])
	mustReplace(t, store, facts)
	got := mustFacts(t, store, facts.File)
	wantKinds := map[model.ScopeKind]bool{
		model.ScopeFile: true, model.ScopeRecord: true, model.ScopeEnum: true,
		model.ScopeNamespace: true, model.ScopeClass: true,
	}
	if len(got.Scopes) != 5 {
		t.Fatalf("persisted scopes = %#v, want 5 file-level scopes", got.Scopes)
	}
	seen := make(map[model.ScopeID]bool)
	for _, sc := range got.Scopes {
		if !wantKinds[sc.Kind] {
			t.Fatalf("local scope kind %v persisted: %+v", sc.Kind, sc)
		}
		if persistentScopeKind(sc.Kind) == false {
			t.Fatalf("unexpected persisted kind %v", sc.Kind)
		}
		seen[sc.ID] = true
	}
	for _, id := range scopeIDs([]model.Scope{fs, ns, cl, rec, en}) {
		if !seen[id] {
			t.Fatalf("missing persisted scope %d", id)
		}
	}
	for _, sc := range localScopes {
		if seen[sc.ID] {
			t.Fatalf("local scope %v persisted", sc)
		}
	}
}

func testDeterministicSorting(t *testing.T, opts Options) {
	store := openNew(t, opts)
	makeFile := func(path string, names []string, spans []uint32) model.FileFacts {
		f := newFacts(path)
		fs := makeFileScope(f.File)
		f.Scopes = append(f.Scopes, fs)
		for i, name := range names {
			f.Symbols = append(f.Symbols, makeSymbol(f.File, fs.ID, model.NameSpaceOrdinary, model.SymbolFunction, name, "", spans[i], model.Type{Kind: model.TBuiltin, Name: "int"}))
		}
		return f
	}
	fa := makeFile("a.c", []string{"shared", "shared"}, []uint32{30, 10})
	fb := makeFile("b.c", []string{"shared"}, []uint32{50})
	fc := makeFile("c.c", []string{"shared"}, []uint32{5})
	// Replace out of path order so ordering cannot depend on insertion order.
	for _, f := range []model.FileFacts{fc, fb, fa} {
		mustReplace(t, store, f)
	}
	wantSyms := make([]model.Symbol, 0, 4)
	for _, f := range []model.FileFacts{fa, fb, fc} {
		wantSyms = append(wantSyms, f.Symbols...)
	}
	sort.SliceStable(wantSyms, func(i, j int) bool {
		pi, pj := wantSyms[i].File, wantSyms[j].File
		if pi != pj {
			// File IDs do not preserve path order; map to path for comparison.
			pathOf := map[model.FileID]string{fa.File: "a.c", fb.File: "b.c", fc.File: "c.c"}
			return pathOf[pi] < pathOf[pj]
		}
		if wantSyms[i].Span.Start != wantSyms[j].Span.Start {
			return wantSyms[i].Span.Start < wantSyms[j].Span.Start
		}
		return wantSyms[i].ID < wantSyms[j].ID
	})
	for i := 0; i < 3; i++ {
		got, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "shared")
		if err != nil {
			t.Fatalf("SymbolsByName: %v", err)
		}
		if !reflect.DeepEqual(got, wantSyms) {
			t.Fatalf("SymbolsByName order mismatch\n got: %#v\nwant: %#v", got, wantSyms)
		}
	}

	all, err := store.AllFiles(ctx())
	if err != nil || !reflect.DeepEqual(all, []model.FileID{fa.File, fb.File, fc.File}) {
		t.Fatalf("AllFiles order = (%v,%v), want a,b,c", all, err)
	}

	// Include ordering: line ascending, input order within a line.
	incFile := newFacts("inc.c")
	incFile.Includes = append(incFile.Includes,
		makeInclude(incFile.File, 0, 20, `"z.h"`, "z.h", "z.h", false, model.ResolutionUnresolved),
		makeInclude(incFile.File, 0, 10, `"b.h"`, "b.h", "b.h", false, model.ResolutionUnresolved),
		makeInclude(incFile.File, 0, 10, `"a.h"`, "a.h", "a.h", false, model.ResolutionUnresolved),
	)
	mustReplace(t, store, incFile)
	wantInc := []model.IncludeEdge{incFile.Includes[1], incFile.Includes[2], incFile.Includes[0]}
	gotInc, err := store.Includes(ctx(), incFile.File)
	if err != nil || !reflect.DeepEqual(gotInc, wantInc) {
		t.Fatalf("Includes order = (%#v,%v), want %#v", gotInc, err, wantInc)
	}

	// Includer and tail ordering across files.
	target := newFacts("target.h")
	mustReplace(t, store, target)
	for _, name := range []string{"z.c", "a.c", "m.c"} {
		f := newFacts(name)
		f.Includes = append(f.Includes, makeInclude(f.File, target.File, 7, `"target.h"`, "target.h", "target.h", false, model.ResolutionTailMatch))
		mustReplace(t, store, f)
	}
	incA := model.ComputeFileID("a.c")
	incM := model.ComputeFileID("m.c")
	incZ := model.ComputeFileID("z.c")
	wantIncluders := []model.FileID{incA, incM, incZ}
	for i := 0; i < 3; i++ {
		got, err := store.Includers(ctx(), target.File)
		if err != nil || !reflect.DeepEqual(got, wantIncluders) {
			t.Fatalf("Includers order = (%v,%v), want %v", got, err, wantIncluders)
		}
	}
	byTail, err := store.IncludesByTail(ctx(), "target.h")
	if err != nil {
		t.Fatalf("IncludesByTail: %v", err)
	}
	wantTailFiles := []model.FileID{incA, incM, incZ}
	if len(byTail) != len(wantTailFiles) {
		t.Fatalf("IncludesByTail len = %d, want %d", len(byTail), len(wantTailFiles))
	}
	for i, fid := range wantTailFiles {
		if byTail[i].File != fid {
			t.Fatalf("IncludesByTail[%d].File = %d, want %d", i, byTail[i].File, fid)
		}
	}
}

func testFileFactsIndependentSlices(t *testing.T, opts Options) {
	store := openNew(t, opts)
	facts := richFacts("src/independent.c")
	mustReplace(t, store, facts)
	original := mustFacts(t, store, facts.File)
	mutated := mustFacts(t, store, facts.File)
	mutated.Symbols[0].Name = "mutated"
	mutated.Symbols[0].QualifiedName = "mutated"
	mutated.Symbols[0].Type.Name = "mutated"
	if mutated.Symbols[0].Type.Ret != nil {
		mutated.Symbols[0].Type.Ret.Name = "mutated"
	}
	mutated.Scopes[0].Name = "mutated"
	mutated.Macros[0].Name = "mutated"
	if len(mutated.Macros[1].Params) > 0 {
		mutated.Macros[1].Params[0] = "mutated"
	}
	if len(mutated.Macros[1].Mods) > 0 {
		mutated.Macros[1].Mods[0] = "mutated"
	}
	mutated.Includes[0].Raw = "mutated"
	mutated.Guards[0].CondText = "mutated"
	mutated.Caveats[0] = model.CaveatParseStopped
	mutated.ContentHash[0] ^= 0xff

	again := mustFacts(t, store, facts.File)
	requireEqualFacts(t, again, original)

	// Query results must also be independent slices.
	syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "main")
	if err != nil || len(syms) != 1 {
		t.Fatalf("SymbolsByName main = (%v,%v)", syms, err)
	}
	wantSym := syms[0]
	syms[0].Name = "mutated"
	syms[0].Type.Name = "mutated"
	syms2, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "main")
	if err != nil || len(syms2) != 1 || !reflect.DeepEqual(syms2[0], wantSym) {
		t.Fatalf("SymbolsByName returned shared slice: %#v", syms2)
	}
	incs, err := store.Includes(ctx(), facts.File)
	if err != nil || len(incs) == 0 {
		t.Fatalf("Includes = (%v,%v)", incs, err)
	}
	wantInc := incs[0]
	incs[0].Raw = "mutated"
	incs2, err := store.Includes(ctx(), facts.File)
	if err != nil || len(incs2) == 0 || !reflect.DeepEqual(incs2[0], wantInc) {
		t.Fatalf("Includes returned shared slice: %#v", incs2)
	}
}

func testCanceledContextAtomicity(t *testing.T, opts Options) {
	store := openNew(t, opts)
	path := "src/cancel.c"
	v1 := richFacts(path)
	mustReplace(t, store, v1)
	mustGeneration(t, store, 1)

	v2 := newFacts(path)
	v2.Symbols = append(v2.Symbols, makeSymbol(v2.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "changed", "", 30, model.Type{Kind: model.TBuiltin, Name: "int"}))
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := store.ReplaceFile(canceled, v2); !errors.Is(err, context.Canceled) {
		t.Fatalf("ReplaceFile canceled err = %v, want context.Canceled", err)
	}
	if err := store.DeleteFile(canceled, v1.File); !errors.Is(err, context.Canceled) {
		t.Fatalf("DeleteFile canceled err = %v, want context.Canceled", err)
	}
	mustGeneration(t, store, 1)
	requireEqualFacts(t, mustFacts(t, store, v1.File), v1)
	syms, err := store.SymbolsByName(ctx(), model.NameSpaceOrdinary, "changed")
	if err != nil || len(syms) != 0 {
		t.Fatalf("canceled replace leaked symbols: %v, %v", syms, err)
	}
}

func testCloseAndReopen(t *testing.T, opts Options) {
	store := openNew(t, opts)
	fa := newFacts("a.c")
	fa.Scopes = append(fa.Scopes, makeFileScope(fa.File))
	fa.Symbols = append(fa.Symbols, makeSymbol(fa.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "a", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}))
	fb := newFacts("b.c")
	fb.Scopes = append(fb.Scopes, makeFileScope(fb.File))
	fb.Symbols = append(fb.Symbols, makeSymbol(fb.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "b", "", 10, model.Type{Kind: model.TBuiltin, Name: "int"}))
	mustReplace(t, store, fa)
	mustReplace(t, store, fb)
	mustDelete(t, store, fa.File)
	mustGeneration(t, store, 3)
	if opts.Reopen == nil {
		return
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	store = reopenStore(t, opts, store)
	mustGeneration(t, store, 3)
	requireEqualFacts(t, mustFacts(t, store, fb.File), fb)
	if _, err := store.FileFacts(ctx(), fa.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("deleted file after reopen err = %v, want ErrNotFound", err)
	}
	all, err := store.AllFiles(ctx())
	if err != nil || !reflect.DeepEqual(all, []model.FileID{fb.File}) {
		t.Fatalf("AllFiles after reopen = (%v,%v)", all, err)
	}
	fb2 := newFacts("b.c")
	fb2.Symbols = append(fb2.Symbols, makeSymbol(fb2.File, 0, model.NameSpaceOrdinary, model.SymbolFunction, "b2", "", 20, model.Type{Kind: model.TBuiltin, Name: "int"}))
	mustReplace(t, store, fb2)
	mustGeneration(t, store, 4)
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	store = reopenStore(t, opts, store)
	mustGeneration(t, store, 4)
	requireEqualFacts(t, mustFacts(t, store, fb2.File), fb2)
}
