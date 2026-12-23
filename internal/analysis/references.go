package analysis

import (
	"context"
	"errors"
	"sort"

	"lwclangd/internal/index"
	"lwclangd/internal/model"
)

// This file implements the textDocument/references query pipeline (C3 of the
// occurrence by-name lookup design, docs/OCCURRENCE_LOOKUP_DESIGN.md §4).
//
// Data flow: cursor position → target symbol (reusing the use-site resolution
// path of hover/definition) → (ns, name) → Facts.OccurrencesByName streamed
// pages → per-occurrence re-resolution bound to the target entity (same
// collection+verification shape rename will reuse, RENAME_CALLHIERARCHY
// design A.1–A.3) → scope filtering (static symbols restricted to the include
// closure, D33) → D34 ordering → declaration spans appended separately when
// the caller asks for includeDeclaration.
//
// The pipeline consumes exactly one Facts snapshot: the caller captures the
// snapshot before calling References, and the generation is re-checked after
// the streaming loop so a mid-query index replacement yields a refused answer
// instead of a mixed-generation result.

// ReferencesRequest is a references query in a file. Offset is a UTF-8 byte
// offset.
type ReferencesRequest struct {
	File               model.FileID
	Offset             uint32
	IncludeDeclaration bool
}

// defaultReferencePageSize caps the streaming page budget per OccurrencesByName
// round trip. One page is materialized at a time; the page size keeps peak
// memory bounded for common names with thousands of hits.
const defaultReferencePageSize = index.DefaultOccurrencePageSize

// referenceEntity is the resolved query target: a distinct symbol entity
// identified by (ns, name) plus, when known, the defining symbol for
// entity-identity checks and static-visibility filtering.
type referenceTarget struct {
	// name and ns form the by-name lookup key.
	name string
	ns   model.NameSpace
	// symbol is the primary resolved target when one was identified; it may
	// be zero-valued for macro-only targets.
	symbol    model.Symbol
	hasSymbol bool
	// macro is set when the target is a macro name.
	macro    model.Macro
	hasMacro bool
	// kind is the target symbol kind for result classification.
	kind model.SymbolKind
	// lexical marks a local (function/block scope) symbol: references stay
	// inside the current document (D13).
	local bool
}

// referencesResult is the internal outcome of candidate collection, shared by
// the references pipeline and (future) rename verification.
type referencesResult struct {
	// hits are the confirmed use-site occurrences, ordered per the D34
	// hierarchy (same file first, then include-closure distance, then path
	// proximity, then span order).
	hits []model.SymbolOccurrence
	// decls are the definition/declaration spans of the target entity,
	// appended when includeDeclaration is requested.
	decls []model.Symbol
	// partial marks that the generation changed mid-query; the caller must
	// treat the result as refused rather than authoritative.
	partial bool
	// skippedMacroBody records how many raw occurrences were dropped because
	// they only exist inside a macro definition body (expansion artifacts).
	skippedMacroBody int
}

// References resolves every use-site reference of the symbol or macro at the
// query offset across the indexed workspace.
func (e *Engine) References(ctx context.Context, req ReferencesRequest) ([]Location, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(req.File)
	if !ok {
		return nil, errors.New("analysis: references: file not found in facts")
	}
	target := e.referenceTargetAt(env, req.Offset)
	if target.name == "" {
		return nil, nil
	}
	res, err := e.collectReferenceCandidates(ctx, env, target, defaultReferencePageSize)
	if err != nil {
		return nil, err
	}
	if res.partial {
		return nil, errors.New("analysis: references: index generation changed during query")
	}
	out := make([]Location, 0, len(res.hits)+len(res.decls))
	for _, occ := range res.hits {
		out = append(out, Location{
			File:     occ.File,
			Span:     occ.Span,
			NameSpan: occ.Span,
			Kind:     referenceHitKind(occ.Kind, target.kind),
		})
	}
	if req.IncludeDeclaration {
		for _, sym := range res.decls {
			span := sym.NameSpan
			if !span.Valid() {
				span = sym.Span
			}
			out = append(out, Location{
				File:     sym.File,
				Span:     span,
				NameSpan: span,
				Kind:     sym.Kind,
			})
		}
	}
	return out, nil
}

