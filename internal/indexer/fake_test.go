package indexer

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lwclangd/internal/extract"
	"lwclangd/internal/index"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) add(ev string) {
	l.mu.Lock()
	l.events = append(l.events, ev)
	l.mu.Unlock()
}

func (l *eventLog) snapshot() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]string, len(l.events))
	copy(out, l.events)
	return out
}

type fakeTreeOps struct {
	stopped  atomic.Bool
	releases atomic.Int64
}

func (o *fakeTreeOps) TreeRoot(*parse.Tree) parse.Node { return parse.Node{} }

func (o *fakeTreeOps) TreeStopped(*parse.Tree) (bool, parse.StopReason) {
	if o.stopped.Load() {
		return true, parse.StopTimeout
	}
	return false, parse.StopNone
}

func (o *fakeTreeOps) ReleaseTree(*parse.Tree) { o.releases.Add(1) }

func (o *fakeTreeOps) NodeKind(parse.Node) string                { return "" }
func (o *fakeTreeOps) NodeField(parse.Node) string               { return "" }
func (o *fakeTreeOps) NodeSpan(parse.Node) parse.Span            { return parse.Span{} }
func (o *fakeTreeOps) NodeIsNamed(parse.Node) bool               { return false }
func (o *fakeTreeOps) NodeIsError(parse.Node) bool               { return false }
func (o *fakeTreeOps) NodeIsMissing(parse.Node) bool             { return false }
func (o *fakeTreeOps) NodeHasError(parse.Node) bool              { return false }
func (o *fakeTreeOps) NodeChildCount(parse.Node) int             { return 0 }
func (o *fakeTreeOps) NodeNamedChildCount(parse.Node) int        { return 0 }
func (o *fakeTreeOps) NodeChild(parse.Node, int) parse.Node      { return parse.Node{} }
func (o *fakeTreeOps) NodeNamedChild(parse.Node, int) parse.Node { return parse.Node{} }
func (o *fakeTreeOps) NodeChildByField(parse.Node, string) parse.Node {
	return parse.Node{}
}
func (o *fakeTreeOps) NodeParent(parse.Node) parse.Node           { return parse.Node{} }
func (o *fakeTreeOps) NodeNextNamedSibling(parse.Node) parse.Node { return parse.Node{} }
func (o *fakeTreeOps) NodeText(parse.Node) string                 { return "" }
func (o *fakeTreeOps) NodeValid(parse.Node) bool                  { return false }

type fakeRuntime struct {
	mu         sync.Mutex
	parseCalls int
	parseFn    func(ctx context.Context, lang model.Lang, src []byte) (*parse.Tree, error)
	lastOps    *fakeTreeOps
	events     *eventLog
}

func (r *fakeRuntime) Parse(ctx context.Context, lang parse.Lang, src []byte) (*parse.Tree, error) {
	if r.events != nil {
		r.events.add("parse")
	}
	r.mu.Lock()
	r.parseCalls++
	fn := r.parseFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, lang, src)
	}
	ops := &fakeTreeOps{}
	r.mu.Lock()
	r.lastOps = ops
	r.mu.Unlock()
	return parse.NewTree(ops, nil, src, lang), nil
}

func (r *fakeRuntime) calls() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.parseCalls
}

func (r *fakeRuntime) releases() int64 {
	r.mu.Lock()
	ops := r.lastOps
	r.mu.Unlock()
	if ops == nil {
		return 0
	}
	return ops.releases.Load()
}

func (r *fakeRuntime) Reparse(context.Context, parse.Lang, []byte, *parse.Tree, []parse.Edit) (*parse.Tree, error) {
	return nil, parse.ErrInvalidArgument
}

func (r *fakeRuntime) Query(context.Context, parse.Lang, *parse.Tree, parse.QueryKind, parse.MatchFunc) error {
	return nil
}

func (r *fakeRuntime) Tags(context.Context, parse.Lang, *parse.Tree) ([]parse.Tag, error) {
	return nil, nil
}

func (r *fakeRuntime) ParseUTF16(context.Context, parse.Lang, []uint16) (*parse.Tree, error) {
	return nil, parse.ErrUnsupportedLang
}

