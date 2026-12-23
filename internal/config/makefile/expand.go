package makefile

import (
	"strings"
)

// This file implements variable expansion (design 2.2), pure make functions,
// and the three-valued condition evaluation (design 2.3).

// expand expands one right-hand-side string against the current variable
// table.
func (p *parser) expand(s string, fc fileCtx, depth int) expansion {
	exp, _ := p.expandLossy(s, fc, depth, nil)
	return exp
}

// expandLossy is expand with cycle tracking; the bool result mirrors lossy.
func (p *parser) expandLossy(s string, fc fileCtx, depth int, inProgress map[string]bool) (expansion, bool) {
	if depth > p.opts.MaxExpandDepth {
		return expansion{lossy: true}, true
	}
	if !p.spendStep() {
		return expansion{lossy: true}, true
	}
	if inProgress == nil {
		inProgress = map[string]bool{}
	}
	var out strings.Builder
	lossy := false
	i := 0
	for i < len(s) {
		if out.Len() > maxExpansionBytes {
			return expansion{text: out.String(), lossy: true}, true
		}
		c := s[i]
		if c != '$' {
			out.WriteByte(c)
			i++
			continue
		}
		if i+1 >= len(s) {
			// Trailing lone '$': fragment, ignored.
			lossy = true
			break
		}
		next := s[i+1]
		if next == '$' {
			out.WriteByte('$')
			i += 2
			continue
		}
		ref, n := readRef(s[i:], fc)
		if n == 0 {
			// Malformed '$': drop.
			lossy = true
			i++
			continue
		}
		i += n
		text, refLossy := p.expandRef(ref, fc, depth, inProgress)
		out.WriteString(text)
		lossy = lossy || refLossy
	}
	return expansion{text: out.String(), lossy: lossy}, lossy
}

func (p *parser) spendStep() bool {
	max := p.opts.MaxExpandSteps
	if max <= 0 {
		max = DefaultParseOptions().MaxExpandSteps
	}
	if p.tree != nil {
		p.tree.steps++
		return p.tree.steps <= max
	}
	p.steps++
	return p.steps <= max
}

func (p *parser) budgetExhausted() bool {
	max := p.opts.MaxExpandSteps
	if max <= 0 {
		max = DefaultParseOptions().MaxExpandSteps
	}
	if p.tree != nil {
		return p.tree.steps >= max
	}
	return p.steps >= max
}

// readRef reads one reference starting at "$" and returns its raw body plus
// the number of bytes consumed. Supports $(NAME), ${NAME}, single-char $X,
// and nested references inside the body (returned raw for recursive
// expansion).
func readRef(s string, fc fileCtx) (body string, n int) {
	if len(s) < 2 {
		return "", 0
	}
	var open, close byte
	switch s[1] {
	case '(':
		open, close = '(', ')'
	case '{':
		open, close = '{', '}'
	default:
		// Single-character variable: $X.
		return s[1:2], 2
	}
	depth := 1
	i := 2
	for i < len(s) {
		if s[i] == open {
			depth++
		} else if s[i] == close {
			depth--
			if depth == 0 {
				return s[2:i], i + 1
			}
		}
		i++
	}
	// Unbalanced: consume to end (conservative drop).
	return s[2:], len(s)
}

// expandRef expands one reference body: a variable name (possibly computed
// with nested refs) or a function call.
func (p *parser) expandRef(body string, fc fileCtx, depth int, inProgress map[string]bool) (string, bool) {
	if depth+1 > p.opts.MaxExpandDepth {
		return "", true
	}
	if name, argText, ok := splitFuncCall(body); ok {
		return p.evalFunction(name, argText, fc, depth, inProgress)
	}
	if strings.ContainsAny(body, " \t\n") {
		// Unknown function-like body: drop conservatively.
		return "", true
	}
	// Expand the body itself first (computed names: $($(X))).
	nameExp := expansion{text: body}
	if strings.ContainsRune(body, '$') {
		var lossy bool
		nameExp, lossy = p.expandLossy(body, fc, depth+1, inProgress)
		if lossy {
			return "", true
		}
	}
	name := strings.TrimSpace(nameExp.text)
	if name == "" {
		return "", false
	}
	if !validVarName(name) {
		return "", true
	}
	e, ok := p.vars[name]
	if !ok || !e.defined {
		// Undefined variable: expands to empty, marked lossy so condition
		// evaluation becomes Unknown (design 2.3).
		return "", true
	}
	if inProgress[name] {
		// Cycle: expand to empty.
		return "", true
	}
	if !strings.ContainsRune(e.text, '$') {
		return e.text, e.lossy
	}
	inProgress[name] = true
	res, lossy := p.expandLossy(e.text, fc, depth+1, inProgress)
	delete(inProgress, name)
	return res.text, lossy || e.lossy
}

