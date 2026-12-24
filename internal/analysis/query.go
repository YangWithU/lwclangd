package analysis

import (
	"context"
	"sort"
	"strconv"
	"strings"

	"lwclangd/internal/model"
)

type targetSet struct {
	symbols    []model.Symbol
	macros     []model.Macro
	macroCands []macroCandidate
	expr       *Expr
	occ        *Occurrence
	span       model.Span
	kind       model.SymbolKind
	lexical    bool
	scopeKind  model.ScopeKind
	weakMember bool
	member     bool
	viaTypedef bool
	recvConf   model.Confidence
	fromDecl   bool
	call       *callInfo

	// templateUse records a type use such as "Foo<int>" that template-lite
	// resolved to a declaration. templateArgs is the display-only argument
	// list from splitTemplateName.
	templateUse  bool
	templateArgs []string
}

func (e *Engine) definitionQuery(ctx context.Context, q Query) Answer {
	return e.navigate(ctx, q, queryDefinition)
}

func (e *Engine) implementationQuery(ctx context.Context, q Query) Answer {
	return e.navigate(ctx, q, queryImplementation)
}

func (e *Engine) declarationQuery(ctx context.Context, q Query) Answer {
	return e.navigate(ctx, q, queryDeclaration)
}

func (e *Engine) typeDefinitionQueryMethod(ctx context.Context, q Query) Answer {
	return e.navigate(ctx, q, queryTypeDefinition)
}

func (e *Engine) navigate(ctx context.Context, q Query, kind queryKind) Answer {
	if ctx.Err() != nil {
		return refusedAnswer("cancelled")
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return missingFileAnswer("file not found in facts")
	}
	ts := e.targetAt(env, q)
	if ctx.Err() != nil {
		return refusedAnswer("cancelled")
	}
	if kind == queryTypeDefinition {
		return e.typeDefinitionQuery(env, ts)
	}
	return e.symbolNavQuery(env, ts, kind)
}

func (e *Engine) symbolNavQuery(env *queryEnv, ts targetSet, kind queryKind) Answer {
	opts := buildOptions{kind: kind, wantsBody: kind == queryDefinition || kind == queryImplementation, call: ts.call}
	if len(ts.macroCands) > 0 || len(ts.macros) > 0 {
		if kind == queryImplementation {
			return env.buildAnswer(nil, opts)
		}
		cands := make([]candidate, 0, len(ts.macroCands))
		if len(ts.macroCands) > 0 {
			for _, mc := range ts.macroCands {
				c := newMacroCandidate(mc)
				env.prepareCandidate(&c, opts)
				cands = append(cands, c)
			}
		} else {
			for _, m := range ts.macros {
				state, assumed, known := env.guardState(m.File, m.Guard)
				c := newMacroCandidate(macroCandidate{macro: m, guard: state, assumed: assumed, known: known, file: m.File})
				env.prepareCandidate(&c, opts)
				cands = append(cands, c)
			}
		}
		return env.buildAnswer(cands, opts)
	}
	if len(ts.symbols) == 0 {
		return env.buildAnswer(nil, opts)
	}
	cands := e.collectEntityCandidates(env, ts, opts)
	selected := filterNavCandidates(env, ts, cands, kind)
	prepared := make([]candidate, 0, len(selected))
	for _, c := range selected {
		env.prepareCandidate(&c, opts)
		prepared = append(prepared, c)
	}
	return env.buildAnswer(prepared, opts)
}

func (e *Engine) collectEntityCandidates(env *queryEnv, ts targetSet, opts buildOptions) []candidate {
	seen := make(map[model.SymbolID]bool)
	var out []candidate
	add := func(s model.Symbol, lexical bool) {
		if seen[s.ID] {
			return
		}
		seen[s.ID] = true
		c := newSymbolCandidate(s, lexical, ts.weakMember, ts.member, ts.scopeKind)
		if ts.member && !ts.weakMember {
			hint := model.ConfidenceStrong
			if !ts.viaTypedef && ts.recvConf >= model.ConfidenceStrong {
				hint = ts.recvConf
			}
			if ts.recvConf <= model.ConfidenceWeak {
				hint = model.ConfidenceWeak
			}
			c.hasConfHint = true
			c.confHint = hint
		}
		out = append(out, c)
	}
	for _, target := range ts.symbols {
		if isLocalSymbol(target) || ts.lexical {
			add(target, true)
			continue
		}
		add(target, false)
		ns := target.NS
		if ns == model.NameSpaceNone {
			ns = model.NameSpaceOrdinary
		}
		// Out-of-line method definitions may live in the ordinary namespace
		// while the in-class declaration is a member; search both.
		nss := []model.NameSpace{ns}
		if ns == model.NameSpaceMember {
			nss = append(nss, model.NameSpaceOrdinary)
		} else if ns == model.NameSpaceOrdinary {
			nss = append(nss, model.NameSpaceMember)
		}
		for _, candNS := range nss {
			for _, cand := range env.globalCandidates(target.Name, candNS) {
				if cand.ID == target.ID || env.sameEntity(target, cand) {
					add(cand, false)
				}
			}
		}
	}
	return out
}

func filterNavCandidates(env *queryEnv, ts targetSet, cands []candidate, kind queryKind) []candidate {
	if len(cands) == 0 {
		return nil
	}
	switch kind {
	case queryDefinition:
		defs := make([]candidate, 0, len(cands))
		for _, c := range cands {
			if isDefinitionForNav(c.sym) {
				defs = append(defs, c)
			}
		}
		if len(defs) > 0 {
			return defs
		}
		return cands
	case queryImplementation:
		defs := make([]candidate, 0, len(cands))
		for _, c := range cands {
			if c.sym.Kind == model.SymbolFunction && isBodyDefinition(c.sym) {
				defs = append(defs, c)
			}
		}
		return defs
	case queryDeclaration:
		decls := make([]candidate, 0, len(cands))
		for _, c := range cands {
			if c.sym.Flags.Has(model.FlagDeclaration) {
				decls = append(decls, c)
			}
		}
		if len(decls) > 0 {
			return decls
		}
		for _, target := range ts.symbols {
			if target.Kind == model.SymbolFunction || target.Kind == model.SymbolVariable {
				return nil
			}
		}
		return cands
	default:
		return cands
	}
}

func isPureVirtual(s model.Symbol) bool {
	if s.Kind != model.SymbolFunction {
		return false
	}
	if s.Flags.Has(model.FlagPureVirtual) {
		return true
	}
	sig := strings.TrimSpace(s.Signature)
	sig = strings.TrimSuffix(sig, ";")
	sig = strings.TrimSpace(sig)
	for _, suffix := range []string{"const", "override", "final", "noexcept"} {
		if strings.HasSuffix(sig, suffix) {
			sig = strings.TrimSpace(strings.TrimSuffix(sig, suffix))
		}
	}
	if !strings.HasSuffix(sig, "=0") && !strings.HasSuffix(sig, "= 0") {
		return false
	}
	return true
}

func isBodyDefinition(s model.Symbol) bool {
	return s.IsDefinition() && !isPureVirtual(s)
}

