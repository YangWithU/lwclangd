package analysis

import "strings"

type lexStateAt struct {
	inBlockComment bool
	inLineComment  bool
	inString       bool
	quote          byte
	lineStart      int
}

// scanLexState scans src up to offset and reports whether the cursor is inside
// a comment or a string literal at that point.
func scanLexState(src []byte, offset int) lexStateAt {
	st := lexStateAt{}
	for i := 0; i < offset; {
		c := src[i]
		if st.inBlockComment {
			if c == '*' && i+1 < offset && src[i+1] == '/' {
				st.inBlockComment = false
				i += 2
				continue
			}
			i++
			continue
		}
		if st.inLineComment {
			if c == '\n' {
				st.inLineComment = false
				st.lineStart = i + 1
			}
			i++
			continue
		}
		if st.inString {
			if c == '\\' {
				i += 2
				continue
			}
			if c == st.quote {
				st.inString = false
			}
			if c == '\n' {
				st.inString = false
			}
			i++
			continue
		}
		if c == '/' && i+1 < offset && src[i+1] == '/' {
			st.inLineComment = true
			i += 2
			continue
		}
		if c == '/' && i+1 < offset && src[i+1] == '*' {
			st.inBlockComment = true
			i += 2
			continue
		}
		if c == '"' || c == '\'' {
			st.inString = true
			st.quote = c
			i++
			continue
		}
		if c == '\n' {
			st.lineStart = i + 1
		}
		i++
	}
	return st
}

type preprocLine struct {
	active     bool
	directive  string
	dirStart   int
	dirEnd     int
	argStart   int
	nameStart  int
	nameEnd    int
	quote      int
	closeQuote int
	angled     bool
	lineStart  int
	lineEnd    int
}

// scanPreprocLine parses one physical directive line. It is intentionally
// line based: preprocessor directives (and their replacement lists) are what
// C6 excludes, and incomplete tokens never need a tree node.
func scanPreprocLine(src []byte, lineStart int) preprocLine {
	info := preprocLine{quote: -1, closeQuote: -1, nameStart: -1, nameEnd: -1, lineStart: lineStart}
	if lineStart < 0 || lineStart > len(src) {
		return info
	}
	lineEnd := lineStart
	for lineEnd < len(src) && src[lineEnd] != '\n' {
		lineEnd++
	}
	info.lineEnd = lineEnd
	i := lineStart
	for i < lineEnd && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	if i >= lineEnd || src[i] != '#' {
		return info
	}
	i++
	for i < lineEnd && (src[i] == ' ' || src[i] == '\t') {
		i++
	}
	info.dirStart = i
	for i < lineEnd && isIdentPart(src[i]) {
		i++
	}
	info.dirEnd = i
	info.directive = string(src[info.dirStart:info.dirEnd])
	info.active = info.directive != ""
	if !info.active {
		return info
	}
	info.argStart = i
	for info.argStart < lineEnd && (src[info.argStart] == ' ' || src[info.argStart] == '\t') {
		info.argStart++
	}
	if info.directive == "include" || info.directive == "include_next" {
		for q := info.argStart; q < lineEnd; q++ {
			if src[q] == '"' || src[q] == '<' {
				info.quote = q
				info.angled = src[q] == '<'
				break
			}
		}
		if info.quote >= 0 {
			closeChar := byte('"')
			if info.angled {
				closeChar = '>'
			}
			for j := info.quote + 1; j < lineEnd; j++ {
				if src[j] == closeChar {
					info.closeQuote = j
					break
				}
			}
		}
		return info
	}
	if info.directive == "define" || info.directive == "undef" {
		if info.argStart >= lineEnd {
			info.nameStart = info.argStart
			info.nameEnd = info.argStart
			return info
		}
		info.nameStart = info.argStart
		i = info.argStart
		for i < lineEnd && isIdentPart(src[i]) {
			i++
		}
		info.nameEnd = i
	}
	return info
}

