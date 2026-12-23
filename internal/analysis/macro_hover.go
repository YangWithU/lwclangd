package analysis

import (
	"context"
	"fmt"
	"strings"

	"lwclangd/internal/macroexpand"
	"lwclangd/internal/model"
)

// macroHoverDisplayLimit bounds the expansion text shown in hover, in bytes,
// matching the approved design (clangd MacroContentsLimit default 2048).
// Display truncation happens on a preprocessing-token boundary and is always
// marked; debug mode does not relax this limit.
const macroHoverDisplayLimit = 2048

// macroResolution is the result of resolving one macro name against the
// visible macro candidates for a query position.
type macroResolution struct {
	found       bool
	macro       model.Macro
	file        model.FileID
	conditional bool
	assumed     bool
	ambiguous   bool
	reason      string
}

// macroDefinitionFromModel adapts a model.Macro to the expander definition.
// FunctionLike is set explicitly: model.Macro does not carry the flag, so
// zero-parameter function-like macros are recognized through MacroFunction.
func macroDefinitionFromModel(m model.Macro) macroexpand.Definition {
	params := append([]string(nil), m.Params...)
	return macroexpand.Definition{
		Name:         m.Name,
		Body:         m.Body,
		Params:       params,
		Variadic:     m.Variadic,
		FunctionLike: macroFunctionLike(m),
	}
}

func macroFunctionLike(m model.Macro) bool {
	return len(m.Params) > 0 || m.Variadic || m.Class == model.MacroFunction
}

// opaqueZeroParamMacro reports the data-model ambiguity documented in
// MACRO_EXPANSION_DESIGN §6.6: a zero-parameter function-like macro whose body
// contains # / ## is classified MacroOpaque, which looks identical to an
// object-like opaque macro in model.Macro. We do not guess which form it is.
func opaqueZeroParamMacro(m model.Macro) bool {
	return m.Class == model.MacroOpaque && len(m.Params) == 0 && !m.Variadic
}

func sameMacroDefinition(a, b model.Macro) bool {
	if a.Body != b.Body || a.Variadic != b.Variadic || len(a.Params) != len(b.Params) {
		return false
	}
	for i := range a.Params {
		if a.Params[i] != b.Params[i] {
			return false
		}
	}
	return macroFunctionLike(a) == macroFunctionLike(b)
}

// resolveVisibleMacro applies the shared macro visibility rules to name at
// offset. It uses macroCandidates (current file, HeaderContext, include
// closure, synthetic/injected ordering) and never scans the whole workspace.
func resolveVisibleMacro(env *queryEnv, name string, offset uint32) macroResolution {
	return resolveMacroCandidateList(env.macroCandidates(name, offset))
}

// resolveMacroCandidateList selects the unique visible definition from a
// macroCandidates list. Ordering follows the M0 fix: real source definitions
// before synthetic ones, then include distance. Within the nearest visibility
// tier, active guards win over unknown/assumed guards. Multiple distinct
// definitions across files at that tier are ambiguous (unknown), while a
// same-file later definition wins and identical definitions are deduplicated.
func resolveMacroCandidateList(cands []macroCandidate) macroResolution {
	if len(cands) == 0 {
		return macroResolution{}
	}
	real := cands[0].macro.Span.Valid()
	group := make([]macroCandidate, 0, len(cands))
	for _, c := range cands {
		if c.macro.Span.Valid() != real {
			break
		}
		group = append(group, c)
	}
	if len(group) == 0 {
		return macroResolution{}
	}
	minDist := group[0].distance
	for _, c := range group[1:] {
		if c.distance < minDist {
			minDist = c.distance
		}
	}
	top := make([]macroCandidate, 0, len(group))
	for _, c := range group {
		if c.distance == minDist {
			top = append(top, c)
		}
	}
	var active, conditional []macroCandidate
	for _, c := range top {
		state := c.guard
		if !c.known {
			state = model.GuardUnknown
		}
		if state == model.GuardInactive {
			continue
		}
		if state == model.GuardActive && !c.assumed {
			active = append(active, c)
			continue
		}
		conditional = append(conditional, c)
	}
	chosen := active
	isConditional := false
	if len(chosen) == 0 {
		chosen = conditional
		isConditional = true
	}
	if len(chosen) == 0 {
		return macroResolution{}
	}
	first := chosen[0]
	for _, c := range chosen[1:] {
		if c.file == first.file {
			// Same file: the latest definition before the query wins.
			continue
		}
		if !sameMacroDefinition(c.macro, first.macro) {
			return macroResolution{ambiguous: true, reason: "multiple visible definitions"}
		}
	}
	return macroResolution{
		found:       true,
		macro:       first.macro,
		file:        first.file,
		conditional: isConditional,
		assumed:     first.assumed,
	}
}

