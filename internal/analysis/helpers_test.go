package analysis

import (
	"context"
	"testing"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

type testNameKey struct {
	ns   model.NameSpace
	name string
}

type testExprKey struct {
	file model.FileID
	off  uint32
}

type testInitKey struct {
	file model.FileID
	sym  model.SymbolID
}

type testBaseKey struct {
	file model.FileID
	rec  model.SymbolID
}

// testFacts is an in-memory Facts implementation with optional providers.
type testFacts struct {
	files      map[model.FileID]model.FileFacts
	overlays   map[model.FileID]model.FileFacts
	byName     map[testNameKey][]model.Symbol
	byID       map[model.SymbolID]model.Symbol
	includes   map[model.FileID][]model.IncludeEdge
	includers  map[model.FileID][]model.FileID
	pathToID   map[string]model.FileID
	allIDs     []model.FileID
	roots      []model.Root
	headerCtx  map[model.FileID]model.FileID
	generation uint64

	exprs  map[testExprKey]Expr
	occs   map[model.FileID][]Occurrence
	inits  map[testInitKey]Expr
	bases  map[testBaseKey][]model.SymbolID
	hasSyn bool

	// byOccName streams model.SymbolOccurrence rows per (ns, name), the
	// in-memory stand-in for the store's OccurrencesByName cursor paging.
	byOccName map[testOccNameKey][]model.SymbolOccurrence

	// contents is the current overlay text exposed through OverlayContent.
	contents map[model.FileID][]byte
	// occLookupHook, when set, runs on every OccurrencesByName page fetch;
	// tests use it to simulate a generation bump mid-stream.
	occLookupHook func()

	// includeFn supplies include completion candidates for C3 tests.
	includeFn func(context.Context, model.FileID, string, bool) []IncludeCompletion
}

type testOccNameKey struct {
	ns   model.NameSpace
	name string
}

func newTestFacts() *testFacts {
	return &testFacts{
		files:     make(map[model.FileID]model.FileFacts),
		overlays:  make(map[model.FileID]model.FileFacts),
		byName:    make(map[testNameKey][]model.Symbol),
		byID:      make(map[model.SymbolID]model.Symbol),
		includes:  make(map[model.FileID][]model.IncludeEdge),
		includers: make(map[model.FileID][]model.FileID),
		pathToID:  make(map[string]model.FileID),
		headerCtx: make(map[model.FileID]model.FileID),
		exprs:     make(map[testExprKey]Expr),
		occs:      make(map[model.FileID][]Occurrence),
		inits:     make(map[testInitKey]Expr),
		bases:     make(map[testBaseKey][]model.SymbolID),
		byOccName: make(map[testOccNameKey][]model.SymbolOccurrence),
		contents:  make(map[model.FileID][]byte),
	}
}

func (f *testFacts) addFile(ff model.FileFacts) *testFacts {
	f.files[ff.File] = ff
	f.allIDs = append(f.allIDs, ff.File)
	if ff.Path != "" {
		f.pathToID[ff.Path] = ff.File
	}
	for _, s := range ff.Symbols {
		f.byID[s.ID] = s
		key := testNameKey{ns: s.NS, name: s.Name}
		f.byName[key] = append(f.byName[key], s)
	}
	if len(ff.Includes) > 0 {
		f.includes[ff.File] = ff.Includes
		for _, edge := range ff.Includes {
			if edge.Resolved != 0 {
				f.includers[edge.Resolved] = append(f.includers[edge.Resolved], ff.File)
			}
		}
	}
	return f
}

func (f *testFacts) addExpr(file model.FileID, off uint32, e Expr) {
	f.exprs[testExprKey{file: file, off: off}] = e
	f.hasSyn = true
}

func (f *testFacts) addOcc(file model.FileID, occ Occurrence) {
	f.occs[file] = append(f.occs[file], occ)
	f.hasSyn = true
}

func (f *testFacts) addInit(file model.FileID, sym model.SymbolID, e Expr) {
	f.inits[testInitKey{file: file, sym: sym}] = e
}

// addContent records the current overlay text for a file.
func (f *testFacts) addContent(file model.FileID, src string) *testFacts {
	f.contents[file] = []byte(src)
	return f
}

func (f *testFacts) addBases(file model.FileID, rec model.SymbolID, bases ...model.SymbolID) {
	f.bases[testBaseKey{file: file, rec: rec}] = bases
}

// addModelOcc registers a persisted use-site occurrence for a file. It feeds
// both the per-file Occurrences provider and the by-name streaming lookup.
func (f *testFacts) addModelOcc(file model.FileID, occ model.SymbolOccurrence) {
	occ.File = file
	f.byOccName[testOccNameKey{ns: occ.NS, name: occ.Name}] = append(f.byOccName[testOccNameKey{ns: occ.NS, name: occ.Name}], occ)
}

func (f *testFacts) OccurrencesByName(_ context.Context, ns model.NameSpace, name string, pageSize int, after index.OccurrenceCursor) (index.OccurrencePage, error) {
	if f.occLookupHook != nil {
		f.occLookupHook()
	}
	rows := f.byOccName[testOccNameKey{ns: ns, name: name}]
	page := index.OccurrencePage{Items: make([]model.SymbolOccurrence, 0)}
	if pageSize <= 0 {
		pageSize = index.DefaultOccurrencePageSize
	}
	// Rows are appended in ascending span order per file; emulate the store's
	// (file_id, file_order) cursor by slicing from the first row after the
	// cursor position.
	start := 0
	if after.Valid {
		for i, occ := range rows {
			if occ.File > after.LastFileID {
				start = i
				goto found
			}
			if occ.File == after.LastFileID && int64(occ.Span.Start) > after.LastOrder {
				start = i
				goto found
			}
		}
		return page, nil
	}
found:
	end := start + pageSize
	if end > len(rows) {
		end = len(rows)
	}
	page.Items = append(page.Items, rows[start:end]...)
	if end < len(rows) {
		last := rows[end-1]
		page.Next = index.OccurrenceCursor{LastFileID: last.File, LastOrder: int64(last.Span.Start), Valid: true}
	}
	return page, nil
}

func (f *testFacts) File(id model.FileID) (model.FileFacts, bool) {
	v, ok := f.files[id]
	return v, ok
}

func (f *testFacts) Overlay(id model.FileID) (model.FileFacts, bool) {
	v, ok := f.overlays[id]
	return v, ok
}

// OverlayContent exposes the current overlay bytes, satisfying the optional
// analysis.ContentProvider capability used by completion.
func (f *testFacts) OverlayContent(id model.FileID) ([]byte, bool) {
	v, ok := f.contents[id]
	return v, ok
}

func (f *testFacts) SymbolsByName(ns model.NameSpace, name string) []model.Symbol {
	return f.byName[testNameKey{ns: ns, name: name}]
}

func (f *testFacts) SymbolByID(id model.SymbolID) (model.Symbol, bool) {
	v, ok := f.byID[id]
	return v, ok
}

func (f *testFacts) Includes(id model.FileID) []model.IncludeEdge {
	return f.includes[id]
}

func (f *testFacts) Includers(id model.FileID) []model.FileID {
	return f.includers[id]
}

func (f *testFacts) FileByPath(path string) (model.FileID, bool) {
	id, ok := f.pathToID[path]
	return id, ok
}

func (f *testFacts) AllFileIDs() []model.FileID {
	out := append([]model.FileID(nil), f.allIDs...)
	for id := range f.overlays {
		found := false
		for _, existing := range out {
			if existing == id {
				found = true
				break
			}
		}
		if !found {
			out = append(out, id)
		}
	}
	return out
}

func (f *testFacts) Roots() []model.Root {
	return f.roots
}

func (f *testFacts) HeaderContext(file model.FileID) (model.FileID, bool) {
	id, ok := f.headerCtx[file]
	return id, ok
}

func (f *testFacts) Generation() uint64 {
	return f.generation
}

func (f *testFacts) ExprAt(file model.FileID, offset uint32) (Expr, bool) {
	e, ok := f.exprs[testExprKey{file: file, off: offset}]
	return e, ok
}

func (f *testFacts) Occurrences(file model.FileID) []Occurrence {
	return f.occs[file]
}

func (f *testFacts) CompleteInclude(ctx context.Context, file model.FileID, spelling string, angled bool) []IncludeCompletion {
	if f.includeFn == nil {
		return nil
	}
	return f.includeFn(ctx, file, spelling, angled)
}

func (f *testFacts) Initializer(file model.FileID, sym model.SymbolID) (Expr, bool) {
	e, ok := f.inits[testInitKey{file: file, sym: sym}]
	return e, ok
}

func (f *testFacts) Bases(file model.FileID, rec model.SymbolID) []model.SymbolID {
	return f.bases[testBaseKey{file: file, rec: rec}]
}

// Type constructors.

func builtin(name string, q model.QualSet) model.Type {
	return model.Type{Kind: model.TBuiltin, Name: name, Quals: q}
}

func named(name string, target model.SymbolID, q model.QualSet) model.Type {
	return model.Type{Kind: model.TNamed, Name: name, Target: target, Quals: q}
}

func ptr(elem model.Type, q model.QualSet) model.Type {
	c := elem
	return model.Type{Kind: model.TPointer, Elem: &c, Quals: q}
}

func array(elem model.Type, q model.QualSet) model.Type {
	c := elem
	return model.Type{Kind: model.TArray, Elem: &c, Quals: q}
}

func ref(elem model.Type, q model.QualSet) model.Type {
	c := elem
	return model.Type{Kind: model.TReference, Elem: &c, Quals: q}
}

func funcType(ret model.Type, params ...model.Type) model.Type {
	c := ret
	return model.Type{Kind: model.TFunction, Ret: &c, Params: params}
}

func testUnknown(why model.UnknownWhy) model.Type {
	return model.UnknownType(why)
}

// Symbol helpers.

func symAt(id model.SymbolID, file model.FileID, name string, kind model.SymbolKind, ns model.NameSpace, start uint32, typ model.Type) model.Symbol {
	span := model.Span{Start: start, End: start + uint32(len(name))}
	return model.Symbol{
		ID:            id,
		File:          file,
		Name:          name,
		QualifiedName: name,
		Kind:          kind,
		NS:            ns,
		Span:          span,
		NameSpan:      span,
		Type:          typ,
		Flags:         model.FlagDefinition,
		Origin:        model.OriginIndexed,
		Guard:         model.NoGuard,
	}
}

func withSpan(s model.Symbol, start, end uint32) model.Symbol {
	s.Span = model.Span{Start: start, End: end}
	return s
}

func withNameSpan(s model.Symbol, start, end uint32) model.Symbol {
	s.NameSpan = model.Span{Start: start, End: end}
	return s
}

func withFlags(s model.Symbol, flags model.SymbolFlags) model.Symbol {
	s.Flags = flags
	return s
}

func withQualified(s model.Symbol, q string) model.Symbol {
	s.QualifiedName = q
	return s
}

func withScope(s model.Symbol, scope model.ScopeID) model.Symbol {
	s.Scope = scope
	return s
}

func withScopePath(s model.Symbol, path string) model.Symbol {
	s.ScopePath = path
	return s
}

func withGuard(s model.Symbol, g model.GuardID) model.Symbol {
	s.Guard = g
	return s
}

func withLinkage(s model.Symbol, l model.Linkage) model.Symbol {
	s.Linkage = l
	return s
}

func withOrigin(s model.Symbol, o model.SymbolOrigin) model.Symbol {
	s.Origin = o
	return s
}

func withSignature(s model.Symbol, sig string) model.Symbol {
	s.Signature = sig
	return s
}

func fileFacts(id model.FileID, path string, symbols ...model.Symbol) model.FileFacts {
	return model.FileFacts{File: id, Path: path, Lang: model.LangC, Symbols: symbols}
}

func newEngine(f *testFacts, roots ...model.Root) *Engine {
	return New(f, roots)
}

func mustAnswer(t *testing.T, e *Engine, q Query, kind queryKind) Answer {
	t.Helper()
	ctx := context.Background()
	switch kind {
	case queryDefinition:
		return e.Definition(ctx, q)
	case queryImplementation:
		return e.Implementation(ctx, q)
	case queryDeclaration:
		return e.Declaration(ctx, q)
	case queryTypeDefinition:
		return e.TypeDefinition(ctx, q)
	default:
		t.Fatalf("unknown query kind %d", kind)
		return Answer{}
	}
}

type locRef struct {
	file model.FileID
	span model.Span
}

func locRefs(ans Answer) []locRef {
	out := make([]locRef, 0, len(ans.Locations))
	for _, loc := range ans.Locations {
		out = append(out, locRef{file: loc.File, span: loc.NameSpan})
	}
	return out
}

func requireLocSpans(t *testing.T, ans Answer, want ...locRef) {
	t.Helper()
	got := locRefs(ans)
	if len(got) != len(want) {
		t.Fatalf("got %d locations %+v, want %d %+v", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("location %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

func newTestEnv(t *testing.T, f *testFacts, file model.FileID) *queryEnv {
	t.Helper()
	e := New(f, nil)
	env, ok := e.newEnv(file)
	if !ok {
		t.Fatalf("newEnv(%d) failed", file)
	}
	return env
}

func newTestResolver(t *testing.T, f *testFacts, file model.FileID) *typeResolver {
	t.Helper()
	return newTypeResolver(newTestEnv(t, f, file))
}

func ctxBG() context.Context { return context.Background() }

func contextWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
