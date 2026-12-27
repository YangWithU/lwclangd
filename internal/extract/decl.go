package extract

import (
	"sort"
	"strings"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

const maxWalkDepth = 512
const maxDeclDepth = 64

type cursor struct {
	scope     model.ScopeID
	scopePath string
	scopeKind model.ScopeKind
	local     bool
	inRecord  bool
	inClass   bool
	inEnum    bool
}

type paramInfo struct {
	name     string
	nameSpan model.Span
	typ      model.Type
	span     model.Span
	node     parse.Node
}

type declResult struct {
	typ          model.Type
	name         string
	nameSpan     model.Span
	nameNode     parse.Node
	qualParts    []string
	isDestructor bool
	isOperator   bool
	params       []paramInfo
	variadic     bool
	sigSpan      model.Span
	bindings     []bindingName
	hasInit      bool
}

type bindingName struct {
	name string
	span model.Span
}

type extractState struct {
	file       model.FileID
	src        []byte
	lang       model.Lang
	fileScope  model.ScopeID
	scopes     []model.Scope
	symbols    []model.Symbol
	scopesByQ  map[string]model.ScopeID
	typeSyms   map[string]model.SymbolID
	qualKinds  map[string]model.ScopeKind
	errSpans   []model.Span
	blankToks  []blankToken
	modsAt     map[int][]string
	typedefs   map[string]bool
	baseNames  map[model.SymbolID]string
	guards     *guardBuild
	macroClean map[int]bool
	srcLen     int
	depth      int

	// occurrences holds the use-site name occurrences collected in a single
	// dedicated tree pass after the declaration walk.
	occurrences []model.SymbolOccurrence
}

func newExtractState(file model.FileID, src []byte, lang model.Lang, gb *guardBuild, errSpans []model.Span, blankToks []blankToken) *extractState {
	st := &extractState{
		file:      file,
		src:       src,
		lang:      lang,
		scopes:    make([]model.Scope, 0, 8),
		symbols:   make([]model.Symbol, 0, 32),
		scopesByQ: make(map[string]model.ScopeID),
		typeSyms:  make(map[string]model.SymbolID),
		qualKinds: make(map[string]model.ScopeKind),
		errSpans:  errSpans,
		blankToks: blankToks,
		modsAt:    make(map[int][]string),
		typedefs:  make(map[string]bool),
		baseNames: make(map[model.SymbolID]string),
		guards:    gb,
		srcLen:    len(src),
	}
	fileSpan := model.Span{Start: 0, End: uint32(len(src))}
	st.fileScope = st.addScope(model.ScopeFile, "", "", 0, fileSpan)
	st.scopesByQ[""] = st.fileScope
	for _, bt := range blankToks {
		if len(bt.mods) == 0 {
			continue
		}
		next := skipCodeSpace(src, bt.end)
		if next >= len(src) {
			continue
		}
		st.modsAt[next] = mergeStrings(st.modsAt[next], bt.mods)
	}
	return st
}

func mergeStrings(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	out := append([]string(nil), a...)
	for _, s := range b {
		found := false
		for _, have := range out {
			if have == s {
				found = true
				break
			}
		}
		if !found {
			out = append(out, s)
		}
	}
	return out
}

func (st *extractState) spanOf(n parse.Node) model.Span {
	return clampSpan(n.Span(), st.srcLen)
}

func (st *extractState) textOf(n parse.Node) string {
	if !n.Valid() {
		return ""
	}
	sp := clampSpan(n.Span(), st.srcLen)
	if sp.Start >= sp.End || int(sp.End) > len(st.src) {
		return ""
	}
	return string(st.src[sp.Start:sp.End])
}

func clampSpan(sp model.Span, n int) model.Span {
	if n <= 0 {
		return model.Span{}
	}
	s := uint64(sp.Start)
	e := uint64(sp.End)
	limit := uint64(n)
	if s > limit {
		s = limit
	}
	if e > limit {
		e = limit
	}
	if e < s {
		e = s
	}
	return model.Span{Start: uint32(s), End: uint32(e)}
}

func collapseWS(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	started := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			if started {
				space = true
			}
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteByte(c)
		started = true
	}
	return b.String()
}

func (st *extractState) addScope(kind model.ScopeKind, name, qualified string, parent model.ScopeID, span model.Span) model.ScopeID {
	span = clampSpan(span, st.srcLen)
	id := model.ComputeScopeID(st.file, kind, qualified, span)
	for _, sc := range st.scopes {
		if sc.ID == id {
			return id
		}
	}
	st.scopes = append(st.scopes, model.Scope{
		ID:        id,
		Parent:    parent,
		Kind:      kind,
		Name:      name,
		Qualified: qualified,
		Span:      span,
	})
	return id
}

func (st *extractState) addSymbol(sym model.Symbol) model.SymbolID {
	if sym.File == 0 {
		sym.File = st.file
	}
	if sym.Span.End > uint32(st.srcLen) || sym.Span.Start > sym.Span.End {
		sym.Span = clampSpan(sym.Span, st.srcLen)
	}
	if sym.NameSpan.End > uint32(st.srcLen) || sym.NameSpan.Start > sym.NameSpan.End {
		sym.NameSpan = clampSpan(sym.NameSpan, st.srcLen)
	}
	if sym.Origin == model.OriginUnknown {
		sym.Origin = model.OriginSyntactic
	}
	sym.ID = model.ComputeSymbolID(st.file, sym.Kind, sym.QualifiedName, sym.Signature, sym.Span, sym.NameSpan)
	st.symbols = append(st.symbols, sym)
	return sym.ID
}

func (st *extractState) recordQualKind(qual string, kind model.ScopeKind) {
	if qual == "" {
		return
	}
	st.qualKinds[qual] = kind
}

func (st *extractState) qualify(c cursor, name string) string {
	if c.scopePath == "" {
		return name
	}
	if name == "" {
		return c.scopePath
	}
	return c.scopePath + "::" + name
}

func (st *extractState) ensureQualifiedScope(qual string, kindHint model.ScopeKind, span model.Span) model.ScopeID {
	if qual == "" {
		return st.fileScope
	}
	if id, ok := st.scopesByQ[qual]; ok {
		return id
	}
	parts := splitQualified(qual)
	if len(parts) == 0 {
		return st.fileScope
	}
	parent := st.fileScope
	parentQ := ""
	for i, part := range parts {
		curQ := part
		if parentQ != "" {
			curQ = parentQ + "::" + part
		}
		if id, ok := st.scopesByQ[curQ]; ok {
			parent = id
			parentQ = curQ
			continue
		}
		kind := kindHint
		if k, ok := st.qualKinds[curQ]; ok {
			kind = k
		} else if i < len(parts)-1 {
			if st.lang == model.LangCPP {
				kind = model.ScopeNamespace
			} else {
				kind = model.ScopeClass
			}
		}
		id := st.addScope(kind, part, curQ, parent, span)
		st.scopesByQ[curQ] = id
		st.qualKinds[curQ] = kind
		parent = id
		parentQ = curQ
	}
	return parent
}

func (st *extractState) resolveSymbolScope(c cursor, qualParts []string, span model.Span, kindHint model.ScopeKind) (symScope model.ScopeID, scopePath, qualified string, outOfLine bool) {
	if len(qualParts) == 0 {
		return c.scope, c.scopePath, "", false
	}
	fullParts := make([]string, 0, len(qualParts)+2)
	if c.scopePath != "" {
		fullParts = append(fullParts, splitQualified(c.scopePath)...)
	}
	fullParts = append(fullParts, qualParts...)
	q := joinQualified(fullParts)
	id := st.ensureQualifiedScope(q, kindHint, span)
	return id, q, q, true
}

func (st *extractState) cleanSpan(span model.Span) bool {
	if !span.Valid() {
		return true
	}
	for _, e := range st.errSpans {
		if e.Start == e.End {
			if e.Start >= span.Start && e.Start <= span.End {
				return false
			}
			continue
		}
		if e.Start < span.End && e.End > span.Start {
			return false
		}
	}
	return true
}

func spansOverlap(a, b model.Span) bool {
	if !a.Valid() || !b.Valid() {
		return false
	}
	if a.Start == a.End {
		return a.Start >= b.Start && a.Start <= b.End
	}
	if b.Start == b.End {
		return b.Start >= a.Start && b.Start <= a.End
	}
	return a.Start < b.End && a.End > b.Start
}

func (st *extractState) subtreeErrorOverlaps(n parse.Node, span model.Span) bool {
	if !n.Valid() || !span.Valid() {
		return false
	}
	found := false
	var walk func(x parse.Node, depth int)
	walk = func(x parse.Node, depth int) {
		if found || !x.Valid() || depth > maxWalkDepth {
			return
		}
		if x.IsError() || x.IsMissing() {
			if spansOverlap(clampSpan(x.Span(), st.srcLen), span) {
				found = true
				return
			}
		}
		for i := 0; i < x.ChildCount(); i++ {
			walk(x.Child(i), depth+1)
		}
	}
	walk(n, 0)
	return found
}

func (st *extractState) nodeCleanPrefix(n parse.Node, nameSpan model.Span) bool {
	if !n.Valid() {
		return true
	}
	sp := st.spanOf(n)
	prefix := st.prefixSpan(sp.Start, nameSpan, sp)
	return !st.subtreeErrorOverlaps(n, prefix)
}

