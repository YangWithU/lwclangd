package analysis

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"lwclangd/internal/model"
)

// CompletionContextKind classifies the syntactic position of a completion
// request. The values mirror the design's C1-C6 contexts.
type CompletionContextKind uint8

const (
	// CompletionContextNone means no completion context was recognized.
	CompletionContextNone CompletionContextKind = iota
	// CompletionContextMember is C1: a member access after '.' or '->' (or '::').
	CompletionContextMember
	// CompletionContextIdentifier is C2: an identifier prefix in code.
	CompletionContextIdentifier
	// CompletionContextInclude is C3: an #include path.
	CompletionContextInclude
	// CompletionContextPreprocessor is C4: a preprocessor macro-name position.
	CompletionContextPreprocessor
	// CompletionContextCall is C5: a function call argument position.
	CompletionContextCall
	// CompletionContextUnavailable is C6: strings, comments and macro bodies.
	CompletionContextUnavailable
)

func (k CompletionContextKind) String() string {
	switch k {
	case CompletionContextMember:
		return "C1"
	case CompletionContextIdentifier:
		return "C2"
	case CompletionContextInclude:
		return "C3"
	case CompletionContextPreprocessor:
		return "C4"
	case CompletionContextCall:
		return "C5"
	case CompletionContextUnavailable:
		return "C6"
	default:
		return "none"
	}
}

// CompletionList is the result of a completion request.
type CompletionList struct {
	Items        []CompletionItem
	IsIncomplete bool
}

// CompletionItem is one completion candidate.
type CompletionItem struct {
	Label         string
	Kind          model.SymbolKind
	IsFile        bool
	IsMacro       bool
	Detail        string
	Documentation string
	InsertText    string
}

// IncludeCompletion is one include-path candidate.
type IncludeCompletion struct {
	// Label is the spelling suggested in the #include directive.
	Label string
	// Path is the absolute path of the candidate header.
	Path string
}

// IncludeCompletionProvider is an optional capability implemented by Facts.
// It enumerates header candidates for a file using the workspace include
// resolution rules. The analysis engine never scans the filesystem itself.
type IncludeCompletionProvider interface {
	CompleteInclude(ctx context.Context, file model.FileID, spelling string, angled bool) []IncludeCompletion
}

// ContentProvider is an optional capability implemented by Facts. It exposes
// the current text of an open file so completion can inspect the cursor
// context. Overlay content is always newer than facts.
type ContentProvider interface {
	OverlayContent(file model.FileID) ([]byte, bool)
}

const maxCompletionItems = 100

// completionContext is the textual position information needed to collect a
// completion list.
type completionContext struct {
	Kind         CompletionContextKind
	Prefix       string
	PrefixStart  int
	ReceiverEnd  int
	Arrow        bool
	ColonColon   bool
	IncludeAngle bool
}

// Completion returns completion candidates for the position q.
func (e *Engine) Completion(ctx context.Context, q Query) CompletionList {
	if ctx.Err() != nil {
		return CompletionList{}
	}
	cp, ok := e.facts.(ContentProvider)
	if !ok {
		return CompletionList{}
	}
	src, ok := cp.OverlayContent(q.File)
	if !ok {
		return CompletionList{}
	}
	offset := int(q.Offset)
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	cctx := classifyCompletionContext(src, offset)
	if cctx.Kind == CompletionContextUnavailable || cctx.Kind == CompletionContextNone {
		return CompletionList{}
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return CompletionList{}
	}
	items, incomplete := e.collectCompletion(ctx, env, src, cctx, offset)
	if len(items) > maxCompletionItems {
		items = items[:maxCompletionItems]
		incomplete = true
	}
	return CompletionList{Items: items, IsIncomplete: incomplete}
}

