package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

func TestSchemaV4ShapeRebuild(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	facts := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, facts)
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Reshape the database into a genuine schema-4 layout: rowid occurrences
	// with an id column, old index column orders and standalone name_id indexes.
	db := openRawDB(t, path)
	stmts := []string{
		`DROP INDEX occurrences_by_name`,
		`DROP INDEX symbols_by_name`,
		`CREATE TABLE occurrences_v4 (
			id INTEGER PRIMARY KEY,
			file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
			file_order INTEGER NOT NULL,
			span_start INTEGER NOT NULL,
			span_end INTEGER NOT NULL,
			name_id INTEGER NOT NULL REFERENCES names(id),
			kind INTEGER NOT NULL,
			ns INTEGER NOT NULL,
			args INTEGER NOT NULL,
			write INTEGER NOT NULL,
			guard INTEGER NOT NULL
		)`,
		`INSERT INTO occurrences_v4 SELECT ROW_NUMBER() OVER (ORDER BY o.file_id, o.file_order), o.file_id, o.file_order, o.span_start, o.span_end, o.name_id, o.kind, o.ns, o.args, o.write, o.guard FROM occurrences o`,
		`DROP TABLE occurrences`,
		`ALTER TABLE occurrences_v4 RENAME TO occurrences`,
		`CREATE INDEX occurrences_by_file ON occurrences(file_id, file_order)`,
		`CREATE INDEX occurrences_by_name ON occurrences(ns, name_id, file_id, file_order)`,
		`CREATE INDEX occurrences_by_occurrence_name_id ON occurrences(name_id)`,
		`CREATE INDEX symbols_by_name ON symbols(ns, name_id)`,
		`CREATE INDEX symbols_by_symbol_name_id ON symbols(name_id)`,
		`UPDATE meta SET value = '4' WHERE key = 'schema_version'`,
	}
	for _, stmt := range stmts {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("reshape to schema 4 (%s): %v", stmt, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	rebuilt := openTestStore(t, path)
	if meta, ok := readMetaRaw(t, path, "schema_version"); !ok || meta != "5" {
		t.Fatalf("schema_version after rebuild = (%q,%v), want 5", meta, ok)
	}
	if gen, err := rebuilt.Generation(ctx); err != nil || gen != 0 {
		t.Fatalf("Generation after rebuild = (%d,%v), want 0", gen, err)
	}
	if _, err := rebuilt.FileFacts(ctx, facts.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("FileFacts after rebuild err = %v, want ErrNotFound", err)
	}
	for _, idx := range []string{"occurrences_by_file", "occurrences_by_occurrence_name_id", "symbols_by_symbol_name_id"} {
		var n int
		if err := rebuilt.readerDB().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = 'index' AND name = ?`, idx).Scan(&n); err != nil {
			t.Fatalf("sqlite_master %s: %v", idx, err)
		}
		if n != 0 {
			t.Fatalf("obsolete index %s present after rebuild", idx)
		}
	}
	var occSQL string
	if err := rebuilt.readerDB().QueryRowContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'occurrences'`).Scan(&occSQL); err != nil {
		t.Fatalf("read occurrences DDL: %v", err)
	}
	if !containsAll(occSQL, "WITHOUT ROWID", "PRIMARY KEY (file_id, file_order)") {
		t.Fatalf("rebuilt occurrences DDL = %s", occSQL)
	}
	mustReplaceTest(t, rebuilt, facts)
	if got, err := rebuilt.FileFacts(ctx, facts.File); err != nil || len(got.Symbols) != len(facts.Symbols) {
		t.Fatalf("FileFacts after re-index = (%d,%v), want %d", len(got.Symbols), err, len(facts.Symbols))
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		found := false
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestReplaceFilesCancelMidBatch(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	old := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, old)
	mustGen(t, store, 1)

	newFile := testFacts("src/new.c", 3)
	replacement := testFacts("src/a.c", 250)
	cancelCtx, cancel := context.WithCancel(ctx)
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			cancel()
		}
		return nil
	})
	err := store.ReplaceFiles(cancelCtx, []model.FileFacts{newFile, replacement})
	store.clearHooks()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-batch cancel err = %v, want context.Canceled", err)
	}
	mustGen(t, store, 1)
	if _, err := store.FileFacts(ctx, newFile.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("new file leaked from canceled batch: %v", err)
	}
	got, err := store.FileFacts(ctx, old.File)
	if err != nil || len(got.Symbols) != len(old.Symbols) {
		t.Fatalf("old facts after cancel = (%d,%v), want %d", len(got.Symbols), err, len(old.Symbols))
	}
	if syms, err := store.SymbolsByName(ctx, model.NameSpaceOrdinary, "sym0100"); err != nil || len(syms) != 0 {
		t.Fatalf("canceled batch leaked symbols: %v, %v", syms, err)
	}
}

