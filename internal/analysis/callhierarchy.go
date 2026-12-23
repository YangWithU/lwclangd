package analysis

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// This file implements the read-only call hierarchy pipeline (RENAME_
// CALLHIERARCHY design Part B, D74). The call graph is never materialized and
// never persisted: every request resolves one layer of edges on demand from
// the occurrence facts (D37). A call edge is grounded in an OccurrenceCall
// site; its callee is the call's callee name occurrence, resolved through the
// same target resolution the definition/references pipelines use.
//
// Honest edge annotations are carried in the item's free-form detail field
// (the LSP call hierarchy protocol has no dedicated cycle/ambiguity fields):
// recursive, mutually recursive, ambiguous, indirect, via macro and guard
// state. Annotations are derived per edge and merged when multiple call sites
// collapse onto the same item.

// CallHierarchyItem is one function or macro node in the call hierarchy.
type CallHierarchyItem struct {
	// Name is the unqualified symbol name.
	Name string
	// Kind is the model symbol kind (function, or macro for the unsupported
	// macro-expansion placeholder).
	Kind model.SymbolKind
	// File is the file containing the symbol's declaration/definition.
	File model.FileID
	// Span covers the whole symbol (or the macro definition).
	Span model.Span
	// SelectionSpan covers the symbol's name token.
	SelectionSpan model.Span
	// Detail carries the qualified name plus honest edge annotations.
	Detail string
}

// CallHierarchyCall is one call edge oriented by the query: for incoming
// calls Item is the caller, for outgoing calls Item is the callee. FromRanges
// are the call-site spans in FromFile (the caller for both directions).
type CallHierarchyCall struct {
	Item       CallHierarchyItem
	FromFile   model.FileID
	FromRanges []model.Span
}

// CallHierarchyMaxDepth is the tree helper's maximum expansion depth (design
// B.2). The LSP path never expands a whole tree; this bound is for the
// optional tree helper used by tests and CLI tools.
const CallHierarchyMaxDepth = 64

// CallHierarchyTree is a materialized outgoing-call tree produced by the
// optional tree helper. It prunes already-visited symbols on the current path
// and stops expanding at the depth limit; the root's Item.Detail is annotated
// "truncated at depth N" when any branch was cut, carrying the D38 truncated
// caveat into the existing free-form detail.
type CallHierarchyTree struct {
	Item      CallHierarchyItem
	Children  []*CallHierarchyTree
	Truncated bool
}

// CallHierarchyTree expands the function at q outward to maxDepth (default
// CallHierarchyMaxDepth when maxDepth <= 0). It is not exposed through LSP.
func (e *Engine) CallHierarchyTree(ctx context.Context, q Query, maxDepth int) (*CallHierarchyTree, error) {
	if maxDepth <= 0 {
		maxDepth = CallHierarchyMaxDepth
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, errors.New("analysis: call hierarchy: file not found in facts")
	}
	targets := e.callTargetFunctions(env, q)
	if len(targets) == 0 {
		return nil, nil
	}
	root := &CallHierarchyTree{Item: e.callItemForSymbol(env, targets[0])}
	visited := map[model.SymbolID]bool{targets[0].ID: true}
	truncated, err := e.expandCallTree(ctx, targets[0], root, 0, maxDepth, visited)
	if err != nil {
		return nil, err
	}
	if truncated {
		root.Truncated = true
		root.Item.Detail = appendDetail(root.Item.Detail, fmt.Sprintf("truncated at depth %d", maxDepth))
	}
	return root, nil
}

// expandCallTree recurses one level per call. It returns whether this subtree
// hit the depth bound with outgoing edges still unexpanded.
func (e *Engine) expandCallTree(ctx context.Context, symbol model.Symbol, node *CallHierarchyTree, depth, maxDepth int, visited map[model.SymbolID]bool) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	edges, err := e.outgoingEdges(ctx, symbol)
	if err != nil {
		return false, err
	}
	if len(edges) == 0 {
		return false, nil
	}
	if depth >= maxDepth {
		return true, nil
	}
	truncated := false
	for _, edge := range edges {
		child := &CallHierarchyTree{Item: edge.item}
		node.Children = append(node.Children, child)
		if !edge.hasSym {
			continue
		}
		if visited[edge.symbol.ID] {
			continue
		}
		visited[edge.symbol.ID] = true
		sub, err := e.expandCallTree(ctx, edge.symbol, child, depth+1, maxDepth, visited)
		delete(visited, edge.symbol.ID)
		if err != nil {
			return false, err
		}
		if sub {
			truncated = true
		}
	}
	return truncated, nil
}

