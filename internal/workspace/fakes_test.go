package workspace

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Unix(1700000000, 0)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeWatcher struct {
	mu        sync.Mutex
	dirs      map[string]bool
	events    chan Event
	errs      chan error
	closed    bool
	closeOnce sync.Once
	addErr    error
}

func newFakeWatcher() *fakeWatcher {
	return &fakeWatcher{
		dirs:   make(map[string]bool),
		events: make(chan Event, 2048),
		errs:   make(chan error, 64),
	}
}

func (w *fakeWatcher) Add(dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.addErr != nil {
		return w.addErr
	}
	w.dirs[dir] = true
	return nil
}

func (w *fakeWatcher) Remove(dir string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.dirs, dir)
	return nil
}

func (w *fakeWatcher) Events() <-chan Event { return w.events }
func (w *fakeWatcher) Errors() <-chan error { return w.errs }

func (w *fakeWatcher) Close() error {
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.mu.Unlock()
		close(w.events)
		close(w.errs)
	})
	return nil
}

func (w *fakeWatcher) emit(ev Event) {
	w.events <- ev
}

func (w *fakeWatcher) emitError(err error) {
	w.errs <- err
}

func (w *fakeWatcher) dirsSnapshot() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]string, 0, len(w.dirs))
	for d := range w.dirs {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

type fakePipeline struct {
	mu        sync.Mutex
	submits   []model.IndexRequest
	deletes   []model.FileID
	indexed   []model.IndexRequest
	status    model.PipelineStatus
	onSubmit  func(req model.IndexRequest)
	gate      chan struct{}
	submitErr error
	deleteErr error
	store     *fakeStore
	versExt   string
	versGram  string
	versQuery string
	versOK    bool
}

func newFakePipeline() *fakePipeline { return &fakePipeline{} }

func (p *fakePipeline) VersionHashes() (string, string, string, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.versExt, p.versGram, p.versQuery, p.versOK
}

func (p *fakePipeline) waitGate(ctx context.Context) error {
	p.mu.Lock()
	gate := p.gate
	p.mu.Unlock()
	if gate == nil {
		return nil
	}
	select {
	case <-gate:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *fakePipeline) Submit(ctx context.Context, req model.IndexRequest) error {
	if err := p.waitGate(ctx); err != nil {
		return err
	}
	p.mu.Lock()
	if p.submitErr != nil {
		err := p.submitErr
		p.mu.Unlock()
		return err
	}
	req.Content = append([]byte(nil), req.Content...)
	p.submits = append(p.submits, req)
	hook := p.onSubmit
	p.mu.Unlock()
	if hook != nil {
		hook(req)
	}
	return nil
}

func (p *fakePipeline) IndexContent(_ context.Context, req model.IndexRequest) error {
	p.mu.Lock()
	p.indexed = append(p.indexed, req)
	p.mu.Unlock()
	return nil
}

func (p *fakePipeline) DeleteFile(ctx context.Context, file model.FileID) error {
	p.mu.Lock()
	if p.deleteErr != nil {
		err := p.deleteErr
		p.mu.Unlock()
		return err
	}
	p.deletes = append(p.deletes, file)
	store := p.store
	p.mu.Unlock()
	if store != nil {
		return store.DeleteFile(ctx, file)
	}
	return nil
}

func (p *fakePipeline) Status() model.PipelineStatus {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.status
}

func (p *fakePipeline) submitCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.submits)
}

func (p *fakePipeline) submitsFor(file model.FileID) []model.IndexRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []model.IndexRequest
	for _, r := range p.submits {
		if r.File == file {
			out = append(out, r)
		}
	}
	return out
}

func (p *fakePipeline) deleteCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.deletes)
}

func (p *fakePipeline) deletedIDs() []model.FileID {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]model.FileID(nil), p.deletes...)
}

func (p *fakePipeline) resetCounts() {
	p.mu.Lock()
	p.submits = nil
	p.deletes = nil
	p.mu.Unlock()
}

type fakeFactsPipeline struct {
	*fakePipeline
	factsFn func(req model.IndexRequest) (model.FileFacts, error)
}

func newFakeFactsPipeline() *fakeFactsPipeline {
	return &fakeFactsPipeline{fakePipeline: newFakePipeline()}
}

func (p *fakeFactsPipeline) FactsFor(_ context.Context, req model.IndexRequest) (model.FileFacts, error) {
	if p.factsFn != nil {
		return p.factsFn(req)
	}
	return defaultOverlayFacts(req), nil
}