func isDefinitionForNav(s model.Symbol) bool {
	return isBodyDefinition(s)
}

func (e *Engine) typeDefinitionQuery(env *queryEnv, ts targetSet) Answer {
	opts := buildOptions{kind: queryTypeDefinition, wantsBody: false}
	if len(ts.macroCands) > 0 || len(ts.macros) > 0 {
		// A type-name macro alias can resolve to its target type.
		var targets []model.Symbol
		for _, mc := range ts.macroCands {
			if mc.macro.Class != model.MacroTypeName {
				continue
			}
			spelling := strings.TrimSpace(mc.macro.Alias)
			if spelling == "" {
				spelling = strings.TrimSpace(mc.macro.Body)
			}
			if spelling == "" {
				continue
			}
			resolver := newTypeResolver(env)
			targets = append(targets, resolver.typeDefTargetsFromType(parseSimpleType(spelling), mc.macro.Span.Start)...)
		}
		if len(targets) == 0 {
			return env.buildAnswer(nil, opts)
		}
		return e.answerForSymbols(env, targets, opts, false)
	}
	var targets []model.Symbol
	resolver := newTypeResolver(env)
	if ts.expr != nil {
		tr := resolver.inferExpr(*ts.expr)
		if !tr.isUnknown() {
			targets = append(targets, resolver.typeDefTargetsFromType(tr.Type, ts.span.Start)...)
		}
	}
	if len(targets) == 0 {
		for _, s := range ts.symbols {
			targets = append(targets, resolver.typeDefTargetsFromSymbol(s)...)
		}
	}
	if len(targets) == 0 {
		// A typedef with no deeper target (function pointer, incomplete
		// struct, unresolved target) falls back to the typedef declaration the
		// cursor refers to instead of returning nothing.
		for _, s := range ts.symbols {
			if s.Kind == model.SymbolTypedef || s.Kind == model.SymbolTypeAlias {
				targets = append(targets, s)
			}
		}
	}
	if len(targets) == 0 {
		return env.buildAnswer(nil, opts)
	}
	targets = dedupeSymbols(targets)
	return e.answerForSymbols(env, targets, opts, ts.lexical)
}

func (e *Engine) answerForSymbols(env *queryEnv, syms []model.Symbol, opts buildOptions, lexical bool) Answer {
	seen := make(map[model.SymbolID]bool)
	cands := make([]candidate, 0, len(syms))
	for _, s := range syms {
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		c := newSymbolCandidate(s, lexical && isLocalSymbol(s), false, false, model.ScopeFile)
		env.prepareCandidate(&c, opts)
		cands = append(cands, c)
	}
	return env.buildAnswer(cands, opts)
}

// targetAt resolves the declaration, macro or expression at the query offset.
func (e *Engine) targetAt(env *queryEnv, q Query) targetSet {
	view := env.view
	if sym, ok := view.symbolAtNameOffset(q.Offset); ok {
		ts := targetSet{
			symbols:   []model.Symbol{sym},
			span:      sym.NameSpan,
			kind:      sym.Kind,
			lexical:   isLocalSymbol(sym),
			scopeKind: env.symbolScopeKind(sym),
			fromDecl:  true,
		}
		if !ts.span.Valid() {
			ts.span = sym.Span
		}
		return ts
	}
	if m, ok := view.macroAtOffset(q.Offset); ok {
		state, assumed, known := view.guardState(m.Guard)
		mc := macroCandidate{macro: m, guard: state, assumed: assumed, known: known, distance: 0, file: m.File}
		return targetSet{
			macros:     []model.Macro{m},
			macroCands: []macroCandidate{mc},
			span:       m.Span,
			kind:       model.SymbolMacro,
			fromDecl:   true,
		}
	}
	if sp, ok := e.facts.(SyntaxProvider); ok {
		expr, hasExpr := sp.ExprAt(q.File, q.Offset)
		occ, hasOcc := occurrenceAt(sp, q.File, q.Offset)
		if hasExpr || hasOcc {
			ts := e.targetFromExprOcc(env, expr, hasExpr, occ, hasOcc, q.Offset)
			if ts.expr != nil || len(ts.symbols) > 0 || len(ts.macros) > 0 || len(ts.macroCands) > 0 {
				return ts
			}
		}
	}
	if sym, ok := view.symbolAtSpanOffset(q.Offset); ok {
		if q.Offset >= sym.Span.Start && (q.Offset-sym.Span.Start <= 96 || sym.Span.Len() <= 96) {
			ts := targetSet{
				symbols:   []model.Symbol{sym},
				span:      sym.Span,
				kind:      sym.Kind,
				lexical:   isLocalSymbol(sym),
				scopeKind: env.symbolScopeKind(sym),
			}
			if sym.NameSpan.Valid() {
				ts.span = sym.NameSpan
			}
			return ts
		}
	}
	return targetSet{span: model.Span{Start: q.Offset, End: q.Offset}}
}

func occurrenceAt(sp SyntaxProvider, file model.FileID, offset uint32) (Occurrence, bool) {
	var best Occurrence
	found := false
	for _, occ := range sp.Occurrences(file) {
		if !occ.Span.Valid() || !occ.Span.Contains(offset) {
			continue
		}
		if !found || occ.Span.Len() < best.Span.Len() ||
			(occ.Span.Len() == best.Span.Len() && (occ.Span.Start < best.Span.Start || (occ.Span.Start == best.Span.Start && occ.Name < best.Name))) {
			best = occ
			found = true
		}
	}
	return best, found
}

