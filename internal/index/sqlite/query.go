package sqlite

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const symbolColumns = `s.id, s.file_id, n.text, s.qualified_name, s.kind, s.ns, s.scope_id, s.scope_path, ` +
	`s.span_start, s.span_end, s.name_start, s.name_end, s.signature, s.doc, s.type_blob, ` +
	`s.target_id, s.usr, s.flags, s.linkage, s.origin, s.guard`

const includeColumns = `i.file_id, i.line, i.raw, i.raw_norm, i.tail_key, i.angled, i.form, ` +
	`i.resolved_file_id, i.resolution, i.guard, i.is_next`

const (
	queryFileByID          = `SELECT id, path, lang, size, mtime_ns, content_hash, flags_hash, extract_version, grammar_hash, query_hash, parse_errors, parse_stopped, caveats FROM files WHERE id = ?`
	queryFileSummaries     = `SELECT id, path, lang, size, mtime_ns, content_hash, flags_hash, extract_version, grammar_hash, query_hash FROM files ORDER BY path, id`
	queryFileSummary       = `SELECT id, path, lang, size, mtime_ns, content_hash, flags_hash, extract_version, grammar_hash, query_hash FROM files WHERE id = ?`
	queryFileByPath        = `SELECT id FROM files WHERE path_key = ?`
	queryAllFiles          = `SELECT id FROM files ORDER BY path, id`
	queryNameID            = `SELECT id FROM names WHERE text = ?`
	querySymbolByID        = `SELECT ` + symbolColumns + ` FROM symbols s JOIN names n ON n.id = s.name_id WHERE s.id = ?`
	querySymbolsByName     = `SELECT ` + symbolColumns + ` FROM symbols s JOIN names n ON n.id = s.name_id JOIN files f ON f.id = s.file_id WHERE s.name_id = ? AND s.ns = ? ORDER BY f.path, s.span_start, s.id`
	querySymbolsInScope    = `SELECT ` + symbolColumns + ` FROM symbols s JOIN names n ON n.id = s.name_id JOIN files f ON f.id = s.file_id WHERE s.scope_id = ? ORDER BY f.path, s.span_start, s.id`
	querySymbolsByFile     = `SELECT ` + symbolColumns + ` FROM symbols s JOIN names n ON n.id = s.name_id WHERE s.file_id = ? ORDER BY s.span_start, s.id`
	queryScopesByFile      = `SELECT id, parent_id, kind, name, qualified, span_start, span_end FROM scopes WHERE file_id = ? ORDER BY span_start, id`
	queryMacrosByFile      = `SELECT name, body, body_start, body_end, params, variadic, class, mods, guard, span_start, span_end, value, alias FROM macros WHERE file_id = ? ORDER BY span_start, id`
	queryMacroSetIDByFile  = `SELECT macro_set_id FROM files WHERE id = ?`
	queryMacroSetMacros    = `SELECT name, body, body_start, body_end, params, variadic, class, mods, value, alias FROM macro_set_macros WHERE set_id = ? ORDER BY ord`
	queryGuardsByFile      = `SELECT parent, kind, cond_text, branch, span_start, span_end, region_start, region_end, state, assumed FROM guards WHERE file_id = ? ORDER BY idx`
	queryOccurrencesByFile = `SELECT span_start, span_end, n.text, kind, ns, args, write, guard FROM occurrences o JOIN names n ON n.id = o.name_id WHERE o.file_id = ? ORDER BY o.file_order`
	queryIncludesByFile    = `SELECT ` + includeColumns + ` FROM includes i WHERE i.file_id = ? ORDER BY i.line, i.ord, i.id`
	queryIncludesByTail    = `SELECT ` + includeColumns + ` FROM includes i JOIN files f ON f.id = i.file_id WHERE i.tail_key = ? ORDER BY f.path, i.line, i.ord, i.id`
	queryIncludesByRaw     = `SELECT ` + includeColumns + ` FROM includes i JOIN files f ON f.id = i.file_id WHERE i.raw_norm = ? ORDER BY f.path, i.line, i.ord, i.id`
	queryIncluders         = `SELECT DISTINCT f.id, f.path FROM includes i JOIN files f ON f.id = i.file_id WHERE i.resolved_file_id = ? ORDER BY f.path`
	// occurrences_by_name index prefix (name_id, ns) narrows to the exact
	// name; the (file_id, file_order) tail drives cursor range scans.
	queryOccurrencesByName = `SELECT o.file_id, o.file_order, o.span_start, o.span_end, o.kind, o.ns, o.args, o.write, o.guard ` +
		`FROM occurrences o WHERE o.name_id = ?1 AND o.ns = ?2 ` +
		`AND (o.file_id > ?3 OR (o.file_id = ?3 AND o.file_order > ?4)) ` +
		`ORDER BY o.file_id, o.file_order LIMIT ?5`
	queryUnresolvedIncludeFiles = `SELECT DISTINCT file_id FROM includes WHERE resolved_file_id IS NULL ORDER BY file_id`
	queryStatus                 = `SELECT (SELECT COUNT(*) FROM files), (SELECT COUNT(*) FROM symbols), COALESCE((SELECT value FROM meta WHERE key = 'generation'), '0'), (SELECT COUNT(*) FROM includes), (SELECT COUNT(*) FROM includes WHERE resolved_file_id IS NULL)`
	queryGenerationValue        = `SELECT value FROM meta WHERE key = 'generation'`
)

