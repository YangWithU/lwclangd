package sqlite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func testHash(tag string) [32]byte {
	return sha256.Sum256([]byte(tag))
}

func testFacts(path string, symbols int) model.FileFacts {
	fid := model.ComputeFileID(path)
	facts := model.FileFacts{
		File:        fid,
		Path:        path,
		Lang:        model.LangC,
		ContentHash: testHash("content:" + path),
		FlagsHash:   testHash("flags:" + path),
		Symbols:     make([]model.Symbol, 0, symbols),
		Scopes:      make([]model.Scope, 0),
		Macros:      make([]model.Macro, 0),
		Includes:    make([]model.IncludeEdge, 0),
		Guards:      make([]model.Guard, 0),
	}
	scopeSpan := model.Span{Start: 0, End: 100000}
	fileScope := model.Scope{
		ID:   model.ComputeScopeID(fid, model.ScopeFile, "", scopeSpan),
		Kind: model.ScopeFile,
		Span: scopeSpan,
	}
	facts.Scopes = append(facts.Scopes, fileScope)
	for i := 0; i < symbols; i++ {
		name := "sym" + fmt.Sprintf("%04d", i)
		start := uint32(10 + i*20)
		span := model.Span{Start: start, End: start + 12}
		sig := "()"
		facts.Symbols = append(facts.Symbols, model.Symbol{
			ID:            model.ComputeSymbolID(fid, model.SymbolFunction, name, sig, span, span),
			File:          fid,
			Name:          name,
			QualifiedName: name,
			Kind:          model.SymbolFunction,
			NS:            model.NameSpaceOrdinary,
			Scope:         fileScope.ID,
			Span:          span,
			NameSpan:      model.Span{Start: start, End: start + uint32(len(name))},
			Signature:     sig,
			Type:          model.Type{Kind: model.TBuiltin, Name: "int"},
			Flags:         model.FlagDefinition,
			Linkage:       model.LinkageExternal,
			Origin:        model.OriginSyntactic,
			Guard:         model.NoGuard,
		})
	}
	return facts
}

func openTestStore(t *testing.T, path string, opts ...Option) *Store {
	t.Helper()
	store, err := Open(path, opts...)
	if err != nil {
		t.Fatalf("Open(%s): %v", path, err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func openRawDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	abs, err := filepath.Abs(path)
	if err != nil {
		t.Fatalf("Abs(%s): %v", path, err)
	}
	db, err := sql.Open("sqlite", buildDSN(abs, false))
	if err != nil {
		t.Fatalf("sql.Open raw: %v", err)
	}
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		t.Fatalf("raw ping: %v", err)
	}
	return db
}

func setMetaRaw(t *testing.T, path, key, value string) {
	t.Helper()
	db := openRawDB(t, path)
	defer db.Close()
	if _, err := db.ExecContext(context.Background(), `INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value); err != nil {
		t.Fatalf("set meta %s: %v", key, err)
	}
}

func readMetaRaw(t *testing.T, path, key string) (string, bool) {
	t.Helper()
	db := openRawDB(t, path)
	defer db.Close()
	var raw []byte
	err := db.QueryRowContext(context.Background(), `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false
	}
	if err != nil {
		t.Fatalf("read meta %s: %v", key, err)
	}
	return string(raw), true
}

func mustReplaceTest(t *testing.T, store *Store, facts model.FileFacts) {
	t.Helper()
	if err := store.ReplaceFile(context.Background(), facts); err != nil {
		t.Fatalf("ReplaceFile(%s): %v", facts.Path, err)
	}
}

func mustGen(t *testing.T, store *Store, want uint64) {
	t.Helper()
	got, err := store.Generation(context.Background())
	if err != nil {
		t.Fatalf("Generation: %v", err)
	}
	if got != want {
		t.Fatalf("Generation = %d, want %d", got, want)
	}
}

func pragmaAny(t *testing.T, q rowQuerier, name string) any {
	t.Helper()
	var v any
	if err := q.QueryRowContext(context.Background(), "PRAGMA "+name).Scan(&v); err != nil {
		t.Fatalf("PRAGMA %s: %v", name, err)
	}
	return v
}

func pragmaInt(t *testing.T, q rowQuerier, name string) int64 {
	t.Helper()
	v := pragmaAny(t, q, name)
	switch x := v.(type) {
	case int64:
		return x
	case string:
		var n int64
		if _, err := fmt.Sscanf(x, "%d", &n); err != nil {
			t.Fatalf("PRAGMA %s = %q is not an integer", name, x)
		}
		return n
	default:
		t.Fatalf("PRAGMA %s = %T(%v), want integer", name, v, v)
		return 0
	}
}

func pragmaString(t *testing.T, q rowQuerier, name string) string {
	t.Helper()
	v := pragmaAny(t, q, name)
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	default:
		t.Fatalf("PRAGMA %s = %T(%v), want string", name, v, v)
		return ""
	}
}

func checkConnectionPragmas(t *testing.T, q rowQuerier, readOnly bool) {
	t.Helper()
	wantQueryOnly := int64(0)
	if readOnly {
		wantQueryOnly = 1
	}
	cacheSize := int64(-16384)
	tempStore := int64(2) // MEMORY
	autocheckpoint := int64(4000)
	if readOnly {
		cacheSize = -4096
		tempStore = 1 // FILE
		autocheckpoint = 1000
	}
	checks := []struct {
		name string
		want int64
	}{
		{"foreign_keys", 1},
		{"query_only", wantQueryOnly},
		{"cache_size", cacheSize},
		{"mmap_size", 0},
		{"busy_timeout", 5000},
		{"wal_autocheckpoint", autocheckpoint},
		{"temp_store", tempStore},
		{"synchronous", 1},
	}
	for _, c := range checks {
		if got := pragmaInt(t, q, c.name); got != c.want {
			t.Errorf("PRAGMA %s = %d, want %d (readOnly=%v)", c.name, got, c.want, readOnly)
		}
	}
	if got := strings.ToLower(pragmaString(t, q, "journal_mode")); got != "wal" {
		t.Errorf("PRAGMA journal_mode = %q, want wal (readOnly=%v)", got, readOnly)
	}
}

