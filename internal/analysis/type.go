package analysis

import (
	"strings"

	"lwclangd/internal/model"
)

const (
	maxResolverDepth    = 8
	maxResolverSteps    = 256
	maxTypedefHops      = 16
	maxMemberChainDepth = 8
	maxIncludeDepth     = 64
	maxWeakMemberScan   = 256
)

// TypeString returns a deterministic structural spelling of t, for example
// "Array(Pointer(int))" or "Function(Ret=Pointer(int), Params=[int])".
// Qualifiers are prefixed to the node they qualify.
func TypeString(t model.Type) string {
	return typeString(t, 0)
}

func typeString(t model.Type, depth int) string {
	if depth > 32 {
		return "unknown(depth)"
	}
	prefix := qualPrefix(t.Quals)
	switch t.Kind {
	case model.TBuiltin:
		return prefix + t.Name
	case model.TNamed:
		return prefix + t.Name
	case model.TPointer:
		return prefix + "Pointer(" + typeString(typeOrUnknown(t.Elem), depth+1) + ")"
	case model.TArray:
		return prefix + "Array(" + typeString(typeOrUnknown(t.Elem), depth+1) + ")"
	case model.TReference:
		return prefix + "Reference(" + typeString(typeOrUnknown(t.Elem), depth+1) + ")"
	case model.TFunction:
		params := make([]string, 0, len(t.Params))
		for _, p := range t.Params {
			params = append(params, typeString(p, depth+1))
		}
		s := prefix + "Function(Ret=" + typeString(typeOrUnknown(t.Ret), depth+1) + ", Params=[" + strings.Join(params, ", ") + "]"
		if t.Variadic {
			s += ", Variadic"
		}
		return s + ")"
	case model.TUnknown:
		if t.UnknownWhy == model.UnknownNone {
			return "unknown"
		}
		return "unknown(" + t.UnknownWhy.String() + ")"
	default:
		return "unknown"
	}
}

// TypeSpelling returns a C-like spelling of t, for example "int *" or
// "int (*)(int)". It is intended for hover text and diagnostics.
func TypeSpelling(t model.Type) string {
	return strings.TrimSpace(spellDecl(t, "", 0))
}

func spellDecl(t model.Type, inner string, depth int) string {
	if depth > 32 {
		return "unknown"
	}
	switch t.Kind {
	case model.TPointer:
		next := "*" + qualSuffix(t.Quals) + inner
		return spellDecl(typeOrUnknown(t.Elem), next, depth+1)
	case model.TArray:
		if startsDeclaratorOperator(inner) {
			inner = "(" + inner + ")"
		}
		next := inner + "[]" + qualSuffix(t.Quals)
		return spellDecl(typeOrUnknown(t.Elem), next, depth+1)
	case model.TReference:
		next := "&" + qualSuffix(t.Quals) + inner
		return spellDecl(typeOrUnknown(t.Elem), next, depth+1)
	case model.TFunction:
		if startsDeclaratorOperator(inner) {
			inner = "(" + inner + ")"
		}
		params := make([]string, 0, len(t.Params))
		for _, p := range t.Params {
			params = append(params, TypeSpelling(p))
		}
		if t.Variadic {
			params = append(params, "...")
		}
		next := inner + "(" + strings.Join(params, ", ") + ")" + qualSuffix(t.Quals)
		return spellDecl(typeOrUnknown(t.Ret), next, depth+1)
	case model.TBuiltin:
		return joinBase(qualPrefix(t.Quals)+t.Name, inner)
	case model.TNamed:
		return joinBase(qualPrefix(t.Quals)+t.Name, inner)
	case model.TUnknown:
		if t.UnknownWhy == model.UnknownNone {
			return "unknown"
		}
		return "unknown (" + t.UnknownWhy.String() + ")"
	default:
		return "unknown"
	}
}

func startsDeclaratorOperator(inner string) bool {
	return strings.HasPrefix(inner, "*") || strings.HasPrefix(inner, "&") || strings.HasPrefix(inner, "(")
}

