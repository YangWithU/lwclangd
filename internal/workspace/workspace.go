package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"lwclangd/internal/config"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// ErrClosed reports that the workspace has been closed.
var ErrClosed = fmt.Errorf("workspace: closed: %w", model.ErrClosed)

// OverlayFactsProvider is an optional capability implemented by a Pipeline.
// FactsFor extracts facts synchronously for an overlay request without
// storing them. The workspace type-asserts the injected Pipeline for this
// interface; tests may supply a provider explicitly via WithFactsProvider.
type OverlayFactsProvider interface {
	FactsFor(ctx context.Context, req model.IndexRequest) (model.FileFacts, error)
}

// versionHashesProvider is optionally implemented by a Pipeline that can
// report the extract/grammar/query versions its stored facts carry. When the
// pipeline does not implement it, or reports ok=false, the workspace falls
// back to content/flag based checks without version-based fast skips.
type versionHashesProvider interface {
	VersionHashes() (extractVersion, grammarHash, queryHash string, ok bool)
}

type versionInfo struct {
	extractVersion string
	grammarHash    string
	queryHash      string
	ok             bool
}

func (v versionInfo) matches(e fileEntry) bool {
	if !v.ok {
		return true
	}
	return e.LastExtractVersion == v.extractVersion &&
		e.GrammarHash == v.grammarHash &&
		e.QueryHash == v.queryHash
}

func (v versionInfo) apply(e *fileEntry) {
	if !v.ok {
		return
	}
	e.LastExtractVersion = v.extractVersion
	e.GrammarHash = v.grammarHash
	e.QueryHash = v.queryHash
}

// UpdateCounts records how files entered or left the index. Counts are exact
// per processing operation and never include unchanged files.
type UpdateCounts struct {
	// Loaded counts files submitted during the initial scan.
	Loaded int
	// Added counts files newly discovered after the initial scan.
	Added int
	// Changed counts existing files re-submitted due to content or flags.
	Changed int
	// Removed counts files removed from the index.
	Removed int
	// Extracted counts successful overlay fact extractions.
	Extracted int
}

// ScanLimitHit records a library root scan that stopped at the file limit.
type ScanLimitHit struct {
	// Root is the configured root name.
	Root string
	// Path is the directory where the library scan started.
	Path string
	// Limit is the maximum number of files a library scan may add.
	Limit int
}

// Status is a cheap, non-blocking readiness snapshot for tests and LSP
// progress reporting.
type Status struct {
	Ready                     bool
	Scanning                  bool
	PendingIncludeConvergence bool
	Files                     int
	WatchedDirs               int
	Pipeline                  model.PipelineStatus
	Generation                uint64
	Updates                   UpdateCounts
	Errors                    int
	ScanLimitHits             []ScanLimitHit
	LastError                 string
	LastErrorAt               time.Time
}

type options struct {
	debounce        time.Duration
	maxDebounce     time.Duration
	factsProvider   OverlayFactsProvider
	caseInsensitive bool
	headerConfig    map[string]string
	rescanInterval  time.Duration
	fuzzy           bool
	libraryMaxFiles int
}

// Option configures a Workspace.
type Option func(*options)

// WithDebounce sets the overlay/watcher debounce window and its hard cap.
// Non-positive values keep the defaults (40ms, 200ms).
func WithDebounce(debounce, max time.Duration) Option {
	return func(o *options) {
		if debounce > 0 {
			o.debounce = debounce
		}
		if max > 0 {
			o.maxDebounce = max
		}
		if o.maxDebounce < o.debounce {
			o.maxDebounce = o.debounce
		}
	}
}

// WithFactsProvider supplies the overlay facts extractor explicitly.
func WithFactsProvider(p OverlayFactsProvider) Option {
	return func(o *options) { o.factsProvider = p }
}

// WithCaseInsensitiveFS enables or disables case-insensitive retry for exact
// include lookups. The default matches the host platform (enabled on Windows).
func WithCaseInsensitiveFS(v bool) Option {
	return func(o *options) { o.caseInsensitive = v }
}

