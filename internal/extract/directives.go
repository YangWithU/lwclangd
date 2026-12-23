package extract

import (
	"strings"

	"lwclangd/internal/model"
)

// dirKind identifies a preprocessor directive recognized by the lexical
// directive scanner.
type dirKind uint8

const (
	dirOther dirKind = iota
	dirIf
	dirIfdef
	dirIfndef
	dirElif
	dirElse
	dirEndif
	dirDefine
	dirUndef
	dirInclude
	dirIncludeNext
	dirPragmaOnce
)

// directive is one preprocessor directive found by scanning the source bytes.
// Offsets are byte offsets into the original source. end excludes the trailing
// newline; next is the offset immediately after that newline.
type directive struct {
	kind      dirKind
	start     int
	end       int
	next      int
	line      uint32
	restStart int
	restEnd   int

	name           string
	nameStart      int
	nameEnd        int
	condText       string
	params         []string
	functionLike   bool
	variadic       bool
	body           string
	bodyStart      int
	bodyEnd        int
	includeRaw     string
	includeRawNorm string
	includeTailKey string
	includeAngled  bool
	includeForm    model.IncludeForm
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func isHSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\f' || c == '\v' || c == '\r' }

// scanDirectives lexes preprocessor directives in source order while skipping
// comments, string literals, character literals and code. Directive lines may
// continue with a trailing backslash.
func scanDirectives(src []byte) []directive {
	out := make([]directive, 0, 8)
	i := 0
	if len(src) >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		i = 3
	}
	line := uint32(0)
	lineStart := true
	for i < len(src) {
		c := src[i]
		if c == '\n' {
			line++
			i++
			lineStart = true
			continue
		}
		if isHSpace(c) {
			i++
			continue
		}
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
					if src[i] == '\n' {
						line++
					}
					i++
				}
				if i+1 < len(src) {
					i += 2
				} else {
					i = len(src)
				}
				continue
			}
		}
		if lineStart && c == '#' {
			d := parseDirectiveAt(src, i, line)
			out = append(out, d)
			for i < d.next && i < len(src) {
				if src[i] == '\n' {
					line++
				}
				i++
			}
			if i < d.next {
				i = d.next
			}
			lineStart = true
			continue
		}
		lineStart = false
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' {
					if i+1 < len(src) && src[i+1] == '\n' {
						line++
					}
					if i+1 < len(src) {
						i += 2
					} else {
						i++
					}
					continue
				}
				if src[i] == '\n' {
					line++
					i++
					break
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		i++
	}
	return out
}

// findDirectiveEnd returns the end of the logical directive line (before the
// final newline) and the offset immediately after that newline.
func findDirectiveEnd(src []byte, start int) (end, next int) {
	i := start
	for i < len(src) {
		switch src[i] {
		case '\n':
			return i, i + 1
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				return i, i + 2
			}
			i++
		case '\\':
			k := i + 1
			if k < len(src) && src[k] == '\r' {
				k++
			}
			if k < len(src) && src[k] == '\n' {
				i = k + 1
				continue
			}
			i++
		default:
			i++
		}
	}
	return len(src), len(src)
}

func parseDirectiveAt(src []byte, start int, line uint32) directive {
	end, next := findDirectiveEnd(src, start)
	d := directive{start: start, end: end, next: next, line: line, restStart: end, restEnd: end}
	p := start + 1
	for p < end && isHSpace(src[p]) {
		p++
	}
	kwStart := p
	for p < end && isIdentPart(src[p]) {
		p++
	}
	kw := string(src[kwStart:p])
	d.restStart = p
	switch kw {
	case "if":
		d.kind = dirIf
		d.condText = trimCondText(src, p, end)
	case "ifdef":
		d.kind = dirIfdef
		d.name, d.nameStart, d.nameEnd = firstIdentifier(src, p, end)
	case "ifndef":
		d.kind = dirIfndef
		d.name, d.nameStart, d.nameEnd = firstIdentifier(src, p, end)
	case "elif":
		d.kind = dirElif
		d.condText = trimCondText(src, p, end)
	case "else":
		d.kind = dirElse
	case "endif":
		d.kind = dirEndif
	case "define":
		d.kind = dirDefine
		parseDefineFields(src, &d)
	case "undef":
		d.kind = dirUndef
		d.name, d.nameStart, d.nameEnd = firstIdentifier(src, p, end)
	case "include":
		d.kind = dirInclude
		parseIncludeFields(src, &d)
	case "include_next":
		d.kind = dirIncludeNext
		parseIncludeFields(src, &d)
	case "pragma":
		rest := strings.TrimSpace(stripCommentsString(string(src[p:end])))
		if firstWord(rest) == "once" {
			d.kind = dirPragmaOnce
		}
	}
	return d
}

func firstWord(s string) string {
	s = strings.TrimSpace(s)
	i := 0
	for i < len(s) && isIdentPart(s[i]) {
		i++
	}
	return s[:i]
}