func (st *extractState) prefixSpan(start uint32, nameSpan model.Span, fallback model.Span) model.Span {
	if nameSpan.Valid() {
		end := nameSpan.End
		if end < start {
			end = start
		}
		return clampSpan(model.Span{Start: start, End: end}, st.srcLen)
	}
	return clampSpan(fallback, st.srcLen)
}

func (st *extractState) modsFor(start, end uint32, typeStart uint32) []string {
	var out []string
	if m := st.modsAt[int(start)]; len(m) > 0 {
		out = mergeStrings(out, m)
	}
	if typeStart != start {
		if m := st.modsAt[int(typeStart)]; len(m) > 0 {
			out = mergeStrings(out, m)
		}
	}
	for _, bt := range st.blankToks {
		if len(bt.mods) == 0 {
			continue
		}
		if uint32(bt.start) >= start && uint32(bt.end) <= end {
			out = mergeStrings(out, bt.mods)
		}
	}
	return out
}

func (st *extractState) flagsFromModsAndText(mods []string, text string) (flags model.SymbolFlags) {
	seen := make(map[string]bool, len(mods))
	for _, m := range mods {
		seen[m] = true
	}
	for _, tok := range scanWords(text) {
		seen[tok] = true
	}
	if seen["static"] {
		flags |= model.FlagStatic
	}
	if seen["extern"] {
		flags |= model.FlagExtern
	}
	if seen["inline"] || seen["__inline"] || seen["__inline__"] || seen["__forceinline"] {
		flags |= model.FlagInline
	}
	return flags
}

// functionVirtualFlags detects the C++ virtual/override/"= 0" surface on a
// function declaration or definition. The checker skips bodies so a local
// class cannot leak virtual from an enclosing function scope.
func (st *extractState) functionVirtualFlags(node parse.Node) model.SymbolFlags {
	if !node.Valid() {
		return 0
	}
	var flags model.SymbolFlags
	hasVirtual := false
	var walk func(n parse.Node, depth int)
	walk = func(n parse.Node, depth int) {
		if hasVirtual || !n.Valid() || depth > maxWalkDepth {
			return
		}
		if n.Field() == "body" {
			return
		}
		switch n.Kind() {
		case "virtual":
			hasVirtual = true
			return
		case "virtual_specifier":
			if strings.Contains(collapseWS(st.textOf(n)), "override") {
				hasVirtual = true
				return
			}
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i), depth+1)
		}
	}
	walk(node, 0)
	hasPure := false
	if node.Kind() == "field_declaration" {
		if dv := node.ChildByField("default_value"); dv.Valid() && collapseWS(st.textOf(dv)) == "0" {
			hasPure = true
			hasVirtual = true
		}
	}
	if hasVirtual {
		flags |= model.FlagVirtual
	}
	if hasPure {
		flags |= model.FlagPureVirtual
	}
	return flags
}

// singleBaseName returns the sole direct base of a record specifier. Multiple
// bases and virtual inheritance are deliberately unsupported and yield no
// base fact.
func (st *extractState) singleBaseName(n parse.Node) (string, bool) {
	if !n.Valid() {
		return "", false
	}
	var clause parse.Node
	for i := 0; i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch.Valid() && ch.Kind() == "base_class_clause" {
			clause = ch
			break
		}
	}
	if !clause.Valid() {
		return "", false
	}
	for _, w := range scanWords(st.textOf(clause)) {
		if w == "virtual" {
			return "", false
		}
	}
	name := ""
	count := 0
	for i := 0; i < clause.NamedChildCount(); i++ {
		ch := clause.NamedChild(i)
		if !ch.Valid() {
			continue
		}
		switch ch.Kind() {
		case "access_specifier":
			continue
		case "type_identifier", "qualified_identifier":
			count++
			if count > 1 {
				return "", false
			}
			name = collapseWS(st.textOf(ch))
		default:
			return "", false
		}
	}
	if count != 1 || name == "" {
		return "", false
	}
	return name, true
}

func scanWords(s string) []string {
	out := make([]string, 0, 8)
	i := 0
	for i < len(s) {
		if !isIdentStart(s[i]) {
			i++
			continue
		}
		start := i
		i++
		for i < len(s) && isIdentPart(s[i]) {
			i++
		}
		out = append(out, s[start:i])
	}
	return out
}

func (st *extractState) qualsOfDirect(n parse.Node) model.QualSet {
	var q model.QualSet
	if !n.Valid() {
		return q
	}
	for i := 0; i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch.Valid() && ch.Kind() == "type_qualifier" {
			q |= qualsFromText(st.textOf(ch))
		}
	}
	return q
}

func qualsFromText(s string) model.QualSet {
	var q model.QualSet
	for _, w := range scanWords(s) {
		switch w {
		case "const", "__const", "__const__":
			q |= model.QualConst
		case "volatile", "__volatile", "__volatile__":
			q |= model.QualVolatile
		case "restrict", "__restrict", "__restrict__":
			q |= model.QualRestrict
		case "_Atomic":
			q |= model.QualAtomic
		}
	}
	return q
}

func typePtr(t model.Type) *model.Type {
	cp := t
	return &cp
}

func (st *extractState) declaratorNodes(node parse.Node) []parse.Node {
	out := make([]parse.Node, 0, 4)
	if !node.Valid() {
		return out
	}
	for i := 0; i < node.ChildCount(); i++ {
		ch := node.Child(i)
		if !ch.Valid() || !ch.IsNamed() {
			continue
		}
		if ch.Field() == "declarator" {
			out = append(out, ch)
		}
	}
	return out
}

func unwrapInitDecl(n parse.Node) parse.Node {
	if n.Valid() && n.Kind() == "init_declarator" {
		if d := n.ChildByField("declarator"); d.Valid() {
			return d
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() && ch.Kind() != "initializer_list" && ch.Field() != "value" {
				return ch
			}
		}
	}
	return n
}

func (st *extractState) peekDeclName(n parse.Node) (string, model.Span) {
	if !n.Valid() {
		return "", model.Span{}
	}
	switch n.Kind() {
	case "init_declarator":
		return st.peekDeclName(n.ChildByField("declarator"))
	case "pointer_declarator", "abstract_pointer_declarator", "pointer_type_declarator",
		"reference_declarator", "array_declarator", "function_declarator",
		"parenthesized_declarator", "attributed_declarator":
		if d := n.ChildByField("declarator"); d.Valid() {
			return st.peekDeclName(d)
		}
		if ch := firstDeclaratorChild(n); ch.Valid() {
			return st.peekDeclName(ch)
		}
		return "", model.Span{}
	case "identifier", "field_identifier", "type_identifier", "statement_identifier":
		return st.textOf(n), st.spanOf(n)
	case "qualified_identifier":
		name, _, nspan, _, _ := st.parseQualified(n)
		return name, nspan
	case "destructor_name", "operator_name":
		return collapseWS(st.textOf(n)), st.spanOf(n)
	case "structured_binding_declarator":
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() && (ch.Kind() == "identifier" || ch.Kind() == "field_identifier") {
				return st.textOf(ch), st.spanOf(ch)
			}
		}
	case "ERROR":
		for i := 0; i < n.NamedChildCount(); i++ {
			if name, sp := st.peekDeclName(n.NamedChild(i)); name != "" {
				return name, sp
			}
		}
	}
	return "", model.Span{}
}

func firstDeclaratorChild(n parse.Node) parse.Node {
	if !n.Valid() {
		return parse.Node{}
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		ch := n.NamedChild(i)
		if !ch.Valid() {
			continue
		}
		switch ch.Kind() {
		case "type_qualifier", "attribute_specifier", "virtual_specifier":
			continue
		}
		return ch
	}
	return parse.Node{}
}

func isDeclaratorKind(kind string) bool {
	switch kind {
	case "identifier", "field_identifier", "type_identifier", "qualified_identifier",
		"pointer_declarator", "abstract_pointer_declarator", "pointer_type_declarator",
		"reference_declarator", "array_declarator", "function_declarator",
		"parenthesized_declarator", "init_declarator", "destructor_name",
		"operator_name", "attributed_declarator", "structured_binding_declarator":
		return true
	}
	return false
}

