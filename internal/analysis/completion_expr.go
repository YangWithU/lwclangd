package analysis

import (
	"strings"

	"lwclangd/internal/model"
)

// parseTextExprLeft parses the expression immediately to the left of end by
// scanning backwards. It is the text counterpart of the syntax provider's
// expression tree and is used for completion receivers and signature callees.
func parseTextExprLeft(src []byte, end int) (Expr, int, bool) {
	if end < 0 {
		return Expr{}, 0, false
	}
	if end > len(src) {
		end = len(src)
	}
	pos := skipSpaceLeft(src, end)
	if pos <= 0 {
		return Expr{}, 0, false
	}
	expr, start, ok := parsePrimaryLeft(src, pos)
	if !ok {
		return Expr{}, 0, false
	}
	expr, start, ok = parsePostfixLeft(src, expr, start, pos)
	if !ok {
		return Expr{}, 0, false
	}
	for {
		p := skipSpaceLeft(src, start)
		if p <= 0 {
			break
		}
		c := src[p-1]
		if c != '*' && c != '&' {
			break
		}
		prev := skipSpaceLeft(src, p-1)
		if prev > 0 && (isIdentPart(src[prev-1]) || src[prev-1] == ')' || src[prev-1] == ']') {
			break
		}
		child, cstart, ok := parseTextExprLeft(src, p-1)
		if !ok {
			break
		}
		kind := ExprDeref
		if c == '&' {
			kind = ExprAddr
		}
		expr = Expr{Kind: kind, Child: &child, Span: model.Span{Start: uint32(cstart), End: uint32(end)}}
		start = cstart
	}
	return expr, start, true
}

func parsePostfixLeft(src []byte, expr Expr, start, end int) (Expr, int, bool) {
	// The primary just parsed is the member name of a trailing '.'/'->' chain;
	// recurse on the receiver to its left.
	for {
		p := skipSpaceLeft(src, start)
		if p >= 2 && src[p-2] == '-' && src[p-1] == '>' {
			child, cstart, ok := parseTextExprLeft(src, p-2)
			if !ok {
				return Expr{}, 0, false
			}
			name := exprMemberName(expr)
			if name == "" {
				return Expr{}, 0, false
			}
			expr = Expr{Kind: ExprMember, Name: name, Arrow: true, Child: &child,
				Span: model.Span{Start: uint32(cstart), End: uint32(end)}}
			start = cstart
			continue
		}
		if p >= 1 && src[p-1] == '.' {
			child, cstart, ok := parseTextExprLeft(src, p-1)
			if !ok {
				return Expr{}, 0, false
			}
			name := exprMemberName(expr)
			if name == "" {
				return Expr{}, 0, false
			}
			expr = Expr{Kind: ExprMember, Name: name, Child: &child,
				Span: model.Span{Start: uint32(cstart), End: uint32(end)}}
			start = cstart
			continue
		}
		break
	}
	return expr, start, true
}

func exprMemberName(e Expr) string {
	if e.Kind == ExprIdent {
		return e.Name
	}
	return ""
}

func parsePrimaryLeft(src []byte, pos int) (Expr, int, bool) {
	pos = skipSpaceLeft(src, pos)
	if pos <= 0 {
		return Expr{}, 0, false
	}
	c := src[pos-1]
	if isIdentPart(c) {
		start := pos - 1
		for start > 0 && isIdentPart(src[start-1]) {
			start--
		}
		name := string(src[start:pos])
		kind := ExprIdent
		if name == "this" {
			kind = ExprThis
		}
		return Expr{Kind: kind, Name: name, Span: model.Span{Start: uint32(start), End: uint32(pos)}}, start, true
	}
	switch c {
	case ')':
		open, ok := matchDelimBack(src, pos-1, '(', ')')
		if !ok {
			return Expr{}, 0, false
		}
		before := skipSpaceLeft(src, open)
		if before > 0 && (isIdentPart(src[before-1]) || src[before-1] == ')' || src[before-1] == ']' || src[before-1] == '>') {
			callee, cstart, ok := parseTextExprLeft(src, before)
			if !ok {
				return Expr{}, 0, false
			}
			if callee.Kind == ExprIdent && isControlKeyword(callee.Name) {
				return Expr{}, 0, false
			}
			args := parseTextCallArgs(src, open+1, pos-1)
			return Expr{Kind: ExprCall, Child: &callee, Args: args,
				Span: model.Span{Start: uint32(cstart), End: uint32(pos)}}, cstart, true
		}
		inner, _, ok := parseTextExprLeft(src, pos-1)
		if !ok {
			return Expr{}, 0, false
		}
		return Expr{Kind: ExprParen, Child: &inner,
			Span: model.Span{Start: uint32(open), End: uint32(pos)}}, open, true
	case ']':
		open, ok := matchDelimBack(src, pos-1, '[', ']')
		if !ok {
			return Expr{}, 0, false
		}
		index, _, idxOK := parseTextExprLeft(src, pos-1)
		if !idxOK {
			index = Expr{Kind: ExprUnknown}
		}
		base, bstart, ok := parseTextExprLeft(src, open)
		if !ok {
			return Expr{}, 0, false
		}
		return Expr{Kind: ExprSubscript, Child: &base, Index: &index,
			Span: model.Span{Start: uint32(bstart), End: uint32(pos)}}, bstart, true
	case '"', '\'':
		start := matchStringStartBack(src, pos-1, c)
		return Expr{Kind: ExprLiteral, Type: builtinType("char"),
			Span: model.Span{Start: uint32(start), End: uint32(pos)}}, start, true
	case '*', '&':
		child, cstart, ok := parseTextExprLeft(src, pos-1)
		if !ok {
			return Expr{}, 0, false
		}
		kind := ExprDeref
		if c == '&' {
			kind = ExprAddr
		}
		return Expr{Kind: kind, Child: &child,
			Span: model.Span{Start: uint32(cstart), End: uint32(pos)}}, cstart, true
	}
	if c >= '0' && c <= '9' {
		start := pos - 1
		for start > 0 {
			p := src[start-1]
			if isIdentPart(p) || p == '.' {
				start--
				continue
			}
			break
		}
		return Expr{Kind: ExprLiteral, Type: builtinType("int"),
			Span: model.Span{Start: uint32(start), End: uint32(pos)}}, start, true
	}
	return Expr{}, 0, false
}