// WithHeaderContext supplies the configured header-to-source mapping that sits
// between runtime overrides and sibling/includer discovery.
func WithHeaderContext(m map[string]string) Option {
	return func(o *options) {
		if len(m) == 0 {
			return
		}
		o.headerConfig = make(map[string]string, len(m))
		for k, v := range m {
			o.headerConfig[k] = v
		}
	}
}

// WithRescanInterval enables periodic full reconciliation. Zero disables it.
func WithRescanInterval(d time.Duration) Option {
	return func(o *options) { o.rescanInterval = d }
}

// WithFuzzyIncludes enables or disables fuzzy tail-match include resolution.
// It is enabled by default.
func WithFuzzyIncludes(v bool) Option {
	return func(o *options) { o.fuzzy = v }
}

// WithLibraryMaxFiles sets the per-library-root file scan cap. Zero means
// unlimited; negative values keep the default (50000).
func WithLibraryMaxFiles(n int) Option {
	return func(o *options) {
		if n < 0 {
			n = libraryMaxFiles
		}
		o.libraryMaxFiles = n
	}
}

type fileEntry struct {
	ID                 model.FileID
	Path               string
	PathKey            string
	RootIndex          int
	Ext                string
	IsHeader           bool
	Lang               model.Lang
	LastContentHash    [32]byte
	LastFlagsHash      [32]byte
	LastExtractHash    [32]byte
	ExtractHashKnown   bool
	LastExtractVersion string
	GrammarHash        string
	QueryHash          string
	Size               int64
	MtimeNS            int64
	HasSubmitted       bool
	Pinned             bool
}

type overlayEntry struct {
	ID        model.FileID
	Path      string
	PathKey   string
	Content   []byte
	Version   int
	Facts     *model.FileFacts
	Pending   bool
	FirstDue  time.Time
	Due       time.Time
	Seq       uint64
	Lang      model.Lang
	FlagsHash [32]byte
	Defines   []string
}

type snapshotOverlay struct {
	ID      model.FileID
	Path    string
	PathKey string
	Content []byte
	Version int
	Facts   *model.FileFacts
}

type fileView struct {
	byKey map[string]fileEntry
	byID  map[model.FileID]fileEntry
}

type pendingEvent struct {
	Kind  EventKind
	First time.Time
	Due   time.Time
}

