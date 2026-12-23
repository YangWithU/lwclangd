package analysis

import (
	"sort"

	"lwclangd/internal/model"
)

type candidate struct {
	sym        model.Symbol
	macro      model.Macro
	isMacro    bool
	lexical    bool
	weakMember bool
	member     bool
	scopeKind  model.ScopeKind

	hasConfHint bool
	confHint    model.Confidence

	tier         int
	distance     int
	guard        model.GuardState
	guardAssumed bool
	guardKnown   bool
	pref         int
	sig          int

	shared int
	relLen int
	path   string

	rootKind     model.RootKind
	rootPriority int
	rootName     string
	rootPath     string
	hasRoot      bool

	confidence     model.Confidence
	baseConfidence model.Confidence
	fidelity       model.Fidelity
	caveats        []model.Caveat
	damaged        bool
	static         bool
	lowered        bool

	fileID    model.FileID
	spanStart uint32
	spanEnd   uint32
	name      string
	id        model.SymbolID
}

type queryKind uint8

const (
	queryDefinition queryKind = iota
	queryImplementation
	queryDeclaration
	queryTypeDefinition
)

type callInfo struct {
	arity    int
	argTypes []model.Type
	known    bool
}

type buildOptions struct {
	kind      queryKind
	wantsBody bool
	call      *callInfo
}

func newSymbolCandidate(sym model.Symbol, lexical, weakMember, member bool, scopeKind model.ScopeKind) candidate {
	return candidate{
		sym:        sym,
		lexical:    lexical,
		weakMember: weakMember,
		member:     member,
		scopeKind:  scopeKind,
		fileID:     sym.File,
		spanStart:  sym.Span.Start,
		spanEnd:    sym.Span.End,
		name:       sym.Name,
		id:         sym.ID,
	}
}

func newMacroCandidate(mc macroCandidate) candidate {
	return candidate{
		macro:        mc.macro,
		isMacro:      true,
		guard:        mc.guard,
		guardAssumed: mc.assumed,
		guardKnown:   mc.known,
		distance:     mc.distance,
		fileID:       mc.file,
		spanStart:    mc.macro.Span.Start,
		spanEnd:      mc.macro.Span.End,
		name:         mc.macro.Name,
	}
}

func (env *queryEnv) prepareCandidate(c *candidate, opts buildOptions) {
	env.preparePlacement(c, opts)
	env.prepareGuardAndCaveats(c, opts)
	env.prepareConfidence(c)
	c.fidelity = model.FidelityIndexed
	if c.confidence == model.ConfidenceHeuristic {
		c.fidelity = model.FidelitySyntactic
	}
	c.caveats = normalizeCaveats(c.caveats)
}

func (env *queryEnv) preparePlacement(c *candidate, opts buildOptions) {
	queryPath := env.view.facts.Path
	switch {
	case c.lexical:
		c.tier = 0
	case c.weakMember:
		c.tier = 5
	case c.fileID == env.file:
		c.tier = 1
	default:
		if d, ok := env.distance(c.fileID); ok {
			c.tier = 2
			c.distance = d
		} else if root, ok := env.e.rootForFile(c.fileID); ok {
			if root.Kind == model.RootWorkspace {
				c.tier = 3
			} else {
				c.tier = 4
			}
		} else {
			c.tier = 5
		}
	}
	if f, ok := env.e.factsFor(c.fileID); ok {
		c.path = f.Path
	}
	if c.path == "" && !c.isMacro {
		c.path = ""
	}
	if root, ok := env.e.rootForFile(c.fileID); ok {
		c.hasRoot = true
		c.rootKind = root.Kind
		c.rootPriority = root.Priority
		c.rootName = root.Name
		c.rootPath = root.Path
	}
	c.shared, c.relLen, _ = pathProximity(queryPath, c.path)
	if c.isMacro {
		c.static = false
		return
	}
	c.static = env.e.isStaticSymbol(c.sym)
	if c.sig == 0 && opts.call != nil && opts.call.known && c.sym.Kind == model.SymbolFunction {
		c.sig = signatureMatchRank(c.sym, opts.call)
	}
}

func signatureMatchRank(s model.Symbol, call *callInfo) int {
	if !call.known {
		return 2
	}
	arity, variadic, known := symbolArity(s)
	if !known {
		return 2
	}
	if variadic {
		if call.arity < arity {
			return 2
		}
	} else if call.arity != arity {
		return 2
	}
	if len(call.argTypes) == 0 || s.Type.Kind != model.TFunction || len(s.Type.Params) == 0 {
		return 1
	}
	if len(call.argTypes) > len(s.Type.Params) {
		if !s.Type.Variadic {
			return 1
		}
	}
	n := len(call.argTypes)
	if n > len(s.Type.Params) {
		n = len(s.Type.Params)
	}
	for i := 0; i < n; i++ {
		at := call.argTypes[i]
		if at.Kind == model.TUnknown {
			return 1
		}
		if !typesEqual(at, s.Type.Params[i], true) {
			return 1
		}
	}
	return 0
}