func (e *Engine) collectCompletion(ctx context.Context, env *queryEnv, src []byte, cctx completionContext, offset int) ([]CompletionItem, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	lowerPrefix := strings.ToLower(cctx.Prefix)
	switch cctx.Kind {
	case CompletionContextMember:
		return e.collectMemberCompletions(ctx, env, src, cctx, offset, lowerPrefix)
	case CompletionContextInclude:
		return e.collectIncludeCompletions(ctx, env, cctx)
	case CompletionContextPreprocessor:
		return e.collectMacroCompletions(ctx, env, cctx.Prefix, lowerPrefix, offset)
	case CompletionContextCall:
		return e.collectIdentifierCompletions(ctx, env, cctx.Prefix, lowerPrefix, offset)
	case CompletionContextIdentifier:
		return e.collectIdentifierCompletions(ctx, env, cctx.Prefix, lowerPrefix, offset)
	default:
		return nil, false
	}
}

func (e *Engine) collectMemberCompletions(ctx context.Context, env *queryEnv, src []byte, cctx completionContext, offset int, lowerPrefix string) ([]CompletionItem, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	recv, _, ok := parseTextExprLeft(src, cctx.ReceiverEnd)
	if !ok {
		return nil, false
	}
	resolver := newTypeResolver(env)
	var members []model.Symbol
	if cctx.ColonColon {
		name := ""
		if recv.Kind == ExprIdent {
			name = recv.Name
		}
		if ns, ok := env.findRecordByQualified(name); ok && ns.Kind == model.SymbolNamespace {
			members = resolver.enumerateMembers(ns, uint32(offset))
		}
	}
	if len(members) == 0 {
		tr := resolver.inferExpr(recv)
		if tr.isUnknown() {
			return nil, false
		}
		rec, ok := resolver.receiverRecord(tr.Type, cctx.Arrow, uint32(offset))
		if !ok {
			return nil, false
		}
		members = resolver.enumerateMembers(rec, uint32(offset))
	}
	cands := make([]candidate, 0, len(members))
	seenNames := make(map[string]bool)
	for _, s := range members {
		if s.Name == "" || isLocalSymbol(s) || e.isTemplateSymbol(s) {
			continue
		}
		if cctx.Prefix != "" && fuzzyScore(s.Name, cctx.Prefix, lowerPrefix) < 0 {
			continue
		}
		c := newSymbolCandidate(s, false, false, true, model.ScopeRecord)
		env.prepareCandidate(&c, buildOptions{kind: queryDefinition})
		cands = append(cands, c)
	}
	sortCandidates(cands, queryDefinition)
	// Methods and fields share one completion entry per name (D51: overloads
	// are not expanded into multiple items).
	picked := cands[:0]
	for _, c := range cands {
		if c.sym.Name == "" || seenNames[c.sym.Name] {
			continue
		}
		seenNames[c.sym.Name] = true
		picked = append(picked, c)
	}
	return completionItems(picked), false
}

func (e *Engine) collectIncludeCompletions(ctx context.Context, env *queryEnv, cctx completionContext) ([]CompletionItem, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	provider, ok := e.facts.(IncludeCompletionProvider)
	if !ok {
		return nil, false
	}
	file := env.file
	cands := provider.CompleteInclude(ctx, file, cctx.Prefix, cctx.IncludeAngle)
	seen := make(map[string]bool, len(cands))
	items := make([]CompletionItem, 0, len(cands))
	incomplete := false
	for _, cand := range cands {
		if ctx.Err() != nil {
			break
		}
		if cand.Label == "" || seen[cand.Label] {
			continue
		}
		seen[cand.Label] = true
		if len(items) >= maxCompletionItems {
			incomplete = true
			break
		}
		items = append(items, CompletionItem{
			Label:      cand.Label,
			IsFile:     true,
			Detail:     cand.Path,
			InsertText: cand.Label,
		})
	}
	return items, incomplete
}

func (e *Engine) collectMacroCompletions(ctx context.Context, env *queryEnv, prefix, lowerPrefix string, offset int) ([]CompletionItem, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	cands := env.macroCompletionCandidates(prefix, lowerPrefix, offset)
	return macroItemsAfterCollapse(cands)
}

