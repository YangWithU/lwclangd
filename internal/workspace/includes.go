package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"lwclangd/internal/config"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const (
	aboveMaxLevels = 6
	fuzzyMaxDepth  = 8
	fuzzyMaxFiles  = 200_000
)

type fuzzyEntry struct {
	Path     string
	PathKey  string
	Segments []string
}

type fuzzyIndex struct {
	byTail map[string][]fuzzyEntry
}

func includeSpelling(edge model.IncludeEdge) string {
	raw := strings.TrimSpace(edge.Raw)
	if raw != "" {
		if len(raw) >= 2 {
			if (raw[0] == '"' && raw[len(raw)-1] == '"') || (raw[0] == '<' && raw[len(raw)-1] == '>') {
				raw = raw[1 : len(raw)-1]
			}
		}
		return normalizeIncludeSpelling(raw)
	}
	return normalizeIncludeSpelling(edge.RawNorm)
}

func normalizeIncludeSpelling(s string) string {
	s = strings.TrimSpace(normalizeSlash(s))
	if s == "" {
		return ""
	}
	if isAbsSlash(s) {
		return cleanSlash(s)
	}
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	return strings.Join(out, "/")
}

func rawNormForSpelling(spelling string) string {
	return strings.ToLower(spelling)
}

func tailKeyForSpelling(spelling string) string {
	norm := strings.ToLower(spelling)
	if i := strings.LastIndexByte(norm, '/'); i >= 0 {
		return norm[i+1:]
	}
	return norm
}

func ensureIncludeFields(edge *model.IncludeEdge) string {
	spelling := includeSpelling(*edge)
	if spelling == "" {
		return ""
	}
	edge.RawNorm = rawNormForSpelling(spelling)
	edge.TailKey = tailKeyForSpelling(spelling)
	if edge.Form == model.IncludeUnknown {
		if edge.Angled {
			edge.Form = model.IncludeAngled
		} else {
			edge.Form = model.IncludeQuoted
		}
	}
	return spelling
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}

// includeSearchDirs returns the ordered explicit include directories for a
// file: compile database includes, then the matching Makefile scope includes,
// then the owning root's configured includes.
func (w *Workspace) includeSearchDirs(cfg *config.Config, roots []rootInfo, path string, rootIdx int) []string {
	return w.includeDirsForPath(cfg, roots, path, rootIdx)
}

// ResolveIncludes resolves every raw include edge in facts in place. It
// satisfies indexer.IncludeResolver structurally without importing indexer.
func (w *Workspace) ResolveIncludes(ctx context.Context, facts *model.FileFacts) error {
	if facts == nil || len(facts.Includes) == 0 {
		return nil
	}
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	entry, inTable := w.files[PathKey(canonicalPath(facts.Path))]
	w.mu.RUnlock()

	rootIdx := -1
	if inTable {
		rootIdx = entry.RootIndex
	} else if facts.Path != "" {
		if idx, ok := rootForPath(roots, facts.Path); ok {
			rootIdx = idx
		}
	}
	includeDirs := w.includeSearchDirs(cfg, roots, facts.Path, rootIdx)
	fileDir := filepath.Dir(facts.Path)
	var lazyTargets []string

	for i := range facts.Includes {
		if err := ctx.Err(); err != nil {
			return err
		}
		edge := &facts.Includes[i]
		spelling := ensureIncludeFields(edge)
		if edge.Form == model.IncludeMacro {
			edge.Resolved = 0
			edge.Resolution = model.ResolutionMacroUnresolved
			continue
		}
		if spelling == "" {
			edge.Resolved = 0
			edge.Resolution = model.ResolutionUnresolved
			continue
		}
		quoted := !edge.Angled && edge.Form != model.IncludeAngled
		target, resolution, ok := w.resolveInclude(ctx, spelling, quoted, edge.IsNext, fileDir, includeDirs)
		if !ok {
			edge.Resolved = 0
			edge.Resolution = model.ResolutionUnresolved
			continue
		}
		edge.Resolved = fileIDForPath(target)
		edge.Resolution = resolution
		if lazy, ok := rootForPath(roots, target); ok && roots[lazy].lazy {
			lazyTargets = append(lazyTargets, target)
		}
	}
	w.requestLazyIndex(ctx, lazyTargets)
	return nil
}

