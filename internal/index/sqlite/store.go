package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const maxSQLiteParams = 900

const (
	// maxCachedStmts bounds the per-store prepared statement cache. When the
	// limit is reached the cache is cleared and rebuilt on demand.
	maxCachedStmts = 512
	// rollbackTimeout bounds the independent context used to roll back a
	// failed transaction and to discard a broken writer connection.
	rollbackTimeout = 5 * time.Second
)

// writeTx adapts the single writer connection for explicit BEGIN IMMEDIATE /
// COMMIT / ROLLBACK transactions. Every statement is cached by its full SQL
// text so repeated writes do not recompile SQL on each call.
type writeTx struct {
	s *Store
}

func (tx *writeTx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	stmt, err := tx.s.cachedStmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return stmt.ExecContext(ctx, args...)
}

func (tx *writeTx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	stmt, err := tx.s.cachedStmt(ctx, query)
	if err != nil {
		return nil, err
	}
	return stmt.QueryContext(ctx, args...)
}

func (tx *writeTx) QueryRowContext(ctx context.Context, query string, args ...any) rowScanner {
	stmt, err := tx.s.cachedStmt(ctx, query)
	if err != nil {
		return errorRow{err: err}
	}
	return stmt.QueryRowContext(ctx, args...)
}

type errorRow struct{ err error }

func (r errorRow) Scan(dest ...any) error { return r.err }

// ReplaceFile atomically replaces all facts for facts.File in one immediate
// transaction and bumps the generation on success.
func (s *Store) ReplaceFile(ctx context.Context, facts model.FileFacts) error {
	if err := validateFacts(facts); err != nil {
		return err
	}
	if s.closed.Load() {
		return index.ErrClosed
	}
	return s.replaceFiles(ctx, []model.FileFacts{facts})
}

// ReplaceFiles atomically replaces all facts in files in one immediate
// transaction. Candidate names and unreferenced macro sets are cleaned once at
// the end of the transaction and the generation is bumped once for the batch.
func (s *Store) ReplaceFiles(ctx context.Context, files []model.FileFacts) error {
	for _, facts := range files {
		if err := validateFacts(facts); err != nil {
			return err
		}
	}
	if s.closed.Load() {
		return index.ErrClosed
	}
	if len(files) == 0 {
		return nil
	}
	return s.replaceFiles(ctx, files)
}

// replaceFiles interns all symbol and occurrence names for the batch up front
// and then applies each file's facts in the same transaction.
func (s *Store) replaceFiles(ctx context.Context, files []model.FileFacts) error {
	indexedAt := s.now().UnixNano()
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		nameIDs, err := internNamesBatch(ctx, tx, collectBatchNames(files), s.hooks.beforeChunk)
		if err != nil {
			return err
		}
		cand := newCleanupCandidates()
		for _, facts := range files {
			pathKey := s.pathKey(facts.Path)
			if err := s.applyFileFactsTx(ctx, tx, indexedAt, facts, pathKey, cand, nameIDs); err != nil {
				return err
			}
		}
		if err := s.finalizeCandidatesTx(ctx, tx, cand); err != nil {
			return err
		}
		return bumpGeneration(ctx, tx)
	})
}

// applyFileFactsTx performs the single-file write step shared by ReplaceFile
// and ReplaceFiles: it resolves path conflicts, clears the file's old facts,
// writes the new facts and collects candidate names and macro sets for
// deferred cleanup. It does not clean names or bump the generation.
func (s *Store) applyFileFactsTx(ctx context.Context, tx *writeTx, indexedAt int64, facts model.FileFacts, pathKey string, cand *cleanupCandidates, nameIDs map[string]int64) error {
	var existingPathID int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM files WHERE path_key = ?`, pathKey).Scan(&existingPathID)
	switch {
	case err == nil:
		if model.FileID(existingPathID) != facts.File {
			if err := deleteFileTx(ctx, tx, model.FileID(existingPathID), cand); err != nil {
				return err
			}
		}
	case errors.Is(err, sql.ErrNoRows):
	default:
		return err
	}
	if err := collectFileCandidates(ctx, tx, facts.File, cand); err != nil {
		return err
	}
	if err := deleteFactsTx(ctx, tx, facts.File); err != nil {
		return err
	}
	macroSetID, ownMacros, err := s.prepareMacros(ctx, tx, facts, s.hooks.beforeChunk)
	if err != nil {
		return err
	}
	if err := upsertFileRow(ctx, tx, indexedAt, facts, pathKey, macroSetID); err != nil {
		return err
	}
	if err := insertOwnMacros(ctx, tx, facts.File, ownMacros, s.hooks.beforeChunk); err != nil {
		return err
	}
	if err := insertSymbols(ctx, tx, facts, nameIDs, s.hooks.beforeChunk); err != nil {
		return err
	}
	if err := insertScopes(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
		return err
	}
	if err := insertGuards(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
		return err
	}
	if err := insertIncludes(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
		return err
	}
	return insertOccurrences(ctx, tx, facts, nameIDs, s.hooks.beforeChunk)
}

func validateFacts(facts model.FileFacts) error {
	if facts.File == 0 {
		return fmt.Errorf("index/sqlite: replace file: zero file id: %w", model.ErrInvalid)
	}
	if facts.Path == "" {
		return fmt.Errorf("index/sqlite: replace file %d: empty path: %w", facts.File, model.ErrInvalid)
	}
	return nil
}

func upsertFileRow(ctx context.Context, tx *writeTx, indexedAt int64, facts model.FileFacts, pathKey string, macroSetID sql.NullInt64) error {
	caveats, err := json.Marshal(facts.Caveats)
	if err != nil {
		return fmt.Errorf("index/sqlite: encode caveats: %w", err)
	}
	var macroSet any
	if macroSetID.Valid {
		macroSet = macroSetID.Int64
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO files (
  id, path, path_key, lang, size, mtime_ns, content_hash, flags_hash,
  extract_version, grammar_hash, query_hash, indexed_at,
  parse_errors, parse_stopped, caveats, macro_set_id
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  path = excluded.path,
  path_key = excluded.path_key,
  lang = excluded.lang,
  size = excluded.size,
  mtime_ns = excluded.mtime_ns,
  content_hash = excluded.content_hash,
  flags_hash = excluded.flags_hash,
  extract_version = excluded.extract_version,
  grammar_hash = excluded.grammar_hash,
  query_hash = excluded.query_hash,
  indexed_at = excluded.indexed_at,
  parse_errors = excluded.parse_errors,
  parse_stopped = excluded.parse_stopped,
  caveats = excluded.caveats,
  macro_set_id = excluded.macro_set_id`,
		int64(facts.File), facts.Path, pathKey, int(facts.Lang),
		facts.Size, facts.MtimeNS,
		facts.ContentHash[:], facts.FlagsHash[:],
		facts.ExtractVersion, facts.GrammarHash, facts.QueryHash, indexedAt,
		facts.ParseErrors, boolInt(facts.ParseStopped), string(caveats), macroSet,
	)
	if err != nil {
		return fmt.Errorf("index/sqlite: write file %d: %w", facts.File, err)
	}
	return nil
}