func TestPragmasOnEveryConnection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	ctx := context.Background()

	wconn, err := store.writerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("writer conn: %v", err)
	}
	defer wconn.Close()
	checkConnectionPragmas(t, wconn, false)

	r1, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn 1: %v", err)
	}
	defer r1.Close()
	r2, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn 2: %v", err)
	}
	defer r2.Close()
	checkConnectionPragmas(t, r1, true)
	checkConnectionPragmas(t, r2, true)

	// Release and reacquire to ensure newly opened pooled connections are
	// configured as well, not only the first connection.
	if err := r1.Close(); err != nil {
		t.Fatalf("close r1: %v", err)
	}
	r3, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn 3: %v", err)
	}
	defer r3.Close()
	checkConnectionPragmas(t, r3, true)
}

func TestSchemaAndVersionMismatchRebuild(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	facts := testFacts("src/a.c", 2)
	mustReplaceTest(t, store, facts)
	mustGen(t, store, 1)
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	reopenEmpty := func(label string) {
		t.Helper()
		s, err := Open(path)
		if err != nil {
			t.Fatalf("%s: Open: %v", label, err)
		}
		defer s.Close()
		gen, err := s.Generation(ctx)
		if err != nil || gen != 0 {
			t.Fatalf("%s: Generation = (%d,%v), want 0", label, gen, err)
		}
		st, err := s.Status(ctx)
		if err != nil || st.IndexedFiles != 0 || st.Symbols != 0 {
			t.Fatalf("%s: Status = (%+v,%v), want empty", label, st, err)
		}
		if _, err := s.FileFacts(ctx, facts.File); !errors.Is(err, index.ErrNotFound) {
			t.Fatalf("%s: FileFacts err = %v, want ErrNotFound", label, err)
		}
		if meta, ok := readMetaRaw(t, path, "schema_version"); !ok || meta != fmt.Sprint(SchemaVersion) {
			t.Fatalf("%s: schema_version = (%q,%v)", label, meta, ok)
		}
	}

	for _, tc := range []struct {
		name  string
		key   string
		value string
	}{
		{"old schema", "schema_version", "0"},
		{"schema v3", "schema_version", "3"},
		{"schema v4", "schema_version", "4"},
		{"old tool", "tool_version", "legacy-tool"},
		{"old extract", "extract_version", "legacy-extract"},
		{"old grammar", "grammar_hash", "legacy-grammar"},
		{"old query", "query_hash", "legacy-query"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTestStore(t, path)
			mustReplaceTest(t, s, facts)
			if err := s.Close(); err != nil {
				t.Fatalf("close: %v", err)
			}
			setMetaRaw(t, path, tc.key, tc.value)
			reopenEmpty(tc.name)
		})
	}

	// Rebuild drops unknown stale tables as well.
	db := openRawDB(t, path)
	if _, err := db.ExecContext(ctx, `CREATE TABLE old_extra (x INTEGER)`); err != nil {
		t.Fatalf("create old_extra: %v", err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO old_extra VALUES (1)`); err != nil {
		t.Fatalf("insert old_extra: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}
	setMetaRaw(t, path, "schema_version", "0")
	reopenEmpty("drop stale tables")
	db = openRawDB(t, path)
	defer db.Close()
	var count int
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE name = 'old_extra'`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old_extra still present: count=%d err=%v", count, err)
	}

	// Future unknown schema version is rejected.
	setMetaRaw(t, path, "schema_version", fmt.Sprint(SchemaVersion+1))
	if s, err := Open(path); err == nil {
		_ = s.Close()
		t.Fatal("Open accepted future schema version")
	} else if !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("future schema Open err = %v, want ErrUnsupportedVersion", err)
	}
	setMetaRaw(t, path, "schema_version", "not-a-number")
	if s, err := Open(path); err == nil {
		_ = s.Close()
		t.Fatal("Open accepted corrupt schema version")
	}

	// Explicit expected versions rebuild on mismatch and persist on match.
	setMetaRaw(t, path, "schema_version", fmt.Sprint(SchemaVersion))
	s := openTestStore(t, path)
	mustReplaceTest(t, s, facts)
	if err := s.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	v2 := Versions{ExtractVersion: "v2", GrammarHash: "g2", QueryHash: "q2"}
	s2, err := Open(path, WithVersions(v2))
	if err != nil {
		t.Fatalf("Open with v2: %v", err)
	}
	if st, err := s2.Status(ctx); err != nil || st.IndexedFiles != 0 {
		t.Fatalf("version mismatch did not rebuild: (%+v,%v)", st, err)
	}
	mustReplaceTest(t, s2, facts)
	if err := s2.Close(); err != nil {
		t.Fatalf("close v2: %v", err)
	}
	s3, err := Open(path, WithVersions(v2))
	if err != nil {
		t.Fatalf("reopen v2: %v", err)
	}
	if st, err := s3.Status(ctx); err != nil || st.IndexedFiles != 1 {
		t.Fatalf("matching versions rebuilt unexpectedly: (%+v,%v)", st, err)
	}
	if err := s3.Close(); err != nil {
		t.Fatalf("close s3: %v", err)
	}
	if meta, ok := readMetaRaw(t, path, "extract_version"); !ok || meta != "v2" {
		t.Fatalf("stored extract_version = (%q,%v), want v2", meta, ok)
	}
}

