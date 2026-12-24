package lsp

import "lwclangd/internal/model"

// CompletionRequest asks for completion candidates at Offset in File.
type CompletionRequest struct {
	File   model.FileID
	Offset uint32
}

// CompletionList is the completion result. IsIncomplete mirrors the LSP flag:
// the list was truncated and the client should re-request after typing.
type CompletionList struct {
	Items        []CompletionItem
	IsIncomplete bool
}

// CompletionItem is one completion candidate.
type CompletionItem struct {
	Label         string
	Kind          model.SymbolKind
	IsFile        bool
	IsMacro       bool
	Detail        string
	Documentation string
	InsertText    string
}

// SignatureHelpRequest asks for signature information at Offset in File.
type SignatureHelpRequest struct {
	File   model.FileID
	Offset uint32
}

// SignatureHelp is the signatureHelp result at a call position.
type SignatureHelp struct {
	Signatures      []SignatureInformation
	ActiveSignature uint32
	ActiveParameter uint32
}

// SignatureInformation is one callable signature.
type SignatureInformation struct {
	Label      string
	Parameters []ParameterInformation
}

// ParameterInformation is one parameter of a signature.
type ParameterInformation struct {
	Label string
}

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
	// Debug appends provenance sections to the Markdown response.
	Debug bool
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

// PrepareRenameRequest asks whether the symbol at Offset can be renamed.
type PrepareRenameRequest struct {
	File   model.FileID
	Offset uint32
}

// PrepareRenameResult is the prepareRename answer: the placeholder name and
// its own name-token range. OK=false means not renameable (LSP null).
type PrepareRenameResult struct {
	OK          bool
	Placeholder string
	Span        model.Span
}

// RenameRequest asks to rename the symbol at Offset to NewName.
type RenameRequest struct {
	File    model.FileID
	Offset  uint32
	NewName string
}

// TextEdit is one replacement inside a document: byte span Start..End is
// replaced by NewText. The transport converts Span to UTF-16 ranges.
type TextEdit struct {
	Span    model.Span
	NewText string
}

// DocumentEdits groups the edits of one file for a WorkspaceEdit.
type DocumentEdits struct {
	File    model.FileID
	Edits   []TextEdit
	Version int32
	Open    bool
}

// RenamePlan is the verified rename outcome: the target placeholder plus the
// per-file edits. Refusals surface as errors from the service instead.
type RenamePlan struct {
	Placeholder string
	Files       []DocumentEdits
}

// CallHierarchyRequest asks for call hierarchy data at a cursor position in
// File. Offset is a UTF-8 byte offset identifying the function item (its name
// token), matching how the client round-trips CallHierarchyItem.selectionRange.
type CallHierarchyRequest struct {
	File   model.FileID
	Offset uint32
}

// CallHierarchyItem is one function or macro node in the call hierarchy.
// Detail carries the qualified name plus honest edge annotations.
type CallHierarchyItem struct {
	Name          string
	Kind          model.SymbolKind
	File          model.FileID
	Span          model.Span
	SelectionSpan model.Span
	Detail        string
}

// CallHierarchyIncomingCall is one caller of the queried function. FromRanges
// are call-site spans in FromFile (the caller).
type CallHierarchyIncomingCall struct {
	From       CallHierarchyItem
	FromFile   model.FileID
	FromRanges []model.Span
}

// CallHierarchyOutgoingCall is one callee called by the queried function.
// FromRanges are call-site spans in FromFile (the caller, not the callee).
type CallHierarchyOutgoingCall struct {
	To         CallHierarchyItem
	FromFile   model.FileID
	FromRanges []model.Span
}

// SemanticTokenType is one semantic token type in the server legend. The
// declaration order matches the legend array in mapping.go.
type SemanticTokenType uint8

const (
	SemanticTokenMacro SemanticTokenType = iota
	SemanticTokenFunction
	SemanticTokenMethod
	SemanticTokenVariable
	SemanticTokenParameter
	SemanticTokenTypeName
	SemanticTokenStruct
	SemanticTokenEnum
	SemanticTokenEnumMember
	SemanticTokenNamespace
	SemanticTokenProperty
	SemanticTokenKeyword
)

// SemanticToken is one classified identifier occurrence. Span is a byte range
// in the file; the transport maps it to a UTF-16 range and delta-encodes it.
type SemanticToken struct {
	Span model.Span
	Type SemanticTokenType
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