// splitFuncCall splits a reference body into a function name and argument
// text. It returns ok=false for variable names (including computed names).
func splitFuncCall(body string) (name, argText string, ok bool) {
	i := strings.IndexAny(body, " \t\n")
	if i < 0 {
		if knownFunction(body) {
			return body, "", true
		}
		return "", "", false
	}
	name = body[:i]
	if !knownFunction(name) {
		return "", "", false
	}
	return name, strings.TrimLeft(body[i+1:], " \t"), true
}

func knownFunction(name string) bool {
	switch name {
	case "subst", "patsubst", "strip", "findstring", "filter", "filter-out",
		"sort", "word", "words", "wordlist", "firstword", "lastword", "dir",
		"notdir", "suffix", "basename", "addsuffix", "addprefix", "join",
		"wildcard", "realpath", "abspath", "if", "or", "and", "foreach",
		"file", "call", "value", "eval", "origin", "flavor", "shell",
		"error", "warning", "info":
		return true
	}
	return false
}

// --- condition evaluation (design 2.3) ---

// condVerdict is the three-valued condition result.
type condVerdict int

const (
	condUnknown condVerdict = iota
	condTrue
	condFalse
)

// condFrame is one open conditional level.
type condFrame struct {
	verdict condVerdict
	line    int
	unknown bool // verdict == condUnknown or over-depth: both branches collect
	// taken records whether a decided True branch already fired at this level
	// so later `else` branches stay inactive.
	taken bool
}

// condStack tracks open conditional frames.
type condStack []condFrame

func (s *condStack) push(f condFrame) {
	if f.verdict == condUnknown {
		f.unknown = true
	}
	*s = append(*s, f)
}

// flip implements `else`: it converts the innermost frame to the opposite
// branch. For Unknown frames both branches collect, so flip is a no-op there.
func (s *condStack) flip() {
	if len(*s) == 0 {
		return
	}
	top := &(*s)[len(*s)-1]
	switch {
	case top.unknown:
		// Both branches already collected; nothing changes.
	case top.verdict == condTrue:
		top.verdict = condFalse
		top.taken = true
	default:
		if !top.taken {
			top.verdict = condTrue
		}
	}
}

// flipCond implements `else ifeq (...)`: the new condition is evaluated on the
// not-yet-taken side. Unknown frames keep collecting both branches.
func (s *condStack) flipCond(v condVerdict) {
	if len(*s) == 0 {
		return
	}
	top := &(*s)[len(*s)-1]
	switch {
	case top.unknown:
		// Both branches already collected; nothing changes.
	case top.taken || top.verdict == condTrue:
		top.verdict = condFalse
		top.taken = true
	default:
		top.verdict = v
		top.unknown = v == condUnknown
	}
}

// lastUnknown reports whether the innermost frame is Unknown.
func (s condStack) lastUnknown() bool {
	return len(s) > 0 && s[len(s)-1].unknown
}

func (s *condStack) pop() {
	if len(*s) > 0 {
		*s = (*s)[:len(*s)-1]
	}
}

// collecting reports whether lines are collected: every open frame collects
// (Unknown frames always collect both branches).
func (s condStack) collecting() bool {
	for _, f := range s {
		if f.unknown {
			continue
		}
		if f.verdict != condTrue {
			return false
		}
	}
	return true
}

// inUnknown reports whether any open frame is Unknown.
func (s condStack) inUnknown() bool {
	for _, f := range s {
		if f.unknown {
			return true
		}
	}
	return false
}

// evalCondition evaluates one conditional directive three-valued.
func (p *parser) evalCondition(dir, args string, fc fileCtx) condVerdict {
	switch dir {
	case "ifdef", "ifndef":
		return p.evalIfdef(dir, args, fc)
	default: // ifeq / ifneq
		return p.evalIfeq(dir, args, fc)
	}
}

func (p *parser) evalIfdef(dir, args string, fc fileCtx) condVerdict {
	name := strings.TrimSpace(args)
	if name == "" {
		return condFalse
	}
	if validVarName(name) {
		return p.ifdefVerdict(dir, name)
	}
	// Computed name: expand it; if lossy, Unknown.
	exp := p.expand(name, fc, 0)
	if exp.lossy {
		return condUnknown
	}
	n := strings.TrimSpace(exp.text)
	if !validVarName(n) {
		return condUnknown
	}
	return p.ifdefVerdict(dir, n)
}

