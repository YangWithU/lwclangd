package macroexpand

import "strings"

// Kind is the category of a preprocessing token.
type Kind uint8

const (
	// KindInvalid is the zero Kind. It never appears in a token produced by
	// Tokenize or in a Result.
	KindInvalid Kind = iota
	// KindIdent is an identifier, including universal character names and
	// non-ASCII source characters.
	KindIdent
	// KindNumber is a preprocessing number (pp-number).
	KindNumber
	// KindString is a string literal, optionally with an L, u, U or u8 prefix.
	KindString
	// KindChar is a character constant, optionally prefixed.
	KindChar
	// KindPunct is a punctuator.
	KindPunct
)

// kindPlacemarker is an internal token kind used while a replacement list is
// built for ##. Placemarkers are removed before expansion continues.
const kindPlacemarker Kind = 0xff

// String returns a short name for the kind.
func (k Kind) String() string {
	switch k {
	case KindIdent:
		return "ident"
	case KindNumber:
		return "number"
	case KindString:
		return "string"
	case KindChar:
		return "char"
	case KindPunct:
		return "punct"
	case kindPlacemarker:
		return "placemarker"
	default:
		return "invalid"
	}
}

// Token is one preprocessing token.
//
// Space reports whether whitespace (including a comment) preceded the token.
// Render uses it to reproduce safe spacing. The hide-set and paste-operator
// fields are internal and are not exposed; Tokens returned by Expand are safe
// to render and compare.
type Token struct {
	Kind  Kind
	Text  string
	Space bool

	hide    *hideSet
	pasteOp bool
}

// Tokenize splits src into preprocessing tokens.
//
// Line continuations (backslash followed by a newline) are spliced first.
// Comments are treated as whitespace, so they never become tokens. String and
// character literals, including L, u, U and u8 prefixes, are kept as single
// tokens and are not inspected for identifiers. An unterminated literal ends
// at an unescaped newline or at the end of src.
//
// Tokenize is pure and deterministic.
func Tokenize(src string) []Token {
	src = spliceLines(src)
	var out []Token
	space := false
	for i := 0; i < len(src); {
		c := src[i]
		if isWhite(c) {
			space = true
			i++
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' && src[i] != '\r' {
					i++
				}
				space = true
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < len(src) {
					i += 2
				} else {
					i = len(src)
				}
				space = true
				continue
			}
		}
		if prefix := literalPrefixLen(src, i); prefix > 0 {
			start := i
			quote := i + prefix
			i = scanQuoted(src, quote)
			kind := KindChar
			if src[quote] == '"' {
				kind = KindString
			}
			out = append(out, Token{Kind: kind, Text: src[start:i], Space: space})
			space = false
			continue
		}
		if c == '"' || c == '\'' {
			start := i
			i = scanQuoted(src, i)
			kind := KindChar
			if c == '"' {
				kind = KindString
			}
			out = append(out, Token{Kind: kind, Text: src[start:i], Space: space})
			space = false
			continue
		}
		if next, ok := scanIdent(src, i); ok {
			out = append(out, Token{Kind: KindIdent, Text: src[i:next], Space: space})
			i = next
			space = false
			continue
		}
		if isDigit(c) || (c == '.' && i+1 < len(src) && isDigit(src[i+1])) {
			next := scanNumber(src, i)
			out = append(out, Token{Kind: KindNumber, Text: src[i:next], Space: space})
			i = next
			space = false
			continue
		}
		n := punctLen(src[i:])
		out = append(out, Token{Kind: KindPunct, Text: src[i : i+n], Space: space})
		i += n
		space = false
	}
	return out
}

