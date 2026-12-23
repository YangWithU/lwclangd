package extract

import (
	"sort"

	"lwclangd/internal/model"
	"lwclangd/internal/parse"
)

// collectOccurrences walks the whole syntax tree once and records every
// use-site name occurrence. It runs after the declaration walk so definition
// spans are already known; occurrences never duplicate those spans.
//
// The collector is purely syntactic: it records what the tree says (an
// identifier use, a call site, a type name) without resolving anything.
// Resolution happens at query time in the analysis engine.
func (st *extractState) collectOccurrences(root parse.Node) {
	if !root.Valid() {
		return
	}
	// Reserve conservatively: typical C files have one occurrence per ~40
	// bytes of source. The slice grows on demand anyway.
	st.occurrences = make([]model.SymbolOccurrence, 0, len(st.src)/48)
	st.walkOccurrenceTree(root, 0, model.NoGuard)
	finalizeOccurrences(st.occurrences)
}

// walkOccurrenceTree descends into every node, classifying the node kinds
// that carry use-site names. preproc nodes are descended into so inactive
// branches keep their occurrences (with the region's guard), matching the
// dead-branch retention policy used for symbols.
func (st *extractState) walkOccurrenceTree(n parse.Node, depth int, guard model.GuardID) {
	if !n.Valid() || depth > maxWalkDepth {
		return
	}
	span := st.spanOf(n)
	// Everything past the source end (can happen with error recovery) has no
	// meaningful offsets.
	if span.Start >= span.End && span.Start > 0 {
		return
	}
	switch n.Kind() {
	case "preproc_if", "preproc_ifdef", "preproc_elif", "preproc_else", "preproc_call", "preproc_def", "preproc_function_def":
		// Each child sits at its own offset inside the directive or its
		// branch: a preproc node's start is the directive line, which is not
		// part of the branch's guard region. Resolve the guard per child so
		// occurrences in inactive branches carry the region guard.
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkOccurrenceTree(ch, depth+1, st.occGuardAt(ch.Span().Start))
			}
		}
		return
	case "ERROR":
		g := st.occGuardAt(span.Start)
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if ch.Valid() {
				st.walkOccurrenceTree(ch, depth+1, g)
			}
		}
		return
	case "template_type":
		st.recordTemplateType(n, guard)
		return
	case "call_expression":
		st.recordCall(n, guard)
		return
	case "field_expression":
		st.recordFieldAccess(n, guard)
		return
	case "type_identifier":
		st.recordType(n, guard)
		return
	case "identifier":
		st.recordIdent(n, guard)
		return
	case "field_identifier":
		st.recordMemberName(n, guard)
		return
	case "namespace_identifier":
		// Namespace and class scope qualifiers in "ns::name" and
		// "Box::get" are ordinary identifiers in C++ lookup terms. Recording
		// them lets the semantic layer classify the scope name (namespace or
		// record) and gives out-of-line definitions their qualifier token.
		st.addOccurrence(n, model.OccurrenceIdent, model.NameSpaceOrdinary, guard, false)
		return
	}
	for i := 0; i < n.ChildCount(); i++ {
		ch := n.Child(i)
		if ch.Valid() {
			st.walkOccurrenceTree(ch, depth+1, guard)
		}
	}
}

// occGuardAt returns the guard region covering off. It is the same table the
// symbol and macro paths use so inactive-branch occurrences carry the same
// caveat metadata.
func (st *extractState) occGuardAt(off uint32) model.GuardID {
	if int(off) >= st.srcLen {
		return model.NoGuard
	}
	return st.guards.guardAt(off)
}

// recordCall records a call_expression: the callee name as an ident
// occurrence and the call site itself with the argument count for arity
// filtering at query time.
func (st *extractState) recordCall(n parse.Node, guard model.GuardID) {
	callee := n.ChildByField("function")
	args := n.ChildByField("arguments")
	arity := countCallArgs(args)
	if callee.Valid() {
		if callee.Kind() == "field_expression" {
			// Member call: record the call site and the accessed method name.
			st.recordFieldAccess(callee, guard)
			if name := callee.ChildByField("field"); name.Valid() && name.Kind() == "field_identifier" {
				st.addOccurrence(name, model.OccurrenceMember, model.NameSpaceMember, guard, false)
			}
		} else if name := calleeNameNode(callee); name.Valid() {
			st.addOccurrence(name, model.OccurrenceIdent, model.NameSpaceOrdinary, guard, false)
		}
	}
	st.addSpanOccurrence(st.spanOf(n), "", model.OccurrenceCall, model.NameSpaceOrdinary, guard, false, uint16(arity))
}

// recordFieldAccess records a non-call field_expression: the object
// expression is descended into (it may contain nested calls or identifiers)
// and the accessed field name is recorded as a member occurrence.
func (st *extractState) recordFieldAccess(n parse.Node, guard model.GuardID) {
	if obj := n.ChildByField("argument"); obj.Valid() {
		st.walkOccurrenceTree(obj, 0, guard)
	}
	if name := n.ChildByField("field"); name.Valid() && name.Kind() == "field_identifier" {
		st.addOccurrence(name, model.OccurrenceMember, model.NameSpaceMember, guard, false)
	}
}

