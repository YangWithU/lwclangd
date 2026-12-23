package makefile

import (
	"fmt"
	"path"
	"strings"
)

// Parse parses one Makefile's text. anchorDir is the directory containing the
// Makefile; relative include paths are resolved against it. A nil read
// disables include recursion. Per-line problems become caveats, never errors;
// the error return is reserved for text exceeding MaxFileSize.
func Parse(text []byte, anchorDir string, read ReadFunc, opts ParseOptions) (*Result, error) {
	if opts.MaxFileSize > 0 && len(text) > opts.MaxFileSize {
		return nil, ErrTooLarge
	}
	if opts.MaxIncludeDepth <= 0 {
		opts.MaxIncludeDepth = 3
	}
	if opts.MaxCondDepth <= 0 {
		opts.MaxCondDepth = 32
	}
	if opts.MaxExpandDepth <= 0 {
		opts.MaxExpandDepth = 32
	}
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = 1 << 20
	}
	res := &Result{}
	p := &parser{
		anchor:    cleanBaseDir(anchorDir),
		read:      read,
		opts:      opts,
		res:       res,
		vars:      map[string]expansion{},
		seenFiles: map[string]bool{},
	}
	p.parseFile(text, "", 0)
	return res, nil
}

// expansion is the expanded text of a variable plus a flag recording whether
// any function call, undefined reference, or cycle was dropped.
type expansion struct {
	text    string
	lossy   bool
	defined bool
}

type parser struct {
	anchor    string // cleaned slash anchor directory
	read      ReadFunc
	opts      ParseOptions
	res       *Result
	vars      map[string]expansion
	seenFiles map[string]bool // resolved include-path cycle detection
	cond      condStack
	// topPath is the slash path of the top-level Makefile ("" when the caller
	// did not name it).
	topPath string
	// deepCondWarned deduplicates the MaxCondDepth caveat per file.
	deepCondWarned bool
}

// fileCtx is the per-file parse context.
type fileCtx struct {
	top   string // slash path of the top-level Makefile
	file  string // slash path of the file being parsed
	depth int    // include depth (0 = top level)
}

func (p *parser) caveat(fc fileCtx, line int, kind CaveatKind, detail string) {
	p.res.Caveats = append(p.res.Caveats, Caveat{
		MakefilePath: fc.top,
		Line:         line,
		Kind:         kind,
		Detail:       detail,
	})
}

// sourceTag builds the provenance tag for an extracted item.
func sourceTag(fc fileCtx, line int) SourceTag {
	return SourceTag{MakefilePath: fc.top, Line: line, File: fc.file}
}

// parseFile parses one file's text at the given include depth (0 = top level).
func (p *parser) parseFile(text []byte, filePath string, depth int) {
	if depth == 0 {
		p.topPath = filePath
		p.seenFiles[""] = true
	} else {
		p.seenFiles[filePath] = true
		if depth > p.opts.MaxIncludeDepth {
			return // caller already recorded the caveat
		}
	}
	fc := fileCtx{top: p.topPath, file: filePath, depth: depth}
	body := normalizeText(text)
	lines, droppedDefine := splitLogicalLines(body)
	savedCond := p.cond
	savedWarn := p.deepCondWarned
	p.cond = nil
	p.deepCondWarned = false
	defer func() {
		p.cond = savedCond
		p.deepCondWarned = savedWarn
	}()
	for _, ln := range lines {
		p.parseLine(ln, fc)
	}
	if droppedDefine > 0 {
		p.caveat(fc, droppedDefine, CaveatUnsupported, "define block without endef")
	}
}

// parseLine handles one logical line.
func (p *parser) parseLine(ln logicalLine, fc fileCtx) {
	// Tab semantics: a tab-indented line is a recipe line; skip it entirely
	// (a `-D` inside a recipe does not represent compile flags).
	if strings.HasPrefix(ln.text, "\t") {
		return
	}
	trimmed := strings.TrimLeft(ln.text, " \t")
	if trimmed == "" || strings.HasPrefix(trimmed, "#") {
		return
	}
	line := strings.TrimRight(stripComment(trimmed), " \t")
	if line == "" {
		return
	}

	if dir, args, ok := splitDirective(line); ok {
		p.directive(dir, args, ln.line, fc)
		return
	}
	if !p.cond.collecting() {
		return
	}
	p.statement(line, ln.line, fc)
}