// hoverMacroResolver resolves nested macro names during one hover expansion.
// It keeps only per-request state and records diagnostics for debug output.
type hoverMacroResolver struct {
	env    *queryEnv
	offset uint32
	memo   map[string]macroResolution

	conditional     bool
	assumed         bool
	chain           []string
	seen            map[string]bool
	ambiguousNames  []string
	unavailableName string
}

func newHoverMacroResolver(env *queryEnv, offset uint32) *hoverMacroResolver {
	return &hoverMacroResolver{
		env:    env,
		offset: offset,
		memo:   make(map[string]macroResolution),
		seen:   make(map[string]bool),
	}
}

func (r *hoverMacroResolver) Resolve(name string) (macroexpand.Definition, bool) {
	res, ok := r.memo[name]
	if !ok {
		res = resolveVisibleMacro(r.env, name, r.offset)
		r.memo[name] = res
	}
	if res.ambiguous {
		if !containsString(r.ambiguousNames, name) {
			r.ambiguousNames = append(r.ambiguousNames, name)
		}
		return macroexpand.Definition{}, false
	}
	if !res.found {
		return macroexpand.Definition{}, false
	}
	if opaqueZeroParamMacro(res.macro) {
		if r.unavailableName == "" {
			r.unavailableName = name
		}
		return macroexpand.Definition{}, false
	}
	if res.conditional {
		r.conditional = true
		if res.assumed {
			r.assumed = true
		}
	}
	if !r.seen[name] {
		r.seen[name] = true
		r.chain = append(r.chain, name)
	}
	return macroDefinitionFromModel(res.macro), true
}

