package extract

import (
	"strings"

	"lwclangd/internal/model"
)

// macroDef is the mutable extraction-time representation of one #define.
type macroDef struct {
	dirIndex     int
	name         string
	nameStart    int
	nameEnd      int
	params       []string
	functionLike bool
	variadic     bool
	body         string
	bodyStart    int
	bodyEnd      int
	spanStart    int
	spanEnd      int
	class        model.MacroClass
	mods         []string
	alias        string
	value        *int64
	clean        bool
	transparent  bool
	// guardState is the guard state of this definition, assigned by
	// classifyMacrosWithGuards (zero value GuardActive when no guardBuild is
	// supplied, preserving the unguarded classifier contract).
	guardState model.GuardState
}

type macroTok struct {
	kind string // "ident" or "punct"
	text string
}

func tokenizeMacroBody(body string) []macroTok {
	out := make([]macroTok, 0, 16)
	i := 0
	for i < len(body) {
		c := body[i]
		if isHSpace(c) || c == '\n' {
			i++
			continue
		}
		if c == '"' || c == '\'' {
			quote := c
			start := i
			i++
			for i < len(body) {
				if body[i] == '\\' && i+1 < len(body) {
					i += 2
					continue
				}
				if body[i] == quote {
					i++
					break
				}
				i++
			}
			out = append(out, macroTok{kind: "string", text: body[start:i]})
			continue
		}
		if isIdentStart(c) {
			start := i
			i++
			for i < len(body) && isIdentPart(body[i]) {
				i++
			}
			out = append(out, macroTok{kind: "ident", text: body[start:i]})
			continue
		}
		if c >= '0' && c <= '9' {
			start := i
			i++
			for i < len(body) && (isIdentPart(body[i]) || body[i] == '.') {
				i++
			}
			out = append(out, macroTok{kind: "number", text: body[start:i]})
			continue
		}
		out = append(out, macroTok{kind: "punct", text: string(c)})
		i++
	}
	return out
}

func parseMacroDefs(dirs []directive, src []byte) []*macroDef {
	out := make([]*macroDef, 0, 8)
	for i := range dirs {
		d := &dirs[i]
		if d.kind != dirDefine || d.name == "" {
			continue
		}
		m := &macroDef{
			dirIndex:     i,
			name:         d.name,
			nameStart:    d.nameStart,
			nameEnd:      d.nameEnd,
			params:       append([]string(nil), d.params...),
			functionLike: d.functionLike,
			variadic:     d.variadic,
			body:         d.body,
			bodyStart:    d.bodyStart,
			bodyEnd:      d.bodyEnd,
			spanStart:    d.start,
			spanEnd:      d.end,
		}
		if len(m.params) == 0 {
			m.params = nil
		}
		out = append(out, m)
	}
	classifyMacros(out, nil)
	return out
}

func isQualifierKeyword(name string) bool {
	switch name {
	case "const", "volatile", "restrict", "__restrict", "__restrict__",
		"__const", "__const__", "__volatile", "__volatile__", "_Atomic",
		"static", "inline", "__inline", "__inline__", "__forceinline",
		"_Noreturn", "constexpr", "mutable", "virtual", "explicit", "register":
		return true
	}
	return false
}

func isAttributeKeyword(name string) bool {
	switch name {
	case "__attribute__", "__attribute", "__declspec", "alignas", "_Alignas":
		return true
	}
	return false
}

func transparentKindOf(m *macroDef, byName map[string]*macroDef) (kind string, mods []string, ok bool) {
	return transparentKindOfVisited(m, byName, make(map[*macroDef]bool))
}

