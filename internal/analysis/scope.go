package analysis

import (
	"sort"
	"strings"

	"lwclangd/internal/model"
)

// fileView is a per-query read-only view of one FileFacts value.
type fileView struct {
	facts        model.FileFacts
	symbols      map[model.SymbolID]model.Symbol
	symbolList   []model.Symbol
	scopes       map[model.ScopeID]model.Scope
	scopeList    []model.Scope
	children     map[model.ScopeID][]model.ScopeID
	fileScope    model.ScopeID
	depth        map[model.ScopeID]int
	scopeSymbols map[model.ScopeID][]model.Symbol
	fileSymbols  []model.Symbol
	localSymbols []model.Symbol
	macroList    []model.Macro
}

func buildFileView(f model.FileFacts) *fileView {
	v := &fileView{
		facts:        f,
		symbols:      make(map[model.SymbolID]model.Symbol, len(f.Symbols)),
		scopes:       make(map[model.ScopeID]model.Scope, len(f.Scopes)),
		children:     make(map[model.ScopeID][]model.ScopeID, len(f.Scopes)),
		depth:        make(map[model.ScopeID]int, len(f.Scopes)),
		scopeSymbols: make(map[model.ScopeID][]model.Symbol, len(f.Scopes)),
	}
	for _, s := range f.Symbols {
		v.symbols[s.ID] = s
		v.symbolList = append(v.symbolList, s)
	}
	sort.SliceStable(v.symbolList, func(i, j int) bool {
		return symbolLess(v.symbolList[i], v.symbolList[j])
	})
	for _, sc := range f.Scopes {
		v.scopes[sc.ID] = sc
		v.scopeList = append(v.scopeList, sc)
	}
	sort.SliceStable(v.scopeList, func(i, j int) bool {
		return scopeLess(v.scopeList[i], v.scopeList[j])
	})
	for _, sc := range v.scopeList {
		if sc.Kind != model.ScopeFile {
			continue
		}
		if v.fileScope == 0 {
			v.fileScope = sc.ID
			continue
		}
		if scopeLess(sc, v.scopes[v.fileScope]) {
			v.fileScope = sc.ID
		}
	}
	for _, sc := range v.scopeList {
		v.depth[sc.ID] = scopeDepth(v.scopes, sc.ID, 0)
		parent := sc.Parent
		if parent == 0 || v.scopes[parent].ID == 0 {
			parent = v.fileScope
		}
		if parent == sc.ID {
			continue
		}
		v.children[parent] = append(v.children[parent], sc.ID)
	}
	for parent := range v.children {
		kids := v.children[parent]
		sort.SliceStable(kids, func(i, j int) bool {
			return scopeLess(v.scopes[kids[i]], v.scopes[kids[j]])
		})
		v.children[parent] = kids
	}
	for _, s := range v.symbolList {
		local := isLocalSymbol(s)
		if local {
			v.localSymbols = append(v.localSymbols, s)
		}
		if s.Scope != 0 && v.scopes[s.Scope].ID != 0 {
			if s.Scope == v.fileScope {
				if !local {
					v.fileSymbols = append(v.fileSymbols, s)
				}
				continue
			}
			v.scopeSymbols[s.Scope] = append(v.scopeSymbols[s.Scope], s)
			continue
		}
		if s.ScopePath != "" {
			if sid := v.scopeByQualified(s.ScopePath); sid != 0 {
				v.scopeSymbols[sid] = append(v.scopeSymbols[sid], s)
				continue
			}
		}
		if local {
			continue
		}
		v.fileSymbols = append(v.fileSymbols, s)
	}
	for sid := range v.scopeSymbols {
		list := v.scopeSymbols[sid]
		sort.SliceStable(list, func(i, j int) bool { return symbolLess(list[i], list[j]) })
		v.scopeSymbols[sid] = list
	}
	sort.SliceStable(v.fileSymbols, func(i, j int) bool { return symbolLess(v.fileSymbols[i], v.fileSymbols[j]) })
	sort.SliceStable(v.localSymbols, func(i, j int) bool { return symbolLess(v.localSymbols[i], v.localSymbols[j]) })
	v.macroList = append(v.macroList, f.Macros...)
	sort.SliceStable(v.macroList, func(i, j int) bool {
		if v.macroList[i].Span.Start != v.macroList[j].Span.Start {
			return v.macroList[i].Span.Start < v.macroList[j].Span.Start
		}
		if v.macroList[i].Span.End != v.macroList[j].Span.End {
			return v.macroList[i].Span.End < v.macroList[j].Span.End
		}
		return v.macroList[i].Name < v.macroList[j].Name
	})
	return v
}

