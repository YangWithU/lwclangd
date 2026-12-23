package analysis

import (
	"context"
	"sort"
	"strings"

	"lwclangd/internal/model"
)

// SemanticTokenType classifies one identifier token for the LSP semantic
// tokens protocol. The declaration order mirrors the legend advertised by the
// LSP layer; keep the two lists in sync.
type SemanticTokenType uint8

const (
	SemanticTokenMacro SemanticTokenType = iota
	SemanticTokenFunction
	SemanticTokenMethod
	SemanticTokenVariable
	SemanticTokenParameter
	SemanticTokenTypeName
	SemanticTokenStruct
	SemanticTokenEnum
	SemanticTokenEnumMember
	SemanticTokenNamespace
	SemanticTokenProperty
	SemanticTokenKeyword
)

// String returns the LSP legend name of the token type.
func (t SemanticTokenType) String() string {
	switch t {
	case SemanticTokenMacro:
		return "macro"
	case SemanticTokenFunction:
		return "function"
	case SemanticTokenMethod:
		return "method"
	case SemanticTokenVariable:
		return "variable"
	case SemanticTokenParameter:
		return "parameter"
	case SemanticTokenTypeName:
		return "type"
	case SemanticTokenStruct:
		return "struct"
	case SemanticTokenEnum:
		return "enum"
	case SemanticTokenEnumMember:
		return "enumMember"
	case SemanticTokenNamespace:
		return "namespace"
	case SemanticTokenProperty:
		return "property"
	case SemanticTokenKeyword:
		return "keyword"
	default:
		return "variable"
	}
}

// SemanticToken is one classified name occurrence in a file. Span is a byte
// range in the original file; the transport converts it to line/UTF-16
// coordinates and delta-encodes it.
type SemanticToken struct {
	Span model.Span
	Type SemanticTokenType
}

// SemanticTokens maps the current facts' use-site occurrences for file to
// classified identifier tokens. It never caches; callers get a fresh result
// from the current overlay/index generation.
//
// OccurrenceCall is skipped (its span covers the whole call expression, not a
// name), occurrences in Inactive guard regions are dropped, and duplicate
// spans (the same member name recorded by both the call and field-access
// paths) collapse to one token.
func (e *Engine) SemanticTokens(ctx context.Context, file model.FileID) ([]SemanticToken, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	env, ok := e.newEnv(file)
	if !ok {
		return nil, nil
	}
	occs := env.view.facts.Occurrences
	out := make([]SemanticToken, 0, len(occs))
	seen := make(map[model.Span]bool, len(occs))
	for i := range occs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		occ := &occs[i]
		if occ.Kind == model.OccurrenceCall || occ.Name == "" || !occ.Span.Valid() {
			continue
		}
		state, _, _ := env.view.guardState(occ.Guard)
		if state == model.GuardInactive {
			continue
		}
		span := semanticTokenSpan(occ)
		if !span.Valid() {
			continue
		}
		if seen[span] {
			continue
		}
		typ, keep := e.semanticTokenType(env, file, occ)
		if !keep {
			continue
		}
		seen[span] = true
		out = append(out, SemanticToken{Span: span, Type: typ})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Span.Start != out[j].Span.Start {
			return out[i].Span.Start < out[j].Span.Start
		}
		if out[i].Span.End != out[j].Span.End {
			return out[i].Span.End < out[j].Span.End
		}
		return out[i].Type < out[j].Type
	})
	return out, nil
}

// semanticTokenSpan narrows a template instantiation occurrence to its base
// name so semantic highlighting colors Foo in "Foo<int>", not the arguments.
func semanticTokenSpan(occ *model.SymbolOccurrence) model.Span {
	sp := occ.Span
	if occ.Kind != model.OccurrenceType {
		return sp
	}
	base, _, ok := splitTemplateName(occ.Name)
	if !ok {
		return sp
	}
	offset := 0
	if idx := strings.LastIndex(base, "::"); idx >= 0 {
		offset = idx + 2
	}
	start := sp.Start + uint32(offset)
	end := start + uint32(len(base)-offset)
	if end > sp.End {
		end = sp.End
	}
	if start >= end {
		return sp
	}
	return model.Span{Start: start, End: end}
}

