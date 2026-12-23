package analysis

import (
	"sort"
	"strconv"
	"strings"

	"lwclangd/internal/model"
)

type typeResult struct {
	Type       model.Type
	Confidence model.Confidence
	Why        model.UnknownWhy
	Detail     string
	Unresolved *model.UnresolvedCall
	Candidates []model.Symbol
}

func (tr typeResult) isUnknown() bool { return tr.Type.IsUnknown() }

func unknownResult(why model.UnknownWhy, detail string) typeResult {
	if why == model.UnknownNone {
		why = model.UnknownUnsupported
	}
	return typeResult{Type: model.UnknownType(why), Confidence: model.ConfidenceUnknown, Why: why, Detail: detail}
}

func knownResult(t model.Type, conf model.Confidence) typeResult {
	return typeResult{Type: t, Confidence: conf}
}

func minConfidence(a, b model.Confidence) model.Confidence {
	if a < b {
		return a
	}
	return b
}

type typeResolver struct {
	env           *queryEnv
	depth         int
	steps         int
	visited       map[string]bool
	autoVisited   map[model.SymbolID]bool
	currentSymbol model.SymbolID
	currentName   string
}

func newTypeResolver(env *queryEnv) *typeResolver {
	return &typeResolver{
		env:         env,
		visited:     make(map[string]bool, 8),
		autoVisited: make(map[model.SymbolID]bool, 4),
	}
}

func exprKey(e Expr) string {
	if e.Kind == ExprUnknown && e.Name == "" && e.Span.Start == 0 && e.Span.End == 0 {
		return ""
	}
	return strconv.Itoa(int(e.Kind)) + ":" + e.Name + ":" + strconv.FormatUint(uint64(e.Span.Start), 10) + ":" + strconv.FormatUint(uint64(e.Span.End), 10)
}

func (r *typeResolver) inferExpr(e Expr) typeResult {
	if r.depth >= maxResolverDepth {
		return unknownResult(model.UnknownDepth, "expression depth limit")
	}
	r.steps++
	if r.steps > maxResolverSteps {
		return unknownResult(model.UnknownDepth, "step budget exhausted")
	}
	key := exprKey(e)
	if key != "" {
		if r.visited[key] {
			return unknownResult(model.UnknownDepth, "expression cycle")
		}
		r.visited[key] = true
		defer delete(r.visited, key)
	}
	r.depth++
	defer func() { r.depth-- }()

	switch e.Kind {
	case ExprUnknown:
		if e.Why != model.UnknownNone {
			return unknownResult(e.Why, "unknown expression")
		}
		return unknownResult(model.UnknownUnsupported, "unknown expression")
	case ExprIdent:
		return r.inferIdent(e.Name, e.Span.Start)
	case ExprMember:
		return r.inferMember(e)
	case ExprSubscript:
		return r.inferSubscript(e)
	case ExprDeref:
		return r.inferDeref(e)
	case ExprAddr:
		return r.inferAddr(e)
	case ExprCast:
		return r.inferCast(e)
	case ExprParen:
		if e.Child == nil {
			return unknownResult(model.UnknownUnsupported, "empty parentheses")
		}
		return r.inferExpr(*e.Child)
	case ExprCall:
		return r.inferCall(e)
	case ExprLiteral:
		if e.Type.IsUnknown() {
			if e.Why != model.UnknownNone {
				return unknownResult(e.Why, "literal type unknown")
			}
			return unknownResult(model.UnknownUnsupported, "literal type missing")
		}
		return knownResult(e.Type, model.ConfidenceStrong)
	case ExprNew:
		if e.Type.IsUnknown() {
			if e.Why != model.UnknownNone {
				return unknownResult(e.Why, "new type unknown")
			}
			return unknownResult(model.UnknownUnsupported, "new type missing")
		}
		alloc := e.Type
		// new T[n] allocates an array whose value is Pointer(T); the model
		// carries the allocated type with or without an array wrapper.
		if alloc.Kind == model.TArray {
			alloc = typeOrUnknown(alloc.Elem)
		}
		t, _ := r.resolveTypeTargets(alloc, e.Span.Start, 0)
		return knownResult(model.Type{Kind: model.TPointer, Elem: typePtr(t)}, model.ConfidenceStrong)
	case ExprTemp:
		if e.Type.IsUnknown() {
			if e.Why != model.UnknownNone {
				return unknownResult(e.Why, "temporary type unknown")
			}
			return unknownResult(model.UnknownUnsupported, "temporary type missing")
		}
		t, _ := r.resolveTypeTargets(e.Type, e.Span.Start, 0)
		return knownResult(t, model.ConfidenceStrong)
	case ExprThis:
		return r.inferThis(e)
	case ExprType:
		return r.inferTypeExpr(e)
	case ExprUnsupported:
		if e.Why != model.UnknownNone {
			return unknownResult(e.Why, "unsupported expression")
		}
		return unknownResult(model.UnknownUnsupported, "unsupported expression")
	default:
		return unknownResult(model.UnknownUnsupported, "unsupported expression")
	}
}

func (r *typeResolver) inferIdent(name string, offset uint32) typeResult {
	if name == "" {
		return unknownResult(model.UnknownUnsupported, "empty identifier")
	}
	if r.currentSymbol != 0 && name == r.currentName {
		// A local declaration cannot see itself in its initializer.
		if _, _, ok := r.env.lexicalLookup(name, model.NameSpaceOrdinary, offset); !ok {
			return unknownResult(model.UnknownInitializer, "self reference")
		}
	}
	if macro, ok := r.pickMacro(name, offset); ok {
		if res, handled := r.macroTypeResult(macro); handled {
			return res
		}
	}
	hits, scopeKind, ok := r.env.lexicalLookup(name, model.NameSpaceOrdinary, offset)
	if ok {
		for _, s := range hits {
			if s.ID == r.currentSymbol && r.currentSymbol != 0 {
				return unknownResult(model.UnknownInitializer, "self reference")
			}
		}
		return r.inferSymbolGroup(hits, true, scopeKind)
	}
	global := r.env.globalCandidates(name, model.NameSpaceOrdinary)
	if len(global) == 0 {
		return unknownResult(model.UnknownUnresolvedTypedef, "unresolved name")
	}
	return r.inferSymbolGroup(global, false, model.ScopeFile)
}

func (r *typeResolver) inferSymbolGroup(syms []model.Symbol, lexical bool, scopeKind model.ScopeKind) typeResult {
	syms = r.env.collapseSameEntities(syms)
	if len(syms) == 1 {
		return r.inferSymbolType(syms[0], lexical)
	}
	allFunc := true
	allSame := true
	var first model.Type
	for i, s := range syms {
		if s.Kind != model.SymbolFunction {
			allFunc = false
		}
		tr := r.inferSymbolType(s, lexical)
		if tr.isUnknown() {
			return typeResult{
				Type:       model.UnknownType(tr.Why),
				Confidence: model.ConfidenceUnknown,
				Why:        tr.Why,
				Detail:     tr.Detail,
				Candidates: syms,
			}
		}
		if i == 0 {
			first = tr.Type
			continue
		}
		if !typesEqual(first, tr.Type, true) {
			allSame = false
		}
	}
	if allFunc {
		return typeResult{
			Type:       model.UnknownType(model.UnknownOverload),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownOverload,
			Detail:     "overloaded function used as value",
			Candidates: syms,
		}
	}
	if allSame {
		return typeResult{Type: first, Confidence: model.ConfidenceWeak, Candidates: syms}
	}
	return typeResult{
		Type:       model.UnknownType(model.UnknownAmbiguous),
		Confidence: model.ConfidenceUnknown,
		Why:        model.UnknownAmbiguous,
		Detail:     "declarations disagree on type",
		Candidates: syms,
	}
}

func (r *typeResolver) inferSymbolType(s model.Symbol, lexical bool) typeResult {
	if isAutoDeclType(s.Type) {
		if r.autoVisited[s.ID] {
			return unknownResult(model.UnknownDepth, "auto deduction cycle")
		}
		ip, ok := r.env.e.facts.(InitializerProvider)
		if !ok {
			return unknownResult(model.UnknownInitializer, "auto without initializer")
		}
		init, ok := ip.Initializer(s.File, s.ID)
		if !ok {
			return unknownResult(model.UnknownInitializer, "auto without initializer")
		}
		r.autoVisited[s.ID] = true
		defer delete(r.autoVisited, s.ID)
		return r.inferAutoDecl(s.Type, init, s.ID, s.Name)
	}
	switch s.Kind {
	case model.SymbolTypedef, model.SymbolTypeAlias, model.SymbolStruct, model.SymbolUnion, model.SymbolClass, model.SymbolEnum:
		return knownResult(model.Type{Kind: model.TNamed, Name: s.Name, Target: s.ID}, model.ConfidenceStrong)
	case model.SymbolEnumerator:
		if s.Type.Kind == model.TUnknown {
			return knownResult(model.Type{Kind: model.TBuiltin, Name: "int"}, model.ConfidenceStrong)
		}
	}
	if s.Type.Kind == model.TUnknown {
		why := s.Type.UnknownWhy
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
			if s.Flags.Has(model.FlagSplitByDirective) {
				why = model.UnknownParseError
			}
		}
		return typeResult{Type: model.UnknownType(why), Confidence: model.ConfidenceUnknown, Why: why, Candidates: []model.Symbol{s}}
	}
	if s.Type.Kind == model.TFunction && s.Type.Ret == nil {
		return unknownResult(model.UnknownUnsupported, "function without return type")
	}
	conf := model.ConfidenceStrong
	if lexical {
		conf = model.ConfidenceExact
	}
	tr := typeResult{Type: s.Type, Confidence: conf, Candidates: []model.Symbol{s}}
	if s.Type.Kind == model.TNamed && s.Type.Target == 0 && !strings.Contains(s.Type.Name, "<") {
		tr.Detail = "unresolved named type"
	}
	return tr
}

