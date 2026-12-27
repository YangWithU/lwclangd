package extract

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"lwclangd/internal/extract/macrotable"
	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// Deterministic version identifiers written into FileFacts. They are stable
// for a given extractor/grammar/query generation and are used by the indexer
// as part of its hash fast path.
const (
	// ExtractVersion v3 interns occurrence names into the names table
	// (schema v3 occurrences.name_id) so by-name lookups can stream results;
	// older stored facts are superseded by reindexing. The macro-table
	// revision is appended so a table change invalidates stored facts
	// (MACRO_TABLE_DESIGN §5 cache invalidation).
	ExtractVersion = "lwclangd-extract-v3-" + macrotable.TableVersion
	GrammarHash    = "gotreesitter-c-cpp-v1"
	QueryHash      = "lwclangd-queries-v1"
)

// Meta carries per-file metadata that is not part of the syntax tree.
type Meta struct {
	File           model.FileID
	Path           string
	Lang           model.Lang
	ContentHash    [32]byte
	FlagsHash      [32]byte
	ExtractVersion string
	GrammarHash    string
	QueryHash      string

	// Defines carries raw -D style defines (NAME=BODY or bare NAME, without
	// the -D prefix) for this file. When empty, extraction behaves exactly as
	// before. The Extractor resolves them into condition-evaluation presets
	// and synthetic macro defs per Extract call; the Extractor itself stays
	// immutable.
	Defines []string
}

// FillMetaDefaults returns meta with empty version fields filled with the
// deterministic defaults used by Extract.
func FillMetaDefaults(meta Meta) Meta {
	if meta.ExtractVersion == "" {
		meta.ExtractVersion = ExtractVersion
	}
	if meta.GrammarHash == "" {
		meta.GrammarHash = GrammarHash
	}
	if meta.QueryHash == "" {
		meta.QueryHash = QueryHash
	}
	return meta
}

// Option configures an Extractor.
type Option func(*Extractor)

// WithAssumeUndefined makes #if evaluation treat undefined names as zero and
// mark the resulting guard as assumed.
func WithAssumeUndefined(v bool) Option {
	return func(e *Extractor) { e.assumeUndefined = v }
}

// WithMacroTable injects the built-in vendor macro table entries. Entries go
// through the same CondDefine channel as user defines but at lower priority:
// user/build defines (WithDefines, Meta.Defines) and in-file #define win on
// name conflicts because mergeMacroTableDefs drops table entries whose name
// already exists (MACRO_TABLE_DESIGN §1.2 merge order). The slice is copied
// at construction; Extractor stays immutable and concurrency-safe (D42).
func WithMacroTable(entries []macrotable.Entry) Option {
	return func(e *Extractor) {
		injected := make([]CondDefine, 0, len(entries))
		for _, en := range entries {
			if !validCondIdent(en.Name) || strings.ContainsAny(en.Body, "\r\n") {
				continue
			}
			injected = append(injected, CondDefine{Name: en.Name, Body: en.Body})
		}
		e.defines = append(e.defines, injected...)
	}
}

// Extractor owns extraction and optional blank-and-reparse repair. It is
// safe for concurrent use when the underlying parse.Runtime is.
type Extractor struct {
	rt              parse.Runtime
	assumeUndefined bool
	defines         []CondDefine
}

// New constructs an Extractor using rt for optional repair reparses. rt may be
// nil when repair is not needed.
func New(rt parse.Runtime, opts ...Option) *Extractor {
	e := &Extractor{rt: rt}
	for _, opt := range opts {
		if opt != nil {
			opt(e)
		}
	}
	return e
}

// VersionHashes returns the extract/grammar/query version identifiers written
// into FileFacts.
func (e *Extractor) VersionHashes() (extractVersion, grammarHash, queryHash string) {
	return ExtractVersion, GrammarHash, QueryHash
}