// requestLazyIndex schedules on-demand indexing for headers resolved inside a
// lazy root (the bundled sysroot). Each path is requested once per workspace;
// the resulting request goes through the normal pipeline, so its own includes
// are resolved and lazily scheduled in turn.
func (w *Workspace) requestLazyIndex(ctx context.Context, targets []string) {
	if w.pipeline == nil || len(targets) == 0 {
		return
	}
	for _, target := range targets {
		key := PathKey(canonicalPath(target))
		w.mu.Lock()
		if w.lazyRequested == nil {
			w.lazyRequested = make(map[string]bool)
		}
		if w.lazyRequested[key] {
			w.mu.Unlock()
			continue
		}
		// A stored or already submitted entry needs no new parse request; this
		// keeps warm starts from re-indexing lazy headers on every include.
		if e, ok := w.files[key]; ok && e.HasSubmitted {
			w.lazyRequested[key] = true
			w.mu.Unlock()
			continue
		}
		w.lazyRequested[key] = true
		w.mu.Unlock()
		if err := w.Submit(ctx, target); err != nil {
			w.mu.Lock()
			delete(w.lazyRequested, key)
			w.mu.Unlock()
			w.recordError(err)
			continue
		}
		w.lazySubmitCount.Add(1)
	}
}

func (w *Workspace) resolveInclude(ctx context.Context, spelling string, quoted, isNext bool, fileDir string, includeDirs []string) (string, model.Resolution, bool) {
	if ctx.Err() != nil {
		return "", model.ResolutionUnresolved, false
	}
	if isAbsSlash(spelling) {
		cand := filepath.FromSlash(spelling)
		if isRegularFile(cand) {
			return cand, model.ResolutionExact, true
		}
		if w.opts.caseInsensitive {
			if actual, ok := existsCaseInsensitive(cand); ok {
				return actual, model.ResolutionCaseInsensitive, true
			}
		}
		return "", model.ResolutionUnresolved, false
	}
	rel := filepath.FromSlash(spelling)
	searchDirs := includeDirs
	if isNext {
		searchDirs = includeNextDirs(includeDirs, fileDir)
	}
	if !isNext && quoted && fileDir != "" {
		cand := filepath.Join(fileDir, rel)
		if isRegularFile(cand) {
			return cand, model.ResolutionExact, true
		}
	}
	for _, dir := range searchDirs {
		cand := filepath.Join(dir, rel)
		if isRegularFile(cand) {
			return cand, model.ResolutionIncludeRoot, true
		}
	}
	if !isNext {
		if quoted && fileDir != "" {
			if cand, ok := findIncludeAbove(fileDir, rel); ok {
				return cand, model.ResolutionAbove, true
			}
		}
		if w.opts.fuzzy {
			if target, ok := w.fuzzyResolve(spelling, quoted); ok {
				return target, model.ResolutionTailMatch, true
			}
		}
	}
	if w.opts.caseInsensitive {
		if !isNext && quoted && fileDir != "" {
			if actual, ok := existsCaseInsensitive(filepath.Join(fileDir, rel)); ok {
				return actual, model.ResolutionCaseInsensitive, true
			}
		}
		for _, dir := range searchDirs {
			if actual, ok := existsCaseInsensitive(filepath.Join(dir, rel)); ok {
				return actual, model.ResolutionCaseInsensitive, true
			}
		}
		if !isNext && quoted && fileDir != "" {
			ancestor := fileDir
			for i := 0; i < aboveMaxLevels; i++ {
				if actual, ok := existsCaseInsensitive(filepath.Join(ancestor, "include", rel)); ok {
					return actual, model.ResolutionCaseInsensitive, true
				}
				parent := filepath.Dir(ancestor)
				if parent == ancestor {
					break
				}
				ancestor = parent
			}
		}
	}
	return "", model.ResolutionUnresolved, false
}

// includeNextDirs returns the search path used by #include_next for a file in
// fileDir: the effective include directories strictly after the directory that
// provided the file. If fileDir is not itself on the search path, every
// directory is searched except fileDir, so include_next can never resolve back
// to a header in the current file's own directory. Like GCC, quoted and angled
// include_next skip the current-file-directory-first rule and do not use the
// above-directory or fuzzy fallbacks.
func includeNextDirs(includeDirs []string, fileDir string) []string {
	if fileDir == "" || len(includeDirs) == 0 {
		return includeDirs
	}
	dirKey := PathKey(canonicalPath(fileDir))
	for i, dir := range includeDirs {
		if PathKey(canonicalPath(dir)) == dirKey {
			return includeDirs[i+1:]
		}
	}
	out := make([]string, 0, len(includeDirs))
	for _, dir := range includeDirs {
		if PathKey(canonicalPath(dir)) == dirKey {
			continue
		}
		out = append(out, dir)
	}
	return out
}

