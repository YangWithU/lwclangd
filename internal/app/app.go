// Package app is the composition root: it wires concrete implementations,
// lifecycle, cancellation and logging.
package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"go.lsp.dev/protocol"
	"go.lsp.dev/uri"

	"lwclangd/internal/analysis"
	"lwclangd/internal/cache"
	"lwclangd/internal/config"
	"lwclangd/internal/config/makefile"
	"lwclangd/internal/extract"
	"lwclangd/internal/extract/macrotable"
	"lwclangd/internal/index"
	"lwclangd/internal/index/sqlite"
	"lwclangd/internal/indexer"
	"lwclangd/internal/lsp"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
	"lwclangd/internal/parse/gotree"
	"lwclangd/internal/sysroot"
	"lwclangd/internal/workspace"
)

// Version is the CLI version reported by the version subcommand and by
// initialize's serverInfo.
const Version = "0.3.0"

// Subcommand identifies the requested CLI operation.
type Subcommand string

const (
	SubcommandServe   Subcommand = "serve"
	SubcommandIndex   Subcommand = "index"
	SubcommandInit    Subcommand = "init"
	SubcommandVersion Subcommand = "version"
	SubcommandCache   Subcommand = "cache"
)

// Args holds everything Run needs from the CLI. Streams and CWD are explicit
// so tests can run the composition root in-process without global state.
type Args struct {
	// Subcommand is serve, index or version. An empty value defaults to serve.
	Subcommand Subcommand
	// ConfigPath is an optional explicit path to a .lwclangd.toml file.
	ConfigPath string
	// Stdio is true when serve runs over stdin/stdout (the --stdio flag).
	Stdio bool
	// InitForce permits init to overwrite an existing config file.
	InitForce bool
	// InitPrint makes init print the generated config instead of writing it.
	InitPrint bool
	// CacheAction is the cache subcommand action: "list" or "prune".
	CacheAction string
	// PruneOlderThan is the --older-than override for cache prune.
	PruneOlderThan time.Duration
	// PruneOlderThanSet reports whether PruneOlderThan was explicitly given.
	PruneOlderThanSet bool
	// PruneMaxSize is the --max-size override in bytes for cache prune.
	PruneMaxSize int64
	// PruneMaxSizeSet reports whether PruneMaxSize was explicitly given.
	PruneMaxSizeSet bool
	// PruneAll makes cache prune remove all unused workspace caches.
	PruneAll bool
	// PruneDryRun makes cache prune report without deleting.
	PruneDryRun bool
	// JSONOutput makes index print a single JSON summary object to Stdout.
	JSONOutput bool
	// Jobs overrides [index] jobs when JobsSet is true. Zero selects the
	// automatic value max(1, NumCPU-1); valid values are 0..NumCPU.
	Jobs    int
	JobsSet bool
	// CPUProfile is an optional path for an index CPU profile.
	CPUProfile string
	// MemProfile is an optional path for an index heap profile.
	MemProfile string
	// Stdin, Stdout and Stderr are the process streams. Nil values fall back
	// to os.Stdin, os.Stdout and os.Stderr.
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
	// CWD is the working directory used for config discovery and root
	// resolution. An empty value uses os.Getwd.
	CWD string
	// AdditionalRoots are extra workspace folders, usually resolved from the
	// LSP initialize workspaceFolders. They are appended to the configured
	// workspace roots after automatic build-file imports.
	AdditionalRoots []string
	// Logger is an optional boundary logger. Logs always go to Stderr.
	Logger *slog.Logger
}

// Compile-time contracts for the composition root and its adapters.
var (
	_ analysis.Facts           = (*workspace.Snapshot)(nil)
	_ lsp.Service              = (*queryAdapter)(nil)
	_ lsp.Resolver             = (*queryAdapter)(nil)
	_ lsp.DocumentTextProvider = (*queryAdapter)(nil)
	_ index.Store              = (*sqlite.Store)(nil)
	_ workspace.Pipeline       = (*indexer.Indexer)(nil)
	_ indexer.IncludeResolver  = (*resolverAdapter)(nil)
	_ workspace.Clock          = systemClock{}
)

func newLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))
}

// Run composes and executes the requested subcommand, returning the process
// exit code. Errors are already reported to Stderr.
func Run(ctx context.Context, args Args) (int, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	args = normalizeArgs(args)
	if err := validateJobsArgs(args); err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 2, err
	}
	logger := args.Logger
	args.Logger = nil
	switch args.Subcommand {
	case SubcommandVersion:
		_, _ = fmt.Fprintf(args.Stdout, "lwclangd %s\n", Version)
		return 0, nil
	case SubcommandServe:
		return runServe(ctx, args, logger)
	case SubcommandIndex:
		return runIndex(ctx, args)
	case SubcommandInit:
		return runInit(ctx, args)
	case SubcommandCache:
		return runCache(ctx, args)
	default:
		err := fmt.Errorf("app: unknown subcommand %q", args.Subcommand)
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 2, err
	}
}

func validateJobsValue(jobs int) error {
	if jobs < 0 || jobs > runtime.NumCPU() {
		return fmt.Errorf("--jobs: must be in 0..%d, got %d", runtime.NumCPU(), jobs)
	}
	return nil
}

func validateJobsArgs(args Args) error {
	if !args.JobsSet {
		return nil
	}
	if args.Subcommand != SubcommandServe && args.Subcommand != SubcommandIndex {
		return errors.New("--jobs is only supported by index and serve")
	}
	return validateJobsValue(args.Jobs)
}

func normalizeArgs(args Args) Args {
	if args.Subcommand == "" {
		args.Subcommand = SubcommandServe
	}
	if args.Stdin == nil {
		args.Stdin = os.Stdin
	}
	if args.Stdout == nil {
		args.Stdout = os.Stdout
	}
	if args.Stderr == nil {
		args.Stderr = os.Stderr
	}
	if args.CWD == "" {
		if cwd, err := os.Getwd(); err == nil {
			args.CWD = cwd
		} else {
			args.CWD = "."
		}
	}
	if args.Logger == nil {
		args.Logger = newLogger(args.Stderr)
	}
	return args
}

// loadConfig reads an explicit config path or .lwclangd.toml from CWD. When
// the file is absent, config.Default() is returned with ConfigDir set to CWD.
// An invalid config is a startup error; a missing or invalid optional
// compile_commands.json only produces a warning on Stderr.
func loadConfig(args Args) (*config.Config, error) {
	cfgPath := args.ConfigPath
	if cfgPath == "" {
		cfgPath = filepath.Join(args.CWD, ".lwclangd.toml")
	} else if !filepath.IsAbs(cfgPath) {
		cfgPath = filepath.Join(args.CWD, cfgPath)
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			cfg := config.Default()
			cfg.ConfigDir = args.CWD
			cfg.Roots[0].Path = args.CWD
			cfg = importOptionalCDB(args, cfg)
			cfg = importOptionalMakefile(args, cfg)
			cfg = cfg.WithWorkspaceRoots(args.AdditionalRoots)
			return cfg, nil
		}
		return nil, fmt.Errorf("app: read config %s: %w", cfgPath, err)
	}
	cfg, err := config.Parse(data, filepath.Dir(cfgPath))
	if err != nil {
		return nil, fmt.Errorf("app: %s: %w", cfgPath, err)
	}
	cfg = importOptionalCDB(args, cfg)
	cfg = importOptionalMakefile(args, cfg)
	cfg = cfg.WithWorkspaceRoots(args.AdditionalRoots)
	return cfg, nil
}

// makefileNames lists the candidate Makefile names in GNU make's lookup order
// for one directory; the first existing name wins.
var makefileNames = []string{"GNUmakefile", "makefile", "Makefile"}

