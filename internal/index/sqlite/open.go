package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// SchemaVersion is the current SQLite schema version. A database written by a
// newer schema is rejected; an older or unknown-tool database is rebuilt.
// Version 2 reshaped the occurrences table to store syntactic use-site facts
// (name, namespace, argument count, write flag, guard). Version 3 replaced the
// per-row occurrences.name TEXT column with name_id referencing the shared
// names intern table and added occurrences_by_name for by-name streaming.
// Version 4 adds shared injected-macro sets (macro_sets/macro_set_macros and
// files.macro_set_id) and name_id indexes for candidate name cleanup.
// Version 5 makes occurrences a WITHOUT ROWID table keyed by (file_id,
// file_order), folds the standalone name_id cleanup indexes into
// occurrences_by_name(name_id, ns, file_id, file_order) and
// symbols_by_name(name_id, ns), and drops the redundant id column and
// occurrences_by_file index.
const SchemaVersion = 5

// ToolVersion identifies the index implementation that owns the database.
const ToolVersion = "lwclangd-index-sqlite-1"

// ErrUnsupportedVersion reports that the database was written by a newer,
// unknown schema version.
var ErrUnsupportedVersion = errors.New("index/sqlite: unsupported schema version")

// Versions carries the derived-index versions that must match the stored
// metadata. A mismatch rebuilds the derived index.
type Versions struct {
	ExtractVersion string
	GrammarHash    string
	QueryHash      string
}

// Option configures Store construction.
type Option func(*options)

type options struct {
	pathKey  func(string) string
	versions Versions
}

// WithPathKey installs the path_key normalization function. The default
// lowercases paths only on Windows and keeps them unchanged elsewhere.
func WithPathKey(fn func(string) string) Option {
	return func(o *options) {
		if fn != nil {
			o.pathKey = fn
		}
	}
}

// WithVersions sets the expected extract, grammar and query versions. The
// zero value stores empty version strings.
func WithVersions(v Versions) Option {
	return func(o *options) { o.versions = v }
}

func defaultPathKey(path string) string {
	if runtime.GOOS == "windows" {
		return strings.ToLower(path)
	}
	return path
}

func defaultOptions() options {
	return options{pathKey: defaultPathKey}
}

// Store is the SQLite implementation of index.Store. It owns one writer
// connection and a small pool of query-only read connections.
type Store struct {
	writer    *sql.DB
	reader    *sql.DB
	pathKey   func(string) string
	closed    atomic.Bool
	closeOnce sync.Once
	closeErr  error
	hooks     storeHooks
	now       func() time.Time

	// writeMu serializes write transactions; a token in the buffered channel
	// means a writer is active. Waiting honors the caller's context.
	writeMu chan struct{}

	// Write-path state below is owned by the holder of writeMu.
	stmts        map[string]*sql.Stmt
	stmtPrepares int
	macroCache   macroSetCache
}

// storeHooks exists only so tests can inject failures through export_test.go.
// Production code leaves it zero-valued.
type storeHooks struct {
	beforeChunk    func(table string, chunk int) error
	beforeCommit   func() error
	beforeRollback func() error
}

// sqlitePragmas returns the connection-level pragmas applied through the DSN.
// The single writer connection gets a larger page cache and in-memory temp
// store (bulk inserts sort/check large transactions); the query-only readers
// keep temp_store(FILE) and a smaller cache to stay inside the memory budget.
// Readers never write, so their wal_autocheckpoint value is inert; it stays at
// 1000 to match the historical reader configuration.
func sqlitePragmas(readOnly bool) []string {
	if readOnly {
		return []string{
			"journal_mode(WAL)",
			"synchronous(NORMAL)",
			"foreign_keys(ON)",
			"cache_size(-4096)",
			"mmap_size(0)",
			"temp_store(FILE)",
			"busy_timeout(5000)",
			"wal_autocheckpoint(1000)",
			"query_only(ON)",
		}
	}
	return []string{
		"journal_mode(WAL)",
		"synchronous(NORMAL)",
		"foreign_keys(ON)",
		"cache_size(-16384)",
		"mmap_size(0)",
		"temp_store(MEMORY)",
		"busy_timeout(5000)",
		"wal_autocheckpoint(4000)",
	}
}