// Extract produces FileFacts for tree. Signatures are frozen; implementation
// is owned by the extract package.
func (e *Extractor) Extract(ctx context.Context, tree *parse.Tree, meta Meta) (model.FileFacts, error) {
	if tree == nil {
		return model.FileFacts{}, fmt.Errorf("extract: nil tree")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	meta = FillMetaDefaults(meta)
	// Per-file defines from the request layer merge with extractor-level
	// defines (extractor values first; per-file values win on duplicates via
	// the merge dedupe below).
	injected := e.defines
	if len(meta.Defines) > 0 {
		injected = append(append([]CondDefine(nil), e.defines...), ParseCmdDefines(meta.Defines)...)
	}
	lang := meta.Lang
	if lang == model.LangUnknown {
		lang = tree.Lang()
	}
	facts := model.FileFacts{
		File:           meta.File,
		Path:           meta.Path,
		Lang:           lang,
		ContentHash:    meta.ContentHash,
		FlagsHash:      meta.FlagsHash,
		ExtractVersion: meta.ExtractVersion,
		GrammarHash:    meta.GrammarHash,
		QueryHash:      meta.QueryHash,
		Symbols:        make([]model.Symbol, 0),
		Scopes:         make([]model.Scope, 0),
		Macros:         make([]model.Macro, 0),
		Includes:       make([]model.IncludeEdge, 0),
		Guards:         make([]model.Guard, 0),
		Caveats:        make([]model.Caveat, 0),
	}
	src := tree.Source()
	dirs := scanDirectives(src)
	gb := buildGuards(src, dirs, e.assumeUndefined, injected)
	defs := parseMacroDefs(dirs, src)
	// Repair-time classification needs guard facts too: an active qualifier
	// definition must not be poisoned by an inactive definition of the same
	// name when blanking the copy.
	classifyMacrosWithGuards(defs, nil, &gb)

	usedTree := tree
	blankToks := []blankToken(nil)
	origRoot := tree.Root()
	origErrs, _ := treeDamageRoot(origRoot, len(src))
	stopped, _ := tree.Stopped()
	if e.rt != nil && origErrs > 0 && !stopped && len(src) > 0 {
		if copySrc, toks, ok := buildBlankedCopy(src, dirs, defs); ok {
			rtree, rerr := e.rt.Parse(ctx, lang, copySrc)
			usable := rtree != nil && (rerr == nil || errors.Is(rerr, parse.ErrStopped))
			if usable {
				rstopped, _ := rtree.Stopped()
				if !rstopped {
					rErrs, rClean := treeDamageRoot(rtree.Root(), len(src))
					_, oClean := treeDamageRoot(origRoot, len(src))
					if rErrs < origErrs || (rErrs == origErrs && rClean > oClean) {
						usedTree = rtree
						blankToks = toks
					} else {
						rtree.Release()
					}
				} else {
					rtree.Release()
				}
			} else if rtree != nil {
				rtree.Release()
			}
		}
	}
	if usedTree != tree {
		defer usedTree.Release()
	}
	root := usedTree.Root()
	errSpans, parseErrors := collectErrorSpans(root, len(src))
	parseStopped, _ := usedTree.Stopped()

	st := newExtractState(meta.File, src, lang, &gb, errSpans, blankToks)
	st.collectMacroClean(root)
	st.walkTranslationUnit(root)
	st.collectOccurrences(root)

	// Merge injected defines as synthetic macro defs (form A of the design
	// doc): qualifier/attribute bodies participate in classifyMacros and
	// buildBlankedCopy like in-file defines. In-file definitions win on name
	// conflicts (dedupe here rather than relying on order).
	defs = mergeInjectedDefs(defs, injected)
	classifyMacrosWithGuards(defs, st.typedefs, &gb)
	// Macro facts and macro symbols.
	macros := make([]model.Macro, 0, len(defs))
	for _, def := range defs {
		injected := def.spanStart < 0
		span := clampSpan(model.Span{Start: uint32(clampInt(def.spanStart, len(src))), End: uint32(clampInt(def.spanEnd, len(src)))}, len(src))
		bodyStart := clampInt(def.bodyStart, len(src))
		bodyEnd := clampInt(def.bodyEnd, len(src))
		bodySpan := model.Span{Start: uint32(bodyStart), End: uint32(bodyEnd)}
		guard := gb.guardAt(span.Start)
		if injected {
			// Injected macros are pre-defined and not conditional on any
			// in-file region: no source span and no enclosing guard.
			span = model.Span{}
			bodySpan = model.Span{}
			guard = model.NoGuard
		}
		var value *int64
		if def.value != nil {
			v := *def.value
			value = &v
		}
		params := append([]string(nil), def.params...)
		if len(params) == 0 {
			params = nil
		}
		mods := append([]string(nil), def.mods...)
		if len(mods) == 0 {
			mods = nil
		}
		macros = append(macros, model.Macro{
			File:     meta.File,
			Name:     def.name,
			Body:     def.body,
			BodySpan: bodySpan,
			Params:   params,
			Variadic: def.variadic,
			Class:    def.class,
			Mods:     mods,
			Guard:    guard,
			Span:     span,
			Value:    value,
			Alias:    def.alias,
			Injected: injected,
		})
		nameSpan := clampSpan(model.Span{Start: uint32(clampInt(def.nameStart, len(src))), End: uint32(clampInt(def.nameEnd, len(src)))}, len(src))
		flags := model.FlagDefinition
		if clean, ok := st.macroClean[def.spanStart]; ok {
			if clean {
				flags |= model.FlagClean
			}
		} else if st.cleanSpan(span) {
			flags |= model.FlagClean
		}
		if guard != model.NoGuard && int(guard) < len(gb.guards) && gb.guards[guard].Assumed {
			flags |= model.FlagAssumed
		}
		sig := collapseWS(st.textOfSpan(span))
		if sig == "" {
			sig = def.name
		}
		// Synthetic definitions injected from -D/platform defines have no
		// source location (spanStart < 0). Keep them as macro facts (for
		// hover/expansion/guard evaluation) but do not emit a file symbol:
		// a bogus zero-width symbol would outrank real declarations in
		// completion and pollute file symbol lists.
		if def.spanStart < 0 {
			continue
		}
		st.addSymbol(model.Symbol{
			Name:          def.name,
			QualifiedName: def.name,
			Kind:          model.SymbolMacro,
			NS:            model.NameSpaceMacro,
			Scope:         st.fileScope,
			Span:          span,
			NameSpan:      nameSpan,
			Signature:     sig,
			Type:          macroSymbolType(def),
			Flags:         flags,
			Origin:        model.OriginSyntactic,
		})
	}

	// Raw include edges.
	includes := make([]model.IncludeEdge, 0, 4)
	for i := range dirs {
		d := &dirs[i]
		if d.kind != dirInclude && d.kind != dirIncludeNext {
			continue
		}
		guard := gb.guardAt(clampU32(d.start, len(src)))
		res := model.ResolutionUnresolved
		if d.includeForm == model.IncludeMacro {
			res = model.ResolutionMacroUnresolved
		}
		includes = append(includes, model.IncludeEdge{
			File:       meta.File,
			Line:       d.line,
			Raw:        d.includeRaw,
			RawNorm:    d.includeRawNorm,
			TailKey:    d.includeTailKey,
			Angled:     d.includeAngled,
			Form:       d.includeForm,
			Resolved:   0,
			Resolution: res,
			Guard:      guard,
			IsNext:     d.kind == dirIncludeNext,
		})
	}

	// Assign guards to every symbol by source offset.
	for i := range st.symbols {
		sym := &st.symbols[i]
		guard := gb.guardAt(sym.Span.Start)
		sym.Guard = guard
		if guard != model.NoGuard && int(guard) < len(gb.guards) && gb.guards[guard].Assumed {
			sym.Flags |= model.FlagAssumed
		}
	}
	resolveTargets(st.symbols, st.baseNames)
	markSplitByDirective(st.symbols)
	sortFacts(st.symbols, st.scopes)

	facts.Symbols = st.symbols
	facts.Scopes = st.scopes
	facts.Macros = macros
	facts.Includes = includes
	facts.Guards = gb.guards
	if facts.Guards == nil {
		facts.Guards = make([]model.Guard, 0)
	}
	facts.Occurrences = st.occurrences
	if facts.Occurrences == nil {
		facts.Occurrences = make([]model.SymbolOccurrence, 0)
	}
	facts.ParseErrors = parseErrors
	facts.ParseStopped = parseStopped
	if parseErrors > 0 {
		facts.Caveats = append(facts.Caveats, model.CaveatParseError)
	}
	if parseStopped {
		facts.Caveats = append(facts.Caveats, model.CaveatParseStopped)
	}
	return facts, nil
}

func (st *extractState) collectMacroClean(root parse.Node) {
	if st.macroClean == nil {
		st.macroClean = make(map[int]bool)
	}
	var walk func(n parse.Node, depth int)
	walk = func(n parse.Node, depth int) {
		if !n.Valid() || depth > maxWalkDepth {
			return
		}
		switch n.Kind() {
		case "preproc_def", "preproc_function_def":
			st.macroClean[int(n.Span().Start)] = !n.HasErrorOrMissing()
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i), depth+1)
		}
	}
	walk(root, 0)
}