// appendDetail joins one detail annotation.
func appendDetail(detail, part string) string {
	if detail == "" {
		return part
	}
	return detail + " · " + part
}

// callAnnotations is the edge-level honesty metadata rendered into Detail.
type callAnnotations struct {
	recursive  bool
	mutualWith string
	ambiguous  int
	viaMacro   string
	guard      string
}

// String renders the annotations in the design's detail order. It returns ""
// when the edge has nothing to report.
func (a callAnnotations) String() string {
	parts := make([]string, 0, 6)
	if a.recursive {
		parts = append(parts, "recursive")
	}
	if a.mutualWith != "" {
		parts = append(parts, "mutually recursive with "+a.mutualWith)
	}
	if a.ambiguous > 1 {
		parts = append(parts, fmt.Sprintf("ambiguous (%d candidates)", a.ambiguous))
	}
	if a.viaMacro != "" {
		parts = append(parts, "via macro "+a.viaMacro)
	}
	if a.guard != "" {
		parts = append(parts, a.guard)
	}
	return strings.Join(parts, " · ")
}

// apply appends the rendered annotations to a base detail.
func (a callAnnotations) apply(detail string) string {
	ann := a.String()
	if ann == "" {
		return detail
	}
	if detail == "" {
		return ann
	}
	return detail + " · " + ann
}

// merge folds another edge's annotations into a (grouping repeated call
// sites of the same item). Ambiguity keeps the largest candidate count.
func (a *callAnnotations) merge(b callAnnotations) {
	a.recursive = a.recursive || b.recursive
	if a.mutualWith == "" {
		a.mutualWith = b.mutualWith
	}
	if b.ambiguous > a.ambiguous {
		a.ambiguous = b.ambiguous
	}
	if a.viaMacro == "" {
		a.viaMacro = b.viaMacro
	}
	if a.guard == "" {
		a.guard = b.guard
	}
}

// PrepareCallHierarchy resolves the function or macro at q and returns the
// matching hierarchy items. Functions follow the shared definition target
// resolution (targetAt); overloads that do not merge into one entity each get
// an item. Preparing on a macro name returns the honest "expand not
// supported" placeholder (design B.3).
func (e *Engine) PrepareCallHierarchy(ctx context.Context, q Query) ([]CallHierarchyItem, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, errors.New("analysis: call hierarchy: file not found in facts")
	}
	ts := e.targetAt(env, q)
	items := make([]CallHierarchyItem, 0, len(ts.symbols)+len(ts.macroCands)+len(ts.macros))
	seenMacro := make(map[[3]uint32]bool)
	addMacro := func(name string, file model.FileID, span, sel model.Span, guard model.GuardID) {
		if !span.Valid() {
			span = sel
		}
		if !sel.Valid() {
			sel = span
		}
		if !span.Valid() {
			return
		}
		key := [3]uint32{uint32(file), span.Start, span.End}
		if seenMacro[key] {
			return
		}
		seenMacro[key] = true
		items = append(items, e.macroHierarchyItem(env, name, file, span, sel, guard))
	}
	for _, mc := range ts.macroCands {
		addMacro(mc.macro.Name, mc.macro.File, mc.macro.Span, mc.macro.Span, mc.macro.Guard)
	}
	for _, m := range ts.macros {
		addMacro(m.Name, m.File, m.Span, m.Span, m.Guard)
	}
	seen := make(map[model.SymbolID]bool)
	for _, sym := range ts.symbols {
		if sym.Kind == model.SymbolMacro {
			addMacro(sym.Name, sym.File, sym.Span, sym.NameSpan, sym.Guard)
			continue
		}
		if sym.Kind != model.SymbolFunction {
			continue
		}
		if seen[sym.ID] {
			continue
		}
		dup := false
		for _, item := range items {
			if item.Kind == model.SymbolFunction && item.File == sym.File && item.Name == sym.Name && item.Span == sym.Span {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		seen[sym.ID] = true
		items = append(items, e.callItemForSymbol(env, sym))
	}
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].File != items[j].File {
			return items[i].File < items[j].File
		}
		if items[i].Span.Start != items[j].Span.Start {
			return items[i].Span.Start < items[j].Span.Start
		}
		return items[i].Name < items[j].Name
	})
	return items, nil
}

