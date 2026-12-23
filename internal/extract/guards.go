package extract

import (
	"strings"

	"lwclangd/internal/model"
)

type localMacroState uint8

const (
	localUnknown localMacroState = iota
	localDefined
	localUndefined
)

type localMacroEntry struct {
	state        localMacroState
	body         string
	params       []string
	variadic     bool
	functionLike bool
}

// fileCondEnv is the file-local macro timeline used to evaluate conditions at
// their own offset.
type fileCondEnv struct {
	m map[string]*localMacroEntry
}

func newFileCondEnv() *fileCondEnv {
	return &fileCondEnv{m: make(map[string]*localMacroEntry)}
}

func (e *fileCondEnv) setDefined(name, body string, params []string, variadic, functionLike bool) {
	cp := append([]string(nil), params...)
	if len(cp) == 0 {
		cp = nil
	}
	e.m[name] = &localMacroEntry{state: localDefined, body: body, params: cp, variadic: variadic, functionLike: functionLike}
}

func (e *fileCondEnv) setUnknown(name string) {
	e.m[name] = &localMacroEntry{state: localUnknown}
}

func (e *fileCondEnv) setUndefined(name string) {
	e.m[name] = &localMacroEntry{state: localUndefined}
}

func (e *fileCondEnv) definedState(name string) CondDefinedState {
	entry := e.m[name]
	if entry == nil {
		return CondUnanswered
	}
	switch entry.state {
	case localDefined:
		return CondDefined
	case localUndefined:
		return CondUndefined
	default:
		return CondUnanswered
	}
}

func (e *fileCondEnv) CondDefined(name string) CondDefinedState {
	return e.definedState(name)
}

func (e *fileCondEnv) CondMacro(name string) (CondMacro, bool) {
	entry := e.m[name]
	if entry == nil || entry.state != localDefined {
		return CondMacro{}, false
	}
	if entry.functionLike && len(entry.params) == 0 && !entry.variadic {
		return CondMacro{}, false
	}
	return CondMacro{Body: entry.body, Params: append([]string(nil), entry.params...), Variadic: entry.variadic}, true
}

type guardRegion struct {
	id    model.GuardID
	start uint32
	end   uint32
}

type condMatch struct {
	close    int
	open     int
	branches []int
	hasElse  bool
}

type guardBuild struct {
	guards  []model.Guard
	regions []guardRegion
}

func clampU32(v, n int) uint32 {
	if v < 0 {
		return 0
	}
	if v > n {
		return uint32(n)
	}
	return uint32(v)
}

func dirSpan(d *directive, n int) model.Span {
	return model.Span{Start: clampU32(d.start, n), End: clampU32(d.end, n)}
}

func kindForDir(k dirKind) model.GuardKind {
	switch k {
	case dirIf:
		return model.GuardIf
	case dirIfdef:
		return model.GuardIfdef
	case dirIfndef:
		return model.GuardIfndef
	case dirElif:
		return model.GuardElif
	case dirElse:
		return model.GuardElse
	case dirEndif:
		return model.GuardEndif
	case dirPragmaOnce:
		return model.GuardPragmaOnce
	default:
		return model.GuardIf
	}
}

func condTextForDir(d *directive) string {
	switch d.kind {
	case dirIf, dirElif:
		return d.condText
	case dirIfdef, dirIfndef:
		return d.name
	default:
		return ""
	}
}

func condStateToHolds(s CondState) CondState {
	switch s {
	case CondTrue:
		return CondTrue
	case CondFalse:
		return CondFalse
	default:
		return CondUnknown
	}
}

func combineBranchState(parent model.GuardState, holds CondState, earlierTrue, earlierUnknown bool) model.GuardState {
	if parent == model.GuardInactive {
		return model.GuardInactive
	}
	if earlierTrue {
		return model.GuardInactive
	}
	switch holds {
	case CondFalse:
		return model.GuardInactive
	case CondUnknown:
		return model.GuardUnknown
	default:
		if parent == model.GuardUnknown || earlierUnknown {
			return model.GuardUnknown
		}
		return model.GuardActive
	}
}