// importOptionalMakefile discovers a Makefile in CWD, parses it and any
// recursive subdirectory makefiles through the pure config/makefile package,
// and attaches the per-directory scopes. Parse and reader problems only
// produce a warning: a broken Makefile must degrade, not abort.
func importOptionalMakefile(args Args, cfg *config.Config) *config.Config {
	var mkPath string
	for _, name := range makefileNames {
		p := filepath.Join(args.CWD, name)
		if info, err := os.Stat(p); err == nil && info.Mode().IsRegular() {
			mkPath = p
			break
		}
	}
	if mkPath == "" {
		return cfg
	}
	data, err := os.ReadFile(mkPath)
	if err != nil {
		_, _ = fmt.Fprintf(args.Stderr, "lwclangd: warning: skipping %s: %v\n", mkPath, err)
		return cfg
	}
	rootSlash := filepath.ToSlash(args.CWD)
	read := func(resolved string) ([]byte, error) {
		// Confine makefile reads to the workspace root (design 4.1).
		if !withinRoot(rootSlash, resolved) {
			return nil, fmt.Errorf("path escapes workspace root: %s", resolved)
		}
		return os.ReadFile(filepath.FromSlash(resolved))
	}
	opts := makefile.DefaultParseOptions()
	opts.ListDirs = func(dirSlash string) ([]string, error) {
		if !withinRoot(rootSlash, dirSlash) {
			return nil, fmt.Errorf("scan escapes workspace root: %s", dirSlash)
		}
		entries, err := os.ReadDir(filepath.FromSlash(dirSlash))
		if err != nil {
			return nil, err
		}
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			if e.IsDir() {
				names = append(names, e.Name())
			}
		}
		return names, nil
	}
	res, err := makefile.ParseTree(data, rootSlash, filepath.ToSlash(mkPath), read, opts)
	if err != nil {
		_, _ = fmt.Fprintf(args.Stderr, "lwclangd: warning: skipping %s: %v\n", mkPath, err)
		return cfg
	}
	for _, c := range res.Caveats {
		path := mkPath
		if c.MakefilePath != "" {
			path = filepath.FromSlash(c.MakefilePath)
		}
		_, _ = fmt.Fprintf(args.Stderr, "lwclangd: makefile: %s:%d: %s: %s\n",
			path, c.Line, c.Kind, c.Detail)
	}
	return cfg.WithMakefile(res)
}

// withinRoot reports whether resolved (slash form) stays under root (slash
// form).
func withinRoot(root, resolved string) bool {
	if root == "" {
		return false
	}
	return resolved == root || strings.HasPrefix(resolved, root+"/")
}

func importOptionalCDB(args Args, cfg *config.Config) *config.Config {
	cdbPath := filepath.Join(args.CWD, "compile_commands.json")
	data, err := os.ReadFile(cdbPath)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			_, _ = fmt.Fprintf(args.Stderr, "lwclangd: warning: skipping compile_commands.json: %v\n", err)
		}
		return cfg
	}
	cc, err := config.ParseCompileCommands(data, args.CWD)
	if err != nil {
		_, _ = fmt.Fprintf(args.Stderr, "lwclangd: warning: skipping compile_commands.json: %v\n", err)
		return cfg
	}
	info, err := os.Stat(cdbPath)
	if err == nil {
		cc = cc.WithStamp(config.Stamp{ModTimeUnixNano: info.ModTime().UnixNano(), Size: info.Size()})
	}
	return cfg.WithCompileCommands(cc)
}

// macroTableNamespaces resolves [macro_table] enable/disable into the active
// namespace list. Empty enable means all known namespaces; disable removes
// entries afterwards (disable wins).
func macroTableNamespaces(mt config.MacroTableConfig) []string {
	var active []string
	if len(mt.Enable) == 0 {
		active = macrotable.Namespaces()
	} else {
		active = append([]string(nil), mt.Enable...)
	}
	if len(mt.Disable) == 0 {
		return active
	}
	off := make(map[string]bool, len(mt.Disable))
	for _, ns := range mt.Disable {
		off[ns] = true
	}
	out := make([]string, 0, len(active))
	for _, ns := range active {
		if !off[ns] {
			out = append(out, ns)
		}
	}
	return out
}

