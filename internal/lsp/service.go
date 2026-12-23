package lsp

import (
	"context"

	"lwclangd/internal/model"
)

// Resolver maps between OS paths and domain FileIDs. The app adapter
// implements it; the LSP layer uses it for URI conversion.
type Resolver interface {
	FileID(path string) (model.FileID, bool)
	// EnsureFile returns an existing FileID or registers a new file for an
	// opened or watched path.
	EnsureFile(path string) (model.FileID, error)
	Path(id model.FileID) (string, bool)
}

// Service is the narrow domain interface consumed by the LSP transport. The
// app query adapter implements it; tests use a hand-written fake.
type Service interface {
	Definition(ctx context.Context, req DefinitionRequest) ([]Location, error)
	Implementation(ctx context.Context, req DefinitionRequest) ([]Location, error)
	Declaration(ctx context.Context, req DefinitionRequest) ([]Location, error)
	TypeDefinition(ctx context.Context, req DefinitionRequest) ([]Location, error)
	Hover(ctx context.Context, req HoverRequest) (*Hover, error)
	Completion(ctx context.Context, req CompletionRequest) (*CompletionList, error)
	SignatureHelp(ctx context.Context, req SignatureHelpRequest) (*SignatureHelp, error)
	DocumentSymbols(ctx context.Context, file model.FileID) ([]DocumentSymbol, error)
	SemanticTokens(ctx context.Context, file model.FileID) ([]SemanticToken, error)
	WorkspaceSymbols(ctx context.Context, req WorkspaceSymbolRequest) ([]WorkspaceSymbol, error)
	DocumentHighlights(ctx context.Context, req HighlightRequest) ([]Highlight, error)
	References(ctx context.Context, req ReferencesRequest) ([]Location, error)
	PrepareCallHierarchy(ctx context.Context, req CallHierarchyRequest) ([]CallHierarchyItem, error)
	IncomingCalls(ctx context.Context, req CallHierarchyRequest) ([]CallHierarchyIncomingCall, error)
	OutgoingCalls(ctx context.Context, req CallHierarchyRequest) ([]CallHierarchyOutgoingCall, error)
	PrepareRename(ctx context.Context, req PrepareRenameRequest) (*PrepareRenameResult, error)
	Rename(ctx context.Context, req RenameRequest) (*RenamePlan, error)

	DidOpen(ctx context.Context, file model.FileID, text []byte) error
	DidChange(ctx context.Context, file model.FileID, edits []Edit) error
	DidSave(ctx context.Context, file model.FileID, text []byte) error
	DidClose(ctx context.Context, file model.FileID) error
	DidChangeWatchedFiles(ctx context.Context, events []FileEvent) error

	Status(ctx context.Context) (Status, error)
}