// OutgoingCalls returns the calls made from the function at q. Only one layer
// is computed; callers expand the tree by issuing one request per item.
func (e *Engine) OutgoingCalls(ctx context.Context, q Query) ([]CallHierarchyCall, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, errors.New("analysis: call hierarchy: file not found in facts")
	}
	targets := e.callTargetFunctions(env, q)
	if len(targets) == 0 {
		return nil, nil
	}
	edges, err := e.outgoingEdges(ctx, targets[0])
	if err != nil {
		return nil, err
	}
	out := make([]CallHierarchyCall, 0, len(edges))
	for _, edge := range edges {
		out = append(out, CallHierarchyCall{Item: edge.item, FromFile: edge.fromFile, FromRanges: edge.ranges})
	}
	return out, nil
}

// IncomingCalls returns the callers of the function at q by streaming the
// by-name occurrence lookup, matching each candidate to its call site and
// verifying the resolved target entity. Overlay files are merged from their
// in-memory facts, never from the stale streamed rows.
func (e *Engine) IncomingCalls(ctx context.Context, q Query) ([]CallHierarchyCall, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, errors.New("analysis: call hierarchy: file not found in facts")
	}
	targets := e.callTargetFunctions(env, q)
	if len(targets) == 0 {
		return nil, nil
	}
	genBefore := e.facts.Generation()
	overlayFiles := make(map[model.FileID]bool)
	for _, id := range e.facts.AllFileIDs() {
		if _, ok := e.facts.Overlay(id); ok {
			overlayFiles[id] = true
		}
	}
	sitesByFile := make(map[model.FileID][]callSite)
	sitesFor := func(file model.FileID) []callSite {
		if sites, ok := sitesByFile[file]; ok {
			return sites
		}
		sites := e.callSitesInFile(file)
		sitesByFile[file] = sites
		return sites
	}
	macrosByFile := make(map[model.FileID][]macroInvocation)
	macrosFor := func(file model.FileID, fenv *queryEnv, sites []callSite) []macroInvocation {
		if macros, ok := macrosByFile[file]; ok {
			return macros
		}
		macros := e.macroInvocations(fenv, sites)
		macrosByFile[file] = macros
		return macros
	}
	envs := newFileEnvCache()
	seen := make(map[incomingDedup]bool)
	var edges []hierarchyEdge
	addEdge := func(callee model.Symbol, fenv *queryEnv, file model.FileID, site callSite, macros []macroInvocation) {
		fn, ok := fenv.view.enclosingFunction(site.callSpan.Start)
		if !ok || e.callSiteGuardInactive(fenv, site) {
			return
		}
		res := e.resolveCallSite(fenv, site)
		if res.macro || res.indirect || len(res.symbols) == 0 {
			return
		}
		matched := false
		for _, cand := range res.symbols {
			if fenv.sameEntity(cand, callee) {
				matched = true
				break
			}
		}
		if !matched {
			return
		}
		key := incomingDedup{file: file, callStart: site.callSpan.Start, callEnd: site.callSpan.End, caller: fn.ID, callee: callee.ID}
		if seen[key] {
			return
		}
		seen[key] = true
		annos := e.incomingAnnotations(ctx, fenv, fn, callee, site, res)
		if name := viaMacroFor(site, macros); name != "" {
			annos.viaMacro = name
		}
		edges = append(edges, hierarchyEdge{
			item:     e.callItemForSymbol(fenv, fn),
			symbol:   fn,
			hasSym:   true,
			fromFile: file,
			ranges:   []model.Span{site.callSpan},
			annos:    annos,
		})
	}
	for _, callee := range targets {
		ns := callee.NS
		if ns == model.NameSpaceNone {
			ns = model.NameSpaceOrdinary
		}
		cursor := index.OccurrenceCursor{}
		for {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			page, err := e.facts.OccurrencesByName(ctx, ns, callee.Name, defaultReferencePageSize, cursor)
			if err != nil {
				return nil, err
			}
			for _, occ := range page.Items {
				if occ.Kind == model.OccurrenceCall || occ.Name != callee.Name {
					continue
				}
				if overlayFiles[occ.File] {
					continue
				}
				fenv, ok := envs.get(e, occ.File)
				if !ok {
					continue
				}
				sites := sitesFor(occ.File)
				site, ok := findCallSiteByCallee(sites, occ.Span, callee.Name)
				if !ok {
					continue
				}
				addEdge(callee, fenv, occ.File, site, macrosFor(occ.File, fenv, sites))
			}
			if !page.Next.Valid {
				break
			}
			cursor = page.Next
		}
		for id := range overlayFiles {
			fenv, ok := envs.get(e, id)
			if !ok {
				continue
			}
			sites := sitesFor(id)
			macros := macrosFor(id, fenv, sites)
			for _, site := range sites {
				if site.name != callee.Name {
					continue
				}
				addEdge(callee, fenv, id, site, macros)
			}
		}
	}
	if e.facts.Generation() != genBefore {
		return nil, errors.New("analysis: call hierarchy: index generation changed during query")
	}
	merged := mergeHierarchyEdges(edges)
	out := make([]CallHierarchyCall, 0, len(merged))
	for _, edge := range merged {
		out = append(out, CallHierarchyCall{Item: edge.item, FromFile: edge.fromFile, FromRanges: edge.ranges})
	}
	return out, nil
}

