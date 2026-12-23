package lsp

import "lwclangd/internal/model"

// DefinitionRequest is used by definition, implementation, declaration and
// typeDefinition. Offset is a UTF-8 byte offset in File.
type DefinitionRequest struct {
	File   model.FileID
	Offset uint32
}

// HoverRequest asks for hover information at Offset.
type HoverRequest struct {
	File   model.FileID
	Offset uint32
}

// Location is one navigation result. The transport resolves File to a path
// through Resolver and converts Span to a protocol range.
type Location struct {
	File       model.FileID
	Span       model.Span
	NameSpan   model.Span
	Kind       model.SymbolKind
	Confidence model.Confidence
	Evidence   model.Evidence
}

// Hover is hover content with provenance and unknown information.
type Hover struct {
	Span       model.Span
	Markdown   string
	Kind       model.SymbolKind
	Confidence model.Confidence
	Evidence   model.Evidence
	UnknownWhy model.UnknownWhy
}

// DocumentSymbol is a hierarchical symbol in one file.
type DocumentSymbol struct {
	Name     string
	Detail   string
	Kind     model.SymbolKind
	Span     model.Span
	NameSpan model.Span
	Children []DocumentSymbol
	Guard    model.GuardState
	Caveats  []model.Caveat
}

// WorkspaceSymbolRequest is a workspace/symbol query.
type WorkspaceSymbolRequest struct {
	Query string
	Limit int
}

// WorkspaceSymbol is one workspace symbol result.
type WorkspaceSymbol struct {
	Name          string
	Kind          model.SymbolKind
	File          model.FileID
	Span          model.Span
	NameSpan      model.Span
	ContainerName string
	Confidence    model.Confidence
	Evidence      model.Evidence
}

// HighlightRequest asks for local highlights at Offset in File.
type HighlightRequest struct {
	File   model.FileID
	Offset uint32
}

// ReferencesRequest asks for all references of the symbol at Offset in File.
// IncludeDeclaration mirrors the LSP ReferenceContext flag.
type ReferencesRequest struct {
	File               model.FileID
	Offset             uint32
	IncludeDeclaration bool
}

// HighlightKind classifies a document highlight.
type HighlightKind uint8

const (
	HighlightText HighlightKind = iota
	HighlightRead
	HighlightWrite
)

// Highlight is one local reference.
type Highlight struct {
	Span model.Span
	Kind HighlightKind
}

// Edit is a text change in UTF-8 byte offsets.
type Edit struct {
	Start   uint32
	End     uint32
	NewText string
}

// FileChangeKind classifies a watched-file event.
type FileChangeKind uint8

const (
	FileCreated FileChangeKind = iota
	FileChanged
	FileDeleted
)

// FileEvent is one watched-file change.
type FileEvent struct {
	Path string
	Kind FileChangeKind
}

// Status is a readiness snapshot for tests and LSP status reporting.
type Status struct {
	Ready        bool   `json:"ready"`
	Indexing     bool   `json:"indexing"`
	IndexedFiles int    `json:"indexedFiles"`
	TotalFiles   int    `json:"totalFiles"`
	Generation   uint64 `json:"generation"`
}

// MethodStatus is the server-specific readiness query. It is a custom method
// (not part of the LSP standard) and a fast query by design.
const MethodStatus = "lwclangd/status"