// Workspace owns roots, file discovery, watching, overlays and read-only
// snapshots.
type Workspace struct {
	cfg      *config.Config
	store    index.Store
	pipeline Pipeline
	watcher  Watcher
	clock    Clock
	provider OverlayFactsProvider
	opts     options

	mu               sync.RWMutex
	roots            []rootInfo
	files            map[string]fileEntry
	byID             map[model.FileID]fileEntry
	view             *fileView
	overlay          map[model.FileID]*overlayEntry
	pendingEvents    map[string]pendingEvent
	pendingReconcile bool
	// wake wakes the Run loop when pending work appears (overlay debounce
	// deadlines, watcher events, reconcile requests). Without it the loop can
	// sleep on an empty select until the next unrelated event even though a
	// debounce deadline is already due.
	wake            chan struct{}
	wakeOnce        sync.Once
	watchedDirs     map[string]bool
	headerOverrides map[string]string
	headerConfig    map[string]string
	lazyRequested   map[string]bool
	includeWaiting  map[string]bool
	closed          bool
	scanning        bool
	initialDone     bool
	// deferIncludeConvergence postpones include re-resolution until an
	// explicit ConvergeIncludes pass; pendingIncludeConvergence records that
	// such a pass is still required before the workspace is Ready.
	deferIncludeConvergence   bool
	pendingIncludeConvergence bool
	updates                   UpdateCounts
	errCount                  int
	lastErr                   error
	lastErrAt                 time.Time
	scanLimitHits             []ScanLimitHit

	fsGen           atomic.Uint64
	lazySubmitCount atomic.Uint64

	cacheMu     sync.Mutex
	dirCacheGen uint64
	dirCache    map[string][]string
	fuzzyGen    uint64
	fuzzy       *fuzzyIndex
	incCacheGen uint64
	incCache    map[string][]includeDirEntry

	lazyReResolveMu sync.Mutex

	lifeMu     sync.Mutex
	running    bool
	runCancel  context.CancelFunc
	runDone    chan struct{}
	closedLife bool
	closeOnce  sync.Once
	closeErr   error
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// New constructs a Workspace. cfg may be nil, in which case config.Default()
// is used. clock may be nil, in which case the system clock is used.
func New(cfg *config.Config, store index.Store, pipeline Pipeline, watcher Watcher, clock Clock, opts ...Option) *Workspace {
	if cfg == nil {
		cfg = config.Default()
	}
	if clock == nil {
		clock = systemClock{}
	}
	o := options{
		debounce:        40 * time.Millisecond,
		maxDebounce:     200 * time.Millisecond,
		caseInsensitive: runtime.GOOS == "windows",
		fuzzy:           true,
		libraryMaxFiles: libraryMaxFiles,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(&o)
		}
	}
	if o.maxDebounce < o.debounce {
		o.maxDebounce = o.debounce
	}
	provider := o.factsProvider
	if provider == nil && pipeline != nil {
		if p, ok := pipeline.(OverlayFactsProvider); ok {
			provider = p
		}
	}
	roots := buildRootInfos(cfg)
	w := &Workspace{
		cfg:             cfg,
		store:           store,
		pipeline:        pipeline,
		watcher:         watcher,
		clock:           clock,
		provider:        provider,
		opts:            o,
		roots:           roots,
		files:           make(map[string]fileEntry),
		byID:            make(map[model.FileID]fileEntry),
		view:            &fileView{byKey: map[string]fileEntry{}, byID: map[model.FileID]fileEntry{}},
		overlay:         make(map[model.FileID]*overlayEntry),
		pendingEvents:   make(map[string]pendingEvent),
		wake:            make(chan struct{}, 1),
		watchedDirs:     make(map[string]bool),
		headerOverrides: make(map[string]string),
		headerConfig:    make(map[string]string),
		lazyRequested:   make(map[string]bool),
		includeWaiting:  make(map[string]bool),
		dirCache:        make(map[string][]string),
		incCache:        make(map[string][]includeDirEntry),
	}
	base := workspaceBaseDir(cfg, roots)
	for k, v := range o.headerConfig {
		hk := resolveRelativeKey(base, k)
		vk := resolveRelativeKey(base, v)
		w.headerConfig[hk] = vk
	}
	return w
}

func workspaceBaseDir(cfg *config.Config, roots []rootInfo) string {
	for i := range roots {
		if roots[i].kind == model.RootWorkspace {
			return roots[i].path
		}
	}
	if cfg != nil && cfg.ConfigDir != "" {
		return canonicalPath(cfg.ConfigDir)
	}
	return canonicalPath(".")
}

func resolveRelativeKey(base, p string) string {
	host := filepath.FromSlash(normalizeSlash(p))
	if !filepath.IsAbs(host) && !isWindowsSlashPath(cleanSlash(normalizeSlash(p))) {
		host = filepath.Join(base, host)
	}
	return PathKey(canonicalPath(host))
}

func (w *Workspace) publishLocked() {
	byKey := make(map[string]fileEntry, len(w.files))
	for k, v := range w.files {
		byKey[k] = v
	}
	byID := make(map[model.FileID]fileEntry, len(w.byID))
	for k, v := range w.byID {
		byID[k] = v
	}
	w.view = &fileView{byKey: byKey, byID: byID}
}

func (w *Workspace) isClosedLocked() bool { return w.closed }

