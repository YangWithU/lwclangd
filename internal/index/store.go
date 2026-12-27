package index

import (
	"context"
	"errors"

	"lwclangd/internal/model"
)

// ErrClosed indicates the Store has been closed.
var ErrClosed = errors.New("index: store closed")

// Status is a cheap readiness snapshot used by tests and LSP status/progress.
type Status struct {
	Ready        bool
	Loading      bool
	IndexedFiles int
	Symbols      int64
	Generation   uint64
	// IncludesTotal counts all include edges; IncludesUnresolved counts the
	// subset whose resolved_file_id is NULL.
	IncludesTotal      int64
	IncludesUnresolved int64
}

// Store is the persistent file-facts index. Implementations must be safe for
// concurrent reads and serialized writes. FileFacts returned by the store are
// owned by the caller and must not share mutable slices with internal state.
type Store interface {
	// ReplaceFile atomically replaces all facts for facts.File in a single
	// transaction and strictly increases Generation on success. IDs in facts
	// are content-derived and must be persisted unchanged.
	ReplaceFile(ctx context.Context, facts model.FileFacts) error
	// DeleteFile removes a file and its facts, cascading to symbols, macros,
	// includes and guards. Deleting a missing file is a no-op.
	DeleteFile(ctx context.Context, id model.FileID) error
	FileFacts(ctx context.Context, id model.FileID) (model.FileFacts, error)
	FileByPath(ctx context.Context, path string) (model.FileID, bool, error)
	AllFiles(ctx context.Context) ([]model.FileID, error)

	// SymbolsByName matches (NameSpace, Name) exactly; C/C++ identifiers are
	// case-sensitive on every platform.
	SymbolsByName(ctx context.Context, ns model.NameSpace, name string) ([]model.Symbol, error)
	SymbolsInScope(ctx context.Context, scope model.ScopeID) ([]model.Symbol, error)
	SymbolByID(ctx context.Context, id model.SymbolID) (model.Symbol, bool, error)

	// OccurrencesByName streams use-site occurrences matching (ns, name)
	// exactly, ordered by (file_id, file_order), in pages of at most
	// pageSize items (pageSize <= 0 means index.DefaultOccurrencePageSize).
	// The returned cursor resumes after the last item; see OccurrenceLookup.
	OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
		pageSize int, after OccurrenceCursor) (OccurrencePage, error)

	Includes(ctx context.Context, id model.FileID) ([]model.IncludeEdge, error)
	Includers(ctx context.Context, id model.FileID) ([]model.FileID, error)
	// IncludesByTail and IncludesByRawNorm find raw include edges for newly
	// added or removed headers. They return edges even when unresolved.
	IncludesByTail(ctx context.Context, tailKey string) ([]model.IncludeEdge, error)
	IncludesByRawNorm(ctx context.Context, rawNorm string) ([]model.IncludeEdge, error)

	Generation(ctx context.Context) (uint64, error)
	Status(ctx context.Context) (Status, error)
	Close() error
}