func findIncludeAbove(fileDir, rel string) (string, bool) {
	ancestor := fileDir
	for i := 0; i < aboveMaxLevels; i++ {
		cand := filepath.Join(ancestor, "include", rel)
		if isRegularFile(cand) {
			return cand, true
		}
		parent := filepath.Dir(ancestor)
		if parent == ancestor {
			break
		}
		ancestor = parent
	}
	return "", false
}

// existsCaseInsensitive resolves path component by component, matching names
// case-insensitively, and returns the actual on-disk path.
func existsCaseInsensitive(path string) (string, bool) {
	clean := filepath.Clean(path)
	vol := filepath.VolumeName(clean)
	rest := strings.TrimPrefix(clean, vol)
	sep := string(filepath.Separator)
	rest = strings.TrimLeft(rest, sep)
	parts := strings.Split(rest, sep)
	cur := vol + sep
	if vol == "" {
		cur = sep
	}
	for _, part := range parts {
		if part == "" {
			continue
		}
		direct := filepath.Join(cur, part)
		if _, err := os.Lstat(direct); err == nil {
			cur = direct
			continue
		}
		entries, err := os.ReadDir(cur)
		if err != nil {
			return "", false
		}
		found := ""
		for _, e := range entries {
			if strings.EqualFold(e.Name(), part) {
				found = e.Name()
				break
			}
		}
		if found == "" {
			return "", false
		}
		cur = filepath.Join(cur, found)
	}
	if !isRegularFile(cur) {
		return "", false
	}
	return cur, true
}

func (w *Workspace) fuzzyIndex() *fuzzyIndex {
	gen := w.fsGen.Load()
	w.cacheMu.Lock()
	defer w.cacheMu.Unlock()
	if w.fuzzy != nil && w.fuzzyGen == gen {
		return w.fuzzy
	}
	idx := buildFuzzyIndex(w.snapshotRootsForCache())
	w.fuzzy = idx
	w.fuzzyGen = gen
	return idx
}

func (w *Workspace) snapshotRootsForCache() []rootInfo {
	w.mu.RLock()
	defer w.mu.RUnlock()
	out := make([]rootInfo, len(w.roots))
	copy(out, w.roots)
	return out
}

func buildFuzzyIndex(roots []rootInfo) *fuzzyIndex {
	idx := &fuzzyIndex{byTail: make(map[string][]fuzzyEntry)}
	seen := make(map[string]bool)
	count := 0
	stop := os.ErrClosed
	for i := range roots {
		if count >= fuzzyMaxFiles {
			break
		}
		if roots[i].lazy {
			continue
		}
		rootPath := roots[i].path
		starts := []string{rootPath}
		if len(roots[i].includeSpecs) > 0 {
			for _, d := range expandIncludeSpecs(roots[i].includeSpecs) {
				if !hasPathPrefix(slashPath(d), slashPath(rootPath)) {
					starts = append(starts, d)
				}
			}
		}
		for _, start := range starts {
			if count >= fuzzyMaxFiles {
				break
			}
			info, err := os.Stat(start)
			if err != nil || !info.IsDir() {
				continue
			}
			_ = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					if d != nil && d.IsDir() && p != start {
						return filepath.SkipDir
					}
					return nil
				}
				rel, _ := relativeTo(p, start)
				depth := 0
				if rel != "" {
					depth = strings.Count(rel, "/") + 1
				}
				if d.IsDir() {
					if p != start {
						if depth > fuzzyMaxDepth {
							return filepath.SkipDir
						}
						if isFuzzySkipDir(d.Name()) {
							return filepath.SkipDir
						}
					}
					return nil
				}
				if !d.Type().IsRegular() || depth > fuzzyMaxDepth {
					return nil
				}
				count++
				if count > fuzzyMaxFiles {
					return stop
				}
				if rel == "" {
					return nil
				}
				key := PathKey(p)
				if seen[key] {
					return nil
				}
				seen[key] = true
				segs := strings.Split(strings.ToLower(normalizeSlash(rel)), "/")
				filtered := segs[:0]
				for _, s := range segs {
					if s != "" && s != "." {
						filtered = append(filtered, s)
					}
				}
				if len(filtered) == 0 {
					return nil
				}
				entry := fuzzyEntry{Path: p, PathKey: key, Segments: filtered}
				idx.byTail[filtered[len(filtered)-1]] = append(idx.byTail[filtered[len(filtered)-1]], entry)
				return nil
			})
		}
	}
	return idx
}