func warnf(w io.Writer, format string, args ...any) {
	if w == nil {
		return
	}
	_, _ = fmt.Fprintf(w, "lwclangd: warning: "+format+"\n", args...)
}

// openWorkspaceCache resolves the cache root, prepares the workspace cache
// directory (meta.json + owner file) and returns the release function for the
// owner file. Touch failures and owner failures only warn: the cache is not a
// correctness prerequisite.
func openWorkspaceCache(cfg *config.Config, cwd string, stderr io.Writer) (cache.Root, string, func(), error) {
	root, err := cache.ResolveRoot(cfg.Index.CacheDir)
	if err != nil {
		return cache.Root{}, "", nil, fmt.Errorf("app: %w", err)
	}
	absCWD, err := filepath.Abs(cwd)
	if err != nil {
		return cache.Root{}, "", nil, fmt.Errorf("app: resolve workspace path: %w", err)
	}
	key := cache.WorkspaceKey(workspace.PathKey(absCWD))
	wsDir := root.WorkspaceDir(key)
	// Touch clears the directory when the layout is stale, removing any owner
	// file, so it must run before AcquireOwner.
	if _, err := cache.Touch(wsDir, absCWD, Version, time.Now()); err != nil {
		warnf(stderr, "workspace cache %s: %v", wsDir, err)
	}
	release, err := cache.AcquireOwner(wsDir)
	if err != nil {
		warnf(stderr, "workspace cache owner %s: %v", wsDir, err)
		release = nil
	}
	return root, wsDir, release, nil
}

// resolverAdapter breaks the circular dependency between workspace and
// indexer: indexer needs IncludeResolver during indexing, while workspace owns
// the file tree and resolves includes. It is installed once ws is constructed.
type resolverAdapter struct {
	mu sync.RWMutex
	ws *workspace.Workspace
}

func (r *resolverAdapter) set(ws *workspace.Workspace) {
	r.mu.Lock()
	r.ws = ws
	r.mu.Unlock()
}

func (r *resolverAdapter) ResolveIncludes(ctx context.Context, facts *model.FileFacts) error {
	r.mu.RLock()
	ws := r.ws
	r.mu.RUnlock()
	if ws == nil {
		return errors.New("app: include resolver is not ready")
	}
	return ws.ResolveIncludes(ctx, facts)
}

// StoredBatch forwards a committed batch of stored files to the workspace so
// stored include edges targeting newly available headers can be re-resolved.
// The hook runs on the indexer writer goroutine before the batch tasks complete.
// A non-created file is still forwarded when the workspace marked its path as
// waiting for first-store include convergence.
func (r *resolverAdapter) StoredBatch(ctx context.Context, files []indexer.StoredFile) {
	r.mu.RLock()
	ws := r.ws
	r.mu.RUnlock()
	if ws == nil {
		return
	}
	paths := make([]string, 0, len(files))
	for _, f := range files {
		waiting := ws.TakeIncludeWaiting(f.Path)
		if f.Created || waiting {
			paths = append(paths, f.Path)
		}
	}
	if len(paths) == 0 {
		return
	}
	ws.NoteIndexedFiles(ctx, paths)
}

type resolverFunc func(context.Context, *model.FileFacts) error

func (f resolverFunc) ResolveIncludes(ctx context.Context, facts *model.FileFacts) error {
	return f(ctx, facts)
}

func versionHashOptions() []sqlite.Option {
	versions := sqlite.Versions{
		ExtractVersion: extract.ExtractVersion,
		GrammarHash:    extract.GrammarHash,
		QueryHash:      extract.QueryHash,
	}
	return []sqlite.Option{
		sqlite.WithVersions(versions),
		sqlite.WithPathKey(workspace.PathKey),
	}
}

type indexEnv struct {
	store        *sqlite.Store
	rt           *gotree.Adapter
	ws           *workspace.Workspace
	adapter      *queryAdapter
	ix           *indexer.Indexer
	watcher      *workspace.FSWatcher
	cfg          *config.Config
	ownerRelease func()
	pruneDone    chan struct{}
}

