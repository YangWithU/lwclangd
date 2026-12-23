package makefile

import (
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
)

// Parse parses one Makefile's text as a single make invocation. anchorDir is
// the invocation working directory; relative include paths are resolved
// against it. A nil read disables include recursion. Recursive make recipes
// are not followed by Parse (use ParseTree). Per-line problems become caveats,
// never errors; the error return is reserved for text exceeding MaxFileSize.
func Parse(text []byte, anchorDir string, read ReadFunc, opts ParseOptions) (*Result, error) {
	opts = normalizeOptions(opts)
	if opts.MaxFileSize > 0 && len(text) > opts.MaxFileSize {
		return nil, ErrTooLarge
	}
	res := &Result{}
	tree := &treeState{
		res:     res,
		opts:    opts,
		read:    read,
		follow:  false,
		visited: map[string]bool{},
	}
	anchor := cleanBaseDir(anchorDir)
	scope := &Scope{Directory: filepath.FromSlash(anchor)}
	tree.scopes = append(tree.scopes, scope)
	env := envVars(opts.Env)
	p := newInvocationParser(tree, anchor, "", 0, 0, env, "make")
	p.scope = scope
	p.parseFile(text, "", 0)
	p.extractInheritedTokens(env, fileCtx{})
	finalizeTree(tree)
	return res, nil
}

// ParseTree parses a Makefile tree starting from topText (the content of
// topMakefile) invoked with working directory invocationDir. It follows
// recursive make invocations found in recipe lines, reading child makefiles
// and includes through read. topMakefile is resolved against invocationDir;
// an empty name defaults to "Makefile". All paths are slash-normalized
// internally; Scope.Directory and Scope.Makefile use the host separator.
func ParseTree(topText []byte, invocationDir, topMakefile string, read ReadFunc, opts ParseOptions) (*Result, error) {
	opts = normalizeOptions(opts)
	if opts.MaxFileSize > 0 && len(topText) > opts.MaxFileSize {
		return nil, ErrTooLarge
	}
	invDir := cleanBaseDir(invocationDir)
	if strings.TrimSpace(topMakefile) == "" {
		topMakefile = "Makefile"
	}
	topSlash, err := resolveSlash(invDir, topMakefile)
	if err != nil {
		return nil, fmt.Errorf("makefile: top makefile: %w", err)
	}
	res := &Result{}
	tree := &treeState{
		res:     res,
		opts:    opts,
		read:    read,
		follow:  true,
		visited: map[string]bool{},
	}
	scope := &Scope{
		Directory: filepath.FromSlash(invDir),
		Makefile:  filepath.FromSlash(topSlash),
	}
	tree.scopes = append(tree.scopes, scope)
	tree.visited[visitKey(invDir, topSlash)] = true
	env := envVars(opts.Env)
	p := newInvocationParser(tree, invDir, topSlash, 0, 0, env, "make")
	p.scope = scope
	p.parseFile(topText, topSlash, 0)
	p.extractInheritedTokens(env, fileCtx{top: topSlash, file: topSlash})
	finalizeTree(tree)
	return res, nil
}

// normalizeOptions fills zero option fields with DefaultParseOptions values.
func normalizeOptions(opts ParseOptions) ParseOptions {
	def := DefaultParseOptions()
	if opts.MaxIncludeDepth <= 0 {
		opts.MaxIncludeDepth = def.MaxIncludeDepth
	}
	if opts.MaxCondDepth <= 0 {
		opts.MaxCondDepth = def.MaxCondDepth
	}
	if opts.MaxExpandDepth <= 0 {
		opts.MaxExpandDepth = def.MaxExpandDepth
	}
	if opts.MaxFileSize <= 0 {
		opts.MaxFileSize = def.MaxFileSize
	}
	if opts.MaxMakeDepth <= 0 {
		opts.MaxMakeDepth = def.MaxMakeDepth
	}
	if opts.MaxMakeFiles <= 0 {
		opts.MaxMakeFiles = def.MaxMakeFiles
	}
	if opts.MaxCaveats <= 0 {
		opts.MaxCaveats = def.MaxCaveats
	}
	if opts.MaxExpandSteps <= 0 {
		opts.MaxExpandSteps = def.MaxExpandSteps
	}
	return opts
}

// varOrigin records where a variable value came from.
type varOrigin int

const (
	originFile varOrigin = iota
	originCommandLine
	originEnvironment
	originBuiltin
)

// expansion is the expanded text of a variable plus a flag recording whether
// any function call, undefined reference, or cycle was dropped.
type expansion struct {
	text     string
	lossy    bool
	defined  bool
	simple   bool // stored text is already expanded (:=) or builtin
	exported bool
	origin   varOrigin
}