func joinBase(base, inner string) string {
	if inner == "" {
		return base
	}
	if strings.HasPrefix(inner, "(") {
		return base + " " + inner
	}
	return base + " " + inner
}

func qualPrefix(q model.QualSet) string {
	if q == 0 {
		return ""
	}
	var b strings.Builder
	if q.Has(model.QualConst) {
		b.WriteString("const ")
	}
	if q.Has(model.QualVolatile) {
		b.WriteString("volatile ")
	}
	if q.Has(model.QualRestrict) {
		b.WriteString("restrict ")
	}
	if q.Has(model.QualAtomic) {
		b.WriteString("_Atomic ")
	}
	return b.String()
}

func qualSuffix(q model.QualSet) string {
	if q == 0 {
		return ""
	}
	var b strings.Builder
	if q.Has(model.QualConst) {
		b.WriteString(" const")
	}
	if q.Has(model.QualVolatile) {
		b.WriteString(" volatile")
	}
	if q.Has(model.QualRestrict) {
		b.WriteString(" restrict")
	}
	if q.Has(model.QualAtomic) {
		b.WriteString(" _Atomic")
	}
	return b.String()
}

func typeOrUnknown(t *model.Type) model.Type {
	if t == nil {
		return model.UnknownType(model.UnknownUnsupported)
	}
	return *t
}

func unknownType(why model.UnknownWhy) model.Type {
	return model.UnknownType(why)
}

// typesEqual compares two types structurally. When ignoreTopQuals is true,
// qualifiers on the top node are ignored (used for overload return agreement).
func typesEqual(a, b model.Type, ignoreTopQuals bool) bool {
	return typesEqualDepth(a, b, ignoreTopQuals, 0)
}