func isIdentPart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func identifierPrefixLeft(src []byte, offset int) (string, int) {
	if offset > len(src) {
		offset = len(src)
	}
	i := offset
	for i > 0 && isIdentPart(src[i-1]) {
		i--
	}
	return string(src[i:offset]), i
}

func skipSpaceLeft(src []byte, pos int) int {
	if pos > len(src) {
		pos = len(src)
	}
	for pos > 0 && isCSpace(src[pos-1]) {
		pos--
	}
	return pos
}

// classifyCompletionContext implements the C6 -> C3 -> C4 -> C1 -> C5 -> C2
// priority chain. It only looks at bytes, because an incomplete token's
// tree-sitter node may be MISSING with an empty span.
func classifyCompletionContext(src []byte, offset int) completionContext {
	if offset < 0 {
		offset = 0
	}
	if offset > len(src) {
		offset = len(src)
	}
	lex := scanLexState(src, offset)
	pp := scanPreprocLine(src, lex.lineStart)
	if !lex.inBlockComment && !lex.inLineComment && pp.active &&
		(pp.directive == "include" || pp.directive == "include_next") &&
		pp.quote >= 0 && offset > pp.quote {
		if pp.closeQuote < 0 || offset <= pp.closeQuote {
			return completionContext{
				Kind:         CompletionContextInclude,
				Prefix:       string(src[pp.quote+1 : offset]),
				PrefixStart:  pp.quote + 1,
				IncludeAngle: pp.angled,
			}
		}
		return completionContext{Kind: CompletionContextUnavailable}
	}
	if lex.inBlockComment || lex.inLineComment || lex.inString {
		return completionContext{Kind: CompletionContextUnavailable}
	}
	if pp.active {
		if offset <= pp.dirEnd {
			return completionContext{Kind: CompletionContextUnavailable}
		}
		switch pp.directive {
		case "include", "include_next":
			if offset >= pp.argStart {
				prefix, start := identifierPrefixLeft(src, offset)
				return completionContext{Kind: CompletionContextPreprocessor, Prefix: prefix, PrefixStart: start}
			}
			return completionContext{Kind: CompletionContextUnavailable}
		case "define", "undef":
			if offset < pp.argStart || offset <= pp.nameEnd {
				prefix, start := identifierPrefixLeft(src, offset)
				return completionContext{Kind: CompletionContextPreprocessor, Prefix: prefix, PrefixStart: start}
			}
			return completionContext{Kind: CompletionContextUnavailable}
		case "if", "elif", "ifdef", "ifndef":
			prefix, start := identifierPrefixLeft(src, offset)
			return completionContext{Kind: CompletionContextPreprocessor, Prefix: prefix, PrefixStart: start}
		default:
			return completionContext{Kind: CompletionContextUnavailable}
		}
	}
	prefix, prefixStart := identifierPrefixLeft(src, offset)
	p := skipSpaceLeft(src, prefixStart)
	if p >= 2 && src[p-2] == '-' && src[p-1] == '>' {
		return completionContext{
			Kind:        CompletionContextMember,
			Prefix:      prefix,
			PrefixStart: prefixStart,
			ReceiverEnd: p - 2,
			Arrow:       true,
		}
	}
	if p >= 1 && src[p-1] == '.' {
		return completionContext{
			Kind:        CompletionContextMember,
			Prefix:      prefix,
			PrefixStart: prefixStart,
			ReceiverEnd: p - 1,
		}
	}
	if p >= 2 && src[p-2] == ':' && src[p-1] == ':' {
		return completionContext{
			Kind:        CompletionContextMember,
			Prefix:      prefix,
			PrefixStart: prefixStart,
			ReceiverEnd: p - 2,
			ColonColon:  true,
		}
	}
	if ac, ok := scanArgumentContext(src, offset); ok && ac.callLike {
		return completionContext{Kind: CompletionContextCall, Prefix: prefix, PrefixStart: prefixStart}
	}
	return completionContext{Kind: CompletionContextIdentifier, Prefix: prefix, PrefixStart: prefixStart}
}

type argFrame struct {
	open   int
	kind   byte
	commas int
}