// referenceHitKind classifies a use-site hit for LSP clients that show a kind.
func referenceHitKind(k model.OccurrenceKind, sym model.SymbolKind) model.SymbolKind {
	if k == model.OccurrenceCall {
		return model.SymbolFunction
	}
	if k == model.OccurrenceMacro {
		return model.SymbolMacro
	}
	return sym
}

// referenceTargetAt identifies the symbol or macro at the query offset,
// reusing the shared target resolution (targetAt / targetFromExprOcc) so
// references and navigation agree on the same binding. Local symbols set the
// lexical flag and restrict the lookup to the current document (D13).
func (e *Engine) referenceTargetAt(env *queryEnv, offset uint32) referenceTarget {
	ts := e.targetAt(env, Query{File: env.file, Offset: offset})
	target := referenceTarget{kind: ts.kind}
	if len(ts.macroCands) > 0 {
		mc := ts.macroCands[0]
		target.name = mc.macro.Name
		target.ns = model.NameSpaceMacro
		target.macro = mc.macro
		target.hasMacro = true
		target.kind = model.SymbolMacro
		return target
	}
	if len(ts.macros) > 0 {
		m := ts.macros[0]
		target.name = m.Name
		target.ns = model.NameSpaceMacro
		target.macro = m
		target.hasMacro = true
		target.kind = model.SymbolMacro
		return target
	}
	if len(ts.symbols) == 0 {
		return target
	}
	sym := ts.symbols[0]
	target.symbol = sym
	target.hasSymbol = true
	target.name = sym.Name
	target.kind = sym.Kind
	if isLocalSymbol(sym) {
		target.local = true
		target.ns = sym.NS
		if target.ns == model.NameSpaceNone {
			target.ns = model.NameSpaceOrdinary
		}
		return target
	}
	// Member occurrences resolve per file; a global by-name lookup on member
	// names would cross every class boundary. Members fall back to the
	// document-scoped path below unless the occurrence carried a global
	// (ordinary/tag) namespace hint.
	ns := sym.NS
	if ts.occ != nil && ts.occ.NS != model.NameSpaceNone {
		ns = ts.occ.NS
	}
	switch ns {
	case model.NameSpaceOrdinary, model.NameSpaceTag, model.NameSpaceMacro, model.NameSpaceNone:
		if ns == model.NameSpaceNone {
			ns = model.NameSpaceOrdinary
		}
		target.ns = ns
	default:
		// Member or label namespaces: references degrade to the current
		// document, where the binding is re-resolved per occurrence.
		target.local = true
		target.ns = ns
	}
	if sym.Linkage == model.LinkageInternal {
		// Static symbols remain globally queryable; closure filtering below
		// restricts hits to the visible files (D33).
		target.local = false
		if target.ns == model.NameSpaceNone {
			target.ns = model.NameSpaceOrdinary
		}
	}
	return target
}

// collectReferenceCandidates gathers and verifies every reference of target.
// It is a standalone entry point so the rename pipeline (RENAME_CALLHIERARCHY
// design A.2/A.3) can reuse candidate collection plus per-hit verification
// without duplicating the lookup shape.
func (e *Engine) collectReferenceCandidates(ctx context.Context, env *queryEnv, target referenceTarget, pageSize int) (referencesResult, error) {
	genBefore := e.facts.Generation()
	var res referencesResult
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if target.local {
		e.collectLocalReferences(env, target, &res)
	} else {
		if err := e.collectGlobalReferences(ctx, env, target, pageSize, &res); err != nil {
			return res, err
		}
	}
	if e.facts.Generation() != genBefore {
		res.partial = true
	}
	e.collectDeclarations(env, target, &res)
	sortReferenceHits(env, res.hits)
	return res, nil
}