func TestStatementCacheReuseAndClose(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)

	v1 := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, v1)
	prepares := store.stmtPrepareCount()
	cached := store.stmtCacheLen()
	if cached == 0 {
		t.Fatal("statement cache empty after first write")
	}
	if prepares == 0 {
		t.Fatal("no statements prepared")
	}

	// The first replacement introduces cleanup-name shapes; once warmed, a
	// further write with the same shapes reuses the cache without prepares.
	v2 := testFacts("src/a.c", 3)
	v2.ContentHash = testHash("content:a:2")
	mustReplaceTest(t, store, v2)
	prepares = store.stmtPrepareCount()
	cached = store.stmtCacheLen()
	v3 := testFacts("src/a.c", 3)
	v3.ContentHash = testHash("content:a:3")
	mustReplaceTest(t, store, v3)
	if got := store.stmtPrepareCount(); got != prepares {
		t.Fatalf("prepare count after repeat write = %d, want %d", got, prepares)
	}
	if got := store.stmtCacheLen(); got != cached {
		t.Fatalf("cache len after repeat write = %d, want %d", got, cached)
	}

	// Different SQL shapes (chunk counts/sizes and distinct statements) are
	// cached separately.
	mustReplaceTest(t, store, testFacts("src/b.c", 250))
	mustReplaceTest(t, store, testFacts("src/b.c", 90))
	if got := store.stmtCacheLen(); got <= cached {
		t.Fatalf("cache len after new shapes = %d, want > %d", got, cached)
	}
	c := testFacts("src/c.c", 250)
	mustReplaceTest(t, store, c)
	c.ContentHash = testHash("content:c:2")
	mustReplaceTest(t, store, c)
	before := store.stmtPrepareCount()
	c.ContentHash = testHash("content:c:3")
	mustReplaceTest(t, store, c)
	if got := store.stmtPrepareCount(); got != before {
		t.Fatalf("prepare count after repeating new shapes = %d, want %d", got, before)
	}
	if err := store.UpdateFileStat(ctx, v1.File, 11, 22); err != nil {
		t.Fatalf("UpdateFileStat: %v", err)
	}
	if err := store.ReplaceIncludes(ctx, v1.File, []model.IncludeEdge{
		{File: v1.File, Line: 1, Raw: `"x.h"`, RawNorm: "x.h", TailKey: "x.h", Form: model.IncludeQuoted, Resolution: model.ResolutionUnresolved, Guard: model.NoGuard},
	}); err != nil {
		t.Fatalf("ReplaceIncludes: %v", err)
	}
	if err := store.DeleteFile(ctx, v1.File); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	if got := store.stmtCacheLen(); got == 0 {
		t.Fatal("statement cache unexpectedly empty")
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := store.stmtCacheLen(); got != 0 {
		t.Fatalf("statement cache len after Close = %d, want 0", got)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
}

func TestStatementCacheFailureAndCancelRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	base := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, base)
	mustGen(t, store, 1)

	errInjected := errors.New("injected failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	if err := store.ReplaceFile(ctx, testFacts("src/a.c", 250)); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("chunk failure err = %v, want injected error", err)
	}
	store.clearHooks()
	mustGen(t, store, 1)

	// The next transaction works and reuses the statement cache.
	if err := store.ReplaceFile(ctx, testFacts("src/a.c", 250)); err != nil {
		t.Fatalf("ReplaceFile after failure: %v", err)
	}
	mustGen(t, store, 2)

	cancelCtx, cancel := context.WithCancel(ctx)
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			cancel()
		}
		return nil
	})
	if err := store.ReplaceFile(cancelCtx, testFacts("src/a.c", 300)); !errors.Is(err, context.Canceled) {
		store.clearHooks()
		t.Fatalf("cancel err = %v, want context.Canceled", err)
	}
	store.clearHooks()
	mustGen(t, store, 2)
	if got, err := store.FileFacts(ctx, base.File); err != nil || len(got.Symbols) != 250 {
		t.Fatalf("facts after cancel = (%d,%v), want 250", len(got.Symbols), err)
	}

	// Failure before commit also leaves the store usable.
	store.setBeforeCommitHook(func() error { return errInjected })
	if err := store.ReplaceFile(ctx, testFacts("src/a.c", 3)); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("commit hook err = %v, want injected error", err)
	}
	store.clearHooks()
	if err := store.ReplaceFile(ctx, testFacts("src/a.c", 3)); err != nil {
		t.Fatalf("ReplaceFile after commit failure: %v", err)
	}
	mustGen(t, store, 3)
}

func TestRollbackFailureRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	base := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, base)
	mustGen(t, store, 1)
	if store.stmtCacheLen() == 0 {
		t.Fatal("statement cache empty before rollback-failure test")
	}

	errInjected := errors.New("injected failure")
	errRollback := errors.New("injected rollback failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	store.setBeforeRollbackHook(func() error { return errRollback })
	err := store.ReplaceFile(ctx, testFacts("src/a.c", 250))
	store.clearHooks()
	if !errors.Is(err, errInjected) {
		t.Fatalf("write err = %v, want injected error", err)
	}
	// The failed rollback discarded the connection and statement cache.
	if got := store.stmtCacheLen(); got != 0 {
		t.Fatalf("statement cache len after failed rollback = %d, want 0", got)
	}
	mustGen(t, store, 1)
	if got, err := store.FileFacts(ctx, base.File); err != nil || len(got.Symbols) != len(base.Symbols) {
		t.Fatalf("facts after failed rollback = (%d,%v), want %d", len(got.Symbols), err, len(base.Symbols))
	}

	// Subsequent writes open a fresh connection and work normally.
	if err := store.ReplaceFile(ctx, testFacts("src/a.c", 250)); err != nil {
		t.Fatalf("ReplaceFile after failed rollback: %v", err)
	}
	mustGen(t, store, 2)
	if got, err := store.FileFacts(ctx, base.File); err != nil || len(got.Symbols) != 250 {
		t.Fatalf("facts after recovery = (%d,%v), want 250", len(got.Symbols), err)
	}
	if err := store.DeleteFile(ctx, base.File); err != nil {
		t.Fatalf("DeleteFile after recovery: %v", err)
	}
	mustGen(t, store, 3)
}

func TestStatementCacheConnectionDiscardRecovery(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	base := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, base)
	if store.stmtCacheLen() == 0 {
		t.Fatal("statement cache empty before discard")
	}
	if err := store.discardWriterConn(); err != nil {
		t.Fatalf("discardWriterConn: %v", err)
	}
	next := testFacts("src/a.c", 5)
	next.ContentHash = testHash("content:after-discard")
	if err := store.ReplaceFile(ctx, next); err != nil {
		t.Fatalf("ReplaceFile after connection discard: %v", err)
	}
	mustGen(t, store, 2)
	if got, err := store.FileFacts(ctx, base.File); err != nil || len(got.Symbols) != 5 {
		t.Fatalf("facts after connection discard = (%d,%v), want 5", len(got.Symbols), err)
	}
}

func TestStatementCacheLimit(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	queries := make([]string, 0, maxCachedStmts+100)
	for i := 0; i < maxCachedStmts+100; i++ {
		queries = append(queries, fmt.Sprintf(`DELETE FROM names WHERE id = -%d`, i+1))
	}
	if err := store.runTestStatements(ctx, queries); err != nil {
		t.Fatalf("runTestStatements: %v", err)
	}
	if got := store.stmtCacheLen(); got == 0 || got > maxCachedStmts {
		t.Fatalf("statement cache len = %d, want 1..%d", got, maxCachedStmts)
	}
	// The store keeps working after the cache was rebuilt.
	facts := testFacts("src/a.c", 3)
	mustReplaceTest(t, store, facts)
	mustGen(t, store, 1)
	if got := store.stmtCacheLen(); got == 0 || got > maxCachedStmts {
		t.Fatalf("statement cache len after write = %d, want 1..%d", got, maxCachedStmts)
	}
	if got, err := store.FileFacts(ctx, facts.File); err != nil || len(got.Symbols) != 3 {
		t.Fatalf("facts after cache rebuild = (%d,%v), want 3", len(got.Symbols), err)
	}
}

