package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const maxSQLiteParams = 900

// ReplaceFile atomically replaces all facts for facts.File in one immediate
// transaction and bumps the generation on success.
func (s *Store) ReplaceFile(ctx context.Context, facts model.FileFacts) error {
	if err := validateFacts(facts); err != nil {
		return err
	}
	if s.closed.Load() {
		return index.ErrClosed
	}
	pathKey := s.pathKey(facts.Path)
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var existingPathID int64
		err := tx.QueryRowContext(ctx, `SELECT id FROM files WHERE path_key = ?`, pathKey).Scan(&existingPathID)
		switch {
		case err == nil:
			if model.FileID(existingPathID) != facts.File {
				if err := deleteFileTx(ctx, tx, model.FileID(existingPathID)); err != nil {
					return err
				}
			}
		case errors.Is(err, sql.ErrNoRows):
		default:
			return err
		}
		if err := deleteFactsTx(ctx, tx, facts.File); err != nil {
			return err
		}
		if err := upsertFileRow(ctx, tx, s.now().UnixNano(), facts, pathKey); err != nil {
			return err
		}
		if err := insertSymbols(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := insertScopes(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := insertMacros(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := insertGuards(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := insertIncludes(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := insertOccurrences(ctx, tx, facts, s.hooks.beforeChunk); err != nil {
			return err
		}
		if err := cleanupNames(ctx, tx); err != nil {
			return err
		}
		return bumpGeneration(ctx, tx)
	})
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

func upsertFileRow(ctx context.Context, tx *sql.Tx, indexedAt int64, facts model.FileFacts, pathKey string) error {
	caveats, err := json.Marshal(facts.Caveats)
	if err != nil {
		return fmt.Errorf("index/sqlite: encode caveats: %w", err)
	}
	_, err = tx.ExecContext(ctx, `
INSERT INTO files (
  id, path, path_key, lang, size, mtime_ns, content_hash, flags_hash,
  extract_version, grammar_hash, query_hash, indexed_at,
  parse_errors, parse_stopped, caveats
) VALUES (?, ?, ?, ?, 0, 0, ?, ?, ?, ?, ?, ?, ?, ?, ?)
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
  caveats = excluded.caveats`,
		int64(facts.File), facts.Path, pathKey, int(facts.Lang),
		facts.ContentHash[:], facts.FlagsHash[:],
		facts.ExtractVersion, facts.GrammarHash, facts.QueryHash, indexedAt,
		facts.ParseErrors, boolInt(facts.ParseStopped), string(caveats),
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
	return s.withWriteTx(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM files WHERE id = ?`, int64(id)).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := deleteFileTx(ctx, tx, id); err != nil {
			return err
		}
		return bumpGeneration(ctx, tx)
	})
}

func deleteFactsTx(ctx context.Context, tx *sql.Tx, id model.FileID) error {
	tables := []string{"symbols", "scopes", "macros", "guards", "includes", "occurrences", "file_flags"}
	for _, table := range tables {
		if _, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE file_id = ?", int64(id)); err != nil {
			return fmt.Errorf("index/sqlite: clear %s for file %d: %w", table, id, err)
		}
	}
	return nil
}

func deleteFileTx(ctx context.Context, tx *sql.Tx, id model.FileID) error {
	if _, err := tx.ExecContext(ctx, `UPDATE includes SET resolved_file_id = NULL, resolution = ? WHERE resolved_file_id = ?`, int(model.ResolutionUnresolved), int64(id)); err != nil {
		return fmt.Errorf("index/sqlite: detach include edges for file %d: %w", id, err)
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE id = ?`, int64(id)); err != nil {
		return fmt.Errorf("index/sqlite: delete file %d: %w", id, err)
	}
	return cleanupNames(ctx, tx)
}

func cleanupNames(ctx context.Context, tx *sql.Tx) error {
	// Names are shared by symbols and occurrences; a name is garbage only
	// when no symbol and no occurrence references it anymore.
	if _, err := tx.ExecContext(ctx, `DELETE FROM names WHERE id NOT IN (SELECT name_id FROM symbols UNION SELECT name_id FROM occurrences)`); err != nil {
		return fmt.Errorf("index/sqlite: clean names: %w", err)
	}
	return nil
}

func bumpGeneration(ctx context.Context, tx *sql.Tx) error {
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

func readGenerationTx(ctx context.Context, tx *sql.Tx) (uint64, error) {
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
func insertSymbols(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Symbols) == 0 {
		return nil
	}
	nameIDs := make(map[string]int64, len(facts.Symbols))
	rows := make([][]any, 0, len(facts.Symbols))
	for _, sym := range facts.Symbols {
		if sym.Flags.Has(model.FlagLocal) {
			continue
		}
		nameID, ok := nameIDs[sym.Name]
		if !ok {
			id, err := internName(ctx, tx, sym.Name)
			if err != nil {
				return err
			}
			nameIDs[sym.Name] = id
			nameID = id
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
	if err := insertChunked(ctx, tx, "symbols", cols, rows, hook); err != nil {
		return err
	}
	return nil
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

func insertScopes(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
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

func insertMacros(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Macros) == 0 {
		return nil
	}
	rows := make([][]any, 0, len(facts.Macros))
	for i, m := range facts.Macros {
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
			int64(facts.File), i, m.Name, m.Body, int64(m.BodySpan.Start), int64(m.BodySpan.End),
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

func insertGuards(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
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

func insertIncludes(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Includes) == 0 {
		return nil
	}
	existing, err := existingFileIDs(ctx, tx, facts.Includes)
	if err != nil {
		return err
	}
	rows := make([][]any, 0, len(facts.Includes))
	for i, inc := range facts.Includes {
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
			int64(facts.File), i, int64(inc.Line), inc.Raw, inc.RawNorm, inc.TailKey,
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

// insertOccurrences writes the use-site occurrence facts, interning each
// occurrence name into the shared names table. The symbol_id column from the
// phase-2 refs design is not populated: resolution happens at query time from
// per-file facts (D28), so occurrences carry only the syntactic name and
// position.
func insertOccurrences(ctx context.Context, tx *sql.Tx, facts model.FileFacts, hook func(string, int) error) error {
	if len(facts.Occurrences) == 0 {
		return nil
	}
	nameIDs := make(map[string]int64, len(facts.Occurrences))
	rows := make([][]any, 0, len(facts.Occurrences))
	for i, occ := range facts.Occurrences {
		nameID, ok := nameIDs[occ.Name]
		if !ok {
			id, err := internName(ctx, tx, occ.Name)
			if err != nil {
				return err
			}
			nameIDs[occ.Name] = id
			nameID = id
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

// internName inserts name into the names table if needed and returns its id.
func internName(ctx context.Context, tx *sql.Tx, name string) (int64, error) {
	if _, err := tx.ExecContext(ctx, `INSERT INTO names(text, fold) VALUES(?, ?) ON CONFLICT(text) DO NOTHING`, name, strings.ToLower(name)); err != nil {
		return 0, fmt.Errorf("index/sqlite: intern name: %w", err)
	}
	var id int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM names WHERE text = ?`, name).Scan(&id); err != nil {
		return 0, fmt.Errorf("index/sqlite: lookup interned name: %w", err)
	}
	return id, nil
}

// existingFileIDs returns the subset of include targets that are present in
// the files table within the current transaction.
func existingFileIDs(ctx context.Context, tx *sql.Tx, includes []model.IncludeEdge) (map[model.FileID]bool, error) {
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

func insertChunked(ctx context.Context, tx *sql.Tx, table string, cols []string, rows [][]any, hook func(string, int) error) error {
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

func (s *Store) withWriteTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.writer.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return s.mapErr(err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback()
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
	if err := tx.Commit(); err != nil {
		return s.mapErr(err)
	}
	committed = true
	return nil
}

// Close closes all connections. It is idempotent.
func (s *Store) Close() error {
	s.closeOnce.Do(func() {
		s.closed.Store(true)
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