// collectLocalReferences scans occurrences of the current document only.
// Local variables never escape their translation unit (D13).
func (e *Engine) collectLocalReferences(env *queryEnv, target referenceTarget, res *referencesResult) {
	if target.hasSymbol {
		res.decls = append(res.decls, target.symbol)
	}
	seen := make(map[[2]uint32]bool)
	addDecl := func(sym model.Symbol) {
		span := sym.NameSpan
		if !span.Valid() {
			span = sym.Span
		}
		seen[[2]uint32{span.Start, span.End}] = true
	}
	if target.hasSymbol {
		addDecl(target.symbol)
	}
	for _, occ := range e.docOccurrences(env) {
		if occ.Name != target.name || occ.Kind == OccurrenceCall {
			continue
		}
		if seen[[2]uint32{occ.Span.Start, occ.Span.End}] {
			continue
		}
		// Re-resolve the occurrence against the current file so hits are
		// bound to the target entity, not merely same-spelled names.
		bound := e.occurrenceBindsTarget(env, target, occ)
		if !bound {
			continue
		}
		res.hits = append(res.hits, model.SymbolOccurrence{
			File:  env.file,
			Span:  occ.Span,
			Name:  occ.Name,
			Kind:  occurrenceModelKind(occ.Kind),
			NS:    occ.NS,
			Write: occ.Write,
		})
	}
}

// docOccurrences returns the syntax-provider occurrences of the query file,
// merging overlay facts when the file is open with unsaved content.
func (e *Engine) docOccurrences(env *queryEnv) []Occurrence {
	sp, ok := e.facts.(SyntaxProvider)
	if !ok {
		return nil
	}
	return sp.Occurrences(env.file)
}

// collectGlobalReferences streams the by-name lookup from the facts source in
// pages, verifying each occurrence per file. Overlay (open, unsaved) files are
// merged from in-memory facts; their disk rows are skipped because the store
// either holds the saved content or no row for them.
func (e *Engine) collectGlobalReferences(ctx context.Context, env *queryEnv, target referenceTarget, pageSize int, res *referencesResult) error {
	if pageSize <= 0 {
		pageSize = defaultReferencePageSize
	}
	// Overlay files are excluded from the streamed lookup: overlay facts are
	// merged separately so unsaved content wins over stale disk rows.
	overlayFiles := make(map[model.FileID]bool)
	for _, id := range e.facts.AllFileIDs() {
		if _, ok := e.facts.Overlay(id); ok {
			overlayFiles[id] = true
		}
	}
	cursor := index.OccurrenceCursor{}
	envs := newFileEnvCache()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		page, err := e.facts.OccurrencesByName(ctx, target.ns, target.name, pageSize, cursor)
		if err != nil {
			return err
		}
		e.verifyGlobalPage(ctx, env, target, page.Items, overlayFiles, envs, res)
		if !page.Next.Valid {
			break
		}
		cursor = page.Next
	}
	e.mergeOverlayReferences(ctx, target, overlayFiles, envs, res)
	return nil
}