// applyBundledSysroot materializes the embedded Linux/glibc/x86_64 sysroot
// under cacheRoot and attaches it to cfg as an implicit headers-only library
// root plus its include dirs and platform defines. A materialization failure
// is a warning, not a startup error: the workspace still works with project
// headers and whatever the host provides. The returned string is the
// materialized sysroot directory name (empty on failure), used as the prune
// keep name.
func applyBundledSysroot(ctx context.Context, cfg *config.Config, cacheRoot string, stderr io.Writer) (*config.Config, string) {
	if cfg == nil {
		return nil, ""
	}
	inst, err := sysroot.Materialize(ctx, cacheRoot)
	if err != nil {
		if stderr != nil {
			_, _ = fmt.Fprintf(stderr, "lwclangd: warning: bundled sysroot unavailable: %v\n", err)
		}
		return cfg, ""
	}
	name := config.DefaultSysrootRootName
	for _, r := range cfg.Roots {
		if r.Name == name {
			name = config.DefaultSysrootRootName + "-" + sysroot.Profile
			break
		}
	}
	root := model.Root{
		Name:        name,
		Path:        inst.Root,
		Kind:        model.RootLibrary,
		Priority:    config.DefaultLibraryPriority,
		HeadersOnly: true,
		Includes:    append([]string(nil), inst.IncludeDirs()...),
	}
	return cfg.WithSysroot(root, inst.IncludeDirs(), sysroot.PredefinedDefines()), filepath.Base(inst.Root)
}

var autoPruneOnce sync.Once

// startAutoPrune launches the once-per-process background prune. The caller's
// close waits on pruneDone so stderr writes cannot race with test assertions.
func (e *indexEnv) startAutoPrune(root cache.Root, cfg *config.Config, keepSysroot string, stderr io.Writer) {
	done := make(chan struct{})
	e.pruneDone = done
	started := false
	autoPruneOnce.Do(func() {
		started = true
		opts := cache.PruneOptions{
			OlderThan:   time.Duration(cfg.Cache.MaxAgeDays) * 24 * time.Hour,
			MaxSize:     int64(cfg.Cache.MaxSizeMB) * 1024 * 1024,
			KeepSysroot: keepSysroot,
			Now:         time.Now(),
		}
		go func() {
			defer close(done)
			if _, err := cache.Prune(root, opts); err != nil {
				warnf(stderr, "cache prune: %v", err)
			}
		}()
	})
	if !started {
		close(done)
	}
}

func newIndexEnv(ctx context.Context, args Args) (*indexEnv, error) {
	return newIndexEnvWithAdapter(ctx, args, nil)
}

func newIndexEnvWithAdapter(ctx context.Context, args Args, provided *queryAdapter) (*indexEnv, error) {
	cfg, err := loadConfig(args)
	if err != nil {
		return nil, err
	}
	if args.JobsSet {
		if err := validateJobsValue(args.Jobs); err != nil {
			return nil, fmt.Errorf("app: %w", err)
		}
		cfg.Index.Jobs = args.Jobs
	}
	root, wsDir, release, err := openWorkspaceCache(cfg, args.CWD, args.Stderr)
	if err != nil {
		return nil, err
	}
	cfg, keepSysroot := applyBundledSysroot(ctx, cfg, root.SharedDir(), args.Stderr)
	dbPath := filepath.Join(wsDir, "index.db")
	store, err := sqlite.Open(dbPath, versionHashOptions()...)
	if err != nil {
		if release != nil {
			release()
		}
		return nil, fmt.Errorf("app: open index %s: %w", dbPath, err)
	}

	rt := gotree.New(parse.Config{})
	ex := extract.New(rt,
		extract.WithAssumeUndefined(cfg.AssumeUndefined),
		extract.WithMacroTable(macrotable.Select(macroTableNamespaces(cfg.MacroTable))),
	)
	resolver := &resolverAdapter{}
	ix := indexer.New(rt, ex, store,
		indexer.WithWorkers(cfg.Index.EffectiveJobs()),
		indexer.WithIncludeResolver(resolver),
		indexer.WithBatchStoredHook(resolver.StoredBatch),
	)

	env := &indexEnv{store: store, rt: rt, ix: ix, cfg: cfg, ownerRelease: release}

	fw, err := workspace.NewFSWatcher()
	if err != nil {
		_ = store.Close()
		_ = rt.Close()
		if release != nil {
			release()
		}
		return nil, fmt.Errorf("app: create file watcher: %w", err)
	}
	env.watcher = fw
	ws := workspace.New(cfg, store, ix, fw, systemClock{},
		workspace.WithFactsProvider(ix),
		workspace.WithLibraryMaxFiles(cfg.Index.LibraryMaxFiles),
	)
	resolver.set(ws)
	env.ws = ws
	adapter := provided
	if adapter == nil {
		adapter = newQueryAdapter(ws)
	} else {
		adapter.setWorkspace(ws)
	}
	env.adapter = adapter
	if cfg.Cache.AutoPrune {
		env.startAutoPrune(root, cfg, keepSysroot, args.Stderr)
	}
	return env, nil
}

