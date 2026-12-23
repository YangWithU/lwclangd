package extract

import (
	"context"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// Meta carries per-file metadata that is not part of the syntax tree.
type Meta struct {
	File           model.FileID
	Path           string
	Lang           model.Lang
	ContentHash    [32]byte
	FlagsHash      [32]byte
	ExtractVersion string
	GrammarHash    string
	QueryHash      string
}

// Extractor owns extraction and optional blank-and-reparse repair. It is
// safe for concurrent use when the underlying parse.Runtime is.
type Extractor struct {
	rt parse.Runtime
}

// New constructs an Extractor using rt for optional repair reparses. rt may be
// nil when repair is not needed.
func New(rt parse.Runtime) *Extractor {
	return &Extractor{rt: rt}
}

// Extract produces FileFacts for tree. Signatures are frozen; implementation
// is owned by the extract package.
func (e *Extractor) Extract(_ context.Context, _ *parse.Tree, meta Meta) (model.FileFacts, error) {
	return model.FileFacts{
		File:           meta.File,
		Path:           meta.Path,
		Lang:           meta.Lang,
		ContentHash:    meta.ContentHash,
		FlagsHash:      meta.FlagsHash,
		ExtractVersion: meta.ExtractVersion,
		GrammarHash:    meta.GrammarHash,
		QueryHash:      meta.QueryHash,
	}, nil
}