func (r *typeResolver) inferAutoDecl(decl model.Type, init Expr, selfID model.SymbolID, selfName string) typeResult {
	prevID, prevName := r.currentSymbol, r.currentName
	r.currentSymbol, r.currentName = selfID, selfName
	defer func() {
		r.currentSymbol, r.currentName = prevID, prevName
	}()

	mode, autoQuals, ptrQuals, ok := autoDeclShape(decl)
	if !ok {
		return unknownResult(model.UnknownInitializer, "unsupported auto shape")
	}
	if mode == autoModeRValue {
		return unknownResult(model.UnknownUnsupported, "auto rvalue reference")
	}
	initRes := r.inferExpr(init)
	if initRes.isUnknown() {
		why := model.UnknownInitializer
		switch initRes.Why {
		case model.UnknownDepth, model.UnknownMacro, model.UnknownParseError, model.UnknownTemplate, model.UnknownAmbiguous, model.UnknownOverload:
			why = initRes.Why
		}
		return unknownResult(why, initRes.Detail)
	}
	t := initRes.Type
	conf := minConfidence(initRes.Confidence, model.ConfidenceStrong)

	switch mode {
	case autoModeValue:
		if t.Kind == model.TReference {
			t = typeOrUnknown(t.Elem)
		}
		if t.Kind == model.TArray {
			elem := typeOrUnknown(t.Elem)
			t = model.Type{Kind: model.TPointer, Elem: typePtr(elem), Quals: t.Quals}
		}
		if t.Kind == model.TUnknown {
			return unknownResult(model.UnknownInitializer, "auto initializer type unknown")
		}
		t.Quals |= autoQuals
		return knownResult(t, conf)
	case autoModeReference:
		var elem model.Type
		if t.Kind == model.TReference {
			elem = typeOrUnknown(t.Elem)
			if t.Quals != 0 {
				elem.Quals |= t.Quals
			}
		} else {
			elem = t
		}
		if elem.Kind == model.TUnknown {
			return unknownResult(model.UnknownInitializer, "auto reference initializer unknown")
		}
		elem.Quals |= autoQuals
		return knownResult(model.Type{Kind: model.TReference, Elem: typePtr(elem)}, conf)
	case autoModePointer:
		if t.Kind == model.TReference {
			t = typeOrUnknown(t.Elem)
		}
		if t.Kind == model.TArray {
			elem := typeOrUnknown(t.Elem)
			t = model.Type{Kind: model.TPointer, Elem: typePtr(elem), Quals: t.Quals}
		}
		if t.Kind != model.TPointer {
			return unknownResult(model.UnknownInitializer, "auto* initializer is not a pointer")
		}
		elem := typeOrUnknown(t.Elem)
		if elem.Kind == model.TUnknown {
			return unknownResult(model.UnknownInitializer, "auto* pointee unknown")
		}
		elem.Quals |= autoQuals
		return knownResult(model.Type{Kind: model.TPointer, Elem: typePtr(elem), Quals: t.Quals | ptrQuals}, conf)
	default:
		return unknownResult(model.UnknownUnsupported, "unsupported auto shape")
	}
}

type autoMode uint8

const (
	autoModeValue autoMode = iota
	autoModeReference
	autoModePointer
	autoModeRValue
)

func autoDeclShape(decl model.Type) (autoMode, model.QualSet, model.QualSet, bool) {
	if isAutoType(decl) {
		return autoModeValue, decl.Quals, 0, true
	}
	switch decl.Kind {
	case model.TReference:
		if isRValueAutoReference(decl) {
			return autoModeRValue, 0, 0, true
		}
		if decl.Elem == nil {
			return 0, 0, 0, false
		}
		inner := *decl.Elem
		if isAutoType(inner) {
			return autoModeReference, inner.Quals | decl.Quals, 0, true
		}
		return 0, 0, 0, false
	case model.TPointer:
		if decl.Elem == nil {
			return 0, 0, 0, false
		}
		inner := *decl.Elem
		if isAutoType(inner) {
			return autoModePointer, inner.Quals, decl.Quals, true
		}
		return 0, 0, 0, false
	default:
		return 0, 0, 0, false
	}
}

func (r *typeResolver) inferMember(e Expr) typeResult {
	if e.Child == nil {
		return unknownResult(model.UnknownUnsupported, "member access without receiver")
	}
	recv := r.inferExpr(*e.Child)
	if recv.isUnknown() {
		why := recv.Why
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
		}
		return typeResult{
			Type:       model.UnknownType(why),
			Confidence: model.ConfidenceUnknown,
			Why:        why,
			Detail:     "receiver unknown",
			Candidates: recv.Candidates,
		}
	}
	mr := r.resolveMember(recv.Type, recv.Confidence, e.Arrow, e.Name, nil, e.Span.Start)
	return mr.typeRes
}

func (r *typeResolver) inferSubscript(e Expr) typeResult {
	if e.Child == nil {
		return unknownResult(model.UnknownUnsupported, "subscript without receiver")
	}
	base := r.inferExpr(*e.Child)
	if base.isUnknown() {
		return base
	}
	t, _, why, detail := r.resolveCoreType(base.Type, e.Span.Start)
	if why != model.UnknownNone {
		return unknownResult(why, detail)
	}
	switch t.Kind {
	case model.TPointer, model.TArray, model.TReference:
		elem := typeOrUnknown(t.Elem)
		if elem.IsUnknown() {
			return unknownResult(model.UnknownUnsupported, "subscript element unknown")
		}
		return knownResult(elem, minConfidence(base.Confidence, model.ConfidenceStrong))
	default:
		return unknownResult(model.UnknownUnsupported, "subscript on non-array")
	}
}

func (r *typeResolver) inferDeref(e Expr) typeResult {
	if e.Child == nil {
		return unknownResult(model.UnknownUnsupported, "dereference without operand")
	}
	base := r.inferExpr(*e.Child)
	if base.isUnknown() {
		return base
	}
	t, _, why, detail := r.resolveCoreType(base.Type, e.Span.Start)
	if why != model.UnknownNone {
		return unknownResult(why, detail)
	}
	switch t.Kind {
	case model.TPointer, model.TArray, model.TReference:
		elem := typeOrUnknown(t.Elem)
		if elem.IsUnknown() {
			return unknownResult(model.UnknownUnsupported, "dereference element unknown")
		}
		return knownResult(elem, minConfidence(base.Confidence, model.ConfidenceStrong))
	default:
		return unknownResult(model.UnknownUnsupported, "dereference of non-pointer")
	}
}

func (r *typeResolver) inferAddr(e Expr) typeResult {
	if e.Child == nil {
		return unknownResult(model.UnknownUnsupported, "address-of without operand")
	}
	base := r.inferExpr(*e.Child)
	if base.isUnknown() {
		return base
	}
	t := base.Type
	if t.Kind == model.TReference {
		t = typeOrUnknown(t.Elem)
	}
	if t.IsUnknown() {
		return unknownResult(model.UnknownUnsupported, "address-of operand unknown")
	}
	return knownResult(model.Type{Kind: model.TPointer, Elem: typePtr(t)}, base.Confidence)
}

func (r *typeResolver) inferCast(e Expr) typeResult {
	if e.Type.IsUnknown() {
		if e.Why != model.UnknownNone {
			return unknownResult(e.Why, "cast type unknown")
		}
		return unknownResult(model.UnknownUnsupported, "cast type missing")
	}
	t, why := r.resolveTypeTargets(e.Type, e.Span.Start, 0)
	if why != model.UnknownNone {
		return unknownResult(why, "cast type unresolved")
	}
	return knownResult(t, model.ConfidenceStrong)
}

func (r *typeResolver) inferThis(e Expr) typeResult {
	if !e.Type.IsUnknown() {
		if e.Type.Kind == model.TPointer {
			return knownResult(e.Type, model.ConfidenceStrong)
		}
		return knownResult(model.Type{Kind: model.TPointer, Elem: typePtr(e.Type)}, model.ConfidenceStrong)
	}
	fn, ok := r.env.view.enclosingFunction(e.Span.Start)
	if !ok {
		return unknownResult(model.UnknownUnsupported, "this outside function")
	}
	qual := r.env.qualifierOfFunction(fn)
	if qual == "" {
		return unknownResult(model.UnknownUnsupported, "this outside class")
	}
	rec, ok := r.env.findRecordByQualified(qual)
	if !ok {
		return unknownResult(model.UnknownUnresolvedTypedef, "this class unresolved")
	}
	t := model.Type{Kind: model.TNamed, Name: r.env.qualifiedName(rec), Target: rec.ID}
	return knownResult(model.Type{Kind: model.TPointer, Elem: typePtr(t)}, model.ConfidenceStrong)
}