func (s *Store) withReadTx(ctx context.Context, fn func(*sql.Tx) error) error {
	if s.closed.Load() {
		return index.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	tx, err := s.reader.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// FileFacts returns the stored facts for id. The returned slices are newly
// allocated and owned by the caller. A missing file returns index.ErrNotFound.
func (s *Store) FileFacts(ctx context.Context, id model.FileID) (model.FileFacts, error) {
	if s.closed.Load() {
		return model.FileFacts{}, index.ErrClosed
	}
	out := model.FileFacts{}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var (
			fileID, lang, size, mtimeNS, parseErrors     int64
			parseStopped                                 int
			path, extractVersion, grammarHash, queryHash string
			caveatsRaw                                   []byte
			contentHash, flagsHash                       []byte
		)
		err := tx.QueryRowContext(ctx, queryFileByID, int64(id)).Scan(
			&fileID, &path, &lang, &size, &mtimeNS, &contentHash, &flagsHash,
			&extractVersion, &grammarHash, &queryHash,
			&parseErrors, &parseStopped, &caveatsRaw,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		if len(contentHash) != len(out.ContentHash) {
			return fmt.Errorf("index/sqlite: file %d has content_hash length %d", id, len(contentHash))
		}
		if len(flagsHash) != len(out.FlagsHash) {
			return fmt.Errorf("index/sqlite: file %d has flags_hash length %d", id, len(flagsHash))
		}
		out.File = model.FileID(fileID)
		out.Path = path
		out.Lang = model.Lang(lang)
		out.Size = size
		out.MtimeNS = mtimeNS
		copy(out.ContentHash[:], contentHash)
		copy(out.FlagsHash[:], flagsHash)
		out.ExtractVersion = extractVersion
		out.GrammarHash = grammarHash
		out.QueryHash = queryHash
		out.ParseErrors = int(parseErrors)
		out.ParseStopped = parseStopped != 0
		if len(caveatsRaw) > 0 {
			if err := json.Unmarshal(caveatsRaw, &out.Caveats); err != nil {
				return fmt.Errorf("index/sqlite: decode caveats for file %d: %w", id, err)
			}
		}
		if err := loadScopes(ctx, tx, id, &out); err != nil {
			return err
		}
		if err := loadSymbols(ctx, tx, id, &out); err != nil {
			return err
		}
		if err := loadMacros(ctx, tx, id, &out); err != nil {
			return err
		}
		if err := loadGuards(ctx, tx, id, &out); err != nil {
			return err
		}
		if err := loadIncludes(ctx, tx, id, &out); err != nil {
			return err
		}
		return loadOccurrences(ctx, tx, id, &out)
	})
	if err != nil {
		return model.FileFacts{}, s.mapErr(err)
	}
	return out, nil
}

func loadScopes(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryScopesByFile, int64(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Scopes = make([]model.Scope, 0)
	for rows.Next() {
		var sid, parent, start, end int64
		var kind int
		var name, qualified string
		if err := rows.Scan(&sid, &parent, &kind, &name, &qualified, &start, &end); err != nil {
			return err
		}
		out.Scopes = append(out.Scopes, model.Scope{
			ID:        model.ScopeID(sid),
			Parent:    model.ScopeID(parent),
			Kind:      model.ScopeKind(kind),
			Name:      name,
			Qualified: qualified,
			Span:      model.Span{Start: uint32(start), End: uint32(end)},
		})
	}
	return rows.Err()
}

func loadSymbols(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, querySymbolsByFile, int64(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Symbols = make([]model.Symbol, 0)
	for rows.Next() {
		sym, err := scanSymbol(rows)
		if err != nil {
			return err
		}
		out.Symbols = append(out.Symbols, sym)
	}
	return rows.Err()
}

func loadMacros(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryMacrosByFile, int64(id))
	if err != nil {
		return err
	}
	out.Macros = make([]model.Macro, 0)
	for rows.Next() {
		var (
			name, body, paramsRaw, modsRaw, alias string
			bodyStart, bodyEnd, guard, start, end int64
			variadic, class                       int
			value                                 sql.NullInt64
		)
		if err := rows.Scan(&name, &body, &bodyStart, &bodyEnd, &paramsRaw, &variadic, &class, &modsRaw, &guard, &start, &end, &value, &alias); err != nil {
			return err
		}
		m := model.Macro{
			File:     id,
			Name:     name,
			Body:     body,
			BodySpan: model.Span{Start: uint32(bodyStart), End: uint32(bodyEnd)},
			Variadic: variadic != 0,
			Class:    model.MacroClass(class),
			Guard:    model.GuardID(guard),
			Span:     model.Span{Start: uint32(start), End: uint32(end)},
			Alias:    alias,
		}
		if err := json.Unmarshal([]byte(paramsRaw), &m.Params); err != nil {
			return fmt.Errorf("index/sqlite: decode macro params: %w", err)
		}
		if err := json.Unmarshal([]byte(modsRaw), &m.Mods); err != nil {
			return fmt.Errorf("index/sqlite: decode macro mods: %w", err)
		}
		if value.Valid {
			v := value.Int64
			m.Value = &v
		}
		out.Macros = append(out.Macros, m)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var macroSetID sql.NullInt64
	err = tx.QueryRowContext(ctx, queryMacroSetIDByFile, int64(id)).Scan(&macroSetID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if !macroSetID.Valid {
		return nil
	}
	if err := loadMacroSetMacros(ctx, tx, id, macroSetID.Int64, out); err != nil {
		return err
	}
	// File macros were read in (span_start, id) order and set macros appended
	// after them; a stable sort by span start keeps file macros first on ties,
	// matching the previous single-table ordering.
	sort.SliceStable(out.Macros, func(i, j int) bool {
		return out.Macros[i].Span.Start < out.Macros[j].Span.Start
	})
	return nil
}

func loadMacroSetMacros(ctx context.Context, tx *sql.Tx, fileID model.FileID, setID int64, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryMacroSetMacros, setID)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			name, body, paramsRaw, modsRaw, alias string
			bodyStart, bodyEnd                    int64
			variadic, class                       int
			value                                 sql.NullInt64
		)
		if err := rows.Scan(&name, &body, &bodyStart, &bodyEnd, &paramsRaw, &variadic, &class, &modsRaw, &value, &alias); err != nil {
			return err
		}
		m := model.Macro{
			File:     fileID,
			Name:     name,
			Body:     body,
			BodySpan: model.Span{Start: uint32(bodyStart), End: uint32(bodyEnd)},
			Variadic: variadic != 0,
			Class:    model.MacroClass(class),
			Guard:    model.NoGuard,
			Span:     model.Span{},
			Alias:    alias,
			Injected: true,
		}
		if err := json.Unmarshal([]byte(paramsRaw), &m.Params); err != nil {
			return fmt.Errorf("index/sqlite: decode macro params: %w", err)
		}
		if err := json.Unmarshal([]byte(modsRaw), &m.Mods); err != nil {
			return fmt.Errorf("index/sqlite: decode macro mods: %w", err)
		}
		if value.Valid {
			v := value.Int64
			m.Value = &v
		}
		out.Macros = append(out.Macros, m)
	}
	return rows.Err()
}

func loadGuards(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryGuardsByFile, int64(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Guards = make([]model.Guard, 0)
	for rows.Next() {
		var parent, kind, branch, start, end, regionStart, regionEnd, state, assumed int64
		var cond string
		if err := rows.Scan(&parent, &kind, &cond, &branch, &start, &end, &regionStart, &regionEnd, &state, &assumed); err != nil {
			return err
		}
		out.Guards = append(out.Guards, model.Guard{
			Parent:   model.GuardID(parent),
			Kind:     model.GuardKind(kind),
			CondText: cond,
			Branch:   uint8(branch),
			Span:     model.Span{Start: uint32(start), End: uint32(end)},
			Region:   model.Span{Start: uint32(regionStart), End: uint32(regionEnd)},
			State:    model.GuardState(state),
			Assumed:  assumed != 0,
		})
	}
	return rows.Err()
}

func loadIncludes(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryIncludesByFile, int64(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Includes = make([]model.IncludeEdge, 0)
	for rows.Next() {
		edge, err := scanInclude(rows)
		if err != nil {
			return err
		}
		out.Includes = append(out.Includes, edge)
	}
	return rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

// loadOccurrences reads back the use-site occurrence facts for one file.
func loadOccurrences(ctx context.Context, tx *sql.Tx, id model.FileID, out *model.FileFacts) error {
	rows, err := tx.QueryContext(ctx, queryOccurrencesByFile, int64(id))
	if err != nil {
		return err
	}
	defer rows.Close()
	out.Occurrences = make([]model.SymbolOccurrence, 0)
	for rows.Next() {
		var (
			start, end, kind, ns, args, guard int64
			name                              string
			write                             int
		)
		if err := rows.Scan(&start, &end, &name, &kind, &ns, &args, &write, &guard); err != nil {
			return err
		}
		out.Occurrences = append(out.Occurrences, model.SymbolOccurrence{
			File:  id,
			Span:  model.Span{Start: uint32(start), End: uint32(end)},
			Name:  name,
			Kind:  model.OccurrenceKind(kind),
			NS:    model.NameSpace(ns),
			Args:  uint16(args),
			Write: write != 0,
			Guard: model.GuardID(guard),
		})
	}
	return rows.Err()
}

func scanSymbol(sc rowScanner) (model.Symbol, error) {
	var (
		id, fileID, scopeID, spanStart, spanEnd, nameStart, nameEnd, targetID int64
		flags, guard                                                          int64
		kind, ns, linkage, origin                                             int
		name, qualified, scopePath, signature, doc, usr                       string
		typeBlob                                                              []byte
	)
	if err := sc.Scan(
		&id, &fileID, &name, &qualified, &kind, &ns, &scopeID, &scopePath,
		&spanStart, &spanEnd, &nameStart, &nameEnd, &signature, &doc, &typeBlob,
		&targetID, &usr, &flags, &linkage, &origin, &guard,
	); err != nil {
		return model.Symbol{}, err
	}
	typ, err := decodeType(typeBlob)
	if err != nil {
		return model.Symbol{}, fmt.Errorf("index/sqlite: decode type for symbol %d: %w", id, err)
	}
	return model.Symbol{
		ID:            int64ToSymbolID(id),
		File:          model.FileID(fileID),
		Name:          name,
		QualifiedName: qualified,
		Kind:          model.SymbolKind(kind),
		NS:            model.NameSpace(ns),
		Scope:         model.ScopeID(scopeID),
		ScopePath:     scopePath,
		Span:          model.Span{Start: uint32(spanStart), End: uint32(spanEnd)},
		NameSpan:      model.Span{Start: uint32(nameStart), End: uint32(nameEnd)},
		Signature:     signature,
		Doc:           doc,
		Type:          typ,
		Target:        int64ToSymbolID(targetID),
		USR:           usr,
		Flags:         model.SymbolFlags(flags),
		Linkage:       model.Linkage(linkage),
		Origin:        model.SymbolOrigin(origin),
		Guard:         model.GuardID(guard),
	}, nil
}

func scanInclude(sc rowScanner) (model.IncludeEdge, error) {
	var (
		fileID, line, guard, resolution, angled, form, isNext int64
		resolved                                              sql.NullInt64
		raw, rawNorm, tailKey                                 string
	)
	if err := sc.Scan(&fileID, &line, &raw, &rawNorm, &tailKey, &angled, &form, &resolved, &resolution, &guard, &isNext); err != nil {
		return model.IncludeEdge{}, err
	}
	edge := model.IncludeEdge{
		File:       model.FileID(fileID),
		Line:       uint32(line),
		Raw:        raw,
		RawNorm:    rawNorm,
		TailKey:    tailKey,
		Angled:     angled != 0,
		Form:       model.IncludeForm(form),
		Resolution: model.Resolution(resolution),
		Guard:      model.GuardID(guard),
		IsNext:     isNext != 0,
	}
	if resolved.Valid {
		edge.Resolved = model.FileID(resolved.Int64)
	}
	return edge, nil
}

// FileByPath resolves path through path_key and returns its file id.
func (s *Store) FileByPath(ctx context.Context, path string) (model.FileID, bool, error) {
	if s.closed.Load() {
		return 0, false, index.ErrClosed
	}
	pathKey := s.pathKey(path)
	var id int64
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(ctx, queryFileByPath, pathKey).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return sql.ErrNoRows
		}
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, s.mapErr(err)
	}
	return model.FileID(id), true, nil
}

// AllFiles returns every indexed file id ordered by path.
func (s *Store) AllFiles(ctx context.Context) ([]model.FileID, error) {
	out := make([]model.FileID, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, queryAllFiles)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				return err
			}
			out = append(out, model.FileID(id))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

func scanFileSummary(sc rowScanner) (index.FileSummary, error) {
	var (
		id, lang, size, mtimeNS                      int64
		path, extractVersion, grammarHash, queryHash string
		contentHash, flagsHash                       []byte
	)
	if err := sc.Scan(
		&id, &path, &lang, &size, &mtimeNS, &contentHash, &flagsHash,
		&extractVersion, &grammarHash, &queryHash,
	); err != nil {
		return index.FileSummary{}, err
	}
	var out index.FileSummary
	if len(contentHash) != len(out.ContentHash) {
		return index.FileSummary{}, fmt.Errorf("index/sqlite: file %d has content_hash length %d", id, len(contentHash))
	}
	if len(flagsHash) != len(out.FlagsHash) {
		return index.FileSummary{}, fmt.Errorf("index/sqlite: file %d has flags_hash length %d", id, len(flagsHash))
	}
	out.File = model.FileID(id)
	out.Path = path
	out.Lang = model.Lang(lang)
	out.Size = size
	out.MtimeNS = mtimeNS
	copy(out.ContentHash[:], contentHash)
	copy(out.FlagsHash[:], flagsHash)
	out.ExtractVersion = extractVersion
	out.GrammarHash = grammarHash
	out.QueryHash = queryHash
	return out, nil
}

// FileSummaries returns the metadata of every indexed file ordered by path
// and id.
func (s *Store) FileSummaries(ctx context.Context) ([]index.FileSummary, error) {
	out := make([]index.FileSummary, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, queryFileSummaries)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sum, err := scanFileSummary(rows)
			if err != nil {
				return err
			}
			out = append(out, sum)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// FileSummary returns the metadata of one file. A missing file returns
// index.ErrNotFound.
func (s *Store) FileSummary(ctx context.Context, id model.FileID) (index.FileSummary, error) {
	if s.closed.Load() {
		return index.FileSummary{}, index.ErrClosed
	}
	var out index.FileSummary
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, queryFileSummary, int64(id))
		sum, err := scanFileSummary(row)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		out = sum
		return nil
	})
	if err != nil {
		return index.FileSummary{}, s.mapErr(err)
	}
	return out, nil
}