// EnsureFile returns the FileID for path, registering the path in the file
// table when it is not known yet. It does not index the file.
func (w *Workspace) EnsureFile(path string) (model.FileID, error) {
	host := canonicalPath(path)
	key := PathKey(host)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isClosedLocked() {
		return 0, ErrClosed
	}
	if e, ok := w.files[key]; ok {
		return e.ID, nil
	}
	rootIdx, _ := rootForPath(w.roots, host)
	var extra []string
	if rootIdx >= 0 && rootIdx < len(w.roots) {
		extra = w.roots[rootIdx].root.Extensions
	}
	ext, isHeader, _ := extensionClass(filepath.Base(host), extra)
	lang := languageFor(ext, isHeader, w.cfg.Workspace.HeaderLanguage)
	e := fileEntry{
		ID:        fileIDForPath(host),
		Path:      host,
		PathKey:   key,
		RootIndex: rootIdx,
		Ext:       ext,
		IsHeader:  isHeader,
		Lang:      lang,
		Pinned:    true,
	}
	w.files[key] = e
	w.byID[e.ID] = e
	w.publishLocked()
	return e.ID, nil
}

// FileID returns the FileID for a known path.
func (w *Workspace) FileID(path string) (model.FileID, bool) {
	key := PathKey(canonicalPath(path))
	w.mu.RLock()
	defer w.mu.RUnlock()
	e, ok := w.files[key]
	if !ok {
		return 0, false
	}
	return e.ID, true
}

// Path returns the display path for a known FileID.
func (w *Workspace) Path(id model.FileID) (string, bool) {
	w.mu.RLock()
	e, ok := w.byID[id]
	if !ok {
		if ov, ok2 := w.overlay[id]; ok2 {
			w.mu.RUnlock()
			return ov.Path, true
		}
		w.mu.RUnlock()
	} else {
		w.mu.RUnlock()
		return e.Path, true
	}
	if w.store != nil {
		if summary, err := w.store.FileSummary(context.Background(), id); err == nil && summary.Path != "" {
			return summary.Path, true
		}
	}
	return "", false
}

// OverlayContent returns the current overlay bytes for a file, if open.
func (w *Workspace) OverlayContent(id model.FileID) ([]byte, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	ov, ok := w.overlay[id]
	if !ok {
		return nil, false
	}
	return ov.Content, true
}

// Status returns a cheap readiness snapshot.
func (w *Workspace) Status() Status {
	w.mu.RLock()
	initial := w.initialDone
	pendingIncludes := w.pendingIncludeConvergence
	var lastError string
	if w.lastErr != nil {
		lastError = w.lastErr.Error()
	}
	st := Status{
		Scanning:                  w.scanning,
		PendingIncludeConvergence: pendingIncludes,
		Files:                     len(w.files),
		WatchedDirs:               len(w.watchedDirs),
		Updates:                   w.updates,
		Errors:                    w.errCount,
		ScanLimitHits:             append([]ScanLimitHit(nil), w.scanLimitHits...),
		LastError:                 lastError,
		LastErrorAt:               w.lastErrAt,
	}
	w.mu.RUnlock()
	if w.pipeline != nil {
		st.Pipeline = w.pipeline.Status()
	}
	if w.store != nil {
		if gen, err := w.store.Generation(context.Background()); err == nil {
			st.Generation = gen
		}
	}
	st.Ready = initial && !st.Scanning && !st.PendingIncludeConvergence &&
		st.Pipeline.Queued == 0 && st.Pipeline.InFlight == 0 &&
		st.Pipeline.PendingWrites == 0
	return st
}

// SetDeferIncludeConvergence enables or disables deferred include convergence.
// While enabled, NoteIndexedFiles and reResolveForNewFile record pending work
// without touching the store. Callers run ConvergeIncludes until stable and
// then disable the mode so incremental paths resume immediate convergence.
func (w *Workspace) SetDeferIncludeConvergence(enabled bool) {
	w.mu.Lock()
	w.deferIncludeConvergence = enabled
	if enabled {
		w.pendingIncludeConvergence = true
	}
	w.mu.Unlock()
}

func (w *Workspace) includeConvergenceDeferred() bool {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.deferIncludeConvergence
}

// deferIncludeReResolve records pending include convergence and reports
// whether the caller must skip immediate re-resolution.
func (w *Workspace) deferIncludeReResolve() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.deferIncludeConvergence {
		return false
	}
	if !w.closed {
		w.pendingIncludeConvergence = true
	}
	return true
}