func (r *typeResolver) inferTypeExpr(e Expr) typeResult {
	name := e.Name
	if name == "" && e.Type.Kind == model.TNamed {
		name = e.Type.Name
	}
	if name == "" {
		return unknownResult(model.UnknownUnsupported, "empty type name")
	}
	if _, _, ok := splitTemplateName(name); ok {
		return unknownResult(model.UnknownTemplate, "template type")
	}
	if e.Type.Kind == model.TNamed && e.Type.Target != 0 {
		return knownResult(e.Type, model.ConfidenceStrong)
	}
	hint := model.NameSpaceOrdinary
	if e.Type.Kind == model.TNamed && e.Type.Name != "" {
		name = e.Type.Name
	}
	cands := r.resolveTypeSymbols(name, hint, e.Span.Start)
	if len(cands) == 0 {
		return unknownResult(model.UnknownUnresolvedTypedef, "unresolved type name")
	}
	if len(cands) > 1 {
		return typeResult{
			Type:       model.UnknownType(model.UnknownAmbiguous),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownAmbiguous,
			Detail:     "ambiguous type name",
			Candidates: cands,
		}
	}
	return knownResult(model.Type{Kind: model.TNamed, Name: name, Target: cands[0].ID}, model.ConfidenceStrong)
}

func (r *typeResolver) inferCall(e Expr) typeResult {
	if e.Child == nil {
		return unknownResult(model.UnknownUnsupported, "call without callee")
	}
	callee := *e.Child
	if res, handled := r.specialCall(callee, e); handled {
		return res
	}
	switch callee.Kind {
	case ExprIdent:
		return r.inferCallIdent(callee, e)
	case ExprMember:
		return r.inferCallMember(callee, e)
	default:
		tr := r.inferExpr(callee)
		if tr.isUnknown() {
			return tr
		}
		ret, ok, why, detail := r.unwrapFunctionType(tr.Type, e.Span.Start)
		if !ok {
			return unknownResult(why, detail)
		}
		return knownResult(ret, minConfidence(tr.Confidence, model.ConfidenceStrong))
	}
}

func (r *typeResolver) specialCall(callee, call Expr) (typeResult, bool) {
	if name, ok := qualifiedCalleeName(callee); ok {
		last := lastQualifiedSegment(name)
		switch last {
		case "move", "forward":
			if strings.HasPrefix(name, "std::") || strings.HasPrefix(name, "::std::") {
				if len(call.Args) == 0 {
					return unknownResult(model.UnknownUnsupported, "identity call without argument"), true
				}
				arg := r.inferExpr(call.Args[0])
				if arg.isUnknown() {
					return arg, true
				}
				return knownResult(arg.Type, minConfidence(arg.Confidence, model.ConfidenceStrong)), true
			}
		case "make_shared", "make_unique", "make_unique_for_overwrite":
			if len(call.TypeArgs) == 0 {
				return unknownResult(model.UnknownTemplate, "factory without template argument"), true
			}
			ptrName := "shared_ptr"
			if last != "make_shared" {
				ptrName = "unique_ptr"
			}
			arg := call.TypeArgs[0]
			argSpelling := strings.TrimSpace(TypeSpelling(arg))
			if argSpelling == "" {
				return unknownResult(model.UnknownTemplate, "factory argument empty"), true
			}
			return knownResult(model.Type{Kind: model.TNamed, Name: ptrName + "<" + argSpelling + ">"}, model.ConfidenceStrong), true
		}
	}
	return typeResult{}, false
}

func qualifiedCalleeName(callee Expr) (string, bool) {
	switch callee.Kind {
	case ExprIdent:
		return callee.Name, callee.Name != ""
	case ExprMember:
		if callee.Child == nil || callee.Child.Kind != ExprIdent {
			return "", false
		}
		return callee.Child.Name + "::" + callee.Name, callee.Name != ""
	default:
		return "", false
	}
}

func lastQualifiedSegment(name string) string {
	name = strings.TrimPrefix(name, "::")
	if idx := strings.LastIndex(name, "::"); idx >= 0 {
		return name[idx+2:]
	}
	return name
}

func (r *typeResolver) inferCallIdent(callee, call Expr) typeResult {
	name := callee.Name
	if name == "" {
		return unknownResult(model.UnknownUnsupported, "empty callee")
	}
	if macro, ok := r.pickMacro(name, callee.Span.Start); ok {
		if len(macro.Params) > 0 || macro.Class == model.MacroFunction {
			return typeResult{
				Type:       model.UnknownType(model.UnknownMacro),
				Confidence: model.ConfidenceUnknown,
				Why:        model.UnknownMacro,
				Detail:     "function-like macro call",
				Unresolved: &model.UnresolvedCall{Span: callee.Span, Name: name, Reason: "macro", CandidateCount: 0},
			}
		}
	}
	callInfo := r.callInfoFromArgs(call.Args)
	hits, _, ok := r.env.lexicalLookup(name, model.NameSpaceOrdinary, callee.Span.Start)
	if ok {
		callable := filterCallableSymbols(hits)
		if len(callable) == 0 {
			return unknownResult(model.UnknownUnsupported, "local name is not callable")
		}
		filtered := filterCallablesByCall(callable, callInfo)
		if len(filtered) == 0 {
			return typeResult{
				Type:       model.UnknownType(model.UnknownOverload),
				Confidence: model.ConfidenceUnknown,
				Why:        model.UnknownOverload,
				Detail:     "no viable overload",
				Unresolved: &model.UnresolvedCall{Span: callee.Span, Name: name, Reason: "no-viable-overload", CandidateCount: len(callable)},
			}
		}
		return r.resolveCallableSymbols(filtered, callInfo, true, name)
	}
	global := r.env.globalCandidates(name, model.NameSpaceOrdinary)
	if len(global) == 0 {
		return typeResult{
			Type:       model.UnknownType(model.UnknownUnresolvedTypedef),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownUnresolvedTypedef,
			Detail:     "no declaration",
			Unresolved: &model.UnresolvedCall{Span: callee.Span, Name: name, Reason: "no-declaration", CandidateCount: 0},
		}
	}
	callable := filterCallableSymbols(global)
	if len(callable) == 0 {
		return unknownResult(model.UnknownUnsupported, "name is not callable")
	}
	filtered := filterCallablesByCall(callable, callInfo)
	if len(filtered) == 0 {
		return typeResult{
			Type:       model.UnknownType(model.UnknownOverload),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownOverload,
			Detail:     "no viable overload",
			Unresolved: &model.UnresolvedCall{Span: callee.Span, Name: name, Reason: "no-viable-overload", CandidateCount: len(callable)},
		}
	}
	return r.resolveCallableSymbols(filtered, callInfo, false, name)
}

func (r *typeResolver) inferCallMember(callee, call Expr) typeResult {
	if callee.Child == nil {
		return unknownResult(model.UnknownUnsupported, "member call without receiver")
	}
	recv := r.inferExpr(*callee.Child)
	if recv.isUnknown() {
		why := recv.Why
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
		}
		cands := r.env.weakMemberCandidates(callee.Name)
		return typeResult{
			Type:       model.UnknownType(why),
			Confidence: model.ConfidenceUnknown,
			Why:        why,
			Detail:     "receiver unknown",
			Unresolved: &model.UnresolvedCall{Span: callee.Span, Name: callee.Name, Reason: "receiver-unknown", CandidateCount: len(cands)},
		}
	}
	callInfo := r.callInfoFromArgs(call.Args)
	mr := r.resolveMember(recv.Type, recv.Confidence, callee.Arrow, callee.Name, callInfo, callee.Span.Start)
	if mr.typeRes.isUnknown() {
		return mr.typeRes
	}
	if mr.callReturn {
		return mr.typeRes
	}
	ret, ok, why, detail := r.unwrapFunctionType(mr.typeRes.Type, callee.Span.Start)
	if !ok {
		return unknownResult(why, detail)
	}
	return knownResult(ret, minConfidence(mr.typeRes.Confidence, model.ConfidenceStrong))
}

func (r *typeResolver) callInfoFromArgs(args []Expr) *callInfo {
	ci := &callInfo{arity: len(args), known: true}
	if len(args) == 0 {
		return ci
	}
	types := make([]model.Type, len(args))
	for i, a := range args {
		res := r.inferExpr(a)
		if res.isUnknown() {
			return ci
		}
		types[i] = res.Type
	}
	ci.argTypes = types
	return ci
}

func filterCallableSymbols(syms []model.Symbol) []model.Symbol {
	out := make([]model.Symbol, 0, len(syms))
	for _, s := range syms {
		if symbolLooksCallable(s) {
			out = append(out, s)
		}
	}
	return out
}

func symbolLooksCallable(s model.Symbol) bool {
	if s.Kind == model.SymbolFunction {
		return true
	}
	if s.Type.Kind == model.TUnknown {
		return false
	}
	return typeLooksCallable(s.Type)
}

func typeLooksCallable(t model.Type) bool {
	cur := t
	for i := 0; i < 16; i++ {
		switch cur.Kind {
		case model.TFunction:
			return true
		case model.TPointer, model.TReference:
			cur = typeOrUnknown(cur.Elem)
		case model.TNamed:
			// A named typedef to a function is resolved when unwrapping.
			return true
		default:
			return false
		}
	}
	return false
}