// SymbolsByName matches (ns, name) exactly and case-sensitively.
func (s *Store) SymbolsByName(ctx context.Context, ns model.NameSpace, name string) ([]model.Symbol, error) {
	out := make([]model.Symbol, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var nameID int64
		err := tx.QueryRowContext(ctx, queryNameID, name).Scan(&nameID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, querySymbolsByName, nameID, int(ns))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sym, err := scanSymbol(rows)
			if err != nil {
				return err
			}
			out = append(out, sym)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// SymbolsInScope returns symbols declared in scope ordered by path/span/id.
func (s *Store) SymbolsInScope(ctx context.Context, scope model.ScopeID) ([]model.Symbol, error) {
	out := make([]model.Symbol, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, querySymbolsInScope, int64(scope))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			sym, err := scanSymbol(rows)
			if err != nil {
				return err
			}
			out = append(out, sym)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// SymbolByID returns one symbol by id.
func (s *Store) SymbolByID(ctx context.Context, id model.SymbolID) (model.Symbol, bool, error) {
	if s.closed.Load() {
		return model.Symbol{}, false, index.ErrClosed
	}
	var sym model.Symbol
	found := false
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		row := tx.QueryRowContext(ctx, querySymbolByID, symbolIDToInt64(id))
		got, err := scanSymbol(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		sym = got
		found = true
		return nil
	})
	if err != nil {
		return model.Symbol{}, false, s.mapErr(err)
	}
	return sym, found, nil
}

// Includes returns the raw include edges declared by file ordered by line.
func (s *Store) Includes(ctx context.Context, id model.FileID) ([]model.IncludeEdge, error) {
	out := make([]model.IncludeEdge, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, queryIncludesByFile, int64(id))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			edge, err := scanInclude(rows)
			if err != nil {
				return err
			}
			out = append(out, edge)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// FileIncludes returns the include edges of one file. A missing file returns
// index.ErrNotFound.
func (s *Store) FileIncludes(ctx context.Context, id model.FileID) ([]model.IncludeEdge, error) {
	out := make([]model.IncludeEdge, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var exists int
		err := tx.QueryRowContext(ctx, `SELECT 1 FROM files WHERE id = ?`, int64(id)).Scan(&exists)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
		}
		if err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, queryIncludesByFile, int64(id))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			edge, err := scanInclude(rows)
			if err != nil {
				return err
			}
			out = append(out, edge)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// Includers returns the distinct file ids with an edge resolved to id.
func (s *Store) Includers(ctx context.Context, id model.FileID) ([]model.FileID, error) {
	out := make([]model.FileID, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, queryIncluders, int64(id))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var fid int64
			var path string
			if err := rows.Scan(&fid, &path); err != nil {
				return err
			}
			out = append(out, model.FileID(fid))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// UnresolvedIncludeFileIDs returns the ids of files with at least one
// include edge whose resolved_file_id is NULL, ordered by id ascending.
func (s *Store) UnresolvedIncludeFileIDs(ctx context.Context) ([]model.FileID, error) {
	out := make([]model.FileID, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, queryUnresolvedIncludeFiles)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var fid int64
			if err := rows.Scan(&fid); err != nil {
				return err
			}
			out = append(out, model.FileID(fid))
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// IncludesByTail returns every raw include edge with the given tail key,
// including unresolved edges.
func (s *Store) IncludesByTail(ctx context.Context, tailKey string) ([]model.IncludeEdge, error) {
	return s.includesBy(ctx, queryIncludesByTail, tailKey)
}

// IncludesByRawNorm returns every raw include edge with the given normalized
// raw path, including unresolved edges.
func (s *Store) IncludesByRawNorm(ctx context.Context, rawNorm string) ([]model.IncludeEdge, error) {
	return s.includesBy(ctx, queryIncludesByRaw, rawNorm)
}

func (s *Store) includesBy(ctx context.Context, query, value string) ([]model.IncludeEdge, error) {
	out := make([]model.IncludeEdge, 0)
	if s.closed.Load() {
		return nil, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		rows, err := tx.QueryContext(ctx, query, value)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			edge, err := scanInclude(rows)
			if err != nil {
				return err
			}
			out = append(out, edge)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, s.mapErr(err)
	}
	return out, nil
}

// Generation returns the current monotonically increasing generation.
func (s *Store) Generation(ctx context.Context) (uint64, error) {
	if s.closed.Load() {
		return 0, index.ErrClosed
	}
	var gen uint64
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var raw string
		err := tx.QueryRowContext(ctx, queryGenerationValue).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			gen = 0
			return nil
		}
		if err != nil {
			return err
		}
		parsed, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return fmt.Errorf("index/sqlite: corrupt generation %q: %w", raw, err)
		}
		gen = parsed
		return nil
	})
	if err != nil {
		return 0, s.mapErr(err)
	}
	return gen, nil
}

// Status returns a cheap readiness snapshot derived from one query.
func (s *Store) Status(ctx context.Context) (index.Status, error) {
	if s.closed.Load() {
		return index.Status{}, index.ErrClosed
	}
	var st index.Status
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var files, symbols, includesTotal, includesUnresolved int64
		var genRaw string
		if err := tx.QueryRowContext(ctx, queryStatus).Scan(&files, &symbols, &genRaw, &includesTotal, &includesUnresolved); err != nil {
			return err
		}
		gen, err := strconv.ParseUint(genRaw, 10, 64)
		if err != nil {
			return fmt.Errorf("index/sqlite: corrupt generation %q: %w", genRaw, err)
		}
		st = index.Status{
			Ready:              true,
			Loading:            false,
			IndexedFiles:       int(files),
			Symbols:            symbols,
			Generation:         gen,
			IncludesTotal:      includesTotal,
			IncludesUnresolved: includesUnresolved,
		}
		return nil
	})
	if err != nil {
		return index.Status{}, s.mapErr(err)
	}
	return st, nil
}