// Render joins tokens into a string that preserves their token boundaries.
//
// It uses the recorded Space flags and inserts an extra space only when joining
// two tokens directly would change tokenization, for example between two '+'
// tokens, a 'L' identifier and a string literal, or the dots of an ellipsis.
// An unterminated string or character literal is followed by a newline when
// another token follows, because a space cannot terminate such a token.
// Rendering is deterministic and never produces a leading or trailing space.
func Render(tokens []Token) string {
	var b strings.Builder
	run := make([]Token, 0, 4)
	havePrev := false
	prevOpen := false
	for _, t := range tokens {
		if t.Kind == kindPlacemarker {
			continue
		}
		sep := byte(0)
		if havePrev {
			switch {
			case prevOpen:
				// A space cannot terminate an unterminated literal token; a
				// newline can, and preserves the token boundary.
				sep = '\n'
			case t.Space || !safeJoin(run, t):
				sep = ' '
			}
		}
		if sep != 0 {
			b.WriteByte(sep)
			run = run[:0]
		}
		b.WriteString(t.Text)
		run = append(run, t)
		if len(run) > 3 {
			run = run[len(run)-3:]
		}
		prevOpen = isUnterminatedLiteral(t)
		havePrev = true
	}
	return b.String()
}

func isUnterminatedLiteral(t Token) bool {
	if t.Kind != KindString && t.Kind != KindChar {
		return false
	}
	prefix := literalPrefixLen(t.Text, 0)
	if prefix >= len(t.Text) {
		return true
	}
	end, closed := scanQuotedState(t.Text, prefix)
	return !closed || end != len(t.Text)
}

// safeJoin reports whether next can be appended directly to run without
// changing tokenization. run holds at most the last three tokens joined without
// a space. Merges that span more than two tokens are possible for punctuators
// (for example "." + "." + "." could become "..."), so punctuation runs are
// checked as a window.
func safeJoin(run []Token, next Token) bool {
	if len(run) == 0 {
		return true
	}
	prev := run[len(run)-1]
	if prev.Kind == KindPunct && next.Kind == KindPunct {
		var window [4]Token
		n := copy(window[:], run)
		window[n] = next
		return sameTokens(Tokenize(concatText(window[:n+1])), window[:n+1])
	}
	var pair [2]Token
	pair[0], pair[1] = prev, next
	return sameTokens(Tokenize(prev.Text+next.Text), pair[:])
}

func sameTokens(got, want []Token) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if got[i].Kind != want[i].Kind || got[i].Text != want[i].Text {
			return false
		}
	}
	return true
}

func concatText(tokens []Token) string {
	if len(tokens) == 1 {
		return tokens[0].Text
	}
	size := 0
	for _, t := range tokens {
		size += len(t.Text)
	}
	var b strings.Builder
	b.Grow(size)
	for _, t := range tokens {
		b.WriteString(t.Text)
	}
	return b.String()
}

func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	tokens := Tokenize(s)
	return len(tokens) == 1 && tokens[0].Kind == KindIdent && tokens[0].Text == s
}

// spliceLines removes backslash-newline pairs. LF and CRLF line endings are
// spliced; a lone CR is treated as whitespace rather than as a line ending,
// matching the common C preprocessor behavior.
func spliceLines(src string) string {
	if !strings.Contains(src, "\\\n") && !strings.Contains(src, "\\\r\n") {
		return src
	}
	var b strings.Builder
	b.Grow(len(src))
	for i := 0; i < len(src); i++ {
		if src[i] != '\\' {
			b.WriteByte(src[i])
			continue
		}
		if i+1 < len(src) && src[i+1] == '\n' {
			i++
			continue
		}
		if i+2 < len(src) && src[i+1] == '\r' && src[i+2] == '\n' {
			i += 2
			continue
		}
		b.WriteByte(src[i])
	}
	return b.String()
}

func literalPrefixLen(src string, i int) int {
	if i+2 < len(src) && src[i] == 'u' && src[i+1] == '8' && (src[i+2] == '"' || src[i+2] == '\'') {
		return 2
	}
	if i+1 < len(src) && (src[i] == 'L' || src[i] == 'u' || src[i] == 'U') && (src[i+1] == '"' || src[i+1] == '\'') {
		return 1
	}
	return 0
}

// scanQuotedState scans a string or character literal starting at its opening
// quote. It returns the index just past the closing quote and true when the
// literal is closed. An unescaped newline or the end of src ends an unterminated
// literal; the returned index is the newline position or len(src), and closed
// is false.
func scanQuotedState(src string, quote int) (int, bool) {
	q := src[quote]
	i := quote + 1
	for i < len(src) {
		c := src[i]
		if c == '\\' {
			i += 2
			if i > len(src) {
				i = len(src)
			}
			continue
		}
		if c == q {
			return i + 1, true
		}
		if c == '\n' || c == '\r' {
			return i, false
		}
		i++
	}
	return i, false
}