func (e *Engine) targetFromExprOcc(env *queryEnv, expr Expr, hasExpr bool, occ Occurrence, hasOcc bool, offset uint32) targetSet {
	ts := targetSet{}
	if hasExpr {
		eCopy := expr
		ts.expr = &eCopy
		ts.span = expr.Span
	}
	if hasOcc {
		oCopy := occ
		ts.occ = &oCopy
		if !ts.span.Valid() {
			ts.span = occ.Span
		}
	}
	if hasOcc && occ.Kind == OccurrenceMacro {
		mc := env.macroCandidates(occ.Name, offset)
		ts.macroCands = mc
		for _, c := range mc {
			ts.macros = append(ts.macros, c.macro)
		}
		ts.kind = model.SymbolMacro
		return ts
	}
	if hasOcc && occ.Kind == OccurrenceType {
		hint := occ.NS
		if hint == model.NameSpaceNone {
			hint = model.NameSpaceOrdinary
		}
		if _, args, ok := splitTemplateName(occ.Name); ok {
			ts.templateArgs = args
			ts.symbols = env.resolveTemplateTypeSymbols(occ.Name, hint, offset)
			if len(ts.symbols) > 0 {
				ts.templateUse = true
				ts.kind = ts.symbols[0].Kind
				return ts
			}
			ts.expr = &Expr{Kind: ExprType, Name: occ.Name, Type: model.UnknownType(model.UnknownTemplate), Span: occ.Span}
			return ts
		}
		ts.symbols = env.resolveTypeSymbols(occ.Name, hint, offset)
		if len(ts.symbols) > 0 {
			ts.kind = ts.symbols[0].Kind
		}
		return ts
	}
	if !hasExpr {
		return ts
	}
	switch expr.Kind {
	case ExprType:
		hint := model.NameSpaceOrdinary
		name := expr.Name
		if name == "" && expr.Type.Kind == model.TNamed {
			name = expr.Type.Name
		}
		if _, args, ok := splitTemplateName(name); ok {
			ts.templateArgs = args
			ts.symbols = env.resolveTemplateTypeSymbols(name, hint, offset)
			if len(ts.symbols) > 0 {
				ts.templateUse = true
				ts.kind = ts.symbols[0].Kind
				return ts
			}
		}
		ts.symbols = env.resolveTypeSymbols(name, hint, offset)
		if len(ts.symbols) > 0 {
			ts.kind = ts.symbols[0].Kind
		}
	case ExprIdent:
		name := expr.Name
		if hasOcc && occ.Name != "" {
			name = occ.Name
		}
		mc := env.macroCandidates(name, offset)
		if len(mc) > 0 {
			ts.macroCands = mc
			for _, c := range mc {
				ts.macros = append(ts.macros, c.macro)
			}
			ts.kind = model.SymbolMacro
			return ts
		}
		ns := model.NameSpaceOrdinary
		if hasOcc && occ.NS != model.NameSpaceNone {
			ns = occ.NS
		}
		hits, scopeKind, ok := env.lexicalLookup(name, ns, offset)
		if ok {
			ts.symbols = hits
			ts.scopeKind = scopeKind
			ts.lexical = isLocalScopeKind(scopeKind)
		} else {
			ts.symbols = env.globalCandidates(name, ns)
		}
		if len(ts.symbols) > 0 {
			ts.kind = ts.symbols[0].Kind
		}
	case ExprMember:
		ts.member = true
		if expr.Child != nil {
			resolver := newTypeResolver(env)
			recv := resolver.inferExpr(*expr.Child)
			ts.recvConf = recv.Confidence
			if recv.isUnknown() {
				ts.symbols = env.weakMemberCandidates(expr.Name)
				ts.weakMember = true
				ts.lexical = false
			} else {
				mr := resolver.resolveMember(recv.Type, recv.Confidence, expr.Arrow, expr.Name, nil, expr.Span.Start)
				ts.symbols = mr.symbols
				ts.viaTypedef = mr.viaTypedef
				ts.lexical = false
			}
		}
		if len(ts.symbols) > 0 {
			ts.kind = ts.symbols[0].Kind
		}
	case ExprCall:
		if expr.Child != nil {
			callee := e.targetFromExprOcc(env, *expr.Child, true, Occurrence{}, false, offset)
			ts.symbols = callee.symbols
			ts.macros = callee.macros
			ts.macroCands = callee.macroCands
			ts.weakMember = callee.weakMember
			ts.member = callee.member
			ts.viaTypedef = callee.viaTypedef
			ts.recvConf = callee.recvConf
			ts.lexical = callee.lexical
			ts.scopeKind = callee.scopeKind
			ts.kind = callee.kind
			resolver := newTypeResolver(env)
			ci := resolver.callInfoFromArgs(expr.Args)
			ts.call = ci
			ts.symbols = filterTargetSymbolsByCall(ts.symbols, ci)
		}
	}
	return ts
}

// filterTargetSymbolsByCall narrows overloaded function candidates at a call
// site by arity. Non-function symbols (for example function pointer
// variables) are kept; when no function matches, the original list is kept so
// navigation can still report candidates.
func filterTargetSymbolsByCall(syms []model.Symbol, call *callInfo) []model.Symbol {
	if len(syms) == 0 || call == nil || !call.known {
		return syms
	}
	out := make([]model.Symbol, 0, len(syms))
	for _, s := range syms {
		if s.Kind != model.SymbolFunction {
			out = append(out, s)
			continue
		}
		arity, variadic, known := symbolArity(s)
		if !known {
			out = append(out, s)
			continue
		}
		if variadic {
			if call.arity >= arity {
				out = append(out, s)
			}
			continue
		}
		if call.arity == arity {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return syms
	}
	return out
}

// Hover returns hover information for the symbol or expression at the query
// offset.
func (e *Engine) hoverQuery(ctx context.Context, q Query) (*Hover, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		ev := model.Evidence{
			Fidelity:     model.FidelityNone,
			Completeness: model.CompletenessScopeUnknown,
			Status:       model.StatusPartial,
			Answered:     false,
		}
		return &Hover{
			Span:       model.Span{Start: q.Offset, End: q.Offset},
			Confidence: model.ConfidenceUnknown,
			Evidence:   ev,
			UnknownWhy: model.UnknownUnsupported,
			Markdown:   "file not found in facts",
			Debug:      q.Debug,
		}, nil
	}
	ts := e.targetAt(env, q)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(ts.macroCands) > 0 || len(ts.macros) > 0 {
		return e.hoverMacro(ctx, env, ts, q)
	}
	if len(ts.symbols) > 0 {
		return e.hoverSymbol(env, ts, q)
	}
	if ts.expr != nil {
		return e.hoverExpr(env, ts, q)
	}
	ev := env.baseEvidence(false)
	ev.Status = model.StatusPartial
	ev.Answered = true
	return &Hover{
		Span:       model.Span{Start: q.Offset, End: q.Offset},
		Confidence: model.ConfidenceUnknown,
		Evidence:   ev,
		UnknownWhy: model.UnknownUnsupported,
		Markdown:   "unknown (unsupported)",
		Debug:      q.Debug,
	}, nil
}

