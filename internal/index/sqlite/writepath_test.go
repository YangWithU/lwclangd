package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

func TestSchemaV5TablesAndIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	ctx := context.Background()
	if meta, ok := readMetaRaw(t, path, "schema_version"); !ok || meta != "5" {
		t.Fatalf("schema_version = (%q,%v), want 5", meta, ok)
	}
	exists := func(typ, name string) bool {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx,
			`SELECT COUNT(*) FROM sqlite_master WHERE type = ? AND name = ?`, typ, name).Scan(&n); err != nil {
			t.Fatalf("sqlite_master %s %s: %v", typ, name, err)
		}
		return n == 1
	}
	for _, table := range []string{"macro_sets", "macro_set_macros", "occurrences"} {
		if !exists("table", table) {
			t.Fatalf("table %s missing from schema", table)
		}
	}
	for _, idx := range []string{"occurrences_by_name", "symbols_by_name"} {
		if !exists("index", idx) {
			t.Fatalf("index %s missing from schema", idx)
		}
	}
	for _, idx := range []string{"occurrences_by_file", "occurrences_by_occurrence_name_id", "symbols_by_symbol_name_id"} {
		if exists("index", idx) {
			t.Fatalf("obsolete index %s still present in schema", idx)
		}
	}
	var occSQL string
	if err := store.readerDB().QueryRowContext(ctx,
		`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'occurrences'`).Scan(&occSQL); err != nil {
		t.Fatalf("read occurrences DDL: %v", err)
	}
	if !strings.Contains(occSQL, "WITHOUT ROWID") || !strings.Contains(occSQL, "PRIMARY KEY (file_id, file_order)") {
		t.Fatalf("occurrences DDL not WITHOUT ROWID with (file_id, file_order) PK: %s", occSQL)
	}

	type colInfo struct {
		name string
		pk   int
	}
	tableCols := func(table string) []colInfo {
		t.Helper()
		rows, err := store.readerDB().QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
		if err != nil {
			t.Fatalf("table_info(%s): %v", table, err)
		}
		defer rows.Close()
		var out []colInfo
		for rows.Next() {
			var cid, notNull, pk int
			var name, typ string
			var dflt sql.NullString
			if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
				t.Fatalf("scan table_info(%s): %v", table, err)
			}
			out = append(out, colInfo{name: name, pk: pk})
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("table_info(%s) rows: %v", table, err)
		}
		return out
	}
	occCols := tableCols("occurrences")
	wantOccCols := []string{"file_id", "file_order", "span_start", "span_end", "name_id", "kind", "ns", "args", "write", "guard"}
	if len(occCols) != len(wantOccCols) {
		t.Fatalf("occurrences columns = %+v, want %v", occCols, wantOccCols)
	}
	for i, col := range occCols {
		if col.name != wantOccCols[i] {
			t.Fatalf("occurrences column %d = %q, want %q", i, col.name, wantOccCols[i])
		}
		if col.name == "file_id" && col.pk != 1 {
			t.Fatalf("occurrences PK order file_id = %d, want 1", col.pk)
		}
		if col.name == "file_order" && col.pk != 2 {
			t.Fatalf("occurrences PK order file_order = %d, want 2", col.pk)
		}
	}

	indexCols := func(index string) []string {
		t.Helper()
		rows, err := store.readerDB().QueryContext(ctx, `PRAGMA index_info(`+index+`)`)
		if err != nil {
			t.Fatalf("index_info(%s): %v", index, err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var seqno, cid int
			var name string
			if err := rows.Scan(&seqno, &cid, &name); err != nil {
				t.Fatalf("scan index_info(%s): %v", index, err)
			}
			out = append(out, name)
		}
		if err := rows.Err(); err != nil {
			t.Fatalf("index_info(%s) rows: %v", index, err)
		}
		return out
	}
	if got, want := indexCols("occurrences_by_name"), []string{"name_id", "ns", "file_id", "file_order"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("occurrences_by_name columns = %v, want %v", got, want)
	}
	if got, want := indexCols("symbols_by_name"), []string{"name_id", "ns"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("symbols_by_name columns = %v, want %v", got, want)
	}

	foundMacroSet := false
	for _, col := range tableCols("files") {
		if col.name == "macro_set_id" {
			foundMacroSet = true
		}
	}
	if !foundMacroSet {
		t.Fatal("files.macro_set_id column missing")
	}
}