func buildDSN(absPath string, readOnly bool) string {
	p := filepath.ToSlash(absPath)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	u := url.URL{Scheme: "file", Path: p}
	q := url.Values{}
	for _, pragma := range sqlitePragmas(readOnly) {
		q.Add("_pragma", pragma)
	}
	if !readOnly {
		q.Set("_txlock", "immediate")
	}
	u.RawQuery = q.Encode()
	return u.String()
}

// Open opens or creates the index database at path. It configures the schema,
// rebuilds derived data when the stored schema/tool/version metadata differs,
// and returns a Store with one writer and two read-only connections.
func Open(path string, opts ...Option) (*Store, error) {
	if strings.TrimSpace(path) == "" {
		return nil, fmt.Errorf("index/sqlite: empty database path: %w", model.ErrInvalid)
	}
	o := defaultOptions()
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("index/sqlite: resolve database path: %w", err)
	}
	writer, err := openPool(buildDSN(abs, false), 1)
	if err != nil {
		return nil, err
	}
	if err := prepareSchema(context.Background(), writer, o.versions); err != nil {
		_ = writer.Close()
		return nil, err
	}
	reader, err := openPool(buildDSN(abs, true), 2)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := reader.PingContext(ctx); err != nil {
		_ = reader.Close()
		_ = writer.Close()
		return nil, fmt.Errorf("index/sqlite: open reader: %w", err)
	}
	return &Store{
		writer:  writer,
		reader:  reader,
		pathKey: o.pathKey,
		now:     time.Now,
		writeMu: make(chan struct{}, 1),
		stmts:   make(map[string]*sql.Stmt),
	}, nil
}

func openPool(dsn string, maxConns int) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("index/sqlite: open database: %w", err)
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	db.SetConnMaxLifetime(0)
	db.SetConnMaxIdleTime(0)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("index/sqlite: ping database: %w", err)
	}
	return db, nil
}