func filterCallablesByCall(syms []model.Symbol, call *callInfo) []model.Symbol {
	if call == nil || !call.known {
		return syms
	}
	byArity := make([]model.Symbol, 0, len(syms))
	for _, s := range syms {
		arity, variadic, known := symbolArity(s)
		if !known {
			byArity = append(byArity, s)
			continue
		}
		if variadic {
			if call.arity >= arity {
				byArity = append(byArity, s)
			}
			continue
		}
		if call.arity == arity {
			byArity = append(byArity, s)
		}
	}
	if len(byArity) == 0 {
		return nil
	}
	if len(call.argTypes) == 0 {
		return byArity
	}
	exact := make([]model.Symbol, 0, len(byArity))
	for _, s := range byArity {
		if s.Type.Kind != model.TFunction || len(s.Type.Params) == 0 {
			continue
		}
		n := len(call.argTypes)
		if n > len(s.Type.Params) {
			n = len(s.Type.Params)
		}
		match := true
		for i := 0; i < n; i++ {
			if call.argTypes[i].IsUnknown() || !typesEqual(call.argTypes[i], s.Type.Params[i], true) {
				match = false
				break
			}
		}
		if match {
			exact = append(exact, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return byArity
}

func (r *typeResolver) resolveCallableSymbols(syms []model.Symbol, call *callInfo, lexical bool, name string) typeResult {
	syms = r.env.collapseSameEntities(syms)
	type callable struct {
		sym  model.Symbol
		ret  model.Type
		conf model.Confidence
	}
	var list []callable
	var unknownCands []model.Symbol
	for _, s := range syms {
		tr := r.inferSymbolType(s, lexical)
		if tr.isUnknown() {
			unknownCands = append(unknownCands, s)
			continue
		}
		ret, ok, _, _ := r.unwrapFunctionType(tr.Type, 0)
		if !ok || ret.IsUnknown() {
			unknownCands = append(unknownCands, s)
			continue
		}
		bindConf := model.ConfidenceStrong
		if s.File != r.env.file && !r.env.inClosure(s.File) {
			bindConf = model.ConfidenceWeak
		}
		list = append(list, callable{sym: s, ret: ret, conf: minConfidence(tr.Confidence, bindConf)})
	}
	if len(list) == 0 {
		if len(unknownCands) == 1 {
			return r.inferSymbolType(unknownCands[0], lexical)
		}
		return typeResult{
			Type:       model.UnknownType(model.UnknownUnsupported),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownUnsupported,
			Detail:     "callee not callable",
			Candidates: syms,
			Unresolved: &model.UnresolvedCall{Name: name, Reason: "not-callable", CandidateCount: len(syms)},
		}
	}
	if len(list) == 1 && len(unknownCands) == 0 {
		return typeResult{Type: list[0].ret, Confidence: list[0].conf, Candidates: []model.Symbol{list[0].sym}}
	}
	first := list[0].ret
	allSame := true
	for _, c := range list[1:] {
		if !typesEqual(first, c.ret, true) {
			allSame = false
			break
		}
	}
	if allSame && len(unknownCands) == 0 {
		cands := make([]model.Symbol, 0, len(list))
		for _, c := range list {
			cands = append(cands, c.sym)
		}
		return typeResult{Type: first, Confidence: model.ConfidenceWeak, Candidates: cands}
	}
	return typeResult{
		Type:       model.UnknownType(model.UnknownOverload),
		Confidence: model.ConfidenceUnknown,
		Why:        model.UnknownOverload,
		Detail:     "overloads disagree on return type",
		Candidates: syms,
		Unresolved: &model.UnresolvedCall{Name: name, Reason: "ambiguous-overload", CandidateCount: len(syms)},
	}
}

func (r *typeResolver) unwrapFunctionType(t model.Type, offset uint32) (model.Type, bool, model.UnknownWhy, string) {
	cur := t
	for i := 0; i < 16; i++ {
		switch cur.Kind {
		case model.TFunction:
			if cur.Ret == nil {
				return model.Type{}, false, model.UnknownUnsupported, "function without return type"
			}
			ret := *cur.Ret
			if ret.IsUnknown() {
				why := ret.UnknownWhy
				if why == model.UnknownNone {
					why = model.UnknownUnsupported
				}
				return model.Type{}, false, why, "return type unknown"
			}
			return ret, true, model.UnknownNone, ""
		case model.TPointer, model.TReference:
			cur = typeOrUnknown(cur.Elem)
		case model.TNamed:
			res := r.resolveNamedType(cur, r.env, offset)
			if res.why != model.UnknownNone && !res.hasTarget {
				return model.Type{}, false, res.why, res.detail
			}
			if res.hasTarget && (res.target.Kind == model.SymbolTypedef || res.target.Kind == model.SymbolTypeAlias) {
				cur = res.typ
				continue
			}
			if res.hasTarget && (res.target.Kind == model.SymbolClass || res.target.Kind == model.SymbolStruct || res.target.Kind == model.SymbolUnion || res.target.Kind == model.SymbolEnum) {
				return model.Type{}, false, model.UnknownUnsupported, "not callable"
			}
			if res.typ.Kind == model.TNamed && res.typ.Name == cur.Name {
				return model.Type{}, false, model.UnknownUnresolvedTypedef, "unresolved callable type"
			}
			cur = res.typ
		case model.TUnknown:
			why := cur.UnknownWhy
			if why == model.UnknownNone {
				why = model.UnknownUnsupported
			}
			return model.Type{}, false, why, "callee type unknown"
		default:
			return model.Type{}, false, model.UnknownUnsupported, "not callable"
		}
	}
	return model.Type{}, false, model.UnknownDepth, "callable unwrap depth"
}

type memberResult struct {
	symbols    []model.Symbol
	typeRes    typeResult
	callReturn bool
	viaBase    bool
	viaAnon    bool
	viaTypedef bool
}

func (r *typeResolver) resolveMember(recvType model.Type, recvConf model.Confidence, arrow bool, name string, call *callInfo, offset uint32) memberResult {
	cur, viaTypedef, why, detail := r.resolveCoreType(recvType, offset)
	if why != model.UnknownNone {
		// Template smart pointers such as shared_ptr<Node> cannot be resolved
		// as a record, but their template argument still gives the pointee.
		if arrow && cur.Kind == model.TNamed {
			if pointee, ok := r.smartPointerPointee(cur, nil, offset); ok {
				if rec, ok := r.recordForNamed(pointee, offset); ok && isRecordKind(rec.Kind) {
					return r.memberLookup(rec, name, call, recvConf, true, offset)
				}
			}
		}
		return memberResult{typeRes: unknownResult(why, detail)}
	}
	switch cur.Kind {
	case model.TReference:
		cur = typeOrUnknown(cur.Elem)
	case model.TUnknown:
		why := cur.UnknownWhy
		if why == model.UnknownNone {
			why = model.UnknownUnsupported
		}
		return memberResult{typeRes: unknownResult(why, "receiver unknown")}
	}
	if arrow {
		switch cur.Kind {
		case model.TPointer:
			elem, vtd, why, detail := r.resolveCoreType(typeOrUnknown(cur.Elem), offset)
			if why != model.UnknownNone {
				return memberResult{typeRes: unknownResult(why, detail)}
			}
			if elem.Kind == model.TPointer {
				return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
			}
			cur = elem
			viaTypedef = viaTypedef || vtd
		case model.TArray:
			elem, vtd, why, detail := r.resolveCoreType(typeOrUnknown(cur.Elem), offset)
			if why != model.UnknownNone {
				return memberResult{typeRes: unknownResult(why, detail)}
			}
			if elem.Kind == model.TPointer {
				return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
			}
			cur = elem
			viaTypedef = viaTypedef || vtd
		case model.TNamed:
			recSym, ok := r.recordForNamed(cur, offset)
			if !ok {
				if pointee, ok := r.smartPointerPointee(cur, nil, offset); ok {
					cur = pointee
					break
				}
				return memberResult{typeRes: unknownResult(model.UnknownUnresolvedTypedef, "unresolved receiver type")}
			}
			if isRecordKind(recSym.Kind) {
				if pointee, ok := r.smartPointerPointee(cur, &recSym, offset); ok {
					cur = pointee
					break
				}
				return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_pointer")}
			}
			return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
		default:
			return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_pointer")}
		}
	} else {
		switch cur.Kind {
		case model.TPointer:
			return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
		case model.TNamed:
		default:
			return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
		}
	}
	recSym, ok := r.recordForNamed(cur, offset)
	if !ok {
		return memberResult{typeRes: unknownResult(model.UnknownUnresolvedTypedef, "unresolved receiver type")}
	}
	if !isRecordKind(recSym.Kind) {
		return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "not_record")}
	}
	return r.memberLookup(recSym, name, call, recvConf, viaTypedef, offset)
}

func (r *typeResolver) memberLookup(rec model.Symbol, name string, call *callInfo, recvConf model.Confidence, viaTypedef bool, offset uint32) memberResult {
	members := r.env.memberSymbols(rec, name)
	viaAnon := false
	if len(members) == 0 {
		members, viaAnon = r.anonymousMembers(rec, name, offset)
	}
	viaBase := false
	if len(members) == 0 {
		members, viaBase = r.baseMembers(rec, name, offset)
	}
	if len(members) == 0 {
		if r.env.recordIncomplete(rec) {
			return memberResult{typeRes: unknownResult(model.UnknownUnresolvedTypedef, "record_incomplete")}
		}
		return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "member_not_found")}
	}
	members = dedupeSymbols(members)
	members = filterMemberTemplates(members)
	members = r.env.collapseSameEntities(members)
	if len(members) == 0 {
		return memberResult{typeRes: unknownResult(model.UnknownUnsupported, "member_not_found")}
	}
	if call != nil {
		filtered := filterMemberSymbolsByCall(members, call)
		if len(filtered) == 0 {
			return memberResult{
				symbols: members,
				typeRes: typeResult{
					Type:       model.UnknownType(model.UnknownOverload),
					Confidence: model.ConfidenceUnknown,
					Why:        model.UnknownOverload,
					Detail:     "no viable overload",
					Candidates: members,
					Unresolved: &model.UnresolvedCall{Name: name, Reason: "no-viable-overload", CandidateCount: len(members)},
				},
				viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef,
			}
		}
		tr := r.resolveCallableSymbols(filtered, call, false, name)
		return memberResult{symbols: filtered, typeRes: tr, callReturn: !tr.isUnknown(), viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef}
	}
	if len(members) == 1 {
		tr := r.inferSymbolType(members[0], false)
		if tr.isUnknown() {
			tr.Candidates = members
			return memberResult{symbols: members, typeRes: tr, viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef}
		}
		hint := model.ConfidenceStrong
		switch {
		case viaBase || viaAnon || viaTypedef:
			hint = model.ConfidenceStrong
		case recvConf <= model.ConfidenceWeak:
			hint = model.ConfidenceWeak
		case recvConf >= model.ConfidenceStrong:
			hint = recvConf
		}
		tr.Confidence = minConfidence(tr.Confidence, hint)
		return memberResult{symbols: members, typeRes: tr, viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef}
	}
	allFunc := true
	for _, m := range members {
		if m.Kind != model.SymbolFunction {
			allFunc = false
			break
		}
	}
	if allFunc {
		return memberResult{
			symbols: members,
			typeRes: typeResult{
				Type:       model.UnknownType(model.UnknownOverload),
				Confidence: model.ConfidenceUnknown,
				Why:        model.UnknownOverload,
				Detail:     "overloaded member used as value",
				Candidates: members,
			},
			viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef,
		}
	}
	first := r.inferSymbolType(members[0], false)
	if first.isUnknown() {
		first.Candidates = members
		return memberResult{symbols: members, typeRes: first, viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef}
	}
	same := true
	for _, m := range members[1:] {
		tr := r.inferSymbolType(m, false)
		if tr.isUnknown() || !typesEqual(first.Type, tr.Type, true) {
			same = false
			break
		}
	}
	if same {
		return memberResult{
			symbols: members,
			typeRes: typeResult{Type: first.Type, Confidence: model.ConfidenceWeak, Candidates: members},
			viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef,
		}
	}
	return memberResult{
		symbols: members,
		typeRes: typeResult{
			Type:       model.UnknownType(model.UnknownAmbiguous),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownAmbiguous,
			Detail:     "ambiguous member type",
			Candidates: members,
		},
		viaBase: viaBase, viaAnon: viaAnon, viaTypedef: viaTypedef,
	}
}