func defaultOverlayFacts(req model.IndexRequest) model.FileFacts {
	facts := model.FileFacts{
		File:        req.File,
		Path:        req.Path,
		Lang:        req.Lang,
		ContentHash: hashContent(req.Content),
		FlagsHash:   req.FlagsHash,
	}
	local := model.Symbol{
		ID:            model.ComputeSymbolID(req.File, model.SymbolVariable, "overlay_local", "", model.Span{Start: 0, End: 4}, model.Span{Start: 0, End: 4}),
		File:          req.File,
		Name:          "overlay_local",
		QualifiedName: "overlay_local",
		Kind:          model.SymbolVariable,
		NS:            model.NameSpaceOrdinary,
		Span:          model.Span{Start: 0, End: 4},
		NameSpan:      model.Span{Start: 0, End: 4},
		Flags:         model.FlagLocal,
		Guard:         model.NoGuard,
	}
	facts.Symbols = []model.Symbol{local}
	return facts
}

type fakeStore struct {
	mu     sync.Mutex
	facts  map[model.FileID]model.FileFacts
	paths  map[string]model.FileID
	gen    uint64
	closed bool
	calls  storeCallCounts
	// downgradeTargets mirrors the sqlite store: include edges whose target
	// file is not present in the store are recorded as unresolved.
	downgradeTargets bool
	// unresolvedExtra lets tests simulate stale unresolved ids that no longer
	// have a files row (FileSummary/FileIncludes return ErrNotFound).
	unresolvedExtra []model.FileID
}

type storeCallCounts struct {
	FileFacts                int
	FileSummary              int
	FileSummaries            int
	FileIncludes             int
	ReplaceFile              int
	ReplaceFiles             int
	ReplaceIncludes          int
	UnresolvedIncludeFileIDs int
	ReplaceIncludesMany      int
	UpdateFileStat           int
	DeleteFile               int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		facts: make(map[model.FileID]model.FileFacts),
		paths: make(map[string]model.FileID),
	}
}

func cloneFacts(in model.FileFacts) model.FileFacts {
	out := in
	out.Symbols = append([]model.Symbol(nil), in.Symbols...)
	out.Scopes = append([]model.Scope(nil), in.Scopes...)
	out.Macros = append([]model.Macro(nil), in.Macros...)
	out.Includes = append([]model.IncludeEdge(nil), in.Includes...)
	out.Guards = append([]model.Guard(nil), in.Guards...)
	out.Caveats = append([]model.Caveat(nil), in.Caveats...)
	return out
}

func (s *fakeStore) ReplaceFile(_ context.Context, facts model.FileFacts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.ReplaceFile++
	if s.closed {
		return index.ErrClosed
	}
	if facts.File == 0 || facts.Path == "" {
		return model.ErrInvalid
	}
	s.storeFactsLocked(facts)
	s.gen++
	return nil
}

func (s *fakeStore) ReplaceFiles(_ context.Context, files []model.FileFacts) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.ReplaceFiles++
	if s.closed {
		return index.ErrClosed
	}
	for _, facts := range files {
		if facts.File == 0 || facts.Path == "" {
			return model.ErrInvalid
		}
	}
	if len(files) == 0 {
		return nil
	}
	for _, facts := range files {
		s.storeFactsLocked(facts)
	}
	s.gen++
	return nil
}

func (s *fakeStore) storeFactsLocked(facts model.FileFacts) {
	stored := cloneFacts(facts)
	kept := stored.Symbols[:0]
	for _, sym := range stored.Symbols {
		if sym.Flags.Has(model.FlagLocal) {
			continue
		}
		kept = append(kept, sym)
	}
	stored.Symbols = kept
	s.facts[facts.File] = stored
	s.paths[PathKey(facts.Path)] = facts.File
	if s.downgradeTargets {
		for i := range stored.Includes {
			edge := &stored.Includes[i]
			if edge.Resolved == 0 {
				continue
			}
			if _, ok := s.facts[edge.Resolved]; ok {
				continue
			}
			edge.Resolved = 0
			edge.Resolution = model.ResolutionUnresolved
		}
		s.facts[facts.File] = stored
	}
}

func (s *fakeStore) DeleteFile(_ context.Context, id model.FileID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.DeleteFile++
	if s.closed {
		return index.ErrClosed
	}
	if _, ok := s.facts[id]; !ok {
		return nil
	}
	delete(s.facts, id)
	for key, fid := range s.paths {
		if fid == id {
			delete(s.paths, key)
		}
	}
	for fid, f := range s.facts {
		changed := false
		for i := range f.Includes {
			if f.Includes[i].Resolved == id {
				f.Includes[i].Resolved = 0
				f.Includes[i].Resolution = model.ResolutionUnresolved
				changed = true
			}
		}
		if changed {
			s.facts[fid] = f
		}
	}
	s.gen++
	return nil
}