func (e *Engine) collectIdentifierCompletions(ctx context.Context, env *queryEnv, prefix, lowerPrefix string, offset int) ([]CompletionItem, bool) {
	if ctx.Err() != nil {
		return nil, false
	}
	cands := env.identifierCompletionCandidates(ctx, prefix, lowerPrefix, offset)
	if len(cands) == 0 {
		return nil, false
	}
	sortCandidates(cands, queryDefinition)
	// Collapse duplicate candidates that describe the same entity (for
	// example a declaration and definition, or an include-closure copy of a
	// file-local symbol). Overloads keep their distinct arities.
	seen := make(map[string]bool, len(cands))
	picked := make([]candidate, 0, len(cands))
	for _, c := range cands {
		key := completionCandidateKey(c)
		if seen[key] {
			continue
		}
		seen[key] = true
		picked = append(picked, c)
	}
	truncated := len(picked) > maxCompletionItems
	if truncated {
		picked = picked[:maxCompletionItems]
	}
	return completionItems(picked), truncated
}

func completionCandidateKey(c candidate) string {
	if c.isMacro {
		return "macro:" + c.macro.Name
	}
	name := c.sym.Name
	if c.sym.Kind == model.SymbolFunction {
		arity, variadic, known := symbolArity(c.sym)
		if known {
			return "fn:" + name + ":" + strconv.Itoa(arity) + ":" + boolString(variadic)
		}
	}
	return "sym:" + c.sym.Kind.String() + ":" + name
}

func boolString(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

func macroItemsAfterCollapse(cands []candidate) ([]CompletionItem, bool) {
	if len(cands) == 0 {
		return nil, false
	}
	sortCandidates(cands, queryDefinition)
	seen := make(map[string]bool, len(cands))
	picked := make([]candidate, 0, len(cands))
	for _, c := range cands {
		if c.isMacro {
			if seen[c.macro.Name] {
				continue
			}
			seen[c.macro.Name] = true
		}
		picked = append(picked, c)
	}
	incomplete := len(picked) > maxCompletionItems
	if incomplete {
		picked = picked[:maxCompletionItems]
	}
	return completionItems(picked), incomplete
}

func completionItems(cands []candidate) []CompletionItem {
	items := make([]CompletionItem, 0, len(cands))
	for _, c := range cands {
		if c.isMacro {
			items = append(items, macroCompletionItem(c))
			continue
		}
		items = append(items, symbolCompletionItem(c))
	}
	return items
}

func symbolCompletionItem(c candidate) CompletionItem {
	s := c.sym
	item := CompletionItem{
		Label:  s.Name,
		Kind:   s.Kind,
		Detail: hoverSignature(s),
	}
	if s.Kind == model.SymbolFunction {
		item.InsertText = s.Name + "("
	}
	if caveats := completionCaveats(c); caveats != "" {
		item.Documentation = caveats
	}
	return item
}

func macroCompletionItem(c candidate) CompletionItem {
	m := c.macro
	item := CompletionItem{
		Label:   m.Name,
		Kind:    model.SymbolMacro,
		IsMacro: true,
		Detail:  strings.TrimSpace(m.Body),
	}
	if m.Class == model.MacroFunction {
		item.InsertText = m.Name + "("
	}
	if caveats := completionCaveats(c); caveats != "" {
		item.Documentation = caveats
	}
	return item
}

func completionCaveats(c candidate) string {
	if len(c.caveats) == 0 {
		return ""
	}
	parts := make([]string, 0, len(c.caveats))
	for _, cv := range c.caveats {
		parts = append(parts, cv.String())
	}
	return strings.Join(parts, ", ")
}

// identifierCompletionCandidates collects visible identifiers from the
// current scope chain, the file, the include closure, and the context header.
// It deliberately does not scan the workspace (D37 low-memory target).
func (env *queryEnv) identifierCompletionCandidates(ctx context.Context, prefix, lowerPrefix string, offset int) []candidate {
	var out []candidate
	seen := make(map[model.SymbolID]bool)
	add := func(s model.Symbol, lexical bool) {
		if s.Name == "" {
			return
		}
		if seen[s.ID] || isLocalSymbol(s) && s.File != env.file {
			return
		}
		if s.Kind == model.SymbolLabel || env.e.isTemplateSymbol(s) {
			return
		}
		if !lexical && s.File != env.file && !env.staticVisible(s) {
			return
		}
		if prefix != "" && fuzzyScore(s.Name, prefix, lowerPrefix) < 0 {
			return
		}
		seen[s.ID] = true
		c := newSymbolCandidate(s, lexical, false, false, env.symbolScopeKind(s))
		env.prepareCandidate(&c, buildOptions{kind: queryDefinition})
		out = append(out, c)
	}

	chain := env.scopeChain(uint32(offset))
	chainSet := make(map[model.ScopeID]bool, len(chain))
	for _, sid := range chain {
		chainSet[sid] = true
	}
	for _, sid := range chain {
		if sid == 0 || sid == env.view.fileScope {
			continue
		}
		sc, ok := env.view.scopes[sid]
		if !ok {
			continue
		}
		if !isLocalScopeKind(sc.Kind) && sc.Kind != model.ScopeClass && sc.Kind != model.ScopeRecord && sc.Kind != model.ScopeNamespace {
			continue
		}
		for _, s := range env.view.scopeSymbols[sid] {
			if ctx.Err() != nil {
				return out
			}
			if isLocalScopeKind(sc.Kind) {
				if !nsMatches(s, model.NameSpaceOrdinary, sc.Kind) {
					continue
				}
				if declEnd(s) > uint32(offset) {
					continue
				}
			}
			add(s, isLocalSymbol(s) && s.File == env.file)
		}
	}
	// Locals without a recorded scope (or whose scope record is missing) are
	// collected through the enclosing function fallback.
	if fn, ok := env.view.enclosingFunction(uint32(offset)); ok {
		for _, s := range env.view.localSymbols {
			if ctx.Err() != nil {
				return out
			}
			if s.ID == fn.ID || !symbolWithin(s, fn) || declEnd(s) > uint32(offset) {
				continue
			}
			if s.Scope != 0 && env.view.scopes[s.Scope].ID != 0 {
				continue
			}
			if env.view.localOutOfScope(s, uint32(offset)) {
				continue
			}
			add(s, true)
		}
	}
	// Out-of-line member definitions see their class scope even when the
	// enclosing function scope chain does not carry it.
	if sid := env.outOfLineClassScope(uint32(offset)); sid != 0 && !chainSet[sid] {
		for _, s := range env.view.scopeSymbols[sid] {
			add(s, false)
		}
	}
	for _, s := range env.view.fileSymbols {
		add(s, false)
	}
	if env.ctxView != nil {
		for _, s := range env.ctxView.fileSymbols {
			add(s, false)
		}
	}
	type fileDist struct {
		id   model.FileID
		dist int
	}
	files := make([]fileDist, 0, len(env.closure.dist))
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
		if ctx.Err() != nil {
			return out
		}
		fv, ok := env.e.view(fd.id)
		if !ok {
			continue
		}
		for _, s := range fv.fileSymbols {
			add(s, false)
		}
	}
	out = append(out, env.macroCompletionCandidates(prefix, lowerPrefix, offset)...)
	return out
}

