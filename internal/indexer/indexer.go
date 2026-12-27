package indexer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"

	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

const defaultWorkers = 2

// Option configures an Indexer.
type Option func(*Indexer)

// WithWorkers sets the worker pool size.
func WithWorkers(n int) Option {
	return func(ix *Indexer) { ix.workers = n }
}

// WithProgress installs a progress callback invoked on pipeline status changes.
// The callback may run concurrently from Submit, workers and Shutdown; it must
// be safe for concurrent use and must not block.
func WithProgress(fn func(model.PipelineStatus)) Option {
	return func(ix *Indexer) { ix.progress = fn }
}

// ErrorHandler receives errors from asynchronous Submit tasks.
type ErrorHandler func(req model.IndexRequest, err error)

// WithErrorHandler installs a callback for errors from asynchronous tasks. The
// callback may run concurrently from multiple workers; it must be safe for
// concurrent use. Errors from synchronous IndexContent calls are returned
// directly and are not sent to the handler.
func WithErrorHandler(fn ErrorHandler) Option {
	return func(ix *Indexer) { ix.errHandler = fn }
}

// IncludeResolver resolves raw include edges in facts before they are stored.
// It is implemented by workspace, which owns roots and the file tree.
type IncludeResolver interface {
	ResolveIncludes(ctx context.Context, facts *model.FileFacts) error
}

// WithIncludeResolver installs the include resolver used before storage.
func WithIncludeResolver(r IncludeResolver) Option {
	return func(ix *Indexer) { ix.resolver = r }
}

// FileStoredHook is called after a file's facts have been committed to the
// store. created reports whether the store had no facts for the file before
// this write. It runs on the indexing goroutine before the task completes, so
// pipeline status does not report the task as finished until the hook returns.
type FileStoredHook func(ctx context.Context, path string, created bool)

// WithFileStoredHook installs fn to run after each successful store write.
// Workspace uses it to re-resolve stored include edges targeting newly stored
// files, so include resolution does not depend on indexing order.
func WithFileStoredHook(fn FileStoredHook) Option {
	return func(ix *Indexer) { ix.storedHook = fn }
}

// StoredFile describes one file that was successfully committed to the store.
// Created reports whether the store had no facts for the file before the
// write.
type StoredFile struct {
	Path    string
	Created bool
}

// BatchStoredHook is called once per committed batch of files, in batch order.
// It runs on the writer goroutine before the batch's tasks complete, so
// pipeline status does not report those tasks as finished until the hook
// returns.
type BatchStoredHook func(ctx context.Context, files []StoredFile)

// WithBatchStoredHook installs fn to run once per successfully committed
// batch. Synchronous IndexContent writes call it with a single-element slice.
func WithBatchStoredHook(fn BatchStoredHook) Option {
	return func(ix *Indexer) { ix.batchStoredHook = fn }
}

// Priority orders queued indexing work. Higher values are scheduled first.
type Priority int

const (
	// PriorityLibrary is for library-root headers.
	PriorityLibrary Priority = iota
	// PriorityWorkspace is for workspace files and is the Submit default.
	PriorityWorkspace
	// PriorityOpened is for opened or overlaid files.
	PriorityOpened
)

// extractor is the internal seam over *extract.Extractor so tests can inject
// extraction behavior without changing the frozen New signature.
type extractor interface {
	Extract(ctx context.Context, tree *parse.Tree, meta extract.Meta) (model.FileFacts, error)
	ChooseLang(ctx context.Context, src []byte, hint model.Lang) (model.Lang, *parse.Tree, error)
}

type extractExtractor struct {
	ex *extract.Extractor
}

func (e extractExtractor) Extract(ctx context.Context, tree *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
	return e.ex.Extract(ctx, tree, meta)
}

func (e extractExtractor) ChooseLang(ctx context.Context, src []byte, hint model.Lang) (model.Lang, *parse.Tree, error) {
	return e.ex.ChooseLang(ctx, src, hint)
}