type argumentContext struct {
	open     int
	active   int
	callLike bool
}

// scanArgumentContext finds the innermost call-like argument list containing
// offset. Brackets and braces are tracked as depth so commas inside them do
// not advance the active parameter.
func scanArgumentContext(src []byte, offset int) (argumentContext, bool) {
	if offset > len(src) {
		offset = len(src)
	}
	var frames []argFrame
	lineStart := 0
	for i := 0; i < offset; {
		c := src[i]
		if c == '#' && onlySpaceBefore(src, lineStart, i) {
			j := skipDirectiveLine(src, i)
			if j > offset {
				break
			}
			lineStart = j
			i = j
			continue
		}
		if c == '/' && i+1 < offset && src[i+1] == '/' {
			j := i + 2
			for j < offset && src[j] != '\n' {
				j++
			}
			if j < offset && src[j] == '\n' {
				lineStart = j + 1
				j++
			}
			i = j
			continue
		}
		if c == '/' && i+1 < offset && src[i+1] == '*' {
			j := i + 2
			for j+1 < offset && !(src[j] == '*' && src[j+1] == '/') {
				if src[j] == '\n' {
					lineStart = j + 1
				}
				j++
			}
			if j+1 < offset {
				j += 2
			} else {
				j = offset
			}
			i = j
			continue
		}
		if c == '"' || c == '\'' {
			j := i + 1
			for j < offset {
				if src[j] == '\\' {
					j += 2
					continue
				}
				if src[j] == c {
					j++
					break
				}
				if src[j] == '\n' {
					break
				}
				j++
			}
			if j > offset {
				j = offset
			}
			i = j
			continue
		}
		switch c {
		case '(', '[', '{':
			frames = append(frames, argFrame{open: i, kind: c})
		case ')', ']', '}':
			want := byte('(')
			if c == ']' {
				want = '['
			} else if c == '}' {
				want = '{'
			}
			for len(frames) > 0 {
				last := frames[len(frames)-1]
				frames = frames[:len(frames)-1]
				if last.kind == want {
					break
				}
			}
		case ',':
			if len(frames) > 0 && frames[len(frames)-1].kind == '(' {
				frames[len(frames)-1].commas++
			}
		case '\n':
			lineStart = i + 1
		}
		i++
	}
	idx := -1
	for i := len(frames) - 1; i >= 0; i-- {
		if frames[i].kind == '(' {
			idx = i
			break
		}
	}
	if idx < 0 {
		return argumentContext{}, false
	}
	top := frames[idx]
	ac := argumentContext{open: top.open, active: top.commas, callLike: callOpenerAt(src, top.open)}
	return ac, true
}

func onlySpaceBefore(src []byte, lineStart, i int) bool {
	if lineStart < 0 || lineStart > i {
		return false
	}
	for j := lineStart; j < i; j++ {
		if src[j] != ' ' && src[j] != '\t' && src[j] != '\r' {
			return false
		}
	}
	return true
}

func skipDirectiveLine(src []byte, i int) int {
	j := i
	for j < len(src) {
		if src[j] == '\\' && j+1 < len(src) && (src[j+1] == '\n' || src[j+1] == '\r') {
			j += 2
			continue
		}
		if src[j] == '\n' {
			return j + 1
		}
		j++
	}
	return j
}

var callControlKeywords = map[string]bool{
	"if": true, "for": true, "while": true, "switch": true, "return": true,
	"sizeof": true, "alignof": true, "decltype": true, "typeof": true,
	"catch": true, "defined": true,
}

func callOpenerAt(src []byte, open int) bool {
	p := skipSpaceLeft(src, open)
	if p <= 0 {
		return false
	}
	c := src[p-1]
	if isIdentPart(c) {
		start := p - 1
		for start > 0 && isIdentPart(src[start-1]) {
			start--
		}
		return !callControlKeywords[string(src[start:p])]
	}
	return c == ')' || c == ']' || c == '>'
}

func isControlKeyword(name string) bool {
	return callControlKeywords[strings.TrimSpace(name)]
}