func (e *Engine) semanticTokenType(env *queryEnv, file model.FileID, occ *model.SymbolOccurrence) (SemanticTokenType, bool) {
	if occ.Kind == model.OccurrenceType {
		if mc := env.macroCandidates(occ.Name, occ.Span.Start); len(mc) > 0 {
			return macroSemanticTokenType(mc[0].macro.Class), true
		}
	}
	ts := e.semanticTargetSet(env, file, occ)
	if len(ts.macros) > 0 || len(ts.macroCands) > 0 {
		var class model.MacroClass
		if len(ts.macroCands) > 0 {
			class = ts.macroCands[0].macro.Class
		} else {
			class = ts.macros[0].Class
		}
		return macroSemanticTokenType(class), true
	}
	if len(ts.symbols) == 0 {
		return fallbackSemanticTokenType(occ.Kind), true
	}
	opts := buildOptions{kind: queryDefinition, call: ts.call}
	cands := e.collectEntityCandidates(env, ts, opts)
	if len(cands) == 0 {
		return fallbackSemanticTokenType(occ.Kind), true
	}
	for i := range cands {
		env.prepareCandidate(&cands[i], opts)
	}
	sortCandidates(cands, queryDefinition)
	sym := cands[0].sym
	typ, ok := e.semanticTokenTypeForSymbol(env, sym)
	if !ok {
		return 0, false
	}
	return typ, true
}

func (e *Engine) semanticTargetSet(env *queryEnv, file model.FileID, occ *model.SymbolOccurrence) targetSet {
	// A use-site occurrence can coincide with a declaration name (the
	// occurrence collector records definition names too). Prefer the symbol
	// there so local parameters and variables get their declared kind instead
	// of falling through to an unresolved-identifier downgrade.
	if sym, ok := env.view.symbolAtNameOffset(occ.Span.Start); ok {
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
	occurrence := Occurrence{Span: occ.Span, Name: occ.Name, NS: occ.NS, Write: occ.Write}
	switch occ.Kind {
	case model.OccurrenceType:
		occurrence.Kind = OccurrenceType
	case model.OccurrenceMacro:
		occurrence.Kind = OccurrenceMacro
	case model.OccurrenceMember:
		occurrence.Kind = OccurrenceMember
	default:
		occurrence.Kind = OccurrenceIdent
	}
	var expr Expr
	hasExpr := false
	if sp, ok := e.facts.(SyntaxProvider); ok {
		expr, hasExpr = sp.ExprAt(file, occ.Span.Start)
	}
	return e.targetFromExprOcc(env, expr, hasExpr, occurrence, true, occ.Span.Start)
}

func fallbackSemanticTokenType(kind model.OccurrenceKind) SemanticTokenType {
	switch kind {
	case model.OccurrenceType:
		return SemanticTokenTypeName
	case model.OccurrenceMacro:
		return SemanticTokenMacro
	default:
		return SemanticTokenVariable
	}
}

func macroSemanticTokenType(class model.MacroClass) SemanticTokenType {
	switch class {
	case model.MacroQualifier, model.MacroAttribute, model.MacroTypeName:
		return SemanticTokenKeyword
	default:
		return SemanticTokenMacro
	}
}

func (e *Engine) semanticTokenTypeForSymbol(env *queryEnv, sym model.Symbol) (SemanticTokenType, bool) {
	switch sym.Kind {
	case model.SymbolMacro:
		return macroSemanticTokenType(e.macroClassForSymbol(sym)), true
	case model.SymbolFunction:
		if e.symbolIsMethod(env, sym) {
			return SemanticTokenMethod, true
		}
		return SemanticTokenFunction, true
	case model.SymbolVariable:
		return SemanticTokenVariable, true
	case model.SymbolParameter:
		return SemanticTokenParameter, true
	case model.SymbolField:
		return SemanticTokenProperty, true
	case model.SymbolTypedef, model.SymbolTypeAlias:
		return SemanticTokenTypeName, true
	case model.SymbolStruct, model.SymbolUnion, model.SymbolClass:
		return SemanticTokenStruct, true
	case model.SymbolEnum:
		return SemanticTokenEnum, true
	case model.SymbolEnumerator:
		return SemanticTokenEnumMember, true
	case model.SymbolNamespace:
		return SemanticTokenNamespace, true
	case model.SymbolLabel:
		return 0, false
	default:
		return SemanticTokenVariable, true
	}
}

func (e *Engine) symbolIsMethod(env *queryEnv, sym model.Symbol) bool {
	if sym.Kind != model.SymbolFunction {
		return false
	}
	if sym.NS == model.NameSpaceMember {
		return true
	}
	switch env.symbolScopeKind(sym) {
	case model.ScopeClass, model.ScopeRecord:
		return true
	}
	parent := parentQualified(env.qualifiedName(sym))
	if parent == "" {
		return false
	}
	_, ok := env.findRecordByQualified(parent)
	return ok
}

func (e *Engine) macroClassForSymbol(sym model.Symbol) model.MacroClass {
	if sym.Kind != model.SymbolMacro {
		return model.MacroUnknown
	}
	fv, ok := e.view(sym.File)
	if !ok {
		return model.MacroUnknown
	}
	for i := range fv.macroList {
		m := &fv.macroList[i]
		if m.Name != sym.Name {
			continue
		}
		if m.Span.Contains(sym.NameSpan.Start) || m.Span == sym.Span {
			return m.Class
		}
	}
	return model.MacroUnknown
}