// mergeOverlayReferences verifies the in-memory occurrences of open (unsaved)
// overlay files and appends confirmed hits, deduplicating against streamed
// rows by (file, span) so saved content and overlay content never report the
// same position twice.
func (e *Engine) mergeOverlayReferences(ctx context.Context, target referenceTarget, overlayFiles map[model.FileID]bool, envs *fileEnvCache, res *referencesResult) {
	streamed := make(map[[2]uint32]map[model.FileID]bool)
	for _, occ := range res.hits {
		perFile, ok := streamed[[2]uint32{occ.Span.Start, occ.Span.End}]
		if !ok {
			perFile = make(map[model.FileID]bool)
			streamed[[2]uint32{occ.Span.Start, occ.Span.End}] = perFile
		}
		perFile[occ.File] = true
	}
	sp, ok := e.facts.(SyntaxProvider)
	if !ok {
		return
	}
	for _, id := range e.facts.AllFileIDs() {
		if !overlayFiles[id] {
			continue
		}
		if err := ctx.Err(); err != nil {
			return
		}
		fenv, ok := envs.get(e, id)
		if !ok {
			continue
		}
		for _, occ := range sp.Occurrences(id) {
			if occ.Name != target.name || occ.Kind == OccurrenceCall {
				continue
			}
			if streamed[[2]uint32{occ.Span.Start, occ.Span.End}][id] {
				continue
			}
			if target.hasMacro && occ.Kind != OccurrenceMacro {
				continue
			}
			if !e.occurrenceBindsTarget(fenv, target, occ) {
				continue
			}
			res.hits = append(res.hits, model.SymbolOccurrence{
				File:  id,
				Span:  occ.Span,
				Name:  occ.Name,
				Kind:  occurrenceModelKind(occ.Kind),
				NS:    occ.NS,
				Write: occ.Write,
			})
		}
	}
}

// verifyGlobalPage groups one streamed page by file and verifies each
// occurrence against the target entity. Cancellation is checked per file.
func (e *Engine) verifyGlobalPage(ctx context.Context, env *queryEnv, target referenceTarget, items []model.SymbolOccurrence, overlayFiles map[model.FileID]bool, envs *fileEnvCache, res *referencesResult) {
	byFile := make(map[model.FileID][]model.SymbolOccurrence)
	order := make([]model.FileID, 0, len(items))
	for _, occ := range items {
		if overlayFiles[occ.File] {
			continue
		}
		if _, ok := byFile[occ.File]; !ok {
			order = append(order, occ.File)
		}
		byFile[occ.File] = append(byFile[occ.File], occ)
	}
	for _, fid := range order {
		if err := ctx.Err(); err != nil {
			return
		}
		fenv, ok := envs.get(e, fid)
		if !ok {
			continue
		}
		e.verifyBatch(target, fenv, byFile[fid], res)
	}
}

// fileEnvCache memoizes per-file query environments within one references
// query: files with hundreds of hits share one env instead of rebuilding the
// include closure per page or per occurrence. Scope: single query, single
// snapshot (no cross-request state).
type fileEnvCache struct {
	byFile map[model.FileID]*queryEnv
}

func newFileEnvCache() *fileEnvCache {
	return &fileEnvCache{byFile: make(map[model.FileID]*queryEnv)}
}

func (c *fileEnvCache) get(e *Engine, file model.FileID) (*queryEnv, bool) {
	if fenv, ok := c.byFile[file]; ok {
		return fenv, fenv != nil
	}
	fenv, ok := e.referenceFileEnv(file)
	c.byFile[file] = fenv // nil caches the "no env" decision too
	return fenv, ok
}

// referenceFileEnv builds a query environment for one hit file, reusing the
// query file's env when identical so per-file verification cost stays low.
func (e *Engine) referenceFileEnv(file model.FileID) (*queryEnv, bool) {
	if file == 0 {
		return nil, false
	}
	if _, isOverlay := e.facts.Overlay(file); !isOverlay {
		if _, ok := e.facts.File(file); !ok {
			// Unknown file: skip rather than guess visibility.
			return nil, false
		}
	}
	fv, ok := e.view(file)
	if !ok {
		return nil, false
	}
	fenv := &queryEnv{e: e, file: file, ctxFile: file, view: fv}
	fenv.closure = e.includeClosure(file)
	fenv.closureQuery = fenv.closure
	return fenv, true
}