func (w *Workspace) fuzzyResolve(spelling string, quoted bool) (string, bool) {
	norm := strings.ToLower(normalizeSlash(spelling))
	parts := strings.Split(norm, "/")
	segs := parts[:0]
	for _, s := range parts {
		if s != "" && s != "." {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return "", false
	}
	idx := w.fuzzyIndex()
	if len(segs) == 1 {
		if !quoted {
			return "", false
		}
		matches := uniqueFuzzyMatches(idx.byTail[segs[0]])
		if len(matches) == 1 {
			return matches[0].Path, true
		}
		return "", false
	}
	candidates := idx.byTail[segs[len(segs)-1]]
	var best []fuzzyEntry
	bestDepth := -1
	for _, c := range candidates {
		if len(c.Segments) < len(segs) {
			continue
		}
		ok := true
		off := len(c.Segments) - len(segs)
		for j := range segs {
			if c.Segments[off+j] != segs[j] {
				ok = false
				break
			}
		}
		if !ok {
			continue
		}
		depth := len(c.Segments)
		if bestDepth < 0 || depth < bestDepth {
			bestDepth = depth
			best = best[:0]
			best = append(best, c)
			continue
		}
		if depth == bestDepth {
			best = append(best, c)
		}
	}
	matches := uniqueFuzzyMatches(best)
	if len(matches) == 1 {
		return matches[0].Path, true
	}
	return "", false
}

func uniqueFuzzyMatches(in []fuzzyEntry) []fuzzyEntry {
	if len(in) < 2 {
		return in
	}
	seen := make(map[string]bool, len(in))
	out := make([]fuzzyEntry, 0, len(in))
	for _, e := range in {
		if seen[e.PathKey] {
			continue
		}
		seen[e.PathKey] = true
		out = append(out, e)
	}
	return out
}

func cloneIncludeEdges(in []model.IncludeEdge) []model.IncludeEdge {
	out := make([]model.IncludeEdge, len(in))
	copy(out, in)
	return out
}

func sameIncludeResolution(a, b []model.IncludeEdge) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Resolved != b[i].Resolved || a[i].Resolution != b[i].Resolution {
			return false
		}
		if a[i].Form != b[i].Form {
			return false
		}
		if a[i].RawNorm != b[i].RawNorm || a[i].TailKey != b[i].TailKey {
			return false
		}
	}
	return true
}

// NoteIndexedFile is the single-path convenience wrapper for NoteIndexedFiles.
// It is safe to call from the indexing worker and is idempotent.
func (w *Workspace) NoteIndexedFile(ctx context.Context, path string) {
	w.NoteIndexedFiles(ctx, []string{path})
}

// NoteIndexedFiles re-resolves stored include edges whose targets match any of
// paths after the indexer stored a batch of files. The store only keeps a
// resolved edge when its target row exists, so without this pass an includer
// stored before its header would stay unresolved until something else
// re-resolved it.
//
// The hook runs on the indexer's writer goroutine before the batch tasks
// complete, so include convergence is part of the batch completion state.
// Sources are collected across the whole batch and each source is resolved at
// most once; the single mutex serializes the read-resolve-replace window with
// scan-time include re-resolution.
func (w *Workspace) NoteIndexedFiles(ctx context.Context, paths []string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if w.store == nil || len(paths) == 0 {
		return
	}
	if w.deferIncludeReResolve() {
		return
	}
	w.lazyReResolveMu.Lock()
	defer w.lazyReResolveMu.Unlock()
	seen := make(map[model.FileID]bool)
	var sources []model.FileID
	for _, path := range paths {
		if err := ctx.Err(); err != nil {
			return
		}
		w.collectAffectedSources(ctx, path, seen, &sources)
	}
	w.reResolveSourcesLocked(ctx, sources)
}