// macroCompletionCandidates returns macros visible from the query file whose
// names match prefix, ordered later by the standard candidate axes.
func (env *queryEnv) macroCompletionCandidates(prefix, lowerPrefix string, offset int) []candidate {
	var out []candidate
	addFile := func(file model.FileID, fv *fileView, dist int, local bool) {
		if fv == nil {
			return
		}
		for _, m := range fv.macroList {
			if prefix != "" && fuzzyScore(m.Name, prefix, lowerPrefix) < 0 {
				continue
			}
			if local && offset > 0 && m.Span.Valid() && m.Span.Start > uint32(offset) {
				continue
			}
			state, assumed, known := fv.guardState(m.Guard)
			if known && state == model.GuardInactive {
				continue
			}
			mc := macroCandidate{macro: m, guard: state, assumed: assumed, known: known, distance: dist, file: file}
			c := newMacroCandidate(mc)
			env.prepareCandidate(&c, buildOptions{kind: queryDefinition})
			out = append(out, c)
		}
	}
	addFile(env.file, env.view, 0, true)
	if env.ctxView != nil && env.ctxFile != env.file {
		addFile(env.ctxFile, env.ctxView, 0, false)
	}
	type fileDist struct {
		id   model.FileID
		dist int
	}
	files := make([]fileDist, 0, len(env.closure.dist))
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
	return out
}