func containsString(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

type macroExpansionKind uint8

const (
	macroExpansionNone macroExpansionKind = iota
	macroExpansionValue
	macroExpansionUnknown
	macroExpansionUnavailable
	macroExpansionPartial
)

// macroHoverExpansion is the display-only result of wiring macroexpand into
// macro hover. Nothing here is written back into facts or the index.
type macroHoverExpansion struct {
	kind             macroExpansionKind
	text             string
	empty            bool
	displayTruncated bool
	conditional      bool
	assumed          bool
	status           macroexpand.Status
	algorithmTrunc   bool
	reason           string
	steps            int
	depth            int
	tokens           int
	invoked          bool
	chain            []string
	oneLevel         string
	hasOneLevel      bool
	debugNote        string
}

type macroArgScan struct {
	invocation bool
	args       []string
	status     macroexpand.Status
	reason     string
	err        error
}

// scanHoverMacroArgs extracts invocation arguments from the current overlay
// text. It returns invocation=false when the use is not followed by "(" (C11
// 6.10.3 p10); callers then show the definition only.
func (e *Engine) scanHoverMacroArgs(ctx context.Context, q Query, ts targetSet, m model.Macro, opts macroexpand.Options) macroArgScan {
	if err := ctx.Err(); err != nil {
		return macroArgScan{err: err}
	}
	cp, ok := e.facts.(ContentProvider)
	if !ok {
		return macroArgScan{invocation: true, status: macroexpand.StatusUnavailable, reason: "invocation arguments unavailable"}
	}
	src, ok := cp.OverlayContent(q.File)
	if !ok {
		return macroArgScan{invocation: true, status: macroexpand.StatusUnavailable, reason: "invocation arguments unavailable"}
	}
	us := ts.span
	if !us.Valid() || us.Start > us.End || int(us.End) > len(src) || string(src[us.Start:us.End]) != m.Name {
		// A call-site span is wider than the macro name; never treat it as
		// the name or guess arguments from it.
		return macroArgScan{}
	}
	return parseMacroInvocationArgs(ctx, src, int(us.End), m.Name, opts)
}

func parseMacroInvocationArgs(ctx context.Context, src []byte, pos int, macroName string, opts macroexpand.Options) macroArgScan {
	if pos < 0 {
		pos = 0
	}
	if pos > len(src) {
		pos = len(src)
	}
	i := skipMacroTrivia(src, pos)
	if err := ctx.Err(); err != nil {
		return macroArgScan{err: err}
	}
	if i >= len(src) || src[i] != '(' {
		return macroArgScan{}
	}
	i++
	argStart := i
	depth := 0
	commas := 0
	hasContent := false
	var args []string
	completedBytes := 0
	check := func() error {
		return ctx.Err()
	}
	overCap := func() bool {
		return completedBytes+(i-argStart) > opts.MaxArgBytes
	}
	capFailure := func() macroArgScan {
		return macroArgScan{invocation: true, status: macroexpand.StatusPartial,
			reason: fmt.Sprintf("argument total exceeds %d-byte limit", opts.MaxArgBytes)}
	}
	for i < len(src) {
		if i%1024 == 0 {
			if err := check(); err != nil {
				return macroArgScan{invocation: true, err: err}
			}
		}
		if overCap() {
			return capFailure()
		}
		c := src[i]
		if c == '/' && i+1 < len(src) {
			if src[i+1] == '/' {
				i += 2
				for i < len(src) && src[i] != '\n' {
					i++
				}
				if overCap() {
					return capFailure()
				}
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
				if overCap() {
					return capFailure()
				}
				continue
			}
		}
		if c == '"' || c == '\'' {
			i = skipQuotedLiteral(src, i)
			hasContent = true
			if overCap() {
				return capFailure()
			}
			continue
		}
		if c == '\\' && i+1 < len(src) && (src[i+1] == '\n' || src[i+1] == '\r') {
			if src[i+1] == '\r' && i+2 < len(src) && src[i+2] == '\n' {
				i += 3
			} else {
				i += 2
			}
			continue
		}
		switch c {
		case '(':
			depth++
			hasContent = true
			i++
			continue
		case ')':
			if depth > 0 {
				depth--
				hasContent = true
				i++
				continue
			}
			if !hasContent && commas == 0 {
				// "F()" (with optional comments/whitespace) is an empty
				// invocation; the expander distinguishes zero-parameter and
				// one-parameter definitions.
				return macroArgScan{invocation: true}
			}
			args = append(args, string(src[argStart:i]))
			if len(args) > opts.MaxArgs {
				return macroArgScan{invocation: true, status: macroexpand.StatusPartial,
					reason: fmt.Sprintf("argument count limit (%d) reached", opts.MaxArgs)}
			}
			if completedBytes+len(args[len(args)-1]) > opts.MaxArgBytes {
				return macroArgScan{invocation: true, status: macroexpand.StatusPartial,
					reason: fmt.Sprintf("argument total exceeds %d-byte limit", opts.MaxArgBytes)}
			}
			return macroArgScan{invocation: true, args: args}
		case ',':
			if depth > 0 {
				hasContent = true
				i++
				continue
			}
			args = append(args, string(src[argStart:i]))
			if len(args) > opts.MaxArgs {
				return macroArgScan{invocation: true, status: macroexpand.StatusPartial,
					reason: fmt.Sprintf("argument count limit (%d) reached", opts.MaxArgs)}
			}
			completedBytes += len(args[len(args)-1])
			if completedBytes > opts.MaxArgBytes {
				return macroArgScan{invocation: true, status: macroexpand.StatusPartial,
					reason: fmt.Sprintf("argument total exceeds %d-byte limit", opts.MaxArgBytes)}
			}
			argStart = i + 1
			commas++
			hasContent = true
			i++
			continue
		}
		if !isMacroSpace(c) {
			hasContent = true
		}
		i++
	}
	return macroArgScan{invocation: true, status: macroexpand.StatusUnavailable,
		reason: "unterminated invocation of macro " + macroName}
}

// skipMacroTrivia skips whitespace, comments and spliced lines. It does not
// skip a preprocessing token other than "("; the caller checks that.
func skipMacroTrivia(src []byte, i int) int {
	for i < len(src) {
		c := src[i]
		if isMacroSpace(c) {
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
		if c == '\\' && i+1 < len(src) {
			if src[i+1] == '\n' {
				i += 2
				continue
			}
			if src[i+1] == '\r' && i+2 < len(src) && src[i+2] == '\n' {
				i += 3
				continue
			}
		}
		break
	}
	return i
}

func isMacroSpace(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '\r', '\v', '\f':
		return true
	}
	return false
}

func skipQuotedLiteral(src []byte, start int) int {
	quote := src[start]
	i := start + 1
	for i < len(src) {
		c := src[i]
		if c == '\\' {
			i += 2
			continue
		}
		if c == quote {
			return i + 1
		}
		if c == '\n' || c == '\r' {
			return i
		}
		i++
	}
	if i > len(src) {
		i = len(src)
	}
	return i
}

// renderExpansionDisplay renders tokens and enforces the hover display byte
// limit on a token boundary. The returned bool reports display truncation.
func renderExpansionDisplay(tokens []macroexpand.Token) (string, bool) {
	text := macroexpand.Render(tokens)
	if len(text) <= macroHoverDisplayLimit {
		return text, false
	}
	lo, hi := 0, len(tokens)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if len(macroexpand.Render(tokens[:mid])) <= macroHoverDisplayLimit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	if lo == 0 {
		return "", true
	}
	return macroexpand.Render(tokens[:lo]), true
}

// buildMacroHoverExpansion runs the expansion for a macro hover. It is
// display-only and never mutates facts.
func (e *Engine) buildMacroHoverExpansion(ctx context.Context, env *queryEnv, q Query, ts targetSet, primary candidate, m model.Macro, res macroResolution, def macroexpand.Definition, definitionSite, debug bool) (macroHoverExpansion, error) {
	if err := ctx.Err(); err != nil {
		return macroHoverExpansion{}, err
	}
	if definitionSite {
		return macroHoverExpansion{kind: macroExpansionNone, debugNote: "definition site"}, nil
	}
	if res.ambiguous {
		reason := res.reason
		if reason == "" {
			reason = "multiple visible definitions"
		}
		return macroHoverExpansion{kind: macroExpansionUnknown, reason: reason}, nil
	}
	if !res.found {
		if primary.guard == model.GuardInactive {
			// An inactive definition is not expanded; show the definition only.
			return macroHoverExpansion{kind: macroExpansionNone, debugNote: "inactive definition"}, nil
		}
		return macroHoverExpansion{kind: macroExpansionUnknown, reason: "no visible definition"}, nil
	}
	if opaqueZeroParamMacro(m) {
		return macroHoverExpansion{kind: macroExpansionUnavailable,
			reason: "zero-parameter opaque macro kind is ambiguous"}, nil
	}
	conditional := res.conditional
	assumed := res.assumed
	opts := macroexpand.DefaultOptions()
	var args []string
	if def.FunctionLike {
		scan := e.scanHoverMacroArgs(ctx, q, ts, m, opts)
		if scan.err != nil {
			return macroHoverExpansion{}, scan.err
		}
		if scan.status == macroexpand.StatusUnavailable {
			return macroHoverExpansion{kind: macroExpansionUnavailable, reason: scan.reason}, nil
		}
		if scan.status == macroexpand.StatusPartial {
			return macroHoverExpansion{kind: macroExpansionPartial, reason: scan.reason}, nil
		}
		if !scan.invocation {
			return macroHoverExpansion{kind: macroExpansionNone, debugNote: "no invocation"}, nil
		}
		args = scan.args
	}
	resolver := newHoverMacroResolver(env, q.Offset)
	result, err := macroexpand.ExpandInvocation(ctx, def, args, resolver, opts)
	if err != nil {
		return macroHoverExpansion{}, err
	}
	if resolver.conditional {
		conditional = true
		if resolver.assumed {
			assumed = true
		}
	}
	exp := macroHoverExpansion{
		kind:           macroExpansionValue,
		conditional:    conditional,
		assumed:        assumed,
		status:         result.Status,
		algorithmTrunc: result.Truncated,
		reason:         result.Reason,
		steps:          result.Steps,
		depth:          result.Depth,
		tokens:         len(result.Tokens),
		invoked:        true,
		chain:          append([]string{m.Name}, resolver.chain...),
	}
	if result.Status == macroexpand.StatusUnavailable && len(result.Tokens) == 0 {
		exp.kind = macroExpansionUnavailable
		return exp, nil
	}
	if result.Status == macroexpand.StatusPartial && len(result.Tokens) == 0 {
		exp.kind = macroExpansionPartial
		return exp, nil
	}
	if result.Status == macroexpand.StatusComplete && resolver.unavailableName != "" {
		exp.status = macroexpand.StatusUnavailable
		exp.reason = "zero-parameter opaque macro kind is ambiguous (" + resolver.unavailableName + ")"
	}
	if result.Status == macroexpand.StatusComplete && len(resolver.ambiguousNames) > 0 && exp.status == macroexpand.StatusComplete {
		exp.status = macroexpand.StatusPartial
		exp.reason = "multiple visible definitions for " + strings.Join(resolver.ambiguousNames, ", ")
	}
	text, displayTrunc := renderExpansionDisplay(result.Tokens)
	exp.text = text
	exp.empty = len(result.Tokens) == 0
	exp.displayTruncated = displayTrunc
	if debug && exp.status != macroexpand.StatusUnavailable {
		one, err := macroexpand.ExpandInvocation(ctx, def, args, nil, opts)
		if err != nil {
			return macroHoverExpansion{}, err
		}
		if one.Status == macroexpand.StatusComplete {
			oneText, oneTrunc := renderExpansionDisplay(one.Tokens)
			if !oneTrunc && oneText != "" && oneText != exp.text {
				exp.oneLevel = oneText
				exp.hasOneLevel = true
			}
		}
	}
	return exp, nil
}

func writeFencedCodeBlock(b *strings.Builder, lang, content string) {
	fence := "```"
	for strings.Contains(content, fence) {
		fence += "`"
	}
	b.WriteString(fence)
	b.WriteString(lang)
	b.WriteString("\n")
	b.WriteString(content)
	if !strings.HasSuffix(content, "\n") {
		b.WriteString("\n")
	}
	b.WriteString(fence)
	b.WriteString("\n")
}

// writeMacroSignature keeps the M0 #define signature formatting.
func writeMacroSignature(b *strings.Builder, m model.Macro) {
	var sig strings.Builder
	sig.WriteString("#define ")
	sig.WriteString(m.Name)
	if len(m.Params) > 0 || m.Class == model.MacroFunction {
		sig.WriteString("(")
		sig.WriteString(strings.Join(m.Params, ", "))
		if m.Variadic {
			if len(m.Params) > 0 {
				sig.WriteString(", ")
			}
			sig.WriteString("...")
		}
		sig.WriteString(")")
	}
	if strings.TrimSpace(m.Body) != "" {
		sig.WriteString(" ")
		sig.WriteString(m.Body)
	}
	writeFencedCodeBlock(b, "c", sig.String())
}

// writeMacroExpansionDefault writes the concise default expansion section.
func writeMacroExpansionDefault(b *strings.Builder, exp macroHoverExpansion) {
	switch exp.kind {
	case macroExpansionNone:
		return
	case macroExpansionUnknown:
		b.WriteString("\nExpands to: unknown (" + expansionReason(exp.reason, "unknown") + ")\n")
		return
	case macroExpansionUnavailable:
		b.WriteString("\nExpands to: unavailable (" + expansionReason(exp.reason, "unavailable") + ")\n")
		return
	case macroExpansionPartial:
		b.WriteString("\nExpands to: partial (" + expansionReason(exp.reason, "expansion limit reached") + ")\n")
		return
	}
	if exp.empty && !exp.displayTruncated {
		b.WriteString("\nExpands to: (empty)\n")
	} else if exp.text == "" && exp.displayTruncated {
		b.WriteString("\nExpands to: (truncated)\n")
	} else {
		b.WriteString("\nExpands to:\n")
		writeFencedCodeBlock(b, "c", exp.text)
	}
	if line := expansionStatusLine(exp); line != "" {
		b.WriteString(line)
	}
}

func expansionReason(reason, fallback string) string {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fallback
	}
	return reason
}

