package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sort"
	"time"

	"lwclangd/internal/model"
)

type overlayExtract struct {
	ID        model.FileID
	Path      string
	Content   []byte
	Version   int
	Seq       uint64
	Lang      model.Lang
	FlagsHash [32]byte
	RootIndex int
	// Defines is the per-file effective defines for extraction injection.
	Defines []string
}

func (w *Workspace) overlayDecode(raw []byte) ([]byte, error) {
	// LSP text is Unicode; auto detection keeps UTF-8 intact while still
	// accepting GBK bytes supplied by tests.
	return decodeSource(raw, string(encodingAuto))
}

const encodingAuto = "auto"

func (w *Workspace) lookupEntryAndFlags(path string) (fileEntry, effectiveFlags, error) {
	host := canonicalPath(path)
	entry, ok := w.lookupEntry(PathKey(host))
	if !ok {
		return fileEntry{}, effectiveFlags{}, fmt.Errorf("workspace: unknown file %s", path)
	}
	w.mu.RLock()
	cfg := w.cfg
	roots := w.roots
	w.mu.RUnlock()
	flags := w.effectiveFlagsFor(cfg, roots, entry.Path, entry.Lang, entry.RootIndex)
	return entry, flags, nil
}

// DidOpen installs an overlay for path and extracts its facts immediately when
// a facts provider is available.
func (w *Workspace) DidOpen(ctx context.Context, path string, content []byte, version int) error {
	if _, err := w.EnsureFile(path); err != nil {
		return err
	}
	entry, flags, err := w.lookupEntryAndFlags(path)
	if err != nil {
		return err
	}
	decoded, err := w.overlayDecode(content)
	if err != nil {
		return err
	}
	w.mu.Lock()
	if w.isClosedLocked() {
		w.mu.Unlock()
		return ErrClosed
	}
	ov, ok := w.overlay[entry.ID]
	if !ok {
		ov = &overlayEntry{ID: entry.ID, Path: entry.Path, PathKey: entry.PathKey}
		w.overlay[entry.ID] = ov
	}
	if version == 0 {
		version = ov.Version + 1
	}
	if ov.Version != 0 && version < ov.Version {
		w.mu.Unlock()
		return nil
	}
	ov.Content = decoded
	ov.Version = version
	ov.Seq++
	ov.Pending = false
	ov.Due = time.Time{}
	ov.FirstDue = time.Time{}
	ov.Lang = entry.Lang
	ov.FlagsHash = flags.FlagsHash
	ov.Defines = flags.Defines
	ov.Facts = nil
	info := overlayExtract{
		ID: entry.ID, Path: entry.Path, Content: decoded, Version: version,
		Seq: ov.Seq, Lang: entry.Lang, FlagsHash: flags.FlagsHash, RootIndex: entry.RootIndex,
		Defines: flags.Defines,
	}
	w.mu.Unlock()
	w.extractAndApply(ctx, info)
	return nil
}

// DidChange updates the overlay content immediately and schedules debounced
// fact extraction.
func (w *Workspace) DidChange(ctx context.Context, path string, content []byte, version int) error {
	if _, err := w.EnsureFile(path); err != nil {
		return err
	}
	entry, flags, err := w.lookupEntryAndFlags(path)
	if err != nil {
		return err
	}
	decoded, err := w.overlayDecode(content)
	if err != nil {
		return err
	}
	now := w.clock.Now()
	w.mu.Lock()
	if w.isClosedLocked() {
		w.mu.Unlock()
		return ErrClosed
	}
	ov, ok := w.overlay[entry.ID]
	if !ok {
		ov = &overlayEntry{ID: entry.ID, Path: entry.Path, PathKey: entry.PathKey}
		w.overlay[entry.ID] = ov
	}
	if version == 0 {
		version = ov.Version + 1
	}
	if ov.Version != 0 && version < ov.Version {
		w.mu.Unlock()
		return nil
	}
	ov.Content = decoded
	ov.Version = version
	ov.Seq++
	ov.Lang = entry.Lang
	ov.FlagsHash = flags.FlagsHash
	if !ov.Pending {
		ov.FirstDue = now
	}
	due := now.Add(w.opts.debounce)
	capDue := ov.FirstDue.Add(w.opts.maxDebounce)
	if due.After(capDue) {
		due = capDue
	}
	ov.Due = due
	ov.Pending = true
	w.mu.Unlock()
	w.wakeRun()
	return nil
}