func countNames(t *testing.T, store *Store, text string) int {
	t.Helper()
	var n int
	if err := store.readerDB().QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM names WHERE text = ?`, text).Scan(&n); err != nil {
		t.Fatalf("count name %q: %v", text, err)
	}
	return n
}

func nameIDOf(t *testing.T, store *Store, text string) int64 {
	t.Helper()
	var id int64
	if err := store.readerDB().QueryRowContext(context.Background(),
		`SELECT id FROM names WHERE text = ?`, text).Scan(&id); err != nil {
		t.Fatalf("name id %q: %v", text, err)
	}
	return id
}

func symbolNameID(t *testing.T, store *Store, fileID model.FileID, qualified string) int64 {
	t.Helper()
	var id int64
	if err := store.readerDB().QueryRowContext(context.Background(),
		`SELECT name_id FROM symbols WHERE file_id = ? AND qualified_name = ?`, int64(fileID), qualified).Scan(&id); err != nil {
		t.Fatalf("symbol name_id %q in %d: %v", qualified, fileID, err)
	}
	return id
}

func occurrenceNameID(t *testing.T, store *Store, fileID model.FileID, fileOrder int) int64 {
	t.Helper()
	var id int64
	if err := store.readerDB().QueryRowContext(context.Background(),
		`SELECT name_id FROM occurrences WHERE file_id = ? AND file_order = ?`, int64(fileID), fileOrder).Scan(&id); err != nil {
		t.Fatalf("occurrence name_id in %d order %d: %v", fileID, fileOrder, err)
	}
	return id
}

func TestBatchNameInterning(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)

	// Pre-existing name reused by the batch.
	existing := testFacts("src/existing.c", 1)
	mustReplaceTest(t, store, existing)
	existingNameID := symbolNameID(t, store, existing.File, "sym0000")

	fileA := testFacts("src/a.c", 0)
	fsA := fileA.Scopes[0]
	fileA.Symbols = append(fileA.Symbols,
		makeTestSymbol(fileA.File, fsA.ID, "shared", 10),
		makeTestSymbol(fileA.File, fsA.ID, "only_a", 30),
		makeLocalTestSymbol(fileA.File, fsA.ID, "local_only", 50),
	)
	fileA.Occurrences = append(fileA.Occurrences,
		testOcc(fileA.File, "shared", 70),
		testOcc(fileA.File, "occ_only_a", 90),
		testOcc(fileA.File, "sym0000", 110),
	)
	fileB := testFacts("src/b.c", 0)
	fsB := fileB.Scopes[0]
	fileB.Symbols = append(fileB.Symbols,
		makeTestSymbol(fileB.File, fsB.ID, "shared", 10),
		makeTestSymbol(fileB.File, fsB.ID, "only_b", 30),
		makeTestSymbol(fileB.File, fsB.ID, "sym0000", 50),
	)
	fileB.Occurrences = append(fileB.Occurrences,
		testOcc(fileB.File, "shared", 70),
		testOcc(fileB.File, "occ_only_b", 90),
	)
	mustReplaceFilesTest(t, store, []model.FileFacts{fileA, fileB})

	if n := countNames(t, store, "shared"); n != 1 {
		t.Fatalf("names(shared) = %d, want 1", n)
	}
	if n := countNames(t, store, "sym0000"); n != 1 {
		t.Fatalf("names(sym0000) = %d, want 1", n)
	}
	if n := countNames(t, store, "local_only"); n != 0 {
		t.Fatalf("local symbol name interned: %d", n)
	}
	sharedID := nameIDOf(t, store, "shared")
	if got := symbolNameID(t, store, fileA.File, "shared"); got != sharedID {
		t.Fatalf("file A symbol shared name_id = %d, want %d", got, sharedID)
	}
	if got := symbolNameID(t, store, fileB.File, "shared"); got != sharedID {
		t.Fatalf("file B symbol shared name_id = %d, want %d", got, sharedID)
	}
	if got := occurrenceNameID(t, store, fileA.File, 0); got != sharedID {
		t.Fatalf("file A occurrence shared name_id = %d, want %d", got, sharedID)
	}
	if got := occurrenceNameID(t, store, fileB.File, 0); got != sharedID {
		t.Fatalf("file B occurrence shared name_id = %d, want %d", got, sharedID)
	}
	// Existing name is reused for both symbol and occurrence.
	if got := symbolNameID(t, store, fileB.File, "sym0000"); got != existingNameID {
		t.Fatalf("file B symbol sym0000 name_id = %d, want existing %d", got, existingNameID)
	}
	if got := occurrenceNameID(t, store, fileA.File, 2); got != existingNameID {
		t.Fatalf("file A occurrence sym0000 name_id = %d, want existing %d", got, existingNameID)
	}
	var total int
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names`).Scan(&total); err != nil {
		t.Fatalf("count names: %v", err)
	}
	// sym0000, shared, only_a, occ_only_a, only_b, occ_only_b.
	if total != 6 {
		t.Fatalf("names total = %d, want 6", total)
	}
}