// treeState is shared by all invocations of one parse.
type treeState struct {
	res       *Result
	opts      ParseOptions
	read      ReadFunc
	follow    bool
	visited   map[string]bool // (cwd, makefile) recursive cycle detection
	fileCount int
	scopes    []*Scope
	steps     int
}

type parser struct {
	anchor         string // cleaned slash invocation cwd
	read           ReadFunc
	opts           ParseOptions
	res            *Result
	vars           map[string]expansion
	seenFiles      map[string]bool // per-invocation include cycle detection
	cond           condStack
	topPath        string // slash path of this invocation's top Makefile
	deepCondWarned bool

	tree          *treeState
	scope         *Scope
	exportedNames map[string]bool
	replacedNames map[string]bool
	exportAll     bool
	depth         int // make recursion depth (0 = root invocation)
	level         int // MAKELEVEL
	steps         int // fallback budget for direct parser construction
}

// fileCtx is the per-file parse context.
type fileCtx struct {
	top   string // slash path of the invocation's top Makefile
	file  string // slash path of the file being parsed
	depth int    // include depth (0 = top level)
}

func newInvocationParser(tree *treeState, anchor, topPath string, depth, level int, inherited map[string]expansion, makeVal string) *parser {
	p := &parser{
		anchor:        anchor,
		read:          tree.read,
		opts:          tree.opts,
		res:           tree.res,
		vars:          make(map[string]expansion, len(inherited)+8),
		seenFiles:     map[string]bool{},
		topPath:       topPath,
		tree:          tree,
		exportedNames: map[string]bool{},
		replacedNames: map[string]bool{},
		depth:         depth,
		level:         level,
	}
	for name, e := range inherited {
		p.vars[name] = e
	}
	p.setBuiltin("CURDIR", anchor)
	p.setBuiltin("MAKE", makeVal)
	p.setBuiltin("MAKELEVEL", strconv.Itoa(level))
	p.setBuiltin("MAKEFILE_LIST", "")
	return p
}

func (p *parser) setBuiltin(name, value string) {
	p.vars[name] = expansion{
		text:    value,
		defined: true,
		simple:  true,
		origin:  originBuiltin,
	}
}

func envVars(env map[string]string) map[string]expansion {
	if len(env) == 0 {
		return nil
	}
	out := make(map[string]expansion, len(env))
	for name, value := range env {
		if name == "" || !validVarName(name) {
			continue
		}
		out[name] = expansion{
			text:     value,
			defined:  true,
			simple:   true,
			exported: true,
			origin:   originEnvironment,
		}
	}
	return out
}

func isBuiltinVarName(name string) bool {
	switch name {
	case "CURDIR", "MAKE", "MAKELEVEL", "MAKEFILE_LIST":
		return true
	}
	return false
}

func (p *parser) caveat(fc fileCtx, line int, kind CaveatKind, detail string) {
	c := Caveat{MakefilePath: fc.top, Line: line, Kind: kind, Detail: detail}
	var total int
	if p.tree != nil {
		total = len(p.tree.res.Caveats)
	} else if p.res != nil {
		total = len(p.res.Caveats)
	}
	max := p.opts.MaxCaveats
	if max <= 0 {
		max = DefaultParseOptions().MaxCaveats
	}
	if total >= max {
		return
	}
	if p.scope != nil {
		p.scope.Caveats = append(p.scope.Caveats, c)
	}
	if p.tree != nil {
		p.tree.res.Caveats = append(p.tree.res.Caveats, c)
	} else if p.res != nil {
		p.res.Caveats = append(p.res.Caveats, c)
	}
}

// sourceTag builds the provenance tag for an extracted item.
func sourceTag(fc fileCtx, line int) SourceTag {
	return SourceTag{MakefilePath: fc.top, Line: line, File: fc.file}
}

