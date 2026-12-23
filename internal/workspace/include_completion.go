package workspace

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"lwclangd/internal/analysis"
	"lwclangd/internal/model"
)

// includeDirEntry is one cached directory entry used by include completion.
type includeDirEntry struct {
	Name  string
	IsDir bool
}

// Ensure Snapshot implements the analysis include-completion capability.
var _ analysis.IncludeCompletionProvider = (*Snapshot)(nil)

// CompleteInclude returns header candidates for an #include directive using
// the same search order as ResolveIncludes: the current file directory
// (quoted only), explicit include roots, include/ directories above the file,
// and the cached fuzzy tail index.
func (s *Snapshot) CompleteInclude(ctx context.Context, file model.FileID, spelling string, angled bool) []analysis.IncludeCompletion {
	if ctx.Err() != nil {
		return nil
	}
	if s.ws == nil {
		return nil
	}
	filePath, ok := s.pathForID(file)
	if !ok {
		return nil
	}
	return s.ws.includeCompletions(ctx, filePath, spelling, angled)
}

func (w *Workspace) includeCompletions(ctx context.Context, filePath, spelling string, angled bool) []analysis.IncludeCompletion {
	if ctx.Err() != nil {
		return nil
	}
	prefixDir, base, ok := splitIncludePrefix(spelling)
	if !ok {
		return nil
	}
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	entry, inTable := w.files[PathKey(canonicalPath(filePath))]
	w.mu.RUnlock()
	rootIdx := -1
	if inTable {
		rootIdx = entry.RootIndex
	} else if idx, ok := rootForPath(roots, filePath); ok {
		rootIdx = idx
	}
	includeDirs := w.includeSearchDirs(cfg, roots, filePath, rootIdx)
	fileDir := filepath.Dir(filePath)

	var out []analysis.IncludeCompletion
	seenPath := make(map[string]bool)
	seenDir := make(map[string]bool)
	quoted := !angled
	addDir := func(dir string) bool {
		if ctx.Err() != nil {
			return false
		}
		key := PathKey(dir)
		if seenDir[key] {
			return true
		}
		seenDir[key] = true
		fullDir := filepath.Join(dir, filepath.FromSlash(prefixDir))
		entries := w.readIncludeDirCached(ctx, fullDir)
		for _, e := range entries {
			if ctx.Err() != nil {
				return false
			}
			if e.IsDir || !isHeaderExtension(filepath.Ext(e.Name)) {
				continue
			}
			if !includePrefixMatch(e.Name, base, w.opts.caseInsensitive) {
				continue
			}
			full := filepath.Join(fullDir, e.Name)
			if seenPath[full] {
				continue
			}
			seenPath[full] = true
			label := e.Name
			if prefixDir != "" {
				label = path.Join(prefixDir, e.Name)
			}
			out = append(out, analysis.IncludeCompletion{Label: label, Path: full})
			if len(out) >= maxIncludeCompletions {
				return false
			}
		}
		return true
	}

	if quoted {
		if !addDir(fileDir) {
			return out
		}
	}
	for _, dir := range includeDirs {
		if !addDir(dir) {
			return out
		}
	}
	if quoted {
		ancestor := fileDir
		for i := 0; i < aboveMaxLevels; i++ {
			if !addDir(filepath.Join(ancestor, "include")) {
				return out
			}
			parent := filepath.Dir(ancestor)
			if parent == ancestor {
				break
			}
			ancestor = parent
		}
	}
	if w.opts.fuzzy && (quoted || prefixDir != "") && (base != "" || prefixDir != "") {
		out = w.appendIncludeTailMatches(ctx, out, seenPath, prefixDir, base, quoted)
	}
	return out
}

const maxIncludeCompletions = 100

