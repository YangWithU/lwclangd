package analysis

import "lwclangd/internal/model"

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
}