func (e *Engine) hoverMacro(ctx context.Context, env *queryEnv, ts targetSet, q Query) (*Hover, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	opts := buildOptions{kind: queryDefinition}
	var cands []candidate
	if len(ts.macroCands) > 0 {
		for _, mc := range ts.macroCands {
			c := newMacroCandidate(mc)
			env.prepareCandidate(&c, opts)
			cands = append(cands, c)
		}
	} else {
		for _, m := range ts.macros {
			state, assumed, known := env.guardState(m.File, m.Guard)
			c := newMacroCandidate(macroCandidate{macro: m, guard: state, assumed: assumed, known: known, file: m.File})
			env.prepareCandidate(&c, opts)
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		ev := env.baseEvidence(false)
		ev.Status = model.StatusPartial
		return &Hover{Span: ts.span, Evidence: ev, UnknownWhy: model.UnknownUnsupported, Markdown: "unknown (macro)", Debug: q.Debug}, nil
	}
	primary := cands[0]
	m := primary.macro
	definitionSite := ts.fromDecl || (primary.fileID == env.file && m.Span.Valid() && q.Offset >= m.Span.Start && q.Offset < m.Span.End)
	var resolution macroResolution
	if !definitionSite {
		resolution = resolveVisibleMacro(env, m.Name, q.Offset)
		if resolution.found {
			for _, c := range cands {
				if c.fileID == resolution.file && sameMacroDefinition(c.macro, resolution.macro) {
					primary = c
					m = primary.macro
					break
				}
			}
		}
	}
	def := macroDefinitionFromModel(m)
	expansion, err := e.buildMacroHoverExpansion(ctx, env, q, ts, primary, m, resolution, def, definitionSite, q.Debug)
	if err != nil {
		return nil, err
	}
	ans := env.buildAnswer(append([]candidate(nil), cands...), opts)
	var b strings.Builder
	writeMacroSignature(&b, m)
	writeMacroExpansionDefault(&b, expansion)
	if q.Debug {
		b.WriteString("- kind: macro (" + m.Class.String() + ")\n")
		if primary.path != "" {
			b.WriteString("- defined in: " + primary.path + "\n")
		}
		b.WriteString("- guard: " + primary.guard.String() + "\n")
		b.WriteString("- origin: syntactic\n")
		if len(ans.Locations) > 1 {
			b.WriteString("- other definitions: ")
			parts := make([]string, 0, len(ans.Locations)-1)
			for _, loc := range ans.Locations[1:] {
				parts = append(parts, loc.Path)
			}
			b.WriteString(strings.Join(parts, ", ") + "\n")
		}
		writeMacroExpansionDebug(&b, expansion)
	}
	return &Hover{
		Span:       ts.span,
		Markdown:   b.String(),
		Kind:       model.SymbolMacro,
		Confidence: ans.Confidence,
		Evidence:   ans.Evidence,
		Debug:      q.Debug,
	}, nil
}

func (e *Engine) hoverSymbol(env *queryEnv, ts targetSet, q Query) (*Hover, error) {
	opts := buildOptions{kind: queryDefinition, call: ts.call}
	cands := e.collectEntityCandidates(env, ts, opts)
	if len(cands) == 0 {
		return e.hoverExpr(env, targetSet{expr: ts.expr, span: ts.span}, q)
	}
	prepared := make([]candidate, 0, len(cands))
	for _, c := range cands {
		env.prepareCandidate(&c, opts)
		prepared = append(prepared, c)
	}
	ans := env.buildAnswer(prepared, opts)
	if len(ans.Locations) == 0 {
		return e.hoverExpr(env, targetSet{expr: ts.expr, span: ts.span}, q)
	}
	sortCandidates(prepared, queryDefinition)
	primary := prepared[0]
	resolver := newTypeResolver(env)
	tr := resolver.inferSymbolType(primary.sym, ts.lexical)
	exprTypeNote := ""
	if ts.expr != nil && ts.expr.Kind != ExprIdent {
		etr := resolver.inferExpr(*ts.expr)
		if !etr.isUnknown() {
			tr = etr
			exprTypeNote = " (from expression)"
		}
	}
	var b strings.Builder
	b.WriteString("```c\n")
	b.WriteString(hoverSignature(primary.sym))
	b.WriteString("\n```\n")
	if q.Debug {
		b.WriteString("- kind: " + primary.sym.Kind.String() + "\n")
	}
	unknownWhy := model.UnknownNone
	if tr.isUnknown() {
		why := tr.Why
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
		}
		unknownWhy = why
		if q.Debug {
			b.WriteString("- type: unknown (" + why.String() + ")" + exprTypeNote + "\n")
		}
	} else {
		if q.Debug {
			b.WriteString("- type: " + TypeSpelling(tr.Type) + " (confidence: " + tr.Confidence.String() + ")" + exprTypeNote + "\n")
		}
		if tr.Type.Kind == model.TNamed && tr.Type.Target == 0 && !strings.Contains(tr.Type.Name, "<") {
			if res := resolver.resolveNamedType(tr.Type, env, primary.sym.Span.Start); !res.hasTarget {
				unknownWhy = model.UnknownUnresolvedTypedef
				if q.Debug {
					b.WriteString("- note: named type target unresolved\n")
				}
			}
		}
	}
	if q.Debug {
		if primary.path != "" {
			b.WriteString("- declared in: " + primary.path + "\n")
		}
		if ts.templateUse {
			b.WriteString("- template: 声明于 " + primary.path + "，实参 [" + strings.Join(ts.templateArgs, ", ") + "]\n")
		}
		for _, c := range prepared {
			if c.sym.ID == primary.sym.ID {
				continue
			}
			if isBodyDefinition(c.sym) && c.path != primary.path {
				b.WriteString("- definition: " + c.path + "\n")
				break
			}
		}
		if primary.sym.Linkage != model.LinkageNone {
			b.WriteString("- linkage: " + linkageString(primary.sym.Linkage) + "\n")
		}
		if flags := flagsString(primary.sym); flags != "" {
			b.WriteString("- flags: " + flags + "\n")
		}
		b.WriteString("- guard: " + primary.guard.String() + "\n")
		b.WriteString("- origin: " + originString(primary.sym.Origin) + "\n")
		if tr.Detail != "" {
			b.WriteString("- note: " + tr.Detail + "\n")
		}
		if tr.Unresolved != nil {
			b.WriteString("- unresolved call: " + tr.Unresolved.Reason + " (candidates: " + strconv.Itoa(tr.Unresolved.CandidateCount) + ")\n")
		}
		if primary.sym.Doc != "" {
			b.WriteString("- doc: " + strings.TrimSpace(primary.sym.Doc) + "\n")
		}
		e.appendInheritsHover(env, &b, primary.sym)
		e.appendVirtualHover(env, &b, primary.sym, prepared)
		if len(ans.Locations) > 1 {
			b.WriteString("- other candidates:\n")
			for _, loc := range ans.Locations[1:] {
				b.WriteString("  - " + loc.Path + " (" + loc.Confidence.String() + ", " + loc.Kind.String() + ")\n")
			}
		}
	}
	span := ts.span
	if primary.sym.NameSpan.Valid() {
		span = primary.sym.NameSpan
	} else if primary.sym.Span.Valid() {
		span = primary.sym.Span
	}
	return &Hover{
		Span:       span,
		Markdown:   b.String(),
		Kind:       primary.sym.Kind,
		Confidence: ans.Confidence,
		Evidence:   ans.Evidence,
		UnknownWhy: unknownWhy,
		Debug:      q.Debug,
	}, nil
}

// appendInheritsHover adds the single-inheritance base line for record
// symbols. Multi-inheritance and virtual bases never produce a base fact, so
// they are never presented as an inheritance edge.
func (e *Engine) appendInheritsHover(env *queryEnv, b *strings.Builder, primary model.Symbol) {
	if primary.Kind != model.SymbolClass && primary.Kind != model.SymbolStruct {
		return
	}
	base, ok := env.singleBaseRecord(primary)
	if !ok {
		return
	}
	b.WriteString("- inherits: " + base.Name)
	if path := e.symbolPath(base); path != "" {
		b.WriteString(" (" + path + ")")
	}
	b.WriteString("\n")
}