func clampInt(v, n int) int {
	if v < 0 {
		return 0
	}
	if v > n {
		return n
	}
	return v
}

func macroSymbolType(def *macroDef) model.Type {
	switch def.class {
	case model.MacroConstant:
		return model.Type{Kind: model.TBuiltin, Name: "int"}
	case model.MacroTypeName:
		name := def.alias
		if name == "" {
			name = collapseWS(def.body)
		}
		return model.Type{Kind: model.TNamed, Name: name}
	default:
		return model.UnknownType(model.UnknownMacro)
	}
}

// collectErrorSpans returns all ERROR/MISSING node spans and the total count.
func collectErrorSpans(root parse.Node, srcLen int) ([]model.Span, int) {
	spans := make([]model.Span, 0, 8)
	count := 0
	var walk func(n parse.Node, depth int)
	walk = func(n parse.Node, depth int) {
		if !n.Valid() || depth > maxWalkDepth {
			return
		}
		if n.IsError() || n.IsMissing() {
			count++
			spans = append(spans, clampSpan(n.Span(), srcLen))
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i), depth+1)
		}
	}
	walk(root, 0)
	return spans, count
}

// treeDamageRoot returns the unrecovered error/missing count and the number of
// clean declaration nodes for a tree root.
func treeDamageRoot(root parse.Node, srcLen int) (int, int) {
	_ = srcLen
	errCount := 0
	cleanDecls := 0
	var walk func(n parse.Node, depth int)
	walk = func(n parse.Node, depth int) {
		if !n.Valid() || depth > maxWalkDepth {
			return
		}
		if n.IsError() || n.IsMissing() {
			errCount++
		}
		if isCppKeywordMisparse(n) {
			errCount++
		}
		if isDeclNodeKind(n.Kind()) && !n.HasErrorOrMissing() && !isCppKeywordMisparse(n) {
			cleanDecls++
		}
		for i := 0; i < n.ChildCount(); i++ {
			walk(n.Child(i), depth+1)
		}
	}
	walk(root, 0)
	return errCount, cleanDecls
}