// versionReporter is optionally implemented by an extractor that can report
// the extract, grammar and query versions it produces.
type versionReporter interface {
	VersionHashes() (extractVersion, grammarHash, queryHash string)
}

type versionHashes struct {
	extractVersion string
	grammarHash    string
	queryHash      string
	known          bool
}

// Indexer implements workspace.Pipeline. Signatures are frozen; implementation
// is owned by the indexer package.
type Indexer struct {
	rt              parse.Runtime
	ex              extractor
	store           index.Store
	workers         int
	progress        func(model.PipelineStatus)
	resolver        IncludeResolver
	storedHook      FileStoredHook
	batchStoredHook BatchStoredHook
	errHandler      ErrorHandler
	versions        versionHashes

	mu            sync.Mutex
	cond          *sync.Cond
	closed        bool
	started       bool
	shutdownDone  chan struct{}
	nextSeq       int64
	pending       map[model.FileID][]*task
	queuedKeys    map[dedupeKey]*task
	busy          map[model.FileID]dedupeKey
	ready         readyHeap
	queued        atomic.Int64
	inFlight      atomic.Int64
	pendingWrites atomic.Int64
	completed     atomic.Int64
	failed        atomic.Int64
	timeout       atomic.Int64
	budget        atomic.Int64
	tooLarge      atomic.Int64
	otherFailed   atomic.Int64
	wg            sync.WaitGroup
	writeWG       sync.WaitGroup
	writeCh       chan writeItem
}

// New constructs an Indexer.
func New(rt parse.Runtime, ex *extract.Extractor, store index.Store, opts ...Option) *Indexer {
	var ext extractor
	if ex != nil {
		ext = extractExtractor{ex: ex}
	}
	return newIndexer(rt, ext, store, opts...)
}

func newIndexer(rt parse.Runtime, ex extractor, store index.Store, opts ...Option) *Indexer {
	ix := &Indexer{
		rt:           rt,
		ex:           ex,
		store:        store,
		workers:      defaultWorkers,
		pending:      make(map[model.FileID][]*task),
		queuedKeys:   make(map[dedupeKey]*task),
		busy:         make(map[model.FileID]dedupeKey),
		shutdownDone: make(chan struct{}),
		writeCh:      make(chan writeItem, writeQueueCapacity),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(ix)
		}
	}
	if ix.workers <= 0 {
		ix.workers = defaultWorkers
	}
	initPool(ix)
	if v, ok := detectVersionHashes(ex); ok {
		ix.versions = v
	}
	return ix
}

func detectVersionHashes(ex extractor) (versionHashes, bool) {
	if ex == nil {
		return versionHashes{}, false
	}
	if vr, ok := ex.(versionReporter); ok {
		e, g, q := vr.VersionHashes()
		return versionHashes{extractVersion: e, grammarHash: g, queryHash: q, known: true}, true
	}
	if w, ok := ex.(extractExtractor); ok && w.ex != nil {
		if vr, ok := any(w.ex).(versionReporter); ok {
			e, g, q := vr.VersionHashes()
			return versionHashes{extractVersion: e, grammarHash: g, queryHash: q, known: true}, true
		}
	}
	return versionHashes{}, false
}

