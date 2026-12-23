package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"lwclangd/internal/analysis"
	"lwclangd/internal/config"
	"lwclangd/internal/model"
	"lwclangd/internal/sysroot"
	"lwclangd/internal/workspace"
)

// This file is the 50-query synthetic corpus runner/baseline. It executes
// every query in testdata/corpus/synth-ac/tests/queries.json against the
// indexed fixture workspace and compares the actual result with the expected
// fields in the JSON.
//
// Known gaps are explicit: each gap lists its reason and the runner asserts
// the current (non-passing) behavior so the baseline stays honest. When a gap
// starts passing, or its behavior changes, the test fails so the baseline and
// the known-gap list are updated deliberately.
//
// Baseline (see TestSynthCorpusQueries summary):
//   45 pass, 5 known gaps, 0 failures out of 50 queries.
//   definition 16/16, typeDefinition 6/8 (2 gaps), hover 6/7 (1 gap),
//   macro-hover 7/9 (2 gaps), include 8/8, negative 2/2.

var synthKnownGaps = map[string]string{
	"T-005": "typeDefinition on function-pointer typedef rpc_done_cb returns no candidates " +
		"(status=partial, confidence=unknown): the engine follows typedefs only to named " +
		"record/enum definitions and does not fall back to the typedef declaration.",
	"T-007": "typeDefinition on uv_pipe_t (typedef struct uv_pipe_s uv_pipe_t, an incomplete " +
		"struct) returns no candidates (status=partial, confidence=unknown): struct uv_pipe_s " +
		"has no definition in the fixture and the engine does not fall back to the typedef.",
	"H-006": "hover signature renders a duplicated 'typedef typedef' prefix " +
		"(extractor prepends 'typedef ' to buildSignature, which already includes it); " +
		"the expected signature matches after removing the duplicated prefix.",
	"M-004": "macro hover on nested macro argument AC_CAT(auth_, local) returns unknown " +
		"(unsupported): the occurrence extractor's recordCall does not descend into " +
		"call_expression arguments, so the inner macro has no occurrence and the query " +
		"falls back to the enclosing AC_STR call expression.",
	"M-008": "macro hover on AC_RPC_SOCKET_PATH inside uv_pipe_connect(...) call arguments " +
		"returns unknown (unsupported): recordCall does not descend into call_expression " +
		"arguments, so the macro argument has no occurrence and the query falls back to " +
		"the enclosing call expression.",
}

// Pinned baseline counts per tier. Updating these is a deliberate baseline
// change, matching the corpus plan's baseline-update rule.
var (
	synthBaselinePass = map[string]int{
		"definition": 16, "typeDefinition": 6, "hover": 6,
		"macro-hover": 7, "include": 8, "negative": 2,
	}
	synthBaselineGap = map[string]int{
		"typeDefinition": 2, "hover": 1, "macro-hover": 2,
	}
)

var synthTierOrder = []string{
	"definition", "typeDefinition", "hover", "macro-hover", "include", "negative",
}

type synthPaths struct {
	dst              string
	sysrootRoot      string
	sysrootCanonical string
}

func newSynthPaths(t *testing.T, dst string, snap *workspace.Snapshot) *synthPaths {
	t.Helper()
	p := &synthPaths{
		dst:              filepath.Clean(dst),
		sysrootCanonical: "sysroot/" + sysroot.Profile,
	}
	for _, root := range snap.Roots() {
		if root.Kind != model.RootLibrary {
			continue
		}
		if root.Name != config.DefaultSysrootRootName &&
			!strings.HasPrefix(root.Name, config.DefaultSysrootRootName+"-") {
			continue
		}
		p.sysrootRoot = filepath.Clean(root.Path)
		break
	}
	if p.sysrootRoot == "" {
		t.Fatal("bundled sysroot root missing from snapshot roots")
	}
	return p
}