// LastError returns the most recent recorded I/O or watcher error.
func (w *Workspace) LastError() error {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.lastErr
}

func (w *Workspace) recordError(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	w.errCount++
	w.lastErr = err
	w.lastErrAt = w.clock.Now()
	w.mu.Unlock()
}

// recordScanLimitHit appends one library scan truncation record.
func (w *Workspace) recordScanLimitHit(root, path string, limit int) {
	w.mu.Lock()
	w.scanLimitHits = append(w.scanLimitHits, ScanLimitHit{Root: root, Path: path, Limit: limit})
	w.mu.Unlock()
}

func (w *Workspace) resetScanLimitHits() {
	w.mu.Lock()
	w.scanLimitHits = nil
	w.mu.Unlock()
}

// Snapshot returns a read-only view of the current index generation and
// overlay state.
func (w *Workspace) Snapshot() *Snapshot {
	return w.newSnapshot()
}

// Submit reads path from disk and submits it to the pipeline with Force set.
func (w *Workspace) Submit(ctx context.Context, path string) error {
	if _, err := w.EnsureFile(path); err != nil {
		return err
	}
	host := canonicalPath(path)
	key := PathKey(host)
	entry, ok := w.lookupEntry(key)
	if !ok {
		return fmt.Errorf("workspace: submit %s: unknown file", path)
	}
	content, flags, size, mtimeNS, err := w.readDiskFile(entry)
	if err != nil {
		w.recordError(err)
		return err
	}
	if w.pipeline == nil {
		return errors.New("workspace: submit: no pipeline")
	}
	req := buildIndexRequestWithFlags(entry.ID, entry.Path, content, entry.Lang, flags, true)
	hash := hashContent(content)
	req.Size = size
	req.MtimeNS = mtimeNS
	req.ContentHash = hash
	if err := w.pipeline.Submit(ctx, req); err != nil {
		w.recordError(err)
		return err
	}
	w.markIncludeWaiting(entry.Path)
	entry.LastContentHash = hash
	entry.LastFlagsHash = flags.FlagsHash
	entry.LastExtractHash = flags.ExtractHash
	entry.ExtractHashKnown = true
	entry.Size = size
	entry.MtimeNS = mtimeNS
	w.pipelineVersionHashes().apply(&entry)
	wasSubmitted := entry.HasSubmitted
	entry.HasSubmitted = true
	w.mu.Lock()
	if cur, ok := w.files[key]; ok {
		cur.LastContentHash = entry.LastContentHash
		cur.LastFlagsHash = entry.LastFlagsHash
		cur.LastExtractHash = entry.LastExtractHash
		cur.ExtractHashKnown = true
		cur.LastExtractVersion = entry.LastExtractVersion
		cur.GrammarHash = entry.GrammarHash
		cur.QueryHash = entry.QueryHash
		cur.Size = entry.Size
		cur.MtimeNS = entry.MtimeNS
		cur.HasSubmitted = true
		w.files[key] = cur
		w.byID[cur.ID] = cur
		if wasSubmitted {
			w.updates.Changed++
		} else if w.initialDone {
			w.updates.Added++
		} else {
			w.updates.Loaded++
		}
		w.publishLocked()
	}
	w.mu.Unlock()
	return nil
}

func (w *Workspace) lookupEntry(key string) (fileEntry, bool) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	e, ok := w.files[key]
	return e, ok
}

