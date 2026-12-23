package workspace

import (
	"context"
	"sync"

	"lwclangd/internal/config"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

type headerCtxResult struct {
	id model.FileID
	ok bool
}

// Snapshot is a read-only view of the index generation and overlay state. It
// satisfies the analysis.Facts interface structurally.
type Snapshot struct {
	store            index.Store
	cfg              *config.Config
	roots            []model.Root
	rootInfos        []rootInfo
	view             *fileView
	overlay          map[model.FileID]snapshotOverlay
	overlayWithFacts map[model.FileID]bool
	overlaySymbols   map[model.SymbolID]model.Symbol
	headerOverrides  map[string]string
	headerConfig     map[string]string
	generation       uint64
	ws               *Workspace

	mu        sync.Mutex
	headerCtx map[model.FileID]headerCtxResult
}

func (w *Workspace) newSnapshot() *Snapshot {
	w.mu.RLock()
	view := w.view
	cfg := w.cfg
	rootInfos := make([]rootInfo, len(w.roots))
	copy(rootInfos, w.roots)
	roots := make([]model.Root, len(w.roots))
	for i := range w.roots {
		roots[i] = cloneRoot(w.roots[i].root)
	}
	overlay := make(map[model.FileID]snapshotOverlay, len(w.overlay))
	for id, ov := range w.overlay {
		overlay[id] = snapshotOverlay{
			ID:      id,
			Path:    ov.Path,
			PathKey: ov.PathKey,
			Content: ov.Content,
			Version: ov.Version,
			Facts:   ov.Facts,
		}
	}
	overrides := make(map[string]string, len(w.headerOverrides))
	for k, v := range w.headerOverrides {
		overrides[k] = v
	}
	headerCfg := make(map[string]string, len(w.headerConfig))
	for k, v := range w.headerConfig {
		headerCfg[k] = v
	}
	w.mu.RUnlock()

	s := &Snapshot{
		store:            w.store,
		cfg:              cfg,
		roots:            roots,
		rootInfos:        rootInfos,
		view:             view,
		overlay:          overlay,
		overlayWithFacts: make(map[model.FileID]bool),
		overlaySymbols:   make(map[model.SymbolID]model.Symbol),
		headerOverrides:  overrides,
		headerConfig:     headerCfg,
		headerCtx:        make(map[model.FileID]headerCtxResult),
		ws:               w,
	}
	if w.store != nil {
		if gen, err := w.store.Generation(context.Background()); err == nil {
			s.generation = gen
		}
	}
	for id, ov := range overlay {
		if ov.Facts == nil {
			continue
		}
		s.overlayWithFacts[id] = true
		for _, sym := range ov.Facts.Symbols {
			s.overlaySymbols[sym.ID] = sym
		}
	}
	return s
}

func cloneRoot(r model.Root) model.Root {
	out := r
	if r.Includes != nil {
		out.Includes = append([]string(nil), r.Includes...)
	}
	if r.Defines != nil {
		out.Defines = append([]string(nil), r.Defines...)
	}
	if r.Extensions != nil {
		out.Extensions = append([]string(nil), r.Extensions...)
	}
	return out
}

// File returns disk/index facts for id.
func (s *Snapshot) File(id model.FileID) (model.FileFacts, bool) {
	if s.store == nil {
		return model.FileFacts{}, false
	}
	facts, err := s.store.FileFacts(context.Background(), id)
	if err != nil {
		return model.FileFacts{}, false
	}
	return facts, true
}

// Overlay returns overlay facts for id when they have been extracted.
func (s *Snapshot) Overlay(id model.FileID) (model.FileFacts, bool) {
	ov, ok := s.overlay[id]
	if !ok || ov.Facts == nil {
		return model.FileFacts{}, false
	}
	return *ov.Facts, true
}

// OverlayContent returns the current overlay bytes for id.
func (s *Snapshot) OverlayContent(id model.FileID) ([]byte, bool) {
	ov, ok := s.overlay[id]
	if !ok {
		return nil, false
	}
	return ov.Content, true
}

// SymbolsByName merges store symbols with overlay symbols; overlay facts win
// for open files and include local symbols.
func (s *Snapshot) SymbolsByName(ns model.NameSpace, name string) []model.Symbol {
	var out []model.Symbol
	seen := make(map[model.SymbolID]bool)
	if s.store != nil {
		if syms, err := s.store.SymbolsByName(context.Background(), ns, name); err == nil {
			for _, sym := range syms {
				if s.overlayWithFacts[sym.File] || seen[sym.ID] {
					continue
				}
				seen[sym.ID] = true
				out = append(out, sym)
			}
		}
	}
	ids := make([]model.FileID, 0, len(s.overlayWithFacts))
	for id := range s.overlayWithFacts {
		ids = append(ids, id)
	}
	sortFileIDs(ids)
	for _, id := range ids {
		ov := s.overlay[id]
		for _, sym := range ov.Facts.Symbols {
			if sym.NS != ns || sym.Name != name || seen[sym.ID] {
				continue
			}
			seen[sym.ID] = true
			out = append(out, sym)
		}
	}
	return out
}

// SymbolByID looks up a symbol in overlay facts first, then the store.
func (s *Snapshot) SymbolByID(id model.SymbolID) (model.Symbol, bool) {
	if sym, ok := s.overlaySymbols[id]; ok {
		return sym, true
	}
	if s.store == nil {
		return model.Symbol{}, false
	}
	sym, ok, err := s.store.SymbolByID(context.Background(), id)
	if err != nil || !ok {
		return model.Symbol{}, false
	}
	if s.overlayWithFacts[sym.File] {
		return model.Symbol{}, false
	}
	return sym, true
}

// Includes returns overlay include edges when available, otherwise store
// edges.
func (s *Snapshot) Includes(id model.FileID) []model.IncludeEdge {
	if ov, ok := s.overlay[id]; ok && ov.Facts != nil {
		return ov.Facts.Includes
	}
	if s.store == nil {
		return nil
	}
	edges, err := s.store.Includes(context.Background(), id)
	if err != nil {
		return nil
	}
	return edges
}

// Includers merges store includers with overlay-derived includers.
func (s *Snapshot) Includers(id model.FileID) []model.FileID {
	var out []model.FileID
	seen := make(map[model.FileID]bool)
	if s.store != nil {
		if ids, err := s.store.Includers(context.Background(), id); err == nil {
			for _, inc := range ids {
				if s.overlayWithFacts[inc] || seen[inc] {
					continue
				}
				seen[inc] = true
				out = append(out, inc)
			}
		}
	}
	ids := make([]model.FileID, 0, len(s.overlayWithFacts))
	for oid := range s.overlayWithFacts {
		ids = append(ids, oid)
	}
	sortFileIDs(ids)
	for _, oid := range ids {
		ov := s.overlay[oid]
		for _, edge := range ov.Facts.Includes {
			if edge.Resolved != id || seen[oid] {
				continue
			}
			seen[oid] = true
			out = append(out, oid)
		}
	}
	return out
}

// FileByPath maps a path to a FileID, checking overlays and the workspace file
// table before the store.
func (s *Snapshot) FileByPath(path string) (model.FileID, bool) {
	key := PathKey(canonicalPath(path))
	for _, ov := range s.overlay {
		if ov.PathKey == key {
			return ov.ID, true
		}
	}
	if s.view != nil {
		if e, ok := s.view.byKey[key]; ok {
			return e.ID, true
		}
	}
	if s.store == nil {
		return 0, false
	}
	id, ok, err := s.store.FileByPath(context.Background(), canonicalPath(path))
	if err != nil {
		return 0, false
	}
	return id, ok
}

// AllFileIDs returns indexed file IDs plus open overlay files.
func (s *Snapshot) AllFileIDs() []model.FileID {
	var out []model.FileID
	seen := make(map[model.FileID]bool)
	if s.store != nil {
		if ids, err := s.store.AllFiles(context.Background()); err == nil {
			for _, id := range ids {
				if seen[id] {
					continue
				}
				seen[id] = true
				out = append(out, id)
			}
		}
	}
	var overlayIDs []model.FileID
	for id := range s.overlay {
		if !seen[id] {
			overlayIDs = append(overlayIDs, id)
		}
	}
	sortFileIDs(overlayIDs)
	for _, id := range overlayIDs {
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// Roots returns a copy of the configured roots.
func (s *Snapshot) Roots() []model.Root {
	out := make([]model.Root, len(s.roots))
	for i := range s.roots {
		out[i] = cloneRoot(s.roots[i])
	}
	return out
}

// HeaderContext returns the context translation unit for a header. For a
// non-header file that is present in the file table it returns the file itself.
//
// Resolution order is runtime override, configured mapping, sibling source
// file, then includer BFS. Guard states are not re-evaluated in the context
// TU's macro environment: extract owns guard states, so analysis that needs
// context-dependent guard answers must treat them as unknown until a context
// environment is modelled.
func (s *Snapshot) HeaderContext(file model.FileID) (model.FileID, bool) {
	return s.headerContextFor(file)
}

// Generation returns the index generation captured by this snapshot.
func (s *Snapshot) Generation() uint64 { return s.generation }

// HoverDebug reports whether hover output includes detailed evidence.
func (s *Snapshot) HoverDebug() bool {
	if s == nil || s.cfg == nil {
		return false
	}
	return s.cfg.Hover.Debug
}

// OccurrencesByName streams use-site occurrences matching (ns, name) exactly
// from the store, ordered by (file_id, file_order). Overlay (open, unsaved)
// files are not included: the references pipeline merges their in-memory
// occurrences separately so unsaved content wins over disk rows.
func (s *Snapshot) OccurrencesByName(ctx context.Context, ns model.NameSpace, name string,
	pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error) {
	if s.store == nil {
		return index.OccurrencePage{Items: []model.SymbolOccurrence{}}, nil
	}
	return s.store.OccurrencesByName(ctx, ns, name, pageSize, after)
}

// OverlayDocumentVersion returns the overlay document version for id when the
// file is open as overlay. Files that are not open report ok=false.
func (s *Snapshot) OverlayDocumentVersion(file model.FileID) (int, bool) {
	ov, ok := s.overlay[file]
	if !ok {
		return 0, false
	}
	return ov.Version, true
}

// IsOverlay reports whether the file is currently open as overlay (unsaved
// editor content).
func (s *Snapshot) IsOverlay(file model.FileID) bool {
	_, ok := s.overlay[file]
	return ok
}