// normalize maps an absolute file path to the fixture-relative slash path used
// by queries.json. Materialized sysroot files are mapped back to the canonical
// committed sysroot path (sysroot/linux-x86_64/...) instead of the cache path
// containing the content digest.
func (p *synthPaths) normalize(abs string) string {
	if abs == "" {
		return ""
	}
	clean := filepath.Clean(abs)
	if rel, err := filepath.Rel(p.sysrootRoot, clean); err == nil && rel != ".." &&
		!strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p.sysrootCanonical + "/" + filepath.ToSlash(rel)
	}
	if rel, err := filepath.Rel(p.dst, clean); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(clean)
}

type synthEval struct {
	pass   bool
	detail string
}

func synthPass() synthEval { return synthEval{pass: true} }

func synthFail(format string, args ...any) synthEval {
	return synthEval{pass: false, detail: fmt.Sprintf(format, args...)}
}

type synthRunner struct {
	t     *testing.T
	ctx   context.Context
	dst   string
	snap  *workspace.Snapshot
	eng   *analysis.Engine
	paths *synthPaths
}

func TestSynthCorpusQueries(t *testing.T) {
	dst, snap, eng := newSynthTestEnv(t)
	r := &synthRunner{
		t:     t,
		ctx:   context.Background(),
		dst:   dst,
		snap:  snap,
		eng:   eng,
		paths: newSynthPaths(t, dst, snap),
	}

	queries := loadSynthQueries(t)
	if len(queries) != 50 {
		t.Fatalf("queries.json has %d entries, want 50", len(queries))
	}

	stats := make(map[string]*synthTierStat)
	for _, tier := range synthTierOrder {
		stats[tier] = &synthTierStat{}
	}

	var failures []string
	for _, q := range queries {
		st := stats[q.Tier]
		if st == nil {
			t.Fatalf("%s: unknown tier %q", q.ID, q.Tier)
		}
		st.total++
		eval := r.evaluate(q)
		if eval.pass {
			if reason, ok := synthKnownGaps[q.ID]; ok {
				msg := fmt.Sprintf("%s: known gap now passes; remove it from synthKnownGaps and update the baseline (gap was: %s)", q.ID, reason)
				st.fail++
				failures = append(failures, msg)
				continue
			}
			st.pass++
			continue
		}
		if reason, ok := synthKnownGaps[q.ID]; ok {
			matches, actual := r.knownGapBehavior(q)
			if !matches {
				msg := fmt.Sprintf("%s: known-gap behavior changed; expected %s; actual: %s", q.ID, reason, actual)
				st.fail++
				failures = append(failures, msg)
				continue
			}
			st.gap++
			continue
		}
		st.fail++
		failures = append(failures, fmt.Sprintf("%s (%s/%s): %s", q.ID, q.Tier, q.Method, eval.detail))
	}

	// Deterministic per-tier summary.
	total := 0
	for _, tier := range synthTierOrder {
		st := stats[tier]
		total += st.total
		t.Logf("tier %-14s total=%2d pass=%2d known-gap=%2d fail=%2d",
			tier, st.total, st.pass, st.gap, st.fail)
		if want, ok := synthBaselinePass[tier]; ok && st.pass != want {
			failures = append(failures, fmt.Sprintf("tier %s: pass=%d, baseline=%d", tier, st.pass, want))
		}
		if want, ok := synthBaselineGap[tier]; ok && st.gap != want {
			failures = append(failures, fmt.Sprintf("tier %s: known-gap=%d, baseline=%d", tier, st.gap, want))
		}
		if st.fail != 0 {
			failures = append(failures, fmt.Sprintf("tier %s: %d unexpected failures", tier, st.fail))
		}
	}
	if total != 50 {
		failures = append(failures, fmt.Sprintf("executed %d queries, want 50", total))
	}
	t.Logf("summary total=%d pass=%d known-gap=%d fail=%d",
		total, countSynthTier(stats, "pass"), countSynthTier(stats, "gap"), countSynthTier(stats, "fail"))

	for _, gapID := range sortedKnownGapIDs() {
		t.Logf("known-gap %s: %s", gapID, synthKnownGaps[gapID])
	}
	for _, f := range failures {
		t.Error(f)
	}
}

