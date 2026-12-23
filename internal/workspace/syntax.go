package workspace

import (
	"lwclangd/internal/analysis"
	"lwclangd/internal/model"
)

// This file implements analysis.SyntaxProvider on Snapshot. The provider
// turns the syntactic use-site occurrence facts produced by extract into the
// expression and occurrence shapes the analysis engine consumes for use-site
// navigation, call-arity filtering and local highlights.
//
// Occurrences are per-file facts; a snapshot reads them either from overlay
// facts (open files) or from the store (indexed files). The mapping is pure:
// every analysis.Occurrence carries an Expr so the engine's
// targetFromExprOcc handles identifier, call and member uses uniformly.

// Ensure the provider is always available; it degrades to per-file empty
// results when a file has no occurrence facts.
var _ analysis.SyntaxProvider = (*Snapshot)(nil)
var _ analysis.BaseProvider = (*Snapshot)(nil)

// ExprAt returns the expression covering offset, or false when the offset
// does not fall inside any occurrence span.
func (s *Snapshot) ExprAt(file model.FileID, offset uint32) (analysis.Expr, bool) {
	occ, ok := s.occurrenceAtOffset(file, offset)
	if !ok {
		return analysis.Expr{}, false
	}
	return occurrenceExpr(occ), true
}

// Occurrences returns every recorded use-site occurrence for file. Files
// without occurrence facts return an empty slice.
func (s *Snapshot) Occurrences(file model.FileID) []analysis.Occurrence {
	facts, ok := s.factsForFile(file)
	if !ok {
		return nil
	}
	out := make([]analysis.Occurrence, 0, len(facts.Occurrences))
	for i := range facts.Occurrences {
		out = append(out, analysisOccurrence(&facts.Occurrences[i]))
	}
	return out
}

// Bases exposes the single direct base recorded on a record symbol. The
// extractor stores it in Symbol.Target; unsupported multi/virtual inheritance
// leaves Target zero, so the provider reports no base.
func (s *Snapshot) Bases(file model.FileID, rec model.SymbolID) []model.SymbolID {
	facts, ok := s.factsForFile(file)
	if !ok {
		return nil
	}
	for i := range facts.Symbols {
		sym := &facts.Symbols[i]
		if sym.ID != rec {
			continue
		}
		if sym.Kind != model.SymbolClass && sym.Kind != model.SymbolStruct {
			return nil
		}
		if sym.Target == 0 {
			return nil
		}
		return []model.SymbolID{sym.Target}
	}
	return nil
}

// factsForFile returns the overlay facts for id when present, otherwise the
// indexed facts from the store.
func (s *Snapshot) factsForFile(id model.FileID) (model.FileFacts, bool) {
	if f, ok := s.Overlay(id); ok {
		return f, true
	}
	return s.File(id)
}

// occurrenceAtOffset finds the smallest occurrence span containing offset,
// preferring identifier spans over the enclosing call-site span (which is
// always wider). Ties break on the earlier start for determinism.
func (s *Snapshot) occurrenceAtOffset(file model.FileID, offset uint32) (*model.SymbolOccurrence, bool) {
	facts, ok := s.factsForFile(file)
	if !ok {
		return nil, false
	}
	var best *model.SymbolOccurrence
	for i := range facts.Occurrences {
		occ := &facts.Occurrences[i]
		if !occ.Span.Valid() || !occ.Span.Contains(offset) {
			continue
		}
		if best == nil || betterOccurrence(occ, best) {
			best = occ
		}
	}
	return best, best != nil
}

// betterOccurrence prefers the narrower span; equal spans prefer identifier
// kinds (ident/macro) over the synthetic call-site span.
func betterOccurrence(a, b *model.SymbolOccurrence) bool {
	la, lb := a.Span.Len(), b.Span.Len()
	if la != lb {
		return la < lb
	}
	return occurrenceKindRank(a.Kind) < occurrenceKindRank(b.Kind)
}

func occurrenceKindRank(k model.OccurrenceKind) uint8 {
	switch k {
	case model.OccurrenceIdent, model.OccurrenceMacro:
		return 0
	case model.OccurrenceType:
		return 1
	case model.OccurrenceMember:
		return 2
	default:
		return 3
	}
}

// analysisOccurrence maps one model occurrence into the analysis shape,
// synthesizing the expression the engine expects for each syntactic role.
func analysisOccurrence(occ *model.SymbolOccurrence) analysis.Occurrence {
	out := analysis.Occurrence{
		Span:  occ.Span,
		Name:  occ.Name,
		Kind:  analysisKind(occ.Kind),
		NS:    occ.NS,
		Write: occ.Write,
	}
	if occ.Kind == model.OccurrenceCall {
		// The call span itself does not carry a name; its Expr has the arity
		// so the engine can filter candidates. The callee name lives in the
		// narrower identifier occurrence found inside this span.
		out.Name = ""
		call := callExpr(occ.Args)
		out.Expr = &call
	} else if occ.Name != "" {
		ident := nameExpr(occ.Name)
		out.Expr = &ident
	}
	return out
}

// occurrenceExpr is the expression returned by ExprAt for one occurrence.
func occurrenceExpr(occ *model.SymbolOccurrence) analysis.Expr {
	if occ.Kind == model.OccurrenceCall {
		return callExpr(occ.Args)
	}
	return nameExpr(occ.Name)
}

// nameExpr builds an identifier expression for a named occurrence.
func nameExpr(name string) analysis.Expr {
	return analysis.Expr{Kind: analysis.ExprIdent, Name: name}
}

// callExpr builds a call expression shell carrying only the argument count.
// The callee resolution is driven by the narrower identifier occurrence at
// the same offset, so no child expression is needed here.
func callExpr(args uint16) analysis.Expr {
	e := analysis.Expr{Kind: analysis.ExprCall}
	if args > 0 {
		e.Args = make([]analysis.Expr, args)
	}
	return e
}

func analysisKind(k model.OccurrenceKind) analysis.OccurrenceKind {
	switch k {
	case model.OccurrenceCall:
		return analysis.OccurrenceCall
	case model.OccurrenceType:
		return analysis.OccurrenceType
	case model.OccurrenceMacro:
		return analysis.OccurrenceMacro
	case model.OccurrenceMember:
		return analysis.OccurrenceMember
	default:
		return analysis.OccurrenceIdent
	}
}
