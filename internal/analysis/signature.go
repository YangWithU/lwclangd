package analysis

import (
	"context"
	"strings"

	"lwclangd/internal/model"
)

// SignatureHelp is the signatureHelp result for a call position.
type SignatureHelp struct {
	Signatures      []SignatureInformation
	ActiveSignature uint32
	ActiveParameter uint32
}

// SignatureInformation is one callable signature.
type SignatureInformation struct {
	Label      string
	Parameters []ParameterInformation
}

// ParameterInformation is one parameter of a signature.
type ParameterInformation struct {
	Label string
}

// SignatureHelp returns signature candidates for the call at q. It returns an
// empty result when the cursor is not in a call argument list or when the
// callee cannot be resolved (D12/D38: no guessing).
func (e *Engine) SignatureHelp(ctx context.Context, q Query) (*SignatureHelp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cp, ok := e.facts.(ContentProvider)
	if !ok {
		return &SignatureHelp{}, nil
	}
	src, ok := cp.OverlayContent(q.File)
	if !ok {
		return &SignatureHelp{}, nil
	}
	offset := int(q.Offset)
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	env, ok := e.newEnv(q.File)
	if !ok {
		return &SignatureHelp{}, nil
	}
	return e.signatureHelp(ctx, env, src, offset)
}

func (e *Engine) signatureHelp(ctx context.Context, env *queryEnv, src []byte, offset int) (*SignatureHelp, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ac, ok := e.signatureArgumentContext(env, src, offset)
	if !ok || !ac.callLike {
		return &SignatureHelp{}, nil
	}
	callee, _, ok := parseTextExprLeft(src, ac.open)
	if !ok {
		return &SignatureHelp{}, nil
	}
	resolver := newTypeResolver(env)
	ts := targetSet{}
	switch callee.Kind {
	case ExprIdent, ExprMember:
		ts = e.targetFromExprOcc(env, callee, true, Occurrence{}, false, uint32(ac.open))
	}
	if len(ts.macroCands) > 0 || len(ts.macros) > 0 {
		// Macro invocation bodies have no function-parameter semantics (D49).
		return &SignatureHelp{}, nil
	}
	var sigs []SignatureInformation
	add := func(name string, ft model.Type, label string, params []ParameterInformation) {
		if label == "" {
			label = signatureLabel(name, ft)
		}
		sigs = append(sigs, SignatureInformation{Label: label, Parameters: params})
	}
	if len(ts.symbols) > 0 {
		syms := env.collapseSameEntities(ts.symbols)
		for _, s := range syms {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			ft, ok := resolver.callableFunctionType(s, ts.lexical, uint32(offset))
			if !ok {
				continue
			}
			if !arityAllows(ft, ac.active) {
				continue
			}
			label := ""
			if s.Kind == model.SymbolFunction {
				label = hoverSignature(s)
			}
			add(s.Name, ft, label, signatureParameters(ft))
		}
	}
	if len(sigs) == 0 {
		// Function pointers, returned function pointers and parenthesized
		// callees are resolved through the expression type path.
		tr := resolver.inferExpr(callee)
		if !tr.isUnknown() {
			if ft, ok := resolver.functionType(tr.Type, uint32(offset)); ok && arityAllows(ft, ac.active) {
				add(calleeName(callee), ft, "", signatureParameters(ft))
			}
		}
	}
	if len(sigs) == 0 {
		return &SignatureHelp{}, nil
	}
	active := uint32(ac.active)
	if maxParams := len(sigs[0].Parameters); maxParams > 0 && active >= uint32(maxParams) {
		active = uint32(maxParams - 1)
	} else if maxParams == 0 {
		active = 0
	}
	return &SignatureHelp{
		Signatures:      sigs,
		ActiveSignature: 0,
		ActiveParameter: active,
	}, nil
}

// signatureArgumentContext prefers a tree-sitter derived call occurrence when
// the facts expose one, then falls back to the byte bracket scan. Both paths
// only decide where the call argument list is; the active parameter index is
// always derived from the current text so incomplete tokens work.
func (e *Engine) signatureArgumentContext(env *queryEnv, src []byte, offset int) (argumentContext, bool) {
	ac, textOK := scanArgumentContext(src, offset)
	if sp, ok := e.facts.(SyntaxProvider); ok {
		if span, ok := innermostCallSpan(sp, env.file, offset); ok {
			if textOK && ac.open >= int(span.Start) && ac.open < int(span.End) {
				return ac, true
			}
		}
	}
	if !textOK {
		return argumentContext{}, false
	}
	return ac, true
}

func innermostCallSpan(sp SyntaxProvider, file model.FileID, offset int) (model.Span, bool) {
	var best model.Span
	found := false
	for _, occ := range sp.Occurrences(file) {
		if occ.Kind != OccurrenceCall || !occ.Span.Valid() {
			continue
		}
		if uint32(offset) < occ.Span.Start || uint32(offset) > occ.Span.End {
			continue
		}
		if !found || occ.Span.Len() < best.Len() {
			best = occ.Span
			found = true
		}
	}
	return best, found
}

func calleeName(callee Expr) string {
	switch callee.Kind {
	case ExprIdent, ExprMember:
		return callee.Name
	case ExprParen, ExprDeref, ExprAddr:
		if callee.Child != nil {
			return calleeName(*callee.Child)
		}
	}
	return "?"
}

func (r *typeResolver) callableFunctionType(s model.Symbol, lexical bool, offset uint32) (model.Type, bool) {
	if s.Type.Kind == model.TFunction {
		if s.Type.Ret == nil {
			return model.Type{}, false
		}
		return s.Type, true
	}
	tr := r.inferSymbolType(s, lexical)
	if tr.isUnknown() {
		return model.Type{}, false
	}
	return r.functionType(tr.Type, offset)
}

// functionType unwraps pointer/reference/typedef wrappers to a function type.
func (r *typeResolver) functionType(t model.Type, offset uint32) (model.Type, bool) {
	cur := t
	for i := 0; i < 16; i++ {
		switch cur.Kind {
		case model.TFunction:
			if cur.Ret == nil {
				return model.Type{}, false
			}
			return cur, true
		case model.TPointer, model.TReference, model.TArray:
			cur = typeOrUnknown(cur.Elem)
		case model.TNamed:
			res := r.resolveNamedType(cur, r.env, offset)
			if res.hasTarget || res.why != model.UnknownNone {
				return model.Type{}, false
			}
			if res.typ.Kind == model.TNamed && res.typ.Name == cur.Name {
				return model.Type{}, false
			}
			cur = res.typ
		default:
			return model.Type{}, false
		}
	}
	return model.Type{}, false
}

func arityAllows(ft model.Type, active int) bool {
	arity := len(ft.Params)
	if ft.Variadic {
		return true
	}
	if arity == 0 && active == 0 {
		return true
	}
	return arity > active
}

func signatureLabel(name string, ft model.Type) string {
	params := make([]string, 0, len(ft.Params))
	for _, p := range ft.Params {
		params = append(params, TypeSpelling(p))
	}
	if ft.Variadic {
		params = append(params, "...")
	}
	ret := TypeSpelling(typeOrUnknown(ft.Ret))
	return ret + " " + name + "(" + strings.Join(params, ", ") + ")"
}

func signatureParameters(ft model.Type) []ParameterInformation {
	params := make([]ParameterInformation, 0, len(ft.Params)+1)
	for _, p := range ft.Params {
		params = append(params, ParameterInformation{Label: TypeSpelling(p)})
	}
	if ft.Variadic {
		params = append(params, ParameterInformation{Label: "..."})
	}
	return params
}