func filterMemberTemplates(in []model.Symbol) []model.Symbol {
	out := make([]model.Symbol, 0, len(in))
	for _, s := range in {
		if isTemplateSymbolStatic(s) {
			continue
		}
		out = append(out, s)
	}
	return out
}

func isTemplateSymbolStatic(s model.Symbol) bool {
	if s.Type.UnknownWhy == model.UnknownTemplate {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(s.Signature), "template") {
		return true
	}
	return strings.HasPrefix(strings.TrimSpace(s.QualifiedName), "template")
}

func filterMemberSymbolsByCall(members []model.Symbol, call *callInfo) []model.Symbol {
	byArity := make([]model.Symbol, 0, len(members))
	for _, s := range members {
		arity, variadic, known := symbolArity(s)
		if !known {
			byArity = append(byArity, s)
			continue
		}
		if variadic {
			if call.arity >= arity {
				byArity = append(byArity, s)
			}
			continue
		}
		if call.arity == arity {
			byArity = append(byArity, s)
		}
	}
	if len(byArity) == 0 {
		return nil
	}
	if len(call.argTypes) == 0 {
		return byArity
	}
	exact := make([]model.Symbol, 0, len(byArity))
	for _, s := range byArity {
		if s.Type.Kind != model.TFunction || len(s.Type.Params) == 0 {
			continue
		}
		n := len(call.argTypes)
		if n > len(s.Type.Params) {
			n = len(s.Type.Params)
		}
		match := true
		for i := 0; i < n; i++ {
			if call.argTypes[i].IsUnknown() || !typesEqual(call.argTypes[i], s.Type.Params[i], true) {
				match = false
				break
			}
		}
		if match {
			exact = append(exact, s)
		}
	}
	if len(exact) > 0 {
		return exact
	}
	return byArity
}

func (r *typeResolver) anonymousMembers(rec model.Symbol, name string, offset uint32) ([]model.Symbol, bool) {
	var out []model.Symbol
	for _, m := range r.env.membersOf(rec) {
		if m.Kind != model.SymbolField {
			continue
		}
		if !m.Flags.Has(model.FlagAnonymous) && m.Name != "" {
			continue
		}
		core, _, why, _ := r.resolveCoreType(m.Type, offset)
		if why != model.UnknownNone || core.Kind != model.TNamed {
			continue
		}
		anonRec, ok := r.recordForNamed(core, offset)
		if !ok || !isRecordKind(anonRec.Kind) {
			continue
		}
		hits := r.env.memberSymbols(anonRec, name)
		if len(hits) > 0 {
			out = append(out, hits...)
		}
	}
	return out, len(out) > 0
}

func (r *typeResolver) baseMembers(rec model.Symbol, name string, offset uint32) ([]model.Symbol, bool) {
	visited := map[model.SymbolID]bool{rec.ID: true}
	level := r.env.baseRecords(rec)
	for depth := 0; depth < maxMemberChainDepth && len(level) > 0; depth++ {
		var hits []model.Symbol
		var next []model.Symbol
		for _, base := range level {
			if visited[base.ID] {
				continue
			}
			visited[base.ID] = true
			h := r.env.memberSymbols(base, name)
			if len(h) > 0 {
				hits = append(hits, h...)
			}
			next = append(next, r.env.baseRecords(base)...)
		}
		if len(hits) > 0 {
			return dedupeSymbols(hits), true
		}
		level = next
	}
	return nil, false
}

func (r *typeResolver) recordForNamed(t model.Type, offset uint32) (model.Symbol, bool) {
	if t.Kind != model.TNamed {
		return model.Symbol{}, false
	}
	if t.Target != 0 {
		if s, ok := r.env.lookupSymbolByID(t.Target); ok {
			if s.Kind == model.SymbolTypedef || s.Kind == model.SymbolTypeAlias {
				res := r.resolveNamedType(t, r.env, offset)
				if res.hasTarget {
					return r.preferRecordDefinition(res.target), true
				}
				return model.Symbol{}, false
			}
			if isRecordKind(s.Kind) || s.Kind == model.SymbolEnum {
				return r.preferRecordDefinition(s), true
			}
			return s, true
		}
	}
	cands := r.resolveTypeSymbols(t.Name, model.NameSpaceOrdinary, offset)
	if len(cands) == 0 {
		return model.Symbol{}, false
	}
	sym, ok := r.pickTypeSymbol(cands)
	if !ok {
		return model.Symbol{}, false
	}
	if sym.Kind == model.SymbolTypedef || sym.Kind == model.SymbolTypeAlias {
		res := r.resolveNamedType(model.Type{Kind: model.TNamed, Name: sym.Name, Target: sym.ID}, r.env, offset)
		if res.hasTarget {
			return r.preferRecordDefinition(res.target), true
		}
		return model.Symbol{}, false
	}
	return r.preferRecordDefinition(sym), true
}

// preferRecordDefinition returns the definition of a record or enum symbol
// when only a forward declaration was resolved.
func (r *typeResolver) preferRecordDefinition(s model.Symbol) model.Symbol {
	if s.IsDefinition() || (!isRecordKind(s.Kind) && s.Kind != model.SymbolEnum) {
		return s
	}
	ns := s.NS
	if ns == model.NameSpaceNone {
		ns = model.NameSpaceOrdinary
	}
	for _, c := range r.env.globalCandidates(s.Name, ns) {
		if !c.IsDefinition() || (!isRecordKind(c.Kind) && c.Kind != model.SymbolEnum) {
			continue
		}
		if r.env.sameEntity(s, c) {
			return c
		}
	}
	return s
}

func (r *typeResolver) smartPointerPointee(cur model.Type, recSym *model.Symbol, offset uint32) (model.Type, bool) {
	if cur.Kind != model.TNamed {
		return model.Type{}, false
	}
	base, args, ok := splitTemplateName(cur.Name)
	baseLast := lastQualifiedSegment(base)
	switch baseLast {
	case "shared_ptr", "unique_ptr", "weak_ptr":
		if ok && len(args) > 0 {
			return parseSimpleType(args[0]), true
		}
	}
	if recSym != nil {
		if elem := r.env.memberSymbols(*recSym, "element_type"); len(elem) == 1 {
			tr := r.inferSymbolType(elem[0], false)
			if !tr.isUnknown() {
				return tr.Type, true
			}
		}
		if ops := r.env.memberSymbols(*recSym, "operator->"); len(ops) > 0 {
			tr := r.inferSymbolType(ops[0], false)
			if !tr.isUnknown() {
				if tr.Type.Kind == model.TFunction && tr.Type.Ret != nil {
					ret := *tr.Type.Ret
					if ret.Kind == model.TPointer {
						return typeOrUnknown(ret.Elem), true
					}
					return ret, true
				}
				if tr.Type.Kind == model.TPointer {
					return typeOrUnknown(tr.Type.Elem), true
				}
			}
		}
	}
	return model.Type{}, false
}