func TestChunkedWriteAndRollback(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	v1 := testFacts("src/chunk.c", 3)
	mustReplaceTest(t, store, v1)
	mustGen(t, store, 1)

	// More than 900/21 rows forces multiple chunks under the SQLite parameter
	// limit.
	v2 := testFacts("src/chunk.c", 250)
	errInjected := errors.New("injected failure")
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			return errInjected
		}
		return nil
	})
	if err := store.ReplaceFile(ctx, v2); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("ReplaceFile chunk failure err = %v, want injected error", err)
	}
	store.clearHooks()
	mustGen(t, store, 1)
	got, err := store.FileFacts(ctx, v1.File)
	if err != nil {
		t.Fatalf("FileFacts after rollback: %v", err)
	}
	if len(got.Symbols) != len(v1.Symbols) {
		t.Fatalf("after rollback symbols = %d, want %d", len(got.Symbols), len(v1.Symbols))
	}
	if syms, err := store.SymbolsByName(ctx, model.NameSpaceOrdinary, "sym0100"); err != nil || len(syms) != 0 {
		t.Fatalf("rolled-back chunk leaked symbols: %v, %v", syms, err)
	}

	// Failure before commit also rolls back.
	store.setBeforeCommitHook(func() error { return errInjected })
	if err := store.ReplaceFile(ctx, v2); !errors.Is(err, errInjected) {
		store.clearHooks()
		t.Fatalf("ReplaceFile commit hook err = %v, want injected error", err)
	}
	store.clearHooks()
	mustGen(t, store, 1)
	got, err = store.FileFacts(ctx, v1.File)
	if err != nil || len(got.Symbols) != len(v1.Symbols) {
		t.Fatalf("after commit-hook rollback facts = (%d,%v), want %d", len(got.Symbols), err, len(v1.Symbols))
	}

	// Context cancellation during a chunked write also rolls back.
	cancelCtx, cancel := context.WithCancel(ctx)
	store.setBeforeChunkHook(func(table string, chunk int) error {
		if table == "symbols" && chunk == 1 {
			cancel()
		}
		return nil
	})
	err = store.ReplaceFile(cancelCtx, v2)
	store.clearHooks()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("mid-chunk cancel err = %v, want context.Canceled", err)
	}
	mustGen(t, store, 1)
	got, err = store.FileFacts(ctx, v1.File)
	if err != nil || len(got.Symbols) != len(v1.Symbols) {
		t.Fatalf("after cancel rollback facts = (%d,%v), want %d", len(got.Symbols), err, len(v1.Symbols))
	}

	// Without injection the large replace succeeds across chunks.
	mustReplaceTest(t, store, v2)
	mustGen(t, store, 2)
	got, err = store.FileFacts(ctx, v2.File)
	if err != nil || len(got.Symbols) != 250 {
		t.Fatalf("large replace symbols = (%d,%v), want 250", len(got.Symbols), err)
	}
	st, err := store.Status(ctx)
	if err != nil || st.Symbols != 250 || st.Generation != 2 {
		t.Fatalf("Status after large replace = (%+v,%v)", st, err)
	}
}

func explainQuery(t *testing.T, db *sql.DB, query string, args ...any) []string {
	t.Helper()
	rows, err := db.QueryContext(context.Background(), "EXPLAIN QUERY PLAN "+query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v\nquery: %s", err, query)
	}
	defer rows.Close()
	out := make([]string, 0)
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatalf("scan query plan: %v", err)
		}
		out = append(out, detail)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("query plan rows: %v", err)
	}
	return out
}

func planContains(plan []string, sub string) bool {
	for _, line := range plan {
		if strings.Contains(line, sub) {
			return true
		}
	}
	return false
}

