package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"

	"lwclangd/internal/config"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

const (
	libraryMaxDepth = 12
	libraryMaxFiles = 50_000
	stormThreshold  = 100
	// scanReadWorkers bounds concurrent file reads during a scan.
	scanReadWorkers = 4
)

// Scan reconciles discovery with the file table and submits only new or
// changed files.
func (w *Workspace) Scan(ctx context.Context) error {
	return w.scanAll(ctx)
}

type discoveredFile struct {
	Path      string
	PathKey   string
	RootIndex int
	Ext       string
	IsHeader  bool
	Lang      model.Lang
}

// discover walks all configured roots and returns the desired file set and the
// directories that should be watched.
func (w *Workspace) discover() ([]discoveredFile, []string) {
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	libLimit := w.opts.libraryMaxFiles
	w.mu.RUnlock()
	w.resetScanLimitHits()
	exclude := newExcludeMatcher(cfg)
	headerLang := config.HeaderLanguageAuto
	if cfg != nil {
		headerLang = cfg.Workspace.HeaderLanguage
	}

	byKey := make(map[string]discoveredFile)
	dirSet := make(map[string]bool)
	var dirs []string

	addDir := func(dir string) {
		clean := filepath.Clean(dir)
		if dirSet[clean] {
			return
		}
		dirSet[clean] = true
		dirs = append(dirs, clean)
	}
	addFile := func(path string, rootIdx int) {
		root := roots[rootIdx]
		ext, isHeader, ok := extensionClass(filepath.Base(path), root.root.Extensions)
		if !ok {
			return
		}
		if owner, ok := rootForPath(roots, path); ok && owner != rootIdx {
			return
		}
		if excludedForPath(roots, exclude, path) {
			return
		}
		key := PathKey(path)
		if _, exists := byKey[key]; exists {
			return
		}
		byKey[key] = discoveredFile{
			Path:      path,
			PathKey:   key,
			RootIndex: rootIdx,
			Ext:       ext,
			IsHeader:  isHeader,
			Lang:      languageFor(ext, isHeader, headerLang),
		}
	}

	for i := range roots {
		ri := roots[i]
		if ri.lazy {
			continue
		}
		if ri.kind == model.RootLibrary {
			w.discoverLibrary(i, ri, roots, exclude, libLimit, addDir, addFile)
			continue
		}
		w.discoverWorkspace(i, ri, roots, exclude, addDir, addFile)
	}

	out := make([]discoveredFile, 0, len(byKey))
	for _, d := range byKey {
		out = append(out, d)
	}
	sortDiscovered(out)
	sortStrings(dirs)
	return out, dirs
}

func sortDiscovered(xs []discoveredFile) {
	sort.Slice(xs, func(i, j int) bool { return xs[i].PathKey < xs[j].PathKey })
}

func (w *Workspace) discoverWorkspace(rootIdx int, ri rootInfo, roots []rootInfo, exclude excludeMatcher, addDir func(string), addFile func(string, int)) {
	start := ri.path
	if info, err := os.Stat(start); err != nil || !info.IsDir() {
		return
	}
	_ = filepath.WalkDir(start, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != start {
				if owner, ok := rootForPath(roots, p); ok && owner != rootIdx {
					return filepath.SkipDir
				}
				if rel, ok := relativeTo(p, start); ok && exclude.matches(rel) {
					return filepath.SkipDir
				}
			}
			addDir(p)
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if rel, ok := relativeTo(p, start); ok && exclude.matches(rel) {
			return nil
		}
		addFile(p, rootIdx)
		return nil
	})
}

func hasExtraExtension(ext string, extra []string) bool {
	for _, e := range extra {
		if strings.EqualFold(e, ext) {
			return true
		}
	}
	return false
}