const schemaDDL = `
CREATE TABLE meta (
  key TEXT PRIMARY KEY,
  value BLOB NOT NULL
) WITHOUT ROWID;

CREATE TABLE roots (
  id INTEGER PRIMARY KEY,
  name TEXT NOT NULL,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL,
  kind INTEGER NOT NULL,
  priority INTEGER NOT NULL,
  includes_json TEXT,
  defines_json TEXT,
  headers_only INTEGER NOT NULL,
  extensions_json TEXT,
  encoding TEXT
);

CREATE TABLE names (
  id INTEGER PRIMARY KEY,
  text TEXT NOT NULL UNIQUE,
  fold TEXT NOT NULL
);

CREATE TABLE macro_sets (
  id INTEGER PRIMARY KEY,
  hash BLOB NOT NULL UNIQUE
);

CREATE TABLE macro_set_macros (
  set_id INTEGER NOT NULL REFERENCES macro_sets(id) ON DELETE CASCADE,
  ord INTEGER NOT NULL,
  name TEXT NOT NULL,
  body TEXT NOT NULL,
  body_start INTEGER NOT NULL,
  body_end INTEGER NOT NULL,
  params TEXT NOT NULL,
  variadic INTEGER NOT NULL,
  class INTEGER NOT NULL,
  mods TEXT NOT NULL,
  value INTEGER,
  alias TEXT NOT NULL,
  PRIMARY KEY (set_id, ord)
);

CREATE TABLE files (
  id INTEGER PRIMARY KEY,
  path TEXT NOT NULL,
  path_key TEXT NOT NULL UNIQUE,
  lang INTEGER NOT NULL,
  size INTEGER NOT NULL,
  mtime_ns INTEGER NOT NULL,
  content_hash BLOB NOT NULL,
  flags_hash BLOB NOT NULL,
  extract_version TEXT NOT NULL,
  grammar_hash TEXT NOT NULL,
  query_hash TEXT NOT NULL,
  indexed_at INTEGER NOT NULL,
  parse_errors INTEGER NOT NULL,
  parse_stopped INTEGER NOT NULL,
  caveats TEXT NOT NULL,
  macro_set_id INTEGER REFERENCES macro_sets(id)
);

CREATE TABLE file_flags (
  file_id INTEGER PRIMARY KEY REFERENCES files(id) ON DELETE CASCADE,
  source TEXT NOT NULL,
  std TEXT NOT NULL,
  args_json TEXT NOT NULL
);

CREATE TABLE scopes (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  parent_id INTEGER NOT NULL,
  kind INTEGER NOT NULL,
  name TEXT NOT NULL,
  qualified TEXT NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL
);

CREATE INDEX scopes_by_file ON scopes(file_id, span_start);

CREATE TABLE symbols (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  name_id INTEGER NOT NULL REFERENCES names(id),
  ns INTEGER NOT NULL,
  kind INTEGER NOT NULL,
  qualified_name TEXT NOT NULL,
  scope_id INTEGER NOT NULL,
  scope_path TEXT NOT NULL,
  flags INTEGER NOT NULL,
  linkage INTEGER NOT NULL,
  usr TEXT NOT NULL,
  type_blob BLOB NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL,
  name_start INTEGER NOT NULL,
  name_end INTEGER NOT NULL,
  signature TEXT NOT NULL,
  doc TEXT NOT NULL,
  origin INTEGER NOT NULL,
  guard INTEGER NOT NULL,
  target_id INTEGER NOT NULL
);

CREATE INDEX symbols_by_name ON symbols(name_id, ns);
CREATE INDEX symbols_by_scope ON symbols(scope_id, span_start);
CREATE INDEX symbols_by_file ON symbols(file_id, span_start);

CREATE TABLE macros (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  file_order INTEGER NOT NULL,
  name TEXT NOT NULL,
  body TEXT NOT NULL,
  body_start INTEGER NOT NULL,
  body_end INTEGER NOT NULL,
  params TEXT NOT NULL,
  variadic INTEGER NOT NULL,
  class INTEGER NOT NULL,
  mods TEXT NOT NULL,
  guard INTEGER NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL,
  value INTEGER,
  alias TEXT NOT NULL
);

CREATE INDEX macros_by_file ON macros(file_id, file_order);

CREATE TABLE guards (
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  idx INTEGER NOT NULL,
  parent INTEGER NOT NULL,
  kind INTEGER NOT NULL,
  cond_text TEXT NOT NULL,
  branch INTEGER NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL,
  region_start INTEGER NOT NULL,
  region_end INTEGER NOT NULL,
  state INTEGER NOT NULL,
  assumed INTEGER NOT NULL,
  PRIMARY KEY (file_id, idx)
);

CREATE TABLE includes (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ord INTEGER NOT NULL,
  line INTEGER NOT NULL,
  raw TEXT NOT NULL,
  raw_norm TEXT NOT NULL,
  tail_key TEXT NOT NULL,
  angled INTEGER NOT NULL,
  form INTEGER NOT NULL,
  resolved_file_id INTEGER REFERENCES files(id) ON DELETE SET NULL,
  resolution INTEGER NOT NULL,
  guard INTEGER NOT NULL,
  is_next INTEGER NOT NULL
);

CREATE INDEX includes_by_file ON includes(file_id, line, ord);
CREATE INDEX includes_by_target ON includes(resolved_file_id);
CREATE INDEX includes_by_raw ON includes(raw_norm);
CREATE INDEX includes_by_tail ON includes(tail_key);

CREATE TABLE relations (
  id INTEGER PRIMARY KEY,
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  src_id INTEGER NOT NULL,
  dst_id INTEGER NOT NULL,
  kind INTEGER NOT NULL
);

CREATE INDEX relations_by_file ON relations(file_id);

CREATE TABLE occurrences (
  file_id INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  file_order INTEGER NOT NULL,
  span_start INTEGER NOT NULL,
  span_end INTEGER NOT NULL,
  name_id INTEGER NOT NULL REFERENCES names(id),
  kind INTEGER NOT NULL,
  ns INTEGER NOT NULL,
  args INTEGER NOT NULL,
  write INTEGER NOT NULL,
  guard INTEGER NOT NULL,
  PRIMARY KEY (file_id, file_order)
) WITHOUT ROWID;

CREATE INDEX occurrences_by_name ON occurrences(name_id, ns, file_id, file_order);
`