func TestQueryPlansUseIndexes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	target := testFacts("inc/target.h", 1)
	mustReplaceTest(t, store, target)
	var firstFile model.FileID
	var firstScope model.ScopeID
	for i := 0; i < 80; i++ {
		path := fmt.Sprintf("src/f%03d.c", i)
		facts := testFacts(path, 5)
		facts.Symbols[0].Name = "shared"
		facts.Symbols[0].QualifiedName = "shared"
		facts.Symbols[0].ID = model.ComputeSymbolID(facts.File, model.SymbolFunction, "shared", "()", facts.Symbols[0].Span, facts.Symbols[0].Span)
		facts.Includes = append(facts.Includes, model.IncludeEdge{
			File:       facts.File,
			Line:       1,
			Raw:        `"inc/target.h"`,
			RawNorm:    "inc/target.h",
			TailKey:    "target.h",
			Form:       model.IncludeQuoted,
			Resolved:   target.File,
			Resolution: model.ResolutionExact,
			Guard:      model.NoGuard,
		})
		mustReplaceTest(t, store, facts)
		if i == 0 {
			firstFile = facts.File
			firstScope = facts.Symbols[0].Scope
		}
	}
	db := store.readerDB()
	ctx2 := context.Background()
	var nameID int64
	if err := db.QueryRowContext(ctx2, queryNameID, "shared").Scan(&nameID); err != nil {
		t.Fatalf("name lookup: %v", err)
	}

	type planCase struct {
		name  string
		query string
		args  []any
		want  []string
	}
	cases := []planCase{
		{"nameID", queryNameID, []any{"shared"}, []string{"names"}},
		{"symbolsByName", querySymbolsByName, []any{nameID, int(model.NameSpaceOrdinary)}, []string{"symbols_by_name"}},
		{"symbolsInScope", querySymbolsInScope, []any{int64(firstScope)}, []string{"symbols_by_scope"}},
		{"symbolsByFile", querySymbolsByFile, []any{int64(firstFile)}, []string{"symbols_by_file"}},
		{"includesByFile", queryIncludesByFile, []any{int64(firstFile)}, []string{"includes_by_file"}},
		{"includesByTail", queryIncludesByTail, []any{"target.h"}, []string{"includes_by_tail"}},
		{"includesByRawNorm", queryIncludesByRaw, []any{"inc/target.h"}, []string{"includes_by_raw"}},
		{"includers", queryIncluders, []any{int64(target.File)}, []string{"includes_by_target"}},
		{"scopesByFile", queryScopesByFile, []any{int64(firstFile)}, []string{"scopes_by_file"}},
		{"macrosByFile", queryMacrosByFile, []any{int64(firstFile)}, []string{"macros_by_file"}},
		{"guardsByFile", queryGuardsByFile, []any{int64(firstFile)}, []string{"guards USING"}},
		{"fileByID", queryFileByID, []any{int64(firstFile)}, []string{"files USING INTEGER PRIMARY KEY"}},
		{"fileByPath", queryFileByPath, []any{"src/f000.c"}, []string{"files USING"}},
		{"macroSetMacros", queryMacroSetMacros, []any{int64(1)}, []string{"macro_set_macros"}},
		{"occurrencesByFile", queryOccurrencesByFile, []any{int64(firstFile)}, []string{"PRIMARY KEY"}},
		{"occurrencesByName", queryOccurrencesByName, []any{nameID, int(model.NameSpaceOrdinary), int64(0), int64(0), 10}, []string{"occurrences_by_name"}},
		{"unresolvedIncludeFiles", queryUnresolvedIncludeFiles, nil, []string{"includes_by_target"}},
		{"cleanupNamesSymbols", `SELECT id FROM names WHERE id IN (?) AND NOT EXISTS (SELECT 1 FROM symbols WHERE name_id = names.id)`, []any{nameID}, []string{"symbols_by_name"}},
		{"cleanupNamesOccurrences", `SELECT id FROM names WHERE id IN (?) AND NOT EXISTS (SELECT 1 FROM occurrences WHERE name_id = names.id)`, []any{nameID}, []string{"occurrences_by_name"}},
	}
	for _, tc := range cases {
		plan := explainQuery(t, db, tc.query, tc.args...)
		if !planContains(plan, tc.want[0]) {
			t.Errorf("%s plan %v does not contain %q", tc.name, plan, tc.want[0])
		}
		for _, line := range plan {
			if strings.HasPrefix(line, "SCAN ") {
				t.Errorf("%s plan has full scan: %v", tc.name, plan)
			}
		}
	}
}

func TestCorruptDatabases(t *testing.T) {
	ctx := context.Background()
	t.Run("garbage header", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "garbage.db")
		if err := os.WriteFile(path, bytes.Repeat([]byte{0x5a}, 256), 0o600); err != nil {
			t.Fatalf("write garbage: %v", err)
		}
		if s, err := Open(path); err == nil {
			_ = s.Close()
			t.Fatal("Open accepted garbage database")
		}
	})
	t.Run("truncated", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "truncated.db")
		s := openTestStore(t, path)
		mustReplaceTest(t, s, testFacts("src/a.c", 20))
		if err := s.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read db: %v", err)
		}
		if err := os.WriteFile(path, data[:len(data)/2], 0o600); err != nil {
			t.Fatalf("truncate db: %v", err)
		}
		if s, err := Open(path); err == nil {
			defer s.Close()
			// A rebuild path is acceptable if the store remains usable.
			if _, err := s.Generation(ctx); err != nil {
				t.Fatalf("truncated DB opened but unusable: %v", err)
			}
		}
	})
	t.Run("missing WAL", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "withwal.db")
		s, err := Open(path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		facts := testFacts("src/wal.c", 10)
		mustReplaceTest(t, s, facts)
		copyPath := filepath.Join(t.TempDir(), "copy.db")
		data, err := os.ReadFile(path)
		if err != nil {
			_ = s.Close()
			t.Fatalf("read main db: %v", err)
		}
		if err := os.WriteFile(copyPath, data, 0o600); err != nil {
			_ = s.Close()
			t.Fatalf("write copy: %v", err)
		}
		if err := s.Close(); err != nil {
			t.Fatalf("close original: %v", err)
		}
		copied, err := Open(copyPath)
		if err != nil {
			return
		}
		defer copied.Close()
		// If it opens, it must not silently expose facts that lived only in the
		// missing WAL.
		if _, err := copied.FileFacts(ctx, facts.File); !errors.Is(err, index.ErrNotFound) {
			t.Fatalf("missing WAL exposed facts: err=%v", err)
		}
	})
	t.Run("bad page", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "badpage.db")
		s := openTestStore(t, path)
		mustReplaceTest(t, s, testFacts("src/a.c", 40))
		if err := s.Close(); err != nil {
			t.Fatalf("close: %v", err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read db: %v", err)
		}
		if len(data) < 4096 {
			t.Fatalf("db too small: %d", len(data))
		}
		for i := 100; i < 200 && i < len(data); i++ {
			data[i] ^= 0xff
		}
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatalf("write bad page: %v", err)
		}
		s2, err := Open(path)
		if err != nil {
			return
		}
		defer s2.Close()
		// If Open rebuilt or tolerated the damage, subsequent operations must
		// still return errors rather than panicking.
		_, _ = s2.FileFacts(ctx, model.FileID(1))
	})
}