func (st *extractState) applyDecl(c *cursor, base model.Type, n parse.Node, out *declResult, depth int) {
	if depth > maxDeclDepth || !n.Valid() {
		out.typ = base
		return
	}
	switch n.Kind() {
	case "init_declarator":
		out.hasInit = true
		d := n.ChildByField("declarator")
		if !d.Valid() {
			d = firstDeclaratorChild(n)
		}
		st.applyDecl(c, base, d, out, depth+1)
	case "pointer_declarator", "abstract_pointer_declarator", "pointer_type_declarator":
		q := st.qualsOfDirect(n)
		nt := model.Type{Kind: model.TPointer, Elem: typePtr(base), Quals: q}
		child := n.ChildByField("declarator")
		if !child.Valid() {
			child = firstDeclaratorChild(n)
		}
		if !child.Valid() {
			out.typ = nt
			return
		}
		st.applyDecl(c, nt, child, out, depth+1)
	case "reference_declarator":
		nt := model.Type{Kind: model.TReference, Elem: typePtr(base)}
		child := n.ChildByField("declarator")
		if !child.Valid() {
			child = firstDeclaratorChild(n)
		}
		if !child.Valid() {
			out.typ = nt
			return
		}
		st.applyDecl(c, nt, child, out, depth+1)
	case "array_declarator":
		nt := model.Type{Kind: model.TArray, Elem: typePtr(base)}
		child := n.ChildByField("declarator")
		if !child.Valid() {
			child = firstDeclaratorChild(n)
		}
		if !child.Valid() {
			out.typ = nt
			return
		}
		st.applyDecl(c, nt, child, out, depth+1)
	case "function_declarator":
		params, variadic, infos := st.parseParams(c, n.ChildByField("parameters"))
		nt := model.Type{Kind: model.TFunction, Ret: typePtr(base), Params: params, Variadic: variadic}
		out.params = infos
		out.variadic = variadic
		child := n.ChildByField("declarator")
		if !child.Valid() {
			child = firstDeclaratorChild(n)
		}
		if !child.Valid() {
			out.typ = nt
			return
		}
		st.applyDecl(c, nt, child, out, depth+1)
	case "parenthesized_declarator":
		child := firstDeclaratorChild(n)
		if child.Valid() {
			st.applyDecl(c, base, child, out, depth+1)
			return
		}
		out.typ = base
	case "identifier", "field_identifier", "type_identifier", "statement_identifier", "namespace_identifier":
		out.typ = base
		out.name = st.textOf(n)
		out.nameSpan = st.spanOf(n)
		out.nameNode = n
	case "qualified_identifier":
		name, parts, nspan, nnode, ok := st.parseQualified(n)
		if !ok && nnode.Valid() && nnode.Kind() == "pointer_type_declarator" {
			st.applyDecl(c, base, nnode, out, depth+1)
			return
		}
		out.typ = base
		out.name = name
		out.nameSpan = nspan
		out.nameNode = nnode
		out.qualParts = parts
		if nnode.Valid() {
			out.isDestructor = nnode.Kind() == "destructor_name"
			out.isOperator = nnode.Kind() == "operator_name"
		}
	case "destructor_name":
		out.typ = base
		out.name = collapseWS(st.textOf(n))
		out.nameSpan = st.spanOf(n)
		out.nameNode = n
		out.isDestructor = true
	case "operator_name":
		out.typ = base
		out.name = collapseWS(st.textOf(n))
		out.nameSpan = st.spanOf(n)
		out.nameNode = n
		out.isOperator = true
	case "structured_binding_declarator":
		out.typ = base
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if !ch.Valid() {
				continue
			}
			if ch.Kind() == "identifier" || ch.Kind() == "field_identifier" {
				out.bindings = append(out.bindings, bindingName{name: st.textOf(ch), span: st.spanOf(ch)})
			}
		}
	case "attributed_declarator":
		child := firstDeclaratorChild(n)
		if child.Valid() {
			st.applyDecl(c, base, child, out, depth+1)
			return
		}
		out.typ = base
	default:
		if n.IsError() {
			if id := findFirstIdentifier(n); id.Valid() {
				out.typ = base
				out.name = st.textOf(id)
				out.nameSpan = st.spanOf(id)
				out.nameNode = id
				return
			}
		}
		out.typ = base
	}
}

func findFirstIdentifier(n parse.Node) parse.Node {
	if !n.Valid() {
		return parse.Node{}
	}
	switch n.Kind() {
	case "identifier", "field_identifier", "type_identifier", "statement_identifier":
		return n
	}
	for i := 0; i < n.NamedChildCount(); i++ {
		if id := findFirstIdentifier(n.NamedChild(i)); id.Valid() {
			return id
		}
	}
	return parse.Node{}
}

func (st *extractState) parseQualified(n parse.Node) (name string, parts []string, nameSpan model.Span, nameNode parse.Node, ok bool) {
	if !n.Valid() {
		return "", nil, model.Span{}, parse.Node{}, false
	}
	scope := n.ChildByField("scope")
	nm := n.ChildByField("name")
	if !scope.Valid() || !nm.Valid() {
		// Fall back to positional named children.
		named := make([]parse.Node, 0, 3)
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() {
				named = append(named, ch)
			}
		}
		if len(named) == 0 {
			return "", nil, model.Span{}, parse.Node{}, false
		}
		if len(named) == 1 {
			nm = named[0]
		} else {
			scope = named[0]
			nm = named[len(named)-1]
		}
	}
	if scope.Valid() {
		if scope.Kind() == "qualified_identifier" {
			_, sparts, _, _, _ := st.parseQualified(scope)
			parts = append(parts, sparts...)
		} else {
			parts = append(parts, splitQualified(collapseWS(st.textOf(scope)))...)
		}
	}
	if !nm.Valid() {
		return "", parts, model.Span{}, parse.Node{}, false
	}
	switch nm.Kind() {
	case "qualified_identifier":
		n2, p2, ns2, nn2, ok2 := st.parseQualified(nm)
		parts = append(parts, p2...)
		return n2, parts, ns2, nn2, ok2
	case "destructor_name", "operator_name":
		return collapseWS(st.textOf(nm)), parts, st.spanOf(nm), nm, true
	case "pointer_type_declarator":
		return "", parts, st.spanOf(nm), nm, false
	default:
		return st.textOf(nm), parts, st.spanOf(nm), nm, true
	}
}

func (st *extractState) parseParams(c *cursor, paramsNode parse.Node) ([]model.Type, bool, []paramInfo) {
	if !paramsNode.Valid() {
		return nil, false, nil
	}
	variadic := false
	infos := make([]paramInfo, 0, 4)
	for i := 0; i < paramsNode.ChildCount(); i++ {
		ch := paramsNode.Child(i)
		if !ch.Valid() {
			continue
		}
		kind := ch.Kind()
		if kind == "..." || (st.textOf(ch) == "..." && !ch.IsNamed()) {
			variadic = true
			continue
		}
		switch kind {
		case "variadic_parameter_declaration", "variadic_parameter":
			variadic = true
			continue
		case "parameter_declaration", "optional_parameter_declaration":
		default:
			continue
		}
		typeNode := ch.ChildByField("type")
		var base model.Type
		if typeNode.Valid() {
			base = st.baseTypeFor(c, typeNode, "", model.Span{}, "")
		} else {
			base = model.UnknownType(model.UnknownUnsupported)
		}
		base.Quals |= st.qualsOfDirect(ch)
		declNode := ch.ChildByField("declarator")
		res := declResult{}
		if declNode.Valid() {
			st.applyDecl(c, base, declNode, &res, 0)
		} else {
			res.typ = base
		}
		infos = append(infos, paramInfo{
			name:     res.name,
			nameSpan: res.nameSpan,
			typ:      res.typ,
			span:     st.spanOf(ch),
			node:     ch,
		})
	}
	if len(infos) == 1 && infos[0].name == "" && isVoidType(infos[0].typ) {
		infos = nil
	}
	types := make([]model.Type, 0, len(infos))
	for _, p := range infos {
		types = append(types, p.typ)
	}
	if len(types) == 0 {
		types = nil
	}
	if len(infos) == 0 {
		infos = nil
	}
	return types, variadic, infos
}

func isVoidType(t model.Type) bool {
	return t.Kind == model.TBuiltin && strings.TrimSpace(t.Name) == "void" && t.Quals == 0
}

func isTypeSpecKind(kind string) bool {
	switch kind {
	case "struct_specifier", "union_specifier", "class_specifier", "enum_specifier":
		return true
	}
	return false
}

func typeKeyword(kind string) string {
	switch kind {
	case "struct_specifier":
		return "struct"
	case "union_specifier":
		return "union"
	case "class_specifier":
		return "class"
	case "enum_specifier":
		return "enum"
	default:
		return ""
	}
}

func isTypeofName(name string) bool {
	switch strings.TrimSpace(name) {
	case "typeof", "__typeof", "__typeof__":
		return true
	}
	return false
}

func (st *extractState) baseTypeFor(c *cursor, typeNode parse.Node, anonName string, anonSpan model.Span, templatePrefix string) model.Type {
	return st.baseTypeForOpt(c, typeNode, anonName, anonSpan, templatePrefix, false)
}