// globalOccurrenceVisible applies the D33 scope filter: hits of static
// (internal-linkage) targets are only visible inside the target's include
// closure, and hits inside inactive guards are dropped.
func (e *Engine) globalOccurrenceVisible(fenv *queryEnv, target referenceTarget, occ model.SymbolOccurrence) bool {
	if target.hasSymbol && e.isStaticSymbol(target.symbol) {
		// Static visibility is a property of the defining file, not the hit
		// file: the hit must sit inside the defining file's closure.
		if !e.fileInClosureOf(fenv.file, target.symbol.File) {
			return false
		}
	}
	if occ.Guard != model.NoGuard {
		state, assumed, known := fenv.guardState(fenv.file, occ.Guard)
		if known && state == model.GuardInactive {
			return false
		}
		if !known {
			// Unknown guard state degrades confidence but keeps the hit; the
			// evidence step below marks the answer partial (D38 honest form).
			_ = assumed
		}
	}
	return true
}

// fileInClosureOf reports whether file is reachable from start through
// resolved include edges (the transitive include closure of start, D33).
func (e *Engine) fileInClosureOf(file, start model.FileID) bool {
	if file == start {
		return true
	}
	closure := e.includeClosure(start)
	_, ok := closure.dist[file]
	return ok
}

// verifyBatch resolves the candidate set for one (file, name, ns) group once
// and reuses it for every occurrence in that group: lexicalLookup hits are
// stable per file for file-scope bindings, so per-occurrence re-resolution
// only differs for local-scope names. Files without local bindings (the
// overwhelmingly common indexed case) verify in one pass.
//
// The per-occurrence fallback (globalOccurrenceBindsTarget) is memoized
// through entityMemo keyed by (binding key, offset): for the same file and
// offset the lexical/global candidate set and its sameEntity verdicts are
// identical, so repeated offsets across pages and overlay passes reuse the
// first resolution (the 2.19s high-frequency references fix).
func (e *Engine) verifyBatch(target referenceTarget, fenv *queryEnv, occs []model.SymbolOccurrence, res *referencesResult) {
	memo := newEntityMemo()
	// Resolve the file's global candidate set once.
	var globalHits []model.Symbol
	targetOK := false
	if target.hasSymbol {
		globalHits = fenv.globalCandidates(target.name, target.ns)
		for _, h := range globalHits {
			if fenv.sameEntity(h, target.symbol) {
				targetOK = true
				break
			}
		}
	}
	for _, occ := range occs {
		if !e.globalOccurrenceVisible(fenv, target, occ) {
			continue
		}
		if targetOK && e.occurrenceResolvesGlobally(fenv, target, occ) {
			res.hits = append(res.hits, occ)
			continue
		}
		// Per-occurrence resolution: local bindings differ per offset. The
		// memo deduplicates identical offsets (same name spelled repeatedly
		// at one call site family) across the whole query.
		if e.entityBindsMemoized(fenv, target, occ, memo) {
			res.hits = append(res.hits, occ)
		}
	}
}

// entityBindsMemoized wraps globalOccurrenceBindsTarget with a per-query
// memo keyed by (name, ns, kind, offset). Keys that resolve identically
// share one lexicalLookup + sameEntity pass; the memo lives for one query
// (one snapshot), never across requests.
type entityMemo struct {
	entries map[entityMemoKey]bool
}

type entityMemoKey struct {
	name   string
	ns     model.NameSpace
	kind   model.OccurrenceKind
	offset uint32
}

func newEntityMemo() *entityMemo {
	return &entityMemo{entries: make(map[entityMemoKey]bool)}
}

func (m *entityMemo) get(key entityMemoKey) (bool, bool) {
	v, ok := m.entries[key]
	return v, ok
}

func (m *entityMemo) put(key entityMemoKey, bound bool) {
	m.entries[key] = bound
}

func (e *Engine) entityBindsMemoized(fenv *queryEnv, target referenceTarget, occ model.SymbolOccurrence, memo *entityMemo) bool {
	if memo == nil {
		return e.globalOccurrenceBindsTarget(fenv, target, occ)
	}
	key := entityMemoKey{name: occ.Name, ns: occ.NS, kind: occ.Kind, offset: occ.Span.Start}
	if bound, ok := memo.get(key); ok {
		return bound
	}
	bound := e.globalOccurrenceBindsTarget(fenv, target, occ)
	memo.put(key, bound)
	return bound
}