func scopeLess(a, b model.Scope) bool {
	if a.Span.Start != b.Span.Start {
		return a.Span.Start < b.Span.Start
	}
	if a.Span.End != b.Span.End {
		return a.Span.End < b.Span.End
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

func symbolLess(a, b model.Symbol) bool {
	if a.Span.Start != b.Span.Start {
		return a.Span.Start < b.Span.Start
	}
	if a.NameSpan.Start != b.NameSpan.Start {
		return a.NameSpan.Start < b.NameSpan.Start
	}
	if a.Span.End != b.Span.End {
		return a.Span.End < b.Span.End
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	return a.ID < b.ID
}

func scopeDepth(scopes map[model.ScopeID]model.Scope, id model.ScopeID, guard int) int {
	if guard > 64 {
		return guard
	}
	sc, ok := scopes[id]
	if !ok || sc.Parent == 0 || sc.Parent == id {
		return 1
	}
	if _, ok := scopes[sc.Parent]; !ok {
		return 1
	}
	return 1 + scopeDepth(scopes, sc.Parent, guard+1)
}

func (v *fileView) scopeByQualified(q string) model.ScopeID {
	q = normalizeQualified(q)
	if q == "" {
		return 0
	}
	var best model.ScopeID
	for _, sc := range v.scopeList {
		if sc.Kind == model.ScopeFile {
			continue
		}
		if normalizeQualified(sc.Qualified) != q && sc.Name != q {
			continue
		}
		if best == 0 || scopeLess(sc, v.scopes[best]) {
			best = sc.ID
		}
	}
	return best
}

func (v *fileView) guardState(g model.GuardID) (model.GuardState, bool, bool) {
	if g == model.NoGuard || g < 0 {
		return model.GuardActive, false, true
	}
	idx := int(g)
	if idx >= len(v.facts.Guards) {
		return model.GuardUnknown, false, false
	}
	gd := v.facts.Guards[idx]
	return gd.State, gd.Assumed, true
}

func (v *fileView) symbolAtNameOffset(offset uint32) (model.Symbol, bool) {
	var best model.Symbol
	found := false
	for _, s := range v.symbolList {
		if !s.NameSpan.Valid() || !s.NameSpan.Contains(offset) {
			continue
		}
		if !found || symbolOffsetLess(s, best) {
			best = s
			found = true
		}
	}
	return best, found
}

func (v *fileView) symbolAtSpanOffset(offset uint32) (model.Symbol, bool) {
	var best model.Symbol
	found := false
	for _, s := range v.symbolList {
		if !s.Span.Valid() || !s.Span.Contains(offset) {
			continue
		}
		if !found || symbolOffsetLess(s, best) {
			best = s
			found = true
		}
	}
	return best, found
}

func symbolOffsetLess(a, b model.Symbol) bool {
	la, lb := a.Span.Len(), b.Span.Len()
	if la != lb {
		return la < lb
	}
	na, nb := a.NameSpan.Len(), b.NameSpan.Len()
	if na != nb {
		return na < nb
	}
	if a.Span.Start != b.Span.Start {
		return a.Span.Start < b.Span.Start
	}
	return a.ID < b.ID
}

func (v *fileView) macroAtOffset(offset uint32) (model.Macro, bool) {
	var best model.Macro
	found := false
	for _, m := range v.macroList {
		if !m.Span.Valid() || !m.Span.Contains(offset) {
			continue
		}
		if !found || m.Span.Len() < best.Span.Len() ||
			(m.Span.Len() == best.Span.Len() && (m.Span.Start < best.Span.Start || (m.Span.Start == best.Span.Start && m.Name < best.Name))) {
			best = m
			found = true
		}
	}
	return best, found
}

func (v *fileView) innermostScope(offset uint32) model.ScopeID {
	var best model.ScopeID
	for _, sc := range v.scopeList {
		if sc.Kind == model.ScopeFile || !scopeContains(sc, offset) {
			continue
		}
		if best == 0 || scopeBetter(sc, v.scopes[best], v.depth) {
			best = sc.ID
		}
	}
	if best != 0 {
		return best
	}
	return v.fileScope
}

func scopeContains(sc model.Scope, offset uint32) bool {
	if sc.Span.Valid() {
		return sc.Span.Contains(offset)
	}
	return false
}

func scopePriority(k model.ScopeKind) int {
	switch k {
	case model.ScopeFunction, model.ScopeBlock, model.ScopeFor, model.ScopePrototype:
		return 3
	case model.ScopeRecord, model.ScopeClass, model.ScopeEnum, model.ScopeNamespace:
		return 2
	case model.ScopeLinkage:
		return 1
	default:
		return 0
	}
}

func scopeBetter(a, b model.Scope, depth map[model.ScopeID]int) bool {
	la, lb := a.Span.Len(), b.Span.Len()
	if la != lb {
		return la < lb
	}
	pa, pb := scopePriority(a.Kind), scopePriority(b.Kind)
	if pa != pb {
		return pa > pb
	}
	da, db := depth[a.ID], depth[b.ID]
	if da != db {
		return da > db
	}
	return a.ID < b.ID
}

func isLocalScopeKind(k model.ScopeKind) bool {
	switch k {
	case model.ScopeFunction, model.ScopeBlock, model.ScopeFor, model.ScopePrototype:
		return true
	default:
		return false
	}
}

func isLocalSymbol(s model.Symbol) bool {
	if s.Flags.Has(model.FlagLocal) {
		return true
	}
	return s.Kind == model.SymbolParameter
}

func (v *fileView) enclosingFunction(offset uint32) (model.Symbol, bool) {
	var best model.Symbol
	found := false
	for _, s := range v.symbolList {
		if s.Kind != model.SymbolFunction || !s.Span.Valid() || !s.Span.Contains(offset) {
			continue
		}
		if !found || symbolOffsetLess(s, best) {
			best = s
			found = true
		}
	}
	return best, found
}

func declEnd(s model.Symbol) uint32 {
	if s.Span.Valid() {
		return s.Span.End
	}
	if s.NameSpan.Valid() {
		return s.NameSpan.End
	}
	return 0
}

func symbolWithin(s, outer model.Symbol) bool {
	span := s.Span
	if !span.Valid() {
		span = s.NameSpan
	}
	if !span.Valid() || !outer.Span.Valid() {
		return false
	}
	return span.Start >= outer.Span.Start && span.End <= outer.Span.End
}

func filterDeclaredBefore(hits []model.Symbol, offset uint32) []model.Symbol {
	out := make([]model.Symbol, 0, len(hits))
	for _, s := range hits {
		if declEnd(s) <= offset {
			out = append(out, s)
		}
	}
	return out
}

func nsMatches(s model.Symbol, ns model.NameSpace, scopeKind model.ScopeKind) bool {
	if s.NS == ns {
		return true
	}
	if s.NS == model.NameSpaceNone && ns == model.NameSpaceOrdinary {
		return true
	}
	if ns == model.NameSpaceOrdinary && scopeKind == model.ScopeClass && s.NS == model.NameSpaceMember {
		return true
	}
	return false
}

func (v *fileView) symbolsInScope(sid model.ScopeID, name string, ns model.NameSpace, scopeKind model.ScopeKind) []model.Symbol {
	var base []model.Symbol
	if sid == 0 || sid == v.fileScope {
		base = v.fileSymbols
	} else {
		base = v.scopeSymbols[sid]
	}
	out := make([]model.Symbol, 0, 4)
	for _, s := range base {
		if s.Name != name {
			continue
		}
		if !nsMatches(s, ns, scopeKind) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// Engine helpers.

func (e *Engine) factsFor(id model.FileID) (model.FileFacts, bool) {
	if f, ok := e.facts.Overlay(id); ok {
		return f, true
	}
	return e.facts.File(id)
}

func (e *Engine) view(id model.FileID) (*fileView, bool) {
	f, ok := e.factsFor(id)
	if !ok {
		return nil, false
	}
	return buildFileView(f), true
}

func (e *Engine) rootsList() []model.Root {
	if len(e.roots) > 0 {
		return e.roots
	}
	return e.facts.Roots()
}

func normalizePath(p string) string {
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimSpace(p)
	for strings.HasSuffix(p, "/") && len(p) > 1 {
		p = strings.TrimSuffix(p, "/")
	}
	return p
}

func (e *Engine) rootForPath(path string) (model.Root, bool) {
	path = normalizePath(path)
	if path == "" {
		return model.Root{}, false
	}
	var best model.Root
	bestLen := -1
	found := false
	for _, r := range e.rootsList() {
		rp := normalizePath(r.Path)
		matchLen := -1
		switch {
		case rp == "" || rp == ".":
			matchLen = 0
		case path == rp || strings.HasPrefix(path, rp+"/"):
			matchLen = len(rp)
		default:
			continue
		}
		if found && !rootBetter(r, matchLen, best, bestLen) {
			continue
		}
		best = r
		bestLen = matchLen
		found = true
	}
	return best, found
}

func rootBetter(a model.Root, alen int, b model.Root, blen int) bool {
	if alen != blen {
		return alen > blen
	}
	if a.Kind != b.Kind {
		return a.Kind < b.Kind
	}
	if a.Priority != b.Priority {
		return a.Priority < b.Priority
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.Path < b.Path
}

func (e *Engine) rootForFile(id model.FileID) (model.Root, bool) {
	f, ok := e.factsFor(id)
	if !ok {
		return model.Root{}, false
	}
	return e.rootForPath(f.Path)
}

func (e *Engine) includeEdges(id model.FileID) []model.IncludeEdge {
	if edges := e.facts.Includes(id); len(edges) > 0 {
		return edges
	}
	if f, ok := e.factsFor(id); ok {
		return f.Includes
	}
	return nil
}

type closureInfo struct {
	dist       map[model.FileID]int
	unresolved bool
}

func (e *Engine) includeClosure(start model.FileID) closureInfo {
	info := closureInfo{dist: map[model.FileID]int{start: 0}}
	queue := []model.FileID{start}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		d := info.dist[id]
		edges := e.includeEdges(id)
		neighbors := make([]model.FileID, 0, len(edges))
		for _, edge := range edges {
			state, _, known := model.GuardActive, false, true
			if fv, ok := e.view(id); ok {
				state, _, known = fv.guardState(edge.Guard)
			}
			if known && state == model.GuardInactive {
				continue
			}
			if edge.Resolved == 0 {
				info.unresolved = true
				continue
			}
			if _, seen := info.dist[edge.Resolved]; seen {
				continue
			}
			if d >= maxIncludeDepth {
				info.unresolved = true
				continue
			}
			info.dist[edge.Resolved] = d + 1
			neighbors = append(neighbors, edge.Resolved)
		}
		sort.Slice(neighbors, func(i, j int) bool { return neighbors[i] < neighbors[j] })
		queue = append(queue, neighbors...)
	}
	return info
}

func mergeClosure(dst map[model.FileID]int, src map[model.FileID]int) {
	for id, d := range src {
		if old, ok := dst[id]; !ok || d < old {
			dst[id] = d
		}
	}
}

// queryEnv carries the per-query file, header context and include closure.
type queryEnv struct {
	e            *Engine
	file         model.FileID
	ctxFile      model.FileID
	view         *fileView
	ctxView      *fileView
	closure      closureInfo
	closureQuery closureInfo
}

func (e *Engine) newEnv(file model.FileID) (*queryEnv, bool) {
	fv, ok := e.view(file)
	if !ok {
		return nil, false
	}
	ctx := file
	if hc, ok := e.facts.HeaderContext(file); ok && hc != 0 && hc != file {
		ctx = hc
	}
	env := &queryEnv{e: e, file: file, ctxFile: ctx, view: fv}
	if ctx != file {
		env.ctxView, _ = e.view(ctx)
		env.closure = e.includeClosure(ctx)
		env.closureQuery = e.includeClosure(file)
		mergeClosure(env.closure.dist, env.closureQuery.dist)
		env.closure.unresolved = env.closure.unresolved || env.closureQuery.unresolved
	} else {
		env.closure = e.includeClosure(file)
		env.closureQuery = env.closure
	}
	return env, true
}

func (env *queryEnv) distance(file model.FileID) (int, bool) {
	if file == env.file {
		return 0, true
	}
	best := -1
	if d, ok := env.closure.dist[file]; ok {
		best = d
	}
	if d, ok := env.closureQuery.dist[file]; ok && (best < 0 || d < best) {
		best = d
	}
	if best < 0 {
		return 0, false
	}
	return best, true
}

func (env *queryEnv) inClosure(file model.FileID) bool {
	_, ok := env.distance(file)
	return ok
}

func (env *queryEnv) guardState(file model.FileID, g model.GuardID) (model.GuardState, bool, bool) {
	if fv, ok := env.e.view(file); ok {
		return fv.guardState(g)
	}
	if g == model.NoGuard || g < 0 {
		return model.GuardActive, false, true
	}
	return model.GuardUnknown, false, false
}

func (env *queryEnv) staticVisible(s model.Symbol) bool {
	if !env.e.isStaticSymbol(s) {
		return true
	}
	if s.File == env.file {
		return true
	}
	if env.ctxFile != env.file && s.File == env.ctxFile {
		return true
	}
	return env.inClosure(s.File)
}

func (e *Engine) isStaticSymbol(s model.Symbol) bool {
	if s.Linkage == model.LinkageInternal {
		return true
	}
	if s.Linkage == model.LinkageExternal {
		return false
	}
	if !s.Flags.Has(model.FlagStatic) {
		return false
	}
	if s.Kind == model.SymbolField || s.NS == model.NameSpaceMember {
		return false
	}
	if s.Scope != 0 {
		if fv, ok := e.view(s.File); ok {
			if sc, ok := fv.scopes[s.Scope]; ok {
				if sc.Kind == model.ScopeClass || sc.Kind == model.ScopeRecord || sc.Kind == model.ScopeEnum {
					return false
				}
			}
		}
	}
	return true
}

func (e *Engine) isTemplateSymbol(s model.Symbol) bool {
	if s.Flags.Has(model.FlagTemplate) {
		return true
	}
	if s.Type.UnknownWhy == model.UnknownTemplate {
		return true
	}
	sig := strings.TrimSpace(s.Signature)
	if strings.HasPrefix(sig, "template") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(s.QualifiedName), "template")
}

func normalizeQualified(q string) string {
	q = strings.TrimSpace(q)
	q = strings.TrimPrefix(q, "::")
	if q == "" {
		return ""
	}
	parts := strings.Split(q, "::")
	out := parts[:0]
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "::")
}

func parentQualified(q string) string {
	q = normalizeQualified(q)
	idx := strings.LastIndex(q, "::")
	if idx < 0 {
		return ""
	}
	return q[:idx]
}

func (e *Engine) qualifiedName(s model.Symbol) string {
	q := normalizeQualified(s.QualifiedName)
	if q == "" {
		q = strings.TrimSpace(s.Name)
	}
	scopeQual := normalizeQualified(s.ScopePath)
	if scopeQual == "" && s.Scope != 0 {
		if fv, ok := e.view(s.File); ok {
			if sc, ok := fv.scopes[s.Scope]; ok {
				scopeQual = normalizeQualified(sc.Qualified)
				if scopeQual == "" {
					scopeQual = strings.TrimSpace(sc.Name)
				}
			}
		}
	}
	if scopeQual == "" {
		return q
	}
	if q == "" {
		return scopeQual
	}
	if strings.Contains(q, "::") {
		return q
	}
	if q == scopeQual {
		return q
	}
	return scopeQual + "::" + q
}

func (env *queryEnv) qualifiedName(s model.Symbol) string {
	return env.e.qualifiedName(s)
}

func (env *queryEnv) symbolScopeKind(s model.Symbol) model.ScopeKind {
	if s.Scope == 0 {
		return model.ScopeFile
	}
	if fv, ok := env.e.view(s.File); ok {
		if sc, ok := fv.scopes[s.Scope]; ok {
			return sc.Kind
		}
	}
	return model.ScopeFile
}

func symbolArity(s model.Symbol) (int, bool, bool) {
	if s.Type.Kind == model.TFunction {
		return len(s.Type.Params), s.Type.Variadic, true
	}
	if s.Kind != model.SymbolFunction {
		return 0, false, false
	}
	return signatureArity(s.Signature)
}

func signatureArity(sig string) (int, bool, bool) {
	open := strings.IndexByte(sig, '(')
	if open < 0 {
		return 0, false, false
	}
	depth := 0
	closeIdx := -1
	for i := open; i < len(sig); i++ {
		switch sig[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				closeIdx = i
				i = len(sig)
			}
		}
	}
	if closeIdx < 0 {
		return 0, false, false
	}
	inner := strings.TrimSpace(sig[open+1 : closeIdx])
	if inner == "" || inner == "void" {
		return 0, false, true
	}
	arity := 1
	variadic := false
	depth = 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '(', '[', '<':
			depth++
		case ')', ']', '>':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				arity++
			}
		}
	}
	if strings.Contains(inner, "...") {
		variadic = true
	}
	return arity, variadic, true
}