func TestIntegrityAndForeignKeyChecks(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	target := testFacts("inc/target.h", 2)
	includer := testFacts("src/a.c", 3)
	includer.Includes = append(includer.Includes, model.IncludeEdge{
		File:       includer.File,
		Line:       1,
		Raw:        `"inc/target.h"`,
		RawNorm:    "inc/target.h",
		TailKey:    "target.h",
		Form:       model.IncludeQuoted,
		Resolved:   target.File,
		Resolution: model.ResolutionExact,
		Guard:      model.NoGuard,
	})
	mustReplaceTest(t, store, target)
	mustReplaceTest(t, store, includer)
	if err := store.DeleteFile(ctx, target.File); err != nil {
		t.Fatalf("delete target: %v", err)
	}
	mustReplaceTest(t, store, includer)

	conn, err := store.writerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("writer conn: %v", err)
	}
	defer conn.Close()
	var integrity string
	if err := conn.QueryRowContext(ctx, `PRAGMA integrity_check`).Scan(&integrity); err != nil {
		t.Fatalf("integrity_check: %v", err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q, want ok", integrity)
	}
	rows, err := conn.QueryContext(ctx, `PRAGMA foreign_key_check`)
	if err != nil {
		t.Fatalf("foreign_key_check: %v", err)
	}
	defer rows.Close()
	if rows.Next() {
		var table string
		var rowid any
		var parent string
		var fkid int
		_ = rows.Scan(&table, &rowid, &parent, &fkid)
		t.Fatalf("foreign_key_check reported violation: table=%s parent=%s", table, parent)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("foreign_key_check rows: %v", err)
	}
	var occurrences, relations int
	if err := conn.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM occurrences), (SELECT COUNT(*) FROM relations)`).Scan(&occurrences, &relations); err != nil {
		t.Fatalf("reserved tables: %v", err)
	}
	if occurrences != 0 || relations != 0 {
		t.Fatalf("reserved tables written: occurrences=%d relations=%d", occurrences, relations)
	}
}

func TestDeleteFileCascadesAllFactTables(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	facts := testFacts("src/cascade.c", 4)
	facts.Macros = append(facts.Macros, model.Macro{
		File:     facts.File,
		Name:     "VALUE",
		Body:     "1",
		BodySpan: model.Span{Start: 1, End: 2},
		Class:    model.MacroConstant,
		Guard:    model.NoGuard,
		Span:     model.Span{Start: 0, End: 3},
	})
	facts.Guards = append(facts.Guards, model.Guard{
		Parent:   model.NoGuard,
		Kind:     model.GuardIfndef,
		CondText: "CASCADE_H",
		Span:     model.Span{Start: 0, End: 10},
		Region:   model.Span{Start: 10, End: 100},
		State:    model.GuardActive,
	})
	facts.Includes = append(facts.Includes, model.IncludeEdge{
		File:       facts.File,
		Line:       1,
		Raw:        `"cascade.h"`,
		RawNorm:    "cascade.h",
		TailKey:    "cascade.h",
		Form:       model.IncludeQuoted,
		Resolution: model.ResolutionUnresolved,
		Guard:      model.NoGuard,
	})
	mustReplaceTest(t, store, facts)
	mustGen(t, store, 1)

	countRows := func(query string, args ...any) int {
		t.Helper()
		var n int
		if err := store.readerDB().QueryRowContext(ctx, query, args...).Scan(&n); err != nil {
			t.Fatalf("count query %q: %v", query, err)
		}
		return n
	}
	if n := countRows(`SELECT COUNT(*) FROM files WHERE id = ?`, int64(facts.File)); n != 1 {
		t.Fatalf("files rows = %d, want 1", n)
	}
	for _, table := range []string{"symbols", "scopes", "macros", "guards", "includes"} {
		if n := countRows(`SELECT COUNT(*) FROM `+table+` WHERE file_id = ?`, int64(facts.File)); n == 0 {
			t.Fatalf("%s rows before delete = 0, want > 0", table)
		}
	}
	if n := countRows(`SELECT COUNT(*) FROM names`); n == 0 {
		t.Fatal("names rows before delete = 0, want > 0")
	}

	if err := store.DeleteFile(ctx, facts.File); err != nil {
		t.Fatalf("DeleteFile: %v", err)
	}
	mustGen(t, store, 2)
	if n := countRows(`SELECT COUNT(*) FROM files WHERE id = ?`, int64(facts.File)); n != 0 {
		t.Fatalf("files rows after delete = %d, want 0", n)
	}
	for _, table := range []string{"symbols", "scopes", "macros", "guards", "includes", "file_flags"} {
		if n := countRows(`SELECT COUNT(*) FROM `+table+` WHERE file_id = ?`, int64(facts.File)); n != 0 {
			t.Fatalf("%s rows after delete = %d, want 0", table, n)
		}
	}
	if n := countRows(`SELECT COUNT(*) FROM names`); n != 0 {
		t.Fatalf("names rows after delete = %d, want 0", n)
	}
	// Deleting the missing file again is a no-op and does not bump generation.
	if err := store.DeleteFile(ctx, facts.File); err != nil {
		t.Fatalf("second DeleteFile: %v", err)
	}
	mustGen(t, store, 2)
}

func checkpointTruncate(t *testing.T, db *sql.DB) (busy, logFrames, checkpointed int) {
	t.Helper()
	row := db.QueryRowContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
	if err := row.Scan(&busy, &logFrames, &checkpointed); err != nil {
		t.Fatalf("wal_checkpoint(TRUNCATE): %v", err)
	}
	return busy, logFrames, checkpointed
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func TestWALReaderConsistencyAndCheckpoint(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	fa := testFacts("src/a.c", 2)
	mustReplaceTest(t, store, fa)
	mustGen(t, store, 1)

	// Pin a read snapshot on one reader connection.
	rconn, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn: %v", err)
	}
	rtx, err := rconn.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatalf("begin read tx: %v", err)
	}
	var genBefore string
	if err := rtx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'generation'`).Scan(&genBefore); err != nil {
		t.Fatalf("pinned read generation: %v", err)
	}
	if genBefore != "1" {
		t.Fatalf("pinned read generation = %q, want 1", genBefore)
	}

	// A writer can commit while a reader pins the old snapshot.
	fb := testFacts("src/b.c", 3)
	mustReplaceTest(t, store, fb)
	mustGen(t, store, 2)

	// The pinned snapshot still sees the old generation.
	var genPinned string
	if err := rtx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'generation'`).Scan(&genPinned); err != nil {
		t.Fatalf("pinned second read: %v", err)
	}
	if genPinned != "1" {
		t.Fatalf("pinned snapshot generation = %q, want 1", genPinned)
	}
	// A new read sees the committed generation.
	mustGen(t, store, 2)

	// Passive checkpoint does not block and reports the pinned WAL.
	wconn, err := store.writerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("writer conn: %v", err)
	}
	var busy, logFrames, checkpointed int
	if err := wconn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(PASSIVE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		_ = wconn.Close()
		t.Fatalf("passive checkpoint: %v", err)
	}
	if logFrames <= 0 {
		_ = wconn.Close()
		t.Fatalf("passive checkpoint log frames = %d, want > 0", logFrames)
	}
	// Release the checked-out writer connection; the writer pool has a single
	// connection and the checks below need it.
	if err := wconn.Close(); err != nil {
		t.Fatalf("close writer conn: %v", err)
	}

	if err := rtx.Rollback(); err != nil {
		t.Fatalf("rollback read tx: %v", err)
	}
	if err := rconn.Close(); err != nil {
		t.Fatalf("close reader conn: %v", err)
	}

	// After the reader releases its snapshot, a truncating checkpoint succeeds.
	busy, _, _ = checkpointTruncate(t, store.writerDB())
	if busy != 0 {
		t.Fatalf("truncating checkpoint busy = %d, want 0", busy)
	}
	walPath := path + "-wal"
	if size := fileSize(walPath); size != 0 {
		t.Fatalf("WAL size after truncate = %d, want 0", size)
	}

	// WAL growth stays bounded by autocheckpoint before truncation.
	for i := 0; i < 20; i++ {
		f := testFacts("src/b.c", 8)
		f.ContentHash = testHash(fmt.Sprintf("content:b:%d", i))
		mustReplaceTest(t, store, f)
	}
	pageSize := pragmaInt(t, store.writerDB(), "page_size")
	bound := int64(pageSize) * 4000
	if size := fileSize(walPath); size > bound+int64(pageSize)*4 {
		t.Fatalf("WAL size %d exceeds autocheckpoint bound %d", size, bound)
	}
	if busy, _, _ := checkpointTruncate(t, store.writerDB()); busy != 0 {
		t.Fatalf("final truncating checkpoint busy = %d", busy)
	}
}

func TestBusyLockAndCancel(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	fa := testFacts("src/a.c", 2)
	mustReplaceTest(t, store, fa)
	mustGen(t, store, 1)

	external := openRawDB(t, path)
	defer external.Close()
	conn, err := external.Conn(ctx)
	if err != nil {
		t.Fatalf("external conn: %v", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
		t.Fatalf("external begin immediate: %v", err)
	}

	canceled, cancel := context.WithCancel(ctx)
	cancel()
	fb := testFacts("src/b.c", 2)
	errCh := make(chan error, 1)
	go func() { errCh <- store.ReplaceFile(canceled, fb) }()
	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled write err = %v, want context.Canceled", err)
	}
	// A write waiting on the external lock honors cancellation of its context.
	waitCtx, waitCancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer waitCancel()
	waitCh := make(chan error, 1)
	go func() { waitCh <- store.ReplaceFile(waitCtx, fb) }()
	select {
	case err := <-waitCh:
		if !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
			t.Fatalf("lock-wait write err = %v, want context deadline/cancel", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("ReplaceFile did not honor context cancellation while waiting for the write lock")
	}
	mustGen(t, store, 1)
	if _, err := store.FileFacts(ctx, fb.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("lock-wait canceled write leaked file: %v", err)
	}
	if _, err := conn.ExecContext(ctx, `ROLLBACK`); err != nil {
		t.Fatalf("external rollback: %v", err)
	}
	mustGen(t, store, 1)
	if _, err := store.FileFacts(ctx, fb.File); !errors.Is(err, index.ErrNotFound) {
		t.Fatalf("canceled write leaked file: %v", err)
	}
	// After the external lock is released the writer proceeds normally.
	mustReplaceTest(t, store, fb)
	mustGen(t, store, 2)
}

func TestConcurrentReadWriteRace(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	files := []string{"src/w0.c", "src/w1.c", "src/w2.c", "src/w3.c"}
	for _, p := range files {
		mustReplaceTest(t, store, testFacts(p, 4))
	}
	start := make(chan struct{})
	errCh := make(chan error, 16)
	var wg sync.WaitGroup
	const writerIters = 10
	for _, p := range files {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			for i := 0; i < writerIters; i++ {
				f := testFacts(p, 4)
				f.ContentHash = testHash(fmt.Sprintf("%s:%d", p, i))
				if err := store.ReplaceFile(ctx, f); err != nil {
					errCh <- fmt.Errorf("writer %s iter %d: %w", p, i, err)
					return
				}
			}
		}()
	}
	readers := 4
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(r int) {
			defer wg.Done()
			<-start
			for i := 0; i < writerIters; i++ {
				if _, err := store.Generation(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := store.Status(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := store.AllFiles(ctx); err != nil {
					errCh <- err
					return
				}
				if _, err := store.FileFacts(ctx, model.ComputeFileID(files[i%len(files)])); err != nil {
					errCh <- err
					return
				}
				if _, err := store.SymbolsByName(ctx, model.NameSpaceOrdinary, "sym0000"); err != nil {
					errCh <- err
					return
				}
				if _, err := store.Includes(ctx, model.ComputeFileID(files[r%len(files)])); err != nil {
					errCh <- err
					return
				}
			}
		}(r)
	}
	close(start)
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent op: %v", err)
		}
	}
	mustGen(t, store, uint64(len(files)*(writerIters+1)))
	st, err := store.Status(ctx)
	if err != nil {
		t.Fatalf("final Status: %v", err)
	}
	if st.IndexedFiles != len(files) || st.Symbols != int64(len(files)*4) {
		t.Fatalf("final Status = %+v", st)
	}
}

func TestCloseClosesAllConnections(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	mustReplaceTest(t, store, testFacts("src/a.c", 2))
	// Warm both reader connections.
	c1, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn 1: %v", err)
	}
	c2, err := store.readerDB().Conn(ctx)
	if err != nil {
		t.Fatalf("reader conn 2: %v", err)
	}
	if err := c1.Close(); err != nil {
		t.Fatalf("close c1: %v", err)
	}
	if err := c2.Close(); err != nil {
		t.Fatalf("close c2: %v", err)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := store.writerDB().Stats().OpenConnections; got != 0 {
		t.Fatalf("writer open connections after Close = %d", got)
	}
	if got := store.readerDB().Stats().OpenConnections; got != 0 {
		t.Fatalf("reader open connections after Close = %d", got)
	}
	if err := store.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	for i := 0; i < 3; i++ {
		s, err := Open(path)
		if err != nil {
			t.Fatalf("reopen %d: %v", i, err)
		}
		mustGen(t, s, 1)
		if err := s.Close(); err != nil {
			t.Fatalf("close %d: %v", i, err)
		}
		if got := s.writerDB().Stats().OpenConnections; got != 0 {
			t.Fatalf("reopen %d writer open connections = %d", i, got)
		}
		if got := s.readerDB().Stats().OpenConnections; got != 0 {
			t.Fatalf("reopen %d reader open connections = %d", i, got)
		}
	}
}

func TestPathKeyAndNameCase(t *testing.T) {
	ctx := context.Background()
	t.Run("windows folding only affects path_key", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "index.db")
		store := openTestStore(t, path, WithPathKey(strings.ToLower))
		facts := testFacts("Src/Foo.h", 0)
		fs := model.Scope{ID: model.ComputeScopeID(facts.File, model.ScopeFile, "", model.Span{Start: 0, End: 1000}), Kind: model.ScopeFile, Span: model.Span{Start: 0, End: 1000}}
		facts.Scopes = append(facts.Scopes, fs)
		for i, name := range []string{"Foo", "foo"} {
			start := uint32(10 + i*20)
			span := model.Span{Start: start, End: start + 10}
			facts.Symbols = append(facts.Symbols, model.Symbol{
				ID:            model.ComputeSymbolID(facts.File, model.SymbolVariable, name, "", span, span),
				File:          facts.File,
				Name:          name,
				QualifiedName: name,
				Kind:          model.SymbolVariable,
				NS:            model.NameSpaceOrdinary,
				Scope:         fs.ID,
				Span:          span,
				NameSpan:      span,
				Type:          model.Type{Kind: model.TBuiltin, Name: "int"},
				Flags:         model.FlagDefinition,
				Linkage:       model.LinkageExternal,
				Origin:        model.OriginSyntactic,
				Guard:         model.NoGuard,
			})
		}
		mustReplaceTest(t, store, facts)
		for _, queryPath := range []string{"Src/Foo.h", "src/foo.h", "SRC/FOO.H"} {
			id, ok, err := store.FileByPath(ctx, queryPath)
			if err != nil || !ok || id != facts.File {
				t.Fatalf("FileByPath(%q) = (%d,%v,%v), want (%d,true,nil)", queryPath, id, ok, err, facts.File)
			}
		}
		got := func(ns model.NameSpace, name string) []model.Symbol {
			syms, err := store.SymbolsByName(ctx, ns, name)
			if err != nil {
				t.Fatalf("SymbolsByName(%v,%q): %v", ns, name, err)
			}
			return syms
		}
		if syms := got(model.NameSpaceOrdinary, "Foo"); len(syms) != 1 || syms[0].Name != "Foo" {
			t.Fatalf("SymbolsByName Foo = %#v", syms)
		}
		if syms := got(model.NameSpaceOrdinary, "foo"); len(syms) != 1 || syms[0].Name != "foo" {
			t.Fatalf("SymbolsByName foo = %#v", syms)
		}
		if syms := got(model.NameSpaceOrdinary, "FOO"); len(syms) != 0 {
			t.Fatalf("SymbolsByName FOO = %#v, want empty", syms)
		}
		var names, folds int
		if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names WHERE text = 'Foo'`).Scan(&names); err != nil {
			t.Fatalf("names count: %v", err)
		}
		if names != 1 {
			t.Fatalf("names intern count for Foo = %d, want 1", names)
		}
		if err := store.readerDB().QueryRowContext(ctx, `SELECT COUNT(*) FROM names WHERE text = 'Foo' AND fold = 'foo'`).Scan(&folds); err != nil {
			t.Fatalf("names fold: %v", err)
		}
		if folds != 1 {
			t.Fatalf("names fold mismatch: %d", folds)
		}
	})
	t.Run("identity path_key is case sensitive", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "index.db")
		store := openTestStore(t, path, WithPathKey(func(p string) string { return p }))
		facts := testFacts("Src/Foo.h", 1)
		mustReplaceTest(t, store, facts)
		if _, ok, err := store.FileByPath(ctx, "src/foo.h"); err != nil || ok {
			t.Fatalf("identity path_key matched wrong case: ok=%v err=%v", ok, err)
		}
		if id, ok, err := store.FileByPath(ctx, "Src/Foo.h"); err != nil || !ok || id != facts.File {
			t.Fatalf("identity path_key exact = (%d,%v,%v)", id, ok, err)
		}
	})
}

