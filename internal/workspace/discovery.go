package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"lwclangd/internal/config"
	"lwclangd/internal/model"
)

const (
	libraryMaxDepth = 12
	libraryMaxFiles = 20_000
	stormThreshold  = 100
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
	libLimit := w.libMaxFiles
	w.mu.RUnlock()
	if libLimit <= 0 {
		libLimit = libraryMaxFiles
	}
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
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j].PathKey < xs[j-1].PathKey; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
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
			count++
			if count > limit {
				w.recordScanLimitHit(ri.root.Name, start, limit)
				return stop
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

// scanAll reconciles the discovered file set with the file table and submits
// only new or changed files.
func (w *Workspace) scanAll(ctx context.Context) error {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	w.scanning = true
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.scanning = false
		w.mu.Unlock()
	}()

	discovered, dirs := w.discover()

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
			entry.HasSubmitted = prev.HasSubmitted
			entry.Pinned = prev.Pinned
		}
		raw, err := os.ReadFile(d.Path)
		if err != nil {
			if !os.IsNotExist(err) {
				w.recordError(err)
			}
			delete(desired, d.PathKey)
			continue
		}
		flags := w.effectiveFlagsFor(cfg, roots, d.Path, d.Lang, d.RootIndex)
		content, err := decodeSource(raw, flags.Encoding)
		if err != nil {
			w.recordError(err)
			delete(desired, d.PathKey)
			continue
		}
		hash := hashContent(content)
		entry.LastContentHash = hash
		entry.LastFlagsHash = flags.FlagsHash
		entry.LastExtractHash = flags.ExtractHash

		contentChanged := !existed || hash != prev.LastContentHash
		extractChanged := !existed || flags.ExtractHash != prev.LastExtractHash || d.Lang != prev.Lang || !prev.HasSubmitted
		flagsChanged := !existed || flags.FlagsHash != prev.LastFlagsHash
		if contentChanged || extractChanged {
			entry.HasSubmitted = true
			act := submitAction{entry: entry, content: content, flags: flags, force: flagsChanged || extractChanged && !contentChanged}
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
		}
		updated[d.PathKey] = entry
	}

	for key, prev := range view.byKey {
		if _, ok := desired[key]; ok {
			continue
		}
		if prev.Pinned || overlayIDs[prev.ID] {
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
		if err := w.pipeline.Submit(ctx, req); err != nil {
			w.recordError(err)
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
	w.syncWatchedDirs(dirs)
	return ctx.Err()
}

func sortEntries(xs []fileEntry) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j].PathKey < xs[j-1].PathKey; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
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
		if err := w.pipeline.Submit(ctx, req); err != nil {
			w.recordError(err)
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