func linkageCompatible(a, b model.Symbol) bool {
	if a.Linkage != 0 && b.Linkage != 0 && a.Linkage != b.Linkage {
		return false
	}
	return true
}

func sameKindForEntity(a, b model.SymbolKind) bool {
	if a == b {
		return true
	}
	return (a == model.SymbolTypedef || a == model.SymbolTypeAlias) && (b == model.SymbolTypedef || b == model.SymbolTypeAlias)
}

func (env *queryEnv) sameEntity(a, b model.Symbol) bool {
	if a.ID == b.ID {
		return true
	}
	// Internal-linkage symbols in different files are distinct entities even
	// when their qualified names and signatures match.
	if a.File != b.File && (env.e.isStaticSymbol(a) || env.e.isStaticSymbol(b)) {
		return false
	}
	if !sameKindForEntity(a.Kind, b.Kind) {
		return false
	}
	if env.qualifiedName(a) != env.qualifiedName(b) {
		return false
	}
	if !linkageCompatible(a, b) {
		return false
	}
	aa, av, ak := symbolArity(a)
	ba, bv, bk := symbolArity(b)
	if ak && bk {
		if aa != ba || av != bv {
			return false
		}
	}
	if a.Type.Kind == model.TFunction && b.Type.Kind == model.TFunction {
		if len(a.Type.Params) > 0 && len(b.Type.Params) > 0 && len(a.Type.Params) == len(b.Type.Params) {
			for i := range a.Type.Params {
				if !typesEqual(a.Type.Params[i], b.Type.Params[i], true) {
					return false
				}
			}
		}
	}
	return true
}

