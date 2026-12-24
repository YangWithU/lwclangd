package macroexpand

import (
	"fmt"
	"strings"
)

// substitute builds the replacement list of one macro expansion.
//
// Parameters used next to ## are inserted unexpanded (with a placemarker for
// an empty argument), parameters used with # are stringized unexpanded, and
// other parameters are prescanned. The body's own # and ## tokens are marked as
// operators; # and ## tokens that arrive through an argument are ordinary
// tokens and must not become operators.
func (e *expander) substitute(prep *preparedDef, nameTok Token, args []argState, baseDepth int, hs *hideSet) ([]Token, error) {
	body := prep.body
	out := make([]Token, 0, len(body))
	for i := 0; i < len(body); i++ {
		t := body[i]
		if prep.functionLike && t.Kind == KindPunct && t.Text == "#" {
			idx := prep.paramIndex[body[i+1].Text]
			str := stringize(args[idx].raw)
			str.Space = t.Space
			out = append(out, str)
			i++
			continue
		}
		if t.Kind == KindIdent {
			if idx, ok := prep.paramIndex[t.Text]; ok {
				if isPasteToken(body, i-1) || isPasteToken(body, i+1) {
					raw := args[idx].raw
					if len(raw) == 0 {
						out = append(out, Token{Kind: kindPlacemarker, Space: t.Space})
						continue
					}
					for j, a := range raw {
						cp := a
						cp.pasteOp = false
						if j == 0 {
							cp.Space = t.Space
						}
						out = append(out, cp)
					}
					continue
				}
				expanded, err := e.prescanArg(args, idx, baseDepth)
				if err != nil {
					return nil, err
				}
				if len(expanded) == 0 {
					continue
				}
				for j, a := range expanded {
					cp := a
					cp.pasteOp = false
					if j == 0 {
						cp.Space = t.Space
					}
					out = append(out, cp)
				}
				continue
			}
		}
		if t.Kind == KindPunct && t.Text == "##" {
			cp := t
			cp.pasteOp = true
			out = append(out, cp)
			continue
		}
		cp := t
		cp.pasteOp = false
		out = append(out, cp)
	}
	return e.pasteAll(out, hs)
}

func isPasteToken(body []Token, i int) bool {
	if i < 0 || i >= len(body) {
		return false
	}
	return body[i].Kind == KindPunct && body[i].Text == "##"
}

func (e *expander) prescanArg(args []argState, idx, baseDepth int) ([]Token, error) {
	a := &args[idx]
	if a.expandedDone {
		return a.expanded, nil
	}
	expanded, err := e.expandSequence(a.raw, baseDepth)
	if err != nil {
		return nil, err
	}
	a.expanded = expanded
	a.expandedDone = true
	return expanded, nil
}

func (e *expander) pasteAll(tokens []Token, hs *hideSet) ([]Token, error) {
	out := make([]Token, 0, len(tokens))
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		if !t.pasteOp {
			out = append(out, t)
			continue
		}
		if len(out) == 0 {
			return nil, &stopError{status: StatusUnavailable, reason: "## must not appear at the start of a replacement list"}
		}
		if i+1 >= len(tokens) {
			return nil, &stopError{status: StatusUnavailable, reason: "## must not appear at the end of a replacement list"}
		}
		right := tokens[i+1]
		if right.pasteOp {
			return nil, &stopError{status: StatusUnavailable, reason: "consecutive ## operators are not allowed"}
		}
		pasted, err := e.paste(out[len(out)-1], right)
		if err != nil {
			return nil, err
		}
		out[len(out)-1] = pasted
		i++
	}
	filtered := make([]Token, 0, len(out))
	for _, t := range out {
		if t.Kind == kindPlacemarker {
			continue
		}
		filtered = append(filtered, t)
	}
	for i := range filtered {
		filtered[i].hide = e.sets.union(filtered[i].hide, hs)
	}
	return filtered, nil
}

func (e *expander) paste(left, right Token) (Token, error) {
	if left.Kind == kindPlacemarker {
		if right.Kind == kindPlacemarker {
			return Token{Kind: kindPlacemarker, Space: left.Space}, nil
		}
		right.Space = left.Space
		right.hide = e.sets.union(left.hide, right.hide)
		return right, nil
	}
	if right.Kind == kindPlacemarker {
		return left, nil
	}
	text := left.Text + right.Text
	toks := Tokenize(text)
	if len(toks) != 1 || toks[0].Text != text {
		return Token{}, &stopError{
			status: StatusUnavailable,
			reason: fmt.Sprintf("invalid token paste of %q and %q", left.Text, right.Text),
		}
	}
	return Token{
		Kind:  toks[0].Kind,
		Text:  toks[0].Text,
		Space: left.Space,
		hide:  e.sets.union(left.hide, right.hide),
	}, nil
}

// stringize implements the # operator. Whitespace between argument tokens is
// collapsed to one space and leading and trailing whitespace is ignored.
// Following C11 6.10.3.2, a backslash and double quote inside a string or
// character literal token are escaped; other tokens retain their spelling.
func stringize(tokens []Token) Token {
	var b strings.Builder
	b.WriteByte('"')
	for i, t := range tokens {
		if i > 0 && t.Space {
			b.WriteByte(' ')
		}
		escape := t.Kind == KindString || t.Kind == KindChar
		for k := 0; k < len(t.Text); k++ {
			c := t.Text[k]
			if escape && (c == '\\' || c == '"') {
				b.WriteByte('\\')
			}
			b.WriteByte(c)
		}
	}
	b.WriteByte('"')
	return Token{Kind: KindString, Text: b.String()}
}