func typesEqualDepth(a, b model.Type, ignoreTopQuals bool, depth int) bool {
	if depth > 32 {
		return false
	}
	if a.Kind != b.Kind {
		return false
	}
	if !ignoreTopQuals && a.Quals != b.Quals {
		return false
	}
	switch a.Kind {
	case model.TUnknown:
		return a.UnknownWhy == b.UnknownWhy
	case model.TBuiltin, model.TNamed:
		if normalizeTypeName(a.Name) != normalizeTypeName(b.Name) {
			return false
		}
		if a.Target != 0 && b.Target != 0 {
			return a.Target == b.Target
		}
		return true
	case model.TPointer, model.TArray, model.TReference:
		return typesEqualDepth(typeOrUnknown(a.Elem), typeOrUnknown(b.Elem), false, depth+1)
	case model.TFunction:
		if a.Variadic != b.Variadic || len(a.Params) != len(b.Params) {
			return false
		}
		if !typesEqualDepth(typeOrUnknown(a.Ret), typeOrUnknown(b.Ret), false, depth+1) {
			return false
		}
		for i := range a.Params {
			if !typesEqualDepth(a.Params[i], b.Params[i], false, depth+1) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func normalizeTypeName(name string) string {
	return strings.Join(strings.Fields(name), " ")
}

func isAutoName(name string) bool {
	switch strings.TrimSpace(name) {
	case "auto", "__auto_type", "decltype(auto)":
		return true
	default:
		return false
	}
}

func isAutoType(t model.Type) bool {
	if t.Kind != model.TBuiltin && t.Kind != model.TNamed {
		return false
	}
	return isAutoName(t.Name)
}

// isAutoDeclType reports whether a declaration type contains auto in any
// supported shape: auto, auto*, auto&, const auto&, or auto&&.
func isAutoDeclType(t model.Type) bool {
	if isAutoType(t) {
		return true
	}
	if t.Kind == model.TReference && isRValueAutoReference(t) {
		return true
	}
	switch t.Kind {
	case model.TReference, model.TPointer:
		if t.Elem != nil && isAutoType(*t.Elem) {
			return true
		}
	}
	return false
}

// isRValueAutoReference reports a marker used by extract/tests to represent
// auto&&. The model has no rvalue-reference flag, so "&&" is carried in Name.
func isRValueAutoReference(t model.Type) bool {
	return t.Kind == model.TReference && (t.Name == "&&" || t.Name == "rvalue")
}

// declKind and declarator model the C/C++ declarator shape. The outer node
// corresponds to the operator that binds to the identifier last when reading
// the declaration from the base type, matching the grammar orientation used
// by the extractor.
type declKind uint8

const (
	declIdent declKind = iota
	declPointer
	declArray
	declFunction
	declReference
	declParen
	declInit
)

type declarator struct {
	kind     declKind
	name     string
	quals    model.QualSet
	inner    *declarator
	params   []model.Type
	variadic bool
}

// buildType applies a declarator to a base type. It implements the declarator
// matrix in IMPLEMENTATION_MAP Appendix A:
//
//	int *a[10]   -> Array(Pointer(int))
//	int (*p)[10] -> Pointer(Array(int))
//	int (*fp)(int) -> Pointer(Function(Ret=int, Params=[int]))
//	int *f(int)  -> Function(Ret=Pointer(int), Params=[int])
func buildType(base model.Type, d *declarator) model.Type {
	return buildTypeDepth(base, d, 0)
}

func buildTypeDepth(base model.Type, d *declarator, depth int) model.Type {
	if d == nil || depth > 32 {
		return base
	}
	switch d.kind {
	case declIdent:
		return base
	case declPointer:
		return buildTypeDepth(model.Type{Kind: model.TPointer, Elem: typePtr(base), Quals: d.quals}, d.inner, depth+1)
	case declArray:
		return buildTypeDepth(model.Type{Kind: model.TArray, Elem: typePtr(base), Quals: d.quals}, d.inner, depth+1)
	case declReference:
		return buildTypeDepth(model.Type{Kind: model.TReference, Elem: typePtr(base), Quals: d.quals}, d.inner, depth+1)
	case declFunction:
		params := make([]model.Type, len(d.params))
		copy(params, d.params)
		fn := model.Type{Kind: model.TFunction, Ret: typePtr(base), Params: params, Variadic: d.variadic, Quals: d.quals}
		return buildTypeDepth(fn, d.inner, depth+1)
	case declParen, declInit:
		return buildTypeDepth(base, d.inner, depth+1)
	default:
		return base
	}
}

func typePtr(t model.Type) *model.Type {
	c := t
	return &c
}

// splitTemplateName splits "shared_ptr<Node>" into ("shared_ptr", ["Node"]).
// It returns ok=false when the angle brackets are absent or unbalanced.
func splitTemplateName(name string) (string, []string, bool) {
	open := strings.IndexByte(name, '<')
	if open < 0 || !strings.HasSuffix(strings.TrimSpace(name), ">") {
		return name, nil, false
	}
	base := strings.TrimSpace(name[:open])
	inner := strings.TrimSpace(name[open+1 : strings.LastIndex(name, ">")])
	if inner == "" {
		return base, nil, true
	}
	var args []string
	depth := 0
	start := 0
	for i := 0; i < len(inner); i++ {
		switch inner[i] {
		case '<':
			depth++
		case '>':
			depth--
			if depth < 0 {
				return name, nil, false
			}
		case ',':
			if depth == 0 {
				args = append(args, strings.TrimSpace(inner[start:i]))
				start = i + 1
			}
		}
	}
	if depth != 0 {
		return name, nil, false
	}
	args = append(args, strings.TrimSpace(inner[start:]))
	return base, args, true
}

// parseSimpleType converts a simple type spelling into a model.Type. It is
// used for template arguments in smart pointer names and for small factory
// tables. Complex spellings stay as TNamed so their spelling is preserved.
// Qualifiers are attached to the layer they qualify: "const int *" is a
// pointer to const int while "int * const" is a const pointer to int.
func parseSimpleType(spelling string) model.Type {
	original := strings.TrimSpace(spelling)
	if original == "" {
		return model.UnknownType(model.UnknownUnsupported)
	}
	if strings.ContainsAny(original, "([])") {
		return model.Type{Kind: model.TNamed, Name: original}
	}
	type layer struct {
		kind  model.TypeKind
		quals model.QualSet
	}
	var (
		baseQuals model.QualSet
		baseWords []string
		layers    []layer
	)
	seenOp := false
	i := 0
	for i < len(original) {
		c := original[i]
		if c == ' ' || c == '\t' || c == '\n' {
			i++
			continue
		}
		if c == '*' || c == '&' {
			kind := model.TPointer
			if c == '&' {
				kind = model.TReference
			}
			layers = append(layers, layer{kind: kind})
			seenOp = true
			i++
			continue
		}
		j := i
		for j < len(original) && original[j] != ' ' && original[j] != '\t' && original[j] != '\n' && original[j] != '*' && original[j] != '&' {
			j++
		}
		word := original[i:j]
		i = j
		if q, ok := qualifierWord(word); ok {
			if seenOp && len(layers) > 0 {
				layers[len(layers)-1].quals |= q
			} else {
				baseQuals |= q
			}
			continue
		}
		lower := strings.ToLower(word)
		if !seenOp && (lower == "struct" || lower == "union" || lower == "enum" || lower == "class") {
			continue
		}
		if seenOp {
			return model.Type{Kind: model.TNamed, Name: original}
		}
		baseWords = append(baseWords, word)
	}
	if len(baseWords) == 0 {
		return model.Type{Kind: model.TNamed, Name: original}
	}
	baseName := strings.Join(baseWords, " ")
	var t model.Type
	if isBuiltinTypeName(baseName) {
		t = model.Type{Kind: model.TBuiltin, Name: normalizeBuiltinName(baseName), Quals: baseQuals}
	} else {
		t = model.Type{Kind: model.TNamed, Name: baseName, Quals: baseQuals}
	}
	for _, l := range layers {
		t = model.Type{Kind: l.kind, Elem: typePtr(t), Quals: l.quals}
	}
	return t
}

func qualifierWord(word string) (model.QualSet, bool) {
	switch strings.ToLower(word) {
	case "const":
		return model.QualConst, true
	case "volatile":
		return model.QualVolatile, true
	case "restrict", "__restrict", "__restrict__":
		return model.QualRestrict, true
	case "_atomic":
		return model.QualAtomic, true
	default:
		return 0, false
	}
}

func isBuiltinTypeName(s string) bool {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return false
	}
	if len(fields) == 1 {
		switch fields[0] {
		case "size_t", "ssize_t", "uint8_t", "uint16_t", "uint32_t", "uint64_t", "int8_t", "int16_t", "int32_t", "int64_t":
			return true
		}
	}
	sawSigned, sawUnsigned := false, false
	sawCore := false
	for _, f := range fields {
		switch f {
		case "signed":
			sawSigned = true
		case "unsigned":
			sawUnsigned = true
		case "void", "char", "short", "int", "long", "float", "double", "_Bool", "bool", "wchar_t", "char16_t", "char32_t":
			sawCore = true
		default:
			return false
		}
	}
	if sawSigned && sawUnsigned {
		return false
	}
	return sawCore || sawSigned || sawUnsigned
}

func normalizeBuiltinName(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// unwrapPointerLike strips one reference/array/pointer layer for member access
// and call handling. It does not resolve typedefs.
func unwrapPointerLike(t model.Type) (model.Type, bool) {
	switch t.Kind {
	case model.TReference, model.TPointer, model.TArray:
		return typeOrUnknown(t.Elem), true
	default:
		return t, false
	}
}

// unwrapToNamed strips pointer/array/reference/function-return wrappers to find
// the named or builtin type at the core.
func unwrapToNamed(t model.Type) model.Type {
	cur := t
	for i := 0; i < 16; i++ {
		switch cur.Kind {
		case model.TPointer, model.TArray, model.TReference:
			cur = typeOrUnknown(cur.Elem)
		case model.TFunction:
			cur = typeOrUnknown(cur.Ret)
		default:
			return cur
		}
	}
	return model.UnknownType(model.UnknownDepth)
}