// lexicalLookup implements the innermost-scope-chain rule. It returns the hits
// from the innermost scope that has any visible binding for name.
func (env *queryEnv) lexicalLookup(name string, ns model.NameSpace, offset uint32) ([]model.Symbol, model.ScopeKind, bool) {
	chain := env.scopeChain(offset)
	for _, sid := range chain {
		if sid == env.view.fileScope || sid == 0 {
			// Locals without a scope record and out-of-line class/namespace
			// members sit between the function body and file scope.
			if hits := env.fallbackLocals(name, ns, offset); len(hits) > 0 {
				return hits, model.ScopeBlock, true
			}
			if hits := env.outOfLineMemberLookup(name, ns, offset); len(hits) > 0 {
				return hits, model.ScopeClass, true
			}
		}
		kind := model.ScopeFile
		if sid != 0 {
			if sc, ok := env.view.scopes[sid]; ok {
				kind = sc.Kind
			}
		}
		hits := env.view.symbolsInScope(sid, name, ns, kind)
		if len(hits) == 0 {
			continue
		}
		if isLocalScopeKind(kind) && ns != model.NameSpaceLabel {
			hits = filterDeclaredBefore(hits, offset)
			if len(hits) == 0 {
				continue
			}
		}
		return dedupeSymbols(hits), kind, true
	}
	return nil, model.ScopeFile, false
}