// IndexContent indexes one file synchronously.
func (ix *Indexer) IndexContent(ctx context.Context, req model.IndexRequest) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.File == 0 {
		return fmt.Errorf("indexer: index content: zero file id: %w", model.ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("indexer: index content file %d: %w", req.File, err)
	}
	contentHash := contentHashFor(req)
	flagsHash := flagsHashFor(req)
	var existing model.FileFacts
	loaded := false
	created := false
	if !req.Force || ix.storedHook != nil || ix.batchStoredHook != nil {
		facts, err := ix.store.FileFacts(ctx, req.File)
		switch {
		case err == nil:
			existing = facts
			loaded = true
		case errors.Is(err, index.ErrNotFound), errors.Is(err, model.ErrNotFound):
			created = true
		default:
			return fmt.Errorf("indexer: load facts for file %d: %w", req.File, err)
		}
	}
	if loaded && !req.Force && ix.unchanged(existing, contentHash, flagsHash, req.Lang) {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("indexer: index content file %d: %w", req.File, err)
		}
		return nil
	}
	facts, err := ix.buildFacts(ctx, req, contentHash, flagsHash)
	if err != nil {
		return err
	}
	if ix.resolver != nil {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("indexer: resolve includes for file %d: %w", req.File, err)
		}
		if err := ix.resolver.ResolveIncludes(ctx, &facts); err != nil {
			return fmt.Errorf("indexer: resolve includes for file %d: %w", req.File, err)
		}
	}
	if err := ctx.Err(); err != nil {
		return fmt.Errorf("indexer: store file %d: %w", req.File, err)
	}
	if err := ix.store.ReplaceFile(ctx, facts); err != nil {
		return fmt.Errorf("indexer: store file %d: %w", req.File, err)
	}
	if ix.storedHook != nil {
		ix.storedHook(ctx, req.Path, created)
	}
	if ix.batchStoredHook != nil {
		ix.batchStoredHook(ctx, []StoredFile{{Path: req.Path, Created: created}})
	}
	return nil
}

// FactsFor parses and extracts req.Content and returns FileFacts without
// storing them. It performs the same parse and extract steps as IndexContent
// but skips the include resolver and the store.
func (ix *Indexer) FactsFor(ctx context.Context, req model.IndexRequest) (model.FileFacts, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if req.File == 0 {
		return model.FileFacts{}, fmt.Errorf("indexer: facts for: zero file id: %w", model.ErrInvalid)
	}
	if err := ctx.Err(); err != nil {
		return model.FileFacts{}, fmt.Errorf("indexer: facts for file %d: %w", req.File, err)
	}
	contentHash := contentHashFor(req)
	flagsHash := flagsHashFor(req)
	return ix.buildFacts(ctx, req, contentHash, flagsHash)
}

// DeleteFile removes a file from the store.
func (ix *Indexer) DeleteFile(ctx context.Context, file model.FileID) error {
	return ix.store.DeleteFile(ctx, file)
}

// Status returns the current pipeline counters for work submitted through
// Submit and SubmitPriority. Synchronous IndexContent and DeleteFile calls are
// not counted.
func (ix *Indexer) Status() model.PipelineStatus {
	return ix.statusSnapshot()
}

func (ix *Indexer) unchanged(existing model.FileFacts, contentHash, flagsHash [32]byte, lang model.Lang) bool {
	if existing.ContentHash != contentHash || existing.FlagsHash != flagsHash {
		return false
	}
	if lang != model.LangUnknown && existing.Lang != lang {
		return false
	}
	if !ix.versions.known {
		return true
	}
	return existing.ExtractVersion == ix.versions.extractVersion &&
		existing.GrammarHash == ix.versions.grammarHash &&
		existing.QueryHash == ix.versions.queryHash
}

func flagsHashFor(req model.IndexRequest) [32]byte {
	if req.FlagsHash != ([32]byte{}) {
		return req.FlagsHash
	}
	return sha256.Sum256([]byte("lwclangd:flags:" + req.Lang.String()))
}

func contentHashFor(req model.IndexRequest) [32]byte {
	if req.ContentHash != ([32]byte{}) {
		return req.ContentHash
	}
	return sha256.Sum256(req.Content)
}