func splitIncludePrefix(spelling string) (dir, base string, ok bool) {
	s := strings.TrimSpace(strings.ReplaceAll(spelling, "\\", "/"))
	if s == "" {
		return "", "", true
	}
	trailingSlash := strings.HasSuffix(s, "/")
	cleaned := path.Clean(s)
	if cleaned == "." {
		cleaned = ""
	}
	if strings.HasPrefix(cleaned, "../") || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
		return "", "", false
	}
	if trailingSlash {
		return cleaned, "", true
	}
	if idx := strings.LastIndexByte(cleaned, '/'); idx >= 0 {
		return cleaned[:idx], cleaned[idx+1:], true
	}
	return "", cleaned, true
}

func includePrefixMatch(name, base string, caseInsensitive bool) bool {
	if base == "" {
		return true
	}
	if caseInsensitive {
		return strings.HasPrefix(strings.ToLower(name), strings.ToLower(base))
	}
	return strings.HasPrefix(name, base)
}

func (w *Workspace) readIncludeDirCached(ctx context.Context, dir string) []includeDirEntry {
	if ctx.Err() != nil {
		return nil
	}
	gen := w.fsGen.Load()
	w.cacheMu.Lock()
	if w.incCacheGen != gen || w.incCache == nil {
		w.incCache = make(map[string][]includeDirEntry)
		w.incCacheGen = gen
	}
	entries, ok := w.incCache[dir]
	w.cacheMu.Unlock()
	if ok {
		return entries
	}
	raw, err := os.ReadDir(dir)
	built := make([]includeDirEntry, 0, len(raw))
	if err == nil {
		for _, e := range raw {
			if e.Type().IsRegular() {
				built = append(built, includeDirEntry{Name: e.Name()})
			} else if e.IsDir() {
				built = append(built, includeDirEntry{Name: e.Name(), IsDir: true})
			}
		}
	}
	w.cacheMu.Lock()
	w.incCache[dir] = built
	w.cacheMu.Unlock()
	return built
}

func (w *Workspace) appendIncludeTailMatches(ctx context.Context, out []analysis.IncludeCompletion, seenPath map[string]bool, prefixDir, base string, quoted bool) []analysis.IncludeCompletion {
	dirSegs := splitLowerSegments(prefixDir)
	lowerBase := strings.ToLower(base)
	idx := w.fuzzyIndex()
	var keys []string
	for key := range idx.byTail {
		if lowerBase != "" && !strings.HasPrefix(key, lowerBase) {
			continue
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if ctx.Err() != nil {
			return out
		}
		for _, entry := range idx.byTail[key] {
			if ctx.Err() != nil {
				return out
			}
			if !isHeaderExtension(filepath.Ext(entry.Path)) {
				continue
			}
			if !tailSegmentsMatch(entry.Segments, dirSegs, lowerBase) {
				continue
			}
			if seenPath[entry.Path] {
				continue
			}
			seenPath[entry.Path] = true
			label := tailLabel(entry.Path, len(dirSegs))
			out = append(out, analysis.IncludeCompletion{Label: label, Path: entry.Path})
			if len(out) >= maxIncludeCompletions {
				return out
			}
		}
	}
	return out
}

func splitLowerSegments(p string) []string {
	p = strings.Trim(strings.ToLower(strings.ReplaceAll(p, "\\", "/")), "/")
	if p == "" {
		return nil
	}
	parts := strings.Split(p, "/")
	out := parts[:0]
	for _, part := range parts {
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

func tailSegmentsMatch(segments, dirSegs []string, lowerBase string) bool {
	if len(segments) == 0 {
		return false
	}
	if !strings.HasPrefix(segments[len(segments)-1], lowerBase) {
		return false
	}
	if len(dirSegs) == 0 {
		return true
	}
	if len(segments) < len(dirSegs)+1 {
		return false
	}
	start := len(segments) - 1 - len(dirSegs)
	for i := range dirSegs {
		if segments[start+i] != dirSegs[i] {
			return false
		}
	}
	return true
}

func tailLabel(p string, dirSegs int) string {
	parts := strings.Split(normalizeSlash(p), "/")
	n := len(parts)
	if dirSegs+1 < n {
		parts = parts[n-dirSegs-1:]
	}
	return strings.Join(parts, "/")
}