type namedResolution struct {
	typ        model.Type
	target     model.Symbol
	hasTarget  bool
	viaTypedef bool
	why        model.UnknownWhy
	detail     string
}

func (r *typeResolver) resolveCoreType(t model.Type, offset uint32) (model.Type, bool, model.UnknownWhy, string) {
	cur := t
	viaTypedef := false
	for i := 0; i < 16; i++ {
		if cur.Kind == model.TReference {
			cur = typeOrUnknown(cur.Elem)
			continue
		}
		if cur.Kind != model.TNamed {
			return cur, viaTypedef, model.UnknownNone, ""
		}
		res := r.resolveNamedType(cur, r.env, offset)
		if res.viaTypedef {
			viaTypedef = true
		}
		if res.hasTarget {
			if isRecordKind(res.target.Kind) || res.target.Kind == model.SymbolEnum {
				return res.typ, viaTypedef, model.UnknownNone, ""
			}
			if res.target.Kind == model.SymbolTypedef || res.target.Kind == model.SymbolTypeAlias {
				cur = res.typ
				continue
			}
		}
		if res.why != model.UnknownNone {
			return res.typ, viaTypedef, res.why, res.detail
		}
		return res.typ, viaTypedef, model.UnknownNone, ""
	}
	return cur, viaTypedef, model.UnknownDepth, "typedef chain depth"
}

func (r *typeResolver) resolveNamedType(t model.Type, env *queryEnv, offset uint32) namedResolution {
	if t.Kind != model.TNamed {
		return namedResolution{typ: t}
	}
	cur := t
	visited := make(map[model.SymbolID]bool, 4)
	hops := 0
	for {
		if cur.Kind != model.TNamed {
			return namedResolution{typ: cur, viaTypedef: hops > 0}
		}
		if isAutoType(cur) {
			return namedResolution{typ: cur, why: model.UnknownInitializer, detail: "auto type"}
		}
		if strings.Contains(cur.Name, "<") {
			return namedResolution{typ: cur, why: model.UnknownTemplate, detail: "template type"}
		}
		var sym model.Symbol
		var ok bool
		if cur.Target != 0 {
			sym, ok = env.lookupSymbolByID(cur.Target)
			if !ok {
				return namedResolution{typ: cur, why: model.UnknownUnresolvedTypedef, detail: "target symbol missing"}
			}
		} else {
			cands := r.resolveTypeSymbols(cur.Name, model.NameSpaceOrdinary, offset)
			if len(cands) == 0 {
				return namedResolution{typ: cur, why: model.UnknownUnresolvedTypedef, detail: "unresolved typedef or record"}
			}
			sym, ok = r.pickTypeSymbol(cands)
			if !ok {
				return namedResolution{typ: cur, why: model.UnknownAmbiguous, detail: "ambiguous type name"}
			}
		}
		if sym.Kind == model.SymbolTypedef || sym.Kind == model.SymbolTypeAlias {
			if visited[sym.ID] {
				return namedResolution{typ: cur, why: model.UnknownUnresolvedTypedef, detail: "typedef cycle"}
			}
			visited[sym.ID] = true
			hops++
			if hops > maxTypedefHops {
				return namedResolution{typ: cur, why: model.UnknownDepth, detail: "typedef hop limit"}
			}
			if sym.Target != 0 {
				if target, ok := env.lookupSymbolByID(sym.Target); ok {
					if target.Kind == model.SymbolTypedef || target.Kind == model.SymbolTypeAlias {
						cur = model.Type{Kind: model.TNamed, Name: target.Name, Target: target.ID}
						continue
					}
					if isRecordKind(target.Kind) || target.Kind == model.SymbolEnum {
						// A typedef such as "typedef struct S *SP" carries a
						// pointer in sym.Type; only use Target directly when
						// the alias is a bare named type.
						bareTarget := sym.Type.Kind == model.TUnknown ||
							(sym.Type.Kind == model.TNamed &&
								(sym.Type.Name == "" || sym.Type.Name == cur.Name || sym.Type.Target == target.ID))
						if bareTarget {
							return namedResolution{
								typ:        model.Type{Kind: model.TNamed, Name: cur.Name, Target: target.ID, Quals: cur.Quals},
								target:     target,
								hasTarget:  true,
								viaTypedef: true,
							}
						}
					}
				}
			}
			if sym.Type.Kind == model.TUnknown {
				why := sym.Type.UnknownWhy
				if why == model.UnknownNone {
					why = model.UnknownUnresolvedTypedef
				}
				return namedResolution{typ: sym.Type, why: why, detail: "typedef target unknown", viaTypedef: true}
			}
			cur = sym.Type
			if cur.Kind == model.TNamed {
				continue
			}
			return namedResolution{typ: cur, viaTypedef: true}
		}
		if isRecordKind(sym.Kind) || sym.Kind == model.SymbolEnum {
			return namedResolution{
				typ:        model.Type{Kind: model.TNamed, Name: cur.Name, Target: sym.ID, Quals: cur.Quals},
				target:     sym,
				hasTarget:  true,
				viaTypedef: hops > 0,
			}
		}
		return namedResolution{typ: cur, why: model.UnknownUnresolvedTypedef, detail: "name is not a type"}
	}
}

func (r *typeResolver) resolveTypeSymbols(name string, hint model.NameSpace, offset uint32) []model.Symbol {
	if name == "" || strings.Contains(name, "<") {
		return nil
	}
	nsOrder := []model.NameSpace{model.NameSpaceOrdinary}
	if hint == model.NameSpaceTag {
		nsOrder = []model.NameSpace{model.NameSpaceTag, model.NameSpaceOrdinary}
	} else if r.env.view.facts.Lang == model.LangCPP {
		nsOrder = []model.NameSpace{model.NameSpaceOrdinary, model.NameSpaceTag}
	}
	for _, ns := range nsOrder {
		hits, _, ok := r.env.lexicalLookup(name, ns, offset)
		if !ok {
			continue
		}
		types := filterTypeSymbols(hits)
		if len(types) > 0 {
			return dedupeSymbols(types)
		}
		// A local non-type binding shadows the type name.
		return nil
	}
	for _, ns := range nsOrder {
		types := filterTypeSymbols(r.env.globalCandidates(name, ns))
		if len(types) > 0 {
			return dedupeSymbols(types)
		}
	}
	return nil
}

// typeSymbolsAllowTemplates resolves a type name without the template
// exclusion, including only symbols that look like types. It is used by
// template-lite so a main template declaration can be found by its base name.
func (env *queryEnv) typeSymbolsAllowTemplates(name string, hint model.NameSpace, offset uint32) []model.Symbol {
	if name == "" {
		return nil
	}
	nsOrder := []model.NameSpace{model.NameSpaceOrdinary}
	if hint == model.NameSpaceTag {
		nsOrder = []model.NameSpace{model.NameSpaceTag, model.NameSpaceOrdinary}
	} else if env.view.facts.Lang == model.LangCPP {
		nsOrder = []model.NameSpace{model.NameSpaceOrdinary, model.NameSpaceTag}
	}
	for _, ns := range nsOrder {
		hits, _, ok := env.lexicalLookup(name, ns, offset)
		if !ok {
			continue
		}
		types := filterTypeSymbols(hits)
		if len(types) > 0 {
			return dedupeSymbols(types)
		}
		return nil
	}
	for _, ns := range nsOrder {
		types := filterTypeSymbols(env.globalCandidatesAllowTemplates(name, ns))
		if len(types) > 0 {
			return dedupeSymbols(types)
		}
	}
	return nil
}

// resolveTemplateTypeSymbols resolves a type spelling with template
// arguments. An explicit specialization whose symbol name carries the full
// arguments wins over the main template found by the base name.
func (env *queryEnv) resolveTemplateTypeSymbols(name string, hint model.NameSpace, offset uint32) []model.Symbol {
	base, _, ok := splitTemplateName(name)
	if !ok {
		return nil
	}
	if exact := env.typeSymbolsAllowTemplates(name, hint, offset); len(exact) > 0 {
		return exact
	}
	cands := env.typeSymbolsAllowTemplates(base, hint, offset)
	out := make([]model.Symbol, 0, len(cands))
	for _, s := range cands {
		if s.Flags.Has(model.FlagTemplate) || env.e.isTemplateSymbol(s) {
			out = append(out, s)
		}
	}
	return dedupeSymbols(out)
}

func filterTypeSymbols(syms []model.Symbol) []model.Symbol {
	out := make([]model.Symbol, 0, len(syms))
	for _, s := range syms {
		if isTypeSymbolKind(s.Kind) {
			out = append(out, s)
		}
	}
	return out
}

func isTypeSymbolKind(k model.SymbolKind) bool {
	switch k {
	case model.SymbolTypedef, model.SymbolTypeAlias, model.SymbolStruct, model.SymbolUnion, model.SymbolClass, model.SymbolEnum:
		return true
	default:
		return false
	}
}

func isRecordKind(k model.SymbolKind) bool {
	return k == model.SymbolStruct || k == model.SymbolUnion || k == model.SymbolClass
}

