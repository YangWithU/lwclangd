package analysis

import (
	"context"

	"lwclangd/internal/model"
)

// Engine answers navigation queries over a Facts snapshot. Method signatures
// are frozen; implementation is owned by the analysis package.
type Engine struct {
	facts Facts
	roots []model.Root
	// callEdges and callPairs are the bounded, generation-keyed caches for
	// call hierarchy (D37/D74). They live per Engine; overlay files bypass
	// the edge cache because their content can change without a generation
	// bump.
	callEdges *callEdgeCache
	callPairs *callPairCache
}

// New constructs an analysis engine. If roots is nil, roots from Facts are
// used.
func New(facts Facts, roots []model.Root) *Engine {
	return &Engine{
		facts:     facts,
		roots:     roots,
		callEdges: newCallEdgeCache(defaultCallEdgeCacheSize),
		callPairs: newCallPairCache(defaultCallPairCacheSize),
	}
}

// Definition resolves the definition of the symbol or macro at q. Definitions
// with bodies are preferred over declarations.
func (e *Engine) Definition(ctx context.Context, q Query) Answer {
	return e.definitionQuery(ctx, q)
}

// Implementation returns only body definitions of the function at q.
func (e *Engine) Implementation(ctx context.Context, q Query) Answer {
	return e.implementationQuery(ctx, q)
}

// Declaration returns declarations or prototypes for the symbol at q.
func (e *Engine) Declaration(ctx context.Context, q Query) Answer {
	return e.declarationQuery(ctx, q)
}

// TypeDefinition follows typedefs and named types to their type definitions.
func (e *Engine) TypeDefinition(ctx context.Context, q Query) Answer {
	return e.typeDefinitionQueryMethod(ctx, q)
}

// Hover returns hover information for the symbol or expression at q.
func (e *Engine) Hover(ctx context.Context, q Query) (*Hover, error) {
	return e.hoverQuery(ctx, q)
}

// DocumentSymbols returns the hierarchical symbol outline of file.
func (e *Engine) DocumentSymbols(ctx context.Context, file model.FileID) ([]DocumentSymbol, error) {
	return e.documentSymbolsQuery(ctx, file)
}

// WorkspaceSymbols searches file-level symbols and macros by prefix and fuzzy
// match.
func (e *Engine) WorkspaceSymbols(ctx context.Context, req WorkspaceSymbolRequest) ([]WorkspaceSymbol, error) {
	return e.workspaceSymbolsQuery(ctx, req)
}

// Highlights returns local variable/parameter highlights in the current file.
func (e *Engine) Highlights(ctx context.Context, q Query) ([]Highlight, error) {
	return e.highlightsQuery(ctx, q)
}