func evalIfdef(name string, isIfdef bool, env *fileCondEnv, assume bool) (CondState, bool) {
	if name == "" {
		return CondUnknown, false
	}
	defined := CondUnknown
	assumed := false
	if isCondKeyword(name) {
		defined = CondFalse
	} else {
		switch env.definedState(name) {
		case CondDefined:
			defined = CondTrue
		case CondUndefined:
			defined = CondFalse
		default:
			if isBuiltinCondMacro(name) {
				defined = CondTrue
			} else if assume {
				defined = CondFalse
				assumed = true
			}
		}
	}
	if defined == CondUnknown {
		return CondUnknown, assumed
	}
	if !isIfdef {
		if defined == CondTrue {
			return CondFalse, assumed
		}
		return CondTrue, assumed
	}
	return defined, assumed
}

func matchConditionals(dirs []directive) []condMatch {
	matches := make([]condMatch, len(dirs))
	for i := range matches {
		matches[i].close = -1
		matches[i].open = -1
	}
	stack := make([]int, 0, 8)
	for i := range dirs {
		switch dirs[i].kind {
		case dirIf, dirIfdef, dirIfndef:
			stack = append(stack, i)
		case dirElif, dirElse:
			if len(stack) == 0 {
				continue
			}
			op := stack[len(stack)-1]
			matches[op].branches = append(matches[op].branches, i)
			if dirs[i].kind == dirElse {
				matches[op].hasElse = true
			}
			matches[i].open = op
		case dirEndif:
			if len(stack) == 0 {
				continue
			}
			op := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			matches[op].close = i
			matches[i].open = op
		}
	}
	return matches
}

// onlyWhitespaceAndComments reports whether src[a:b] contains no code.
func onlyWhitespaceAndComments(src []byte, a, b int) bool {
	if a < 0 {
		a = 0
	}
	if b > len(src) {
		b = len(src)
	}
	if a == 0 && b >= 3 && src[0] == 0xEF && src[1] == 0xBB && src[2] == 0xBF {
		a = 3
	}
	i := a
	for i < b {
		c := src[i]
		if isHSpace(c) || c == '\n' {
			i++
			continue
		}
		if c == '/' && i+1 < b {
			if src[i+1] == '/' {
				i += 2
				for i < b && src[i] != '\n' {
					i++
				}
				continue
			}
			if src[i+1] == '*' {
				i += 2
				for i+1 < b && !(src[i] == '*' && src[i+1] == '/') {
					i++
				}
				if i+1 < b {
					i += 2
				} else {
					i = b
				}
				continue
			}
		}
		return false
	}
	return true
}

// findIncludeGuard recognizes a canonical file include guard and returns the
// opening directive index, the guard macro name, and the #define index.
func findIncludeGuard(src []byte, dirs []directive, matches []condMatch) (int, string, int) {
	first := -1
	for i := range dirs {
		switch dirs[i].kind {
		case dirIf, dirIfdef, dirIfndef:
			first = i
		}
		if first >= 0 {
			break
		}
	}
	if first < 0 {
		return -1, "", -1
	}
	d := &dirs[first]
	if !onlyWhitespaceAndComments(src, 0, d.start) {
		return -1, "", -1
	}
	var name string
	switch d.kind {
	case dirIfndef:
		name = d.name
	case dirIf:
		n, ok := parseNotDefined(d.condText)
		if !ok {
			return -1, "", -1
		}
		name = n
	default:
		return -1, "", -1
	}
	if name == "" {
		return -1, "", -1
	}
	m := matches[first]
	if m.close < 0 || len(m.branches) != 0 {
		return -1, "", -1
	}
	if first+1 >= len(dirs) {
		return -1, "", -1
	}
	def := &dirs[first+1]
	if def.kind != dirDefine || def.name != name {
		return -1, "", -1
	}
	if !onlyWhitespaceAndComments(src, d.next, def.start) {
		return -1, "", -1
	}
	closeDir := &dirs[m.close]
	if !onlyWhitespaceAndComments(src, closeDir.next, len(src)) {
		return -1, "", -1
	}
	return first, name, first + 1
}