// incomingDedup deduplicates a call site processed for more than one target
// entity (overlapping overload sets).
type incomingDedup struct {
	file      model.FileID
	callStart uint32
	callEnd   uint32
	caller    model.SymbolID
	callee    model.SymbolID
}

// findCallSiteByCallee finds the call site whose callee name token is span.
func findCallSiteByCallee(sites []callSite, span model.Span, name string) (callSite, bool) {
	for _, site := range sites {
		if site.calleeSpan == span && site.name == name {
			return site, true
		}
	}
	return callSite{}, false
}

// macroInvocation is a call expression whose callee resolves to a macro:
// v1 does not expand it, but calls nested in its argument region are annotated
// "via macro NAME" (design B.3).
type macroInvocation struct {
	span model.Span
	name string
}

// macroInvocations identifies the macro-invocation call expressions of a file
// from the same visibility lookup the resolver uses.
func (e *Engine) macroInvocations(env *queryEnv, sites []callSite) []macroInvocation {
	out := make([]macroInvocation, 0)
	for _, site := range sites {
		cands := env.macroCandidates(site.name, site.calleeSpan.Start)
		if len(cands) == 0 {
			continue
		}
		out = append(out, macroInvocation{span: site.callSpan, name: cands[0].macro.Name})
	}
	return out
}

// viaMacroFor returns the innermost macro invocation strictly enclosing site.
func viaMacroFor(site callSite, invocations []macroInvocation) string {
	name := ""
	best := uint32(0)
	for _, inv := range invocations {
		if inv.span == site.callSpan {
			continue
		}
		if site.callSpan.Start < inv.span.Start || site.callSpan.End > inv.span.End {
			continue
		}
		l := inv.span.Len()
		if name == "" || l < best {
			name = inv.name
			best = l
		}
	}
	return name
}

// hierarchyEdge is one resolved, grouped call edge. It keeps the target
// symbol for the tree helper; only the exported CallHierarchyCall is part of
// the LSP-facing surface.
type hierarchyEdge struct {
	item     CallHierarchyItem
	symbol   model.Symbol
	hasSym   bool
	fromFile model.FileID
	ranges   []model.Span
	annos    callAnnotations
}