func firstIdentifier(src []byte, from, to int) (string, int, int) {
	i := from
	for i < to {
		if isIdentStart(src[i]) {
			start := i
			i++
			for i < to && isIdentPart(src[i]) {
				i++
			}
			return string(src[start:i]), start, i
		}
		if src[i] == '/' && i+1 < to && src[i+1] == '/' {
			break
		}
		if src[i] == '/' && i+1 < to && src[i+1] == '*' {
			i += 2
			for i+1 < to && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < to {
				i += 2
			}
			continue
		}
		i++
	}
	return "", from, from
}

func trimCondText(src []byte, from, to int) string {
	raw := spliceContinuations(string(src[from:to]))
	raw = stripCommentsString(raw)
	return strings.TrimSpace(raw)
}

func spliceContinuations(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' {
			j := i + 1
			if j < len(s) && s[j] == '\r' {
				j++
			}
			if j < len(s) && s[j] == '\n' {
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// stripCommentsString replaces C comments with a single space while preserving
// string and character literals.
func stripCommentsString(s string) string {
	if !strings.Contains(s, "/") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		c := s[i]
		if c == '"' || c == '\'' {
			quote := c
			b.WriteByte(c)
			i++
			for i < len(s) {
				b.WriteByte(s[i])
				if s[i] == '\\' && i+1 < len(s) {
					i++
					b.WriteByte(s[i])
					i++
					continue
				}
				if s[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(s) {
			if s[i+1] == '/' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
				b.WriteByte(' ')
				continue
			}
			if s[i+1] == '*' {
				i += 2
				for i+1 < len(s) && !(s[i] == '*' && s[i+1] == '/') {
					i++
				}
				if i+1 < len(s) {
					i += 2
				} else {
					i = len(s)
				}
				b.WriteByte(' ')
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return b.String()
}

func skipMacroSpace(src []byte, i, end int) int {
	for i < end {
		c := src[i]
		if isHSpace(c) || c == '\n' {
			i++
			continue
		}
		if c == '\\' {
			j := i + 1
			if j < end && src[j] == '\r' {
				j++
			}
			if j < end && src[j] == '\n' {
				i = j + 1
				continue
			}
		}
		if c == '/' && i+1 < end {
			if src[i+1] == '/' {
				i += 2
				for i < end && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < end && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < end {
					i += 2
				} else {
					i = end
				}
				continue
			}
		}
		break
	}
	return i
}

func parseDefineFields(src []byte, d *directive) {
	p := skipMacroSpace(src, d.restStart, d.end)
	if p >= d.end || !isIdentStart(src[p]) {
		return
	}
	nameStart := p
	p++
	for p < d.end && isIdentPart(src[p]) {
		p++
	}
	d.name = string(src[nameStart:p])
	d.nameStart = nameStart
	d.nameEnd = p
	if p < d.end && src[p] == '(' {
		d.functionLike = true
		p++
		params := make([]string, 0, 4)
		for p < d.end {
			p = skipMacroSpace(src, p, d.end)
			if p >= d.end {
				break
			}
			if src[p] == ')' {
				p++
				break
			}
			if src[p] == ',' {
				p++
				continue
			}
			if src[p] == '.' && p+2 < d.end && src[p+1] == '.' && src[p+2] == '.' {
				d.variadic = true
				p += 3
				continue
			}
			if !isIdentStart(src[p]) {
				p++
				continue
			}
			ps := p
			p++
			for p < d.end && isIdentPart(src[p]) {
				p++
			}
			params = append(params, string(src[ps:p]))
			// GNU named variadic parameter: name...
			if p+2 < d.end && src[p] == '.' && src[p+1] == '.' && src[p+2] == '.' {
				d.variadic = true
				p += 3
			}
		}
		if len(params) > 0 {
			d.params = params
		}
	}
	bodyStart := skipMacroSpace(src, p, d.end)
	bodyEnd := trimMacroBodyEnd(src, bodyStart, d.end)
	d.bodyStart = bodyStart
	d.bodyEnd = bodyEnd
	if bodyEnd > bodyStart {
		d.body = cleanMacroBody(src[bodyStart:bodyEnd])
	}
}

// trimMacroBodyEnd finds the end offset of macro body code, ignoring trailing
// whitespace and comments.
func trimMacroBodyEnd(src []byte, start, end int) int {
	i := start
	last := start
	for i < end {
		c := src[i]
		if isHSpace(c) || c == '\n' {
			i++
			continue
		}
		if c == '\\' {
			j := i + 1
			if j < end && src[j] == '\r' {
				j++
			}
			if j < end && src[j] == '\n' {
				i = j + 1
				continue
			}
		}
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < end {
				if src[i] == '\\' && i+1 < end {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				i++
			}
			last = i
			continue
		}
		if c == '/' && i+1 < end {
			if src[i+1] == '/' {
				i += 2
				for i < end && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < end && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < end {
					i += 2
				} else {
					i = end
				}
				continue
			}
		}
		i++
		last = i
	}
	return last
}

func cleanMacroBody(raw []byte) string {
	var b strings.Builder
	b.Grow(len(raw))
	i := 0
	for i < len(raw) {
		c := raw[i]
		if c == '\\' {
			j := i + 1
			if j < len(raw) && raw[j] == '\r' {
				j++
			}
			if j < len(raw) && raw[j] == '\n' {
				i = j + 1
				continue
			}
		}
		if c == '"' || c == '\'' {
			quote := c
			b.WriteByte(c)
			i++
			for i < len(raw) {
				b.WriteByte(raw[i])
				if raw[i] == '\\' && i+1 < len(raw) {
					i++
					b.WriteByte(raw[i])
					i++
					continue
				}
				if raw[i] == quote {
					i++
					break
				}
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(raw) {
			if raw[i+1] == '/' {
				i += 2
				for i < len(raw) && raw[i] != '\n' {
					i++
				}
				b.WriteByte(' ')
				continue
			}
			if raw[i+1] == '*' {
				i += 2
				for i+1 < len(raw) && !(raw[i] == '*' && raw[i+1] == '/') {
					i++
				}
				if i+1 < len(raw) {
					i += 2
				} else {
					i = len(raw)
				}
				b.WriteByte(' ')
				continue
			}
		}
		b.WriteByte(c)
		i++
	}
	return strings.TrimSpace(b.String())
}

func parseIncludeFields(src []byte, d *directive) {
	p := skipMacroSpace(src, d.restStart, d.end)
	if p >= d.end {
		return
	}
	c := src[p]
	switch {
	case c == '"':
		q := p + 1
		for q < d.end && src[q] != '"' && src[q] != '\n' {
			if src[q] == '\\' && q+1 < d.end {
				q += 2
				continue
			}
			q++
		}
		rawEnd := q
		if q < d.end && src[q] == '"' {
			rawEnd = q + 1
		}
		inner := string(src[p+1 : minInt(q, d.end)])
		d.includeRaw = string(src[p:rawEnd])
		d.includeRawNorm, d.includeTailKey = normalizeIncludePath(inner)
		d.includeForm = model.IncludeQuoted
	case c == '<':
		q := p + 1
		for q < d.end && src[q] != '>' && src[q] != '\n' {
			q++
		}
		rawEnd := q
		if q < d.end && src[q] == '>' {
			rawEnd = q + 1
		}
		inner := string(src[p+1 : minInt(q, d.end)])
		d.includeRaw = string(src[p:rawEnd])
		d.includeRawNorm, d.includeTailKey = normalizeIncludePath(inner)
		d.includeAngled = true
		d.includeForm = model.IncludeAngled
	default:
		rest := strings.TrimSpace(stripCommentsString(spliceContinuations(string(src[p:d.end]))))
		if rest == "" {
			return
		}
		if idx := strings.IndexAny(rest, " \t"); idx >= 0 {
			rest = rest[:idx]
		}
		d.includeRaw = rest
		d.includeRawNorm, d.includeTailKey = normalizeIncludePath(rest)
		d.includeForm = model.IncludeMacro
	}
}

func normalizeIncludePath(raw string) (norm, tail string) {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\\", "/")
	absolute := strings.HasPrefix(s, "/")
	parts := strings.Split(s, "/")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		out = append(out, p)
	}
	norm = strings.Join(out, "/")
	if absolute && norm != "" {
		norm = "/" + norm
	}
	if norm == "" {
		norm = s
	}
	tail = norm
	if idx := strings.LastIndex(norm, "/"); idx >= 0 {
		tail = norm[idx+1:]
	}
	tail = strings.ToLower(tail)
	return norm, tail
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// parseNotDefined recognizes canonical "#if !defined(X)" include-guard
// conditions (with optional spaces and parentheses).
func parseNotDefined(cond string) (string, bool) {
	s := strings.TrimSpace(cond)
	if !strings.HasPrefix(s, "!") {
		return "", false
	}
	s = strings.TrimSpace(s[1:])
	if !strings.HasPrefix(s, "defined") {
		return "", false
	}
	s = s[len("defined"):]
	if len(s) > 0 && isIdentPart(s[0]) {
		return "", false
	}
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "(") {
		if !strings.HasSuffix(s, ")") {
			return "", false
		}
		s = strings.TrimSpace(s[1 : len(s)-1])
	}
	if s == "" {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if i == 0 {
			if !isIdentStart(s[i]) {
				return "", false
			}
			continue
		}
		if !isIdentPart(s[i]) {
			return "", false
		}
	}
	return s, true
}

func parseCondIntValue(body string) *int64 {
	s := strings.TrimSpace(body)
	if s == "" {
		return nil
	}
	neg := false
	if s[0] == '-' || s[0] == '+' {
		neg = s[0] == '-'
		s = strings.TrimSpace(s[1:])
	}
	n, ok := parseCondNumber(s)
	if !ok || !n.known {
		return nil
	}
	var v int64
	if n.unsigned {
		if n.u > uint64(^uint64(0)>>1) {
			return nil
		}
		v = int64(n.u)
	} else {
		v = n.i
	}
	if neg {
		if v == -9223372036854775807-1 {
			return nil
		}
		v = -v
	}
	return &v
}

// normalizePathQualifier splits a qualified name into non-empty parts.
func splitQualified(s string) []string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "::")
	if s == "" {
		return nil
	}
	parts := strings.Split(s, "::")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func joinQualified(parts []string) string {
	return strings.Join(parts, "::")
}