func (e *indexEnv) close() {
	if e.ws != nil {
		_ = e.ws.Close()
	}
	if e.watcher != nil {
		_ = e.watcher.Close()
	}
	if e.ix != nil {
		e.ix.Shutdown()
	}
	if e.store != nil {
		_ = e.store.Close()
	}
	if e.rt != nil {
		_ = e.rt.Close()
	}
	if e.pruneDone != nil {
		<-e.pruneDone
	}
	if e.ownerRelease != nil {
		e.ownerRelease()
		e.ownerRelease = nil
	}
}

func runServe(ctx context.Context, args Args, logger *slog.Logger) (int, error) {
	if !args.Stdio {
		err := errors.New("app: serve requires --stdio (no other transport is implemented)")
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 2, err
	}
	pprofAddr, stopPprof := startPprofServer(os.Getenv("LWCLANGD_PPROF_ADDR"), args.Stderr)
	if pprofAddr != "" {
		logger.Info("pprof listening", "addr", pprofAddr)
	}
	defer stopPprof()

	adapter := newQueryAdapter(nil)
	var (
		envMu     sync.Mutex
		env       *indexEnv
		envCancel context.CancelFunc
		envDone   chan error
	)
	workspaceForProgress := func() *workspace.Workspace {
		envMu.Lock()
		defer envMu.Unlock()
		if env == nil {
			return nil
		}
		return env.ws
	}
	initialize := func(ctx context.Context, params protocol.InitializeParams) error {
		roots := initializeRoots(params, args.CWD)
		envArgs := args
		if len(roots) > 0 {
			envArgs.CWD = roots[0]
			if len(roots) > 1 {
				envArgs.AdditionalRoots = roots[1:]
			} else {
				envArgs.AdditionalRoots = nil
			}
		}
		built, err := newIndexEnvWithAdapter(ctx, envArgs, adapter)
		if err != nil {
			return err
		}
		// The initial scan defers include convergence; workspace.Run drains
		// the pipeline and converges before it reports Ready, so the ready
		// notice below fires only after include edges are settled.
		built.ws.SetDeferIncludeConvergence(true)
		wsCtx, cancel := context.WithCancel(ctx)
		done := make(chan error, 1)
		go func() { done <- built.ws.Run(wsCtx) }()

		envMu.Lock()
		env = built
		envCancel = cancel
		envDone = done
		envMu.Unlock()

		logger.Info("workspace initialized",
			"primaryRoot", envArgs.CWD,
			"workspaceFolders", len(roots),
			"configDir", built.cfg.ConfigDir,
			"roots", len(built.cfg.Roots),
		)
		return nil
	}

	progressStarter := newProgressStarter(workspaceForProgress, 250*time.Millisecond)
	readyNotice := newReadyNotice(func() *indexEnv {
		envMu.Lock()
		defer envMu.Unlock()
		return env
	}, logger)
	server := lsp.NewServer(adapter, adapter,
		lsp.WithLogger(logger),
		lsp.WithServerInfo("lwclangd", Version),
		lsp.WithProgress(progressStarter),
		lsp.WithReadyNotice(readyNotice),
		lsp.WithDocumentText(adapter.DocumentText),
		lsp.WithInitializeHandler(initialize),
	)
	logger.Info("lwclangd starting")
	code, serveErr := server.Run(ctx, args.Stdin, args.Stdout)

	envMu.Lock()
	built := env
	cancel := envCancel
	done := envDone
	env = nil
	envCancel = nil
	envDone = nil
	envMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		if runErr := <-done; runErr != nil && !errors.Is(runErr, context.Canceled) {
			logger.Error("workspace run failed", "error", runErr)
		}
	}
	if built != nil {
		built.close()
	}
	if serveErr != nil {
		logger.Error("lsp session failed", "error", serveErr)
	}
	return int(code), serveErr
}