func TestReplaceFilesRollbackMidBatch(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	old := testFacts("src/a.c", 2)
	mustReplaceTest(t, store, old)
	mustGen(t, store, 1)

	newFile := testFacts("src/new.c", 3)
	replacement := testFacts("src/a.c", 250)
	errInjected := errors.New("injected failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	if err := store.ReplaceFiles(ctx, []model.FileFacts{newFile, replacement}); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("ReplaceFiles err = %v, want injected error", err)
	}
	store.clearHooks()
	mustGen(t, store, 1)
	if _, err := store.FileFacts(ctx, newFile.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("new file leaked from rolled-back batch: %v", err)
	}
	got, err := store.FileFacts(ctx, old.File)
	if err != nil {
		t.Fatalf("FileFacts after rollback: %v", err)
	}
	if len(got.Symbols) != len(old.Symbols) {
		t.Fatalf("after rollback symbols = %d, want %d", len(got.Symbols), len(old.Symbols))
	}
	if syms, err := store.SymbolsByName(ctx, model.NameSpaceOrdinary, "sym0100"); err != nil || len(syms) != 0 {
		t.Fatalf("rolled-back batch leaked symbols: %v, %v", syms, err)
	}

	// Without the injected failure the same batch succeeds with generation +1.
	if err := store.ReplaceFiles(ctx, []model.FileFacts{newFile, replacement}); err != nil {
		t.Fatalf("ReplaceFiles: %v", err)
	}
	mustGen(t, store, 2)
	if got, err := store.FileFacts(ctx, replacement.File); err != nil || len(got.Symbols) != 250 {
		t.Fatalf("replacement symbols = (%d,%v), want 250", len(got.Symbols), err)
	}
	if got, err := store.FileFacts(ctx, newFile.File); err != nil || len(got.Symbols) != 3 {
		t.Fatalf("new file symbols = (%d,%v), want 3", len(got.Symbols), err)
	}
}

func TestFilesSizeAndMtimePersisted(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	facts := testFacts("src/stat.c", 2)
	facts.Size = 123
	facts.MtimeNS = 456
	mustReplaceTest(t, store, facts)
	mustGen(t, store, 1)

	var size, mtimeNS int64
	if err := store.readerDB().QueryRowContext(ctx, `SELECT size, mtime_ns FROM files WHERE id = ?`, int64(facts.File)).Scan(&size, &mtimeNS); err != nil {
		t.Fatalf("read files stat: %v", err)
	}
	if size != 123 || mtimeNS != 456 {
		t.Fatalf("files stat = (%d,%d), want (123,456)", size, mtimeNS)
	}
	got, err := store.FileFacts(ctx, facts.File)
	if err != nil || got.Size != 123 || got.MtimeNS != 456 {
		t.Fatalf("FileFacts stat = (%d,%d,%v), want (123,456,nil)", got.Size, got.MtimeNS, err)
	}
	if err := store.UpdateFileStat(ctx, facts.File, 789, 1011); err != nil {
		t.Fatalf("UpdateFileStat: %v", err)
	}
	mustGen(t, store, 1)
	if err := store.readerDB().QueryRowContext(ctx, `SELECT size, mtime_ns FROM files WHERE id = ?`, int64(facts.File)).Scan(&size, &mtimeNS); err != nil {
		t.Fatalf("read files stat after update: %v", err)
	}
	if size != 789 || mtimeNS != 1011 {
		t.Fatalf("files stat after update = (%d,%d), want (789,1011)", size, mtimeNS)
	}
	sum, err := store.FileSummary(ctx, facts.File)
	if err != nil || sum.Size != 789 || sum.MtimeNS != 1011 {
		t.Fatalf("FileSummary stat = (%d,%d,%v), want (789,1011,nil)", sum.Size, sum.MtimeNS, err)
	}
}