// outgoingEdges resolves every call site inside caller's body and groups the
// results by target entity. The grouping key is the target symbol so repeated
// calls collapse into one item with multiple FromRanges.
func (e *Engine) outgoingEdges(ctx context.Context, caller model.Symbol) ([]hierarchyEdge, error) {
	fenv, ok := e.newEnv(caller.File)
	if !ok {
		return nil, nil
	}
	sites := e.callSitesInFile(caller.File)
	macros := e.macroInvocations(fenv, sites)
	edges := make([]hierarchyEdge, 0)
	for _, site := range sites {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fn, ok := fenv.view.enclosingFunction(site.callSpan.Start)
		if !ok || !fenv.sameEntity(fn, caller) {
			continue
		}
		if e.callSiteGuardInactive(fenv, site) {
			continue
		}
		res := e.resolveCallSite(fenv, site)
		if res.macro {
			continue
		}
		if res.indirect {
			annos := callAnnotations{}
			if res.ambiguous > 1 {
				annos.ambiguous = res.ambiguous
			}
			annos.guard = e.callSiteGuardLabel(fenv, site)
			if name := viaMacroFor(site, macros); name != "" {
				annos.viaMacro = name
			}
			edges = append(edges, hierarchyEdge{
				item:     e.indirectHierarchyItem(site, res),
				fromFile: caller.File,
				ranges:   []model.Span{site.callSpan},
				annos:    annos,
			})
			continue
		}
		if len(res.symbols) == 0 {
			continue
		}
		for _, callee := range res.symbols {
			item := e.callItemForSymbol(fenv, callee)
			annos := e.outgoingAnnotations(ctx, fenv, caller, callee, site, res)
			if name := viaMacroFor(site, macros); name != "" {
				annos.viaMacro = name
			}
			edges = append(edges, hierarchyEdge{
				item:     item,
				symbol:   callee,
				hasSym:   true,
				fromFile: caller.File,
				ranges:   []model.Span{site.callSpan},
				annos:    annos,
			})
		}
	}
	return mergeHierarchyEdges(edges), nil
}

// callSitesInFile reconstructs the call sites of one file from its persisted
// occurrence facts. A call site is an OccurrenceCall plus the callee name
// occurrence: the left-most name occurrence of the call expression, skipping
// occurrences inside nested call expressions (they belong to the inner call).
// Member accesses inside arguments are therefore not mistaken for the callee.
func (e *Engine) callSitesInFile(file model.FileID) []callSite {
	facts, ok := e.factsFor(file)
	if !ok {
		return nil
	}
	occs := facts.Occurrences
	if len(occs) == 0 {
		return nil
	}
	callSpans := make([]model.Span, 0, 8)
	for i := range occs {
		if occs[i].Kind == model.OccurrenceCall && occs[i].Span.Valid() {
			callSpans = append(callSpans, occs[i].Span)
		}
	}
	if len(callSpans) == 0 {
		return nil
	}
	sites := make([]callSite, 0, len(callSpans))
	for i := range occs {
		call := occs[i]
		if call.Kind != model.OccurrenceCall || !call.Span.Valid() {
			continue
		}
		chosen := -1
		for j := range occs {
			occ := occs[j]
			if occ.Kind != model.OccurrenceIdent && occ.Kind != model.OccurrenceMember {
				continue
			}
			if occ.Span.Start < call.Span.Start || occ.Span.End > call.Span.End {
				continue
			}
			if inNestedCall(call.Span, occ.Span, callSpans) {
				continue
			}
			// The callee's name token is the first name occurrence of the
			// call expression. Choosing the left-most one keeps a member
			// access inside an argument (f(obj.m)) from stealing the callee.
			if chosen < 0 || occ.Span.Start < occs[chosen].Span.Start ||
				(occ.Span.Start == occs[chosen].Span.Start && occ.Span.End < occs[chosen].Span.End) {
				chosen = j
			}
		}
		if chosen < 0 {
			continue
		}
		callee := occs[chosen]
		sites = append(sites, callSite{
			file:       file,
			callSpan:   call.Span,
			calleeSpan: callee.Span,
			name:       callee.Name,
			kind:       callee.Kind,
			ns:         callee.NS,
			args:       call.Args,
			guard:      callee.Guard,
		})
	}
	sort.SliceStable(sites, func(i, j int) bool {
		if sites[i].callSpan.Start != sites[j].callSpan.Start {
			return sites[i].callSpan.Start < sites[j].callSpan.Start
		}
		return sites[i].calleeSpan.Start < sites[j].calleeSpan.Start
	})
	return sites
}