func (env *queryEnv) scopeChain(offset uint32) []model.ScopeID {
	start := env.view.innermostScope(offset)
	var chain []model.ScopeID
	seen := make(map[model.ScopeID]bool, 8)
	for sid := start; sid != 0 && !seen[sid]; {
		seen[sid] = true
		chain = append(chain, sid)
		if sid == env.view.fileScope {
			break
		}
		sc, ok := env.view.scopes[sid]
		if !ok {
			break
		}
		next := sc.Parent
		if next == 0 || env.view.scopes[next].ID == 0 {
			next = env.view.fileScope
		}
		if next == 0 {
			break
		}
		sid = next
	}
	if env.view.fileScope != 0 && !seen[env.view.fileScope] {
		chain = append(chain, env.view.fileScope)
	}
	if env.view.fileScope == 0 {
		chain = append(chain, 0)
	}
	return chain
}

func (env *queryEnv) fallbackLocals(name string, ns model.NameSpace, offset uint32) []model.Symbol {
	fn, ok := env.view.enclosingFunction(offset)
	if !ok {
		return nil
	}
	var best []model.Symbol
	bestStart := uint32(0)
	for _, s := range env.view.localSymbols {
		if s.Name != name || s.ID == fn.ID {
			continue
		}
		if !nsMatches(s, ns, model.ScopeFunction) {
			continue
		}
		if !symbolWithin(s, fn) || declEnd(s) > offset {
			continue
		}
		// Locals with a recorded scope are resolved by the scope chain; a
		// local whose scope is not on the chain (for example a for-init
		// variable after the loop) must not leak into fallback lookup.
		if s.Scope != 0 && env.view.scopes[s.Scope].ID != 0 {
			continue
		}
		if env.view.localOutOfScope(s, offset) {
			continue
		}
		start := s.Span.Start
		if !s.Span.Valid() {
			start = s.NameSpan.Start
		}
		if len(best) == 0 || start > bestStart {
			best = best[:0]
			best = append(best, s)
			bestStart = start
			continue
		}
		if start == bestStart {
			best = append(best, s)
		}
	}
	return dedupeSymbols(best)
}