// appendVirtualHover adds the virtual dispatch section for methods. It walks
// the single-inheritance base chain upward to find the statically bound base
// virtual and scans same-named methods to report derived overrides. Both sides
// stay within the single-inheritance model; multi/virtual inheritance produce
// no base facts.
func (e *Engine) appendVirtualHover(env *queryEnv, b *strings.Builder, primary model.Symbol, prepared []candidate) {
	entity := e.virtualEntity(env, primary, prepared)
	if entity.Kind != model.SymbolFunction {
		return
	}
	rec, ok := env.symbolRecord(entity)
	if !ok {
		return
	}
	root := entity
	rootRec := rec
	if bases := env.baseVirtualMethods(rec, entity); len(bases) > 0 {
		root = bases[0]
		if br, ok := env.symbolRecord(root); ok {
			rootRec = br
		}
	}
	isVirtual := entity.Flags.Has(model.FlagVirtual) || entity.Flags.Has(model.FlagPureVirtual) ||
		root.Flags.Has(model.FlagVirtual) || root.Flags.Has(model.FlagPureVirtual)
	if !isVirtual {
		return
	}
	overrides := e.derivedOverrides(env, root, rootRec, entity)
	pure := root.Flags.Has(model.FlagPureVirtual) || entity.Flags.Has(model.FlagPureVirtual)
	name := root.QualifiedName
	if name == "" {
		name = root.Name
	}
	b.WriteString("- virtual: 静态绑定到 " + name)
	if pure {
		b.WriteString(" (pure)")
	}
	b.WriteString("；运行时可能分派到 " + strconv.Itoa(len(overrides)) + " 个 override\n")
	for _, ov := range overrides {
		ovName := ov.QualifiedName
		if ovName == "" {
			ovName = ov.Name
		}
		b.WriteString("  - " + ovName)
		if path := e.symbolPath(ov); path != "" {
			b.WriteString(" (" + path + ")")
		}
		b.WriteString("\n")
	}
}

func (e *Engine) virtualEntity(env *queryEnv, primary model.Symbol, prepared []candidate) model.Symbol {
	best := primary
	found := primary.Flags.Has(model.FlagVirtual) || primary.Flags.Has(model.FlagPureVirtual)
	for _, c := range prepared {
		if !env.sameEntity(primary, c.sym) {
			continue
		}
		if c.sym.Flags.Has(model.FlagPureVirtual) {
			return c.sym
		}
		if !found && (c.sym.Flags.Has(model.FlagVirtual) || c.sym.Flags.Has(model.FlagPureVirtual)) {
			best = c.sym
			found = true
		}
	}
	return best
}

func (e *Engine) symbolPath(s model.Symbol) string {
	f, ok := e.factsFor(s.File)
	if !ok {
		return ""
	}
	return f.Path
}

func (env *queryEnv) symbolRecord(s model.Symbol) (model.Symbol, bool) {
	if s.Kind != model.SymbolFunction {
		return model.Symbol{}, false
	}
	if fv, ok := env.e.view(s.File); ok {
		if sc, ok := fv.scopes[s.Scope]; ok {
			switch sc.Kind {
			case model.ScopeClass, model.ScopeRecord:
				if rec, ok := fv.containerForScope(sc); ok {
					return rec, true
				}
			}
		}
	}
	parent := parentQualified(env.qualifiedName(s))
	if parent == "" {
		return model.Symbol{}, false
	}
	return env.findRecordByQualified(parent)
}

func (env *queryEnv) singleBaseRecord(rec model.Symbol) (model.Symbol, bool) {
	bases := env.baseRecords(rec)
	if len(bases) != 1 {
		return model.Symbol{}, false
	}
	return bases[0], true
}

func (env *queryEnv) baseVirtualMethods(rec, method model.Symbol) []model.Symbol {
	base, ok := env.singleBaseRecord(rec)
	if !ok {
		return nil
	}
	visited := map[model.SymbolID]bool{rec.ID: true}
	level := []model.Symbol{base}
	for depth := 0; depth < maxMemberChainDepth && len(level) > 0; depth++ {
		var hits []model.Symbol
		var next []model.Symbol
		for _, baseRec := range level {
			if visited[baseRec.ID] {
				continue
			}
			visited[baseRec.ID] = true
			for _, m := range env.memberSymbols(baseRec, method.Name) {
				if m.Kind != model.SymbolFunction || !sameMethodArity(m, method) {
					continue
				}
				if !m.Flags.Has(model.FlagVirtual) && !m.Flags.Has(model.FlagPureVirtual) {
					continue
				}
				hits = append(hits, m)
			}
			if nextBase, ok := env.singleBaseRecord(baseRec); ok {
				next = append(next, nextBase)
			}
		}
		if len(hits) > 0 {
			return dedupeSymbols(hits)
		}
		level = next
	}
	return nil
}

func sameMethodArity(a, b model.Symbol) bool {
	aa, av, ak := symbolArity(a)
	ba, bv, bk := symbolArity(b)
	if ak && bk {
		return aa == ba && av == bv
	}
	return true
}

func (e *Engine) derivedOverrides(env *queryEnv, root, rootRec, method model.Symbol) []model.Symbol {
	type overrideKey struct {
		rec  model.SymbolID
		name string
	}
	kept := make(map[overrideKey]model.Symbol)
	var order []overrideKey
	add := func(s model.Symbol) {
		if s.Kind != model.SymbolFunction || env.e.isTemplateSymbol(s) {
			return
		}
		if s.Name != root.Name || !sameMethodArity(s, method) {
			return
		}
		rec, ok := env.symbolRecord(s)
		if !ok || rec.ID == rootRec.ID {
			return
		}
		if !env.recordDerivesFrom(rec, rootRec.ID) {
			return
		}
		key := overrideKey{rec: rec.ID, name: env.qualifiedName(s)}
		if prev, ok := kept[key]; ok {
			if s.IsDefinition() && !prev.IsDefinition() {
				kept[key] = s
			}
			return
		}
		kept[key] = s
		order = append(order, key)
	}
	for _, ns := range []model.NameSpace{model.NameSpaceMember, model.NameSpaceOrdinary} {
		for _, s := range env.e.facts.SymbolsByName(ns, root.Name) {
			add(s)
		}
	}
	for _, s := range env.view.symbolList {
		add(s)
	}
	if env.ctxView != nil {
		for _, s := range env.ctxView.symbolList {
			add(s)
		}
	}
	out := make([]model.Symbol, 0, len(order))
	for _, key := range order {
		out = append(out, kept[key])
	}
	sort.SliceStable(out, func(i, j int) bool {
		qi, qj := env.qualifiedName(out[i]), env.qualifiedName(out[j])
		if qi != qj {
			return qi < qj
		}
		return e.symbolPath(out[i]) < e.symbolPath(out[j])
	})
	return out
}

func (env *queryEnv) recordDerivesFrom(rec model.Symbol, target model.SymbolID) bool {
	seen := map[model.SymbolID]bool{rec.ID: true}
	for depth := 0; depth < maxMemberChainDepth; depth++ {
		base, ok := env.singleBaseRecord(rec)
		if !ok {
			return false
		}
		if base.ID == target {
			return true
		}
		if seen[base.ID] {
			return false
		}
		seen[base.ID] = true
		rec = base
	}
	return false
}