func (w *Workspace) discoverLibrary(rootIdx int, ri rootInfo, roots []rootInfo, exclude excludeMatcher, limit int, addDir func(string), addFile func(string, int)) {
	starts := []string{ri.path}
	if ri.headersOnly {
		starts = w.rootIncludeDirs(roots, rootIdx)
	}
	for _, start := range starts {
		info, err := os.Stat(start)
		if err != nil || !info.IsDir() {
			continue
		}
		count := 0
		stop := errors.New("library scan limit")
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
					if depth > libraryMaxDepth {
						return filepath.SkipDir
					}
					if excludedForPath(roots, exclude, p) {
						return filepath.SkipDir
					}
				}
				addDir(p)
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			if depth > libraryMaxDepth {
				return nil
			}
			ext, isHeader, ok := extensionClass(d.Name(), ri.root.Extensions)
			if !ok {
				return nil
			}
			if ri.headersOnly && !isHeader && !hasExtraExtension(ext, ri.root.Extensions) {
				return nil
			}
			if owner, ok := rootForPath(roots, p); ok && owner != rootIdx {
				return nil
			}
			if excludedForPath(roots, exclude, p) {
				return nil
			}
			if limit > 0 {
				count++
				if count > limit {
					w.recordScanLimitHit(ri.root.Name, start, limit)
					return stop
				}
			}
			addFile(p, rootIdx)
			return nil
		})
	}
}

type submitAction struct {
	entry   fileEntry
	content []byte
	flags   effectiveFlags
	force   bool
	loaded  bool
	added   bool
	changed bool
}

type scanReadJob struct {
	d       discoveredFile
	entry   fileEntry
	flags   effectiveFlags
	size    int64
	mtimeNS int64
	existed bool
	prev    fileEntry
}

type scanReadResult struct {
	content []byte
	hash    [32]byte
	err     error
	ctxErr  error
}