// DidSave updates the overlay, extracts facts immediately and submits the
// saved content to the index pipeline. It never writes to disk.
func (w *Workspace) DidSave(ctx context.Context, path string, content []byte) error {
	if _, err := w.EnsureFile(path); err != nil {
		return err
	}
	entry, flags, err := w.lookupEntryAndFlags(path)
	if err != nil {
		return err
	}
	if content == nil {
		w.mu.RLock()
		if ov, ok := w.overlay[entry.ID]; ok {
			content = ov.Content
		}
		w.mu.RUnlock()
		if content == nil {
			raw, readErr := os.ReadFile(entry.Path)
			if readErr != nil {
				return fmt.Errorf("workspace: save %s: %w", path, readErr)
			}
			decoded, decErr := decodeSource(raw, flags.Encoding)
			if decErr != nil {
				return decErr
			}
			content = decoded
		}
	}
	decoded, err := w.overlayDecode(content)
	if err != nil {
		return err
	}
	var info overlayExtract
	hasOverlay := false
	w.mu.Lock()
	if w.isClosedLocked() {
		w.mu.Unlock()
		return ErrClosed
	}
	ov, ok := w.overlay[entry.ID]
	if ok {
		ov.Content = decoded
		ov.Version++
		ov.Seq++
		ov.Pending = false
		ov.Due = time.Time{}
		ov.FirstDue = time.Time{}
		ov.Lang = entry.Lang
		ov.FlagsHash = flags.FlagsHash
		info = overlayExtract{
			ID: entry.ID, Path: entry.Path, Content: decoded, Version: ov.Version,
			Seq: ov.Seq, Lang: entry.Lang, FlagsHash: flags.FlagsHash, RootIndex: entry.RootIndex,
			Defines: flags.Defines,
		}
		hasOverlay = true
	}
	w.mu.Unlock()
	if hasOverlay {
		w.extractAndApply(ctx, info)
	}
	if w.pipeline == nil {
		return errors.New("workspace: save: no pipeline")
	}
	hash := hashContent(decoded)
	req := buildIndexRequestWithFlags(entry.ID, entry.Path, decoded, entry.Lang, flags, true)
	req.Size = int64(len(decoded))
	req.MtimeNS = 0
	req.ContentHash = hash
	if err := w.pipeline.Submit(ctx, req); err != nil {
		w.recordError(err)
		return err
	}
	w.markIncludeWaiting(entry.Path)
	w.mu.Lock()
	if cur, ok := w.files[entry.PathKey]; ok {
		cur.LastContentHash = hash
		cur.LastFlagsHash = flags.FlagsHash
		cur.LastExtractHash = flags.ExtractHash
		cur.ExtractHashKnown = true
		cur.HasSubmitted = true
		w.files[entry.PathKey] = cur
		w.byID[cur.ID] = cur
		w.publishLocked()
	}
	w.mu.Unlock()
	return nil
}

// DidClose removes the overlay and restores disk-backed facts.
func (w *Workspace) DidClose(_ context.Context, path string) error {
	key := PathKey(canonicalPath(path))
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.isClosedLocked() {
		return ErrClosed
	}
	if e, ok := w.files[key]; ok {
		delete(w.overlay, e.ID)
	}
	return nil
}