// DeleteFile removes a file and its facts, cascading to symbols, macros,
// includes and guards. Incoming raw include rows from other files are kept
// with resolved_file_id cleared and resolution reset to unresolved.
func (s *Store) DeleteFile(ctx context.Context, id model.FileID) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM files WHERE id = ?`, int64(id)).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		cand := newCleanupCandidates()
		if err := deleteFileTx(ctx, tx, id, cand); err != nil {
			return err
		}
		if err := s.finalizeCandidatesTx(ctx, tx, cand); err != nil {
			return err
		}
		return bumpGeneration(ctx, tx)
	})
}

func deleteFactsTx(ctx context.Context, tx *writeTx, id model.FileID) error {
	tables := []string{"symbols", "scopes", "macros", "guards", "includes", "occurrences", "file_flags"}
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE file_id = ?", int64(id)); err != nil {
			return fmt.Errorf("index/sqlite: clear %s for file %d: %w", table, id, err)
		}
	}
	return nil
}

func deleteFileTx(ctx context.Context, tx *writeTx, id model.FileID, cand *cleanupCandidates) error {
	if err := collectFileCandidates(ctx, tx, id, cand); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE includes SET resolved_file_id = NULL, resolution = ? WHERE resolved_file_id = ?`, int(model.ResolutionUnresolved), int64(id)); err != nil {
		return fmt.Errorf("index/sqlite: detach include edges for file %d: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, int64(id)); err != nil {
		return fmt.Errorf("index/sqlite: delete file %d: %w", id, err)
	}
	return nil
}

// cleanupCandidates collects name ids and macro set ids that may become
// unreferenced after a file is replaced or deleted. Cleanup runs once at the
// end of the transaction.
type cleanupCandidates struct {
	names     map[int64]struct{}
	macroSets map[int64]struct{}
}

func newCleanupCandidates() *cleanupCandidates {
	return &cleanupCandidates{
		names:     make(map[int64]struct{}),
		macroSets: make(map[int64]struct{}),
	}
}

func (c *cleanupCandidates) addName(id int64)     { c.names[id] = struct{}{} }
func (c *cleanupCandidates) addMacroSet(id int64) { c.macroSets[id] = struct{}{} }