func makeTestSymbol(fid model.FileID, scope model.ScopeID, name string, start uint32) model.Symbol {
	span := model.Span{Start: start, End: start + uint32(len(name))}
	return model.Symbol{
		ID:            model.ComputeSymbolID(fid, model.SymbolFunction, name, "()", span, span),
		File:          fid,
		Name:          name,
		QualifiedName: name,
		Kind:          model.SymbolFunction,
		NS:            model.NameSpaceOrdinary,
		Scope:         scope,
		Span:          span,
		NameSpan:      span,
		Signature:     "()",
		Type:          model.Type{Kind: model.TBuiltin, Name: "int"},
		Flags:         model.FlagDefinition,
		Linkage:       model.LinkageExternal,
		Origin:        model.OriginSyntactic,
		Guard:         model.NoGuard,
	}
}

func makeLocalTestSymbol(fid model.FileID, scope model.ScopeID, name string, start uint32) model.Symbol {
	sym := makeTestSymbol(fid, scope, name, start)
	sym.Flags = model.FlagLocal
	return sym
}

func testOcc(fid model.FileID, name string, start uint32) model.SymbolOccurrence {
	return model.SymbolOccurrence{
		File:  fid,
		Span:  model.Span{Start: start, End: start + uint32(len(name))},
		Name:  name,
		Kind:  model.OccurrenceIdent,
		NS:    model.NameSpaceOrdinary,
		Guard: model.NoGuard,
	}
}

func mustReplaceFilesTest(t *testing.T, store *Store, files []model.FileFacts) {
	t.Helper()
	if err := store.ReplaceFiles(context.Background(), files); err != nil {
		t.Fatalf("ReplaceFiles: %v", err)
	}
}

func TestBatchNameInternChunkedAndFailure(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)

	const filesCount = 4
	const symbolsPerFile = 400
	files := make([]model.FileFacts, 0, filesCount)
	unique := make(map[string]struct{})
	for f := 0; f < filesCount; f++ {
		facts := testFacts(fmt.Sprintf("src/chunk%d.c", f), 0)
		fs := facts.Scopes[0]
		for s := 0; s < symbolsPerFile; s++ {
			name := fmt.Sprintf("bulk_%d_%04d", f, s)
			unique[name] = struct{}{}
			facts.Symbols = append(facts.Symbols, makeTestSymbol(facts.File, fs.ID, name, uint32(10+s*20)))
		}
		facts.Occurrences = append(facts.Occurrences, testOcc(facts.File, "shared_occ", 10))
		unique["shared_occ"] = struct{}{}
		files = append(files, facts)
	}

	// Failure during the second names insert chunk rolls the whole batch back.
	errInjected := errors.New("injected names failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "names" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	err := store.ReplaceFiles(ctx, files)
	store.clearHooks()
	if !errors.Is(err, errInjected) {
		t.Fatalf("names chunk failure err = %v, want injected error", err)
	}
	mustGen(t, store, 0)
	var count int
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names`).Scan(&count); err != nil {
		t.Fatalf("count names: %v", err)
	}
	if count != 0 {
		t.Fatalf("names leaked after rollback = %d, want 0", count)
	}

	mustReplaceFilesTest(t, store, files)
	mustGen(t, store, 1)
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names`).Scan(&count); err != nil {
		t.Fatalf("count names: %v", err)
	}
	if count != len(unique) {
		t.Fatalf("names count = %d, want %d", count, len(unique))
	}
	for _, name := range []string{"bulk_0_0000", "bulk_0_0399", "bulk_3_0399", "shared_occ"} {
		if n := countNames(t, store, name); n != 1 {
			t.Fatalf("names(%q) = %d, want 1", name, n)
		}
	}
	first := nameIDOf(t, store, "bulk_0_0000")
	if got := symbolNameID(t, store, files[0].File, "bulk_0_0000"); got != first {
		t.Fatalf("symbol bulk_0_0000 name_id = %d, want %d", got, first)
	}
	if got := occurrenceNameID(t, store, files[3].File, 0); got != nameIDOf(t, store, "shared_occ") {
		t.Fatalf("occurrence shared_occ name_id = %d", got)
	}
}