// initializeRoots resolves the workspace roots reported by the LSP client.
// workspaceFolders wins over rootUri, which wins over the deprecated rootPath;
// when none yields an existing directory the process cwd is used so existing
// single-folder clients keep working.
func initializeRoots(params protocol.InitializeParams, fallback string) []string {
	roots := make([]string, 0, 4)
	seen := make(map[string]bool)
	addPath := func(path string) {
		path = strings.TrimSpace(path)
		if path == "" {
			return
		}
		abs, err := filepath.Abs(path)
		if err != nil {
			return
		}
		info, err := os.Stat(abs)
		if err != nil || !info.IsDir() {
			return
		}
		key := workspace.PathKey(abs)
		if seen[key] {
			return
		}
		seen[key] = true
		roots = append(roots, abs)
	}
	addURI := func(u uri.URI) {
		path, err := lsp.URIToPath(u)
		if err != nil {
			return
		}
		addPath(path)
	}
	if folders, ok := params.WorkspaceFolders.Get(); ok {
		for _, folder := range folders {
			addURI(folder.URI)
		}
	}
	if len(roots) == 0 && params.RootURI != nil {
		addURI(*params.RootURI)
	}
	if len(roots) == 0 {
		if rootPath, ok := params.RootPath.Get(); ok {
			addPath(rootPath)
		}
	}
	if len(roots) == 0 {
		addPath(fallback)
	}
	return roots
}

func runIndex(ctx context.Context, args Args) (code int, retErr error) {
	stopCPU, err := startCPUProfile(args.CPUProfile)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	defer func() {
		if err := stopCPU(); err != nil {
			_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
			if retErr == nil {
				retErr = err
				code = 1
			}
		}
		if err := writeHeapProfile(args.MemProfile); err != nil {
			_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
			if retErr == nil {
				retErr = err
				code = 1
			}
		}
	}()

	env, err := newIndexEnv(ctx, args)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	defer env.close()

	scanStart := time.Now()
	env.ws.SetDeferIncludeConvergence(true)
	defer env.ws.SetDeferIncludeConvergence(false)
	if err := env.ws.Scan(ctx); err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	// Wait for queued indexing work and converge deferred include edges until
	// a round makes no changes and the pipeline is idle. There is no built-in
	// wall-clock limit; callers abort by cancelling ctx.
	if err := convergeWorkspaceIncludes(ctx, env.ws); err != nil {
		if ctx.Err() != nil {
			err = fmt.Errorf("app: index did not finish: %w", err)
		}
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	env.ws.SetDeferIncludeConvergence(false)
	wsStatus := env.ws.Status()
	st, err := env.store.Status(ctx)
	if err != nil {
		_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
		return 1, err
	}
	if args.JSONOutput {
		summary := indexSummary{
			summaryCommon: buildSummary(env.cfg, wsStatus, st),
			ElapsedMS:     time.Since(scanStart).Milliseconds(),
			PeakRSSKB:     peakRSSKB(),
		}
		if err := json.NewEncoder(args.Stdout).Encode(summary); err != nil {
			_, _ = fmt.Fprintln(args.Stderr, "lwclangd:", err)
			return 1, err
		}
		return 0, nil
	}
	_, _ = fmt.Fprintf(args.Stdout, "files=%d symbols=%d generation=%d\n",
		st.IndexedFiles, st.Symbols, st.Generation)
	return 0, nil
}

func waitWorkspacePipelineIdle(ctx context.Context, ws *workspace.Workspace) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		st := ws.Status()
		if st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 && st.Pipeline.PendingWrites == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(10 * time.Millisecond):
		}
	}
}