type synthTierStat struct {
	total, pass, gap, fail int
}

func countSynthTier(stats map[string]*synthTierStat, field string) int {
	total := 0
	for _, st := range stats {
		switch field {
		case "pass":
			total += st.pass
		case "gap":
			total += st.gap
		case "fail":
			total += st.fail
		}
	}
	return total
}

func loadSynthQueries(t *testing.T) []synthQuery {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(synthFixtureDir(t), "tests", "queries.json"))
	if err != nil {
		t.Fatalf("read queries.json: %v", err)
	}
	var queries []synthQuery
	if err := json.Unmarshal(data, &queries); err != nil {
		t.Fatalf("parse queries.json: %v", err)
	}
	return queries
}

func sortedKnownGapIDs() []string {
	ids := make([]string, 0, len(synthKnownGaps))
	for id := range synthKnownGaps {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

func (r *synthRunner) fileID(q synthQuery) (model.FileID, bool) {
	id, ok := r.snap.FileByPath(filepath.Join(r.dst, filepath.FromSlash(q.File)))
	if !ok {
		r.t.Errorf("%s: file %s not indexed", q.ID, q.File)
	}
	return id, ok
}

func (r *synthRunner) evaluate(q synthQuery) synthEval {
	id, ok := r.fileID(q)
	if !ok {
		return synthFail("file %s not indexed", q.File)
	}
	query := analysis.Query{File: id, Offset: uint32(q.Offset)}
	switch q.Method {
	case "definition", "implementation", "declaration", "typeDefinition":
		var ans analysis.Answer
		switch q.Method {
		case "definition":
			ans = r.eng.Definition(r.ctx, query)
		case "implementation":
			ans = r.eng.Implementation(r.ctx, query)
		case "declaration":
			ans = r.eng.Declaration(r.ctx, query)
		case "typeDefinition":
			ans = r.eng.TypeDefinition(r.ctx, query)
		}
		if q.Tier == "negative" {
			return r.evalNegativeNavigation(q, ans)
		}
		return r.evalNavigation(q, ans)
	case "hover":
		h, err := r.eng.Hover(r.ctx, query)
		if err != nil {
			return synthFail("hover error: %v", err)
		}
		if h == nil {
			return synthFail("hover returned nil result")
		}
		if q.Tier == "negative" {
			return r.evalNegativeHover(q, query, h)
		}
		return r.evalHover(q, h)
	case "include":
		return r.evalInclude(q, id)
	default:
		return synthFail("unsupported method %q", q.Method)
	}
}

func (r *synthRunner) evalNavigation(q synthQuery, ans analysis.Answer) synthEval {
	if len(ans.Locations) == 0 {
		return synthFail("no locations (status=%s confidence=%s message=%q)",
			ans.Evidence.Status, ans.Confidence, ans.Message)
	}
	loc := ans.Locations[0]
	gotPath := r.locationPath(loc)
	wantPath := synthExpString(r.t, q, "path")
	if gotPath != wantPath {
		return synthFail("top-1 path = %q, want %q (locations=%d)", gotPath, wantPath, len(ans.Locations))
	}
	wantKind := synthExpString(r.t, q, "kind")
	if !synthKindMatches(wantKind, loc.Kind) {
		return synthFail("top-1 kind = %s, want %s (%s)", loc.Kind, wantKind, gotPath)
	}
	wantSymbol := synthExpString(r.t, q, "symbol")
	gotName, sym, ok := synthLocationSymbol(r.snap, loc)
	if !ok {
		return synthFail("top-1 symbol at %s has no matching symbol fact", gotPath)
	}
	if !r.symbolMatches(loc, sym, gotName, wantSymbol) {
		return synthFail("top-1 symbol = %q, want %q (kind=%s path=%s)", gotName, wantSymbol, loc.Kind, gotPath)
	}
	return synthPass()
}

// symbolMatches accepts the exact symbol name, plus the C typedef/tag
// equivalence where a typedef with the expected name aliases the returned
// struct/enum tag (e.g. auth_ops_t -> struct auth_ops).
func (r *synthRunner) symbolMatches(loc analysis.Location, sym model.Symbol, gotName, wantName string) bool {
	if gotName == wantName {
		return true
	}
	if sym.ID == 0 {
		return false
	}
	facts, ok := r.snapshotFacts(loc.File)
	if !ok {
		return false
	}
	for _, s := range facts.Symbols {
		if s.Kind != model.SymbolTypedef && s.Kind != model.SymbolTypeAlias {
			continue
		}
		if s.Name == wantName && s.Target != 0 && s.Target == sym.ID {
			return true
		}
	}
	return false
}

func (r *synthRunner) evalHover(q synthQuery, h *analysis.Hover) synthEval {
	kind := synthExpString(r.t, q, "kind")
	switch kind {
	case "hover-type":
		want := synthExpString(r.t, q, "contains")
		if strings.Contains(h.Markdown, want) {
			return synthPass()
		}
		return synthFail("hover markdown does not contain %q: %q", want, h.Markdown)
	case "hover-signature":
		want := synthExpString(r.t, q, "signature")
		got := synthCodeBlock(h.Markdown)
		if synthNormalizeSignature(got) == synthNormalizeSignature(want) {
			return synthPass()
		}
		return synthFail("hover signature = %q, want %q", got, want)
	case "macro-expansion":
		want := synthExpString(r.t, q, "expansion")
		got, ok := synthMacroExpansion(h.Markdown)
		if !ok {
			return synthFail("hover has no 'Expands to:' code block: %q", h.Markdown)
		}
		if strings.TrimSpace(got) != strings.TrimSpace(want) {
			return synthFail("macro expansion = %q, want %q", got, want)
		}
		return synthPass()
	default:
		return synthFail("unsupported hover expected kind %q", kind)
	}
}

func (r *synthRunner) evalInclude(q synthQuery, id model.FileID) synthEval {
	spelling, angled, ok := synthIncludeSpelling(q.Anchor)
	if !ok {
		return synthFail("cannot parse include spelling from anchor %q", q.Anchor)
	}
	edges := r.snap.Includes(id)
	wantLine := uint32(q.Line - 1)
	var edge *model.IncludeEdge
	for i := range edges {
		e := &edges[i]
		if e.Line == wantLine && e.RawNorm == spelling {
			edge = e
			break
		}
	}
	if edge == nil {
		for i := range edges {
			if edges[i].RawNorm == spelling {
				edge = &edges[i]
				break
			}
		}
	}
	if edge == nil {
		return synthFail("include edge %q (line %d) missing from %s (edges=%d)",
			spelling, q.Line, q.File, len(edges))
	}
	if edge.Angled != angled {
		return synthFail("include %q angled=%v, want %v", spelling, edge.Angled, angled)
	}
	if edge.Resolved == 0 || edge.Resolution == model.ResolutionUnresolved {
		return synthFail("include %q unresolved (resolution=%s)", spelling, edge.Resolution)
	}
	facts, ok := r.snap.File(edge.Resolved)
	if !ok {
		return synthFail("include %q resolved FileID has no file facts", spelling)
	}
	gotPath := r.paths.normalize(facts.Path)
	wantPath := synthExpString(r.t, q, "path")
	if gotPath != wantPath {
		return synthFail("include %q resolved to %q, want %q", spelling, gotPath, wantPath)
	}
	if synthExpBool(r.t, q, "system") && !edge.Angled {
		return synthFail("include %q expected system/angled resolution", spelling)
	}
	return synthPass()
}

func (r *synthRunner) evalNegativeHover(q synthQuery, query analysis.Query, h *analysis.Hover) synthEval {
	acceptable := synthExpStrings(r.t, q, "acceptable")
	mustNot := synthExpString(r.t, q, "must_not")

	class := "active-definition"
	switch {
	case h.Evidence.HasCaveat(model.CaveatGuardInactive):
		class = "inactive"
	case h.UnknownWhy != model.UnknownNone || h.Kind == model.SymbolUnknown ||
		strings.Contains(h.Markdown, "unknown"):
		class = "unknown"
	}
	if class == mustNot {
		return synthFail("hover returned forbidden %s (markdown=%q caveats=%v)", class, h.Markdown, h.Evidence.Caveats)
	}
	if !synthContains(acceptable, class) {
		return synthFail("hover class %q not in acceptable %v (markdown=%q caveats=%v)",
			class, acceptable, h.Markdown, h.Evidence.Caveats)
	}
	if class == "inactive" {
		hd, err := r.eng.Hover(r.ctx, analysis.Query{File: query.File, Offset: query.Offset, Debug: true})
		if err != nil || hd == nil {
			return synthFail("debug hover on inactive symbol failed: %v", err)
		}
		if !strings.Contains(hd.Markdown, "guard: inactive") {
			return synthFail("debug hover missing 'guard: inactive': %q", hd.Markdown)
		}
	}
	return synthPass()
}

func (r *synthRunner) evalNegativeNavigation(q synthQuery, ans analysis.Answer) synthEval {
	acceptable := synthExpStrings(r.t, q, "acceptable")
	mustNot := synthExpString(r.t, q, "must_not")
	wantCandidates := synthExpStrings(r.t, q, "candidates")

	var class string
	switch {
	case len(ans.Locations) == 0:
		if ans.Evidence.Status == model.StatusOK {
			return synthFail("empty result has status=ok; expected degraded/partial/unknown")
		}
		// An empty degraded/partial/unknown result is the "ambiguous/unknown"
		// acceptable outcome: no unique target is claimed.
		class = "ambiguous"
	case len(ans.Locations) == 1:
		name, _, ok := synthLocationSymbol(r.snap, ans.Locations[0])
		return synthFail("unique location returned (symbol=%q ok=%v status=%s): %+v",
			name, ok, ans.Evidence.Status, ans.Locations[0])
	default:
		for _, loc := range ans.Locations {
			name, _, ok := synthLocationSymbol(r.snap, loc)
			if !ok || !synthContains(wantCandidates, name) {
				return synthFail("candidate %q (ok=%v) not in expected candidates %v", name, ok, wantCandidates)
			}
		}
		class = "candidates"
	}
	if class == mustNot {
		return synthFail("result is forbidden %s", class)
	}
	if !synthContains(acceptable, class) {
		return synthFail("result class %q not in acceptable %v", class, acceptable)
	}
	return synthPass()
}

// knownGapBehavior re-runs a known-gap query and asserts the exact current
// behavior recorded in synthKnownGaps.
func (r *synthRunner) knownGapBehavior(q synthQuery) (bool, string) {
	id, ok := r.fileID(q)
	if !ok {
		return false, "file not indexed"
	}
	query := analysis.Query{File: id, Offset: uint32(q.Offset)}
	switch q.ID {
	case "T-005", "T-007":
		ans := r.eng.TypeDefinition(r.ctx, query)
		actual := fmt.Sprintf("locations=%d status=%s confidence=%s message=%q",
			len(ans.Locations), ans.Evidence.Status, ans.Confidence, ans.Message)
		matches := len(ans.Locations) == 0 &&
			ans.Evidence.Status == model.StatusPartial &&
			ans.Confidence == model.ConfidenceUnknown
		return matches, actual
	case "H-006":
		h, err := r.eng.Hover(r.ctx, query)
		if err != nil || h == nil {
			return false, fmt.Sprintf("hover error: %v", err)
		}
		code := synthCodeBlock(h.Markdown)
		return strings.HasPrefix(code, "typedef typedef "), code
	case "M-004", "M-008":
		h, err := r.eng.Hover(r.ctx, query)
		if err != nil || h == nil {
			return false, fmt.Sprintf("hover error: %v", err)
		}
		actual := fmt.Sprintf("kind=%s unknownWhy=%s markdown=%q", h.Kind, h.UnknownWhy, h.Markdown)
		matches := h.UnknownWhy == model.UnknownUnsupported &&
			strings.Contains(h.Markdown, "unknown (unsupported)") &&
			!strings.Contains(h.Markdown, "Expands to:")
		return matches, actual
	default:
		return false, "no known-gap assertion defined"
	}
}

func (r *synthRunner) locationPath(loc analysis.Location) string {
	if loc.Path != "" {
		return r.paths.normalize(loc.Path)
	}
	if facts, ok := r.snap.File(loc.File); ok {
		return r.paths.normalize(facts.Path)
	}
	return ""
}

func (r *synthRunner) snapshotFacts(id model.FileID) (model.FileFacts, bool) {
	if facts, ok := r.snap.Overlay(id); ok {
		return facts, true
	}
	return r.snap.File(id)
}

// synthLocationSymbol recovers the symbol name and fact for a navigation
// location by matching the location spans against the file's symbol facts.
func synthLocationSymbol(snap *workspace.Snapshot, loc analysis.Location) (string, model.Symbol, bool) {
	var facts model.FileFacts
	var ok bool
	if facts, ok = snap.Overlay(loc.File); !ok {
		if facts, ok = snap.File(loc.File); !ok {
			return "", model.Symbol{}, false
		}
	}
	for _, s := range facts.Symbols {
		if s.Kind == loc.Kind && s.Span == loc.Span && s.NameSpan == loc.NameSpan {
			return s.Name, s, true
		}
	}
	if loc.NameSpan.Valid() {
		for _, s := range facts.Symbols {
			if s.NameSpan == loc.NameSpan {
				return s.Name, s, true
			}
		}
	}
	return "", model.Symbol{}, false
}

func synthKindMatches(want string, got model.SymbolKind) bool {
	switch want {
	case "function":
		return got == model.SymbolFunction
	case "struct":
		return got == model.SymbolStruct
	case "type":
		switch got {
		case model.SymbolTypedef, model.SymbolTypeAlias, model.SymbolStruct,
			model.SymbolUnion, model.SymbolEnum, model.SymbolClass:
			return true
		}
		return false
	case "macro":
		return got == model.SymbolMacro
	default:
		return got.String() == want
	}
}

// synthCodeBlock returns the content of the first fenced code block in md.
func synthCodeBlock(md string) string {
	block, _ := synthFirstCodeBlock(md)
	return block
}

func synthFirstCodeBlock(s string) (string, bool) {
	lines := strings.Split(s, "\n")
	in := false
	var out []string
	for _, line := range lines {
		if !in {
			if strings.HasPrefix(line, "```") {
				in = true
			}
			continue
		}
		if strings.HasPrefix(line, "```") {
			return strings.TrimSpace(strings.Join(out, "\n")), true
		}
		out = append(out, line)
	}
	return "", false
}

// synthMacroExpansion returns the fenced expansion text following "Expands to:".
func synthMacroExpansion(md string) (string, bool) {
	const marker = "Expands to:"
	idx := strings.Index(md, marker)
	if idx < 0 {
		return "", false
	}
	return synthFirstCodeBlock(md[idx+len(marker):])
}

// synthNormalizeSignature compares hover signatures while ignoring whitespace,
// parameter names, and a single leading declaration keyword "typedef". It
// deliberately does not collapse a duplicated typedef keyword.
func synthNormalizeSignature(sig string) string {
	s := strings.Join(strings.Fields(sig), " ")
	s = strings.TrimPrefix(s, "typedef ")
	return synthStripParamNames(s)
}

// synthStripParamNames removes parameter names from the trailing parameter
// list of a function or function-pointer signature.
func synthStripParamNames(s string) string {
	if !strings.HasSuffix(s, ")") {
		return s
	}
	depth := 0
	start := -1
	for i := len(s) - 1; i >= 0; i-- {
		switch s[i] {
		case ')':
			depth++
		case '(':
			depth--
			if depth == 0 {
				start = i
			}
		}
		if start >= 0 {
			break
		}
	}
	if start < 0 {
		return s
	}
	inner := s[start+1 : len(s)-1]
	parts := synthSplitTopLevel(inner)
	for i := range parts {
		parts[i] = synthStripParamName(parts[i])
	}
	return s[:start+1] + strings.Join(parts, ", ") + ")"
}

func synthSplitTopLevel(s string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(', '[', '<':
			depth++
		case ')', ']', '>':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, strings.TrimSpace(s[start:i]))
				start = i + 1
			}
		}
	}
	parts = append(parts, strings.TrimSpace(s[start:]))
	return parts
}