// localOutOfScope reports whether an unscoped local symbol lies inside a
// local block scope that does not contain offset.
func (v *fileView) localOutOfScope(s model.Symbol, offset uint32) bool {
	span := s.Span
	if !span.Valid() {
		span = s.NameSpan
	}
	if !span.Valid() {
		return false
	}
	var best model.ScopeID
	for _, sc := range v.scopeList {
		if sc.Kind == model.ScopeFile || !isLocalScopeKind(sc.Kind) || !sc.Span.Valid() {
			continue
		}
		if span.Start < sc.Span.Start || span.End > sc.Span.End {
			continue
		}
		if best == 0 || sc.Span.Len() < v.scopes[best].Span.Len() {
			best = sc.ID
		}
	}
	if best == 0 {
		return false
	}
	return !v.scopes[best].Span.Contains(offset)
}

func (env *queryEnv) qualifierOfFunction(fn model.Symbol) string {
	qn := env.qualifiedName(fn)
	if idx := strings.LastIndex(qn, "::"); idx > 0 {
		return qn[:idx]
	}
	return normalizeQualified(fn.ScopePath)
}

func (env *queryEnv) findRecordByQualified(qual string) (model.Symbol, bool) {
	qual = normalizeQualified(qual)
	if qual == "" {
		return model.Symbol{}, false
	}
	last := qual
	if idx := strings.LastIndex(qual, "::"); idx >= 0 {
		last = qual[idx+2:]
	}
	seen := make(map[model.SymbolID]bool)
	var cands []model.Symbol
	collect := func(s model.Symbol) {
		if seen[s.ID] {
			return
		}
		seen[s.ID] = true
		if s.Kind != model.SymbolClass && s.Kind != model.SymbolStruct && s.Kind != model.SymbolUnion && s.Kind != model.SymbolEnum && s.Kind != model.SymbolNamespace {
			return
		}
		if env.qualifiedName(s) != qual {
			return
		}
		if !env.staticVisible(s) || env.e.isTemplateSymbol(s) {
			return
		}
		cands = append(cands, s)
	}
	for _, s := range env.view.symbolList {
		collect(s)
	}
	if env.ctxView != nil {
		for _, s := range env.ctxView.symbolList {
			collect(s)
		}
	}
	for _, ns := range []model.NameSpace{model.NameSpaceOrdinary, model.NameSpaceTag} {
		for _, s := range env.e.facts.SymbolsByName(ns, last) {
			collect(s)
		}
	}
	if len(cands) == 0 {
		return model.Symbol{}, false
	}
	sort.SliceStable(cands, func(i, j int) bool {
		di := cands[i].IsDefinition()
		dj := cands[j].IsDefinition()
		if di != dj {
			return di
		}
		return symbolOffsetLess(cands[i], cands[j])
	})
	return cands[0], true
}