// loadStoredFileMetadata pre-fills the workspace file table from the store's
// file summaries on the first scan so unchanged files can be skipped without
// reading their contents.
func (w *Workspace) loadStoredFileMetadata(ctx context.Context) {
	if w.store == nil {
		return
	}
	summaries, err := w.store.FileSummaries(ctx)
	if err != nil {
		if !errors.Is(err, index.ErrClosed) && !errors.Is(err, context.Canceled) {
			w.recordError(err)
		}
		return
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	for _, s := range summaries {
		if s.File == 0 || s.Path == "" {
			continue
		}
		path := canonicalPath(s.Path)
		key := PathKey(path)
		rootIdx, _ := rootForPath(w.roots, path)
		var extra []string
		if rootIdx >= 0 && rootIdx < len(w.roots) {
			extra = w.roots[rootIdx].root.Extensions
		}
		ext, isHeader, _ := extensionClass(filepath.Base(path), extra)
		e := fileEntry{
			ID:                 s.File,
			Path:               path,
			PathKey:            key,
			RootIndex:          rootIdx,
			Ext:                ext,
			IsHeader:           isHeader,
			Lang:               s.Lang,
			LastContentHash:    s.ContentHash,
			LastFlagsHash:      s.FlagsHash,
			LastExtractVersion: s.ExtractVersion,
			GrammarHash:        s.GrammarHash,
			QueryHash:          s.QueryHash,
			Size:               s.Size,
			MtimeNS:            s.MtimeNS,
			HasSubmitted:       true,
		}
		if cur, ok := w.files[key]; ok {
			e.Pinned = cur.Pinned
		}
		w.files[key] = e
		w.byID[e.ID] = e
	}
	w.publishLocked()
	w.mu.Unlock()
}

// scanAll reconciles the discovered file set with the file table and submits
// only new or changed files.
func (w *Workspace) scanAll(ctx context.Context) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	w.scanning = true
	needPrefill := !w.initialDone && w.store != nil
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.scanning = false
		w.mu.Unlock()
	}()

	if needPrefill {
		w.loadStoredFileMetadata(ctx)
	}
	discovered, dirs := w.discover()
	w.syncWatchedDirs(dirs)

	w.mu.RLock()
	view := w.view
	cfg := w.cfg
	roots := w.roots
	firstScan := !w.initialDone
	overlayIDs := make(map[model.FileID]bool, len(w.overlay))
	for id := range w.overlay {
		overlayIDs[id] = true
	}
	w.mu.RUnlock()

	desired := make(map[string]discoveredFile, len(discovered))
	for _, d := range discovered {
		desired[d.PathKey] = d
	}
	updated := make(map[string]fileEntry, len(discovered))
	var submits []submitAction
	var removeList []fileEntry
	versions := w.pipelineVersionHashes()
	var jobs []scanReadJob

	for _, d := range discovered {
		if err := ctx.Err(); err != nil {
			return err
		}
		prev, existed := view.byKey[d.PathKey]
		entry := fileEntry{
			ID:        fileIDForPath(d.Path),
			Path:      d.Path,
			PathKey:   d.PathKey,
			RootIndex: d.RootIndex,
			Ext:       d.Ext,
			IsHeader:  d.IsHeader,
			Lang:      d.Lang,
		}
		if existed {
			entry.LastContentHash = prev.LastContentHash
			entry.LastFlagsHash = prev.LastFlagsHash
			entry.LastExtractHash = prev.LastExtractHash
			entry.ExtractHashKnown = prev.ExtractHashKnown
			entry.LastExtractVersion = prev.LastExtractVersion
			entry.GrammarHash = prev.GrammarHash
			entry.QueryHash = prev.QueryHash
			entry.Size = prev.Size
			entry.MtimeNS = prev.MtimeNS
			entry.HasSubmitted = prev.HasSubmitted
			entry.Pinned = prev.Pinned
		}
		info, err := os.Stat(d.Path)
		if err != nil {
			if !os.IsNotExist(err) {
				w.recordError(err)
			}
			delete(desired, d.PathKey)
			continue
		}
		size := info.Size()
		mtimeNS := info.ModTime().UnixNano()
		flags := w.effectiveFlagsFor(cfg, roots, d.Path, d.Lang, d.RootIndex)
		if existed && prev.HasSubmitted && versions.ok &&
			size == prev.Size && mtimeNS == prev.MtimeNS &&
			prev.LastContentHash != ([32]byte{}) &&
			flags.FlagsHash == prev.LastFlagsHash &&
			(d.Lang == model.LangUnknown || d.Lang == prev.Lang) &&
			versions.matches(prev) {
			entry.LastExtractHash = flags.ExtractHash
			entry.ExtractHashKnown = true
			updated[d.PathKey] = entry
			continue
		}
		jobs = append(jobs, scanReadJob{
			d:       d,
			entry:   entry,
			flags:   flags,
			size:    size,
			mtimeNS: mtimeNS,
			existed: existed,
			prev:    prev,
		})
	}

	results := readScanJobs(ctx, jobs)
	for i := range jobs {
		job := jobs[i]
		res := results[i]
		if res.ctxErr != nil {
			return res.ctxErr
		}
		if res.err != nil {
			if !os.IsNotExist(res.err) {
				w.recordError(res.err)
			}
			delete(desired, job.d.PathKey)
			continue
		}
		entry := job.entry
		entry.LastContentHash = res.hash
		entry.LastFlagsHash = job.flags.FlagsHash
		entry.LastExtractHash = job.flags.ExtractHash
		entry.Size = job.size
		entry.MtimeNS = job.mtimeNS

		prev := job.prev
		existed := job.existed
		langSame := !existed || job.d.Lang == model.LangUnknown || job.d.Lang == prev.Lang
		contentChanged := !existed || res.hash != prev.LastContentHash
		extractHashChanged := job.flags.ExtractHash != prev.LastExtractHash
		if existed && !prev.ExtractHashKnown {
			extractHashChanged = job.flags.FlagsHash != prev.LastFlagsHash
		}
		extractChanged := !existed || extractHashChanged ||
			!langSame || !prev.HasSubmitted || !versions.matches(prev)
		flagsChanged := !existed || job.flags.FlagsHash != prev.LastFlagsHash
		entry.ExtractHashKnown = true
		if !contentChanged && !extractChanged {
			if existed && prev.HasSubmitted && versions.ok && !flagsChanged &&
				langSame && versions.matches(prev) &&
				(job.size != prev.Size || job.mtimeNS != prev.MtimeNS) {
				if err := w.store.UpdateFileStat(ctx, entry.ID, job.size, job.mtimeNS); err != nil {
					w.recordError(err)
				}
			}
			updated[job.d.PathKey] = entry
			continue
		}
		entry.HasSubmitted = true
		versions.apply(&entry)
		act := submitAction{
			entry:   entry,
			content: res.content,
			flags:   job.flags,
			force:   flagsChanged || extractChanged && !contentChanged,
		}
		if !existed || !prev.HasSubmitted {
			if firstScan {
				act.loaded = true
			} else {
				act.added = true
			}
		} else {
			act.changed = true
		}
		submits = append(submits, act)
		updated[job.d.PathKey] = entry
	}

	for key, prev := range view.byKey {
		if _, ok := desired[key]; ok {
			continue
		}
		if prev.Pinned || overlayIDs[prev.ID] {
			continue
		}
		// Lazy roots are indexed on demand and never discovered, so a stored
		// entry belonging to one is not a stale file.
		if prev.RootIndex >= 0 && prev.RootIndex < len(roots) && roots[prev.RootIndex].lazy {
			continue
		}
		removeList = append(removeList, prev)
	}
	sortEntries(removeList)

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	for key, e := range updated {
		if cur, ok := w.files[key]; ok {
			e.Pinned = cur.Pinned || e.Pinned
		}
		w.files[key] = e
		w.byID[e.ID] = e
	}
	var removed []fileEntry
	for _, prev := range removeList {
		cur, ok := w.files[prev.PathKey]
		if !ok || cur.ID != prev.ID || cur.Pinned {
			continue
		}
		delete(w.files, prev.PathKey)
		delete(w.byID, prev.ID)
		removed = append(removed, prev)
	}
	for _, act := range submits {
		if act.loaded {
			w.updates.Loaded++
		}
		if act.added {
			w.updates.Added++
		}
		if act.changed {
			w.updates.Changed++
		}
	}
	w.updates.Removed += len(removed)
	w.initialDone = true
	w.publishLocked()
	w.mu.Unlock()

	// Capture includers before deletion so edges can be re-resolved afterwards.
	includerSet := make(map[model.FileID]bool)
	if w.store != nil {
		for _, prev := range removed {
			if incs, err := w.store.Includers(ctx, prev.ID); err == nil {
				for _, id := range incs {
					includerSet[id] = true
				}
			}
		}
	}
	for _, prev := range removed {
		var err error
		if w.pipeline != nil {
			err = w.pipeline.DeleteFile(ctx, prev.ID)
		} else if w.store != nil {
			err = w.store.DeleteFile(ctx, prev.ID)
		}
		if err != nil {
			w.recordError(err)
		}
	}
	for _, act := range submits {
		if w.pipeline == nil {
			break
		}
		req := buildIndexRequestWithFlags(act.entry.ID, act.entry.Path, act.content, act.entry.Lang, act.flags, act.force)
		req.Size = act.entry.Size
		req.MtimeNS = act.entry.MtimeNS
		req.ContentHash = act.entry.LastContentHash
		if err := w.pipeline.Submit(ctx, req); err != nil {
			w.recordError(err)
			continue
		}
		if act.added || act.loaded {
			w.markIncludeWaiting(act.entry.Path)
		}
	}

	// Re-resolve include edges affected by added/removed headers.
	for _, act := range submits {
		if act.added || act.loaded {
			w.reResolveForNewFile(ctx, act.entry.Path)
		}
	}
	w.fsGen.Add(1)
	w.reResolveIncluders(ctx, includerSet)
	w.reResolveOverlayIncludes(ctx)
	return ctx.Err()
}