// OccurrencesByName streams occurrences matching (ns, name) exactly and
// case-sensitively, ordered by (file_id, file_order), in pages of at most
// pageSize items (pageSize <= 0 means the default of 1000). The returned
// cursor resumes after the last item; Valid == false marks exhaustion.
func (s *Store) OccurrencesByName(ctx context.Context, ns model.NameSpace, name string, pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error) {
	if pageSize <= 0 {
		pageSize = index.DefaultOccurrencePageSize
	}
	page := index.OccurrencePage{Items: make([]model.SymbolOccurrence, 0)}
	if s.closed.Load() {
		return page, index.ErrClosed
	}
	err := s.withReadTx(ctx, func(tx *sql.Tx) error {
		var nameID int64
		err := tx.QueryRowContext(ctx, queryNameID, name).Scan(&nameID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var lastFile, lastOrder int64
		if after.Valid {
			lastFile, lastOrder = int64(after.LastFileID), after.LastOrder
		}
		rows, err := tx.QueryContext(ctx, queryOccurrencesByName,
			nameID, int(ns), lastFile, lastOrder, pageSize)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				fileID, order, start, end, guard int64
				kind, nsVal, args, write         int
			)
			if err := rows.Scan(&fileID, &order, &start, &end, &kind, &nsVal, &args, &write, &guard); err != nil {
				return err
			}
			page.Items = append(page.Items, model.SymbolOccurrence{
				File:  model.FileID(fileID),
				Span:  model.Span{Start: uint32(start), End: uint32(end)},
				Name:  name,
				Kind:  model.OccurrenceKind(kind),
				NS:    model.NameSpace(nsVal),
				Args:  uint16(args),
				Write: write != 0,
				Guard: model.GuardID(guard),
			})
			page.Next = index.OccurrenceCursor{
				LastFileID: model.FileID(fileID),
				LastOrder:  order,
				Valid:      true,
			}
		}
		if err := rows.Err(); err != nil {
			return err
		}
		if len(page.Items) < pageSize {
			page.Next = index.OccurrenceCursor{}
		}
		return nil
	})
	if err != nil {
		return index.OccurrencePage{}, s.mapErr(err)
	}
	return page, nil
}