func (env *queryEnv) prepareGuardAndCaveats(c *candidate, opts buildOptions) {
	if c.isMacro {
		if !c.guardKnown {
			c.guard = model.GuardUnknown
			c.caveats = append(c.caveats, model.CaveatGuardUnknown)
		}
		if c.guard == model.GuardUnknown {
			c.caveats = append(c.caveats, model.CaveatGuardUnknown)
		}
		if c.guard == model.GuardInactive {
			c.caveats = append(c.caveats, model.CaveatGuardInactive)
		}
		if c.guardAssumed {
			c.caveats = append(c.caveats, model.CaveatAssumed)
		}
		env.addFileCaveats(c, opts)
		return
	}
	state, assumed, known := env.guardState(c.sym.File, c.sym.Guard)
	c.guard = state
	c.guardAssumed = assumed
	c.guardKnown = known
	if !known {
		c.guard = model.GuardUnknown
		c.caveats = append(c.caveats, model.CaveatGuardUnknown)
	}
	if c.guard == model.GuardUnknown {
		c.caveats = append(c.caveats, model.CaveatGuardUnknown)
	}
	if c.guard == model.GuardInactive {
		c.caveats = append(c.caveats, model.CaveatGuardInactive)
	}
	if assumed || c.sym.Flags.Has(model.FlagAssumed) {
		c.caveats = append(c.caveats, model.CaveatAssumed)
	}
	if c.sym.Flags.Has(model.FlagSplitByDirective) {
		c.damaged = true
		c.caveats = append(c.caveats, model.CaveatParseError)
	}
	if c.sym.Type.UnknownWhy == model.UnknownParseError {
		c.damaged = true
		c.caveats = append(c.caveats, model.CaveatParseError)
	}
	if f, ok := env.e.factsFor(c.sym.File); ok {
		if f.ParseErrors > 0 {
			c.damaged = true
			c.caveats = append(c.caveats, model.CaveatParseError)
		}
		if f.ParseStopped {
			c.damaged = true
			c.caveats = append(c.caveats, model.CaveatParseStopped)
		}
	}
	env.addFileCaveats(c, opts)
}

func (env *queryEnv) addFileCaveats(c *candidate, opts buildOptions) {
	if opts.wantsBody && c.hasRoot && c.rootKind == model.RootLibrary && env.rootHeadersOnly(c.fileID) {
		c.caveats = append(c.caveats, model.CaveatHeadersOnly)
	}
}

func (env *queryEnv) rootHeadersOnly(file model.FileID) bool {
	root, ok := env.e.rootForFile(file)
	return ok && root.HeadersOnly
}

func (env *queryEnv) prepareConfidence(c *candidate) {
	var base model.Confidence
	switch {
	case c.weakMember:
		base = model.ConfidenceHeuristic
	case c.isMacro:
		switch c.tier {
		case 0, 1:
			base = model.ConfidenceExact
		case 2:
			base = model.ConfidenceStrong
		case 3, 4:
			base = model.ConfidenceWeak
		default:
			base = model.ConfidenceHeuristic
		}
	case c.lexical:
		base = model.ConfidenceExact
	case c.tier == 0:
		base = model.ConfidenceExact
	case c.tier == 1:
		base = model.ConfidenceStrong
	case c.tier == 2:
		if c.static {
			base = model.ConfidenceExact
		} else {
			base = model.ConfidenceStrong
		}
	case c.tier == 3, c.tier == 4:
		base = model.ConfidenceWeak
	default:
		base = model.ConfidenceHeuristic
	}
	if c.hasConfHint && c.confHint < base {
		base = c.confHint
	}
	conf := base
	if c.guard == model.GuardUnknown {
		conf = capConfidence(conf, model.ConfidenceWeak)
	}
	if c.guard == model.GuardInactive {
		conf = capConfidence(conf, model.ConfidenceHeuristic)
	}
	if c.damaged {
		conf = capConfidence(conf, model.ConfidenceHeuristic)
	}
	if c.sym.Flags.Has(model.FlagAssumed) || c.guardAssumed {
		conf = capConfidence(conf, model.ConfidenceWeak)
	}
	if c.sym.Origin == model.OriginUnknown && !c.isMacro {
		conf = capConfidence(conf, model.ConfidenceWeak)
	}
	c.baseConfidence = base
	c.confidence = conf
	if conf < base {
		c.lowered = true
	}
}

func capConfidence(c, max model.Confidence) model.Confidence {
	if c > max {
		return max
	}
	return c
}