func (env *queryEnv) outOfLineClassScope(offset uint32) model.ScopeID {
	fn, ok := env.view.enclosingFunction(offset)
	if !ok {
		return 0
	}
	qual := env.qualifierOfFunction(fn)
	if qual == "" {
		return 0
	}
	rec, ok := env.findRecordByQualified(qual)
	if !ok {
		return 0
	}
	if fv, ok := env.e.view(rec.File); ok {
		if sid := fv.scopeByQualified(env.qualifiedName(rec)); sid != 0 {
			return sid
		}
		if sid := fv.scopeByQualified(rec.Name); sid != 0 {
			return sid
		}
	}
	return 0
}

func (env *queryEnv) outOfLineMemberLookup(name string, ns model.NameSpace, offset uint32) []model.Symbol {
	fn, ok := env.view.enclosingFunction(offset)
	if !ok {
		return nil
	}
	qual := env.qualifierOfFunction(fn)
	if qual == "" {
		return nil
	}
	rec, ok := env.findRecordByQualified(qual)
	if !ok {
		return nil
	}
	hits := env.memberSymbols(rec, name)
	out := make([]model.Symbol, 0, len(hits))
	for _, s := range hits {
		if ns == model.NameSpaceOrdinary && (s.NS == model.NameSpaceMember || s.NS == model.NameSpaceOrdinary || s.NS == model.NameSpaceNone) {
			out = append(out, s)
			continue
		}
		if ns == model.NameSpaceMember && s.NS == model.NameSpaceMember {
			out = append(out, s)
		}
	}
	return dedupeSymbols(out)
}

func dedupeSymbols(in []model.Symbol) []model.Symbol {
	if len(in) < 2 {
		return in
	}
	seen := make(map[model.SymbolID]bool, len(in))
	out := make([]model.Symbol, 0, len(in))
	for _, s := range in {
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		out = append(out, s)
	}
	sort.SliceStable(out, func(i, j int) bool { return symbolLess(out[i], out[j]) })
	return out
}

// globalCandidates returns all file-level candidates with the given name in
// ns across the workspace index, plus overlay/context facts, after template and
// static visibility filtering.
func (env *queryEnv) globalCandidates(name string, ns model.NameSpace) []model.Symbol {
	return env.globalCandidatesFiltered(name, ns, false)
}