func (s *fakeStore) FileFacts(_ context.Context, id model.FileID) (model.FileFacts, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.FileFacts++
	if s.closed {
		return model.FileFacts{}, index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return model.FileFacts{}, index.ErrNotFound
	}
	return cloneFacts(f), nil
}

func (s *fakeStore) FileByPath(_ context.Context, path string) (model.FileID, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, false, index.ErrClosed
	}
	id, ok := s.paths[PathKey(path)]
	return id, ok, nil
}

func summaryOfFakeFacts(f model.FileFacts) index.FileSummary {
	return index.FileSummary{
		File:           f.File,
		Path:           f.Path,
		Lang:           f.Lang,
		Size:           f.Size,
		MtimeNS:        f.MtimeNS,
		ContentHash:    f.ContentHash,
		FlagsHash:      f.FlagsHash,
		ExtractVersion: f.ExtractVersion,
		GrammarHash:    f.GrammarHash,
		QueryHash:      f.QueryHash,
	}
}

func (s *fakeStore) FileSummaries(_ context.Context) ([]index.FileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.FileSummaries++
	if s.closed {
		return nil, index.ErrClosed
	}
	out := make([]index.FileSummary, 0, len(s.facts))
	for _, f := range s.facts {
		out = append(out, summaryOfFakeFacts(f))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Path != out[j].Path {
			return out[i].Path < out[j].Path
		}
		return out[i].File < out[j].File
	})
	return out, nil
}

func (s *fakeStore) FileSummary(_ context.Context, id model.FileID) (index.FileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.FileSummary++
	if s.closed {
		return index.FileSummary{}, index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return index.FileSummary{}, fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	return summaryOfFakeFacts(f), nil
}

func (s *fakeStore) AllFiles(_ context.Context) ([]model.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, index.ErrClosed
	}
	out := make([]model.FileID, 0, len(s.facts))
	for id := range s.facts {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func (s *fakeStore) SymbolsByName(_ context.Context, ns model.NameSpace, name string) ([]model.Symbol, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, index.ErrClosed
	}
	ids := make([]model.FileID, 0, len(s.facts))
	for id := range s.facts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return s.facts[ids[i]].Path < s.facts[ids[j]].Path })
	var out []model.Symbol
	for _, id := range ids {
		for _, sym := range s.facts[id].Symbols {
			if sym.NS == ns && sym.Name == name {
				out = append(out, sym)
			}
		}
	}
	return out, nil
}

func (s *fakeStore) OccurrencesByName(context.Context, model.NameSpace, string, int, index.OccurrenceCursor) (index.OccurrencePage, error) {
	return index.OccurrencePage{}, nil
}

func (s *fakeStore) SymbolsInScope(_ context.Context, scope model.ScopeID) ([]model.Symbol, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []model.Symbol
	for _, f := range s.facts {
		for _, sym := range f.Symbols {
			if sym.Scope == scope {
				out = append(out, sym)
			}
		}
	}
	return out, nil
}

func (s *fakeStore) SymbolByID(_ context.Context, id model.SymbolID) (model.Symbol, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return model.Symbol{}, false, index.ErrClosed
	}
	for _, f := range s.facts {
		for _, sym := range f.Symbols {
			if sym.ID == id {
				return sym, true, nil
			}
		}
	}
	return model.Symbol{}, false, nil
}

func (s *fakeStore) Includes(_ context.Context, id model.FileID) ([]model.IncludeEdge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return []model.IncludeEdge{}, nil
	}
	return append([]model.IncludeEdge(nil), f.Includes...), nil
}

