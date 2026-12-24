package analysis

import "lwclangd/internal/model"

// Query is a position query in a file. Offset is a UTF-8 byte offset.
type Query struct {
	File   model.FileID
	Offset uint32
	// Debug requests detailed hover evidence. The zero value produces concise
	// hover output.
	Debug bool
}

// Location is one navigation result.
type Location struct {
	File       model.FileID
	Path       string
	Span       model.Span
	NameSpan   model.Span
	Kind       model.SymbolKind
	Confidence model.Confidence
	Evidence   model.Evidence
}

// Answer is the result of a navigation query. Status, caveats, answered and
// lowered are carried by Evidence.
type Answer struct {
	Locations  []Location
	Evidence   model.Evidence
	Confidence model.Confidence
	Message    string
}

// Hover is the hover result for a symbol or expression.
type Hover struct {
	Span       model.Span
	Markdown   string
	Kind       model.SymbolKind
	Confidence model.Confidence
	Evidence   model.Evidence
	UnknownWhy model.UnknownWhy
	// Debug mirrors the query flag that produced this hover result.
	Debug bool
}

// DocumentSymbol is a hierarchical symbol in the current file.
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

// WorkspaceSymbolRequest asks for workspace symbols matching Query.
type WorkspaceSymbolRequest struct {
	Query string
	Limit int
}

// WorkspaceSymbol is one workspace/symbol result.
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

// HighlightKind classifies a document highlight.
type HighlightKind uint8

const (
	HighlightText HighlightKind = iota
	HighlightRead
	HighlightWrite
)

// Highlight is one local reference in the current file.
type Highlight struct {
	Span model.Span
	Kind HighlightKind
}