func (st *extractState) baseTypeForOpt(c *cursor, typeNode parse.Node, anonName string, anonSpan model.Span, templatePrefix string, anonHidden bool) model.Type {
	if !typeNode.Valid() {
		return model.UnknownType(model.UnknownUnsupported)
	}
	switch typeNode.Kind() {
	case "primitive_type":
		return model.Type{Kind: model.TBuiltin, Name: collapseWS(st.textOf(typeNode))}
	case "sized_type_specifier":
		return model.Type{Kind: model.TBuiltin, Name: collapseWS(st.textOf(typeNode))}
	case "type_identifier":
		name := st.textOf(typeNode)
		if isTypeofName(name) {
			return model.UnknownType(model.UnknownTypeofExpr)
		}
		return model.Type{Kind: model.TNamed, Name: name}
	case "placeholder_type_specifier":
		txt := collapseWS(st.textOf(typeNode))
		if strings.HasPrefix(txt, "auto") || strings.Contains(txt, "auto") {
			return model.UnknownType(model.UnknownInitializer)
		}
		return model.UnknownType(model.UnknownUnsupported)
	case "macro_type_specifier":
		name := ""
		if nm := typeNode.ChildByField("name"); nm.Valid() {
			name = st.textOf(nm)
		} else if ch := typeNode.NamedChild(0); ch.Valid() {
			name = st.textOf(ch)
		}
		if isTypeofName(name) {
			for i := 0; i < typeNode.NamedChildCount(); i++ {
				ch := typeNode.NamedChild(i)
				if ch.Valid() && ch.Kind() == "type_descriptor" {
					return st.parseTypeDescriptor(c, ch)
				}
			}
			return model.UnknownType(model.UnknownTypeofExpr)
		}
		if strings.Contains(name, "auto") {
			return model.UnknownType(model.UnknownInitializer)
		}
		return model.UnknownType(model.UnknownMacro)
	case "type_descriptor":
		return st.parseTypeDescriptor(c, typeNode)
	case "struct_specifier", "union_specifier", "class_specifier", "enum_specifier":
		return st.handleTypeSpecifierOpt(c, typeNode, anonName, anonSpan, templatePrefix, anonHidden)
	case "ERROR":
		return model.UnknownType(model.UnknownParseError)
	case "qualified_identifier", "template_type", "scoped_type_identifier":
		return model.Type{Kind: model.TNamed, Name: collapseWS(st.textOf(typeNode))}
	case "type_qualifier":
		return model.UnknownType(model.UnknownUnsupported)
	case "decltype", "decltype_specifier":
		return model.UnknownType(model.UnknownUnsupported)
	default:
		txt := collapseWS(st.textOf(typeNode))
		if txt == "" {
			return model.UnknownType(model.UnknownUnsupported)
		}
		return model.Type{Kind: model.TNamed, Name: txt}
	}
}

func (st *extractState) parseTypeDescriptor(c *cursor, n parse.Node) model.Type {
	if !n.Valid() {
		return model.UnknownType(model.UnknownUnsupported)
	}
	typeNode := n.ChildByField("type")
	if !typeNode.Valid() {
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if !ch.Valid() || ch.Kind() == "type_qualifier" {
				continue
			}
			if ch.Field() == "declarator" || strings.Contains(ch.Kind(), "declarator") {
				continue
			}
			typeNode = ch
			break
		}
	}
	var base model.Type
	if typeNode.Valid() {
		base = st.baseTypeFor(c, typeNode, "", model.Span{}, "")
	} else {
		base = model.UnknownType(model.UnknownUnsupported)
	}
	base.Quals |= st.qualsOfDirect(n)
	if decl := n.ChildByField("declarator"); decl.Valid() {
		res := declResult{}
		st.applyDecl(c, base, decl, &res, 0)
		return res.typ
	}
	return base
}

func (st *extractState) handleTypeSpecifier(c *cursor, n parse.Node, anonName string, anonSpan model.Span, templatePrefix string) model.Type {
	return st.handleTypeSpecifierOpt(c, n, anonName, anonSpan, templatePrefix, false)
}

func (st *extractState) handleTypeSpecifierOpt(c *cursor, n parse.Node, anonName string, anonSpan model.Span, templatePrefix string, anonHidden bool) model.Type {
	if !n.Valid() {
		return model.UnknownType(model.UnknownUnsupported)
	}
	kind := n.Kind()
	nameNode := n.ChildByField("name")
	body := n.ChildByField("body")
	writtenName := ""
	nameSpan := model.Span{}
	if nameNode.Valid() {
		writtenName = st.textOf(nameNode)
		nameSpan = st.spanOf(nameNode)
	}
	keyword := typeKeyword(kind)
	if kind == "enum_specifier" {
		if !body.Valid() {
			if writtenName == "" {
				return model.UnknownType(model.UnknownParseError)
			}
			t := model.Type{Kind: model.TNamed, Name: writtenName}
			if id, ok := st.typeSyms[st.qualify(*c, writtenName)]; ok {
				t.Target = id
			}
			return t
		}
		hasWrittenName := writtenName != ""
		syntheticAlias := !hasWrittenName && anonHidden && anonName != ""
		if !hasWrittenName && syntheticAlias {
			writtenName = anonName
			nameSpan = anonSpan
		}
		ns := model.NameSpaceTag
		if st.lang == model.LangCPP {
			ns = model.NameSpaceOrdinary
		}
		qualified := ""
		var enumScope model.ScopeID
		var enumID model.SymbolID
		enumCursor := *c
		hasEnumScope := hasWrittenName || syntheticAlias
		if hasEnumScope {
			qualified = st.qualify(*c, writtenName)
			enumScope = st.addScope(model.ScopeEnum, writtenName, qualified, c.scope, st.spanOf(n))
			st.recordQualKind(qualified, model.ScopeEnum)
			st.scopesByQ[qualified] = enumScope
			flags := model.FlagDefinition
			if templatePrefix != "" {
				flags |= model.FlagTemplate
			}
			if st.nodeCleanPrefix(n, nameSpan) {
				flags |= model.FlagClean
			}
			if c.local {
				flags |= model.FlagLocal
			}
			symName := writtenName
			if !hasWrittenName {
				symName = ""
				flags |= model.FlagAnonymous
			}
			sig := keyword + " " + writtenName
			if templatePrefix != "" {
				sig = templatePrefix + " " + sig
			}
			sym := model.Symbol{
				Name:          symName,
				QualifiedName: qualified,
				Kind:          model.SymbolEnum,
				NS:            ns,
				Scope:         c.scope,
				ScopePath:     c.scopePath,
				Span:          st.spanOf(n),
				NameSpan:      nameSpan,
				Signature:     sig,
				Flags:         flags,
				Origin:        model.OriginSyntactic,
			}
			enumID = st.addSymbol(sym)
			if qualified != "" {
				st.typeSyms[qualified] = enumID
			}
			enumCursor = cursor{scope: enumScope, scopePath: qualified, scopeKind: model.ScopeEnum, local: c.local, inEnum: true}
		}
		enumName := ""
		if hasEnumScope {
			enumName = writtenName
		}
		st.extractEnumerators(enumCursor, body, enumName, enumID)
		if hasEnumScope {
			return model.Type{Kind: model.TNamed, Name: writtenName, Target: enumID}
		}
		return model.Type{Kind: model.TBuiltin, Name: "int"}
	}
	// struct, union, class
	if !body.Valid() {
		if writtenName == "" {
			return model.UnknownType(model.UnknownParseError)
		}
		t := model.Type{Kind: model.TNamed, Name: writtenName}
		if id, ok := st.typeSyms[st.qualify(*c, writtenName)]; ok {
			t.Target = id
		}
		return t
	}
	if writtenName == "" && anonName != "" {
		writtenName = anonName
		nameSpan = anonSpan
	}
	symKind := model.SymbolStruct
	scopeKind := model.ScopeRecord
	switch kind {
	case "union_specifier":
		symKind = model.SymbolUnion
	case "class_specifier":
		symKind = model.SymbolClass
		scopeKind = model.ScopeClass
	}
	ns := model.NameSpaceTag
	if st.lang == model.LangCPP {
		ns = model.NameSpaceOrdinary
	}
	qualified := ""
	if writtenName != "" {
		qualified = st.qualify(*c, writtenName)
	} else {
		qualified = st.qualify(*c, "<anon@"+itoa(int(st.spanOf(n).Start))+">")
	}
	scopeID := st.addScope(scopeKind, writtenName, qualified, c.scope, st.spanOf(n))
	st.recordQualKind(qualified, scopeKind)
	st.scopesByQ[qualified] = scopeID
	flags := model.FlagDefinition
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	if st.nodeCleanPrefix(n, nameSpan) {
		flags |= model.FlagClean
	}
	if c.local {
		flags |= model.FlagLocal
	}
	sig := keyword + " " + writtenName
	if writtenName == "" {
		sig = keyword
	}
	if templatePrefix != "" {
		sig = templatePrefix + " " + sig
	}
	symName := writtenName
	if !nameNode.Valid() && writtenName != "" && anonHidden {
		symName = ""
		flags |= model.FlagAnonymous
	}
	if writtenName == "" || !nameNode.Valid() && anonName != "" {
		flags |= model.FlagAnonymous
	}
	sym := model.Symbol{
		Name:          symName,
		QualifiedName: qualified,
		Kind:          symKind,
		NS:            ns,
		Scope:         c.scope,
		ScopePath:     c.scopePath,
		Span:          st.spanOf(n),
		NameSpan:      nameSpan,
		Signature:     sig,
		Flags:         flags,
		Origin:        model.OriginSyntactic,
	}
	recID := st.addSymbol(sym)
	if qualified != "" {
		st.typeSyms[qualified] = recID
	}
	if baseName, ok := st.singleBaseName(n); ok {
		st.baseNames[recID] = baseName
	}
	recCursor := cursor{
		scope:     scopeID,
		scopePath: qualified,
		scopeKind: scopeKind,
		local:     c.local,
		inRecord:  true,
		inClass:   kind == "class_specifier",
	}
	st.walkDeclList(recCursor, body)
	if writtenName == "" {
		return model.Type{Kind: model.TNamed, Name: "", Target: recID}
	}
	return model.Type{Kind: model.TNamed, Name: writtenName, Target: recID}
}