func schemaStatements() []string {
	parts := strings.Split(schemaDDL, ";")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		stmt := strings.TrimSpace(part)
		if stmt != "" {
			out = append(out, stmt)
		}
	}
	return out
}

func prepareSchema(ctx context.Context, writer *sql.DB, versions Versions) error {
	var tableCount int
	err := writer.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'meta'`).Scan(&tableCount)
	if err != nil {
		return fmt.Errorf("index/sqlite: read schema metadata: %w", err)
	}
	rebuild := tableCount == 0
	needMeta := false
	if !rebuild {
		state, err := inspectMeta(ctx, writer, versions)
		if err != nil {
			return err
		}
		rebuild = state.rebuild
		needMeta = state.writeMeta
	}
	if rebuild {
		return rebuildSchema(ctx, writer, versions)
	}
	if needMeta {
		return writeInitialMeta(ctx, writer, versions)
	}
	return nil
}

type metaState struct {
	rebuild   bool
	writeMeta bool
}

func inspectMeta(ctx context.Context, writer *sql.DB, versions Versions) (metaState, error) {
	schemaRaw, ok, err := readMeta(ctx, writer, "schema_version")
	if err != nil {
		return metaState{}, err
	}
	if !ok {
		return metaState{rebuild: true}, nil
	}
	schemaVer, err := strconv.Atoi(schemaRaw)
	if err != nil {
		return metaState{}, fmt.Errorf("index/sqlite: corrupt schema_version %q: %w", schemaRaw, err)
	}
	if schemaVer > SchemaVersion {
		return metaState{}, fmt.Errorf("%w: database schema %d, supported %d", ErrUnsupportedVersion, schemaVer, SchemaVersion)
	}
	if schemaVer != SchemaVersion {
		return metaState{rebuild: true}, nil
	}
	toolRaw, ok, err := readMeta(ctx, writer, "tool_version")
	if err != nil {
		return metaState{}, err
	}
	if !ok || toolRaw != ToolVersion {
		return metaState{rebuild: true}, nil
	}
	stored := Versions{}
	for _, item := range []struct {
		key string
		dst *string
	}{
		{"extract_version", &stored.ExtractVersion},
		{"grammar_hash", &stored.GrammarHash},
		{"query_hash", &stored.QueryHash},
	} {
		raw, ok, err := readMeta(ctx, writer, item.key)
		if err != nil {
			return metaState{}, err
		}
		if !ok {
			return metaState{rebuild: true}, nil
		}
		*item.dst = raw
	}
	if stored != versions {
		return metaState{rebuild: true}, nil
	}
	genRaw, ok, err := readMeta(ctx, writer, "generation")
	if err != nil {
		return metaState{}, err
	}
	if !ok {
		return metaState{writeMeta: true}, nil
	}
	if _, err := strconv.ParseUint(genRaw, 10, 64); err != nil {
		return metaState{}, fmt.Errorf("index/sqlite: corrupt generation %q: %w", genRaw, err)
	}
	return metaState{}, nil
}

func readMeta(ctx context.Context, q queryer, key string) (string, bool, error) {
	var raw []byte
	err := q.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = ?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return string(raw), true, nil
}

func writeInitialMeta(ctx context.Context, writer *sql.DB, versions Versions) error {
	tx, err := writer.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return fmt.Errorf("index/sqlite: begin meta transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertMeta(ctx, tx, versions); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("index/sqlite: commit meta transaction: %w", err)
	}
	return nil
}

func insertMeta(ctx context.Context, tx *sql.Tx, versions Versions) error {
	entries := [][2]string{
		{"schema_version", strconv.Itoa(SchemaVersion)},
		{"tool_version", ToolVersion},
		{"extract_version", versions.ExtractVersion},
		{"grammar_hash", versions.GrammarHash},
		{"query_hash", versions.QueryHash},
		{"generation", "0"},
	}
	for _, e := range entries {
		if _, err := tx.ExecContext(ctx, `INSERT INTO meta(key, value) VALUES(?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`, e[0], e[1]); err != nil {
			return fmt.Errorf("index/sqlite: write meta %s: %w", e[0], err)
		}
	}
	return nil
}

func rebuildSchema(ctx context.Context, writer *sql.DB, versions Versions) error {
	conn, err := writer.Conn(ctx)
	if err != nil {
		return fmt.Errorf("index/sqlite: acquire writer connection: %w", err)
	}
	defer conn.Close()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=OFF`); err != nil {
		return fmt.Errorf("index/sqlite: disable foreign keys for rebuild: %w", err)
	}
	restore := func() {
		_, _ = conn.ExecContext(context.Background(), `PRAGMA foreign_keys=ON`)
	}
	if err := dropAndCreate(ctx, conn, versions); err != nil {
		restore()
		return err
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys=ON`); err != nil {
		return fmt.Errorf("index/sqlite: restore foreign keys: %w", err)
	}
	return nil
}

func dropAndCreate(ctx context.Context, conn *sql.Conn, versions Versions) error {
	tx, err := conn.BeginTx(ctx, &sql.TxOptions{})
	if err != nil {
		return fmt.Errorf("index/sqlite: begin rebuild transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, `SELECT type, name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return fmt.Errorf("index/sqlite: list schema objects: %w", err)
	}
	type schemaObject struct {
		typ  string
		name string
	}
	var objects []schemaObject
	for rows.Next() {
		var obj schemaObject
		if err := rows.Scan(&obj.typ, &obj.name); err != nil {
			_ = rows.Close()
			return fmt.Errorf("index/sqlite: scan schema object: %w", err)
		}
		objects = append(objects, obj)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("index/sqlite: iterate schema objects: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("index/sqlite: close schema rows: %w", err)
	}
	// Drop triggers and views first, then tables. Indexes disappear with tables.
	for _, obj := range objects {
		if obj.typ != "trigger" && obj.typ != "view" {
			continue
		}
		if err := dropObject(ctx, tx, obj.typ, obj.name); err != nil {
			return err
		}
	}
	for _, obj := range objects {
		if obj.typ != "table" {
			continue
		}
		if err := dropObject(ctx, tx, obj.typ, obj.name); err != nil {
			return err
		}
	}
	for _, stmt := range schemaStatements() {
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("index/sqlite: apply schema: %w", err)
		}
	}
	if err := insertMeta(ctx, tx, versions); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("index/sqlite: commit rebuild: %w", err)
	}
	return nil
}

func dropObject(ctx context.Context, tx *sql.Tx, typ, name string) error {
	quoted := `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	switch typ {
	case "trigger":
		_, err := tx.ExecContext(ctx, "DROP TRIGGER IF EXISTS "+quoted)
		if err != nil {
			return fmt.Errorf("index/sqlite: drop trigger %s: %w", name, err)
		}
	case "view":
		_, err := tx.ExecContext(ctx, "DROP VIEW IF EXISTS "+quoted)
		if err != nil {
			return fmt.Errorf("index/sqlite: drop view %s: %w", name, err)
		}
	case "table":
		_, err := tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+quoted)
		if err != nil {
			return fmt.Errorf("index/sqlite: drop table %s: %w", name, err)
		}
	}
	return nil
}

type queryer interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

var _ index.Store = (*Store)(nil)