func (s *fakeStore) FileIncludes(_ context.Context, id model.FileID) ([]model.IncludeEdge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.FileIncludes++
	if s.closed {
		return nil, index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return nil, fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	return append([]model.IncludeEdge(nil), f.Includes...), nil
}

func (s *fakeStore) ReplaceIncludes(_ context.Context, id model.FileID, includes []model.IncludeEdge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.ReplaceIncludes++
	if s.closed {
		return index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	kept := make([]model.IncludeEdge, len(includes))
	copy(kept, includes)
	for i := range kept {
		kept[i].File = id
		if kept[i].Resolved == 0 {
			continue
		}
		if _, exists := s.facts[kept[i].Resolved]; exists {
			continue
		}
		kept[i].Resolved = 0
		kept[i].Resolution = model.ResolutionUnresolved
	}
	f.Includes = kept
	s.facts[id] = f
	s.gen++
	return nil
}

func (s *fakeStore) UnresolvedIncludeFileIDs(_ context.Context) ([]model.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.UnresolvedIncludeFileIDs++
	if s.closed {
		return nil, index.ErrClosed
	}
	out := append([]model.FileID(nil), s.unresolvedExtra...)
	for id, f := range s.facts {
		for _, inc := range f.Includes {
			if inc.Resolved == 0 {
				out = append(out, id)
				break
			}
			if _, ok := s.facts[inc.Resolved]; !ok {
				out = append(out, id)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func (s *fakeStore) ReplaceIncludesMany(_ context.Context, updates []index.IncludeUpdate) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.ReplaceIncludesMany++
	if s.closed {
		return index.ErrClosed
	}
	changed := false
	for _, u := range updates {
		f, ok := s.facts[u.File]
		if !ok {
			continue
		}
		kept := make([]model.IncludeEdge, len(u.Includes))
		copy(kept, u.Includes)
		for i := range kept {
			kept[i].File = u.File
			if kept[i].Resolved == 0 {
				continue
			}
			if _, exists := s.facts[kept[i].Resolved]; exists {
				continue
			}
			kept[i].Resolved = 0
			kept[i].Resolution = model.ResolutionUnresolved
		}
		f.Includes = kept
		s.facts[u.File] = f
		changed = true
	}
	if changed {
		s.gen++
	}
	return nil
}

func (s *fakeStore) Includers(_ context.Context, id model.FileID) ([]model.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, index.ErrClosed
	}
	type pair struct {
		id   model.FileID
		path string
	}
	var pairs []pair
	for fid, f := range s.facts {
		for _, edge := range f.Includes {
			if edge.Resolved == id {
				pairs = append(pairs, pair{fid, f.Path})
				break
			}
		}
	}
	sort.Slice(pairs, func(i, j int) bool { return pairs[i].path < pairs[j].path })
	out := make([]model.FileID, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.id)
	}
	return out, nil
}

func (s *fakeStore) includesBy(_ context.Context, match func(model.IncludeEdge) bool) ([]model.IncludeEdge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, index.ErrClosed
	}
	ids := make([]model.FileID, 0, len(s.facts))
	for id := range s.facts {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return s.facts[ids[i]].Path < s.facts[ids[j]].Path })
	out := []model.IncludeEdge{}
	for _, id := range ids {
		for _, edge := range s.facts[id].Includes {
			if match(edge) {
				out = append(out, edge)
			}
		}
	}
	return out, nil
}

func (s *fakeStore) IncludesByTail(ctx context.Context, tailKey string) ([]model.IncludeEdge, error) {
	return s.includesBy(ctx, func(e model.IncludeEdge) bool { return e.TailKey == tailKey })
}

func (s *fakeStore) IncludesByRawNorm(ctx context.Context, rawNorm string) ([]model.IncludeEdge, error) {
	return s.includesBy(ctx, func(e model.IncludeEdge) bool { return e.RawNorm == rawNorm })
}

func (s *fakeStore) Generation(_ context.Context) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return 0, index.ErrClosed
	}
	return s.gen, nil
}

func (s *fakeStore) UpdateFileStat(_ context.Context, id model.FileID, size, mtimeNS int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls.UpdateFileStat++
	if s.closed {
		return index.ErrClosed
	}
	f, ok := s.facts[id]
	if !ok {
		return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	f.Size = size
	f.MtimeNS = mtimeNS
	s.facts[id] = f
	return nil
}

func (s *fakeStore) Status(_ context.Context) (index.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return index.Status{}, index.ErrClosed
	}
	return index.Status{Ready: true, IndexedFiles: len(s.facts), Generation: s.gen}, nil
}

func (s *fakeStore) Close() error {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	return nil
}

func (s *fakeStore) putFacts(t *testing.T, facts model.FileFacts) {
	t.Helper()
	if err := s.ReplaceFile(context.Background(), facts); err != nil {
		t.Fatalf("store.ReplaceFile: %v", err)
	}
}

func (s *fakeStore) generation() uint64 {
	g, _ := s.Generation(context.Background())
	return g
}

func (s *fakeStore) callCounts() storeCallCounts {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}

func (s *fakeStore) resetCalls() {
	s.mu.Lock()
	s.calls = storeCallCounts{}
	s.mu.Unlock()
}

var _ index.Store = (*fakeStore)(nil)
var _ Pipeline = (*fakePipeline)(nil)
var _ Watcher = (*fakeWatcher)(nil)
var _ Clock = (*fakeClock)(nil)
var _ OverlayFactsProvider = (*fakeFactsPipeline)(nil)

var errBoom = errors.New("boom")