// directive dispatches conditional directives.
func (p *parser) directive(dir, args string, lineNo int, fc fileCtx) {
	switch dir {
	case "ifeq", "ifneq", "ifdef", "ifndef":
		if len(p.cond) >= p.opts.MaxCondDepth {
			// Too deep: collect unconditionally, one caveat per file.
			if !p.deepCondWarned {
				p.deepCondWarned = true
				p.caveat(fc, lineNo, CaveatUnknownCond,
					fmt.Sprintf("conditional nesting exceeds MaxCondDepth (%d); following lines collected unconditionally", p.opts.MaxCondDepth))
			}
			p.cond.push(condFrame{verdict: condTrue, unknown: true, line: lineNo})
			return
		}
		verdict := p.evalCondition(dir, args, fc)
		p.cond.push(condFrame{verdict: verdict, line: lineNo})
		if verdict == condUnknown {
			p.caveat(fc, lineNo, CaveatUnknownCond, dir+" "+args)
		}
	case "else":
		if rest, ok := splitElseIf(args); ok {
			// `else ifeq (...)`: re-evaluate on the taken side only.
			p.cond.flipCond(p.evalCondition(rest.dir, rest.args, fc))
			if p.cond.lastUnknown() {
				p.caveat(fc, lineNo, CaveatUnknownCond, "else "+rest.dir+" "+rest.args)
			}
			return
		}
		p.cond.flip()
	case "endif":
		p.cond.pop()
	}
}

// elseIf is a parsed `else ifeq (...)` tail.
type elseIf struct {
	dir  string
	args string
}

// splitElseIf recognizes `else ifeq (...)` / `else ifdef NAME` tails.
func splitElseIf(args string) (elseIf, bool) {
	fields := strings.Fields(args)
	if len(fields) == 0 {
		return elseIf{}, false
	}
	switch fields[0] {
	case "ifeq", "ifneq", "ifdef", "ifndef":
		rest := strings.TrimSpace(strings.TrimPrefix(args, fields[0]))
		return elseIf{dir: fields[0], args: rest}, true
	}
	return elseIf{}, false
}

// statement parses a variable assignment, include line, or other statement.
func (p *parser) statement(line string, lineNo int, fc fileCtx) {
	if dir, args, ok := splitInclude(line); ok {
		p.doInclude(dir, args, lineNo, fc)
		return
	}
	// Strip export/unexport/override prefixes (design 2.6).
	line = stripPrefixKeyword(line, "export")
	line = stripPrefixKeyword(line, "unexport")
	line = stripPrefixKeyword(line, "override")
	if line == "" {
		return
	}
	if targetSpecific(line) {
		p.caveat(fc, lineNo, CaveatUnsupported, "target-specific variable: "+truncateDetail(line))
		return
	}
	if p.assignment(line, lineNo, fc) {
		return
	}
	// Anything else (rules, .PHONY, vpath, pattern rules) is ignored silently.
}