func (r *typeResolver) pickTypeSymbol(cands []model.Symbol) (model.Symbol, bool) {
	if len(cands) == 0 {
		return model.Symbol{}, false
	}
	if len(cands) == 1 {
		return cands[0], true
	}
	ranked := make([]candidate, 0, len(cands))
	for _, s := range cands {
		c := newSymbolCandidate(s, false, false, false, model.ScopeFile)
		r.env.prepareCandidate(&c, buildOptions{kind: queryTypeDefinition})
		ranked = append(ranked, c)
	}
	sortCandidates(ranked, queryTypeDefinition)
	top := ranked[0]
	for _, c := range ranked[1:] {
		if c.tier != top.tier || c.distance != top.distance || c.guard != top.guard {
			return top.sym, true
		}
		if c.sym.ID == top.sym.ID {
			continue
		}
		if r.env.sameEntity(top.sym, c.sym) {
			continue
		}
		if isTypeSymbolKind(top.sym.Kind) && isTypeSymbolKind(c.sym.Kind) && typesEqual(top.sym.Type, c.sym.Type, true) {
			continue
		}
		return model.Symbol{}, false
	}
	return top.sym, true
}

func (r *typeResolver) resolveTypeTargets(t model.Type, offset uint32, depth int) (model.Type, model.UnknownWhy) {
	if depth > 16 {
		return model.UnknownType(model.UnknownDepth), model.UnknownDepth
	}
	switch t.Kind {
	case model.TNamed:
		if t.Target != 0 || strings.Contains(t.Name, "<") {
			return t, model.UnknownNone
		}
		cands := r.resolveTypeSymbols(t.Name, model.NameSpaceOrdinary, offset)
		if len(cands) == 0 {
			return t, model.UnknownNone
		}
		sym, ok := r.pickTypeSymbol(cands)
		if !ok {
			return t, model.UnknownNone
		}
		t.Target = sym.ID
		return t, model.UnknownNone
	case model.TPointer, model.TArray, model.TReference:
		if t.Elem == nil {
			return t, model.UnknownNone
		}
		elem, why := r.resolveTypeTargets(*t.Elem, offset, depth+1)
		t.Elem = typePtr(elem)
		return t, why
	case model.TFunction:
		if t.Ret != nil {
			ret, why := r.resolveTypeTargets(*t.Ret, offset, depth+1)
			t.Ret = typePtr(ret)
			if why != model.UnknownNone {
				return t, why
			}
		}
		params := make([]model.Type, len(t.Params))
		for i, p := range t.Params {
			pt, why := r.resolveTypeTargets(p, offset, depth+1)
			params[i] = pt
			if why != model.UnknownNone {
				return t, why
			}
		}
		t.Params = params
		return t, model.UnknownNone
	default:
		return t, model.UnknownNone
	}
}

func (r *typeResolver) pickMacro(name string, offset uint32) (model.Macro, bool) {
	cands := r.env.macroCandidates(name, offset)
	if len(cands) == 0 {
		return model.Macro{}, false
	}
	bestReal := cands[0].macro.Span.Valid()
	bestDist := cands[0].distance
	var top []macroCandidate
	for _, c := range cands {
		if c.macro.Span.Valid() != bestReal || c.distance != bestDist {
			break
		}
		top = append(top, c)
	}
	if len(top) == 1 {
		return top[0].macro, true
	}
	first := top[0].macro
	for _, c := range top[1:] {
		if c.file == top[0].file {
			// Same file: the latest definition before offset wins.
			continue
		}
		if c.macro.Body != first.Body || c.macro.Class != first.Class || c.macro.Alias != first.Alias {
			return model.Macro{}, false
		}
	}
	return first, true
}

func (r *typeResolver) macroTypeResult(m model.Macro) (typeResult, bool) {
	if len(m.Params) > 0 || m.Class == model.MacroFunction {
		return typeResult{
			Type:       model.UnknownType(model.UnknownMacro),
			Confidence: model.ConfidenceUnknown,
			Why:        model.UnknownMacro,
			Detail:     "function-like macro",
		}, true
	}
	switch m.Class {
	case model.MacroTypeName:
		spelling := strings.TrimSpace(m.Alias)
		if spelling == "" {
			spelling = strings.TrimSpace(m.Body)
		}
		if spelling == "" {
			return unknownResult(model.UnknownMacro, "macro type name without body"), true
		}
		return knownResult(parseSimpleType(spelling), model.ConfidenceStrong), true
	case model.MacroConstant, model.MacroValue:
		if m.Value != nil {
			return knownResult(model.Type{Kind: model.TBuiltin, Name: "int"}, model.ConfidenceStrong), true
		}
		if isIntegerLiteral(strings.TrimSpace(m.Body)) {
			return knownResult(model.Type{Kind: model.TBuiltin, Name: "int"}, model.ConfidenceStrong), true
		}
		return unknownResult(model.UnknownMacro, "macro value not evaluable"), true
	case model.MacroObject:
		if isIntegerLiteral(strings.TrimSpace(m.Body)) {
			return knownResult(model.Type{Kind: model.TBuiltin, Name: "int"}, model.ConfidenceStrong), true
		}
		return unknownResult(model.UnknownMacro, "object macro"), true
	default:
		return unknownResult(model.UnknownMacro, "opaque macro"), true
	}
}

func isIntegerLiteral(s string) bool {
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		if len(s) == 2 {
			return false
		}
		for _, r := range s[2:] {
			if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F') || r == 'u' || r == 'U' || r == 'l' || r == 'L') {
				return false
			}
		}
		return true
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || r == 'u' || r == 'U' || r == 'l' || r == 'L') {
			return false
		}
	}
	return true
}

// memberSymbols and record helpers live on queryEnv because they consult the
// Facts index.

func (env *queryEnv) lookupSymbolByID(id model.SymbolID) (model.Symbol, bool) {
	if env.view != nil {
		if s, ok := env.view.symbols[id]; ok {
			return s, true
		}
	}
	if env.ctxView != nil {
		if s, ok := env.ctxView.symbols[id]; ok {
			return s, true
		}
	}
	return env.e.facts.SymbolByID(id)
}

func (env *queryEnv) recordScope(rec model.Symbol) model.ScopeID {
	fv, ok := env.e.view(rec.File)
	if !ok {
		return 0
	}
	recQual := env.qualifiedName(rec)
	best := model.ScopeID(0)
	bestScore := 0
	for _, sc := range fv.scopeList {
		switch sc.Kind {
		case model.ScopeRecord, model.ScopeClass, model.ScopeEnum:
		case model.ScopeNamespace:
			if rec.Kind != model.SymbolNamespace {
				continue
			}
		default:
			continue
		}
		contain := rec.Span.Valid() && sc.Span.Valid() && sc.Span.Start >= rec.Span.Start && sc.Span.End <= rec.Span.End
		nameMatch := (rec.Name != "" && sc.Name == rec.Name) ||
			(recQual != "" && normalizeQualified(sc.Qualified) == recQual)
		score := 0
		switch {
		case contain && nameMatch:
			score = 3
		case nameMatch:
			score = 2
		case contain && (rec.Name == "" || sc.Name == ""):
			score = 1
		}
		if score == 0 {
			continue
		}
		if best == 0 || score > bestScore || (score == bestScore && scopeLess(sc, fv.scopes[best])) {
			best = sc.ID
			bestScore = score
		}
	}
	return best
}

func (env *queryEnv) isDirectMember(rec, s model.Symbol) bool {
	if s.ID == rec.ID || isLocalSymbol(s) {
		return false
	}
	recScope := env.recordScope(rec)
	if recScope != 0 && s.Scope == recScope {
		return true
	}
	if s.File == rec.File && s.Kind == model.SymbolField && (s.Flags.Has(model.FlagAnonymous) || s.Name == "") {
		if s.Scope == 0 || recScope == 0 || s.Scope == recScope {
			recQual := env.qualifiedName(rec)
			scopePath := normalizeQualified(s.ScopePath)
			if scopePath == "" || recQual == "" || scopePath == recQual || scopePath == normalizeQualified(rec.Name) {
				return true
			}
		}
	}
	scopeKnown := false
	if s.Scope != 0 {
		if fv, ok := env.e.view(s.File); ok {
			if sc, ok := fv.scopes[s.Scope]; ok {
				scopeKnown = true
				if sc.Kind == model.ScopeClass || sc.Kind == model.ScopeRecord || sc.Kind == model.ScopeEnum {
					// Member of a different record/class/enum scope.
					return false
				}
			}
		}
	}
	if s.File != rec.File && s.Kind != model.SymbolFunction {
		return false
	}
	if scopeKnown && s.Kind != model.SymbolFunction {
		return false
	}
	recQual := env.qualifiedName(rec)
	if recQual == "" {
		return false
	}
	return parentQualified(env.qualifiedName(s)) == recQual
}

func (env *queryEnv) membersOf(rec model.Symbol) []model.Symbol {
	var out []model.Symbol
	if fv, ok := env.e.view(rec.File); ok {
		for _, s := range fv.symbolList {
			if env.isDirectMember(rec, s) {
				out = append(out, s)
			}
		}
	}
	return dedupeSymbols(out)
}

func (env *queryEnv) memberSymbols(rec model.Symbol, name string) []model.Symbol {
	seen := make(map[model.SymbolID]bool)
	var out []model.Symbol
	add := func(s model.Symbol) {
		if seen[s.ID] {
			return
		}
		seen[s.ID] = true
		if name != "" && s.Name != name {
			return
		}
		if isLocalSymbol(s) || env.e.isTemplateSymbol(s) {
			return
		}
		if !env.isDirectMember(rec, s) {
			return
		}
		out = append(out, s)
	}
	if fv, ok := env.e.view(rec.File); ok {
		for _, s := range fv.symbolList {
			if name != "" && s.Name != name {
				continue
			}
			add(s)
		}
	}
	if name != "" {
		for _, ns := range []model.NameSpace{model.NameSpaceMember, model.NameSpaceOrdinary, model.NameSpaceNone} {
			for _, s := range env.e.facts.SymbolsByName(ns, name) {
				add(s)
			}
		}
		if env.ctxView != nil {
			for _, s := range env.ctxView.symbolList {
				if s.Name == name {
					add(s)
				}
			}
		}
	}
	return dedupeSymbols(out)
}