func (p *parser) ifdefVerdict(dir, name string) condVerdict {
	v := p.definedVerdict(name)
	if dir == "ifndef" {
		return flipVerdict(v)
	}
	return v
}

// definedVerdict returns true for assigned or builtin variables; a variable
// that was never assigned in this parse graph is Unknown (it may come from
// the environment, command line, or a generated config), per P3-011.
func (p *parser) definedVerdict(name string) condVerdict {
	if e, ok := p.vars[name]; ok && e.defined {
		return condTrue
	}
	if isBuiltinVarName(name) {
		return condTrue
	}
	return condUnknown
}

func (p *parser) evalIfeq(dir, args string, fc fileCtx) condVerdict {
	lhs, rhs, ok := parseCompareArgs(args)
	if !ok {
		return condUnknown
	}
	l, lLossy := p.expandCompareSide(lhs, fc)
	r, rLossy := p.expandCompareSide(rhs, fc)
	if lLossy || rLossy {
		return condUnknown
	}
	eq := l == r
	if dir == "ifneq" {
		return flipVerdict(boolVerdict(eq))
	}
	return boolVerdict(eq)
}

// expandCompareSide expands one side of an ifeq comparison. Quoted fields
// (marked by quoteMarker) are compared literally.
func (p *parser) expandCompareSide(s string, fc fileCtx) (string, bool) {
	if _, rest, quoted := splitQuoteMarker(s); quoted {
		return rest, false
	}
	exp := p.expand(s, fc, 0)
	return exp.text, exp.lossy
}

func boolVerdict(b bool) condVerdict {
	if b {
		return condTrue
	}
	return condFalse
}

func flipVerdict(v condVerdict) condVerdict {
	switch v {
	case condTrue:
		return condFalse
	case condFalse:
		return condTrue
	default:
		return condUnknown
	}
}

// parseCompareArgs parses ifeq/ifneq arguments in the three GNU make forms:
// "(a,b)", `"a" "b"`, and `'a' 'b'`.
func parseCompareArgs(args string) (lhs, rhs string, ok bool) {
	args = strings.TrimSpace(args)
	if args == "" {
		return "", "", false
	}
	if args[0] == '(' {
		return parseParenCompare(args)
	}
	fields := splitQuotedPair(args)
	if fields == nil {
		return "", "", false
	}
	return fields[0], fields[1], true
}

// parseParenCompare parses "(a,b)": split at the first top-level comma, close
// paren must end the arguments.
func parseParenCompare(args string) (lhs, rhs string, ok bool) {
	close := strings.LastIndexByte(args, ')')
	if close < 0 || strings.TrimSpace(args[close+1:]) != "" {
		return "", "", false
	}
	inner := args[1:close]
	comma := strings.IndexByte(inner, ',')
	if comma < 0 {
		return "", "", false
	}
	return strings.TrimSpace(inner[:comma]), strings.TrimSpace(inner[comma+1:]), true
}

// splitQuotedPair splits `"a" "b"` or `'a' 'b'` into two fields. Quoted
// fields are marked (see quoteMarker) so comparison skips expansion; unquoted
// tokens are compared after expansion.
func splitQuotedPair(args string) (out []string) {
	var fields []string
	var cur strings.Builder
	var quote byte
	started := false
	flush := func() {
		fields = append(fields, quoteMarker(quote)+cur.String())
		cur.Reset()
		quote = 0
		started = false
	}
	for i := 0; i < len(args); i++ {
		c := args[i]
		switch {
		case quote != 0:
			if c == quote {
				quote = 0
				continue
			}
			cur.WriteByte(c)
		case c == '"' || c == '\'':
			quote = c
			started = true
		case c == ' ' || c == '\t':
			if started {
				flush()
			}
		default:
			started = true
			cur.WriteByte(c)
		}
	}
	if started || cur.Len() > 0 {
		if len(fields) <= 1 {
			flush()
		}
	}
	if len(fields) != 2 {
		return nil
	}
	return fields
}

// quoteMarker prefixes an unquoted field with a marker so expandCompareSide
// knows the field was quoted (compare literally).
func quoteMarker(q byte) string {
	if q == 0 {
		return "\x00raw"
	}
	return ""
}

// splitQuoteMarker splits the quoteMarker prefix. quoted reports whether the
// field was quoted (marker absent) and must be compared literally.
func splitQuoteMarker(s string) (marker, rest string, quoted bool) {
	if strings.HasPrefix(s, "\x00raw") {
		return "\x00raw", s[len("\x00raw"):], true
	}
	return "", s, false
}