// inNestedCall reports whether occ sits inside a call span strictly nested
// within call: such an occurrence belongs to the inner call.
func inNestedCall(call, occ model.Span, calls []model.Span) bool {
	for _, nested := range calls {
		if nested == call {
			continue
		}
		if nested.Start >= call.Start && nested.End <= call.End &&
			occ.Start >= nested.Start && occ.End <= nested.End {
			return true
		}
	}
	return false
}

// callSite is one syntactic call site together with the callee occurrence
// that identifies its target.
type callSite struct {
	file       model.FileID
	callSpan   model.Span
	calleeSpan model.Span
	name       string
	kind       model.OccurrenceKind
	ns         model.NameSpace
	args       uint16
	guard      model.GuardID
}

// callResolution is the cached, annotated-agnostic outcome of resolving one
// call site's callee.
type callResolution struct {
	macro         bool
	symbols       []model.Symbol
	ambiguous     int
	indirect      bool
	indirectLabel string
}

// resolveCallSite resolves the callee through the shared use-site target
// resolution (targetAt, the same path hover/definition take). Results are
// cached in the bounded, generation-keyed edge LRU. Overlay files bypass the
// cache because their content can change without an index generation bump.
func (e *Engine) resolveCallSite(env *queryEnv, site callSite) callResolution {
	if _, overlay := e.facts.Overlay(site.file); overlay || e.callEdges == nil {
		return e.resolveCallSiteUncached(env, site)
	}
	key := callEdgeKey{
		file:       site.file,
		start:      site.calleeSpan.Start,
		end:        site.calleeSpan.End,
		name:       site.name,
		ns:         site.ns,
		kind:       site.kind,
		args:       site.args,
		generation: e.facts.Generation(),
	}
	if res, ok := e.callEdges.get(key); ok {
		return res
	}
	res := e.resolveCallSiteUncached(env, site)
	e.callEdges.put(key, res)
	return res
}

// resolveCallSiteUncached is the cache-free resolution body.
func (e *Engine) resolveCallSiteUncached(env *queryEnv, site callSite) callResolution {
	ts := e.targetAt(env, Query{File: site.file, Offset: site.calleeSpan.Start})
	if len(ts.macroCands) > 0 || len(ts.macros) > 0 {
		return callResolution{macro: true}
	}
	for _, sym := range ts.symbols {
		if sym.Kind == model.SymbolMacro {
			return callResolution{macro: true}
		}
	}
	call := &callInfo{arity: int(site.args), known: true}
	syms := filterTargetSymbolsByCall(ts.symbols, call)
	out := make([]model.Symbol, 0, len(syms))
	for _, sym := range syms {
		if sym.Kind != model.SymbolFunction {
			continue
		}
		dup := false
		for _, kept := range out {
			if env.sameEntity(kept, sym) {
				dup = true
				break
			}
		}
		if dup {
			continue
		}
		out = append(out, sym)
	}
	if len(out) > 0 {
		res := callResolution{symbols: out}
		if len(out) > 1 {
			res.ambiguous = len(out)
		}
		return res
	}
	for _, sym := range syms {
		if typeLooksCallable(sym.Type) {
			return callResolution{indirect: true, indirectLabel: "indirect (function pointer, not resolved)"}
		}
	}
	if site.kind == model.OccurrenceMember {
		return callResolution{indirect: true, indirectLabel: "indirect (member call, not resolved)"}
	}
	return callResolution{}
}

// callTargetFunctions returns the distinct function entities the cursor at q
// resolves to (macros and non-callable targets yield none).
func (e *Engine) callTargetFunctions(env *queryEnv, q Query) []model.Symbol {
	ts := e.targetAt(env, q)
	out := make([]model.Symbol, 0, len(ts.symbols))
	for _, sym := range ts.symbols {
		if sym.Kind != model.SymbolFunction {
			continue
		}
		dup := false
		for _, kept := range out {
			if env.sameEntity(kept, sym) {
				dup = true
				break
			}
		}
		if !dup {
			out = append(out, sym)
		}
	}
	return out
}

// callItemForSymbol builds the base hierarchy item for a function symbol.
func (e *Engine) callItemForSymbol(env *queryEnv, sym model.Symbol) CallHierarchyItem {
	span := sym.Span
	sel := sym.NameSpan
	if !span.Valid() {
		span = sel
	}
	if !sel.Valid() {
		sel = span
	}
	return CallHierarchyItem{
		Name:          sym.Name,
		Kind:          sym.Kind,
		File:          sym.File,
		Span:          span,
		SelectionSpan: sel,
		Detail:        e.callSymbolDetail(env, sym),
	}
}