// readScanJobs reads, decodes and hashes jobs with a bounded worker pool. The
// results slice is indexed by discovery order so the caller can apply state
// updates single-threaded in discovery order.
func readScanJobs(ctx context.Context, jobs []scanReadJob) []scanReadResult {
	results := make([]scanReadResult, len(jobs))
	if len(jobs) == 0 {
		return results
	}
	workers := scanReadWorkers
	if workers > len(jobs) {
		workers = len(jobs)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(jobs) {
					return
				}
				job := jobs[idx]
				if err := ctx.Err(); err != nil {
					results[idx] = scanReadResult{ctxErr: err}
					continue
				}
				raw, err := os.ReadFile(job.d.Path)
				if err != nil {
					results[idx] = scanReadResult{err: err}
					continue
				}
				content, err := decodeSource(raw, job.flags.Encoding)
				if err != nil {
					results[idx] = scanReadResult{err: err}
					continue
				}
				results[idx] = scanReadResult{content: content, hash: hashContent(content)}
			}
		}()
	}
	wg.Wait()
	return results
}

func sortEntries(xs []fileEntry) {
	sort.Slice(xs, func(i, j int) bool { return xs[i].PathKey < xs[j].PathKey })
}

func (w *Workspace) syncWatchedDirs(dirs []string) {
	if w.watcher == nil {
		return
	}
	desired := make(map[string]bool, len(dirs))
	for _, d := range dirs {
		desired[d] = true
	}
	w.mu.Lock()
	var toAdd []string
	for d := range desired {
		if !w.watchedDirs[d] {
			toAdd = append(toAdd, d)
		}
	}
	var toRemove []string
	for d := range w.watchedDirs {
		if !desired[d] {
			toRemove = append(toRemove, d)
		}
	}
	w.mu.Unlock()
	sortStrings(toAdd)
	sortStrings(toRemove)
	for _, d := range toRemove {
		if err := w.watcher.Remove(d); err != nil {
			w.recordError(err)
		}
		w.mu.Lock()
		delete(w.watchedDirs, d)
		w.mu.Unlock()
	}
	for _, d := range toAdd {
		if err := w.watcher.Add(d); err != nil {
			w.recordError(err)
			continue
		}
		w.mu.Lock()
		w.watchedDirs[d] = true
		w.mu.Unlock()
	}
}

