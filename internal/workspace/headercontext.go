package workspace

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"lwclangd/internal/model"
)

// ErrInvalidHeaderContext reports an empty header or source path.
var ErrInvalidHeaderContext = fmt.Errorf("workspace: invalid header context: %w", model.ErrInvalid)

func (s *Snapshot) headerContextFor(file model.FileID) (model.FileID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if res, ok := s.headerCtx[file]; ok {
		return res.id, res.ok
	}
	res := s.computeHeaderContext(file)
	s.headerCtx[file] = res
	return res.id, res.ok
}

func (s *Snapshot) computeHeaderContext(file model.FileID) headerCtxResult {
	if s.view == nil {
		return headerCtxResult{}
	}
	entry, ok := s.view.byID[file]
	if !ok {
		return headerCtxResult{}
	}
	if !entry.IsHeader {
		return headerCtxResult{id: file, ok: true}
	}
	if target, ok := s.overrideTarget(entry); ok {
		return headerCtxResult{id: target, ok: true}
	}
	if target, ok := s.siblingTarget(entry); ok {
		return headerCtxResult{id: target, ok: true}
	}
	if target, ok := s.includerTarget(file); ok {
		return headerCtxResult{id: target, ok: true}
	}
	return headerCtxResult{}
}

func (s *Snapshot) overrideTarget(entry fileEntry) (model.FileID, bool) {
	if key, ok := s.headerOverrides[entry.PathKey]; ok {
		if target, ok := s.view.byKey[key]; ok {
			return target.ID, true
		}
	}
	if key, ok := s.headerConfig[entry.PathKey]; ok {
		if target, ok := s.view.byKey[key]; ok {
			return target.ID, true
		}
	}
	return 0, false
}

func (s *Snapshot) siblingTarget(entry fileEntry) (model.FileID, bool) {
	dir := filepath.Dir(entry.Path)
	base := filepath.Base(entry.Path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	for _, ext := range []string{".cpp", ".cc", ".cxx", ".c++", ".c"} {
		cand := filepath.Join(dir, stem+ext)
		if target, ok := s.view.byKey[PathKey(cand)]; ok && !target.IsHeader {
			return target.ID, true
		}
	}
	return 0, false
}

func (s *Snapshot) pathForID(id model.FileID) (string, bool) {
	if e, ok := s.view.byID[id]; ok {
		return e.Path, true
	}
	if s.store != nil {
		if summary, err := s.store.FileSummary(context.Background(), id); err == nil && summary.Path != "" {
			return summary.Path, true
		}
	}
	return "", false
}

func (s *Snapshot) includerTarget(file model.FileID) (model.FileID, bool) {
	visited := map[model.FileID]bool{file: true}
	current := []model.FileID{file}
	for depth := 0; depth < 64 && len(current) > 0; depth++ {
		var candidates []model.FileID
		for _, id := range current {
			for _, inc := range s.Includers(id) {
				if visited[inc] {
					continue
				}
				visited[inc] = true
				candidates = append(candidates, inc)
			}
		}
		if len(candidates) == 0 {
			return 0, false
		}
		sort.Slice(candidates, func(i, j int) bool {
			pi, _ := s.pathForID(candidates[i])
			pj, _ := s.pathForID(candidates[j])
			if pi != pj {
				return pi < pj
			}
			return candidates[i] < candidates[j]
		})
		var next []model.FileID
		for _, id := range candidates {
			entry, ok := s.view.byID[id]
			if !ok {
				continue
			}
			if entry.IsHeader {
				next = append(next, id)
				continue
			}
			if s.isRootCandidate(id, entry) {
				return id, true
			}
			next = append(next, id)
		}
		sortFileIDs(next)
		current = next
	}
	return 0, false
}

func (s *Snapshot) isRootCandidate(id model.FileID, entry fileEntry) bool {
	if s.cfg != nil {
		if _, ok := s.cfg.CompileFlagsFor(entry.Path); ok {
			return true
		}
		if _, ok := s.cfg.MakefileFlagsFor(entry.Path); ok {
			return true
		}
	}
	return len(s.Includers(id)) == 0
}

// SetHeaderContext sets an explicit header-to-source override. Repeated calls
// with the same value are no-ops.
func (w *Workspace) SetHeaderContext(headerPath, sourcePath string) error {
	if strings.TrimSpace(headerPath) == "" || strings.TrimSpace(sourcePath) == "" {
		return ErrInvalidHeaderContext
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isClosedLocked() {
		return ErrClosed
	}
	base := w.baseDirLocked()
	hk := resolveRelativeKey(base, headerPath)
	sk := resolveRelativeKey(base, sourcePath)
	if w.headerOverrides[hk] == sk {
		return nil
	}
	w.headerOverrides[hk] = sk
	return nil
}

// ClearHeaderContext removes an explicit override for headerPath.
func (w *Workspace) ClearHeaderContext(headerPath string) error {
	if strings.TrimSpace(headerPath) == "" {
		return ErrInvalidHeaderContext
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isClosedLocked() {
		return ErrClosed
	}
	base := w.baseDirLocked()
	hk := resolveRelativeKey(base, headerPath)
	delete(w.headerOverrides, hk)
	return nil
}

func (w *Workspace) baseDirLocked() string {
	for i := range w.roots {
		if w.roots[i].kind == model.RootWorkspace {
			return w.roots[i].path
		}
	}
	if w.cfg != nil && w.cfg.ConfigDir != "" {
		return canonicalPath(w.cfg.ConfigDir)
	}
	return canonicalPath(".")
}