func (r *fakeRuntime) ReparseUTF16(context.Context, parse.Lang, []uint16, *parse.Tree, []parse.UTF16Edit) (*parse.Tree, error) {
	return nil, parse.ErrUnsupportedLang
}

func (r *fakeRuntime) UTF16Range(*parse.Tree, parse.Span) (parse.UTF16Span, bool) {
	return parse.UTF16Span{}, false
}

func (r *fakeRuntime) ByteRange(*parse.Tree, parse.UTF16Span) (parse.Span, bool) {
	return parse.Span{}, false
}

func (r *fakeRuntime) ValidateQueryPatterns() []parse.QueryIssue { return nil }
func (r *fakeRuntime) Close() error                              { return nil }

type fakeExtractor struct {
	mu           sync.Mutex
	extractCalls int
	chooseCalls  int
	extractFn    func(ctx context.Context, tree *parse.Tree, meta extract.Meta) (model.FileFacts, error)
	chooseFn     func(ctx context.Context, src []byte, hint model.Lang) (model.Lang, *parse.Tree, error)
	versions     [3]string
	events       *eventLog
}

func (f *fakeExtractor) Extract(ctx context.Context, tree *parse.Tree, meta extract.Meta) (model.FileFacts, error) {
	if f.events != nil {
		f.events.add("extract")
	}
	f.mu.Lock()
	f.extractCalls++
	fn := f.extractFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, tree, meta)
	}
	return factsFromMeta(meta), nil
}

func (f *fakeExtractor) ChooseLang(ctx context.Context, src []byte, hint model.Lang) (model.Lang, *parse.Tree, error) {
	if f.events != nil {
		f.events.add("choose")
	}
	f.mu.Lock()
	f.chooseCalls++
	fn := f.chooseFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, src, hint)
	}
	return hint, nil, nil
}

func (f *fakeExtractor) VersionHashes() (string, string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.versions[0], f.versions[1], f.versions[2]
}

func (f *fakeExtractor) calls() (extract, choose int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.extractCalls, f.chooseCalls
}

func (f *fakeExtractor) setVersions(e, g, q string) {
	f.mu.Lock()
	f.versions = [3]string{e, g, q}
	f.mu.Unlock()
}

func factsFromMeta(meta extract.Meta) model.FileFacts {
	return model.FileFacts{
		File:           meta.File,
		Path:           meta.Path,
		Lang:           meta.Lang,
		ContentHash:    meta.ContentHash,
		FlagsHash:      meta.FlagsHash,
		ExtractVersion: meta.ExtractVersion,
		GrammarHash:    meta.GrammarHash,
		QueryHash:      meta.QueryHash,
	}
}

type fakeStore struct {
	mu                  sync.Mutex
	files               map[model.FileID]model.FileFacts
	generation          uint64
	replaceCalls        int
	replaceFileCalls    int
	replaceFilesCalls   int
	replaceFilesBatches []int
	fileFactsCalls      int
	deleteCalls         []model.FileID
	replaceErr          error
	replaceFilesErr     error
	replaceFileFail     map[model.FileID]error
	replaceFilesHook    func(ctx context.Context, files []model.FileFacts)
	deleteErr           error
	fileFactsErr        error
	replaceFn           func(ctx context.Context, facts model.FileFacts) error
	fileFactsFn         func(ctx context.Context, id model.FileID) (model.FileFacts, error)
	events              *eventLog
}

func newFakeStore(events *eventLog) *fakeStore {
	return &fakeStore{files: make(map[model.FileID]model.FileFacts), events: events}
}