// processPathEvent handles one debounced path event.
func (w *Workspace) processPathEvent(ctx context.Context, path string, kind EventKind) {
	info, err := os.Stat(path)
	if err == nil && info.IsDir() {
		if scanErr := w.scanAll(ctx); scanErr != nil {
			w.recordError(scanErr)
		}
		return
	}
	if err != nil {
		if !os.IsNotExist(err) {
			w.recordError(err)
			return
		}
		key := PathKey(path)
		w.mu.RLock()
		entry, hasEntry := w.files[key]
		watched := w.watchedDirs[path]
		hasUnder := false
		prefix := key + "/"
		for k := range w.files {
			if strings.HasPrefix(k, prefix) {
				hasUnder = true
				break
			}
		}
		w.mu.RUnlock()
		if hasEntry {
			w.removeEntryAndDelete(ctx, entry)
			return
		}
		if watched || hasUnder {
			if scanErr := w.scanAll(ctx); scanErr != nil {
				w.recordError(scanErr)
			}
			return
		}
		// Create+delete cancel: nothing to do.
		return
	}
	if !info.Mode().IsRegular() {
		return
	}
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	w.mu.RUnlock()
	exclude := newExcludeMatcher(cfg)
	rootIdx, ok := rootForPath(roots, path)
	if !ok || excludedForPath(roots, exclude, path) {
		if entry, has := w.lookupEntry(PathKey(path)); has {
			w.removeEntryAndDelete(ctx, entry)
		}
		return
	}
	ext, isHeader, supported := extensionClass(filepath.Base(path), roots[rootIdx].root.Extensions)
	if !supported {
		if entry, has := w.lookupEntry(PathKey(path)); has {
			w.removeEntryAndDelete(ctx, entry)
			return
		}
		if kind == EventCreate || kind == EventWrite || kind == EventRename {
			w.fsGen.Add(1)
			w.reResolveForNewFile(ctx, path)
		}
		return
	}
	headerLang := config.HeaderLanguageAuto
	if cfg != nil {
		headerLang = cfg.Workspace.HeaderLanguage
	}
	lang := languageFor(ext, isHeader, headerLang)
	key := PathKey(path)
	prev, existed := w.lookupEntry(key)
	entry := prev
	if existed && (entry.Lang != lang || entry.RootIndex != rootIdx || entry.Ext != ext || entry.IsHeader != isHeader) {
		entry.Lang = lang
		entry.RootIndex = rootIdx
		entry.Ext = ext
		entry.IsHeader = isHeader
	}
	newEntry := fileEntry{
		ID:        fileIDForPath(path),
		Path:      path,
		PathKey:   key,
		RootIndex: rootIdx,
		Ext:       ext,
		IsHeader:  isHeader,
		Lang:      lang,
	}
	if existed {
		newEntry.LastContentHash = entry.LastContentHash
		newEntry.LastFlagsHash = entry.LastFlagsHash
		newEntry.LastExtractHash = entry.LastExtractHash
		newEntry.ExtractHashKnown = entry.ExtractHashKnown
		newEntry.LastExtractVersion = entry.LastExtractVersion
		newEntry.GrammarHash = entry.GrammarHash
		newEntry.QueryHash = entry.QueryHash
		newEntry.Size = entry.Size
		newEntry.MtimeNS = entry.MtimeNS
		newEntry.HasSubmitted = entry.HasSubmitted
		newEntry.Pinned = entry.Pinned
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			w.recordError(err)
		}
		return
	}
	flags := w.effectiveFlagsFor(cfg, roots, path, lang, rootIdx)
	content, err := decodeSource(raw, flags.Encoding)
	if err != nil {
		w.recordError(err)
		return
	}
	hash := hashContent(content)
	newEntry.Size = info.Size()
	newEntry.MtimeNS = info.ModTime().UnixNano()
	contentChanged := !existed || hash != newEntry.LastContentHash
	extractChanged := !existed || flags.ExtractHash != newEntry.LastExtractHash || lang != prev.Lang || !newEntry.HasSubmitted
	flagsChanged := !existed || flags.FlagsHash != newEntry.LastFlagsHash
	if !contentChanged && !extractChanged && !flagsChanged {
		return
	}
	if !contentChanged && !extractChanged && flagsChanged {
		// Include-only flag change: update the table and re-resolve edges.
		newEntry.LastFlagsHash = flags.FlagsHash
		w.mu.Lock()
		if cur, ok := w.files[key]; ok {
			cur.LastFlagsHash = flags.FlagsHash
			w.files[key] = cur
			w.byID[cur.ID] = cur
			w.publishLocked()
		}
		w.mu.Unlock()
		w.reResolveFileIncludes(ctx, newEntry.ID)
		return
	}
	newEntry.LastContentHash = hash
	newEntry.LastFlagsHash = flags.FlagsHash
	newEntry.LastExtractHash = flags.ExtractHash
	newEntry.ExtractHashKnown = true
	w.pipelineVersionHashes().apply(&newEntry)
	newEntry.HasSubmitted = true
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.files[key] = newEntry
	w.byID[newEntry.ID] = newEntry
	if existed && prev.HasSubmitted {
		w.updates.Changed++
	} else if w.initialDone {
		w.updates.Added++
	} else {
		w.updates.Loaded++
	}
	w.publishLocked()
	w.mu.Unlock()
	if w.pipeline != nil {
		req := buildIndexRequestWithFlags(newEntry.ID, newEntry.Path, content, newEntry.Lang, flags, flagsChanged || extractChanged && !contentChanged)
		req.Size = newEntry.Size
		req.MtimeNS = newEntry.MtimeNS
		req.ContentHash = hash
		if err := w.pipeline.Submit(ctx, req); err != nil {
			w.recordError(err)
		} else if !existed {
			w.markIncludeWaiting(path)
		}
	}
	w.fsGen.Add(1)
	if !existed {
		w.reResolveForNewFile(ctx, path)
	}
	w.reResolveOverlayIncludes(ctx)
}

func (w *Workspace) removeEntryAndDelete(ctx context.Context, entry fileEntry) {
	includers := map[model.FileID]bool{}
	if w.store != nil {
		if incs, err := w.store.Includers(ctx, entry.ID); err == nil {
			for _, id := range incs {
				includers[id] = true
			}
		}
	}
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	if cur, ok := w.files[entry.PathKey]; ok && cur.ID == entry.ID {
		delete(w.files, entry.PathKey)
		delete(w.byID, entry.ID)
		w.updates.Removed++
		w.publishLocked()
	}
	w.mu.Unlock()
	if w.pipeline != nil {
		if err := w.pipeline.DeleteFile(ctx, entry.ID); err != nil {
			w.recordError(err)
		}
	} else if w.store != nil {
		if err := w.store.DeleteFile(ctx, entry.ID); err != nil {
			w.recordError(err)
		}
	}
	w.reResolveIncluders(ctx, includers)
	w.reResolveOverlayIncludes(ctx)
	w.fsGen.Add(1)
}
