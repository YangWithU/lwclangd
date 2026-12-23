package indexer

import (
	"context"

	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// Option configures an Indexer.
type Option func(*Indexer)

// WithWorkers sets the worker pool size.
func WithWorkers(n int) Option {
	return func(ix *Indexer) { ix.workers = n }
}

// WithProgress installs a progress callback invoked on pipeline status changes.
func WithProgress(fn func(model.PipelineStatus)) Option {
	return func(ix *Indexer) { ix.progress = fn }
}

// Indexer implements workspace.Pipeline. Signatures are frozen; implementation
// is owned by the indexer package.
type Indexer struct {
	rt       parse.Runtime
	extract  *extract.Extractor
	store    index.Store
	workers  int
	progress func(model.PipelineStatus)
}

// New constructs an Indexer.
func New(rt parse.Runtime, ex *extract.Extractor, store index.Store, opts ...Option) *Indexer {
	ix := &Indexer{rt: rt, extract: ex, store: store, workers: 1}
	for _, opt := range opts {
		if opt != nil {
			opt(ix)
		}
	}
	return ix
}

// Submit enqueues one file on the worker pool.
func (ix *Indexer) Submit(_ context.Context, _ model.IndexRequest) error {
	return nil
}

// IndexContent indexes one file synchronously.
func (ix *Indexer) IndexContent(_ context.Context, _ model.IndexRequest) error {
	return nil
}

// DeleteFile removes a file from the store.
func (ix *Indexer) DeleteFile(ctx context.Context, file model.FileID) error {
	return ix.store.DeleteFile(ctx, file)
}

// Status returns the current pipeline counters.
func (ix *Indexer) Status() model.PipelineStatus {
	return model.PipelineStatus{}
}
