package storetest

import (
	"crypto/sha256"
	"sort"

	"lwclangd/internal/model"
)

const (
	fixtureExtractVersion = "test-extract-v1"
	fixtureGrammarHash    = "test-grammar-v1"
	fixtureQueryHash      = "test-query-v1"
)

func hash32(tag string) [32]byte {
	return sha256.Sum256([]byte(tag))
}

func newFacts(path string) model.FileFacts {
	fid := model.ComputeFileID(path)
	return model.FileFacts{
		File:           fid,
		Path:           path,
		Lang:           model.LangC,
		ContentHash:    hash32("content:" + path),
		FlagsHash:      hash32("flags:" + path),
		ExtractVersion: fixtureExtractVersion,
		GrammarHash:    fixtureGrammarHash,
		QueryHash:      fixtureQueryHash,
		Symbols:        make([]model.Symbol, 0),
		Scopes:         make([]model.Scope, 0),
		Macros:         make([]model.Macro, 0),
		Includes:       make([]model.IncludeEdge, 0),
		Guards:         make([]model.Guard, 0),
	}
}

func makeFileScope(fid model.FileID) model.Scope {
	span := model.Span{Start: 0, End: 10000}
	return model.Scope{
		ID:        model.ComputeScopeID(fid, model.ScopeFile, "", span),
		Parent:    0,
		Kind:      model.ScopeFile,
		Qualified: "",
		Span:      span,
	}
}

func makeScope(fid model.FileID, parent model.ScopeID, kind model.ScopeKind, qualified string, start, end uint32) model.Scope {
	span := model.Span{Start: start, End: end}
	return model.Scope{
		ID:        model.ComputeScopeID(fid, kind, qualified, span),
		Parent:    parent,
		Kind:      kind,
		Name:      qualified,
		Qualified: qualified,
		Span:      span,
	}
}

func makeSymbol(fid model.FileID, scope model.ScopeID, ns model.NameSpace, kind model.SymbolKind, name, qualified string, start uint32, typ model.Type) model.Symbol {
	span := model.Span{Start: start, End: start + 12}
	signature := ""
	if kind == model.SymbolFunction {
		signature = "()"
	}
	if qualified == "" {
		qualified = name
	}
	id := model.ComputeSymbolID(fid, kind, qualified, signature, span, span)
	endName := start + uint32(len(name))
	if endName == start {
		endName = start + 1
	}
	return model.Symbol{
		ID:            id,
		File:          fid,
		Name:          name,
		QualifiedName: qualified,
		Kind:          kind,
		NS:            ns,
		Scope:         scope,
		ScopePath:     "",
		Span:          span,
		NameSpan:      model.Span{Start: start, End: endName},
		Signature:     signature,
		Doc:           "doc for " + name,
		Type:          typ,
		Target:        0,
		USR:           "usr:" + qualified,
		Flags:         model.FlagDefinition,
		Linkage:       model.LinkageExternal,
		Origin:        model.OriginSyntactic,
		Guard:         model.NoGuard,
	}
}

func sampleType() model.Type {
	return model.Type{
		Kind:     model.TFunction,
		Name:     "fn",
		Quals:    model.QualConst | model.QualVolatile,
		Variadic: true,
		Ret: &model.Type{
			Kind: model.TPointer,
			Elem: &model.Type{Kind: model.TBuiltin, Name: "int", Quals: model.QualConst},
		},
		Params: []model.Type{
			{Kind: model.TBuiltin, Name: "char"},
			{Kind: model.TNamed, Name: "Foo", Target: model.SymbolID(1<<63 + 7), UnknownWhy: model.UnknownNone},
		},
	}
}

func nestedPointerType(depth int) model.Type {
	t := model.Type{Kind: model.TBuiltin, Name: "int", Quals: model.QualConst}
	for i := 0; i < depth; i++ {
		elem := t
		t = model.Type{Kind: model.TPointer, Elem: &elem}
	}
	return t
}

func makeInclude(fileID, resolved model.FileID, line uint32, raw, rawNorm, tail string, angled bool, resolution model.Resolution) model.IncludeEdge {
	form := model.IncludeQuoted
	if angled {
		form = model.IncludeAngled
	}
	return model.IncludeEdge{
		File:       fileID,
		Line:       line,
		Raw:        raw,
		RawNorm:    rawNorm,
		TailKey:    tail,
		Angled:     angled,
		Form:       form,
		Resolved:   resolved,
		Resolution: resolution,
		Guard:      model.NoGuard,
		IsNext:     false,
	}
}

func persistentScopeKind(kind model.ScopeKind) bool {
	switch kind {
	case model.ScopeFile, model.ScopeRecord, model.ScopeEnum, model.ScopeNamespace, model.ScopeClass:
		return true
	default:
		return false
	}
}

func normalizeFacts(f model.FileFacts) model.FileFacts {
	out := f
	out.Scopes = make([]model.Scope, 0, len(f.Scopes))
	for _, sc := range f.Scopes {
		if persistentScopeKind(sc.Kind) {
			out.Scopes = append(out.Scopes, sc)
		}
	}
	sort.SliceStable(out.Scopes, func(i, j int) bool {
		if out.Scopes[i].Span.Start != out.Scopes[j].Span.Start {
			return out.Scopes[i].Span.Start < out.Scopes[j].Span.Start
		}
		return out.Scopes[i].ID < out.Scopes[j].ID
	})
	out.Symbols = make([]model.Symbol, len(f.Symbols))
	copy(out.Symbols, f.Symbols)
	sort.SliceStable(out.Symbols, func(i, j int) bool {
		if out.Symbols[i].Span.Start != out.Symbols[j].Span.Start {
			return out.Symbols[i].Span.Start < out.Symbols[j].Span.Start
		}
		return out.Symbols[i].ID < out.Symbols[j].ID
	})
	out.Macros = make([]model.Macro, len(f.Macros))
	copy(out.Macros, f.Macros)
	sort.SliceStable(out.Macros, func(i, j int) bool {
		return out.Macros[i].Span.Start < out.Macros[j].Span.Start
	})
	out.Guards = make([]model.Guard, len(f.Guards))
	copy(out.Guards, f.Guards)
	out.Includes = make([]model.IncludeEdge, len(f.Includes))
	copy(out.Includes, f.Includes)
	for i := range out.Includes {
		out.Includes[i].File = f.File
	}
	sort.SliceStable(out.Includes, func(i, j int) bool {
		return out.Includes[i].Line < out.Includes[j].Line
	})
	out.Occurrences = make([]model.SymbolOccurrence, len(f.Occurrences))
	copy(out.Occurrences, f.Occurrences)
	for i := range out.Occurrences {
		out.Occurrences[i].File = f.File
	}
	if len(f.Caveats) == 0 {
		out.Caveats = nil
	} else {
		out.Caveats = make([]model.Caveat, len(f.Caveats))
		copy(out.Caveats, f.Caveats)
	}
	return out
}

func scopeIDs(scopes []model.Scope) []model.ScopeID {
	out := make([]model.ScopeID, 0, len(scopes))
	for _, sc := range scopes {
		out = append(out, sc.ID)
	}
	return out
}