func (w *Workspace) extractAndApply(ctx context.Context, info overlayExtract) {
	facts, err := w.extractOverlayFacts(ctx, info)
	if err != nil {
		w.recordError(err)
		return
	}
	if facts == nil {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	ov, ok := w.overlay[info.ID]
	if !ok || ov.Seq != info.Seq {
		return
	}
	ov.Facts = facts
	w.updates.Extracted++
}

func (w *Workspace) extractOverlayFacts(ctx context.Context, info overlayExtract) (*model.FileFacts, error) {
	if w.provider == nil {
		return nil, nil
	}
	contentHash := hashContent(info.Content)
	req := model.IndexRequest{
		File:        info.ID,
		Path:        info.Path,
		Content:     info.Content,
		Size:        int64(len(info.Content)),
		MtimeNS:     0,
		ContentHash: contentHash,
		Lang:        info.Lang,
		FlagsHash:   info.FlagsHash,
		Defines:     info.Defines,
	}
	facts, err := w.provider.FactsFor(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("workspace: overlay facts %s: %w", info.Path, err)
	}
	facts.File = info.ID
	facts.Path = info.Path
	facts.Lang = info.Lang
	facts.Size = req.Size
	facts.MtimeNS = req.MtimeNS
	facts.ContentHash = contentHash
	facts.FlagsHash = info.FlagsHash
	if err := w.ResolveIncludes(ctx, &facts); err != nil {
		return nil, err
	}
	return &facts, nil
}

// process drains watcher channels and handles due (or all, when force is set)
// debounce work.
func (w *Workspace) process(ctx context.Context, force bool) error {
	w.mu.RLock()
	closed := w.closed
	w.mu.RUnlock()
	if closed {
		return ErrClosed
	}
	w.drainWatcherChannels()
	now := w.clock.Now()

	// Overlay fact extraction.
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	var due []overlayExtract
	for id, ov := range w.overlay {
		if !ov.Pending {
			continue
		}
		if !force && ov.Due.After(now) {
			continue
		}
		ov.Pending = false
		ov.Due = time.Time{}
		entry := w.byID[id]
		due = append(due, overlayExtract{
			ID: id, Path: ov.Path, Content: ov.Content, Version: ov.Version,
			Seq: ov.Seq, Lang: ov.Lang, FlagsHash: ov.FlagsHash, RootIndex: entry.RootIndex,
			Defines: ov.Defines,
		})
	}
	w.mu.Unlock()
	for _, info := range due {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.extractAndApply(ctx, info)
	}

	// Watcher events.
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return ErrClosed
	}
	reconcile := w.pendingReconcile
	w.pendingReconcile = false
	storm := len(w.pendingEvents) >= stormThreshold
	if reconcile || storm {
		w.pendingEvents = make(map[string]pendingEvent)
		w.mu.Unlock()
		if err := w.scanAll(ctx); err != nil {
			w.recordError(err)
		}
		return ctx.Err()
	}
	var paths []string
	var kinds []EventKind
	for p, pe := range w.pendingEvents {
		if !force && pe.Due.After(now) {
			continue
		}
		paths = append(paths, p)
		kinds = append(kinds, pe.Kind)
		delete(w.pendingEvents, p)
	}
	w.mu.Unlock()
	sortStrings(paths)
	for i, p := range paths {
		if err := ctx.Err(); err != nil {
			return err
		}
		w.processPathEvent(ctx, p, kinds[i])
	}
	return ctx.Err()
}

func (w *Workspace) drainWatcherChannels() {
	if w.watcher == nil {
		return
	}
	now := w.clock.Now()
	events := w.watcher.Events()
	for events != nil {
		select {
		case ev, ok := <-events:
			if !ok {
				events = nil
				continue
			}
			path := canonicalPath(ev.Path)
			w.mu.Lock()
			if !w.closed {
				w.applyPendingEventLocked(now, path, ev.Kind)
				if pe, ok := w.pendingEvents[path]; ok {
					pe.Due = now
					w.pendingEvents[path] = pe
				}
			}
			w.mu.Unlock()
		default:
			events = nil
		}
	}
	errs := w.watcher.Errors()
	for errs != nil {
		select {
		case err, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			w.handleWatcherError(err)
		default:
			errs = nil
		}
	}
}

func sortStrings(xs []string) {
	sort.Slice(xs, func(i, j int) bool { return xs[i] < xs[j] })
}