// readDiskFile reads, decodes and computes flags for a disk file.
func (w *Workspace) readDiskFile(entry fileEntry) ([]byte, effectiveFlags, int64, int64, error) {
	raw, err := os.ReadFile(entry.Path)
	if err != nil {
		return nil, effectiveFlags{}, 0, 0, fmt.Errorf("workspace: read %s: %w", entry.Path, err)
	}
	info, err := os.Stat(entry.Path)
	if err != nil {
		return nil, effectiveFlags{}, 0, 0, fmt.Errorf("workspace: stat %s: %w", entry.Path, err)
	}
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	w.mu.RUnlock()
	flags := w.effectiveFlagsFor(cfg, roots, entry.Path, entry.Lang, entry.RootIndex)
	content, err := decodeSource(raw, flags.Encoding)
	if err != nil {
		return nil, effectiveFlags{}, 0, 0, fmt.Errorf("workspace: %s: %w", entry.Path, err)
	}
	return content, flags, info.Size(), info.ModTime().UnixNano(), nil
}

func (w *Workspace) pipelineVersionHashes() versionInfo {
	if w.pipeline == nil {
		return versionInfo{}
	}
	p, ok := w.pipeline.(versionHashesProvider)
	if !ok {
		return versionInfo{}
	}
	extractVersion, grammarHash, queryHash, ok := p.VersionHashes()
	if !ok {
		return versionInfo{}
	}
	return versionInfo{
		extractVersion: extractVersion,
		grammarHash:    grammarHash,
		queryHash:      queryHash,
		ok:             true,
	}
}

// markIncludeWaiting records that path was submitted for a first store and
// needs include edges targeting it re-resolved when its batch hook fires, even
// if the indexer reports Created=false (for example a stale existing row).
func (w *Workspace) markIncludeWaiting(path string) {
	key := PathKey(canonicalPath(path))
	w.mu.Lock()
	if !w.closed {
		w.includeWaiting[key] = true
	}
	w.mu.Unlock()
}

// TakeIncludeWaiting reports whether path was waiting for include
// re-resolution and clears the mark. The indexer batch hook uses it to decide
// which non-created stored files still need re-resolution.
func (w *Workspace) TakeIncludeWaiting(path string) bool {
	key := PathKey(canonicalPath(path))
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.includeWaiting[key] {
		return false
	}
	delete(w.includeWaiting, key)
	return true
}

// DidChangeWatchedFiles enqueues externally reported file events. Events are
// debounced and processed by Tick, Flush or the Run loop.
func (w *Workspace) DidChangeWatchedFiles(_ context.Context, events []Event) error {
	w.mu.RLock()
	closed := w.closed
	w.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	if len(events) == 0 {
		return nil
	}
	now := w.clock.Now()
	w.mu.Lock()
	if w.isClosedLocked() {
		w.mu.Unlock()
		return ErrClosed
	}
	for _, ev := range events {
		w.applyPendingEventLocked(now, canonicalPath(ev.Path), ev.Kind)
	}
	w.mu.Unlock()
	w.wakeRun()
	return nil
}

func (w *Workspace) applyPendingEventLocked(now time.Time, path string, kind EventKind) {
	pe, ok := w.pendingEvents[path]
	if !ok {
		pe = pendingEvent{First: now}
	}
	pe.Kind = kind
	due := now.Add(w.opts.debounce)
	capDue := pe.First.Add(w.opts.maxDebounce)
	if due.After(capDue) {
		due = capDue
	}
	pe.Due = due
	w.pendingEvents[path] = pe
}

// UpdateConfig replaces the configuration, reconciles discovery and
// re-resolves include edges. Unchanged file content is not re-extracted unless
// extraction-relevant flags (defines, std, encoding, language) changed.
func (w *Workspace) UpdateConfig(ctx context.Context, cfg *config.Config) error {
	if cfg == nil {
		return errors.New("workspace: update config: nil config")
	}
	roots := buildRootInfos(cfg)
	w.mu.Lock()
	if w.isClosedLocked() {
		w.mu.Unlock()
		return ErrClosed
	}
	w.cfg = cfg
	w.roots = roots
	w.fsGen.Add(1)
	type overlayRefresh struct {
		ov      *overlayEntry
		path    string
		lang    model.Lang
		rootIdx int
	}
	var refresh []overlayRefresh
	for _, ov := range w.overlay {
		if e, ok := w.files[ov.PathKey]; ok {
			ov.Lang = e.Lang
			refresh = append(refresh, overlayRefresh{ov: ov, path: ov.Path, lang: e.Lang, rootIdx: e.RootIndex})
		}
	}
	w.mu.Unlock()
	for _, r := range refresh {
		flags := w.effectiveFlagsFor(cfg, roots, r.path, r.lang, r.rootIdx)
		now := w.clock.Now()
		w.mu.Lock()
		r.ov.FlagsHash = flags.FlagsHash
		if !r.ov.Pending {
			r.ov.FirstDue = now
		}
		r.ov.Pending = true
		r.ov.Due = now
		w.mu.Unlock()
	}

	if err := w.scanAll(ctx); err != nil {
		return err
	}
	return w.reResolveAllIncludes(ctx)
}