// collectFileCandidates adds the name ids referenced by the file's symbols and
// occurrences plus its current macro_set_id to cand. It must be called before
// the file's rows are deleted or overwritten.
func collectFileCandidates(ctx context.Context, tx *writeTx, id model.FileID, cand *cleanupCandidates) error {
	rows, err := tx.QueryContext(ctx, `
SELECT name_id FROM symbols WHERE file_id = ?
UNION
SELECT name_id FROM occurrences WHERE file_id = ?`, int64(id), int64(id))
	if err != nil {
		return fmt.Errorf("index/sqlite: collect candidate names for file %d: %w", id, err)
	}
	for rows.Next() {
		var nameID int64
		if err := rows.Scan(&nameID); err != nil {
			_ = rows.Close()
			return fmt.Errorf("index/sqlite: scan candidate name for file %d: %w", id, err)
		}
		cand.addName(nameID)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("index/sqlite: iterate candidate names for file %d: %w", id, err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("index/sqlite: close candidate names for file %d: %w", id, err)
	}
	var macroSetID sql.NullInt64
	err = tx.QueryRowContext(ctx, `SELECT macro_set_id FROM files WHERE id = ?`, int64(id)).Scan(&macroSetID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("index/sqlite: read macro set for file %d: %w", id, err)
	}
	if macroSetID.Valid {
		cand.addMacroSet(macroSetID.Int64)
	}
	return nil
}

func (s *Store) finalizeCandidatesTx(ctx context.Context, tx *writeTx, cand *cleanupCandidates) error {
	if err := cleanupCandidateNames(ctx, tx, sortedCandidateIDs(cand.names)); err != nil {
		return err
	}
	return s.reclaimMacroSets(ctx, tx, sortedCandidateIDs(cand.macroSets))
}

func sortedCandidateIDs(set map[int64]struct{}) []int64 {
	out := make([]int64, 0, len(set))
	for id := range set {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// cleanupCandidateNames deletes candidate names that are no longer referenced
// by any symbol or occurrence. The NOT EXISTS probes use the leftmost name_id
// columns of symbols_by_name and occurrences_by_name. Chunks keep the
// parameter count under the SQLite limit.
func cleanupCandidateNames(ctx context.Context, tx *writeTx, ids []int64) error {
	for start := 0; start < len(ids); start += maxSQLiteParams {
		end := start + maxSQLiteParams
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		query := `DELETE FROM names WHERE id IN (` + strings.Join(placeholders, ", ") + `) AND NOT EXISTS (SELECT 1 FROM symbols WHERE name_id = names.id) AND NOT EXISTS (SELECT 1 FROM occurrences WHERE name_id = names.id)`
		if _, err := tx.ExecContext(ctx, query, args...); err != nil {
			return fmt.Errorf("index/sqlite: clean candidate names: %w", err)
		}
	}
	return nil
}

// reclaimMacroSets deletes candidate macro sets that are no longer referenced
// by any file. macro_set_macros rows are removed by the foreign-key cascade.
// Deleting any set invalidates the last-interned macro set cache so a later
// file cannot reuse a reclaimed id.
func (s *Store) reclaimMacroSets(ctx context.Context, tx *writeTx, ids []int64) error {
	for start := 0; start < len(ids); start += maxSQLiteParams {
		end := start + maxSQLiteParams
		if end > len(ids) {
			end = len(ids)
		}
		chunk := ids[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		query := `DELETE FROM macro_sets WHERE id IN (` + strings.Join(placeholders, ", ") + `) AND NOT EXISTS (SELECT 1 FROM files WHERE macro_set_id = macro_sets.id)`
		res, err := tx.ExecContext(ctx, query, args...)
		if err != nil {
			return fmt.Errorf("index/sqlite: reclaim macro sets: %w", err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("index/sqlite: reclaim macro sets: %w", err)
		}
		if n > 0 {
			s.macroCache = macroSetCache{}
		}
	}
	return nil
}

func bumpGeneration(ctx context.Context, tx *writeTx) error {
	gen, err := readGenerationTx(ctx, tx)
	if err != nil {
		return err
	}
	gen++
	if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES('generation', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, strconv.FormatUint(gen, 10)); err != nil {
		return fmt.Errorf("index/sqlite: write generation: %w", err)
	}
	return nil
}

func readGenerationTx(ctx context.Context, tx *writeTx) (uint64, error) {
	var raw []byte
	err := tx.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'generation'`).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("index/sqlite: read generation: %w", err)
	}
	gen, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("index/sqlite: corrupt generation %q: %w", string(raw), err)
	}
	return gen, nil
}

// insertSymbols persists file-level symbols. Local symbols (FlagLocal) are
// intentionally skipped: they are recomputed from the open file's facts and
// never stored in the global index.
func insertSymbols(ctx context.Context, tx *writeTx, facts model.FileFacts, nameIDs map[string]int64, hook func(string, int) error) error {
	if len(facts.Symbols) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(facts.Symbols))
	for _, sym := range facts.Symbols {
		if sym.Flags.Has(model.FlagLocal) {
			continue
		}
		nameID, ok := nameIDs[sym.Name]
		if !ok {
			return fmt.Errorf("index/sqlite: missing interned name %q for symbol %d", sym.Name, sym.ID)
		}
		typeBlob, err := encodeType(sym.Type)
		if err != nil {
			return fmt.Errorf("index/sqlite: encode type for symbol %d: %w", sym.ID, err)
		}
		rows = append(rows, []any{
			symbolIDToInt64(sym.ID), int64(facts.File), nameID, int(sym.NS), int(sym.Kind),
			sym.QualifiedName, int64(sym.Scope), sym.ScopePath, uint64(sym.Flags), int(sym.Linkage),
			sym.USR, typeBlob, int64(sym.Span.Start), int64(sym.Span.End),
			int64(sym.NameSpan.Start), int64(sym.NameSpan.End), sym.Signature, sym.Doc,
			int(sym.Origin), int64(sym.Guard), symbolIDToInt64(sym.Target),
		})
	}
	cols := []string{
		"id", "file_id", "name_id", "ns", "kind", "qualified_name", "scope_id", "scope_path",
		"flags", "linkage", "usr", "type_blob", "span_start", "span_end",
		"name_start", "name_end", "signature", "doc", "origin", "guard", "target_id",
	}
	return insertChunked(ctx, tx, "symbols", cols, rows, hook)
}

// persistentScopeKind reports whether a scope is file-level (non-local) and
// therefore persisted. Function, block, for, prototype and linkage scopes are
// recomputed from the open file's facts.
func persistentScopeKind(kind model.ScopeKind) bool {
	switch kind {
	case model.ScopeFile, model.ScopeRecord, model.ScopeEnum, model.ScopeNamespace, model.ScopeClass:
		return true
	default:
		return false
	}
}

func insertScopes(ctx context.Context, tx *writeTx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Scopes) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(facts.Scopes))
	for _, sc := range facts.Scopes {
		if !persistentScopeKind(sc.Kind) {
			continue
		}
		rows = append(rows, []any{
			int64(sc.ID), int64(facts.File), int64(sc.Parent), int(sc.Kind),
			sc.Name, sc.Qualified, int64(sc.Span.Start), int64(sc.Span.End),
		})
	}
	cols := []string{"id", "file_id", "parent_id", "kind", "name", "qualified", "span_start", "span_end"}
	return insertChunked(ctx, tx, "scopes", cols, rows, hook)
}

// macroKey is the persisted, file-independent identity of one macro. It is
// used to hash injected macro sets (File, Span and Guard are excluded).
type macroKey struct {
	name      string
	body      string
	bodyStart int64
	bodyEnd   int64
	params    string
	variadic  bool
	class     int
	mods      string
	value     sql.NullInt64
	alias     string
}

func macroKeyOf(m model.Macro) (macroKey, error) {
	params, err := json.Marshal(m.Params)
	if err != nil {
		return macroKey{}, fmt.Errorf("index/sqlite: encode macro params: %w", err)
	}
	mods, err := json.Marshal(m.Mods)
	if err != nil {
		return macroKey{}, fmt.Errorf("index/sqlite: encode macro mods: %w", err)
	}
	k := macroKey{
		name:      m.Name,
		body:      m.Body,
		bodyStart: int64(m.BodySpan.Start),
		bodyEnd:   int64(m.BodySpan.End),
		params:    string(params),
		variadic:  m.Variadic,
		class:     int(m.Class),
		mods:      string(mods),
		alias:     m.Alias,
	}
	if m.Value != nil {
		k.value = sql.NullInt64{Int64: *m.Value, Valid: true}
	}
	return k, nil
}

func lessMacroKey(a, b macroKey) bool {
	if a.name != b.name {
		return a.name < b.name
	}
	if a.body != b.body {
		return a.body < b.body
	}
	if a.bodyStart != b.bodyStart {
		return a.bodyStart < b.bodyStart
	}
	if a.bodyEnd != b.bodyEnd {
		return a.bodyEnd < b.bodyEnd
	}
	if a.params != b.params {
		return a.params < b.params
	}
	if a.variadic != b.variadic {
		return !a.variadic
	}
	if a.class != b.class {
		return a.class < b.class
	}
	if a.mods != b.mods {
		return a.mods < b.mods
	}
	if a.value.Valid != b.value.Valid {
		return !a.value.Valid
	}
	if a.value.Valid && a.value.Int64 != b.value.Int64 {
		return a.value.Int64 < b.value.Int64
	}
	return a.alias < b.alias
}

// macroSetHash returns the SHA-256 of the length-prefixed canonical encoding
// of keys sorted by their tuple. Macro order within a set does not affect the
// hash.
func macroSetHash(keys []macroKey) []byte {
	sorted := append([]macroKey(nil), keys...)
	sort.Slice(sorted, func(i, j int) bool { return lessMacroKey(sorted[i], sorted[j]) })
	h := sha256.New()
	var buf [8]byte
	writeI64 := func(v int64) {
		binary.BigEndian.PutUint64(buf[:], uint64(v))
		h.Write(buf[:])
	}
	writeStr := func(s string) {
		writeI64(int64(len(s)))
		h.Write([]byte(s))
	}
	writeI64(int64(len(sorted)))
	for _, k := range sorted {
		writeStr(k.name)
		writeStr(k.body)
		writeI64(k.bodyStart)
		writeI64(k.bodyEnd)
		writeStr(k.params)
		if k.variadic {
			h.Write([]byte{1})
		} else {
			h.Write([]byte{0})
		}
		writeI64(int64(k.class))
		writeStr(k.mods)
		if k.value.Valid {
			h.Write([]byte{1})
			writeI64(k.value.Int64)
		} else {
			h.Write([]byte{0})
		}
		writeStr(k.alias)
	}
	return h.Sum(nil)
}

// macroSetCache remembers the last interned injected macro set in ordered
// form so a following file with the identical ordered set reuses its id
// without re-encoding, sorting or hashing. Guarded by writeMu.
type macroSetCache struct {
	valid  bool
	id     int64
	macros []model.Macro
}

func cloneInjectedMacros(in []model.Macro) []model.Macro {
	out := make([]model.Macro, len(in))
	for i, m := range in {
		c := m
		c.Params = cloneStrings(m.Params)
		c.Mods = cloneStrings(m.Mods)
		if m.Value != nil {
			v := *m.Value
			c.Value = &v
		}
		out[i] = c
	}
	return out
}

func cloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

// sameInjectedMacros compares the persisted macro fields (the same fields
// hashed by macroKeyOf) in order.
func sameInjectedMacros(a, b []model.Macro) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !sameInjectedMacro(a[i], b[i]) {
			return false
		}
	}
	return true
}

func sameInjectedMacro(a, b model.Macro) bool {
	if a.Name != b.Name || a.Body != b.Body || a.BodySpan != b.BodySpan ||
		a.Variadic != b.Variadic || a.Class != b.Class || a.Alias != b.Alias {
		return false
	}
	if (a.Value == nil) != (b.Value == nil) {
		return false
	}
	if a.Value != nil && *a.Value != *b.Value {
		return false
	}
	return sameStringSlice(a.Params, b.Params) && sameStringSlice(a.Mods, b.Mods)
}

func sameStringSlice(a, b []string) bool {
	if (a == nil) != (b == nil) || len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// prepareMacros splits the file's macros into its own macros and the injected
// subset, interning the injected subset as a shared macro set. It returns the
// macro set id to store in files.macro_set_id (invalid when there are no
// injected macros) and the own macros to insert after the files row exists.
func (s *Store) prepareMacros(ctx context.Context, tx *writeTx, facts model.FileFacts, hook func(string, int) error) (sql.NullInt64, []model.Macro, error) {
	var own, injected []model.Macro
	for _, m := range facts.Macros {
		if m.Injected {
			injected = append(injected, m)
			continue
		}
		own = append(own, m)
	}
	if len(injected) == 0 {
		return sql.NullInt64{}, own, nil
	}
	if s.macroCache.valid && sameInjectedMacros(s.macroCache.macros, injected) {
		return sql.NullInt64{Int64: s.macroCache.id, Valid: true}, own, nil
	}
	id, err := internMacroSet(ctx, tx, injected, hook)
	if err != nil {
		return sql.NullInt64{}, nil, err
	}
	s.macroCache = macroSetCache{valid: true, id: id, macros: cloneInjectedMacros(injected)}
	return sql.NullInt64{Int64: id, Valid: true}, own, nil
}

func insertOwnMacros(ctx context.Context, tx *writeTx, fileID model.FileID, macros []model.Macro, hook func(string, int) error) error {
	if len(macros) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(macros))
	for i, m := range macros {
		params, err := json.Marshal(m.Params)
		if err != nil {
			return fmt.Errorf("index/sqlite: encode macro params: %w", err)
		}
		mods, err := json.Marshal(m.Mods)
		if err != nil {
			return fmt.Errorf("index/sqlite: encode macro mods: %w", err)
		}
		var value any
		if m.Value != nil {
			value = *m.Value
		}
		rows = append(rows, []any{
			int64(fileID), i, m.Name, m.Body, int64(m.BodySpan.Start), int64(m.BodySpan.End),
			string(params), boolInt(m.Variadic), int(m.Class), string(mods), int64(m.Guard),
			int64(m.Span.Start), int64(m.Span.End), value, m.Alias,
		})
	}
	cols := []string{
		"file_id", "file_order", "name", "body", "body_start", "body_end",
		"params", "variadic", "class", "mods", "guard", "span_start", "span_end", "value", "alias",
	}
	return insertChunked(ctx, tx, "macros", cols, rows, hook)
}

// internMacroSet returns the id of the macro set with the content hash of
// macros, inserting the set and its ordered member rows when absent. Members
// are stored in the order supplied so reads preserve the injecting order.
func internMacroSet(ctx context.Context, tx *writeTx, macros []model.Macro, hook func(string, int) error) (int64, error) {
	keys := make([]macroKey, len(macros))
	for i, m := range macros {
		k, err := macroKeyOf(m)
		if err != nil {
			return 0, err
		}
		keys[i] = k
	}
	hash := macroSetHash(keys)
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT id FROM macro_sets WHERE hash = ?`, hash).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("index/sqlite: lookup macro set: %w", err)
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO macro_sets(hash) VALUES(?)`, hash)
	if err != nil {
		return 0, fmt.Errorf("index/sqlite: insert macro set: %w", err)
	}
	id, err = res.LastInsertId()
	if err != nil {
		return 0, fmt.Errorf("index/sqlite: read macro set id: %w", err)
	}
	rows := make([][]any, 0, len(macros))
	for ord, k := range keys {
		var value any
		if k.value.Valid {
			value = k.value.Int64
		}
		rows = append(rows, []any{
			id, ord, k.name, k.body, k.bodyStart, k.bodyEnd,
			k.params, boolInt(k.variadic), k.class, k.mods, value, k.alias,
		})
	}
	cols := []string{
		"set_id", "ord", "name", "body", "body_start", "body_end",
		"params", "variadic", "class", "mods", "value", "alias",
	}
	if err := insertChunked(ctx, tx, "macro_set_macros", cols, rows, hook); err != nil {
		return 0, err
	}
	return id, nil
}

func insertGuards(ctx context.Context, tx *writeTx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Guards) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(facts.Guards))
	for i, g := range facts.Guards {
		rows = append(rows, []any{
			int64(facts.File), i, int64(g.Parent), int(g.Kind), g.CondText, int(g.Branch),
			int64(g.Span.Start), int64(g.Span.End), int64(g.Region.Start), int64(g.Region.End),
			int(g.State), boolInt(g.Assumed),
		})
	}
	cols := []string{
		"file_id", "idx", "parent", "kind", "cond_text", "branch",
		"span_start", "span_end", "region_start", "region_end", "state", "assumed",
	}
	return insertChunked(ctx, tx, "guards", cols, rows, hook)
}

func insertIncludes(ctx context.Context, tx *writeTx, facts model.FileFacts, hook func(string, int) error) error {
	return insertIncludeRows(ctx, tx, facts.File, facts.Includes, hook)
}

// insertIncludeRows inserts include edges for fileID, downgrading edges whose
// target file is not present in the index to unresolved.
func insertIncludeRows(ctx context.Context, tx *writeTx, fileID model.FileID, includes []model.IncludeEdge, hook func(string, int) error) error {
	if len(includes) == 0 {
		return nil
	}
	existing, err := existingFileIDs(ctx, tx, includes)
	if err != nil {
		return err
	}
	rows := make([][]any, 0, len(includes))
	for i, inc := range includes {
		var resolved any
		resolution := inc.Resolution
		if inc.Resolved != 0 {
			if existing[inc.Resolved] {
				resolved = int64(inc.Resolved)
			} else {
				// The target is not indexed (yet or anymore); keep the raw
				// include row but record it as unresolved.
				resolution = model.ResolutionUnresolved
			}
		}
		rows = append(rows, []any{
			int64(fileID), i, int64(inc.Line), inc.Raw, inc.RawNorm, inc.TailKey,
			boolInt(inc.Angled), int(inc.Form), resolved, int(resolution),
			int64(inc.Guard), boolInt(inc.IsNext),
		})
	}
	cols := []string{
		"file_id", "ord", "line", "raw", "raw_norm", "tail_key", "angled", "form",
		"resolved_file_id", "resolution", "guard", "is_next",
	}
	return insertChunked(ctx, tx, "includes", cols, rows, hook)
}

// ReplaceIncludes replaces the include edges of one existing file and bumps
// the generation. Other fact tables are not touched.
func (s *Store) ReplaceIncludes(ctx context.Context, id model.FileID, includes []model.IncludeEdge) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM files WHERE id = ?`, int64(id)).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM includes WHERE file_id = ?`, int64(id)); err != nil {
			return fmt.Errorf("index/sqlite: clear includes for file %d: %w", id, err)
		}
		if err := insertIncludeRows(ctx, tx, id, includes, s.hooks.beforeChunk); err != nil {
			return err
		}
		return bumpGeneration(ctx, tx)
	})
}

// ReplaceIncludesMany replaces the include edges of several files in one
// transaction and bumps the generation once. Missing files are skipped; an
// empty batch or a batch where every file is skipped does not bump.
func (s *Store) ReplaceIncludesMany(ctx context.Context, updates []index.IncludeUpdate) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	if len(updates) == 0 {
		return nil
	}
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		changed := false
		for _, u := range updates {
			var exists int
			err := tx.QueryRowContext(ctx, `SELECT 1 FROM files WHERE id = ?`, int64(u.File)).Scan(&exists)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM includes WHERE file_id = ?`, int64(u.File)); err != nil {
				return fmt.Errorf("index/sqlite: clear includes for file %d: %w", u.File, err)
			}
			if err := insertIncludeRows(ctx, tx, u.File, u.Includes, s.hooks.beforeChunk); err != nil {
				return err
			}
			changed = true
		}
		if !changed {
			return nil
		}
		return bumpGeneration(ctx, tx)
	})
}