func TestMacroSetCacheReuseAndSwitch(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	macroSetID := func(id model.FileID) sql.NullInt64 {
		t.Helper()
		var got sql.NullInt64
		if err := store.readerDB().QueryRowContext(ctx, `SELECT macro_set_id FROM files WHERE id = ?`, int64(id)).Scan(&got); err != nil {
			t.Fatalf("read macro_set_id for %d: %v", id, err)
		}
		return got
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatalf("count %q: %v", query, err)
		}
		return n
	}

	fa := macroSetTestFacts("src/a.c", "8000000")
	mustReplaceTest(t, store, fa)
	idA := macroSetID(fa.File)
	if !idA.Valid {
		t.Fatal("A macro_set_id is NULL")
	}
	if valid, id := store.macroCacheState(); !valid || id != idA.Int64 {
		t.Fatalf("macro cache = (%v,%d), want (true,%d)", valid, id, idA.Int64)
	}
	fb := macroSetTestFacts("src/b.c", "8000000")
	mustReplaceTest(t, store, fb)
	idB := macroSetID(fb.File)
	if idB != idA {
		t.Fatalf("B macro_set_id = %+v, want reuse %+v", idB, idA)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 1 {
		t.Fatalf("macro_sets = %d, want 1", n)
	}

	// A different injected set switches the cached id.
	fc := macroSetTestFacts("src/c.c", "16000000")
	mustReplaceTest(t, store, fc)
	idC := macroSetID(fc.File)
	if !idC.Valid || idC == idA {
		t.Fatalf("C macro_set_id = %+v, want distinct from %+v", idC, idA)
	}
	if valid, id := store.macroCacheState(); !valid || id != idC.Int64 {
		t.Fatalf("macro cache after switch = (%v,%d), want (true,%d)", valid, id, idC.Int64)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 2 {
		t.Fatalf("macro_sets after switch = %d, want 2", n)
	}

	// Switching back to an existing set finds it by hash and caches it.
	fd := macroSetTestFacts("src/d.c", "8000000")
	mustReplaceTest(t, store, fd)
	idD := macroSetID(fd.File)
	if idD != idA {
		t.Fatalf("D macro_set_id = %+v, want existing %+v", idD, idA)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 2 {
		t.Fatalf("macro_sets after switch back = %d, want 2", n)
	}

	// Same injected set within one batch shares one id.
	batch := []model.FileFacts{
		macroSetTestFacts("src/e.c", "32000000"),
		macroSetTestFacts("src/f.c", "32000000"),
	}
	mustReplaceFilesTest(t, store, batch)
	idE, idF := macroSetID(batch[0].File), macroSetID(batch[1].File)
	if !idE.Valid || idE != idF {
		t.Fatalf("batch macro_set_ids = (%+v,%+v), want same non-null", idE, idF)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 3 {
		t.Fatalf("macro_sets after batch = %d, want 3", n)
	}
}

func TestMacroSetCacheClearedOnReclaim(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	macroSetID := func(id model.FileID) sql.NullInt64 {
		t.Helper()
		var got sql.NullInt64
		if err := store.readerDB().QueryRowContext(ctx, `SELECT macro_set_id FROM files WHERE id = ?`, int64(id)).Scan(&got); err != nil {
			t.Fatalf("read macro_set_id for %d: %v", id, err)
		}
		return got
	}
	count := func(query string) int {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx, query).Scan(&n); err != nil {
			t.Fatalf("count %q: %v", query, err)
		}
		return n
	}

	fa := macroSetTestFacts("src/a.c", "8000000")
	fb := macroSetTestFacts("src/b.c", "16000000")
	mustReplaceTest(t, store, fa)
	mustReplaceTest(t, store, fb)
	oldID := macroSetID(fa.File)
	if !oldID.Valid {
		t.Fatal("A macro_set_id is NULL")
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 2 {
		t.Fatalf("macro_sets = %d, want 2", n)
	}

	// Replacing A with own-only facts reclaims the old set and clears the
	// cached id.
	ownOnly := testFacts("src/a.c", 1)
	mustReplaceTest(t, store, ownOnly)
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 1 {
		t.Fatalf("macro_sets after reclaim = %d, want 1", n)
	}
	if valid, _ := store.macroCacheState(); valid {
		t.Fatal("macro set cache still valid after reclaim")
	}

	// Re-adding the same injected macros must allocate a fresh set id rather
	// than reuse the reclaimed one.
	faAgain := macroSetTestFacts("src/a.c", "8000000")
	mustReplaceTest(t, store, faAgain)
	newID := macroSetID(faAgain.File)
	if !newID.Valid {
		t.Fatal("new macro_set_id is NULL")
	}
	if newID == oldID {
		t.Fatalf("reclaimed macro set id %d reused", oldID.Int64)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 2 {
		t.Fatalf("macro_sets after re-add = %d, want 2", n)
	}
	got, err := store.FileFacts(ctx, faAgain.File)
	if err != nil {
		t.Fatalf("FileFacts: %v", err)
	}
	found := false
	for _, m := range got.Macros {
		if m.Name == "HSE_VALUE" && m.Body == "8000000" && m.Injected {
			found = true
		}
	}
	if !found {
		t.Fatalf("re-added injected macros missing: %+v", got.Macros)
	}
}

func TestMacroSetCacheClearedOnRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)

	facts := macroSetTestFacts("src/roll.c", "8000000")
	// Pad with enough symbols to force a second symbols chunk after the macro
	// set was interned inside the transaction.
	base := testFacts("src/roll.c", 250)
	base.Macros = facts.Macros
	facts = base
	errInjected := errors.New("injected failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	if err := store.ReplaceFile(ctx, facts); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("ReplaceFile err = %v, want injected error", err)
	}
	store.clearHooks()
	if valid, _ := store.macroCacheState(); valid {
		t.Fatal("macro set cache survived a rolled-back transaction")
	}
	var count int
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM macro_sets`).Scan(&count); err != nil {
		t.Fatalf("count macro_sets: %v", err)
	}
	if count != 0 {
		t.Fatalf("macro_sets after rollback = %d, want 0", count)
	}

	// Retrying succeeds and creates the set on a clean transaction.
	mustReplaceTest(t, store, facts)
	if valid, id := store.macroCacheState(); !valid || id == 0 {
		t.Fatalf("macro cache after retry = (%v,%d), want valid non-zero", valid, id)
	}
	var gotID sql.NullInt64
	if err := store.readerDB().QueryRowContext(ctx, `SELECT macro_set_id FROM files WHERE id = ?`, int64(facts.File)).Scan(&gotID); err != nil {
		t.Fatalf("read macro_set_id: %v", err)
	}
	if !gotID.Valid {
		t.Fatal("files.macro_set_id is NULL after retry")
	}
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM macro_sets`).Scan(&count); err != nil {
		t.Fatalf("count macro_sets: %v", err)
	}
	if count != 1 {
		t.Fatalf("macro_sets after retry = %d, want 1", count)
	}
}

func TestUnresolvedIncludeFileIDsAndReplaceIncludesManySQLite(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)

	target := testFacts("inc/target.h", 1)
	a := testFacts("src/a.c", 1)
	b := testFacts("src/b.c", 1)
	mustReplaceFilesTest(t, store, []model.FileFacts{target, a, b})
	mustGen(t, store, 1)

	makeInc := func(fid, resolved model.FileID, line uint32, tail string, res model.Resolution) model.IncludeEdge {
		return model.IncludeEdge{
			File: fid, Line: line, Raw: `"` + tail + `"`, RawNorm: tail, TailKey: tail,
			Form: model.IncludeQuoted, Resolved: resolved, Resolution: res, Guard: model.NoGuard,
		}
	}
	// A has 200 includes (multiple insert chunks) plus a resolved target; B
	// has one unresolved edge.
	incsA := make([]model.IncludeEdge, 0, 201)
	incsA = append(incsA, makeInc(a.File, target.File, 1, "target.h", model.ResolutionExact))
	for i := 0; i < 200; i++ {
		incsA = append(incsA, makeInc(a.File, 0, uint32(2+i), fmt.Sprintf("miss%d.h", i), model.ResolutionUnresolved))
	}
	incsB := []model.IncludeEdge{makeInc(b.File, 0, 1, "other.h", model.ResolutionUnresolved)}
	if err := store.ReplaceIncludesMany(ctx, []index.IncludeUpdate{
		{File: a.File, Includes: incsA},
		{File: b.File, Includes: incsB},
	}); err != nil {
		t.Fatalf("ReplaceIncludesMany initial: %v", err)
	}
	mustGen(t, store, 2)

	ids, err := store.UnresolvedIncludeFileIDs(ctx)
	if err != nil {
		t.Fatalf("UnresolvedIncludeFileIDs: %v", err)
	}
	want := []model.FileID{a.File, b.File}
	sort.Slice(want, func(i, j int) bool { return want[i] < want[j] })
	if !reflect.DeepEqual(ids, want) {
		t.Fatalf("UnresolvedIncludeFileIDs = %v, want %v", ids, want)
	}

	// Failure in a later include chunk rolls the whole batch back.
	errInjected := errors.New("injected includes failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "includes" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	err = store.ReplaceIncludesMany(ctx, []index.IncludeUpdate{
		{File: a.File, Includes: incsA},
		{File: b.File, Includes: []model.IncludeEdge{makeInc(b.File, target.File, 1, "target.h", model.ResolutionExact)}},
	})
	store.clearHooks()
	if !errors.Is(err, errInjected) {
		t.Fatalf("chunk failure err = %v, want injected error", err)
	}
	mustGen(t, store, 2)
	if got, err := store.FileIncludes(ctx, a.File); err != nil || len(got) != 201 {
		t.Fatalf("A includes after rollback = (%d,%v), want 201", len(got), err)
	}
	if got, err := store.FileIncludes(ctx, b.File); err != nil || len(got) != 1 || got[0].TailKey != "other.h" {
		t.Fatalf("B includes after rollback = (%#v,%v), want original", got, err)
	}

	// Cancellation during an include chunk also rolls back.
	cancelCtx, cancel := context.WithCancel(ctx)
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "includes" && chunk == 0 {
			cancel()
		}
		return nil
	})
	err = store.ReplaceIncludesMany(cancelCtx, []index.IncludeUpdate{
		{File: a.File, Includes: incsA},
		{File: b.File, Includes: nil},
	})
	store.clearHooks()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-chunk cancel err = %v, want context.Canceled", err)
	}
	mustGen(t, store, 2)
	if got, err := store.FileIncludes(ctx, a.File); err != nil || len(got) != 201 {
		t.Fatalf("A includes after cancel = (%d,%v), want 201", len(got), err)
	}

	// A successful batch replaces both and bumps generation exactly once.
	if err := store.ReplaceIncludesMany(ctx, []index.IncludeUpdate{
		{File: a.File, Includes: []model.IncludeEdge{makeInc(a.File, target.File, 3, "target.h", model.ResolutionExact)}},
		{File: b.File, Includes: nil},
	}); err != nil {
		t.Fatalf("ReplaceIncludesMany success: %v", err)
	}
	mustGen(t, store, 3)
	gotA, err := store.FileIncludes(ctx, a.File)
	if err != nil || len(gotA) != 1 || gotA[0].Resolved != target.File || gotA[0].Line != 3 {
		t.Fatalf("A includes after batch = (%#v,%v)", gotA, err)
	}
	gotB, err := store.FileIncludes(ctx, b.File)
	if err != nil || len(gotB) != 0 {
		t.Fatalf("B includes after batch = (%#v,%v), want empty", gotB, err)
	}
	ids, err = store.UnresolvedIncludeFileIDs(ctx)
	if err != nil {
		t.Fatalf("UnresolvedIncludeFileIDs final: %v", err)
	}
	if len(ids) != 0 {
		t.Fatalf("UnresolvedIncludeFileIDs final = %v, want empty", ids)
	}

	// Empty and all-skipped batches do not bump generation.
	if err := store.ReplaceIncludesMany(ctx, nil); err != nil {
		t.Fatalf("ReplaceIncludesMany(nil): %v", err)
	}
	if err := store.ReplaceIncludesMany(ctx, []index.IncludeUpdate{
		{File: model.FileID(999999), Includes: incsB},
	}); err != nil {
		t.Fatalf("ReplaceIncludesMany(all skipped): %v", err)
	}
	mustGen(t, store, 3)
}

func newTestFileScope(fid model.FileID) model.Scope {
	span := model.Span{Start: 0, End: 100000}
	return model.Scope{
		ID:   model.ComputeScopeID(fid, model.ScopeFile, "", span),
		Kind: model.ScopeFile,
		Span: span,
	}
}