// Run performs the initial scan and then processes watcher events, debounce
// timers and periodic rescans until ctx is cancelled or Close is called.
func (w *Workspace) Run(ctx context.Context) error {
	w.lifeMu.Lock()
	if w.closedLife {
		w.lifeMu.Unlock()
		return ErrClosed
	}
	if w.running {
		w.lifeMu.Unlock()
		return errors.New("workspace: run already active")
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	w.running = true
	w.runCancel = cancel
	w.runDone = done
	w.lifeMu.Unlock()

	defer func() {
		cancel()
		w.lifeMu.Lock()
		w.running = false
		w.runCancel = nil
		close(done)
		w.lifeMu.Unlock()
	}()

	if err := w.Scan(runCtx); err != nil {
		if errors.Is(err, ErrClosed) {
			return nil
		}
		w.lifeMu.Lock()
		closedByUser := w.closedLife
		w.lifeMu.Unlock()
		if closedByUser && runCtx.Err() != nil {
			return nil
		}
		return err
	}
	if w.includeConvergenceDeferred() {
		if err := w.convergeInitialIncludes(runCtx); err != nil {
			if errors.Is(err, ErrClosed) {
				return nil
			}
			w.lifeMu.Lock()
			closedByUser := w.closedLife
			w.lifeMu.Unlock()
			if closedByUser && runCtx.Err() != nil {
				return nil
			}
			return err
		}
		w.SetDeferIncludeConvergence(false)
	}

	var events <-chan Event
	var errs <-chan error
	if w.watcher != nil {
		events = w.watcher.Events()
		errs = w.watcher.Errors()
	}
	var rescanC <-chan time.Time
	var rescanTicker *time.Ticker
	if w.opts.rescanInterval > 0 {
		rescanTicker = time.NewTicker(w.opts.rescanInterval)
		defer rescanTicker.Stop()
		rescanC = rescanTicker.C
	}
	for {
		if runCtx.Err() != nil {
			w.lifeMu.Lock()
			closedByUser := w.closedLife
			w.lifeMu.Unlock()
			if closedByUser {
				return nil
			}
			return runCtx.Err()
		}
		timer, timerC := w.nextTimer()
		select {
		case <-runCtx.Done():
			stopTimer(timer)
			continue
		case <-w.wake:
			// New pending work appeared; recompute deadlines and tick once so
			// an already-due deadline is processed without extra latency.
			stopTimer(timer)
			if err := w.Tick(runCtx); err != nil && !errors.Is(err, ErrClosed) {
				w.recordError(err)
			}
			continue
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			w.enqueueWatcherEvent(ev)
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			w.handleWatcherError(err)
		case <-timerC:
			if err := w.Tick(runCtx); err != nil && !errors.Is(err, ErrClosed) {
				w.recordError(err)
			}
		case <-rescanC:
			if err := w.Scan(runCtx); err != nil && !errors.Is(err, ErrClosed) {
				w.recordError(err)
			}
		}
		stopTimer(timer)
	}
}

func stopTimer(t *time.Timer) {
	if t == nil {
		return
	}
	if !t.Stop() {
		select {
		case <-t.C:
		default:
		}
	}
}

// wakeRun nudges the Run loop so it recomputes the next debounce deadline.
// It is a non-blocking send: the channel holds at most one token and the Run
// loop always recomputes all pending state when it fires, so dropping
// duplicates is safe.
func (w *Workspace) wakeRun() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// nextTimer returns a timer that fires when the next debounce deadline is due,
// or a short poll interval when work is pending with a fake clock.
func (w *Workspace) nextTimer() (*time.Timer, <-chan time.Time) {
	now := w.clock.Now()
	w.mu.RLock()
	next := time.Time{}
	for _, ov := range w.overlay {
		if ov.Pending && (next.IsZero() || ov.Due.Before(next)) {
			next = ov.Due
		}
	}
	for _, pe := range w.pendingEvents {
		if next.IsZero() || pe.Due.Before(next) {
			next = pe.Due
		}
	}
	pending := len(w.pendingEvents) > 0 || w.pendingReconcile
	if !pending {
		for _, ov := range w.overlay {
			if ov.Pending {
				pending = true
				break
			}
		}
	}
	w.mu.RUnlock()
	if !pending {
		return nil, nil
	}
	wait := time.Duration(0)
	if !next.IsZero() {
		wait = next.Sub(now)
		if wait < 0 {
			wait = 0
		}
	}
	if wait > 100*time.Millisecond {
		wait = 100 * time.Millisecond
	}
	if wait == 0 {
		wait = time.Millisecond
	}
	t := time.NewTimer(wait)
	return t, t.C
}

func (w *Workspace) enqueueWatcherEvent(ev Event) {
	now := w.clock.Now()
	path := canonicalPath(ev.Path)
	w.mu.Lock()
	if !w.closed {
		w.applyPendingEventLocked(now, path, ev.Kind)
	}
	w.mu.Unlock()
	w.wakeRun()
}

func (w *Workspace) handleWatcherError(err error) {
	w.recordError(err)
	w.mu.Lock()
	w.pendingReconcile = true
	w.mu.Unlock()
	w.wakeRun()
}

// Close stops the workspace, waits for Run to exit and closes the watcher.
func (w *Workspace) Close() error {
	w.closeOnce.Do(func() {
		w.lifeMu.Lock()
		w.closedLife = true
		cancel := w.runCancel
		done := w.runDone
		w.lifeMu.Unlock()
		if cancel != nil {
			cancel()
		}
		if done != nil {
			<-done
		}
		if w.watcher != nil {
			w.closeErr = w.watcher.Close()
		}
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
	})
	return w.closeErr
}

// Tick processes due debounce work and drains watcher channels.
func (w *Workspace) Tick(ctx context.Context) error { return w.process(ctx, false) }

// Flush processes all pending debounce work immediately.
func (w *Workspace) Flush(ctx context.Context) error { return w.process(ctx, true) }

func (w *Workspace) pipelineIdle() bool {
	if w.pipeline == nil {
		return true
	}
	st := w.pipeline.Status()
	return st.Queued == 0 && st.InFlight == 0 && st.PendingWrites == 0
}

func (w *Workspace) waitPipelineIdle(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		if w.pipelineIdle() {
			return nil
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// convergeInitialIncludes drains the indexing pipeline and converges include
// edges until a round reports no changes and the pipeline is idle. It runs in
// the workspace Run goroutine after the initial scan so LSP requests can queue
// while convergence progresses.
func (w *Workspace) convergeInitialIncludes(ctx context.Context) error {
	changedIdleRounds := 0
	for {
		if err := w.waitPipelineIdle(ctx); err != nil {
			return err
		}
		changed, err := w.ConvergeIncludes(ctx)
		if err != nil {
			return err
		}
		if changed {
			if !w.pipelineIdle() {
				changedIdleRounds = 0
				continue
			}
			// Resolved targets missing from the store are downgraded back to
			// unresolved by ReplaceIncludesMany. Without new pipeline work a
			// repeated changed round cannot make progress; stop after a small
			// confirmation window instead of looping forever.
			changedIdleRounds++
			if changedIdleRounds >= 3 {
				return nil
			}
			continue
		}
		if w.pipelineIdle() {
			return nil
		}
		changedIdleRounds = 0
	}
}