// transparentKindOfVisited is transparentKindOf with a recursion guard.
// Mutually recursive alias definitions (for example GCC stdbool.h defines
// bool as _Bool and _Bool as bool in opposite preprocessor branches) must not
// recurse forever; a cycle simply fails the transparent classification.
func transparentKindOfVisited(m *macroDef, byName map[string]*macroDef, visiting map[*macroDef]bool) (kind string, mods []string, ok bool) {
	if visiting[m] {
		return "", nil, false
	}
	visiting[m] = true
	defer delete(visiting, m)
	toks := tokenizeMacroBody(m.body)
	if len(toks) == 0 {
		if m.functionLike {
			return "", nil, false
		}
		return "object", nil, true
	}
	hasQual := false
	hasAttr := false
	inherited := ""
	seen := make(map[string]bool)
	addMod := func(s string) {
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		mods = append(mods, s)
	}
	paramSet := make(map[string]bool, len(m.params))
	for _, p := range m.params {
		paramSet[p] = true
	}
	for i := 0; i < len(toks); {
		t := toks[i]
		if t.kind == "punct" {
			if t.text == "(" || t.text == ")" || t.text == "," {
				i++
				continue
			}
			return "", nil, false
		}
		if t.kind == "number" {
			return "", nil, false
		}
		name := t.text
		if isAttributeKeyword(name) {
			j := i + 1
			if j < len(toks) && toks[j].kind == "punct" && toks[j].text == "(" {
				close := matchTokParen(toks, j)
				if close < 0 {
					return "", nil, false
				}
				addMod(name)
				for k := j + 1; k < close; k++ {
					if toks[k].kind == "ident" && !paramSet[toks[k].text] {
						addMod(toks[k].text)
					}
				}
				hasAttr = true
				i = close + 1
				continue
			}
			return "", nil, false
		}
		if isQualifierKeyword(name) {
			hasQual = true
			addMod(name)
			i++
			continue
		}
		if target, found := byName[name]; found && target != m {
			tk, tmods, tok := transparentKindOfVisited(target, byName, visiting)
			if !tok {
				return "", nil, false
			}
			j := i + 1
			if target.functionLike {
				if j >= len(toks) || toks[j].kind != "punct" || toks[j].text != "(" {
					return "", nil, false
				}
				close := matchTokParen(toks, j)
				if close < 0 {
					return "", nil, false
				}
				i = close + 1
			} else {
				i = j
			}
			switch tk {
			case "object":
				if inherited == "" {
					inherited = "object"
				}
			case "attribute":
				hasAttr = true
				if inherited == "" {
					inherited = "attribute"
				}
			case "qualifier":
				hasQual = true
				if inherited == "" {
					inherited = "qualifier"
				}
			}
			for _, tm := range tmods {
				addMod(tm)
			}
			continue
		}
		return "", nil, false
	}
	if hasQual {
		return "qualifier", mods, true
	}
	if hasAttr {
		return "attribute", mods, true
	}
	if inherited != "" {
		return inherited, mods, true
	}
	return "", nil, false
}

func matchTokParen(toks []macroTok, open int) int {
	if open < 0 || open >= len(toks) || toks[open].kind != "punct" || toks[open].text != "(" {
		return -1
	}
	depth := 0
	for i := open; i < len(toks); i++ {
		if toks[i].kind != "punct" {
			continue
		}
		switch toks[i].text {
		case "(":
			depth++
		case ")":
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func isStandardTypeName(name string) bool {
	switch name {
	case "size_t", "ssize_t", "ptrdiff_t", "intptr_t", "uintptr_t",
		"int8_t", "int16_t", "int32_t", "int64_t",
		"uint8_t", "uint16_t", "uint32_t", "uint64_t",
		"bool", "wchar_t", "char8_t", "char16_t", "char32_t",
		"DWORD", "WORD", "BYTE", "UINT", "ULONG", "LONG", "INT", "BOOL",
		"VOID", "HANDLE", "PVOID", "LPVOID", "CHAR", "UCHAR", "USHORT",
		"WCHAR", "TCHAR", "LPSTR", "LPCSTR", "LPWSTR", "LPCWSTR",
		"HRESULT", "DWORD32", "DWORD64", "QWORD",
		"UINT8", "UINT16", "UINT32", "UINT64", "INT8", "INT16", "INT32", "INT64":
		return true
	}
	return false
}

func isTypeKeywordName(name string) bool {
	switch name {
	case "void", "char", "short", "int", "long", "float", "double",
		"signed", "unsigned", "_Bool", "_Complex", "_Imaginary", "bool",
		"const", "volatile", "restrict", "struct", "union", "enum", "class":
		return true
	}
	return false
}

func isTypeNameBody(body string, typedefNames map[string]bool) bool {
	toks := tokenizeMacroBody(body)
	if len(toks) == 0 {
		return false
	}
	if len(toks) == 1 {
		t := toks[0]
		if t.kind != "ident" {
			return false
		}
		if isStandardTypeName(t.text) || strings.HasSuffix(t.text, "_t") {
			return true
		}
		if typedefNames != nil && typedefNames[t.text] {
			return true
		}
		return false
	}
	sawType := false
	expectTagName := false
	for i, t := range toks {
		if expectTagName {
			if t.kind != "ident" {
				return false
			}
			expectTagName = false
			continue
		}
		if t.kind == "punct" {
			if t.text == "*" {
				continue
			}
			return false
		}
		if t.kind != "ident" {
			return false
		}
		if t.text == "struct" || t.text == "union" || t.text == "enum" || t.text == "class" {
			sawType = true
			expectTagName = true
			continue
		}
		if isTypeKeywordName(t.text) {
			sawType = true
			continue
		}
		if i == len(toks)-1 && (isStandardTypeName(t.text) || strings.HasSuffix(t.text, "_t") || (typedefNames != nil && typedefNames[t.text])) {
			sawType = true
			continue
		}
		return false
	}
	return sawType && !expectTagName
}

func containsOpaqueObject(body string) bool {
	if strings.Contains(body, "##") {
		return true
	}
	if strings.Contains(body, "({") {
		return true
	}
	if strings.Contains(body, ";") {
		return true
	}
	// Stringize operator outside strings.
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(body) {
				if body[i] == '\\' {
					i += 2
					continue
				}
				if body[i] == quote {
					break
				}
				i++
			}
			continue
		}
		if c == '#' && (i == 0 || body[i-1] != '#') {
			if i+1 >= len(body) || body[i+1] != '#' {
				return true
			}
		}
	}
	return false
}

func containsOpaqueFunction(body string) bool {
	if strings.Contains(body, "##") {
		return true
	}
	if strings.Contains(body, "({") {
		return true
	}
	for i := 0; i < len(body); i++ {
		c := body[i]
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(body) {
				if body[i] == '\\' {
					i += 2
					continue
				}
				if body[i] == quote {
					break
				}
				i++
			}
			continue
		}
		if c == '#' && (i == 0 || body[i-1] != '#') {
			if i+1 >= len(body) || body[i+1] != '#' {
				return true
			}
		}
	}
	return false
}