// parseFile parses one file's text at the given include depth (0 = top level).
func (p *parser) parseFile(text []byte, filePath string, depth int) {
	if p.tree != nil && p.tree.opts.MaxMakeFiles > 0 && p.tree.fileCount >= p.tree.opts.MaxMakeFiles {
		p.caveat(fileCtx{top: p.topPath, file: filePath, depth: depth}, 0, CaveatRecursionLimit,
			fmt.Sprintf("make file limit reached (%d): %s", p.tree.opts.MaxMakeFiles, filePath))
		return
	}
	if p.tree != nil {
		p.tree.fileCount++
	}
	if depth == 0 {
		p.topPath = filePath
		if filePath == "" {
			p.seenFiles[""] = true
		} else {
			p.seenFiles[pathKey(filePath)] = true
		}
	} else {
		p.seenFiles[pathKey(filePath)] = true
		if depth > p.opts.MaxIncludeDepth {
			return // caller already recorded the caveat
		}
	}
	if filePath != "" {
		p.appendMakefileList(filePath)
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

func (p *parser) appendMakefileList(filePath string) {
	cur := ""
	if e, ok := p.vars["MAKEFILE_LIST"]; ok {
		cur = e.text
	}
	if cur == "" {
		cur = filePath
	} else {
		cur += " " + filePath
	}
	p.vars["MAKEFILE_LIST"] = expansion{
		text:    cur,
		defined: true,
		simple:  true,
		origin:  originBuiltin,
	}
}

// parseLine handles one logical line.
func (p *parser) parseLine(ln logicalLine, fc fileCtx) {
	// Tab semantics: a tab-indented line is a recipe line. Recipe flags are
	// never extracted; recipe lines are inspected only for recursive make
	// invocations when ParseTree is active.
	if strings.HasPrefix(ln.text, "\t") {
		if !p.cond.collecting() {
			return
		}
		if p.tree != nil && p.tree.follow {
			p.recipeLine(ln.text, ln.line, fc)
		}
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

type assignMeta struct {
	exported   bool
	unexported bool
	override   bool
}

// statement parses a variable assignment, include line, or other statement.
func (p *parser) statement(line string, lineNo int, fc fileCtx) {
	if dir, args, ok := splitInclude(line); ok {
		p.doInclude(dir, args, lineNo, fc)
		return
	}
	rest, meta := parseAssignPrefixes(line)
	if rest == "" {
		if meta.exported && !meta.unexported {
			p.exportAll = true
		} else if meta.unexported {
			p.exportAll = false
		}
		return
	}
	if targetSpecific(rest) {
		p.caveat(fc, lineNo, CaveatUnsupported, "target-specific variable: "+truncateDetail(rest))
		return
	}
	if p.assignment(rest, lineNo, fc, meta) {
		return
	}
	// `export FOO` / `unexport FOO` without an assignment: mark names.
	if meta.exported || meta.unexported {
		for _, name := range strings.Fields(rest) {
			if !validVarName(name) {
				continue
			}
			if meta.unexported {
				delete(p.exportedNames, name)
				if e, ok := p.vars[name]; ok {
					e.exported = false
					p.vars[name] = e
				}
				continue
			}
			p.exportedNames[name] = true
			if e, ok := p.vars[name]; ok {
				e.exported = true
				p.vars[name] = e
			}
		}
		return
	}
	// Anything else (rules, .PHONY, vpath, pattern rules) is ignored silently.
}

// parseAssignPrefixes strips any sequence of export/unexport/override prefixes.
func parseAssignPrefixes(line string) (string, assignMeta) {
	var meta assignMeta
	rest := line
	for {
		switch {
		case hasPrefixWord(rest, "override"):
			meta.override = true
			rest = strings.TrimLeft(rest[len("override"):], " \t")
		case hasPrefixWord(rest, "export"):
			meta.exported = true
			rest = strings.TrimLeft(rest[len("export"):], " \t")
		case hasPrefixWord(rest, "unexport"):
			meta.unexported = true
			rest = strings.TrimLeft(rest[len("unexport"):], " \t")
		default:
			return rest, meta
		}
	}
}

// hasPrefixWord reports whether line starts with kw followed by whitespace or
// end of line.
func hasPrefixWord(line, kw string) bool {
	if !strings.HasPrefix(line, kw) {
		return false
	}
	if len(line) == len(kw) {
		return true
	}
	c := line[len(kw)]
	return c == ' ' || c == '\t'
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
func (p *parser) assignment(line string, lineNo int, fc fileCtx, meta assignMeta) bool {
	name, op, rhs, ok := splitAssign(line)
	if !ok {
		return false
	}
	if !validVarName(name) {
		p.caveat(fc, lineNo, CaveatUnsupported, "unsupported variable name: "+truncateDetail(name))
		return true
	}
	prev, exists := p.vars[name]
	if exists && prev.origin == originCommandLine && !meta.override {
		return true
	}
	if op == "?=" && exists {
		return true
	}
	// Expand the right-hand side now for token extraction and caveats. For
	// `=` the raw text is stored so deferred variables (notably $(call)
	// function bodies using $(1)) expand with later bindings.
	expNow := p.expand(rhs, fc, 0)
	if expNow.lossy {
		p.caveat(fc, lineNo, CaveatShellExpr, "unresolvable expansion in "+name)
	}
	p.extractTokens(expNow, lineNo, fc)

	exported := meta.exported || p.exportAll || p.exportedNames[name]
	if meta.unexported {
		exported = false
	}
	origin := originFile
	if exists {
		switch prev.origin {
		case originCommandLine, originEnvironment:
			origin = prev.origin
			if prev.exported {
				exported = true
			}
		}
		if prev.exported && !meta.unexported {
			exported = true
		}
	}
	if meta.override && exists && prev.origin == originCommandLine {
		origin = originCommandLine
	}

	var next expansion
	next.defined = true
	next.exported = exported
	next.origin = origin
	switch op {
	case "+=":
		if exists && prev.simple {
			text := prev.text
			if text != "" && expNow.text != "" {
				text += " "
			}
			next.text = text + expNow.text
			next.lossy = prev.lossy || expNow.lossy
			next.simple = true
		} else {
			text := ""
			if exists {
				text = prev.text
			}
			if text != "" && rhs != "" {
				text += " "
			}
			next.text = text + rhs
			next.simple = false
		}
	case ":=":
		next.text = expNow.text
		next.lossy = expNow.lossy
		next.simple = true
	default: // "=", "?="
		next.text = rhs
		next.simple = false
	}
	p.vars[name] = next
	if op == "=" || op == ":=" || op == "?=" {
		p.replacedNames[name] = true
	}
	if exported {
		p.exportedNames[name] = true
	}
	if meta.unexported {
		delete(p.exportedNames, name)
	}
	return true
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

// doInclude handles include / -include / sinclude. The argument list is
// expanded first; relative paths anchor to the invocation cwd (p.anchor).
func (p *parser) doInclude(dir, args string, lineNo int, fc fileCtx) {
	exp := p.expand(args, fc, 0)
	if exp.lossy {
		p.caveat(fc, lineNo, CaveatUnsupported, "unresolved include: "+truncateDetail(args))
		return
	}
	if strings.ContainsAny(exp.text, "*?[") {
		p.caveat(fc, lineNo, CaveatUnsupported, "wildcard include not supported: "+truncateDetail(exp.text))
		return
	}
	optional := dir != "include"
	if fc.depth >= p.opts.MaxIncludeDepth {
		p.caveat(fc, lineNo, CaveatIncludeLimit,
			fmt.Sprintf("include depth limit reached (%d): %s", p.opts.MaxIncludeDepth, exp.text))
		return
	}
	for _, field := range strings.Fields(exp.text) {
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
		if p.tree != nil && p.tree.opts.MaxMakeFiles > 0 && p.tree.fileCount >= p.tree.opts.MaxMakeFiles {
			p.caveat(fc, lineNo, CaveatRecursionLimit,
				fmt.Sprintf("make file limit reached (%d): %s", p.tree.opts.MaxMakeFiles, resolved))
			continue
		}
		data, err := p.read(resolved)
		if err != nil {
			if !optional {
				p.caveat(fc, lineNo, CaveatIncludeLimit, "include failed: "+resolved+": "+err.Error())
			}
			continue
		}
		if p.opts.MaxFileSize > 0 && len(data) > p.opts.MaxFileSize {
			p.caveat(fc, lineNo, CaveatIncludeLimit, "include too large: "+resolved)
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

// --- recursive make recognition ---

const makeSentinel = "\x01MAKE\x01"

// recipeLine inspects a tab-indented recipe line for recursive make calls.
func (p *parser) recipeLine(line string, lineNo int, fc fileCtx) {
	raw := strings.TrimLeft(line, " \t")
	// Strip make recipe prefixes (@, -, +) and whitespace.
	i := 0
	for i < len(raw) {
		switch raw[i] {
		case ' ', '\t', '@', '-', '+':
			i++
			continue
		}
		break
	}
	cmd := raw[i:]
	if !strings.Contains(cmd, "$(MAKE)") && !strings.Contains(cmd, "${MAKE}") {
		return
	}
	sentinelLine := replaceMakeRefs(cmd)
	autoVar := hasAutoVar(cmd)
	exp := p.expand(sentinelLine, fc, 0)

	shellCwd := p.anchor
	cwdValid := true
	for _, seg := range splitShellSegments(exp.text) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		tokens := splitTokens(seg)
		if len(tokens) == 0 {
			continue
		}
		if tokens[0] == "cd" {
			if len(tokens) < 2 {
				cwdValid = false
				continue
			}
			dir := tokens[1]
			if dir == "" || strings.Contains(dir, "$") {
				cwdValid = false
				continue
			}
			resolved, err := resolveSlash(shellCwd, dir)
			if err != nil {
				cwdValid = false
				continue
			}
			shellCwd = resolved
			continue
		}
		idx := 0
		for idx < len(tokens) {
			if tokens[idx] == makeSentinel {
				break
			}
			// Leading shell VAR=value assignments before $(MAKE).
			if _, _, _, ok := splitCmdOverride(tokens[idx]); ok {
				idx++
				continue
			}
			break
		}
		if idx >= len(tokens) || tokens[idx] != makeSentinel {
			continue // not a make command (e.g. echo)
		}
		dirArg, hasDir, makefileArg, overrides := parseMakeCommandArgs(tokens[idx+1:])
		var childDir string
		dirUnresolved := false
		if !cwdValid {
			dirUnresolved = true
		} else if !hasDir {
			childDir = shellCwd
		} else if dirArg == "" || strings.ContainsAny(dirArg, "$"+makeSentinel) {
			dirUnresolved = true
		} else {
			resolved, err := resolveSlash(shellCwd, dirArg)
			if err != nil {
				dirUnresolved = true
			} else {
				childDir = resolved
			}
		}
		if dirUnresolved {
			if autoVar && cwdValid && p.opts.ListDirs != nil {
				p.scanFallback(shellCwd, overrides, fc, lineNo)
			} else {
				p.caveat(fc, lineNo, CaveatUnsupported, "unresolved recursive make directory: "+truncateDetail(cmd))
			}
			continue
		}
		if exp.lossy && !autoVar {
			p.caveat(fc, lineNo, CaveatUnsupported, "unresolved expansion in recursive make: "+truncateDetail(cmd))
		}
		p.followRecursive(childDir, makefileArg, overrides, fc, lineNo)
	}
}

// replaceMakeRefs replaces $(MAKE) / ${MAKE} with makeSentinel while
// preserving $$ escapes.
func replaceMakeRefs(s string) string {
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '$' {
			out.WriteByte(s[i])
			i++
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			out.WriteString("$$")
			i += 2
			continue
		}
		if strings.HasPrefix(s[i:], "$(MAKE)") {
			out.WriteString(makeSentinel)
			i += len("$(MAKE)")
			continue
		}
		if strings.HasPrefix(s[i:], "${MAKE}") {
			out.WriteString(makeSentinel)
			i += len("${MAKE}")
			continue
		}
		out.WriteByte(s[i])
		i++
	}
	return out.String()
}

// hasAutoVar reports whether s references an automatic variable such as $@.
func hasAutoVar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '$' {
			continue
		}
		if i+1 < len(s) && s[i+1] == '$' {
			i++
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '@', '<', '^', '*', '?', '%':
			return true
		case '(', '{':
			if i+3 < len(s) {
				c := s[i+2]
				if s[i+3] == ')' || s[i+3] == '}' {
					switch c {
					case '@', '<', '^', '*', '?', '%':
						return true
					}
				}
			}
		}
	}
	return false
}

// splitShellSegments splits a shell command line on top-level &&, || and ;
// while respecting quotes and backslash escapes.
func splitShellSegments(s string) []string {
	var out []string
	start := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if quote != 0 {
			if c == '\\' && quote == '"' && i+1 < len(s) {
				i++
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '\'', '"':
			quote = c
		case '\\':
			if i+1 < len(s) {
				i++
			}
		case ';':
			out = append(out, s[start:i])
			start = i + 1
		case '&':
			if i+1 < len(s) && s[i+1] == '&' {
				out = append(out, s[start:i])
				i++
				start = i + 1
			}
		case '|':
			if i+1 < len(s) && s[i+1] == '|' {
				out = append(out, s[start:i])
				i++
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

type cmdOverride struct {
	name string
	op   string
	val  string
}

// parseMakeCommandArgs extracts -C/--directory, -f/--file and VAR=value
// overrides from the arguments following $(MAKE).
func parseMakeCommandArgs(tokens []string) (dir string, hasDir bool, makefile string, overrides []cmdOverride) {
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		switch {
		case t == "-C" || t == "--directory":
			hasDir = true
			if i+1 < len(tokens) {
				i++
				dir = tokens[i]
			} else {
				dir = ""
			}
		case strings.HasPrefix(t, "-C") && len(t) > 2 && !strings.HasPrefix(t, "--"):
			hasDir = true
			dir = t[2:]
		case strings.HasPrefix(t, "--directory="):
			hasDir = true
			dir = strings.TrimPrefix(t, "--directory=")
		case t == "-f" || t == "--file":
			if i+1 < len(tokens) {
				i++
				makefile = tokens[i]
			}
		case strings.HasPrefix(t, "-f") && len(t) > 2 && !strings.HasPrefix(t, "--"):
			makefile = t[2:]
		case strings.HasPrefix(t, "--file="):
			makefile = strings.TrimPrefix(t, "--file=")
		default:
			if name, op, val, ok := splitCmdOverride(t); ok {
				overrides = append(overrides, cmdOverride{name: name, op: op, val: val})
			}
		}
	}
	return dir, hasDir, makefile, overrides
}

// splitCmdOverride parses NAME=value, NAME:=value, NAME+=value or
// NAME?=value.
func splitCmdOverride(tok string) (name, op, val string, ok bool) {
	if tok == "" || strings.HasPrefix(tok, "-") {
		return "", "", "", false
	}
	eq := strings.IndexByte(tok, '=')
	if eq <= 0 {
		return "", "", "", false
	}
	name = tok[:eq]
	op = "="
	switch {
	case strings.HasSuffix(name, ":"):
		name = strings.TrimSuffix(name, ":")
		op = ":="
	case strings.HasSuffix(name, "+"):
		name = strings.TrimSuffix(name, "+")
		op = "+="
	case strings.HasSuffix(name, "?"):
		name = strings.TrimSuffix(name, "?")
		op = "?="
	}
	if !validVarName(name) {
		return "", "", "", false
	}
	return name, op, tok[eq+1:], true
}

// followRecursive reads the child makefile for a recursive make invocation and
// parses it as an independent scope.
func (p *parser) followRecursive(childDir, makefileArg string, overrides []cmdOverride, fc fileCtx, lineNo int) {
	if p.depth+1 > p.opts.MaxMakeDepth {
		p.caveat(fc, lineNo, CaveatRecursionLimit,
			fmt.Sprintf("recursion depth limit reached (%d): %s", p.opts.MaxMakeDepth, childDir))
		return
	}
	if p.tree != nil && p.tree.opts.MaxMakeFiles > 0 && p.tree.fileCount >= p.tree.opts.MaxMakeFiles {
		p.caveat(fc, lineNo, CaveatRecursionLimit,
			fmt.Sprintf("make file limit reached (%d): %s", p.tree.opts.MaxMakeFiles, childDir))
		return
	}
	if p.read == nil {
		p.caveat(fc, lineNo, CaveatUnsupported, "recursive make without reader: "+childDir)
		return
	}
	var childPath string
	var data []byte
	var err error
	if makefileArg != "" {
		childPath, err = resolveSlash(childDir, makefileArg)
		if err != nil {
			p.caveat(fc, lineNo, CaveatUnsupported, "bad recursive makefile path: "+err.Error())
			return
		}
		data, err = p.read(childPath)
		if err != nil {
			p.caveat(fc, lineNo, CaveatIncludeLimit, "recursive makefile failed: "+childPath+": "+err.Error())
			return
		}
	} else {
		for _, name := range makefileCandidates() {
			cand, rerr := resolveSlash(childDir, name)
			if rerr != nil {
				continue
			}
			d, rerr := p.read(cand)
			if rerr != nil {
				continue
			}
			childPath = cand
			data = d
			err = nil
			break
		}
		if childPath == "" {
			p.caveat(fc, lineNo, CaveatUnsupported, "recursive make: no makefile in "+childDir)
			return
		}
	}
	p.parseChildInvocation(childDir, childPath, data, overrides, fc, lineNo)
}

// makefileCandidates lists GNU make's default makefile lookup order.
func makefileCandidates() []string {
	return []string{"GNUmakefile", "makefile", "Makefile"}
}

func (p *parser) parseChildInvocation(childDir, childPath string, data []byte, overrides []cmdOverride, fc fileCtx, lineNo int) {
	if p.tree != nil && p.tree.opts.MaxMakeFiles > 0 && p.tree.fileCount >= p.tree.opts.MaxMakeFiles {
		p.caveat(fc, lineNo, CaveatRecursionLimit,
			fmt.Sprintf("make file limit reached (%d): %s", p.tree.opts.MaxMakeFiles, childDir))
		return
	}
	if p.depth+1 > p.opts.MaxMakeDepth {
		p.caveat(fc, lineNo, CaveatRecursionLimit,
			fmt.Sprintf("recursion depth limit reached (%d): %s", p.opts.MaxMakeDepth, childDir))
		return
	}
	key := visitKey(childDir, childPath)
	if p.tree != nil && p.tree.visited[key] {
		p.caveat(fc, lineNo, CaveatRecursionLimit, "recursive make cycle: "+childDir+" ("+childPath+")")
		return
	}
	if p.tree != nil {
		p.tree.visited[key] = true
	}
	inherited := p.propagatedVars()
	applyCmdOverrides(inherited, overrides)
	scope := &Scope{
		Directory: filepath.FromSlash(childDir),
		Makefile:  filepath.FromSlash(childPath),
	}
	if p.tree != nil {
		p.tree.scopes = append(p.tree.scopes, scope)
	}
	makeVal := "make"
	if e, ok := p.vars["MAKE"]; ok && e.text != "" {
		makeVal = e.text
	}
	child := newInvocationParser(p.tree, childDir, childPath, p.depth+1, p.level+1, inherited, makeVal)
	child.scope = scope
	child.read = p.read
	child.parseFile(data, childPath, 0)
	child.extractInheritedTokens(inherited, fileCtx{top: childPath, file: childPath})
}

// propagatedVars returns the variables visible to a child make invocation:
// exported variables, command-line overrides, and environment variables.
// Ordinary parent variables are not propagated.
func (p *parser) propagatedVars() map[string]expansion {
	out := map[string]expansion{}
	for name, e := range p.vars {
		if !e.defined || isBuiltinVarName(name) || e.origin == originBuiltin {
			continue
		}
		if !(e.exported || p.exportedNames[name] || p.exportAll ||
			e.origin == originCommandLine || e.origin == originEnvironment) {
			continue
		}
		exp := e
		if strings.ContainsRune(e.text, '$') {
			fc := fileCtx{top: p.topPath, file: p.topPath}
			r := p.expand(e.text, fc, 0)
			exp = expansion{
				text:     r.text,
				lossy:    r.lossy || e.lossy,
				defined:  true,
				simple:   true,
				exported: true,
				origin:   e.origin,
			}
		} else {
			exp.exported = true
			exp.simple = true
		}
		out[name] = exp
	}
	return out
}

func applyCmdOverrides(vars map[string]expansion, overrides []cmdOverride) {
	for _, ov := range overrides {
		prev, exists := vars[ov.name]
		switch ov.op {
		case "+=":
			text := ""
			if exists {
				text = prev.text
			}
			if text != "" && ov.val != "" {
				text += " "
			}
			vars[ov.name] = expansion{
				text:     text + ov.val,
				lossy:    prev.lossy,
				defined:  true,
				simple:   true,
				exported: true,
				origin:   originCommandLine,
			}
		case "?=":
			if exists {
				continue
			}
			vars[ov.name] = expansion{
				text:     ov.val,
				defined:  true,
				simple:   true,
				exported: true,
				origin:   originCommandLine,
			}
		default: // "=", ":="
			vars[ov.name] = expansion{
				text:     ov.val,
				defined:  true,
				simple:   true,
				exported: true,
				origin:   originCommandLine,
			}
		}
	}
}

// scanFallback implements the bounded directory-scan fallback for recursive
// make invocations whose directory depends on automatic variables.
func (p *parser) scanFallback(cwd string, overrides []cmdOverride, fc fileCtx, lineNo int) {
	if p.read == nil {
		p.caveat(fc, lineNo, CaveatUnsupported, "recursive make without reader: "+cwd)
		return
	}
	if p.opts.ListDirs == nil {
		p.caveat(fc, lineNo, CaveatUnsupported, "unresolved recursive make directory: "+cwd)
		return
	}
	names, err := p.opts.ListDirs(cwd)
	if err != nil {
		p.caveat(fc, lineNo, CaveatUnsupported, "recursive make directory scan failed: "+cwd+": "+err.Error())
		return
	}
	sort.Strings(names)
	scanned := 0
	for _, name := range names {
		if scanned >= maxScanDirs {
			break
		}
		if name == "" || strings.ContainsAny(name, "/\\") || strings.HasPrefix(name, ".") {
			continue
		}
		if name == "build" || name == "vendor" || name == "node_modules" {
			continue
		}
		scanned++
		childDir, err := resolveSlash(cwd, name)
		if err != nil {
			continue
		}
		var childPath string
		var data []byte
		for _, mk := range makefileCandidates() {
			cand, rerr := resolveSlash(childDir, mk)
			if rerr != nil {
				continue
			}
			d, rerr := p.read(cand)
			if rerr != nil {
				continue
			}
			childPath = cand
			data = d
			break
		}
		if childPath == "" {
			continue
		}
		p.caveat(fc, lineNo, CaveatUnsupported,
			"recursive make with automatic variable; scanned subdirectories of "+cwd)
		p.parseChildInvocation(childDir, childPath, data, overrides, fc, lineNo)
	}
	if scanned == 0 {
		p.caveat(fc, lineNo, CaveatUnsupported, "unresolved recursive make directory: "+cwd)
	}
}

// extractInheritedTokens records semantic flags carried into this invocation
// by exported, command-line, or environment variables.
func (p *parser) extractInheritedTokens(vars map[string]expansion, fc fileCtx) {
	if len(vars) == 0 {
		return
	}
	names := make([]string, 0, len(vars))
	for name := range vars {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		e := vars[name]
		if !e.defined || p.replacedNames[name] {
			continue
		}
		p.extractTokens(expansion{text: e.text, lossy: e.lossy}, 0, fc)
	}
}

// finalizeTree builds Result.Scopes and the aggregate Result.Flags.
func finalizeTree(tree *treeState) {
	if tree == nil || tree.res == nil {
		return
	}
	res := tree.res
	res.Scopes = make([]Scope, len(tree.scopes))
	for i, sc := range tree.scopes {
		res.Scopes[i] = *sc
	}
	res.Flags = mergeScopes(tree.scopes)
}

func mergeScopes(scopes []*Scope) ExtractedFlags {
	var out ExtractedFlags
	for _, sc := range scopes {
		if sc == nil {
			continue
		}
		for _, d := range sc.Flags.Defines {
			dup := false
			for _, x := range out.Defines {
				if x.Value == d.Value {
					dup = true
					break
				}
			}
			if !dup {
				out.Defines = append(out.Defines, d)
			}
		}
		for _, inc := range sc.Flags.Includes {
			dup := false
			for _, x := range out.Includes {
				if x.Path == inc.Path && x.IsSystem == inc.IsSystem {
					dup = true
					break
				}
			}
			if !dup {
				out.Includes = append(out.Includes, inc)
			}
		}
		if sc.Flags.Std != "" {
			out.Std = sc.Flags.Std
		}
	}
	return out
}

// --- path helpers (pure, host-agnostic) ---

// cleanBaseDir normalizes an anchor directory to a cleaned slash path.
func cleanBaseDir(baseDir string) string {
	b := normalizeSlashLocal(baseDir)
	if b == "" {
		b = "."
	}
	return cleanSlashLocal(b)
}

func normalizeSlashLocal(p string) string {
	return strings.ReplaceAll(p, `\`, "/")
}

func isDriveRelativeLocal(s string) bool {
	if len(s) < 2 || !isASCIIAlphaLocal(s[0]) || s[1] != ':' {
		return false
	}
	return len(s) == 2 || s[2] != '/'
}

func isAbsSlashLocal(s string) bool {
	if strings.HasPrefix(s, "/") {
		return true
	}
	return len(s) >= 3 && isASCIIAlphaLocal(s[0]) && s[1] == ':' && s[2] == '/'
}

func isWindowsSlashPathLocal(s string) bool {
	if strings.HasPrefix(s, "//") {
		return true
	}
	return len(s) >= 3 && isASCIIAlphaLocal(s[0]) && s[1] == ':' && s[2] == '/'
}

func cleanSlashLocal(s string) string {
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		rest := strings.TrimLeft(s[2:], "/")
		if rest == "" {
			return "//"
		}
		return "//" + strings.TrimPrefix(path.Clean("/"+rest), "/")
	}
	if len(s) >= 3 && isASCIIAlphaLocal(s[0]) && s[1] == ':' && s[2] == '/' {
		return s[:2] + path.Clean(s[2:])
	}
	return path.Clean(s)
}

func isASCIIAlphaLocal(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// resolveSlash resolves p against base (cleaned slash path). Relative paths
// are joined to base; absolute Unix/Windows/UNC paths are kept.
func resolveSlash(base, p string) (string, error) {
	ps := normalizeSlashLocal(p)
	if ps == "" {
		return "", fmt.Errorf("empty path")
	}
	if isDriveRelativeLocal(ps) {
		return "", fmt.Errorf("drive-relative path %q is not supported", p)
	}
	if isAbsSlashLocal(ps) {
		return cleanSlashLocal(ps), nil
	}
	bs := cleanBaseDir(base)
	if isDriveRelativeLocal(bs) {
		return "", fmt.Errorf("drive-relative base directory is not supported")
	}
	if strings.HasSuffix(bs, "/") {
		return cleanSlashLocal(bs + ps), nil
	}
	return cleanSlashLocal(bs + "/" + ps), nil
}

// pathKey returns a normalized lookup key for cycle detection.
func pathKey(p string) string {
	s := cleanSlashLocal(normalizeSlashLocal(p))
	if isWindowsSlashPathLocal(s) || runtime.GOOS == "windows" {
		return strings.ToLower(s)
	}
	return s
}

func visitKey(cwd, makefile string) string {
	return pathKey(cwd) + "\x00" + pathKey(makefile)
}