func builtinType(name string) model.Type {
	return model.Type{Kind: model.TBuiltin, Name: name}
}

func matchDelimBack(src []byte, closeIdx int, open, close byte) (int, bool) {
	depth := 0
	for i := closeIdx; i >= 0; i-- {
		switch src[i] {
		case close:
			depth++
		case open:
			depth--
			if depth == 0 {
				return i, true
			}
		}
	}
	return 0, false
}

func matchStringStartBack(src []byte, end int, quote byte) int {
	for i := end - 1; i >= 0; i-- {
		if src[i] == quote && (i == 0 || src[i-1] != '\\') {
			return i
		}
	}
	return end
}

func parseTextCallArgs(src []byte, from, to int) []Expr {
	if from < 0 {
		from = 0
	}
	if to > len(src) {
		to = len(src)
	}
	if from >= to {
		return nil
	}
	var args []Expr
	depth := 0
	start := from
	add := func(end int) {
		seg := strings.TrimSpace(string(src[start:end]))
		if seg == "" {
			start = end + 1
			return
		}
		if e, _, ok := parseTextExprLeft(src, end); ok {
			args = append(args, e)
		} else {
			args = append(args, Expr{Kind: ExprUnknown})
		}
		start = end + 1
	}
	for i := from; i < to; i++ {
		switch src[i] {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				add(i)
			}
		}
	}
	if start < to {
		add(to)
	}
	return args
}

// receiverRecord resolves the record that supplies members for a receiver
// type. It mirrors the receiver half of resolveMember without performing a
// by-name member lookup.
func (r *typeResolver) receiverRecord(recvType model.Type, arrow bool, offset uint32) (model.Symbol, bool) {
	cur, viaTypedef, why, _ := r.resolveCoreType(recvType, offset)
	_ = viaTypedef
	if why != model.UnknownNone {
		if arrow && cur.Kind == model.TNamed {
			if pointee, ok := r.smartPointerPointee(cur, nil, offset); ok {
				if rec, ok := r.recordForNamed(pointee, offset); ok && isRecordKind(rec.Kind) {
					return rec, true
				}
			}
		}
		return model.Symbol{}, false
	}
	switch cur.Kind {
	case model.TReference:
		cur = typeOrUnknown(cur.Elem)
	case model.TUnknown:
		return model.Symbol{}, false
	}
	if arrow {
		switch cur.Kind {
		case model.TPointer, model.TArray:
			elem, _, why, _ := r.resolveCoreType(typeOrUnknown(cur.Elem), offset)
			if why != model.UnknownNone {
				return model.Symbol{}, false
			}
			if elem.Kind == model.TPointer {
				return model.Symbol{}, false
			}
			cur = elem
		case model.TNamed:
			recSym, ok := r.recordForNamed(cur, offset)
			if !ok {
				if pointee, ok := r.smartPointerPointee(cur, nil, offset); ok {
					cur = pointee
					break
				}
				return model.Symbol{}, false
			}
			if isRecordKind(recSym.Kind) {
				if pointee, ok := r.smartPointerPointee(cur, &recSym, offset); ok {
					cur = pointee
					break
				}
				return model.Symbol{}, false
			}
			return model.Symbol{}, false
		default:
			return model.Symbol{}, false
		}
	} else {
		switch cur.Kind {
		case model.TPointer:
			return model.Symbol{}, false
		case model.TNamed:
		default:
			return model.Symbol{}, false
		}
	}
	rec, ok := r.recordForNamed(cur, offset)
	if !ok || !isRecordKind(rec.Kind) {
		return model.Symbol{}, false
	}
	return rec, true
}

// enumerateMembers lists all members of rec: direct members, anonymous-member
// expansions and the single-inheritance base chain. It is the list all variant
// of memberSymbols.
func (r *typeResolver) enumerateMembers(rec model.Symbol, offset uint32) []model.Symbol {
	var out []model.Symbol
	visited := make(map[model.SymbolID]bool)
	var walk func(model.Symbol, int)
	walk = func(cur model.Symbol, depth int) {
		if visited[cur.ID] || depth > maxMemberChainDepth {
			return
		}
		visited[cur.ID] = true
		members := r.env.memberSymbols(cur, "")
		for _, m := range members {
			if m.Name != "" {
				out = append(out, m)
			}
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
			walk(anonRec, depth+1)
		}
		for _, base := range r.env.baseRecords(cur) {
			walk(base, depth+1)
		}
	}
	walk(rec, 0)
	return dedupeSymbols(out)
}