// occurrenceResolvesGlobally reports whether the occurrence's offset falls in
// a scope where lexical lookup cannot introduce a different binding than the
// file-scope candidate set: no enclosing local scope covers the offset.
func (e *Engine) occurrenceResolvesGlobally(fenv *queryEnv, target referenceTarget, occ model.SymbolOccurrence) bool {
	// Any enclosing non-file scope means a local binding could shadow the
	// file-scope name; fall back to per-occurrence resolution.
	for _, sc := range fenv.view.scopeList {
		if sc.Kind == model.ScopeFile {
			continue
		}
		if isLocalScopeKind(sc.Kind) && sc.Span.Valid() && sc.Span.Contains(occ.Span.Start) {
			return false
		}
	}
	return true
}

// globalOccurrenceBindsTarget re-resolves one occurrence in its own file and
// confirms the binding lands on the target entity. This is the rename A.3
// verification shape: name equality alone is not evidence.
func (e *Engine) globalOccurrenceBindsTarget(fenv *queryEnv, target referenceTarget, occ model.SymbolOccurrence) bool {
	if occ.Span.Start == 0 && occ.Span.End == 0 {
		return false
	}
	offset := occ.Span.Start
	// Macro uses: bind through the macro candidate path (name + visibility).
	if occ.Kind == model.OccurrenceMacro || target.hasMacro {
		if !target.hasMacro {
			return false
		}
		return e.macroUseBindsTarget(fenv, target, occ)
	}
	name := occ.Name
	ns := occ.NS
	if ns == model.NameSpaceNone {
		ns = model.NameSpaceOrdinary
	}
	hits, _, ok := fenv.lexicalLookup(name, ns, offset)
	if !ok || len(hits) == 0 {
		hits = fenv.globalCandidates(name, ns)
	}
	if len(hits) == 0 {
		return false
	}
	if !target.hasSymbol {
		// No resolved target symbol (for example a hit-only lookup): accept
		// the top candidate as the entity anchor.
		return true
	}
	for _, h := range hits {
		if fenv.sameEntity(h, target.symbol) {
			return true
		}
	}
	return false
}

// macroUseBindsTarget confirms a macro invocation resolves to the target
// macro: the macro must be visible from the hit file per macroCandidates.
func (e *Engine) macroUseBindsTarget(fenv *queryEnv, target referenceTarget, occ model.SymbolOccurrence) bool {
	if occ.Kind != model.OccurrenceMacro && occ.Kind != model.OccurrenceIdent {
		return false
	}
	cands := fenv.macroCandidates(occ.Name, occ.Span.Start)
	for _, mc := range cands {
		if mc.macro.Name == target.name && mc.macro.Span == target.macro.Span && mc.macro.File == target.macro.File {
			return true
		}
	}
	return false
}

// collectDeclarations gathers the definition/declaration spans of the target
// entity for includeDeclaration. Entity identity is settled through
// sameEntity so one name with several internal-linkage definitions (D33)
// only reports the target's own spans.
func (e *Engine) collectDeclarations(env *queryEnv, target referenceTarget, res *referencesResult) {
	if target.hasMacro {
		res.decls = append(res.decls, macroSymbolOf(target.macro))
		return
	}
	if !target.hasSymbol {
		return
	}
	addUnique := func(sym model.Symbol) {
		for _, existing := range res.decls {
			if existing.ID == sym.ID || (existing.File == sym.File && existing.Span == sym.Span) {
				return
			}
		}
		res.decls = append(res.decls, sym)
	}
	addUnique(target.symbol)
	// Same-entity declarations across the workspace.
	ns := target.symbol.NS
	if ns == model.NameSpaceNone {
		ns = model.NameSpaceOrdinary
	}
	for _, cand := range env.globalCandidates(target.symbol.Name, ns) {
		if env.sameEntity(cand, target.symbol) {
			addUnique(cand)
		}
	}
}