func (env *queryEnv) baseRecords(rec model.Symbol) []model.Symbol {
	var out []model.Symbol
	seen := make(map[model.SymbolID]bool)
	if bp, ok := env.e.facts.(BaseProvider); ok {
		for _, id := range bp.Bases(rec.File, rec.ID) {
			if s, ok := env.lookupSymbolByID(id); ok && isRecordKind(s.Kind) {
				if !seen[s.ID] {
					seen[s.ID] = true
					out = append(out, s)
				}
			}
		}
	}
	if len(out) == 0 && (rec.Kind == model.SymbolClass || rec.Kind == model.SymbolStruct) && rec.Target != 0 {
		if s, ok := env.lookupSymbolByID(rec.Target); ok && isRecordKind(s.Kind) {
			if !seen[s.ID] {
				seen[s.ID] = true
				out = append(out, s)
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (env *queryEnv) recordIncomplete(rec model.Symbol) bool {
	f, ok := env.e.factsFor(rec.File)
	if !ok {
		return true
	}
	if f.ParseErrors > 0 || f.ParseStopped || rec.Flags.Has(model.FlagSplitByDirective) || rec.Type.UnknownWhy == model.UnknownParseError {
		return true
	}
	if (isRecordKind(rec.Kind) || rec.Kind == model.SymbolEnum) && !rec.IsDefinition() {
		return true
	}
	for _, m := range env.membersOf(rec) {
		state, _, known := env.guardState(m.File, m.Guard)
		if !known || state != model.GuardActive {
			return true
		}
	}
	return false
}

func (env *queryEnv) looksLikeMember(s model.Symbol) bool {
	if s.Kind == model.SymbolField || s.NS == model.NameSpaceMember {
		return true
	}
	if s.Scope != 0 {
		if fv, ok := env.e.view(s.File); ok {
			if sc, ok := fv.scopes[s.Scope]; ok {
				if sc.Kind == model.ScopeClass || sc.Kind == model.ScopeRecord || sc.Kind == model.ScopeEnum {
					return true
				}
			}
		}
	}
	parent := parentQualified(env.qualifiedName(s))
	if parent == "" {
		return false
	}
	_, ok := env.findRecordByQualified(parent)
	return ok
}

func (env *queryEnv) weakMemberCandidates(name string) []model.Symbol {
	if name == "" {
		return nil
	}
	seen := make(map[model.SymbolID]bool)
	var out []model.Symbol
	add := func(s model.Symbol) {
		if seen[s.ID] || s.Name != name {
			return
		}
		seen[s.ID] = true
		if isLocalSymbol(s) || env.e.isTemplateSymbol(s) || !env.staticVisible(s) {
			return
		}
		if !env.looksLikeMember(s) {
			return
		}
		if len(out) >= maxWeakMemberScan {
			return
		}
		out = append(out, s)
	}
	for _, s := range env.view.symbolList {
		add(s)
	}
	if env.ctxView != nil {
		for _, s := range env.ctxView.symbolList {
			add(s)
		}
	}
	for _, ns := range []model.NameSpace{model.NameSpaceMember, model.NameSpaceOrdinary} {
		for _, s := range env.e.facts.SymbolsByName(ns, name) {
			add(s)
		}
	}
	return dedupeSymbols(out)
}

func (env *queryEnv) resolveTypeSymbols(name string, hint model.NameSpace, offset uint32) []model.Symbol {
	r := newTypeResolver(env)
	return r.resolveTypeSymbols(name, hint, offset)
}

func (r *typeResolver) typeDefTargetsFromSymbol(s model.Symbol) []model.Symbol {
	switch s.Kind {
	case model.SymbolTypedef, model.SymbolTypeAlias:
		return r.followTypedefSymbol(s, map[model.SymbolID]bool{})
	case model.SymbolStruct, model.SymbolUnion, model.SymbolClass, model.SymbolEnum:
		var defs []model.Symbol
		for _, c := range r.env.globalCandidates(s.Name, s.NS) {
			if r.env.sameEntity(s, c) && c.IsDefinition() {
				defs = append(defs, c)
			}
		}
		if len(defs) > 0 {
			return dedupeSymbols(defs)
		}
		return []model.Symbol{s}
	case model.SymbolVariable, model.SymbolField, model.SymbolParameter:
		return r.typeDefTargetsFromType(s.Type, s.Span.Start)
	case model.SymbolFunction:
		if s.Type.Kind == model.TFunction && s.Type.Ret != nil {
			return r.typeDefTargetsFromType(*s.Type.Ret, s.Span.Start)
		}
		return r.typeDefTargetsFromType(s.Type, s.Span.Start)
	case model.SymbolEnumerator:
		if fv, ok := r.env.e.view(s.File); ok {
			if sc, ok := fv.scopes[s.Scope]; ok && sc.Kind == model.ScopeEnum {
				if rec, ok := fv.containerForScope(sc); ok {
					return []model.Symbol{rec}
				}
			}
		}
		return nil
	default:
		return r.typeDefTargetsFromType(s.Type, s.Span.Start)
	}
}

func (r *typeResolver) followTypedefSymbol(s model.Symbol, visited map[model.SymbolID]bool) []model.Symbol {
	if visited[s.ID] {
		return nil
	}
	visited[s.ID] = true
	if s.Target != 0 {
		if target, ok := r.env.lookupSymbolByID(s.Target); ok {
			if target.Kind == model.SymbolTypedef || target.Kind == model.SymbolTypeAlias {
				return r.followTypedefSymbol(target, visited)
			}
			if isRecordKind(target.Kind) || target.Kind == model.SymbolEnum || isTypeSymbolKind(target.Kind) {
				return []model.Symbol{target}
			}
		}
	}
	if t := s.Type; t.Kind != model.TUnknown {
		if targets := r.typeDefTargetsFromTypeVisited(t, s.Span.Start, visited); len(targets) > 0 {
			return targets
		}
	}
	return nil
}

func (r *typeResolver) typeDefTargetsFromType(t model.Type, offset uint32) []model.Symbol {
	return r.typeDefTargetsFromTypeVisited(t, offset, map[model.SymbolID]bool{})
}

func (r *typeResolver) typeDefTargetsFromTypeVisited(t model.Type, offset uint32, visited map[model.SymbolID]bool) []model.Symbol {
	cur := t
	for i := 0; i < 16; i++ {
		switch cur.Kind {
		case model.TPointer, model.TArray, model.TReference:
			cur = typeOrUnknown(cur.Elem)
		case model.TFunction:
			if cur.Ret == nil {
				return nil
			}
			cur = *cur.Ret
		default:
			i = 16
		}
	}
	if cur.Kind != model.TNamed {
		return nil
	}
	if cur.Target != 0 {
		if target, ok := r.env.lookupSymbolByID(cur.Target); ok {
			if target.Kind == model.SymbolTypedef || target.Kind == model.SymbolTypeAlias {
				return r.followTypedefSymbol(target, visited)
			}
			if isTypeSymbolKind(target.Kind) {
				return []model.Symbol{target}
			}
		}
	}
	res := r.resolveNamedType(cur, r.env, offset)
	if res.hasTarget {
		target := res.target
		if target.Kind == model.SymbolTypedef || target.Kind == model.SymbolTypeAlias {
			return r.followTypedefSymbol(target, visited)
		}
		return []model.Symbol{target}
	}
	cands := r.resolveTypeSymbols(cur.Name, model.NameSpaceOrdinary, offset)
	if len(cands) == 0 {
		return nil
	}
	sym, ok := r.pickTypeSymbol(cands)
	if !ok {
		return nil
	}
	if sym.Kind == model.SymbolTypedef || sym.Kind == model.SymbolTypeAlias {
		return r.followTypedefSymbol(sym, visited)
	}
	if isTypeSymbolKind(sym.Kind) {
		return []model.Symbol{sym}
	}
	return nil
}

// collapseSameEntities merges declarations and definitions of the same entity
// when they agree on type. Conflicting declarations (same name, different
// types) are kept so callers can report an ambiguity instead of guessing.
func (env *queryEnv) collapseSameEntities(syms []model.Symbol) []model.Symbol {
	if len(syms) < 2 {
		return syms
	}
	sorted := append([]model.Symbol(nil), syms...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		if a.IsDefinition() != b.IsDefinition() {
			return a.IsDefinition()
		}
		ga, _, _ := env.guardState(a.File, a.Guard)
		gb, _, _ := env.guardState(b.File, b.Guard)
		if ga != gb {
			return guardRank(ga) < guardRank(gb)
		}
		if (a.File == env.file) != (b.File == env.file) {
			return a.File == env.file
		}
		return symbolLess(a, b)
	})
	out := make([]model.Symbol, 0, len(sorted))
	for _, s := range sorted {
		merged := false
		for i := range out {
			o := out[i]
			if !env.sameEntity(o, s) {
				continue
			}
			if typesEqual(o.Type, s.Type, true) {
				merged = true
				break
			}
			if o.Type.IsUnknown() && !s.Type.IsUnknown() {
				out[i] = s
				merged = true
				break
			}
			if s.Type.IsUnknown() {
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, s)
		}
	}
	return out
}