// reResolveForNewFile finds stored include edges whose tail matches the newly
// discovered file and re-resolves only those source files.
func (w *Workspace) reResolveForNewFile(ctx context.Context, path string) {
	if w.store == nil {
		return
	}
	if w.deferIncludeReResolve() {
		return
	}
	w.lazyReResolveMu.Lock()
	defer w.lazyReResolveMu.Unlock()
	seen := make(map[model.FileID]bool)
	var sources []model.FileID
	w.collectAffectedSources(ctx, path, seen, &sources)
	w.reResolveSourcesLocked(ctx, sources)
}

// collectAffectedSources appends the ids of stored files whose include edges
// could resolve to path. seen deduplicates ids across a batch.
func (w *Workspace) collectAffectedSources(ctx context.Context, path string, seen map[model.FileID]bool, sources *[]model.FileID) {
	if w.store == nil {
		return
	}
	tail := strings.ToLower(filepath.Base(path))
	if tail == "" {
		return
	}
	addEdges := func(edges []model.IncludeEdge) {
		for _, e := range edges {
			if seen[e.File] {
				continue
			}
			seen[e.File] = true
			*sources = append(*sources, e.File)
		}
	}
	if edges, err := w.store.IncludesByTail(ctx, tail); err == nil {
		addEdges(edges)
	}
	for _, rawNorm := range w.rawNormsForNewFile(path) {
		if ctx.Err() != nil {
			return
		}
		if edges, err := w.store.IncludesByRawNorm(ctx, rawNorm); err == nil {
			addEdges(edges)
		}
	}
}

// reResolveSourcesLocked resolves sources in id order. The caller must hold
// lazyReResolveMu.
func (w *Workspace) reResolveSourcesLocked(ctx context.Context, sources []model.FileID) {
	if len(sources) == 0 {
		return
	}
	sortFileIDs(sources)
	for _, id := range sources {
		if err := ctx.Err(); err != nil {
			return
		}
		w.reResolveFileIncludesLocked(ctx, id)
	}
}

// rawNormsForNewFile returns the lower-case forward-slash spellings that
// include directives might use for a newly discovered file: its path relative
// to each root and to each explicit include directory.
func (w *Workspace) rawNormsForNewFile(path string) []string {
	w.mu.RLock()
	roots := make([]rootInfo, len(w.roots))
	copy(roots, w.roots)
	w.mu.RUnlock()
	seen := make(map[string]bool)
	var out []string
	add := func(rel string) {
		norm := strings.ToLower(normalizeSlash(rel))
		if norm == "" || norm == "." || seen[norm] {
			return
		}
		seen[norm] = true
		out = append(out, norm)
	}
	for i := range roots {
		if rel, ok := relativeTo(path, roots[i].path); ok {
			add(rel)
		}
		for _, dir := range w.rootIncludeDirs(roots, i) {
			if rel, ok := relativeTo(path, dir); ok {
				add(rel)
			}
		}
	}
	return out
}

func sortFileIDs(ids []model.FileID) {
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
}

func (w *Workspace) reResolveFileIncludes(ctx context.Context, id model.FileID) {
	w.lazyReResolveMu.Lock()
	defer w.lazyReResolveMu.Unlock()
	w.reResolveFileIncludesLocked(ctx, id)
}

// reResolveFileIncludesLocked re-resolves one stored file's include edges
// through the minimal include-only path: summary for path, include rows,
// resolve, and ReplaceIncludes only when something changed. It never loads
// full facts or replaces the whole file. The caller must hold
// lazyReResolveMu.
func (w *Workspace) reResolveFileIncludesLocked(ctx context.Context, id model.FileID) {
	if w.store == nil {
		return
	}
	summary, err := w.store.FileSummary(ctx, id)
	if err != nil {
		return
	}
	includes, err := w.store.FileIncludes(ctx, id)
	if err != nil || len(includes) == 0 {
		return
	}
	before := cloneIncludeEdges(includes)
	facts := model.FileFacts{
		File:     id,
		Path:     summary.Path,
		Includes: includes,
	}
	if err := w.ResolveIncludes(ctx, &facts); err != nil {
		return
	}
	if sameIncludeResolution(before, facts.Includes) {
		return
	}
	if err := w.store.ReplaceIncludes(ctx, id, facts.Includes); err != nil {
		w.recordError(err)
	}
}