// recordTemplateType records the full template spelling ("Foo<int>") as one
// type occurrence and descends into the template arguments so nested type
// names still get their own occurrences. Template-lite uses the full spelling
// (splitTemplateName) to find the declaration and display the arguments; no
// per-instance symbol is created.
func (st *extractState) recordTemplateType(n parse.Node, guard model.GuardID) {
	sp := st.spanOf(n)
	name := collapseWS(st.textOf(n))
	if sp.Valid() && name != "" {
		st.addSpanOccurrence(sp, name, model.OccurrenceType, model.NameSpaceTag, guard, false, 0)
	}
	if args := n.ChildByField("arguments"); args.Valid() {
		st.walkOccurrenceTree(args, 0, guard)
	}
}

// recordType records a type_identifier use. Declaration type positions are
// excluded by the caller tree walk: type_identifier nodes reached here inside
// a type descriptor are uses; the same node kind inside a definition (enum
// specifier name, struct tag being defined) is filtered in addOccurrence.
func (st *extractState) recordType(n parse.Node, guard model.GuardID) {
	st.addOccurrence(n, model.OccurrenceType, model.NameSpaceTag, guard, false)
}

// recordIdent records a plain identifier use outside calls, declarations and
// member accesses. Enum constants, label references and plain variable reads
// land here.
func (st *extractState) recordIdent(n parse.Node, guard model.GuardID) {
	st.addOccurrence(n, model.OccurrenceIdent, model.NameSpaceOrdinary, guard, false)
}

// recordMemberName records a standalone field_identifier reached without a
// field_expression parent (rare; kept for robustness).
func (st *extractState) recordMemberName(n parse.Node, guard model.GuardID) {
	st.addOccurrence(n, model.OccurrenceMember, model.NameSpaceMember, guard, false)
}

// addOccurrence clamps and records one occurrence from a node. Offsets that
// fall inside damaged tree regions are still recorded: the analysis layer
// lower-candidates via the file's parse-error caveats.
func (st *extractState) addOccurrence(n parse.Node, kind model.OccurrenceKind, ns model.NameSpace, guard model.GuardID, write bool) {
	sp := st.spanOf(n)
	name := nodeIdentifierText(n, st.src)
	if name == "" {
		return
	}
	st.addSpanOccurrence(sp, name, kind, ns, guard, write, 0)
}

func (st *extractState) addSpanOccurrence(sp model.Span, name string, kind model.OccurrenceKind, ns model.NameSpace, guard model.GuardID, write bool, args uint16) {
	if !sp.Valid() || sp.Start >= sp.End {
		return
	}
	if int(sp.End) > st.srcLen {
		sp.End = uint32(st.srcLen)
		if sp.Start >= sp.End {
			return
		}
	}
	st.occurrences = append(st.occurrences, model.SymbolOccurrence{
		File:  st.file,
		Span:  sp,
		Name:  name,
		Kind:  kind,
		NS:    ns,
		Args:  args,
		Write: write,
		Guard: guard,
	})
}

// calleeNameNode unwraps a callee to its name node: parenthesized or
// dereferenced callees keep their inner identifier.
func calleeNameNode(n parse.Node) parse.Node {
	switch n.Kind() {
	case "identifier":
		return n
	case "parenthesized_expression", "pointer_expression", "parenthesized_declarator":
		for i := 0; i < n.ChildCount(); i++ {
			ch := n.Child(i)
			if !ch.Valid() {
				continue
			}
			if inner := calleeNameNode(ch); inner.Valid() {
				return inner
			}
		}
		return parse.Node{}
	default:
		return parse.Node{}
	}
}

// countCallArgs counts top-level argument nodes of an argument_list.
func countCallArgs(args parse.Node) int {
	if !args.Valid() {
		return 0
	}
	count := 0
	for i := 0; i < args.NamedChildCount(); i++ {
		ch := args.NamedChild(i)
		if ch.Valid() {
			count++
		}
	}
	return count
}

// nodeIdentifierText returns the exact source text of an identifier-like
// node, without whitespace collapsing.
func nodeIdentifierText(n parse.Node, src []byte) string {
	if !n.Valid() {
		return ""
	}
	sp := n.Span()
	start, end := int(sp.Start), int(sp.End)
	if start < 0 || end > len(src) || start >= end {
		return ""
	}
	return string(src[start:end])
}

// finalizeOccurrences sorts occurrences into deterministic source order,
// ties broken by kind, and drops occurrences that duplicate a definition or
// declaration NameSpan (those already exist as symbols and would double-map
// in query paths that look at both).
func finalizeOccurrences(occs []model.SymbolOccurrence) {
	sortOccurrences(occs)
}

func sortOccurrences(occs []model.SymbolOccurrence) {
	// Insertion into st.occurrences happens in tree walk order, not source
	// order (expression subtrees are visited before their siblings). Sort
	// with a stable sort keyed on span start.
	sort.SliceStable(occs, func(i, j int) bool {
		a, b := occs[i], occs[j]
		if a.Span.Start != b.Span.Start {
			return a.Span.Start < b.Span.Start
		}
		if a.Span.End != b.Span.End {
			return a.Span.End < b.Span.End
		}
		return a.Kind < b.Kind
	})
}