func macroSetTestFacts(path, injectedBody string) model.FileFacts {
	facts := testFacts(path, 1)
	value := int64(8000000)
	if injectedBody != "8000000" {
		value = 16000000
	}
	facts.Macros = append(facts.Macros,
		model.Macro{
			File:     facts.File,
			Name:     "OWN",
			Body:     "1",
			BodySpan: model.Span{Start: 1, End: 2},
			Class:    model.MacroConstant,
			Guard:    model.NoGuard,
			Span:     model.Span{Start: 0, End: 5},
		},
		model.Macro{
			File:     facts.File,
			Name:     "__IO",
			Body:     "volatile",
			Class:    model.MacroQualifier,
			Guard:    model.NoGuard,
			Injected: true,
		},
		model.Macro{
			File:     facts.File,
			Name:     "HSE_VALUE",
			Body:     injectedBody,
			Class:    model.MacroConstant,
			Guard:    model.NoGuard,
			Value:    &value,
			Injected: true,
		},
	)
	return facts
}

func TestMacroSetsStorageAndReclaim(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	count := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("count query %q: %v", query, err)
		}
		return n
	}
	macroSetID := func(id model.FileID) sql.NullInt64 {
		t.Helper()
		var got sql.NullInt64
		if err := store.readerDB().QueryRowContext(ctx, `SELECT macro_set_id FROM files WHERE id = ?`, int64(id)).Scan(&got); err != nil {
			t.Fatalf("read macro_set_id for %d: %v", id, err)
		}
		return got
	}

	fa := macroSetTestFacts("src/a.c", "8000000")
	fb := macroSetTestFacts("src/b.c", "8000000")
	mustReplaceTest(t, store, fa)
	mustReplaceTest(t, store, fb)
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 1 {
		t.Fatalf("macro_sets = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM macro_set_macros`); n != 2 {
		t.Fatalf("macro_set_macros = %d, want 2", n)
	}
	if n := count(`SELECT COUNT(*) FROM macros WHERE file_id = ?`, int64(fa.File)); n != 1 {
		t.Fatalf("macros rows for A = %d, want 1 (own macro only)", n)
	}
	if n := count(`SELECT COUNT(*) FROM macros WHERE file_id = ?`, int64(fb.File)); n != 1 {
		t.Fatalf("macros rows for B = %d, want 1 (own macro only)", n)
	}
	idA, idB := macroSetID(fa.File), macroSetID(fb.File)
	if !idA.Valid || !idB.Valid || idA.Int64 != idB.Int64 {
		t.Fatalf("macro_set_id A=%+v B=%+v, want same non-null id", idA, idB)
	}

	// Changing A's injected set keeps the old set alive for B.
	fa2 := macroSetTestFacts("src/a.c", "16000000")
	mustReplaceTest(t, store, fa2)
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 2 {
		t.Fatalf("macro_sets after A change = %d, want 2", n)
	}
	idA2, idB2 := macroSetID(fa.File), macroSetID(fb.File)
	if !idA2.Valid || idA2.Int64 == idB2.Int64 {
		t.Fatalf("macro_set_id after A change A=%+v B=%+v, want distinct", idA2, idB2)
	}
	gotB, err := store.FileFacts(ctx, fb.File)
	if err != nil {
		t.Fatalf("FileFacts(B): %v", err)
	}
	foundOld := false
	for _, m := range gotB.Macros {
		if m.Name == "HSE_VALUE" && m.Body == "8000000" {
			foundOld = true
		}
	}
	if !foundOld {
		t.Fatalf("B lost old injected macro set: %+v", gotB.Macros)
	}

	// Moving B to the same set as A reclaims the old set.
	fb2 := macroSetTestFacts("src/b.c", "16000000")
	mustReplaceTest(t, store, fb2)
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 1 {
		t.Fatalf("macro_sets after B change = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM macro_set_macros`); n != 2 {
		t.Fatalf("macro_set_macros after B change = %d, want 2", n)
	}
	idA3, idB3 := macroSetID(fa.File), macroSetID(fb.File)
	if idA3.Int64 != idB3.Int64 {
		t.Fatalf("macro_set_id after B change A=%+v B=%+v, want shared", idA3, idB3)
	}

	// Replacing A with only its own macro clears files.macro_set_id but keeps
	// B's set.
	ownOnly := testFacts("src/a.c", 1)
	ownOnly.Macros = append(ownOnly.Macros, model.Macro{
		File:     ownOnly.File,
		Name:     "OWN",
		Body:     "1",
		BodySpan: model.Span{Start: 1, End: 2},
		Class:    model.MacroConstant,
		Guard:    model.NoGuard,
		Span:     model.Span{Start: 0, End: 5},
	})
	mustReplaceTest(t, store, ownOnly)
	if got := macroSetID(ownOnly.File); got.Valid {
		t.Fatalf("A macro_set_id = %+v, want NULL", got)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 1 {
		t.Fatalf("macro_sets after A own-only = %d, want 1", n)
	}
	if n := count(`SELECT COUNT(*) FROM macros WHERE file_id = ?`, int64(ownOnly.File)); n != 1 {
		t.Fatalf("macros rows for A own-only = %d, want 1", n)
	}

	// Deleting the last referencing file reclaims the set and cascades rows.
	if err := store.DeleteFile(ctx, fb.File); err != nil {
		t.Fatalf("DeleteFile(B): %v", err)
	}
	if n := count(`SELECT COUNT(*) FROM macro_sets`); n != 0 {
		t.Fatalf("macro_sets after deleting B = %d, want 0", n)
	}
	if n := count(`SELECT COUNT(*) FROM macro_set_macros`); n != 0 {
		t.Fatalf("macro_set_macros after deleting B = %d, want 0", n)
	}
	if got := macroSetID(ownOnly.File); got.Valid {
		t.Fatalf("A macro_set_id after deleting B = %+v, want NULL", got)
	}
}

func TestCandidateNameCleanupChunked(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	countName := func(name string) int {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names WHERE text = ?`, name).Scan(&n); err != nil {
			t.Fatalf("count name %q: %v", name, err)
		}
		return n
	}
	big := testFacts("src/big.c", 1000)
	keep := testFacts("src/keep.c", 1)
	keep.Symbols[0].Name = "sym0005"
	keep.Symbols[0].QualifiedName = "sym0005"
	keep.Symbols[0].ID = model.ComputeSymbolID(keep.File, model.SymbolFunction, "sym0005", keep.Symbols[0].Signature, keep.Symbols[0].Span, keep.Symbols[0].Span)
	mustReplaceTest(t, store, big)
	mustReplaceTest(t, store, keep)

	// Replacing the 1000-symbol file removes 1000 candidate names across
	// cleanup chunks while the shared name stays referenced by keep.c.
	mustReplaceTest(t, store, testFacts("src/big.c", 0))
	if n := countName("sym0006"); n != 0 {
		t.Fatalf("orphan name sym0006 = %d, want 0", n)
	}
	if n := countName("sym0005"); n != 1 {
		t.Fatalf("shared name sym0005 = %d, want 1", n)
	}
	if syms, err := store.SymbolsByName(ctx, model.NameSpaceOrdinary, "sym0005"); err != nil || len(syms) != 1 {
		t.Fatalf("SymbolsByName(sym0005) = (%#v,%v), want 1", syms, err)
	}

	// Occurrence-only candidate names are cleaned when occurrences disappear.
	occFile := testFacts("src/occ.c", 0)
	occFile.Occurrences = append(occFile.Occurrences,
		model.SymbolOccurrence{File: occFile.File, Span: model.Span{Start: 10, End: 18}, Name: "occ_only", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard},
		model.SymbolOccurrence{File: occFile.File, Span: model.Span{Start: 20, End: 28}, Name: "sym0005", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary, Guard: model.NoGuard},
	)
	mustReplaceTest(t, store, occFile)
	if n := countName("occ_only"); n != 1 {
		t.Fatalf("occ_only before replace = %d, want 1", n)
	}
	mustReplaceTest(t, store, testFacts("src/occ.c", 0))
	if n := countName("occ_only"); n != 0 {
		t.Fatalf("occ_only after replace = %d, want 0", n)
	}
	if n := countName("sym0005"); n != 1 {
		t.Fatalf("sym0005 after occurrence replace = %d, want 1", n)
	}

	if err := store.DeleteFile(ctx, keep.File); err != nil {
		t.Fatalf("DeleteFile(keep): %v", err)
	}
	var total int
	if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names`).Scan(&total); err != nil {
		t.Fatalf("count names: %v", err)
	}
	if total != 0 {
		t.Fatalf("names rows after deleting all files = %d, want 0", total)
	}
}