func (w *Workspace) reResolveIncluders(ctx context.Context, set map[model.FileID]bool) {
	if w.store == nil || len(set) == 0 {
		return
	}
	if w.deferIncludeReResolve() {
		return
	}
	ids := make([]model.FileID, 0, len(set))
	for id := range set {
		ids = append(ids, id)
	}
	sortFileIDs(ids)
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return
		}
		w.reResolveFileIncludes(ctx, id)
	}
}

func (w *Workspace) reResolveAllIncludes(ctx context.Context) error {
	if w.store != nil {
		if ids, err := w.store.AllFiles(ctx); err == nil {
			sortFileIDs(ids)
			for _, id := range ids {
				if err := ctx.Err(); err != nil {
					return err
				}
				w.reResolveFileIncludes(ctx, id)
			}
		}
	}
	w.reResolveOverlayIncludes(ctx)
	return ctx.Err()
}

func (w *Workspace) reResolveOverlayIncludes(ctx context.Context) {
	type pending struct {
		id     model.FileID
		seq    uint64
		before []model.IncludeEdge
		facts  *model.FileFacts
	}
	w.mu.RLock()
	var items []pending
	for id, ov := range w.overlay {
		if ov.Facts == nil || len(ov.Facts.Includes) == 0 {
			continue
		}
		facts := *ov.Facts
		facts.Includes = cloneIncludeEdges(ov.Facts.Includes)
		items = append(items, pending{id: id, seq: ov.Seq, before: cloneIncludeEdges(facts.Includes), facts: &facts})
	}
	w.mu.RUnlock()
	for _, it := range items {
		if err := ctx.Err(); err != nil {
			return
		}
		if err := w.ResolveIncludes(ctx, it.facts); err != nil {
			continue
		}
		if sameIncludeResolution(it.before, it.facts.Includes) {
			continue
		}
		w.mu.Lock()
		if ov, ok := w.overlay[it.id]; ok && ov.Seq == it.seq {
			ov.Facts = it.facts
		}
		w.mu.Unlock()
	}
}

// ConvergeIncludes runs one deferred include convergence round. It visits only
// files returned by UnresolvedIncludeFileIDs, resolves their stored include
// edges, and writes the changed files back in a single ReplaceIncludesMany
// transaction. It reports whether the store was updated in this round.
func (w *Workspace) ConvergeIncludes(ctx context.Context) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if w.store == nil {
		w.finishIncludeConvergence(false)
		return false, nil
	}
	w.lazyReResolveMu.Lock()
	defer w.lazyReResolveMu.Unlock()
	lazyBefore := w.lazySubmitCount.Load()

	ids, err := w.store.UnresolvedIncludeFileIDs(ctx)
	if err != nil {
		return false, err
	}
	var updates []index.IncludeUpdate
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return false, err
		}
		summary, err := w.store.FileSummary(ctx, id)
		if err != nil {
			if errors.Is(err, index.ErrNotFound) {
				continue
			}
			return false, err
		}
		includes, err := w.store.FileIncludes(ctx, id)
		if err != nil {
			if errors.Is(err, index.ErrNotFound) {
				continue
			}
			return false, err
		}
		if len(includes) == 0 {
			continue
		}
		before := cloneIncludeEdges(includes)
		facts := model.FileFacts{
			File:     id,
			Path:     summary.Path,
			Includes: includes,
		}
		if err := w.ResolveIncludes(ctx, &facts); err != nil {
			if ctx.Err() != nil {
				return false, err
			}
			w.recordError(err)
			continue
		}
		if sameIncludeResolution(before, facts.Includes) {
			continue
		}
		updates = append(updates, index.IncludeUpdate{File: id, Includes: facts.Includes})
	}
	if len(updates) == 0 {
		w.finishIncludeConvergence(w.lazySubmitCount.Load() != lazyBefore)
		return false, nil
	}
	if err := w.store.ReplaceIncludesMany(ctx, updates); err != nil {
		return false, err
	}
	w.finishIncludeConvergence(w.lazySubmitCount.Load() != lazyBefore)
	return true, nil
}

// finishIncludeConvergence updates the pending convergence flag after a
// successful round. New lazy submissions keep convergence pending until their
// pipeline work has been stored and converged; a settled round clears leftover
// includeWaiting marks so deferred batches do not accumulate them.
func (w *Workspace) finishIncludeConvergence(lazySubmitted bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if lazySubmitted {
		w.pendingIncludeConvergence = true
		return
	}
	w.includeWaiting = make(map[string]bool)
	w.pendingIncludeConvergence = false
}