type openCond struct {
	openingGuard model.GuardID
	parentGuard  model.GuardID
	branchGuard  model.GuardID
	transparent  bool
	branchIndex  uint8
	holds        CondState
	anyTrue      bool
	anyUnknown   bool
	assumed      bool
	openingDir   int
}

func buildGuards(src []byte, dirs []directive, assumeUndefined bool, injected []CondDefine) guardBuild {
	gb := guardBuild{guards: make([]model.Guard, 0, 8)}
	if len(dirs) == 0 {
		return gb
	}
	matches := matchConditionals(dirs)
	guardOpen, guardName, guardDefine := findIncludeGuard(src, dirs, matches)
	_ = guardDefine
	env := newFileCondEnv()
	// Predefine injected -D values before processing file directives; any
	// in-file #define/#undef of the same name overwrites them (map write).
	for _, d := range injected {
		env.setDefined(d.Name, d.Body, nil, false, false)
	}
	n := len(src)
	addGuard := func(g model.Guard) model.GuardID {
		id := model.GuardID(len(gb.guards))
		gb.guards = append(gb.guards, g)
		return id
	}
	guardStateOf := func(id model.GuardID) (model.GuardState, bool) {
		if id == model.NoGuard || int(id) < 0 || int(id) >= len(gb.guards) {
			return model.GuardActive, false
		}
		return gb.guards[id].State, gb.guards[id].Assumed
	}
	stack := make([]openCond, 0, 8)
	currentGuard := model.NoGuard
	for i := range dirs {
		d := &dirs[i]
		switch d.kind {
		case dirIf, dirIfdef, dirIfndef:
			if i == guardOpen {
				gid := addGuard(model.Guard{
					Parent:   model.NoGuard,
					Kind:     model.GuardIncludeGuard,
					CondText: guardName,
					Branch:   0,
					Span:     dirSpan(d, n),
					Region:   model.Span{Start: clampU32(d.next, n), End: clampU32(d.next, n)},
					State:    model.GuardActive,
				})
				stack = append(stack, openCond{
					openingGuard: gid,
					parentGuard:  currentGuard,
					branchGuard:  gid,
					transparent:  true,
					holds:        CondTrue,
					openingDir:   i,
				})
				continue
			}
			var holds CondState
			var assumed bool
			if d.kind == dirIf {
				res := EvalCondition(d.condText, env, CondOptions{AssumeUndefined: assumeUndefined})
				holds = condStateToHolds(res.State)
				assumed = res.Assumed
			} else {
				holds, assumed = evalIfdef(d.name, d.kind == dirIfdef, env, assumeUndefined)
			}
			pState, pAssumed := guardStateOf(currentGuard)
			state := combineBranchState(pState, holds, false, false)
			gid := addGuard(model.Guard{
				Parent:   currentGuard,
				Kind:     kindForDir(d.kind),
				CondText: condTextForDir(d),
				Branch:   0,
				Span:     dirSpan(d, n),
				Region:   model.Span{Start: clampU32(d.next, n), End: clampU32(d.next, n)},
				State:    state,
				Assumed:  pAssumed || assumed,
			})
			stack = append(stack, openCond{
				openingGuard: gid,
				parentGuard:  currentGuard,
				branchGuard:  gid,
				branchIndex:  0,
				holds:        holds,
				assumed:      pAssumed || assumed,
				openingDir:   i,
			})
			currentGuard = gid
		case dirElif, dirElse:
			if len(stack) == 0 {
				continue
			}
			top := &stack[len(stack)-1]
			if top.transparent {
				continue
			}
			gb.guards[top.branchGuard].Region.End = clampU32(d.start, n)
			if top.holds == CondTrue {
				top.anyTrue = true
			}
			if top.holds == CondUnknown {
				top.anyUnknown = true
			}
			var holds CondState
			var assumed bool
			if d.kind == dirElse {
				holds = CondTrue
			} else {
				res := EvalCondition(d.condText, env, CondOptions{AssumeUndefined: assumeUndefined})
				holds = condStateToHolds(res.State)
				assumed = res.Assumed
			}
			pState, pAssumed := guardStateOf(top.parentGuard)
			state := combineBranchState(pState, holds, top.anyTrue, top.anyUnknown)
			top.branchIndex++
			if top.branchIndex == 0 {
				top.branchIndex = 1
			}
			gid := addGuard(model.Guard{
				Parent:   top.parentGuard,
				Kind:     kindForDir(d.kind),
				CondText: condTextForDir(d),
				Branch:   top.branchIndex,
				Span:     dirSpan(d, n),
				Region:   model.Span{Start: clampU32(d.next, n), End: clampU32(d.next, n)},
				State:    state,
				Assumed:  pAssumed || assumed || top.assumed,
			})
			top.branchGuard = gid
			top.holds = holds
			if assumed {
				top.assumed = true
			}
			currentGuard = gid
		case dirEndif:
			if len(stack) == 0 {
				continue
			}
			top := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			gb.guards[top.branchGuard].Region.End = clampU32(d.start, n)
			addGuard(model.Guard{
				Parent: top.openingGuard,
				Kind:   model.GuardEndif,
				Span:   dirSpan(d, n),
				Region: dirSpan(d, n),
				State:  model.GuardActive,
			})
			currentGuard = top.parentGuard
		case dirDefine:
			if d.name == "" {
				continue
			}
			state := model.GuardActive
			if currentGuard != model.NoGuard && int(currentGuard) < len(gb.guards) {
				state = gb.guards[currentGuard].State
			}
			switch state {
			case model.GuardActive:
				env.setDefined(d.name, d.body, d.params, d.variadic, d.functionLike)
			case model.GuardUnknown:
				env.setUnknown(d.name)
			}
		case dirUndef:
			if d.name == "" {
				continue
			}
			state := model.GuardActive
			if currentGuard != model.NoGuard && int(currentGuard) < len(gb.guards) {
				state = gb.guards[currentGuard].State
			}
			switch state {
			case model.GuardActive:
				env.setUndefined(d.name)
			case model.GuardUnknown:
				env.setUnknown(d.name)
			}
		case dirPragmaOnce:
			if len(stack) == 0 {
				addGuard(model.Guard{
					Parent: model.NoGuard,
					Kind:   model.GuardPragmaOnce,
					Span:   dirSpan(d, n),
					Region: dirSpan(d, n),
					State:  model.GuardActive,
				})
			}
		}
	}
	for i := range stack {
		top := stack[i]
		gb.guards[top.branchGuard].Region.End = clampU32(len(src), n)
	}
	for id, g := range gb.guards {
		switch g.Kind {
		case model.GuardIf, model.GuardIfdef, model.GuardIfndef, model.GuardElif, model.GuardElse:
			if g.Region.Start < g.Region.End {
				gb.regions = append(gb.regions, guardRegion{id: model.GuardID(id), start: g.Region.Start, end: g.Region.End})
			}
		}
	}
	return gb
}

func (gb *guardBuild) guardAt(off uint32) model.GuardID {
	best := model.NoGuard
	var bestLen uint32
	for _, r := range gb.regions {
		if off < r.start || off >= r.end {
			continue
		}
		l := r.end - r.start
		if best == model.NoGuard || l < bestLen || (l == bestLen && r.id > best) {
			best = r.id
			bestLen = l
		}
	}
	return best
}

// parseNegatedDefined is a small helper kept for tests and guard detection.
func parseNegatedDefined(cond string) (string, bool) {
	if !strings.HasPrefix(strings.TrimSpace(cond), "!") {
		return "", false
	}
	return parseNotDefined(cond)
}