func (ix *Indexer) buildFacts(ctx context.Context, req model.IndexRequest, contentHash, flagsHash [32]byte) (model.FileFacts, error) {
	if err := ctx.Err(); err != nil {
		return model.FileFacts{}, fmt.Errorf("indexer: parse file %d: %w", req.File, err)
	}
	lang, tree, partial, err := ix.parseTree(ctx, req)
	if err != nil {
		return model.FileFacts{}, err
	}
	defer tree.Release()
	if err := ctx.Err(); err != nil {
		return model.FileFacts{}, fmt.Errorf("indexer: extract file %d: %w", req.File, err)
	}
	if ix.ex == nil {
		return model.FileFacts{}, fmt.Errorf("indexer: extract file %d: nil extractor: %w", req.File, model.ErrInvalid)
	}
	meta := extract.Meta{
		File:           req.File,
		Path:           req.Path,
		Lang:           lang,
		ContentHash:    contentHash,
		FlagsHash:      flagsHash,
		ExtractVersion: ix.versions.extractVersion,
		GrammarHash:    ix.versions.grammarHash,
		QueryHash:      ix.versions.queryHash,
		Defines:        req.Defines,
	}
	facts, err := ix.ex.Extract(ctx, tree, meta)
	if err != nil {
		return model.FileFacts{}, fmt.Errorf("indexer: extract file %d: %w", req.File, err)
	}
	facts.Size = req.Size
	facts.MtimeNS = req.MtimeNS
	if err := ctx.Err(); err != nil {
		return model.FileFacts{}, fmt.Errorf("indexer: extract file %d: %w", req.File, err)
	}
	if partial {
		markParseStopped(&facts)
	}
	return facts, nil
}

func (ix *Indexer) parseTree(ctx context.Context, req model.IndexRequest) (model.Lang, *parse.Tree, bool, error) {
	if req.Lang == model.LangUnknown {
		if ix.ex == nil {
			return 0, nil, false, fmt.Errorf("indexer: choose language for file %d: nil extractor: %w", req.File, model.ErrInvalid)
		}
		lang, tree, err := ix.ex.ChooseLang(ctx, req.Content, req.Lang)
		if err != nil && !errors.Is(err, parse.ErrStopped) {
			tree.Release()
			return 0, nil, false, fmt.Errorf("indexer: choose language for file %d: %w", req.File, err)
		}
		if tree != nil {
			if lang == model.LangUnknown {
				lang = tree.Lang()
			}
			partial := errors.Is(err, parse.ErrStopped) || treeStopped(tree)
			return lang, tree, partial, nil
		}
		if err != nil {
			return 0, nil, false, fmt.Errorf("indexer: choose language for file %d: %w", req.File, err)
		}
		if ix.rt == nil {
			return 0, nil, false, fmt.Errorf("indexer: parse file %d: nil runtime: %w", req.File, model.ErrInvalid)
		}
		return ix.parseWith(ctx, req, lang)
	}
	if ix.rt == nil {
		return 0, nil, false, fmt.Errorf("indexer: parse file %d: nil runtime: %w", req.File, model.ErrInvalid)
	}
	return ix.parseWith(ctx, req, req.Lang)
}

func (ix *Indexer) parseWith(ctx context.Context, req model.IndexRequest, lang model.Lang) (model.Lang, *parse.Tree, bool, error) {
	tree, err := ix.rt.Parse(ctx, lang, req.Content)
	if err != nil {
		if !errors.Is(err, parse.ErrStopped) || tree == nil {
			tree.Release()
			return 0, nil, false, fmt.Errorf("indexer: parse file %d: %w", req.File, err)
		}
	}
	if tree == nil {
		return 0, nil, false, fmt.Errorf("indexer: parse file %d: nil tree", req.File)
	}
	partial := err != nil || treeStopped(tree)
	return lang, tree, partial, nil
}

func treeStopped(tree *parse.Tree) bool {
	if tree == nil {
		return false
	}
	stopped, _ := tree.Stopped()
	return stopped
}

func markParseStopped(facts *model.FileFacts) {
	facts.ParseStopped = true
	for _, c := range facts.Caveats {
		if c == model.CaveatParseStopped {
			return
		}
	}
	facts.Caveats = append(facts.Caveats, model.CaveatParseStopped)
}

// VersionHashes reports the extract/grammar/query version identifiers the
// indexer writes into stored facts. ok is false when the extractor could not
// report them, in which case callers must not use version-based fast skips.
func (ix *Indexer) VersionHashes() (extractVersion, grammarHash, queryHash string, ok bool) {
	return ix.versions.extractVersion, ix.versions.grammarHash, ix.versions.queryHash, ix.versions.known
}