func itoa(v int) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var buf [20]byte
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func (st *extractState) extractEnumerators(c cursor, body parse.Node, enumName string, enumID model.SymbolID) {
	if !body.Valid() {
		return
	}
	for i := 0; i < body.NamedChildCount(); i++ {
		en := body.NamedChild(i)
		if !en.Valid() || en.Kind() != "enumerator" {
			continue
		}
		nameNode := en.ChildByField("name")
		name := ""
		nameSpan := model.Span{}
		if nameNode.Valid() {
			name = st.textOf(nameNode)
			nameSpan = st.spanOf(nameNode)
		}
		if name == "" {
			name, nameSpan = st.peekDeclName(en)
		}
		if name == "" {
			continue
		}
		flags := model.FlagDefinition
		if st.nodeCleanPrefix(en, nameSpan) {
			flags |= model.FlagClean
		}
		if c.local {
			flags |= model.FlagLocal
		}
		typ := model.Type{Kind: model.TBuiltin, Name: "int"}
		if enumName != "" {
			typ = model.Type{Kind: model.TNamed, Name: enumName, Target: enumID}
		}
		st.addSymbol(model.Symbol{
			Name:          name,
			QualifiedName: st.qualify(c, name),
			Kind:          model.SymbolEnumerator,
			NS:            model.NameSpaceOrdinary,
			Scope:         c.scope,
			ScopePath:     c.scopePath,
			Span:          st.spanOf(en),
			NameSpan:      nameSpan,
			Signature:     collapseWS(st.textOf(en)),
			Type:          typ,
			Flags:         flags,
			Origin:        model.OriginSyntactic,
		})
	}
}

func (st *extractState) emitForwardType(c cursor, typeNode parse.Node, templatePrefix string) {
	if !typeNode.Valid() || !isTypeSpecKind(typeNode.Kind()) {
		return
	}
	nameNode := typeNode.ChildByField("name")
	if !nameNode.Valid() {
		return
	}
	name := st.textOf(nameNode)
	if name == "" {
		return
	}
	symKind := model.SymbolStruct
	switch typeNode.Kind() {
	case "union_specifier":
		symKind = model.SymbolUnion
	case "class_specifier":
		symKind = model.SymbolClass
	case "enum_specifier":
		symKind = model.SymbolEnum
	}
	ns := model.NameSpaceTag
	if st.lang == model.LangCPP {
		ns = model.NameSpaceOrdinary
	}
	qualified := st.qualify(c, name)
	flags := model.FlagDeclaration
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	if st.nodeCleanPrefix(typeNode, st.spanOf(nameNode)) {
		flags |= model.FlagClean
	}
	if c.local {
		flags |= model.FlagLocal
	}
	sig := typeKeyword(typeNode.Kind()) + " " + name
	if templatePrefix != "" {
		sig = templatePrefix + " " + sig
	}
	st.addSymbol(model.Symbol{
		Name:          name,
		QualifiedName: qualified,
		Kind:          symKind,
		NS:            ns,
		Scope:         c.scope,
		ScopePath:     c.scopePath,
		Span:          st.spanOf(typeNode),
		NameSpan:      st.spanOf(nameNode),
		Signature:     sig,
		Flags:         flags,
		Origin:        model.OriginSyntactic,
	})
}

func (st *extractState) prefixText(node, typeNode parse.Node) string {
	start := st.spanOf(node).Start
	typeStart := start
	if typeNode.Valid() {
		typeStart = st.spanOf(typeNode).Start
	}
	if typeStart < start {
		typeStart = start
	}
	if typeStart > uint32(st.srcLen) {
		typeStart = uint32(st.srcLen)
	}
	return strings.TrimSpace(string(st.src[start:typeStart]))
}

func (st *extractState) buildSignature(node, typeNode parse.Node, res *declResult, templatePrefix string, mods []string, extra string) string {
	var parts []string
	if templatePrefix != "" {
		parts = append(parts, templatePrefix)
	}
	if len(mods) > 0 {
		parts = append(parts, strings.Join(mods, " "))
	}
	if prefix := st.prefixText(node, typeNode); prefix != "" {
		parts = append(parts, collapseWS(prefix))
	}
	if typeNode.Valid() {
		if txt := collapseWS(st.textOf(typeNode)); txt != "" {
			parts = append(parts, txt)
		}
	}
	if res != nil && res.sigSpan.Valid() {
		if txt := collapseWS(st.textOfSpan(res.sigSpan)); txt != "" {
			parts = append(parts, txt)
		}
	}
	if extra != "" {
		parts = append(parts, extra)
	}
	return collapseWS(strings.Join(parts, " "))
}

func (st *extractState) textOfSpan(sp model.Span) string {
	sp = clampSpan(sp, st.srcLen)
	if sp.Start >= sp.End {
		return ""
	}
	return string(st.src[sp.Start:sp.End])
}

func hasExternFlag(flags model.SymbolFlags) bool { return flags.Has(model.FlagExtern) }

func (st *extractState) emitVariable(c cursor, node, typeNode parse.Node, res *declResult, templatePrefix string) {
	if res.name == "" {
		return
	}
	symScope, scopePath, qualified, _ := st.resolveSymbolScope(c, res.qualParts, st.spanOf(node), model.ScopeNamespace)
	if qualified == "" {
		qualified = st.qualify(c, res.name)
		if scopePath == "" {
			scopePath = c.scopePath
		}
	}
	if len(res.qualParts) > 0 {
		qualified = scopePath + "::" + res.name
	}
	mods := st.modsFor(st.spanOf(node).Start, res.nameSpan.Start, startOf(typeNode, st.spanOf(node).Start))
	flags := st.flagsFromModsAndText(mods, st.prefixText(node, typeNode))
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	if !hasExternFlag(flags) || res.hasInit {
		flags |= model.FlagDefinition
	} else {
		flags |= model.FlagDeclaration
	}
	clean := st.nodeCleanPrefix(node, res.nameSpan)
	if clean {
		flags |= model.FlagClean
	}
	if c.local {
		flags |= model.FlagLocal
	}
	linkage := model.LinkageNone
	if !c.local {
		if flags.Has(model.FlagStatic) {
			linkage = model.LinkageInternal
		} else {
			linkage = model.LinkageExternal
		}
	}
	typ := res.typ
	if !clean {
		if typ.IsUnknown() && typ.UnknownWhy == model.UnknownNone {
			typ = model.UnknownType(model.UnknownParseError)
		}
	}
	st.addSymbol(model.Symbol{
		Name:          res.name,
		QualifiedName: qualified,
		Kind:          model.SymbolVariable,
		NS:            model.NameSpaceOrdinary,
		Scope:         symScope,
		ScopePath:     scopePath,
		Span:          st.spanOf(node),
		NameSpan:      res.nameSpan,
		Signature:     st.buildSignature(node, typeNode, res, templatePrefix, mods, ""),
		Type:          typ,
		Flags:         flags,
		Linkage:       linkage,
		Origin:        model.OriginSyntactic,
	})
}

func startOf(n parse.Node, fallback uint32) uint32 {
	if n.Valid() {
		return n.Span().Start
	}
	return fallback
}

func (st *extractState) emitField(c cursor, node, typeNode parse.Node, res *declResult, templatePrefix string) {
	if res.name == "" {
		return
	}
	mods := st.modsFor(st.spanOf(node).Start, res.nameSpan.Start, startOf(typeNode, st.spanOf(node).Start))
	flags := st.flagsFromModsAndText(mods, st.prefixText(node, typeNode))
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	flags |= model.FlagDefinition
	if st.nodeCleanPrefix(node, res.nameSpan) {
		flags |= model.FlagClean
	}
	if c.local {
		flags |= model.FlagLocal
	}
	extra := ""
	if bf := findBitfieldClause(node); bf.Valid() {
		extra = collapseWS(st.textOf(bf))
	}
	st.addSymbol(model.Symbol{
		Name:          res.name,
		QualifiedName: st.qualify(c, res.name),
		Kind:          model.SymbolField,
		NS:            model.NameSpaceMember,
		Scope:         c.scope,
		ScopePath:     c.scopePath,
		Span:          st.spanOf(node),
		NameSpan:      res.nameSpan,
		Signature:     st.buildSignature(node, typeNode, res, templatePrefix, mods, extra),
		Type:          res.typ,
		Flags:         flags,
		Origin:        model.OriginSyntactic,
	})
}

func findBitfieldClause(node parse.Node) parse.Node {
	if !node.Valid() {
		return parse.Node{}
	}
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if ch.Valid() && ch.Kind() == "bitfield_clause" {
			return ch
		}
	}
	return parse.Node{}
}