func scanQuoted(src string, quote int) int {
	end, _ := scanQuotedState(src, quote)
	return end
}

func scanIdent(src string, i int) (int, bool) {
	next, ok := identStart(src, i)
	if !ok {
		return 0, false
	}
	for {
		part, ok := identPart(src, next)
		if !ok {
			return next, true
		}
		next = part
	}
}

func identStart(src string, i int) (int, bool) {
	if i >= len(src) {
		return 0, false
	}
	c := src[i]
	if c == '_' || c == '$' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80 {
		return i + 1, true
	}
	if c == '\\' {
		if n := ucnLen(src, i); n > 0 {
			return i + n, true
		}
	}
	return 0, false
}

func identPart(src string, i int) (int, bool) {
	if i < len(src) && isDigit(src[i]) {
		return i + 1, true
	}
	return identStart(src, i)
}

func ucnLen(src string, i int) int {
	if i+1 >= len(src) || src[i] != '\\' {
		return 0
	}
	want := 0
	switch src[i+1] {
	case 'u':
		want = 4
	case 'U':
		want = 8
	default:
		return 0
	}
	if i+2+want > len(src) {
		return 0
	}
	for j := i + 2; j < i+2+want; j++ {
		if !isHex(src[j]) {
			return 0
		}
	}
	return 2 + want
}

func scanNumber(src string, i int) int {
	for i < len(src) {
		c := src[i]
		if isDigit(c) || c == '.' {
			i++
			continue
		}
		next, ok := identStart(src, i)
		if !ok {
			break
		}
		i = next
		if c == 'e' || c == 'E' || c == 'p' || c == 'P' {
			if i < len(src) && (src[i] == '+' || src[i] == '-') {
				i++
			}
		}
	}
	return i
}

// punctLen returns the length of the longest punctuator at the start of s.
// Digraphs are recognized, and longest-match ordering matters for operators
// such as <<=, >>=, ..., ## and %:%:.
func punctLen(s string) int {
	if len(s) == 0 {
		return 1
	}
	switch s[0] {
	case '%':
		if strings.HasPrefix(s, "%:%:") {
			return 4
		}
		if len(s) >= 2 && (s[1] == ':' || s[1] == '>') {
			return 2
		}
	case '<':
		if strings.HasPrefix(s, "<<=") {
			return 3
		}
		if len(s) >= 2 {
			switch s[1] {
			case '<', '=', ':', '%':
				return 2
			}
		}
	case '>':
		if strings.HasPrefix(s, ">>=") {
			return 3
		}
		if len(s) >= 2 && (s[1] == '>' || s[1] == '=') {
			return 2
		}
	case '&':
		if len(s) >= 2 && (s[1] == '&' || s[1] == '=') {
			return 2
		}
	case '|':
		if len(s) >= 2 && (s[1] == '|' || s[1] == '=') {
			return 2
		}
	case '+':
		if len(s) >= 2 && (s[1] == '+' || s[1] == '=') {
			return 2
		}
	case '-':
		if len(s) >= 2 && (s[1] == '-' || s[1] == '=' || s[1] == '>') {
			return 2
		}
	case '*':
		if len(s) >= 2 && s[1] == '=' {
			return 2
		}
	case '/':
		if len(s) >= 2 && s[1] == '=' {
			return 2
		}
	case '^':
		if len(s) >= 2 && s[1] == '=' {
			return 2
		}
	case '!':
		if len(s) >= 2 && s[1] == '=' {
			return 2
		}
	case '=':
		if len(s) >= 2 && s[1] == '=' {
			return 2
		}
	case '#':
		if len(s) >= 2 && s[1] == '#' {
			return 2
		}
	case ':':
		if len(s) >= 2 && s[1] == '>' {
			return 2
		}
	case '.':
		if strings.HasPrefix(s, "...") {
			return 3
		}
	}
	return 1
}

func isWhite(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func isDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isHex(c byte) bool {
	return isDigit(c) || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}
