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

// FileSummary is the per-file metadata stored in the files table without the
// file's symbols, macros, includes, guards or occurrences.
type FileSummary struct {
	File           model.FileID
	Path           string
	Lang           model.Lang
	Size           int64
	MtimeNS        int64
	ContentHash    [32]byte
	FlagsHash      [32]byte
	ExtractVersion string
	GrammarHash    string
	QueryHash      string
}

// IncludeUpdate is one file's include-edge replacement in a batch update.
type IncludeUpdate struct {
	File     model.FileID
	Includes []model.IncludeEdge
}

// Store is the persistent file-facts index. Implementations must be safe for
// concurrent reads and serialized writes. FileFacts returned by the store are
// owned by the caller and must not share mutable slices with internal state.
type Store interface {
	// ReplaceFile atomically replaces all facts for facts.File in a single
	// transaction and strictly increases Generation on success. IDs in facts
	// are content-derived and must be persisted unchanged.
	ReplaceFile(ctx context.Context, facts model.FileFacts) error
	// ReplaceFiles atomically replaces all facts in files in a single
	// transaction and increases Generation once for the whole batch. If any
	// facts entry is invalid or the transaction fails, nothing is persisted.
	ReplaceFiles(ctx context.Context, files []model.FileFacts) error
	// DeleteFile removes a file and its facts, cascading to symbols, macros,
	// includes and guards. Deleting a missing file is a no-op.
	DeleteFile(ctx context.Context, id model.FileID) error
	FileFacts(ctx context.Context, id model.FileID) (model.FileFacts, error)
	// FileSummaries returns the metadata of every indexed file ordered by
	// path and id.
	FileSummaries(ctx context.Context) ([]FileSummary, error)
	// FileSummary returns the metadata of one file. A missing file returns
	// index.ErrNotFound.
	FileSummary(ctx context.Context, id model.FileID) (FileSummary, error)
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
	// FileIncludes returns the include edges of one file. A missing file
	// returns index.ErrNotFound.
	FileIncludes(ctx context.Context, id model.FileID) ([]model.IncludeEdge, error)
	// ReplaceIncludes replaces the include edges of one existing file and
	// increases Generation on success without touching any other fact table.
	// A missing file returns index.ErrNotFound.
	ReplaceIncludes(ctx context.Context, id model.FileID, includes []model.IncludeEdge) error
	// UnresolvedIncludeFileIDs returns the ids of files with at least one
	// include edge whose resolved_file_id is NULL, ordered by id ascending.
	UnresolvedIncludeFileIDs(ctx context.Context) ([]model.FileID, error)
	// ReplaceIncludesMany replaces the include edges of multiple files in one
	// transaction and increases Generation once on success. Files missing from
	// the index are skipped; an empty update or a batch where every file is
	// skipped does not increase Generation.
	ReplaceIncludesMany(ctx context.Context, updates []IncludeUpdate) error
	Includers(ctx context.Context, id model.FileID) ([]model.FileID, error)
	// IncludesByTail and IncludesByRawNorm find raw include edges for newly
	// added or removed headers. They return edges even when unresolved.
	IncludesByTail(ctx context.Context, tailKey string) ([]model.IncludeEdge, error)
	IncludesByRawNorm(ctx context.Context, rawNorm string) ([]model.IncludeEdge, error)

	Generation(ctx context.Context) (uint64, error)
	// UpdateFileStat updates only files.size and files.mtime_ns. It does not
	// change facts or bump Generation. A missing file returns
	// index.ErrNotFound.
	UpdateFileStat(ctx context.Context, id model.FileID, size, mtimeNS int64) error
	Status(ctx context.Context) (Status, error)
	Close() error
}