// UpdateFileStat updates only files.size and files.mtime_ns. Facts and the
// index generation are unchanged.
func (s *Store) UpdateFileStat(ctx context.Context, id model.FileID, size, mtimeNS int64) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	return s.withWriteTx(ctx, func(tx *writeTx) error {
		res, err := tx.ExecContext(ctx, `UPDATE files SET size = ?, mtime_ns = ? WHERE id = ?`, size, mtimeNS, int64(id))
		if err != nil {
			return fmt.Errorf("index/sqlite: update file stat %d: %w", id, err)
		}
		n, err := res.RowsAffected()
		if err != nil {
			return fmt.Errorf("index/sqlite: update file stat %d: %w", id, err)
		}
		if n == 0 {
			return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
		}
		return nil
	})
}

// insertOccurrences writes the use-site occurrence facts, looking up each
// occurrence name in the batch-interned name map. The symbol_id column from
// the phase-2 refs design is not populated: resolution happens at query time
// from per-file facts (D28), so occurrences carry only the syntactic name and
// position.
func insertOccurrences(ctx context.Context, tx *writeTx, facts model.FileFacts, nameIDs map[string]int64, hook func(string, int) error) error {
	if len(facts.Occurrences) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(facts.Occurrences))
	for i, occ := range facts.Occurrences {
		nameID, ok := nameIDs[occ.Name]
		if !ok {
			return fmt.Errorf("index/sqlite: missing interned name %q for occurrence", occ.Name)
		}
		rows = append(rows, []any{
			int64(facts.File), i,
			int64(occ.Span.Start), int64(occ.Span.End),
			nameID, int(occ.Kind), int(occ.NS),
			int64(occ.Args), boolInt(occ.Write), int64(occ.Guard),
		})
	}
	cols := []string{
		"file_id", "file_order", "span_start", "span_end",
		"name_id", "kind", "ns", "args", "write", "guard",
	}
	return insertChunked(ctx, tx, "occurrences", cols, rows, hook)
}