func (st *extractState) emitFunction(c cursor, node, typeNode, declNode parse.Node, res *declResult, templatePrefix string, definition bool) {
	if res.name == "" {
		return
	}
	span := st.spanOf(node)
	symScope, scopePath, qualified, _ := st.resolveSymbolScope(c, res.qualParts, span, model.ScopeClass)
	if len(res.qualParts) == 0 {
		qualified = st.qualify(c, res.name)
		scopePath = c.scopePath
	} else {
		qualified = scopePath + "::" + res.name
	}
	typ := res.typ
	if typ.Kind != model.TFunction {
		typ = model.Type{Kind: model.TFunction, Ret: typePtr(typ)}
	}
	mods := st.modsFor(span.Start, res.nameSpan.Start, startOf(typeNode, span.Start))
	flags := st.flagsFromModsAndText(mods, st.prefixText(node, typeNode))
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	flags |= st.functionVirtualFlags(node)
	if definition {
		flags |= model.FlagDefinition
	} else {
		flags |= model.FlagDeclaration
	}
	clean := st.nodeCleanPrefix(node, res.nameSpan)
	if clean {
		flags |= model.FlagClean
	} else {
		ret := model.UnknownType(model.UnknownParseError)
		typ.Ret = &ret
	}
	if c.local {
		flags |= model.FlagLocal
	}
	ns := model.NameSpaceOrdinary
	if c.inRecord {
		ns = model.NameSpaceMember
	}
	linkage := model.LinkageNone
	if !c.inRecord && !c.local {
		if flags.Has(model.FlagStatic) {
			linkage = model.LinkageInternal
		} else {
			linkage = model.LinkageExternal
		}
	}
	sig := st.buildSignature(node, typeNode, res, templatePrefix, mods, "")
	symID := st.addSymbol(model.Symbol{
		Name:          res.name,
		QualifiedName: qualified,
		Kind:          model.SymbolFunction,
		NS:            ns,
		Scope:         symScope,
		ScopePath:     scopePath,
		Span:          span,
		NameSpan:      res.nameSpan,
		Signature:     sig,
		Type:          typ,
		Flags:         flags,
		Linkage:       linkage,
		Origin:        model.OriginSyntactic,
	})
	_ = symID
	scopeKind := model.ScopePrototype
	if definition {
		scopeKind = model.ScopeFunction
	}
	fnScope := st.addScope(scopeKind, res.name, qualified, symScope, span)
	for _, p := range res.params {
		if p.name == "" {
			continue
		}
		pflags := model.FlagDefinition | model.FlagLocal
		if st.nodeCleanPrefix(p.node, p.nameSpan) {
			pflags |= model.FlagClean
		}
		st.addSymbol(model.Symbol{
			Name:          p.name,
			QualifiedName: qualified + "::" + p.name,
			Kind:          model.SymbolParameter,
			NS:            model.NameSpaceOrdinary,
			Scope:         fnScope,
			ScopePath:     qualified,
			Span:          p.span,
			NameSpan:      p.nameSpan,
			Signature:     collapseWS(st.textOfSpan(p.span)),
			Type:          p.typ,
			Flags:         pflags,
			Origin:        model.OriginSyntactic,
		})
	}
	if !definition {
		return
	}
	body := node.ChildByField("body")
	if !body.Valid() {
		return
	}
	fnCursor := cursor{
		scope:     fnScope,
		scopePath: qualified,
		scopeKind: model.ScopeFunction,
		local:     true,
		inRecord:  c.inRecord,
		inClass:   c.inClass,
	}
	st.walkFunctionBody(fnCursor, body, 0)
}

func (st *extractState) handleDeclaration(c cursor, node parse.Node, templatePrefix string) {
	if !node.Valid() {
		return
	}
	if isFriendLike(st.textOf(node)) {
		return
	}
	typeNode := node.ChildByField("type")
	if typeNode.Valid() && typeNode.Kind() == "type_identifier" && isTypeofName(st.textOf(typeNode)) {
		if name, nspan, ok := st.typeofBrokenName(node); ok {
			res := declResult{typ: model.UnknownType(model.UnknownTypeofExpr), name: name, nameSpan: nspan, sigSpan: nspan}
			st.emitVariable(c, node, typeNode, &res, templatePrefix)
			return
		}
	}
	decls := st.declaratorNodes(node)
	anonName, anonSpan := "", model.Span{}
	if len(decls) > 0 {
		anonName, anonSpan = st.peekDeclName(decls[0])
	}
	var base model.Type
	if typeNode.Valid() {
		base = st.baseTypeFor(&c, typeNode, anonName, anonSpan, templatePrefix)
	} else {
		base = model.UnknownType(model.UnknownUnsupported)
	}
	base.Quals |= st.qualsOfDirect(node)
	if len(decls) == 0 {
		if typeNode.Valid() && isTypeSpecKind(typeNode.Kind()) {
			if !typeNode.ChildByField("body").Valid() {
				st.emitForwardType(c, typeNode, templatePrefix)
			}
		}
		return
	}
	for _, decl := range decls {
		sigDecl := unwrapInitDecl(decl)
		res := declResult{}
		st.applyDecl(&c, base, decl, &res, 0)
		res.sigSpan = st.spanOf(sigDecl)
		if c.inRecord {
			if res.typ.Kind == model.TFunction {
				st.emitFunction(c, node, typeNode, decl, &res, templatePrefix, false)
			} else if res.name != "" {
				st.emitField(c, node, typeNode, &res, templatePrefix)
			}
			continue
		}
		if len(res.bindings) > 0 {
			for _, b := range res.bindings {
				st.emitLocalVar(c, node, typeNode, b.name, b.span, base, templatePrefix, false)
			}
			continue
		}
		if res.name == "" {
			continue
		}
		if res.typ.Kind == model.TFunction {
			st.emitFunction(c, node, typeNode, decl, &res, templatePrefix, false)
		} else {
			st.emitVariable(c, node, typeNode, &res, templatePrefix)
		}
	}
}

func isFriendLike(text string) bool {
	words := scanWords(text)
	return len(words) > 0 && words[0] == "friend"
}

func (st *extractState) typeofBrokenName(node parse.Node) (string, model.Span, bool) {
	sp := st.spanOf(node)
	if sp.Start >= sp.End {
		return "", model.Span{}, false
	}
	text := string(st.src[sp.Start:sp.End])
	idx := strings.Index(text, "typeof")
	if idx < 0 {
		return "", model.Span{}, false
	}
	i := idx + len("typeof")
	for i < len(text) && text[i] != '(' {
		i++
	}
	if i >= len(text) {
		return "", model.Span{}, false
	}
	depth := 0
	for i < len(text) {
		switch text[i] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				i++
				goto afterParen
			}
		}
		i++
	}
afterParen:
	for i < len(text) && (isHSpace(text[i]) || text[i] == '\n') {
		i++
	}
	if i >= len(text) || !isIdentStart(text[i]) {
		return "", model.Span{}, false
	}
	start := i
	i++
	for i < len(text) && isIdentPart(text[i]) {
		i++
	}
	name := text[start:i]
	ns := sp.Start + uint32(start)
	return name, model.Span{Start: ns, End: ns + uint32(len(name))}, true
}

func (st *extractState) emitLocalVar(c cursor, node, typeNode parse.Node, name string, nameSpan model.Span, base model.Type, templatePrefix string, definition bool) {
	if name == "" {
		return
	}
	flags := model.FlagDefinition | model.FlagLocal
	if st.nodeCleanPrefix(node, nameSpan) {
		flags |= model.FlagClean
	}
	_ = definition
	st.addSymbol(model.Symbol{
		Name:          name,
		QualifiedName: st.qualify(c, name),
		Kind:          model.SymbolVariable,
		NS:            model.NameSpaceOrdinary,
		Scope:         c.scope,
		ScopePath:     c.scopePath,
		Span:          st.spanOf(node),
		NameSpan:      nameSpan,
		Signature:     collapseWS(st.textOf(node)),
		Type:          base,
		Flags:         flags,
		Origin:        model.OriginSyntactic,
	})
}

func (st *extractState) handleTypeDefinition(c cursor, node parse.Node, templatePrefix string) {
	if !node.Valid() {
		return
	}
	typeNode := node.ChildByField("type")
	decls := st.declaratorNodes(node)
	anonName, anonSpan := "", model.Span{}
	if len(decls) > 0 {
		anonName, anonSpan = st.peekDeclName(decls[0])
	}
	var base model.Type
	if typeNode.Valid() {
		base = st.baseTypeForOpt(&c, typeNode, anonName, anonSpan, templatePrefix, true)
	} else {
		base = model.UnknownType(model.UnknownUnsupported)
	}
	base.Quals |= st.qualsOfDirect(node)
	for _, decl := range decls {
		sigDecl := unwrapInitDecl(decl)
		res := declResult{}
		st.applyDecl(&c, base, decl, &res, 0)
		res.sigSpan = st.spanOf(sigDecl)
		if res.name == "" {
			continue
		}
		st.typedefs[res.name] = true
		flags := model.FlagDefinition
		if templatePrefix != "" {
			flags |= model.FlagTemplate
		}
		if st.nodeCleanPrefix(node, res.nameSpan) {
			flags |= model.FlagClean
		}
		if c.local {
			flags |= model.FlagLocal
		}
		sig := st.buildSignature(node, typeNode, &res, templatePrefix, nil, "")
		ns := model.NameSpaceOrdinary
		if c.inRecord {
			ns = model.NameSpaceMember
		}
		st.addSymbol(model.Symbol{
			Name:          res.name,
			QualifiedName: st.qualify(c, res.name),
			Kind:          model.SymbolTypedef,
			NS:            ns,
			Scope:         c.scope,
			ScopePath:     c.scopePath,
			Span:          st.spanOf(node),
			NameSpan:      res.nameSpan,
			Signature:     collapseWS(sig),
			Type:          res.typ,
			Flags:         flags,
			Origin:        model.OriginSyntactic,
		})
	}
}

