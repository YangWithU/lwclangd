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
}

// New constructs an analysis engine. If roots is nil, roots from Facts are
// used.
func New(facts Facts, roots []model.Root) *Engine {
	return &Engine{facts: facts, roots: roots}
}

func (e *Engine) Definition(_ context.Context, _ Query) Answer {
	return Answer{Evidence: model.Evidence{Status: model.StatusUnsupported}, Message: "analysis: not implemented"}
}

func (e *Engine) Implementation(_ context.Context, _ Query) Answer {
	return Answer{Evidence: model.Evidence{Status: model.StatusUnsupported}, Message: "analysis: not implemented"}
}

func (e *Engine) Declaration(_ context.Context, _ Query) Answer {
	return Answer{Evidence: model.Evidence{Status: model.StatusUnsupported}, Message: "analysis: not implemented"}
}

func (e *Engine) TypeDefinition(_ context.Context, _ Query) Answer {
	return Answer{Evidence: model.Evidence{Status: model.StatusUnsupported}, Message: "analysis: not implemented"}
}

func (e *Engine) Hover(_ context.Context, _ Query) (*Hover, error) {
	return &Hover{UnknownWhy: model.UnknownUnsupported}, nil
}

func (e *Engine) DocumentSymbols(_ context.Context, _ model.FileID) ([]DocumentSymbol, error) {
	return nil, nil
}

func (e *Engine) WorkspaceSymbols(_ context.Context, _ WorkspaceSymbolRequest) ([]WorkspaceSymbol, error) {
	return nil, nil
}

func (e *Engine) Highlights(_ context.Context, _ Query) ([]Highlight, error) {
	return nil, nil
}
