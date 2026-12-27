package storetest

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"testing"

	"github.com/google/go-cmp/cmp"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

type refModel struct {
	files map[model.FileID]model.FileFacts
	gen   uint64
}

func newRefModel() *refModel {
	return &refModel{files: make(map[model.FileID]model.FileFacts)}
}

func (m *refModel) replace(facts model.FileFacts) {
	m.files[facts.File] = normalizeFacts(facts)
	m.gen++
}

func (m *refModel) delete(id model.FileID) bool {
	if _, ok := m.files[id]; !ok {
		return false
	}
	delete(m.files, id)
	for fid, facts := range m.files {
		changed := false
		for i := range facts.Includes {
			if facts.Includes[i].Resolved == id {
				facts.Includes[i].Resolved = 0
				facts.Includes[i].Resolution = model.ResolutionUnresolved
				changed = true
			}
		}
		if changed {
			m.files[fid] = facts
		}
	}
	m.gen++
	return true
}

func (m *refModel) sortedFacts() []model.FileFacts {
	out := make([]model.FileFacts, 0, len(m.files))
	for _, facts := range m.files {
		out = append(out, facts)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func (m *refModel) existingIDs() []model.FileID {
	out := make([]model.FileID, 0, len(m.files))
	for id := range m.files {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (m *refModel) allFiles() []model.FileID {
	out := make([]model.FileID, 0, len(m.files))
	for _, facts := range m.sortedFacts() {
		out = append(out, facts.File)
	}
	return out
}

func (m *refModel) fileFacts(id model.FileID) (model.FileFacts, bool) {
	facts, ok := m.files[id]
	return facts, ok
}

func (m *refModel) symbolsByName(ns model.NameSpace, name string) []model.Symbol {
	out := make([]model.Symbol, 0)
	for _, facts := range m.sortedFacts() {
		for _, sym := range facts.Symbols {
			if sym.NS == ns && sym.Name == name {
				out = append(out, sym)
			}
		}
	}
	return out
}

func (m *refModel) symbolsInScope(scope model.ScopeID) []model.Symbol {
	out := make([]model.Symbol, 0)
	for _, facts := range m.sortedFacts() {
		for _, sym := range facts.Symbols {
			if sym.Scope == scope {
				out = append(out, sym)
			}
		}
	}
	return out
}

func (m *refModel) symbolByID(id model.SymbolID) (model.Symbol, bool) {
	for _, facts := range m.sortedFacts() {
		for _, sym := range facts.Symbols {
			if sym.ID == id {
				return sym, true
			}
		}
	}
	return model.Symbol{}, false
}

func (m *refModel) includes(id model.FileID) []model.IncludeEdge {
	facts, ok := m.files[id]
	if !ok {
		return make([]model.IncludeEdge, 0)
	}
	out := make([]model.IncludeEdge, len(facts.Includes))
	copy(out, facts.Includes)
	return out
}

func (m *refModel) includers(id model.FileID) []model.FileID {
	out := make([]model.FileID, 0)
	for _, facts := range m.sortedFacts() {
		for _, edge := range facts.Includes {
			if edge.Resolved == id {
				out = append(out, facts.File)
				break
			}
		}
	}
	return out
}

func (m *refModel) includesByTail(tail string) []model.IncludeEdge {
	out := make([]model.IncludeEdge, 0)
	for _, facts := range m.sortedFacts() {
		for _, edge := range facts.Includes {
			if edge.TailKey == tail {
				out = append(out, edge)
			}
		}
	}
	return out
}

func (m *refModel) includesByRawNorm(rawNorm string) []model.IncludeEdge {
	out := make([]model.IncludeEdge, 0)
	for _, facts := range m.sortedFacts() {
		for _, edge := range facts.Includes {
			if edge.RawNorm == rawNorm {
				out = append(out, edge)
			}
		}
	}
	return out
}

func (m *refModel) symbolCount() int64 {
	var n int64
	for _, facts := range m.files {
		n += int64(len(facts.Symbols))
	}
	return n
}

// occurrencesByName aggregates every persisted occurrence matching (ns, name)
// across files. sortedFacts orders files by path and occurrences keep their
// file order, matching the store's (file_id, file_order) stream shape.
func (m *refModel) occurrencesByName(ns model.NameSpace, name string) []model.SymbolOccurrence {
	out := make([]model.SymbolOccurrence, 0)
	for _, facts := range m.sortedFacts() {
		for _, occ := range facts.Occurrences {
			if occ.NS == ns && occ.Name == name {
				occ.File = facts.File
				out = append(out, occ)
			}
		}
	}
	return out
}

type detRNG struct {
	state uint64
}

func newDetRNG(seed uint64) *detRNG {
	return &detRNG{state: seed + 0x9e3779b97f4a7c15}
}

func (r *detRNG) next() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

func (r *detRNG) intn(n int) int {
	if n <= 0 {
		return 0
	}
	return int(r.next() % uint64(n))
}

func (r *detRNG) bool() bool { return r.next()&1 != 0 }

func randomType(r *detRNG, depth int) model.Type {
	namePool := []string{"", "int", "char", "Foo", "unsigned long"}
	t := model.Type{
		Kind:       model.TypeKind(r.intn(int(model.TReference) + 1)),
		Name:       namePool[r.intn(len(namePool))],
		Quals:      model.QualSet(r.intn(16)),
		Variadic:   r.bool(),
		Target:     0,
		UnknownWhy: model.UnknownNone,
	}
	if r.bool() {
		t.Target = model.SymbolID(r.next())
	}
	if t.Kind == model.TUnknown {
		t.UnknownWhy = model.UnknownWhy(r.intn(int(model.UnknownUnsupported) + 1))
	}
	if depth >= 3 {
		return t
	}
	if r.bool() {
		elem := randomType(r, depth+1)
		t.Elem = &elem
	}
	if depth < 2 && r.bool() {
		ret := randomType(r, depth+1)
		t.Ret = &ret
	}
	if r.intn(3) == 0 {
		n := r.intn(3)
		t.Params = make([]model.Type, n)
		for i := range t.Params {
			t.Params[i] = randomType(r, depth+1)
		}
	}
	return t
}

func randomFacts(r *detRNG, path string, existing []model.FileID) model.FileFacts {
	facts := newFacts(path)
	facts.Lang = model.Lang(1 + r.intn(2))
	for i := range facts.ContentHash {
		facts.ContentHash[i] = byte(r.next())
		facts.FlagsHash[i] = byte(r.next())
	}
	facts.ParseErrors = r.intn(3)
	facts.ParseStopped = r.bool()
	caveatPool := []model.Caveat{
		model.CaveatGuardUnknown, model.CaveatGuardInactive, model.CaveatHeadersOnly,
		model.CaveatParseError, model.CaveatParseStopped, model.CaveatAssumed,
	}
	for i := 0; i < r.intn(3); i++ {
		facts.Caveats = append(facts.Caveats, caveatPool[r.intn(len(caveatPool))])
	}

	fileScope := makeFileScope(facts.File)
	facts.Scopes = append(facts.Scopes, fileScope)
	scopeChoices := []model.ScopeID{fileScope.ID}
	if r.bool() {
		classScope := makeScope(facts.File, fileScope.ID, model.ScopeClass, "Cls", 10, 400)
		facts.Scopes = append(facts.Scopes, classScope)
		scopeChoices = append(scopeChoices, classScope.ID)
	}
	if r.bool() {
		nsScope := makeScope(facts.File, fileScope.ID, model.ScopeNamespace, "ns", 20, 300)
		facts.Scopes = append(facts.Scopes, nsScope)
		scopeChoices = append(scopeChoices, nsScope.ID)
	}
	if r.bool() {
		localScope := makeScope(facts.File, fileScope.ID, model.ScopeFunction, "local", 30, 100)
		facts.Scopes = append(facts.Scopes, localScope)
		scopeChoices = append(scopeChoices, localScope.ID)
	}
	if r.bool() {
		blockScope := makeScope(facts.File, fileScope.ID, model.ScopeBlock, "block", 40, 90)
		facts.Scopes = append(facts.Scopes, blockScope)
		scopeChoices = append(scopeChoices, blockScope.ID)
	}

	guardCount := r.intn(3)
	for i := 0; i < guardCount; i++ {
		parent := model.GuardID(0)
		if i == 0 {
			parent = model.NoGuard
		}
		facts.Guards = append(facts.Guards, model.Guard{
			Parent:   parent,
			Kind:     model.GuardKind(r.intn(int(model.GuardIncludeGuard) + 1)),
			CondText: "G" + strconv.Itoa(r.intn(4)),
			Branch:   uint8(r.intn(3)),
			Span:     model.Span{Start: uint32(9000 + i*20), End: uint32(9010 + i*20)},
			Region:   model.Span{Start: uint32(9000 + i*20), End: uint32(9500 + i*20)},
			State:    model.GuardState(r.intn(3)),
			Assumed:  r.bool(),
		})
	}

	symbolNames := []string{"Foo", "foo", "Bar", "Ä", "ä", "long_name"}
	namespaces := []model.NameSpace{
		model.NameSpaceOrdinary, model.NameSpaceOrdinary, model.NameSpaceOrdinary,
		model.NameSpaceTag, model.NameSpaceMember,
	}
	kinds := []model.SymbolKind{
		model.SymbolFunction, model.SymbolVariable, model.SymbolStruct,
		model.SymbolTypedef, model.SymbolField, model.SymbolClass,
	}
	symbolCount := r.intn(4)
	for i := 0; i < symbolCount; i++ {
		kind := kinds[r.intn(len(kinds))]
		ns := namespaces[r.intn(len(namespaces))]
		name := symbolNames[r.intn(len(symbolNames))]
		qualified := name + "::" + strconv.Itoa(i) + "::" + strconv.Itoa(int(ns))
		signature := ""
		if kind == model.SymbolFunction {
			signature = "(" + strconv.Itoa(r.intn(4)) + ")"
		}
		start := uint32(100 + i*37)
		span := model.Span{Start: start, End: start + 20}
		sym := model.Symbol{
			ID:            model.ComputeSymbolID(facts.File, kind, qualified, signature, span, span),
			File:          facts.File,
			Name:          name,
			QualifiedName: qualified,
			Kind:          kind,
			NS:            ns,
			Scope:         scopeChoices[r.intn(len(scopeChoices))],
			ScopePath:     "sp" + strconv.Itoa(r.intn(3)),
			Span:          span,
			NameSpan:      model.Span{Start: start, End: start + 8},
			Signature:     signature,
			Doc:           "doc" + strconv.Itoa(r.intn(5)),
			Type:          randomType(r, 0),
			Target:        0,
			USR:           "u" + strconv.Itoa(r.intn(1000)),
			Flags:         model.FlagDefinition | model.SymbolFlags(r.intn(8)),
			Linkage:       model.Linkage(r.intn(3)),
			Origin:        model.SymbolOrigin(1 + r.intn(3)),
			Guard:         model.NoGuard,
		}
		if r.bool() {
			sym.Target = model.SymbolID(r.next())
		}
		if len(facts.Guards) > 0 && r.bool() {
			sym.Guard = model.GuardID(r.intn(len(facts.Guards)))
		}
		facts.Symbols = append(facts.Symbols, sym)
	}

	macroCount := r.intn(3)
	for i := 0; i < macroCount; i++ {
		m := model.Macro{
			File:     facts.File,
			Name:     "M" + strconv.Itoa(r.intn(4)),
			Body:     "body" + strconv.Itoa(r.intn(5)),
			BodySpan: model.Span{Start: uint32(300 + i*30), End: uint32(310 + i*30)},
			Variadic: r.bool(),
			Class:    model.MacroClass(r.intn(int(model.MacroConstant) + 1)),
			Guard:    model.NoGuard,
			Span:     model.Span{Start: uint32(300 + i*30), End: uint32(320 + i*30)},
			Alias:    "alias" + strconv.Itoa(r.intn(3)),
		}
		if r.bool() {
			m.Params = []string{"a", "b"}
		}
		if r.bool() {
			m.Mods = []string{"const"}
		}
		if len(facts.Guards) > 0 && r.bool() {
			m.Guard = model.GuardID(r.intn(len(facts.Guards)))
		}
		if r.bool() {
			v := int64(r.intn(1000)) - 500
			m.Value = &v
		}
		facts.Macros = append(facts.Macros, m)
	}

	rawPool := []string{"a.h", "dir/b.h", "target.h", "x/y/c.h"}
	tailPool := []string{"a.h", "b.h", "target.h", "c.h"}
	resolutions := []model.Resolution{
		model.ResolutionExact, model.ResolutionIncludeRoot, model.ResolutionTailMatch, model.ResolutionCaseInsensitive,
	}
	unresolved := []model.Resolution{model.ResolutionUnresolved, model.ResolutionMacroUnresolved}
	includeCount := r.intn(4)
	for i := 0; i < includeCount; i++ {
		idx := r.intn(len(rawPool))
		rawNorm := rawPool[idx]
		tail := tailPool[idx]
		angled := r.bool()
		raw := rawNorm
		if angled {
			raw = "<" + rawNorm + ">"
		} else {
			raw = `"` + rawNorm + `"`
		}
		resolved := model.FileID(0)
		resolution := unresolved[r.intn(len(unresolved))]
		if len(existing) > 0 && r.intn(3) == 0 {
			resolved = existing[r.intn(len(existing))]
			resolution = resolutions[r.intn(len(resolutions))]
		}
		line := uint32((i*7+r.intn(3))*5 + 1)
		edge := model.IncludeEdge{
			File:       facts.File,
			Line:       line,
			Raw:        raw,
			RawNorm:    rawNorm,
			TailKey:    tail,
			Angled:     angled,
			Form:       model.IncludeQuoted,
			Resolved:   resolved,
			Resolution: resolution,
			Guard:      model.NoGuard,
			IsNext:     r.bool(),
		}
		if angled {
			edge.Form = model.IncludeAngled
		}
		if len(facts.Guards) > 0 && r.bool() {
			edge.Guard = model.GuardID(r.intn(len(facts.Guards)))
		}
		facts.Includes = append(facts.Includes, edge)
	}
	return facts
}

func testRandomSequenceModel(t *testing.T, opts Options) {
	seeds := 3
	iterations := 50
	deep := Deep(t)
	if deep {
		seeds = 12
		iterations = 100
	}
	t.Logf("storetest random model: LWCLANGD_TEST_DEEP=%v seeds=%d iterations=%d", deep, seeds, iterations)
	paths := []string{"a.c", "b.h", "c.cpp", "d.c"}
	ids := make([]model.FileID, len(paths))
	for i, path := range paths {
		ids[i] = model.ComputeFileID(path)
	}
	checkNames := []string{"Foo", "foo", "Bar", "Ä", "ä"}
	checkNS := []model.NameSpace{model.NameSpaceOrdinary, model.NameSpaceTag, model.NameSpaceMember}
	checkTails := []string{"a.h", "b.h", "target.h", "c.h"}
	checkRawNorms := []string{"a.h", "dir/b.h", "target.h", "x/y/c.h"}

	for seed := 0; seed < seeds; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed_%d", seed+1), func(t *testing.T) {
			store := openNew(t, opts)
			ref := newRefModel()
			rng := newDetRNG(uint64(seed+1) * 0x2545f4914f6cdd1d)
			for step := 0; step < iterations; step++ {
				op := rng.intn(100)
				switch {
				case op < 45:
					idx := rng.intn(len(paths))
					facts := randomFacts(rng, paths[idx], ref.existingIDs())
					mustReplace(t, store, facts)
					ref.replace(facts)
				case op < 60:
					idx := rng.intn(len(paths))
					mustDelete(t, store, ids[idx])
					ref.delete(ids[idx])
				case op < 68:
					if opts.Reopen != nil {
						if err := store.Close(); err != nil {
							t.Fatalf("step %d Close: %v", step, err)
						}
						store = reopenStore(t, opts, store)
						break
					}
					fallthrough
				case op < 76:
					idx := rng.intn(len(paths))
					canceled, cancel := context.WithCancel(context.Background())
					cancel()
					if rng.bool() {
						facts := randomFacts(rng, paths[idx], ref.existingIDs())
						if err := store.ReplaceFile(canceled, facts); !errors.Is(err, context.Canceled) {
							t.Fatalf("step %d canceled ReplaceFile err = %v, want context.Canceled", step, err)
						}
					} else {
						if err := store.DeleteFile(canceled, ids[idx]); !errors.Is(err, context.Canceled) {
							t.Fatalf("step %d canceled DeleteFile err = %v, want context.Canceled", step, err)
						}
					}
				}
				checkAgainstModel(t, step, store, ref, paths, ids, checkNS, checkNames, checkTails, checkRawNorms)
			}
		})
	}
}

func checkAgainstModel(
	t *testing.T,
	step int,
	store index.Store,
	ref *refModel,
	paths []string,
	ids []model.FileID,
	checkNS []model.NameSpace,
	checkNames []string,
	checkTails []string,
	checkRawNorms []string,
) {
	t.Helper()
	ctx := context.Background()
	gen, err := store.Generation(ctx)
	if err != nil || gen != ref.gen {
		t.Fatalf("step %d Generation = (%d,%v), want %d", step, gen, err, ref.gen)
	}
	st, err := store.Status(ctx)
	if err != nil {
		t.Fatalf("step %d Status: %v", step, err)
	}
	if !st.Ready || st.Loading || st.IndexedFiles != len(ref.files) || st.Symbols != ref.symbolCount() || st.Generation != ref.gen {
		t.Fatalf("step %d Status = %+v, want files=%d symbols=%d gen=%d", step, st, len(ref.files), ref.symbolCount(), ref.gen)
	}
	all, err := store.AllFiles(ctx)
	if err != nil || !reflect.DeepEqual(all, ref.allFiles()) {
		t.Fatalf("step %d AllFiles = (%v,%v), want %v", step, all, err, ref.allFiles())
	}
	for i, path := range paths {
		fid := ids[i]
		want, exists := ref.fileFacts(fid)
		got, err := store.FileFacts(ctx, fid)
		if !exists {
			if !errors.Is(err, index.ErrNotFound) {
				t.Fatalf("step %d FileFacts(%s) err = %v, want ErrNotFound", step, path, err)
			}
		} else {
			if err != nil {
				t.Fatalf("step %d FileFacts(%s): %v", step, path, err)
			}
			requireEqualFactsAt(t, step, got, want)
		}
		gotID, ok, err := store.FileByPath(ctx, path)
		if err != nil {
			t.Fatalf("step %d FileByPath(%s): %v", step, path, err)
		}
		if ok != exists || (exists && gotID != fid) {
			t.Fatalf("step %d FileByPath(%s) = (%d,%v,%v), want (%d,%v)", step, path, gotID, ok, err, fid, exists)
		}
	}

	scopeSet := make(map[model.ScopeID]bool)
	symbolIDs := make([]model.SymbolID, 0)
	for _, facts := range ref.sortedFacts() {
		for _, sc := range facts.Scopes {
			scopeSet[sc.ID] = true
		}
		for _, sym := range facts.Symbols {
			scopeSet[sym.Scope] = true
			symbolIDs = append(symbolIDs, sym.ID)
		}
	}
	scopes := make([]model.ScopeID, 0, len(scopeSet))
	for id := range scopeSet {
		scopes = append(scopes, id)
	}
	sort.Slice(scopes, func(i, j int) bool { return scopes[i] < scopes[j] })
	for _, scope := range scopes {
		got, err := store.SymbolsInScope(ctx, scope)
		want := ref.symbolsInScope(scope)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("step %d SymbolsInScope(%d) = (%#v,%v), want %#v", step, scope, got, err, want)
		}
	}
	for _, ns := range checkNS {
		for _, name := range checkNames {
			got, err := store.SymbolsByName(ctx, ns, name)
			want := ref.symbolsByName(ns, name)
			if err != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("step %d SymbolsByName(%v,%q) = (%#v,%v), want %#v", step, ns, name, got, err, want)
			}
		}
	}
	for _, id := range symbolIDs {
		got, ok, err := store.SymbolByID(ctx, id)
		want, wantOK := ref.symbolByID(id)
		if err != nil || ok != wantOK || (wantOK && !reflect.DeepEqual(got, want)) {
			t.Fatalf("step %d SymbolByID(%d) = (%#v,%v,%v), want (%#v,%v)", step, id, got, ok, err, want, wantOK)
		}
	}
	if sym, ok, err := store.SymbolByID(ctx, model.SymbolID(0xfeedface)); err != nil || ok {
		t.Fatalf("step %d SymbolByID(missing) = (%#v,%v,%v), want false,nil", step, sym, ok, err)
	}
	for _, fid := range ids {
		gotInc, err := store.Includes(ctx, fid)
		wantInc := ref.includes(fid)
		if err != nil || !reflect.DeepEqual(gotInc, wantInc) {
			t.Fatalf("step %d Includes(%d) = (%#v,%v), want %#v", step, fid, gotInc, err, wantInc)
		}
		gotIncluders, err := store.Includers(ctx, fid)
		wantIncluders := ref.includers(fid)
		if err != nil || !reflect.DeepEqual(gotIncluders, wantIncluders) {
			t.Fatalf("step %d Includers(%d) = (%#v,%v), want %#v", step, fid, gotIncluders, err, wantIncluders)
		}
	}
	for _, tail := range checkTails {
		got, err := store.IncludesByTail(ctx, tail)
		want := ref.includesByTail(tail)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("step %d IncludesByTail(%q) = (%#v,%v), want %#v", step, tail, got, err, want)
		}
	}
	for _, rawNorm := range checkRawNorms {
		got, err := store.IncludesByRawNorm(ctx, rawNorm)
		want := ref.includesByRawNorm(rawNorm)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("step %d IncludesByRawNorm(%q) = (%#v,%v), want %#v", step, rawNorm, got, err, want)
		}
	}
}

func requireEqualFactsAt(t *testing.T, step int, got, want model.FileFacts) {
	t.Helper()
	if !reflect.DeepEqual(normalizeFacts(got), normalizeFacts(want)) {
		t.Fatalf("step %d FileFacts mismatch\n%s", step, cmp.Diff(normalizeFacts(want), normalizeFacts(got)))
	}
}