func normalizeCaveats(in []model.Caveat) []model.Caveat {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[model.Caveat]bool, len(in))
	out := make([]model.Caveat, 0, len(in))
	for _, c := range in {
		if seen[c] {
			continue
		}
		seen[c] = true
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func mergeCaveats(lists ...[]model.Caveat) []model.Caveat {
	var all []model.Caveat
	for _, l := range lists {
		all = append(all, l...)
	}
	return normalizeCaveats(all)
}

func guardRank(g model.GuardState) int {
	switch g {
	case model.GuardActive:
		return 0
	case model.GuardUnknown:
		return 1
	default:
		return 2
	}
}

func prefRank(c candidate, kind queryKind) int {
	switch kind {
	case queryDeclaration:
		if c.sym.Flags.Has(model.FlagDeclaration) || c.isMacro {
			return 0
		}
		if c.sym.IsDefinition() {
			return 1
		}
		return 2
	case queryDefinition, queryImplementation:
		if c.isMacro {
			return 0
		}
		if c.sym.IsDefinition() {
			return 0
		}
		if c.sym.Flags.Has(model.FlagDeclaration) {
			return 1
		}
		return 2
	default:
		if c.isMacro {
			return 0
		}
		if c.sym.IsDefinition() {
			return 0
		}
		if c.sym.Flags.Has(model.FlagDeclaration) {
			return 1
		}
		return 2
	}
}

func candidateLess(a, b candidate, kind queryKind) bool {
	if a.tier != b.tier {
		return a.tier < b.tier
	}
	if a.distance != b.distance {
		return a.distance < b.distance
	}
	if a.tier >= 3 {
		if a.hasRoot != b.hasRoot {
			return a.hasRoot
		}
		if a.hasRoot {
			if a.rootKind != b.rootKind {
				return a.rootKind < b.rootKind
			}
			if a.rootPriority != b.rootPriority {
				return a.rootPriority < b.rootPriority
			}
			if a.rootName != b.rootName {
				return a.rootName < b.rootName
			}
			if a.rootPath != b.rootPath {
				return a.rootPath < b.rootPath
			}
		}
	}
	if ga, gb := guardRank(a.guard), guardRank(b.guard); ga != gb {
		return ga < gb
	}
	if pa, pb := prefRank(a, kind), prefRank(b, kind); pa != pb {
		return pa < pb
	}
	if a.sig != b.sig {
		return a.sig < b.sig
	}
	if a.shared != b.shared {
		return a.shared > b.shared
	}
	if a.relLen != b.relLen {
		return a.relLen < b.relLen
	}
	if a.path != b.path {
		return a.path < b.path
	}
	if a.fileID != b.fileID {
		return a.fileID < b.fileID
	}
	if a.spanStart != b.spanStart {
		return a.spanStart < b.spanStart
	}
	if a.spanEnd != b.spanEnd {
		return a.spanEnd < b.spanEnd
	}
	if a.name != b.name {
		return a.name < b.name
	}
	if a.isMacro != b.isMacro {
		return !a.isMacro
	}
	return a.id < b.id
}

func sortCandidates(cs []candidate, kind queryKind) {
	sort.SliceStable(cs, func(i, j int) bool { return candidateLess(cs[i], cs[j], kind) })
}

func capMultipleCandidates(cs []candidate) {
	if len(cs) < 2 {
		return
	}
	distinctRoots := false
	firstRoot := cs[0].rootPath
	firstKind := cs[0].rootKind
	for _, c := range cs[1:] {
		if c.rootPath != firstRoot || c.rootKind != firstKind {
			distinctRoots = true
			break
		}
	}
	for i := range cs {
		limit := model.ConfidenceWeak
		if distinctRoots && cs[i].tier >= 3 {
			limit = model.ConfidenceHeuristic
		}
		if cs[i].confidence > limit {
			cs[i].confidence = limit
			cs[i].lowered = true
		}
	}
}

func (env *queryEnv) baseEvidence(wantsBody bool) model.Evidence {
	ev := model.Evidence{
		Fidelity:     model.FidelityIndexed,
		Completeness: model.CompletenessScopeTotal,
		Status:       model.StatusOK,
		Answered:     true,
	}
	f := env.view.facts
	if f.ParseErrors > 0 {
		ev.Caveats = append(ev.Caveats, model.CaveatParseError)
		ev.Completeness = model.CompletenessScopePartial
	}
	if f.ParseStopped {
		ev.Caveats = append(ev.Caveats, model.CaveatParseStopped)
		ev.Completeness = model.CompletenessScopePartial
	}
	for _, gd := range f.Guards {
		if gd.State == model.GuardUnknown {
			ev.Caveats = append(ev.Caveats, model.CaveatGuardUnknown)
			ev.Completeness = model.CompletenessScopePartial
		}
		if gd.Assumed {
			ev.Caveats = append(ev.Caveats, model.CaveatAssumed)
			ev.Completeness = model.CompletenessScopePartial
		}
	}
	for _, c := range f.Caveats {
		ev.Caveats = append(ev.Caveats, c)
		ev.Completeness = model.CompletenessScopePartial
	}
	if env.closure.unresolved {
		ev.Caveats = append(ev.Caveats, model.CaveatUnresolvedInclude)
		ev.Completeness = model.CompletenessScopePartial
	}
	if wantsBody {
		if root, ok := env.e.rootForFile(env.file); ok && root.Kind == model.RootLibrary && root.HeadersOnly {
			ev.Caveats = append(ev.Caveats, model.CaveatHeadersOnly)
			ev.Completeness = model.CompletenessScopePartial
		}
	}
	ev.Caveats = normalizeCaveats(ev.Caveats)
	if len(ev.Caveats) > 0 {
		ev.Status = model.StatusDegraded
	}
	return ev
}

func (env *queryEnv) buildAnswer(cs []candidate, opts buildOptions) Answer {
	if len(cs) == 0 {
		ev := env.baseEvidence(opts.wantsBody)
		ev.Status = model.StatusPartial
		ev.Answered = true
		return Answer{
			Evidence:   ev,
			Confidence: model.ConfidenceUnknown,
			Message:    "no candidates in indexed facts",
		}
	}
	sortCandidates(cs, opts.kind)
	capMultipleCandidates(cs)
	locations := make([]Location, 0, len(cs))
	var allCaveats []model.Caveat
	bestConf := model.ConfidenceUnknown
	anyLowered := false
	for _, c := range cs {
		loc := env.locationFor(c)
		locations = append(locations, loc)
		allCaveats = append(allCaveats, c.caveats...)
		if c.confidence > bestConf {
			bestConf = c.confidence
		}
		if c.lowered {
			anyLowered = true
		}
	}
	base := env.baseEvidence(opts.wantsBody)
	ev := base
	ev.Caveats = mergeCaveats(base.Caveats, allCaveats)
	if len(ev.Caveats) > 0 {
		ev.Completeness = model.CompletenessScopePartial
		ev.Status = model.StatusDegraded
	}
	if anyLowered {
		ev.Lowered = true
		ev.Status = model.StatusDegraded
	}
	if bestConf <= model.ConfidenceWeak && ev.Status == model.StatusOK {
		ev.Status = model.StatusDegraded
	}
	ev.Answered = true
	ev.Fidelity = model.FidelityIndexed
	for _, loc := range locations {
		if loc.Evidence.Fidelity == model.FidelitySyntactic && ev.Fidelity == model.FidelityIndexed {
			ev.Fidelity = model.FidelitySyntactic
		}
	}
	return Answer{Locations: locations, Evidence: ev, Confidence: bestConf}
}

func (env *queryEnv) locationFor(c candidate) Location {
	loc := Location{
		File:       c.fileID,
		Path:       c.path,
		Confidence: c.confidence,
	}
	if c.isMacro {
		loc.Span = c.macro.Span
		loc.NameSpan = c.macro.Span
		loc.Kind = model.SymbolMacro
	} else {
		loc.Span = c.sym.Span
		loc.NameSpan = c.sym.NameSpan
		if !loc.NameSpan.Valid() {
			loc.NameSpan = c.sym.Span
		}
		loc.Kind = c.sym.Kind
	}
	completeness := model.CompletenessScopeTotal
	if len(c.caveats) > 0 || c.damaged || c.guard != model.GuardActive || c.weakMember {
		completeness = model.CompletenessScopePartial
	}
	status := model.StatusOK
	if len(c.caveats) > 0 || c.lowered || c.confidence <= model.ConfidenceWeak {
		status = model.StatusDegraded
	}
	loc.Evidence = model.Evidence{
		Fidelity:     c.fidelity,
		Completeness: completeness,
		Status:       status,
		Caveats:      c.caveats,
		Answered:     true,
		Lowered:      c.lowered,
	}
	return loc
}

func refusedAnswer(message string) Answer {
	return Answer{
		Evidence: model.Evidence{
			Fidelity:     model.FidelityNone,
			Completeness: model.CompletenessScopeUnknown,
			Status:       model.StatusRefused,
			Answered:     false,
		},
		Confidence: model.ConfidenceUnknown,
		Message:    message,
	}
}

func missingFileAnswer(message string) Answer {
	return Answer{
		Evidence: model.Evidence{
			Fidelity:     model.FidelityNone,
			Completeness: model.CompletenessScopeUnknown,
			Status:       model.StatusPartial,
			Answered:     false,
		},
		Confidence: model.ConfidenceUnknown,
		Message:    message,
	}
}
