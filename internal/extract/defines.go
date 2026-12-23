package extract

import (
	"strings"
)

// CondDefine is one injected -D style define. Name is the macro identifier;
// Body is the replacement ("" for a bare -DNAME, which behaves like =1 for
// #if evaluation because a defined macro with an empty body evaluates to 0
// only when used as a value; defined(NAME) is true either way).
type CondDefine struct {
	Name string
	Body string
}

// WithDefines injects user/build defines (-DNAME or NAME=BODY) into the
// extractor. Defines participate in two ways:
//   - condition evaluation: #if/#ifdef/#ifndef see them as pre-defined; in-file
//     #define/#undef override the injected values (form B of the design doc);
//   - macro classification: qualifier/attribute style bodies (e.g. __IO=volatile)
//     are merged as synthetic macro defs so blank-and-reparse can repair uses
//     (form A of the design doc).
//
// The injected slice is copied at construction; Extractor stays immutable and
// safe for concurrent use (D42). Invalid entries (empty name, non-identifier
// name, body containing a newline) are ignored best-effort; injection never
// fails extraction.
func WithDefines(defs []CondDefine) Option {
	return func(e *Extractor) { e.defines = parseCondDefines(defs) }
}

// ParseCmdDefines converts raw "-DNAME=BODY" / "-DNAME" / "NAME=BODY" /
// "NAME" strings (as stored by config compile_commands and .toml defines)
// into CondDefine entries. Values may contain parentheses, commas and
// operators; anything the #if evaluator cannot handle degrades to unknown
// rather than crashing. Entries whose value contains a newline are dropped.
func ParseCmdDefines(raw []string) []CondDefine {
	out := make([]CondDefine, 0, len(raw))
	for _, s := range raw {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "-D")
		if s == "" {
			continue
		}
		name, body := s, ""
		if i := strings.IndexByte(s, '='); i >= 0 {
			name, body = s[:i], s[i+1:]
		} else {
			body = "1"
		}
		out = append(out, CondDefine{Name: name, Body: body})
	}
	return parseCondDefines(out)
}

// parseCondDefines filters invalid entries: name must be a C identifier; the
// body must not contain a newline (directive-injection is unsupported).
func parseCondDefines(defs []CondDefine) []CondDefine {
	out := make([]CondDefine, 0, len(defs))
	for _, d := range defs {
		if !validCondIdent(d.Name) || strings.ContainsAny(d.Body, "\r\n") {
			continue
		}
		out = append(out, CondDefine{Name: d.Name, Body: d.Body})
	}
	return out
}

func validCondIdent(name string) bool {
	if name == "" || !isCondIdentStart(name[0]) {
		return false
	}
	for i := 1; i < len(name); i++ {
		if !isCondIdentPart(name[i]) {
			return false
		}
	}
	return true
}

// mergeInjectedDefs appends synthetic macro defs for injected defines,
// skipping names already defined in the file (in-file definitions win).
func mergeInjectedDefs(defs []*macroDef, injected []CondDefine) []*macroDef {
	if len(injected) == 0 {
		return defs
	}
	seen := make(map[string]bool, len(defs)+len(injected))
	for _, m := range defs {
		seen[m.name] = true
	}
	out := defs
	for _, d := range injected {
		if seen[d.Name] {
			continue
		}
		seen[d.Name] = true
		m := &macroDef{
			name:      d.Name,
			nameStart: -1,
			nameEnd:   -1,
			body:      d.Body,
			bodyStart: -1,
			bodyEnd:   -1,
			spanStart: -1,
			spanEnd:   -1,
		}
		out = append(out, m)
	}
	return out
}