// convergeWorkspaceIncludes runs the drain -> converge loop until a
// convergence round changes nothing and no new pipeline work appeared (for
// example lazy sysroot submissions triggered by ResolveIncludes).
func convergeWorkspaceIncludes(ctx context.Context, ws *workspace.Workspace) error {
	changedIdleRounds := 0
	for {
		if err := waitWorkspacePipelineIdle(ctx, ws); err != nil {
			return err
		}
		changed, err := ws.ConvergeIncludes(ctx)
		if err != nil {
			return err
		}
		if changed {
			st := ws.Status()
			if st.Pipeline.Queued != 0 || st.Pipeline.InFlight != 0 || st.Pipeline.PendingWrites != 0 {
				changedIdleRounds = 0
				continue
			}
			// Store-downgraded targets (not in the index) repeat the same
			// update each round; stop after a small confirmation window.
			changedIdleRounds++
			if changedIdleRounds >= 3 {
				return nil
			}
			continue
		}
		st := ws.Status()
		if st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 && st.Pipeline.PendingWrites == 0 {
			return nil
		}
		changedIdleRounds = 0
	}
}

// progressStarter polls ws.Status and emits a bounded window/workDoneProgress
// sequence while the initial workspace scan is running. Every begun token is
// closed on completion, cancellation or connection shutdown.
func newProgressStarter(workspaceFor func() *workspace.Workspace, interval time.Duration) lsp.ProgressStarter {
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	const token = protocol.String("lwclangd/index")
	return func(ctx context.Context, reporter lsp.ProgressReporter) {
		go func() {
			started := false
			ticker := time.NewTicker(interval)
			defer ticker.Stop()
			defer func() {
				if started {
					reporter.End(token, "indexing finished")
				}
			}()
			report := func() bool {
				ws := workspaceFor()
				if ws == nil {
					return false
				}
				st := ws.Status()
				switch {
				case !started && st.Scanning:
					started = true
					reporter.Begin(token, "Indexing workspace", false)
				case !started:
					return false
				}
				done := st.Pipeline.Completed
				total := st.Files
				if total < done {
					total = done
				}
				var pct *uint32
				if total > 0 {
					v := uint32(done * 100 / total)
					if v > 100 {
						v = 100
					}
					pct = &v
				}
				message := fmt.Sprintf("%d/%d files", done, total)
				if st.Ready {
					reporter.End(token, message)
					started = false
					return true
				}
				reporter.Report(token, message, pct)
				return false
			}
			if report() {
				return
			}
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if report() {
						return
					}
				}
			}
		}()
	}
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// newReadyNotice polls the workspace until its initial scan is ready and then
// logs and notifies the indexing summary exactly once per connection.
func newReadyNotice(envFor func() *indexEnv, logger *slog.Logger) func(ctx context.Context, notify lsp.Notifier) {
	return func(ctx context.Context, notify lsp.Notifier) {
		go func() {
			ticker := time.NewTicker(100 * time.Millisecond)
			defer ticker.Stop()
			for {
				if env := envFor(); env != nil && env.ws != nil && env.ws.Status().Ready {
					summary, err := buildServeSummary(ctx, env)
					if err != nil {
						logger.Warn("indexing summary unavailable", "error", err)
						return
					}
					logger.Info("indexing summary", summaryLogArgs(summary)...)
					if err := notify("lwclangd/indexSummary", summary); err != nil {
						logger.Debug("index summary notification failed", "error", err)
					}
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		}()
	}
}