// globalCandidatesAllowTemplates is globalCandidates without the template
// exclusion. Template-lite resolution needs the main template symbol to be
// visible; ordinary name lookup keeps treating templates as unknown.
func (env *queryEnv) globalCandidatesAllowTemplates(name string, ns model.NameSpace) []model.Symbol {
	return env.globalCandidatesFiltered(name, ns, true)
}

func (env *queryEnv) globalCandidatesFiltered(name string, ns model.NameSpace, allowTemplates bool) []model.Symbol {
	seen := make(map[model.SymbolID]bool)
	var out []model.Symbol
	add := func(s model.Symbol) {
		if seen[s.ID] {
			return
		}
		seen[s.ID] = true
		if s.Name != name || s.NS != ns {
			if !(s.NS == model.NameSpaceNone && ns == model.NameSpaceOrdinary && s.Name == name) {
				return
			}
		}
		if isLocalSymbol(s) || (!allowTemplates && env.e.isTemplateSymbol(s)) {
			return
		}
		if !env.staticVisible(s) {
			return
		}
		out = append(out, s)
	}
	for _, s := range env.e.facts.SymbolsByName(ns, name) {
		add(s)
	}
	for _, s := range env.view.symbolList {
		add(s)
	}
	if env.ctxView != nil {
		for _, s := range env.ctxView.symbolList {
			add(s)
		}
	}
	return out
}

// macroCandidates returns macros with name visible from the query file.
// Real source definitions come before synthetic (injected/predefined) macros
// whose zero Span is invalid; within each group candidates are ordered by
// include distance, latest definition offset, file, and name.
type macroCandidate struct {
	macro    model.Macro
	guard    model.GuardState
	assumed  bool
	known    bool
	distance int
	file     model.FileID
}

func (env *queryEnv) macroCandidates(name string, offset uint32) []macroCandidate {
	var out []macroCandidate
	addFile := func(file model.FileID, fv *fileView, dist int, local bool) {
		if fv == nil {
			return
		}
		for _, m := range fv.macroList {
			if m.Name != name {
				continue
			}
			if local && offset > 0 && m.Span.Valid() && m.Span.Start > offset {
				continue
			}
			state, assumed, known := fv.guardState(m.Guard)
			if known && state == model.GuardInactive {
				continue
			}
			out = append(out, macroCandidate{macro: m, guard: state, assumed: assumed, known: known, distance: dist, file: file})
		}
	}
	addFile(env.file, env.view, 0, true)
	if env.ctxView != nil && env.ctxFile != env.file {
		addFile(env.ctxFile, env.ctxView, 0, false)
	}
	// Include closure files by distance.
	type fileDist struct {
		id   model.FileID
		dist int
	}
	var files []fileDist
	for id, d := range env.closure.dist {
		if id == env.file || id == env.ctxFile {
			continue
		}
		files = append(files, fileDist{id: id, dist: d})
	}
	sort.Slice(files, func(i, j int) bool {
		if files[i].dist != files[j].dist {
			return files[i].dist < files[j].dist
		}
		return files[i].id < files[j].id
	})
	for _, fd := range files {
		fv, ok := env.e.view(fd.id)
		if !ok {
			continue
		}
		addFile(fd.id, fv, fd.dist, false)
	}
	sort.SliceStable(out, func(i, j int) bool {
		realI := out[i].macro.Span.Valid()
		realJ := out[j].macro.Span.Valid()
		if realI != realJ {
			return realI
		}
		if out[i].distance != out[j].distance {
			return out[i].distance < out[j].distance
		}
		if out[i].macro.Span.Start != out[j].macro.Span.Start {
			return out[i].macro.Span.Start > out[j].macro.Span.Start
		}
		if out[i].file != out[j].file {
			return out[i].file < out[j].file
		}
		return out[i].macro.Name < out[j].macro.Name
	})
	return out
}

func pathProximity(queryPath, candPath string) (shared, relLen int, norm string) {
	q := normalizePath(queryPath)
	c := normalizePath(candPath)
	norm = c
	if q == "" || c == "" {
		return 0, 0, norm
	}
	qp := strings.Split(q, "/")
	cp := strings.Split(c, "/")
	qdir := qp
	if len(qdir) > 0 {
		qdir = qdir[:len(qdir)-1]
	}
	cdir := cp
	if len(cdir) > 0 {
		cdir = cdir[:len(cdir)-1]
	}
	for shared < len(qdir) && shared < len(cdir) && qdir[shared] == cdir[shared] {
		shared++
	}
	relLen = (len(qdir) - shared) + (len(cdir) - shared) + 1
	return shared, relLen, norm
}
