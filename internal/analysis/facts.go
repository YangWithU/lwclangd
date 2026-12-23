package analysis

import (
	"context"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// Facts is the read-only view of the workspace and index consumed by analysis.
// It is implemented by workspace.Snapshot in production and by in-memory
// fixtures in tests.
type Facts interface {
	File(id model.FileID) (model.FileFacts, bool)
	Overlay(id model.FileID) (model.FileFacts, bool)
	SymbolsByName(ns model.NameSpace, name string) []model.Symbol
	SymbolByID(id model.SymbolID) (model.Symbol, bool)
	Includes(id model.FileID) []model.IncludeEdge
	Includers(id model.FileID) []model.FileID
	FileByPath(path string) (model.FileID, bool)
	AllFileIDs() []model.FileID
	Roots() []model.Root
	HeaderContext(file model.FileID) (model.FileID, bool)
	Generation() uint64

	// OccurrencesByName streams use-site occurrences matching (ns, name)
	// exactly and case-sensitively, ordered by (file_id, file_order), in
	// pages of at most pageSize items (pageSize <= 0 means
	// index.DefaultOccurrencePageSize). Overlay files are not included;
	// implementations must stop and return ctx.Err() when canceled.
	OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
		pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error)
}

// occurrenceLookup is the narrow subset of Facts the references pipeline
// needs for the by-name streaming lookup. It documents the capability
// contract; the pipeline consumes it through Facts.
type occurrenceLookup interface {
	OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
		pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error)
}
