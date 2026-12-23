package workspace

import (
	"context"
	"time"

	"lwclangd/internal/model"
)

// Pipeline is the narrow port from workspace to the indexer.
type Pipeline interface {
	// Submit enqueues work on the indexer worker pool.
	Submit(ctx context.Context, req model.IndexRequest) error
	// IndexContent indexes one file synchronously.
	IndexContent(ctx context.Context, req model.IndexRequest) error
	DeleteFile(ctx context.Context, file model.FileID) error
	Status() model.PipelineStatus
}

// EventKind classifies a filesystem watch event.
type EventKind uint8

const (
	EventCreate EventKind = iota
	EventWrite
	EventRemove
	EventRename
	EventChmod
)

// Event is one normalized filesystem event.
type Event struct {
	Path string
	Kind EventKind
}

// Watcher is the narrow filesystem-watch port. Implementations must not
// recursively watch directories themselves; workspace adds each directory.
type Watcher interface {
	Add(dir string) error
	Remove(dir string) error
	Events() <-chan Event
	Errors() <-chan error
	Close() error
}

// Clock is injected for deterministic debounce and cache tests.
type Clock interface {
	Now() time.Time
}