func TestDBSizeSanity(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")
	store := openTestStore(t, path)
	base := testFacts("src/churn.c", 60)
	mustReplaceTest(t, store, base)
	if busy, _, _ := checkpointTruncate(t, store.writerDB()); busy != 0 {
		t.Fatalf("checkpoint busy = %d", busy)
	}
	size1 := fileSize(path)
	if size1 == 0 {
		t.Fatal("database file missing after initial write")
	}
	for i := 0; i < 30; i++ {
		f := testFacts("src/churn.c", 60)
		for j := range f.Symbols {
			name := fmt.Sprintf("edit%d_%04d", i, j)
			f.Symbols[j].Name = name
			f.Symbols[j].QualifiedName = name
			f.Symbols[j].ID = model.ComputeSymbolID(f.File, model.SymbolFunction, name, "()", f.Symbols[j].Span, f.Symbols[j].Span)
		}
		f.ContentHash = testHash(fmt.Sprintf("churn:%d", i))
		mustReplaceTest(t, store, f)
	}
	if busy, _, _ := checkpointTruncate(t, store.writerDB()); busy != 0 {
		t.Fatalf("final checkpoint busy = %d", busy)
	}
	if size := fileSize(path + "-wal"); size != 0 {
		t.Fatalf("WAL size after truncate = %d, want 0", size)
	}
	size2 := fileSize(path)
	limit := size1*3 + 128*1024
	if size2 > limit {
		t.Fatalf("database grew from %d to %d bytes (limit %d) after repeated edits", size1, size2, limit)
	}
	st, err := store.Status(ctx)
	if err != nil || st.IndexedFiles != 1 || st.Symbols != 60 {
		t.Fatalf("Status after churn = (%+v,%v)", st, err)
	}
}

