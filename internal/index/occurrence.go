package index

import (
	"context"

	"lwclangd/internal/model"
)

// OccurrenceCursor is an opaque continuation token for OccurrencesByName.
// The zero value starts iteration from the beginning; Valid == false marks
// exhaustion. The cursor carries only the persisted ordering key
// (file_id, file_order) of the last row, so it survives store reopen.
type OccurrenceCursor struct {
	// LastFileID and LastOrder identify the last row already returned.
	LastFileID model.FileID
	LastOrder  int64
	Valid      bool
}

// OccurrencePage is one batch of a streamed by-name occurrence lookup.
type OccurrencePage struct {
	// Items holds at most the requested page size, ordered by
	// (file_id, file_order). Name is the queried name.
	Items []model.SymbolOccurrence
	// Next resumes after the last item; Valid == false when the stream is
	// exhausted.
	Next OccurrenceCursor
}

// OccurrenceLookup documents the by-name occurrence streaming capability.
// index.Store embeds the method directly; the interface remains as the
// capability contract for non-Store implementations such as the workspace
// overlay snapshot in the C3/C4 reference pipeline.
type OccurrenceLookup interface {
	// OccurrencesByName streams occurrences matching (ns, name) exactly and
	// case-sensitively, ordered by (file_id, file_order), in pages of at most
	// pageSize items (pageSize <= 0 means a default of 1000). The returned
	// cursor resumes after the last item. Overlay files are not included;
	// implementations must stop and return ctx.Err() if ctx is canceled.
	// Expose the default page size as a package-level constant so callers
	// can compute budgets without magic numbers; the interface method still
	// accepts pageSize <= 0 to mean this value.
	OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
		pageSize int, after OccurrenceCursor) (OccurrencePage, error)
}

// DefaultOccurrencePageSize is the page size used when pageSize <= 0.
const DefaultOccurrencePageSize = 1000