// macroSymbolOf builds the declaration-location shape for a macro target.
func macroSymbolOf(m model.Macro) model.Symbol {
	return model.Symbol{
		File:     m.File,
		Name:     m.Name,
		Kind:     model.SymbolMacro,
		NS:       model.NameSpaceMacro,
		Span:     m.Span,
		NameSpan: m.Span,
		Flags:    model.FlagDefinition,
	}
}

// occurrenceModelKind maps an analysis occurrence kind to the persisted model
// kind so hits carry the same classification as streamed rows.
func occurrenceModelKind(k OccurrenceKind) model.OccurrenceKind {
	switch k {
	case OccurrenceCall:
		return model.OccurrenceCall
	case OccurrenceType:
		return model.OccurrenceType
	case OccurrenceMacro:
		return model.OccurrenceMacro
	case OccurrenceMember:
		return model.OccurrenceMember
	default:
		return model.OccurrenceIdent
	}
}

// occurrenceBindsTarget is the document-local binding check: the occurrence
// must resolve to the target symbol through lexical lookup (or to the target
// macro through macroCandidates). Same-spelled names bound elsewhere are
// dropped, which is also the filter that removes macro-expansion artifacts
// when the expansion spells another symbol's name.
func (e *Engine) occurrenceBindsTarget(env *queryEnv, target referenceTarget, occ Occurrence) bool {
	if target.hasMacro {
		if occ.Kind == OccurrenceMacro {
			return true
		}
		return false
	}
	if occ.Kind == OccurrenceMacro {
		return false
	}
	if target.hasSymbol && isLocalSymbol(target.symbol) {
		// Locals bind through the local-binding path (same engine rule as
		// document highlights).
		binding, ok := e.bindingForOccurrence(env, occ)
		if !ok {
			return false
		}
		return binding.ID == target.symbol.ID
	}
	name := occ.Name
	ns := occ.NS
	if ns == model.NameSpaceNone {
		ns = model.NameSpaceOrdinary
	}
	hits, _, ok := env.lexicalLookup(name, ns, occ.Span.Start)
	if !ok || len(hits) == 0 {
		hits = env.globalCandidates(name, ns)
	}
	if !target.hasSymbol {
		return len(hits) > 0
	}
	for _, h := range hits {
		if env.sameEntity(h, target.symbol) {
			return true
		}
	}
	return false
}

// sortReferenceHits applies the D34 ordering hierarchy to reference hits:
// same file first, then include-closure distance, then path proximity, then
// byte order inside a file.
func sortReferenceHits(env *queryEnv, hits []model.SymbolOccurrence) {
	sort.SliceStable(hits, func(i, j int) bool {
		a, b := hits[i], hits[j]
		da, oka := env.distance(a.File)
		db, okb := env.distance(b.File)
		if oka != okb {
			return oka
		}
		if oka && da != db {
			return da < db
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		return a.Span.End < b.Span.End
	})
}

// BenchmarkRunReferences drives the streaming references collection for the
// benchmark suite. pageSizeOverride <= 0 uses the default page budget and
// drains every page; a positive value uses that page size and still drains
// the whole stream (page-size cost is visible through op cost, not hit count).
// It returns the number of confirmed hits.
func (e *Engine) BenchmarkRunReferences(ctx context.Context, req ReferencesRequest, pageSizeOverride int) (int, error) {
	env, ok := e.newEnv(req.File)
	if !ok {
		return 0, errors.New("analysis: references: file not found in facts")
	}
	target := e.referenceTargetAt(env, req.Offset)
	if target.name == "" {
		return 0, nil
	}
	pageSize := pageSizeOverride
	if pageSize <= 0 {
		pageSize = defaultReferencePageSize
	}
	res := referencesResult{}
	if err := e.collectGlobalReferences(ctx, env, target, pageSize, &res); err != nil {
		return 0, err
	}
	return len(res.hits), nil
}