func isCppOnlyTypeKeyword(name string) bool {
	switch name {
	case "class", "namespace", "template", "public", "private", "protected",
		"virtual", "friend", "using", "typename", "constexpr", "operator",
		"this", "new", "delete", "try", "catch", "throw", "nullptr",
		"override", "final", "explicit", "mutable", "noexcept", "decltype",
		"static_assert", "consteval", "constinit":
		return true
	}
	return false
}

func isCppKeywordMisparse(n parse.Node) bool {
	switch n.Kind() {
	case "declaration", "function_definition", "field_declaration":
	default:
		return false
	}
	tn := n.ChildByField("type")
	if !tn.Valid() || tn.Kind() != "type_identifier" {
		return false
	}
	text := strings.TrimSpace(string(tn.Source()[clampSpan(tn.Span(), len(tn.Source())).Start:clampSpan(tn.Span(), len(tn.Source())).End]))
	return isCppOnlyTypeKeyword(text)
}

func treeDamageTree(tree *parse.Tree) (int, int) {
	if tree == nil {
		return 1 << 20, 0
	}
	return treeDamageRoot(tree.Root(), len(tree.Source()))
}

// ChooseLang parses src with candidate grammars when hint is LangUnknown (for
// example a header with header_language=auto) and returns the chosen language
// and parsed tree. The caller owns the returned tree.
func (e *Extractor) ChooseLang(ctx context.Context, src []byte, hint model.Lang) (model.Lang, *parse.Tree, error) {
	if e == nil || e.rt == nil {
		return hint, nil, fmt.Errorf("extract: nil parse runtime")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if hint == model.LangC || hint == model.LangCPP {
		tree, err := e.rt.Parse(ctx, hint, src)
		return hint, tree, err
	}
	cTree, cErr := e.rt.Parse(ctx, model.LangC, src)
	pTree, pErr := e.rt.Parse(ctx, model.LangCPP, src)
	if cTree == nil && pTree == nil {
		if cErr != nil {
			return model.LangC, nil, cErr
		}
		if pErr != nil {
			return model.LangCPP, nil, pErr
		}
		return model.LangUnknown, nil, fmt.Errorf("extract: no grammar produced a tree")
	}
	if cTree == nil {
		return model.LangCPP, pTree, pErr
	}
	if pTree == nil {
		return model.LangC, cTree, cErr
	}
	cErrCount, cDecls := treeDamageTree(cTree)
	pErrCount, pDecls := treeDamageTree(pTree)
	chooseC := true
	switch {
	case pErrCount < cErrCount:
		chooseC = false
	case pErrCount > cErrCount:
		chooseC = true
	case pDecls > cDecls:
		chooseC = false
	default:
		// Tie: prefer the main result (C) when no hint was given.
		chooseC = true
	}
	if chooseC {
		pTree.Release()
		return model.LangC, cTree, cErr
	}
	cTree.Release()
	return model.LangCPP, pTree, pErr
}

func typesEqual(a, b model.Type) bool {
	if a.Kind != b.Kind || a.Name != b.Name || a.Quals != b.Quals || a.Variadic != b.Variadic {
		return false
	}
	if a.Kind == model.TFunction {
		if (a.Ret == nil) != (b.Ret == nil) {
			return false
		}
		if a.Ret != nil && !typesEqual(*a.Ret, *b.Ret) {
			return false
		}
		if len(a.Params) != len(b.Params) {
			return false
		}
		for i := range a.Params {
			if !typesEqual(a.Params[i], b.Params[i]) {
				return false
			}
		}
		return true
	}
	if (a.Elem == nil) != (b.Elem == nil) {
		return false
	}
	if a.Elem != nil && !typesEqual(*a.Elem, *b.Elem) {
		return false
	}
	return true
}

func functionParamsEqual(a, b model.Type) bool {
	if a.Kind != model.TFunction || b.Kind != model.TFunction {
		return false
	}
	if len(a.Params) != len(b.Params) || a.Variadic != b.Variadic {
		return false
	}
	for i := range a.Params {
		if !typesEqual(a.Params[i], b.Params[i]) {
			return false
		}
	}
	return true
}

func markSplitByDirective(symbols []model.Symbol) {
	groups := make(map[string][]int, len(symbols))
	for i := range symbols {
		s := &symbols[i]
		switch s.Kind {
		case model.SymbolMacro, model.SymbolLabel, model.SymbolParameter, model.SymbolEnumerator:
			continue
		}
		key := s.QualifiedName + "\x00" + itoa(int(s.Kind)) + "\x00" + itoa(int(s.NS))
		groups[key] = append(groups[key], i)
	}
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		for a := 0; a < len(idxs); a++ {
			for b := a + 1; b < len(idxs); b++ {
				sa := &symbols[idxs[a]]
				sb := &symbols[idxs[b]]
				if sa.Guard == sb.Guard {
					continue
				}
				if sa.Flags.Has(model.FlagSplitByDirective) && sb.Flags.Has(model.FlagSplitByDirective) {
					continue
				}
				split := false
				if sa.Kind == model.SymbolFunction && sb.Kind == model.SymbolFunction &&
					sa.Type.Kind == model.TFunction && sb.Type.Kind == model.TFunction {
					if functionParamsEqual(sa.Type, sb.Type) && !typesEqual(sa.Type, sb.Type) {
						split = true
					}
				} else if sa.Kind != model.SymbolFunction && sb.Kind != model.SymbolFunction {
					if !typesEqual(sa.Type, sb.Type) {
						split = true
					}
				}
				if !split {
					continue
				}
				for _, idx := range []int{idxs[a], idxs[b]} {
					s := &symbols[idx]
					s.Flags |= model.FlagSplitByDirective
					s.Type = model.UnknownType(model.UnknownAmbiguous)
				}
			}
		}
	}
}