// macroHierarchyItem builds the unsupported-expansion placeholder (design
// B.3): the macro is visible in the hierarchy but its expansion is not
// modelled, so it has no edges.
func (e *Engine) macroHierarchyItem(env *queryEnv, name string, file model.FileID, span, sel model.Span, guard model.GuardID) CallHierarchyItem {
	detail := "macro; expand not supported"
	if g := e.guardLabel(env, file, guard); g != "" {
		detail = g + " " + detail
	}
	return CallHierarchyItem{
		Name:          name,
		Kind:          model.SymbolMacro,
		File:          file,
		Span:          span,
		SelectionSpan: sel,
		Detail:        detail,
	}
}

// indirectHierarchyItem is the non-drillable placeholder shown for a call
// whose target is not resolved (function pointer or member dispatch, design
// B.3). Its name and span are the callee expression's, so the client can show
// that the call exists without expanding it.
func (e *Engine) indirectHierarchyItem(site callSite, res callResolution) CallHierarchyItem {
	label := res.indirectLabel
	if label == "" {
		label = "indirect (not resolved)"
	}
	return CallHierarchyItem{
		Name:          site.name,
		Kind:          model.SymbolFunction,
		File:          site.file,
		Span:          site.calleeSpan,
		SelectionSpan: site.calleeSpan,
		Detail:        label,
	}
}

// callSymbolDetail is the base detail: optional guard prefix plus
// "file::qualifiedName" (design B.2 template).
func (e *Engine) callSymbolDetail(env *queryEnv, sym model.Symbol) string {
	name := sym.QualifiedName
	if name == "" {
		name = sym.Name
	}
	base := name
	if facts, ok := e.factsFor(sym.File); ok && facts.Path != "" {
		base = filepath.Base(facts.Path) + "::" + name
	}
	if g := e.guardLabel(env, sym.File, sym.Guard); g != "" {
		base = g + " " + base
	}
	return base
}

// guardLabel renders the guard state annotation for a guard region. Active
// and unguarded sites need no annotation (D38 honesty: only deviations are
// surfaced, and unknown is never silently treated as active).
func (e *Engine) guardLabel(env *queryEnv, file model.FileID, g model.GuardID) string {
	if g == model.NoGuard || g < 0 {
		return ""
	}
	state, _, known := env.guardState(file, g)
	if known && state == model.GuardActive {
		return ""
	}
	cond := ""
	if facts, ok := e.factsFor(file); ok && int(g) < len(facts.Guards) {
		cond = facts.Guards[int(g)].CondText
	}
	if cond == "" {
		cond = fmt.Sprintf("guard %d", g)
	}
	label := "[guard: " + cond
	switch {
	case !known || state == model.GuardUnknown:
		label += " (unknown)"
	case state == model.GuardInactive:
		label += " (inactive)"
	}
	return label + "]"
}

// callSiteGuardInactive reports whether a call site sits in a guard branch
// known to be inactive; such edges are not produced at all.
func (e *Engine) callSiteGuardInactive(env *queryEnv, site callSite) bool {
	state, _, known := env.guardState(site.file, site.guard)
	return known && state == model.GuardInactive
}

// callSiteGuardLabel renders the call site's guard annotation (inactive sites
// are dropped before this is called).
func (e *Engine) callSiteGuardLabel(env *queryEnv, site callSite) string {
	return e.guardLabel(env, site.file, site.guard)
}

// outgoingAnnotations derives the honest edge labels for caller -> callee.
func (e *Engine) outgoingAnnotations(ctx context.Context, env *queryEnv, caller, callee model.Symbol, site callSite, res callResolution) callAnnotations {
	a := callAnnotations{}
	if env.sameEntity(caller, callee) {
		a.recursive = true
	}
	if res.ambiguous > 1 {
		a.ambiguous = res.ambiguous
	}
	a.guard = e.callSiteGuardLabel(env, site)
	if !a.recursive && e.functionCallsFunction(ctx, callee, caller) {
		a.mutualWith = caller.Name
	}
	return a
}