func truncateDetail(s string) string {
	const maxDetail = 120
	if len(s) > maxDetail {
		r := maxDetail
		for r > 0 && !utf8Start(s[r]) {
			r--
		}
		return s[:r] + "..."
	}
	return s
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// assignment parses and applies one variable assignment. It reports whether
// the line was recognized as an assignment.
func (p *parser) assignment(line string, lineNo int, fc fileCtx) bool {
	name, op, rhs, ok := splitAssign(line)
	if !ok {
		return false
	}
	if !validVarName(name) {
		p.caveat(fc, lineNo, CaveatUnsupported, "unsupported variable name: "+truncateDetail(name))
		return true
	}
	switch op {
	case "?=":
		if _, exists := p.vars[name]; exists {
			return true
		}
		p.assign(name, rhs, lineNo, fc)
	case "+=":
		prev, exists := p.vars[name]
		p.assign(name, rhs, lineNo, fc)
		if exists {
			joined := prev.text
			if joined != "" && p.vars[name].text != "" {
				joined += " "
			}
			joined += p.vars[name].text
			p.vars[name] = expansion{
				text:    joined,
				lossy:   prev.lossy || p.vars[name].lossy,
				defined: true,
			}
		}
	default: // "=", ":="
		p.assign(name, rhs, lineNo, fc)
	}
	return true
}

// assign expands rhs and stores the result. Design 2.2: both deferred and
// immediate assignment are expanded eagerly against the current table. A lossy
// expansion (dropped function call, cycle, undefined reference) records one
// caveat per assignment line.
func (p *parser) assign(name, rhs string, lineNo int, fc fileCtx) {
	exp := p.expand(rhs, fc, 0)
	exp.defined = true
	p.vars[name] = exp
	if exp.lossy {
		p.caveat(fc, lineNo, CaveatShellExpr, "unresolvable expansion in "+name)
	}
	p.extractTokens(exp, lineNo, fc)
}

// validVarName reports whether name is a supported literal variable name.
func validVarName(name string) bool {
	if name == "" {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case c == '_' || c == '.' || c == '-':
		default:
			return false
		}
	}
	return true
}

// stripPrefixKeyword removes a leading keyword followed by whitespace.
func stripPrefixKeyword(line, kw string) string {
	if strings.HasPrefix(line, kw) && len(line) > len(kw) && (line[len(kw)] == ' ' || line[len(kw)] == '\t') {
		return strings.TrimLeft(line[len(kw)+1:], " \t")
	}
	return line
}

// targetSpecific reports whether the line is a target-specific variable
// assignment like `foo: CFLAGS += -DX`: a colon that is not part of an
// assignment operator precedes an assignment. `:=`/`::=` operators are not
// target separators.
func targetSpecific(line string) bool {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ':':
			if strings.HasPrefix(line[i:], "::=") || strings.HasPrefix(line[i:], ":=") {
				return false // regular assignment
			}
			rest := strings.TrimLeft(line[i+1:], " \t")
			_, _, _, ok := splitAssign(rest)
			return ok
		case '?', '+', '=':
			return false // regular assignment reached first
		}
	}
	return false
}

// splitAssign splits "NAME OP RHS" into parts. op is one of "=", ":=", "+=",
// "?=". "::=" is treated as ":=". It returns ok=false for lines without an
// assignment operator (rule lines and directives).
func splitAssign(line string) (name, op, rhs string, ok bool) {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case ':':
			if strings.HasPrefix(line[i:], "::=") {
				return strings.TrimRight(line[:i], " \t"), ":=", strings.TrimLeft(line[i+3:], " \t"), true
			}
			if strings.HasPrefix(line[i:], ":=") {
				return strings.TrimRight(line[:i], " \t"), ":=", strings.TrimLeft(line[i+2:], " \t"), true
			}
			return "", "", "", false // rule line
		case '?':
			if strings.HasPrefix(line[i:], "?=") {
				return strings.TrimRight(line[:i], " \t"), "?=", strings.TrimLeft(line[i+2:], " \t"), true
			}
			return "", "", "", false
		case '+':
			if strings.HasPrefix(line[i:], "+=") {
				return strings.TrimRight(line[:i], " \t"), "+=", strings.TrimLeft(line[i+2:], " \t"), true
			}
			return "", "", "", false
		case '=':
			return strings.TrimRight(line[:i], " \t"), "=", strings.TrimLeft(line[i+1:], " \t"), true
		}
	}
	return "", "", "", false
}

// splitInclude recognizes include / -include / sinclude lines.
func splitInclude(line string) (dir, args string, ok bool) {
	for _, kw := range []string{"include", "-include", "sinclude"} {
		if line == kw {
			return kw, "", true
		}
		if strings.HasPrefix(line, kw) && (line[len(kw)] == ' ' || line[len(kw)] == '\t') {
			return kw, strings.TrimSpace(line[len(kw)+1:]), true
		}
	}
	return "", "", false
}