func (e *Engine) hoverExpr(env *queryEnv, ts targetSet, q Query) (*Hover, error) {
	if ts.expr == nil {
		ev := env.baseEvidence(false)
		ev.Status = model.StatusPartial
		ev.Answered = true
		return &Hover{
			Span:       ts.span,
			Confidence: model.ConfidenceUnknown,
			Evidence:   ev,
			UnknownWhy: model.UnknownUnsupported,
			Markdown:   "unknown (unsupported)",
			Debug:      q.Debug,
		}, nil
	}
	resolver := newTypeResolver(env)
	tr := resolver.inferExpr(*ts.expr)
	ev := env.baseEvidence(false)
	ev.Answered = true
	ev.Status = model.StatusOK
	unknownWhy := model.UnknownNone
	var b strings.Builder
	if tr.isUnknown() {
		why := tr.Why
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
		}
		unknownWhy = why
		ev.Status = model.StatusPartial
		ev.Completeness = model.CompletenessScopePartial
		ev.Fidelity = model.FidelityIndexed
		if q.Debug {
			b.WriteString("```c\nunknown\n```\n")
			b.WriteString("- type: unknown (" + why.String() + ")\n")
		} else {
			b.WriteString("```c\nunknown (" + why.String() + ")\n```\n")
		}
		if q.Debug && tr.Detail != "" {
			b.WriteString("- note: " + tr.Detail + "\n")
		}
	} else {
		b.WriteString("```c\n" + TypeSpelling(tr.Type) + "\n```\n")
		if q.Debug {
			b.WriteString("- type: " + TypeSpelling(tr.Type) + " (confidence: " + tr.Confidence.String() + ")\n")
		}
		if tr.Type.Kind == model.TNamed && tr.Type.Target == 0 && !strings.Contains(tr.Type.Name, "<") {
			if res := resolver.resolveNamedType(tr.Type, env, ts.span.Start); !res.hasTarget {
				unknownWhy = model.UnknownUnresolvedTypedef
				if q.Debug {
					b.WriteString("- note: named type target unresolved\n")
				}
			}
		}
		if q.Debug && tr.Detail != "" {
			b.WriteString("- note: " + tr.Detail + "\n")
		}
		if tr.Confidence <= model.ConfidenceWeak {
			ev.Status = model.StatusDegraded
		}
	}
	if q.Debug {
		if tr.Unresolved != nil {
			b.WriteString("- unresolved call: " + tr.Unresolved.Reason + " (candidates: " + strconv.Itoa(tr.Unresolved.CandidateCount) + ")\n")
		}
		if len(tr.Candidates) > 0 {
			b.WriteString("- candidates: " + strconv.Itoa(len(tr.Candidates)) + "\n")
		}
	}
	span := ts.span
	if !span.Valid() && ts.expr.Span.Valid() {
		span = ts.expr.Span
	}
	return &Hover{
		Span:       span,
		Markdown:   b.String(),
		Kind:       model.SymbolUnknown,
		Confidence: tr.Confidence,
		Evidence:   ev,
		UnknownWhy: unknownWhy,
		Debug:      q.Debug,
	}, nil
}

func hoverSignature(s model.Symbol) string {
	if strings.TrimSpace(s.Signature) != "" {
		return strings.TrimSpace(s.Signature)
	}
	if s.Type.IsUnknown() {
		return s.Name
	}
	switch s.Type.Kind {
	case model.TFunction:
		params := make([]string, 0, len(s.Type.Params))
		for _, p := range s.Type.Params {
			params = append(params, TypeSpelling(p))
		}
		if s.Type.Variadic {
			params = append(params, "...")
		}
		ret := TypeSpelling(typeOrUnknown(s.Type.Ret))
		return ret + " " + s.Name + "(" + strings.Join(params, ", ") + ")"
	default:
		return TypeSpelling(s.Type) + " " + s.Name
	}
}

func linkageString(l model.Linkage) string {
	switch l {
	case model.LinkageExternal:
		return "external"
	case model.LinkageInternal:
		return "internal"
	default:
		return "none"
	}
}

func originString(o model.SymbolOrigin) string {
	switch o {
	case model.OriginSyntactic:
		return "syntactic"
	case model.OriginIndexed:
		return "indexed"
	case model.OriginResolved:
		return "resolved"
	default:
		return "unknown"
	}
}

func flagsString(s model.Symbol) string {
	var out []string
	if s.Flags.Has(model.FlagStatic) {
		out = append(out, "static")
	}
	if s.Flags.Has(model.FlagExtern) {
		out = append(out, "extern")
	}
	if s.Flags.Has(model.FlagInline) {
		out = append(out, "inline")
	}
	if s.Flags.Has(model.FlagDefinition) {
		out = append(out, "definition")
	}
	if s.Flags.Has(model.FlagDeclaration) {
		out = append(out, "declaration")
	}
	if s.Flags.Has(model.FlagLocal) {
		out = append(out, "local")
	}
	if s.Flags.Has(model.FlagAnonymous) {
		out = append(out, "anonymous")
	}
	if s.Flags.Has(model.FlagSplitByDirective) {
		out = append(out, "split-by-directive")
	}
	if s.Flags.Has(model.FlagAssumed) {
		out = append(out, "assumed")
	}
	return strings.Join(out, ", ")
}

type docNode struct {
	sym      model.Symbol
	macro    model.Macro
	isMacro  bool
	parent   model.SymbolID
	children []*docNode
	order    int
}