func (s *fakeStore) ReplaceFile(ctx context.Context, facts model.FileFacts) error {
	if s.events != nil {
		s.events.add("store")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.replaceFileCalls++
	replaceFn := s.replaceFn
	failErr := s.replaceFileFail[facts.File]
	s.mu.Unlock()
	if failErr != nil {
		return failErr
	}
	if replaceFn != nil {
		if err := replaceFn(ctx, facts); err != nil {
			return err
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replaceErr != nil {
		return s.replaceErr
	}
	s.replaceCalls++
	s.files[facts.File] = cloneFacts(facts)
	s.generation++
	return nil
}

func (s *fakeStore) ReplaceFiles(ctx context.Context, files []model.FileFacts) error {
	if len(files) == 0 {
		return nil
	}
	if s.events != nil {
		s.events.add("store")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	s.replaceFilesCalls++
	s.replaceFilesBatches = append(s.replaceFilesBatches, len(files))
	hook := s.replaceFilesHook
	replaceFn := s.replaceFn
	s.mu.Unlock()
	if hook != nil {
		hook(ctx, files)
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	if replaceFn != nil {
		for _, facts := range files {
			if err := replaceFn(ctx, facts); err != nil {
				return err
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.replaceFilesErr != nil {
		return s.replaceFilesErr
	}
	if s.replaceErr != nil {
		return s.replaceErr
	}
	for _, facts := range files {
		s.replaceCalls++
		s.files[facts.File] = cloneFacts(facts)
	}
	s.generation++
	return nil
}

func (s *fakeStore) DeleteFile(_ context.Context, id model.FileID) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.deleteErr != nil {
		return s.deleteErr
	}
	s.deleteCalls = append(s.deleteCalls, id)
	if _, ok := s.files[id]; ok {
		delete(s.files, id)
		s.generation++
	}
	return nil
}

func (s *fakeStore) FileFacts(ctx context.Context, id model.FileID) (model.FileFacts, error) {
	if s.fileFactsFn != nil {
		return s.fileFactsFn(ctx, id)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.fileFactsErr != nil {
		return model.FileFacts{}, s.fileFactsErr
	}
	s.fileFactsCalls++
	facts, ok := s.files[id]
	if !ok {
		return model.FileFacts{}, fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	return cloneFacts(facts), nil
}

func (s *fakeStore) FileByPath(context.Context, string) (model.FileID, bool, error) {
	return 0, false, nil
}

func summaryOfFacts(f model.FileFacts) index.FileSummary {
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

func (s *fakeStore) FileSummaries(context.Context) ([]index.FileSummary, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]index.FileSummary, 0, len(s.files))
	for _, f := range s.files {
		out = append(out, summaryOfFacts(f))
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
	f, ok := s.files[id]
	if !ok {
		return index.FileSummary{}, fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	return summaryOfFacts(f), nil
}

func (s *fakeStore) AllFiles(context.Context) ([]model.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.FileID, 0, len(s.files))
	for id := range s.files {
		out = append(out, id)
	}
	return out, nil
}

func (s *fakeStore) SymbolsByName(context.Context, model.NameSpace, string) ([]model.Symbol, error) {
	return nil, nil
}

func (s *fakeStore) OccurrencesByName(context.Context, model.NameSpace, string, int, index.OccurrenceCursor) (index.OccurrencePage, error) {
	return index.OccurrencePage{}, nil
}

func (s *fakeStore) SymbolsInScope(context.Context, model.ScopeID) ([]model.Symbol, error) {
	return nil, nil
}

func (s *fakeStore) SymbolByID(context.Context, model.SymbolID) (model.Symbol, bool, error) {
	return model.Symbol{}, false, nil
}

func (s *fakeStore) Includes(context.Context, model.FileID) ([]model.IncludeEdge, error) {
	return nil, nil
}

func (s *fakeStore) FileIncludes(_ context.Context, id model.FileID) ([]model.IncludeEdge, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[id]
	if !ok {
		return nil, fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	return append([]model.IncludeEdge(nil), f.Includes...), nil
}

func (s *fakeStore) ReplaceIncludes(_ context.Context, id model.FileID, includes []model.IncludeEdge) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[id]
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
		if _, exists := s.files[kept[i].Resolved]; exists {
			continue
		}
		kept[i].Resolved = 0
		kept[i].Resolution = model.ResolutionUnresolved
	}
	f.Includes = kept
	s.files[id] = f
	s.generation++
	return nil
}

func (s *fakeStore) UnresolvedIncludeFileIDs(context.Context) ([]model.FileID, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]model.FileID, 0)
	for id, f := range s.files {
		for _, inc := range f.Includes {
			if inc.Resolved == 0 {
				out = append(out, id)
				break
			}
			if _, ok := s.files[inc.Resolved]; !ok {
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
	changed := false
	for _, u := range updates {
		f, ok := s.files[u.File]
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
			if _, exists := s.files[kept[i].Resolved]; exists {
				continue
			}
			kept[i].Resolved = 0
			kept[i].Resolution = model.ResolutionUnresolved
		}
		f.Includes = kept
		s.files[u.File] = f
		changed = true
	}
	if changed {
		s.generation++
	}
	return nil
}

func (s *fakeStore) Includers(context.Context, model.FileID) ([]model.FileID, error) {
	return nil, nil
}

func (s *fakeStore) IncludesByTail(context.Context, string) ([]model.IncludeEdge, error) {
	return nil, nil
}

func (s *fakeStore) IncludesByRawNorm(context.Context, string) ([]model.IncludeEdge, error) {
	return nil, nil
}

func (s *fakeStore) Generation(context.Context) (uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.generation, nil
}

func (s *fakeStore) UpdateFileStat(_ context.Context, id model.FileID, size, mtimeNS int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[id]
	if !ok {
		return fmt.Errorf("%w: file %d", index.ErrNotFound, id)
	}
	f.Size = size
	f.MtimeNS = mtimeNS
	s.files[id] = f
	return nil
}

func (s *fakeStore) Status(context.Context) (index.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return index.Status{Ready: true, IndexedFiles: len(s.files), Generation: s.generation}, nil
}

func (s *fakeStore) Close() error { return nil }

func (s *fakeStore) facts(id model.FileID) (model.FileFacts, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.files[id]
	return cloneFacts(f), ok
}

func (s *fakeStore) replaces() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceCalls
}

func (s *fakeStore) replaceFileCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceFileCalls
}

func (s *fakeStore) replaceFilesCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.replaceFilesCalls
}

func (s *fakeStore) batchSizes() []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, len(s.replaceFilesBatches))
	copy(out, s.replaceFilesBatches)
	return out
}

func cloneFacts(f model.FileFacts) model.FileFacts {
	f.Symbols = append([]model.Symbol(nil), f.Symbols...)
	f.Scopes = append([]model.Scope(nil), f.Scopes...)
	f.Macros = append([]model.Macro(nil), f.Macros...)
	f.Includes = append([]model.IncludeEdge(nil), f.Includes...)
	f.Guards = append([]model.Guard(nil), f.Guards...)
	f.Caveats = append([]model.Caveat(nil), f.Caveats...)
	return f
}

type fakeResolver struct {
	mu    sync.Mutex
	calls int
	fn    func(ctx context.Context, facts *model.FileFacts) error
}

func (r *fakeResolver) ResolveIncludes(ctx context.Context, facts *model.FileFacts) error {
	r.mu.Lock()
	r.calls++
	fn := r.fn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, facts)
	}
	return nil
}

func (r *fakeResolver) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func newTestIndexer(t *testing.T, opts ...Option) (*Indexer, *fakeRuntime, *fakeExtractor, *fakeStore, *eventLog) {
	t.Helper()
	events := &eventLog{}
	rt := &fakeRuntime{events: events}
	ex := &fakeExtractor{events: events}
	st := newFakeStore(events)
	ix := newIndexer(rt, ex, st, opts...)
	t.Cleanup(ix.Shutdown)
	return ix, rt, ex, st, events
}

func testReq(id model.FileID, path, content string) model.IndexRequest {
	return model.IndexRequest{File: id, Path: path, Content: []byte(content), Lang: model.LangC}
}

type progressWatch struct {
	mu       sync.Mutex
	statuses []model.PipelineStatus
	notify   chan struct{}
}

func newProgressWatch() *progressWatch {
	return &progressWatch{notify: make(chan struct{}, 1)}
}

func (w *progressWatch) callback(st model.PipelineStatus) {
	w.mu.Lock()
	w.statuses = append(w.statuses, st)
	w.mu.Unlock()
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func (w *progressWatch) snapshot() []model.PipelineStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]model.PipelineStatus, len(w.statuses))
	copy(out, w.statuses)
	return out
}

func (w *progressWatch) wait(t *testing.T, ix *Indexer, cond func(model.PipelineStatus) bool) model.PipelineStatus {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		st := ix.Status()
		if cond(st) {
			return st
		}
		select {
		case <-w.notify:
		case <-timer.C:
			t.Fatalf("timeout waiting for status; last=%+v", st)
			return st
		}
	}
}

func waitChan(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatalf("timeout waiting for %s", what)
	}
}