// incomingAnnotations derives the honest edge labels for caller -> callee when
// the item being described is the caller.
func (e *Engine) incomingAnnotations(ctx context.Context, env *queryEnv, caller, callee model.Symbol, site callSite, res callResolution) callAnnotations {
	a := callAnnotations{}
	if env.sameEntity(caller, callee) {
		a.recursive = true
	}
	if res.ambiguous > 1 {
		a.ambiguous = res.ambiguous
	}
	a.guard = e.callSiteGuardLabel(env, site)
	if !a.recursive && e.functionCallsFunction(ctx, callee, caller) {
		a.mutualWith = callee.Name
	}
	return a
}

// functionCallsFunction reports whether from's body calls to. It is used for
// the v1 two-function mutual-recursion annotation (design B.2) and memoized in
// the generation-keyed pair cache. Only one call layer is scanned; no graph is
// retained.
func (e *Engine) functionCallsFunction(ctx context.Context, from, to model.Symbol) bool {
	if from.ID == 0 || to.ID == 0 {
		return false
	}
	generation := e.facts.Generation()
	key := callPairKey{from: from.ID, to: to.ID, generation: generation}
	if e.callPairs != nil {
		if v, ok := e.callPairs.get(key); ok {
			return v
		}
	}
	found := false
	fenv, ok := e.newEnv(from.File)
	if ok {
		for _, site := range e.callSitesInFile(from.File) {
			if ctx.Err() != nil {
				return false
			}
			fn, ok := fenv.view.enclosingFunction(site.callSpan.Start)
			if !ok || !fenv.sameEntity(fn, from) {
				continue
			}
			if e.callSiteGuardInactive(fenv, site) {
				continue
			}
			res := e.resolveCallSite(fenv, site)
			if res.macro || res.indirect {
				continue
			}
			for _, cand := range res.symbols {
				if fenv.sameEntity(cand, to) {
					found = true
					break
				}
			}
			if found {
				break
			}
		}
	}
	if e.callPairs != nil {
		e.callPairs.put(key, found)
	}
	return found
}

// mergeHierarchyEdges groups repeated call sites of the same item and applies
// the merged annotations to the item detail.
func mergeHierarchyEdges(edges []hierarchyEdge) []hierarchyEdge {
	type groupKey struct {
		file      model.FileID
		id        model.SymbolID
		indirect  bool
		spanStart uint32
		name      string
	}
	groups := make(map[groupKey]*hierarchyEdge)
	order := make([]groupKey, 0, len(edges))
	for i := range edges {
		edge := &edges[i]
		key := groupKey{file: edge.item.File, name: edge.item.Name}
		if edge.hasSym {
			key.id = edge.symbol.ID
		} else {
			key.indirect = true
			key.spanStart = edge.item.Span.Start
		}
		group, ok := groups[key]
		if !ok {
			groups[key] = edge
			order = append(order, key)
			continue
		}
		group.ranges = append(group.ranges, edge.ranges...)
		group.annos.merge(edge.annos)
	}
	out := make([]hierarchyEdge, 0, len(order))
	for _, key := range order {
		group := groups[key]
		group.ranges = mergeRanges(group.ranges)
		group.item.Detail = group.annos.apply(group.item.Detail)
		out = append(out, *group)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].item.File != out[j].item.File {
			return out[i].item.File < out[j].item.File
		}
		if out[i].item.Span.Start != out[j].item.Span.Start {
			return out[i].item.Span.Start < out[j].item.Span.Start
		}
		if out[i].item.Name != out[j].item.Name {
			return out[i].item.Name < out[j].item.Name
		}
		return out[i].item.Span.Start < out[j].item.Span.Start
	})
	return out
}

// mergeRanges deduplicates and orders call-site spans.
func mergeRanges(ranges []model.Span) []model.Span {
	if len(ranges) <= 1 {
		return ranges
	}
	sort.SliceStable(ranges, func(i, j int) bool {
		if ranges[i].Start != ranges[j].Start {
			return ranges[i].Start < ranges[j].Start
		}
		return ranges[i].End < ranges[j].End
	})
	out := ranges[:0]
	for _, r := range ranges {
		if n := len(out); n > 0 && out[n-1] == r {
			continue
		}
		out = append(out, r)
	}
	return out
}