func namedTargetID(t model.Type) model.SymbolID {
	if t.Kind == model.TNamed && t.Target != 0 {
		return t.Target
	}
	if t.Elem != nil {
		if id := namedTargetID(*t.Elem); id != 0 {
			return id
		}
	}
	if t.Ret != nil {
		if id := namedTargetID(*t.Ret); id != 0 {
			return id
		}
	}
	for _, p := range t.Params {
		if id := namedTargetID(p); id != 0 {
			return id
		}
	}
	return 0
}

func resolveTargets(symbols []model.Symbol, baseNames map[model.SymbolID]string) {
	byName := make(map[string][]int, len(symbols))
	byQual := make(map[string][]int, len(symbols))
	byID := make(map[model.SymbolID]int, len(symbols))
	for i := range symbols {
		s := &symbols[i]
		byID[s.ID] = i
		switch s.Kind {
		case model.SymbolTypedef, model.SymbolTypeAlias, model.SymbolStruct,
			model.SymbolUnion, model.SymbolClass, model.SymbolEnum:
		default:
			continue
		}
		if s.Name != "" {
			byName[s.Name] = append(byName[s.Name], i)
		}
		if s.QualifiedName != "" {
			byQual[s.QualifiedName] = append(byQual[s.QualifiedName], i)
		}
	}
	lookup := func(name, scopePath string, owner model.SymbolID) model.SymbolID {
		var cands []int
		if strings.Contains(name, "::") {
			cands = byQual[strings.TrimPrefix(name, "::")]
		} else {
			cands = append(cands, byName[name]...)
			seen := make(map[int]bool, len(cands))
			for _, idx := range cands {
				seen[idx] = true
			}
			for _, idx := range byQual[name] {
				if !seen[idx] {
					seen[idx] = true
					cands = append(cands, idx)
				}
			}
		}
		if len(cands) == 0 {
			return 0
		}
		best := -1
		bestScore := -1
		for _, idx := range cands {
			s := &symbols[idx]
			if s.ID == owner {
				continue
			}
			score := 0
			if s.ScopePath == scopePath {
				score += 4
			} else if s.ScopePath != "" && strings.HasPrefix(scopePath, s.ScopePath+"::") {
				score += 2
			} else if s.ScopePath == "" {
				score += 1
			}
			if s.Kind == model.SymbolTypedef || s.Kind == model.SymbolTypeAlias {
				score++
			}
			if best < 0 || score > bestScore ||
				(score == bestScore && (s.Span.Start < symbols[best].Span.Start ||
					(s.Span.Start == symbols[best].Span.Start && s.ID < symbols[best].ID))) {
				best = idx
				bestScore = score
			}
		}
		if best < 0 {
			return 0
		}
		return symbols[best].ID
	}
	var resolve func(t *model.Type, scopePath string, owner model.SymbolID)
	resolve = func(t *model.Type, scopePath string, owner model.SymbolID) {
		if t == nil {
			return
		}
		switch t.Kind {
		case model.TNamed:
			if t.Target == 0 && t.Name != "" {
				t.Target = lookup(t.Name, scopePath, owner)
			}
		case model.TPointer, model.TArray, model.TReference:
			resolve(t.Elem, scopePath, owner)
		case model.TFunction:
			resolve(t.Ret, scopePath, owner)
			for i := range t.Params {
				resolve(&t.Params[i], scopePath, owner)
			}
		}
	}
	for i := range symbols {
		s := &symbols[i]
		resolve(&s.Type, s.ScopePath, s.ID)
		if s.Kind == model.SymbolTypedef || s.Kind == model.SymbolTypeAlias {
			if id := namedTargetID(s.Type); id != 0 && id != s.ID {
				s.Target = id
			}
		}
	}
	// Single-inheritance base facts are carried as the record's Target, the
	// same field the analysis base lookup already falls back to. Multiple
	// bases and virtual inheritance are left unresolved.
	for i := range symbols {
		s := &symbols[i]
		baseName, ok := baseNames[s.ID]
		if !ok || baseName == "" || s.Target != 0 {
			continue
		}
		if s.Kind != model.SymbolClass && s.Kind != model.SymbolStruct {
			continue
		}
		id := lookup(baseName, s.ScopePath, s.ID)
		if id == 0 || id == s.ID {
			continue
		}
		idx, ok := byID[id]
		if !ok {
			continue
		}
		switch symbols[idx].Kind {
		case model.SymbolClass, model.SymbolStruct, model.SymbolUnion:
			s.Target = id
		}
	}
}