// DocumentSymbols returns the hierarchical symbol outline of the file.
func (e *Engine) documentSymbolsQuery(ctx context.Context, file model.FileID) ([]DocumentSymbol, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fv, ok := e.view(file)
	if !ok {
		return nil, nil
	}
	containerByScope := make(map[model.ScopeID]model.SymbolID)
	for _, sc := range fv.scopeList {
		if sc.Kind != model.ScopeNamespace && sc.Kind != model.ScopeClass && sc.Kind != model.ScopeRecord && sc.Kind != model.ScopeEnum {
			continue
		}
		if sym, ok := fv.containerForScope(sc); ok {
			containerByScope[sc.ID] = sym.ID
		}
	}
	nodes := make(map[model.SymbolID]*docNode)
	var roots []*docNode
	var macroNodes []*docNode
	order := 0
	for _, s := range fv.symbolList {
		if isLocalSymbol(s) {
			continue
		}
		n := &docNode{sym: s, order: order}
		order++
		nodes[s.ID] = n
	}
	// Determine parents after all nodes exist.
	for _, n := range nodes {
		s := n.sym
		scopeID := fv.symbolScopeID(s)
		parentID := model.SymbolID(0)
		for sid := scopeID; sid != 0; {
			if cid, ok := containerByScope[sid]; ok && cid != s.ID {
				parentID = cid
				break
			}
			sc, ok := fv.scopes[sid]
			if !ok {
				break
			}
			if sc.Parent == sid {
				break
			}
			sid = sc.Parent
		}
		n.parent = parentID
	}
	for _, n := range nodes {
		if n.parent != 0 {
			if p, ok := nodes[n.parent]; ok {
				p.children = append(p.children, n)
				continue
			}
		}
		roots = append(roots, n)
	}
	for _, m := range fv.macroList {
		mn := &docNode{macro: m, isMacro: true, order: order}
		order++
		macroNodes = append(macroNodes, mn)
	}
	var sortNodes func([]*docNode)
	sortNodes = func(list []*docNode) {
		sort.SliceStable(list, func(i, j int) bool {
			a, b := list[i], list[j]
			as, bs := a.span(), b.span()
			if as.Start != bs.Start {
				return as.Start < bs.Start
			}
			if a.name() != b.name() {
				return a.name() < b.name()
			}
			if as.End != bs.End {
				return as.End < bs.End
			}
			if a.isMacro != b.isMacro {
				return !a.isMacro
			}
			return a.order < b.order
		})
		for _, n := range list {
			sortNodes(n.children)
		}
	}
	roots = append(roots, macroNodes...)
	sortNodes(roots)
	var build func(list []*docNode) []DocumentSymbol
	build = func(list []*docNode) []DocumentSymbol {
		out := make([]DocumentSymbol, 0, len(list))
		for _, n := range list {
			ds := DocumentSymbol{
				Name:     n.name(),
				Kind:     n.kind(),
				Span:     n.span(),
				NameSpan: n.nameSpan(),
			}
			if n.isMacro {
				state, assumed, known := fv.guardState(n.macro.Guard)
				ds.Guard = state
				ds.Caveats = guardCaveats(state, assumed, known)
				ds.Detail = n.macro.Body
				if ds.Detail == "" {
					ds.Detail = n.macro.Class.String()
				}
			} else {
				s := n.sym
				if strings.TrimSpace(s.Signature) != "" {
					ds.Detail = strings.TrimSpace(s.Signature)
				} else if !s.Type.IsUnknown() {
					ds.Detail = TypeSpelling(s.Type)
				}
				state, assumed, known := fv.guardState(s.Guard)
				ds.Guard = state
				ds.Caveats = guardCaveats(state, assumed, known)
				if s.Flags.Has(model.FlagSplitByDirective) || s.Type.UnknownWhy == model.UnknownParseError {
					ds.Caveats = mergeCaveats(ds.Caveats, []model.Caveat{model.CaveatParseError})
				}
			}
			ds.Children = build(n.children)
			out = append(out, ds)
		}
		return out
	}
	return build(roots), nil
}

func (n *docNode) name() string {
	if n.isMacro {
		return n.macro.Name
	}
	return n.sym.Name
}

func (n *docNode) kind() model.SymbolKind {
	if n.isMacro {
		return model.SymbolMacro
	}
	return n.sym.Kind
}

func (n *docNode) span() model.Span {
	if n.isMacro {
		return n.macro.Span
	}
	return n.sym.Span
}

func (n *docNode) nameSpan() model.Span {
	if n.isMacro {
		return n.macro.Span
	}
	if n.sym.NameSpan.Valid() {
		return n.sym.NameSpan
	}
	return n.sym.Span
}

func guardCaveats(state model.GuardState, assumed, known bool) []model.Caveat {
	var out []model.Caveat
	if !known {
		out = append(out, model.CaveatGuardUnknown)
	}
	if state == model.GuardUnknown {
		out = append(out, model.CaveatGuardUnknown)
	}
	if state == model.GuardInactive {
		out = append(out, model.CaveatGuardInactive)
	}
	if assumed {
		out = append(out, model.CaveatAssumed)
	}
	return normalizeCaveats(out)
}

func (v *fileView) containerForScope(sc model.Scope) (model.Symbol, bool) {
	var best model.Symbol
	found := false
	for _, s := range v.symbolList {
		if !containerKindForScope(sc.Kind, s.Kind) {
			continue
		}
		nameMatch := sc.Name != "" && s.Name == sc.Name
		if !nameMatch {
			if sc.Name != "" {
				continue
			}
			if !(sc.Span.Valid() && s.Span.Valid() && sc.Span.Start >= s.Span.Start && sc.Span.End <= s.Span.End) {
				continue
			}
		}
		if !found {
			best = s
			found = true
			continue
		}
		aContain := sc.Span.Valid() && s.Span.Valid() && sc.Span.Start >= s.Span.Start && sc.Span.End <= s.Span.End
		bContain := sc.Span.Valid() && best.Span.Valid() && sc.Span.Start >= best.Span.Start && sc.Span.End <= best.Span.End
		switch {
		case aContain != bContain:
			if aContain {
				best = s
			}
		case s.IsDefinition() != best.IsDefinition():
			if s.IsDefinition() {
				best = s
			}
		case symbolOffsetLess(s, best):
			best = s
		}
	}
	return best, found
}

func containerKindForScope(scopeKind model.ScopeKind, symKind model.SymbolKind) bool {
	switch scopeKind {
	case model.ScopeNamespace:
		return symKind == model.SymbolNamespace
	case model.ScopeClass:
		return symKind == model.SymbolClass || symKind == model.SymbolStruct
	case model.ScopeRecord:
		return symKind == model.SymbolStruct || symKind == model.SymbolUnion || symKind == model.SymbolClass
	case model.ScopeEnum:
		return symKind == model.SymbolEnum
	default:
		return false
	}
}

func (v *fileView) symbolScopeID(s model.Symbol) model.ScopeID {
	if s.Scope != 0 && v.scopes[s.Scope].ID != 0 {
		return s.Scope
	}
	if s.ScopePath != "" {
		if sid := v.scopeByQualified(s.ScopePath); sid != 0 {
			return sid
		}
	}
	return v.fileScope
}

// WorkspaceSymbols searches file-level symbols and macros by prefix and fuzzy
// matching.
func (e *Engine) workspaceSymbolsQuery(ctx context.Context, req WorkspaceSymbolRequest) ([]WorkspaceSymbol, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ids := append([]model.FileID(nil), e.facts.AllFileIDs()...)
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	query := strings.TrimSpace(req.Query)
	lowerQuery := strings.ToLower(query)
	queryQualified := strings.Contains(query, "::")
	var results []WorkspaceSymbol
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		fv, ok := e.view(id)
		if !ok {
			continue
		}
		env := &queryEnv{e: e, file: id, ctxFile: id, view: fv}
		env.closure = e.includeClosure(id)
		env.closureQuery = env.closure
		for _, s := range fv.symbolList {
			if isLocalSymbol(s) || e.isTemplateSymbol(s) {
				continue
			}
			target := s.Name
			if queryQualified {
				target = e.qualifiedName(s)
			}
			score := fuzzyScore(target, query, lowerQuery)
			if score < 0 {
				continue
			}
			ws := e.workspaceSymbolFor(env, s, score, query)
			results = append(results, ws)
		}
		for _, m := range fv.macroList {
			score := fuzzyScore(m.Name, query, lowerQuery)
			if score < 0 {
				continue
			}
			state, assumed, known := fv.guardState(m.Guard)
			c := newMacroCandidate(macroCandidate{macro: m, guard: state, assumed: assumed, known: known, file: id})
			opts := buildOptions{kind: queryDefinition}
			env.prepareCandidate(&c, opts)
			conf := c.confidence
			if score <= 1 {
				conf = capConfidence(conf, model.ConfidenceStrong)
			} else if score == 2 {
				conf = capConfidence(conf, model.ConfidenceWeak)
			} else {
				conf = model.ConfidenceHeuristic
			}
			results = append(results, WorkspaceSymbol{
				Name:       m.Name,
				Kind:       model.SymbolMacro,
				File:       id,
				Span:       m.Span,
				NameSpan:   m.Span,
				Confidence: conf,
				Evidence:   e.workspaceEvidence(c, score, env),
			})
		}
	}
	sort.SliceStable(results, func(i, j int) bool {
		a, b := results[i], results[j]
		sa, sb := workspaceScore(results[i]), workspaceScore(results[j])
		if sa != sb {
			return sa < sb
		}
		if a.Confidence != b.Confidence {
			return a.Confidence > b.Confidence
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.Kind < b.Kind
	})
	if req.Limit > 0 && len(results) > req.Limit {
		results = results[:req.Limit]
	}
	return results, nil
}