// TestV2MigrationOccurrencesByName crafts a genuine schema-v2 database with
// the old occurrences.name TEXT column, reopens it with the current code and
// asserts the rebuild-to-v3 migration leaves by-name occurrence lookup
// working. The v2 facts themselves are dropped by the rebuild (same contract
// as every version bump); the assertion is that v3 lookups are usable and
// consistent after re-indexing the same facts.
func TestV2MigrationOccurrencesByName(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "index.db")

	// Build a v2 store and populate it with occurrence facts.
	store := openTestStore(t, path)
	facts := testFacts("src/mig.c", 2)
	facts.Occurrences = append(facts.Occurrences,
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 100, End: 104}, Name: "carry", Kind: model.OccurrenceIdent, NS: model.NameSpaceOrdinary},
		model.SymbolOccurrence{File: facts.File, Span: model.Span{Start: 110, End: 114}, Name: "carry", Kind: model.OccurrenceCall, NS: model.NameSpaceOrdinary, Args: 1},
	)
	mustReplaceTest(t, store, facts)
	if err := store.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	// Downgrade meta to v2 and restore the old occurrences shape so Open
	// exercises the same inspectMeta path a real v2 database hits.
	db := openRawDB(t, path)
	if _, err := db.ExecContext(ctx, `DROP INDEX occurrences_by_name`); err != nil {
		t.Fatalf("drop v3 index: %v", err)
	}
	for _, stmt := range []string{
		`CREATE TABLE occurrences_v2 (id INTEGER PRIMARY KEY, file_id INTEGER NOT NULL, file_order INTEGER NOT NULL, span_start INTEGER NOT NULL, span_end INTEGER NOT NULL, name TEXT NOT NULL, kind INTEGER NOT NULL, ns INTEGER NOT NULL, args INTEGER NOT NULL, write INTEGER NOT NULL, guard INTEGER NOT NULL)`,
		`INSERT INTO occurrences_v2 SELECT ROW_NUMBER() OVER (ORDER BY o.file_id, o.file_order), o.file_id, o.file_order, o.span_start, o.span_end, n.text, o.kind, o.ns, o.args, o.write, o.guard FROM occurrences o JOIN names n ON n.id = o.name_id`,
		`DROP TABLE occurrences`,
		`ALTER TABLE occurrences_v2 RENAME TO occurrences`,
		`CREATE INDEX occurrences_by_file ON occurrences(file_id, file_order)`,
	} {
		if _, err := db.ExecContext(ctx, stmt); err != nil {
			t.Fatalf("reshape to v2 (%s): %v", stmt, err)
		}
	}
	if _, err := db.ExecContext(ctx, `UPDATE meta SET value = '2' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("downgrade schema_version: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close raw: %v", err)
	}

	migrated := openTestStore(t, path)
	if meta, ok := readMetaRaw(t, path, "schema_version"); !ok || meta != fmt.Sprint(SchemaVersion) {
		t.Fatalf("schema_version after migration = (%q,%v), want %d", meta, ok, SchemaVersion)
	}
	// The rebuild drops stale facts (established rebuild contract) but leaves
	// a fully usable v3 store: re-index and assert by-name lookup works.
	mustReplaceTest(t, migrated, facts)
	page, err := migrated.OccurrencesByName(ctx, model.NameSpaceOrdinary, "carry", 1, index.OccurrenceCursor{})
	if err != nil {
		t.Fatalf("OccurrencesByName: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Name != "carry" || page.Items[0].Span.Start != 100 {
		t.Fatalf("first page = %#v", page.Items)
	}
	if !page.Next.Valid {
		t.Fatal("first page cursor should be valid")
	}
	rest, err := migrated.OccurrencesByName(ctx, model.NameSpaceOrdinary, "carry", 100, page.Next)
	if err != nil {
		t.Fatalf("second page: %v", err)
	}
	if len(rest.Items) != 1 || rest.Items[0].Kind != model.OccurrenceCall || rest.Next.Valid {
		t.Fatalf("second page = %#v next=%+v", rest.Items, rest.Next)
	}
	if err := migrated.Close(); err != nil {
		t.Fatalf("close migrated: %v", err)
	}
}