func (st *extractState) handleAlias(c cursor, node parse.Node, templatePrefix string) {
	if !node.Valid() {
		return
	}
	nameNode := node.ChildByField("name")
	if !nameNode.Valid() {
		return
	}
	name := st.textOf(nameNode)
	if name == "" {
		return
	}
	typeNode := node.ChildByField("type")
	var typ model.Type
	if typeNode.Valid() {
		if typeNode.Kind() == "type_descriptor" {
			typ = st.parseTypeDescriptor(&c, typeNode)
		} else {
			typ = st.baseTypeFor(&c, typeNode, "", model.Span{}, templatePrefix)
		}
	} else {
		typ = model.UnknownType(model.UnknownUnsupported)
	}
	st.typedefs[name] = true
	flags := model.FlagDefinition
	if templatePrefix != "" {
		flags |= model.FlagTemplate
	}
	if st.nodeCleanPrefix(node, st.spanOf(nameNode)) {
		flags |= model.FlagClean
	}
	if c.local {
		flags |= model.FlagLocal
	}
	sig := collapseWS(st.textOf(node))
	if templatePrefix != "" {
		sig = collapseWS(templatePrefix + " " + sig)
	}
	ns := model.NameSpaceOrdinary
	if c.inRecord {
		ns = model.NameSpaceMember
	}
	st.addSymbol(model.Symbol{
		Name:          name,
		QualifiedName: st.qualify(c, name),
		Kind:          model.SymbolTypeAlias,
		NS:            ns,
		Scope:         c.scope,
		ScopePath:     c.scopePath,
		Span:          st.spanOf(node),
		NameSpan:      st.spanOf(nameNode),
		Signature:     sig,
		Type:          typ,
		Flags:         flags,
		Origin:        model.OriginSyntactic,
	})
}

func (st *extractState) handleFieldDeclaration(c cursor, node parse.Node, templatePrefix string) {
	if !node.Valid() {
		return
	}
	typeNode := node.ChildByField("type")
	decls := st.declaratorNodes(node)
	anonName, anonSpan := "", model.Span{}
	if len(decls) > 0 {
		anonName, anonSpan = st.peekDeclName(decls[0])
	}
	var base model.Type
	if typeNode.Valid() {
		base = st.baseTypeFor(&c, typeNode, anonName, anonSpan, templatePrefix)
	} else {
		base = model.UnknownType(model.UnknownUnsupported)
	}
	base.Quals |= st.qualsOfDirect(node)
	if len(decls) == 0 {
		if typeNode.Valid() && isTypeSpecKind(typeNode.Kind()) && typeNode.ChildByField("body").Valid() && base.Kind == model.TNamed {
			flags := model.FlagDefinition | model.FlagAnonymous
			if st.nodeCleanPrefix(node, model.Span{}) {
				flags |= model.FlagClean
			}
			if c.local {
				flags |= model.FlagLocal
			}
			st.addSymbol(model.Symbol{
				Name:          "",
				QualifiedName: st.qualify(c, ""),
				Kind:          model.SymbolField,
				NS:            model.NameSpaceMember,
				Scope:         c.scope,
				ScopePath:     c.scopePath,
				Span:          st.spanOf(node),
				Signature:     collapseWS(st.textOf(node)),
				Type:          base,
				Flags:         flags,
				Origin:        model.OriginSyntactic,
			})
		}
		return
	}
	for _, decl := range decls {
		sigDecl := unwrapInitDecl(decl)
		res := declResult{}
		st.applyDecl(&c, base, decl, &res, 0)
		res.sigSpan = st.spanOf(sigDecl)
		if res.typ.Kind == model.TFunction {
			st.emitFunction(c, node, typeNode, decl, &res, templatePrefix, false)
			continue
		}
		if res.name == "" {
			continue
		}
		st.emitField(c, node, typeNode, &res, templatePrefix)
	}
}

func (st *extractState) handleFunctionDefinition(c cursor, node parse.Node, templatePrefix string) {
	if !node.Valid() {
		return
	}
	typeNode := node.ChildByField("type")
	declNode := node.ChildByField("declarator")
	if !declNode.Valid() {
		return
	}
	anonName, anonSpan := st.peekDeclName(declNode)
	var base model.Type
	if typeNode.Valid() {
		base = st.baseTypeFor(&c, typeNode, anonName, anonSpan, templatePrefix)
	} else {
		base = model.UnknownType(model.UnknownUnsupported)
	}
	base.Quals |= st.qualsOfDirect(node)
	sigDecl := unwrapInitDecl(declNode)
	res := declResult{}
	st.applyDecl(&c, base, declNode, &res, 0)
	res.sigSpan = st.spanOf(sigDecl)
	if res.name == "" {
		return
	}
	st.emitFunction(c, node, typeNode, declNode, &res, templatePrefix, true)
}

func (st *extractState) handleNamespace(c cursor, node parse.Node) {
	if !node.Valid() {
		return
	}
	nameNode := node.ChildByField("name")
	body := node.ChildByField("body")
	if !nameNode.Valid() {
		// anonymous namespace is transparent.
		if body.Valid() {
			st.walkDeclList(c, body)
		}
		return
	}
	parts := splitQualified(collapseWS(st.textOf(nameNode)))
	if len(parts) == 0 {
		if body.Valid() {
			st.walkDeclList(c, body)
		}
		return
	}
	parentScope := c.scope
	parentPath := c.scopePath
	for _, part := range parts {
		qual := part
		if parentPath != "" {
			qual = parentPath + "::" + part
		}
		scopeID := st.addScope(model.ScopeNamespace, part, qual, parentScope, st.spanOf(node))
		st.recordQualKind(qual, model.ScopeNamespace)
		st.scopesByQ[qual] = scopeID
		flags := model.FlagDefinition
		if st.nodeCleanPrefix(node, st.spanOf(nameNode)) {
			flags |= model.FlagClean
		}
		if c.local {
			flags |= model.FlagLocal
		}
		nameSpan := st.spanOf(nameNode)
		if len(parts) > 1 {
			nameSpan = st.spanOf(node)
		}
		st.addSymbol(model.Symbol{
			Name:          part,
			QualifiedName: qual,
			Kind:          model.SymbolNamespace,
			NS:            model.NameSpaceOrdinary,
			Scope:         parentScope,
			ScopePath:     parentPath,
			Span:          st.spanOf(node),
			NameSpan:      nameSpan,
			Signature:     "namespace " + qual,
			Flags:         flags,
			Origin:        model.OriginSyntactic,
		})
		parentScope = scopeID
		parentPath = qual
	}
	nsCursor := cursor{scope: parentScope, scopePath: parentPath, scopeKind: model.ScopeNamespace, local: c.local}
	if body.Valid() {
		st.walkDeclList(nsCursor, body)
	}
}

func (st *extractState) handleLinkage(c cursor, node parse.Node) {
	if !node.Valid() {
		return
	}
	st.addScope(model.ScopeLinkage, "", c.scopePath, c.scope, st.spanOf(node))
	body := node.ChildByField("body")
	if !body.Valid() {
		for i := 0; i < node.NamedChildCount(); i++ {
			ch := node.NamedChild(i)
			if ch.Valid() && ch.Kind() != "string_literal" {
				body = ch
				break
			}
		}
	}
	if !body.Valid() {
		return
	}
	if body.Kind() == "declaration_list" || body.Kind() == "field_declaration_list" {
		st.walkDeclList(c, body)
		return
	}
	st.walkDeclNode(c, body)
}

func (st *extractState) handleTemplate(c cursor, node parse.Node) {
	if !node.Valid() {
		return
	}
	var inner parse.Node
	for i := 0; i < node.NamedChildCount(); i++ {
		ch := node.NamedChild(i)
		if !ch.Valid() {
			continue
		}
		switch ch.Kind() {
		case "template_parameter_list":
			continue
		case "function_definition", "declaration", "struct_specifier", "union_specifier",
			"class_specifier", "enum_specifier", "type_definition", "alias_declaration":
			inner = ch
		}
		if inner.Valid() {
			break
		}
	}
	if !inner.Valid() {
		return
	}
	prefix := collapseWS(st.textOfSpan(model.Span{Start: st.spanOf(node).Start, End: st.spanOf(inner).Start}))
	switch inner.Kind() {
	case "function_definition":
		st.handleFunctionDefinition(c, inner, prefix)
	case "declaration":
		st.handleDeclaration(c, inner, prefix)
	case "type_definition":
		st.handleTypeDefinition(c, inner, prefix)
	case "alias_declaration":
		st.handleAlias(c, inner, prefix)
	default:
		if isTypeSpecKind(inner.Kind()) {
			st.baseTypeFor(&c, inner, "", model.Span{}, prefix)
		}
	}
}

func (st *extractState) walkDeclList(c cursor, n parse.Node) {
	if !n.Valid() {
		return
	}
	for i := 0; i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch.Valid() {
			st.walkDeclNode(c, ch)
		}
	}
}