// collectBatchNames gathers every persisted symbol name and occurrence name in
// files, deduplicated and in first-seen order. Local symbols are skipped
// because insertSymbols never persists them.
func collectBatchNames(files []model.FileFacts) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0)
	add := func(name string) {
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	for _, facts := range files {
		for _, sym := range facts.Symbols {
			if sym.Flags.Has(model.FlagLocal) {
				continue
			}
			add(sym.Name)
		}
		for _, occ := range facts.Occurrences {
			add(occ.Name)
		}
	}
	return out
}

// internNamesBatch resolves names to ids for a whole batch: chunked SELECT for
// existing rows, multi-row INSERT ... ON CONFLICT DO NOTHING for missing rows,
// then one more chunked SELECT to learn the ids of both inserted and
// concurrently-existing names.
func internNamesBatch(ctx context.Context, tx *writeTx, names []string, hook func(string, int) error) (map[string]int64, error) {
	out := make(map[string]int64, len(names))
	if len(names) == 0 {
		return out, nil
	}
	if err := lookupNameIDs(ctx, tx, names, out); err != nil {
		return nil, err
	}
	missing := make([]string, 0, len(names))
	for _, name := range names {
		if _, ok := out[name]; !ok {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return out, nil
	}
	rowsPerChunk := maxSQLiteParams / 2
	if rowsPerChunk < 1 {
		rowsPerChunk = 1
	}
	chunk := 0
	for start := 0; start < len(missing); start += rowsPerChunk {
		end := start + rowsPerChunk
		if end > len(missing) {
			end = len(missing)
		}
		if hook != nil {
			if err := hook("names", chunk); err != nil {
				return nil, err
			}
		}
		part := missing[start:end]
		var b strings.Builder
		b.WriteString("INSERT INTO names(text, fold) VALUES ")
		args := make([]any, 0, len(part)*2)
		for i, name := range part {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(?, ?)")
			args = append(args, name, strings.ToLower(name))
		}
		b.WriteString(" ON CONFLICT(text) DO NOTHING")
		if _, err := tx.ExecContext(ctx, b.String(), args...); err != nil {
			return nil, fmt.Errorf("index/sqlite: intern names chunk %d: %w", chunk, err)
		}
		chunk++
	}
	if err := lookupNameIDs(ctx, tx, missing, out); err != nil {
		return nil, err
	}
	for _, name := range missing {
		if _, ok := out[name]; !ok {
			return nil, fmt.Errorf("index/sqlite: interned name %q not found", name)
		}
	}
	return out, nil
}

func lookupNameIDs(ctx context.Context, tx *writeTx, names []string, out map[string]int64) error {
	for start := 0; start < len(names); start += maxSQLiteParams {
		end := start + maxSQLiteParams
		if end > len(names) {
			end = len(names)
		}
		chunk := names[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, name := range chunk {
			placeholders[i] = "?"
			args[i] = name
		}
		rows, err := tx.QueryContext(ctx, `SELECT text, id FROM names WHERE text IN (`+strings.Join(placeholders, ", ")+`)`, args...)
		if err != nil {
			return fmt.Errorf("index/sqlite: lookup names: %w", err)
		}
		for rows.Next() {
			var text string
			var id int64
			if err := rows.Scan(&text, &id); err != nil {
				_ = rows.Close()
				return fmt.Errorf("index/sqlite: scan name id: %w", err)
			}
			out[text] = id
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("index/sqlite: iterate names: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("index/sqlite: close names rows: %w", err)
		}
	}
	return nil
}

// existingFileIDs returns the subset of include targets that are present in
// the files table within the current transaction.
func existingFileIDs(ctx context.Context, tx *writeTx, includes []model.IncludeEdge) (map[model.FileID]bool, error) {
	unique := make([]model.FileID, 0, len(includes))
	seen := make(map[model.FileID]bool, len(includes))
	for _, inc := range includes {
		if inc.Resolved == 0 || seen[inc.Resolved] {
			continue
		}
		seen[inc.Resolved] = true
		unique = append(unique, inc.Resolved)
	}
	out := make(map[model.FileID]bool, len(unique))
	for start := 0; start < len(unique); start += maxSQLiteParams {
		end := start + maxSQLiteParams
		if end > len(unique) {
			end = len(unique)
		}
		chunk := unique[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = int64(id)
		}
		rows, err := tx.QueryContext(ctx, "SELECT id FROM files WHERE id IN ("+strings.Join(placeholders, ", ")+")", args...)
		if err != nil {
			return nil, fmt.Errorf("index/sqlite: check include targets: %w", err)
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				_ = rows.Close()
				return nil, fmt.Errorf("index/sqlite: scan include target: %w", err)
			}
			out[model.FileID(id)] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("index/sqlite: iterate include targets: %w", err)
		}
		if err := rows.Close(); err != nil {
			return nil, fmt.Errorf("index/sqlite: close include target rows: %w", err)
		}
	}
	return out, nil
}

func insertChunked(ctx context.Context, tx *writeTx, table string, cols []string, rows [][]any, hook func(string, int) error) error {
	if len(rows) == 0 {
		return nil
	}
	per := maxSQLiteParams / len(cols)
	if per < 1 {
		per = 1
	}
	chunk := 0
	for start := 0; start < len(rows); start += per {
		end := start + per
		if end > len(rows) {
			end = len(rows)
		}
		if hook != nil {
			if err := hook(table, chunk); err != nil {
				return err
			}
		}
		var b strings.Builder
		b.WriteString("INSERT INTO ")
		b.WriteString(table)
		b.WriteString(" (")
		b.WriteString(strings.Join(cols, ", "))
		b.WriteString(") VALUES ")
		args := make([]any, 0, (end-start)*len(cols))
		for i, row := range rows[start:end] {
			if len(row) != len(cols) {
				return fmt.Errorf("index/sqlite: insert %s: row has %d values for %d columns", table, len(row), len(cols))
			}
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(")
			for j := range cols {
				if j > 0 {
					b.WriteString(", ")
				}
				b.WriteString("?")
			}
			b.WriteString(")")
			args = append(args, row...)
		}
		if _, err := tx.ExecContext(ctx, b.String(), args...); err != nil {
			return fmt.Errorf("index/sqlite: insert %s chunk %d: %w", table, chunk, err)
		}
		chunk++
	}
	return nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func symbolIDToInt64(id model.SymbolID) int64 { return int64(id) }

func int64ToSymbolID(v int64) model.SymbolID { return model.SymbolID(v) }

// cachedStmt returns the cached prepared statement for query, preparing and
// caching it on first use. The cache is owned by the writeMu holder.
func (s *Store) cachedStmt(ctx context.Context, query string) (*sql.Stmt, error) {
	if stmt, ok := s.stmts[query]; ok {
		return stmt, nil
	}
	if len(s.stmts) >= maxCachedStmts {
		s.closeStmtsLocked()
	}
	stmt, err := s.writer.PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	s.stmtPrepares++
	s.stmts[query] = stmt
	return stmt, nil
}

func (s *Store) closeStmtsLocked() {
	for _, stmt := range s.stmts {
		_ = stmt.Close()
	}
	s.stmts = make(map[string]*sql.Stmt)
}

func (s *Store) acquireWrite(ctx context.Context) error {
	select {
	case s.writeMu <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Store) releaseWrite() { <-s.writeMu }

// withWriteTx runs fn inside an explicit BEGIN IMMEDIATE transaction on the
// single writer connection. Any failure or cancellation rolls back with an
// independent short-timeout context; a failed rollback discards the writer
// connection and the prepared statement cache so later writes can recover.
func (s *Store) withWriteTx(ctx context.Context, fn func(*writeTx) error) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.acquireWrite(ctx); err != nil {
		return err
	}
	defer s.releaseWrite()
	if s.closed.Load() {
		return index.ErrClosed
	}
	if _, err := s.writer.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return s.mapErr(err)
	}
	tx := &writeTx{s: s}
	committed := false
	defer func() {
		if committed {
			return
		}
		s.macroCache = macroSetCache{}
		if err := s.rollbackWrite(); err != nil {
			s.resetWriteState()
		}
	}()
	if err := fn(tx); err != nil {
		return s.mapErr(err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.hooks.beforeCommit != nil {
		if err := s.hooks.beforeCommit(); err != nil {
			return s.mapErr(err)
		}
	}
	if _, err := s.writer.ExecContext(ctx, "COMMIT"); err != nil {
		return s.mapErr(err)
	}
	committed = true
	return nil
}

// rollbackWrite rolls back the active transaction with an independent
// short-timeout context so a canceled caller context cannot prevent cleanup.
func (s *Store) rollbackWrite() error {
	if s.hooks.beforeRollback != nil {
		if err := s.hooks.beforeRollback(); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	_, err := s.writer.ExecContext(ctx, "ROLLBACK")
	return err
}

// resetWriteState discards the cached statements and the writer connection.
// It is used after a failed rollback: the connection may still be inside a
// transaction or otherwise unusable, so it must not return to the pool.
func (s *Store) resetWriteState() {
	s.closeStmtsLocked()
	s.macroCache = macroSetCache{}
	ctx, cancel := context.WithTimeout(context.Background(), rollbackTimeout)
	defer cancel()
	conn, err := s.writer.Conn(ctx)
	if err != nil {
		return
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

// Close closes all connections and releases cached statements. It is
// idempotent.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		_ = s.acquireWrite(context.Background())
		defer s.releaseWrite()
		s.closed.Store(true)
		s.closeStmtsLocked()
		s.macroCache = macroSetCache{}
		var errs []error
		if s.writer != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			// Best effort: a failed checkpoint must not prevent closing.
			_, _ = s.writer.ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`)
			cancel()
		}
		if s.reader != nil {
			if err := s.reader.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		if s.writer != nil {
			if err := s.writer.Close(); err != nil {
				errs = append(errs, err)
			}
		}
		s.closeErr = errors.Join(errs...)
	})
	return s.closeErr
}

func (s *Store) mapErr(err error) error {
	if err == nil {
		return nil
	}
	if s.closed.Load() && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return index.ErrClosed
	}
	return err
}