// splitDirective recognizes ifeq/ifneq/ifdef/ifndef/else/endif lines.
func splitDirective(line string) (dir, args string, ok bool) {
	for _, kw := range []string{"ifeq", "ifneq", "ifdef", "ifndef", "else", "endif"} {
		if line == kw {
			return kw, "", true
		}
		if strings.HasPrefix(line, kw) && (line[len(kw)] == ' ' || line[len(kw)] == '\t') {
			return kw, strings.TrimSpace(line[len(kw)+1:]), true
		}
	}
	return "", "", false
}

// stripComment removes a trailing `#` comment (Makefile comments run to end of
// line).
func stripComment(line string) string {
	if i := strings.IndexByte(line, '#'); i >= 0 {
		return line[:i]
	}
	return line
}

// doInclude handles include / -include / sinclude.
func (p *parser) doInclude(dir, args string, lineNo int, fc fileCtx) {
	if strings.ContainsAny(args, "*?[") {
		p.caveat(fc, lineNo, CaveatUnsupported, "wildcard include not supported: "+truncateDetail(args))
		return
	}
	optional := dir != "include"
	if fc.depth >= p.opts.MaxIncludeDepth {
		p.caveat(fc, lineNo, CaveatIncludeLimit,
			fmt.Sprintf("include depth limit reached (%d): %s", p.opts.MaxIncludeDepth, args))
		return
	}
	for _, field := range strings.Fields(args) {
		resolved, err := resolveSlash(p.anchor, field)
		if err != nil {
			p.caveat(fc, lineNo, CaveatUnsupported, "bad include path: "+err.Error())
			continue
		}
		key := pathKey(resolved)
		if p.seenFiles[key] {
			p.caveat(fc, lineNo, CaveatIncludeLimit, "include cycle: "+resolved)
			continue
		}
		if p.read == nil {
			p.caveat(fc, lineNo, CaveatUnsupported, "include without reader: "+resolved)
			continue
		}
		data, err := p.read(resolved)
		if err != nil {
			if !optional {
				p.caveat(fc, lineNo, CaveatIncludeLimit, "include failed: "+resolved+": "+err.Error())
			}
			continue
		}
		p.res.Included = append(p.res.Included, resolved)
		p.parseFile(data, resolved, fc.depth+1)
	}
}

// isDefineStart reports whether the line opens a define block.
func isDefineStart(line string) bool {
	return line == "define" || strings.HasPrefix(line, "define ") || strings.HasPrefix(line, "define\t")
}

// isDefined reports whether name exists in the variable table (including empty).
func (p *parser) isDefined(name string) bool {
	e, ok := p.vars[name]
	return ok && e.defined
}

// cleanBaseDir normalizes an anchor directory to a cleaned slash path.
func cleanBaseDir(baseDir string) string {
	b := strings.ReplaceAll(baseDir, `\`, "/")
	if b == "" {
		b = "."
	}
	// Reuse the config package's cleaning semantics through resolveSlash on
	// an absolute-agnostic base: implement locally to stay dependency-free of
	// internal/config internals.
	return cleanSlashLocal(b)
}

func cleanSlashLocal(s string) string {
	return path.Clean(s)
}

// resolveSlash resolves p against base (cleaned slash path). Relative paths
// are joined to base; absolute Unix/Windows paths are kept.
func resolveSlash(base, p string) (string, error) {
	ps := strings.ReplaceAll(p, `\`, "/")
	if ps == "" {
		return "", errorsNew("empty path")
	}
	if isAbsSlashLocal(ps) {
		return path.Clean(ps), nil
	}
	bs := cleanSlashLocal(base)
	return path.Clean(bs + "/" + ps), nil
}

func isAbsSlashLocal(s string) bool {
	if strings.HasPrefix(s, "/") {
		return true
	}
	if len(s) >= 3 && isASCIIAlphaLocal(s[0]) && s[1] == ':' && s[2] == '/' {
		return true
	}
	return false
}

func isASCIIAlphaLocal(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// pathKey returns a normalized lookup key for cycle detection.
func pathKey(p string) string {
	return cleanSlashLocal(strings.ReplaceAll(p, `\`, "/"))
}

// errorsNew avoids importing errors twice in this file.
func errorsNew(s string) error { return fmt.Errorf("%s", s) }
