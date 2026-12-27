package indexer

import (
	"context"
	"errors"
	"fmt"
	"time"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const (
	// writeQueueCapacity bounds the number of parsed files waiting for the
	// writer goroutine. Workers block when the queue is full.
	writeQueueCapacity = 256
	// batchMaxFiles flushes a batch as soon as it holds this many files.
	batchMaxFiles = 64
	// batchMaxWait flushes a batch when its first item has waited this long.
	batchMaxWait = 100 * time.Millisecond
	// flushTimeout bounds one batch write and its hooks. It is independent of
	// the request context so an already parsed result is not dropped when the
	// caller cancels. Large batches of real-world files can take far longer
	// than a few seconds to write, so the budget stays generous.
	flushTimeout = 2 * time.Minute
	// fallbackTimeout bounds one per-file retry after a failed batch, again on
	// an independent context: a batch timeout must not fail every file in it.
	fallbackTimeout = 30 * time.Second
)

// writeItem is one parsed file waiting to be committed by the writer
// goroutine. created is decided before the write from the store's file
// metadata.
type writeItem struct {
	task    *task
	facts   model.FileFacts
	created bool
}

// processTask parses, extracts and resolves includes for t, then hands the
// facts to the writer without waiting for the store. Parse failures complete
// the task immediately; successful results stay in flight until the writer
// reports them.
func (ix *Indexer) processTask(t *task) {
	ctx := t.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	req := t.req
	if err := ctx.Err(); err != nil {
		ix.finishTask(t, fmt.Errorf("indexer: index content file %d: %w", req.File, err), false)
		return
	}
	contentHash := contentHashFor(req)
	flagsHash := flagsHashFor(req)
	created := false
	summary, err := ix.store.FileSummary(ctx, req.File)
	switch {
	case err == nil:
		if !req.Force && ix.unchangedSummary(summary, contentHash, flagsHash, req.Lang) {
			ix.finishTask(t, nil, false)
			return
		}
	case errors.Is(err, index.ErrNotFound), errors.Is(err, model.ErrNotFound):
		created = true
	default:
		ix.finishTask(t, fmt.Errorf("indexer: load summary for file %d: %w", req.File, err), false)
		return
	}
	facts, err := ix.buildFacts(ctx, req, contentHash, flagsHash)
	if err != nil {
		ix.finishTask(t, err, false)
		return
	}
	if ix.resolver != nil {
		if err := ctx.Err(); err != nil {
			ix.finishTask(t, fmt.Errorf("indexer: resolve includes for file %d: %w", req.File, err), false)
			return
		}
		if err := ix.resolver.ResolveIncludes(ctx, &facts); err != nil {
			ix.finishTask(t, fmt.Errorf("indexer: resolve includes for file %d: %w", req.File, err), false)
			return
		}
	}
	if err := ctx.Err(); err != nil {
		ix.finishTask(t, fmt.Errorf("indexer: store file %d: %w", req.File, err), false)
		return
	}
	ix.pendingWrites.Add(1)
	ix.notify(ix.statusSnapshot())
	ix.writeCh <- writeItem{task: t, facts: facts, created: created}
}

// unchangedSummary is the metadata-only equivalent of unchanged for the
// batched write path.
func (ix *Indexer) unchangedSummary(existing index.FileSummary, contentHash, flagsHash [32]byte, lang model.Lang) bool {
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

// writer accumulates parsed files and commits them in batches until the write
// queue is closed and drained.
func (ix *Indexer) writer() {
	defer ix.writeWG.Done()
	var (
		batch  []writeItem
		timer  *time.Timer
		timerC <-chan time.Time
	)
	stopTimer := func() {
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		timerC = nil
	}
	flush := func() {
		stopTimer()
		if len(batch) == 0 {
			return
		}
		items := batch
		batch = nil
		ix.commitBatch(items)
	}
	for {
		select {
		case item, ok := <-ix.writeCh:
			if !ok {
				flush()
				return
			}
			if len(batch) == 0 {
				timer = time.NewTimer(batchMaxWait)
				timerC = timer.C
			}
			batch = append(batch, item)
			if len(batch) >= batchMaxFiles {
				flush()
			}
		case <-timerC:
			flush()
		}
	}
}

// commitBatch writes items in one transaction, falling back to per-file writes
// if the batch fails so one bad file does not fail the rest. Hooks run after
// the write and before tasks are reported complete.
func (ix *Indexer) commitBatch(items []writeItem) {
	ctx, cancel := context.WithTimeout(context.Background(), flushTimeout)
	defer cancel()
	files := make([]model.FileFacts, len(items))
	for i := range items {
		files[i] = items[i].facts
	}
	if err := ix.store.ReplaceFiles(ctx, files); err == nil {
		stored := make([]StoredFile, 0, len(items))
		for _, it := range items {
			stored = append(stored, StoredFile{Path: it.facts.Path, Created: it.created})
		}
		ix.runHooks(ctx, stored)
		for _, it := range items {
			ix.finishTask(it.task, nil, true)
		}
		return
	}
	errs := make([]error, len(items))
	stored := make([]StoredFile, 0, len(items))
	for i, it := range items {
		fileCtx, cancel := context.WithTimeout(context.Background(), fallbackTimeout)
		err := ix.store.ReplaceFile(fileCtx, it.facts)
		cancel()
		if err != nil {
			errs[i] = fmt.Errorf("indexer: store file %d: %w", it.facts.File, err)
			continue
		}
		stored = append(stored, StoredFile{Path: it.facts.Path, Created: it.created})
	}
	ix.runHooks(ctx, stored)
	for i, it := range items {
		ix.finishTask(it.task, errs[i], true)
	}
}

func (ix *Indexer) runHooks(ctx context.Context, files []StoredFile) {
	if len(files) == 0 {
		return
	}
	if ix.storedHook != nil {
		for _, f := range files {
			ix.storedHook(ctx, f.Path, f.Created)
		}
	}
	if ix.batchStoredHook != nil {
		ix.batchStoredHook(ctx, files)
	}
}