var synthCTypeKeywords = map[string]bool{
	"void": true, "char": true, "short": true, "int": true, "long": true,
	"float": true, "double": true, "signed": true, "unsigned": true,
	"const": true, "volatile": true, "restrict": true, "_Bool": true,
	"struct": true, "union": true, "enum": true,
}

func synthStripParamName(p string) string {
	p = strings.TrimSpace(p)
	if p == "" || p == "void" || p == "..." {
		return p
	}
	// Pointer declarator: "type *name" -> "type *".
	if idx := strings.LastIndex(p, "*"); idx >= 0 {
		tail := strings.TrimSpace(p[idx+1:])
		if synthIsIdent(tail) {
			return strings.TrimSpace(p[:idx+1])
		}
	}
	fields := strings.Fields(p)
	if len(fields) < 2 {
		return p
	}
	last := fields[len(fields)-1]
	prev := fields[len(fields)-2]
	if !synthIsIdent(last) || synthCTypeKeywords[last] || prev == "struct" || prev == "union" || prev == "enum" {
		return p
	}
	return strings.TrimSpace(strings.TrimSuffix(p, last))
}

func synthIsIdent(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			continue
		}
		if i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

func synthIncludeSpelling(anchor string) (string, bool, bool) {
	if i := strings.Index(anchor, "\""); i >= 0 {
		if j := strings.Index(anchor[i+1:], "\""); j >= 0 {
			return anchor[i+1 : i+1+j], false, true
		}
	}
	if i := strings.Index(anchor, "<"); i >= 0 {
		if j := strings.Index(anchor[i+1:], ">"); j >= 0 {
			return anchor[i+1 : i+1+j], true, true
		}
	}
	return "", false, false
}

func synthExpString(t *testing.T, q synthQuery, key string) string {
	t.Helper()
	v, ok := q.Expected[key]
	if !ok {
		t.Fatalf("%s: expected.%s missing", q.ID, key)
	}
	s, ok := v.(string)
	if !ok {
		t.Fatalf("%s: expected.%s = %v, want string", q.ID, key, v)
	}
	return s
}

func synthExpBool(t *testing.T, q synthQuery, key string) bool {
	t.Helper()
	v, ok := q.Expected[key]
	if !ok {
		return false
	}
	b, ok := v.(bool)
	if !ok {
		t.Fatalf("%s: expected.%s = %v, want bool", q.ID, key, v)
	}
	return b
}

func synthExpStrings(t *testing.T, q synthQuery, key string) []string {
	t.Helper()
	v, ok := q.Expected[key]
	if !ok {
		return nil
	}
	raw, ok := v.([]any)
	if !ok {
		t.Fatalf("%s: expected.%s = %v, want array", q.ID, key, v)
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			t.Fatalf("%s: expected.%s contains non-string %v", q.ID, key, item)
		}
		out = append(out, s)
	}
	return out
}

func synthContains(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}