func (st *extractState) walkDeclNode(c cursor, n parse.Node) {
	if !n.Valid() {
		return
	}
	st.depth++
	defer func() { st.depth-- }()
	if st.depth > maxWalkDepth {
		return
	}
	switch n.Kind() {
	case "preproc_if", "preproc_ifdef", "preproc_elif", "preproc_else",
		"preproc_call", "preproc_def", "preproc_function_def", "preproc_include":
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkDeclNode(c, ch)
			}
		}
	case "ERROR":
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkDeclNode(c, ch)
			}
		}
	case "function_definition":
		st.handleFunctionDefinition(c, n, "")
	case "declaration":
		st.handleDeclaration(c, n, "")
	case "field_declaration":
		st.handleFieldDeclaration(c, n, "")
	case "type_definition":
		st.handleTypeDefinition(c, n, "")
	case "struct_specifier", "union_specifier", "class_specifier", "enum_specifier":
		if n.ChildByField("body").Valid() {
			st.baseTypeFor(&c, n, "", model.Span{}, "")
		} else {
			st.emitForwardType(c, n, "")
		}
	case "namespace_definition":
		st.handleNamespace(c, n)
	case "linkage_specification":
		st.handleLinkage(c, n)
	case "template_declaration":
		st.handleTemplate(c, n)
	case "alias_declaration":
		st.handleAlias(c, n, "")
	case "using_declaration", "static_assert_declaration", "access_specifier",
		"base_class_clause", "friend_declaration", "preproc_include_next":
		return
	case "declaration_list", "field_declaration_list", "translation_unit":
		st.walkDeclList(c, n)
	default:
		if isStatementKind(n.Kind()) {
			st.walkStatement(c, n, 0)
		}
	}
}

func isStatementKind(kind string) bool {
	switch kind {
	case "compound_statement", "for_statement", "for_range_loop", "if_statement",
		"while_statement", "switch_statement", "do_statement", "else_clause",
		"labeled_statement", "case_statement", "try_statement", "catch_clause":
		return true
	}
	return false
}

func (st *extractState) walkFunctionBody(c cursor, body parse.Node, depth int) {
	if !body.Valid() || depth > maxWalkDepth {
		return
	}
	for i := 0; i < body.ChildCount(); i++ {
		ch := body.Child(i)
		if ch.Valid() {
			st.walkStatement(c, ch, depth+1)
		}
	}
}

func (st *extractState) walkStatement(c cursor, n parse.Node, depth int) {
	if !n.Valid() || depth > maxWalkDepth {
		return
	}
	switch n.Kind() {
	case "compound_statement":
		block := c
		block.scopeKind = model.ScopeBlock
		block.local = true
		block.scope = st.addScope(model.ScopeBlock, "", c.scopePath, c.scope, st.spanOf(n))
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkStatement(block, ch, depth+1)
			}
		}
	case "declaration":
		st.handleDeclaration(c, n, "")
	case "field_declaration":
		st.handleFieldDeclaration(c, n, "")
	case "function_definition":
		st.handleFunctionDefinition(c, n, "")
	case "for_statement":
		forC := c
		forC.scopeKind = model.ScopeFor
		forC.local = true
		forC.scope = st.addScope(model.ScopeFor, "", c.scopePath, c.scope, st.spanOf(n))
		if init := n.ChildByField("initializer"); init.Valid() {
			if init.Kind() == "declaration" {
				st.handleDeclaration(forC, init, "")
			} else {
				st.walkStatement(forC, init, depth+1)
			}
		}
		if body := n.ChildByField("body"); body.Valid() {
			st.walkStatement(forC, body, depth+1)
		}
	case "for_range_loop":
		forC := c
		forC.scopeKind = model.ScopeFor
		forC.local = true
		forC.scope = st.addScope(model.ScopeFor, "", c.scopePath, c.scope, st.spanOf(n))
		typeNode := n.ChildByField("type")
		declNode := n.ChildByField("declarator")
		var base model.Type
		if typeNode.Valid() {
			base = st.baseTypeFor(&forC, typeNode, "", model.Span{}, "")
		} else {
			base = model.UnknownType(model.UnknownUnsupported)
		}
		base.Quals |= st.qualsOfDirect(n)
		if declNode.Valid() {
			res := declResult{}
			st.applyDecl(&forC, base, declNode, &res, 0)
			if len(res.bindings) > 0 {
				for _, b := range res.bindings {
					st.emitLocalVar(forC, declNode, typeNode, b.name, b.span, base, "", false)
				}
			} else if res.name != "" {
				st.emitLocalVar(forC, declNode, typeNode, res.name, res.nameSpan, res.typ, "", false)
			}
		}
		if body := n.ChildByField("body"); body.Valid() {
			st.walkStatement(forC, body, depth+1)
		}
	case "if_statement", "while_statement", "switch_statement":
		cur := c
		if cond := n.ChildByField("condition"); cond.Valid() && conditionHasDeclaration(cond) {
			cur.scopeKind = model.ScopeBlock
			cur.local = true
			cur.scope = st.addScope(model.ScopeBlock, "", c.scopePath, c.scope, st.spanOf(n))
			st.handleConditionDecl(cur, cond)
		}
		if n.Kind() == "if_statement" {
			if cons := n.ChildByField("consequence"); cons.Valid() {
				st.walkStatement(cur, cons, depth+1)
			}
			if alt := n.ChildByField("alternative"); alt.Valid() {
				st.walkStatement(cur, alt, depth+1)
			}
			return
		}
		if body := n.ChildByField("body"); body.Valid() {
			st.walkStatement(cur, body, depth+1)
		}
	case "do_statement":
		if body := n.ChildByField("body"); body.Valid() {
			st.walkStatement(c, body, depth+1)
		}
	case "else_clause":
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() {
				st.walkStatement(c, ch, depth+1)
			}
		}
	case "labeled_statement":
		if label := n.ChildByField("label"); label.Valid() {
			name := st.textOf(label)
			if name != "" {
				flags := model.FlagDefinition | model.FlagLocal
				if st.cleanSpan(st.spanOf(label)) {
					flags |= model.FlagClean
				}
				st.addSymbol(model.Symbol{
					Name:          name,
					QualifiedName: st.qualify(c, name),
					Kind:          model.SymbolLabel,
					NS:            model.NameSpaceLabel,
					Scope:         c.scope,
					ScopePath:     c.scopePath,
					Span:          st.spanOf(label),
					NameSpan:      st.spanOf(label),
					Signature:     name + ":",
					Flags:         flags,
					Origin:        model.OriginSyntactic,
				})
			}
		}
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() && ch.Kind() != "statement_identifier" {
				st.walkStatement(c, ch, depth+1)
			}
		}
	case "case_statement":
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if !ch.Valid() {
				continue
			}
			if ch.Kind() == "compound_statement" || ch.Kind() == "declaration" || isStatementKind(ch.Kind()) {
				st.walkStatement(c, ch, depth+1)
			}
		}
	case "preproc_if", "preproc_ifdef", "preproc_elif", "preproc_else", "preproc_call":
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkStatement(c, ch, depth+1)
			}
		}
	case "ERROR":
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkStatement(c, ch, depth+1)
			}
		}
	case "try_statement", "catch_clause":
		for i := 0; i < n.NamedChildCount(); i++ {
			ch := n.NamedChild(i)
			if ch.Valid() && (ch.Kind() == "compound_statement" || isStatementKind(ch.Kind())) {
				st.walkStatement(c, ch, depth+1)
			}
		}
	default:
		if isStatementKind(n.Kind()) {
			for i := 0; i < n.NamedChildCount(); i++ {
				ch := n.NamedChild(i)
				if ch.Valid() {
					st.walkStatement(c, ch, depth+1)
				}
			}
		}
	}
}

func conditionHasDeclaration(cond parse.Node) bool {
	if !cond.Valid() {
		return false
	}
	for i := 0; i < cond.NamedChildCount(); i++ {
		ch := cond.NamedChild(i)
		if ch.Valid() && ch.Kind() == "declaration" {
			return true
		}
	}
	return false
}

func (st *extractState) handleConditionDecl(c cursor, cond parse.Node) {
	for i := 0; i < cond.NamedChildCount(); i++ {
		ch := cond.NamedChild(i)
		if ch.Valid() && ch.Kind() == "declaration" {
			st.handleDeclaration(c, ch, "")
		}
	}
}

func (st *extractState) walkTranslationUnit(root parse.Node) {
	if !root.Valid() {
		return
	}
	st.walkDeclList(cursor{scope: st.fileScope, scopeKind: model.ScopeFile}, root)
}

// sortFacts sorts symbols and scopes into deterministic source order.
func sortFacts(symbols []model.Symbol, scopes []model.Scope) {
	sort.SliceStable(symbols, func(i, j int) bool {
		a, b := symbols[i], symbols[j]
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		if a.Span.End != b.Span.End {
			return a.Span.End < b.Span.End
		}
		if a.NameSpan.Start != b.NameSpan.Start {
			return a.NameSpan.Start < b.NameSpan.Start
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ID < b.ID
	})
	sort.SliceStable(scopes, func(i, j int) bool {
		a, b := scopes[i], scopes[j]
		if a.Kind == model.ScopeFile && b.Kind != model.ScopeFile {
			return true
		}
		if a.Kind != model.ScopeFile && b.Kind == model.ScopeFile {
			return false
		}
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		if a.Span.End != b.Span.End {
			return a.Span.End < b.Span.End
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		if a.Qualified != b.Qualified {
			return a.Qualified < b.Qualified
		}
		return a.ID < b.ID
	})
}