func expansionStatusLine(exp macroHoverExpansion) string {
	var tags, reasons []string
	if exp.conditional {
		tags = append(tags, "conditional")
		if exp.assumed {
			reasons = append(reasons, "definition guard is assumed")
		} else {
			reasons = append(reasons, "definition guard is unknown")
		}
	}
	switch exp.status {
	case macroexpand.StatusPartial:
		tags = append(tags, "partial (truncated)")
		reasons = append(reasons, expansionReason(exp.reason, "expansion limit reached"))
	case macroexpand.StatusUnavailable:
		tags = append(tags, "unavailable")
		reasons = append(reasons, expansionReason(exp.reason, "unavailable"))
	}
	if exp.displayTruncated {
		if exp.status != macroexpand.StatusPartial {
			tags = append(tags, "truncated")
		}
		reasons = append(reasons, fmt.Sprintf("display limit (%d bytes)", macroHoverDisplayLimit))
	}
	if len(tags) == 0 {
		return ""
	}
	return "_" + strings.Join(tags, ", ") + ": " + strings.Join(reasons, "; ") + "_\n"
}

// writeMacroExpansionDebug writes Debug Mode expansion details.
func writeMacroExpansionDebug(b *strings.Builder, exp macroHoverExpansion) {
	switch exp.kind {
	case macroExpansionNone:
		note := exp.debugNote
		if note == "" {
			note = "not available"
		}
		b.WriteString("- expansion: none (" + note + ")\n")
		return
	case macroExpansionUnknown:
		b.WriteString("- expansion: unknown\n")
		b.WriteString("- expansion reason: " + expansionReason(exp.reason, "unknown") + "\n")
		return
	case macroExpansionUnavailable:
		b.WriteString("- expansion: unavailable\n")
		b.WriteString("- expansion reason: " + expansionReason(exp.reason, "unavailable") + "\n")
		writeMacroExpansionCounts(b, exp)
		return
	case macroExpansionPartial:
		b.WriteString("- expansion: partial\n")
		b.WriteString("- expansion reason: " + expansionReason(exp.reason, "expansion limit reached") + "\n")
		writeMacroExpansionCounts(b, exp)
		return
	}
	status := exp.status.String()
	if exp.conditional {
		status += ", conditional"
	}
	b.WriteString("- expansion: " + status + "\n")
	writeMacroExpansionCounts(b, exp)
	b.WriteString(fmt.Sprintf("- expansion truncated: %t\n", exp.algorithmTrunc || exp.displayTruncated))
	if exp.displayTruncated {
		b.WriteString("- expansion display truncated: true\n")
	} else {
		b.WriteString("- expansion display truncated: false\n")
	}
	if exp.reason != "" {
		b.WriteString("- expansion reason: " + exp.reason + "\n")
	}
	if len(exp.chain) > 0 {
		b.WriteString("- expansion chain: " + strings.Join(exp.chain, " -> ") + "\n")
	}
	if exp.hasOneLevel {
		b.WriteString("- expansion one-level: " + strings.ReplaceAll(exp.oneLevel, "\n", "\\n") + "\n")
	}
}

func writeMacroExpansionCounts(b *strings.Builder, exp macroHoverExpansion) {
	if !exp.invoked {
		return
	}
	b.WriteString(fmt.Sprintf("- expansion steps: %d\n", exp.steps))
	b.WriteString(fmt.Sprintf("- expansion depth: %d\n", exp.depth))
	b.WriteString(fmt.Sprintf("- expansion tokens: %d\n", exp.tokens))
}