func (e *Engine) workspaceSymbolFor(env *queryEnv, s model.Symbol, score int, query string) WorkspaceSymbol {
	c := newSymbolCandidate(s, false, false, false, model.ScopeFile)
	opts := buildOptions{kind: queryDefinition}
	env.prepareCandidate(&c, opts)
	conf := c.confidence
	switch {
	case score == 0, score == 1:
		conf = capConfidence(conf, model.ConfidenceStrong)
	case score == 2:
		conf = capConfidence(conf, model.ConfidenceWeak)
	default:
		conf = model.ConfidenceHeuristic
	}
	container := strings.TrimSpace(s.ScopePath)
	if container == "" {
		if q := e.qualifiedName(s); q != s.Name {
			if idx := strings.LastIndex(q, "::"); idx > 0 {
				container = q[:idx]
			}
		}
	}
	return WorkspaceSymbol{
		Name:          s.Name,
		Kind:          s.Kind,
		File:          s.File,
		Span:          s.Span,
		NameSpan:      s.NameSpan,
		ContainerName: container,
		Confidence:    conf,
		Evidence:      e.workspaceEvidence(c, score, env),
	}
}

func (e *Engine) workspaceEvidence(c candidate, score int, env *queryEnv) model.Evidence {
	fidelity := model.FidelityIndexed
	if score >= 3 {
		fidelity = model.FidelitySyntactic
	}
	completeness := model.CompletenessScopePartial
	status := model.StatusOK
	caveats := c.caveats
	if len(caveats) > 0 || c.confidence <= model.ConfidenceWeak {
		status = model.StatusDegraded
	}
	return model.Evidence{
		Fidelity:     fidelity,
		Completeness: completeness,
		Status:       status,
		Caveats:      caveats,
		Answered:     true,
		Lowered:      c.lowered,
	}
}

func workspaceScore(ws WorkspaceSymbol) int {
	// Recompute a coarse score from confidence and name ordering; the detailed
	// score is encoded into confidence before sorting.
	switch ws.Confidence {
	case model.ConfidenceExact, model.ConfidenceStrong:
		return 0
	case model.ConfidenceWeak:
		return 1
	default:
		return 2
	}
}

func fuzzyScore(target, query, lowerQuery string) int {
	if query == "" {
		return 3
	}
	if target == query {
		return 0
	}
	if strings.HasPrefix(target, query) {
		return 1
	}
	lowerTarget := strings.ToLower(target)
	if strings.HasPrefix(lowerTarget, lowerQuery) {
		return 2
	}
	if isSubsequence(lowerTarget, lowerQuery) {
		return 3
	}
	return -1
}

func isSubsequence(target, query string) bool {
	if query == "" {
		return true
	}
	i := 0
	for j := 0; j < len(target) && i < len(query); j++ {
		if target[j] == query[i] {
			i++
		}
	}
	return i == len(query)
}

// Highlights returns local variable/parameter highlights in the current file.
func (e *Engine) highlightsQuery(ctx context.Context, q Query) ([]Highlight, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return nil, nil
	}
	binding, ok := e.localBindingAt(env, q.Offset)
	if !ok {
		return nil, nil
	}
	seen := make(map[[2]uint32]HighlightKind)
	add := func(span model.Span, kind HighlightKind) {
		if !span.Valid() {
			return
		}
		key := [2]uint32{span.Start, span.End}
		old, exists := seen[key]
		if !exists || (old == HighlightRead && kind == HighlightWrite) {
			seen[key] = kind
		}
	}
	declSpan := binding.NameSpan
	if !declSpan.Valid() {
		declSpan = binding.Span
	}
	add(declSpan, HighlightWrite)
	if sp, ok := e.facts.(SyntaxProvider); ok {
		for _, occ := range sp.Occurrences(q.File) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if occ.Kind != OccurrenceIdent || occ.Name != binding.Name {
				continue
			}
			if occ.Span.Start == declSpan.Start && occ.Span.End == declSpan.End {
				add(occ.Span, HighlightWrite)
				continue
			}
			target, ok := e.bindingForOccurrence(env, occ)
			if !ok || target.ID != binding.ID {
				continue
			}
			if occ.Write {
				add(occ.Span, HighlightWrite)
			} else {
				add(occ.Span, HighlightRead)
			}
		}
	}
	out := make([]Highlight, 0, len(seen))
	for span, kind := range seen {
		out = append(out, Highlight{Span: model.Span{Start: span[0], End: span[1]}, Kind: kind})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Span.Start != out[j].Span.Start {
			return out[i].Span.Start < out[j].Span.Start
		}
		return out[i].Span.End < out[j].Span.End
	})
	return out, nil
}

func (e *Engine) localBindingAt(env *queryEnv, offset uint32) (model.Symbol, bool) {
	if sym, ok := env.view.symbolAtNameOffset(offset); ok && isLocalSymbol(sym) {
		return sym, true
	}
	if sp, ok := e.facts.(SyntaxProvider); ok {
		if occ, ok := occurrenceAt(sp, env.file, offset); ok {
			if occ.Kind == OccurrenceIdent {
				if sym, ok := e.bindingForOccurrence(env, occ); ok && isLocalSymbol(sym) && sym.File == env.file {
					return sym, true
				}
			}
		}
	}
	return model.Symbol{}, false
}

func (e *Engine) bindingForOccurrence(env *queryEnv, occ Occurrence) (model.Symbol, bool) {
	name := occ.Name
	if occ.Expr != nil && occ.Expr.Kind == ExprIdent && occ.Expr.Name != "" {
		name = occ.Expr.Name
	}
	if name == "" {
		return model.Symbol{}, false
	}
	ns := occ.NS
	if ns == model.NameSpaceNone {
		ns = model.NameSpaceOrdinary
	}
	hits, _, ok := env.lexicalLookup(name, ns, occ.Span.Start)
	if !ok || len(hits) == 0 {
		return model.Symbol{}, false
	}
	if len(hits) == 1 {
		return hits[0], true
	}
	for _, h := range hits {
		if isLocalSymbol(h) {
			return h, true
		}
	}
	return hits[0], true
}