func singleIdentifier(body string) string {
	s := strings.TrimSpace(body)
	if s == "" || !isIdentStart(s[0]) {
		return ""
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return ""
		}
	}
	return s
}

func isOpaqueSingleKeyword(body string) bool {
	switch strings.TrimSpace(body) {
	case "extern", "typedef", "using", "namespace", "template", "typename",
		"return", "goto", "if", "else", "for", "while", "switch", "case",
		"break", "continue", "do", "sizeof", "typeof", "__typeof__":
		return true
	}
	return false
}

// classifyMacros assigns MacroClass, Mods, Value and Alias to every macro
// definition. typedefNames contains type names visible in the file; it may be
// nil for the preliminary classification used before repair. This unguarded
// variant treats every definition as active (the pre-guard contract); callers
// with guard facts use classifyMacrosWithGuards.
func classifyMacros(defs []*macroDef, typedefNames map[string]bool) {
	classifyMacrosWithGuards(defs, typedefNames, nil)
}

// classifyMacrosWithGuards is classifyMacros with guard awareness. Definitions
// of the same name are resolved by guard tier: active definitions first, then
// unknown, then inactive. Only the winning tier participates in conflict
// detection, so guard-exclusive definitions (for example #ifdef __linux__
// #define X A #else #define X B #endif) do not downgrade the active branch to
// MacroOpaque. Lower-tier definitions keep their own classification (they are
// filtered from normal hover candidates by analysis, but a hover at the
// definition site still works). Differing bodies/params/variadic inside the
// winning tier remain a genuine conflict and become MacroOpaque.
func classifyMacrosWithGuards(defs []*macroDef, typedefNames map[string]bool, gb *guardBuild) {
	if len(defs) == 0 {
		return
	}
	groups := make(map[string][]*macroDef, len(defs))
	for _, m := range defs {
		m.guardState = guardStateOfDef(m, gb)
		groups[m.name] = append(groups[m.name], m)
	}
	// Representative per name: the highest-priority guard tier's first
	// definition. Alias and transparent resolution use it so an inactive or
	// unknown definition cannot poison the active definition's class.
	byName := make(map[string]*macroDef, len(groups))
	for name, g := range groups {
		tier := dominantDefs(g)
		if len(tier) > 0 {
			byName[name] = tier[0]
		}
	}
	// Transparent classification (attributes/qualifiers/empty/aliases) is
	// per definition because guard-exclusive definitions may have different
	// bodies.
	type transInfo struct {
		kind string
		mods []string
		ok   bool
	}
	trans := make(map[*macroDef]transInfo, len(defs))
	for _, m := range defs {
		k, mods, ok := transparentKindOf(m, byName)
		if !ok {
			continue
		}
		trans[m] = transInfo{kind: k, mods: mods, ok: true}
	}
	for _, m := range defs {
		m.class = model.MacroUnknown
		m.mods = nil
		m.alias = ""
		m.value = nil
		m.transparent = false
		if ti, ok := trans[m]; ok && ti.ok {
			m.transparent = true
			m.mods = append([]string(nil), ti.mods...)
			switch ti.kind {
			case "object":
				m.class = model.MacroObject
			case "qualifier":
				m.class = model.MacroQualifier
			case "attribute":
				m.class = model.MacroAttribute
			}
			if id := singleIdentifier(m.body); id != "" {
				m.alias = id
			}
			continue
		}
		if m.functionLike {
			if containsOpaqueFunction(m.body) {
				m.class = model.MacroOpaque
			} else {
				m.class = model.MacroFunction
			}
			continue
		}
		if m.body == "" {
			m.class = model.MacroObject
			continue
		}
		if id := singleIdentifier(m.body); id != "" {
			m.alias = id
		}
		if v := parseCondIntValue(m.body); v != nil {
			m.class = model.MacroConstant
			m.value = v
			continue
		}
		if isOpaqueSingleKeyword(m.body) {
			m.class = model.MacroOpaque
			continue
		}
		if isTypeNameBody(m.body, typedefNames) {
			m.class = model.MacroTypeName
			continue
		}
		if containsOpaqueObject(m.body) {
			m.class = model.MacroOpaque
			continue
		}
		m.class = model.MacroValue
	}
	// Propagate classes through single-identifier aliases.
	for pass := 0; pass <= len(defs); pass++ {
		changed := false
		for _, m := range defs {
			if m.alias == "" || m.alias == m.name {
				continue
			}
			target := byName[m.alias]
			if target == nil || target == m {
				continue
			}
			switch target.class {
			case model.MacroConstant:
				if m.class != model.MacroConstant || m.value == nil {
					m.class = model.MacroConstant
					if target.value != nil {
						v := *target.value
						m.value = &v
					} else {
						m.value = nil
					}
					changed = true
				}
			case model.MacroTypeName:
				if m.class != model.MacroTypeName {
					m.class = model.MacroTypeName
					changed = true
				}
			case model.MacroOpaque:
				if m.class != model.MacroOpaque {
					m.class = model.MacroOpaque
					m.value = nil
					changed = true
				}
			case model.MacroObject:
				if m.class != model.MacroObject {
					m.class = model.MacroObject
					changed = true
				}
			case model.MacroValue:
				if m.class != model.MacroValue {
					m.class = model.MacroValue
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	// Conflicting definitions of the same name within the dominant guard
	// tier become opaque. Lower tiers do not poison the winner.
	for _, g := range groups {
		if len(g) < 2 {
			continue
		}
		tier := dominantDefs(g)
		if len(tier) < 2 {
			continue
		}
		first := tier[0]
		conflict := false
		for _, m := range tier[1:] {
			if m.functionLike != first.functionLike || m.body != first.body || !sameStrings(m.params, first.params) || m.variadic != first.variadic {
				conflict = true
				break
			}
		}
		if !conflict {
			continue
		}
		for _, m := range tier {
			m.class = model.MacroOpaque
			m.value = nil
			m.transparent = false
			m.mods = nil
		}
	}
}

// guardStateOfDef resolves a definition's guard state. A nil guardBuild or a
// synthetic definition (no source span) is active, matching guardState in the
// analysis package for NoGuard macros.
func guardStateOfDef(m *macroDef, gb *guardBuild) model.GuardState {
	if gb == nil || m.spanStart < 0 {
		return model.GuardActive
	}
	gid := gb.guardAt(uint32(m.spanStart))
	if gid == model.NoGuard || int(gid) < 0 || int(gid) >= len(gb.guards) {
		return model.GuardActive
	}
	return gb.guards[gid].State
}

// dominantDefs returns the definitions in the highest non-empty guard tier:
// active definitions when any exist, otherwise unknown, otherwise inactive.
func dominantDefs(g []*macroDef) []*macroDef {
	for _, want := range [...]model.GuardState{model.GuardActive, model.GuardUnknown, model.GuardInactive} {
		var tier []*macroDef
		for _, m := range g {
			if m.guardState == want {
				tier = append(tier, m)
			}
		}
		if len(tier) > 0 {
			return tier
		}
	}
	return g
}

func sameStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// blankToken records a same-length blanked macro token or invocation.
type blankToken struct {
	start int
	end   int
	mods  []string
}

type blankableMacro struct {
	functionLike bool
	mods         []string
}

func buildBlankedCopy(src []byte, dirs []directive, defs []*macroDef) ([]byte, []blankToken, bool) {
	if len(defs) == 0 {
		return nil, nil, false
	}
	byName := make(map[string][]*macroDef, len(defs))
	for _, m := range defs {
		byName[m.name] = append(byName[m.name], m)
	}
	blankable := make(map[string]blankableMacro, len(defs))
	for name, group := range byName {
		// Blanking follows the winning guard tier so an inactive or unknown
		// definition with a different body cannot suppress the active
		// definition's qualifier/attribute/object classification.
		group = dominantDefs(group)
		allBlank := true
		var fn bool
		var mods []string
		seen := make(map[string]bool)
		for i, m := range group {
			switch m.class {
			case model.MacroQualifier, model.MacroAttribute, model.MacroObject:
			default:
				allBlank = false
			}
			if i == 0 {
				fn = m.functionLike
			} else if m.functionLike != fn {
				allBlank = false
			}
			for _, md := range m.mods {
				if !seen[md] {
					seen[md] = true
					mods = append(mods, md)
				}
			}
		}
		if !allBlank {
			continue
		}
		blankable[name] = blankableMacro{functionLike: fn, mods: mods}
	}
	if len(blankable) == 0 {
		return nil, nil, false
	}
	out := append([]byte(nil), src...)
	toks := make([]blankToken, 0, 8)
	di := 0
	i := 0
	for i < len(src) {
		for di < len(dirs) && dirs[di].next <= i {
			di++
		}
		if di < len(dirs) && i >= dirs[di].start && i < dirs[di].next {
			i = dirs[di].next
			continue
		}
		c := src[i]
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
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' && i+1 < len(src) {
					i += 2
					continue
				}
				if src[i] == quote {
					i++
					break
				}
				if src[i] == '\n' {
					i++
					break
				}
				i++
			}
			continue
		}
		if isIdentStart(c) {
			start := i
			i++
			for i < len(src) && isIdentPart(src[i]) {
				i++
			}
			name := string(src[start:i])
			if info, ok := blankable[name]; ok {
				if info.functionLike {
					j := skipCodeSpace(src, i)
					if j < len(src) && src[j] == '(' {
						close := matchSourceParen(src, j)
						if close >= 0 {
							end := close + 1
							blankRange(out, start, end)
							toks = append(toks, blankToken{start: start, end: end, mods: append([]string(nil), info.mods...)})
							i = end
						}
					}
					continue
				}
				blankRange(out, start, i)
				toks = append(toks, blankToken{start: start, end: i, mods: append([]string(nil), info.mods...)})
				continue
			}
			if name == "__attribute__" || name == "__attribute" || name == "__declspec" || name == "alignas" || name == "_Alignas" {
				j := skipCodeSpace(src, i)
				if j < len(src) && src[j] == '(' {
					close := matchSourceParen(src, j)
					if close >= 0 {
						end := close + 1
						blankRange(out, start, end)
						i = end
						continue
					}
				}
			}
			continue
		}
		i++
	}
	if len(toks) == 0 {
		return nil, nil, false
	}
	return out, toks, true
}

func blankRange(buf []byte, start, end int) {
	if start < 0 {
		start = 0
	}
	if end > len(buf) {
		end = len(buf)
	}
	for i := start; i < end; i++ {
		if buf[i] != '\n' && buf[i] != '\r' {
			buf[i] = ' '
		}
	}
}

func skipCodeSpace(src []byte, i int) int {
	for i < len(src) {
		c := src[i]
		if isHSpace(c) || c == '\n' {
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
		break
	}
	return i
}

func matchSourceParen(src []byte, open int) int {
	if open < 0 || open >= len(src) || src[open] != '(' {
		return -1
	}
	depth := 0
	for i := open; i < len(src); i++ {
		c := src[i]
		if c == '"' || c == '\'' {
			quote := c
			i++
			for i < len(src) {
				if src[i] == '\\' && i+1 < len(src) {
					i += 2
					continue
				}
				if src[i] == quote {
					break
				}
				if src[i] == '\n' {
					i--
					break
				}
				i++
			}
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
					i++
				}
				continue
			}
		}
		switch c {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func isDeclNodeKind(kind string) bool {
	switch kind {
	case "declaration", "function_definition", "field_declaration",
		"type_definition", "preproc_def", "preproc_function_def",
		"struct_specifier", "union_specifier", "class_specifier",
		"enum_specifier":
		return true
	}
	return false
}
